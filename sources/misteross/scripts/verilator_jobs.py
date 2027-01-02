#!/usr/bin/env python3
"""Run Verilator jobs under the shared simulation lease, here or on a free host.

    verilator_jobs.py status
        This host's slots and who holds them.

    verilator_jobs.py run [--label L] [--cap-minutes N] [--stay]
                          [--yield-after-minutes N] [--jobs N] -- COMMAND...
        Hold a slot of this host's pool while COMMAND runs. For uncommitted
        bytes, a local tree, or a job that must stay on this host. A direct
        `run` that has waited for a slot or for memory for
        --yield-after-minutes (default 3) releases its slot and exits 76 when
        another local host is ready. --stay keeps waiting here.

    verilator_jobs.py pick [--burst] [--json]
        Probe the local build hosts and print the one to use. A host without
        `verilator` is skipped. fes-hetzner is chosen first when it has
        Verilator and can admit the job. --burst also considers the paid
        cloud host when no local host is ready.

    verilator_jobs.py remote [--host auto|HOST] [--burst] [--commit REV]
                             [--label L] [--jobs N] -- COMMAND...
        Check a pushed commit out into a new run directory under
        /data/projects/fes-verilator on the chosen host and run COMMAND there
        from sources/misteross, under `run`. fes-gcp-burst is never chosen
        unless --burst or that host is named.

    verilator_jobs.py prune [--dry-run] [--json]
        Delete completed run directories outside the retention window.
        Unowned finished runs expire after a short default age. An OWNER
        file with a future expires: date keeps the run. A run is left alone
        while it is queued or running, or when a retained or baseline record
        names it. --dry-run reports each candidate and the total bytes.

`run` holds the slot until every process of the job has exited, prints a
heartbeat every minute, and stops the job at its time cap (default 120
minutes; exit 124). Both `run` and `remote` refuse a filesystem with under
30 GiB free (exit 75). Exit 76 is "other-host-ready", not a failed build.
"""
from __future__ import annotations

import argparse
import contextlib
import fcntl
from datetime import datetime, timedelta, timezone
import json
import math
import os
from pathlib import Path
import re
import shlex
import shutil
import signal
import socket
import stat
import subprocess
import sys
import time

ROOT = Path(__file__).resolve().parents[1]
REPO = ROOT.parents[1]
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))

from scripts import run_owner  # noqa: E402
from scripts import verilator_tools as vt  # noqa: E402

LOCAL_HOSTS = ("powerboat", "chip-30x0-ai-dev", "fes-hetzner")
PREFERRED_LOCAL_HOST = "fes-hetzner"
BURST_HOSTS = ("fes-gcp-burst",)
HOSTS = LOCAL_HOSTS + BURST_HOSTS
HOST_ALIASES = vt.HOST_ALIASES
PROJECTS = "/data/projects/fes-verilator"
SSH = ("ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=15", "-o", "ServerAliveInterval=30")

JOB_TOKEN = "FES_VERILATOR_JOB"
DEFAULT_CAP_MINUTES = 120
KILL_GRACE_SECONDS = 60
HEARTBEAT_SECONDS = 60
MIN_FREE_GIB = 30
DEFAULT_YIELD_AFTER_SECONDS = 180
YIELD_AFTER_ENV = "FES_VERILATOR_YIELD_AFTER_SECONDS"
YIELD_PROBE_SECONDS = 9
OTHER_HOST_EXIT = 76
REPROBE_SECONDS = 60
ADMISSION_LOCK = "/tmp/fes-verilator-admission.lock"
ADMISSION_WAITERS = "/tmp/fes-verilator-admission-waiting"
ADMISSION_RETRY_SECONDS = 30
NOTIFY_ENV = "FES_VERILATOR_NOTIFY"
FALLBACK_NOTIFY_ENV = "FES_QUARTUS_NOTIFY"
DISPATCH_CLAIMS = "/tmp/fes-verilator-dispatch-claims"
DISPATCH_CLAIM_ENV = "FES_VERILATOR_DISPATCH_CLAIM"
DISPATCH_CLAIM_TTL_SECONDS = 600
DISPATCH_CLAIM_ID = re.compile(r"^[0-9a-f]{16}$")
LOAD_READY_FACTOR = 2.0
VERILATOR_CANDIDATES = (
    "/data/fes-verilator/bin/verilator",
    "/usr/local/bin/verilator",
    "/usr/bin/verilator",
)
RUN_OWNER_KEEP_DAYS = 2
RUNS_ROOT = Path(PROJECTS) / "runs"
PRUNE_KEEP_LAST = 10
PRUNE_MAX_AGE_SECONDS = run_owner.DEFAULT_UNOWNED_MAX_AGE_HOURS * 60 * 60
PRUNE_OWNER_MAX_AGE_SECONDS = run_owner.DEFAULT_OWNER_MAX_AGE_HOURS * 60 * 60
PRUNE_HANDOVER_SECONDS = 2 * 60 * 60
PRUNE_ENV = "FES_VERILATOR_AUTO_PRUNE"
PRUNE_KEEP_LAST_ENV = "FES_VERILATOR_PRUNE_KEEP_LAST"
PRUNE_MAX_AGE_ENV = "FES_VERILATOR_PRUNE_MAX_AGE"
PRUNE_OWNER_MAX_AGE_ENV = "FES_VERILATOR_PRUNE_OWNER_MAX_AGE"

PROBE = r"""
import json, os, shutil, sys, time
def key(path):
    try: s = os.stat(path)
    except OSError: return None
    return "%02x:%02x:%d" % (os.major(s.st_dev), os.minor(s.st_dev), s.st_ino)
def start_time(pid):
    try: return open("/proc/%d/stat" % pid, "rb").read().rsplit(b")", 1)[1].split()[19].decode()
    except (OSError, IndexError): return ""

config = json.loads(sys.argv[1])
held = {}
for line in open("/proc/locks"):
    f = line.split()
    if len(f) >= 6 and f[1] == "FLOCK" and f[3] == "WRITE":
        try: held.setdefault(f[5], set()).add(int(f[4]))
        except ValueError: pass
mem = {l.split(":")[0]: int(l.split()[1]) for l in open("/proc/meminfo")}

waiting = set()
try: names = os.listdir(config["waiters"])
except OSError: names = []
for name in names:
    try:
        pid = int(name)
        if name.isdigit() and open(os.path.join(config["waiters"], name)).read().strip() == start_time(pid):
            waiting.add(pid)
    except (OSError, ValueError): pass

claimed_slots = 0
claims_dir = config.get("claims")
now = time.time()
if claims_dir:
    try: claim_names = os.listdir(claims_dir)
    except OSError: claim_names = []
    for name in claim_names:
        if not name.endswith(".json"):
            continue
        path = os.path.join(claims_dir, name)
        try:
            row = json.load(open(path))
            expires = float(row["expires"])
            if expires <= now:
                try: os.unlink(path)
                except OSError: pass
                continue
            claimed_slots += 1
        except (OSError, ValueError, TypeError, KeyError):
            continue

def free_disk(path):
    while not os.path.isdir(path):
        parent = os.path.dirname(path)
        if parent == path:
            break
        path = parent
    try:
        return shutil.disk_usage(path).free // 1024 ** 3
    except OSError:
        return 0

def command(pid):
    try: return open("/proc/%d/cmdline" % pid, "rb").read(4096).replace(b"\0", b" ").decode(errors="replace").strip()[:120]
    except OSError: return ""

def which_verilator():
    for candidate in ("/data/fes-verilator/bin/verilator", "/usr/local/bin/verilator", "/usr/bin/verilator"):
        if os.path.isfile(candidate) and os.access(candidate, os.X_OK):
            return candidate
    for directory in os.environ.get("PATH", "").split(os.pathsep):
        candidate = os.path.join(directory or ".", "verilator")
        if os.path.isfile(candidate) and os.access(candidate, os.X_OK):
            return candidate
    return ""

quartus_locks = []
for pattern_dir in ("/tmp",):
    try:
        for name in os.listdir(pattern_dir):
            if name.startswith("fes-quartus-") and name.endswith(".lock"):
                quartus_locks.append(os.path.join(pattern_dir, name))
            elif name.startswith("lander-quartus-") and name.endswith(".lock"):
                quartus_locks.append(os.path.join(pattern_dir, name))
    except OSError:
        pass
held_quartus = sum(1 for path in quartus_locks if key(path) in held)

print(json.dumps({
    "slots": {p: key(p) in held for p in config["slots"]},
    "holders": {p: [[pid, command(pid)] for pid in sorted(held.get(key(p), ()))]
                for p in config["slots"]},
    "available_kib": mem["MemAvailable"],
    "reserved_kib": 0,
    "claimed_slots": claimed_slots,
    "held_quartus_slots": held_quartus,
    "load_1m": round(os.getloadavg()[0], 2),
    "cpus": os.cpu_count() or 1,
    "verilator": which_verilator(),
    "free_disk_gib": free_disk(config["projects"]),
    "home": os.path.expanduser("~"),
    "waiting": len(waiting),
}))
"""

_CLAIM_WRITE = r"""
import json, os, sys, tempfile
directory, claim_id, payload = sys.argv[1], sys.argv[2], sys.argv[3]
os.makedirs(directory, mode=0o1777, exist_ok=True)
fd, tmp = tempfile.mkstemp(prefix=".claim-", dir=directory)
try:
    os.write(fd, payload.encode())
    os.fchmod(fd, 0o644)
finally:
    os.close(fd)
os.replace(tmp, os.path.join(directory, claim_id + ".json"))
"""

