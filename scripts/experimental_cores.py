#!/usr/bin/env python3
"""Build cores as their repositories move, and publish each to the experimental cores feed.

ADR 0017: a commit on a core's published branch reaches this feed once its
build passes timing and seal. It needs no pin PR, nightly or kit test. One
`run` looks at every DE25 core, builds every core whose commit or inputs moved
since its last result, a fresh push first, and publishes each as it finishes.
`scripts/powerboat/experimental-cores.sh` and its timer call a pass on a fixed
schedule. A core whose last result is for the same commit and inputs is left
alone. A failed commit is recorded and not tried again until those inputs
change, except one retry of a clearly transient infrastructure error.

What is watched:
- each repository `config/cores.toml` pins: a port's `fes` branch, a family's
  `main`;
- a core still built from fes: the files it owns (`core_ownership`) on fes main.

A core that nightly already lists at the same commit is not built again.
Each core is sealed on its own Quartus job; one core's seal does not rebuild
another.
"""
import argparse
import collections
import concurrent.futures
from dataclasses import dataclass
import json
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import time
import tomllib

import core_ownership
from core_dev_accept import candidate_arguments
import cores
import nightly_catalog as catalog
import nightly_qualification as nq
import recipes


SOURCE_ID = "org.fes.experimental"
CHANNEL = "experimental"
# v2/experimental holds test OS images, so this feed has a directory of its own.
LIVE_NAME = "experimental-cores"
KEEP_GENERATIONS = 3
HOME = Path.home() / ".local/share/fes-catalog/experimental"
BOARD, PLATFORM = cores.BOARD, cores.PLATFORM
# At most as many builds at a time as the nightly, so a pass leaves a Quartus slot.
BUILDS = nq.BUILDS[BOARD]
# First attempt plus one retry, and only for a transient infrastructure error.
TRANSIENT_TRIES = 2
# The timer is four times a day; this also stops a leftover short-interval timer.
MIN_GAP_SECONDS = 5 * 3600
ERRORS = (*nq.CELL_ERRORS, KeyError)
# Timing, seal and producer failures stay failed until the inputs change.
PERMANENT_MARKERS = (
    "timing not met", "timing failed", "setup timing", "hold timing",
    "seal failed", "not sealed", "seal check", "unsealed",
    "already incompatible", "diagnostic core", "producer selected",
)
# Host, network, disk and queue faults that can succeed on a later try.
TRANSIENT_MARKERS = (
    "no space left on device", "disk quota exceeded", "gib free, under",
    "connection refused", "connection reset", "connection timed out",
    "connection closed", "network is unreachable", "no route to host",
    "temporary failure in name resolution", "name or service not known",
    "could not resolve hostname", "host is unreachable", "broken pipe",
    "kex_exchange_identification", "ssh_exchange_identification",
    "operation timed out", "i/o timeout", "resource temporarily unavailable",
    "could not place a dispatch claim", "other-host-ready",
)


@dataclass(frozen=True)
class Target:
    """A core at the commit its source stands at now."""
    recipe: recipes.Format2Recipe
    commit: str
    pinned: str  # the commit the distribution pins
    repo: str = ""  # empty for a core built from fes
    port: cores.Port | None = None
    native: dict | None = None

    @property
    def core(self):
        return self.recipe.core_id


def say(*words):
    print(*words, flush=True)


def branch_head(repo, branch):
    lines = subprocess.check_output(["git", "ls-remote", repo, "refs/heads/" + branch], text=True,
                                    timeout=120).split()
    if len(lines) != 2:
        raise ValueError(f"{repo} has no branch {branch}")
    return lines[0]


def head_registry(output, pinned=cores.REGISTRY):
    """A copy of the core registry with every pin at its branch's head.

    Returns the pinned commit of each repository and the repositories that
    could not be read, which keep their pin in the copy.
    """
    shutil.copyfile(pinned, output)
    ports, natives = cores._read(pinned)
    commits = {row.repo: row.commit for row in ports + natives}
    branches = {**{row.repo: "main" for row in natives},
                **{row.repo: cores.mister_port.PORT_BRANCH for row in ports}}
    unread = set()
    for repo, branch in branches.items():
        try:
            cores.move_pin(repo, branch_head(repo, branch), output)
        except ERRORS as error:
            unread.add(repo)
            say(f"{repo}: not read this time: {error}")
    return commits, unread


