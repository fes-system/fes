#!/usr/bin/env python3
"""Build the pinned native system using the FES image recipe."""
import argparse
from contextlib import contextmanager
import fcntl
import hashlib
import json
import os
from pathlib import Path, PurePosixPath
import platform
import re
import shutil
import stat
import subprocess
import sys
import tomllib
import tempfile
from image_toolchain import toolchain_key, shared_root

from inputs import git, validate, selected_runtime_lock
import module_sources
import bundle as core_bundle
from build_diagnostics import BuildDiagnostics
from environment import build_environment
from recipes import FORMAT2_RECIPES, REGISTRY_PATH, recipe_for
import optional_cores
from image_passes import validate_image_passes

ROOT = Path(__file__).resolve().parents[1]
IMAGE = ROOT / "image"
DIAGNOSTIC_RECIPE_NAMES = frozenset({"scripts/build_diagnostics.py"})


def is_diagnostic_recipe_file(path, root=ROOT):
    try:
        return path.relative_to(root).as_posix() in DIAGNOSTIC_RECIPE_NAMES
    except ValueError:
        return False


MEDIA_RECIPE_FILES = tuple(ROOT / name for name in (
    "scripts/media.py", "scripts/media_inputs.py", "scripts/media_uboot.py", "scripts/media_container.py",
    "scripts/media_inside.py", "scripts/platform.py", "scripts/prepare_launcher.py", "boot-media.lock.toml",
    "scripts/appliance.py", "scripts/appliance_inside.py",
    "scripts/appliance_media.py", "scripts/appliance_media_inside.py",
    "scripts/de25_appliance.py",
    "containers/boot-media/Dockerfile", "containers/boot-media/create-builder-user.sh",
    "containers/boot-media/packages.sha256"))
# Media-owned scripts stay out of the generic build fingerprint. Cold-image
# consumers are bound separately by image_recipe_files below.
BUILD_RECIPE_FILES = tuple(path for path in sorted((ROOT / "scripts").glob("*.py"))
                           if path not in MEDIA_RECIPE_FILES and not is_diagnostic_recipe_file(path)
                           and path not in (ROOT / "scripts/kit_software.py", ROOT / "scripts/kit_sdk.py")) + (REGISTRY_PATH,)
IMAGE_RECIPE_SOURCE_FILES = ("scripts/platform.py",)
IMAGE_RECIPE_NAMES = (
    "Makefile",
    "build/target-image.sources.lock.toml",
    "build/native-inputs.toml",
    "build/target-image-container-packages.sha256",
    "build/target-image-kernel-defconfig.sha256",
)
IMAGE_RECIPE_DIRS = ("buildroot", "containers/target-image", "scripts", "licenses", "firmware/rtl_bt")
HOST_RECIPE_FILES = tuple(ROOT / name for name in (
    "scripts/build.py", "scripts/environment.py"))


def image_recipe_files(root=ROOT):
    image = root / "image"
    paths = [image / name for name in IMAGE_RECIPE_NAMES if (image / name).is_file()]
    paths.extend(root / name for name in IMAGE_RECIPE_SOURCE_FILES if (root / name).is_file())
    for directory in IMAGE_RECIPE_DIRS:
        base = image / directory
        if not base.is_dir():
            continue
        paths.extend(path for path in sorted(base.rglob("*")) if path.is_file()
                     and "tests" not in path.parts)
    # scripts/platform.py builds target binaries from this Go module, including
    # the Bluetooth agent; bind its implementation, compiled sources and module
    # lock files to the image receipt alongside the Buildroot recipe.
    platform = root / "platform"
    if platform.is_dir():
        paths.extend(
            path for path in sorted(platform.rglob("*"))
            if path.is_file() and (
                path.name in {"go.mod", "go.sum"}
                or (path.suffix == ".go" and not path.name.endswith("_test.go"))
            )
        )
    return tuple(path for path in paths if not is_diagnostic_recipe_file(path, root))

def run(args, **kwargs):
    print("+ " + " ".join(map(str, args)), flush=True)
    return subprocess.run(list(map(str, args)), check=True, **kwargs)


def run_stage(diagnostics, name, args, **kwargs):
    if diagnostics is None:
        return run(args, **kwargs)
    with diagnostics.measure(name):
        return run(args, **kwargs)


def target_image_source_cache_lock_path(image):
    """Return the host path shared with the target image container recipe."""
    return Path(image) / "build/cache/.kit-sdk-sources.lock"


@contextmanager
def target_image_source_cache_lock(image):
    """Serialize host source fetches with image and kit SDK cache operations."""
    lock_path = target_image_source_cache_lock_path(image)
    lock_path.parent.mkdir(parents=True, exist_ok=True)
    with lock_path.open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        try:
            yield
        finally:
            fcntl.flock(lock, fcntl.LOCK_UN)


def digest(path):
    with Path(path).open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()

def publish_file(source, destination):
    # Child selection records are read-only. Replace the old inode instead of
    # trying to open it for writing on the next integration build.
    destination = Path(destination)
    temporary = destination.with_name(destination.name + ".tmp")
    try:
        temporary.unlink(missing_ok=True)
        shutil.copy2(source, temporary)
        temporary.replace(destination)
    finally:
        temporary.unlink(missing_ok=True)

HOST_PLATFORMS = frozenset({('linux', 'amd64'), ('darwin', 'arm64'), ('darwin', 'amd64')})


def host_platform(os_name=None, arch=None):
    if os_name is None and arch is None:
        os_name, arch = 'linux', 'amd64'
    if (os_name, arch) not in HOST_PLATFORMS:
        raise ValueError('host receipt platform must be linux/amd64 or darwin/arm64 or darwin/amd64')
    return os_name, arch


def write_receipt(output, kind, fingerprint, names, os_name=None, arch=None):
    data = {"inputs": fingerprint, "files": {name: digest(output / name) for name in names}}
    if kind in ('host', 'image'):
        data['fes_revision'] = git(ROOT, 'rev-parse', 'HEAD')
        receipt_revision(data)
    if kind == 'host':
        os_name, arch = host_platform(os_name, arch)
        data['os'] = os_name
        data['arch'] = arch
    temporary = output / (kind + ".json.tmp")
    temporary.write_text(json.dumps(data, indent=2, sort_keys=True) + "\n")
    temporary.replace(output / (kind + ".json"))

def receipt_revision(receipt):
    revision = receipt.get('fes_revision') if isinstance(receipt, dict) else None
    if type(revision) is not str or not re.fullmatch('[0-9a-f]{40}', revision):
        raise ValueError('cold artifact receipt requires a canonical FES revision')
    return revision


def reuse_status(output, kind, fingerprint):
    """Return whether a receipt is reusable and a safe explanation."""
    output = Path(output)
    try:
        raw = (output / (kind + '.json')).read_text()
    except FileNotFoundError:
        return False, 'receipt missing'
    except (OSError, UnicodeDecodeError):
        return False, 'receipt malformed'
    try:
        receipt = json.loads(raw)
    except (json.JSONDecodeError, UnicodeDecodeError):
        return False, 'receipt malformed'
    if not isinstance(receipt, dict):
        return False, 'receipt metadata invalid'
    if kind in ('host', 'image'):
        try:
            receipt_revision(receipt)
        except (ValueError, TypeError):
            return False, 'receipt metadata invalid'
    if kind == 'host':
        if set(receipt) != {'inputs', 'files', 'fes_revision', 'os', 'arch'}:
            return False, 'receipt metadata invalid'
        try:
            host_platform(receipt['os'], receipt['arch'])
        except (KeyError, TypeError, ValueError):
            return False, 'receipt metadata invalid'
    if receipt.get('inputs') != fingerprint:
        return False, 'selected inputs changed'
    files = receipt.get('files')
    if not isinstance(files, dict):
        return False, 'receipt metadata invalid'
    if not files:
        return False, 'receipt has no outputs'
    try:
        for name, expected in files.items():
            if not isinstance(name, str):
                return False, 'receipt metadata invalid'
            relative = Path(name)
            if (relative.is_absolute() or '..' in relative.parts or type(expected) is not str
                    or not re.fullmatch('[0-9a-f]{64}', expected)):
                return False, 'receipt metadata invalid'
            metadata = (output / relative).lstat()
            if not stat.S_ISREG(metadata.st_mode):
                return False, 'output missing or digest changed'
            if digest(output / name) != expected:
                return False, 'output missing or digest changed'
    except (OSError, TypeError, ValueError, AttributeError):
        return False, 'output missing or digest changed'
    return True, 'verified receipt and output digests match selected inputs'


def reusable(output, kind, fingerprint):
    """Retain the boolean receipt-reuse API for existing callers."""
    return reuse_status(output, kind, fingerprint)[0]


def _host_profile(profile):
    selected = {key: value for key, value in profile.items()
                if key == 'version' or key.startswith('host_')}
    os_name, arch = host_platform(selected.get('host_os'), selected.get('host_arch'))
    selected['host_os'] = os_name
    selected['host_arch'] = arch
    return selected


def development_classification(revisions):
    """Report diagnostic provenance for the root and selected module commits."""
    from inputs import development_snapshot
    root_snapshot = development_snapshot(ROOT)
    selected = {}
    observed = {}
    for name, revision in revisions.items():
        if revision not in observed:
            observed[revision] = development_snapshot(ROOT, revision)
        if observed[revision] is not None:
            selected[name] = {'revision': revision, 'snapshot': observed[revision]}
    if root_snapshot is None and not selected:
        return None
    return {'classification': 'development-only', 'root': root_snapshot,
            'selected_sources': selected}


def host_fingerprint(revisions, profile, toolchain):
    """Fingerprint only inputs that can affect the host binaries."""
    data = {
        'sources': {'FogCast': revisions['FogCast']},
        'profile': _host_profile(profile),
        'go': toolchain,
        'recipe': recipe_fingerprint(HOST_RECIPE_FILES),
    }
    diagnostic = development_classification(data['sources'])
    if diagnostic is not None:
        data['development_snapshot'] = diagnostic
    return hashlib.sha256(json.dumps(data, sort_keys=True).encode()).hexdigest(), data


def recipe_fingerprint(paths):
    return {str(path.relative_to(ROOT)): digest(path) for path in paths}


def build_fingerprint(revisions, profile, toolchain):
    host_profile = dict(profile)
    host_profile.pop("fpga_packages", None)
    data = {"sources": revisions, "profile": host_profile, "go": toolchain,
            "recipe": recipe_fingerprint(BUILD_RECIPE_FILES),
            "image_recipe": recipe_fingerprint(image_recipe_files()),
            "image_toolchain_key": toolchain_key(IMAGE)}
    diagnostic = development_classification(revisions)
    if diagnostic is not None:
        data['development_snapshot'] = diagnostic
    return hashlib.sha256(json.dumps(data, sort_keys=True).encode()).hexdigest(), data


def fingerprint(revisions, profile, toolchain):
    """Compatibility wrapper for callers of the original receipt API."""
    return build_fingerprint(revisions, profile, toolchain)


