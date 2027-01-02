#!/usr/bin/env python3
"""Run Quartus jobs under the shared lease, here or on whichever build host has
a free slot.

    quartus_jobs.py status [--edition E]
        This host's slots for each edition and who holds them.

    quartus_jobs.py run --edition E [--label L] [--peak-gib N] [--stay] -- COMMAND...
        Hold a slot of this host's pool for E while COMMAND runs. For a shell
        script, a manual quartus_sh, uncommitted bytes, or a job that must stay
        on this host. For a pushed commit, prefer `remote` so another host can
        take the job. A direct `run` that has waited for a slot or for memory
        for --yield-after-minutes (default 3) releases its slot and exits 76
        when another local host is ready; it does not resubmit the job. --stay
        keeps waiting here. FES_QUARTUS_DISPATCH_CLAIM, when set by `remote`,
        names a short-lived host claim that `run` clears once it holds a slot.

    quartus_jobs.py pick --edition E [--burst] [--needs-vendor de25]
        Probe the local build hosts and print the one to use: fes-hetzner
        first when it can admit the job, then the most free slots and memory.
        --burst also considers the paid cloud host when no local host is ready.
        Reads /proc/locks, so it contends for nothing. --needs-vendor de25 (or
        FES_QUARTUS_NEEDS_VENDOR=de25) requires the Terasic resource zip on a
        burst host before that host is chosen.

    quartus_jobs.py remote --edition E [--host auto|HOST] [--burst] [--commit REV] [--label L] [--peak-gib N] [--needs-vendor de25] [--fetch DIR] -- COMMAND...
        Check a pushed commit out, clean, into a new run directory under
        /data/projects/fes-quartus on the chosen host and run COMMAND there
        from sources/misteross, under `run`. It waits for a local host; only
        --burst, or naming the cloud host with --host, uses paid cloud time. In COMMAND, `{run}` becomes a new run directory on /data and
        `{cache}` that host's toolchain cache. Output goes on /data, never to
        /tmp (Powerboat's /tmp is a shared tmpfs). A job that unpacks the DE25
        Terasic zip declares that with --needs-vendor de25, with
        FES_QUARTUS_NEEDS_VENDOR=de25, or with QUARTUS_NEEDS_VENDOR = "de25"
        in the producer file the command names. Hash-sealed entrypoints are
        listed in the central registry below. The command path is not guessed.
        A finished run stays intact for two hours so its caller can copy the
        results; later automatic pruning preserves `package/`, final
        bitstreams, logs and reports while slimming it.
        --fetch DIR copies the job's `{run}/package` to the new directory DIR
        here once the job has ended, also when it failed and left one.

    quartus_jobs.py prune [--slim] [--dry-run] [--json]
        Delete completed runs outside the host retention window and slim the
        ones that stay. Another slot's lease does not stop the pass. A run is
        left alone for two hours after it finished, when its own PID is live
        or unverifiable, when that run holds a lease, or when a retained or
        baseline record names it. An OWNER file with a future expires: date
        keeps the run; an OWNER file with no expires: uses the owner age cap.
        Finished runs with no OWNER file expire after the unowned age.
        --dry-run reports each candidate and the total bytes that would be
        deleted. Configured extra roots are aged by the runs age limit and
        stay a dry-run until runs.extra_roots_apply is true.

`run` holds the slot until every process of the job has exited, including any
left in the background, prints a heartbeat every minute (also written to
$FES_QUARTUS_RUN_DIR/heartbeat), and stops the job at its time cap
(--cap-minutes, default 240; exit 124). Both `run` and `remote` refuse a
filesystem with under 30 GiB free (exit 75). A direct `run` that is still
waiting for a slot or for memory after --yield-after-minutes (default 3) asks
`pick` whether another local host is ready. If one is, `run` releases the
slot, starts nothing, and exits 76 with that host named; resubmit with
`remote`. If none is ready, it keeps waiting. `--stay` skips that check.
A `run` that `remote` starts also yields when that checkout's `run` accepts
`--allow-yield`; older commits keep waiting, because `remote` still sets
`--deadline-epoch` and does not pass a flag they would reject. `remote --host
auto` catches exit 76, excludes that host, and re-picks among the remaining
ready local hosts. The paid burst host is never chosen or named unless burst
was asked for. Exit 76 is recorded as status "other-host-ready" in
result.json, not as a failed build. It reports the peak resident set size of the job's
processes, and
writes it to $FES_QUARTUS_RUN_DIR/peak-rss.json when that is set: the figure
the pools in quartus_tools are sized from.

A Pro job exports the Platform Designer heap cap (scripts/qsys_java.py).
FES_QSYS_JAVA_XMX defaults to 8g; an empty value leaves the heap uncapped.
The cap is _JAVA_OPTIONS and JAVA_TOOL_OPTIONS -Xmx, so the JVM that
quartus_ipgenerate starts sees it. Quartus Pro 26.3 documents
qsys-generate --jvm-max-heap-size, and a direct qsys-generate gets that flag.
quartus_ipgenerate does not forward it.

A Pro job is reserved its IP-generation peak (peak_rss_gib.pro, also
[pro].ipgen_peak_gib when that key is set to the same number) until
quartus_ipgenerate has finished and a later module is running. The wrapper
then records stage "fit" on the lease and the booking drops to
[pro].fit_peak_gib (default 12 GiB, or the ipgen peak when that is smaller).
A new Pro job is admitted when the sum of those stage bookings plus its own
ipgen peak fits in ram_gib minus reserve_gib. Two jobs are both booked at
the ipgen peak only when that sum fits. A verified measurement
(quartus-workload-measurements.toml) or --peak-gib N can reserve less than
the ipgen peak for a small job, such as synthesis alone or a timing report
on a finished fit. --peak-gib only lowers the reservation (N at or above the
ipgen peak is ignored). A job that grows past its current stage's booking
is charged what that stage uses, up to the ipgen peak. The reported peak
is the whole job's high water and does not hide a later fit that exceeds
the fit booking; that raised booking stays after the resident set falls.
A following quartus_ipgenerate books the ipgen peak again.

The lease itself lives in scripts/quartus_tools.py; this file is the command
line around it and is not imported by any producer.
"""
from __future__ import annotations

import argparse
import base64
import contextlib
from dataclasses import dataclass
import fcntl
from datetime import datetime, timezone
import glob
import hashlib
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
import tempfile
import time
import tomllib

ROOT = Path(__file__).resolve().parents[1]
REPO = ROOT.parents[1]
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))

from scripts import gcp_burst, qsys_java, quartus_tools, quartus_workloads, run_owner  # noqa: E402

# Build hosts: the SSH name that reaches each (its hostname is the same), and
# each edition's QUARTUS_ROOTDIR there. Local hosts (no hourly charge, the rented
# fes-hetzner included) are always tried before an on-demand cloud burst host,
# which costs money and is used only when asked for (--burst or --host).
LOCAL_HOSTS = ("powerboat", "chip-30x0-ai-dev", "fes-hetzner")
# fes-hetzner has much more RAM than Powerboat; take it whenever it can admit
# the job, even if another local host has more free slots.
PREFERRED_LOCAL_HOST = "fes-hetzner"
BURST_HOSTS = ("fes-gcp-burst",)
HOSTS = LOCAL_HOSTS + BURST_HOSTS
QUARTUS_ROOTS = {"lite": "~/intelFPGA_lite/17.0/quartus", "pro": "/data/altera_pro/26.3/quartus"}
# Each host's shared toolchain cache (FES_TOOLCHAIN_CACHE_ROOT there).
TOOLCHAIN_CACHES = {"powerboat": "/data/fes-out/cache/misteross-toolchains",
                    "chip-30x0-ai-dev": "~/fes-toolchain-cache",
                    "fes-hetzner": "~/fes-toolchain-cache",
                    "fes-gcp-burst": "~/fes-toolchain-cache"}
# DE25 producers authenticate the Terasic resource zip against both board
# locks. sync-from-powerboat.sh installs that exact file here.
DE25_VENDOR_DIR = "/data/fes-vendor/de25"
DE25_VENDOR_LOCKS = (
    "sources/misteross/boards/de25nano/display/vendor.lock.toml",
    "sources/misteross/boards/de25nano/hps/vendor.lock.toml",
)
# Hosts whose vendor zip was checked and does not match the lock.
# An unreachable host is not recorded: the wake path may still reach it.
_VENDOR_BLOCK: dict[str, str] = {}
PROJECTS = "/data/projects/fes-quartus"
RUNS_ROOT = Path(PROJECTS) / "runs"
PRUNE_KEEP_LAST = 10
PRUNE_MAX_AGE_SECONDS = run_owner.DEFAULT_UNOWNED_MAX_AGE_HOURS * 60 * 60
PRUNE_OWNER_MAX_AGE_SECONDS = run_owner.DEFAULT_OWNER_MAX_AGE_HOURS * 60 * 60
# A caller copies result/ itself after remote() returns, and nothing tells the
# host when it is done. No prune touches a run this soon after its result.json.
PRUNE_HANDOVER_SECONDS = 2 * 60 * 60
PRUNE_ENV = "FES_QUARTUS_AUTO_PRUNE"
PRUNE_KEEP_LAST_ENV = "FES_QUARTUS_PRUNE_KEEP_LAST"
PRUNE_MAX_AGE_ENV = "FES_QUARTUS_PRUNE_MAX_AGE"
PRUNE_OWNER_MAX_AGE_ENV = "FES_QUARTUS_PRUNE_OWNER_MAX_AGE"
PRUNE_PROTECT_ENV = "FES_QUARTUS_PRUNE_PROTECT"
SSH = ("ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=15", "-o", "ServerAliveInterval=30")

# Run on the probed host, with the slot paths as arguments: which are held and
# how much memory is available. Standard library only, no source tree needed.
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

# Mirror run's reservation calculation so pick/remote considers the same
# remaining peak memory that admission subtracts before starting a job.
waiting = set()
try: names = os.listdir(config["waiters"])
except OSError: names = []
for name in names:
    try:
        pid = int(name)
        if name.isdigit() and open(os.path.join(config["waiters"], name)).read().strip() == start_time(pid):
            waiting.add(pid)
    except (OSError, ValueError): pass

parents, rss, names = {}, {}, {}
page_kib = os.sysconf("SC_PAGE_SIZE") // 1024
for entry in os.listdir("/proc"):
    if entry.isdigit():
        try:
            pid = int(entry)
            parents[pid] = int(open("/proc/%s/stat" % entry, "rb").read().rsplit(b")", 1)[1].split()[1])
            rss[pid] = int(open("/proc/%s/statm" % entry).read().split()[1]) * page_kib
        except (OSError, IndexError, ValueError):
            continue
        try:
            raw = open("/proc/%s/cmdline" % entry, "rb").read().split(b"\0", 1)[0]
            names[pid] = os.path.basename(raw.decode(errors="replace"))
        except OSError:
            pass
children = {}
for pid, parent in parents.items(): children.setdefault(parent, []).append(pid)
def tree_rss(root):
    total, pending, seen = 0, [root], set()
    while pending:
        pid = pending.pop()
        if pid in seen: continue
        seen.add(pid)
        total += rss.get(pid, 0)
        pending.extend(children.get(pid, ()))
    return total
def tree_names(root):
    # Stage booking matches quartus_jobs._pro_booking_gib. A live
    # quartus_ipgenerate keeps the ipgen peak for a full Pro job and for
    # one whose lease still carries an ipgen/fit stage. After it, a full
    # Pro job whose lease says stage "fit" (or whose tree is already in
    # synthesis or fit) books fit_peak_gib. An observed-growth record keeps
    # its raised reservation.
    found, pending, seen = set(), [root], set()
    while pending:
        pid = pending.pop()
        if pid in seen: continue
        seen.add(pid)
        if names.get(pid): found.add(names[pid])
        pending.extend(children.get(pid, ()))
    return found
POST_IPGEN = {"quartus_map", "quartus_syn", "quartus_fit", "quartus_cdb", "quartus_sta", "quartus_asm"}

held_peaks = {}
for path, row in config["peaks"].items():
    for pid in held.get(key(path), set()) - waiting:
        full = int(row["full_peak_gib"])
        peak = full
        try:
            metadata = json.load(open(path + ".quartus-job.json"))
            start = start_time(pid)
            measured = metadata.get("reserved_peak_gib")
            if (metadata.get("schema_version") == 1 and metadata.get("pid") == pid
                    and metadata.get("start_time") == start
                    and metadata.get("edition") == row["edition"]
                    and metadata.get("class") in __HOLDER_CLASSES__
                    and isinstance(measured, int) and not isinstance(measured, bool)
                    and 1 <= measured <= full
                    and (metadata.get("class") not in ("full-pro", "full") or measured == full)
                    and isinstance(metadata.get("evidence"), dict)
                    and metadata["evidence"].get("kind")):
                peak = measured
                fit = row.get("fit_peak_gib")
                tools = tree_names(pid)
                full_class = metadata.get("class") in ("full-pro", "full")
                fit_ok = isinstance(fit, int) and not isinstance(fit, bool) and 1 <= fit <= full
                stage = metadata.get("stage")
                tracked = stage in ("ipgen", "fit")
                if "quartus_ipgenerate" in tools and (full_class or tracked):
                    peak = full
                elif (fit_ok and full_class and measured == full
                      and "quartus_ipgenerate" not in tools
                      and (stage == "fit" or (tools & POST_IPGEN))):
                    peak = fit
        except (OSError, ValueError, TypeError, AttributeError):
            pass
        held_peaks[pid] = held_peaks.get(pid, 0) + peak * 1024 * 1024
groups = {}
for holder, peak in held_peaks.items():
    top, parent, seen = holder, parents.get(holder), set()
    while parent is not None and parent > 1 and parent not in seen:
        seen.add(parent)
        if parent in held_peaks: top = parent
        parent = parents.get(parent)
    groups[top] = groups.get(top, 0) + peak
reserved = sum(max(0, peak - tree_rss(top)) for top, peak in groups.items())
committed = sum(groups.values())

# Short-lived dispatch claims occupy a slot and reserve memory until the
# job takes its real slot, or until the claim's TTL expires.
claimed_slots = 0
claims_dir = config.get("claims")
now = time.time()
if claims_dir:
    try:
        claim_names = os.listdir(claims_dir)
    except OSError:
        claim_names = []
    for name in claim_names:
        if not name.endswith(".json"):
            continue
        path = os.path.join(claims_dir, name)
        try:
            row = json.load(open(path))
            expires = float(row["expires"])
            if expires <= now:
                try:
                    os.unlink(path)
                except OSError:
                    pass
                continue
            peak = int(row["peak_gib"]) * 1024 * 1024
            reserved += peak
            committed += peak
            if row.get("edition") == config.get("edition"):
                claimed_slots += 1
        except (OSError, ValueError, TypeError, KeyError):
            continue

def free_disk(path):
    while not os.path.isdir(path): path = os.path.dirname(path)
    return shutil.disk_usage(path).free // 1024 ** 3

def command(pid):
    try: return open("/proc/%d/cmdline" % pid, "rb").read(4096).replace(b"\0", b" ").decode(errors="replace").strip()[:120]
    except OSError: return ""

print(json.dumps({"slots": {p: key(p) in held for p in config["slots"]},
                  "holders": {p: [[pid, command(pid)] for pid in sorted(held.get(key(p), ()))]
                              for p in config["slots"]},
                  "available_kib": mem["MemAvailable"], "reserved_kib": reserved,
                  "committed_kib": committed, "pool_cap_kib": config.get("pool_cap_kib"),
                  "host_reserve_kib": config.get("host_reserve_kib", 0),
                  "free_disk_gib": free_disk(config["projects"]),
                  "claimed_slots": claimed_slots,
                  "home": os.path.expanduser("~")}))