def targets(home, sha, registry, commits, unread):
    """Every DE25 core by id, and the repositories that are unknown this time."""
    found = {}
    every = {board: recipes.load_recipes(board=board, cores_path=registry) for board in recipes.BOARDS}
    fes_pin = tomllib.loads((cores.DISTRIBUTION / "config/fes.toml").read_text())["commit"]
    ports = cores.by_core(registry)
    for core, recipe in every[BOARD].items():
        port = ports.get(core)
        if port is None:
            found[core] = Target(recipe, sha, fes_pin)
        elif port.repo not in unread:
            found[core] = Target(recipe, port.commit, commits[port.repo], port.repo, port)
    (home / nq.ASSEMBLIES).mkdir(exist_ok=True)
    families = [family for family in cores.natives(registry) if family.repo not in unread]
    cells, errors = nq.native_cells(home, sha, every, families)
    for family in families:
        if family.family in errors:
            say(f"{family.family}: not built this time: {errors[family.family]}")
            unread = unread | {family.repo}
            # The rest of the pass reads this copy, and the pinned commit is known to be sound.
            cores.move_pin(family.repo, commits[family.repo], registry)
    for name, native in cells.items():
        board, core = name.split("/", 1)
        if board == BOARD:
            found[core] = Target(every[board][core], native["commit"], commits[native["repo"]],
                                 native["repo"], native=native)
    return found, unread


def moved(target, base):
    """Whether the core's commit or inputs changed since base, a recorded result."""
    if base.get("repo", "") != target.repo:
        return True
    recipe = core_ownership.recipe_digest(target.recipe)
    if base.get("recipe") not in (None, recipe):
        return True
    if target.repo:
        return base["commit"] != target.commit
    return bool(core_ownership.owned_changes(target.recipe, base["commit"], target.commit))


def error_text(error):
    """The failure without a trailing build-log path, so log text cannot reclassify it."""
    text = str(error)
    marker = "; build log "
    if marker in text:
        text = text.split(marker, 1)[0]
    return text


def is_transient(error):
    """Whether this failure is a host, network, disk or queue fault, not a core result."""
    if isinstance(error, (TimeoutError, ConnectionError, subprocess.TimeoutExpired)):
        return True
    if isinstance(error, subprocess.CalledProcessError) and error.returncode in (255, 76):
        return True
    # build_package wraps a remote nonzero exit as ValueError and keeps returncode.
    if getattr(error, "returncode", None) in (255, 76):
        return True
    text = error_text(error).lower()
    if any(marker in text for marker in PERMANENT_MARKERS):
        return False
    if text in ("build ended with 255", "build ended with 76"):
        return True
    if isinstance(error, OSError) and getattr(error, "errno", None) in {28, 11, 110, 101, 104, 111, 113}:
        return True
    return any(marker in text for marker in TRANSIENT_MARKERS)


def wanted(target, cell, nightly):
    """Whether to build target now. nightly is the core's row in the live nightly, if any."""
    base = cell.get("built")
    if base is None and nightly is not None:
        source = nightly.get("source") or {}
        same_repo = target.repo and source.get("repo") == target.repo
        base = dict(repo=target.repo, commit=source["commit"] if same_repo else target.pinned)
    if base is not None and not moved(target, base):
        return False
    tried = cell.get("tried")
    if tried is None or moved(target, tried):
        return True
    return bool(tried.get("transient")) and tried.get("count", 1) < TRANSIENT_TRIES


def note_pushes(cells, found):
    """Record since when each core's source stands where it does now. 0: since before the first run."""
    first = not any("seen" in cell for cell in cells.values())
    for core, target in found.items():
        cell = cells.setdefault(core, {})
        seen = cell.get("seen")
        if seen is None or moved(target, seen):
            cell["seen"] = dict(repo=target.repo, commit=target.commit, at=0 if first else time.time(),
                                recipe=core_ownership.recipe_digest(target.recipe))


