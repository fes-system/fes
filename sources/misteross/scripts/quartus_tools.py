"""Quartus discovery, authenticated against a core's quartus.lock.

Each Quartus producer names its core's lock (cores/<core>/quartus.lock). The lock
holds the exact `quartus_sh --version` line, the edition, the device family and
the sha256 of quartus_sh, and, for a core whose Yosys front end has no
toolchain.lock of its own, the Yosys commit and binary digest:

    [quartus]
    edition = "lite"
    version = "Version 17.0.2 Build 602 07/19/2017 SJ Lite Edition"
    device_family = "cyclonev"
    quartus_sh_sha256 = "<64 hex>"

    [yosys]
    commit = "<40 hex>"
    sha256 = "<64 hex>"

Every version string a producer writes (QSF, QPF, compiler label, toolchain
text) is derived from the lock, so moving a lock forward moves them all.

This module also owns the Quartus lease (see "Quartus lease" below): every run
of a licensed Quartus holds one slot of its host's pool for its edition.
locate_quartus takes it, and an audit hook refuses to start a licensed Quartus
program from a process that holds none.
"""
from contextlib import contextmanager
import fcntl
import hashlib
import os
import re
import shlex
import socket
import subprocess
import sys
import threading
import time
import tomllib
from dataclasses import dataclass, field
from pathlib import Path

EDITIONS = {"lite": "Lite", "standard": "Standard", "pro": "Pro"}
DEVICE_FAMILIES = {"lite": ("cyclonev",), "standard": ("cyclonev",), "pro": ("agilex5",)}
VERSION_LINE_RE = re.compile(
    r"Version (?P<release>(?P<series>[0-9]+[.][0-9]+)[.][0-9]+) Build [0-9]+ \S+ SJ "
    r"(?P<edition>Lite|Standard|Pro) Edition"
)
HEX40 = re.compile(r"[0-9a-f]{40}")
HEX64 = re.compile(r"[0-9a-f]{64}")

class RebuildError(RuntimeError):
    """Raised when a core rebuild cannot run or produce an RBF."""


@dataclass(frozen=True)
class QuartusLock:
    """A core's locked Quartus (and, where the lock carries it, Yosys)."""

    path: str
    edition: str
    version: str
    device_family: str
    quartus_sh_sha256: str
    yosys_commit: str | None = None
    yosys_sha256: str | None = None

    def _field(self, name: str) -> str:
        return VERSION_LINE_RE.fullmatch(self.version).group(name)

    @property
    def release(self) -> str:
        """The dotted release, for example 17.0.2."""
        return self._field("release")

    @property
    def series(self) -> str:
        """Major.minor, as a QPF's QUARTUS_VERSION names it, for example 17.0."""
        return self._field("series")

    @property
    def edition_name(self) -> str:
        return EDITIONS[self.edition]

    @property
    def product(self) -> str:
        """For example "Quartus Prime Lite 17.0.2"."""
        return f"Quartus Prime {self.edition_name} {self.release}"

    @property
    def compiler(self) -> str:
        """The build record's compiler label, for example quartus-17.0.2."""
        return f"quartus-{self.release}"

    @property
    def qsf_version(self) -> str:
        """LAST_QUARTUS_VERSION's value, for example "17.0.2 Lite Edition"."""
        return f"{self.release} {self.edition_name} Edition"


def load_quartus_lock(repo_root: Path, lock_path: str) -> QuartusLock:
    """Read and validate cores/<core>/quartus.lock (lock_path is repo-relative)."""

    path = Path(repo_root) / lock_path
    if not path.is_file() or path.is_symlink():
        raise RebuildError(f"Quartus lock is not a regular file: {lock_path}")
    try:
        data = tomllib.loads(path.read_text(encoding="utf-8"))
    except (OSError, UnicodeDecodeError, tomllib.TOMLDecodeError) as error:
        raise RebuildError(f"cannot read Quartus lock {lock_path}: {error}") from error
    if not set(data) <= {"quartus", "yosys"} or not isinstance(data.get("quartus"), dict):
        raise RebuildError(f"{lock_path} must hold [quartus] and optionally [yosys], nothing else")
    quartus = data["quartus"]
    keys = {"edition", "version", "device_family", "quartus_sh_sha256"}
    if set(quartus) != keys or not all(isinstance(quartus[k], str) for k in keys):
        raise RebuildError(f"{lock_path} [quartus] must set exactly {', '.join(sorted(keys))} as strings")
    edition = quartus["edition"]
    match = VERSION_LINE_RE.fullmatch(quartus["version"])
    if edition not in EDITIONS or match is None or match.group("edition") != EDITIONS[edition]:
        raise RebuildError(f"{lock_path} version line does not match its edition {edition!r}")
    if quartus["device_family"] not in DEVICE_FAMILIES[edition]:
        raise RebuildError(f"{lock_path} device family {quartus['device_family']!r} is not a {edition} family")
    if not HEX64.fullmatch(quartus["quartus_sh_sha256"]):
        raise RebuildError(f"{lock_path} quartus_sh_sha256 must be 64 lower-case hex digits")
    yosys_commit = yosys_sha256 = None
    if "yosys" in data:
        yosys = data["yosys"]
        if (not isinstance(yosys, dict) or set(yosys) != {"commit", "sha256"}
                or not isinstance(yosys["commit"], str) or not HEX40.fullmatch(yosys["commit"])
                or not isinstance(yosys["sha256"], str) or not HEX64.fullmatch(yosys["sha256"])):
            raise RebuildError(f"{lock_path} [yosys] must set exactly a 40-hex commit and a 64-hex sha256")
        yosys_commit, yosys_sha256 = yosys["commit"], yosys["sha256"]
    return QuartusLock(lock_path, edition, quartus["version"], quartus["device_family"],
                       quartus["quartus_sh_sha256"], yosys_commit, yosys_sha256)


def _sha256(path: Path) -> str:
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()

def tree_digest(root) -> dict:
    """Digest of a tool installation: every file's relative path and contents."""
    digest, count = hashlib.sha256(), 0
    for path in sorted(Path(root).rglob("*")):
        if path.is_file():
            digest.update(str(path.relative_to(root)).encode() + b"\0")
            digest.update(bytes.fromhex(_sha256(path)))
            count += 1
    if not count:
        raise RebuildError("empty tool installation")
    return {"sha256": digest.hexdigest(), "files": count}


def _symlinked_under(path: Path, root: Path) -> bool:
    """True if path is outside root or a component below root is a symlink."""

    absolute = Path(os.path.abspath(os.fspath(path)))
    root_abs = Path(os.path.abspath(os.fspath(root)))
    try:
        relative = absolute.relative_to(root_abs)
    except ValueError:
        return True
    current = root_abs
    for component in relative.parts:
        current /= component
        if current.is_symlink():
            return True
    return False

def locate_quartus(quartus_root: str, repo_root: Path, lock: QuartusLock) -> tuple[Path, Path, str]:
    """Find quartus_sh below QUARTUS_ROOTDIR and authenticate it against lock.

    Returns (root, quartus_sh, version line). quartus_sh must have the lock's
    sha256, and exactly one line of `quartus_sh --version` must be the lock's
    version line.
    """
    if not quartus_root.strip():
        raise RebuildError(
            "Quartus rebuild unavailable; OSS and simulation remain usable "
            f"(set QUARTUS_ROOTDIR to an installed {lock.product} tree, as {lock.path} locks)"
        )
    root = Path(quartus_root)
    if not root.is_absolute():
        root = repo_root / root
    if any(character.isspace() for character in str(root)):
        raise RebuildError(
            f"Quartus rebuild unavailable; QUARTUS_ROOTDIR must not contain spaces: {root}"
        )
    if not root.is_dir() or root.is_symlink():
        raise RebuildError(
            f"Quartus rebuild unavailable; QUARTUS_ROOTDIR is not a directory: {root}"
        )
    for candidate in (root / "quartus" / "bin" / "quartus_sh", root / "bin" / "quartus_sh"):
        if (
            candidate.is_file()
            and not candidate.is_symlink()
            and os.access(candidate, os.X_OK)
            and not _symlinked_under(candidate, root)
        ):
            digest = _sha256(candidate)
            if digest != lock.quartus_sh_sha256:
                raise RebuildError(
                    f"Quartus rebuild unavailable; {candidate} has sha256 {digest}, "
                    f"not {lock.path}'s {lock.quartus_sh_sha256}"
                )
            version = _version_line(candidate, lock)
            # Authenticated and probed; now wait for a slot. Held for the rest
            # of this process unless the caller already holds a lease, which a
            # multi-seed runner does so it can release between seeds. Only a
            # licensed installation, read from the file itself, takes one: a
            # test that stands in for the digest check never takes a host's slot.
            if _licensed_edition(str(candidate)) is not None:
                hold_quartus_lease(lock.edition, label=lock.path)
            return root, candidate, version
    raise RebuildError(
        "Quartus rebuild unavailable; expected quartus_sh below "
        "QUARTUS_ROOTDIR/bin or QUARTUS_ROOTDIR/quartus/bin"
    )

