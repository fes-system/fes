"""Verilator lease: one flock slot of this host's simulation pool.

Each listed build host has a counted pool of slot files sized to its CPUs and
RAM, so Verilator compiles and simulation binaries share the machine with
Quartus instead of filling every core. A slot file is never unlinked or
replaced: unlinking a held lock file would let a second job lock a new inode
at the same path.

A process whose ancestor holds a slot already holds the lease, so a nested
`make`, a sim script, or `verilator_jobs.py run` inside a leased wrapper does
not wait on its own parent.

On a machine that is not a listed build host the lease is a no-op, so CI and
laptops keep running Verilator as they do today. `FES_VERILATOR_LEASE=1`
forces the lease on; `FES_VERILATOR_LEASE=0` turns it off.
"""
from __future__ import annotations

from contextlib import contextmanager
import fcntl
import os
import shlex
import socket
import sys
import threading
import time
from pathlib import Path

# chip-30x0-ai-dev is also reached as fes-build-3090. Both names map to the
# listed pool key so a machine whose hostname is either alias still takes the
# lease and the memory reserve.
HOST_ALIASES = {
    "fes-build-3090": "chip-30x0-ai-dev",
    "chip-30x0-ai-dev": "chip-30x0-ai-dev",
}
LEASE_ENV = "FES_VERILATOR_LEASE"
JOBS_ENV = "FES_VERILATOR_JOBS"
ALLOW_UNLISTED_ENV = "FES_VERILATOR_ALLOW_UNLISTED"

# Per host: slot files, most-preferred first. Counts leave CPU and RAM for
# Quartus, the kits, and (on Powerboat) Deano's harness.
LEASE_POOLS = {
    "powerboat": tuple(f"/tmp/fes-verilator-slot-{n}.lock" for n in range(1, 5)),
    "chip-30x0-ai-dev": tuple(f"/tmp/fes-verilator-slot-{n}.lock" for n in range(1, 3)),
    "fes-hetzner": tuple(f"/tmp/fes-verilator-slot-{n}.lock" for n in range(1, 9)),
    "fes-gcp-burst": tuple(f"/tmp/fes-verilator-slot-{n}.lock" for n in range(1, 5)),
}
_BUILTIN_LEASE_POOLS = LEASE_POOLS
DEFAULT_POOL = ("/tmp/fes-verilator-slot-1.lock",)

HOST_CPUS = {
    "powerboat": 24,
    "chip-30x0-ai-dev": 16,
    "fes-hetzner": 32,
    "fes-gcp-burst": 16,
}
HOST_RAM_GIB = {
    "powerboat": (62, 20),
    "chip-30x0-ai-dev": (23, 8),
    "fes-hetzner": (125, 12),
    "fes-gcp-burst": (62, 8),
}
# Conservative booking for one Verilator compile or simulation job.
PEAK_RSS_GIB = 4
HOST_PEAK_RSS_GIB = {
    "powerboat": 4,
    "chip-30x0-ai-dev": 4,
    "fes-hetzner": 4,
    "fes-gcp-burst": 4,
}

LEASE_NOTICE_SECONDS = 60
PROBES = {"--version", "-v", "--help", "-h"}


class VerilatorLeaseError(RuntimeError):
    """A Verilator job would run without a required lease."""


class VerilatorLeaseTimeout(VerilatorLeaseError):
    """No slot came free before the caller's deadline."""


def canonical_host(name: str | None = None) -> str:
    host = (name or socket.gethostname()).split(".", 1)[0]
    return HOST_ALIASES.get(host, host)


def _pool_table_replaced() -> bool:
    return LEASE_POOLS is not _BUILTIN_LEASE_POOLS


def lease_required(host: str | None = None) -> bool:
    """Whether this machine takes a Verilator slot before a heavy sim job."""
    flag = os.environ.get(LEASE_ENV, "").strip().lower()
    if flag in {"0", "false", "no", "off"}:
        return False
    if flag in {"1", "true", "yes", "on"}:
        return True
    if _pool_table_replaced():
        return True
    host = canonical_host(host)
    if host in LEASE_POOLS:
        return True
    return os.environ.get(ALLOW_UNLISTED_ENV, "").strip().lower() in {"1", "true", "yes"}


def lease_pool(host: str | None = None) -> tuple[str, ...]:
    host = canonical_host(host)
    if host in LEASE_POOLS:
        return tuple(LEASE_POOLS[host])
    if _pool_table_replaced() or lease_required(host):
        return tuple(DEFAULT_POOL)
    return ()


def peak_rss_gib(host: str | None = None) -> int:
    return HOST_PEAK_RSS_GIB.get(canonical_host(host), PEAK_RSS_GIB)