def in_order(due, cells):
    """The cores to build, in order, and how many of them were just pushed.

    A fresh push goes first. Then come the cores that were already waiting when
    the job was first run, and last the one retry of a transient failure. In each
    group repositories take turns, so a family of many cores can't hold up the rest.
    """
    def group(target):
        cell = cells.get(target.core, {})
        if "tried" in cell and not moved(target, cell["tried"]):
            return 2
        return 0 if cell.get("seen", {}).get("at") else 1
    turn, seen = {}, collections.Counter()
    groups = {target.core: group(target) for target in due}
    for target in sorted(due, key=lambda t: t.core):
        place = groups[target.core], target.repo
        turn[target.core] = seen[place]
        seen[place] += 1
    ordered = sorted(due, key=lambda t: (groups[t.core], last_try(cells.get(t.core, {})), turn[t.core], t.core))
    return ordered, sum(group == 0 for group in groups.values())


def catalog_row(target, official):
    """The core's catalog row, from its fork or from the official spec."""
    if target.port is not None:
        row = cores.fetch_catalog_row(target.port, recipes.TOOLCHAIN_CACHE_ROOT)
    else:
        row = dict(official[target.core])
        if target.native:
            row["source"] = dict(repo=target.repo, commit=target.commit)
    # Kits leave a held-back core off Home. Whoever installs one from this
    # feed asked for it.
    return dict(row, release_scope="v2")


def build(home, sha, target, row):
    """Build target and keep it with its row. Returns the record of the kept build."""
    base = home / "builds"
    base.mkdir(exist_ok=True)
    (home / "logs").mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory(dir=base, prefix=".build-") as tmp:
        root = Path(tmp) / "package"
        pin = (target.repo, target.commit) if target.port else None
        nq.build_checked(sha, target.recipe, root, home / "logs" / (target.core + ".log"),
                         nq.REMOTE_BUILD_SECONDS, target.native, pin,
                         label="experimental-" + target.core)
        provenance = {}
        candidate_arguments(root / "prepared.json", provenance, board=BOARD, native=target.native)
        # The spec's own files may change under a later checkout, so keep copies.
        for field in ("icon", "options_file"):
            if row.get(field):
                name = field + Path(row[field]).suffix
                shutil.copyfile(row[field], root / name)
                row = dict(row, **{field: name})
        nq.write(root / "row.json", nq.encoded(dict(row, archive="core.fcore")))
        name = f"{target.core}-{target.commit[:12]}-{provenance['package_id'][:12]}"
        kept = base / name
        if kept.exists():
            remove(kept)
        root.rename(kept)
    return dict(repo=target.repo, commit=target.commit, path=name, package_id=provenance["package_id"],
                recipe=core_ownership.recipe_digest(target.recipe), at=time.time())


def remove(folder):
    """Delete a kept build. Its package files are read-only."""
    for path in [folder, *folder.rglob("*")]:
        if not path.is_symlink():
            path.chmod(path.stat().st_mode | (0o700 if path.is_dir() else 0o200))
    shutil.rmtree(folder)


def kept_row(home, built):
    root = home / "builds" / built["path"]
    row = nq.read(root / "row.json")
    return dict(row, **{field: str(root / row[field]) for field in ("archive", "icon", "options_file")
                        if row.get(field)})