def _version_line(quartus_sh: Path, lock: QuartusLock) -> str:
    result = subprocess.run(
        [str(quartus_sh), "--version"],
        text=True,
        capture_output=True,
        check=False,
    )
    output = (result.stdout or "") + (result.stderr or "")
    if result.returncode != 0:
        raise RebuildError(
            f"Quartus rebuild unavailable; could not execute {quartus_sh} --version"
        )
    matches = [line for line in output.splitlines() if line == lock.version]
    if len(matches) != 1:
        raise RebuildError(
            f"Quartus rebuild requires exactly one --version line {lock.version!r} ({lock.path})"
        )
    return matches[0]


# ---------------------------------------------------------------------------
# Quartus lease
#
# Each build host has, per edition class, a pool of flock slot files sized to
# its RAM. A Quartus job holds one slot for as long as any Quartus program of
# that edition runs. A slot file is never unlinked or replaced: unlinking a
# held lock file would let a second job lock a new inode at the same path.
#
# Each pool includes the lock file Lander's automation already takes as a
# whole-job mutex (Lander's seal-remote.sh and lander-quartus-remote run
# `flock <legacy path> ...`). It is the last slot tried, so new-scheme jobs
# leave it to Lander when another slot is free. A process whose ancestor holds
# a slot of the right pool, by flock(1) or by this module, already holds the
# lease: a producer that Lander runs under its flock does not wait on its own
# parent.
#
# Slot counts budget both editions against one host's RAM. Peak resident set
# sizes are in docs/design/quartus-hosts.md, measured from leased runs.
#
# The pool for this machine is the host-owned file ($FES_QUARTUS_POOL_FILE,
# else ~/.config/fes/quartus-pool.toml, else /etc/fes/quartus-pool.toml).
# LEASE_POOLS below is only the fallback when that file is absent. A host
# in neither is refused: nothing may lock a path outside the slot system.
# FES_QUARTUS_ALLOW_UNLISTED=1 is the explicit one-off opt-in, and it takes
# the canonical slot 1, which is also slot 1 of the build-host pools.
# ---------------------------------------------------------------------------

class QuartusLeaseError(RebuildError):
    """A licensed Quartus program would run without a lease."""


class QuartusLeaseTimeout(QuartusLeaseError):
    """No slot came free before the caller's deadline."""


# The quartus_sh digests the repository's quartus.lock files authenticate.
# Only these installations are leased, so test fixtures' stand-in programs
# never touch a build host's pools. tests/test_quartus_lease.py fails when a
# committed quartus.lock names a digest missing here.
LICENSED_QUARTUS_SH = {
    "71035cc10a244002d1b07bef128c7cd429f34ccd69b417c0a80f47c639d8ab93": "lite",  # Lite 17.0.2 Build 602
    "06c1bd805bc078d9636015c472e09a054160c405f3f06b7c555e7a4b6f7d3f14": "pro",   # Pro 26.3.0 Build 114
}
EDITION_CLASS = {"lite": "lite", "standard": "lite", "pro": "pro"}
LEGACY_CHIP = "/tmp/lander-quartus-3090.lock"
POOL_FILE_ENV = "FES_QUARTUS_POOL_FILE"
ALLOW_UNLISTED_ENV = "FES_QUARTUS_ALLOW_UNLISTED"
# Historical default-pool names from checkouts that predate the host file
# (92bd7e20 locked /tmp/fes-quartus-pro-0.lock). Not a slot. The compat
# script symlinks this path at the same inode as canonical slot 1.
LEGACY_UNLISTED_INDEX = 0


def _edition(edition: str) -> str:
    """Edition class. Defined here because the pools are built at import, before ``edition_class``."""
    try:
        return EDITION_CLASS[edition]
    except KeyError:
        raise QuartusLeaseError(f"unknown Quartus edition {edition!r}") from None


def canonical_slot(edition: str, index: int) -> str:
    """Lock path every checkout uses for this edition's slot ``index``.

    Indexes start at 1, under ``/tmp``, as ``fes-quartus-<edition>-<index>.lock``.
    Slot 0 is the old default pool and is not a slot of any pool."""
    edition = _edition(edition)
    if isinstance(index, bool) or not isinstance(index, int) or index < 1:
        raise QuartusLeaseError(f"Quartus slot indexes start at 1, not {index!r}")
    return f"/tmp/fes-quartus-{edition}-{index}.lock"


def legacy_unlisted_lock(edition: str) -> str:
    """The slot-0 path an old checkout locks when the host is not in its table."""
    return f"/tmp/fes-quartus-{_edition(edition)}-{LEGACY_UNLISTED_INDEX}.lock"


# Per host: slot files per edition class, most-preferred first; the legacy
# Lander lock is always last. chip's Lite and Pro pools share its legacy lock,
# which Lander takes for both editions, so a Lander job there counts against
# both. Budgets: chip 23 GB, Powerboat 62 GB shared with Deano's harness.
# Paths are canonical_slot so the default pool and these pools name one inode.
LEASE_POOLS = {
    "chip-30x0-ai-dev": {
        "pro": (LEGACY_CHIP,),
        "lite": (canonical_slot("lite", 1), LEGACY_CHIP),
    },
    "powerboat": {
        "pro": (canonical_slot("pro", 1), "/tmp/lander-quartus-powerboat-pro.lock"),
        "lite": (canonical_slot("lite", 1), canonical_slot("lite", 2),
                 "/tmp/lander-quartus-lite.lock"),
    },
    # Rented 128 GB server; its pool file is scripts/build-host/quartus-pool.toml.
    "fes-hetzner": {
        "pro": tuple(canonical_slot("pro", n) for n in range(1, 5)),
        "lite": tuple(canonical_slot("lite", n) for n in range(1, 5)),
    },
    # On-demand GCE c3d-standard-16 burst host (64 GB / ~62 GiB usable RAM).
    "fes-gcp-burst": {
        "pro": (canonical_slot("pro", 1), canonical_slot("pro", 2)),
        "lite": (canonical_slot("lite", 1), canonical_slot("lite", 2), canonical_slot("lite", 3)),
    },
}
# The in-repo object. A process that assigns LEASE_POOLS (the lease tests and
# embedded runners, which point slots at private files) is opting into its own
# DEFAULT_POOL and does not read the host file. Production keeps this object.
_BUILTIN_LEASE_POOLS = LEASE_POOLS
# Opt-in pool for a machine that is not a build host. Slot 1, not slot 0, so
# it is the same file as the first slot of every canonical build-host pool.
DEFAULT_POOL = {"pro": (canonical_slot("pro", 1),), "lite": (canonical_slot("lite", 1),)}
# Fallback peaks in GiB. Build hosts with larger measured jobs set them in
# HOST_PEAK_RSS_GIB or their host pool file; an unlisted opt-in keeps this
# conservative generic reservation.
PEAK_RSS_GIB = {"pro": 9, "lite": 6}
# Pro booking after quartus_ipgenerate, when the host file omits
# [pro].fit_peak_gib. Never above that host's ipgen peak.
DEFAULT_PRO_FIT_PEAK_GIB = 12
HOST_PEAK_RSS_GIB = {
    "chip-30x0-ai-dev": {"pro": 9, "lite": 6},
    "powerboat": {"pro": 26, "lite": 6},
    "fes-hetzner": {"pro": 26, "lite": 6},
    "fes-gcp-burst": {"pro": 26, "lite": 6},
}
# Each host's RAM and what it keeps back for everything else. See
# docs/design/quartus-hosts.md. tests/test_quartus_lease.py checks the pools.
HOST_RAM_GIB = {"chip-30x0-ai-dev": (23, 8), "powerboat": (62, 20), "fes-hetzner": (124, 12),
                "fes-gcp-burst": (62, 8)}


