#!/usr/bin/env python3
"""Prune unused shared toolchain installs; never select or authenticate build tools."""
from __future__ import annotations

import fcntl
import json
import math
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
import tomllib
from pathlib import Path
from typing import Any, Mapping, Sequence

# The executable is also launched under Python -I, which excludes its script
# directory from sys.path. Import the sibling verifier from its own directory.
sys.path.insert(0, str(Path(__file__).resolve().parent.parent))
from scripts.toolchain_cache import (
    CacheError, DEFAULT_CUDA_ARCHITECTURES, DEFAULT_GPU_ROUTER,
    DEFAULT_HIP_ARCHITECTURES, GPU_TOOLS, InstallManifest, LEGACY_MIN_KEEP_DAYS,
    TOOLS, TOOL_SOURCE_DEPENDENCIES, ToolchainRequest,
    _BACKEND_ENVIRONMENT_NAMES, _LANE_ACCELERATOR_COMMAND, _LANE_ENVIRONMENT_NAMES,
    _absolute, _accelerator_compiler, _accelerator_identity, _base_compiler, _compiler_family, _build_recipe_digest,
    _canonical, _check_no_symlink_components, _command_identity, _command_path,
    _controlled_probe_environment, _lockfile_module, _normalise_lane_configuration,
    _open_lock, _parse_max_gb, _pins_from_lock, _sha256_bytes, compiler_inventory,
    ensure_cache_root, host_identity, read_manifest,
)