class Feed:
    """The kept builds and the live feed made of them."""

    def __init__(self, home, key, channel_key, root_pubkey, host, origin_root=catalog.ORIGIN_ROOT, publisher=None):
        self.home, self.key, self.channel_key, self.root_pubkey = home, key, channel_key, root_pubkey
        self.host, self.origin_root, self.publisher = host, origin_root, publisher
        self.path = home / "state.json"
        self.state = nq.read(self.path) if self.path.exists() else dict(cells={}, live={})

    def save(self):
        nq.write(self.path, (json.dumps(self.state, indent=2, sort_keys=True) + "\n").encode())

    def cell(self, core):
        return self.state["cells"].setdefault(core, {})

    def builds(self):
        return {core: cell["built"] for core, cell in self.state["cells"].items() if "built" in cell}

    def failed(self, target, error):
        cell = self.cell(target.core)
        tried = cell.get("tried")
        count = tried["count"] + 1 if tried and not moved(target, tried) else 1
        transient = is_transient(error)
        cell["tried"] = dict(repo=target.repo, commit=target.commit, count=count, at=time.time(),
                             recipe=core_ownership.recipe_digest(target.recipe),
                             transient=transient, error=str(error)[-2000:])
        self.save()
        kind = "transient" if transient else "failed"
        say(f"{target.core} {target.commit[:12]}: {kind} ({count}): {error}")

    def sign(self, builds, output):
        """A signed and checked feed of these builds."""
        spec = dict(publisher_id=SOURCE_ID, channel=CHANNEL,
                    cores=[kept_row(self.home, built) for _, built in sorted(builds.items())])
        with tempfile.TemporaryDirectory(dir=output.parent) as tmp:
            return catalog.sign_feed(spec, tmp, self.key, self.channel_key, self.root_pubkey, output,
                                     self.publisher)[0]

    def drop(self, known, unread):
        """Take out cores that are no longer listed. A repository that can't be read now keeps its cores."""
        for core, built in self.builds().items():
            if core not in known and built["repo"] not in unread:
                say(f"{core}: no longer a DE25 core, taken out")
                del self.state["cells"][core]
        self.save()

    def publish(self, target=None, built=None):
        """Put the kept builds live, with target's new one if it is given.

        A new build that can't be published is dropped, and the core keeps its
        last one. A failed upload is tried again by the next run.
        """
        builds = self.builds()
        if target:
            builds[target.core] = built
        packages = {core: build["package_id"] for core, build in builds.items()}
        with tempfile.TemporaryDirectory(dir=self.home) as tmp:
            if target:
                try:
                    feed = self.sign(builds, Path(tmp) / "feed")
                except ERRORS as error:
                    self.failed(target, error)
                    return
                cell = self.cell(target.core)
                cell.pop("tried", None)
                cell["built"] = built
                self.save()
                say(f"{target.core} {target.commit[:12]}: built {built['package_id'][:12]}")
            if packages == self.state["live"]:
                return
            if not target:
                feed = self.sign(builds, Path(tmp) / "feed")  # Empty when the last core has left.
            gone = [f"cores/{PLATFORM}/{core}" for core in set(self.state["live"]) - set(packages)]
            result = catalog.upload(feed, self.host, self.origin_root, gone, name=LIVE_NAME, keep=KEEP_GENERATIONS)
        self.state["live"] = packages
        self.save()
        say(f"live: {len(packages)} cores, {result['generation']}")

    def prune(self):
        """Delete builds that were replaced or never finished. Nothing may be building."""
        kept = {built["path"] for built in self.builds().values()}
        for path in (self.home / "builds").glob("*"):
            if path.name not in kept:
                remove(path)


def too_soon(state, now, force):
    last = state.get("last_pass_at")
    return not force and last is not None and now - last < MIN_GAP_SECONDS


