#!/usr/bin/env python3
"""Qualify a single frozen main checkout and publish exact release selections."""
import argparse
from concurrent.futures import FIRST_COMPLETED, ThreadPoolExecutor, wait
from dataclasses import dataclass
import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import shlex
import shutil
import subprocess
import sys
import tarfile
import tempfile
import time
import tomllib

import bundle
import core_dev
import core_ownership
import cores
import native_core
from core_dev_accept import candidate_arguments
import recipes
try:
    from kit_types import DE10, DE25, kit_matches
except ImportError:  # loaded as scripts.nightly_qualification
    from scripts.kit_types import DE10, DE25, kit_matches


ROOT = Path(__file__).resolve().parents[1]

HIL_WORKER_PATH = "scripts/powerboat/nightly-kit-worker.py"
DE10_SMOKE_ADAPTER_PATH = "scripts/powerboat/nightly-de10-smoke.py"
DE10_PC386_CHECK_PATH = "scripts/powerboat/nightly-pc386-smoke.py"
DE10_PC386_CHECK_INPUTS = (
    "scripts/de25_pc386_smoke.py", "scripts/de25_conformance.py", "scripts/de25_boot_screen.py",
    "scripts/pcxt_game_audio_capture.py", "scripts/de25_quake_benchmark.py",
)
PCXT_PROGRAM_INPUTS = (
    "scripts/powerboat/nightly-pcxt-dos-smoke.py", "scripts/pcxt_dos_hil_acceptance.py",
    "scripts/de25_conformance.py", "scripts/de25_boot_screen.py", "scripts/pcxt_game_audio_capture.py",
)
DE25_SMOKE_ADAPTER_PATH = "scripts/powerboat/nightly-de25-smoke.py"
DE25_WATCH_PATH = "scripts/powerboat/hil-de25-watch.sh"
DE25_CORE_PATH = "scripts/powerboat/hil-de25-core.sh"
DE25_MENU_SMOKE_PATH = "scripts/powerboat/hil-de25-menu.py"
DE25_NDS_SMOKE_INPUTS = ("scripts/de25_nds_fixture.py", "scripts/powerboat/de25_nds_smoke/main.go",
                         "scripts/powerboat/de25_nds_smoke/buttons.S")
DE25_ARCADE_SMOKE_INPUTS = ("scripts/powerboat/de25_hil_games.py",
                            "scripts/powerboat/de25_arcade_fixtures.py", "config/de25-hil-games.toml")
# What the DE25 smoke runs from the policy checkout for every core. A change here
# doesn't re-test qualified packages, but a package that still needs its kit test
# gets the newest (policy_revision).
DE25_SHARED_SMOKE_INPUTS = (
    "scripts/de25_conformance.py", "config/de25-conformance.json", "scripts/de25_boot_screen.py",
    "scripts/pcxt_game_audio_capture.py", "scripts/powerboat/de25_hil_games.py", "config/de25-hil-games.toml",
)
DE25_RUSHN_SMOKE_INPUTS = ("scripts/powerboat/de25_hil_games.py", "config/de25-hil-games.toml")
MENU_SMOKE_ADAPTER_PATH = "scripts/powerboat/nightly-menu-smoke.py"
ADMISSION_WORKER_PATH = "scripts/powerboat/nightly-release-admit.py"
ADMISSION_POLICY_PATHS = (
    "scripts/nightly_qualification.py",
    "scripts/image_artifacts.py",
    "image/scripts/kit-software.py",
    "scripts/core_catalog.py",
    "scripts/core_dev.py",
    "scripts/core_dev_accept.py",
    "scripts/factory_video_parts.py",
    "scripts/recipes.py",
    "sources/misteross/scripts/core_package.py",
    "sources/misteross/boards/de25nano/package/core_package.py",
    "config/core-library.toml",
    "config/de10-zx81-release.toml",
)


def encoded(value):
    return (json.dumps(value, sort_keys=True, separators=(",", ":")) + "\n").encode()


def digest(data):
    return hashlib.sha256(data).hexdigest()


def read(path):
    return json.loads(path.read_bytes())


def write(path, data):
    """Replace only after the complete file is on disk, including across a crash."""
    with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as stream:
        name = Path(stream.name)
        try:
            stream.write(data)
            stream.flush()
            os.fsync(stream.fileno())
            name.replace(path)
            sync_directory(path.parent)
        finally:
            name.unlink(missing_ok=True)