def host_budget(host: str | None = None) -> tuple[int | None, int]:
    found = HOST_RAM_GIB.get(canonical_host(host))
    if found is None:
        return None, 0
    return found


def host_cpus(host: str | None = None) -> int:
    return HOST_CPUS.get(canonical_host(host), os.cpu_count() or 1)


def job_parallelism(host: str | None = None, requested: int | None = None,
                    held_quartus: int = 0) -> int:
    """Threads one leased job may use without filling the host beside Quartus."""
    cpus = max(host_cpus(host), 1)
    slots = max(len(lease_pool(host) or DEFAULT_POOL), 1)
    cap = max(1, cpus // slots)
    if held_quartus:
        cap = max(1, min(cap, max(1, (cpus - min(held_quartus * 4, cpus - 1)) // slots)))
    if requested is not None:
        cap = max(1, min(int(requested), cap, cpus))
    return cap


_local = threading.local()
_process_held: dict[str, tuple[str, object]] = {}
_own_descriptors: set[int] = set()
_descriptor_lock = threading.Lock()
_outer_claims: dict[str, int] = {}
_claim_lock = threading.Lock()
_hook_installed = False
_hook_active = threading.local()


def _thread_held() -> dict[str, tuple[str, object]]:
    if not hasattr(_local, "held"):
        _local.held = {}
    return _local.held


def _ancestors() -> set[int]:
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
    try:
        info = os.stat(path)
    except OSError:
        return None
    return f"{os.major(info.st_dev):02x}:{os.minor(info.st_dev):02x}:{info.st_ino}"


def flock_holders(path: str) -> set[int]:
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
    with _descriptor_lock:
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


def _outer_slot() -> str | None:
    pool = lease_pool()
    if not pool:
        return None
    inherited = _inherited_slot(pool)
    if inherited is not None:
        return inherited
    ancestors = _ancestors()
    for path in pool:
        if flock_holders(path) & ancestors:
            return path
    return None


def held_verilator_lease() -> str | None:
    held = _thread_held().get("slot") or _process_held.get("slot")
    if held is not None:
        return held[0]
    if not lease_required():
        return None
    return _outer_slot()


def verilator_lease_fd() -> int:
    held = _thread_held().get("slot") or _process_held.get("slot")
    if held is None:
        raise VerilatorLeaseError("cannot pass Verilator lease: this process holds no slot")
    path, stream = held
    if stream is not None:
        return stream.fileno()
    key = _file_key(path)
    if key is None:
        raise VerilatorLeaseError(f"cannot pass Verilator lease: slot {path} is missing")
    with _descriptor_lock:
        try:
            descriptors = os.listdir("/proc/self/fd")
        except OSError as error:
            raise VerilatorLeaseError(f"cannot inspect inherited Verilator lease: {error}") from error
        for name in descriptors:
            try:
                descriptor = int(name)
                if descriptor in _own_descriptors or not os.get_inheritable(descriptor):
                    continue
                if _file_key(f"/proc/self/fd/{name}") != key:
                    continue
                fcntl.flock(descriptor, fcntl.LOCK_EX | fcntl.LOCK_NB)
                return descriptor
            except (OSError, ValueError):
                continue
    raise VerilatorLeaseError(
        f"cannot pass Verilator lease for {path}: the ancestor holds the slot but did not pass its descriptor")


def _names_inode(path: str, stream) -> bool:
    try:
        named = os.stat(path)
    except OSError:
        return False
    opened = os.fstat(stream.fileno())
    return (named.st_dev, named.st_ino) == (opened.st_dev, opened.st_ino)


def _lock_slot(opened: list, index: int, path: str) -> bool:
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
            fresh = open(path, "a")
            _own_descriptors.add(fresh.fileno())
            _own_descriptors.discard(stream.fileno())
            stream.close()
            opened[index] = fresh
    return False


def _take(label: str, claim=None, deadline: float | None = None) -> tuple[str, object | None]:
    pool = lease_pool()
    if not pool:
        raise VerilatorLeaseError("no Verilator lease pool on this host")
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
                    raise VerilatorLeaseTimeout(
                        f"no Verilator slot came free on {socket.gethostname()} before the deadline")
                if time.monotonic() - notice >= LEASE_NOTICE_SECONDS:
                    holders = {path: sorted(flock_holders(path)) for path in pool}
                    print(f"Verilator lease: waiting for a slot on {socket.gethostname()}; "
                          f"holders {holders}", file=sys.stderr, flush=True)
                    notice = time.monotonic()
                time.sleep(2 if deadline is None else max(0.0, min(2.0, deadline - time.monotonic())))
    finally:
        with _descriptor_lock:
            for stream in opened:
                if chosen is None or stream is not chosen[1]:
                    _own_descriptors.discard(stream.fileno())
                    stream.close()
    if chosen[1] is not None:
        print(f"Verilator lease: holding {chosen[0]}"
              f"{', ' + label if label else ''}", file=sys.stderr, flush=True)
    return chosen


@contextmanager
def verilator_lease(*, label: str = "", deadline: float | None = None):
    """Hold a slot of this host's pool for the block.

    Reentrant: inside a lease already held (here, inherited or by an ancestor)
    it takes nothing more and releases nothing. On a machine that does not
    require a lease it yields immediately.
    """
    if not lease_required():
        yield "unleased"
        return
    mine = _thread_held().get("slot") or _process_held.get("slot")
    if mine is not None:
        yield mine[0]
        return
    outer = _outer_slot()

    def claim():
        with _claim_lock:
            if "slot" in _outer_claims:
                return None
            _outer_claims["slot"] = threading.get_ident()
            return outer

    path, stream = (claim(), None) if outer is not None else (None, None)
    if path is None:
        path, stream = _take(label, claim if outer is not None else None, deadline)
    if stream is None:
        _thread_held()["slot"] = (path, None)
        try:
            yield path
        finally:
            del _thread_held()["slot"]
            with _claim_lock:
                _outer_claims.pop("slot", None)
        return
    held = _thread_held()
    held["slot"] = (path, stream)
    try:
        yield path
    finally:
        del held["slot"]
        fcntl.flock(stream, fcntl.LOCK_UN)
        with _descriptor_lock:
            _own_descriptors.discard(stream.fileno())
            stream.close()


def hold_verilator_lease(*, label: str = "") -> str:
    """Hold a slot until this process exits, unless one is held."""
    held = held_verilator_lease()
    if held is not None:
        return held
    if not lease_required():
        return "unleased"
    _process_held["slot"] = _take(label)
    return _process_held["slot"][0]


def _command_words(argv) -> list[str]:
    if isinstance(argv, (str, bytes, os.PathLike)):
        text = os.fsdecode(argv)
        try:
            return shlex.split(text)
        except ValueError:
            return text.split()
    return [os.fsdecode(a) if isinstance(a, (bytes, os.PathLike)) else str(a) for a in (argv or ())]


def _is_probe(words: list[str]) -> bool:
    return any(word in PROBES for word in words[1:4])


def leased_launch(argv) -> bool:
    """Whether argv starts a Verilator compile or a Verilator simulation binary."""
    words = _command_words(argv)
    if not words:
        return False
    # Skip env assignments and common wrappers to the program word.
    index = 0
    while index < len(words) and (
            words[index] in {"command", "exec", "env", "nice", "nohup", "time"}
            or (words[index].startswith("-") and index > 0)
            or ("=" in words[index] and not words[index].startswith("-") and index == 0)):
        if words[index] in {"nice", "timeout"} and index + 1 < len(words):
            index += 2
            continue
        index += 1
    if index >= len(words):
        return False
    program = words[index]
    name = os.path.basename(program)
    rest = words[index:]
    if name in {"verilator", "verilator_bin"} or name.startswith("verilator"):
        return not _is_probe(rest)
    if name.startswith("V") and name[1:2].isalnum():
        lowered = program.replace("\\", "/")
        if any(part in lowered for part in ("/obj_dir/", "/build/", "/sim/", "obj_dir/", "build/sim")):
            return True
        if name.startswith("Vfes") or name.startswith("Vpong"):
            return True
    return False


def ensure_lease_for_launch(argv) -> None:
    """Take a process-lifetime slot before a heavy Verilator launch on a fleet host."""
    if not lease_required() or not leased_launch(argv):
        return
    if held_verilator_lease() is not None:
        return
    hold_verilator_lease(label=os.path.basename(_command_words(argv)[0]))


def _launch_guard(event, args):
    if getattr(_hook_active, "busy", False):
        return
    _hook_active.busy = True
    try:
        if not lease_required():
            return
        if event == "subprocess.Popen":
            ensure_lease_for_launch(args[1] if args[1] is not None else args[0])
        elif event in ("os.exec", "os.posix_spawn"):
            ensure_lease_for_launch(args[1])
        elif event == "os.spawn":
            ensure_lease_for_launch(args[2])
        elif event == "os.system":
            ensure_lease_for_launch(args[0])
    except VerilatorLeaseError:
        raise
    finally:
        _hook_active.busy = False


def install_launch_guard() -> None:
    """Install the audit hook once. Safe to call from sim helpers at import."""
    global _hook_installed
    if _hook_installed:
        return
    sys.addaudithook(_launch_guard)
    _hook_installed = True


install_launch_guard()