@dataclass(frozen=True)
class QuartusPool:
    """One host's slots, per-edition resident peaks, and RAM budget.

    ``peaks["pro"]`` is the IP-generation booking. ``fit_peaks["pro"]`` is
    the booking after IP generation. Lite has no stage split.
    """

    slots: dict[str, tuple[str, ...]]
    peaks: dict[str, int]
    ram_gib: int | None = None
    reserve_gib: int | None = None
    hostname: str | None = None
    source: str = ""
    fit_peaks: dict[str, int] = field(default_factory=dict)


def pool_file_candidates() -> tuple[Path, ...]:
    """Host pool files, first match wins.

    ``FES_QUARTUS_POOL_FILE`` when set is the only candidate and must exist.
    Otherwise ``~/.config/fes/quartus-pool.toml``, then ``/etc/fes/quartus-pool.toml``.
    """
    explicit = os.environ.get(POOL_FILE_ENV, "").strip()
    if explicit:
        return (Path(explicit).expanduser(),)
    return (Path.home() / ".config" / "fes" / "quartus-pool.toml",
            Path("/etc/fes/quartus-pool.toml"))


def _gib(value: object, label: str, source: Path, *, allow_zero: bool = False) -> int:
    if isinstance(value, bool) or not isinstance(value, int):
        raise QuartusLeaseError(f"{source} {label} must be an integer number of GiB")
    if value < 0 or (value == 0 and not allow_zero):
        raise QuartusLeaseError(f"{source} {label} must be a positive number of GiB")
    return value


def _parse_slots(value: object, edition: str, source: Path) -> tuple[str, ...]:
    """A slot count (canonical paths 1..N) or an explicit list of absolute paths."""
    if isinstance(value, bool):
        raise QuartusLeaseError(f"{source} slots.{edition} must be a count or a list of paths")
    if isinstance(value, int):
        if value < 1 or value > 16:
            raise QuartusLeaseError(f"{source} slots.{edition} count must be from 1 to 16")
        return tuple(canonical_slot(edition, index) for index in range(1, value + 1))
    if not isinstance(value, list) or not value:
        raise QuartusLeaseError(
            f"{source} slots.{edition} must be a positive count or a non-empty list of absolute paths")
    paths: list[str] = []
    legacy = legacy_unlisted_lock(edition)
    for item in value:
        if not isinstance(item, str) or not item.startswith("/") or any(ch.isspace() for ch in item):
            raise QuartusLeaseError(f"{source} slots.{edition} entries must be absolute paths")
        if item == legacy:
            raise QuartusLeaseError(
                f"{source} slots.{edition} lists historical slot 0 ({legacy}). "
                f"Use canonical slots from 1; quartus_pool_compat.py maps slot 0 onto slot 1")
        paths.append(item)
    if len(set(paths)) != len(paths):
        raise QuartusLeaseError(f"{source} slots.{edition} lists a path twice")
    return tuple(paths)


def _default_fit_peak(ipgen_gib: int) -> int:
    """Post-ipgenerate booking when the host file does not set one."""
    return min(DEFAULT_PRO_FIT_PEAK_GIB, ipgen_gib)


def _fit_peaks_for(peaks: dict[str, int]) -> dict[str, int]:
    return {"pro": _default_fit_peak(peaks["pro"])}


def _pro_stage_peaks(ipgen_gib: int, pro_table: object, source: Path) -> tuple[int, int]:
    """``(ipgen, fit)`` from the legacy pro peak and the optional ``[pro]`` table.

    ``peak_rss_gib.pro`` is the ipgen booking. ``pro.ipgen_peak_gib``, when
    present, must name that same number. ``pro.fit_peak_gib`` defaults to
    12 GiB and cannot exceed the ipgen peak.
    """
    if pro_table is None:
        return ipgen_gib, _default_fit_peak(ipgen_gib)
    if not isinstance(pro_table, dict):
        raise QuartusLeaseError(f"{source} [pro] must be a table")
    unknown = sorted(set(pro_table) - {"ipgen_peak_gib", "fit_peak_gib"})
    if unknown:
        raise QuartusLeaseError(f"{source} [pro] has unknown keys: {', '.join(unknown)}")
    if "ipgen_peak_gib" in pro_table:
        declared = _gib(pro_table["ipgen_peak_gib"], "pro.ipgen_peak_gib", source)
        if declared != ipgen_gib:
            raise QuartusLeaseError(
                f"{source} pro.ipgen_peak_gib is {declared} GiB but peak_rss_gib.pro is "
                f"{ipgen_gib} GiB; peak_rss_gib.pro is the ipgen booking")
    if "fit_peak_gib" in pro_table:
        fit = _gib(pro_table["fit_peak_gib"], "pro.fit_peak_gib", source)
    else:
        fit = _default_fit_peak(ipgen_gib)
    if fit > ipgen_gib:
        raise QuartusLeaseError(
            f"{source} pro.fit_peak_gib is {fit} GiB, above the {ipgen_gib} GiB ipgen peak")
    return ipgen_gib, fit


def parse_host_pool(path: Path) -> QuartusPool:
    """Parse one host's pool file.

    The file describes the machine it is installed on (see
    docs/design/quartus-hosts.md). ``hostname``, when set, must be this
    machine. ``[slots]`` is a count or a list of lock paths per edition.
    ``[peak_rss_gib]`` is the resident peak admit() reserves for a new job.
    For Pro that peak is the IP-generation booking. Optional ``[pro]``
    repeats it as ``ipgen_peak_gib`` (it must match ``peak_rss_gib.pro``)
    and sets ``fit_peak_gib``, the booking after IP generation. When
    ``fit_peak_gib`` is omitted it defaults to 12 GiB, or to the ipgen
    peak when that is smaller. ``ram_gib`` minus ``reserve_gib`` must fit
    one job at the ipgen peak, and one edition's slots at that peak must
    fit in ``ram_gib``.
    """
    try:
        data = tomllib.loads(path.read_text(encoding="utf-8"))
    except (OSError, UnicodeDecodeError, tomllib.TOMLDecodeError) as error:
        raise QuartusLeaseError(f"cannot read Quartus pool file {path}: {error}") from error
    if not isinstance(data, dict):
        raise QuartusLeaseError(f"{path} must be a TOML table")
    hostname = data.get("hostname")
    if hostname is not None and (not isinstance(hostname, str) or not hostname
                                 or any(ch.isspace() for ch in hostname)):
        raise QuartusLeaseError(f"{path} hostname must be a hostname without spaces")
    ram = _gib(data.get("ram_gib"), "ram_gib", path)
    reserve = _gib(data.get("reserve_gib"), "reserve_gib", path, allow_zero=True)
    if reserve >= ram:
        raise QuartusLeaseError(f"{path} reserve_gib must be less than ram_gib")
    peaks_table = data.get("peak_rss_gib")
    if not isinstance(peaks_table, dict):
        raise QuartusLeaseError(f"{path} must set [peak_rss_gib] with integer pro and lite")
    peaks = {edition: _gib(peaks_table.get(edition), f"peak_rss_gib.{edition}", path)
             for edition in ("pro", "lite")}
    budget = ram - reserve
    for edition, peak in peaks.items():
        if peak > budget:
            raise QuartusLeaseError(
                f"{path} peak_rss_gib.{edition} is {peak} GiB, which does not fit in "
                f"ram_gib {ram} minus reserve_gib {reserve}")
    slots_table = data.get("slots")
    if not isinstance(slots_table, dict):
        raise QuartusLeaseError(f"{path} must set [slots] for pro and lite")
    slots = {edition: _parse_slots(slots_table.get(edition), edition, path) for edition in ("pro", "lite")}
    for edition, paths in slots.items():
        if peaks[edition] * len(paths) > ram:
            raise QuartusLeaseError(
                f"{path} {edition} slots ({len(paths)} × {peaks[edition]} GiB) exceed ram_gib {ram}")
    _, fit = _pro_stage_peaks(peaks["pro"], data.get("pro"), path)
    return QuartusPool(slots=slots, peaks=peaks, ram_gib=ram, reserve_gib=reserve,
                       hostname=hostname, source=str(path), fit_peaks={"pro": fit})