def verification_record(output, image_sha256, baseline_match, image_passes=2):
    evidence = dict(line.split("=", 1) for line in (output / "reproducibility.txt").read_text().splitlines())
    validate_shared_cache_evidence(evidence)
    result = {"image_sha256": image_sha256, "historical_baseline_match": baseline_match,
            "toolchain_key": evidence["toolchain_key"], "toolchain_sha256": evidence["toolchain_sha256"],
            "image_passes": image_passes,
            "two_pass_reproducibility": "pass" if image_passes == 2 else "not-run-single-pass",
            "structural": "pass", "qemu_packaging": "pass",
            "qemu_log_sha256": digest(output / "qemu-smoke.log")}
    if evidence.get("shared_cache") == "1":
        result.update(shared_cache=1, ccache_pass_1=1, ccache_pass_2=0)
    return result


def validate_shared_cache_evidence(evidence, verification=None):
    names = ("shared_cache", "ccache_pass_1", "ccache_pass_2")
    present = any(name in evidence for name in names)
    if present and tuple(evidence.get(name) for name in names) != ("1", "1", "0"):
        raise ValueError("image ccache evidence is invalid: pass 2 must disable ccache")
    if verification is not None:
        recorded = tuple(verification.get(name) for name in names)
        if recorded != ((1, 1, 0) if present else (None, None, None)):
            raise ValueError("image ccache verification differs from build evidence")


def publish_host_inputs(output, fingerprint, metadata):
    """Publish the exact fingerprint preimage without changing the host receipt schema."""
    raw = json.dumps(metadata, sort_keys=True).encode()
    if hashlib.sha256(raw).hexdigest() != fingerprint:
        raise ValueError('host inputs metadata does not match fingerprint')
    output = Path(output)
    with tempfile.NamedTemporaryFile(prefix='.host-inputs-', dir=output, delete=False) as stream:
        temporary = Path(stream.name)
        try:
            stream.write(raw)
            stream.flush()
            temporary.replace(output / 'host-inputs.json')
        finally:
            temporary.unlink(missing_ok=True)


def load_host_inputs(output, fingerprint):
    """Validate optional bound metadata; old ordinary host receipts have none."""
    path = Path(output) / 'host-inputs.json'
    try:
        mode = path.lstat().st_mode
    except FileNotFoundError:
        return None
    if not stat.S_ISREG(mode) or path.stat().st_size > 1024 * 1024:
        raise ValueError('invalid host inputs sidecar')
    raw = path.read_bytes()
    metadata = json.loads(raw)
    if (not isinstance(metadata, dict) or
            raw != json.dumps(metadata, sort_keys=True).encode() or
            hashlib.sha256(raw).hexdigest() != fingerprint):
        raise ValueError('host inputs sidecar differs from receipt')
    return metadata


def load_verified_host(output, fingerprint, os_name='linux', arch='amd64'):
    """Require the exact current host receipt for one OS/arch product."""
    output = Path(output)
    os_name, arch = host_platform(os_name, arch)
    try:
        for name in ('host.json', 'fogcast', 'fogcast-api'):
            if not stat.S_ISREG((output / name).lstat().st_mode):
                raise ValueError('host output is not regular')
        def unique(pairs):
            result = {}
            for key, value in pairs:
                if key in result:
                    raise ValueError('duplicate host receipt field')
                result[key] = value
            return result
        receipt = json.loads((output / 'host.json').read_text(), object_pairs_hook=unique)
        hashes = {name: digest(output / name) for name in ('fogcast', 'fogcast-api')}
        revision = receipt_revision(receipt)
        if receipt != {'inputs': fingerprint, 'files': hashes, 'fes_revision': revision,
                       'os': os_name, 'arch': arch}:
            raise ValueError('host receipt differs from selected inputs or binaries')
        metadata = load_host_inputs(output, fingerprint)
        if metadata is not None and 'development_snapshot' in metadata:
            raise ValueError('development host output is not cold qualified')
        return {'fes_revision': revision, 'host_receipt_sha256': digest(output / 'host.json'),
                'fogcast_sha256': hashes['fogcast'], 'fogcast_api_sha256': hashes['fogcast-api'],
                'os': os_name, 'arch': arch}
    except (OSError, ValueError, TypeError):
        raise ValueError('cold host receipt is missing, changed, or stale; run make build and make verify') from None


def load_verified_image(output, fingerprint):
    selected_fingerprint = fingerprint
    if not reusable(output, "image", selected_fingerprint):
        try:
            inputs = json.loads((Path(output) / "inputs.json").read_text())
            derived = recorded_image_fingerprint(inputs)
            if (inputs.get("image_base_fingerprint") != fingerprint or
                    not reusable(output, "image", derived)):
                raise ValueError
            selected_fingerprint = derived
        except (OSError, ValueError, KeyError, TypeError, json.JSONDecodeError):
            raise ValueError("cold image receipt is missing or stale; run make build and make verify") from None
    try:
        receipt = json.loads((output / "image.json").read_text())
        verification = json.loads((output / "verification.json").read_text())
        actual = digest(output / "linux.img")
        qemu_log_sha256 = digest(output / "qemu-smoke.log")
        evidence = dict(line.split("=", 1) for line in
                        (output / "reproducibility.txt").read_text().splitlines())
        validate_shared_cache_evidence(evidence, verification)
        passes = evidence.get("image_passes", "2")
        single = passes == "1"
        verification_ok = (passes in ("1", "2")
                           and type(verification.get("image_passes", 2)) is int
                           and verification.get("image_passes", 2) == int(passes)
                           and verification.get("two_pass_reproducibility") ==
                               ("not-run-single-pass" if single else "pass")
                           and (not single or "run_2_sha256" not in evidence))
        required = (receipt["files"]["linux.img"] == actual
                    and verification.get("image_sha256") == actual
                    and verification.get("structural") == "pass"
                    and verification.get("qemu_packaging") == "pass"
                    and verification.get("qemu_log_sha256") == qemu_log_sha256
                    and verification_ok
                    and evidence.get("run_1_sha256") == actual
                    and (single or evidence.get("run_2_sha256") == actual)
                    and verification.get("toolchain_key") == evidence.get("toolchain_key")
                    and verification.get("toolchain_sha256") == evidence.get("toolchain_sha256")
                    and evidence.get("toolchain_key") == toolchain_key(IMAGE)
                    and re.fullmatch(r"[0-9a-f]{64}", evidence.get("toolchain_sha256", "")) is not None)
        if required:
            selected = json.loads((output / 'inputs.json').read_text()) if 'inputs.json' in receipt['files'] else {}
            extra = {}
            if artifacts := selected.get('bootstrap_artifacts'):
                bootstrap_fingerprint('', {}, artifacts)
                extra['software_provenance'] = artifacts['provenance']
            return {**extra, "image_passes": int(passes), "fes_revision": receipt_revision(receipt), "rootfs_sha256": actual,
                    "image_receipt_sha256": digest(output / "image.json"),
                    "verification_sha256": digest(output / "verification.json"),
                    "qemu_log_sha256": qemu_log_sha256}
    except (OSError, ValueError, KeyError, TypeError, AttributeError):
        pass
    raise ValueError("cold image verification is missing or stale; run make verify")

def output_volume(root, profile):
    identity = hashlib.sha256((str(root) + "\0" + profile).encode()).hexdigest()[:16]
    return "fes-native-" + identity