_CLAIM_DELETE = r"""
import os, sys
path = sys.argv[1]
try:
    os.unlink(path)
except FileNotFoundError:
    pass
"""


class Cancelled(Exception):
    def __init__(self, number: int):
        super().__init__(f"signal {number}")
        self.number = number


def local_host() -> str:
    return socket.gethostname()


def _this_machine_hosts() -> frozenset[str]:
    me = local_host()
    short = me.split(".", 1)[0]
    names = {me, short, me.lower(), short.lower()}
    canonical = vt.canonical_host(short)
    names.add(canonical)
    for alias, target in HOST_ALIASES.items():
        if vt.canonical_host(alias) == canonical or vt.canonical_host(target) == canonical:
            names.add(alias)
            names.add(target)
    lowered = {name.lower() for name in names}
    for host in LOCAL_HOSTS:
        if host.lower() in lowered or vt.canonical_host(host) == canonical:
            names.add(host)
    return frozenset(names)


def _start_time(pid: int) -> str:
    try:
        return Path(f"/proc/{pid}/stat").read_bytes().rsplit(b")", 1)[1].split()[19].decode()
    except (OSError, IndexError):
        return ""


def _command(pid: int) -> str:
    try:
        return Path(f"/proc/{pid}/cmdline").read_bytes().replace(b"\0", b" ").decode(errors="replace")[:120]
    except OSError:
        return "?"


def _mem_available_kib() -> int:
    for line in Path("/proc/meminfo").read_text().splitlines():
        if line.startswith("MemAvailable:"):
            return int(line.split()[1])
    raise OSError("no MemAvailable in /proc/meminfo")


def _load_1m() -> float:
    try:
        return os.getloadavg()[0]
    except OSError:
        return 0.0


def probe(host: str, timeout: float = 60) -> dict:
    slots = list(vt.lease_pool(host) or vt.DEFAULT_POOL)
    config = json.dumps({"slots": slots, "waiters": ADMISSION_WAITERS, "projects": PROJECTS,
                         "claims": DISPATCH_CLAIMS}, separators=(",", ":"))
    # Pass the probe as -c so a process that imported quartus_tools can still
    # launch it: that lease refuses an interpreter that reads its program from stdin.
    local = host == local_host() or vt.canonical_host(host) == vt.canonical_host()
    command = [sys.executable, "-c", PROBE, config] if local \
        else [*SSH, host, shlex.join(["python3", "-c", PROBE, config])]
    try:
        result = subprocess.run(command, capture_output=True, text=True, timeout=max(timeout, 1))
        if result.returncode:
            return {"host": host, "error": (result.stderr or result.stdout).strip()[-300:]}
        data = json.loads(result.stdout)
        if not isinstance(data, dict) or not {"slots", "available_kib", "home"} <= set(data):
            raise ValueError("probe answered without slots, available memory, and home")
    except (subprocess.TimeoutExpired, OSError, ValueError) as error:
        return {"host": host, "error": f"probe failed: {error}"[:300]}
    data["host"] = host
    claimed = int(data.get("claimed_slots") or 0)
    data["free"] = max(0, sum(not busy for busy in data["slots"].values()) - claimed)
    data.setdefault("reserved_kib", 0)
    data.setdefault("held_quartus_slots", 0)
    data.setdefault("load_1m", 0)
    data.setdefault("cpus", 1)
    data.setdefault("verilator", "")
    return data


def _admissible_kib(p: dict) -> int:
    return int(p.get("available_kib", 0)) - int(p.get("reserved_kib", 0))


def not_ready_reason(p: dict) -> str | None:
    if "error" in p:
        return f"probe error: {p['error']}"
    reasons = []
    if not p.get("verilator"):
        reasons.append("verilator is not installed")
    if p.get("free", 0) <= 0:
        holders = sorted({(pid, name) for held in p.get("holders", {}).values() for pid, name in held})
        reasons.append("no free Verilator slot" + (
            " (held by " + ", ".join(f"pid {pid}" + (f" `{name}`" if name else "") for pid, name in holders) + ")"
            if holders else ""))
    gib = 1024 ** 2
    need = vt.peak_rss_gib(p["host"]) * gib
    ram = vt.host_budget(p["host"])
    reserve = (ram[1] if ram[0] is not None else 0) * gib
    if _admissible_kib(p) < need + reserve:
        reasons.append(f"not enough unreserved memory: {_admissible_kib(p) // gib} GiB unreserved, "
                       f"{need // gib} GiB needed plus {reserve // gib} GiB host reserve")
    cpus = max(int(p.get("cpus") or 1), 1)
    load = float(p.get("load_1m") or 0)
    if load >= cpus * LOAD_READY_FACTOR:
        reasons.append(f"load {load:g} is at or above {LOAD_READY_FACTOR:g}x {cpus} CPUs")
    if p.get("free_disk_gib", MIN_FREE_GIB) < MIN_FREE_GIB:
        reasons.append(f"{PROJECTS} has {p['free_disk_gib']} GiB free, under {MIN_FREE_GIB} GiB")
    return " and ".join(reasons) or None


def is_ready(p: dict) -> bool:
    return not_ready_reason(p) is None


def dispatch_claim_still_fits(p: dict) -> bool:
    if "error" in p:
        return True
    slots = p.get("slots")
    if isinstance(slots, dict) and slots:
        held = sum(1 for busy in slots.values() if busy)
        claimed = int(p.get("claimed_slots") or 0)
        if held + claimed > len(slots):
            return False
    if not p.get("verilator", True):
        return False
    ram = vt.host_budget(p.get("host"))
    reserve = (ram[1] if ram[0] is not None else 0) * 1024 * 1024
    if "available_kib" in p and _admissible_kib(p) < reserve:
        return False
    if p.get("free_disk_gib", MIN_FREE_GIB) < MIN_FREE_GIB:
        return False
    return True


def active_burst_hosts() -> tuple[str, ...]:
    env_enabled = os.environ.get("FES_VERILATOR_BURST", "").strip().lower() in ("1", "true", "yes")
    if env_enabled:
        return BURST_HOSTS
    try:
        from scripts import gcp_burst
    except ImportError:
        sys.path.insert(0, str(REPO))
        try:
            from scripts import gcp_burst  # type: ignore
        except ImportError:
            return ()
    return tuple(host for host in BURST_HOSTS if gcp_burst.configured_for_host(host) is not None)


def pick(timeout: float = 60, *, allow_burst: bool = False,
         exclude: frozenset[str] = frozenset()) -> tuple[str | None, list[dict], bool]:
    """The host to run a Verilator job on, every probe, and whether it is ready."""
    local = [host for host in LOCAL_HOSTS if host not in exclude]
    probes = [probe(host, timeout=timeout / max(len(local), 1)) for host in local]

    def rank(p):
        is_local = p["host"] in LOCAL_HOSTS
        preferred = p["host"] == PREFERRED_LOCAL_HOST
        load = float(p.get("load_1m") or 0)
        quartus = int(p.get("held_quartus_slots") or 0)
        if is_ready(p):
            return True, is_local, preferred, p.get("free", 0), _admissible_kib(p), -quartus, -load
        return False, is_local, False, 0, _admissible_kib(p), -quartus, -load

    ready_local = [p for p in probes if is_ready(p)]
    if ready_local:
        best = max(ready_local, key=rank)
        return best["host"], probes, True

    if allow_burst:
        burst = [host for host in active_burst_hosts() if host not in exclude]
        if burst:
            burst_timeout = min(10.0, max(timeout / len(burst), 1.0))
            probes.extend(probe(host, timeout=burst_timeout) for host in burst)

    usable = [p for p in probes if "error" not in p and p.get("verilator")]
    if not usable:
        return None, probes, False
    best = max(usable, key=rank)
    return best["host"], probes, is_ready(best)


def status() -> int:
    print(f"{local_host()} verilator:")
    pool = vt.lease_pool() or vt.DEFAULT_POOL
    for path in pool:
        holders = sorted(vt.flock_holders(path))
        described = ", ".join(f"{pid} {_command(pid)}" for pid in holders) or "free"
        meta = Path(path + ".verilator-job.json")
        extra = ""
        if meta.is_file():
            try:
                row = json.loads(meta.read_text())
                extra = f" label={row.get('label', '')} jobs={row.get('jobs', '')}"
            except (OSError, ValueError):
                extra = ""
        print(f"  {path}: {described}{extra}")
    waiting = Path(ADMISSION_WAITERS)
    if waiting.is_dir():
        names = sorted(waiting.iterdir())
        print(f"  waiting: {len(names)}")
    claims = Path(DISPATCH_CLAIMS)
    if claims.is_dir():
        live = 0
        now = time.time()
        for path in claims.glob("*.json"):
            try:
                if float(json.loads(path.read_text())["expires"]) > now:
                    live += 1
            except (OSError, ValueError, KeyError, TypeError):
                continue
        print(f"  dispatch claims: {live}")
    return 0


def _children_of_self() -> set[int]:
    me, found = os.getpid(), set()
    for entry in os.listdir("/proc"):
        if entry.isdigit():
            try:
                if int(Path(f"/proc/{entry}/stat").read_bytes().rsplit(b")", 1)[1].split()[1]) == me:
                    found.add(int(entry))
            except (OSError, IndexError, ValueError):
                continue
    return found