""".replace("__HOLDER_CLASSES__", repr(quartus_workloads.HOLDER_CLASSES))


def local_host() -> str:
    return socket.gethostname()


def probe(host: str, edition: str, timeout: float = 60) -> dict:
    slots = list(quartus_tools.lease_pool(edition, host))
    peaks = {}
    pool = quartus_tools.resolve_pool(host)
    for name in ("lite", "pro"):
        peak_gib = pool.peaks[name]
        fit_gib = quartus_tools.fit_peak_gib(name, host)
        for path in quartus_tools.lease_pool(name, host):
            prior = peaks.get(path)
            if prior is None or peak_gib > prior["full_peak_gib"]:
                peaks[path] = {"edition": name, "full_peak_gib": peak_gib, "fit_peak_gib": fit_gib}
    cap = None if pool.ram_gib is None else pool.ram_gib - (pool.reserve_gib or 0)
    config = json.dumps({"slots": slots, "peaks": peaks, "waiters": ADMISSION_WAITERS, "projects": PROJECTS,
                         "claims": DISPATCH_CLAIMS,
                         "edition": quartus_tools.edition_class(edition),
                         "pool_cap_kib": None if cap is None else cap * 1024 * 1024,
                         "host_reserve_kib": (pool.reserve_gib or 0) * 1024 * 1024},
                        separators=(",", ":"))
    # The probe program goes on stdin, never in an ssh argument.
    command = [sys.executable, "-", config] if host == local_host() else \
        [*SSH, host, shlex.join(["python3", "-", config])]
    # A host that times out or answers garbage is one failed probe, not a
    # failed pick: the other host can still take the job.
    try:
        with quartus_tools.stdin_program():
            result = subprocess.run(command, input=PROBE, capture_output=True, text=True, timeout=max(timeout, 1))
        if result.returncode:
            return {"host": host, "error": (result.stderr or result.stdout).strip()[-300:]}
        data = json.loads(result.stdout)
        if not isinstance(data, dict) or not {"slots", "available_kib", "reserved_kib", "home"} <= set(data):
            raise ValueError("probe answered without slots, available and reserved memory, and home")
    except (subprocess.TimeoutExpired, OSError, ValueError) as error:
        return {"host": host, "error": f"probe failed: {error}"[:300]}
    data["host"] = host
    claimed = int(data.get("claimed_slots") or 0)
    data["free"] = max(0, sum(not busy for busy in data["slots"].values()) - claimed)
    return data


REPROBE_SECONDS = 60


def not_ready_reason(p: dict, edition: str, workload: dict | None = None) -> str | None:
    """Why a probed host cannot admit one edition job after existing
    reservations, or None when it can."""
    if "error" in p:
        return f"probe error: {p['error']}"
    reasons = []
    if p["free"] <= 0:
        holders = sorted({(pid, name) for held in p.get("holders", {}).values() for pid, name in held})
        reasons.append(f"no free {edition} slot" + (
            " (held by " + ", ".join(f"pid {pid}" + (f" `{name}`" if name else "") for pid, name in holders) + ")"
            if holders else ""))
    gib = 1024 ** 2
    need_gib = (workload or {}).get("reserved_peak_gib", quartus_tools.peak_rss_gib(edition, p["host"]))
    need = need_gib * gib
    reserve = p.get("host_reserve_kib", 0)
    if _admissible_kib(p) < need + reserve:
        reasons.append(f"not enough unreserved memory: {_admissible_kib(p) // gib} GiB unreserved "
                       f"({p['available_kib'] // gib} GiB available, {p.get('reserved_kib', 0) // gib} GiB "
                       f"reserved), {need // gib} GiB needed plus {reserve // gib} GiB host reserve")
    cap = p.get("pool_cap_kib")
    committed_after = p.get("committed_kib", 0) + need
    if cap is not None and committed_after > cap:
        reasons.append(f"committed peaks would be {committed_after // gib} GiB, "
                       f"above the {cap // gib} GiB pool cap")
    # A run there would refuse to start (exit 75); wait or use another host.
    if p.get("free_disk_gib", MIN_FREE_GIB) < MIN_FREE_GIB:
        reasons.append(f"{PROJECTS} has {p['free_disk_gib']} GiB free, under {MIN_FREE_GIB} GiB")
    return " and ".join(reasons) or None


def is_ready(p: dict, edition: str, workload: dict | None = None) -> bool:
    """A probed host can admit one edition job after existing reservations."""
    return not_ready_reason(p, edition, workload) is None


def jobs_that_fit(p: dict, edition: str, workload: dict) -> int:
    """How many such jobs a probed host can admit now, by slots and memory."""
    need = workload["reserved_peak_gib"] * 1024 ** 2
    count = 0
    for count in range(1, p.get("free", 0) + 1):
        if not is_ready(p, edition, workload):
            return count - 1
        p = dict(p, free=p["free"] - 1, reserved_kib=p.get("reserved_kib", 0) + need,
                 committed_kib=p.get("committed_kib", 0) + need)
    return count


def dispatch_claim_still_fits(p: dict, edition: str, workload: dict | None = None) -> bool:
    """Whether a host can still admit the job after this dispatcher's claim.

    Probe counts live claims as used slots and reserved memory, including
    ours, so this check does not reserve the job peak a second time. A mock
    probe without slot or claim fields is treated as fitting."""
    if "error" in p:
        return True
    slots = p.get("slots")
    if isinstance(slots, dict) and slots:
        held = sum(1 for busy in slots.values() if busy)
        claimed = int(p.get("claimed_slots") or 0)
        if held + claimed > len(slots):
            return False
    if "available_kib" not in p:
        return True
    reserve = p.get("host_reserve_kib", 0)
    if _admissible_kib(p) < reserve:
        return False
    cap = p.get("pool_cap_kib")
    if cap is not None and p.get("committed_kib", 0) > cap:
        return False
    if p.get("free_disk_gib", MIN_FREE_GIB) < MIN_FREE_GIB:
        return False
    return True


# The job's own peak from --peak-gib, for this process: every reservation it
# makes (admission, host choice, the remote wrapper's record) uses it.
DECLARED_PEAK_GIB: int | None = None


def _classify(command: list[str], edition: str, full_peak_gib: int, **kwargs) -> dict:
    return quartus_workloads.classify(command, edition, full_peak_gib,
                                      declared_peak_gib=DECLARED_PEAK_GIB, **kwargs)


def _workload_for(command: list[str] | None, edition: str, host: str,
                  revision: str = "HEAD") -> dict:
    return _classify(
        command or [], quartus_tools.edition_class(edition),
        quartus_tools.peak_rss_gib(edition, host), repo=REPO, revision=revision)


def _admissible_kib(p: dict) -> int:
    return p["available_kib"] - p.get("reserved_kib", 0)


def active_burst_hosts() -> tuple[str, ...]:
    """Burst hosts configured on this caller (via gcp-burst.toml or FES_QUARTUS_BURST=1)."""
    env_enabled = os.environ.get("FES_QUARTUS_BURST", "").strip().lower() in ("1", "true", "yes")
    return tuple(host for host in BURST_HOSTS if env_enabled or gcp_burst.configured_for_host(host) is not None)


def _vendor_archive_pin(path: Path) -> tuple[str, str]:
    data = tomllib.loads(path.read_text(encoding="utf-8"))
    archive = data.get("archive")
    if not isinstance(archive, dict):
        raise ValueError(f"{path} has no archive table")
    filename, digest = archive.get("file"), archive.get("sha256")
    if not isinstance(filename, str) or re.fullmatch(r"[A-Za-z0-9._-]+", filename) is None:
        raise ValueError(f"{path} archive file name is unsafe")
    if not isinstance(digest, str) or re.fullmatch(r"[0-9a-f]{64}", digest) is None:
        raise ValueError(f"{path} archive sha256 is invalid")
    return filename, digest


def load_de25_vendor_archive(repo: Path | None = None) -> tuple[str, str]:
    """Return ``(filename, sha256)`` of the DE25 Terasic resource zip.

    The name and digest are read from the display and HPS ``vendor.lock.toml``
    files. Those producers refuse a zip that does not match ``archive``.
    """
    root = REPO if repo is None else Path(repo)
    pins = [_vendor_archive_pin(root / relative) for relative in DE25_VENDOR_LOCKS]
    if any(pin != pins[0] for pin in pins[1:]):
        raise ValueError("DE25 display and HPS vendor.lock.toml name different resource archives")
    return pins[0]


_NEEDS_VENDOR_ENV = "FES_QUARTUS_NEEDS_VENDOR"
_VENDOR_NAME = "de25"
_VENDOR_DECL = re.compile(r"""(?m)^QUARTUS_NEEDS_VENDOR\s*=\s*["']de25["']\s*(?:#.*)?$""")
_VENDOR_ENTRYPOINTS = {
    # These builders are hash-bound by build and proof records.
    "boards/de25nano/display/build.py": "de25",
    "boards/de25nano/dreamcast/build.py": "de25",
    "boards/de25nano/hps/build.py": "de25",
    "boards/de25nano/link-proof/build.py": "de25",
    "boards/de25nano/pcp5/fit_boot.py": "de25",
    "boards/de25nano/pcp5/fit_shell.py": "de25",
    "boards/de25nano/scanout/build.py": "de25",
}


def _command_python_files(command: list[str] | None) -> list[Path]:
    """Python files named by a remote command, for an explicit vendor declaration."""
    if not command:
        return []
    root = REPO / "sources" / "misteross"
    found: list[Path] = []
    skip = False
    for index, part in enumerate(command):
        if skip:
            skip = False
            continue
        if not isinstance(part, str):
            continue
        if part == "-m" and index + 1 < len(command) and isinstance(command[index + 1], str):
            module = command[index + 1]
            skip = True
            if module and not module.startswith("-"):
                found.append(root / Path(*module.split(".")).with_suffix(".py"))
            continue
        if part.endswith(".py"):
            path = Path(part)
            found.append(path if path.is_absolute() else root / path)
    return found


def _declared_vendor(command: list[str] | None) -> str:
    """Return a named or in-file vendor requirement for a command, else empty.

    A command-named file may declare ``QUARTUS_NEEDS_VENDOR = "de25"`` or be
    listed in ``_VENDOR_ENTRYPOINTS``. A path that merely contains "de25" does
    not count, and a file that cannot be read is not treated as a declaration.
    """
    root = (REPO / "sources" / "misteross").resolve()
    for candidate in _command_python_files(command):
        try:
            path = candidate.resolve()
        except OSError:
            continue
        if root not in path.parents:
            continue
        registered = _VENDOR_ENTRYPOINTS.get(path.relative_to(root).as_posix())
        if registered:
            return registered
        try:
            text = path.read_text(encoding="utf-8")
        except (OSError, UnicodeError):
            continue
        if _VENDOR_DECL.search(text):
            return _VENDOR_NAME
    return ""


def resolve_vendor_need(needs_vendor: str | None = None, command: list[str] | None = None) -> str:
    """The vendor archive this job declared: ``de25`` or ``""``.

    ``--needs-vendor`` wins. Otherwise ``FES_QUARTUS_NEEDS_VENDOR``. Otherwise
    the producer file the command names. An empty result means the job did
    not declare one.
    """
    if needs_vendor is None:
        env = os.environ.get(_NEEDS_VENDOR_ENV)
        if env is not None and env.strip():
            needs_vendor = env
        else:
            return _declared_vendor(command)
    value = needs_vendor.strip().lower()
    if not value:
        return ""
    if value != _VENDOR_NAME:
        raise SystemExit(f"unknown vendor requirement {needs_vendor!r}; the only name is de25")
    return value


_VENDOR_CHECK = r"""
import hashlib, sys
path, digest = sys.argv[1], sys.argv[2]
try:
    hashed = hashlib.sha256()
    with open(path, "rb") as stream:
        for block in iter(lambda: stream.read(1024 * 1024), b""):
            hashed.update(block)
except OSError as error:
    print("missing: %s" % error)
    raise SystemExit(1)
got = hashed.hexdigest()
if got != digest:
    print("sha256 %s != lock %s" % (got, digest))
    raise SystemExit(1)
print("ok")
"""


def burst_has_de25_vendor(host: str, timeout: float = 60) -> tuple[bool, str]:
    """Whether *host* has the lock's Terasic zip at ``DE25_VENDOR_DIR``.

    A false result does not raise: the caller logs it and leaves the host out.
    This check is used for local and burst hosts. ``could not check`` means the host did not answer,
    which is distinct from a present file with the wrong digest.
    """
    try:
        filename, digest = load_de25_vendor_archive()
    except (OSError, ValueError, tomllib.TOMLDecodeError) as error:
        return False, f"cannot read vendor.lock.toml: {error}"
    remote = f"{DE25_VENDOR_DIR}/{filename}"
    if host == local_host():
        try:
            hashed = hashlib.sha256()
            with open(remote, "rb") as stream:
                for block in iter(lambda: stream.read(1024 * 1024), b""):
                    hashed.update(block)
        except OSError as error:
            detail = f"missing: {error}"
            return False, f"{remote} on {host} does not match vendor.lock.toml ({detail})"
        got = hashed.hexdigest()
        if got != digest:
            detail = f"sha256 {got} != lock {digest}"
            return False, f"{remote} on {host} does not match vendor.lock.toml ({detail})"
        return True, ""

    command = [*SSH, host, "python3", "-", remote, digest]
    try:
        # A program this file generated, fed on stdin like the host probe.
        with quartus_tools.stdin_program():
            result = subprocess.run(command, input=_VENDOR_CHECK, capture_output=True, text=True,
                                    timeout=max(timeout, 1))
    except (subprocess.TimeoutExpired, OSError) as error:
        return False, f"could not check {remote} on {host}: {error}"
    if result.returncode != 0:
        detail = (result.stdout or result.stderr).strip()[-300:] or f"exit {result.returncode}"
        if "sha256 " in detail or "missing:" in detail:
            return False, f"{remote} on {host} does not match vendor.lock.toml ({detail})"
        return False, f"could not check {remote} on {host}: {detail}"
    return True, ""


def _burst_candidate_hosts(needs_de25: bool, timeout: float) -> tuple[str, ...]:
    """Burst hosts eligible for this job.

    A job that declares the DE25 vendor zip is eligible only when the VM
    already holds the file named by vendor.lock.toml. A mismatch is logged
    and the host is left out. An unreachable host is also left out here; the
    wake path may try it once the VM answers. Local hosts are not candidates
    for vendor jobs because the locked archive sync installs it only on burst
    hosts.
    """
    hosts = active_burst_hosts()
    if not needs_de25:
        return hosts
    chosen: list[str] = []
    for host in hosts:
        blocked = _VENDOR_BLOCK.get(host)
        if blocked is not None:
            continue
        ok, reason = burst_has_de25_vendor(host, timeout=timeout)
        if ok:
            chosen.append(host)
            continue
        if reason.startswith("could not check "):
            continue
        _VENDOR_BLOCK[host] = reason
        print(f"quartus_jobs: not picking {host} for this DE25 producer: {reason}; "
              "waiting for an eligible burst host", file=sys.stderr, flush=True)
    return tuple(chosen)


def _wake_burst_host(host: str, deadline: float) -> bool:
    """Wake a configured GCE burst host if stopped; return True when SSH is ready."""
    config = gcp_burst.configured_for_host(host)
    if config is None:
        return False
    try:
        outcome = gcp_burst.ensure_awake(config, deadline=deadline)
    except gcp_burst.BurstError as error:
        print(f"quartus_jobs: could not wake burst host {host}: {error}", file=sys.stderr, flush=True)
        return False
    verb = "woke" if outcome.get("started") else "reached"
    print(f"quartus_jobs: {verb} burst host {host} in {outcome['elapsed_seconds']}s",
          file=sys.stderr, flush=True)
    return True


def resolve_toolchain_need(value: str | None) -> str:
    value = (value if value is not None else os.environ.get("FES_QUARTUS_NEEDS_TOOLCHAIN", "")).strip().lower()
    if value not in ("", "pc386"):
        raise SystemExit(f"unknown toolchain requirement {value!r}")
    return value


def host_has_pc386_toolchain(host: str, revision: str, timeout: float = 60) -> tuple[bool, str]:
    """Authenticate the Yosys slot variant the build will select on host.

    The i386 lock pins the Yosys that every fes toolchain.lock pins, and a slot
    is keyed by tool, so its slot is the pc386 lock's too."""
    paths = ("scripts/lockfile.py", "scripts/bootstrap-build.sh", "scripts/bootstrap-build.py",
             "cores/fes-common/rtl/i386/toolchain.lock")
    try:
        files = {}
        for path in paths:
            data = subprocess.check_output(["git", "-C", str(REPO), "show",
                                            f"{revision}:sources/misteross/{path}"])
            files[path] = base64.b64encode(data).decode("ascii")
        files["scripts/toolchain_cache.py"] = base64.b64encode(
            (ROOT / "scripts/toolchain_cache.py").read_bytes()).decode("ascii")
        program = """import base64, json, os, pathlib, shutil, sys, tempfile
payload = json.loads(PAYLOAD)
configured = (payload.get('gpu_router') or os.environ.get('FES_GPU_ROUTER', '')).strip()
if configured:
 if configured not in ('OFF', 'HIP', 'CUDA'):
  print(f'FES_GPU_ROUTER must be OFF, HIP or CUDA, got {configured!r}', file=sys.stderr)
  sys.exit(75)
 lane = configured
elif shutil.which('hipcc'):
 lane = 'HIP'
elif shutil.which('nvcc') or pathlib.Path('/usr/local/cuda/bin/nvcc').is_file():
 lane = 'CUDA'
else:
 lane = 'OFF'
with tempfile.TemporaryDirectory() as tmp:
 root = pathlib.Path(tmp)
 for name, value in payload['files'].items():
  path = root / name
  path.parent.mkdir(parents=True, exist_ok=True)
  path.write_bytes(base64.b64decode(value))
 sys.path.insert(0, str(root))
 from scripts import toolchain_cache as cache
 try:
  req = cache.request_from_environment(root, root / 'cores/fes-common/rtl/i386/toolchain.lock',
      cache_root=pathlib.Path(os.path.expanduser(payload['cache'])), gpu_router=lane)
  cache.verify_ready(req)
  sys.exit(0)
 except Exception as error:
  print(lane + ': ' + str(error), file=sys.stderr)
  sys.exit(75)
"""
        payload = json.dumps({
            "files": files,
            "cache": TOOLCHAIN_CACHES[host],
            "gpu_router": os.environ.get("FES_GPU_ROUTER", ""),
        }, separators=(",", ":"))
        program = "PAYLOAD = " + repr(payload) + "\n" + program
        command = [sys.executable, "-"] if host == local_host() else [
            *SSH, host, "python3 -"]
        with quartus_tools.stdin_program():
            result = subprocess.run(command, input=program, text=True, capture_output=True, timeout=max(timeout, 1))
        return result.returncode == 0, (result.stderr or result.stdout).strip()[-500:]
    except (OSError, subprocess.SubprocessError, KeyError) as error:
        return False, f"toolchain probe failed: {error}"


def pick(edition: str, timeout: float = 60, *, allow_burst: bool = False,
         command: list[str] | None = None, needs_vendor: str | None = None,
         revision: str = "HEAD", needs_toolchain: str | None = None,
         exclude: frozenset[str] = frozenset()) -> tuple[str | None, list[dict], bool]:
    """The host to run an edition job on, every probe, and whether that host
    is ready: a free slot and the unreserved memory for one job. Local hosts
    are always preferred when ready, and an eligible probe's ``fits`` says how
    many such jobs it can admit now; among ready local hosts, fes-hetzner is
    chosen first when it can admit the job. Configured burst hosts are probed
    only with ``allow_burst`` and when no local host can admit the job. A job
    that declares ``--needs-vendor de25`` runs only on a host whose Terasic
    resource zip matches vendor.lock.toml."""
    needs_de25 = resolve_vendor_need(needs_vendor, command) == _VENDOR_NAME
    needs_pc386 = resolve_toolchain_need(needs_toolchain) == "pc386"
    probes = [probe(host, edition, timeout=timeout / len(LOCAL_HOSTS)) for host in LOCAL_HOSTS if host not in exclude]

    def check_toolchain(p):
        if needs_pc386 and "error" not in p and "toolchain_ok" not in p:
            p["toolchain_ok"], p["toolchain_error"] = host_has_pc386_toolchain(
                p["host"], revision, timeout=min(60, max(timeout, 1)))
        return not needs_pc386 or p.get("toolchain_ok", False)

    def ready(p):
        workload = _workload_for(command, edition, p["host"], revision)
        p["workload"] = workload
        fits = is_ready(p, edition, workload) and check_toolchain(p)
        p["fits"] = jobs_that_fit(p, edition, workload) if fits else 0
        return fits

    def rank(p):
        # A free slot below the memory threshold counts for nothing.
        # Local hosts always outrank burst hosts when both are ready.
        # Among ready local hosts, fes-hetzner wins whenever it can admit
        # the job; remaining hosts then rank by free slots, then memory.
        is_local = p["host"] in LOCAL_HOSTS
        preferred = p["host"] == PREFERRED_LOCAL_HOST
        if ready(p):
            return True, is_local, preferred, p["free"], _admissible_kib(p)
        return False, is_local, False, 0, _admissible_kib(p)

    ready_local = [] if needs_de25 else [p for p in probes if ready(p)]
    eligible_local = []
    if needs_de25:
        for p in probes:
            host = p["host"]
            if host not in LOCAL_HOSTS or "error" in p:
                continue
            blocked = _VENDOR_BLOCK.get(host)
            if blocked is not None:
                print(f"quartus_jobs: not picking {host} for this DE25 producer: {blocked}",
                      file=sys.stderr, flush=True)
                continue
            ok, reason = burst_has_de25_vendor(host, timeout=min(30.0, max(timeout, 1.0)))
            if ok:
                p["vendor_archive_ok"] = True
                eligible_local.append(p)
                continue
            if not reason.startswith("could not check "):
                _VENDOR_BLOCK[host] = reason
            print(f"quartus_jobs: not picking {host} for this DE25 producer: {reason}",
                  file=sys.stderr, flush=True)
        ready_eligible_local = [p for p in eligible_local if ready(p)]
        if ready_eligible_local:
            best = max(ready_eligible_local, key=rank)
            return best["host"], probes, True
    if ready_local:
        best = max(ready_local, key=rank)
        return best["host"], probes, True

    if allow_burst:
        burst = _burst_candidate_hosts(needs_de25, timeout=min(30.0, max(timeout, 1.0)))
        if burst:
            burst_timeout = min(10.0, max(timeout / len(burst), 1.0))
            probes.extend(probe(host, edition, timeout=burst_timeout) for host in burst if host not in exclude)

    if needs_de25:
        eligible = [p for p in probes if p["host"] in BURST_HOSTS and "error" not in p]
        eligible = [p for p in eligible if p["host"] not in _VENDOR_BLOCK]
        for p in eligible:
            p["vendor_archive_ok"] = True
        eligible = [p for p in eligible_local + eligible if check_toolchain(p)]
        if not eligible:
            return None, probes, False
        best = max(eligible, key=rank)
        return best["host"], probes, ready(best)

    usable = [p for p in probes if "error" not in p and check_toolchain(p)]
    if not usable:
        return None, probes, False

    best = max(usable, key=rank)
    return best["host"], probes, ready(best)


def status(edition: str | None) -> int:
    for name in ([edition] if edition else ["lite", "pro"]):
        print(f"{local_host()} {name}:")
        for path in quartus_tools.lease_pool(name):
            holders = sorted(quartus_tools.flock_holders(path))
            described = ", ".join(f"{pid} {_command(pid)}" for pid in holders) or "free"
            print(f"  {path}: {described}")
    return 0


def _command(pid: int) -> str:
    try:
        return Path(f"/proc/{pid}/cmdline").read_bytes().replace(b"\0", b" ").decode(errors="replace")[:120]
    except OSError:
        return "?"


JOB_TOKEN = "FES_QUARTUS_JOB"
DEFAULT_CAP_MINUTES = 240
KILL_GRACE_SECONDS = 60
HEARTBEAT_SECONDS = 60
MIN_FREE_GIB = 30
# A direct run that has waited this long for a slot or for memory may yield
# to another local host. Override with --yield-after-minutes or
# FES_QUARTUS_YIELD_AFTER_SECONDS. 76 is distinct from refused (75) and
# capped (124) so a caller can tell "nothing started; another host is ready".
DEFAULT_YIELD_AFTER_SECONDS = 180
YIELD_AFTER_ENV = "FES_QUARTUS_YIELD_AFTER_SECONDS"
YIELD_PROBE_SECONDS = 9
OTHER_HOST_EXIT = 76
# chip-30x0-ai-dev is also reached as fes-build-3090.
HOST_ALIASES = {"fes-build-3090": "chip-30x0-ai-dev", "chip-30x0-ai-dev": "fes-build-3090"}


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
    """Make this process the reaper of orphans below it (Linux prctl), so a
    job's process that outlives its parent is reparented here, not to init,
    and stays a descendant. Returns the previous setting."""
    import ctypes
    libc = ctypes.CDLL(None, use_errno=True)
    previous = ctypes.c_int(0)
    libc.prctl(37, ctypes.byref(previous), 0, 0, 0)  # PR_GET_CHILD_SUBREAPER
    if libc.prctl(36, int(on), 0, 0, 0) != 0:  # PR_SET_CHILD_SUBREAPER
        raise OSError(ctypes.get_errno(), "prctl(PR_SET_CHILD_SUBREAPER) failed")
    return bool(previous.value)


def job_processes(token: str, root: int | None = None, adopted_except: set[int] | None = None) -> dict[int, int]:
    """Every live process of one `run` job, with its resident memory (KiB).

    A job's processes are root and everything below it. `run` is a child
    subreaper, so a process orphaned anywhere in the job (left in the
    background, daemonized, or started by a producer with a scrubbed
    environment, as functional_execution does) is reparented to `run`; those
    adopted children are roots too, except the ones in adopted_except that
    were already children before the job. Processes whose environment carries
    the job's token are roots as well, in case one escapes to another reaper."""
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
    return {pid: rss[pid] for pid in found}


def _reap_adopted(keep: set[int]) -> None:
    """Collect the exit status of adopted orphans that have finished."""
    for pid in _children_of_self() - keep:
        try:
            os.waitpid(pid, os.WNOHANG)
        except ChildProcessError:
            pass


def _best_effort_write(path: Path, text: str) -> None:
    """A record write that cannot unwind the wrapper (a full or vanished run
    directory) while the job holds its slot."""
    try:
        path.write_text(text)
    except OSError as error:
        print(f"quartus_jobs: could not write {path}: {error}", file=sys.stderr, flush=True)


def _stop_job(process: subprocess.Popen | None, scan) -> None:
    """SIGTERM every process of the job, SIGKILL after the grace, and wait
    until none is left. Interrupts are ignored until it has finished."""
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


def _launcher(process) -> list[int]:
    """The launcher's pid while it is still the launcher. Once it has exited
    (and been waited for) the number may name an unrelated process."""
    return [process.pid] if process is not None and process.poll() is None else []


def _signal_all(pids, number: int) -> None:
    for pid in pids:
        try:
            os.kill(pid, number)
        except (ProcessLookupError, PermissionError):
            pass


ADMISSION_LOCK = "/tmp/fes-quartus-admission.lock"
# A `run` waiting for admission writes <pid> here; it holds a slot but has
# started nothing, so other admissions do not reserve memory for it.
ADMISSION_WAITERS = "/tmp/fes-quartus-admission-waiting"
ADMISSION_RETRY_SECONDS = 30
NOTIFY_ENV = "FES_QUARTUS_NOTIFY"
# Between pick and the job taking its real slot, a dispatch claim counts
# toward in-use slots and reserved memory. TTL covers checkout; a crashed
# dispatcher leaves a claim that probe deletes once it expires.
DISPATCH_CLAIMS = "/tmp/fes-quartus-dispatch-claims"
DISPATCH_CLAIM_ENV = "FES_QUARTUS_DISPATCH_CLAIM"
DISPATCH_CLAIM_TTL_SECONDS = 600
DISPATCH_CLAIM_ID = re.compile(r"^[0-9a-f]{16}$")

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


def _claim_path(claim_id: str) -> str:
    return f"{DISPATCH_CLAIMS}/{claim_id}.json"


def _run_on_host(host: str, program: str, args: list[str], timeout: float = 30) -> None:
    command = [sys.executable, "-", *args] if host == local_host() else \
        [*SSH, host, shlex.join(["python3", "-", *args])]
    with quartus_tools.stdin_program():
        result = subprocess.run(command, input=program, capture_output=True, text=True,
                                timeout=max(timeout, 1))
    if result.returncode:
        raise OSError((result.stderr or result.stdout).strip()[-300:] or "claim command failed")


def place_dispatch_claim(host: str, edition: str, peak_gib: int,
                         ttl: float = DISPATCH_CLAIM_TTL_SECONDS) -> str | None:
    """Reserve one slot and peak_gib on host until run takes the real slot.

    Best-effort: a host that cannot write the claim still receives the job.
    The claim expires on its own if the dispatcher dies before run starts."""
    claim_id = os.urandom(8).hex()
    payload = json.dumps({"edition": quartus_tools.edition_class(edition),
                          "peak_gib": int(peak_gib),
                          "expires": time.time() + max(ttl, 1)},
                         separators=(",", ":"))
    try:
        _run_on_host(host, _CLAIM_WRITE, [DISPATCH_CLAIMS, claim_id, payload])
    except (OSError, subprocess.SubprocessError) as error:
        print(f"quartus_jobs: could not place a dispatch claim on {host}: {error}",
              file=sys.stderr, flush=True)
        return None
    return claim_id


def release_dispatch_claim(host: str, claim_id: str | None) -> None:
    """Drop a dispatch claim. Missing files are already clear."""
    if not claim_id or not DISPATCH_CLAIM_ID.fullmatch(claim_id):
        return
    try:
        _run_on_host(host, _CLAIM_DELETE, [_claim_path(claim_id)])
    except (OSError, subprocess.SubprocessError) as error:
        print(f"quartus_jobs: could not release dispatch claim {claim_id} on {host}: {error}",
              file=sys.stderr, flush=True)


def clear_own_dispatch_claim() -> None:
    """run() on the chosen host: the real slot now counts, so drop the claim."""
    claim_id = os.environ.get(DISPATCH_CLAIM_ENV, "").strip()
    if not DISPATCH_CLAIM_ID.fullmatch(claim_id):
        return
    Path(_claim_path(claim_id)).unlink(missing_ok=True)


def _mem_available_kib() -> int:
    for line in Path("/proc/meminfo").read_text().splitlines():
        if line.startswith("MemAvailable:"):
            return int(line.split()[1])
    raise OSError("no MemAvailable in /proc/meminfo")


def _tree_rss_kib(root: int) -> int:
    parents, rss = {}, {}
    page_kib = os.sysconf("SC_PAGE_SIZE") // 1024
    for entry in os.listdir("/proc"):
        if entry.isdigit():
            try:
                parents[int(entry)] = int(Path(f"/proc/{entry}/stat").read_bytes().rsplit(b")", 1)[1].split()[1])
                rss[int(entry)] = int(Path(f"/proc/{entry}/statm").read_text().split()[1]) * page_kib
            except (OSError, IndexError, ValueError):
                continue
    children: dict[int, list[int]] = {}
    for pid, parent in parents.items():
        children.setdefault(parent, []).append(pid)
    total, pending, seen = 0, [root], set()
    while pending:
        pid = pending.pop()
        if pid in seen:
            continue
        seen.add(pid)
        total += rss.get(pid, 0)
        pending.extend(children.get(pid, ()))
    return total


def _ancestors_of(pid: int) -> list[int]:
    """pid's ancestors, nearest first."""
    found = []
    while pid > 1:
        try:
            pid = int(Path(f"/proc/{pid}/stat").read_bytes().rsplit(b")", 1)[1].split()[1])
        except (OSError, IndexError, ValueError):
            break
        if pid in found:
            break
        found.append(pid)
    return found


class Cancelled(Exception):
    """A termination signal before the job started."""

    def __init__(self, number: int):
        super().__init__(f"signal {number}")
        self.number = number


def _start_time(pid: int) -> str:
    """A process's start time since boot (in clock ticks), which with its pid
    names one process; empty when it is gone."""
    try:
        return Path(f"/proc/{pid}/stat").read_bytes().rsplit(b")", 1)[1].split()[19].decode()
    except (OSError, IndexError):
        return ""


# Pro admission books the ipgen peak while quartus_ipgenerate can still run,
# and the fit peak once a later module is running. The remote probe in PROBE
# applies the same rule.
IPGEN_TOOL = "quartus_ipgenerate"
POST_IPGEN_TOOLS = frozenset({
    "quartus_map", "quartus_syn", "quartus_fit", "quartus_cdb", "quartus_sta", "quartus_asm",
})
PRO_STAGE_IPGEN = "ipgen"
PRO_STAGE_FIT = "fit"
_LATER_MODULES = ("Analysis & Synthesis", "Fitter", "Assembler", "Timing Analyzer",
                  "EDA Netlist Writer")


def flow_log_past_ipgen(text: str) -> bool:
    """True when the newest IP Generation in ``text`` finished and a later module started.

    A later ``Running ... IP Generation`` reopens the stage, so a clear that
    succeeds and is followed by another generate stays in ipgen until
    synthesis or fit begins.
    """
    ipgen_open = False
    ipgen_ok = False
    later = False
    for line in text.splitlines():
        if "Running Quartus Prime" in line and "IP Generation" in line:
            ipgen_open = True
            ipgen_ok = False
            later = False
            continue
        if "IP Generation was successful" in line or ("IP Generation" in line and "Successful" in line):
            ipgen_ok = True
            ipgen_open = False
            continue
        if "IP Generation" in line:
            continue
        if any(name in line for name in _LATER_MODULES) and (
                "Running Quartus Prime" in line or "was successful" in line
                or "Successful" in line or "In progress" in line or "Running" in line):
            later = True
    return bool(ipgen_ok and later and not ipgen_open)


def _pro_booking_gib(*, edition: str, full_peak_gib: int, fit_peak_gib: int,
                     reserved_gib: int | None, stage: str | None,
                     job_class: str | None, tools: set[str]) -> int:
    """GiB charged for one running job.

    ``reserved_gib`` is None when the lease record does not bind to this
    process. Callers pass ``stage=None`` in that case so a leftover fit
    marker is ignored. A live ``quartus_ipgenerate`` books the ipgen peak
    for a full Pro job and for a job that still carries an ipgen or fit
    stage, including one whose fit reservation grew. After IP generation,
    a full Pro job books the fit peak, and an observed-growth job books
    the larger of that peak and the reservation its fit stage recorded.
    """
    if edition != "pro":
        return full_peak_gib if reserved_gib is None else reserved_gib
    fit = fit_peak_gib if 1 <= fit_peak_gib <= full_peak_gib else full_peak_gib
    in_ipgen = IPGEN_TOOL in tools
    past = (not in_ipgen) and (stage == PRO_STAGE_FIT or bool(tools & POST_IPGEN_TOOLS))
    full_class = job_class in (None, quartus_workloads.FULL_CLASS, "full")
    tracked = stage in (PRO_STAGE_IPGEN, PRO_STAGE_FIT)
    if reserved_gib is None:
        if tools & POST_IPGEN_TOOLS and not in_ipgen:
            return fit
        return full_peak_gib
    if in_ipgen and (full_class or tracked):
        return full_peak_gib
    if full_class:
        return fit if past else full_peak_gib
    if job_class == quartus_workloads.GROWN_CLASS and past:
        return min(full_peak_gib, max(fit, reserved_gib))
    return reserved_gib


def _tool_name(pid: int) -> str:
    try:
        raw = Path(f"/proc/{pid}/cmdline").read_bytes().split(b"\0", 1)[0]
    except OSError:
        return ""
    return Path(raw.decode(errors="replace")).name


def _process_tree_tools(root: int) -> set[str]:
    """Basenames of executables in ``root`` and its descendants."""
    parents: dict[int, int] = {}
    names: dict[int, str] = {}
    for entry in os.listdir("/proc"):
        if not entry.isdigit():
            continue
        pid = int(entry)
        try:
            fields = Path(f"/proc/{entry}/stat").read_bytes().rsplit(b")", 1)[1].split()
            if fields[0] == b"Z":
                continue
            parents[pid] = int(fields[1])
        except (OSError, IndexError, ValueError):
            continue
        name = _tool_name(pid)
        if name:
            names[pid] = name
    children: dict[int, list[int]] = {}
    for pid, parent in parents.items():
        children.setdefault(parent, []).append(pid)
    found, pending, seen = set(), [root], set()
    while pending:
        pid = pending.pop()
        if pid in seen:
            continue
        seen.add(pid)
        name = names.get(pid)
        if name:
            found.add(name)
        pending.extend(children.get(pid, ()))
    return found


class _FlowCursor:
    """Bytes appended to flow logs after this job started.

    A report already on disk keeps its old bytes out of the parse, so a
    previous compile's success line cannot lower this job's booking.
    """

    def __init__(self, started: float):
        self.started = started
        self.offset: dict[str, int] = {}
        self.text: dict[str, str] = {}

    def past_ipgen(self, paths) -> bool:
        parts: list[str] = []
        for path in paths:
            key = str(path)
            try:
                info = path.stat()
            except OSError:
                continue
            if key not in self.offset:
                self.offset[key] = 0 if info.st_mtime >= self.started - 1 else info.st_size
                self.text[key] = ""
            size = info.st_size
            if size < self.offset[key]:
                self.offset[key] = 0
                self.text[key] = ""
            if size > self.offset[key]:
                try:
                    with path.open("rb") as stream:
                        stream.seek(self.offset[key])
                        chunk = stream.read(size - self.offset[key])
                except OSError:
                    continue
                self.offset[key] = size
                self.text[key] += chunk.decode("utf-8", "replace")
            parts.append(self.text[key])
        return flow_log_past_ipgen("\n".join(parts))


def _flow_log_paths(pids, run_dir: str | None) -> list[Path]:
    """Logs that can show IP Generation finishing and a later module starting."""
    found: list[Path] = []
    seen: set[str] = set()

    def add(path: Path) -> None:
        key = str(path)
        if key not in seen:
            seen.add(key)
            found.append(path)

    if run_dir:
        root = Path(run_dir)
        add(root / "job.log")
        if root.is_dir():
            for path in root.glob("*.flow.rpt"):
                add(path)
    cwds: set[Path] = set()
    for pid in pids:
        try:
            cwds.add(Path(os.readlink(f"/proc/{pid}/cwd")))
        except OSError:
            continue
    for cwd in cwds:
        if cwd == Path("/") or not cwd.is_dir():
            continue
        for path in cwd.glob("*.flow.rpt"):
            add(path)
        for name in ("compile.log", "ip-generation.log"):
            add(cwd / name)
    return found


def _desired_pro_stage(stage: str | None, tools: set[str], flow_past: bool) -> str | None:
    """Next lease stage for a full Pro job, or None when this job has no stage."""
    if stage not in (PRO_STAGE_IPGEN, PRO_STAGE_FIT):
        return None
    if IPGEN_TOOL in tools:
        return PRO_STAGE_IPGEN
    if flow_past or (tools & POST_IPGEN_TOOLS) or stage == PRO_STAGE_FIT:
        return PRO_STAGE_FIT
    return PRO_STAGE_IPGEN


def _running_job_peaks_kib(own_slot: str) -> dict[int, int]:
    """Peak memory committed by each other running Quartus job, in KiB."""
    peaks: dict[str, tuple[int, int, str]] = {}
    for name in ("lite", "pro"):
        for path in quartus_tools.lease_pool(name):
            peak = quartus_tools.peak_rss_gib(name)
            fit = quartus_tools.fit_peak_gib(name)
            if path not in peaks or peak > peaks[path][0]:
                peaks[path] = (peak, fit, name)
    waiting = set()
    try:
        names = os.listdir(ADMISSION_WAITERS)
    except OSError:
        names = []
    for name in names:
        # A marker counts only for the process that wrote it: same pid and
        # same start time. One left by a killed waiter, whose pid another
        # process has since taken, exempts nobody.
        try:
            if name.isdigit() and Path(ADMISSION_WAITERS, name).read_text().strip() == _start_time(int(name)):
                waiting.add(int(name))
        except OSError:
            continue
    # Per holder: a process holding several slots (parallel seeds in one
    # runner) may grow to the sum of their peaks, and its tree's memory
    # counts once against that sum.
    held: dict[int, int] = {}
    for path, (full_peak, fit_peak, edition) in peaks.items():
        if path == own_slot:
            continue
        for holder in quartus_tools.flock_holders(path) - {os.getpid()} - waiting:
            held[holder] = held.get(holder, 0) + (
                _holder_peak_gib(path, holder, edition, full_peak, fit_peak) * 1024 * 1024)
    # Holders nested in one process tree (a run wrapper and the seed runner
    # below it) are one job: their peaks add up, and the tree's memory, read
    # at its topmost holder, counts once.
    groups: dict[int, int] = {}
    for holder, peak in held.items():
        top = holder
        for ancestor in _ancestors_of(holder):
            if ancestor in held:
                top = ancestor
        groups[top] = groups.get(top, 0) + peak
    return groups


def _holder_metadata_path(slot: str) -> Path:
    return Path(slot + ".quartus-job.json")


def _holder_peak_gib(slot: str, pid: int, edition: str, full_peak_gib: int,
                     fit_peak_gib: int | None = None) -> int:
    """Stage booking for the process holding ``slot``.

    A stage marker counts only when the record's pid and start time are this
    holder's. A crashed or reused pid keeps the ipgen peak.
    """
    fit = full_peak_gib if fit_peak_gib is None else fit_peak_gib
    tools = _process_tree_tools(pid)
    metadata = None
    try:
        loaded = json.loads(_holder_metadata_path(slot).read_text(encoding="utf-8"))
    except (OSError, UnicodeDecodeError, json.JSONDecodeError):
        loaded = None
    reserved = None
    if isinstance(loaded, dict) and loaded.get("edition") == edition:
        reserved = quartus_workloads.valid_holder_metadata(
            loaded, pid=pid, start_time=_start_time(pid), full_peak_gib=full_peak_gib)
        if reserved is not None:
            metadata = loaded
    stage = metadata.get("stage") if isinstance(metadata, dict) else None
    if stage not in (PRO_STAGE_IPGEN, PRO_STAGE_FIT):
        stage = None
    job_class = metadata.get("class") if isinstance(metadata, dict) else None
    return _pro_booking_gib(
        edition=edition, full_peak_gib=full_peak_gib, fit_peak_gib=fit,
        reserved_gib=reserved, stage=stage, job_class=job_class, tools=tools)


def _write_holder_metadata(slot: str, edition: str, workload: dict) -> None:
    metadata = {"schema_version": quartus_workloads.SCHEMA_VERSION,
                "pid": os.getpid(), "start_time": _start_time(os.getpid()),
                "edition": quartus_tools.edition_class(edition),
                "class": workload["class"],
                "reserved_peak_gib": workload["reserved_peak_gib"],
                "evidence": workload["evidence"]}
    if workload.get("stage") in (PRO_STAGE_IPGEN, PRO_STAGE_FIT):
        metadata["stage"] = workload["stage"]
    path = _holder_metadata_path(slot)
    temporary = path.with_name(path.name + f".{os.getpid()}.tmp")
    temporary.write_text(json.dumps(metadata, separators=(",", ":")) + "\n", encoding="utf-8")
    os.replace(temporary, path)


def _remove_holder_metadata(slot: str, pid: int, start_time: str) -> None:
    path = _holder_metadata_path(slot)
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
        if data.get("pid") == pid and data.get("start_time") == start_time:
            path.unlink(missing_ok=True)
    except (OSError, UnicodeDecodeError, json.JSONDecodeError, AttributeError):
        pass


def _set_holder_stage(slot: str, stage: str) -> None:
    """Record ipgen or fit on this process's lease. A mismatched pid is left alone."""
    path = _holder_metadata_path(slot)
    try:
        metadata = json.loads(path.read_text(encoding="utf-8"))
        if (metadata.get("pid") != os.getpid()
                or metadata.get("start_time") != _start_time(os.getpid())
                or metadata.get("stage") == stage):
            return
        metadata["stage"] = stage
        temporary = path.with_name(path.name + f".{os.getpid()}.tmp")
        temporary.write_text(json.dumps(metadata, separators=(",", ":")) + "\n", encoding="utf-8")
        os.replace(temporary, path)
    except (OSError, UnicodeDecodeError, json.JSONDecodeError, AttributeError):
        pass


def _stage_limit_gib(edition: str, workload: dict) -> int:
    limit = workload["reserved_peak_gib"]
    if workload.get("stage") == PRO_STAGE_FIT:
        limit = min(limit, quartus_tools.fit_peak_gib(edition))
    return limit


def _observe_job_rss(workload: dict, observed_kib: int, *, reporting_kib: int,
                     stage_kib: int, stage_seen: str | None, slot: str,
                     edition: str) -> tuple[int, int, str | None]:
    """Split the reported high water from the current stage's high water.

    ``reporting_kib`` is the whole job and is what peak-rss.json records.
    Growth uses ``stage_kib``, which resets when the stage changes, so an
    IP-generation peak does not hide a later fit that exceeds the fit
    booking. The stage high water never falls, so a drop in RSS keeps the
    reservation already recorded for this stage.
    """
    if observed_kib > reporting_kib:
        reporting_kib = observed_kib
    stage = workload.get("stage")
    if stage != stage_seen:
        stage_seen = stage
        stage_kib = 0
    if observed_kib > stage_kib:
        stage_kib = observed_kib
        _update_holder_growth(slot, edition, workload, stage_kib)
    return reporting_kib, stage_kib, stage_seen


def _update_holder_growth(slot: str, edition: str, workload: dict,
                          peak_rss_kib: int) -> None:
    observed_gib = (peak_rss_kib + 1024 * 1024 - 1) // (1024 * 1024)
    if observed_gib <= _stage_limit_gib(edition, workload):
        return
    full_peak = quartus_tools.peak_rss_gib(edition)
    reserved = min(full_peak, observed_gib)
    workload["reserved_peak_gib"] = reserved
    workload["class"] = quartus_workloads.GROWN_CLASS
    workload["evidence"] = {
        "kind": "observed-peak-growth", "prior_evidence": workload.get("evidence"),
        "observed_peak_rss_kib": peak_rss_kib, "reserved_peak_gib": reserved}
    path = _holder_metadata_path(slot)
    try:
        metadata = json.loads(path.read_text(encoding="utf-8"))
        if (metadata.get("pid") != os.getpid()
                or metadata.get("start_time") != _start_time(os.getpid())):
            return
        metadata.update({"class": workload["class"],
                         "reserved_peak_gib": reserved,
                         "evidence": workload["evidence"]})
        temporary = path.with_name(path.name + f".{os.getpid()}.tmp")
        temporary.write_text(json.dumps(metadata, separators=(",", ":")) + "\n", encoding="utf-8")
        os.replace(temporary, path)
    except (OSError, UnicodeDecodeError, json.JSONDecodeError, AttributeError):
        pass


def _outstanding_from_peaks_kib(job_peaks: dict[int, int]) -> int:
    """Memory the running jobs may still grow into, in KiB."""
    return sum(max(0, peak - _tree_rss_kib(pid)) for pid, peak in job_peaks.items())


def outstanding_kib(own_slot: str) -> int:
    """Memory the other running Quartus jobs on this host may still grow into."""
    return _outstanding_from_peaks_kib(_running_job_peaks_kib(own_slot))


def _this_machine_hosts() -> frozenset[str]:
    """LOCAL_HOSTS names that are this machine, including known aliases."""
    me = local_host()
    short = me.split(".", 1)[0]
    names = {me, short, me.lower(), short.lower()}
    lowered = {name.lower() for name in names}
    for host in (*LOCAL_HOSTS, *HOST_ALIASES, *HOST_ALIASES.values()):
        if host.lower() in lowered:
            names.add(host)
            alias = HOST_ALIASES.get(host)
            if alias:
                names.add(alias)
    return frozenset(names)


def other_ready_local_host(edition: str, command: list[str] | None = None,
                           timeout: float = YIELD_PROBE_SECONDS) -> str | None:
    """A local host other than this one that pick would dispatch to, or None.

    Burst hosts are never considered: this check is for a direct `run`, which
    did not ask for paid cloud time. Probe failures and timeouts count as not
    ready, so an unreachable host cannot fail the local wait."""
    exclude = _this_machine_hosts()
    try:
        host, _probes, ready = pick(edition, timeout=timeout, allow_burst=False,
                                    command=command, exclude=exclude)
    except (OSError, subprocess.SubprocessError, ValueError) as error:
        print(f"quartus_jobs: could not check other hosts: {error}", file=sys.stderr, flush=True)
        return None
    if not ready or not host or host in BURST_HOSTS or host in exclude:
        return None
    return host


def resolved_yield_after_seconds(cli_seconds: float | None = None) -> float:
    """Seconds a direct run waits for a slot or memory before it may yield. CLI wins."""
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


def admit(edition: str, slot: str, deadline: float = float("inf"),
          command: list[str] | None = None, *,
          yield_after: float | None = None) -> bool | str:
    """Wait for memory reserve and pool capacity before starting a job.

    The host-wide lock serialises the check, so a new holder is included in
    the next caller's committed peaks and outstanding growth. False when the
    deadline passes first; the wait counts against the job's time cap.
    A hostname when yield_after is set, that wait has passed, and another
    local host is ready: the caller must release the slot and start nothing."""
    pool = quartus_tools.resolve_pool()
    edition = quartus_tools.edition_class(edition)
    gib_kib = 1024 * 1024
    workload = _classify(command or [], edition, pool.peaks[edition], repo=REPO)
    if edition == "pro" and workload["class"] == quartus_workloads.FULL_CLASS:
        workload.setdefault("stage", PRO_STAGE_IPGEN)
    need = workload["reserved_peak_gib"] * gib_kib
    reserve = (pool.reserve_gib or 0) * gib_kib
    pool_cap = None if pool.ram_gib is None else (pool.ram_gib - (pool.reserve_gib or 0)) * gib_kib
    marker = Path(ADMISSION_WAITERS, str(os.getpid()))
    # Pool admission tests mock monotonic with a short tick list; only the
    # yield path needs a wait-start stamp.
    next_yield_check = None if yield_after is None else time.monotonic() + yield_after
    try:
        while True:
            with open(ADMISSION_LOCK, "a") as guard:
                fcntl.flock(guard, fcntl.LOCK_EX)
                # The cap first: a job is never started after it has expired.
                if time.monotonic() >= deadline:
                    return False
                available = _mem_available_kib()
                job_peaks = _running_job_peaks_kib(slot)
                reserved = _outstanding_from_peaks_kib(job_peaks)
                committed = sum(job_peaks.values())
                memory_ready = available - reserved - need >= reserve
                committed_after = committed + need
                pool_ready = pool_cap is None or committed_after <= pool_cap
                if memory_ready and pool_ready:
                    # Admitted: from here on others reserve this job's peak.
                    _write_holder_metadata(slot, edition, workload)
                    marker.unlink(missing_ok=True)
                    return True
                # Waiting, under the lock: no other admission counts this one.
                marker.parent.mkdir(mode=0o1777, exist_ok=True)
                marker.write_text(_start_time(os.getpid()))
            message = (f"quartus_jobs: waiting for memory: {available / gib_kib:.1f} GiB available, "
                       f"{reserved / gib_kib:.1f} GiB reserved by running jobs, "
                       f"{reserve / gib_kib:g} GiB host reserve, {need / gib_kib:g} GiB needed")
            if not pool_ready and pool_cap is not None:
                message += (f", committed peaks would be {committed_after / gib_kib:g} GiB, "
                            f"above the {pool_cap / gib_kib:g} GiB pool cap")
            print(message, file=sys.stderr, flush=True)
            # Probe other hosts only after the bounded wait, and never while
            # holding the admission lock, so a slow probe cannot stall local
            # admission of another job. Recheck memory afterwards: it may have
            # freed while the probe ran.
            if next_yield_check is not None and time.monotonic() >= next_yield_check:
                other = other_ready_local_host(edition, command, timeout=YIELD_PROBE_SECONDS)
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
    """Record the outcome in the run directory and pass it to the command in
    $FES_QUARTUS_NOTIFY (run by the shell, summary as JSON on stdin), if set.
    Neither can fail the job."""
    text = json.dumps(summary, indent=2) + "\n"
    run_dir = os.environ.get("FES_QUARTUS_RUN_DIR")
    if run_dir:
        _best_effort_write(Path(run_dir, "result.json"), text)
    hook = os.environ.get(NOTIFY_ENV)
    if hook:
        try:
            subprocess.run(["sh", "-c", hook], input=text, text=True, timeout=60, check=False)
        except (OSError, subprocess.SubprocessError) as error:
            print(f"quartus_jobs: notify hook failed: {error}", file=sys.stderr, flush=True)


_FINAL_BITSTREAM_SUFFIXES = {".rbf", ".sof", ".pof", ".jic", ".svf"}
_FINAL_PACKAGE_SUFFIXES = {".fcore"}
_PRESERVED_SUFFIXES = _FINAL_BITSTREAM_SUFFIXES | _FINAL_PACKAGE_SUFFIXES | {".log", ".rpt", ".summary"}
_PRESERVED_BUILD_EVIDENCE_NAMES = frozenset({
    "manifest.toml",
    "build-summary.json",
    "build-inputs.json",
    "signoff-timing.json",
    "rom-map.json",
    "execution.json",
})
_PRESERVED_BUILD_EVIDENCE_SUFFIXES = (".build-inputs.json",)


def _is_preserved_artifact(path: Path, *, source_tree: Path | None = None,
                           run_dir: Path | None = None) -> bool:
    """Whether slimming keeps this file (bitstreams, packages, reports, build evidence).

    When rescuing from ``src/``, evidence filenames are only kept inside a
    ``build/`` directory so tracked source files are never copied into
    ``artifacts/src/``. When cleaning ``run_dir``, evidence filenames are kept
    only under ``artifacts/`` (rescued from ``src/``) or ``out/`` so staging
    directories such as ``result/package-out/`` are still removed.
    """
    if path.suffix.lower() in _PRESERVED_SUFFIXES:
        return True
    name = path.name.lower()
    if name not in _PRESERVED_BUILD_EVIDENCE_NAMES and not name.endswith(_PRESERVED_BUILD_EVIDENCE_SUFFIXES):
        return False
    if source_tree is not None:
        return "build" in path.relative_to(source_tree).parts
    if run_dir is not None:
        parts = path.relative_to(run_dir).parts
        return bool(parts) and parts[0] in {"artifacts", "out"}
    return True


def _pid_is_live(pid: int, start: str) -> bool | None:
    """True for the recorded process, False when it is gone/reused, None if unknown."""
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
    """Return live, idle, or unknown. A missing/malformed record fails closed."""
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


def _leases_clear() -> bool:
    """Probe every configured slot without waiting; errors fail closed."""
    paths = sorted(set(quartus_tools.lease_pool("pro") + quartus_tools.lease_pool("lite")))
    descriptors: list[int] = []
    try:
        for path in paths:
            try:
                fd = os.open(path, os.O_RDONLY)
            except FileNotFoundError:
                # Lease takers create their own lock files. A read-only probe
                # must not create one just to discover that it is absent.
                continue
            descriptors.append(fd)
            try:
                fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError:
                return False
        return True
    finally:
        for fd in descriptors:
            try:
                fcntl.flock(fd, fcntl.LOCK_UN)
            finally:
                os.close(fd)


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
        # A run must be a real direct child. Never traverse a run-root symlink.
        if candidate.is_symlink() or not candidate.is_dir():
            continue
        resolved = candidate.resolve(strict=True)
        if resolved.parent != root:
            raise ValueError(f"refusing run path outside runs root: {candidate}")
        dirs.append(candidate)
    return root, dirs


def _make_writable(path: Path) -> None:
    """Add owner write. Symlinks are left alone so chmod never follows them."""
    try:
        mode = path.lstat().st_mode
        if stat.S_ISLNK(mode):
            return
        if not mode & 0o200:
            path.chmod(mode | 0o200)
    except FileNotFoundError:
        pass


def _make_tree_writable(root: Path, *, preserve: Path | None = None) -> None:
    """Add owner write to root and every real file and directory under it.

    Unlink needs write on the parent directory. Sealed package-out trees are
    mode 0555, so each directory is made writable before its children are
    listed. Symlinks are not followed. ``preserve`` (a run's package/) is
    neither chmod'd nor entered.
    """
    pending = [root]
    while pending:
        current = pending.pop()
        if preserve is not None and (current == preserve or preserve in current.parents):
            continue
        try:
            info = current.lstat()
        except FileNotFoundError:
            continue
        if stat.S_ISLNK(info.st_mode):
            continue
        _make_writable(current)
        if not stat.S_ISDIR(info.st_mode):
            continue
        if preserve is not None and current == preserve:
            continue
        try:
            children = list(current.iterdir())
        except FileNotFoundError:
            continue
        for child in children:
            if preserve is not None and child == preserve:
                continue
            pending.append(child)


def _rmtree(path: Path) -> None:
    """Remove a tree, adding owner write on a directory that refuses the unlink."""
    def onerror(fn, failed, _exc):
        target = Path(failed)
        _make_writable(target)
        if target.parent != target:
            _make_writable(target.parent)
        fn(failed)

    shutil.rmtree(path, onerror=onerror)


def _mkdir_beneath(root: Path, directory: Path) -> None:
    """Create a directory path without traversing any existing symlink."""
    relative = directory.relative_to(root)
    current = root
    for part in relative.parts:
        current = current / part
        if current.is_symlink():
            current.unlink()
        if current.exists():
            if not current.is_dir():
                current.unlink()
                current.mkdir()
        else:
            current.mkdir()


def _slim_run(run_dir: Path) -> int:
    """Remove intermediates while retaining package outputs and useful evidence."""
    removed = 0
    package_tree = run_dir / "package"
    source_tree = run_dir / "src"
    # package/ stays mode 0555. Everything else must be owner-writable before
    # an unlink, including result/package-out/<hash>/.
    _make_tree_writable(run_dir, preserve=package_tree if package_tree.is_dir() else None)
    if not source_tree.is_symlink() and source_tree.is_dir():
        # A remote run's src/ is a full worktree. Preserve useful outputs under
        # artifacts/src/ before dropping that checkout wholesale.
        for current, dirs, files in os.walk(source_tree, followlinks=False):
            here = Path(current)
            _make_writable(here)
            for name in list(dirs):
                link = here / name
                if link.is_symlink():
                    link.unlink(missing_ok=True)
                    dirs.remove(name)
                    removed += 1
            for name in files:
                original = here / name
                if original.is_symlink() or not _is_preserved_artifact(original, source_tree=source_tree):
                    continue
                relative = original.relative_to(source_tree)
                destination = run_dir / "artifacts" / "src" / relative
                _mkdir_beneath(run_dir, destination.parent)
                if destination.is_symlink():
                    destination.unlink()
                shutil.move(str(original), str(destination))
        _rmtree(source_tree)
        removed += 1
    for current, dirs, files in os.walk(run_dir, topdown=False, followlinks=False):
        here = Path(current)
        if here == package_tree or package_tree in here.parents:
            continue
        # Unlink checks the directory, not the file. Mode 0555 parents fail
        # here even after the file itself was chmod'd.
        _make_writable(here)
        for name in files:
            path = here / name
            if (path == run_dir / "result.json" or path == run_dir / "run.pid"
                    or _is_preserved_artifact(path, run_dir=run_dir)):
                continue
            # A symlink is unlinked as a link and is never followed.
            try:
                _make_writable(path)
                path.unlink()
                removed += 1
            except FileNotFoundError:
                pass
        for name in dirs:
            path = here / name
            if path == package_tree or package_tree in path.parents:
                continue
            if path.is_symlink():
                path.unlink(missing_ok=True)
                removed += 1
                continue
            try:
                path.rmdir()
                removed += 1
            except OSError:
                pass
    return removed


def _remove_run(run_dir: Path, runs_root: Path) -> None:
    resolved = run_dir.resolve(strict=True)
    if resolved.parent != runs_root or run_dir.is_symlink():
        raise ValueError(f"refusing path outside runs root: {run_dir}")
    _make_tree_writable(run_dir)
    _rmtree(run_dir)


def _recorded_pid(run_dir: Path) -> tuple[int, str] | None:
    try:
        record = (run_dir / "run.pid").read_text(encoding="ascii").strip()
    except OSError:
        return None
    parts = record.split()
    if len(parts) != 2 or not parts[0].isdigit() or not parts[1].isdigit():
        return None
    return int(parts[0]), parts[1]


def _holder_pid_start(slot: str) -> tuple[int, str] | None:
    try:
        data = json.loads(_holder_metadata_path(slot).read_text(encoding="utf-8"))
    except (OSError, UnicodeDecodeError, json.JSONDecodeError):
        return None
    if not isinstance(data, dict):
        return None
    pid = data.get("pid")
    start = data.get("start_time")
    if isinstance(pid, bool) or not isinstance(pid, int):
        return None
    if not isinstance(start, str) or not start.isdigit():
        return None
    return pid, start


def _proc_cwd(pid: int) -> Path | None:
    try:
        return Path(os.readlink(f"/proc/{pid}/cwd"))
    except OSError:
        return None


def _environ_value(pid: int, key: str) -> str | None:
    try:
        raw = Path(f"/proc/{pid}/environ").read_bytes()
    except OSError:
        return None
    prefix = f"{key}=".encode()
    for item in raw.split(b"\0"):
        if item.startswith(prefix):
            return item[len(prefix):].decode(errors="surrogateescape")
    return None


def _path_is_inside(tree: Path, live: Path) -> bool:
    """True when live is tree or a path inside it.

    A process whose working directory is an ancestor, including ``/``, does
    not count: that would skip every candidate. Unresolvable paths fail closed.
    """
    try:
        root = tree.resolve()
        child = live.resolve()
    except OSError:
        return True
    return child == root or root in child.parents


def _process_uses_tree(pid: int, root: Path) -> bool:
    cwd = _proc_cwd(pid)
    if cwd is not None and _path_is_inside(root, cwd):
        return True
    named = _environ_value(pid, "FES_QUARTUS_RUN_DIR")
    return bool(named) and _path_is_inside(root, Path(named))


def _run_holds_lease(run_dir: Path) -> bool | None:
    """Whether this run holds a Quartus slot.

    False when it does not, including when another slot is held. None when
    the slot list or lock table cannot be read. A child that inherited the
    lease still counts when the slot's holder record matches run.pid, or when
    that process's cwd or FES_QUARTUS_RUN_DIR is inside this run.
    """
    own = _recorded_pid(run_dir)
    try:
        slots = tuple(dict.fromkeys(
            quartus_tools.lease_pool("pro") + quartus_tools.lease_pool("lite")))
    except Exception:
        return None
    try:
        with open("/proc/locks", encoding="ascii", errors="replace"):
            pass
    except OSError:
        return None
    try:
        run_resolved = run_dir.resolve()
    except OSError:
        return None
    for slot in slots:
        try:
            holders = quartus_tools.flock_holders(slot)
        except Exception:
            return None
        if not holders:
            continue
        if own is not None and _holder_pid_start(slot) == own:
            return True
        if own is not None and own[0] in holders:
            return True
        for pid in holders:
            if _process_uses_tree(pid, run_resolved):
                return True
    return False


def _log_prune_skip(path: Path | str, reason: str) -> dict:
    print(f"quartus_jobs: prune skipped {path}: {reason}", file=sys.stderr, flush=True)
    return {"path": str(path), "action": "skip", "reason": reason}


@dataclass(frozen=True)
class ExtraRoot:
    """One configured ad-hoc build root. ``apply`` false reports deletes only."""
    pattern: str
    max_age: float | None
    apply: bool


_GLOB_CHARS = set("*?[")


def _has_glob(pattern: str) -> bool:
    return any(char in pattern for char in _GLOB_CHARS)


def _glob_anchor(pattern: str) -> Path:
    kept = []
    for part in Path(pattern).parts:
        if _has_glob(part):
            break
        kept.append(part)
    anchor = Path(*kept) if kept else Path("/")
    if len(anchor.parts) < 3:
        raise ValueError(f"extra root glob is too broad: {pattern}")
    return anchor


def _newest_mtime(root: Path) -> float | None:
    """Newest mtime under root, not following symlinks. None if any stat fails."""
    latest: float | None = None
    pending = [root]
    while pending:
        current = pending.pop()
        try:
            info = current.lstat()
        except OSError:
            return None
        latest = info.st_mtime if latest is None else max(latest, info.st_mtime)
        if stat.S_ISLNK(info.st_mode) or not stat.S_ISDIR(info.st_mode):
            continue
        try:
            pending.extend(current.iterdir())
        except OSError:
            return None
    return latest


def _discover_live_paths() -> tuple[set[Path], bool] | None:
    """Cwd, open files and FES_QUARTUS_RUN_DIR of every readable process.

    The bool is False when a lease holder could not be tied to a path.
    None when /proc itself cannot be listed.
    """
    try:
        entries = [entry for entry in os.listdir("/proc") if entry.isdigit()]
    except OSError:
        return None
    paths: set[Path] = set()
    seen: set[int] = set()
    for entry in entries:
        pid = int(entry)
        cwd = _proc_cwd(pid)
        named = _environ_value(pid, "FES_QUARTUS_RUN_DIR")
        opened = run_owner.process_open_paths(pid)
        if cwd is not None:
            paths.add(cwd)
            seen.add(pid)
        if named:
            paths.add(Path(named))
            seen.add(pid)
        if opened:
            paths.update(opened)
            seen.add(pid)
    try:
        slots = tuple(dict.fromkeys(
            quartus_tools.lease_pool("pro") + quartus_tools.lease_pool("lite")))
        with open("/proc/locks", encoding="ascii", errors="replace"):
            pass
    except Exception:
        return paths, False
    for slot in slots:
        for pid in quartus_tools.flock_holders(slot):
            if pid in seen:
                continue
            if _proc_cwd(pid) is None and _environ_value(pid, "FES_QUARTUS_RUN_DIR") is None:
                return paths, False
    return paths, True


def _extra_candidates(spec: ExtraRoot) -> list[tuple[Path, Path, bool]]:
    """(candidate, anchor, direct_child) triples. A missing root is empty."""
    if _has_glob(spec.pattern):
        anchor = _glob_anchor(spec.pattern)
        if not anchor.is_dir() or anchor.is_symlink():
            return []
        found = []
        for match in glob.glob(spec.pattern):
            path = Path(match)
            try:
                if path.is_symlink() or not path.is_dir():
                    continue
            except OSError:
                continue
            found.append((path, anchor, False))
        return found
    root = Path(spec.pattern)
    try:
        if root.is_symlink() or not root.is_dir():
            return []
        children = list(root.iterdir())
    except OSError:
        return []
    found = []
    for child in children:
        try:
            if child.is_symlink() or not child.is_dir():
                continue
        except OSError:
            continue
        found.append((child, root, True))
    return found


def _remove_tree(path: Path, anchor: Path, *, direct_child: bool) -> None:
    if path.is_symlink():
        raise ValueError(f"refusing to delete a symlink: {path}")
    resolved = path.resolve(strict=True)
    anchor_resolved = anchor.resolve(strict=True)
    if resolved == anchor_resolved or anchor_resolved not in resolved.parents:
        raise ValueError(f"refusing path outside {anchor}: {path}")
    if direct_child and resolved.parent != anchor_resolved:
        raise ValueError(f"refusing path outside {anchor}: {path}")
    if len(resolved.parts) < 4:
        raise ValueError(f"refusing to delete {resolved}")
    _make_tree_writable(resolved)
    _rmtree(resolved)


def _inside(path: Path, root: Path) -> bool:
    try:
        path.resolve().relative_to(root.resolve())
    except (OSError, ValueError):
        return False
    return True


def _prune_extra_roots(specs: tuple[ExtraRoot, ...], *, runs_root: Path, now: float,
                       dry_run: bool, pid_check, live_paths: set[Path] | None,
                       owner_max_age: float | None = PRUNE_OWNER_MAX_AGE_SECONDS,
                       protected: set[Path] | None = None) -> list[dict]:
    """Age configured build directories. One failure is logged and skipped."""
    if not specs:
        return []
    if live_paths is None:
        discovered = _discover_live_paths()
        if discovered is None:
            return [_log_prune_skip(spec.pattern, "could not list live processes") for spec in specs]
        live_paths, known = discovered
    else:
        known = True
    report: list[dict] = []
    for spec in specs:
        try:
            candidates = _extra_candidates(spec)
        except Exception as error:
            report.append(_log_prune_skip(spec.pattern, f"{type(error).__name__}: {error}"))
            continue
        for path, anchor, direct_child in sorted(candidates, key=lambda item: str(item[0])):
            if _inside(path, runs_root):
                report.append({"path": str(path), "action": "skip", "reason": "inside runs root"})
                continue
            if not known:
                report.append(_log_prune_skip(path, "live process or lease could not be checked"))
                continue
            blocked = None
            for busy in live_paths:
                if _path_is_inside(path, busy):
                    blocked = f"live path {busy}"
                    break
            if blocked is None:
                pid_file = path / "run.pid"
                try:
                    if pid_file.is_file() and not pid_file.is_symlink():
                        state = _run_pid_state(path, pid_check)
                        if state != "idle":
                            blocked = f"run pid {state}"
                except OSError as error:
                    blocked = f"run pid unreadable: {error}"
            if blocked is not None:
                report.append({"path": str(path), "action": "skip", "reason": blocked})
                continue
            if protected:
                try:
                    resolved = path.resolve()
                except OSError:
                    report.append(_log_prune_skip(path, "path unreadable"))
                    continue
                if resolved in protected or any(resolved == item or item in resolved.parents
                                                or resolved in item.parents for item in protected):
                    report.append({"path": str(path), "action": "skip",
                                   "reason": "referenced by a retained or baseline path"})
                    continue
            owner = run_owner.read_owner(path)
            if isinstance(owner, str):
                report.append({"path": str(path), "action": "skip", "reason": owner})
                continue
            stamp = _newest_mtime(path)
            if stamp is None:
                report.append(_log_prune_skip(path, "age unknown"))
                continue
            if owner is not None:
                decision = run_owner.owner_decision(
                    owner, finished_at=stamp, now=now, owner_max_age=owner_max_age)
                if decision.keep:
                    report.append({"path": str(path), "action": "skip", "reason": decision.reason})
                    continue
            elif spec.max_age is None:
                report.append({"path": str(path), "action": "skip", "reason": "no age cap"})
                continue
            elif now - stamp <= spec.max_age:
                continue
            size = run_owner.tree_bytes(path)
            if dry_run or not spec.apply:
                report.append({"path": str(path), "action": "would-delete", "bytes": size})
                continue
            try:
                _remove_tree(path, anchor, direct_child=direct_child)
            except Exception as error:
                report.append(_log_prune_skip(path, f"{type(error).__name__}: {error}"))
                continue
            report.append({"path": str(path), "action": "delete", "bytes": size})
    return report


def _protect_paths(runs_root: Path, extra: tuple[Path, ...] = ()) -> tuple[Path, ...]:
    roots = list(run_owner.default_protect_roots(runs_root))
    roots.extend(extra)
    roots.extend(run_owner.protect_roots_from_env())
    raw = os.environ.get(PRUNE_PROTECT_ENV, "")
    for item in raw.split(":"):
        text = item.strip()
        if text:
            roots.append(Path(text))
    # Preserve order while dropping duplicates.
    seen: set[str] = set()
    unique: list[Path] = []
    for path in roots:
        key = str(path)
        if key not in seen:
            seen.add(key)
            unique.append(path)
    return tuple(unique)


def prune_runs(runs_root: Path = RUNS_ROOT, *, keep_last: int = PRUNE_KEEP_LAST,
               max_age: float | None = PRUNE_MAX_AGE_SECONDS, dry_run: bool = False,
               slim: bool = False, now: float | None = None, lease_check=_run_holds_lease,
               pid_check=_pid_is_live, handover_age: float = PRUNE_HANDOVER_SECONDS,
               extra_roots: tuple[ExtraRoot, ...] = (),
               live_paths: set[Path] | None = None,
               owner_max_age: float | None = PRUNE_OWNER_MAX_AGE_SECONDS,
               protect_roots: tuple[Path, ...] | None = None) -> dict:
    """Prune completed run directories.

    Unowned finished runs are kept when they are among the newest keep_last
    or younger than max_age. An OWNER file with a future expires: keeps the
    run past those limits. An OWNER file with no expires: is kept until
    owner_max_age and listed in owner_without_expiry. A run that finished
    less than handover_age seconds ago is left intact, whatever the retention
    limits, so its caller can still copy the results. A lease held by another
    slot does not stop the pass. A run is skipped when its own PID is live or
    unverifiable, when that run holds a lease, when a live process is using
    it, or when a retained or baseline record names it. A delete or slim that
    fails is logged and that run is skipped. OWNER-kept runs are not slimmed.
    """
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
            skipped.append({"path": str(run_dir), "action": "skip", "reason": f"result stat failed: {error}"})
            continue
        completed.append((run_dir, stamp))
    completed.sort(key=lambda item: (item[1], item[0].name), reverse=True)
    now = time.time() if now is None else now
    newest = {path for path, _ in completed[:keep_last]} if keep_last else set()
    proc_ok = True
    extra_live_paths = live_paths
    if live_paths is None:
        discovered = _discover_live_paths()
        if discovered is None:
            proc_ok = False
            live_paths = set()
            extra_live_paths = None
        else:
            live_paths, live_known = discovered
            extra_live_paths = live_paths if live_known else None
    protect = _protect_paths(root) if protect_roots is None else tuple(protect_roots)
    referenced, protect_error = run_owner.referenced_runs(root, [path for path, _ in completed], protect)
    kept, deleted, slimmed = [], [], []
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
            skipped.append(_log_prune_skip(run_dir, f"lease state unknown: {error}"))
            continue
        if held is None:
            skipped.append({"path": str(run_dir), "action": "skip", "reason": "lease state unknown"})
            continue
        if held:
            skipped.append({"path": str(run_dir), "action": "skip", "reason": "run holds Quartus lease"})
            continue
        if not proc_ok:
            skipped.append({"path": str(run_dir), "action": "skip",
                            "reason": "could not list live processes"})
            continue
        busy = None
        for live in live_paths:
            if _path_is_inside(run_dir, live):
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
        owner_kept = False
        if isinstance(owner, str):
            skipped.append({"path": str(run_dir), "action": "skip", "reason": owner})
            continue
        if owner is not None:
            decision = run_owner.owner_decision(
                owner, finished_at=stamp, now=now, owner_max_age=owner_max_age)
            if decision.missing_expiry:
                owner_without_expiry.append({
                    "path": str(run_dir),
                    "reason": decision.reason,
                    "bytes": run_owner.tree_bytes(run_dir),
                    "expires": owner.expires_raw,
                })
            should_keep = decision.keep
            owner_kept = decision.keep
        else:
            recent = max_age is not None and now - stamp <= max_age
            should_keep = run_dir in newest or recent
        try:
            if should_keep:
                if slim and not owner_kept and not dry_run:
                    count = _slim_run(run_dir)
                    slimmed.append({"path": str(run_dir), "action": "slim", "removed": count})
                elif slim and not owner_kept:
                    slimmed.append({"path": str(run_dir), "action": "would-slim"})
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
            skipped.append(_log_prune_skip(run_dir, f"{type(error).__name__}: {error}"))
    try:
        extra_protected = set()
        for item in referenced:
            extra_protected.add(item)
        extra_report = _prune_extra_roots(
            extra_roots, runs_root=root, now=now, dry_run=dry_run, pid_check=pid_check,
            live_paths=extra_live_paths, owner_max_age=owner_max_age, protected=extra_protected)
    except Exception as error:
        extra_report = [_log_prune_skip(runs_root, f"extra roots: {type(error).__name__}: {error}")]
    extra_bytes = sum(item.get("bytes", 0) for item in extra_report
                      if item.get("action") in {"delete", "would-delete"})
    return {"runs_root": str(root), "keep_last": keep_last, "max_age_seconds": max_age,
            "owner_max_age_seconds": owner_max_age, "dry_run": dry_run, "kept": kept,
            "deleted": deleted, "slimmed": slimmed, "skipped": skipped,
            "extra_roots": extra_report, "owner_without_expiry": owner_without_expiry,
            "deleted_bytes": deleted_bytes + extra_bytes}


def _runs_table() -> tuple[Path | None, dict]:
    """The first existing pool file's [runs] table, or (None, {}) when absent."""
    for candidate in quartus_tools.pool_file_candidates():
        if candidate.is_file():
            data = tomllib.loads(candidate.read_text(encoding="utf-8"))
            options = data.get("runs", {})
            if not isinstance(options, dict):
                raise ValueError(f"{candidate} [runs] must be a table")
            return candidate, options
    return None, {}


def _hours_setting(candidate: Path | None, options: dict, key: str,
                  default_seconds: float | None) -> float | None:
    if key not in options:
        return default_seconds
    age_hours = options[key]
    if age_hours is None:
        return None
    if isinstance(age_hours, bool) or not isinstance(age_hours, (int, float)) or age_hours < 0:
        where = f"{candidate} runs.{key}" if candidate is not None else f"runs.{key}"
        raise ValueError(f"{where} must be non-negative")
    return float(age_hours) * 3600


def _protect_settings() -> tuple[Path, ...]:
    candidate, options = _runs_table()
    raw = options.get("protect", [])
    if raw is None:
        return ()
    if not isinstance(raw, list):
        raise ValueError(f"{candidate} runs.protect must be an array of absolute paths")
    roots: list[Path] = []
    for item in raw:
        if not isinstance(item, str) or not item.startswith("/") or "\x00" in item:
            raise ValueError(f"{candidate} runs.protect entries must be absolute paths")
        if any(part == ".." for part in Path(item).parts):
            raise ValueError(f"{candidate} runs.protect must not contain ..")
        roots.append(Path(item))
    return tuple(roots)


def _prune_settings() -> tuple[bool, int, float | None, float | None]:
    enabled = os.environ.get(PRUNE_ENV, "").strip().lower() not in {"0", "false", "no", "off"}
    keep_last, max_age = PRUNE_KEEP_LAST, PRUNE_MAX_AGE_SECONDS
    owner_max_age = PRUNE_OWNER_MAX_AGE_SECONDS
    # Existing host pool TOML can add a [runs] section without changing pool semantics.
    candidate, options = _runs_table()
    if candidate is not None:
        keep_last = options.get("keep_last", keep_last)
        age_hours = options.get("max_age_hours", max_age / 3600 if max_age is not None else None)
        if isinstance(keep_last, bool) or not isinstance(keep_last, int) or keep_last < 0:
            raise ValueError(f"{candidate} runs.keep_last must be a non-negative integer")
        if age_hours is not None and (isinstance(age_hours, bool) or not isinstance(age_hours, (int, float))
                                      or age_hours < 0):
            raise ValueError(f"{candidate} runs.max_age_hours must be non-negative")
        max_age = None if age_hours is None else float(age_hours) * 3600
        owner_max_age = _hours_setting(candidate, options, "owner_max_age_hours", owner_max_age)
        auto_prune = options.get("auto_prune", enabled)
        if not isinstance(auto_prune, bool):
            raise ValueError(f"{candidate} runs.auto_prune must be a boolean")
        enabled = auto_prune
    if PRUNE_KEEP_LAST_ENV in os.environ:
        keep_last = int(os.environ[PRUNE_KEEP_LAST_ENV])
    if PRUNE_MAX_AGE_ENV in os.environ:
        max_age = parse_age(os.environ[PRUNE_MAX_AGE_ENV])
    if PRUNE_OWNER_MAX_AGE_ENV in os.environ:
        owner_max_age = parse_age(os.environ[PRUNE_OWNER_MAX_AGE_ENV])
    if PRUNE_ENV in os.environ:
        enabled = os.environ[PRUNE_ENV].strip().lower() in {"1", "true", "yes", "on"}
    return bool(enabled), keep_last, max_age, owner_max_age


def _extra_root_settings(default_max_age: float | None) -> tuple[ExtraRoot, ...]:
    """Ad-hoc build roots from [runs]. Dry-run unless extra_roots_apply is true.

    A path with no glob is a directory whose child directories are aged.
    A glob selects the directories that are aged. The age is
    extra_root_max_age_hours, or the runs age when that key is omitted.
    """
    candidate, options = _runs_table()
    if candidate is None:
        return ()
    raw = options.get("extra_roots", [])
    if raw is None:
        return ()
    if not isinstance(raw, list):
        raise ValueError(f"{candidate} runs.extra_roots must be an array of absolute paths")
    apply = options.get("extra_roots_apply", False)
    if not isinstance(apply, bool):
        raise ValueError(f"{candidate} runs.extra_roots_apply must be a boolean")
    if "extra_root_max_age_hours" in options:
        age_hours = options["extra_root_max_age_hours"]
        if age_hours is None:
            max_age = None
        elif isinstance(age_hours, bool) or not isinstance(age_hours, (int, float)) or age_hours < 0:
            raise ValueError(f"{candidate} runs.extra_root_max_age_hours must be non-negative")
        else:
            max_age = float(age_hours) * 3600
    else:
        max_age = default_max_age
    roots: list[ExtraRoot] = []
    for item in raw:
        if not isinstance(item, str) or not item.startswith("/") or "\x00" in item:
            raise ValueError(f"{candidate} runs.extra_roots entries must be absolute paths")
        if any(part == ".." for part in Path(item).parts):
            raise ValueError(f"{candidate} runs.extra_roots must not contain ..")
        roots.append(ExtraRoot(item, max_age, apply))
    return tuple(roots)


def parse_age(value: str) -> float | None:
    text = value.strip().lower()
    if text in {"none", "off", "disabled"}:
        return None
    match = re.fullmatch(r"(\d+(?:\.\d+)?)([smhd]?)", text)
    if not match:
        raise ValueError(f"invalid max age {value!r}; use a number with s, m, h, or d")
    amount = float(match.group(1))
    return amount * {"": 3600, "s": 1, "m": 60, "h": 3600, "d": 86400}[match.group(2)]


def auto_prune_best_effort() -> None:
    """Automatic cleanup is advisory: never change the job's exit status."""
    try:
        enabled, keep_last, max_age, owner_max_age = _prune_settings()
        if not enabled:
            return
        # This wrapper has finished the build and reaped every child. Mark the
        # run complete before pruning so its own still-live CLI PID is harmless.
        run_dir = os.environ.get("FES_QUARTUS_RUN_DIR")
        if run_dir:
            _best_effort_write(Path(run_dir, "run.pid"), "finished\n")
        runs_root = Path(os.environ.get("FES_QUARTUS_RUNS_ROOT", RUNS_ROOT))
        try:
            extra = _extra_root_settings(max_age)
        except Exception as error:
            print(f"quartus_jobs: extra-root config ignored: {error}", file=sys.stderr, flush=True)
            extra = ()
        try:
            protect = _protect_settings()
        except Exception as error:
            print(f"quartus_jobs: protect config ignored: {error}", file=sys.stderr, flush=True)
            protect = ()
        # This run, and any other that has just finished, is still inside the
        # hand-over window. A later pass slims it.
        result = prune_runs(runs_root, keep_last=keep_last, max_age=max_age, slim=True,
                            extra_roots=extra, owner_max_age=owner_max_age,
                            protect_roots=_protect_paths(runs_root, protect))
        extra_removed = sum(1 for item in result["extra_roots"] if item["action"] == "delete")
        message = (f"quartus_jobs: automatic prune: {len(result['deleted'])} removed, "
                   f"{len(result['slimmed'])} kept run(s) slimmed, "
                   f"{run_owner.format_bytes(result['deleted_bytes'])}")
        if extra:
            message += f", {extra_removed} extra removed"
        print(message, file=sys.stderr, flush=True)
    except Exception as error:
        print(f"quartus_jobs: automatic prune failed (job result unchanged): {error}",
              file=sys.stderr, flush=True)


def run(edition: str, label: str, command: list[str], sample_seconds: float = 5.0,
        cap_seconds: float = DEFAULT_CAP_MINUTES * 60, deadline_epoch: float | None = None,
        stay: bool = False, yield_after_seconds: float | None = None,
        allow_yield: bool = False) -> int:
    """_run, with a notification of how it ended: finished, failed, refused,
    capped, other-host-ready, or a wrapper error."""
    peak = quartus_tools.peak_rss_gib(edition)
    workload = _classify(
        command, quartus_tools.edition_class(edition), peak, repo=REPO)
    base = {"host": local_host(), "edition": edition, "label": label, "command": command,
            "workload": workload, "reserved_peak_gib": workload["reserved_peak_gib"],
            "finished_utc": None}
    run_dir = os.environ.get("FES_QUARTUS_RUN_DIR")
    if run_dir:
        # So a dispatcher can stop exactly this wrapper (and through it the job).
        _best_effort_write(Path(run_dir, "run.pid"), f"{os.getpid()} {_start_time(os.getpid())}\n")
    if deadline_epoch is not None:
        # An absolute deadline from a dispatcher: setup already used some.
        cap_seconds = min(cap_seconds, deadline_epoch - time.time())
        if cap_seconds <= 0:
            clear_own_dispatch_claim()
            notify(dict(base, finished_utc=datetime.now(timezone.utc).isoformat(), status="capped", exit=124))
            return 124
    try:
        outcome: dict = {}
        code = _run(edition, label, command, sample_seconds, cap_seconds, outcome,
                    stay=stay, yield_after_seconds=yield_after_seconds,
                    deadline_epoch=deadline_epoch, allow_yield=allow_yield)
    except BaseException as error:
        clear_own_dispatch_claim()
        notify(dict(base, finished_utc=datetime.now(timezone.utc).isoformat(), status="wrapper-error",
                    error=f"{type(error).__name__}: {error}"))
        raise
    else:
        clear_own_dispatch_claim()
    # Cancelled only when this wrapper relayed a cancellation; a job that
    # crashed (139) or chose a high exit code failed. Exit 76 started nothing:
    # another local host was ready, and this is not a failed build.
    status = "cancelled" if outcome.get("cancelled") else \
        {0: "finished", 75: "refused", 124: "capped", OTHER_HOST_EXIT: "other-host-ready"}.get(code, "failed")
    if "workload" in outcome:
        base["workload"] = outcome["workload"]
        base["reserved_peak_gib"] = outcome.get("reserved_peak_gib", base["reserved_peak_gib"])
    if outcome.get("other_host"):
        base["other_host"] = outcome["other_host"]
    notify(dict(base, finished_utc=datetime.now(timezone.utc).isoformat(), status=status, exit=code))
    return code


def job_environment(edition: str) -> dict:
    """Environment of a leased job. Pro exports the Platform Designer heap cap
    so a shell script's quartus_ipgenerate inherits it. Lite is unchanged."""
    if edition == "pro":
        return qsys_java.capped_environment()
    return dict(os.environ)


def _run(edition: str, label: str, command: list[str], sample_seconds: float,
         cap_seconds: float, outcome: dict | None = None, *,
         stay: bool = False, yield_after_seconds: float | None = None,
         deadline_epoch: float | None = None, allow_yield: bool = False) -> int:
    """COMMAND under a slot of this host's pool.

    The slot is released only when every process of the job has exited,
    including any it left running in the background. A termination signal is
    passed to every process of the job. After cap_seconds the job is sent
    SIGTERM, then SIGKILL after a grace, and run returns 124."""
    if not command:
        raise SystemExit("run needs a command after --")
    if not math.isfinite(cap_seconds) or cap_seconds <= 0:
        raise SystemExit(f"the time cap must be finite and positive, not {cap_seconds}")
    run_dir = os.environ.get("FES_QUARTUS_RUN_DIR")
    workload = _classify(
        command, quartus_tools.edition_class(edition),
        quartus_tools.peak_rss_gib(edition), repo=REPO)
    # admit() writes this stage onto the lease. The same dict is what the
    # sample loop advances when IP generation finishes.
    if (quartus_tools.edition_class(edition) == "pro"
            and workload["class"] == quartus_workloads.FULL_CLASS):
        workload["stage"] = PRO_STAGE_IPGEN
    for place in {Path.cwd(), *([Path(run_dir)] if run_dir else [])}:
        free = shutil.disk_usage(place).free / 1024 ** 3
        if free < MIN_FREE_GIB:
            print(f"quartus_jobs: refusing: {place} has {free:.1f} GiB free, under {MIN_FREE_GIB} GiB",
                  file=sys.stderr, flush=True)
            clear_own_dispatch_claim()
            return 75
    token = f"{os.getpid()}-{time.monotonic_ns()}"
    # The cap runs from the start: waiting for a slot and for memory count
    # against it, and a signal in either wait ends the run as a notified
    # cancellation rather than by default death.
    started = time.monotonic()
    deadline = started + cap_seconds
    # Older remotes set --deadline-epoch and do not know --allow-yield, so
    # that flag still means "keep waiting" unless --allow-yield is also set.
    # --stay is the explicit opt-out for a job that must keep waiting here.
    yield_after = None if stay or (deadline_epoch is not None and not allow_yield) else \
        resolved_yield_after_seconds(yield_after_seconds)
    next_slot_yield = None if yield_after is None else time.monotonic() + yield_after

    def cancel(number, _frame):
        raise Cancelled(number)

    def on_slot_wait():
        nonlocal next_slot_yield
        if next_slot_yield is None or time.monotonic() < next_slot_yield:
            return None
        other = other_ready_local_host(edition, command, timeout=YIELD_PROBE_SECONDS)
        next_slot_yield = time.monotonic() + REPROBE_SECONDS
        return other

    with contextlib.ExitStack() as stack:
        waiting = {sig: signal.signal(sig, cancel) for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP)}
        try:
            slot = None
            while slot is None:
                # Short waits so a slot waiter can yield without changing the
                # lease helper. A free slot is taken on the first round.
                slice_deadline = deadline if yield_after is None else min(deadline, time.monotonic() + 2.0)
                try:
                    slot = stack.enter_context(quartus_tools.quartus_lease(
                        edition, label=label or Path(command[0]).name, deadline=slice_deadline))
                except quartus_tools.QuartusLeaseTimeout:
                    if time.monotonic() >= deadline:
                        raise
                    other = on_slot_wait()
                    if other:
                        clear_own_dispatch_claim()
                        print(f"quartus_jobs: waited for a slot on {local_host()}; {other} is ready. "
                              "Nothing was started. Resubmit with "
                              f"python3 scripts/quartus_jobs.py remote --edition {edition} --host {other} -- ... "
                              "(or remote --host auto). If this job must stay here, rerun with --stay.",
                              file=sys.stderr, flush=True)
                        if outcome is not None:
                            outcome["other_host"] = other
                        return OTHER_HOST_EXIT
            clear_own_dispatch_claim()
            admitted = admit(edition, slot, deadline, command, yield_after=yield_after)
        except quartus_tools.QuartusLeaseTimeout:
            clear_own_dispatch_claim()
            print(f"quartus_jobs: time cap of {cap_seconds / 60:g} min reached waiting for a slot; "
                  "nothing was started", file=sys.stderr, flush=True)
            return 124
        except Cancelled as cancelled:
            clear_own_dispatch_claim()
            print(f"quartus_jobs: cancelled by {cancelled} before the job started; nothing was started",
                  file=sys.stderr, flush=True)
            if outcome is not None:
                outcome["cancelled"] = True
            return 128 + cancelled.number
        finally:
            for sig, handler in waiting.items():
                signal.signal(sig, handler)
        if isinstance(admitted, str):
            print(f"quartus_jobs: waited for memory on {local_host()}; {admitted} is ready. "
                  "Nothing was started and the slot is released. Resubmit with "
                  f"python3 scripts/quartus_jobs.py remote --edition {edition} --host {admitted} -- ... "
                  "(or remote --host auto). If this job must stay here, rerun with --stay.",
                  file=sys.stderr, flush=True)
            if outcome is not None:
                outcome["other_host"] = admitted
            return OTHER_HOST_EXIT
        if not admitted:
            print(f"quartus_jobs: time cap of {cap_seconds / 60:g} min reached waiting for memory; "
                  "nothing was started", file=sys.stderr, flush=True)
            clear_own_dispatch_claim()
            return 124
        holder_start = _start_time(os.getpid())
        stack.callback(_remove_holder_metadata, slot, os.getpid(), holder_start)
        was_subreaper = _set_subreaper(True)
        before = _children_of_self()
        pending_signal: list[int] = []
        cancelled_at: list[float] = []
        process = None

        def scan():
            # The launcher's pid is followed only while it is the launcher:
            # once it has exited its number may name an unrelated process.
            # What it left behind was adopted here (subreaper) or is tagged.
            if process is None:
                return {}
            return job_processes(token, process.pid if process.returncode is None else None, before)

        def relay(number, _frame):
            pending_signal.append(number)
            cancelled_at.append(time.monotonic())
            if process is not None:
                _signal_all([*_launcher(process), *scan()], number)

        # The relay is in place before the job exists: a signal in between is
        # recorded and passed on as soon as there is a job to pass it to, so
        # the wrapper can never die and release the slot over a live job.
        previous = {sig: signal.signal(sig, relay) for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP)}
        peak, stage_rss, stage_seen = 0, 0, None
        code, capped, killed_at = None, False, None
        beat = time.monotonic()
        flow = _FlowCursor(time.time())

        def note_stage(live_pids) -> None:
            # Fit begins only once ipgenerate is gone and a later module is
            # visible (process tree or flow log). A following ipgenerate
            # returns the booking to the ipgen peak on the next sample.
            if workload.get("stage") not in (PRO_STAGE_IPGEN, PRO_STAGE_FIT):
                return
            tools = {_tool_name(pid) for pid in live_pids}
            desired = _desired_pro_stage(
                workload.get("stage"), tools, flow.past_ipgen(_flow_log_paths(live_pids, run_dir)))
            if not desired or desired == workload.get("stage"):
                return
            workload["stage"] = desired
            _set_holder_stage(slot, desired)
            booked = (quartus_tools.fit_peak_gib(edition) if desired == PRO_STAGE_FIT
                      else quartus_tools.peak_rss_gib(edition))
            print(f"quartus_jobs: pro stage {desired}, booking {booked:g} GiB",
                  file=sys.stderr, flush=True)

        try:
            lease_fd = quartus_tools.quartus_lease_fd(edition)
            process = subprocess.Popen(command, start_new_session=True, pass_fds=(lease_fd,),
                                       env=dict(job_environment(edition), **{JOB_TOKEN: token}))
            if pending_signal:
                _signal_all([process.pid], pending_signal[0])
            while True:
                live = scan()
                note_stage(live)
                peak, stage_rss, stage_seen = _observe_job_rss(
                    workload, sum(live.values()), reporting_kib=peak, stage_kib=stage_rss,
                    stage_seen=stage_seen, slot=slot, edition=edition)
                if code is None:
                    try:
                        code = process.wait(timeout=sample_seconds)
                    except subprocess.TimeoutExpired:
                        pass
                    live = scan()
                    note_stage(live)
                    peak, stage_rss, stage_seen = _observe_job_rss(
                        workload, sum(live.values()), reporting_kib=peak, stage_kib=stage_rss,
                        stage_seen=stage_seen, slot=slot, edition=edition)
                if code is not None and not live:
                    break
                if code is not None and live and not capped:
                    print(f"quartus_jobs: the command exited; holding the slot for {len(live)} "
                          "process(es) it left running", file=sys.stderr, flush=True)
                now = time.monotonic()
                if now - beat >= HEARTBEAT_SECONDS:
                    beat = now
                    line = (f"quartus_jobs heartbeat: {(now - started) / 60:.1f} min, {len(live)} process(es), "
                            f"{sum(live.values()) / 1024 ** 2:.2f} GiB resident, slot {slot}")
                    print(line, file=sys.stderr, flush=True)
                    if run_dir:
                        _best_effort_write(Path(run_dir, "heartbeat"),
                                           datetime.now(timezone.utc).isoformat() + " " + line + "\n")
                if now >= deadline and not capped:
                    capped, killed_at = True, now
                    print(f"quartus_jobs: time cap of {cap_seconds / 60:g} min reached; stopping the job",
                          file=sys.stderr, flush=True)
                    _signal_all([*_launcher(process), *live], signal.SIGTERM)
                elif cancelled_at and now - cancelled_at[0] >= KILL_GRACE_SECONDS:
                    # A cancellation escalates like the cap: SIGKILL after the grace.
                    _signal_all([*_launcher(process), *live], signal.SIGKILL)
                elif capped and now - killed_at >= KILL_GRACE_SECONDS:
                    _signal_all([*_launcher(process), *live], signal.SIGKILL)
                if code is not None:
                    time.sleep(sample_seconds)
                    _reap_adopted(before | {process.pid})
        except BaseException:
            # Whatever unwound the wrapper (an interrupt, an error of its
            # own), the slot is released below: stop and reap every process
            # of the job first, so nothing of it runs once another job can
            # take the slot.
            _stop_job(process, scan)
            raise
        finally:
            for sig, handler in previous.items():
                signal.signal(sig, handler)
            _reap_adopted(before | ({process.pid} if process is not None else set()))
            _set_subreaper(was_subreaper)
        if code is not None and code < 0:
            code = 128 - code  # killed by a signal, as a shell reports it
        if capped:
            code = 124
        elif pending_signal and code == 0:
            # A cancelled job is never reported as a success, even when its
            # command trapped the signal or had already exited.
            code = 128 + pending_signal[0]
        if pending_signal and outcome is not None:
            outcome["cancelled"] = True
        record = {"host": local_host(), "edition": edition, "slot": slot, "command": command,
                  "workload": workload, "reserved_peak_gib": workload["reserved_peak_gib"],
                  "exit": code, "capped": capped, "cap_seconds": cap_seconds,
                  "peak_rss_kib": peak, "sample_seconds": sample_seconds}
        if outcome is not None:
            outcome["workload"] = workload
            outcome["reserved_peak_gib"] = workload["reserved_peak_gib"]
        print(f"quartus_jobs: peak RSS {peak / 1024 ** 2:.2f} GiB (every process of the job, sampled every "
              f"{sample_seconds:g} s), exit {code}", file=sys.stderr, flush=True)
        if run_dir:
            _best_effort_write(Path(run_dir, "peak-rss.json"), json.dumps(record, indent=2) + "\n")
        return code


