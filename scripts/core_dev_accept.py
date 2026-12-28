#!/usr/bin/env python3
"""Run existing isolated acceptance using a frozen core-dev candidate.

All other options are those of package_acceptance_isolated.py. Explicit platform
identities, exclusive kit use and --execute remain required.
"""
import argparse
import hashlib
import json
import os
from pathlib import Path, PurePosixPath
import re
import stat
import sys
import tomllib
import tarfile
from urllib.parse import urlsplit

from core_dev import snapshot
import package_acceptance_isolated as isolated

OWNED = frozenset({"--archive", "--expected-archive-sha256", "--expected-package-id",
                   "--expected-core-id", "--library-media", "--expected-media-sha256",
                   "--video-parts", "--expected-video-parts-sha256"})


def _object(value, required, optional=()):
    if not isinstance(value, dict) or not required <= value.keys() or value.keys() - required - set(optional):
        raise ValueError("invalid prepared receipt fields")
    return value


def _file(root, record, name, maximum, *, fixed=None):
    if not isinstance(record, dict):
        raise ValueError(f"invalid {name} record")
    path = record.get("path")
    if (not isinstance(path, str) or not re.fullmatch(r"[a-zA-Z0-9_.-]+", path)
            or path in (".", "..") or (fixed is not None and path != fixed)):
        raise ValueError(f"invalid {name} filename")
    digest = record.get("sha256")
    if not isinstance(digest, str) or not re.fullmatch(r"[0-9a-f]{64}", digest):
        raise ValueError(f"invalid {name} digest")
    observed = snapshot(root / path, limit=maximum, expected=digest)
    if "size" in record and (type(record["size"]) is not int or record["size"] != observed["size"]):
        raise ValueError(f"invalid {name} size")
    return str(root / path)