def read_host_pool() -> QuartusPool | None:
    """The first host pool file that exists, or None when unconfigured.

    A set ``FES_QUARTUS_POOL_FILE`` that is missing is an error: the operator
    named a file and this process will not silently use another pool.
    """
    explicit = bool(os.environ.get(POOL_FILE_ENV, "").strip())
    candidates = pool_file_candidates()
    if explicit:
        path = candidates[0]
        if not path.is_file():
            raise QuartusLeaseError(f"{POOL_FILE_ENV}={path} is not a Quartus pool file")
        return parse_host_pool(path)
    for path in candidates:
        if path.is_file():
            return parse_host_pool(path)
    return None


def _allow_unlisted() -> bool:
    return os.environ.get(ALLOW_UNLISTED_ENV, "").strip().lower() in {"1", "true", "yes"}


def _pool_table_replaced() -> bool:
    """True when this process assigned ``LEASE_POOLS``.

    Unit tests and embedded runners replace the in-repo table with private
    slot files. That replacement skips the host file. An unknown host then
    uses their ``DEFAULT_POOL``. A process that still has the in-repo table
    never does that silently.
    """
    return LEASE_POOLS is not _BUILTIN_LEASE_POOLS


def _copy_slots(raw: dict) -> dict[str, tuple[str, ...]]:
    try:
        return {edition: tuple(raw[edition]) for edition in ("pro", "lite")}
    except KeyError as error:
        raise QuartusLeaseError(f"Quartus pool is missing edition {error}") from None


def _file_for_local_host() -> QuartusPool | None:
    """The host file when it describes this machine.

    A replaced ``LEASE_POOLS`` skips it. A file whose ``hostname`` is some
    other machine is an error, not a reason to ignore the file.
    """
    if _pool_table_replaced():
        return None
    loaded = read_host_pool()
    if loaded is None or loaded.hostname is None:
        return loaded
    local = socket.gethostname()
    if loaded.hostname != local:
        raise QuartusLeaseError(
            f"Quartus pool file {loaded.source} is for host {loaded.hostname!r}, "
            f"but this machine is {local!r}")
    return loaded


def _peaks_for(host: str, loaded: QuartusPool | None) -> dict[str, int]:
    if loaded is not None and host == socket.gethostname():
        return dict(loaded.peaks)
    found = HOST_PEAK_RSS_GIB.get(host)
    if found is not None:
        return dict(found)
    return dict(PEAK_RSS_GIB)


def _unlisted_message(host: str) -> str:
    return (
        f"no Quartus lease pool for host {host!r}. This process will not take a lock "
        f"outside the slot system. Install a pool file ({POOL_FILE_ENV}, "
        f"~/.config/fes/quartus-pool.toml, or /etc/fes/quartus-pool.toml; see "
        f"docs/design/quartus-hosts.md) or add the host to LEASE_POOLS. For a one-off "
        f"on a machine that is not a build host, set {ALLOW_UNLISTED_ENV}=1 to take "
        f"the single canonical slot {DEFAULT_POOL['pro'][0]} / {DEFAULT_POOL['lite'][0]}.")


def resolve_pool(host: str | None = None) -> QuartusPool:
    """The pool ``host`` must use. The local host file wins over ``LEASE_POOLS``."""
    host = host or socket.gethostname()
    if _pool_table_replaced():
        raw = LEASE_POOLS[host] if host in LEASE_POOLS else DEFAULT_POOL
        peaks = _peaks_for(host, None)
        return QuartusPool(slots=_copy_slots(raw), peaks=peaks, source="replaced",
                           fit_peaks=_fit_peaks_for(peaks))
    loaded = _file_for_local_host()
    if loaded is not None and host == socket.gethostname():
        return loaded
    if host in LEASE_POOLS:
        ram, reserve = HOST_RAM_GIB[host]
        peaks = _peaks_for(host, None)
        return QuartusPool(slots=_copy_slots(LEASE_POOLS[host]), peaks=peaks,
                           ram_gib=ram, reserve_gib=reserve, hostname=host, source=f"table:{host}",
                           fit_peaks=_fit_peaks_for(peaks))
    if _allow_unlisted():
        peaks = dict(PEAK_RSS_GIB)
        return QuartusPool(slots=_copy_slots(DEFAULT_POOL), peaks=peaks, source="unlisted",
                           fit_peaks=_fit_peaks_for(peaks))
    raise QuartusLeaseError(_unlisted_message(host))


def peak_rss_gib(edition: str, host: str | None = None) -> int:
    """GiB admit() reserves for one job of ``edition`` on ``host``.

    The local host file's ``[peak_rss_gib]`` wins. Otherwise the measured
    per-host table, otherwise ``PEAK_RSS_GIB``. For Pro this is the
    IP-generation booking; ``fit_peak_gib`` is the booking after that."""
    host = host or socket.gethostname()
    return _peaks_for(host, _file_for_local_host())[edition_class(edition)]


def fit_peak_gib(edition: str, host: str | None = None) -> int:
    """GiB admit() reserves for a Pro job once IP generation has finished.

    Lite has no stage split and returns its configured peak. A missing
    ``[pro].fit_peak_gib`` is 12 GiB, or the ipgen peak when that is smaller.
    """
    pool = resolve_pool(host)
    edition = edition_class(edition)
    if edition != "pro":
        return pool.peaks[edition]
    return pool.fit_peaks.get("pro", _default_fit_peak(pool.peaks["pro"]))


# Leased programs. quartus_pfg, quartus_cpf and quartus_pgm convert or program
# an existing bitstream in seconds and a few hundred MB; they take no slot.
UNKNOWN_EDITION = "unknown"
LEASED_PROGRAMS = ("sh", "map", "syn", "fit", "sta", "asm", "eda", "cdb", "ipgenerate", "npp", "pow", "drc",
                   "si", "tan", "dse", "stp", "jli", "staw", "sim")
QUARTUS_PROGRAM = re.compile(r"quartus_(" + "|".join(LEASED_PROGRAMS) + ")")
LEASE_NOTICE_SECONDS = 60

# Leases this process took: quartus_lease's per thread, so parallel seeds in
# threads each hold their own slot, and hold_quartus_lease's for every thread.
_local = threading.local()
_process_held: dict[str, tuple[str, object]] = {}
_own_descriptors: set[int] = set()
# Guards _own_descriptors against /proc/self/fd: a descriptor this process
# opens or closes for its own lease must never be visible to another thread's
# inherited-slot scan without being marked as its own, or that thread would
# flock the same open file and believe it held the slot too.
_descriptor_lock = threading.Lock()
# Which thread's explicit lease uses the slot an ancestor holds, per edition.
_outer_claims: dict[str, int] = {}
_claim_lock = threading.Lock()


def _thread_held() -> dict[str, tuple[str, object]]:
    if not hasattr(_local, "held"):
        _local.held = {}
    return _local.held


def edition_class(edition: str) -> str:
    return _edition(edition)


def lease_pool(edition: str, host: str | None = None) -> tuple[str, ...]:
    """The slot files of host's pool for edition, most-preferred first.

    The host file wins for this machine. ``LEASE_POOLS`` is the fallback.
    A host in neither fails closed unless ``FES_QUARTUS_ALLOW_UNLISTED`` is set."""
    return resolve_pool(host).slots[edition_class(edition)]