def sync_directory(path):
    fd = os.open(path, os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def git(*args):
    return subprocess.check_output(["git", "-C", ROOT, *args], text=True).strip()


def hex_digest(value):
    if not isinstance(value, str) or not re.fullmatch("[0-9a-f]{64}", value):
        raise ValueError("expected a SHA-256 identity")
    return value


def source_identities(paths):
    return {path: digest((ROOT / path).read_bytes()) for path in sorted(paths)}


def validate_release(release, registry):
    if set(release) != {"board", "software_sha256", "cores"}:
        raise ValueError("release needs board, software_sha256 and ordered cores")
    hex_digest(release["software_sha256"])
    cores = release["cores"]
    if not isinstance(cores, list) or "fes.menu" not in cores or len(cores) != len(set(cores)):
        raise ValueError("release needs distinct cores including board MENU")
    for core in cores:
        if core not in registry.get(release["board"], {}):
            raise ValueError(f"release names {core}, which has no {release['board']} recipe")


# Native core families pinned in config/cores.toml (ADR 0013) build in the tree
# scripts/native_core.py assembles from the family commit and the fes_ref it
# names, with that tree's own producer tooling. Kit software, the kit gate and
# the release stay at the nightly main.
ASSEMBLIES = "assemblies"


def assembled_tree(store, native):
    """The assembled tree for a pinned family, made once per family commit and kept."""
    slot = digest(encoded([native.repo, native.commit]))
    tree, record_path = store / ASSEMBLIES / slot, store / ASSEMBLIES / (slot + ".json")
    if not tree.is_dir():
        with tempfile.TemporaryDirectory(dir=store / ASSEMBLIES) as tmp:
            record = native_core.assemble(ROOT, native.repo, native.commit, Path(tmp) / "tree")
            if record["family"] != native.family:
                raise ValueError(f"{native.repo} declares family {record['family']!r}, not {native.family!r}")
            write(record_path, encoded(record))
            (Path(tmp) / "tree").rename(tree)
            sync_directory(tree.parent)
    record = read(record_path)
    head = subprocess.check_output(["git", "-C", tree, "rev-parse", "HEAD"], text=True).strip()
    dirty = subprocess.check_output(["git", "-C", tree, "status", "--porcelain", "--untracked-files=all"], text=True)
    if (head, record["repository"], record["commit"]) != (record["assembled_commit"], native.repo, native.commit) or dirty:
        raise ValueError(f"assembled tree for {native.family} changed since assembly: {tree}")
    return tree, record


def native_recipes(tree, board):
    """A board's recipes in an assembled tree, read from that tree's registry."""
    return recipes.load_recipes(tree / recipes.REGISTRY_PATH.relative_to(ROOT), board=board,
                                cores_path=None, fes_root=tree)


def native_cells(store, sha, registry, pinned=None):
    """Add each pinned family's recipes to registry; return {board/core: native} and family errors.

    native is the request's record of where the cell is built from (repo,
    commit, fes_ref, assembled) plus the tree and the family's simulations.
    """
    cells, errors = {}, {}
    for family in (cores.natives() if pinned is None else pinned):
        try:
            tree, record = assembled_tree(store, family)
            if not is_ancestor(record["fes_ref"], sha):
                raise ValueError(f"fes_ref {record['fes_ref']} is not on the nightly main")
            contract = cores.core_family.load(
                tree / native_core.MISTEROSS / f"cores/fes-{family.family}/fes/core.toml")
            native = dict(repo=family.repo, commit=family.commit, fes_ref=record["fes_ref"],
                          assembled=record["assembled_commit"])
            found = {}
            for board in recipes.BOARDS:
                for core, recipe in native_recipes(tree, board).items():
                    if core not in contract["cores"]:
                        continue
                    if core in registry[board]:
                        raise ValueError(f"{core} is also built from fes main")
                    if recipe.hil_check and not (ROOT / recipe.hil_check).is_file():
                        raise ValueError(f"{core}: fes main has no HIL check {recipe.hil_check}")
                    found[board + "/" + core] = (board, core, recipe)
            for name, (board, core, recipe) in found.items():
                registry[board][core] = recipe
                cells[name] = dict(native, tree=tree, simulations=tuple(sorted(contract["simulations"])))
        except (ValueError, OSError, subprocess.SubprocessError) as error:
            errors[family.family] = str(error)
    return cells, errors


def held_cells(state, family_errors):
    """Cells of families that could not be assembled tonight: they keep their qualified objects."""
    repos = {cores.NATIVE_REPOSITORY.format(family=family) for family in family_errors}
    return {name for name, cell in state["cells"].items() if cell.get("native", {}).get("repo") in repos}


def request_native(native):
    """The part of a native cell's build location that binds its kit request."""
    return {key: native[key] for key in ("repo", "commit", "fes_ref", "assembled")}


class AwaitingEvidence(ValueError):
    pass


class NeedsImage(Exception):
    """The kit image cannot test this package; the cell is skipped, never qualified."""


class IncompatibleSelection(ValueError):
    pass


class NoCompatibleSet(ValueError):
    pass


def record_verdict(store, verdict_path, evidence_path):
    """Import a trusted worker's verdict together with its retained evidence."""
    verdict = read(verdict_path)
    binding = hex_digest(verdict["request_sha256"])
    request = read(store / "requests" / binding)["request"]
    if digest(encoded(request)) != binding:
        raise ValueError("damaged qualification request")
    if verdict.get("verdict") not in ("PASS", "FAIL", "INCOMPATIBLE"):
        raise ValueError("invalid worker verdict")
    identity = hex_digest(verdict["evidence_sha256"])
    with tempfile.TemporaryDirectory(dir=store / "evidence") as tmp:
        copy = Path(tmp) / identity
        core_dev.snapshot(evidence_path, copy, expected=identity)
        with copy.open("rb") as stream:
            os.fsync(stream.fileno())
        copy.replace(store / "evidence" / identity)
        sync_directory(store / "evidence")
    write(store / "verdicts" / binding, encoded(verdict))


def verify_evidence(store, receipt):
    evidence = store / "evidence" / hex_digest(receipt.get("evidence_sha256"))
    core_dev.snapshot(evidence, expected=evidence.name)


# The kit worker's 8 h queue wait, then a kit run.
GATE_SECONDS = 12 * 3600


# The nightly job is killed after 24 h. Stop waiting for kits before that, so
# releases are still published, and start no build that could run past it.
BATCH_SECONDS = 22 * 3600
LAST_BUILD_SECONDS = BATCH_SECONDS - 2 * 3600
# Kit tests in flight per board. de25_pool shares its two kits by queue; DE10
# cells look for a free kit themselves, so they go one at a time.
KIT_TESTS = {"de10-nano": 1, "de25-nano": 2}
# Builds at once on each board. DE10 builds share this checkout, so they take
# turns. Each DE25 build has its own checkout on whichever local Quartus host
# has a free Pro slot. The two hosts have three, so pull requests keep one.
BUILDS = {"de10-nano": 1, "de25-nano": 2}
# The most one DE25 build may take, including its wait for a Pro slot. A seal
# run for a pull request can hold a slot for eight hours.
REMOTE_BUILD_SECONDS = 9 * 3600
# Lines of a failed build's own log to repeat in the job log.
BUILD_LOG_TAIL = 80


def gate(store, executable, request, *, deadline=None, **locations):
    """Spool exact requests; synchronous farm drivers can answer inline."""
    binding = digest(encoded(request))
    write(store / "requests" / binding, encoded(dict(request=request, locations=locations)))
    answer = store / "verdicts" / binding
    if answer.is_file():
        receipt = read(answer)
    elif executable:
        timeout = GATE_SECONDS if deadline is None else min(GATE_SECONDS, deadline - time.monotonic())
        if timeout <= 0:
            raise AwaitingEvidence("no time left tonight for a kit test of " + binding)
        try:
            result = subprocess.run([executable], input=encoded(request), stdout=subprocess.PIPE,
                                    timeout=timeout, check=False,
                                    env=dict(os.environ, FES_NIGHTLY_STORE=str(store), **locations))
        except subprocess.TimeoutExpired:
            # The kit worker finishes on its own and keeps its result for the next nightly.
            raise AwaitingEvidence("no farm verdict yet for " + binding) from None
        if result.returncode == 4:
            raise AwaitingEvidence("awaiting release-matched kit evidence for " + binding)
        if result.returncode == 5:
            raise NeedsImage(result.stdout.decode(errors="replace").strip() or "needs image")
        result.check_returncode()
        receipt = json.loads(result.stdout)
    else:
        raise AwaitingEvidence("awaiting farm verdict for " + binding)
    if receipt.get("request_sha256") != binding:
        raise ValueError("farm verdict names a different request")
    verify_evidence(store, receipt)
    if receipt.get("verdict") == "INCOMPATIBLE" and "release" in request:
        raise IncompatibleSelection("farm rejected this release selection")
    if receipt.get("verdict") != "PASS":
        raise ValueError("farm gate failed for " + binding)
    return receipt


def tree_identity(root, flush=False):
    files = {}
    for path in sorted(root.rglob("*"), reverse=True):
        if path.is_symlink():
            raise ValueError("linked qualification object")
        if path.is_dir():
            if flush:
                sync_directory(path)
            continue
        if not path.is_file():
            raise ValueError("special file in qualification object")
        with path.open("rb") as stream:
            files[path.relative_to(root).as_posix()] = hashlib.file_digest(stream, "sha256").hexdigest()
            if flush:
                os.fsync(stream.fileno())
    if flush:
        sync_directory(root)
    return digest(encoded(files))


def hil_requirements(recipe):
    kits = list(recipe.hil_kits) or ([DE25] if recipe.board == "de25-nano" else [DE10])
    check = recipe.hil_check
    requirements = dict(kits=kits, check=check, sha256=digest((ROOT / check).read_bytes()) if check else None)
    if kits != ["N/A"]:
        requirements["worker_sha256"] = source_identities((HIL_WORKER_PATH,))[HIL_WORKER_PATH]
        adapters = ()
        if recipe.board == "de10-nano":
            adapters = (DE10_SMOKE_ADAPTER_PATH,)
            if recipe.core_id == "fes.pc386":
                adapters += DE10_PC386_CHECK_INPUTS
            elif recipe.core_id == "fes.pcxt-dos":
                adapters += PCXT_PROGRAM_INPUTS
        elif recipe.board == "de25-nano":
            adapters = (DE25_SMOKE_ADAPTER_PATH, DE25_WATCH_PATH, DE25_CORE_PATH)
            if recipe.core_id == "fes.menu":
                adapters += (DE25_MENU_SMOKE_PATH,)
            elif recipe.core_id == "fes.nds":
                adapters += DE25_NDS_SMOKE_INPUTS
            elif recipe.core_id == "fes.pcxt-dos":
                adapters += PCXT_PROGRAM_INPUTS
            elif recipe.core_id in ("mister.sprint1", "mister.sprint2", "mister.ultratank", "mister.solomonskey", "mister.ninjakun"):
                adapters += DE25_ARCADE_SMOKE_INPUTS
            elif recipe.core_id == "mister.rshnatk":
                adapters += DE25_RUSHN_SMOKE_INPUTS
        if recipe.board == "de10-nano" and recipe.core_id == "fes.menu":
            adapters += (MENU_SMOKE_ADAPTER_PATH,)
        requirements["smoke_adapters"] = source_identities(adapters)
    return requirements


def is_ancestor(older, newer):
    return subprocess.run(["git", "-C", ROOT, "merge-base", "--is-ancestor", older, newer]).returncode == 0


def policy_revision(built, sha, hil):
    """Where the kit finds today's acceptance executables for a retained package.

    None when the package's own main already has them. Otherwise the newest
    commit that touched them, so retries on later nights keep one request.
    """
    paths = [*hil.get("smoke_adapters", {})]
    if DE25_CORE_PATH in paths:
        paths += DE25_SHARED_SMOKE_INPUTS
    if "worker_sha256" in hil:
        paths.append(HIL_WORKER_PATH)
    if hil["check"]:
        paths.append(hil["check"])
    newest = git("rev-list", "-1", sha, "--", *paths) if paths and built != sha else ""
    if not newest or is_ancestor(newest, built):
        return None
    return newest if is_ancestor(built, newest) else sha


def release_admission_identity():
    """Identify the worker and local code/config that decide release compatibility."""
    worker = source_identities((ADMISSION_WORKER_PATH,))[ADMISSION_WORKER_PATH]
    policy = digest(encoded(source_identities(ADMISSION_POLICY_PATHS)))
    return dict(worker_sha256=worker, policy_sha256=policy)


def build_identity(sha, recipe):
    """A package build: the commit it is built from plus the recipe that builds it."""
    return digest(encoded({"built": sha, "recipe": core_ownership.recipe_digest(recipe)}))


def acceptance_key(build, recipe):
    """Identify a cell's qualification: the package build plus how it is accepted."""
    return digest(encoded({"build": build, "hil": hil_requirements(recipe)}))


def package_manifest(directory):
    with tarfile.open(directory / "core.fcore", "r:") as archive:
        member = archive.getmember("manifest.toml")
        if not member.isfile() or not 0 < member.size <= 1 << 20:
            raise ValueError("invalid package manifest member")
        return tomllib.loads(archive.extractfile(member).read().decode("utf-8"))


def candidate_path(store, recipe, build, native):
    identity = [recipe.board, recipe.core_id, build]
    candidate = store / "candidates" / digest(encoded(identity))
    # Older workers staged an unrelated PR archive before rejecting its revision.
    # Leave that slot untouched, but never let it block a clean retry of this build.
    if not native and candidate.exists():
        main = read(candidate / "prepared.json")["sources"]["misteross"]
        revision = package_manifest(candidate).get("build", {}).get("revision", main)
        if revision != main and not is_ancestor(revision, main):
            return store / "candidates" / digest(encoded([*identity, "main-only"]))
    return candidate


def rebuild_reasons(store, sha, recipe, base, requested, registry, native=None):
    """Why this cell's package must be rebuilt at sha; empty keeps the package.

    `base` is the build the cell holds (or is still qualifying): its commit,
    recipe digest and candidate directory. Shared inputs are not consulted.
    A native family's cell rebuilds when its pin moves (ADR 0013), not when
    fes main changes.
    """
    if base is None:
        return ["no package built yet"]
    reasons = []
    if recipe.board + "/" + recipe.core_id in requested:
        reasons.append("rebuild requested")
    if base["recipe"] != core_ownership.recipe_digest(recipe):
        reasons.append("recipe changed")
    if native is not None or "native" in base:
        if base.get("native") != (native and request_native(native)):
            reasons.append("family pin moved" if native and "native" in base else "build location changed")
        changed = []
    else:
        changed = core_ownership.owned_changes(recipe, base["built"], sha, root=ROOT)
    if changed:
        reasons.append("owned paths changed: " + ", ".join(changed[:5]) + (" ..." if len(changed) > 5 else ""))
    candidate = candidate_path(store, recipe, base["build"], native)
    if not candidate.exists():
        # Preparation failed (a route failure or tool outage): build again.
        return [*reasons, "package not prepared"]
    reasons.extend(core_ownership.incompatibilities(package_manifest(candidate), registry))
    return reasons


def materialize_menu(root, receipt):
    """Stage the two verified MENU files in image_artifacts.pack's input layout."""
    package = root / "menu-package"
    package.mkdir()
    expected = {"manifest.toml": receipt["selection"]["manifest_sha256"],
                "core.rbf": receipt["selection"]["payload_sha256"]}
    with tarfile.open(root / "core.fcore", "r:") as archive:
        for name, expected_sha in expected.items():
            member = archive.getmember(name)
            if not member.isfile() or not 0 < member.size <= core_dev.MAX_ARCHIVE_BYTES:
                raise ValueError("invalid MENU archive member")
            with archive.extractfile(member) as source:
                data = source.read()
            if digest(data) != expected_sha:
                raise ValueError("MENU member differs from its verified selection")
            path = package / name
            path.write_bytes(data)
            path.chmod(0o444)
    package.chmod(0o555)


def artifact_identity(prepared):
    return (prepared["package_id"], prepared["archive"]["sha256"],
            prepared.get("video_parts", {}).get("sha256"))


def distribution_commit():
    """The distribution commit whose pins this run qualifies, or None in fes's own nightly."""
    if cores.DISTRIBUTION == ROOT:
        return None
    return subprocess.check_output(["git", "-C", cores.DISTRIBUTION, "rev-parse", "HEAD"], text=True).strip()


def distribution_checkout():
    """Shell lines that check this distribution's commit out on a build host (ADR 0015)."""
    if cores.DISTRIBUTION == ROOT:
        return []

    def ask(*args):
        return subprocess.check_output(["git", "-C", cores.DISTRIBUTION, *args], text=True).strip()

    if ask("status", "--porcelain", "--untracked-files=normal"):
        raise ValueError("a DE25 build needs a clean distribution checkout")
    return ["git init -q {run}/distribution",
            shlex.join(["git", "-C", "{run}/distribution", "fetch", "-q", "--depth=1",
                        ask("remote", "get-url", "origin"), distribution_commit()]),
            "git -C {run}/distribution checkout -q --detach FETCH_HEAD",
            "export FES_DISTRIBUTION={run}/distribution"]


def remote_build(sha, recipe, output, seconds, native=None, pin=None, label=None):
    """The command that prepares a DE25 cell on a local Quartus host and copies it to output.

    pin is a (repo, commit) to build in place of the distribution's own pin.
    label names the Quartus queue job; nightly cells keep the nightly- prefix.

    quartus_jobs waits for a host with a free Pro slot and the memory for one
    job, checks sha out there and holds the slot. Share authenticated tools
    and downloads, but scope sealed packages to the job. A design cache hit
    can name a PR revision even when its functional inputs match main."""
    lines = [
        "set -eu",
        'export FES_QUARTUS_PRO_ROOTDIR="$QUARTUS_ROOTDIR"',
        'export FES_CORE_TOOLCHAIN_ROOT="$FES_TOOLCHAIN_CACHE_ROOT"',
        'export FES_CACHE_ROOT="$(dirname "$(dirname {run})")/nightly-cache"',
        'export FES_ARTIFACT_CACHE_ROOT="{run}/core-packages"',
        "cd ../..",
        *distribution_checkout(),
    ]
    if pin:
        lines.append(shlex.join(["python3", "scripts/cores.py", "pin", "--repo", pin[0], "--commit", pin[1]]))
    if native:
        # Assembly is deterministic; stage checks the commit it produced.
        lines += [shlex.join(["python3", "scripts/native_core.py", "assemble", "--repo", native["repo"],
                              "--commit", native["commit"], "--output", "{run}/assembled"]),
                  "cd {run}/assembled"]
    lines.append(shlex.join(["exec", "python3", "scripts/core_dev.py", "prepare", "--board", recipe.board,
                             "--core", recipe.core_id, "--output", "{run}/package"]))
    return [sys.executable, "sources/misteross/scripts/quartus_jobs.py", "remote", "--edition", "pro",
            "--host", "auto", "--needs-vendor", "de25",
            # Only the pc386 lock's Yosys elaborates DE25 cores.
            *(["--needs-toolchain", "pc386"] if recipe.front_end == "yosys" else []),
            "--commit", sha, "--label", label or ("nightly-" + recipe.core_id),
            "--cap-minutes", str(max(1, int(seconds // 60))),
            "--fetch", str(output), "--", "bash", "-c", "\n".join(lines)]


def build_package(sha, recipe, output, log, seconds, native=None, pin=None, label=None):
    """Prepare a cell with core_dev, a native cell with its assembled tree's own.

    A DE10 cell builds here, a DE25 cell on a Quartus host. Kit tests and other
    builds print to the job log while this runs, so the build writes to its own
    file. A failure repeats the end of that file in the job log."""
    if recipe.board == "de25-nano":
        command, cwd = remote_build(sha, recipe, output, seconds, native, pin, label), ROOT
    else:
        command = [sys.executable, "scripts/core_dev.py", "prepare", "--board", recipe.board,
                   "--core", recipe.core_id, "--output", str(output)]
        cwd = native["tree"] if native else ROOT
    env = dict(os.environ, PYTHONUNBUFFERED="1")
    if recipe.board != "de25-nano":
        # stage supplies a new temporary parent for each local preparation.
        env["FES_ARTIFACT_CACHE_ROOT"] = str(output.parent.resolve() / "core-packages")
    log.parent.mkdir(exist_ok=True)
    with log.open("wb") as stream:
        result = subprocess.run(command, cwd=cwd, stdout=stream, stderr=subprocess.STDOUT,
                                # Unbuffered, so messages and errors keep their order in the file.
                                env=env)
    if result.returncode:
        lines = log.read_text(errors="replace").splitlines()[-BUILD_LOG_TAIL:]
        name = recipe.board + "/" + recipe.core_id
        print("\n".join(f"{name} build| {line}" for line in lines), file=sys.stderr, flush=True)
        failure = output / "failure.json"
        reason = read(failure)["error"] if failure.is_file() else f"build ended with {result.returncode}"
        error = ValueError(f"{reason}; build log {log}")
        # Keep the subprocess status so a caller can tell an SSH or queue
        # failure (255, 76) from a producer result after this wrap.
        error.returncode = result.returncode
        raise error
    return read(output / "prepared.json")


@dataclass(frozen=True)
class Staged:
    """A prepared package and the exact kit request that qualifies it."""
    recipe: recipes.Format2Recipe
    candidate: Path
    provenance: dict
    request: dict


def check_package_revision(manifest, main, native):
    """Native archives bind the assembled tree; in-tree archives may name an earlier main."""
    recorded = manifest.get("build", {}).get("revision", native["assembled"] if native else main)
    if native:
        if recorded != native["assembled"]:
            raise ValueError("native package records a revision other than its assembled tree")
        if manifest.get("core", {}).get("id") == "fes.nds":
            # The smoke fetches the Beacon guest from the package's [source].
            # Bind that public revision and the separate local assembly to the pin.
            source, build = manifest.get("source", {}), manifest.get("build", {})
            if (source.get("repository") != native["repo"] or source.get("revision") != native["commit"]
                    or build.get("repository") != native["repo"] or build.get("revision") != native["assembled"]):
                raise ValueError("DS source or build differs from the native pin")
    elif recorded != main and not is_ancestor(recorded, main):
        raise ValueError("package records a revision outside the nightly main")
    return recorded


def build_checked(sha, recipe, output, log, seconds, native=None, pin=None, label=None):
    """build_package, refusing a package that is not what was asked for or that no kit could use."""
    result = build_package(sha, recipe, output, log, seconds, native, pin, label)
    if (result["sources"]["misteross"] != (native["assembled"] if native else sha)
            or result["core_id"] != recipe.core_id):
        raise ValueError("producer selected a different core or revision")
    manifest = package_manifest(output)
    check_package_revision(manifest, sha, native)
    problems = core_ownership.incompatibilities(manifest, core_ownership.contract_registry())
    if problems:
        # rebuild_reasons would rebuild this package again every night.
        raise ValueError("new package is already incompatible: " + "; ".join(problems))
    # core_dev also stages an intermediate copy of linked video parts.
    intermediate = output / "resolved-video-parts"
    if intermediate.exists():
        core_dev.build._remove_sealed_tree(intermediate)
    return result


def stage(store, sha, recipe, build, key, previous, *, replaces=None, native=None,
          seconds=REMOTE_BUILD_SECONDS):
    """Build and stage a cell's package. Returns the retained object's identity
    instead when the build reproduced an already qualified package."""
    # Keep the prepared bytes for an offline HIL worker and retry an identical
    # input without moving the evidence request to the next day's main SHA.
    # The slot follows the build key alone, so a changed acceptance requirement
    # reuses the prepared package and only asks for a new kit verdict.
    candidate = candidate_path(store, recipe, build, native)
    if not candidate.exists():
        if replaces is not None:
            raise ValueError("staged qualification candidate missing")
        with tempfile.TemporaryDirectory(dir=candidate.parent) as tmp:
            root = Path(tmp) / "result"
            build_checked(sha, recipe, root, store / "logs" / f"{recipe.board}-{recipe.core_id}.log",
                          seconds, native)
            (root / "simulations.json").write_bytes((store / "simulations" / sha).read_bytes())
            tree_identity(root, flush=True)
            root.rename(candidate)
            sync_directory(candidate.parent)
    prepared = candidate / "prepared.json"
    provenance = {}
    candidate_arguments(prepared, provenance, board=recipe.board, native=native)
    result = read(prepared)
    if result["core_id"] != recipe.core_id:
        raise ValueError("prepared candidate names a different core")
    recorded = check_package_revision(package_manifest(candidate), result["sources"]["misteross"], native)
    hil = hil_requirements(recipe)
    if previous and replaces is None:
        prior = store / "objects" / hex_digest(previous)
        if (read(prior / "qualification.json")["request"].get("hil") == hil and
                artifact_identity(read(prior / "prepared.json")) == artifact_identity(result)):
            if tree_identity(prior) != previous:
                raise ValueError("damaged previous qualification")
            verify_evidence(store, read(prior / "qualification.json")["receipt"])
            return previous
    # A retained candidate keeps the simulation receipt it was staged with.
    # Its main and distribution pins must travel together (ADR 0015). A
    # native package records the assembled tree as its producer revision.
    raw = (candidate / "simulations.json").read_bytes()
    receipt = json.loads(raw)
    if not isinstance(receipt, dict):
        raise ValueError("invalid staged simulation receipt")
    main = result["sources"]["misteross"]
    if native:
        main = receipt.get("main")
        if (not isinstance(main, str) or not re.fullmatch("[0-9a-f]{40}", main)
                or receipt.get("producers_sha") != main or not is_ancestor(native["fes_ref"], main)
                or not is_ancestor(main, sha)):
            raise ValueError("native candidate has an invalid simulation main")
    request = dict(hil=hil, main=main, board=recipe.board,
                   core=recipe.core_id, package_id=result["package_id"], prepared_sha256=provenance["prepared_sha256"],
                   archive_sha256=provenance["archive_sha256"], build=build, inputs=key,
                   simulations_sha256=digest(raw))
    distribution = receipt.get("distribution")
    if distribution is not None:
        request["distribution"] = distribution
    if native:
        request["native"] = request_native(native)
        if result["sources"]["misteross"] != native["assembled"]:
            raise ValueError("prepared candidate was built from a different assembled tree")
    policy = policy_revision(request["main"], sha, hil)
    if policy:
        request["policy_main"] = policy
    if recorded != request["main"] and not native:
        request["package_revision"] = recorded
    if replaces is not None:
        original = read(store / "requests" / hex_digest(replaces))["request"]
        if (digest(encoded(original)) != replaces or original["main"] != sha
                # A retained package's original names an older policy_main;
                # the replacement binds the corrected policy instead.
                or ({k: v for k, v in dict(request, hil=original["hil"]).items() if k != "package_revision"}
                    != {k: v for k, v in original.items() if k not in ("policy_main", "package_revision")})):
            raise ValueError("superseded request does not match the staged candidate")
        request["replaces"] = replaces
        request["policy_main"] = git("rev-parse", "HEAD")
    return Staged(recipe, candidate, provenance, request)


def spool(store, staged):
    """Leave the exact request for a kit worker without waiting for its verdict."""
    binding = digest(encoded(staged.request))
    write(store / "requests" / binding, encoded(dict(
        request=staged.request, locations=dict(FES_NIGHTLY_PREPARED=str(staged.candidate / "prepared.json")))))
    return binding


def accept_staged(store, staged, accept, deadline=None):
    """Get the kit verdict for a staged package and retain the qualified object.

    Runs beside later builds: it touches only this request's own store entries."""
    recipe, candidate, provenance, request = staged.recipe, staged.candidate, staged.provenance, staged.request
    prepared, hil = candidate / "prepared.json", request["hil"]
    receipt = gate(store, accept, request, deadline=deadline, FES_NIGHTLY_PREPARED=str(prepared))
    if not kit_matches(receipt.get("kit"), hil["kits"]) or (
            receipt.get("kit") != "N/A" and receipt.get("restored") is not True):
        raise ValueError("missing designated-kit acceptance and restore")
    if hil["check"] and receipt.get("hil_check_sha256") != hil["sha256"]:
        raise ValueError("missing registered HIL check result")
    candidate_arguments(prepared, board=recipe.board, native=request.get("native"))
    if digest(prepared.read_bytes()) != request["prepared_sha256"]:
        raise ValueError("prepared identity changed during acceptance")
    with tempfile.TemporaryDirectory(dir=store / "objects") as tmp:
        root = Path(tmp) / "result"
        shutil.copytree(candidate, root, symlinks=True)
        copied = {}
        candidate_arguments(root / "prepared.json", copied, board=recipe.board, native=request.get("native"))
        if copied != provenance:
            raise ValueError("qualified copy differs from the tested candidate")
        if digest((root / "simulations.json").read_bytes()) != request["simulations_sha256"]:
            raise ValueError("simulation receipt changed during acceptance")
        if recipe.core_id == "fes.menu":
            materialize_menu(root, read(prepared))
        (root / "qualification.json").write_bytes(encoded(dict(request=request, receipt=receipt)))
        identity = tree_identity(root, flush=True)
        target = store / "objects" / identity
        if target.exists():
            if tree_identity(target) != identity:
                raise ValueError("damaged retained qualification object")
        else:
            root.rename(target)
            sync_directory(target.parent)
        return identity


def selection(store, release, objects):
    rows = []
    for core in release["cores"]:
        identity = hex_digest(objects[core])
        root = store / "objects" / identity
        if not root.is_dir() or tree_identity(root) != identity:
            raise ValueError("missing or corrupt qualified object " + identity)
        prepared = root / "prepared.json"
        provenance = {}
        qualification = read(root / "qualification.json")
        q = qualification["request"]
        candidate_arguments(prepared, provenance, board=release["board"], native=q.get("native"))
        verify_evidence(store, qualification["receipt"])
        if (q["board"], q["core"], q["package_id"], q["prepared_sha256"]) != (
                release["board"], core, provenance["package_id"], provenance["prepared_sha256"]):
            raise ValueError("retained qualification and package identities differ")
        rows.append(dict(core=core, object=identity, package_id=q["package_id"],
                         main=q["main"], prepared=str(prepared.relative_to(store))))
    return dict(format=1, release=release, packages=rows)


def bootstrap_admission(store, selection, bootstrap):
    """Use the Linux image packer's admission check on the selected MENU bytes."""
    import image_artifacts
    release = selection["release"]
    if release["cores"] != ["fes.menu"]:
        raise ValueError("bootstrap admission covers MENU only")
    manifest_path = bootstrap / "artifacts.json"
    core_dev.snapshot(manifest_path, expected=release["software_sha256"])
    manifest, _ = image_artifacts.load(bootstrap, board=release["board"])
    menu = (store / selection["packages"][0]["prepared"]).parent / "menu-package"
    try:
        image_artifacts.check_menu_admission(bootstrap / "bin/mister-runtime", menu, release["board"])
    except ValueError as error:
        raise IncompatibleSelection(str(error)) from error
    core_dev.snapshot(manifest_path, expected=release["software_sha256"])
    core_dev.snapshot(bootstrap / "bin/mister-runtime", expected=manifest["binaries"]["mister-runtime"])
    report = encoded(dict(check="linux-bootstrap-menu", selection=selection,
                          runtime_sha256=manifest["binaries"]["mister-runtime"]))
    identity = digest(report)
    write(store / "evidence" / identity, report)
    return dict(verdict="PASS", request_sha256=digest(encoded(selection)), evidence_sha256=identity)


def release_set(store, release, candidates, admit, bootstrap=None):
    """Try complete qualified snapshots from newest to oldest for this board."""
    waiting = []
    attempted = set()
    for candidate in candidates:
        if not all(core in candidate for core in release["cores"]):
            continue
        key = tuple(candidate[core] for core in release["cores"])
        if key in attempted:
            continue
        attempted.add(key)
        lock = selection(store, release, candidate)
        lock["admission_policy"] = release_admission_identity()
        try:
            if bootstrap is None:
                lock["admission"] = gate(store, admit, lock)
            else:
                lock["admission"] = bootstrap_admission(store, lock, Path(bootstrap))
        except IncompatibleSelection:
            continue
        except AwaitingEvidence as error:
            waiting.append(str(error))
            continue
        except subprocess.CalledProcessError as error:
            if error.returncode == 3:  # Verified incompatibility. Infrastructure errors propagate.
                continue
            raise
        raw = encoded(lock)
        identity = digest(raw)
        path = store / "sets" / identity
        if path.exists():
            load_lock(store, identity)
        else:
            write(path, raw)
        return identity
    if waiting:
        raise AwaitingEvidence("; ".join(waiting))
    raise NoCompatibleSet("no complete compatible qualified set")


def load_lock(store, identity):
    raw = (store / "sets" / hex_digest(identity)).read_bytes()
    if digest(raw) != identity:
        raise ValueError("corrupt immutable release set")
    return json.loads(raw)


# Simulation families (scripts/ci_simulations.py) each core's package depends
# on: its own family plus the benches of shared units it compiles (the
# consumer edges in scripts/affected.py). A failing family holds back only
# these cells; an unlisted core needs every family.
_AUDIO = ("application",)
SIMULATION_FAMILIES = {
    "fes.menu": ("menu", "application"),
    "fes.pong": ("pong",),
    "fes.pcxt-dos": ("pcxt", "pcxt-com", *_AUDIO),
    "fes.pc286": ("pc286", *_AUDIO),
    "fes.pc386": ("pc386", "pcp5", "de25-x87", *_AUDIO),
    # The P5 on the pc386 AT motherboard, with the shared x87.
    "fes.pcp5": ("pcp5", "pc386", "de25-x87", *_AUDIO),
    "fes.spectrum": ("spectrum", "z80", *_AUDIO),
}
BOARD_SIMULATION_FAMILIES = {
    # The DE10 top instantiates fes_application_gp and fes_video_720p.
    ("de10-nano", "fes.ramtest"): ("ramtest", "sdram", "application", "pong"),
    ("de25-nano", "fes.ramtest"): ("de25-ramtest", "sdram"),
}


# A MiSTer port (config/cores.toml) compiles none of the units the CI
# simulation families cover: its core is the fork's, and the DE25 MiSTer shell
# has no family of its own. Its kit gate is what qualifies it.
PORT_PRODUCER = cores.PRODUCER_MODULE


def simulation_families(recipe, known, native=None):
    if native is not None:
        # A family repository's own simulations, run by the nightly on its
        # assembled tree; a receipt without them holds the cell back.
        return native["simulations"]
    if getattr(recipe, "producer_module", None) == PORT_PRODUCER:
        return ()
    families = BOARD_SIMULATION_FAMILIES.get((recipe.board, recipe.core_id),
                                             SIMULATION_FAMILIES.get(recipe.core_id))
    return tuple(families) if families is not None else tuple(sorted(known))


def simulation_blocker(receipt, recipe, native=None):
    """Name what holds this cell back, or None when its own simulations passed."""
    families = receipt["families"]
    failed = [family for family in simulation_families(recipe, families, native)
              if families.get(family) != "success"]
    if failed:
        return "full simulations did not pass for " + ", ".join(failed)
    return None


RUN_URL = r"https://github\.com/fes-system/{}/actions/runs/[0-9]+/attempts/[0-9]+"


def simulation_runs_valid(receipt):
    """run_url is the nightly that qualifies: fes's own, or the distribution
    repository's (ADR 0015), which then names fes's nightly at the same SHA
    that ran the fes simulations as fes_run_url, and its own commit as
    distribution (native family results belong to that commit's pins)."""
    run, fes_run = receipt.get("run_url", ""), receipt.get("fes_run_url")
    if re.fullmatch(RUN_URL.format("fes"), run):
        return fes_run is None and "distribution" not in receipt
    return bool(re.fullmatch(RUN_URL.format("fes-distribution"), run) and isinstance(fes_run, str)
                and re.fullmatch(RUN_URL.format("fes"), fes_run)
                and re.fullmatch("[0-9a-f]{40}", str(receipt.get("distribution", ""))))


def same_pins(stored, receipt):
    """Both receipts speak for the same pins: the same distribution commit (or both fes's own)."""
    return stored.get("distribution") == receipt.get("distribution")


def record_simulations(store, sha, receipt):
    path = store / "simulations" / sha
    value = read(receipt or path)
    families = value.get("families")
    if (value.get("main") != sha or value.get("producers_sha") != sha or
            not isinstance(families, dict) or not families or
            any(status not in ("success", "failure") for status in families.values()) or
            not simulation_runs_valid(value)):
        raise ValueError("missing nightly simulation evidence for the frozen main SHA")
    # Candidates carry their own copy of the receipt, so a fresh receipt for
    # the same SHA may replace a failing one; a fully passing one is kept
    # only for the same pins. A distribution commit with other native pins
    # brings its own family results.
    if not path.exists() or (receipt and (not passed(read(path)) or not same_pins(read(path), value))):
        write(path, encoded(value))
    return read(path)


def passed(receipt):
    return all(status == "success" for status in receipt["families"].values())


# One cell's failure; the other cells go on.
class TooLate(ValueError):
    """The batch has no time left to start this build."""


CELL_ERRORS = (ValueError, OSError, RuntimeError, subprocess.SubprocessError)


def batch(store, sha, config, simulations=None, requested=()):
    for key in ("accept", "admit"):
        if key not in config:
            continue
        path = Path(config[key])
        if not path.is_absolute() or not path.is_file() or not os.access(path, os.X_OK):
            raise ValueError("configure the trusted farm executable: " + key)
    if not isinstance(config["releases"], dict) or not config["releases"]:
        raise ValueError("no release contracts configured")
    if (not re.fullmatch("[0-9a-f]{40}", sha) or git("rev-parse", "HEAD") != sha or
            git("status", "--porcelain", "--untracked-files=normal")):
        raise ValueError("qualification requires a clean checkout of the frozen SHA")
    subprocess.run(["git", "-C", ROOT, "merge-base", "--is-ancestor", sha, "origin/main"], check=True)
    if store.is_relative_to(ROOT):
        raise ValueError("keep the durable qualification store outside the checkout")
    for name in ("sets", "objects", "candidates", "requests", "verdicts", "evidence", "simulations", ASSEMBLIES):
        (store / name).mkdir(parents=True, exist_ok=True)
    with (store / "lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        receipt = record_simulations(store, sha, simulations)
        state_path = store / "state.json"
        state = read(state_path) if state_path.exists() else dict(cells={}, releases={})
        if state.get("main"):
            subprocess.run(["git", "-C", ROOT, "merge-base", "--is-ancestor", state["main"], sha], check=True)
        state["main"] = sha
        failed = False
        started = time.monotonic()
        registry = {board: recipes.load_recipes(board=board) for board in recipes.BOARDS}
        natives, family_errors = native_cells(store, sha, registry)
        for family, error in family_errors.items():
            # Its cells keep their qualified objects; other cells go on.
            print(f"native family {family}: {error}", file=sys.stderr, flush=True)
            failed = True
        held = held_cells(state, family_errors)
        contracts = core_ownership.contract_registry()
        building = {}  # Future -> (cell name, recipe, acceptance key, base build)
        testing = {}  # Future -> (cell name, acceptance key, base build)

        def fail(name, key, error):
            nonlocal failed
            cell = state["cells"][name]
            cell["pending"] = dict(cell.get("pending") or {}, main=sha, error=str(error),
                                   **({"inputs": key} if key else {}))
            print(f"{name}: {error}", file=sys.stderr, flush=True)
            failed = True

        def skip(name, key, error):
            # Not a failure and not qualified: the cell keeps its previous
            # object and is tried again the next night.
            cell = state["cells"][name]
            cell["pending"] = dict(cell.get("pending") or {}, main=sha, error=str(error), needs_image=True,
                                   **({"inputs": key} if key else {}))
            print(f"{name}: skipped, {error}", flush=True)

        def qualified(name, key, base, identity):
            state["cells"][name] = dict(key=key, object=identity, main=sha,
                                        previous_main=state["cells"][name].get("main"), **base)
            print(f"{name}: qualified {identity}", flush=True)

        def package(name, recipe, base, key, previous, native, reasons):
            # Runs on the board's build line.
            left = LAST_BUILD_SECONDS - (time.monotonic() - started)
            if reasons:
                if left <= 0:
                    raise TooLate("no time left tonight to rebuild: " + "; ".join(reasons))
                print(f"{name}: rebuilding: {'; '.join(reasons)}", flush=True)
            return stage(store, sha, recipe, base["build"], key, previous, native=native,
                         seconds=min(REMOTE_BUILD_SECONDS, max(left, 0)))

        def built(future):
            name, recipe, key, base = building.pop(future)
            cell = state["cells"][name]
            try:
                staged = future.result()
            except TooLate as error:
                fail(name, None, error)
                return
            except CELL_ERRORS as error:
                cell["pending"] = dict(cell.get("pending") or {}, base=base)
                fail(name, key, error)
                return
            if not isinstance(staged, Staged):
                qualified(name, key, base, staged)
                return
            cell["pending"] = dict(cell.get("pending") or {}, base=base, main=sha, inputs=key,
                                   error="kit test in progress")
            testing[kits[recipe.board].submit(accept_staged, store, staged, config.get("accept"),
                                              started + BATCH_SECONDS)] = name, key, base

        def tested(future):
            name, key, base = testing.pop(future)
            try:
                qualified(name, key, base, future.result())
            except NeedsImage as error:
                skip(name, key, error)
            except CELL_ERRORS as error:
                fail(name, key, error)

        # Each board has a line of builds and a line of kit tests; a finished
        # package moves from one to the other. Only this thread writes state.
        lines = {board: ThreadPoolExecutor(BUILDS[board], "build-" + board) for board in registry}
        kits = {board: ThreadPoolExecutor(KIT_TESTS[board], "kit-" + board) for board in registry}
        try:
            for board, registered in registry.items():
                for core, recipe in registered.items():
                    name = board + "/" + core
                    cell = state["cells"].setdefault(name, {})
                    native = natives.get(name)
                    try:
                        pending = cell.get("pending") or {}
                        base = pending.get("base") or (cell.get("build") and
                                                       {key: cell[key] for key in ("build", "built", "recipe", "native")
                                                        if key in cell})
                        reasons = rebuild_reasons(store, sha, recipe, base, requested, contracts, native)
                        if reasons:
                            blocker = simulation_blocker(receipt, recipe, native)
                            if blocker:
                                # Keep this cell's previous qualified object; other
                                # cells qualify independently of this failure.
                                raise ValueError(blocker)
                            commit = native["assembled"] if native else sha
                            base = dict(build=build_identity(commit, recipe), built=commit,
                                        recipe=core_ownership.recipe_digest(recipe),
                                        **({"native": request_native(native)} if native else {}))
                        key = acceptance_key(base["build"], recipe)
                        if not reasons and key == cell.get("key") and not pending:
                            continue
                        building[lines[board].submit(package, name, recipe, base, key, cell.get("object"),
                                                     native, reasons)] = name, recipe, key, base
                    except CELL_ERRORS as error:
                        fail(name, None, error)
            write(state_path, encoded(state))
            while building or testing:
                for future in wait([*building, *testing], return_when=FIRST_COMPLETED).done:
                    (built if future in building else tested)(future)
                    write(state_path, encoded(state))
        finally:
            for line in (*lines.values(), *kits.values()):
                line.shutdown(cancel_futures=True)
        return int(publish_releases(store, sha, config, state, registry, held) or failed)


def publish_releases(store, sha, config, state, registry, held=frozenset()):
    """Snapshot each board's qualified objects and publish every release that can complete.

    held names cells of native families that could not be assembled tonight;
    their earlier objects stay in the snapshot. A release that names a core
    the farm does not know fails on its own.
    """
    failed = False
    state_path = store / "state.json"
    boards = state.setdefault("boards", {})
    known = {board: set(registry[board]) | {name.split("/", 1)[1] for name in held
                                             if name.split("/", 1)[0] == board}
             for board in recipes.BOARDS}
    for board in recipes.BOARDS:
        current = {}
        for core in sorted(known[board]):
            cell = state["cells"].get(board + "/" + core, {})
            if "object" in cell:
                current[core] = cell["object"]
        history = boards.setdefault(board, [])
        if current and (not history or current != history[-1]):
            history.append(current)
    for name, release in config["releases"].items():
        bootstrap = config.get("linux_bootstrap_artifacts", {}).get(name)
        track = state["releases"].setdefault(name, {"history": []})
        try:
            validate_release(release, known)
            identity = release_set(store, release, reversed(boards[release["board"]]),
                                   config.get("admit"), bootstrap)
            if not track["history"] or track["history"][-1] != identity:
                track["history"].append(identity)
            track["current"] = identity
            print(f"{name}: {store / 'sets' / identity}", flush=True)
            track.pop("pending", None)
        except (ValueError, OSError, RuntimeError, subprocess.SubprocessError) as error:
            track["pending"] = dict(main=sha, release=release, error=str(error),
                                    incompatible=isinstance(error, NoCompatibleSet))
            print(f"{name}: {error}", file=sys.stderr, flush=True)
            failed = True
        write(state_path, encoded(state))
    return failed


def require_pending_request(cell, original):
    """Only the cell's current pending build and request may be retried."""
    pending = cell.get("pending") or {}
    base = pending.get("base")
    if (base and base["build"] != original["build"]) or pending.get("inputs", original["inputs"]) != original["inputs"]:
        raise ValueError("a newer request is pending for this cell; retry it instead")


def retry_staged(store, binding, config):
    """Spool a replacement kit gate; replay its trusted verdict after restore."""
    original = read(store / "requests" / hex_digest(binding))["request"]
    if digest(encoded(original)) != binding:
        raise ValueError("damaged original request")
    sha = original["main"]
    subprocess.run(["git", "-C", ROOT, "merge-base", "--is-ancestor", sha, "HEAD"], check=True)
    subprocess.run(["git", "-C", ROOT, "merge-base", "--is-ancestor", "HEAD", "origin/main"], check=True)
    if git("status", "--porcelain"):
        raise ValueError("staged retries require a clean policy checkout")
    registry = {board: recipes.load_recipes(board=board) for board in recipes.BOARDS}
    natives, family_errors = native_cells(store, sha, registry)
    board, core = original["board"], original["core"]
    if core not in registry[board]:
        raise ValueError(f"{board}/{core} has no recipe tonight: " + "; ".join(
            f"{family}: {error}" for family, error in family_errors.items()))
    recipe = registry[board][core]
    native = natives.get(board + "/" + core)
    if (native and request_native(native)) != original.get("native"):
        raise ValueError("the family pin moved since the staged request; the nightly rebuilds it")
    # Preserve the old logical production slot. A new kit policy has its own
    # request, evidence and state key even when the archive is byte-identical.
    require_pending_request(read(store / "state.json")["cells"][board + "/" + core], original)
    staged = stage(store, sha, recipe, original["build"], original["inputs"], None, replaces=binding, native=native)
    replacement = spool(store, staged)
    if not (store / "verdicts" / replacement).is_file():
        print("awaiting farm verdict for " + replacement, flush=True)
        return 4
    with (store / "lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        state = read(store / "state.json")
        cell = state["cells"][board + "/" + core]
        # The nightly that staged the request; a retained package's artifact
        # main is older than it.
        checkpoint = cell.get("pending", {}).get("main", sha)
        if state["main"] != checkpoint:
            raise ValueError("nightly checkpoint changed since the staged request")
        require_pending_request(cell, original)
        obj = accept_staged(store, staged, None)
        if cell.get("object") != obj:
            cell.update(object=obj, main=checkpoint, previous_main=cell.get("main"),
                        key=digest(encoded([original["inputs"], hil_requirements(recipe)])),
                        **((cell.get("pending") or {}).get("base") or {}))
        cell.pop("pending", None)
        write(store / "state.json", encoded(state))
        return int(publish_releases(store, checkpoint, config, state, registry, held_cells(state, family_errors)))



def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--store", type=Path, required=True)
    commands = parser.add_subparsers(dest="command", required=True)
    run = commands.add_parser("run")
    run.add_argument("--sha", required=True)
    run.add_argument("--simulations", type=Path, help="trusted nightly CI receipt; retries use the stored receipt")
    run.add_argument("--config", type=Path, required=True)
    run.add_argument("--rebuild", action="append", default=[], metavar="BOARD/CORE",
                     help="rebuild this cell at --sha even though nothing it owns changed")
    retry = commands.add_parser("retry-staged")
    retry.add_argument("--request", required=True)
    retry.add_argument("--config", required=True, type=Path)
    record = commands.add_parser("record")
    record.add_argument("--verdict", required=True, type=Path)
    record.add_argument("--evidence", required=True, type=Path)
    select = commands.add_parser("select")
    select.add_argument("--release", required=True)
    select.add_argument("--software-sha256", required=True)
    select.add_argument("--catalog-output", type=Path)
    args = parser.parse_args()
    store = args.store.resolve()
    if args.command == "run":
        return batch(store, args.sha, read(args.config), args.simulations, set(args.rebuild))
    if args.command == "retry-staged":
        return retry_staged(store, args.request, read(args.config))
    if args.command == "record":
        record_verdict(store, args.verdict, args.evidence)
        return 0
    track = read(store / "state.json")["releases"][args.release]
    if "current" not in track:
        raise ValueError("release has no published qualified set")
    identity = track["current"]
    lock = load_lock(store, identity)
    if lock["release"]["software_sha256"] != hex_digest(args.software_sha256):
        raise ValueError("selection qualified for different release software")
    pending = track.get("pending")
    if pending and pending["release"]["software_sha256"] == args.software_sha256 and (
            pending["incompatible"] or pending["release"] != lock["release"]):
        raise ValueError("release selection unavailable: " + pending["error"])
    verify_evidence(store, lock["admission"])
    verified = selection(store, lock["release"], {row["core"]: row["object"] for row in lock["packages"]})
    if verified["packages"] != lock["packages"]:
        raise ValueError("qualified packages differ from release selection")
    if args.catalog_output:
        from core_catalog import publish_release
        prepared = {row["core"]: store / row["prepared"] for row in verified["packages"]
                    if row["core"] != "fes.menu"}
        publish_release(ROOT, prepared, args.catalog_output, board=lock["release"]["board"])
    print(store / "sets" / identity)
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (KeyError, ValueError, OSError, subprocess.SubprocessError) as error:
        sys.exit("nightly qualification: " + str(error))
