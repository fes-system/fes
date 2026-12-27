#!/usr/bin/env python3
"""Run pushed-commit Verilator simulations on local or cloud burst hosts.

    sim_jobs.py status
        Show each host's available RAM, CPU load, held Quartus slots and
        held Verilator slots. A host without `verilator` is marked.

    sim_jobs.py pick [--burst] [--json]
        Choose a host for simulations: idle local hosts first. A host
        without `verilator` is skipped. fes-hetzner is chosen first when it
        has Verilator and is clean. With --burst, spill to the paid
        `fes-gcp-burst` when local hosts are loaded or running Quartus.

    sim_jobs.py remote [--host auto|HOST] [--commit REV] [--core CORE...]
                       [--tier smoke|full] [--jobs N] [--burst]
                       [--cap-minutes M] [-- TARGET...]
        Check a pushed commit out cleanly into detached worktrees under
        /data/projects/fes-sim on the chosen host, ensure pinned Verilator
        5.054 is built under /data/fes-verilator, and run the targets in
        parallel under one shared time cap with periodic heartbeats and
        completion notifications ($FES_SIM_NOTIFY or $FES_QUARTUS_NOTIFY).
        Each target holds a Verilator lease slot through
        `verilator_jobs.py run --stay` when that checkout has the queue.
        With --burst, wakes `fes-gcp-burst` when local hosts are busy and
        ~/.config/fes/gcp-burst.toml (or /etc/fes/gcp-burst.toml) is present.
"""
from __future__ import annotations

import argparse
from datetime import datetime, timezone
import json
import math
import os
from pathlib import Path
import re
import shlex
import signal
import socket
import subprocess
import sys
import time

REPO = Path(__file__).resolve().parents[1]
MISTEROSS_SCRIPTS = REPO / "sources" / "misteross" / "scripts"
for path in (str(REPO), str(MISTEROSS_SCRIPTS)):
    if path not in sys.path:
        sys.path.insert(0, path)

from scripts import ci_simulations  # noqa: E402
import gcp_burst  # noqa: E402

LOCAL_HOSTS = ("powerboat", "chip-30x0-ai-dev", "fes-hetzner")
PREFERRED_LOCAL_HOST = "fes-hetzner"
BURST_HOSTS = ("fes-gcp-burst",)
HOSTS = LOCAL_HOSTS + BURST_HOSTS
SIM_PROJECTS = "/data/projects/fes-sim"
VERILATOR_INSTALL = "/data/fes-verilator"
VERILATOR_BUILD = "/data/fes-verilator-build"
SSH = ("ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=30")
MIN_FREE_GIB = 30
MIN_SIM_RAM_GIB = 8
MIN_SHARED_RAM_GIB = 16
DEFAULT_CAP_MINUTES = 120.0
KILL_GRACE_SECONDS = 30
HEARTBEAT_SECONDS = 60
REPROBE_SECONDS = 30
NOTIFY_ENV = "FES_SIM_NOTIFY"
FALLBACK_NOTIFY_ENV = "FES_QUARTUS_NOTIFY"
TARGET_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9_.-]*$")

# Target prefixes with high internal build parallelism and/or RAM footprint:
# (prefix, cpu_weight_per_target, ram_gib_per_target).
TARGET_WEIGHTS: tuple[tuple[str, int, int], ...] = (
    ("sim-fes-pc386", 8, 16),
    ("sim-fes-sdram", 8, 16),
    ("sim-fes-spectrum", 8, 12),
    ("sim-fes-pcxt", 4, 6),
    ("sim-fes-c64", 4, 6),
    ("sim-fes-z80", 4, 4),
    ("sim-fes-riscv", 4, 4),
)
DEFAULT_TARGET_WEIGHT = (2, 3)


def _target_weight(target: str) -> tuple[int, int]:
    for prefix, cpu_weight, ram_gib in TARGET_WEIGHTS:
        if target == prefix or target.startswith(prefix + "-"):
            return cpu_weight, ram_gib
    return DEFAULT_TARGET_WEIGHT