def _set_subreaper(on: bool) -> bool:
    import ctypes
    libc = ctypes.CDLL(None, use_errno=True)
    previous = ctypes.c_int(0)
    libc.prctl(37, ctypes.byref(previous), 0, 0, 0)
    if libc.prctl(36, int(on), 0, 0, 0) != 0:
        raise OSError(ctypes.get_errno(), "prctl(PR_SET_CHILD_SUBREAPER) failed")
    return bool(previous.value)


def job_processes(token: str, root: int | None = None, adopted_except: set[int] | None = None) -> dict[int, int]:
    marker = f"{JOB_TOKEN}={token}".encode()
    page_kib = os.sysconf("SC_PAGE_SIZE") // 1024
    parents, rss, tagged = {}, {}, set()
    for entry in os.listdir("/proc"):
        if not entry.isdigit() or int(entry) == os.getpid():
            continue
        pid = int(entry)
        try:
            fields = Path(f"/proc/{entry}/stat").read_bytes().rsplit(b")", 1)[1].split()
            if fields[0] == b"Z":
                continue
            parents[pid] = int(fields[1])
            rss[pid] = int(Path(f"/proc/{entry}/statm").read_text().split()[1]) * page_kib
            if marker in Path(f"/proc/{entry}/environ").read_bytes().split(b"\0"):
                tagged.add(pid)
        except (OSError, IndexError, ValueError):
            continue
    children: dict[int, list[int]] = {}
    for pid, parent in parents.items():
        children.setdefault(parent, []).append(pid)
    adopted = set(children.get(os.getpid(), ())) - (adopted_except or set()) if adopted_except is not None else set()
    found, pending = set(), [*tagged, *adopted, *([root] if root in parents else [])]
    while pending:
        pid = pending.pop()
        if pid in found:
            continue
        found.add(pid)
        pending.extend(children.get(pid, ()))
    # A process can exit between stat and statm. Keep the parent links and
    # lease coverage for this scan, counting only RSS we could sample.
    return {pid: rss.get(pid, 0) for pid in found}


def _reap_adopted(keep: set[int]) -> None:
    for pid in _children_of_self() - keep:
        try:
            os.waitpid(pid, os.WNOHANG)
        except ChildProcessError:
            pass


def _best_effort_write(path: Path, text: str) -> None:
    try:
        path.write_text(text)
    except OSError as error:
        print(f"verilator_jobs: could not write {path}: {error}", file=sys.stderr, flush=True)


def _launcher(process) -> list[int]:
    return [process.pid] if process is not None and process.poll() is None else []


def _signal_all(pids, number: int) -> None:
    seen = set()
    for pid in pids:
        if pid in seen:
            continue
        seen.add(pid)
        try:
            os.killpg(pid, number)
        except (ProcessLookupError, PermissionError, OSError):
            try:
                os.kill(pid, number)
            except (ProcessLookupError, PermissionError):
                pass


def _stop_job(process: subprocess.Popen | None, scan) -> None:
    if process is None:
        return
    previous = {sig: signal.signal(sig, signal.SIG_IGN) for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP)}
    try:
        _signal_all([*_launcher(process), *scan()], signal.SIGTERM)
        deadline = time.monotonic() + KILL_GRACE_SECONDS
        while True:
            if process.poll() is None or scan():
                if time.monotonic() >= deadline:
                    _signal_all([*_launcher(process), *scan()], signal.SIGKILL)
                time.sleep(0.2)
                continue
            return
    finally:
        for sig, handler in previous.items():
            signal.signal(sig, handler)


def _claim_path(claim_id: str) -> str:
    return f"{DISPATCH_CLAIMS}/{claim_id}.json"


def _run_on_host(host: str, program: str, args: list[str], timeout: float = 30) -> None:
    local = host == local_host() or vt.canonical_host(host) == vt.canonical_host()
    command = [sys.executable, "-c", program, *args] if local \
        else [*SSH, host, shlex.join(["python3", "-c", program, *args])]
    result = subprocess.run(command, capture_output=True, text=True, timeout=max(timeout, 1))
    if result.returncode:
        raise OSError((result.stderr or result.stdout).strip()[-300:] or "claim command failed")


def place_dispatch_claim(host: str, peak_gib: int, ttl: float = DISPATCH_CLAIM_TTL_SECONDS) -> str | None:
    claim_id = os.urandom(8).hex()
    payload = json.dumps({"peak_gib": int(peak_gib), "expires": time.time() + max(ttl, 1)},
                         separators=(",", ":"))
    try:
        _run_on_host(host, _CLAIM_WRITE, [DISPATCH_CLAIMS, claim_id, payload])
    except (OSError, subprocess.SubprocessError) as error:
        print(f"verilator_jobs: could not place a dispatch claim on {host}: {error}",
              file=sys.stderr, flush=True)
        return None
    return claim_id


def release_dispatch_claim(host: str, claim_id: str | None) -> None:
    if not claim_id or not DISPATCH_CLAIM_ID.fullmatch(claim_id):
        return
    try:
        _run_on_host(host, _CLAIM_DELETE, [_claim_path(claim_id)])
    except (OSError, subprocess.SubprocessError) as error:
        print(f"verilator_jobs: could not release dispatch claim {claim_id} on {host}: {error}",
              file=sys.stderr, flush=True)


def clear_own_dispatch_claim() -> None:
    claim_id = os.environ.get(DISPATCH_CLAIM_ENV, "").strip()
    if not DISPATCH_CLAIM_ID.fullmatch(claim_id):
        return
    Path(_claim_path(claim_id)).unlink(missing_ok=True)


def other_ready_local_host(timeout: float = YIELD_PROBE_SECONDS) -> str | None:
    exclude = _this_machine_hosts()
    try:
        host, _probes, ready = pick(timeout=timeout, allow_burst=False, exclude=exclude)
    except (OSError, subprocess.SubprocessError, ValueError) as error:
        print(f"verilator_jobs: could not check other hosts: {error}", file=sys.stderr, flush=True)
        return None
    if not ready or not host or host in BURST_HOSTS or host in exclude:
        return None
    return host


def resolved_yield_after_seconds(cli_seconds: float | None = None) -> float:
    if cli_seconds is not None:
        value = cli_seconds
    else:
        raw = os.environ.get(YIELD_AFTER_ENV, "").strip()
        if raw:
            try:
                value = float(raw)
            except ValueError as error:
                raise SystemExit(f"{YIELD_AFTER_ENV} must be a number of seconds, not {raw!r}") from error
        else:
            value = float(DEFAULT_YIELD_AFTER_SECONDS)
    if not math.isfinite(value) or value < 0:
        raise SystemExit(f"the yield wait must be a finite number of seconds >= 0, not {value}")
    return value


def _write_holder_metadata(slot: str, label: str, jobs: int) -> None:
    path = Path(slot + ".verilator-job.json")
    payload = {
        "schema_version": 1,
        "pid": os.getpid(),
        "start_time": _start_time(os.getpid()),
        "label": label,
        "jobs": jobs,
        "peak_gib": vt.peak_rss_gib(),
    }
    _best_effort_write(path, json.dumps(payload) + "\n")


def _remove_holder_metadata(slot: str, pid: int, start_time: str) -> None:
    path = Path(slot + ".verilator-job.json")
    try:
        row = json.loads(path.read_text())
    except (OSError, ValueError):
        return
    if row.get("pid") == pid and row.get("start_time") == start_time:
        path.unlink(missing_ok=True)


def admit(slot: str, deadline: float = float("inf"), *,
          yield_after: float | None = None) -> bool | str:
    gib_kib = 1024 * 1024
    need = vt.peak_rss_gib() * gib_kib
    ram = vt.host_budget()
    reserve = (ram[1] if ram[0] is not None else 0) * gib_kib
    marker = Path(ADMISSION_WAITERS, str(os.getpid()))
    next_yield_check = None if yield_after is None else time.monotonic() + yield_after
    try:
        while True:
            with open(ADMISSION_LOCK, "a") as guard:
                fcntl.flock(guard, fcntl.LOCK_EX)
                if time.monotonic() >= deadline:
                    return False
                available = _mem_available_kib()
                load = _load_1m()
                cpus = os.cpu_count() or 1
                memory_ready = available - need >= reserve
                load_ready = load < cpus * LOAD_READY_FACTOR
                if memory_ready and load_ready:
                    marker.unlink(missing_ok=True)
                    return True
                marker.parent.mkdir(mode=0o1777, exist_ok=True)
                marker.write_text(_start_time(os.getpid()))
            print(f"verilator_jobs: waiting for memory/load: {available / gib_kib:.1f} GiB available, "
                  f"{reserve / gib_kib:g} GiB host reserve, {need / gib_kib:g} GiB needed, "
                  f"load {load:.1f}/{cpus} CPUs", file=sys.stderr, flush=True)
            if next_yield_check is not None and time.monotonic() >= next_yield_check:
                other = other_ready_local_host(timeout=YIELD_PROBE_SECONDS)
                if other:
                    return other
                next_yield_check = time.monotonic() + REPROBE_SECONDS
            sleep_for = min(ADMISSION_RETRY_SECONDS, deadline - time.monotonic())
            if next_yield_check is not None:
                sleep_for = min(sleep_for, next_yield_check - time.monotonic())
            time.sleep(max(0.0, sleep_for))
    finally:
        marker.unlink(missing_ok=True)