def run(home, feed, live_nightly=catalog.LIVE, jobs=BUILDS, retry=(), dry_run=False, force=False):
    if jobs < 1:
        raise ValueError("jobs must be at least 1")
    if not dry_run and too_soon(feed.state, time.time(), force or bool(retry)):
        say("last pass finished too recently; next pass waits for the schedule")
        return
    sha = nq.git("rev-parse", "HEAD")
    with tempfile.TemporaryDirectory(dir=home) as tmp:
        registry = Path(tmp) / "cores.toml"
        commits, unread = head_registry(registry)
        found, unread = targets(home, sha, registry, commits, unread)
        options = {}
        for family in cores.natives(registry):
            if family.repo in unread:
                continue
            try:
                options.update(catalog.family_options(tmp, [family]))
            except ERRORS as error:
                say(f"{family.family}: not built this time: {error}")
                unread = unread | {family.repo}
                found = {core: target for core, target in found.items() if target.repo != family.repo}
        spec_path = catalog.SPEC
        official = {row["core_id"]: row for row in catalog.official_rows(
            spec_path, catalog.official_spec(spec_path), options)
            if row.get("compatibility", {}).get("platform") == PLATFORM}
        found = {core: target for core, target in found.items() if target.port or core in official}
        nightly = {row["core_id"]: row for row in catalog.read_live(
            live_nightly, feed.root_pubkey, feed.publisher).get("cores") or []
            if row["compatibility"]["platform"] == PLATFORM}
        for core in retry:
            feed.cell(core).pop("tried", None)
        due = [target for core, target in found.items()
               if wanted(target, feed.state["cells"].get(core, {}), nightly.get(core))]
        note_pushes(feed.state["cells"], found)
        due, _pushed = in_order(due, feed.state["cells"])
        say(f"fes {sha[:12]}: {len(found)} cores, {len(due)} to build: " + ", ".join(t.core for t in due))
        if dry_run:
            return
        feed.drop(found, unread)
        feed.publish()  # What an earlier upload failure left behind.
        pending = list(due)
        retried = set()
        unsent = None

        def queue_retry(target):
            tried = feed.cell(target.core).get("tried") or {}
            if (target.core not in retried and tried.get("transient")
                    and tried.get("count", 0) < TRANSIENT_TRIES):
                retried.add(target.core)
                pending.append(target)
                say(f"{target.core} {target.commit[:12]}: transient failure, one retry this pass")

        with concurrent.futures.ThreadPoolExecutor(jobs) as pool:
            running = {}

            def start_ready():
                while pending and len(running) < jobs:
                    target = pending.pop(0)
                    try:
                        row = catalog_row(target, official)
                        if row["standing"] == "diagnostic":
                            raise ValueError("a diagnostic core is not published")
                    except ERRORS as error:
                        feed.failed(target, error)
                        queue_retry(target)
                        continue
                    say(f"{target.core} {target.commit[:12]}: building")
                    running[pool.submit(build, home, sha, target, row)] = target

            start_ready()
            while running:
                done, _ = concurrent.futures.wait(running, return_when=concurrent.futures.FIRST_COMPLETED)
                for future in done:
                    target = running.pop(future)
                    try:
                        built = future.result()
                    except ERRORS as error:
                        feed.failed(target, error)
                        queue_retry(target)
                        continue
                    try:
                        feed.publish(target, built)
                    except ERRORS as error:
                        unsent = error
                start_ready()
        feed.prune()
        prune_assemblies(home, registry)
        feed.state["last_pass_at"] = time.time()
        feed.save()
        if unsent:
            raise unsent


def last_try(cell):
    """When a core was last built or tried, as a number that sorts."""
    return max((cell[key]["at"] for key in ("built", "tried") if key in cell), default=0)


def prune_assemblies(home, registry):
    """Keep only the assembled trees of the families' current commits."""
    keep = {nq.digest(nq.encoded([family.repo, family.commit])) for family in cores.natives(registry)}
    for path in (home / nq.ASSEMBLIES).iterdir():
        if path.name.removesuffix(".json") not in keep:
            shutil.rmtree(path) if path.is_dir() else path.unlink()


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--home", type=Path, default=HOME, help="kept builds, state and logs (default: %(default)s)")
    parser.add_argument("--key", type=Path, required=True, help="the experimental feed's signing key")
    parser.add_argument("--channel-key", type=Path, required=True,
                        help="directory holding channel-key.json and its root signature")
    parser.add_argument("--root-pubkey", required=True, help="pinned official public key (hex)")
    parser.add_argument("--host", required=True, help="the catalog origin, by SSH")
    parser.add_argument("--jobs", type=int, default=BUILDS, help="cores built at a time (default: %(default)s)")
    parser.add_argument("--retry", action="append", default=[], metavar="CORE",
                        help="try a core again after a recorded failure at its commit")
    parser.add_argument("--force", action="store_true",
                        help="run even if the last pass finished inside the minimum gap")
    parser.add_argument("--dry-run", action="store_true", help="only say what would be built")
    args = parser.parse_args()
    args.home.mkdir(parents=True, exist_ok=True)
    home = args.home.resolve()
    feed = Feed(home, args.key.resolve(), args.channel_key.resolve(), args.root_pubkey, args.host)
    run(home, feed, jobs=args.jobs, retry=args.retry, dry_run=args.dry_run, force=args.force)
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except ERRORS as error:
        sys.exit("experimental cores: " + str(error))