def _lock_is_free(path: Path) -> bool:
    """Whether nobody holds *path*'s flock right now (a missing file is free)."""

    try:
        descriptor = os.open(path, os.O_RDONLY | os.O_NOFOLLOW)
    except FileNotFoundError:
        return True
    except OSError as exc:
        raise CacheError(f"cannot open cache lock {path}: {exc}") from exc
    try:
        try:
            fcntl.flock(descriptor, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            return False
        fcntl.flock(descriptor, fcntl.LOCK_UN)
        return True
    finally:
        os.close(descriptor)


def _tree_bytes(path: Path, *, skip_top_dirs: frozenset[str] = frozenset()) -> int:
    total = 0
    root_str = str(path)
    for current, directories, files in os.walk(path, followlinks=False):
        if skip_top_dirs and current == root_str:
            directories[:] = [name for name in directories if name not in skip_top_dirs]
        for name in (*directories, *files):
            try:
                total += os.lstat(os.path.join(current, name)).st_blocks * 512
            except OSError:
                pass
    return total


def _tombstone_pid(name: str) -> int | None:
    """The pid in a ``.prune-<name>-<pid>`` tombstone, if it parses."""

    match = re.fullmatch(r"\.prune-.+-(\d+)", name)
    return int(match.group(1)) if match else None


def _reclaim_tombstones(parent: Path, *, apply: bool, report: dict[str, list[str]],
                        output) -> int:
    """Remove ``.prune-*`` trees left by a prune that died after its rename.

    ``remove()`` renames an install aside before deleting it, and both
    enumeration passes skip dot-prefixed directories, so an interrupted or
    failed delete leaves a complete install that no later run would ever
    revisit. Only tombstones whose creating process is gone are reclaimed: a
    live pid means a concurrent prune is still deleting that tree, and
    skipping it is the safe answer. A reused pid can only make us skip.
    """

    freed = 0
    for directory in sorted(parent.iterdir()):
        if not directory.name.startswith(".prune-") or directory.is_symlink() or not directory.is_dir():
            continue
        pid = _tombstone_pid(directory.name)
        if pid is not None and Path(f"/proc/{pid}").exists():
            print(f"in progress, skipped: {directory.name}", file=output)
            continue
        size = _tree_bytes(directory)
        freed += size
        label = f"{parent.name}/{directory.name}"
        if not apply:
            print(f"would reclaim: {label} (abandoned prune, {size / 2**30:.1f} GiB)", file=output)
            report["removed"].append(label)
            continue
        try:
            _remove_tree(directory)
        except OSError as error:
            print(f"cannot reclaim {label}: {error}", file=output)
            freed -= size
            continue
        print(f"reclaimed: {label} (abandoned prune, {size / 2**30:.1f} GiB)", file=output)
        report["removed"].append(label)
    return freed


def _remove_tree(path: Path) -> None:
    """Delete a published (read-only) tree that has been renamed aside."""

    for current, directories, _files in os.walk(path, followlinks=False):
        os.chmod(current, 0o700)
        for name in directories:
            child = os.path.join(current, name)
            if not os.path.islink(child):
                os.chmod(child, 0o700)
    shutil.rmtree(path)


def _git(root: Path, *arguments: str) -> str:
    try:
        return subprocess.run(
            ["git", "-C", str(root), *arguments],
            check=True,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
        ).stdout
    except (OSError, subprocess.CalledProcessError) as exc:
        detail = exc.stderr.strip() if isinstance(exc, subprocess.CalledProcessError) else str(exc)
        raise CacheError(f"git {' '.join(arguments)} failed: {detail}") from exc


def referenced_pins(root: Path, ref: str) -> set[tuple[str, bytes]]:
    """Return the (tool, pins) pairs every ``toolchain.lock`` at *ref* selects.

    A nextpnr pair also carries the Mistral pin it compiles against. The
    locks are read from Git objects, so the worktree's edits do not count.
    """

    root = Path(root).resolve()
    top = Path(_git(root, "rev-parse", "--show-toplevel").strip())
    prefix = root.relative_to(top).as_posix()
    names = [
        name
        for name in _git(top, "ls-tree", "-r", "--name-only", ref, "--", prefix or ".").splitlines()
        if Path(name).name == "toolchain.lock"
    ]
    if not names:
        raise CacheError(f"no toolchain.lock found at {ref}; refusing to prune without references")
    module = _lockfile_module(root)
    result: set[tuple[str, bytes]] = set()
    with tempfile.TemporaryDirectory(prefix="misteross-prune-") as directory:
        for index, name in enumerate(names):
            path = Path(directory) / f"{index}.lock"
            path.write_text(_git(top, "show", f"{ref}:{name}"), encoding="utf-8")
            pins = _pins_from_lock(module, path)
            for tool in TOOLS:
                result.add((tool, _canonical(_install_pins(tool, pins))))
    return result


def referenced_recipe(root: Path, ref: str) -> str:
    """Return the recipe digest installs built from *ref*'s build driver carry."""

    root = Path(root).resolve()
    top = Path(_git(root, "rev-parse", "--show-toplevel").strip())
    prefix = root.relative_to(top).as_posix()
    directory = f"{prefix}/scripts" if prefix and prefix != "." else "scripts"
    build_name = f"{directory}/bootstrap-build.sh"
    # Older committed refs used the complete bootstrap as their build driver.
    # Read that historic file for pruning older installs, not the worktree.
    entries = _git(top, "ls-tree", "-r", "--name-only", ref, "--", build_name).splitlines()
    if build_name in entries:
        launcher_name = f"{directory}/bootstrap-build.py"
        return _build_recipe_digest(_git(top, "show", f"{ref}:{build_name}"),
                                    _git(top, "show", f"{ref}:{launcher_name}"),
                                    _git(top, "show", f"{ref}:{directory}/lockfile.py"))
    return _sha256_bytes(_git(top, "show", f"{ref}:{directory}/bootstrap.sh").encode("utf-8"))


def referenced_binary_pins(root: Path, ref: str) -> set[tuple[str, str, str]]:
    """Read exact Yosys binary pins from committed Quartus locks at *ref*."""
    root = Path(root).resolve()
    top = Path(_git(root, "rev-parse", "--show-toplevel").strip())
    prefix = root.relative_to(top).as_posix()
    result = set()
    for name in _git(top, "ls-tree", "-r", "--name-only", ref, "--", prefix or ".").splitlines():
        if Path(name).name != "quartus.lock":
            continue
        try:
            data = tomllib.loads(_git(top, "show", f"{ref}:{name}"))
        except tomllib.TOMLDecodeError as error:
            raise CacheError(f"invalid binary pin lock at {ref}:{name}") from error
        if "yosys" not in data:
            continue
        pin = data["yosys"]
        if (not isinstance(pin, dict) or set(pin) != {"commit", "sha256"}
                or not isinstance(pin.get("commit"), str) or not re.fullmatch(r"[0-9a-f]{40}", pin["commit"])
                or not isinstance(pin.get("sha256"), str) or not re.fullmatch(r"[0-9a-f]{64}", pin["sha256"])):
            raise CacheError(f"invalid Yosys binary pin at {ref}:{name}; refusing to prune")
        result.add(("yosys", pin["commit"], pin["sha256"]))
    return result


def _install_pins(tool: str, pins: Mapping[str, Mapping[str, str]]) -> dict[str, Any]:
    return {
        "pin": dict(pins[tool]),
        "sources": {name: dict(pins[name]) for name in TOOL_SOURCE_DEPENDENCIES.get(tool, ())},
    }


def _manifest_pins(manifest: InstallManifest) -> bytes:
    return _canonical(
        {"pin": dict(manifest.build.get("pin", {})), "sources": dict(manifest.build.get("sources", {}))}
    )


def _host_gpu_routers(
    *,
    environment: Mapping[str, str],
    compiler: Mapping[str, Any] | None,
) -> tuple[str, ...]:
    """Every GPU lane this host can build.

    OFF needs no accelerator compiler. HIP and CUDA count when their compiler
    is in *compiler* or, without an inventory, on the ``PATH`` the lane's
    probe would search.
    """

    explicit_accelerators = None if compiler is None else _accelerator_compiler(compiler)
    routers: list[str] = []
    for router, accelerator in _LANE_ACCELERATOR_COMMAND.items():
        if accelerator is not None:
            command_name = accelerator[0]
            if explicit_accelerators is not None:
                if command_name not in explicit_accelerators:
                    continue
            elif _command_path(
                command_name, _controlled_probe_environment(environment, router)
            ) is None:
                continue
        routers.append(router)
    return tuple(routers)


def _normalise_gpu_routers(
    gpu_routers: Sequence[str] | None,
    *,
    environment: Mapping[str, str],
    compiler: Mapping[str, Any] | None,
) -> tuple[str, ...]:
    if gpu_routers is None:
        # Producers and the toolchain-fes* targets select HIP, and
        # toolchain-fes-i386 OFF, only for their own bootstrap runs, so the
        # prune's environment names no lane; one lane could not cover both.
        return _host_gpu_routers(environment=environment, compiler=compiler)
    if isinstance(gpu_routers, (str, bytes)):
        raise CacheError("gpu_routers must be a sequence of lane names, not a string")
    raw_routers = tuple(gpu_routers)
    if not raw_routers:
        raise CacheError("gpu_routers must name at least one lane")
    normalised: list[str] = []
    seen: set[str] = set()
    for raw in raw_routers:
        router = str(raw).strip().upper()
        if router not in {"OFF", "HIP", "CUDA"}:
            raise CacheError(f"unsupported GPU router for shared cache: {router}")
        if router not in seen:
            seen.add(router)
            normalised.append(router)
    return tuple(normalised)


def _prune_gpu_configurations(
    routers: Sequence[str],
    *,
    environment: Mapping[str, str],
    hip_architectures: str | None,
    cuda_architectures: str | None,
) -> list[tuple[str, dict[str, Any]]]:
    hip_selected = (
        hip_architectures
        if hip_architectures is not None
        else environment.get("FES_TOOLCHAIN_HIP_ARCHITECTURES", DEFAULT_HIP_ARCHITECTURES)
    )
    cuda_selected = (
        cuda_architectures
        if cuda_architectures is not None
        else environment.get("FES_TOOLCHAIN_CUDA_ARCHITECTURES", DEFAULT_CUDA_ARCHITECTURES)
    )
    return [
        (router, _normalise_lane_configuration(router, hip_selected, cuda_selected))
        for router in routers
    ]


def _prune_lane_environment(values: Mapping[str, str], router: str) -> dict[str, str]:
    """Return the manifest ``environment`` dict a build for *router* would record.

    Matches ``_request_environment()`` for any single-lane environment accepted
    by ``validate_shared_environment()``: non-empty backend variables are scoped
    to *router*, while explicitly exported empty backend variables are preserved
    just as ``_request_environment()`` records them.
    """

    allowed = _LANE_ENVIRONMENT_NAMES[router]
    return {
        name: values[name]
        for name in _BACKEND_ENVIRONMENT_NAMES
        if name in values and (not values[name] or name in allowed)
    }


def _prune_gpu_lanes(
    configurations: Sequence[tuple[str, dict[str, Any]]],
    *,
    environment: Mapping[str, str],
    compiler: Mapping[str, Any] | None,
) -> list[dict[str, Any]]:
    explicit_accelerators = None if compiler is None else _accelerator_compiler(compiler)
    lanes: list[dict[str, Any]] = []
    for router, configuration in configurations:
        accelerator_spec = _LANE_ACCELERATOR_COMMAND[router]
        if accelerator_spec is None:
            accelerator: dict[str, Any] = {}
        else:
            command_name, command_args = accelerator_spec
            if explicit_accelerators is not None:
                if command_name not in explicit_accelerators:
                    raise CacheError(
                        f"compiler inventory is missing required accelerator command: {command_name}"
                    )
                accelerator = {command_name: explicit_accelerators[command_name]}
            else:
                probe_environment = _controlled_probe_environment(environment, router)
                accelerator = {
                    command_name: _command_identity(
                        command_name, command_args, environment=probe_environment
                    )
                }
        lanes.append(
            {
                "configuration": configuration,
                "accelerator": accelerator,
                "environment": _prune_lane_environment(environment, router),
            }
        )
    return lanes


def _matches_gpu_lane(manifest: InstallManifest, gpu_lanes: Sequence[Mapping[str, Any]]) -> bool:
    return any(
        manifest.build.get("configuration") == lane["configuration"]
        and _accelerator_identity(manifest.build.get("accelerator", {})) == _accelerator_identity(lane["accelerator"])
        and manifest.build.get("environment") == lane["environment"]
        for lane in gpu_lanes
    )


def _eviction_refs(root: Path) -> tuple[str, ...]:
    """The refs whose committed locks post-publish eviction keeps.

    ``HEAD`` is the checkout being built: on a branch its locks pin installs
    ``origin/main`` does not, and its producers resolve them once bootstrap
    finishes. ``origin/main`` adds what every other checkout needs. Without a
    ``HEAD`` commit nothing names what this checkout uses, so there is no
    eviction.
    """

    root = Path(root).resolve()
    top = Path(_git(root, "rev-parse", "--show-toplevel").strip())
    try:
        head = _git(top, "rev-parse", "--verify", "--quiet", "HEAD^{commit}").strip()
    except CacheError as exc:
        raise CacheError("no HEAD commit names the locks this checkout builds") from exc
    try:
        main = _git(top, "rev-parse", "--verify", "--quiet", "origin/main^{commit}").strip()
    except CacheError:
        return ("HEAD",)
    return ("origin/main",) if main == head else ("origin/main", "HEAD")


def _compiler_for_post_publish_eviction(
    compiler: Mapping[str, Any],
    environment: Mapping[str, str],
) -> dict[str, Any]:
    """Return *compiler* enriched with any other installed host accelerators.

    A bootstrap run for the OFF lane probes no accelerator compiler, yet the
    shared cache on a GPU host also holds pinned HIP/CUDA nextpnr installs.
    When *compiler* is a real host inventory (carries ``dependencies``), probe
    any other host accelerator on ``PATH`` so post-publish LRU eviction keeps
    every lane this host can build pinned without re-running dependency probes.
    """

    commands = (
        dict(compiler.get("commands", {}))
        if isinstance(compiler.get("commands"), Mapping)
        else {}
    )
    if "dependencies" in compiler:
        for router, accelerator in _LANE_ACCELERATOR_COMMAND.items():
            if accelerator is None:
                continue
            command_name, command_args = accelerator
            if command_name in commands:
                continue
            probe_environment = _controlled_probe_environment(environment, router)
            if _command_path(command_name, probe_environment) is None:
                continue
            try:
                commands[command_name] = _command_identity(
                    command_name, command_args, environment=probe_environment
                )
            except CacheError:
                continue
    result = dict(compiler)
    result["commands"] = commands
    return result


def _evict_after_publish(
    request: ToolchainRequest,
    tool: str,
    key: str,
    *,
    selected_keys: Mapping[str, str],
    max_gb: float,
    environment: Mapping[str, str] | None = None,
    output=None,
) -> dict[str, list[str]] | None:
    """Enforce ``FES_TOOLCHAIN_CACHE_MAX_GB`` by evicting oldest unpinned installs.

    Installs pinned at ``origin/main`` or ``HEAD`` stay, and so does every
    install *request*'s lock selects: bootstrap releases each install's lock
    once it is published or hit, and the producer resolves them only after
    the last tool, so nothing holds this build's earlier installs yet. Its
    lock may also be uncommitted or outside the checkout.
    """

    env = dict(os.environ if environment is None else environment)
    env.update(request.environment)
    stream = sys.stderr if output is None else output
    try:
        refs = _eviction_refs(request.root)
        evict_compiler = _compiler_for_post_publish_eviction(request.compiler_identity, env)
        protected = {
            (name, value): "selected by this build's lock"
            for name, value in selected_keys.items()
        }
        protected[(tool, key)] = "just published"
        return prune(
            request.cache_root,
            request.root,
            keep_days=None,
            ref=refs[0],
            apply=True,
            legacy_slots=False,
            max_gb=max_gb,
            hip_architectures=request.hip_architectures,
            cuda_architectures=request.cuda_architectures,
            environment=env,
            host=request.host_identity,
            compiler=evict_compiler,
            output=stream,
            _extra_refs=refs[1:],
            _protected_installs=protected,
            _exclude_transient_build_trees=frozenset({(tool, key)}),
        )
    except (CacheError, OSError) as exc:
        print(f"toolchain-cache: skipping post-publish LRU eviction: {exc}", file=stream)
        return None


def prune(
    cache_root: Path,
    root: Path,
    *,
    keep_days: float | None = 14.0,
    ref: str = "origin/main",
    apply: bool = False,
    legacy_slots: bool = False,
    max_gb: float | None = None,
    gpu_routers: Sequence[str] | None = None,
    hip_architectures: str | None = None,
    cuda_architectures: str | None = None,
    environment: Mapping[str, str] | None = None,
    host: Mapping[str, Any] | None = None,
    compiler: Mapping[str, Any] | None = None,
    now: float | None = None,
    output=None,
    _extra_refs: Sequence[str] = (),
    _protected_installs: Mapping[tuple[str, str], str] | None = None,
    _exclude_transient_build_trees: frozenset[tuple[str, str]] = frozenset(),
) -> dict[str, list[str]]:
    """Remove installs that no lock on *ref* needs and nobody used lately.

    An install is kept when its pins appear in a ``toolchain.lock`` at *ref*
    and it was built from *ref*'s bootstrap.sh on this host with this
    compiler inventory, or when its lock file (stamped by every consumer and
    build) is younger than *keep_days*. When *max_gb* (or
    ``FES_TOOLCHAIN_CACHE_MAX_GB``) is set, any remaining unpinned installs
    are evicted least-recently-used first until the retained cache size is at
    or below *max_gb* GiB; pinned, binary-pinned, and held installs are never
    evicted. For GPU tools (``nextpnr``), pinned retention also requires
    matching the configuration, accelerator compiler, and backend environment
    of one of the kept *gpu_routers* lanes, so obsolete lane or accelerator
    upgrades age out via *keep_days* or *max_gb*. By default the kept lanes
    are every lane this host can build: ``OFF``, plus ``HIP`` when ``hipcc``
    and ``CUDA`` when ``nvcc`` is present (in *compiler*, or else on
    ``PATH``). A held lock always keeps an install. A directory without
    ready.json whose lock is free is a failed build and is removed. Legacy
    per-lock ``slots/`` are only considered with *legacy_slots*; their readers
    took no lock, so their binaries' access times stand in for last use.
    Nothing is removed unless *apply* is set.
    """

    output = sys.stdout if output is None else output
    cache_root = _absolute(Path(cache_root), "cache root")
    _check_no_symlink_components(cache_root, allow_missing=False)
    ensure_cache_root(cache_root)
    if keep_days is not None:
        if isinstance(keep_days, bool) or not math.isfinite(keep_days) or keep_days < 0:
            raise CacheError("keep-days must not be negative")
    if legacy_slots and (keep_days is None or keep_days < LEGACY_MIN_KEEP_DAYS):
        # relatime refreshes an access time at most once a day, so a shorter
        # window could remove a slot an old checkout is still reading.
        raise CacheError(f"legacy slots need keep-days of at least {LEGACY_MIN_KEEP_DAYS}")
    env = dict(os.environ if environment is None else environment)
    cap_gb = _parse_max_gb(max_gb, env)
    cap_bytes = None if cap_gb is None else cap_gb * 2**30
    routers = _normalise_gpu_routers(gpu_routers, environment=env, compiler=compiler)
    gpu_configurations = _prune_gpu_configurations(
        routers,
        environment=env,
        hip_architectures=hip_architectures,
        cuda_architectures=cuda_architectures,
    )
    now = time.time() if now is None else now
    horizon = None if keep_days is None else now - keep_days * 86400
    # Each ref's (name, referenced pins, binary pins, recipe); an install
    # pinned at any of them is kept.
    pinning_refs = [
        (name, referenced_pins(root, name), referenced_binary_pins(root, name), referenced_recipe(root, name))
        for name in (ref, *_extra_refs)
    ]
    protected = dict(_protected_installs or {})
    host = host_identity() if host is None else host
    base_compiler = _base_compiler(
        compiler_inventory(DEFAULT_GPU_ROUTER, environment=env) if compiler is None else compiler
    )
    gpu_lanes = _prune_gpu_lanes(
        gpu_configurations,
        environment=env,
        compiler=compiler,
    )
    report: dict[str, list[str]] = {"kept": [], "removed": [], "busy": []}
    freed = 0
    retained_bytes = 0
    # (used_timestamp, label, directory, lock, size_bytes, is_legacy)
    lru_candidates: list[tuple[float, str, Path, Path, int, bool]] = []

    def install_bytes(directory: Path, tool: str | None = None, key: str | None = None) -> int:
        if tool is not None and key is not None and (tool, key) in _exclude_transient_build_trees:
            return _tree_bytes(directory, skip_top_dirs=frozenset({"src", "build"}))
        return _tree_bytes(directory)

    def remove(path: Path, lock: Path, label: str, reason: str, *, size: int | None = None) -> bool:
        nonlocal freed
        entry_size = _tree_bytes(path) if size is None else size
        if not apply:
            if _lock_is_free(lock):
                freed += entry_size
                print(f"would remove: {label} ({reason}, {entry_size / 2**30:.1f} GiB)", file=output)
                report["removed"].append(label)
                return True
            print(f"busy, would skip: {label}", file=output)
            report["busy"].append(label)
            return False
        descriptor = _open_lock(lock)
        try:
            try:
                fcntl.flock(descriptor, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError:
                print(f"busy, skipped: {label}", file=output)
                report["busy"].append(label)
                return False
            aside = path.with_name(f".prune-{path.name}-{os.getpid()}")
            try:
                os.rename(path, aside)
            except FileNotFoundError:
                return True
            _remove_tree(aside)
        finally:
            os.close(descriptor)
        freed += entry_size
        print(f"removed: {label} ({reason}, {entry_size / 2**30:.1f} GiB)", file=output)
        report["removed"].append(label)
        return True

    tools_root = cache_root / "tools"
    for tool in TOOLS:
        parent = tools_root / tool
        if not parent.is_dir():
            continue
        freed += _reclaim_tombstones(parent, apply=apply, report=report, output=output)
        for directory in sorted(parent.iterdir()):
            if directory.name.startswith(".") or directory.is_symlink() or not directory.is_dir():
                continue
            label = f"tools/{tool}/{directory.name}"
            lock = cache_root / "locks" / f"{directory.name}.lock"
            ready = directory / "ready.json"
            if not ready.is_file():
                if not remove(directory, lock, label, "partial build") and cap_bytes is not None:
                    retained_bytes += install_bytes(directory, tool, directory.name)
                continue
            try:
                manifest = read_manifest(ready)
            except CacheError as exc:
                if not remove(directory, lock, label, f"unreadable manifest: {exc}") and cap_bytes is not None:
                    retained_bytes += install_bytes(directory, tool, directory.name)
                continue
            reason = protected.get((tool, directory.name))
            if reason is not None:
                print(f"kept: {label} ({reason})", file=output)
                report["kept"].append(label)
                if cap_bytes is not None:
                    retained_bytes += install_bytes(directory, tool, directory.name)
                continue
            install_pins = (tool, _manifest_pins(manifest))
            commit, digest = manifest.record.get("commit"), manifest.record.get("sha256")
            binary_ref = next(
                (
                    name
                    for name, references, binary_pins, _recipe in pinning_refs
                    if install_pins in references
                    and isinstance(commit, str)
                    and isinstance(digest, str)
                    and (tool, commit, digest) in binary_pins
                ),
                None,
            )
            if binary_ref is not None:
                # A binary-pinned consumer deliberately selects this install
                # independently of today's provisioning recipe/compiler.
                print(f"kept: {label} (binary-pinned at {binary_ref})", file=output)
                report["kept"].append(label)
                if cap_bytes is not None:
                    retained_bytes += install_bytes(directory, tool, directory.name)
                continue
            pinned_ref = next(
                (
                    name
                    for name, references, _binary_pins, recipe in pinning_refs
                    if install_pins in references and manifest.build.get("recipe") == recipe
                ),
                None,
            )
            if (
                pinned_ref is not None
                and manifest.build.get("host") == dict(host)
                and _compiler_family(manifest.build.get("compiler", {})) == _compiler_family(base_compiler)
                and (tool not in GPU_TOOLS or _matches_gpu_lane(manifest, gpu_lanes))
            ):
                print(f"kept: {label} (pinned at {pinned_ref})", file=output)
                report["kept"].append(label)
                if cap_bytes is not None:
                    retained_bytes += install_bytes(directory, tool, directory.name)
                continue
            try:
                used = (lock if lock.exists() else ready).stat().st_mtime
            except OSError:
                used = 0.0
            if horizon is None or used >= horizon:
                if cap_bytes is None:
                    print(f"kept: {label} (used {(now - used) / 86400:.1f} days ago)", file=output)
                    report["kept"].append(label)
                else:
                    entry_size = install_bytes(directory, tool, directory.name)
                    retained_bytes += entry_size
                    lru_candidates.append((used, label, directory, lock, entry_size, False))
                continue
            if not remove(directory, lock, label, f"unused for {(now - used) / 86400:.1f} days") and cap_bytes is not None:
                retained_bytes += install_bytes(directory, tool, directory.name)

    slots = cache_root / "slots"
    if legacy_slots and slots.is_dir():
        freed += _reclaim_tombstones(slots, apply=apply, report=report, output=output)
        for directory in sorted(slots.iterdir()):
            if directory.name.startswith(".") or directory.is_symlink() or not directory.is_dir():
                continue
            label = f"slots/{directory.name}"
            lock = cache_root / "locks" / f"{directory.name}.lock"
            used = 0.0
            for path in (directory / "ready.json", *sorted((directory / "install" / "bin").glob("*"))):
                try:
                    info = path.lstat()
                except OSError:
                    continue
                used = max(used, info.st_atime, info.st_mtime)
            if horizon is None or used >= horizon:
                if cap_bytes is None:
                    print(f"kept: {label} (legacy slot used {(now - used) / 86400:.1f} days ago)", file=output)
                    report["kept"].append(label)
                else:
                    entry_size = _tree_bytes(directory)
                    retained_bytes += entry_size
                    lru_candidates.append((used, label, directory, lock, entry_size, True))
                continue
            if not remove(directory, lock, label, "legacy slot") and cap_bytes is not None:
                retained_bytes += _tree_bytes(directory)

    if cap_bytes is not None:
        lru_candidates.sort(key=lambda item: (item[0], item[1]))
        for used, label, directory, lock, entry_size, is_legacy in lru_candidates:
            if retained_bytes > cap_bytes:
                age_days = (now - used) / 86400
                reason = (
                    f"legacy slot over {cap_gb:g} GiB cap"
                    if is_legacy
                    else f"over {cap_gb:g} GiB cap, unused for {age_days:.1f} days"
                )
                if remove(directory, lock, label, reason, size=entry_size):
                    retained_bytes -= entry_size
                continue
            if is_legacy:
                print(f"kept: {label} (legacy slot used {(now - used) / 86400:.1f} days ago)", file=output)
            else:
                print(f"kept: {label} (used {(now - used) / 86400:.1f} days ago)", file=output)
            report["kept"].append(label)
        if retained_bytes > cap_bytes:
            print(
                f"note: retained {retained_bytes / 2**30:.1f} GiB exceeds {cap_gb:g} GiB cap "
                "(pinned or in-use installs are never evicted)",
                file=output,
            )

    if apply:
        print(f"freed {freed / 2**30:.1f} GiB", file=output)
    else:
        print(f"would free {freed / 2**30:.1f} GiB; dry run, pass --apply to remove", file=output)
    return report


def _prune_main(argv: list[str]) -> int:
    import argparse

    parser = argparse.ArgumentParser(prog="toolchain_cache_maintenance.py prune", description=prune.__doc__)
    parser.add_argument("--root", required=True, type=Path, help="the misteross tree whose locks are read")
    parser.add_argument("--cache", dest="cache_root", required=True, type=Path)
    parser.add_argument("--keep-days", type=float, default=14.0)
    parser.add_argument(
        "--max-gb",
        type=float,
        default=None,
        help="maximum retained cache size in GiB; evicts oldest unpinned installs first "
        "(defaults to FES_TOOLCHAIN_CACHE_MAX_GB if set)",
    )
    parser.add_argument("--ref", default="origin/main", help="the Git ref whose toolchain.lock files are kept")
    parser.add_argument(
        "--gpu-router",
        dest="gpu_routers",
        action="append",
        default=None,
        help="GPU lane to keep as pinned for GPU tools (repeatable; defaults to every lane this host "
        "can build: OFF, plus HIP with hipcc and CUDA with nvcc on PATH)",
    )
    parser.add_argument(
        "--hip-architectures",
        default=None,
        help="HIP device architecture list for kept HIP lanes (defaults to FES_TOOLCHAIN_HIP_ARCHITECTURES)",
    )
    parser.add_argument(
        "--cuda-architectures",
        default=None,
        help="CUDA device architecture list for kept CUDA lanes (defaults to FES_TOOLCHAIN_CUDA_ARCHITECTURES)",
    )
    parser.add_argument("--apply", action="store_true", help="remove; without it, only report")
    parser.add_argument("--legacy-slots", action="store_true", help="also prune per-lock slots/ from schema 1")
    args = parser.parse_args(argv)
    prune(
        args.cache_root,
        args.root,
        keep_days=args.keep_days,
        ref=args.ref,
        apply=args.apply,
        legacy_slots=args.legacy_slots,
        max_gb=args.max_gb,
        gpu_routers=args.gpu_routers,
        hip_architectures=args.hip_architectures,
        cuda_architectures=args.cuda_architectures,
    )
    return 0


def _after_publish_main() -> int:
    """Validate a publisher's resolved request before considering deletion."""
    try:
        data = json.load(sys.stdin)
        fields = {"version", "root", "lock_path", "cache_root", "gpu_router",
                  "hip_architectures", "cuda_architectures", "host_identity",
                  "compiler_identity", "environment", "tool", "key", "selected_keys", "max_gb"}
        if not isinstance(data, dict) or set(data) != fields or type(data["version"]) is not int or data["version"] != 1:
            raise CacheError("invalid post-publish request")
        for name in ("root", "lock_path", "cache_root"):
            if not isinstance(data[name], str) or not Path(data[name]).is_absolute():
                raise CacheError(f"invalid post-publish {name}")
        for name in ("gpu_router", "hip_architectures", "cuda_architectures"):
            if not isinstance(data[name], str):
                raise CacheError(f"invalid post-publish {name}")
        for name in ("host_identity", "compiler_identity", "environment", "selected_keys"):
            if not isinstance(data[name], dict):
                raise CacheError(f"invalid post-publish {name}")
        if any(not isinstance(k, str) or not isinstance(v, str)
               for k, v in data["environment"].items()):
            raise CacheError("invalid post-publish environment")
        if any(not isinstance(data["host_identity"].get(name), str) or not data["host_identity"][name]
               for name in ("system", "machine", "libc")):
            raise CacheError("invalid post-publish host identity")
        commands = data["compiler_identity"].get("commands")
        if not isinstance(commands, dict) or not commands or any(
            not isinstance(name, str) or not isinstance(record, dict)
            for name, record in commands.items()
        ):
            raise CacheError("invalid post-publish compiler identity")
        _normalise_lane_configuration(data["gpu_router"], data["hip_architectures"], data["cuda_architectures"])
        keys = data["selected_keys"]
        if set(keys) != set(TOOLS) or any(not isinstance(k, str) or not re.fullmatch(r"[0-9a-f]{64}", k) for k in keys.values()):
            raise CacheError("invalid post-publish selected keys")
        if data["tool"] not in TOOLS or data["key"] != keys[data["tool"]]:
            raise CacheError("invalid post-publish published key")
        cap = _parse_max_gb(data["max_gb"], {})
        if cap is None:
            raise CacheError("missing post-publish max-gb")
        request = ToolchainRequest(
            root=Path(data["root"]), lock_path=Path(data["lock_path"]),
            cache_root=Path(data["cache_root"]), gpu_router=data["gpu_router"],
            hip_architectures=data["hip_architectures"], cuda_architectures=data["cuda_architectures"],
            host_identity=data["host_identity"], compiler_identity=data["compiler_identity"],
            environment=data["environment"],
        )
        _evict_after_publish(request, data["tool"], data["key"], selected_keys=keys,
                             max_gb=cap, environment=data["environment"])
        return 0
    except (CacheError, OSError, ValueError, TypeError, KeyError, json.JSONDecodeError) as exc:
        print(f"toolchain-cache: skipping post-publish LRU eviction: {exc}", file=sys.stderr)
        return 2


def main(argv: list[str]) -> int:
    try:
        if argv == ["after-publish"]:
            return _after_publish_main()
        if argv and argv[0] == "prune":
            return _prune_main(argv[1:])
        raise CacheError("expected prune or after-publish")
    except CacheError as exc:
        print(f"toolchain-cache: {exc}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