def notify(summary: dict) -> None:
    text = json.dumps(summary, indent=2) + "\n"
    run_dir = os.environ.get("FES_VERILATOR_RUN_DIR")
    if run_dir:
        _best_effort_write(Path(run_dir, "result.json"), text)
    hook = os.environ.get(NOTIFY_ENV) or os.environ.get(FALLBACK_NOTIFY_ENV)
    if hook:
        try:
            subprocess.run(["sh", "-c", hook], input=text, text=True, timeout=60, check=False)
        except (OSError, subprocess.SubprocessError) as error:
            print(f"verilator_jobs: notify hook failed: {error}", file=sys.stderr, flush=True)


def find_verilator(path: str | None = None) -> str:
    """The Verilator executable this host should run, including installs off PATH."""
    search = os.environ.get("PATH", "") if path is None else path
    for candidate in VERILATOR_CANDIDATES:
        if os.path.isfile(candidate) and os.access(candidate, os.X_OK):
            return candidate
    for directory in search.split(os.pathsep):
        candidate = os.path.join(directory or ".", "verilator")
        if os.path.isfile(candidate) and os.access(candidate, os.X_OK):
            return candidate
    return ""


def apply_verilator_env(env: dict) -> dict:
    """Put the detected Verilator install on PATH and name it in the job environment."""
    found = find_verilator(env.get("PATH", ""))
    if not found:
        return env
    bindir = str(Path(found).resolve().parent)
    parts = [part for part in env.get("PATH", "").split(os.pathsep) if part]
    if bindir not in parts:
        env["PATH"] = bindir + (os.pathsep + env["PATH"] if env.get("PATH") else "")
    env["VERILATOR"] = found
    root = Path(found).resolve().parent.parent / "share" / "verilator"
    if root.is_dir():
        env["VERILATOR_ROOT"] = str(root)
    return env


def verilator_env_setup() -> list[str]:
    """Bash that exposes a detected Verilator install to a remote job."""
    candidates = " ".join(shlex.quote(path) for path in VERILATOR_CANDIDATES)
    return [
        "verilator_bin=",
        f"for candidate in {candidates}; do",
        '  if [ -x "$candidate" ]; then verilator_bin=$candidate; break; fi',
        "done",
        'if [ -z "$verilator_bin" ]; then verilator_bin=$(command -v verilator || true); fi',
        'if [ -n "$verilator_bin" ]; then',
        '  export PATH="$(dirname "$verilator_bin"):$PATH"',
        '  export VERILATOR="$verilator_bin"',
        '  verilator_root="$(dirname "$(dirname "$verilator_bin")")/share/verilator"',
        '  if [ -d "$verilator_root" ]; then export VERILATOR_ROOT="$verilator_root"; fi',
        "fi",
    ]


def owner_record(*, host: str, commit: str, label: str, created: str, expires: str) -> str:
    return (
        "owner: verilator_jobs.py / FES\n"
        f"purpose: remote Verilator job {label} for {commit} on {host}\n"
        f"created: {created}\n"
        f"expires: {expires}\n"
        "keep: OWNER, job.json, job.log, result.json, peak-rss.json, heartbeat\n"
    )


def _merge_makeflags(existing: str, jobs: int) -> str:
    """Set -j<jobs> in MAKEFLAGS without dropping flags such as dry-run (-n)."""
    raw = existing.strip()
    if not raw:
        return f"-j{jobs}"
    if raw == "--":
        flags_part, sep, rest = "", " -- ", ""
    elif raw.startswith("-- "):
        flags_part, sep, rest = "", " -- ", raw[3:]
    else:
        flags_part, sep, rest = raw.partition(" -- ")
    kept: list[str] = []
    tokens = flags_part.split()
    skip_next = False
    for index, tok in enumerate(tokens):
        if skip_next:
            skip_next = False
            continue
        if tok in {"-j", "--jobs"}:
            if index + 1 < len(tokens) and tokens[index + 1].isdigit():
                skip_next = True
            continue
        if tok.startswith("--jobs=") or (tok.startswith("-j") and tok[2:].isdigit()):
            continue
        kept.append(tok)
    kept.append(f"-j{jobs}")
    merged = " ".join(kept)
    return f"{merged}{sep}{rest}" if sep else merged


def job_environment(jobs: int) -> dict:
    env = dict(os.environ)
    env[vt.JOBS_ENV] = str(jobs)
    env["MAKEFLAGS"] = _merge_makeflags(env.get("MAKEFLAGS", ""), jobs)
    env["VERILATOR_JOBS"] = str(jobs)
    return apply_verilator_env(env)


def run(label: str, command: list[str], sample_seconds: float = 5.0,
        cap_seconds: float = DEFAULT_CAP_MINUTES * 60, deadline_epoch: float | None = None,
        stay: bool = False, yield_after_seconds: float | None = None,
        allow_yield: bool = False, jobs: int | None = None) -> int:
    peak = vt.peak_rss_gib()
    base = {"host": local_host(), "label": label, "command": command,
            "reserved_peak_gib": peak, "finished_utc": None}
    run_dir = os.environ.get("FES_VERILATOR_RUN_DIR")
    if run_dir:
        _best_effort_write(Path(run_dir, "run.pid"), f"{os.getpid()} {_start_time(os.getpid())}\n")
    if deadline_epoch is not None:
        cap_seconds = min(cap_seconds, deadline_epoch - time.time())
        if cap_seconds <= 0:
            clear_own_dispatch_claim()
            notify(dict(base, finished_utc=datetime.now(timezone.utc).isoformat(), status="capped", exit=124))
            return 124
    try:
        outcome: dict = {}
        code = _run(label, command, sample_seconds, cap_seconds, outcome,
                    stay=stay, yield_after_seconds=yield_after_seconds,
                    deadline_epoch=deadline_epoch, allow_yield=allow_yield, jobs=jobs)
    except BaseException as error:
        clear_own_dispatch_claim()
        notify(dict(base, finished_utc=datetime.now(timezone.utc).isoformat(), status="wrapper-error",
                    error=f"{type(error).__name__}: {error}"))
        raise
    else:
        clear_own_dispatch_claim()
    status_name = "cancelled" if outcome.get("cancelled") else \
        {0: "finished", 75: "refused", 124: "capped", OTHER_HOST_EXIT: "other-host-ready"}.get(code, "failed")
    if outcome.get("other_host"):
        base["other_host"] = outcome["other_host"]
    notify(dict(base, finished_utc=datetime.now(timezone.utc).isoformat(), status=status_name, exit=code))
    auto_prune_best_effort()
    return code