def source_selection(root, record, sources, selected, package, payload):
    record = _object(record, {"path", "sha256"})
    expected_name = Path(selected["path"]).with_suffix(".provenance.json").name
    filename = _file(root, record, "source selection", 65536, fixed=expected_name)
    fd = os.open(filename, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    with os.fdopen(fd, "rb") as stream:
        if not stat.S_ISREG(os.fstat(stream.fileno()).st_mode):
            raise ValueError("source selection must be regular")
        raw = stream.read(65537)
    if not raw or len(raw) > 65536 or hashlib.sha256(raw).hexdigest() != record["sha256"]:
        raise ValueError("source selection changed while reading")
    value = _object(json.loads(raw), {
        "format", "selected_repository", "selected_revision", "selected_source_path",
        "original_repository", "original_revision", "original_source_path",
        "functional_inputs_sha256", "original_record_sha256", "selected_record_sha256",
        "package_id", "core_rbf_sha256"}, {
        "identity_policy", "design_id", "built_toolchain_id", "built_record_id", "built_with",
        "built_pins", "selected_pins", "built_toolchain_inputs", "selected_toolchain_inputs",
        "toolchain_update_available", "pc386_evidence_sha256",
        "pc386_evidence_drift", "pc386_fresh_lockstep_sha256"})
    design_fields = {"identity_policy", "design_id", "built_toolchain_id", "built_record_id", "built_with",
                     "built_pins", "selected_pins", "built_toolchain_inputs", "selected_toolchain_inputs",
                     "toolchain_update_available"}
    present = design_fields & value.keys()
    if present:
        if present != design_fields or value["identity_policy"] not in ("design-v1", "design-v2"):
            raise ValueError("invalid design-identity source selection")
        if (not isinstance(value["design_id"], str) or not re.fullmatch(r"[0-9a-f]{32}", value["design_id"])
                or any(not isinstance(value[k], str) or not re.fullmatch(r"[0-9a-f]{64}", value[k])
                       for k in ("built_toolchain_id", "built_record_id"))
                or type(value["toolchain_update_available"]) is not bool
                or any(not isinstance(value[k], dict) for k in
                       ("built_with", "built_pins", "selected_pins", "built_toolchain_inputs", "selected_toolchain_inputs"))):
            raise ValueError("invalid design-identity source selection fields")
    if "pc386_evidence_sha256" in value:
        if not present or not isinstance(value["pc386_evidence_sha256"], str) or not re.fullmatch(
                r"[0-9a-f]{64}", value["pc386_evidence_sha256"]):
            raise ValueError("invalid pc386 evidence digest")
    # A pc386 package reused after an evidence-only change names the changed
    # evidence and its fresh lockstep record (#1984 S3). Only a design-v2
    # record can keep its design ID across an evidence change.
    fresh = {"pc386_evidence_drift", "pc386_fresh_lockstep_sha256"} & value.keys()
    if fresh:
        drift = value.get("pc386_evidence_drift")
        if (len(fresh) != 2 or "pc386_evidence_sha256" not in value
                or value["identity_policy"] != "design-v2"
                or not isinstance(value["pc386_fresh_lockstep_sha256"], str)
                or not re.fullmatch(r"[0-9a-f]{64}", value["pc386_fresh_lockstep_sha256"])
                or not isinstance(drift, list) or not drift or drift != sorted(set(drift))
                or any(not isinstance(path, str) or not path or PurePosixPath(path).is_absolute()
                       or PurePosixPath(path).as_posix() != path
                       or any(part in ("", ".", "..") for part in path.split("/")) for path in drift)):
            raise ValueError("invalid pc386 fresh lockstep reuse")
    if type(value["format"]) is not int or value["format"] != 1:
        raise ValueError("unsupported source selection format")
    for prefix in ("selected", "original"):
        revision = value[prefix + "_revision"]
        if not isinstance(revision, str) or not re.fullmatch(r"[0-9a-f]{40}", revision):
            raise ValueError("invalid source selection revision")
        repository = value[prefix + "_repository"]
        if not isinstance(repository, str) or not repository or any(ord(c) <= 32 or ord(c) >= 127 for c in repository):
            raise ValueError("invalid source selection repository")
        if any(char in repository for char in '\\<>"{}|^`'):
            raise ValueError("invalid source selection repository")
        url = urlsplit(repository)
        _ = url.port  # Reject malformed or out-of-range port authorities.
        if (url.scheme != "https" or not url.hostname or url.username is not None or
                url.password is not None or re.search(r"%(?![0-9a-fA-F]{2})", repository)):
            raise ValueError("invalid source selection repository")
        path = value[prefix + "_source_path"]
        if (not isinstance(path, str) or not path or "\\" in path or
                any(ord(c) < 32 or ord(c) == 127 for c in path) or
                (path != "." and (PurePosixPath(path).is_absolute() or
                 PurePosixPath(path).as_posix() != path or
                 any(part in ("", ".", "..") for part in path.split("/"))))):
            raise ValueError("invalid source selection path")
    for key in ("functional_inputs_sha256", "original_record_sha256", "selected_record_sha256", "package_id", "core_rbf_sha256"):
        if not isinstance(value[key], str) or not re.fullmatch(r"[0-9a-f]{64}", value[key]):
            raise ValueError("invalid source selection digest")
    if (value["selected_revision"] != sources["misteross"] or
            value["original_revision"] != selected["misteross_revision"] or
            value["package_id"] != package or value["core_rbf_sha256"] != payload):
        raise ValueError("source selection differs from prepared identity")
    return value


def _archive_board(archive_path):
    """Return the target board declared in a tar archive's manifest, if readable."""
    from recipes import BOARDS
    try:
        if not tarfile.is_tarfile(archive_path):
            return None
        with tarfile.open(archive_path, "r:") as package_archive:
            member = package_archive.getmember("manifest.toml")
            if not member.isfile() or not 0 < member.size <= 65536:
                return None
            with package_archive.extractfile(member) as stream:
                descriptor = tomllib.loads(stream.read(65537).decode("utf-8"))
    except (tarfile.TarError, KeyError, OSError, UnicodeDecodeError, tomllib.TOMLDecodeError):
        return None
    target = descriptor.get("target")
    if not isinstance(target, dict):
        return None
    platform = target.get("platform")
    if not isinstance(platform, str):
        return None
    board = platform.replace("_", "-")
    return board if board in BOARDS else None


def _native_candidate(descriptor, core, board, native, assembled):
    """Match a family repository's package to the kit request, without its recipe."""
    from cores import NATIVE_REPOSITORY
    source, build = descriptor.get("source"), descriptor.get("build")
    declared, target = descriptor.get("core"), descriptor.get("target")
    if (not isinstance(native, dict) or native.get("assembled") != assembled
            or not isinstance(native.get("repo"), str)
            or not re.fullmatch(re.escape(NATIVE_REPOSITORY.format(family="")) + r"[a-z0-9][a-z0-9-]*", native["repo"])
            or not all(isinstance(native.get(k), str) and re.fullmatch(r"[a-f0-9]{40}", native[k])
                       for k in ("commit", "fes_ref"))
            or not isinstance(declared, dict) or declared.get("id") != core
            or not isinstance(target, dict) or target.get("platform") != board.replace("-", "_")
            or (core == "fes.nds" and target.get("programming_profile") != "de25-linux-computer-v1")
            or not isinstance(build, dict)
            or build.get("repository") != native["repo"] or build.get("revision") != assembled):
        raise ValueError("package differs from the native pin or assembled tree")
    # Only some producers write [source]. The DS kit smoke fetches its guest from there.
    if source is None and core != "fes.nds":
        return
    if (not isinstance(source, dict) or source.get("repository") != native["repo"]
            or source.get("revision") != native["commit"]):
        raise ValueError("package source differs from the native pin")


def candidate_arguments(receipt_path, provenance=None, *, board=None, native=None):
    path = Path(receipt_path).absolute()
    fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    with os.fdopen(fd, "rb") as stream:
        if not stat.S_ISREG(os.fstat(stream.fileno()).st_mode):
            raise ValueError("prepared receipt must be a regular file")
        raw = stream.read(65537)
    if not raw or len(raw) > 65536:
        raise ValueError("prepared receipt exceeds its size bound")
    data = _object(json.loads(raw),
                   {"format", "core_id", "package_id", "archive", "sources", "selection"},
                   {"library_media", "source_selection", "video_parts"})
    if type(data["format"]) is not int or data["format"] not in (1, 2):
        raise ValueError("unsupported prepared receipt format")
    if (data["format"] == 2) != ("source_selection" in data):
        raise ValueError("prepared format and source selection disagree")
    core = isolated._require_core_id(data["core_id"])
    package = isolated._require_package_id(data["package_id"], "prepared package ID")
    sources = _object(data["sources"], {"FogCast", "libmister-runtime", "misteross", "mister-packages"})
    if any(not isinstance(v, str) or not re.fullmatch(r"[0-9a-f]{40}", v) for v in sources.values()):
        raise ValueError("invalid prepared source revisions")
    archive = _object(data["archive"], {"path", "sha256", "size"})
    archive_path = _file(path.parent, archive, "archive", 65 * 1024 * 1024, fixed="core.fcore")
    # The producer runs in the assembled tree. Qualification, the kit worker
    # and catalog run from FES, where a native family's recipes do not exist.
    if native is not None and data["format"] != 2:
        raise ValueError("a native package requires a source-bound preparation")
    if data['format'] == 2:
        from recipes import DEFAULT_BOARD, recipe_for
        archive_board = _archive_board(archive_path)
        if board is not None:
            if archive_board is not None and archive_board != board:
                raise ValueError("prepared archive target differs from selected board")
            selected_board = board
        else:
            selected_board = archive_board or DEFAULT_BOARD
        if native is not None or recipe_for(core, board=selected_board).video_profiles:
            try:
                with tarfile.open(archive_path, 'r:') as package_archive:
                    member = package_archive.getmember('manifest.toml')
                    if not member.isfile() or not 0 < member.size <= 65536:
                        raise ValueError('invalid prepared package manifest')
                    with package_archive.extractfile(member) as stream:
                        descriptor = tomllib.loads(stream.read(65537).decode('utf-8'))
                if native is not None:
                    _native_candidate(descriptor, core, selected_board, native, sources["misteross"])
                from factory_video_parts import video_shell_profile
                marked = video_shell_profile(descriptor) is not None
            except (tarfile.TarError, KeyError, OSError, UnicodeDecodeError) as error:
                raise ValueError('invalid prepared package archive') from error
            if marked and 'video_parts' not in data:
                raise ValueError('prepared factory video shell requires its selected parts inventory')
            if not marked and 'video_parts' in data:
                raise ValueError('prepared video parts require an exact factory video shell profile')
    selection = _object(data["selection"], {"path", "sha256", "manifest_sha256", "payload_sha256"})
    for key in ("manifest_sha256", "payload_sha256"):
        if not isinstance(selection[key], str) or not re.fullmatch(r"[0-9a-f]{64}", selection[key]):
            raise ValueError(f"invalid prepared {key}")
    selection_path = _file(path.parent, selection, "selection", 65536)
    selected = tomllib.loads(Path(selection_path).read_text())
    if (selected.get("format") != 2 or selected.get("kind") != "core-package"
            or selected.get("core_id") != core or selected.get("package_id") != package
            or (data["format"] == 1 and selected.get("misteross_revision") != sources["misteross"])
            or selected.get("mister_packages_revision") != sources["mister-packages"]
            or selected.get("payload_sha256") != selection["payload_sha256"]):
        raise ValueError("prepared selection differs from receipt")
    if data["format"] == 2:
        bound = source_selection(path.parent, data["source_selection"], sources,
                                 {**selected, "path": selection["path"]}, package, selection["payload_sha256"])
        if native is not None and (bound["selected_repository"] != native["repo"] or
                                   bound["original_repository"] != native["repo"] or
                                   bound["original_revision"] != native["assembled"]):
            raise ValueError("source selection differs from the native assembly")
    if 'video_parts' in data:
        if data['format'] != 2:
            raise ValueError('video parts require a source-bound preparation')
        from factory_video_parts import read_index
        record = _object(data['video_parts'], {'path', 'sha256', 'size'})
        filename = _file(path.parent, record, 'video parts selection', 65536,
                         fixed='fes-core-video-parts.json')
        inventory = read_index(path.parent / 'core-video-parts')
        if (Path(filename).read_bytes() != (path.parent / 'core-video-parts/index.json').read_bytes()
                or len(inventory['packages']) != 1 or inventory['packages'][0]['package_id'] != package):
            raise ValueError('prepared video parts differ from selected package')
    result = ["--archive", archive_path, "--expected-archive-sha256", archive["sha256"],
              "--expected-package-id", package, "--expected-core-id", core]
    if 'video_parts' in data:
        result += ["--video-parts", str(path.parent / "core-video-parts"),
                   "--expected-video-parts-sha256", data['video_parts']['sha256']]
    if "library_media" in data:
        media = _object(data["library_media"], {"path", "sha256", "size"})
        media_path = _file(path.parent, media, "media", 32 * 1024 * 1024, fixed="media.bin")
        result += ["--library-media", media_path, "--expected-media-sha256", media["sha256"]]
    if provenance is not None:
        provenance.update(format=1, prepared_sha256=hashlib.sha256(raw).hexdigest(),
                          core_id=core, package_id=package,
                          archive_sha256=archive["sha256"])
        if data["format"] == 2:
            provenance["source_selection_sha256"] = data["source_selection"]["sha256"]
        if 'video_parts' in data:
            provenance['video_parts'] = inventory['packages'][0]['parts']
    return result


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False,
                                     epilog="Use package_acceptance_isolated.py --help for platform options.")
    parser.add_argument("--prepared", required=True, help="exact prepared.json from core-dev")
    args, remainder = parser.parse_known_args(argv)
    try:
        if any(arg.split("=", 1)[0] in OWNED for arg in remainder):
            raise ValueError("candidate identity options cannot be overridden")
        # Parse all downstream options before any host/container operation. Disable
        # abbreviations so --arch cannot bypass the candidate identity prohibition.
        provenance = {}
        forwarded = candidate_arguments(args.prepared, provenance) + remainder
        downstream = isolated.parser()
        downstream.allow_abbrev = False
        options = downstream.parse_args(forwarded)
        result = isolated.main(forwarded)
        if result == 0:
            # Add a link to the exact preparation document without rewriting the
            # existing runner's lifecycle receipt or claiming source re-attestation.
            with (Path(options.evidence_dir) / "preparation.json").open("x") as record:
                json.dump(provenance, record, sort_keys=True, indent=2)
                record.write("\n")
        return result
    except (ValueError, OSError, isolated.AcceptanceError) as error:
        print(f"core-dev acceptance: {error}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