def source_checkout(name, revision, suffix="", restore=None):
    if restore is None:
        restore = ("build/native-runtime.inputs.lock.toml",) if name == "FogCast" else ()
    identity = module_sources.describe(ROOT, name, revision)
    path = ROOT / "out/work" / (name + "-" + revision + suffix)
    module = path if identity["path"] == "." else path / identity["path"]
    if path.exists() and module.exists():
        status = git(path, "status", "--porcelain", "--untracked-files=all")
        changed = {line.split(maxsplit=1)[-1] for line in status.splitlines() if line}
        allowed = {str((module / relative).relative_to(path)) for relative in restore}
        if changed and changed == allowed:
            for relative in restore:
                repository_path = str((module / relative).relative_to(path))
                tracked = subprocess.run(["git", "-C", str(path), "cat-file", "-e", "HEAD:" + repository_path],
                                         stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
                if tracked.returncode == 0:
                    (module / relative).write_bytes(subprocess.check_output(
                        ["git", "-C", str(path), "show", "HEAD:" + repository_path]))
                else:
                    (module / relative).unlink()
    return module_sources.materialize(ROOT, name, revision, path)


def selected_packages(profile, profile_name, *, board="de10-nano"):
    packages = profile.get("fpga_packages", [])
    if not isinstance(packages, list):
        raise ValueError("fpga_packages must be an array of tables")
    if not packages:
        return ()
    core_ids = []
    for entry in packages:
        if not isinstance(entry, dict) or type(entry.get("core_id")) is not str:
            raise ValueError("fpga_packages entries must be tables with a core_id")
        core_id = entry["core_id"]
        recipe_for(core_id, board=board)
        core_ids.append(core_id)
    if len(core_ids) != len(set(core_ids)):
        raise ValueError("duplicate format-2 package selections are not supported")
    expected = "de25-nano" if board == "de25-nano" else "native-integration-dev"
    if profile_name != expected:
        raise ValueError("format-2 packages are only selected by " + expected)
    return tuple(core_ids)


def _package_tuple(packages):
    """Normalize compatibility inputs to the ordered package tuple."""
    if packages is None:
        return ()
    if isinstance(packages, dict):
        return (packages,)
    if not isinstance(packages, (tuple, list)):
        raise ValueError("selected format-2 packages must be an ordered tuple")
    return tuple(packages)


def _package_details(packages, *, board="de10-nano"):
    normalized = _package_tuple(packages)
    details = []
    core_ids = set()
    package_ids = set()
    for package in normalized:
        if not isinstance(package, dict):
            raise ValueError("selected format-2 package must be a record")
        try:
            selection = package["inputs"]["selection"]
            core_id = selection["core_id"]
            identity = selection["package_id"]
            recipe = recipe_for(core_id, board=board)
        except (KeyError, TypeError):
            raise ValueError("selected format-2 package is malformed") from None
        if not isinstance(identity, str) or not re.fullmatch(r"[0-9a-f]{64}", identity):
            raise ValueError("selected package has an invalid package ID")
        if core_id in core_ids:
            raise ValueError("duplicate format-2 package selections are not supported")
        if identity in package_ids:
            raise ValueError("duplicate format-2 package IDs are not supported")
        core_ids.add(core_id)
        package_ids.add(identity)
        details.append((package, recipe, identity))
    return normalized, tuple(details)


def unavailable_manifest_for_action(output, action, unavailable):
    """Publish omission bytes for a build. Verify only names the retained file.

    Verification must not create, replace, or delete unavailable-cores.json.
    The image receipt hashes that file, so a failed verify has to leave it intact.
    """
    output = Path(output)
    if action == "verify":
        return output / optional_cores.MANIFEST_NAME if unavailable else None
    if action not in ("build", "image", "rebuild"):
        return None
    if unavailable:
        return optional_cores.publish_manifest(output, unavailable)
    optional_cores.publish_manifest(output, ())
    return None


def package_arguments(packages, unavailable_path=None, *, board="de10-nano"):
    normalized, details = _package_details(packages, board=board)
    if not normalized:
        return []
    arguments = ["FES_PACKAGE_IDS=" + ",".join(recipe.core_id for _, recipe, _ in details)]
    for package, recipe, _ in details:
        arguments.extend((recipe.package_dir_env + "=" + str(package["directory"]),
                          recipe.package_selection_env + "=" + str(package["selection_path"])))
    roots = {str(package['video_parts']['selected_directory'])
             for package in normalized if 'video_parts' in package}
    if len(roots) > 1:
        raise ValueError('factory video parts must use one merged selection')
    if roots:
        arguments.append('FES_VIDEO_PARTS_DIR=' + roots.pop())
    if unavailable_path:
        arguments.append("FES_UNAVAILABLE_CORES=" + str(unavailable_path))
    return arguments


def bootstrap_fingerprint(fingerprint, info, artifacts):
    if artifacts is None:
        return fingerprint, info
    for name in ('fogcast', 'runtime'):
        if not re.fullmatch('[0-9a-f]{40}', artifacts['provenance'][name]):
            raise ValueError('invalid bootstrap artifact provenance')
    # Artifact assembly consumes the selected FogCast validator and OS recipe,
    # plus the explicit binary/package manifest. Other component revisions do
    # not affect this image because their producers are not run in this mode.
    assembly = dict(info)
    sources = assembly.get('sources')
    if isinstance(sources, dict):
        assembly['sources'] = {name: sources[name] for name in ('FogCast',) if name in sources}
    assembly.pop('development_snapshot', None)
    enriched = dict(assembly, bootstrap_artifacts=artifacts)
    return hashlib.sha256(json.dumps(enriched, sort_keys=True).encode()).hexdigest(), enriched


def image_fingerprint(base_fingerprint, info, packages, unavailable=()):
    normalized = _package_tuple(packages)
    omitted = optional_cores.canonical_cores(unavailable)
    if not normalized:
        return base_fingerprint, dict(info)
    package_inputs = [package["inputs"] for package in normalized]
    _validate_package_input_records(package_inputs)
    data = {"base_fingerprint": base_fingerprint, "fpga_packages": package_inputs}
    if omitted:
        data["unavailable_cores"] = omitted
    fingerprint = hashlib.sha256(json.dumps(data, sort_keys=True).encode()).hexdigest()
    enriched = dict(info, fpga_packages=package_inputs,
                    image_base_fingerprint=base_fingerprint, image_fingerprint=fingerprint)
    if omitted:
        enriched["unavailable_cores"] = omitted
    return fingerprint, enriched


def recorded_image_fingerprint(info):
    """Recover the receipt key from a persisted base or package image record."""
    packages = info.get("fpga_packages")
    if packages is None:
        return hashlib.sha256(json.dumps(info, sort_keys=True).encode()).hexdigest()
    base = info.get("image_base_fingerprint")
    if type(base) is not str or type(packages) is not list or not packages:
        raise ValueError("invalid persisted package image inputs")
    _validate_package_input_records(packages)
    data = {"base_fingerprint": base, "fpga_packages": packages}
    omitted = info.get("unavailable_cores")
    if omitted:
        data["unavailable_cores"] = optional_cores.canonical_cores(omitted)
    fingerprint = hashlib.sha256(json.dumps(data, sort_keys=True).encode()).hexdigest()
    if info.get("image_fingerprint") != fingerprint:
        raise ValueError("persisted package image fingerprint differs from its inputs")
    return fingerprint


def recorded_verification_inputs(output):
    """Read package choices only after their image receipt binds the inputs."""
    output = Path(output)
    try:
        prior = json.loads((output / 'inputs.json').read_text())
        receipt = json.loads((output / 'image.json').read_text())
        files = receipt['files']
        if not isinstance(files, dict) or 'inputs.json' not in files:
            raise ValueError('image receipt does not bind inputs.json')
        recorded_fp = recorded_image_fingerprint(prior)
    except (OSError, ValueError, TypeError, KeyError, json.JSONDecodeError):
        raise ValueError('recorded image inputs are missing or invalid; run make build') from None
    hit, reason = reuse_status(output, 'image', recorded_fp)
    if not hit:
        raise ValueError('recorded image receipt is invalid: ' + reason)
    return prior


def _validate_package_input_records(packages):
    identities = set()
    for package in packages:
        try:
            identity = package["selection"]["package_id"]
        except (KeyError, TypeError):
            raise ValueError("invalid persisted package image inputs") from None
        if type(identity) is not str or not re.fullmatch(r"[0-9a-f]{64}", identity):
            raise ValueError("invalid persisted package image inputs")
        if identity in identities:
            raise ValueError("duplicate format-2 package IDs in persisted image inputs")
        identities.add(identity)


def _package_member_fields(package):
    fields = [("manifest.toml", "manifest_sha256"), ("core.rbf", "core_rbf_sha256")]
    if "rom_map_sha256" in package["inputs"]:
        value = package["inputs"]["rom_map_sha256"]
        if not isinstance(value, str) or not re.fullmatch(r"[0-9a-f]{64}", value):
            raise ValueError("selected package has an invalid ROM map digest")
        fields.append(("rom-map.json", "rom_map_sha256"))
    return tuple(fields)


def package_output_names(package, *, board="de10-nano"):
    normalized, details = _package_details(package, board=board)
    if len(normalized) != 1:
        raise ValueError("package output names require exactly one selected package")
    _, recipe, identity = details[0]
    prefix = "core-packages/" + identity + "/"
    return [recipe.selection_filename] + [prefix + name for name, _ in _package_member_fields(normalized[0])]


def package_selection_names(packages, *, board="de10-nano"):
    """Return selected child record names in package order."""
    _, details = _package_details(packages, board=board)
    names = tuple(recipe.selection_filename for _, recipe, _ in details)
    if any('video_parts' in package for package, _, _ in details):
        names += (_VIDEO_SELECTION,)
    return names


_VIDEO_SELECTION = 'fes-core-video-parts.json'
_PACKAGE_TREES = ('core-packages', 'core-video-parts')


def _video_index_bytes(packages):
    from factory_video_parts import read_index
    entries = []
    for package in _package_tuple(packages):
        if 'video_parts' not in package:
            continue
        video = package['video_parts']
        index = read_index(video['directory'])
        encoded = (Path(video['directory']) / 'index.json').read_bytes()
        if (hashlib.sha256(encoded).hexdigest() != video['inputs']['index_sha256']
                or index != video['inputs']['index']):
            raise ValueError('video parts inventory changed after producer validation')
        expected_id = package['inputs']['selection']['package_id']
        if len(index['packages']) != 1 or index['packages'][0]['package_id'] != expected_id:
            raise ValueError('video parts differ from the selected shell')
        entries.extend(index['packages'])
    if not entries:
        return None
    entries.sort(key=lambda entry: entry['package_id'])
    return (json.dumps({'version': 1, 'packages': entries}, ensure_ascii=False,
                       sort_keys=True, separators=(',', ':')) + '\n').encode()


def prepare_video_selection(packages, destination):
    """Merge independently sealed exact-shell parts for the image selector."""
    raw = _video_index_bytes(packages)
    if raw is None:
        return
    from factory_video_parts import read_index
    destination = Path(destination) / hashlib.sha256(raw).hexdigest()
    if not destination.exists():
        destination.parent.mkdir(parents=True, exist_ok=True)
        temporary = Path(tempfile.mkdtemp(prefix='.selected-video-', dir=destination.parent))
        try:
            for package in _package_tuple(packages):
                if 'video_parts' not in package:
                    continue
                source = Path(package['video_parts']['directory'])
                entry = read_index(source)['packages'][0]
                shell = temporary / entry['package_id']
                shell.mkdir()
                for part in entry['parts']:
                    shutil.copy2(source / part['archive_path'], temporary / part['archive_path'])
            (temporary / 'index.json').write_bytes(raw)
            _seal_package_tree(temporary)
            read_index(temporary)
            temporary.replace(destination)
        finally:
            if temporary.exists():
                _remove_sealed_tree(temporary)
    read_index(destination)
    if (destination / 'index.json').read_bytes() != raw:
        raise ValueError('merged video selection differs from selected parts')
    for package in _package_tuple(packages):
        if 'video_parts' in package:
            package['video_parts']['selected_directory'] = destination


def video_output_names(packages):
    raw = _video_index_bytes(packages)
    if raw is None:
        return []
    index = json.loads(raw)
    return [_VIDEO_SELECTION, 'core-video-parts/index.json'] + [
        'core-video-parts/' + part['archive_path']
        for entry in index['packages'] for part in entry['parts']]


def _verify_video_outputs(output, packages):
    raw = _video_index_bytes(packages)
    root = Path(output) / 'core-video-parts'
    selection = Path(output) / _VIDEO_SELECTION
    if raw is None:
        if root.exists() or root.is_symlink() or selection.exists() or selection.is_symlink():
            raise ValueError('package output contains stale video parts')
        return []
    from factory_video_parts import read_index
    read_index(root)
    if not stat.S_ISREG(selection.lstat().st_mode) or selection.read_bytes() != raw or (root / 'index.json').read_bytes() != raw:
        raise ValueError('published video parts differ from selection')
    return video_output_names(packages)


_PACKAGE_GENERATION_MARKER = '.package-generation.complete'
_PACKAGE_RESTORE_STAGING = '.package-generation.restore'
_PACKAGE_SELECTION_SUFFIX = '.package-selection.toml'
_PACKAGE_BACKUP_CLEANUP_PREFIX = '.package-generation.previous.cleanup-'
_PUBLISHED_PARENT_RBF_NAMES = frozenset(('idle.rbf',))


def stale_parent_outputs(output):
    """Return stale top-level RBF/catalog artifacts outside the package set."""
    output = Path(output)
    return tuple(path for path in output.iterdir()
                 if path.name not in _PUBLISHED_PARENT_RBF_NAMES
                 and path.name.endswith(('.rbf', '-rbf.toml', '.selection.toml')))


def remove_stale_parent_outputs(output):
    """Remove stale top-level artifacts without touching package records."""
    for path in stale_parent_outputs(output):
        try:
            metadata = path.lstat()
        except FileNotFoundError:
            continue
        if stat.S_ISLNK(metadata.st_mode) or not stat.S_ISREG(metadata.st_mode):
            raise ValueError('stale parent output destination is not a regular file')
        path.unlink()


def verify_package_only_outputs(output, packages, unavailable=(), *, board="de10-nano"):
    """Verify a package output has no stale top-level artifacts."""
    verify_package_outputs(output, packages, board=board)
    if stale_parent_outputs(output):
        raise ValueError('package output contains a stale top-level artifact')
    optional_cores.verify_manifest(output, unavailable)


def _format2_selection_paths(output):
    output = Path(output)
    return tuple(path for path in output.iterdir()
                 if path.name.endswith('.package-selection.toml') or path.name == _VIDEO_SELECTION)


def verify_package_outputs(output, packages, *, board="de10-nano"):
    """Require a closed parent copy of the exact selected package bytes."""
    output = Path(output)
    normalized, details = _package_details(packages, board=board)
    if not normalized:
        try:
            for path in list(_format2_selection_paths(output)) + [output / name for name in _PACKAGE_TREES]:
                try:
                    path.lstat()
                except FileNotFoundError:
                    continue
                raise ValueError
        except (OSError, ValueError):
            raise ValueError("package-free output contains stale FES package files") from None
        return []
    names = []
    expected_selection_names = set(package_selection_names(packages, board=board))
    for path in _format2_selection_paths(output):
        try:
            metadata = path.lstat()
            if (path.name not in expected_selection_names or
                    stat.S_ISLNK(metadata.st_mode) or not stat.S_ISREG(metadata.st_mode)):
                raise ValueError
        except (OSError, ValueError):
            raise ValueError("published FES package selections are not a closed set") from None
    expected_identities = {identity for _, _, identity in details}
    root = output / "core-packages"
    try:
        metadata = root.lstat()
        if stat.S_ISLNK(metadata.st_mode) or not stat.S_ISDIR(metadata.st_mode):
            raise ValueError
        if {entry.name for entry in root.iterdir()} != expected_identities:
            raise ValueError
        for package, recipe, identity in details:
            directory = root / identity
            for path in (directory,):
                metadata = path.lstat()
                if stat.S_ISLNK(metadata.st_mode) or not stat.S_ISDIR(metadata.st_mode):
                    raise ValueError
            members = _package_member_fields(package)
            if sorted(entry.name for entry in directory.iterdir()) != sorted(name for name, _ in members):
                raise ValueError
            package_names = package_output_names(package, board=board)
            expected = {output / recipe.selection_filename: package["inputs"]["selection_sha256"]}
            expected.update({directory / name: package["inputs"][field] for name, field in members})
            for path, expected_sha256 in expected.items():
                metadata = path.lstat()
                if stat.S_ISLNK(metadata.st_mode) or not stat.S_ISREG(metadata.st_mode):
                    raise ValueError
                if digest(path) != expected_sha256:
                    raise ValueError
            names.extend(package_names)
    except (OSError, ValueError):
        raise ValueError("published FES package changed or differs from its selection") from None
    names.extend(_verify_video_outputs(output, packages))
    return names


def _remove_sealed_tree(path):
    """Remove a package-owned sealed tree without following links."""
    path = Path(path)
    try:
        metadata = path.lstat()
    except FileNotFoundError:
        return
    if stat.S_ISLNK(metadata.st_mode) or not stat.S_ISDIR(metadata.st_mode):
        raise ValueError("package staging path must be a non-symlink directory")
    for current, directories, files in os.walk(path, topdown=False, followlinks=False):
        current_path = Path(current)
        current_path.chmod(0o755)
        for name in files + directories:
            child = current_path / name
            metadata = child.lstat()
            if stat.S_ISLNK(metadata.st_mode):
                raise ValueError("package staging path must not contain symlinks")
            if stat.S_ISDIR(metadata.st_mode):
                child.chmod(0o755)
            elif stat.S_ISREG(metadata.st_mode):
                child.chmod(0o644)
            else:
                raise ValueError("package staging path must contain only regular files and directories")
    path.chmod(0o755)
    shutil.rmtree(path)


def _package_tree_inventory(root, prefix='core-packages', *, closed=False):
    """Return a safe inventory, optionally requiring a closed package tree."""
    root = Path(root)
    try:
        metadata = root.lstat()
    except FileNotFoundError:
        return (), ()
    if stat.S_ISLNK(metadata.st_mode) or not stat.S_ISDIR(metadata.st_mode):
        raise ValueError("package output tree must be a non-symlink directory")
    directories = [prefix]
    files = []

    if closed and prefix == 'core-video-parts':
        from factory_video_parts import read_index
        index = read_index(root, sealed=False)
        directories.extend(prefix + '/' + entry['package_id'] for entry in index['packages'])
        files = [prefix + '/index.json'] + [prefix + '/' + part['archive_path']
                 for entry in index['packages'] for part in entry['parts']]
        return tuple(sorted(directories)), tuple(sorted(files))

    if not closed:
        def visit(directory, relative):
            for child in sorted(directory.iterdir(), key=lambda path: path.name):
                metadata = child.lstat()
                child_relative = relative + '/' + child.name
                if stat.S_ISLNK(metadata.st_mode):
                    raise ValueError("package output tree must not contain symlinks")
                if stat.S_ISDIR(metadata.st_mode):
                    directories.append(child_relative)
                    visit(child, child_relative)
                elif stat.S_ISREG(metadata.st_mode):
                    files.append(child_relative)
                else:
                    raise ValueError(
                        "package output tree must contain only regular files and directories")

        visit(root, prefix)
        return tuple(sorted(directories)), tuple(sorted(files))

    for child in sorted(root.iterdir(), key=lambda path: path.name):
        metadata = child.lstat()
        if stat.S_ISLNK(metadata.st_mode):
            raise ValueError("package output tree must not contain symlinks")
        if not stat.S_ISDIR(metadata.st_mode):
            raise ValueError("package output tree must contain only package directories")
        if not re.fullmatch(r"[0-9a-f]{64}", child.name):
            raise ValueError("package output tree contains an invalid package identity")
        child_relative = prefix + '/' + child.name
        directories.append(child_relative)
        entries = sorted(child.iterdir(), key=lambda path: path.name)
        for entry in entries:
            metadata = entry.lstat()
            if stat.S_ISLNK(metadata.st_mode):
                raise ValueError("package output tree must not contain symlinks")
            if not stat.S_ISREG(metadata.st_mode):
                raise ValueError(
                    "package generation contains nested or special entries")
        member_names = [entry.name for entry in entries]
        if member_names not in (["core.rbf", "manifest.toml"],
                                ["core.rbf", "manifest.toml", "rom-map.json"]):
            raise ValueError("package directories must contain the closed two-file set or three-file set")
        files.extend(child_relative + '/' + name for name in member_names)
    return tuple(sorted(directories)), tuple(sorted(files))


def _package_output_inventory(output, *, closed=False):
    """Inspect only the package-owned destinations in a parent output."""
    output = Path(output)
    files = []
    for selection in sorted(_format2_selection_paths(output), key=lambda path: path.name):
        metadata = selection.lstat()
        if stat.S_ISLNK(metadata.st_mode) or not stat.S_ISREG(metadata.st_mode):
            raise ValueError("package selection destination must be a non-symlink regular file")
        files.append(selection.name)
    directories = []
    for tree in _PACKAGE_TREES:
        tree_directories, package_files = _package_tree_inventory(
            output / tree, prefix=tree, closed=closed)
        directories.extend(tree_directories)
        files.extend(package_files)
    return tuple(sorted(directories)), tuple(sorted(files))


def _package_generation_inventory(generation):
    """Inspect a staged or backup generation, rejecting every unsafe entry."""
    generation = Path(generation)
    try:
        metadata = generation.lstat()
    except FileNotFoundError:
        raise ValueError("package generation is missing") from None
    if stat.S_ISLNK(metadata.st_mode) or not stat.S_ISDIR(metadata.st_mode):
        raise ValueError("package generation must be a non-symlink directory")
    directories = []
    files = []
    for child in sorted(generation.iterdir(), key=lambda path: path.name):
        metadata = child.lstat()
        if child.name == _PACKAGE_GENERATION_MARKER:
            if stat.S_ISLNK(metadata.st_mode) or not stat.S_ISREG(metadata.st_mode):
                raise ValueError("package generation marker must be a regular file")
            continue
        if child.name in _PACKAGE_TREES:
            package_directories, package_files = _package_tree_inventory(
                child, prefix=child.name, closed=True)
            directories.extend(package_directories)
            files.extend(package_files)
        elif child.name.endswith(_PACKAGE_SELECTION_SUFFIX) or child.name == _VIDEO_SELECTION:
            if stat.S_ISLNK(metadata.st_mode) or not stat.S_ISREG(metadata.st_mode):
                raise ValueError("package generation selection must be a regular file")
            files.append(child.name)
        else:
            raise ValueError("package generation contains an unexpected entry")
    return tuple(sorted(directories)), tuple(sorted(files))


def _validate_package_generation_shape(generation, directories, files):
    """Require an empty generation or a complete generic package set."""
    if not directories and not files:
        return
    package_root_present = 'core-packages' in directories
    package_directories = [relative for relative in directories
                           if relative.startswith('core-packages/')
                           and relative.count('/') == 1]
    selection_files = [relative for relative in files
                       if '/' not in relative and
                       relative.endswith(_PACKAGE_SELECTION_SUFFIX)]
    if (not package_root_present or not package_directories or
            len(package_directories) != len(selection_files)):
        raise ValueError(
            f"{generation} is not an empty or complete package generation")
    video_present = 'core-video-parts' in directories
    if video_present != (_VIDEO_SELECTION in files):
        raise ValueError('video parts tree and external selection must be retained together')
    if video_present:
        from factory_video_parts import read_index
        root = Path(generation) / 'core-video-parts'
        index = read_index(root, sealed=False)
        if (Path(generation) / _VIDEO_SELECTION).read_bytes() != (root / 'index.json').read_bytes():
            raise ValueError('video parts selection differs from retained tree')
        shells = {relative.split('/')[1] for relative in package_directories}
        if any(entry['package_id'] not in shells for entry in index['packages']):
            raise ValueError('video parts refer to an unselected shell')


def _manifest_path(value, field):
    if type(value) is not str or not value or '\\' in value:
        raise ValueError(f"package generation manifest has an invalid {field} path")
    path = PurePosixPath(value)
    if (path.is_absolute() or path.as_posix() != value or
            any(part in ('', '.', '..') for part in path.parts)):
        raise ValueError(f"package generation manifest has an invalid {field} path")
    return value


def _read_package_generation_manifest(backup):
    """Read and normalize the durable marker for a package backup."""
    marker = Path(backup) / _PACKAGE_GENERATION_MARKER
    try:
        metadata = marker.lstat()
    except FileNotFoundError:
        raise ValueError("package backup is not marked complete") from None
    if stat.S_ISLNK(metadata.st_mode) or not stat.S_ISREG(metadata.st_mode):
        raise ValueError("package backup marker must be a non-symlink regular file")
    try:
        data = json.loads(marker.read_text())
    except (OSError, TypeError, ValueError):
        raise ValueError("package backup marker is malformed") from None
    return _normalize_package_generation_manifest(data)


def _normalize_package_generation_manifest(data):
    """Validate and normalize a package generation manifest."""
    if not isinstance(data, dict) or data.get('format') != 1:
        raise ValueError("package backup marker format differs")
    raw_directories = data.get('directories')
    raw_files = data.get('files')
    if (not isinstance(raw_directories, (list, tuple)) or
            not isinstance(raw_files, (list, tuple))):
        raise ValueError("package backup marker entries are malformed")
    directories = []
    for value in raw_directories:
        value = _manifest_path(value, 'directory')
        if not any(value == tree or value.startswith(tree + '/') for tree in _PACKAGE_TREES):
            raise ValueError("package backup marker contains an unexpected directory")
        if value in directories:
            raise ValueError("package backup marker contains duplicate directories")
        directories.append(value)
    files = []
    paths = set()
    for entry in raw_files:
        if isinstance(entry, dict):
            value = _manifest_path(entry.get('path'), 'file')
            checksum = entry.get('sha256')
        elif isinstance(entry, (list, tuple)) and len(entry) == 2:
            value = _manifest_path(entry[0], 'file')
            checksum = entry[1]
        else:
            raise ValueError("package backup marker files are malformed")
        if type(checksum) is not str or not re.fullmatch(r'[0-9a-f]{64}', checksum):
            raise ValueError("package backup marker has an invalid file digest")
        if value in paths:
            raise ValueError("package backup marker contains duplicate files")
        paths.add(value)
        files.append((value, checksum))
    return {
        'format': 1,
        'directories': tuple(sorted(directories)),
        'files': tuple(sorted(files)),
    }


def _validate_package_generation(generation, manifest, *, require_marker=False, sealed=False):
    """Validate a complete generation against its marker manifest."""
    generation = Path(generation)
    if not (isinstance(manifest, dict) and
            isinstance(manifest.get('directories'), tuple) and
            isinstance(manifest.get('files'), tuple)):
        manifest = _normalize_package_generation_manifest(manifest)
    marker = generation / _PACKAGE_GENERATION_MARKER
    try:
        metadata = marker.lstat()
    except FileNotFoundError:
        if require_marker:
            raise ValueError("package generation is not marked complete") from None
        metadata = None
    if metadata is not None and (stat.S_ISLNK(metadata.st_mode) or not stat.S_ISREG(metadata.st_mode)):
        raise ValueError("package generation marker must be a non-symlink regular file")
    directories, files = _package_generation_inventory(generation)
    _validate_package_generation_shape(generation, directories, files)
    expected_directories = tuple(manifest['directories'])
    expected_files = tuple(path for path, _ in manifest['files'])
    if directories != expected_directories or files != expected_files:
        raise ValueError("package backup entries are not a complete closed generation")
    for relative, expected in manifest['files']:
        path = generation / relative
        if digest(path) != expected:
            raise ValueError("package backup file differs from its manifest")
    if sealed:
        paths = [generation / relative for relative in directories + files]
        if metadata is not None:
            paths.append(marker)
        for path in paths:
            if stat.S_IMODE(path.lstat().st_mode) & 0o222:
                raise ValueError("package backup generation is not sealed")
    return manifest


def _package_generation_manifest(generation):
    generation = Path(generation)
    directories, files = _package_generation_inventory(generation)
    _validate_package_generation_shape(generation, directories, files)
    return _normalize_package_generation_manifest({
        'format': 1,
        'directories': list(directories),
        'files': [
            {'path': relative, 'sha256': digest(generation / relative)}
            for relative in files
        ],
    })


def _fsync_regular_file(path):
    """Fsync one regular file without following a replacement symlink."""
    path = Path(path)
    metadata = path.lstat()
    if stat.S_ISLNK(metadata.st_mode) or not stat.S_ISREG(metadata.st_mode):
        raise ValueError("package durability path must be a regular file")
    flags = os.O_RDONLY | getattr(os, 'O_NOFOLLOW', 0)
    descriptor = os.open(str(path), flags)
    try:
        opened = os.fstat(descriptor)
        if stat.S_ISLNK(opened.st_mode) or not stat.S_ISREG(opened.st_mode):
            raise ValueError("package durability path must be a regular file")
        os.fsync(descriptor)
    finally:
        os.close(descriptor)


def _fsync_directory(path):
    """Fsync one directory without following a replacement symlink."""
    path = Path(path)
    metadata = path.lstat()
    if stat.S_ISLNK(metadata.st_mode) or not stat.S_ISDIR(metadata.st_mode):
        raise ValueError("package durability path must be a directory")
    flags = (os.O_RDONLY | getattr(os, 'O_DIRECTORY', 0) |
             getattr(os, 'O_NOFOLLOW', 0))
    descriptor = os.open(str(path), flags)
    try:
        opened = os.fstat(descriptor)
        if stat.S_ISLNK(opened.st_mode) or not stat.S_ISDIR(opened.st_mode):
            raise ValueError("package durability path must be a directory")
        os.fsync(descriptor)
    finally:
        os.close(descriptor)


def _fsync_relative_tree(root, directories, files, include_marker=False):
    """Fsync every file and containing directory in a package-owned tree."""
    root = Path(root)
    for relative in files:
        _fsync_regular_file(root / relative)
    if include_marker:
        marker = root / _PACKAGE_GENERATION_MARKER
        try:
            marker.lstat()
        except FileNotFoundError:
            pass
        else:
            _fsync_regular_file(marker)
    for relative in sorted(directories,
                          key=lambda value: (value.count('/'), value),
                          reverse=True):
        _fsync_directory(root / relative)
    _fsync_directory(root)


def _fsync_package_generation(generation):
    """Fsync a staged or marked package generation and its payload."""
    generation = Path(generation)
    directories, files = _package_generation_inventory(generation)
    _fsync_relative_tree(generation, directories, files, include_marker=True)


def _fsync_package_output(output):
    """Fsync the live package payload and every containing directory."""
    output = Path(output)
    directories, files = _package_output_inventory(output, closed=True)
    _fsync_relative_tree(output, directories, files)


def _cleanup_package_backup(output, backup):
    """Atomically move a backup aside before best-effort deletion."""
    output = Path(output)
    backup = Path(backup)
    try:
        metadata = backup.lstat()
    except FileNotFoundError:
        return
    if stat.S_ISLNK(metadata.st_mode) or not stat.S_ISDIR(metadata.st_mode):
        raise ValueError("package backup path must be a non-symlink directory")

    disposable = None
    handed_off = False
    try:
        disposable = Path(tempfile.mkdtemp(
            prefix=_PACKAGE_BACKUP_CLEANUP_PREFIX, dir=output))
        disposable.rmdir()
        backup.replace(disposable)
        handed_off = True
        _fsync_directory(output)
    except BaseException:
        if not handed_off and disposable is not None:
            try:
                disposable.rmdir()
            except BaseException:
                pass
        return

    try:
        _remove_sealed_tree(disposable)
    except BaseException:
        return
    try:
        _fsync_directory(output)
    except BaseException:
        pass


def _write_package_generation_manifest(backup, manifest):
    """Publish the complete marker only after the copied generation is valid."""
    backup = Path(backup)
    temporary = backup / (_PACKAGE_GENERATION_MARKER + '.tmp')
    data = {
        'format': manifest['format'],
        'directories': list(manifest['directories']),
        'files': [
            {'path': relative, 'sha256': checksum}
            for relative, checksum in manifest['files']
        ],
    }
    temporary.write_text(json.dumps(data, sort_keys=True) + '\n')
    temporary.chmod(0o444)
    _fsync_regular_file(temporary)
    temporary.replace(backup / _PACKAGE_GENERATION_MARKER)
    _fsync_regular_file(backup / _PACKAGE_GENERATION_MARKER)
    _fsync_directory(backup)


def _copy_package_tree(source, destination):
    """Copy a validated package tree without following links."""
    source = Path(source)
    destination = Path(destination)
    metadata = source.lstat()
    if stat.S_ISLNK(metadata.st_mode) or not stat.S_ISDIR(metadata.st_mode):
        raise ValueError("package output tree must be a non-symlink directory")
    destination.mkdir()
    for child in sorted(source.iterdir(), key=lambda path: path.name):
        child_destination = destination / child.name
        metadata = child.lstat()
        if stat.S_ISLNK(metadata.st_mode):
            raise ValueError("package output tree must not contain symlinks")
        if stat.S_ISDIR(metadata.st_mode):
            _copy_package_tree(child, child_destination)
        elif stat.S_ISREG(metadata.st_mode):
            shutil.copy2(child, child_destination, follow_symlinks=False)
        else:
            raise ValueError("package output tree must contain only regular files and directories")


def _copy_package_outputs(output, destination):
    """Copy current package destinations into a backup generation."""
    output = Path(output)
    destination = Path(destination)
    _package_output_inventory(output)
    try:
        _validate_complete_package_output(output)
    except ValueError:
        return
    metadata = destination.lstat()
    if stat.S_ISLNK(metadata.st_mode) or not stat.S_ISDIR(metadata.st_mode):
        raise ValueError("package backup path must be a non-symlink directory")
    for tree in _PACKAGE_TREES:
        root = output / tree
        try:
            root.lstat()
        except FileNotFoundError:
            pass
        else:
            _copy_package_tree(root, destination / tree)
    for selection in sorted(_format2_selection_paths(output), key=lambda path: path.name):
        shutil.copy2(selection, destination / selection.name, follow_symlinks=False)


def _copy_package_generation(source, destination):
    """Copy a validated backup generation into restore staging."""
    source = Path(source)
    destination = Path(destination)
    destination.mkdir()
    for tree in _PACKAGE_TREES:
        root = source / tree
        try:
            root.lstat()
        except FileNotFoundError:
            pass
        else:
            _copy_package_tree(root, destination / tree)
    for selection in sorted(_format2_selection_paths(source), key=lambda path: path.name):
        shutil.copy2(selection, destination / selection.name, follow_symlinks=False)
    shutil.copy2(source / _PACKAGE_GENERATION_MARKER,
                 destination / _PACKAGE_GENERATION_MARKER, follow_symlinks=False)


def _validate_package_output_manifest(output, manifest):
    """Validate live output against a previously sealed generation."""
    output = Path(output)
    directories, files = _package_output_inventory(output, closed=True)
    expected_directories = tuple(manifest['directories'])
    expected_files = tuple(path for path, _ in manifest['files'])
    if directories != expected_directories or files != expected_files:
        raise ValueError("restored package output is not the complete prior generation")
    for relative, expected in manifest['files']:
        if digest(output / relative) != expected:
            raise ValueError("restored package output differs from the prior generation")


def _set_package_tree_modes(path, directory_mode, file_mode):
    """Set package-tree modes without traversing symlinks or special files."""
    path = Path(path)
    try:
        metadata = path.lstat()
    except FileNotFoundError:
        return
    if stat.S_ISLNK(metadata.st_mode) or not stat.S_ISDIR(metadata.st_mode):
        raise ValueError("package output tree must be a non-symlink directory")
    for current, directories, files in os.walk(path, topdown=False, followlinks=False):
        current_path = Path(current)
        current_path.chmod(directory_mode)
        for name in files + directories:
            child = current_path / name
            metadata = child.lstat()
            if stat.S_ISLNK(metadata.st_mode):
                raise ValueError("package output tree must not contain symlinks")
            if stat.S_ISDIR(metadata.st_mode):
                child.chmod(directory_mode)
            elif stat.S_ISREG(metadata.st_mode):
                child.chmod(file_mode)
            else:
                raise ValueError("package output tree must contain only regular files and directories")
    path.chmod(directory_mode)


def _make_package_tree_writable(path):
    _set_package_tree_modes(path, 0o755, 0o644)


def _seal_package_tree(path):
    _set_package_tree_modes(path, 0o555, 0o444)


def _validate_package_output_destinations(output):
    """Validate existing package destinations before a transactional publish."""
    _package_output_inventory(output)


def _validate_complete_package_output(output):
    """Validate the live output as a generic complete package generation."""
    output = Path(output)
    directories, files = _package_output_inventory(output, closed=True)
    _validate_package_generation_shape(output, directories, files)
    return directories, files


def _clean_package_staging(output):
    """Clean sealed staging left by an interrupted current or prior publisher."""
    output = Path(output)
    for name in (".package-generation.new", _PACKAGE_RESTORE_STAGING,
                 ".core-packages.new", ".package-selections.new"):
        path = output / name
        try:
            metadata = path.lstat()
        except FileNotFoundError:
            continue
        if stat.S_ISLNK(metadata.st_mode) or not stat.S_ISDIR(metadata.st_mode):
            raise ValueError("package staging destination must be a non-symlink directory")
        _remove_sealed_tree(path)


def _restore_package_backup(output, backup, clear_current=True):
    """Restore the prior package generation from a publish backup directory."""
    output = Path(output)
    backup = Path(backup)
    manifest = _read_package_generation_manifest(backup)
    _validate_package_generation(backup, manifest, require_marker=True, sealed=True)
    restore = output / _PACKAGE_RESTORE_STAGING
    try:
        try:
            restore.lstat()
        except FileNotFoundError:
            pass
        else:
            _remove_sealed_tree(restore)
        _copy_package_generation(backup, restore)
        _fsync_package_generation(restore)
        _fsync_directory(output)
        _validate_package_generation(restore, manifest, require_marker=True)
        if clear_current:
            _remove_package_outputs(output)
        elif _package_output_inventory(output) != ((), ()):
            raise ValueError("current package output must be empty before restore")
        for tree in _PACKAGE_TREES:
            restore_root = restore / tree
            try:
                restore_root.lstat()
            except FileNotFoundError:
                pass
            else:
                restore_root.replace(output / tree)
                _seal_package_tree(output / tree)
        for selection in sorted(_format2_selection_paths(restore), key=lambda path: path.name):
            selection.replace(output / selection.name)
        _validate_package_output_manifest(output, manifest)
        _fsync_package_output(output)
    finally:
        try:
            _remove_sealed_tree(restore)
        except BaseException:
            pass


def _recover_package_backup(output, packages, *, board="de10-nano"):
    """Recover an interrupted package replacement before starting a publish."""
    output = Path(output)
    backup = output / ".package-generation.previous"
    try:
        metadata = backup.lstat()
    except FileNotFoundError:
        return
    if stat.S_ISLNK(metadata.st_mode) or not stat.S_ISDIR(metadata.st_mode):
        raise ValueError("package backup path must be a non-symlink directory")
    marker = backup / _PACKAGE_GENERATION_MARKER
    try:
        marker.lstat()
    except FileNotFoundError:
        try:
            _validate_complete_package_output(output)
        except (OSError, KeyError, TypeError, ValueError):
            raise ValueError("unmarked package backup cannot be used for recovery") from None
        _fsync_package_output(output)
        _cleanup_package_backup(output, backup)
        _fsync_directory(output)
        return
    manifest = _read_package_generation_manifest(backup)
    _validate_package_generation(backup, manifest, require_marker=True, sealed=True)
    try:
        verify_package_outputs(output, packages, board=board)
    except (OSError, KeyError, TypeError, ValueError):
        _restore_package_backup(output, backup)
    else:
        _fsync_package_output(output)
    _cleanup_package_backup(output, backup)
    _fsync_directory(output)


def _remove_package_outputs(output):
    """Remove a previous package pair without following output symlinks."""
    output = Path(output)
    _package_output_inventory(output)
    selections = list(_format2_selection_paths(output))
    roots = [output / name for name in _PACKAGE_TREES]
    present = []
    for path, expected in [(path, stat.S_ISREG) for path in selections] + [(root, stat.S_ISDIR) for root in roots]:
        try:
            metadata = path.lstat()
        except FileNotFoundError:
            continue
        if stat.S_ISLNK(metadata.st_mode) or not expected(metadata.st_mode):
            raise ValueError("package output destination must be a non-symlink regular file or directory")
        present.append(path)
    for path in selections:
        if path in present:
            path.unlink()
    for root in roots:
        if root in present:
            _remove_sealed_tree(root)


def publish_package_state(packages, built_selections, output, *, board="de10-nano"):
    """Publish the selected pair, or close a successful package-free output."""
    if not _package_tuple(packages):
        _remove_package_outputs(output)
        return verify_package_outputs(output, None, board=board)
    return publish_package_outputs(packages, built_selections, output, board=board)


def publish_action_inputs(output, action, info):
    """Publish image inputs only for actions that own image output."""
    if action not in ("build", "image", "rebuild"):
        return False
    output = Path(output)
    temporary = output / "inputs.json.tmp"
    temporary.write_text(json.dumps(info, indent=2, sort_keys=True) + "\n")
    temporary.replace(output / "inputs.json")
    return True


def publish_package_outputs(packages, built_selections, output, *, board="de10-nano"):
    """Publish the child-emitted record and an exact closed package directory."""
    output = Path(output)
    normalized, details = _package_details(packages, board=board)
    expected_selection_names = list(package_selection_names(packages, board=board))
    if isinstance(built_selections, dict) and len(normalized) > 1:
        selections = built_selections
    elif len(normalized) == 1 and not isinstance(built_selections, dict):
        selections = {expected_selection_names[0]: built_selections}
    else:
        selections = built_selections
    if not isinstance(selections, dict) or set(selections) != set(expected_selection_names):
        raise ValueError("child FES package selections are not a complete set")
    try:
        for package, recipe, _ in details:
            built_selection = Path(selections[recipe.selection_filename])
            selected_path = Path(package["selection_path"])
            metadata = built_selection.lstat()
            if stat.S_ISLNK(metadata.st_mode) or not stat.S_ISREG(metadata.st_mode):
                raise ValueError
            if (built_selection.read_bytes() != selected_path.read_bytes() or
                    digest(selected_path) != package["inputs"]["selection_sha256"]):
                raise ValueError
            members = _package_member_fields(package)
            source = Path(package["directory"])
            if {entry.name for entry in source.iterdir()} != {name for name, _ in members}:
                raise ValueError
            for name, field in members:
                metadata = (source / name).lstat()
                if not stat.S_ISREG(metadata.st_mode):
                    raise ValueError
                if digest(Path(package["directory"]) / name) != package["inputs"][field]:
                    raise ValueError
        video_raw = _video_index_bytes(packages)
        if video_raw is not None:
            built_video = Path(selections[_VIDEO_SELECTION])
            if not stat.S_ISREG(built_video.lstat().st_mode) or built_video.read_bytes() != video_raw:
                raise ValueError
    except (OSError, KeyError, TypeError, ValueError):
        raise ValueError("child FES package selection differs from selected inputs") from None
    _recover_package_backup(output, normalized, board=board)
    _clean_package_staging(output)
    staged_generation = output / ".package-generation.new"
    staged_root = staged_generation / "core-packages"
    staged_selections = staged_generation
    staged_generation.mkdir()
    staged_root.mkdir()
    backup_created = False
    backup_complete = False
    backup = output / ".package-generation.previous"
    try:
        for package, recipe, identity in details:
            staged = staged_root / identity
            staged.mkdir()
            for name, _ in _package_member_fields(package):
                shutil.copy2(Path(package["directory"]) / name, staged / name)
                (staged / name).chmod(0o444)
            staged.chmod(0o555)
            selection_stage = staged_selections / recipe.selection_filename
            shutil.copy2(selections[recipe.selection_filename], selection_stage)
            selection_stage.chmod(0o444)
        if video_raw is not None:
            roots = {str(package['video_parts']['selected_directory'])
                     for package in normalized if 'video_parts' in package}
            if len(roots) != 1:
                raise ValueError('video parts require one merged selected tree')
            _copy_package_tree(Path(roots.pop()), staged_generation / 'core-video-parts')
            _seal_package_tree(staged_generation / 'core-video-parts')
            selection_stage = staged_selections / _VIDEO_SELECTION
            selection_stage.write_bytes(video_raw)
            selection_stage.chmod(0o444)
        staged_root.chmod(0o555)
        staged_generation.chmod(0o755)
        verify_package_outputs(staged_generation, normalized, board=board)
        _fsync_package_generation(staged_generation)
        _validate_package_output_destinations(output)
        backup.mkdir()
        backup_created = True
        backup.chmod(0o755)
        _copy_package_outputs(output, backup)
        for tree in _PACKAGE_TREES:
            if (backup / tree).exists():
                _seal_package_tree(backup / tree)
        for selection in _format2_selection_paths(backup):
            selection.chmod(0o444)
        manifest = _package_generation_manifest(backup)
        _validate_package_generation(backup, manifest, sealed=True)
        _fsync_package_generation(backup)
        _write_package_generation_manifest(backup, manifest)
        backup.chmod(0o555)
        _validate_package_generation(
            backup, _read_package_generation_manifest(backup),
            require_marker=True, sealed=True)
        _fsync_directory(output)
        _fsync_directory(backup)
        backup_complete = True
        staged_root.chmod(0o755)
        old_root = output / 'core-packages'
        _remove_package_outputs(output)
        staged_root.replace(old_root)
        old_root.chmod(0o555)
        if video_raw is not None:
            staged_video = staged_generation / 'core-video-parts'
            staged_video.chmod(0o755)
            staged_video.replace(output / 'core-video-parts')
            (output / 'core-video-parts').chmod(0o555)
        for selection_name in expected_selection_names:
            (staged_selections / selection_name).replace(output / selection_name)
        names = []
        for package, recipe, identity in details:
            names.extend(package_output_names(package, board=board))
        names.extend(video_output_names(packages))
        verify_package_outputs(output, normalized, board=board)
        _fsync_package_output(output)
        backup_complete = False
        _cleanup_package_backup(output, backup)
        _fsync_directory(output)
        return names
    except BaseException:
        if backup_created:
            if backup_complete:
                try:
                    _restore_package_backup(output, backup)
                except BaseException:
                    pass
                else:
                    _cleanup_package_backup(output, backup)
            else:
                _cleanup_package_backup(output, backup)
        raise
    finally:
        try:
            _remove_sealed_tree(staged_generation)
        except BaseException:
            if sys.exc_info()[0] is None:
                raise


def native_image_mode(profile):
    """Return the only supported FES native image lane."""
    mode = profile.get('native_image_mode', 'package-only')
    if mode != 'package-only':
        raise ValueError('FES native image mode is package-only')
    return mode


@contextmanager
def locked_diagnostics(root, output, action):
    """Acquire the parent lock before creating or updating diagnostics."""
    lock_path = Path(root) / "out/build.lock"
    with lock_path.open("w") as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            raise ValueError("another parent build is running in this workspace") from None
        with BuildDiagnostics(output, action) as diagnostics:
            yield lock, diagnostics


def image_pass_cache_reason(output, requested):
    """Return why a cached image cannot satisfy this pass count.

    A missing record is not a match in either direction. Older two-pass
    receipts omit image_passes and still count as two passes.
    """
    try:
        prior = dict(line.split("=", 1) for line in (Path(output) / "reproducibility.txt").read_text().splitlines() if "=" in line)
    except (OSError, ValueError):
        return "image pass evidence is missing"
    recorded = prior.get("image_passes", "2")
    requested = str(requested)
    if recorded != requested:
        return f"{recorded}-pass output cannot satisfy a {requested}-pass request"
    return ""


def resolve_selected_package(revisions, selection_path, env, force=False, recipe=None, source=None,
                             expected_inputs=None):
    recipe_source = source_checkout("misteross", revisions["misteross"]) if source is None else source
    expected_core = ({key: value for key, value in expected_inputs.items() if key != 'video_parts'}
                     if expected_inputs is not None else None)
    verify_args = {'expected_inputs': expected_core} if expected_core is not None else {}
    package = core_bundle.resolve_core_package(
        recipe_source, revisions["mister-packages"], selection_path,
        force=force, env=env, recipe=recipe, **verify_args)
    recipe = recipe_for('fes.pong') if recipe is None else recipe
    if recipe.video_profiles:
        from factory_video_parts import resolve_video_parts, MissingVideoShell
        destination = Path(selection_path).parent / 'resolved-video-parts' / package['inputs']['selection']['package_id']
        try:
            video = resolve_video_parts(recipe_source, package, destination, recipe=recipe, env=env)
        except MissingVideoShell as error:
            if force:
                raise
            raise MissingVideoShell(
                "cached package has no frozen video shell; rerun with an explicit rebuild"
            ) from error
        except subprocess.CalledProcessError as error:
            raise optional_cores.OptionalBuildFailure(
                f"video part producer failed with status {error.returncode}") from error
        package['video_parts'] = video
        package['inputs']['video_parts'] = video['inputs']
    if expected_inputs is not None and package['inputs'] != expected_inputs:
        raise ValueError('recorded package inputs differ from verified selection')
    return package


def resolve_package_for_action(revisions, output, env, action, recipe, expected_inputs=None):
    """Resolve the selected package, rebuilding it for an explicit rebuild."""
    verify_args = {'expected_inputs': expected_inputs} if expected_inputs is not None else {}
    return resolve_selected_package(
        revisions, Path(output) / recipe.selection_filename, env,
        force=action == 'rebuild', recipe=recipe, **verify_args)


def resolve_packages_for_action(revisions, output, env, action, package_ids, *, board="de10-nano",
                                recorded_inputs=None):
    """Resolve every selected format-2 recipe in profile order.

    Optional cores that miss timing, fail their producer or video parts, or are
    skipped are omitted. Verify reuses the omission recorded in inputs.json,
    ignores skip flags, and does not place-and-route that core again. A failed
    producer is not replaced from a different functional key.
    """
    recipes = tuple(recipe_for(package_id, board=board) for package_id in package_ids)
    # Verify reuses the recorded image and does not interpret skip flags,
    # including an ambient value that names an unknown core.
    skip_ids = frozenset() if action == "verify" else optional_cores.parse_skip_list(env, recipes)
    recorded = optional_cores.recorded_cores(output) if action == "verify" else {}
    packages = []
    unavailable = []
    expected = {}
    if recorded_inputs is not None:
        if action != 'verify':
            raise ValueError('recorded package inputs require verify')
        try:
            entries = recorded_inputs['fpga_packages']
            _validate_package_input_records(entries)
            expected = {entry['selection']['core_id']: entry for entry in entries}
        except (KeyError, TypeError, ValueError):
            raise ValueError('recorded package inputs are malformed') from None
        if len(expected) != len(entries) or set(expected) != set(package_ids) - set(recorded):
            raise ValueError('recorded package selection differs from the profile')
    for recipe in recipes:
        if action == "verify" and recipe.core_id in recorded:
            if optional_cores.require_all(env):
                raise ValueError(
                    f"optional core {recipe.core_id} is unavailable and FES_REQUIRE_ALL_CORES=1")
            unavailable.append(recorded[recipe.core_id])
            continue
        if action != "verify" and optional_cores.core_is_skipped(recipe, env, skip_ids):
            unavailable.append(optional_cores.unavailable_record(recipe.core_id, "skipped"))
            continue
        try:
            verify_args = {'expected_inputs': expected[recipe.core_id]} if recorded_inputs is not None else {}
            packages.append(resolve_package_for_action(
                revisions, output, env, action, recipe, **verify_args))
        except optional_cores.OptionalBuildFailure as error:
            if not recipe.optional or optional_cores.require_all(env):
                raise
            unavailable.append(optional_cores.failure_record(recipe.core_id, error))
    if not packages:
        raise ValueError("image resolved no core packages")
    prepare_video_selection(tuple(packages), Path(output) / "selected-video-parts")
    return tuple(packages), optional_cores.canonical_cores(unavailable)


def build_host_outputs(output, profile, revisions, host_fp, host_info, fogcast_make,
                       env, *, force=False, diagnostics=None):
    hit, reason = (False, "forced rebuild") if force else reuse_status(output, "host", host_fp)
    if diagnostics is not None:
        diagnostics.cache("host", "forced" if force else "hit" if hit else "miss", reason)
    if hit:
        print("Host: reusing verified output", flush=True)
    else:
        for target, name in (("build-fogcast", "fogcast"), ("build-fogcast-api", "fogcast-api")):
            variable = "FOGCAST_OUTPUT" if name == "fogcast" else "FOGCAST_API_OUTPUT"
            run_stage(diagnostics, "host subprocess", fogcast_make + [target,
                "FOGCAST_GOOS=" + profile["host_os"], "FOGCAST_GOARCH=" + profile["host_arch"],
                variable + "=" + str(output / name), "REVISION=" + revisions["FogCast"]], env=env)
        write_receipt(output, "host", host_fp, ["fogcast", "fogcast-api"],
                      os_name=profile["host_os"], arch=profile["host_arch"])
    publish_host_inputs(output, host_fp, host_info)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=["doctor", "build", "host", "image", "verify", "rebuild", "dev"])
    parser.add_argument('--board', default='de10-nano', choices=('de10-nano', 'de25-nano'))
    parser.add_argument('--profile', choices=('native-integration-dev', 'de25-nano'))
    parser.add_argument('--artifacts', type=Path,
                        help='explicit bootstrap artifact directory; required for image assembly')
    parser.add_argument('--kernel', type=Path, help='matching DE25 owner-kernel directory')
    parser.add_argument('--sdk', type=Path, help='DE25 owner compiler archive, pinned by its source lock')
    parser.add_argument('--de25-image', type=Path, help='verified managed DE25 image supplying the source-build SDK and base ABI')
    parser.add_argument('--output', type=Path, help='DE25 factory directory for image, source workspace for build/rebuild/dev; verify accepts either')
    args = parser.parse_args()
    expected_profile = 'de25-nano' if args.board == 'de25-nano' else 'native-integration-dev'
    args.profile = expected_profile if args.profile is None else args.profile
    if args.profile != expected_profile:
        raise ValueError('image profile differs from independently selected board')
    if args.board == 'de25-nano':
        if args.action in ('image', 'verify', 'build', 'rebuild', 'dev') and validate_image_passes() != 1:
            raise ValueError('DE25 factory production records one actual image-build pass')
        if args.action in ('image', 'verify'):
            if args.de25_image is not None:
                raise ValueError('--de25-image is a source-build SDK selection; image/verify use recorded artifacts')
            sys.path.insert(0, str(ROOT))
            from scripts import de25_appliance
            return de25_appliance.image_action(ROOT, args)
        if args.action in ('build', 'rebuild', 'dev'):
            if args.artifacts is not None:
                raise ValueError('DE25 source builds select committed sources and MENU, not --artifacts')
            if any(value is None for value in (args.kernel, args.sdk, args.de25_image)):
                raise ValueError('DE25 source builds require --kernel, --sdk and --de25-image')
            sys.path.insert(0, str(ROOT))
            # native_dev binds `build` to this script; import it before the owner-image
            # module, whose image builder load would otherwise shadow that name.
            from native_dev import build_de25_development
            from scripts import de25_owner_image
            de25_owner_image.kernel_matches_tree(Path(args.kernel), ROOT)
            return build_de25_development(ROOT, args)
    if any(value is not None for value in (args.kernel, args.sdk, args.output, args.de25_image)):
        raise ValueError('--kernel, --sdk and --output require explicitly selected DE25')
    artifacts = None
    if args.action == 'image' or args.artifacts:
        if not args.artifacts:
            raise ValueError('image assembly requires --artifacts; use make image '
                             'IMAGE_ARTIFACTS=/absolute/artifact-directory. '
                             'See docs/image-artifacts.md for export and explicit source builds.')
        if args.action not in ('image', 'verify'):
            raise ValueError('--artifacts is supported by image and verify only')
        import image_artifacts
        artifacts, artifact_packages = image_artifacts.load(args.artifacts)
    elif args.action == 'verify':
        prior = ROOT / 'out' / args.profile / 'inputs.json'
        if prior.is_file() and 'bootstrap_artifacts' in json.loads(prior.read_text()):
            raise ValueError('verify this assembled image with IMAGE_ARTIFACTS set to its input directory')
    image_passes = validate_image_passes()
    profile = tomllib.loads((ROOT / "profiles" / (args.profile + ".toml")).read_text())
    if args.action in ('host', 'dev', 'doctor'):
        revisions = validate(ROOT, profile, allow_development=True)
    else:
        revisions = validate(ROOT, profile)
    mode = native_image_mode(profile)
    package_ids = selected_packages(profile, args.profile, board=args.board)
    if not package_ids:
        raise ValueError('native integration image requires one selected format-2 package')
    if platform.system() != "Linux" or platform.machine() not in ("x86_64", "amd64"):
        raise ValueError("this initial image builder requires Linux amd64")
    container = os.environ.get("CONTAINER_RUNTIME", "docker")
    for tool in ("git", "make", "go"):
        if not shutil.which(tool):
            raise ValueError(f"required executable is missing: {tool}")
    env = build_environment()
    if env.get("FES_TARGET_IMAGE_SHARED_CACHE"):
        shared_root(IMAGE)
    with tempfile.TemporaryDirectory(prefix="fes-go-version-") as temporary:
        (Path(temporary) / "go.mod").write_text(git(ROOT / "sources/FogCast", "show",
            revisions["FogCast"] + ":go.mod") + "\n")
        toolchain = subprocess.check_output(["go", "version"], cwd=temporary,
                                            env=env, text=True).strip()
    if args.action != "host":
        if not shutil.which(container):
            raise ValueError(f"required container runtime is missing: {container}")
        run([container, "info", "--format", "{{.ServerVersion}}"])
    print(json.dumps({"sources": revisions, "go": toolchain, "profile": args.profile}, indent=2), flush=True)
    if args.action == "doctor":
        return
    output = ROOT / "out" / args.profile
    output.mkdir(parents=True, exist_ok=True)
    # Serialize this workspace only; do not share the child's default output volume.
    with locked_diagnostics(ROOT, output, args.action) as (lock, diagnostics):
        with diagnostics.measure("source staging"):
            fogcast = source_checkout("FogCast", revisions["FogCast"], "-" + args.profile,
                                      ("build/native-runtime.inputs.lock.toml",))
            if profile.get("check_packages"):
                from consistency import check
                selected = {name: source_checkout(name, revision)
                            for name, revision in revisions.items() if name != "FogCast"}
                check(ROOT, dict(selected, FogCast=fogcast))
        lock_path = fogcast / "build/native-runtime.inputs.lock.toml"
        lock_path.parent.mkdir(parents=True, exist_ok=True)
        lock_path.write_text(selected_runtime_lock(
            (IMAGE / "build/native-inputs.toml").read_text(),
            artifacts["provenance"]["runtime"] if artifacts else revisions["libmister-runtime"]))
        fp, info = build_fingerprint(revisions, profile, toolchain)
        host_fp, host_info = host_fingerprint(revisions, profile, toolchain)
        fp, info = bootstrap_fingerprint(fp, info, artifacts)
        packages = ()
        unavailable = ()
        image_fp, image_info = fp, info
        if package_ids and args.action in ("build", "image", "verify", "rebuild", "dev"):
            if artifacts:
                packages = artifact_packages
            else:
                verify_args = {}
                if args.action == 'verify':
                    verify_args['recorded_inputs'] = recorded_verification_inputs(output)
                packages, unavailable = resolve_packages_for_action(
                    revisions, output, env, args.action, package_ids, **verify_args)
            image_fp, image_info = image_fingerprint(fp, info, packages, unavailable)
            if unavailable:
                optional_cores.warn(unavailable)
        env["TARGET_IMAGE_CONTAINER_RUNTIME"] = container
        env["TARGET_IMAGE_OUTPUT_VOLUME"] = output_volume(ROOT, args.profile)
        env["FOGCAST_DIR"] = str(fogcast)
        env["FES_IMAGE_PASSES"] = str(image_passes)
        # The host has a small /tmp tmpfs; Go temporary files belong in out/.
        temp = ROOT / "out/tmp"
        temp.mkdir(exist_ok=True)
        env["GOTMPDIR"] = str(temp)
        fogcast_make = ["make", "-C", fogcast, "CONTAINER_RUNTIME=" + container, "VERSION=" + profile["version"]]
        image_make = ["make", "-C", IMAGE, "FOGCAST_DIR=" + str(fogcast),
                      "CONTAINER_RUNTIME=" + container,
                      "NATIVE_RUNTIME_MODE=" + mode,
                      "IMAGE_PASSES=" + str(image_passes)]
        if args.action == "dev":
            from native_dev import build_development
            runtime = source_checkout("libmister-runtime", revisions["libmister-runtime"])
            build_development(ROOT, IMAGE, fogcast, runtime, args.profile, profile, image_info,
                              image_fp, env, fogcast_make, image_make, packages=packages,
                              unavailable=unavailable, diagnostics=diagnostics)
            return
        if args.action in ("build", "host", "rebuild"):
            build_host_outputs(output, profile, revisions, host_fp, host_info, fogcast_make,
                               env, force=args.action == "rebuild", diagnostics=diagnostics)
        unavailable_manifest = None
        if args.action in ("build", "image", "rebuild", "verify"):
            unavailable_manifest = unavailable_manifest_for_action(output, args.action, unavailable)
        package_args = package_arguments(packages, unavailable_manifest)
        if args.action in ("build", "image", "rebuild"):
            image_hit, image_reason = (False, "forced rebuild") if (args.action == "rebuild" or env.get("TOOLCHAIN_REBUILD") == "1") else reuse_status(
                output, "image", image_fp)
            if image_hit:
                if reason := image_pass_cache_reason(output, os.environ.get("IMAGE_PASSES", "1")):
                    image_hit, image_reason = False, reason
            if image_hit:
                prior = dict(line.split("=", 1) for line in (output / "reproducibility.txt").read_text().splitlines())
                if (prior.get("shared_cache") == "1") != bool(env.get("FES_TARGET_IMAGE_SHARED_CACHE")):
                    image_hit, image_reason = False, "shared cache mode changed"
            if image_hit:
                diagnostics.cache("image", "hit", image_reason)
                print("Image: reusing verified output", flush=True)
                verify_package_only_outputs(output, packages, unavailable)
            else:
                diagnostics.cache("image", "forced" if args.action == "rebuild" else "miss", image_reason)
                runtime = None if artifacts else source_checkout("libmister-runtime", revisions["libmister-runtime"])
                source_lock = tomllib.loads((IMAGE / "build/target-image.sources.lock.toml").read_text())
                base = source_lock["container"]
                ref = base["image"] + "@" + base["digest"]
                present = subprocess.run([container, "image", "inspect", ref], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
                if present.returncode:
                    run_stage(diagnostics, "image subprocess", [container, "pull", "--platform", base["platform"], ref], env=env)
                if artifacts:
                    # These are assembly validators, not target software producers.
                    run_stage(diagnostics, "image subprocess", fogcast_make + ["build-fes-kit-bundle-container"], env=env)
                    staged, _ = image_artifacts.stage(args.artifacts, fogcast, revision=revisions["FogCast"])
                    if staged != artifacts:
                        raise ValueError('bootstrap artifacts changed before staging')
                    env['FES_PREBUILT_RUNTIME_SHA256'] = artifacts['binaries']['mister-runtime']
                    # The pairing agent is base-image software, not a staged bundle binary.
                    platform.build_bluetooth(ROOT, fogcast, env)
                else:
                    run_stage(diagnostics, "image subprocess", fogcast_make + ["build-agent", "build-fogcast-kit"], env=env)
                    platform.build_kit_software(ROOT, fogcast, env)
                run_stage(diagnostics, "image subprocess", image_make + ["build-target-image-lock-container"], env=env)
                fetch_env = dict(env)
                fetch_env.update(dict(argument.split("=", 1) for argument in package_args))
                with target_image_source_cache_lock(IMAGE):
                    run_stage(diagnostics, "image subprocess", [IMAGE / "scripts/target-image-container.sh", "fetch",
                         "/work/scripts/fetch-target-image-sources.sh"], env=fetch_env)
                run_stage(diagnostics, "image subprocess", image_make + ["target-image-native",
                    "LIBMISTER_RUNTIME_DIR=" + (str(runtime) if runtime else ""), *package_args], env=env)
                # Verification reads the runtime commit from the image/lock; no source mount required.
                verify_env = dict(env, NATIVE_RUNTIME_MODE=mode,
                                  **dict(argument.split("=", 1) for argument in package_args))
                run_stage(diagnostics, "image subprocess", image_make + ["target-image-native-verify"],
                    env=verify_env)
                built = IMAGE / "build/output/target-image/native-dev"
                names = ["linux.img", "linux-sources.tar", "reproducibility.txt", "manifest.tsv", "library-report.tsv"]
                (output / "SINGLE-PASS-SCRATCH.txt").unlink(missing_ok=True)
                for name in names:
                    publish_file(built / name, output / name)
                built_selections = {
                    recipe_for(package["inputs"]["selection"]["core_id"]).selection_filename:
                    built / recipe_for(package["inputs"]["selection"]["core_id"]).selection_filename
                    for package in packages}
                if video_output_names(packages):
                    built_selections[_VIDEO_SELECTION] = built / _VIDEO_SELECTION
                names.extend(publish_package_state(
                    packages, built_selections if packages else None, output))
                remove_stale_parent_outputs(output)
                verify_package_only_outputs(output, packages, unavailable)
                publish_action_inputs(output, args.action, image_info)
                names.append("inputs.json")
                if unavailable_manifest is not None:
                    names.append(optional_cores.MANIFEST_NAME)
                write_receipt(output, "image", image_fp, names)
        if args.action == "verify":
            host_hit, host_reason = reuse_status(output, "host", host_fp)
            image_hit, image_reason = reuse_status(output, "image", image_fp)
            diagnostics.cache("verify host", "hit" if host_hit else "miss", host_reason)
            diagnostics.cache("verify image", "hit" if image_hit else "miss", image_reason)
            if not host_hit or not image_hit:
                raise ValueError("build outputs are missing, changed, or stale; run make build")
            if reason := image_pass_cache_reason(output, str(image_passes)):
                raise ValueError(reason)
            verify_package_only_outputs(output, packages, unavailable)
            built = IMAGE / "build/output/target-image/native-dev/linux.img"
            if not built.is_file() or digest(built) != digest(output / "linux.img"):
                raise ValueError("child image differs from published image; run make rebuild")
            run_stage(diagnostics, "verification subprocess", image_make + ["target-image-native-verify"],
                    env=dict(env, NATIVE_RUNTIME_MODE=mode,
                             **dict(argument.split("=", 1) for argument in package_args)))
            run_stage(diagnostics, "verification subprocess", image_make + ["target-image-native-qemu-smoke"],
                env=dict(env, NATIVE_RUNTIME_MODE=mode,
                         **dict(argument.split("=", 1) for argument in package_args)))
            shutil.copy2(IMAGE / "build/output/target-image/native-dev/qemu-smoke.log", output / "qemu-smoke.log")
            actual = digest(output / "linux.img")
            evidence = dict(line.split("=", 1) for line in (output / "reproducibility.txt").read_text().splitlines())
            validate_shared_cache_evidence(evidence)
            passes = validate_image_passes(evidence.get("image_passes", "2"))
            if passes != image_passes:
                raise ValueError("image pass count differs from requested verification")
            if evidence.get("run_1_sha256") != actual or (passes == 2 and evidence.get("run_2_sha256") != actual):
                raise ValueError("image does not match recorded build passes")
            if (evidence.get("toolchain_key") != toolchain_key(IMAGE) or
                    re.fullmatch(r"[0-9a-f]{64}", evidence.get("toolchain_sha256", "")) is None):
                raise ValueError("image toolchain evidence is missing or stale")
            baseline = profile.get("baseline_image_sha256")
            matches = None if baseline is None else actual == baseline
            result = verification_record(output, actual, matches, passes)
            (output / "verification.json").write_text(json.dumps(result, indent=2, sort_keys=True) + "\n")
            print(f"Image passes={passes}; structural and QEMU packaging checks passed.", flush=True)
            print(f"Baseline image hash match: {matches} (see README provenance note)", flush=True)
        if unavailable and args.action in ("build", "image", "verify", "rebuild"):
            optional_cores.warn(unavailable)
if __name__ == "__main__":
    try:
        main()
    except (ValueError, OSError, subprocess.CalledProcessError) as error:
        print(f"fes: {error}", file=sys.stderr)
        sys.exit(1)