def _run(label: str, command: list[str], sample_seconds: float,
         cap_seconds: float, outcome: dict | None = None, *,
         stay: bool = False, yield_after_seconds: float | None = None,
         deadline_epoch: float | None = None, allow_yield: bool = False,
         jobs: int | None = None) -> int:
    if not command:
        raise SystemExit("run needs a command after --")
    if not math.isfinite(cap_seconds) or cap_seconds <= 0:
        raise SystemExit(f"the time cap must be finite and positive, not {cap_seconds}")
    run_dir = os.environ.get("FES_VERILATOR_RUN_DIR")
    for place in {Path.cwd(), *([Path(run_dir)] if run_dir else [])}:
        try:
            free = shutil.disk_usage(place).free / 1024 ** 3
        except OSError:
            continue
        if free < MIN_FREE_GIB:
            print(f"verilator_jobs: refusing: {place} has {free:.1f} GiB free, under {MIN_FREE_GIB} GiB",
                  file=sys.stderr, flush=True)
            clear_own_dispatch_claim()
            return 75
    token = f"{os.getpid()}-{time.monotonic_ns()}"
    started = time.monotonic()
    deadline = started + cap_seconds
    yield_after = None if stay or (deadline_epoch is not None and not allow_yield) else \
        resolved_yield_after_seconds(yield_after_seconds)
    next_slot_yield = None if yield_after is None else time.monotonic() + yield_after
    parallelism = vt.job_parallelism(requested=jobs)

    def cancel(number, _frame):
        raise Cancelled(number)

    def on_slot_wait():
        nonlocal next_slot_yield
        if next_slot_yield is None or time.monotonic() < next_slot_yield:
            return None
        other = other_ready_local_host(timeout=YIELD_PROBE_SECONDS)
        next_slot_yield = time.monotonic() + REPROBE_SECONDS
        return other

    with contextlib.ExitStack() as stack:
        waiting = {sig: signal.signal(sig, cancel) for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP)}
        try:
            slot = None
            if not vt.lease_required():
                slot = "unleased"
            while slot is None:
                slice_deadline = deadline if yield_after is None else min(deadline, time.monotonic() + 2.0)
                try:
                    slot = stack.enter_context(vt.verilator_lease(
                        label=label or Path(command[0]).name, deadline=slice_deadline))
                except vt.VerilatorLeaseTimeout:
                    if time.monotonic() >= deadline:
                        raise
                    other = on_slot_wait()
                    if other:
                        clear_own_dispatch_claim()
                        print(f"verilator_jobs: waited for a slot on {local_host()}; {other} is ready. "
                              "Nothing was started. Resubmit with "
                              f"python3 scripts/verilator_jobs.py remote --host {other} -- ... "
                              "(or remote --host auto). If this job must stay here, rerun with --stay.",
                              file=sys.stderr, flush=True)
                        if outcome is not None:
                            outcome["other_host"] = other
                        return OTHER_HOST_EXIT
            clear_own_dispatch_claim()
            admitted = True if slot == "unleased" else admit(slot, deadline, yield_after=yield_after)
        except vt.VerilatorLeaseTimeout:
            clear_own_dispatch_claim()
            print(f"verilator_jobs: time cap of {cap_seconds / 60:g} min reached waiting for a slot; "
                  "nothing was started", file=sys.stderr, flush=True)
            return 124
        except Cancelled as cancelled:
            clear_own_dispatch_claim()
            print(f"verilator_jobs: cancelled by {cancelled} before the job started; nothing was started",
                  file=sys.stderr, flush=True)
            if outcome is not None:
                outcome["cancelled"] = True
            return 128 + cancelled.number
        finally:
            for sig, handler in waiting.items():
                signal.signal(sig, handler)
        if isinstance(admitted, str):
            print(f"verilator_jobs: waited for memory on {local_host()}; {admitted} is ready. "
                  "Nothing was started and the slot is released. Resubmit with "
                  f"python3 scripts/verilator_jobs.py remote --host {admitted} -- ... "
                  "(or remote --host auto). If this job must stay here, rerun with --stay.",
                  file=sys.stderr, flush=True)
            if outcome is not None:
                outcome["other_host"] = admitted
            return OTHER_HOST_EXIT
        if not admitted:
            print(f"verilator_jobs: time cap of {cap_seconds / 60:g} min reached waiting for memory; "
                  "nothing was started", file=sys.stderr, flush=True)
            clear_own_dispatch_claim()
            return 124
        holder_start = _start_time(os.getpid())
        if slot != "unleased":
            _write_holder_metadata(slot, label, parallelism)
            stack.callback(_remove_holder_metadata, slot, os.getpid(), holder_start)
        was_subreaper = _set_subreaper(True)
        before = _children_of_self()
        pending_signal: list[int] = []
        cancelled_at: list[float] = []
        process = None

        def scan():
            if process is None:
                return {}
            return job_processes(token, process.pid if process.returncode is None else None, before)

        def relay(number, _frame):
            pending_signal.append(number)
            cancelled_at.append(time.monotonic())
            if process is not None:
                _signal_all([*_launcher(process), *scan()], number)

        previous = {sig: signal.signal(sig, relay) for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP)}
        peak, code, capped, killed_at = 0, None, False, None
        beat = time.monotonic()
        try:
            pass_fds = ()
            if slot != "unleased":
                try:
                    pass_fds = (vt.verilator_lease_fd(),)
                except vt.VerilatorLeaseError:
                    pass_fds = ()
            process = subprocess.Popen(command, start_new_session=True, pass_fds=pass_fds,
                                       env=dict(job_environment(parallelism), **{JOB_TOKEN: token}))
            if pending_signal:
                _signal_all([process.pid], pending_signal[0])
            while True:
                live = scan()
                peak = max(peak, sum(live.values()))
                if code is None:
                    try:
                        code = process.wait(timeout=sample_seconds)
                    except subprocess.TimeoutExpired:
                        pass
                    live = scan()
                    peak = max(peak, sum(live.values()))
                if code is not None and not live:
                    break
                if code is not None and live and not capped:
                    print(f"verilator_jobs: the command exited; holding the slot for {len(live)} "
                          "process(es) it left running", file=sys.stderr, flush=True)
                now = time.monotonic()
                if now - beat >= HEARTBEAT_SECONDS:
                    beat = now
                    line = (f"verilator_jobs heartbeat: {(now - started) / 60:.1f} min, {len(live)} process(es), "
                            f"{sum(live.values()) / 1024 ** 2:.2f} GiB resident, slot {slot}")
                    print(line, file=sys.stderr, flush=True)
                    if run_dir:
                        _best_effort_write(Path(run_dir, "heartbeat"),
                                           datetime.now(timezone.utc).isoformat() + " " + line + "\n")
                if now >= deadline and not capped:
                    capped, killed_at = True, now
                    print(f"verilator_jobs: time cap of {cap_seconds / 60:g} min reached; stopping the job",
                          file=sys.stderr, flush=True)
                    _signal_all([*_launcher(process), *live], signal.SIGTERM)
                elif cancelled_at and now - cancelled_at[0] >= KILL_GRACE_SECONDS:
                    _signal_all([*_launcher(process), *live], signal.SIGKILL)
                elif capped and now - killed_at >= KILL_GRACE_SECONDS:
                    _signal_all([*_launcher(process), *live], signal.SIGKILL)
                if code is not None:
                    time.sleep(sample_seconds)
                    _reap_adopted(before | {process.pid})
        except BaseException:
            _stop_job(process, scan)
            raise
        finally:
            for sig, handler in previous.items():
                signal.signal(sig, handler)
            _reap_adopted(before | ({process.pid} if process is not None else set()))
            _set_subreaper(was_subreaper)
        if code is not None and code < 0:
            code = 128 - code
        if capped:
            code = 124
        elif pending_signal and code == 0:
            code = 128 + pending_signal[0]
        if pending_signal and outcome is not None:
            outcome["cancelled"] = True
        record = {"host": local_host(), "slot": slot, "command": command, "jobs": parallelism,
                  "exit": code, "capped": capped, "cap_seconds": cap_seconds,
                  "peak_rss_kib": peak, "sample_seconds": sample_seconds}
        print(f"verilator_jobs: peak RSS {peak / 1024 ** 2:.2f} GiB, exit {code}",
              file=sys.stderr, flush=True)
        if run_dir:
            _best_effort_write(Path(run_dir, "peak-rss.json"), json.dumps(record, indent=2) + "\n")
        return code


def resolve_pushed(revision: str) -> str:
    commit = subprocess.check_output(["git", "-C", str(REPO), "rev-parse", "--verify", revision + "^{commit}"],
                                     text=True).strip()
    remote = subprocess.run(["git", "-C", str(REPO), "branch", "-r", "--contains", commit, "--list", "origin/*"],
                            capture_output=True, text=True)
    if remote.returncode or not remote.stdout.strip():
        raise SystemExit(f"{commit} is on no origin branch; push it to origin first "
                         "(remote runs build pushed commits only)")
    return commit


def url_has_credentials(url: str) -> bool:
    return re.match(r"https?://([^/]*)@", url) is not None


def remote_script(*, commit: str, host: str, home: str, label: str,
                  command: list[str], stamp: str, origin: str,
                  cap_minutes: float = DEFAULT_CAP_MINUTES, deadline_epoch: float | None = None,
                  allow_yield: bool = False, claim_id: str | None = None,
                  jobs: int | None = None) -> tuple[str, str]:
    del home
    tag = re.sub(r"[^A-Za-z0-9_.-]", "-", label or "job")[:40]
    run_dir = f"{PROJECTS}/runs/{commit[:12]}-{stamp}-{tag}-{os.urandom(3).hex()}"
    tree = f"{run_dir}/src"
    mirror = f"{PROJECTS}/mirror-{__import__('hashlib').sha256(origin.encode()).hexdigest()[:16]}.git"
    inner = [part.replace("{run}", run_dir) for part in command]
    q = shlex.quote
    job = {"commit": commit, "host": host, "command": inner, "jobs": jobs}
    created = datetime.now(timezone.utc).date()
    owner = owner_record(host=host, commit=commit, label=tag,
                         created=created.isoformat(),
                         expires=(created + timedelta(days=RUN_OWNER_KEEP_DAYS)).isoformat())
    script = "\n".join([
        "set -euo pipefail",
        f"mkdir -p {q(PROJECTS)}/runs",
        f"free=$(df --output=avail -BG {q(PROJECTS)} | tail -1 | tr -dc 0-9)",
        f'[ "$free" -ge {MIN_FREE_GIB} ] || {{ echo "verilator_jobs: refusing: {PROJECTS} has ${{free}}G free, '
        f'under {MIN_FREE_GIB}G" >&2; exit 75; }}',
        f"mkdir {q(run_dir)}",
        f"cat > {q(run_dir)}/OWNER <<'OWNER_EOF'\n{owner}OWNER_EOF",
        f"echo \"$$ $(cut -d' ' -f22 /proc/$$/stat)\" > {q(run_dir)}/run.pid",
        f"trap 'rc=$?; [ -e {q(run_dir)}/result.json ] || printf '\\''{{\"status\": \"setup-failed\", "
        f"\"exit\": %d}}\\n'\\'' $rc > {q(run_dir)}/result.json' EXIT",
        f"exec 9>>{q(PROJECTS)}/.mirror.lock",
        f"left() {{ echo $(( {int(deadline_epoch) if deadline_epoch else 2 ** 40} - $(date +%s) )); }}",
        'bounded() { s=$(left); [ "$s" -gt 0 ] || { echo "verilator_jobs: time cap reached during setup" >&2; '
        'exit 124; }; timeout "$s" "$@"; }',
        'bounded flock 9',
        f"[ -d {q(mirror)} ] || bounded git clone -q --bare --filter=blob:none {q(origin)} {q(mirror)}",
        f"bounded git -C {q(mirror)} fetch -q origin {q(commit)}",
        f"bounded git -C {q(mirror)} worktree add -q --detach {q(tree)} {q(commit)}",
        "flock -u 9",
        f"cd {q(tree)}/sources/misteross",
        f'test "$(git rev-parse HEAD)" = {q(commit)} && test -z "$(git status --porcelain)"',
        f"export FES_VERILATOR_RUN_DIR={q(run_dir)}",
        *verilator_env_setup(),
        f"printf '%s\\n' {q(json.dumps(job))} > {q(run_dir)}/job.json",
        *(
            [
                "run_help=$(python3 scripts/verilator_jobs.py run --help 2>&1 || true)",
                "allow_yield_flag=",
                *(
                    ['case "$run_help" in *--allow-yield*) allow_yield_flag=--allow-yield ;; esac']
                    if allow_yield else []
                ),
                *(
                    [
                        'case "$run_help" in *--allow-yield*) '
                        f"export {DISPATCH_CLAIM_ENV}={q(claim_id)} ;; "
                        f"*) rm -f {q(_claim_path(claim_id))} ;; esac",
                    ]
                    if claim_id and DISPATCH_CLAIM_ID.fullmatch(claim_id) else []
                ),
            ]
            if allow_yield or (claim_id and DISPATCH_CLAIM_ID.fullmatch(claim_id)) else []
        ),
        f"exec python3 scripts/verilator_jobs.py run --label {q(tag)} "
        f"--cap-minutes {cap_minutes:g} "
        + (f"--jobs {int(jobs)} " if jobs else "")
        + (f"--deadline-epoch {deadline_epoch:.0f} " if deadline_epoch else "")
        + ("${allow_yield_flag:+ $allow_yield_flag} " if allow_yield else "")
        + "-- "
        f"{shlex.join(inner)} > >(tee {q(run_dir)}/job.log) 2>&1",
    ])
    return script, run_dir