def _ancestors() -> set[int]:
    """This process's ancestors, not itself: a slot this process holds is one
    of its own leases, which belong to the thread that took them."""
    result, pid = set(), os.getpid()
    while pid > 1 and pid not in result:
        result.add(pid)
        try:
            with open(f"/proc/{pid}/stat", "rb") as stream:
                fields = stream.read().rsplit(b")", 1)[1].split()
            pid = int(fields[1])
        except (OSError, IndexError, ValueError):
            break
    result.discard(os.getpid())
    return result


def _file_key(path: str) -> str | None:
    """A path's /proc/locks device:inode key, or None when it does not exist."""
    try:
        info = os.stat(path)
    except OSError:
        return None
    return f"{os.major(info.st_dev):02x}:{os.minor(info.st_dev):02x}:{info.st_ino}"


def flock_holders(path: str) -> set[int]:
    """PIDs that took an exclusive flock on path's inode, from /proc/locks.

    Reading /proc/locks never contends for the lock, so a probe cannot block
    anyone. Waiters (the "->" lines) are not holders."""
    key = _file_key(path)
    if key is None:
        return set()
    holders = set()
    try:
        with open("/proc/locks", encoding="ascii", errors="replace") as stream:
            for line in stream:
                fields = line.split()
                if len(fields) >= 6 and fields[1] == "FLOCK" and fields[3] == "WRITE" and fields[5] == key:
                    holders.add(int(fields[4]))
    except OSError:
        pass
    return holders


def _inherited_slot(pool: tuple[str, ...]) -> str | None:
    """A slot this process holds through a descriptor it inherited.

    flock(1) leaves its locked descriptor open in the command it runs. A
    non-blocking flock on that same open file succeeds only when it holds the
    lock already or the lock is free; either way this process now holds it."""
    with _descriptor_lock:
        return _scan_inherited(pool)