def resolve_pushed(revision: str) -> str:
    commit = subprocess.check_output(["git", "-C", str(REPO), "rev-parse", "--verify", revision + "^{commit}"],
                                     text=True).strip()
    # Only origin: that is the remote the build host fetches from.
    remote = subprocess.run(["git", "-C", str(REPO), "branch", "-r", "--contains", commit, "--list", "origin/*"],
                            capture_output=True, text=True)
    if remote.returncode or not remote.stdout.strip():
        raise SystemExit(f"{commit} is on no origin branch; push it to origin first "
                         "(remote runs build pushed commits only)")
    return commit


def remote_script(*, commit: str, host: str, home: str, edition: str, label: str,
                  command: list[str], stamp: str, origin: str,
                  cap_minutes: float = DEFAULT_CAP_MINUTES, deadline_epoch: float | None = None,
                  needs_vendor: str | None = None, allow_yield: bool = False,
                  claim_id: str | None = None) -> tuple[str, str]:
    """The shell program that checks commit out into a new run directory and
    runs command under the lease there, and that directory.

    The checkout is a detached worktree of a blobless mirror this tool owns on
    each host (fetched from origin, so only pushed commits resolve). It is a
    real checkout because producers ask git for their tree and revision. They
    also read origin's URL, at the start and end of a build, and a worktree
    reads it from its mirror's config. So each spelling of origin has its own
    mirror, and nothing rewrites that URL after the clone."""
    tag = re.sub(r"[^A-Za-z0-9_.-]", "-", label or "job")[:40]
    # A random suffix, and a plain mkdir that fails on an existing directory,
    # so every invocation gets a new run directory.
    run_dir = f"{PROJECTS}/runs/{commit[:12]}-{stamp}-{tag}-{os.urandom(3).hex()}"
    tree = f"{run_dir}/src"
    mirror = f"{PROJECTS}/mirror-{hashlib.sha256(origin.encode()).hexdigest()[:16]}.git"
    expand = lambda path: home + path[1:] if path.startswith("~") else path  # noqa: E731
    cache = expand(TOOLCHAIN_CACHES[host])
    inner = [part.replace("{run}", run_dir).replace("{cache}", cache) for part in command]
    q = shlex.quote
    workload = _classify(
        command, quartus_tools.edition_class(edition),
        quartus_tools.peak_rss_gib(edition, host), repo=REPO, revision=commit)
    job = {"commit": commit, "host": host, "edition": edition, "command": inner,
           "workload": workload, "reserved_peak_gib": workload["reserved_peak_gib"]}
    script = "\n".join([
        "set -euo pipefail",
        f"mkdir -p {q(PROJECTS)}/runs",
        # The AGENTS.md disk rule, before anything is written.
        f"free=$(df --output=avail -BG {q(PROJECTS)} | tail -1 | tr -dc 0-9)",
        f'[ "$free" -ge {MIN_FREE_GIB} ] || {{ echo "quartus_jobs: refusing: {PROJECTS} has ${{free}}G free, '
        f'under {MIN_FREE_GIB}G" >&2; exit 75; }}',
        f"mkdir {q(run_dir)}",
        # This shell's pid, which exec keeps for the run wrapper: a cancelling
        # dispatcher stops setup and run alike through it.
        f"echo \"$$ $(cut -d' ' -f22 /proc/$$/stat)\" > {q(run_dir)}/run.pid",
        # A setup step that fails (clone, fetch, worktree, checkout check)
        # still leaves an outcome; exec below replaces the shell, so this
        # never fires once the run wrapper has started.
        f"trap 'rc=$?; [ -e {q(run_dir)}/result.json ] || printf '\\''{{\"status\": \"setup-failed\", "
        f"\"exit\": %d}}\\n'\\'' $rc > {q(run_dir)}/result.json' EXIT",
        # One writer at a time on the mirror: cloning, fetching and adding a
        # worktree all change it.
        f"exec 9>>{q(PROJECTS)}/.mirror.lock",
        # Every setup step is bounded by what is left of the job's cap.
        f"left() {{ echo $(( {int(deadline_epoch) if deadline_epoch else 2 ** 40} - $(date +%s) )); }}",
        'bounded() { s=$(left); [ "$s" -gt 0 ] || { echo "quartus_jobs: time cap reached during setup" >&2; '
        'exit 124; }; timeout "$s" "$@"; }',
        'bounded flock 9',
        f"[ -d {q(mirror)} ] || bounded git clone -q --bare --filter=blob:none {q(origin)} {q(mirror)}",
        f"bounded git -C {q(mirror)} fetch -q origin {q(commit)}",
        f"bounded git -C {q(mirror)} worktree add -q --detach {q(tree)} {q(commit)}",
        "flock -u 9",
        f"cd {q(tree)}/sources/misteross",
        f'test "$(git rev-parse HEAD)" = {q(commit)} && test -z "$(git status --porcelain)"',
        f"export QUARTUS_ROOTDIR={q(expand(QUARTUS_ROOTS[quartus_tools.edition_class(edition)]))}",
        f"export FES_TOOLCHAIN_CACHE_ROOT={q(cache)}",
        *([f"export FES_DE25_VENDOR_ARCHIVE={q(DE25_VENDOR_DIR + '/' + load_de25_vendor_archive()[0])}"]
          if resolve_vendor_need(needs_vendor, command) == _VENDOR_NAME else []),
        f"export FES_QUARTUS_RUN_DIR={q(run_dir)}",
        *[f"export {name}={q(os.environ[name])}" for name in
          (PRUNE_ENV, PRUNE_KEEP_LAST_ENV, PRUNE_MAX_AGE_ENV) if name in os.environ],
        *([f"export FES_GPU_ROUTER={q(os.environ['FES_GPU_ROUTER'].strip())}"]
          if os.environ.get("FES_GPU_ROUTER", "").strip() else []),
        f"printf '%s\\n' {q(json.dumps(job))} > {q(run_dir)}/job.json",
        # Feature-detect flags and the claim env on the checked-out commit.
        # Older heads reject unknown flags, and ignore an unknown env var, so
        # a claim they cannot clear is dropped just before exec.
        *(
            [
                "run_help=$(python3 scripts/quartus_jobs.py run --help 2>&1 || true)",
                "allow_yield_flag=",
                # --allow-yield is the feature bit for this change: older heads
                # list neither that flag nor the claim env in run --help.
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
        f"exec python3 scripts/quartus_jobs.py run --edition {q(edition)} --label {q(tag)} "
        f"--cap-minutes {cap_minutes:g} "
        + (f"--deadline-epoch {deadline_epoch:.0f} " if deadline_epoch else "")
        + (f"--peak-gib {DECLARED_PEAK_GIB} " if DECLARED_PEAK_GIB is not None else "")
        + ("${allow_yield_flag:+ $allow_yield_flag} " if allow_yield else "")
        + "-- "
        f"{shlex.join(inner)} > >(tee {q(run_dir)}/job.log) 2>&1",
    ])
    return script, run_dir


def url_has_credentials(url: str) -> bool:
    """Whether an http(s) origin embeds a user or token. SSH forms
    (git@host:path, ssh://git@host/path) name a login, not a secret."""
    match = re.match(r"https?://([^/]*)@", url)
    return match is not None


def _select_host(edition: str, asked: str, deadline: float, label: str, command: list[str],
                 commit: str, *, allow_burst: bool = False, needs_vendor: str | None = None,
                 needs_toolchain: str | None = None, exclude: frozenset[str] = frozenset(),
                 notify_on_error: bool = True, wait_if_not_ready: bool = True):
    """(host, probes) once a host is ready, or the exit code when the cap ran
    out or no host answered (both notified)."""
    host = asked
    woke: set[str] = set()
    burst_allowed = allow_burst
    needs_de25 = resolve_vendor_need(needs_vendor, command) == _VENDOR_NAME
    requirement = _VENDOR_NAME if needs_de25 else ""
    while True:
        left = max(deadline - time.monotonic(), 1)
        if asked == "auto":
            host, probes, ready = pick(edition, timeout=min(60, left), allow_burst=burst_allowed,
                                        command=command, needs_vendor=requirement, revision=commit,
                                        needs_toolchain=needs_toolchain, exclude=exclude)
            can_wake_for_vendor = (burst_allowed and any(
                bhost not in _VENDOR_BLOCK for bhost in active_burst_hosts()))
            if (needs_de25 and host is None and
                    not any(p.get("vendor_archive_ok") for p in probes) and not can_wake_for_vendor):
                print("quartus_jobs: no build host has the locked DE25 vendor archive; "
                      f"install it at {DE25_VENDOR_DIR} on a local host, or pass --burst with an eligible burst host configured",
                      file=sys.stderr, flush=True)
                return 2
            if not ready and burst_allowed:
                for bhost in active_burst_hosts():
                    if bhost in woke or bhost in exclude or (needs_de25 and bhost in _VENDOR_BLOCK):
                        continue
                    bprobe = next((p for p in probes if p["host"] == bhost), None)
                    if bprobe is not None and "error" not in bprobe:
                        continue
                    woke.add(bhost)
                    if not _wake_burst_host(bhost, deadline):
                        continue
                    if needs_de25:
                        ok, reason = burst_has_de25_vendor(
                            bhost, timeout=min(30, max(deadline - time.monotonic(), 1)))
                        if not ok:
                            if not reason.startswith("could not check "):
                                _VENDOR_BLOCK[bhost] = reason
                            print(f"quartus_jobs: not picking {bhost} for this DE25 producer: {reason}; "
                                  "waiting for an eligible burst host", file=sys.stderr, flush=True)
                            continue
                    refreshed = probe(bhost, edition, timeout=min(30, max(deadline - time.monotonic(), 1)))
                    probes = [p for p in probes if p["host"] != bhost] + [refreshed]
                    refreshed_workload = _workload_for(command, edition, bhost, commit)
                    refreshed["workload"] = refreshed_workload
                    if is_ready(refreshed, edition, refreshed_workload):
                        if resolve_toolchain_need(needs_toolchain):
                            ok, reason = host_has_pc386_toolchain(
                                bhost, commit, timeout=min(60, max(deadline - time.monotonic(), 1)))
                            if not ok:
                                print(f"quartus_jobs: {bhost}: toolchain not ready: {reason}", file=sys.stderr)
                                continue
                        host, ready = bhost, True
                        break
        else:
            if asked in _VENDOR_BLOCK and needs_de25:
                print(f"quartus_jobs: not picking {asked} for this DE25 producer: {_VENDOR_BLOCK[asked]}; "
                      "waiting for an eligible burst host", file=sys.stderr, flush=True)
                asked, burst_allowed = "auto", False
                continue
            probes = [probe(asked, edition, timeout=min(60, left))]
            if "error" in probes[0] and asked in BURST_HOSTS and asked not in woke:
                woke.add(asked)
                if _wake_burst_host(asked, deadline):
                    probes = [probe(asked, edition, timeout=min(30, max(deadline - time.monotonic(), 1)))]
            if asked in BURST_HOSTS and needs_de25:
                if "error" in probes[0]:
                    print(f"quartus_jobs: not picking {asked} for this DE25 producer: {probes[0]['error']}; "
                          "waiting for an eligible burst host", file=sys.stderr, flush=True)
                    asked, burst_allowed = "auto", False
                    continue
                ok, reason = burst_has_de25_vendor(
                    asked, timeout=min(30, max(deadline - time.monotonic(), 1)))
                if not ok:
                    if not reason.startswith("could not check "):
                        _VENDOR_BLOCK[asked] = reason
                    print(f"quartus_jobs: not picking {asked} for this DE25 producer: {reason}; "
                          "waiting for an eligible burst host", file=sys.stderr, flush=True)
                    asked, burst_allowed = "auto", False
                    continue
            if asked in LOCAL_HOSTS and needs_de25:
                ok, reason = burst_has_de25_vendor(
                    asked, timeout=min(30, max(deadline - time.monotonic(), 1)))
                if not ok:
                    print(f"quartus_jobs: refusing {asked} for this DE25 producer: {reason}; "
                          f"the locked archive must be installed at {DE25_VENDOR_DIR}",
                          file=sys.stderr, flush=True)
                    return 2
            ready = is_ready(probes[0], edition,
                             _workload_for(command, edition, probes[0]["host"], commit))
            if ready and resolve_toolchain_need(needs_toolchain):
                ok, reason = host_has_pc386_toolchain(asked, commit, timeout=min(60, left))
                if not ok:
                    print(f"quartus_jobs: {asked}: toolchain not ready: {reason}", file=sys.stderr)
                    return 75
        if asked == "auto" and resolve_toolchain_need(needs_toolchain) and not host:
            print("quartus_jobs: no eligible host has a ready pc386 toolchain", file=sys.stderr)
            return 75
        if all("error" in p for p in probes):
            print("quartus_jobs: no build host answered: " + "; ".join(p["error"] for p in probes),
                  file=sys.stderr, flush=True)
            if notify_on_error:
                notify({"host": None, "edition": edition, "label": label, "command": command, "commit": commit,
                        "finished_utc": datetime.now(timezone.utc).isoformat(), "status": "remote-failed",
                        "exit": 255, "error": "; ".join(p["error"] for p in probes)})
            return 255
        if ready:
            break
        if not wait_if_not_ready:
            return OTHER_HOST_EXIT
        if time.monotonic() >= deadline:
            print(f"quartus_jobs: time cap reached waiting for a build host; "
                  "nothing was started", file=sys.stderr, flush=True)
            notify({"host": None, "edition": edition, "label": label, "command": command, "commit": commit,
                    "finished_utc": datetime.now(timezone.utc).isoformat(), "status": "capped", "exit": 124})
            return 124
        subject = "no build host" if asked == "auto" else asked
        reasons = "; ".join(
            f"{p['host']}: {not_ready_reason(p, edition, p.get('workload') or
                _workload_for(command, edition, p['host'], commit))}" for p in probes)
        print(f"quartus_jobs: {subject} is not ready for {edition}: {reasons}; "
              f"probing again in {REPROBE_SECONDS} s", file=sys.stderr, flush=True)
        time.sleep(max(0, min(REPROBE_SECONDS, deadline - time.monotonic())))
    for p in probes:
        available = p.get("available_kib", 0)
        reserved = p.get("reserved_kib", 0)
        print(f"quartus_jobs: {p['host']}: " + (p.get("error") or
              f"{p['free']} free {edition} slot(s), {available // 1024 ** 2} GiB available, "
              f"{reserved // 1024 ** 2} GiB reserved, "
              f"{_admissible_kib(p) // 1024 ** 2} GiB unreserved"),
              file=sys.stderr)
    return host, probes


def _dispatch(target: list[str], script: str = "") -> subprocess.Popen:
    """Start the remote program: `bash -s` here or over ssh, reading the
    program from its stdin, so it is never a command-line payload."""
    process = subprocess.Popen(target, stdin=subprocess.PIPE, start_new_session=True, text=True)
    try:
        process.stdin.write(script + "\n")
        process.stdin.close()
    except BrokenPipeError:
        pass
    return process


# A seal harness that finds no usable toolchain slot refuses with exit 75 and
# says so, e.g. "no ready pc386-lock Yosys slot on <host>" (written to
# $FES_QUARTUS_RUN_DIR/result/refused and, through tee, to job.log). Other
# exit-75 refusals (low disk space, a missing vendor archive) are not retried.
CAPABILITY_REFUSAL = re.compile(r"no ready\b.*\bslot\b|toolchain not ready|install is not ready",
                               re.IGNORECASE)


def fetch_package(host: str, run_dir: str, destination: Path, timeout: float = 900) -> bool:
    """Copy a finished job's package/ to the new directory destination here,
    keeping its file modes. False when the job left none or the copy failed."""
    pack = f"test -d {shlex.quote(run_dir)}/package && tar -C {shlex.quote(run_dir)}/package -cf - ."
    source = ["sh", "-c", pack] if host == local_host() else [*SSH, host, pack]
    destination.mkdir()
    with tempfile.TemporaryFile() as archive:
        try:
            if subprocess.run(source, stdin=subprocess.DEVNULL, stdout=archive, timeout=timeout,
                              check=False).returncode == 0:
                archive.seek(0)
                if subprocess.run(["tar", "-C", str(destination), "-xpf", "-"], stdin=archive,
                                  timeout=timeout, check=False).returncode == 0:
                    return True
        except (OSError, subprocess.TimeoutExpired) as error:
            print(f"quartus_jobs: could not copy {host}:{run_dir}/package: {error}", file=sys.stderr)
    _make_tree_writable(destination)
    shutil.rmtree(destination)
    return False


def remote_capability_refusal(host: str, run_dir: str, timeout: float = 30) -> bool:
    """Whether the finished run on *host* refused for a missing toolchain slot."""
    q = shlex.quote
    script = (f"cat {q(run_dir)}/result/refused {q(run_dir)}/job.log 2>/dev/null; "
              f"grep -hs . {q(run_dir)}/result.json 2>/dev/null; true\n")
    target = ["bash", "-s"] if host == local_host() else [*SSH, host, "bash -s"]
    try:
        with quartus_tools.stdin_program():
            result = subprocess.run(target, input=script, text=True, capture_output=True, timeout=timeout)
    except (OSError, subprocess.SubprocessError):
        return False
    return CAPABILITY_REFUSAL.search(result.stdout or "") is not None


def remote(edition: str, host: str, revision: str, label: str, command: list[str],
           cap_minutes: float = DEFAULT_CAP_MINUTES, *, allow_burst: bool = False,
           needs_vendor: str | None = None, needs_toolchain: str | None = None,
           fetch: Path | None = None, _excluded: frozenset[str] = frozenset(),
           _yield_excluded: frozenset[str] = frozenset(),
           _allow_yield: bool = True) -> int:
    if not command:
        raise SystemExit("remote needs a command after --")
    if fetch is not None and (fetch.exists() or not fetch.parent.is_dir()):
        raise SystemExit(f"--fetch needs a new directory in an existing one, not {fetch}")
    commit = resolve_pushed(revision)
    origin = subprocess.check_output(["git", "-C", str(REPO), "remote", "get-url", "origin"], text=True).strip()
    if url_has_credentials(origin):
        raise SystemExit("origin's URL carries credentials; give remote hosts a plain URL")
    if host != "auto" and host not in HOSTS:
        raise SystemExit(f"unknown build host {host!r}; one of {', '.join(HOSTS)}")
    # Dispatch only onto a ready host, chosen or named; otherwise wait and
    # probe again, so a free slot on a host without the memory is never taken.
    # The cap runs from here: waiting for a host counts against it.
    asked = host
    started = time.monotonic()
    deadline = started + cap_minutes * 60

    def interrupt(number, _frame):
        raise Cancelled(number)

    # A signal while choosing a host ends the call as a notified cancellation.
    choosing = {sig: signal.signal(sig, interrupt) for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP)}
    try:
        requirement = resolve_vendor_need(needs_vendor, command)
        selected = _select_host(edition, asked, deadline, label, command, commit,
                                allow_burst=False if _yield_excluded else allow_burst,
                                needs_vendor=requirement, needs_toolchain=needs_toolchain,
                                exclude=_excluded, notify_on_error=not _yield_excluded,
                                wait_if_not_ready=not _yield_excluded)
    except Cancelled as cancelled:
        notify({"host": None, "edition": edition, "label": label, "command": command, "commit": commit,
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
                print("quartus_jobs: no eligible local host remains after yield; "
                      "staying on the next pick.", file=sys.stderr, flush=True)
                refused = _excluded - _yield_excluded
                return remote(edition, "auto", revision, label, command, remaining_minutes,
                              allow_burst=allow_burst, needs_vendor=needs_vendor,
                              needs_toolchain=needs_toolchain, fetch=fetch,
                              _excluded=frozenset(refused), _allow_yield=False)
            notify({"host": None, "edition": edition, "label": label, "command": command,
                    "commit": commit, "finished_utc": datetime.now(timezone.utc).isoformat(),
                    "status": "capped", "exit": 124})
            return 124
        return selected
    host, probes = selected
    chosen = next(p for p in probes if p["host"] == host)
    chosen_workload = chosen.get("workload") or _workload_for(command, edition, host, commit)
    if "error" in chosen:
        raise SystemExit(f"{host} did not answer: {chosen['error']}")
    print(f"quartus_jobs: running on {host}", file=sys.stderr, flush=True)
    stamp = datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%SZ")
    # One absolute deadline for setup and the run on the host: the cap began
    # when this call started waiting for a host.
    remaining = max(cap_minutes - (time.monotonic() - started) / 60, 1 / 60)
    deadline_epoch = time.time() + remaining * 60
    peak_gib = int(chosen_workload.get("reserved_peak_gib")
                   or quartus_tools.peak_rss_gib(edition, host))
    claim_id = place_dispatch_claim(host, edition, peak_gib)
    if claim_id:
        refreshed = probe(host, edition, timeout=30)
        refreshed["workload"] = chosen_workload
        if not dispatch_claim_still_fits(refreshed, edition, chosen_workload):
            release_dispatch_claim(host, claim_id)
            remaining_minutes = (deadline - time.monotonic()) / 60
            print(f"quartus_jobs: {host} filled after the dispatch claim; picking again",
                  file=sys.stderr, flush=True)
            if remaining_minutes <= 0:
                notify({"host": host, "edition": edition, "label": label, "command": command,
                        "commit": commit, "finished_utc": datetime.now(timezone.utc).isoformat(),
                        "status": "capped", "exit": 124})
                return 124
            retry_host = "auto" if asked == "auto" else asked
            return remote(edition, retry_host, revision, label, command, remaining_minutes,
                          allow_burst=allow_burst, needs_vendor=needs_vendor,
                          needs_toolchain=needs_toolchain, fetch=fetch, _excluded=_excluded,
                          _yield_excluded=_yield_excluded, _allow_yield=_allow_yield)
    # Named-host jobs stay on that host. Auto jobs may yield when the
    # checked-out run understands --allow-yield.
    want_yield = bool(_allow_yield and asked == "auto")
    script, run_dir = remote_script(commit=commit, host=host, home=chosen["home"], edition=edition,
                                    label=label, command=command, stamp=stamp, origin=origin,
                                    cap_minutes=remaining, deadline_epoch=deadline_epoch,
                                    needs_vendor=requirement, allow_yield=want_yield,
                                    claim_id=claim_id)
    target = ["bash", "-s"] if host == local_host() else [*SSH, host, "bash -s"]
    cancelled: list[int] = []

    def cancel(number, _frame):
        cancelled.append(number)

    previous = {sig: signal.signal(sig, cancel) for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP)}
    try:
        with quartus_tools.stdin_program():
            dispatched = _dispatch(target, script)
        capped = False
        while dispatched.poll() is None and not cancelled:
            # The host enforces the deadline once its shell runs; until then
            # (ssh still connecting, say) it is enforced here, after the
            # grace the host itself would give the job.
            if time.time() >= deadline_epoch + KILL_GRACE_SECONDS + 30:
                capped = True
                break
            time.sleep(0.5)
        if cancelled or capped:
            # Stop the run on the host by the pid it recorded (only that
            # wrapper, which stops its job), then the local ssh or shell.
            # The pid file appears as soon as setup starts; wait for it a little.
            stop = (f"for i in $(seq 60); do [ -e {shlex.quote(run_dir)}/run.pid ] && break; sleep 0.5; done; "
                    f"read pid start < {shlex.quote(run_dir)}/run.pid 2>/dev/null && "
                    f"[ \"$(cut -d' ' -f22 /proc/$pid/stat 2>/dev/null)\" = \"$start\" ] && "
                    "{ kill -TERM $(ps -o pid= --ppid $pid) 2>/dev/null; kill -TERM $pid; }")
            stopper = ["bash", "-s"] if host == local_host() else [*SSH, host, "bash -s"]
            try:
                with quartus_tools.stdin_program():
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
    result = subprocess.CompletedProcess(target, code)
    print(f"quartus_jobs: {host}:{run_dir} (exit {result.returncode})", file=sys.stderr)
    # The run wrapper on the host records its own outcome there; the caller's
    # FES_QUARTUS_NOTIFY (not forwarded over SSH) hears every outcome here,
    # including a remote that failed before the wrapper started.
    code = result.returncode
    if fetch is not None and not cancelled and not fetch_package(host, run_dir, fetch) and code == 0:
        print(f"quartus_jobs: the job left no package to copy at {host}:{run_dir}/package", file=sys.stderr)
        code = 1
    # Cancelled only when this dispatcher cancelled; any other nonzero exit
    # (a crash on the host, ssh's own 255, a failed setup) is a failure.
    status = "cancelled" if cancelled else \
        {0: "finished", 75: "refused", 124: "capped", OTHER_HOST_EXIT: "other-host-ready"}.get(code, "remote-failed")
    notify({"host": host, "edition": edition, "label": label, "command": command, "commit": commit,
            "workload": chosen_workload, "reserved_peak_gib": chosen_workload["reserved_peak_gib"],
            "run_dir": run_dir, "finished_utc": datetime.now(timezone.utc).isoformat(),
            "status": status, "exit": code})
    remaining_minutes = (deadline - time.monotonic()) / 60
    if (code == 75 and asked == "auto" and resolve_toolchain_need(needs_toolchain)
            and remote_capability_refusal(host, run_dir)):
        excluded = _excluded | {host}
        retry_hosts = (set(HOSTS) if (allow_burst and not _yield_excluded) else set(LOCAL_HOSTS)) - excluded
        if remaining_minutes > 0 and retry_hosts:
            return remote(edition, "auto", revision, label, command, remaining_minutes,
                          allow_burst=allow_burst, needs_vendor=needs_vendor,
                          needs_toolchain=needs_toolchain, fetch=fetch, _excluded=frozenset(excluded),
                          _yield_excluded=_yield_excluded, _allow_yield=_allow_yield)
        if remaining_minutes > 0 and _yield_excluded:
            refused = excluded - _yield_excluded
            return remote(edition, "auto", revision, label, command, remaining_minutes,
                          allow_burst=allow_burst, needs_vendor=needs_vendor,
                          needs_toolchain=needs_toolchain, fetch=fetch, _excluded=frozenset(refused),
                          _allow_yield=False)
    if code == OTHER_HOST_EXIT and asked == "auto" and not cancelled and _allow_yield:
        excluded = _excluded | {host}
        yield_excluded = _yield_excluded | {host}
        local_left = set(LOCAL_HOSTS) - excluded
        print(f"quartus_jobs: {host} yielded; another local host is ready. Re-picking.",
              file=sys.stderr, flush=True)
        if remaining_minutes > 0 and local_left:
            return remote(edition, "auto", revision, label, command, remaining_minutes,
                          allow_burst=allow_burst, needs_vendor=needs_vendor,
                          needs_toolchain=needs_toolchain, fetch=fetch, _excluded=frozenset(excluded),
                          _yield_excluded=frozenset(yield_excluded), _allow_yield=_allow_yield)
        if remaining_minutes > 0:
            # Every eligible local host yielded once: stay on the next pick so
            # two hosts cannot bounce the job between them.
            refused = excluded - yield_excluded
            return remote(edition, "auto", revision, label, command, remaining_minutes,
                          allow_burst=allow_burst, needs_vendor=needs_vendor,
                          needs_toolchain=needs_toolchain, fetch=fetch, _excluded=frozenset(refused),
                          _allow_yield=False)
    return code


def cap_minutes(text: str) -> float:
    """A time cap: a finite, positive number of minutes. nan or inf would
    never expire."""
    value = float(text)
    if not math.isfinite(value) or value <= 0:
        raise argparse.ArgumentTypeError(f"the time cap must be a finite, positive number of minutes, not {text}")
    return value


def yield_after_minutes(text: str) -> float:
    """Minutes to wait for memory before a direct run may yield. Zero checks
    at once; a negative or non-finite value is refused."""
    value = float(text)
    if not math.isfinite(value) or value < 0:
        raise argparse.ArgumentTypeError(
            f"the yield wait must be a finite number of minutes >= 0, not {text}")
    return value


def peak_gib(text: str) -> int:
    """A declared peak: a whole, positive number of GiB."""
    try:
        value = int(text)
    except ValueError:
        value = 0
    if value < 1:
        raise argparse.ArgumentTypeError(f"the peak must be a whole, positive number of GiB, not {text}")
    return value


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    commands = parser.add_subparsers(dest="action", required=True)
    editions = sorted(quartus_tools.EDITION_CLASS)
    sub = commands.add_parser("status")
    sub.add_argument("--edition", choices=editions)
    sub = commands.add_parser("pick")
    sub.add_argument("--edition", choices=editions, required=True)
    sub.add_argument("--json", action="store_true")
    sub.add_argument("--burst", action=argparse.BooleanOptionalAction, default=False,
                     help="also consider the paid cloud burst host when no local host is ready")
    sub.add_argument("--needs-vendor", choices=("de25",), default=None,
                     help="require this vendor archive on a burst host "
                          "(also FES_QUARTUS_NEEDS_VENDOR; unpacking producers declare "
                          "QUARTUS_NEEDS_VENDOR = \"de25\", sealed entrypoints are registered)")
    sub.add_argument("--needs-toolchain", choices=("pc386",), default=None)
    sub = commands.add_parser("prune", help="prune or slim completed Quartus run directories")
    sub.add_argument("--runs-root", type=Path, default=Path(os.environ.get("FES_QUARTUS_RUNS_ROOT", RUNS_ROOT)))
    sub.add_argument("--keep-last", type=int, default=argparse.SUPPRESS,
                     help="keep this many newest completed runs (default: host [runs] config)")
    sub.add_argument("--max-age", type=parse_age, default=argparse.SUPPRESS,
                     help="keep unowned runs newer than this age, e.g. 6h or 2d; use off to disable "
                          "(default: host [runs] config)")
    sub.add_argument("--owner-max-age", type=parse_age, default=argparse.SUPPRESS,
                     help="keep OWNER runs that have no expires: until this age; use off to disable "
                          "(default: host [runs] config)")
    sub.add_argument("--dry-run", action="store_true", help="report actions without changing files")
    sub.add_argument("--slim", action="store_true", help="remove intermediates from retained completed runs")
    sub.add_argument("--json", action="store_true", help="print a JSON action report")
    for name in ("run", "remote"):
        sub = commands.add_parser(name)
        sub.add_argument("--edition", choices=editions, required=True)
        sub.add_argument("--label", default="")
        if name == "run":
            sub.add_argument("--deadline-epoch", type=float, default=None,
                             help="an absolute end (Unix time) the cap may not pass; set by remote. "
                                  "Without --allow-yield this also keeps waiting on this host, so "
                                  "an older remote that only knows this flag still works")
            sub.add_argument("--allow-yield", action="store_true",
                             help="allow exit 76 even when --deadline-epoch is set; remote passes "
                                  "this only after the checked-out run --help lists it. "
                                  "FES_QUARTUS_DISPATCH_CLAIM names the host claim this run clears")
            sub.add_argument("--stay", action="store_true",
                             help="keep waiting for a slot or memory on this host even if another "
                                  "local host is ready")
            sub.add_argument("--yield-after-minutes", type=yield_after_minutes,
                             default=None,
                             help="after waiting this long for a slot or memory, exit 76 if another "
                                  "local host is ready (default 3, or FES_QUARTUS_YIELD_AFTER_SECONDS); "
                                  "ignored with --stay")
        sub.add_argument("--cap-minutes", type=cap_minutes, default=DEFAULT_CAP_MINUTES,
                         help="stop the job after this long (default %(default)s); exit 124")
        sub.add_argument("--peak-gib", type=peak_gib, default=None,
                         help="the job's own peak memory in GiB, for a job smaller than a full fit "
                              "(synthesis alone, timing analysis): it may only lower the reservation, "
                              "and a job that grows past it is charged what it uses")
        if name == "remote":
            sub.add_argument("--needs-toolchain", choices=("pc386",), default=None)
            sub.add_argument("--host", default="auto")
            sub.add_argument("--commit", default="HEAD")
            sub.add_argument("--fetch", type=Path, default=None, metavar="DIR",
                             help="copy the job's {run}/package to this new local directory when it ends")
            sub.add_argument("--burst", action=argparse.BooleanOptionalAction, default=False,
                             help="spill to the paid cloud burst host when no local host is ready "
                                  "(default: wait for a local host)")
            sub.add_argument("--needs-vendor", choices=("de25",), default=None,
                             help="require this vendor archive on a burst host "
                                  "(also FES_QUARTUS_NEEDS_VENDOR; unpacking producers declare "
                                  "QUARTUS_NEEDS_VENDOR = \"de25\", sealed entrypoints are registered)")
        sub.add_argument("command", nargs=argparse.REMAINDER)
    args = parser.parse_args(argv)
    global DECLARED_PEAK_GIB
    DECLARED_PEAK_GIB = getattr(args, "peak_gib", None)
    command = getattr(args, "command", [])
    if command[:1] == ["--"]:
        command = command[1:]
    if args.action == "status":
        return status(args.edition)
    if args.action == "pick":
        host, probes, ready = pick(args.edition, allow_burst=args.burst,
                                   needs_vendor=args.needs_vendor, needs_toolchain=args.needs_toolchain)
        if host is None and not args.json:
            errors = "; ".join(p["error"] for p in probes if "error" in p)
            raise SystemExit("no eligible build host" + (f": {errors}" if errors else ""))
        print(json.dumps({"host": host, "ready": ready, "probes": probes}, indent=2) if args.json
              else host + ("" if ready else " (no host ready: a remote job would wait)"))
        return 0
    if args.action == "run":
        yield_after_seconds = None if args.yield_after_minutes is None else args.yield_after_minutes * 60
        code = run(args.edition, args.label, command, cap_seconds=args.cap_minutes * 60,
                   deadline_epoch=args.deadline_epoch, stay=args.stay,
                   yield_after_seconds=yield_after_seconds,
                   allow_yield=args.allow_yield)
        auto_prune_best_effort()
        return code
    if args.action == "prune":
        _enabled, keep_last, max_age, owner_max_age = _prune_settings()
        keep_last = getattr(args, "keep_last", keep_last)
        max_age = getattr(args, "max_age", max_age)
        owner_max_age = getattr(args, "owner_max_age", owner_max_age)
        try:
            extra = _extra_root_settings(max_age)
        except Exception as error:
            print(f"quartus_jobs: extra-root config ignored: {error}", file=sys.stderr, flush=True)
            extra = ()
        try:
            protect = _protect_settings()
        except Exception as error:
            print(f"quartus_jobs: protect config ignored: {error}", file=sys.stderr, flush=True)
            protect = ()
        result = prune_runs(args.runs_root, keep_last=keep_last, max_age=max_age,
                            dry_run=args.dry_run, slim=args.slim, extra_roots=extra,
                            owner_max_age=owner_max_age,
                            protect_roots=_protect_paths(args.runs_root, protect))
        if args.json:
            print(json.dumps(result, indent=2))
        else:
            extra_done = [item for item in result["extra_roots"]
                          if item["action"] in {"delete", "would-delete"}]
            verb = "would remove" if args.dry_run else "removed"
            print(f"quartus_jobs: {len(result['deleted'])} {verb}, {len(result['kept'])} retained, "
                  f"{len(result['slimmed'])} slimmed, {len(result['skipped'])} skipped, "
                  f"{len(extra_done)} extra, {run_owner.format_bytes(result['deleted_bytes'])}")
            for entry in result["deleted"]:
                size = run_owner.format_bytes(entry.get("bytes", 0))
                print(f"quartus_jobs: {entry['action']} {entry['path']} ({size})")
            for entry in result["owner_without_expiry"]:
                print(f"quartus_jobs: OWNER without expires {entry['path']}: {entry['reason']}")
            for entry in result["skipped"]:
                print(f"quartus_jobs: skipped {entry['path']}: {entry['reason']}")
            for entry in result["extra_roots"]:
                if entry["action"] == "skip":
                    print(f"quartus_jobs: skipped {entry['path']}: {entry['reason']}")
                elif entry["action"] in {"delete", "would-delete"}:
                    size = run_owner.format_bytes(entry.get("bytes", 0))
                    print(f"quartus_jobs: extra {entry['action']} {entry['path']} ({size})")
        return 0
    return remote(args.edition, args.host, args.commit, args.label, command, args.cap_minutes,
                  allow_burst=args.burst, needs_vendor=getattr(args, "needs_vendor", None),
                  needs_toolchain=getattr(args, "needs_toolchain", None), fetch=getattr(args, "fetch", None))


if __name__ == "__main__":
    raise SystemExit(main())