def _dispatch(target: list[str], script: str = "") -> subprocess.Popen:
    process = subprocess.Popen(target, stdin=subprocess.PIPE, start_new_session=True, text=True)
    try:
        process.stdin.write(script + "\n")
        process.stdin.close()
    except BrokenPipeError:
        pass
    return process


def _select_host(asked: str, deadline: float, *, allow_burst: bool = False,
                 exclude: frozenset[str] = frozenset(),
                 wait_if_not_ready: bool = True):
    while True:
        left = max(deadline - time.monotonic(), 1.0)
        if asked == "auto":
            host, probes, ready = pick(timeout=min(30.0, left), allow_burst=allow_burst, exclude=exclude)
            if ready and host is not None:
                return host, probes
        else:
            probes = [probe(asked, timeout=min(30.0, left))]
            if "error" not in probes[0] and is_ready(probes[0]):
                return asked, probes
            if "error" not in probes[0] and not probes[0].get("verilator"):
                print(f"verilator_jobs: {asked} has no verilator installed", file=sys.stderr, flush=True)
        if not wait_if_not_ready:
            return 75
        if probes and all("error" in p for p in probes):
            err = "; ".join(p["error"] for p in probes)
            print("verilator_jobs: no build host answered: " + err, file=sys.stderr, flush=True)
            return 255
        if time.monotonic() >= deadline:
            print("verilator_jobs: time cap reached waiting for a simulation host; nothing was started",
                  file=sys.stderr, flush=True)
            return 124
        print("verilator_jobs: no simulation host is ready; probing again in "
              f"{REPROBE_SECONDS} s", file=sys.stderr, flush=True)
        time.sleep(max(0.0, min(REPROBE_SECONDS, deadline - time.monotonic())))


def remote(host: str, revision: str, label: str, command: list[str],
           cap_minutes: float = DEFAULT_CAP_MINUTES, *, allow_burst: bool = False,
           jobs: int | None = None, _excluded: frozenset[str] = frozenset(),
           _yield_excluded: frozenset[str] = frozenset(),
           _allow_yield: bool = True) -> int:
    if not command:
        raise SystemExit("remote needs a command after --")
    if host != "auto" and host not in HOSTS:
        raise SystemExit(f"unknown simulation host {host!r}; one of {', '.join(HOSTS)}")
    if host in BURST_HOSTS and not allow_burst and host != "auto":
        # Naming the burst host is an explicit request.
        allow_burst = True
    commit = resolve_pushed(revision)
    origin = subprocess.check_output(["git", "-C", str(REPO), "remote", "get-url", "origin"], text=True).strip()
    if url_has_credentials(origin):
        raise SystemExit("origin's URL carries credentials; give remote hosts a plain URL")
    asked = host
    started = time.monotonic()
    deadline = started + cap_minutes * 60

    def interrupt(number, _frame):
        raise Cancelled(number)

    choosing = {sig: signal.signal(sig, interrupt) for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP)}
    try:
        selected = _select_host(asked, deadline, allow_burst=False if _yield_excluded else allow_burst,
                                exclude=_excluded, wait_if_not_ready=not _yield_excluded)
    except Cancelled as cancelled:
        notify({"host": None, "label": label, "command": command, "commit": commit,
                "finished_utc": datetime.now(timezone.utc).isoformat(), "status": "cancelled",
                "exit": 128 + cancelled.number})
        return 128 + cancelled.number
    finally:
        for sig, handler in choosing.items():
            signal.signal(sig, handler)
    if isinstance(selected, int):
        if _yield_excluded and selected in (255, 75, 2, OTHER_HOST_EXIT):
            remaining_minutes = (deadline - time.monotonic()) / 60
            if remaining_minutes > 0:
                refused = _excluded - _yield_excluded
                return remote("auto", revision, label, command, remaining_minutes,
                              allow_burst=allow_burst, jobs=jobs,
                              _excluded=frozenset(refused), _allow_yield=False)
            return 124
        notify({"host": None, "label": label, "command": command, "commit": commit,
                "finished_utc": datetime.now(timezone.utc).isoformat(),
                "status": {75: "refused", 124: "capped"}.get(selected, "remote-failed"),
                "exit": selected})
        return selected
    host, probes = selected
    chosen = next(p for p in probes if p["host"] == host)
    print(f"verilator_jobs: running on {host}", file=sys.stderr, flush=True)
    stamp = datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%SZ")
    remaining = max(cap_minutes - (time.monotonic() - started) / 60, 1 / 60)
    deadline_epoch = time.time() + remaining * 60
    peak_gib = vt.peak_rss_gib(host)
    claim_id = place_dispatch_claim(host, peak_gib)
    if claim_id:
        refreshed = probe(host, timeout=30)
        if not dispatch_claim_still_fits(refreshed):
            release_dispatch_claim(host, claim_id)
            remaining_minutes = (deadline - time.monotonic()) / 60
            print(f"verilator_jobs: {host} filled after the dispatch claim; picking again",
                  file=sys.stderr, flush=True)
            if remaining_minutes <= 0:
                return 124
            retry_host = "auto" if asked == "auto" else asked
            return remote(retry_host, revision, label, command, remaining_minutes,
                          allow_burst=allow_burst, jobs=jobs, _excluded=_excluded,
                          _yield_excluded=_yield_excluded, _allow_yield=_allow_yield)
    want_yield = bool(_allow_yield and asked == "auto")
    script, run_dir = remote_script(commit=commit, host=host, home=chosen.get("home", ""),
                                    label=label, command=command, stamp=stamp, origin=origin,
                                    cap_minutes=remaining, deadline_epoch=deadline_epoch,
                                    allow_yield=want_yield, claim_id=claim_id, jobs=jobs)
    target = ["bash", "-s"] if host == local_host() or vt.canonical_host(host) == vt.canonical_host() \
        else [*SSH, host, "bash -s"]
    cancelled: list[int] = []

    def cancel(number, _frame):
        cancelled.append(number)

    previous = {sig: signal.signal(sig, cancel) for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP)}
    try:
        dispatched = _dispatch(target, script)
        capped = False
        while dispatched.poll() is None and not cancelled:
            if time.time() >= deadline_epoch + KILL_GRACE_SECONDS + 30:
                capped = True
                break
            time.sleep(0.5)
        if cancelled or capped:
            stop = (f"for i in $(seq 60); do [ -e {shlex.quote(run_dir)}/run.pid ] && break; sleep 0.5; done; "
                    f"read pid start < {shlex.quote(run_dir)}/run.pid 2>/dev/null && "
                    f"[ \"$(cut -d' ' -f22 /proc/$pid/stat 2>/dev/null)\" = \"$start\" ] && "
                    "{ kill -TERM $(ps -o pid= --ppid $pid) 2>/dev/null; kill -TERM $pid; }")
            stopper = ["bash", "-s"] if host == local_host() or vt.canonical_host(host) == vt.canonical_host() \
                else [*SSH, host, "bash -s"]
            try:
                subprocess.run(stopper, input=stop + "\n", text=True, timeout=60, check=False)
            except subprocess.TimeoutExpired:
                pass
            try:
                dispatched.wait(timeout=KILL_GRACE_SECONDS + 30)
            except subprocess.TimeoutExpired:
                os.killpg(dispatched.pid, signal.SIGTERM)
                dispatched.wait()
        code = 124 if capped else 128 + cancelled[0] if cancelled else dispatched.returncode
    finally:
        for sig, handler in previous.items():
            signal.signal(sig, handler)
        release_dispatch_claim(host, claim_id)
    print(f"verilator_jobs: {host}:{run_dir} (exit {code})", file=sys.stderr)
    status_name = "cancelled" if cancelled else \
        {0: "finished", 75: "refused", 124: "capped", OTHER_HOST_EXIT: "other-host-ready"}.get(code, "remote-failed")
    notify({"host": host, "label": label, "command": command, "commit": commit,
            "run_dir": run_dir, "finished_utc": datetime.now(timezone.utc).isoformat(),
            "status": status_name, "exit": code})
    remaining_minutes = (deadline - time.monotonic()) / 60
    if code == OTHER_HOST_EXIT and asked == "auto" and not cancelled and _allow_yield:
        excluded = _excluded | {host}
        yield_excluded = _yield_excluded | {host}
        local_left = set(LOCAL_HOSTS) - excluded
        print(f"verilator_jobs: {host} yielded; another local host is ready. Re-picking.",
              file=sys.stderr, flush=True)
        if remaining_minutes > 0 and local_left:
            return remote("auto", revision, label, command, remaining_minutes,
                          allow_burst=allow_burst, jobs=jobs, _excluded=frozenset(excluded),
                          _yield_excluded=frozenset(yield_excluded), _allow_yield=_allow_yield)
        if remaining_minutes > 0:
            refused = excluded - yield_excluded
            return remote("auto", revision, label, command, remaining_minutes,
                          allow_burst=allow_burst, jobs=jobs, _excluded=frozenset(refused),
                          _allow_yield=False)
    return code