def _scan_inherited(pool: tuple[str, ...]) -> str | None:
    keys = {_file_key(path): path for path in pool}
    try:
        names = os.listdir("/proc/self/fd")
    except OSError:
        return None
    for name in names:
        try:
            descriptor = int(name)
            key = _file_key(f"/proc/self/fd/{name}")
        except (ValueError, OSError):
            continue
        if descriptor in _own_descriptors:
            continue
        if key in keys and key is not None:
            try:
                fcntl.flock(descriptor, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except OSError:
                continue
            return keys[key]
    return None


def held_quartus_lease(edition: str) -> str | None:
    """The slot this process holds for edition, held here, inherited, or held
    by an ancestor process; None when it holds none."""
    held = _thread_held().get(edition_class(edition)) or _process_held.get(edition_class(edition))
    if held is not None:
        return held[0]
    return _outer_slot(edition)


def quartus_lease_fd(edition: str) -> int:
    """File descriptor for the held slot, suitable for inheritance by a job.

    A run wrapper must pass this descriptor to its child so a killed wrapper
    cannot release the slot while the child is still using Quartus.
    """
    cls = edition_class(edition)
    held = _thread_held().get(cls) or _process_held.get(cls)
    if held is None:
        raise QuartusLeaseError(f"cannot pass {cls} Quartus lease: this process holds no slot")
    path, stream = held
    if stream is not None:
        return stream.fileno()

    key = _file_key(path)
    if key is None:
        raise QuartusLeaseError(f"cannot pass {cls} Quartus lease: slot {path} is missing")
    with _descriptor_lock:
        try:
            descriptors = os.listdir("/proc/self/fd")
        except OSError as error:
            raise QuartusLeaseError(f"cannot inspect inherited {cls} Quartus lease: {error}") from error
        for name in descriptors:
            try:
                descriptor = int(name)
                if descriptor in _own_descriptors or not os.get_inheritable(descriptor):
                    continue
                if _file_key(f"/proc/self/fd/{name}") != key:
                    continue
                # This succeeds without changing the lock when the descriptor
                # is the inherited open-file description that owns the lease.
                fcntl.flock(descriptor, fcntl.LOCK_EX | fcntl.LOCK_NB)
                return descriptor
            except (OSError, ValueError):
                continue
    raise QuartusLeaseError(
        f"cannot pass {cls} Quartus lease for {path}: the ancestor holds the slot but did not pass its descriptor")


def _outer_slot(edition: str) -> str | None:
    """A slot of edition's pool held through an inherited descriptor or by an
    ancestor process, or None."""
    pool = lease_pool(edition)
    inherited = _inherited_slot(pool)
    if inherited is not None:
        return inherited
    ancestors = _ancestors()
    for path in pool:
        if flock_holders(path) & ancestors:
            return path
    return None


def _names_inode(path: str, stream) -> bool:
    """Whether path still resolves to the inode stream has open."""
    try:
        named = os.stat(path)
    except OSError:
        return False
    opened = os.fstat(stream.fileno())
    return (named.st_dev, named.st_ino) == (opened.st_dev, opened.st_ino)


def _lock_slot(opened: list, index: int, path: str) -> bool:
    """Lock the inode that slot path names now, through opened[index].

    open(2) can resolve the path just before the file there is replaced or
    removed (a /tmp cleaner, an rm, a symlink pointed elsewhere). The flock
    then lands on an inode no pathname leads to, and a job holding it would
    run beside the slot's real holder. No /proc scan can see an open(2)
    that is still in flight, so the lock taker checks after flock instead:
    when the descriptor no longer names the path's inode, it drops that
    lock, reopens the path, and tries once more. A second change in the
    same round counts as busy; the next round tries again."""
    for _ in range(2):
        stream = opened[index]
        try:
            fcntl.flock(stream, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            return False
        if _names_inode(path, stream):
            return True
        fcntl.flock(stream, fcntl.LOCK_UN)
        with _descriptor_lock:
            # Open before closing, both under the lock, so another thread's
            # inherited-slot scan never sees an unmarked descriptor of ours.
            fresh = open(path, "a")
            _own_descriptors.add(fresh.fileno())
            _own_descriptors.discard(stream.fileno())
            stream.close()
            opened[index] = fresh
    return False


def _take(edition: str, label: str, claim=None, deadline: float | None = None) -> tuple[str, object | None]:
    """Wait for a free slot of edition's pool. claim, when given, is tried on
    every round as well: it takes the ancestor's slot once no other thread of
    this process uses it, and then (outer path, None) is returned."""
    pool = lease_pool(edition)
    with _descriptor_lock:
        opened = [open(path, "a") for path in pool]
        _own_descriptors.update(stream.fileno() for stream in opened)
    chosen = None
    try:
        notice = time.monotonic() - LEASE_NOTICE_SECONDS
        while chosen is None:
            for index, path in enumerate(pool):
                if not _lock_slot(opened, index, path):
                    continue
                chosen = (path, opened[index])
                break
            else:
                if claim is not None:
                    claimed = claim()
                    if claimed is not None:
                        chosen = (claimed, None)
                        break
                if deadline is not None and time.monotonic() >= deadline:
                    raise QuartusLeaseTimeout(f"no {edition_class(edition)} slot came free on "
                                              f"{socket.gethostname()} before the deadline")
                if time.monotonic() - notice >= LEASE_NOTICE_SECONDS:
                    holders = {path: sorted(flock_holders(path)) for path in pool}
                    print(f"Quartus lease: waiting for a {edition_class(edition)} slot on "
                          f"{socket.gethostname()}; holders {holders}", file=sys.stderr, flush=True)
                    notice = time.monotonic()
                time.sleep(2 if deadline is None else max(0.0, min(2.0, deadline - time.monotonic())))
    finally:
        with _descriptor_lock:
            for stream in opened:
                if chosen is None or stream is not chosen[1]:
                    _own_descriptors.discard(stream.fileno())
                    stream.close()
    if chosen[1] is not None:
        print(f"Quartus lease: holding {chosen[0]} ({edition}{', ' + label if label else ''})",
              file=sys.stderr, flush=True)
    return chosen


@contextmanager
def quartus_lease(edition: str, *, label: str = "", deadline: float | None = None):
    """Hold a slot of this host's pool for edition for the block.

    Reentrant: inside a lease already held (here, inherited or by an ancestor)
    it takes nothing more and releases nothing. Released on every exit from
    the block, so a multi-seed runner takes one per seed."""
    cls = edition_class(edition)
    mine = _thread_held().get(cls) or _process_held.get(cls)
    if mine is not None:
        yield mine[0]
        return
    # A slot an ancestor holds (flock(1), a `run` wrapper) covers one job:
    # the first explicit lease in this process claims it, and a concurrent
    # one in another thread (a parallel seed) takes its own slot.
    outer = _outer_slot(edition)

    def claim():
        with _claim_lock:
            if cls in _outer_claims:
                return None
            _outer_claims[cls] = threading.get_ident()
            return outer

    # The ancestor's slot when no other thread uses it; otherwise wait for
    # either a slot of the pool or that claim, whichever frees first.
    path, stream = (claim(), None) if outer is not None else (None, None)
    if path is None:
        path, stream = _take(edition, label, claim if outer is not None else None, deadline)
    if stream is None:
        _thread_held()[cls] = (path, None)
        try:
            yield path
        finally:
            del _thread_held()[cls]
            with _claim_lock:
                del _outer_claims[cls]
        return
    held = _thread_held()
    held[edition_class(edition)] = (path, stream)
    try:
        yield path
    finally:
        del held[edition_class(edition)]
        fcntl.flock(stream, fcntl.LOCK_UN)
        with _descriptor_lock:
            _own_descriptors.discard(stream.fileno())
            stream.close()


def hold_quartus_lease(edition: str, *, label: str = "") -> str:
    """Hold a slot for edition until this process exits, unless one is held.

    A slot held this way is released by the kernel when the process exits."""
    held = held_quartus_lease(edition)
    if held is not None:
        return held
    _process_held[edition_class(edition)] = _take(edition, label)
    return _process_held[edition_class(edition)][0]


_licensed_dirs: dict[str, str | None] = {}


def _licensed_edition(program: str) -> str | None:
    """The edition of the licensed installation program belongs to, if any."""
    # Through any symlink to the real file: its installation's quartus_sh.
    directory = os.path.dirname(os.path.realpath(program))
    if directory not in _licensed_dirs:
        edition = None
        quartus_sh = os.path.join(directory, "quartus_sh")
        try:
            with open(quartus_sh, "rb") as stream:
                edition = LICENSED_QUARTUS_SH.get(hashlib.file_digest(stream, "sha256").hexdigest())
        except OSError:
            pass
        _licensed_dirs[directory] = edition
    return _licensed_dirs[directory]


SHELL_SEPARATORS = {";", "&&", "||", "|", "&", "(", ")", ";;", "|&", "{", "}", "!", "\n"}
# `time` is not here: it takes options (time -p), so it is a wrapper below.
SHELL_KEYWORDS = {"if", "then", "else", "elif", "do", "while", "until", "!", "{", "fi", "done"}
SHELL_WRAPPERS = {"exec", "command", "builtin", "env", "nohup", "timeout", "nice", "xargs", "time"}


def _expanded_command(tokens: list[str]) -> bool:
    """Whether shell code runs a command whose name comes from an expansion
    ($Q, ${Q}sh, `...`, $(...), a glob like ./quartus_[f]it, a brace
    expansion like quartus_{fit,fit}) or from eval:
    its program cannot be known here, so it is treated as possibly either
    Quartus edition."""
    at_head, wrapped = True, False
    skip = 0
    # case WORD in PATTERN) commands ;; ... esac: the patterns are not commands.
    case_state = None  # None, "word" (until in), "pattern" (until ")")
    for index, token in enumerate(tokens):
        if skip:
            skip -= 1
            continue
        if case_state == "word":
            if token == "in":
                case_state = "pattern"
            continue
        if case_state == "pattern":
            if token == "esac":
                case_state, at_head = None, False
            elif token == ")":
                case_state, at_head, wrapped = "body", True, False
            continue
        if case_state == "body" and token == ";;":
            case_state = "pattern"
            continue
        if at_head and token == "case":
            case_state = "word"
            continue
        if case_state == "body" and token == "esac" and at_head:
            case_state, at_head = None, False
            continue
        if token in SHELL_SEPARATORS:
            at_head, wrapped = True, False
            continue
        # A redirection (>log, 2>&1, <in) and its operand may come before the
        # command word without taking its place.
        if re.fullmatch(r"[<>]+[&|]?|&>>?", token):
            skip = 1
            continue
        if token.isdigit() and index + 1 < len(tokens) and re.fullmatch(r"[<>]+[&|]?", tokens[index + 1]):
            continue
        # Parameter and command expansion, and pathname expansion (globs):
        # the shell, not this text, decides what such a word names.
        # Standalone "[" / "[[" is the test command / conditional keyword, not a glob.
        expanded = (token not in ("[", "[[")
                    and ("$" in token or "`" in token or any(c in token for c in "*?[{")))
        if wrapped and expanded:
            # Under a wrapper (env -u X $Q, timeout -s KILL 5 $Q) the command
            # is somewhere among its arguments: any expansion may be it.
            return True
        if token in SHELL_KEYWORDS:
            at_head, wrapped = True, False  # then, do, else...: a command follows
            continue
        if not at_head:
            continue
        if re.fullmatch(r"[A-Za-z_][A-Za-z0-9_]*=.*", token, re.S):
            if expanded:
                continue  # an assignment before the command word
            continue
        if token in SHELL_WRAPPERS:
            wrapped = True
            continue
        at_head = False
        if token == "eval" or expanded:
            return True
    return False


SHELLS = {"sh", "bash", "dash", "zsh", "ksh", "mksh", "busybox", "ash"}


def _shell_payloads(texts: list[str], whole: bool) -> set[int]:
    """Indexes of the arguments a shell will run as code: a command string
    (shell=True, os.system), the argument after -c of a shell, and the
    remote command words of ssh."""
    if whole:
        return {0}
    found = set()
    names = [os.path.basename(t) for t in texts]
    for index, text in enumerate(texts):
        if re.fullmatch(r"-[A-Za-z]*c[A-Za-z]*", text) and any(n in SHELLS for n in names[:index]) \
                and index + 1 < len(texts):
            found.add(index + 1)
    if names and names[0] == "ssh" and _ssh_to_quartus_host(texts):
        # Remote shell code, on a host that has Quartus.
        found.update(i for i, t in enumerate(texts) if i > 0 and any(c.isspace() for c in t))
    return found


def licensed_quartus_editions(argv, search_path: str | None = None, cwd=None) -> set[str]:
    """Editions of the licensed Quartus programs a command line would run.

    Looks at every argument, and every word of an argument, so a wrapper such
    as run_logged.sh or `bash -c` is seen through. A `--version` or `--help`
    probe needs no lease. A bare program name resolves through PATH, and a
    relative path against cwd (the child's working directory)."""
    whole = isinstance(argv, (str, bytes))
    argv = [argv] if isinstance(argv, (str, bytes, os.PathLike)) else list(argv or ())
    texts = [os.fsdecode(a) if isinstance(a, (bytes, os.PathLike)) else str(a) for a in argv]
    payloads = _shell_payloads(texts, whole)
    words, element = [], 0
    for position, text in enumerate(texts):
        if position in payloads:
            # A newline ends a command in shell code, as ; does; a
            # backslash-newline is a line continuation, which the shell removes.
            text = text.replace("\\\n", "").replace("\n", " ; ")
        # Split as the shell does, operators included, so a program name
        # with a redirection or separator attached (quartus_sh>log,
        # quartus_sh&) is still seen.
        lexer = shlex.shlex(text, posix=True, punctuation_chars=True)
        lexer.whitespace_split = True
        try:
            tokens = list(lexer)
        except ValueError:
            tokens = re.split(r"[\s;&|<>()]+", text)
        shell_code = element in payloads
        words.extend((element, token, shell_code) for token in tokens)
        if shell_code and _expanded_command(tokens):
            words.append((element, None, True))  # an unresolvable command word
        element += 1
    probes = ("--version", "-v", "--help", "-h")
    argv_list = [w for w in words]
    editions = set()
    for index, (element, word, in_payload) in enumerate(argv_list):
        if word is None:
            editions.add(UNKNOWN_EDITION)
            continue
        # NAME=value in shell code can be run later as $NAME: the value is a
        # program name like any other.
        # (in shell code, or as an argument of env and the like).
        assigned = re.fullmatch(r"[A-Za-z_][A-Za-z0-9_]*=(.+)", word, re.S)
        if assigned:
            word = assigned.group(1)
        if not QUARTUS_PROGRAM.fullmatch(os.path.basename(word)):
            continue
        # A probe excuses a program only within one argument (the next word
        # of the same string), or when the program is the one being executed
        # (the first argument) and the next argument is the probe. A --help
        # elsewhere in argv never excuses a program named in another place.
        following = argv_list[index + 1] if index + 1 < len(argv_list) else (None, None, False)
        if following[1] in probes and (following[0] == element or (element == 0 and index == 0)):
            continue
        if in_payload and not os.path.isabs(word):
            # A relative or bare name inside shell code is resolved after
            # whatever the code does first (cd, PATH=...), which this cannot
            # follow: it needs a lease of some edition.
            editions.add(UNKNOWN_EDITION)
        base = os.fsdecode(cwd) if cwd is not None else os.getcwd()
        if os.sep in word:
            candidates = [word if os.path.isabs(word) else os.path.join(base, word)]
        else:
            # Every executable of that name on the child's PATH, each
            # component (an empty one is ".") resolved from the child's
            # working directory. Which one execvp ends up running depends on
            # failures it skips (a missing #! interpreter or ELF loader, a
            # noexec mount), so every licensed one needs its lease. A bare
            # name with both editions on PATH needs both; use a full path.
            search = os.environ.get("PATH", "") if search_path is None else search_path
            candidates = [os.path.join(d if os.path.isabs(d) else os.path.join(base, d or "."), word)
                          for d in search.split(os.pathsep)]
        for program in candidates:
            if os.path.isfile(program) and os.access(program, os.X_OK):
                edition = _licensed_edition(program)
                if edition is not None:
                    editions.add(edition)
    return editions


def require_quartus_lease(argv, search_path: str | None = None, cwd=None) -> None:
    """Raise QuartusLeaseError unless every licensed Quartus program argv would
    run has a lease held for its edition (both editions, for a program named
    in shell code that cannot be resolved here)."""
    for edition in sorted(licensed_quartus_editions(argv, search_path, cwd)):
        if edition == UNKNOWN_EDITION:
            # It may resolve to either installation: both leases, or a full path.
            if held_quartus_lease("lite") is None or held_quartus_lease("pro") is None:
                raise QuartusLeaseError(
                    "refusing to run a Quartus program named by a relative path in shell code: it may be "
                    "either edition. Give its full path, or hold both editions' leases")
            continue
        if held_quartus_lease(edition) is None:
            raise QuartusLeaseError(
                f"refusing to start licensed Quartus {edition} without a lease on "
                f"{socket.gethostname()}: take quartus_tools.quartus_lease({edition!r}) or run "
                f"under scripts/quartus_jobs.py run --edition {edition}")


_stdin_programs = threading.local()


@contextmanager
def stdin_program():
    """Mark launches in this block as feeding a program this code generated to
    a shell or interpreter on stdin (quartus_jobs.py's remote program, stop
    program and host probe). Any other launch whose program would come from
    stdin is refused: the hook cannot read it."""
    _stdin_programs.active = getattr(_stdin_programs, "active", 0) + 1
    try:
        yield
    finally:
        _stdin_programs.active -= 1


# The interpreters whose stdin programs matter here: shells and Python, the
# languages the repository's static guard reads (tests/test_quartus_lease.py).
# A program in any other language, from stdin or a file, is outside both.
INTERPRETERS = SHELLS | {"python", "python3"}
SHELL_OPERAND_OPTIONS = {"-o", "+o", "-O", "+O", "--rcfile", "--init-file"}


def _python_reads_stdin(arguments: list[str]) -> bool:
    """Whether python with these arguments reads code from stdin: no -c, -m
    or script operand, or -, or -i given before the program (interactive
    once it has run). Everything after the program is the program's argv."""
    interactive, index = False, 0
    while index < len(arguments):
        word = arguments[index]
        index += 1
        if word == "-":
            return True
        if word == "--":
            return interactive or index >= len(arguments) or arguments[index] == "-"
        if word in ("--version", "--help", "--help-env", "--help-xoptions", "--help-all"):
            return False  # prints and exits
        if word.startswith("--"):
            if word == "--check-hash-based-pycs":
                index += 1  # its operand
            continue
        if not word.startswith("-"):
            return interactive  # a script file is the program
        cluster = word[1:]
        for position, letter in enumerate(cluster):
            if letter in "WX":  # takes an operand: the rest of the cluster, or the next word
                if position == len(cluster) - 1:
                    index += 1
                break
            if letter in "cm":  # the program text or module follows
                return interactive
            if letter in "Vh?":  # version or help: prints and exits
                return False
            if letter == "i":
                interactive = True
    return True  # no program given: it is read from stdin


def _reads_program_from_stdin(texts: list[str]) -> bool:
    """A shell or Python with no program argument (or -s, or -), which reads
    its program from stdin; Python with -i reads it after its program too."""
    if not texts:
        return False
    name = os.path.basename(texts[0])
    if name == "busybox" and len(texts) > 1:
        return _reads_program_from_stdin(texts[1:])  # busybox APPLET [args]: the applet runs
    if re.fullmatch(r"python(3(\.\d+)?)?", name):
        return _python_reads_stdin(texts[1:])
    if name not in SHELLS:
        return False
    index = 1
    while index < len(texts):
        word = texts[index]
        if word in ("--version", "--help"):
            return False  # prints and exits
        if word in ("-s", "-"):
            return True
        if re.fullmatch(r"-[A-Za-z]*c[A-Za-z]*", word):
            return False  # the program is an argument
        if word == "--":
            index += 1
            break
        if word in SHELL_OPERAND_OPTIONS:
            index += 2
            continue
        if word.startswith(("-", "+")):
            index += 1
            continue
        return False  # the first operand is the program file
    return index >= len(texts) or texts[index] == "-"


SSH_OPERAND_OPTIONS = set("BbcDEeFIiJLlmOoPpQRSWw")


def _ssh_destination(texts: list[str]) -> int:
    """The index of ssh's destination: past its options, clustered (-vp 22)
    or not, and the operands of those that take one."""
    index = 1
    while index < len(texts) and texts[index].startswith("-") and texts[index] != "--":
        cluster = texts[index][1:]
        index += 1
        for position, letter in enumerate(cluster):
            if letter in SSH_OPERAND_OPTIONS:
                if position == len(cluster) - 1:
                    index += 1  # the operand is the next word
                break  # otherwise the rest of the cluster is the operand
    if index < len(texts) and texts[index] == "--":
        index += 1
    return index


def _command_start(command: list[str]) -> int | None:
    """Where a simple command's program word is, past assignments,
    redirections (with their operands) and reserved words."""
    index = 0
    while index < len(command):
        word = command[index]
        if word in SHELL_KEYWORDS or re.fullmatch(r"[A-Za-z_][A-Za-z0-9_]*=.*", word, re.S):
            index += 1
        elif re.fullmatch(r"[0-9]*[<>]+[&|]?|&>>?", word):
            index += 2
        elif word.isdigit() and index + 1 < len(command) and re.fullmatch(r"[<>]+[&|]?", command[index + 1]):
            index += 1
        else:
            return index
    return None


# The hosts with a licensed Quartus, under the names ssh reaches them by.
QUARTUS_HOSTS = {"powerboat", "chip-30x0-ai-dev", "fes-build-3090", "fes-hetzner", "fes-gcp-burst"}


def _ssh_to_quartus_host(texts: list[str]) -> bool:
    """Whether an ssh command line goes to a build host with Quartus (kits
    and other machines have none, so their commands are not Quartus runs)."""
    index = _ssh_destination(texts)
    if index >= len(texts) or any(c.isspace() for c in texts[index]):
        return False
    host = texts[index].rsplit("@", 1)[-1].split(":", 1)[0].lower()
    return host in QUARTUS_HOSTS or host.split(".", 1)[0] in QUARTUS_HOSTS


def _ssh_remote(texts: list[str]) -> list[str]:
    """ssh's remote command words. A host name has no whitespace: a word in
    the destination's place that has some is a command (an ssh-like helper
    called as `ssh "<command>"`, as the kit tooling does)."""
    index = _ssh_destination(texts)
    if index < len(texts) and any(c.isspace() for c in texts[index]):
        return texts[index:]
    return texts[index + 1:]


def _check_stdin_program(texts: list[str]) -> None:
    if getattr(_stdin_programs, "active", 0):
        return
    # Behind execution wrappers (env python3 -, timeout 60 sh), check each
    # place the eventual program could start.
    if texts and (os.path.basename(texts[0]) in SHELL_WRAPPERS | {"sudo", "busybox"}):
        for at in range(1, len(texts)):
            name = os.path.basename(texts[at])
            if name == "ssh" or name in INTERPRETERS or re.fullmatch(r"python(3(\.\d+)?)?", name):
                _check_stdin_program(texts[at:])
        return
    command = texts
    if command and os.path.basename(command[0]) == "ssh" and _ssh_to_quartus_host(command):
        remote_words = []
        for text in _ssh_remote(command):
            remote_words.extend(text.split())
        if not remote_words:
            raise QuartusLeaseError("refusing ssh that runs a program from its stdin, which cannot be checked "
                                    "for an unleased Quartus program: use scripts/quartus_jobs.py remote")
        # The remote command, wrappers and all, as a local one would be.
        _check_stdin_program(remote_words)
        return
    if _reads_program_from_stdin(command):
        raise QuartusLeaseError("refusing a shell or interpreter that reads its program from stdin, which "
                                "cannot be checked for an unleased Quartus program: pass it as an argument")


def _check_remote_quartus(argv) -> None:
    """ssh runs its command on another host, whose lease this process cannot
    hold: a remote command naming a leased Quartus program is refused unless
    it runs under `quartus_jobs.py run` there (as `quartus_jobs.py remote`
    arranges, passing its program on stdin)."""
    if isinstance(argv, (str, bytes, os.PathLike)):
        argv = [argv]
    texts = [os.fsdecode(a) if isinstance(a, (bytes, os.PathLike)) else str(a) for a in argv]
    # Through execution wrappers (env [-i] [NAME=value], timeout N, nice -n N,
    # nohup, exec...) to the command they run.
    # Wrapper options take operands of their own (env -u NAME, timeout -s
    # SIG), so rather than model each, a wrapped command line whose
    # arguments include ssh is taken to run ssh from there.
    if texts and (os.path.basename(texts[0]) in SHELL_WRAPPERS | {"sudo", "busybox"}):
        # Every ssh word, since one may be another option's operand (env -u ssh).
        for at, word in enumerate(texts):
            if at and os.path.basename(word) == "ssh":
                _check_remote_quartus(texts[at:])
        return
    if not texts or os.path.basename(texts[0]) != "ssh" or not _ssh_to_quartus_host(texts):
        return
    # ssh [options] destination [command [argument ...]]: skip the options
    # (and their operands) and the destination.
    remote = _ssh_remote(texts)
    tokens = []
    for text in remote:
        lexer = shlex.shlex(text.replace("\\\n", "").replace("\n", " ; "), posix=True, punctuation_chars=True)
        lexer.whitespace_split = True
        try:
            tokens.extend(lexer)
        except ValueError:
            tokens.extend(text.split())
    # Simple commands, split at shell separators.
    commands, command = [], []
    for token in tokens:
        if token in SHELL_SEPARATORS:
            commands.append(command)
            command = []
        else:
            command.append(token)
    commands.append(command)
    for command in commands:
        # The one exemption: a command that is itself `[python3] quartus_jobs.py run ... -- PROGRAM`.
        words = [w for w in command if not re.fullmatch(r"[A-Za-z_][A-Za-z0-9_]*=.*", w)]
        start = 1 if words and os.path.basename(words[0]).startswith("python") else 0
        wrapped = (len(words) > start + 1 and os.path.basename(words[start]) == "quartus_jobs.py"
                   and words[start + 1] == "run" and "--" in words)
        if not wrapped and _expanded_command(command):
            # The remote shell decides what an expanded command word names.
            raise QuartusLeaseError(
                "refusing an ssh remote command whose program comes from an expansion: run Quartus on "
                "another host through scripts/quartus_jobs.py remote")
        for index, token in enumerate(command):
            if not QUARTUS_PROGRAM.fullmatch(os.path.basename(token)):
                continue
            if index + 1 < len(command) and command[index + 1] in ("--version", "-v", "--help", "-h"):
                continue
            if wrapped and index > command.index("--"):
                continue
            raise QuartusLeaseError(
                f"refusing to run {token} on a remote host outside its lease: use scripts/quartus_jobs.py "
                "remote, or run it under quartus_jobs.py run there")


def _check_launch(argv, env, cwd=None, executable=None) -> None:
    """argv, and each value of the environment the child gets (its own, or
    this process's when none is given): a shell can run a program it finds
    there ($Q --flow compile). Each environment value is checked on its own,
    so a --help in one cannot excuse a program in another. Bare names resolve
    on the child's PATH, relative paths against its working directory."""
    _check_remote_quartus(argv)
    plain = [argv] if isinstance(argv, (str, bytes, os.PathLike)) else list(argv or ())
    plain = [os.fsdecode(t) if isinstance(t, (bytes, os.PathLike)) else str(t) for t in plain]
    if not isinstance(argv, (str, bytes)):
        _check_stdin_program(plain)
    # ssh inside shell code (sh -c 'ssh host quartus_fit top'): each simple
    # command of each shell payload is checked as a command line of its own.
    texts = [argv] if isinstance(argv, (str, bytes, os.PathLike)) else list(argv or ())
    texts = [os.fsdecode(t) if isinstance(t, (bytes, os.PathLike)) else str(t) for t in texts]
    for position in _shell_payloads(texts, isinstance(argv, (str, bytes))):
        code = texts[position].replace("\\\n", "").replace("\n", " ; ")
        lexer = shlex.shlex(code, posix=True, punctuation_chars=True)
        lexer.whitespace_split = True
        try:
            tokens = list(lexer)
        except ValueError:
            tokens = code.split()
        command = []
        for token in [*tokens, ";"]:
            if token in SHELL_SEPARATORS:
                # Whatever comes before it (assignments, redirections,
                # reserved words, wrappers), a command with an ssh word runs
                # ssh from there.
                # Every ssh word, since one may be another option's operand.
                for at, word in enumerate(command):
                    if os.path.basename(word) == "ssh":
                        _check_remote_quartus(command[at:])
                # A nested shell or Python reading its program from the
                # shell's stdin (or a pipe) is unchecked code too.
                head = _command_start(command)
                if head is not None:
                    _check_stdin_program(command[head:])
                command = []
            else:
                command.append(token)
    env = os.environ if env is None else env
    sources = [argv] + [[os.fsdecode(value)] for value in env.values() if isinstance(value, (str, bytes))]
    first = argv if isinstance(argv, (str, bytes, os.PathLike)) else (list(argv)[:1] or [None])[0]
    if executable is not None and (first is None or os.fsdecode(executable) != os.fsdecode(first)):
        # The program actually executed, when it is not argv[0].
        sources.append([os.fsdecode(executable)])
    search = ""
    for key in ("PATH", b"PATH"):
        try:
            search = env[key]
            break
        except (KeyError, TypeError):
            continue
    for source in sources:
        require_quartus_lease(source, search_path=os.fsdecode(search) if search else "", cwd=cwd)


def _launch_guard(event, args):
    if event == "subprocess.Popen":
        _check_launch(args[1] if args[1] is not None else args[0], args[3], args[2], executable=args[0])
    elif event in ("os.exec", "os.posix_spawn"):
        _check_launch(args[1], args[2] if len(args) > 2 else None, executable=args[0])
    elif event == "os.spawn":
        _check_launch(args[2], args[3] if len(args) > 3 else None, executable=args[1])
    elif event == "os.system":
        _check_launch(args[0], None)


sys.addaudithook(_launch_guard)