def plan_parallelism(targets: list[str], cpus: int, available_kib: int,
                     jobs: int | None = None) -> tuple[int, int]:
    """Return (concurrent_targets, inner_jobs_per_target) within host CPU/RAM budget."""
    cpus = max(int(cpus), 1)
    count = max(len(targets), 1)
    if jobs is not None:
        parallel = max(1, min(int(jobs), count))
    else:
        cpu_weight = max((_target_weight(t)[0] for t in targets), default=DEFAULT_TARGET_WEIGHT[0])
        ram_gib = max((_target_weight(t)[1] for t in targets), default=DEFAULT_TARGET_WEIGHT[1])
        avail_gib = max(int(available_kib // (1024 ** 2)), 1)
        by_cpu = max(1, cpus // cpu_weight)
        by_ram = max(1, avail_gib // ram_gib)
        parallel = max(1, min(count, by_cpu, by_ram))
    inner_jobs = max(1, cpus // parallel)
    return parallel, inner_jobs


class Cancelled(Exception):
    """A termination signal while selecting a host or running."""

    def __init__(self, number: int):
        super().__init__(f"signal {number}")
        self.number = number


# Non-contending host probe (stdlib only): available RAM, 1m load, CPU count,
# and active Quartus flock count from /proc/locks.
PROBE = r"""
import glob, json, os
def key(path):
    try: s = os.stat(path)
    except OSError: return None
    return "%02x:%02x:%d" % (os.major(s.st_dev), os.minor(s.st_dev), s.st_ino)
held = set()
try:
    for line in open("/proc/locks"):
        f = line.split()
        if len(f) >= 6 and f[1] == "FLOCK" and f[3] == "WRITE":
            held.add(f[5])
except OSError:
    pass
locks = sorted(set(glob.glob("/tmp/fes-quartus-*.lock") + glob.glob("/tmp/lander-quartus-*.lock")))
held_locks = [p for p in locks if key(p) in held]
verilator_locks = sorted(glob.glob("/tmp/fes-verilator-slot-*.lock"))
held_verilator = [p for p in verilator_locks if key(p) in held]
mem = {l.split(":")[0]: int(l.split()[1]) for l in open("/proc/meminfo")}
def which_verilator():
    for candidate in ("/data/fes-verilator/bin/verilator", "/usr/local/bin/verilator", "/usr/bin/verilator"):
        if os.path.isfile(candidate) and os.access(candidate, os.X_OK):
            return candidate
    for directory in os.environ.get("PATH", "").split(os.pathsep):
        candidate = os.path.join(directory or ".", "verilator")
        if os.path.isfile(candidate) and os.access(candidate, os.X_OK):
            return candidate
    return ""
print(json.dumps({
    "available_kib": mem["MemAvailable"],
    "load_1m": round(os.getloadavg()[0], 2),
    "cpus": os.cpu_count() or 1,
    "held_quartus_slots": len(held_locks),
    "held_verilator_slots": len(held_verilator),
    "verilator": which_verilator(),
    "home": os.path.expanduser("~"),
}))
"""


def local_host() -> str:
    return socket.gethostname()


def notify(summary: dict) -> None:
    """Pass outcome JSON on stdin to $FES_SIM_NOTIFY (falling back to
    $FES_QUARTUS_NOTIFY), if configured. Never fails the job."""
    hook = os.environ.get(NOTIFY_ENV) or os.environ.get(FALLBACK_NOTIFY_ENV)
    if not hook:
        return
    text = json.dumps(summary, indent=2) + "\n"
    try:
        subprocess.run(["sh", "-c", hook], input=text, text=True, timeout=60, check=False)
    except (OSError, subprocess.SubprocessError) as error:
        print(f"sim_jobs: notify hook failed: {error}", file=sys.stderr, flush=True)


def active_burst_hosts() -> tuple[str, ...]:
    env_enabled = os.environ.get("FES_SIM_BURST", "").strip().lower() in ("1", "true", "yes")
    return tuple(host for host in BURST_HOSTS if env_enabled or gcp_burst.configured_for_host(host) is not None)


def probe(host: str, timeout: float = 30) -> dict:
    # Pass the probe as -c so a process that imported quartus_tools can still
    # launch it: that lease refuses an interpreter that reads its program from stdin.
    command = [sys.executable, "-c", PROBE] if host == local_host() \
        else [*SSH, host, shlex.join(["python3", "-c", PROBE])]
    try:
        result = subprocess.run(command, capture_output=True, text=True, timeout=max(timeout, 1))
        if result.returncode:
            return {"host": host, "error": (result.stderr or result.stdout).strip()[-300:] or f"exit {result.returncode}"}
        data = json.loads(result.stdout)
        required = {"available_kib", "load_1m", "cpus", "held_quartus_slots", "home"}
        if not isinstance(data, dict) or not required <= set(data):
            raise ValueError("probe answer missing required fields")
    except (subprocess.TimeoutExpired, OSError, ValueError) as error:
        return {"host": host, "error": f"probe failed: {error}"[:300]}
    data["host"] = host
    data.setdefault("verilator", "verilator")
    data.setdefault("held_verilator_slots", 0)
    return data


def is_clean_ready(p: dict) -> bool:
    """True when host has Verilator, ample RAM, moderate load, and (if local) no active Quartus job."""
    if "error" in p:
        return False
    if "verilator" in p and not p.get("verilator"):
        return False
    gib = 1024 ** 2
    if p["available_kib"] < MIN_SIM_RAM_GIB * gib:
        return False
    cpus = max(int(p.get("cpus", 1)), 1)
    if p["host"] in LOCAL_HOSTS:
        return p.get("held_quartus_slots", 0) == 0 and float(p.get("load_1m", 0)) < max(2.0, cpus * 0.65)
    return float(p.get("load_1m", 0)) < max(2.0, cpus * 0.85)


def can_share_local(p: dict) -> bool:
    """Fallback readiness on a local host when no burst host is available."""
    if "error" in p or ("verilator" in p and not p.get("verilator")):
        return False
    gib = 1024 ** 2
    return p["available_kib"] >= MIN_SHARED_RAM_GIB * gib


def _rank_sim_host(p: dict) -> tuple:
    is_local = p["host"] in LOCAL_HOSTS
    clean = is_clean_ready(p)
    preferred = p["host"] == PREFERRED_LOCAL_HOST
    cpus = max(int(p.get("cpus", 1)), 1)
    headroom = cpus - float(p.get("load_1m", 0))
    return (clean, is_local, preferred, headroom, p.get("available_kib", 0),
            -int(p.get("held_verilator_slots", 0)), -int(p.get("held_quartus_slots", 0)))


def pick(*, timeout: float = 30, allow_burst: bool = False) -> tuple[str | None, list[dict], bool]:
    """Return (host, probes, clean_ready). Prefers clean local hosts first,
    with allow_burst spills to configured burst hosts when local hosts are busy."""
    probes = [probe(host, timeout=timeout / len(LOCAL_HOSTS)) for host in LOCAL_HOSTS]
    clean_local = [p for p in probes if is_clean_ready(p)]
    if clean_local:
        best = max(clean_local, key=_rank_sim_host)
        return best["host"], probes, True

    if allow_burst:
        burst = active_burst_hosts()
        if burst:
            burst_timeout = min(10.0, max(timeout / len(burst), 1.0))
            probes.extend(probe(host, timeout=burst_timeout) for host in burst)

    usable = [p for p in probes if "error" not in p and p.get("verilator", "verilator")]
    if not usable:
        return None, probes, False

    best = max(usable, key=_rank_sim_host)
    return best["host"], probes, is_clean_ready(best)


def expand_targets(cores: list[str], explicit: list[str], tier: str = "full") -> list[str]:
    targets: list[str] = []
    if cores:
        matrix = ci_simulations.simulation_matrix(cores, tier=tier)
        for item in matrix["include"]:
            for name in item["target"].split():
                if name not in targets:
                    targets.append(name)
    for name in explicit:
        for part in name.split():
            if part not in targets:
                targets.append(part)
    if not targets:
        raise SystemExit("sim_jobs: pass --core CORE... and/or make targets after --")
    for target in targets:
        if not TARGET_RE.fullmatch(target):
            raise SystemExit(f"sim_jobs: invalid simulation target name {target!r}")
    return targets


def resolve_pushed(revision: str) -> str:
    commit = subprocess.check_output(["git", "-C", str(REPO), "rev-parse", "--verify", revision + "^{commit}"],
                                     text=True).strip()
    remote_ref = subprocess.run(["git", "-C", str(REPO), "branch", "-r", "--contains", commit, "--list", "origin/*"],
                                capture_output=True, text=True)
    if remote_ref.returncode or not remote_ref.stdout.strip():
        raise SystemExit(f"{commit} is on no origin branch; push it to origin first "
                         "(remote simulations build pushed commits only)")
    return commit


def url_has_credentials(url: str) -> bool:
    return re.match(r"https?://([^/]*)@", url) is not None


def _wake_burst_host(host: str, deadline: float) -> bool:
    config = gcp_burst.configured_for_host(host)
    if config is None:
        return False
    try:
        outcome = gcp_burst.ensure_awake(config, deadline=deadline)
    except gcp_burst.BurstError as error:
        print(f"sim_jobs: could not wake burst host {host}: {error}", file=sys.stderr, flush=True)
        return False
    verb = "woke" if outcome.get("started") else "reached"
    print(f"sim_jobs: {verb} burst host {host} in {outcome['elapsed_seconds']}s",
          file=sys.stderr, flush=True)
    return True


def remote_script(*, commit: str, host: str, home: str, targets: list[str],
                  origin: str, stamp: str, jobs: int, cap_minutes: float,
                  inner_jobs: int = 1,
                  deadline_epoch: float | None = None,
                  heartbeat_seconds: int = HEARTBEAT_SECONDS) -> tuple[str, str]:
    del home
    run_id = f"{commit[:12]}-{stamp}-{os.urandom(3).hex()}"
    run_dir = f"{SIM_PROJECTS}/runs/{run_id}"
    mirror = f"{SIM_PROJECTS}/mirror.git"
    deadline_int = int(deadline_epoch) if deadline_epoch is not None else int(time.time() + max(cap_minutes * 60, 60))
    hb_sec = max(int(heartbeat_seconds), 1)
    inner_cap = max(int(inner_jobs), 1)
    q = shlex.quote
    target_array = " ".join(q(t) for t in targets)
    job_meta = {"commit": commit, "host": host, "targets": targets, "jobs": int(jobs),
                "inner_jobs": inner_cap, "deadline_epoch": deadline_int}
    script = "\n".join([
        "set -euo pipefail",
        f"mkdir -p {q(SIM_PROJECTS)}/runs",
        f"free=$(df --output=avail -BG {q(SIM_PROJECTS)} | tail -1 | tr -dc 0-9)",
        f'[ "$free" -ge {MIN_FREE_GIB} ] || {{ echo "sim_jobs: refusing: {SIM_PROJECTS} has ${{free}}G free, '
        f'under {MIN_FREE_GIB}G" >&2; exit 75; }}',
        f"mkdir {q(run_dir)}",
        f"mkdir -p {q(run_dir)}/.done {q(run_dir)}/.bin {q(run_dir)}/.py",
        f"echo \"$$ $(cut -d' ' -f22 /proc/$$/stat)\" > {q(run_dir)}/run.pid",
        f"printf '%s\\n' {q(json.dumps(job_meta))} > {q(run_dir)}/job.json",
        f"TARGETS=({target_array})",
        f"SIM_DEADLINE_EPOCH={deadline_int}",
        "SIM_STARTED_EPOCH=$(date +%s)",
        f"SIM_RUN_DIR={q(run_dir)}",
        "export SIM_DEADLINE_EPOCH SIM_RUN_DIR",
        # Single shared deadline across setup, Verilator build, and every make batch.
        'left() { echo $(( SIM_DEADLINE_EPOCH - $(date +%s) )); }',
        'bounded() {',
        '  local s',
        '  s=$(left)',
        '  if [ "$s" -le 0 ]; then',
        '    echo "sim_jobs: time cap reached" >&2',
        '    return 124',
        '  fi',
        f'  timeout --signal=TERM --kill-after={KILL_GRACE_SECONDS} "$s" "$@"',
        '}',
        # Periodic heartbeat persisted to $SIM_RUN_DIR/heartbeat and echoed to stderr.
        "(",
        "  total=${#TARGETS[@]}",
        "  while true; do",
        f"    sleep {hb_sec}",
        '    now=$(date +%s)',
        '    elapsed_min=$(( (now - SIM_STARTED_EPOCH) / 60 ))',
        '    rem=$(( SIM_DEADLINE_EPOCH - now ))',
        '    [ "$rem" -ge 0 ] || rem=0',
        '    done_count=$(find "$SIM_RUN_DIR/.done" -maxdepth 1 -type f 2>/dev/null | wc -l | tr -dc 0-9)',
        '    line=$(printf "sim_jobs heartbeat: %s %d min elapsed, %s/%d targets done, %ds left" '
        '"$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$elapsed_min" "${done_count:-0}" "$total" "$rem")',
        '    printf "%s\\n" "$line" > "$SIM_RUN_DIR/heartbeat" 2>/dev/null || true',
        '    printf "%s\\n" "$line" >&2',
        "  done",
        ") &",
        "HB_PID=$!",
        "cleanup() {",
        "  rc=$?",
        '  kill "$HB_PID" 2>/dev/null || true',
        '  wait "$HB_PID" 2>/dev/null || true',
        '  [ -e "$SIM_RUN_DIR/.capped" ] && rc=124',
        '  if [ ! -e "$SIM_RUN_DIR/result.json" ]; then',
        '    st="failed"',
        '    [ "$rc" -eq 0 ] && st="finished"',
        '    [ "$rc" -eq 75 ] && st="refused"',
        '    [ "$rc" -eq 124 ] && st="capped"',
        '    printf \'{"status": "%s", "exit": %d, "finished_utc": "%s"}\\n\' '
        '"$st" "$rc" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" > "$SIM_RUN_DIR/result.json" 2>/dev/null || true',
        "  fi",
        f"  exec 8>>{q(SIM_PROJECTS)}/.mirror.lock",
        "  flock -w 60 8 || true",
        '  for t in "${TARGETS[@]}"; do',
        f'    git -C {q(mirror)} worktree remove --force {q(run_dir)}/"$t" 2>/dev/null || true',
        "  done",
        f"  git -C {q(mirror)} worktree prune 2>/dev/null || true",
        "  flock -u 8 2>/dev/null || true",
        "  exit $rc",
        "}",
        "trap cleanup EXIT",
        f"exec 9>>{q(SIM_PROJECTS)}/.mirror.lock",
        "bounded flock 9",
        f"[ -d {q(mirror)} ] || bounded git clone -q --bare --filter=blob:none {q(origin)} {q(mirror)}",
        f"git -C {q(mirror)} remote set-url origin {q(origin)}",
        f"bounded git -C {q(mirror)} fetch -q origin {q(commit)}",
        'for t in "${TARGETS[@]}"; do',
        f'  bounded git -C {q(mirror)} worktree add -q --detach {q(run_dir)}/"$t" {q(commit)}',
        "done",
        "flock -u 9",
        # Ensure pinned Verilator 5.054 is installed once under /data/fes-verilator.
        f"exec 7>>{q(SIM_PROJECTS)}/.verilator.lock",
        "bounded flock 7",
        f'FIRST_WT={q(run_dir)}/"${{TARGETS[0]}}"',
        f'bounded bash "$FIRST_WT/scripts/ci_verilator.sh" {q(VERILATOR_INSTALL)} {q(VERILATOR_BUILD)}',
        "flock -u 7",
        # Bound per-target internal build parallelism (Verilator -j and Python os.cpu_count)
        # so concurrent xargs workers cannot oversubscribe host CPUs or RAM.
        'cat > "$SIM_RUN_DIR/.bin/verilator" <<\'VERILATOR_WRAP_EOF\'',
        "#!/usr/bin/env bash",
        "set -euo pipefail",
        'cap="${SIM_INNER_JOBS:-0}"',
        'if ! [[ "$cap" =~ ^[1-9][0-9]*$ ]]; then',
        '  exec "$SIM_REAL_VERILATOR" "$@"',
        "fi",
        "clamp() {",
        '  local n="$1"',
        '  if [[ "$n" =~ ^[0-9]+$ ]] && { [ "$n" -eq 0 ] || [ "$n" -gt "$cap" ]; }; then',
        '    printf "%s" "$cap"',
        "  else",
        '    printf "%s" "$n"',
        "  fi",
        "}",
        "args=()",
        'while [ "$#" -gt 0 ]; do',
        '  case "$1" in',
        "    -j|--build-jobs|--verilate-jobs)",
        '      args+=("$1")',
        '      if [ "$#" -ge 2 ]; then',
        '        args+=("$(clamp "$2")")',
        "        shift 2",
        "        continue",
        "      fi",
        "      ;;",
        "    -j[0-9]*)",
        '      args+=("-j$(clamp "${1#-j}")")',
        "      shift",
        "      continue",
        "      ;;",
        "    --build-jobs=*)",
        '      args+=("--build-jobs=$(clamp "${1#--build-jobs=}")")',
        "      shift",
        "      continue",
        "      ;;",
        "    --verilate-jobs=*)",
        '      args+=("--verilate-jobs=$(clamp "${1#--verilate-jobs=}")")',
        "      shift",
        "      continue",
        "      ;;",
        "    *)",
        '      args+=("$1")',
        "      ;;",
        "  esac",
        "  shift",
        "done",
        'if [ "${#args[@]}" -gt 0 ]; then',
        '  exec "$SIM_REAL_VERILATOR" "${args[@]}"',
        "else",
        '  exec "$SIM_REAL_VERILATOR"',
        "fi",
        "VERILATOR_WRAP_EOF",
        'chmod 0755 "$SIM_RUN_DIR/.bin/verilator"',
        'cat > "$SIM_RUN_DIR/.py/sitecustomize.py" <<\'SITECUSTOMIZE_EOF\'',
        "import os",
        "try:",
        '    _n = int(os.environ.get("SIM_INNER_JOBS", "0") or "0")',
        "except ValueError:",
        "    _n = 0",
        "if _n > 0:",
        "    os.cpu_count = lambda: _n",
        "SITECUSTOMIZE_EOF",
        f"export SIM_INNER_JOBS={inner_cap}",
        f"export SIM_REAL_VERILATOR={q(VERILATOR_INSTALL)}/bin/verilator",
        'export SIM_VERILATOR="$SIM_RUN_DIR/.bin/verilator"',
        f'export PATH="$SIM_RUN_DIR/.bin:{q(VERILATOR_INSTALL)}/bin:$PATH"',
        f"export VERILATOR_ROOT={q(VERILATOR_INSTALL)}/share/verilator",
        'export PYTHONPATH="$SIM_RUN_DIR/.py${PYTHONPATH:+:$PYTHONPATH}"',
        # Make simulation targets enforce require_local_sim and reject shared cache vars.
        "unset FES_TOOLCHAIN_CACHE_ROOT CACHE_ROOT",
        f'bounded xargs -P {int(jobs)} -I{{}} bash -c \'',
        '  set -o pipefail',
        '  t="$1"',
        '  rem=$(( SIM_DEADLINE_EPOCH - $(date +%s) ))',
        '  if [ "$rem" -le 0 ]; then',
        '    echo "<<< CAPPED $t (time cap reached before start)" >&2',
        '    touch "$SIM_RUN_DIR/.capped"',
        '    exit 255',
        '  fi',
        '  echo ">>> starting $t (${rem}s remaining)" >&2',
        '  if [ -f "$SIM_RUN_DIR/$t/sources/misteross/scripts/verilator_jobs.py" ]; then',
        '    sim_cmd=(python3 "$SIM_RUN_DIR/$t/sources/misteross/scripts/verilator_jobs.py" run --stay --label "$t" -- make -C "$SIM_RUN_DIR/$t/sources/misteross" VERILATOR="$SIM_VERILATOR" "$t")',
        '  else',
        '    sim_cmd=(make -C "$SIM_RUN_DIR/$t/sources/misteross" VERILATOR="$SIM_VERILATOR" "$t")',
        '  fi',
        f'  if timeout --signal=TERM --kill-after={KILL_GRACE_SECONDS} "$rem" '
        '"${sim_cmd[@]}" > "$SIM_RUN_DIR/$t.log" 2>&1; then',
        '    touch "$SIM_RUN_DIR/.done/$t"',
        '    echo "<<< PASS $t" >&2',
        '  else',
        '    rc=$?',
        '    touch "$SIM_RUN_DIR/.done/$t"',
        '    if [ "$rc" -eq 124 ]; then',
        '      touch "$SIM_RUN_DIR/.capped"',
        '      echo "<<< CAPPED $t (time cap reached)" >&2',
        '      exit 255',
        '    fi',
        '    echo "<<< FAIL $t (exit $rc, last 40 lines):" >&2',
        '    tail -n 40 "$SIM_RUN_DIR/$t.log" >&2',
        '    exit "$rc"',
        '  fi',
        '\' _ {} < <(printf "%s\\n" "${TARGETS[@]}")',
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


def _select_host(asked: str, deadline: float, targets: list[str], commit: str, *,
                 allow_burst: bool = False) -> tuple[str, list[dict]] | int:
    woke: set[str] = set()
    while True:
        left = max(deadline - time.monotonic(), 1.0)
        if asked == "auto":
            host, probes, clean = pick(timeout=min(30.0, left), allow_burst=allow_burst)
            if clean and host is not None:
                return host, probes
            if allow_burst:
                for bhost in active_burst_hosts():
                    if bhost in woke:
                        continue
                    bprobe = next((p for p in probes if p["host"] == bhost), None)
                    if bprobe is not None and "error" not in bprobe:
                        continue
                    woke.add(bhost)
                    if _wake_burst_host(bhost, deadline):
                        refreshed = probe(bhost, timeout=min(30.0, max(deadline - time.monotonic(), 1.0)))
                        probes = [p for p in probes if p["host"] != bhost] + [refreshed]
                        if is_clean_ready(refreshed):
                            return bhost, probes
            # No clean host and burst is unavailable or busy: fall back to a local
            # host with >= 16 GiB free RAM rather than stalling indefinitely.
            fallback = [p for p in probes if p["host"] in LOCAL_HOSTS and can_share_local(p)]
            if fallback:
                best = max(fallback, key=_rank_sim_host)
                return best["host"], probes
        else:
            probes = [probe(asked, timeout=min(30.0, left))]
            if "error" in probes[0] and asked in BURST_HOSTS and asked not in woke:
                woke.add(asked)
                if _wake_burst_host(asked, deadline):
                    probes = [probe(asked, timeout=min(30.0, max(deadline - time.monotonic(), 1.0)))]
            if ("error" not in probes[0]
                    and not ("verilator" in probes[0] and not probes[0].get("verilator"))
                    and probes[0]["available_kib"] >= MIN_SIM_RAM_GIB * 1024 ** 2):
                return asked, probes

        if all("error" in p for p in probes):
            err = "; ".join(p["error"] for p in probes)
            print("sim_jobs: no build host answered: " + err, file=sys.stderr, flush=True)
            notify({"host": None, "targets": targets, "commit": commit,
                    "finished_utc": datetime.now(timezone.utc).isoformat(),
                    "status": "remote-failed", "exit": 255, "error": err})
            return 255
        if time.monotonic() >= deadline:
            print("sim_jobs: time cap reached waiting for a simulation host; nothing was started",
                  file=sys.stderr, flush=True)
            notify({"host": None, "targets": targets, "commit": commit,
                    "finished_utc": datetime.now(timezone.utc).isoformat(),
                    "status": "capped", "exit": 124})
            return 124
        print(f"sim_jobs: no simulation host has enough headroom; probing again in {REPROBE_SECONDS} s",
              file=sys.stderr, flush=True)
        time.sleep(max(0.0, min(REPROBE_SECONDS, deadline - time.monotonic())))


def remote(host: str, revision: str, cores: list[str], explicit_targets: list[str], *,
           tier: str = "full", jobs: int | None = None, cap_minutes: float = DEFAULT_CAP_MINUTES,
           allow_burst: bool = False) -> int:
    if host != "auto" and host not in HOSTS:
        raise SystemExit(f"unknown simulation host {host!r}; one of {', '.join(HOSTS)}")
    targets = expand_targets(cores, explicit_targets, tier=tier)
    commit = resolve_pushed(revision)
    origin = subprocess.check_output(["git", "-C", str(REPO), "remote", "get-url", "origin"], text=True).strip()
    if url_has_credentials(origin):
        raise SystemExit("origin's URL carries credentials; give remote hosts a plain URL")
    started = time.monotonic()
    deadline = started + cap_minutes * 60.0

    def interrupt(number, _frame):
        raise Cancelled(number)

    choosing = {sig: signal.signal(sig, interrupt) for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP)}
    try:
        selected = _select_host(host, deadline, targets, commit, allow_burst=allow_burst)
    except Cancelled as cancelled:
        notify({"host": None, "targets": targets, "commit": commit,
                "finished_utc": datetime.now(timezone.utc).isoformat(),
                "status": "cancelled", "exit": 128 + cancelled.number})
        return 128 + cancelled.number
    finally:
        for sig, handler in choosing.items():
            signal.signal(sig, handler)

    if isinstance(selected, int):
        return selected
    selected_host, probes = selected
    chosen = next(p for p in probes if p["host"] == selected_host)
    cpus = max(int(chosen.get("cpus", 2)), 1)
    available_kib = int(chosen.get("available_kib", 0))
    parallel, inner_jobs = plan_parallelism(targets, cpus, available_kib, jobs=jobs)
    stamp = datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%SZ")
    remaining = max(cap_minutes - (time.monotonic() - started) / 60.0, 1.0 / 60.0)
    deadline_epoch = time.time() + remaining * 60.0
    script, run_dir = remote_script(
        commit=commit, host=selected_host, home=chosen["home"], targets=targets,
        origin=origin, stamp=stamp, jobs=parallel, inner_jobs=inner_jobs,
        cap_minutes=remaining, deadline_epoch=deadline_epoch,
    )
    print(f"sim_jobs: running {len(targets)} target(s) on {selected_host} (-P {parallel}, "
          f"inner -j {inner_jobs}, cap {remaining:.1f} min, {run_dir})", file=sys.stderr, flush=True)
    target_cmd = ["bash", "-s"] if selected_host == local_host() else [*SSH, selected_host, "bash -s"]
    cancelled: list[int] = []

    def cancel(number, _frame):
        cancelled.append(number)

    previous = {sig: signal.signal(sig, cancel) for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP)}
    try:
        dispatched = _dispatch(target_cmd, script)
        capped = False
        while dispatched.poll() is None and not cancelled:
            if time.time() >= deadline_epoch + KILL_GRACE_SECONDS + 30:
                capped = True
                break
            time.sleep(0.5)
        if cancelled or capped:
            stop = (f"for i in $(seq 30); do [ -e {shlex.quote(run_dir)}/run.pid ] && break; sleep 0.5; done; "
                    f"read pid start < {shlex.quote(run_dir)}/run.pid 2>/dev/null && "
                    f"[ \"$(cut -d' ' -f22 /proc/$pid/stat 2>/dev/null)\" = \"$start\" ] && "
                    "{ kill -TERM $(ps -o pid= --ppid $pid) 2>/dev/null; kill -TERM $pid; }")
            stopper = ["bash", "-s"] if selected_host == local_host() else [*SSH, selected_host, "bash -s"]
            try:
                subprocess.run(stopper, input=stop + "\n", text=True, timeout=30, check=False)
            except (subprocess.TimeoutExpired, OSError):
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

    print(f"sim_jobs: {selected_host}:{run_dir} (exit {code})", file=sys.stderr)
    outcome_status = (
        "cancelled" if cancelled
        else {0: "finished", 75: "refused", 124: "capped", 255: "remote-failed"}.get(code, "failed")
    )
    notify({
        "host": selected_host,
        "targets": targets,
        "commit": commit,
        "run_dir": run_dir,
        "finished_utc": datetime.now(timezone.utc).isoformat(),
        "status": outcome_status,
        "exit": code,
    })
    return code


def status() -> int:
    hosts = LOCAL_HOSTS + active_burst_hosts()
    for host in hosts:
        p = probe(host, timeout=10)
        if "error" in p:
            print(f"{host}: offline/error ({p['error']})")
            continue
        gib = p["available_kib"] // (1024 ** 2)
        state = "ready" if is_clean_ready(p) else "busy"
        verilator = "verilator" if p.get("verilator") else "no verilator"
        print(f"{host}: {state} ({gib} GiB free, load {p['load_1m']}/{p['cpus']} CPUs, "
              f"{p['held_quartus_slots']} Quartus slot(s), "
              f"{p.get('held_verilator_slots', 0)} Verilator slot(s), {verilator})")
    return 0


def _positive_float(text: str) -> float:
    value = float(text)
    if not math.isfinite(value) or value <= 0:
        raise argparse.ArgumentTypeError(f"must be a finite positive number, not {text}")
    return value


def _positive_int(text: str) -> int:
    value = int(text)
    if value <= 0:
        raise argparse.ArgumentTypeError(f"must be positive, not {text}")
    return value


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = parser.add_subparsers(dest="action", required=True)
    sub.add_parser("status", help="probe simulation hosts")
    p_pick = sub.add_parser("pick", help="choose a simulation host")
    p_pick.add_argument("--burst", action=argparse.BooleanOptionalAction, default=False,
                        help="also consider the paid cloud burst host when local hosts are busy")
    p_pick.add_argument("--json", action="store_true")
    p_rem = sub.add_parser("remote", help="run Verilator targets on a build host")
    p_rem.add_argument("--host", default="auto")
    p_rem.add_argument("--commit", default="HEAD")
    p_rem.add_argument("--core", nargs="+", default=[], help="core family names from scripts/ci_simulations.py")
    p_rem.add_argument("--tier", choices=ci_simulations.TIERS, default="full")
    p_rem.add_argument("--jobs", type=_positive_int, default=None, help="parallel targets on the chosen host")
    p_rem.add_argument("--cap-minutes", type=_positive_float, default=DEFAULT_CAP_MINUTES)
    p_rem.add_argument("--burst", action=argparse.BooleanOptionalAction, default=False,
                       help="wake and spill to the paid fes-gcp-burst when local hosts are busy")
    p_rem.add_argument("targets", nargs=argparse.REMAINDER)

    args = parser.parse_args(argv)
    if args.action == "status":
        return status()
    if args.action == "pick":
        host, probes, ready = pick(allow_burst=args.burst)
        if host is None and not args.json:
            raise SystemExit("no simulation host answered: " + "; ".join(p["error"] for p in probes))
        print(json.dumps({"host": host, "ready": ready, "probes": probes}, indent=2) if args.json
              else host + ("" if ready else " (busy: remote would share local, or wake burst with --burst)"))
        return 0
    explicit = list(args.targets)
    if explicit[:1] == ["--"]:
        explicit = explicit[1:]
    return remote(
        args.host, args.commit, args.core, explicit,
        tier=args.tier, jobs=args.jobs, cap_minutes=args.cap_minutes,
        allow_burst=args.burst,
    )


if __name__ == "__main__":
    raise SystemExit(main())