def cap_minutes(text: str) -> float:
    value = float(text)
    if not math.isfinite(value) or value <= 0:
        raise argparse.ArgumentTypeError(f"the time cap must be a finite, positive number of minutes, not {text}")
    return value


def yield_after_minutes(text: str) -> float:
    value = float(text)
    if not math.isfinite(value) or value < 0:
        raise argparse.ArgumentTypeError(
            f"the yield wait must be a finite number of minutes >= 0, not {text}")
    return value


def parse_age(value: str) -> float | None:
    text = value.strip().lower()
    if text in {"none", "off", "disabled"}:
        return None
    match = re.fullmatch(r"(\d+(?:\.\d+)?)([smhd]?)", text)
    if not match:
        raise ValueError(f"invalid max age {value!r}; use a number with s, m, h, or d")
    amount = float(match.group(1))
    return amount * {"": 3600, "s": 1, "m": 60, "h": 3600, "d": 86400}[match.group(2)]


def _pid_is_live(pid: int, start: str) -> bool | None:
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    except PermissionError:
        return None
    current = _start_time(pid)
    if not current:
        return None
    return current == start


def _run_pid_state(run_dir: Path, pid_check=_pid_is_live) -> str:
    try:
        record = (run_dir / "run.pid").read_text(encoding="ascii").strip()
    except OSError:
        return "unknown"
    if record == "finished":
        return "idle"
    parts = record.split()
    if len(parts) != 2 or not parts[0].isdigit() or not parts[1].isdigit():
        return "unknown"
    live = pid_check(int(parts[0]), parts[1])
    return "unknown" if live is None else "live" if live else "idle"


def _run_holds_lease(run_dir: Path) -> bool | None:
    try:
        slots = vt.lease_pool()
    except Exception:
        return None
    if not slots:
        return False
    try:
        run_resolved = run_dir.resolve()
    except OSError:
        return None
    recorded = None
    try:
        parts = (run_dir / "run.pid").read_text(encoding="ascii").split()
        if len(parts) == 2 and parts[0].isdigit():
            recorded = int(parts[0])
    except OSError:
        recorded = None
    for slot in slots:
        try:
            holders = vt.flock_holders(slot)
        except Exception:
            return None
        for pid in holders:
            if recorded is not None and pid == recorded:
                return True
            try:
                cwd = Path(os.readlink(f"/proc/{pid}/cwd"))
            except OSError:
                cwd = None
            if cwd is not None and (cwd == run_resolved or run_resolved in cwd.parents):
                return True
    return False


def _safe_run_dirs(runs_root: Path) -> tuple[Path, list[Path]]:
    root = runs_root.expanduser().resolve(strict=True)
    if not root.is_dir():
        raise ValueError(f"runs root is not a directory: {root}")
    dirs: list[Path] = []
    for candidate in root.iterdir():
        try:
            candidate.lstat()
        except OSError:
            continue
        if candidate.is_symlink() or not candidate.is_dir():
            continue
        resolved = candidate.resolve(strict=True)
        if resolved.parent != root:
            raise ValueError(f"refusing run path outside runs root: {candidate}")
        dirs.append(candidate)
    return root, dirs


def _remove_run(run_dir: Path, runs_root: Path) -> None:
    resolved = run_dir.resolve(strict=True)
    if resolved.parent != runs_root or run_dir.is_symlink():
        raise ValueError(f"refusing path outside runs root: {run_dir}")
    pending = [resolved]
    while pending:
        current = pending.pop()
        try:
            info = current.lstat()
        except FileNotFoundError:
            continue
        if stat.S_ISLNK(info.st_mode):
            continue
        if not info.st_mode & 0o200:
            current.chmod(info.st_mode | 0o200)
        if stat.S_ISDIR(info.st_mode):
            try:
                pending.extend(current.iterdir())
            except OSError:
                pass
    shutil.rmtree(resolved)


def prune_runs(runs_root: Path = RUNS_ROOT, *, keep_last: int = PRUNE_KEEP_LAST,
               max_age: float | None = PRUNE_MAX_AGE_SECONDS, dry_run: bool = False,
               now: float | None = None, lease_check=_run_holds_lease,
               pid_check=_pid_is_live, handover_age: float = PRUNE_HANDOVER_SECONDS,
               owner_max_age: float | None = PRUNE_OWNER_MAX_AGE_SECONDS,
               protect_roots: tuple[Path, ...] | None = None,
               live_paths: set[Path] | None = None) -> dict:
    """Prune completed Verilator run directories with the same OWNER rules as Quartus."""
    if keep_last < 0 or (max_age is not None and max_age < 0) or (
            owner_max_age is not None and owner_max_age < 0):
        raise ValueError("retention thresholds must be non-negative")
    completed: list[tuple[Path, float]] = []
    skipped: list[dict] = []
    owner_without_expiry: list[dict] = []
    try:
        root, dirs = _safe_run_dirs(Path(runs_root))
    except OSError as error:
        root, dirs = Path(runs_root), []
        skipped.append({"path": str(runs_root), "action": "skip", "reason": str(error)})
    for run_dir in dirs:
        result = run_dir / "result.json"
        try:
            result_mode = result.lstat().st_mode
        except OSError:
            result_mode = 0
        if not stat.S_ISREG(result_mode):
            skipped.append({"path": str(run_dir), "action": "skip", "reason": "missing result.json"})
            continue
        try:
            stamp = result.stat().st_mtime
        except OSError as error:
            skipped.append({"path": str(run_dir), "action": "skip",
                            "reason": f"result stat failed: {error}"})
            continue
        completed.append((run_dir, stamp))
    completed.sort(key=lambda item: (item[1], item[0].name), reverse=True)
    now = time.time() if now is None else now
    newest = {path for path, _ in completed[:keep_last]} if keep_last else set()
    if live_paths is None:
        live_paths = set()
        try:
            for entry in os.listdir("/proc"):
                if not entry.isdigit():
                    continue
                pid = int(entry)
                try:
                    live_paths.add(Path(os.readlink(f"/proc/{pid}/cwd")))
                except OSError:
                    pass
                live_paths.update(run_owner.process_open_paths(pid))
                try:
                    raw = Path(f"/proc/{pid}/environ").read_bytes()
                except OSError:
                    continue
                prefix = b"FES_VERILATOR_RUN_DIR="
                for item in raw.split(b"\0"):
                    if item.startswith(prefix):
                        live_paths.add(Path(item[len(prefix):].decode(errors="surrogateescape")))
        except OSError:
            return {"runs_root": str(root), "keep_last": keep_last, "max_age_seconds": max_age,
                    "owner_max_age_seconds": owner_max_age, "dry_run": dry_run, "kept": [],
                    "deleted": [], "skipped": skipped + [{
                        "path": str(root), "action": "skip",
                        "reason": "could not list live processes"}],
                    "owner_without_expiry": [], "deleted_bytes": 0}
    protect = ((root.parent / "retained"), (root.parent / "baseline")) if protect_roots is None \
        else tuple(protect_roots)
    referenced, protect_error = run_owner.referenced_runs(
        root, [path for path, _ in completed], protect)
    kept, deleted = [], []
    deleted_bytes = 0
    for run_dir, stamp in completed:
        if now - stamp < handover_age:
            kept.append(str(run_dir))
            skipped.append({"path": str(run_dir), "action": "skip",
                            "reason": "finished recently; results may not be copied yet"})
            continue
        pid_state = _run_pid_state(run_dir, pid_check)
        if pid_state != "idle":
            skipped.append({"path": str(run_dir), "action": "skip", "reason": f"run pid {pid_state}"})
            continue
        try:
            held = lease_check(run_dir)
        except Exception as error:
            skipped.append({"path": str(run_dir), "action": "skip",
                            "reason": f"lease state unknown: {error}"})
            continue
        if held is None:
            skipped.append({"path": str(run_dir), "action": "skip", "reason": "lease state unknown"})
            continue
        if held:
            skipped.append({"path": str(run_dir), "action": "skip",
                            "reason": "run holds Verilator lease"})
            continue
        busy = None
        try:
            resolved = run_dir.resolve()
        except OSError:
            skipped.append({"path": str(run_dir), "action": "skip", "reason": "run path unreadable"})
            continue
        for live in live_paths:
            try:
                child = live.resolve()
            except OSError:
                busy = f"live path {live}"
                break
            if child == resolved or resolved in child.parents:
                busy = f"live path {live}"
                break
        if busy is not None:
            skipped.append({"path": str(run_dir), "action": "skip", "reason": busy})
            continue
        if protect_error is not None:
            skipped.append({"path": str(run_dir), "action": "skip", "reason": protect_error})
            continue
        if run_dir in referenced:
            skipped.append({"path": str(run_dir), "action": "skip",
                            "reason": "referenced by a retained or baseline path"})
            kept.append(str(run_dir))
            continue
        owner = run_owner.read_owner(run_dir)
        if isinstance(owner, str):
            skipped.append({"path": str(run_dir), "action": "skip", "reason": owner})
            continue
        if owner is not None:
            decision = run_owner.owner_decision(
                owner, finished_at=stamp, now=now, owner_max_age=owner_max_age)
            if decision.missing_expiry:
                owner_without_expiry.append({
                    "path": str(run_dir), "reason": decision.reason,
                    "bytes": run_owner.tree_bytes(run_dir), "expires": owner.expires_raw,
                })
            should_keep = decision.keep
        else:
            recent = max_age is not None and now - stamp <= max_age
            should_keep = run_dir in newest or recent
        try:
            if should_keep:
                kept.append(str(run_dir))
            else:
                size = run_owner.tree_bytes(run_dir)
                deleted_bytes += size
                if dry_run:
                    deleted.append({"path": str(run_dir), "action": "would-delete", "bytes": size})
                else:
                    _remove_run(run_dir, root)
                    deleted.append({"path": str(run_dir), "action": "delete", "bytes": size})
        except Exception as error:
            skipped.append({"path": str(run_dir), "action": "skip",
                            "reason": f"{type(error).__name__}: {error}"})
    return {"runs_root": str(root), "keep_last": keep_last, "max_age_seconds": max_age,
            "owner_max_age_seconds": owner_max_age, "dry_run": dry_run, "kept": kept,
            "deleted": deleted, "skipped": skipped,
            "owner_without_expiry": owner_without_expiry, "deleted_bytes": deleted_bytes}


def _prune_settings() -> tuple[bool, int, float | None, float | None]:
    enabled = os.environ.get(PRUNE_ENV, "").strip().lower() not in {"0", "false", "no", "off"}
    keep_last, max_age = PRUNE_KEEP_LAST, PRUNE_MAX_AGE_SECONDS
    owner_max_age = PRUNE_OWNER_MAX_AGE_SECONDS
    if PRUNE_KEEP_LAST_ENV in os.environ:
        keep_last = int(os.environ[PRUNE_KEEP_LAST_ENV])
    if PRUNE_MAX_AGE_ENV in os.environ:
        max_age = parse_age(os.environ[PRUNE_MAX_AGE_ENV])
    if PRUNE_OWNER_MAX_AGE_ENV in os.environ:
        owner_max_age = parse_age(os.environ[PRUNE_OWNER_MAX_AGE_ENV])
    if PRUNE_ENV in os.environ:
        enabled = os.environ[PRUNE_ENV].strip().lower() in {"1", "true", "yes", "on"}
    return bool(enabled), keep_last, max_age, owner_max_age


def auto_prune_best_effort() -> None:
    try:
        enabled, keep_last, max_age, owner_max_age = _prune_settings()
        if not enabled:
            return
        run_dir = os.environ.get("FES_VERILATOR_RUN_DIR")
        if run_dir:
            _best_effort_write(Path(run_dir, "run.pid"), "finished\n")
        runs_root = Path(os.environ.get("FES_VERILATOR_RUNS_ROOT", RUNS_ROOT))
        if not runs_root.is_dir():
            return
        result = prune_runs(runs_root, keep_last=keep_last, max_age=max_age,
                            owner_max_age=owner_max_age)
        print(f"verilator_jobs: automatic prune: {len(result['deleted'])} removed, "
              f"{run_owner.format_bytes(result['deleted_bytes'])}",
              file=sys.stderr, flush=True)
    except Exception as error:
        print(f"verilator_jobs: automatic prune failed (job result unchanged): {error}",
              file=sys.stderr, flush=True)


def positive_int(text: str) -> int:
    value = int(text)
    if value <= 0:
        raise argparse.ArgumentTypeError(f"must be positive, not {text}")
    return value


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    commands = parser.add_subparsers(dest="action", required=True)
    commands.add_parser("status")
    sub = commands.add_parser("pick")
    sub.add_argument("--json", action="store_true")
    sub.add_argument("--burst", action=argparse.BooleanOptionalAction, default=False,
                     help="also consider the paid cloud burst host when no local host is ready")
    sub = commands.add_parser("prune", help="prune completed Verilator run directories")
    sub.add_argument("--runs-root", type=Path,
                     default=Path(os.environ.get("FES_VERILATOR_RUNS_ROOT", RUNS_ROOT)))
    sub.add_argument("--keep-last", type=int, default=argparse.SUPPRESS)
    sub.add_argument("--max-age", type=parse_age, default=argparse.SUPPRESS)
    sub.add_argument("--owner-max-age", type=parse_age, default=argparse.SUPPRESS)
    sub.add_argument("--dry-run", action="store_true", help="report actions without changing files")
    sub.add_argument("--json", action="store_true", help="print a JSON action report")
    for name in ("run", "remote"):
        sub = commands.add_parser(name)
        sub.add_argument("--label", default="")
        sub.add_argument("--jobs", type=positive_int, default=None,
                         help="cap per-job parallelism (also FES_VERILATOR_JOBS)")
        sub.add_argument("--cap-minutes", type=cap_minutes, default=DEFAULT_CAP_MINUTES,
                         help="stop the job after this long (default %(default)s); exit 124")
        if name == "run":
            sub.add_argument("--deadline-epoch", type=float, default=None,
                             help="an absolute end (Unix time) the cap may not pass; set by remote")
            sub.add_argument("--allow-yield", action="store_true",
                             help="allow exit 76 even when --deadline-epoch is set")
            sub.add_argument("--stay", action="store_true",
                             help="keep waiting for a slot or memory on this host")
            sub.add_argument("--yield-after-minutes", type=yield_after_minutes, default=None,
                             help="after waiting this long, exit 76 if another local host is ready")
        if name == "remote":
            sub.add_argument("--host", default="auto")
            sub.add_argument("--commit", default="HEAD")
            sub.add_argument("--burst", action=argparse.BooleanOptionalAction, default=False,
                             help="spill to the paid cloud burst host when no local host is ready")
        sub.add_argument("command", nargs=argparse.REMAINDER)
    args = parser.parse_args(argv)
    command = getattr(args, "command", [])
    if command[:1] == ["--"]:
        command = command[1:]
    if args.action == "status":
        return status()
    if args.action == "pick":
        host, probes, ready = pick(allow_burst=args.burst)
        if host is None and not args.json:
            errors = "; ".join(p.get("error") or not_ready_reason(p) or p["host"] for p in probes)
            raise SystemExit("no eligible simulation host" + (f": {errors}" if errors else ""))
        print(json.dumps({"host": host, "ready": ready, "probes": probes}, indent=2) if args.json
              else (host or "") + ("" if ready else " (no host ready: a remote job would wait)"))
        return 0 if host else 1
    if args.action == "run":
        yield_after_seconds = None if args.yield_after_minutes is None else args.yield_after_minutes * 60
        return run(args.label, command, cap_seconds=args.cap_minutes * 60,
                   deadline_epoch=args.deadline_epoch, stay=args.stay,
                   yield_after_seconds=yield_after_seconds,
                   allow_yield=args.allow_yield, jobs=args.jobs)
    if args.action == "prune":
        _enabled, keep_last, max_age, owner_max_age = _prune_settings()
        keep_last = getattr(args, "keep_last", keep_last)
        max_age = getattr(args, "max_age", max_age)
        owner_max_age = getattr(args, "owner_max_age", owner_max_age)
        result = prune_runs(args.runs_root, keep_last=keep_last, max_age=max_age,
                            dry_run=args.dry_run, owner_max_age=owner_max_age)
        if args.json:
            print(json.dumps(result, indent=2))
        else:
            verb = "would remove" if args.dry_run else "removed"
            print(f"verilator_jobs: {len(result['deleted'])} {verb}, {len(result['kept'])} retained, "
                  f"{len(result['skipped'])} skipped, {run_owner.format_bytes(result['deleted_bytes'])}")
            for entry in result["deleted"]:
                print(f"verilator_jobs: {entry['action']} {entry['path']} "
                      f"({run_owner.format_bytes(entry.get('bytes', 0))})")
            for entry in result["owner_without_expiry"]:
                print(f"verilator_jobs: OWNER without expires {entry['path']}: {entry['reason']}")
            for entry in result["skipped"]:
                print(f"verilator_jobs: skipped {entry['path']}: {entry['reason']}")
        return 0
    return remote(args.host, args.commit, args.label, command, args.cap_minutes,
                  allow_burst=args.burst, jobs=args.jobs)


if __name__ == "__main__":
    raise SystemExit(main())
