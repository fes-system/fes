#!/usr/bin/env python3
"""lander-hilq: plain-script kit HIL auto-queue for fes-system/fes (no AI in the loop).
  hilq.py tick [--dry-run]   classify open PRs, build kit-sw heads, dispatch HIL runs, collect verdicts, write board
  hilq.py status             print board
State: ~/lander-hilq/queue.json (per PR, per head). Overrides: overrides.json. Board: board.txt + ~/lander-poller/hil-board.json."""
import json, os, re, subprocess, sys, time, fcntl, datetime, hashlib, shutil
from pathlib import Path
from hil_paths import software_path, abi_path, IGNORED
import org_hilq
import hil_pc386
from baseline import hstate as baseline_hstate
from de25_hilq import kit_target as de25_kit_target, selected_kits, de25_producer, fesos_path
from de25_pool import (check as check_de25_pool, available_boards as de25_available, choose_board as de25_choose,
                       refusal as de25_refusal, BOARDS as DE25_BOARDS, OUT_OF_DISPATCH as DE25_OUT_OF_DISPATCH,
                       eligible_boards as de25_eligible, board_capabilities as de25_capabilities, _keep_out as de25_keep_out)
Q = Path(os.environ.get("HILQ_HOME", Path.home() / "lander-hilq")); QF = Q / "queue.json"; GATE = Path.home() / "lander-poller/gate.log"
KS = Path.home() / "kit-status"
FHL = Path.home() / "fes-hil/locks"
KITS = {"A": {"lock": KS / "kitA.lock", "status": KS / "kitA-STATUS.md"},
        "B": {"lock": Path.home() / "tmp/lander-kitB.lock", "status": KS / "kitB-STATUS.md"},
        # legacy J8G-only entry (kept for tests/lock probes); DE25 dispatch goes through de25_pool, see DE25_RUN
        "D25": {"lock": KS / "de25-TRWU8J8G-STATUS.lock", "status": KS / "de25-TRWU8J8G-STATUS.md"}}
# 2026-12-10 (#133): DE25 kits are equivalent. label = the kit name shown to people and recorded as e["kit"]
# (short board serial, e.g. J8G/CBL or a joined kit); kit_arg = the runner's own kit selector (J8G keeps its historical "D25"
# runner id); runner = exact-head runner script for that board. "D25" stays the internal pool wire token.
# Joined kits are not in DE25_RUN; de25_run() builds their entry from the live pool.
DE25_RUN = {"TRWU8J8G": {"label": "J8G", "kit_arg": "D25", "runner": "hil-de25-core.sh"},
            "TRWU8CBL": {"label": "CBL", "kit_arg": "CBL", "runner": "hil-de25-cbl.sh"}}
def de25_run(board):
    """Runner entry of a DE25 kit. A kit that joined the pool by itself (kit_join.py) goes by its short serial."""
    if board in DE25_RUN: return DE25_RUN[board]
    info = DE25_BOARDS.get(board) or {}
    if not info.get("joined"): return None
    return {"label": info["short"], "kit_arg": info["short"], "runner": "hil-de25-core.sh"}
def claimed_kit(run_dir):
    """Label of the kit the pool gave a run that was dispatched without one ("POOL"); None until it has a kit."""
    try: token = (Path(run_dir) / "claimed-kit").read_text().strip()
    except OSError: return None
    return next((run["label"] for run in map(de25_run, DE25_BOARDS) if run and run["kit_arg"] == token), token or None)
def settle_kit(e):
    """Record the kit and baseline of a run that waited for any kit, once the pool has given it one."""
    if e.get("kit") != "POOL": return
    kit = claimed_kit(e["run_dir"])
    if not kit: return
    baseline = json.loads((Path(e["run_dir"]) / "baseline.json").read_text())
    e.update(kit=kit, baseline=baseline, baseline_id=baseline_id(baseline))
def de25_last_runs():
    """{kit label: start of its newest dispatched run}, from the run directories <pr>-<head8>-<kit>-<date>-<time>."""
    last = {}
    try:
        for p in (Q / "runs").iterdir():
            f = p.name.split("-")
            if len(f) != 5 or not f[0].isdigit(): continue
            kit = claimed_kit(p) if f[2] == "POOL" else f[2]
            if kit: last[kit] = max(last.get(kit, ""), f[3] + f[4])
    except OSError: pass
    return last
def de25_choice(mode, free, switch=None, *, needs_serial=False):
    """The free DE25 kit for a job. An HDMI job gets the capture kit. For any other job, including
    an unset mode (the pool default is network), the kits without HDMI capture are equal, those
    that joined by themselves too (when they have a verified USB-serial console for serial jobs):
    the one whose last run is oldest goes first, and the capture kit takes the job only when none of them can.
    A kit may be held by its person or have no Menu, so ask it."""
    if mode not in ("network", "none", None):
        board = de25_choose(mode, free, switch, needs_serial=needs_serial)
        return board if board and not de25_keep_out(DE25_BOARDS[board]) else None
    boards = DE25_BOARDS.copy(); last = de25_last_runs()
    order = [b for b in de25_eligible(mode, switch, boards=boards, joined_kits=True, needs_serial=needs_serial)
             if b in free and de25_run(b)]
    capture = {b for b in order if "hdmi_capture" in de25_capabilities(b, switch, boards=boards)}
    order.sort(key=lambda b: (b in capture, last.get(de25_run(b)["label"], "")))
    return next((b for b in order if not de25_keep_out(boards[b])), None)
# 2026-11-23 resume audit: manual jobs claim kits with the shared fes-hil lock set (the same paths as
# ~/fes-hil/bin/release-stale-claim.py; DE10 manual holders take kit-status/kitX.lock + fes-hil/locks/lander-kitX.lock,
# D25 jobs run hil-de25-core.sh which takes both STATUS locks). Dispatch treats a holder of ANY of these as busy.
# Checked without acquiring (see lock_held), so a probe never makes a manual job's `flock -n` fail.
for _k in ("A", "B"):
    KITS[_k]["locks"] = (KS / f"kit{_k}.lock", KS / f"kit{_k}-STATUS.md.lock", FHL / f"lander-kit{_k}.lock",
                         FHL / f"kit{_k}.lock", Path.home() / f"tmp/lander-kit{_k}.lock")
KITS["D25"]["locks"] = (KS / "de25-TRWU8J8G-STATUS.lock", KS / "de25-TRWU8J8G-STATUS.md.lock", FHL / "de25-j8g.lock")
for _k in KITS:
    if KITS[_k]["lock"] not in KITS[_k]["locks"]: KITS[_k]["locks"] = (KITS[_k]["lock"],) + KITS[_k]["locks"]
MANUAL_JOBS = Path.home() / "lander-watch/jobs"
DRY = "--dry-run" in sys.argv
now = lambda: datetime.datetime.now().astimezone().strftime("%F %T %Z")
RUNNER = {"kit-sw": "hil-run.sh", "core": "hil-core.sh", "core+sw": "hil-core.sh",
          "de25-core": "hil-de25-core.sh", "de25-fesos": "hil-de25-fesos.sh"}

def sh(*a, check=False):
    r = subprocess.run(a, capture_output=True, text=True);
    if check and r.returncode: raise RuntimeError(f"{a}: {r.stderr[:300]}")
    return r
def unit_active(u): return sh("systemctl", "--user", "is-active", u).stdout.strip() in ("active", "activating")
def active_units(prefix):
    out = sh("systemctl", "--user", "list-units", "--plain", "--no-legend", "--state=active,activating", f"{prefix}*").stdout
    return [l.split()[0] for l in out.splitlines() if l.strip()]
def start_unit(u, *args):
    """systemd-run --user --unit=u ARGS. Clears a leftover inactive/failed unit of the same name first;
    if the unit is still active, or systemd-run fails (e.g. 'unit exists'), log and return False instead of crashing the tick."""
    name = u if u.endswith(".service") else u + ".service"
    show = sh("systemctl", "--user", "show", name, "-p", "LoadState", "-p", "ActiveState").stdout
    props = dict(l.split("=", 1) for l in show.splitlines() if "=" in l)
    if props.get("LoadState") == "loaded":
        if props.get("ActiveState") in ("inactive", "failed"): sh("systemctl", "--user", "reset-failed", name)
        else: gate(f"unit {name} already {props.get('ActiveState')}; skipped start"); return False
    r = sh("systemd-run", "--user", f"--unit={u}", *args)
    if r.returncode: gate(f"unit {name} start failed, skipped: {r.stderr.strip()[:200]}"); return False
    return True
def gate(msg):
    line = f"{now()} hilq {msg}"; print(line)
    if not DRY:
        with GATE.open("a") as f: f.write(line + "\n")

def baseline_transaction_kits(path):
    tx = json.loads(path.read_text())
    kits = tx['kits']
    if not isinstance(kits, list) or not kits or any(k not in ('A', 'B') for k in kits):
        raise ValueError('invalid baseline kits')
    return set(kits)

def baseline_rollback_scope(proc=Path('/proc')):
    """Return None if no rollback is seen, otherwise its kits (or both if uncertain)."""
    found = False
    kits = set()
    try:
        for pid in proc.iterdir():
            if not pid.name.isdigit(): continue
            try:
                args = (pid / 'cmdline').read_bytes().decode().split('\0')
                for i, arg in enumerate(args):
                    name = Path(arg).name
                    if name == 'baseline.py' and args[i + 1:i + 2] == ['rollback']:
                        index = i + 2
                    elif name == 'rollback-baseline.sh':
                        index = i + 1
                    else: continue
                    found = True
                    if index >= len(args) or not args[index] or args[index].startswith('-'):
                        return {'A', 'B'}
                    path = Path(args[index])
                    if not path.is_absolute(): path = (pid / 'cwd').resolve() / path
                    if path.is_dir(): path /= 'transaction.json'
                    kits |= baseline_transaction_kits(path)
            except FileNotFoundError:
                if found: return {'A', 'B'}
                continue  # process exited while being inspected
            except (OSError, UnicodeError, ValueError, KeyError, TypeError, json.JSONDecodeError):
                return {'A', 'B'}
    except OSError:
        return {'A', 'B'}
    return kits if found else None

def baseline_hold_scope(de10_held, transactions):
    """Return blocked dispatch slots for the DE10 baseline lock."""
    if not de10_held: return set()
    rollback = baseline_rollback_scope()
    if rollback is not None: return rollback
    try:
        directories = sorted((p for p in transactions.iterdir() if p.is_dir()), reverse=True)
        if directories:
            path = directories[0] / 'transaction.json'
            tx = json.loads(path.read_text())
            age = time.time() - path.stat().st_mtime
            state = tx['state']
            if (isinstance(state, str) and state and state not in {'PROMOTED', 'ROLLED_BACK', 'ROLLBACK_FAIL'}
                    and 0 <= age <= 24 * 60 * 60):
                return baseline_transaction_kits(path)
    except (OSError, ValueError, KeyError, TypeError, json.JSONDecodeError):
        pass
    return {'A', 'B'}

def baseline_change(old, new):
    """Called at publication/rollback, and by tick for externally changed baselines."""
    if old == new: return
    if not DRY and GATE.exists() and not Path(str(GATE) + ".bak-promote").exists():
        shutil.copy2(GATE, str(GATE) + ".bak-promote")
    gate("BASELINE_CHANGE " + json.dumps({"old": old, "new": new}, sort_keys=True))
    if not DRY:
        marker = Q / "tmp/baseline-seen.json"
        if marker.exists() and not Path(str(marker) + ".bak-promote").exists():
            shutil.copy2(marker, str(marker) + ".bak-promote")
        tmp = marker.with_suffix(".tmp")
        tmp.write_text(json.dumps(new, sort_keys=True)); os.replace(tmp, marker)

def observe_baseline():
    current = json.loads((Q / "current.json").read_text())
    marker = Q / "tmp/baseline-seen.json"
    previous = json.loads(marker.read_text()) if marker.exists() else None
    baseline_change(previous, current)
    return current

def baseline_id(baseline):
    return hashlib.sha256(json.dumps(baseline, sort_keys=True).encode()).hexdigest()
# pc386/i386 require DE10 FreeDOS HIL, plus the normal DE25 lane when routed there.
PC386 = re.compile(r"pc386|i386", re.I)
PC386_PRODUCER = "cores/fes-pc386/tools/build_pc386_product.py"
DOCS_ONLY = re.compile(r"(^docs/|\.md$)")
MISTEROSS_TOOLING = re.compile(r"(^|/)misteross/(?:scripts/|(?:.*/)?sim/)")
EXEMPT_PATH = re.compile(r"(?:^docs/|\.md$|^tools?/|^scripts/|^\.github/|nextpnr|yosys|mistral)|" + MISTEROSS_TOOLING.pattern)
CORE_PATH = re.compile(r"((^|/)misteross(?:/|$)|(^|/)(cores?|rtl|fpga)/|\.(?:qsf|svh?|vhdl?|vh?)$)")
ABI_TITLE = re.compile(r"(?:\b(?:bump|add|extend|introduce|new|support)\b.*\b(?:ABI|capabilit(?:y|ies))\b|\b(?:ABI|capabilit(?:y|ies))\b.*\b(?:bump|add|extend|introduce|new)\b)", re.I)
def pc386_pr(title, files):
    """pc386/i386 by title or by any non-docs/non-test path. Docs/test-only PRs are not pc386 work."""
    kit_facing = [f for f in files if not DOCS_ONLY.search(f) and not IGNORED.search(f) and not MISTEROSS_TOOLING.search(f)]
    if not kit_facing: return False
    return bool(PC386.search(title or "")) or any(PC386.search(f) for f in kit_facing)
def classify(pr):
    files = [f["path"] for f in pr.get("files") or []]
    labels = [l.get("name", "") for l in pr.get("labels") or []]
    if pr["isDraft"]: return "draft", "draft PR"
    if any(l.get("name") == "lane:deano" for l in pr.get("labels") or []): return "draft", "lane:deano (owner-held; hilq skips)"
    if files and PC386.search((pr.get("title") or "") + " " + " ".join(files)) and all(DOCS_ONLY.search(f) or IGNORED.search(f) for f in files):
        return "exempt", "pc386/i386 docs or tests only"
    d25 = de25_kit_target(files, labels) == "D25"
    d25_seal = de25_producer(files, labels) is not None
    fesos_in_files = any(fesos_path(f) for f in files if not IGNORED.search(f) and not DOCS_ONLY.search(f))
    if pc386_pr(pr["title"], files):
        if fesos_in_files:
            return ("mixed-fesos", "mixed PR touches bare-metal FesOS (platform/embedded/) and pc386; requires per-cell HIL evidence (set overrides.json to run a specific cell)")
        rel = [f for f in files if not IGNORED.search(f) and not DOCS_ONLY.search(f)]
        combined = any(software_path(f) or abi_path(f) for f in rel) or bool(ABI_TITLE.search(pr["title"]))
        return ("core+sw" if combined else "core", "DE10 pc386 FreeDOS prompt and verified restore" + ("; also DE25 HIL" if d25 else ""))
    rel = [f for f in files if not EXEMPT_PATH.search(f) and not IGNORED.search(f)]
    if not rel and not d25: return "exempt", "docs/tooling/nextpnr/yosys/mistral only"
    core = any(CORE_PATH.search(f) for f in rel)
    software = any(software_path(f) for f in rel)
    fesos = any(fesos_path(f) for f in rel)
    other_software = any(software_path(f) and not fesos_path(f) for f in rel)
    other_hil = core or d25_seal or other_software or any(abi_path(f) for f in rel) or bool(ABI_TITLE.search(pr["title"]))
    if fesos and other_hil:
        return ("mixed-fesos", "mixed PR touches bare-metal FesOS (platform/embedded/) plus other kit-facing paths; requires per-cell HIL evidence (set overrides.json to run a specific cell)")
    if fesos: return "de25-fesos", "DE25 bare-metal FesOS change: build UPLOAD.BIN and run Contract 5 HIL on a serial DE25 kit"
    if (core and software) or any(abi_path(f) for f in rel) or ABI_TITLE.search(pr["title"]):
        return ("core+sw", "core/software or ABI/capability change: needs sealed core plus PR host/kit software")
    if core: return ("core", "DE25 Quartus core change" if d25 else "FPGA core change: needs sealed Quartus package")
    if d25_seal: return "de25-core", "DE25 package/image change: Quartus Pro exact-head run on a DE25 kit"
    if software: return "kit-sw", ""
    return "exempt", "no kit-facing paths"
def effective_classification(pr, override=None):
    """Apply overrides.json kind/why and decide whether the PR routes to the pc386 lane."""
    override = override or {}
    kind, why = classify(pr)
    if override.get("kind"):
        kind = override["kind"]
    why = override.get("why", why)
    files = [f["path"] for f in pr.get("files") or []]
    is_pc386 = kind in ("core", "core+sw") and pc386_pr(pr.get("title"), files)
    return kind, why, is_pc386
def board_state(e):
    # Render from the same fields queue.json holds: kind, build, run, history.
    k, b, r = e["kind"], e.get("build"), e.get("run")
    h = (e.get("history") or [{}])[-1]
    if entry_held(e):
        reason = hold_reason(e)
        suffix = "; run=none after NOTSTARTED" if e.get("held_notstarted") else ""
        return f"HIL hold: {reason}{suffix}"
    if k == "draft": return f"draft (not HIL-ready: {e.get('why','draft PR')})"
    if k == "exempt": return f"HIL exempt: {e['why']}"
    if k == "mixed-fesos": return f"HIL hold: {e['why']}"
    if e.get("pc386_cells"):
        cells = e["pc386_cells"]
        details = ", ".join(f"{name}: {cell.get('run', 'none')}" for name, cell in cells.items())
        if all(cell.get("run") == "pass" and cell.get("head") == e["head"] for cell in cells.values()):
            return f"[{k}] HIL PASS @ {e['head'][:8]} ({details})"
        if r == "fail":
            return f"[{k}] HIL FAIL @ {e['head'][:8]} ({details})"
        if b == "failed":
            return f"[{k}] blocked: build failed ({e.get('build_err', '')[:80]}; {details})"
        return f"[{k}] waiting on HIL @ {e['head'][:8]} ({details})"
    if r == "running" and e.get("kit") == "POOL": return f"[{k}] waiting on HIL (waiting for any free DE25 kit, {e.get('run_dir')})"
    if r == "running": return f"[{k}] waiting on HIL (running kit {e.get('kit')}, {e.get('run_dir')})"
    if r == "queued": return f"[{k}] waiting on HIL (queued" + (f"; {e.get('last_note','')[-80:]})" if e.get("last_note") else ")")
    if backoff_active(e): return f"[{k}] HIL back-off: {e.get('notstarted_reason', 'NOTSTARTED retry delayed')}"
    if r == "fail" and e.get("autofix"): return f"[{k}] HIL FAIL x2 @ {e['head'][:8]}: Codex fix {e['autofix']}"
    if r in ("pass", "fail"): return f"[{k}] HIL {r.upper()} @ {e['head'][:8]} kit {h.get('kit')} ({h.get('dir')})"
    if b == "ready": return f"[{k}] build ready @ {e['head'][:8]}; HIL not queued yet"
    if b == "waiting for sealed core": return f"[{k}] waiting for sealed core @ {e['head'][:8]}" + (f" (seal {e['seal_unit']})" if e.get("seal_unit") else "")
    if b in ("building", "sealing"): return f"[{k}] blocked: {b} for {e['head'][:8]}"
    if b == "failed": return f"[{k}] blocked: build failed ({e.get('build_err','')[:80]})"
    if k in ("core", "core+sw"): return f"[{k}] blocked: build {b or 'missing'} ({e['why']})"
    return f"[{k}] blocked: build not started for {e['head'][:8]}"

def entry_held(e):
    return bool(e.get("external") or e.get("hold"))

def hold_reason(e):
    reason = e.get("hold_reason") or e.get("why")
    if reason: return str(reason)
    value = e.get("hold") or e.get("external")
    return str(value) if isinstance(value, str) else "manual hold"

def dispatchable(e):
    return e.get("run") == "queued" and e.get("kind") not in ("exempt", "mixed-fesos") and not entry_held(e)

def dispatch_queue(entries):
    return [(n, e) for n, e in entries.items() if dispatchable(e)]

def hold_notstarted(e, note):
    if not entry_held(e): return False
    e.update(run="none", last_note=note, held_notstarted=True)
    return True

NOTSTARTED_DELAYS = (240, 480, 960, 1800)

def backoff_active(e, now=None):
    until = e.get("notstarted_until")
    return until is not None and (time.time() if now is None else now) < float(until)

def should_queue_hil(e, now=None):
    return (e.get("kind") in ("kit-sw", "core+sw", "core", "de25-core", "de25-fesos") and e.get("build") == "ready"
            and e.get("run") == "none" and not entry_held(e) and not backoff_active(e, now))

def queue_hil(e, now=None):
    if not should_queue_hil(e, now): return False
    e["run"] = "queued"
    e.pop("held_notstarted", None)
    return True

def notstarted_fingerprint(run_dir, note):
    observed = Path(run_dir) / "observed-state.json" if run_dir else None
    if observed and observed.exists():
        try:
            state = json.loads(observed.read_text())
            material = json.dumps(state, sort_keys=True, separators=(",", ":"))
        except (OSError, ValueError):
            material = note or ""
    else:
        match = re.search(r"DONE verdict=NOTSTARTED (.*)$", note or "")
        material = match.group(1).strip() if match else (note or "").strip()
    return hashlib.sha256(material.encode()).hexdigest()

def record_notstarted(e, note, now=None):
    now = time.time() if now is None else now
    fingerprint = notstarted_fingerprint(e.get("run_dir"), note)
    previous = e.get("notstarted_count", 0) if e.get("notstarted_fingerprint") == fingerprint else 0
    count = previous + 1
    delay = NOTSTARTED_DELAYS[min(count - 1, len(NOTSTARTED_DELAYS) - 1)]
    retry_at = now + delay
    retry_text = time.strftime("%Y-%m-%d %H:%M:%S %Z", time.localtime(retry_at))
    e.update(run="none", last_note=note, notstarted_fingerprint=fingerprint,
             notstarted_count=count, notstarted_until=retry_at,
             notstarted_reason=f"NOTSTARTED x{count} for unchanged observed kit state; retry after {retry_text}")
    return delay

def new_head_entry(head, old=None, plain_hold_dropped=False, now=None):
    e = {"head": head, "build": "none", "run": "none", "history": []}
    if plain_hold_dropped:
        now = time.time() if now is None else now
        old_until = float((old or {}).get("notstarted_until") or 0)
        e["notstarted_until"] = max(old_until, now + NOTSTARTED_DELAYS[0])
        e["notstarted_count"] = max(1, int((old or {}).get("notstarted_count") or 0))
        e["notstarted_fingerprint"] = (old or {}).get("notstarted_fingerprint")
        retry_text = time.strftime("%Y-%m-%d %H:%M:%S %Z", time.localtime(e["notstarted_until"]))
        e["notstarted_reason"] = f"plain hold dropped on head change; precondition recheck delayed until {retry_text}"
    return e

def apply_hold_override(e, override):
    for key in HOLD_KEYS:
        if override.get(key): e[key] = override[key]
        else: e.pop(key, None)
    if entry_held(e):
        e["hold_reason"] = override.get("hold_reason") or override.get("why") or hold_reason(e)
    else:
        e.pop("hold_reason", None)

def pc386_cells_init(e, needs_de25):
    """Keep the old top-level queue fields as the active lane's fields."""
    cells = e.setdefault("pc386_cells", {"DE10": {"run": "none"}})
    if needs_de25:
        cells.setdefault("DE25", {"run": "none"})
    e.setdefault("pc386_lane", "DE10")


def pc386_evidence_ok(e, run_dir):
    try:
        r = json.loads((Path(run_dir) / "out/result.json").read_text())
        checks = r.get("checks") or {}
        disk = r.get("disk") or {}
        return (r.get("head") == e["head"] and r.get("core_id") == "fes.pc386"
                and r.get("verdict") == "PASS"
                and disk.get("sha256") == hil_pc386.DISK_SHA256 and disk.get("geometry") == hil_pc386.DISK_GEOMETRY
                and all(checks.get(name, {}).get("ok") is True
                        for name in ("freedos_prompt", "pc386_disk", "session_core", "idle_after_stop")))
    except (OSError, ValueError, TypeError, AttributeError):
        return False


def pc386_record_lane(e):
    if not e.get("pc386_cells"): return
    cell = e["pc386_cells"][e["pc386_lane"]]
    for key in ("build", "run", "run_dir", "kit", "build_dir", "build_err", "last_note"):
        if key in e: cell[key] = e[key]
    cell["head"] = e["head"]


def pc386_advance(e):
    if not e.get("pc386_cells") or e.get("run") != "pass": return False
    pc386_record_lane(e)
    for name, cell in e["pc386_cells"].items():
        if cell.get("run") != "pass":
            e["pc386_lane"] = name
            for key in ("unit", "run_dir", "kit", "started", "baseline", "baseline_id", "seal_started_at", "build_err", "autofix", "notstarted_count", "notstarted_until", "notstarted_reason", "notstarted_fingerprint"):
                e.pop(key, None)
            e.update(build="none", run="none")
            return True
    return False


def pc386_scope(e):
    return "pc386-de10" if e.get("pc386_lane") == "DE10" else ""


def ensure_owner(directory, purpose):
    owner = directory / "OWNER"
    if directory.exists():
        if not owner.is_file() or not owner.read_text().startswith("owner: hilq / FES /"):
            raise RuntimeError(f"work folder is not owned by hilq: {directory}")
        return
    directory.mkdir(parents=True)
    owner.write_text(f"owner: hilq / FES / automated queue\npurpose: {purpose}\ncreated: {datetime.date.today()}\nwhen: queue evidence retention permits cleanup\n")

def clear_hold_fields(override):
    legacy_reason = bool(override.get("external") or override.get("hold")) and not override.get("hold_reason")
    for key in HOLD_KEYS + ("hold_head", "hold_reason", "sticky", "sticky_hold"):
        override.pop(key, None)
    if legacy_reason: override.pop("why", None)

def release_hold(n):
    lock_path = Q / "tmp/hilq.lock"
    lock_path.parent.mkdir(parents=True, exist_ok=True)
    with lock_path.open("w") as lock:
        try: fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            print("another tick running; hold unchanged")
            return False
        path = Q / "overrides.json"
        overrides = json.loads(path.read_text()) if path.exists() else {}
        override = overrides.get(str(n))
        if override is None:
            print(f"#{n} has no override; hold unchanged")
            return False
        clear_hold_fields(override)
        temp = path.with_suffix(".tmp")
        temp.write_text(json.dumps(overrides, indent=1))
        os.replace(temp, path)
        gate(f"#{n} HIL hold released (targeted hold fields only)")
        return True

SEAL_PRODUCERS = (("pcxt", "build_fes_pcxt_quartus.py"), ("pc386", PC386_PRODUCER), ("i386", PC386_PRODUCER))
# A DE25 selection may seal several packages (one per registered recipe and model);
# each producer is capped inside de25-seal-auto.sh and the whole seal by de25-seal-remote.sh.
DE25_SEAL_CAP = 28800
DE25_SEAL_STAGGER = 60
SEAL_DISK_MIN_BYTES = 80 * 2**30
ORG_SEAL_UNIT = re.compile(r"^lander-seal-org-[0-9a-fA-F]{16}\.service$")
def is_de25_seal(e):
    return str(e.get("seal_producer") or "").startswith("de25:")
def dispatch_seals(st, now_ts=None):
    """Start at most one eligible seal unit within Quartus host-lease limits.
    Up to two DE25 seals may run concurrently (60s stagger after the first),
    even while a non-DE25 seal is active; any DE25 seal started while a
    non-DE25 seal is active passes --setenv=DE25_EXCLUDE_HOSTS=powerboat.
    Non-DE25 seals stay single-flight only among themselves and do not wait
    for active DE25 seals. Org fork-PR trial units
    (lander-seal-org-<16 hex>.service) do not block."""
    if shutil.disk_usage(Path.home()).free <= SEAL_DISK_MIN_BYTES:
        return None
    seal_units = active_units("lander-seal-")
    active_seals = [(n, e) for n, e in st.items()
                    if f"lander-seal-{n}-{e['head'][:8]}.service" in seal_units]
    active_d25 = [(n, e) for n, e in active_seals if is_de25_seal(e)]
    active_other = [x for x in active_seals if x not in active_d25]
    mapped_units = {f"lander-seal-{n}-{e['head'][:8]}.service" for n, e in active_seals}
    unmapped_active = {u for u in seal_units if u not in mapped_units and not ORG_SEAL_UNIT.match(u)}
    if unmapped_active:
        return None
    now_val = time.time() if now_ts is None else now_ts
    d25_stagger_ok = (not active_d25 or
                      (len(active_d25) == 1 and float(active_d25[0][1].get("seal_started_at", 0)) > 0 and
                       now_val - float(active_d25[0][1]["seal_started_at"]) >= DE25_SEAL_STAGGER))
    d25_ok = len(active_d25) < 2 and d25_stagger_ok
    other_ok = not active_other
    if not (d25_ok or other_ok):
        return None
    for n, e in sorted(st.items(), key=lambda x: (x[1].get("prio", 9), int(x[0]))):
        if f"lander-seal-{n}-{e['head'][:8]}.service" in mapped_units: continue
        bd = Path(e["build_dir"])
        if not needs_seal(e, bd): continue
        if not e.get("seal_producer"):
            if not e.get("seal_note"): e["seal_note"] = "no unique seal producer; set overrides.json seal_producer"; gate(f"#{n} {e['seal_note']}")
            continue
        de25 = is_de25_seal(e)
        if not (d25_ok if de25 else other_ok): continue
        u = f"lander-seal-{n}-{e['head'][:8]}"
        if DRY:
            print(f"DRY would seal #{n} {e['head'][:8]} with {e['seal_producer']} as {u}")
            return u
        cap = DE25_SEAL_CAP if de25 or pc386_scope(e) else 5400
        scope = pc386_scope(e)
        if scope:
            try: ensure_owner(Q / scope, "isolated DE10 pc386 seals and software builds")
            except (OSError, RuntimeError) as exc: e["seal_note"] = str(exc); gate(f"#{n} {exc}"); continue
        env = []
        if scope: env.append(f"--setenv=HILQ_SEAL_SCOPE={scope}")
        if de25 and active_other: env.append("--setenv=DE25_EXCLUDE_HOSTS=powerboat")
        if not start_unit(u, "-p", f"RuntimeMaxSec={cap}", *env, str(Q / "seal-remote.sh"), n, e["head"], e["seal_producer"], e["kind"]):
            return None
        e["seal_started_at"] = now_val
        gate(f"#{n} seal started {e['head'][:8]} ({u}, {e['seal_producer']})")
        return u
    return None
def d25_wait_seconds():
    try: return max(1, int(os.environ.get("HILQ_DE25_WAIT_SECONDS", "1800")))
    except ValueError: return 1800
def d25_run_cap(build_dir):
    """12600 s for one package plus 2400 s for each further package on the same claim."""
    f = Path(build_dir) / "core-build.result"
    n = sum(1 for l in f.read_text().splitlines() if l.startswith("DONE ")) if f.exists() else 1
    return 12600 + (max(n, 1) - 1) * 2400
def seal_producer(files):
    low = " ".join(files).lower()
    hits = {prod for key, prod in SEAL_PRODUCERS if key in low}
    return hits.pop() if len(hits) == 1 else None
def needs_sw_build(e, bd, note):
    """core+sw run NOTSTARTED for a missing sw bundle/host while the sealed core is DONE: build software, don't requeue HIL (#1385 loop)."""
    core = bd / "core-build.result"
    return (e["kind"] == "core+sw" and "combined build incomplete" in (note or "") and core.exists()
            and core.read_text().startswith("DONE") and not (bd / "ks/status.txt").exists())
def needs_seal(e, bd):
    """Auto-seal: core+sw waiting for its sealed core, or a core PR with no package yet (owner, 2026-11-02)."""
    if entry_held(e) or e.get("kind") in ("exempt", "mixed-fesos") or (bd / "core-build.result").exists() or (bd / "seal.result").exists(): return False
    if e["kind"] == "core+sw": return e["build"] == "waiting for sealed core"
    if e["kind"] == "core": return e["build"] == "none" and e["run"] == "none" and not (bd / "build.result").exists()
    if e["kind"] == "de25-core": return e["build"] == "none" and e["run"] == "none" and not (bd / "core-build.result").exists()
    return False
def core_wait_state(e, bd, r):
    """core+sw: software DONE but sealed core missing -> wait (do not reset/rebuild sw, do not hold build slot)."""
    if e["kind"] != "core+sw" or not r.startswith("DONE") or not (bd / "ks/status.txt").exists(): return None
    c = (bd / "core-build.result").read_text().strip() if (bd / "core-build.result").exists() else ""
    if c.startswith("DONE"): return "ready"
    if c.startswith("FAIL"): return "failed"
    return "waiting for sealed core"
HOLD_KEYS = ("external", "hold")
def drop_stale_holds(ov, heads, queued):
    """Auto-drop external/hold overrides once the PR head moves past the head they were set for.
    hold_head missing: fall back to the head the queue last saw. Returns [(n, old_head, new_head)]."""
    dropped = []
    for n, o in ov.items():
        if not any(o.get(k) for k in HOLD_KEYS) or n not in heads: continue
        if o.get("sticky") or o.get("sticky_hold"): continue
        held = o.get("hold_head") or (queued.get(n) or {}).get("head")
        if held and held != heads[n]:
            clear_hold_fields(o)
            dropped.append((n, held, heads[n]))
    return dropped
def set_hold(n, head, why, sticky=False):
    lock_path = Q / "tmp/hilq.lock"
    lock_path.parent.mkdir(parents=True, exist_ok=True)
    with lock_path.open("w") as lock:
        try: fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            print("another tick running; hold unchanged")
            return False
        f = Q / "overrides.json"; ov = json.loads(f.read_text()) if f.exists() else {}
        o = ov.setdefault(str(n), {}); o.update(external=True, hold=True, hold_head=head, hold_reason=why)
        if sticky: o["sticky"] = True
        else:
            o.pop("sticky", None)
            o.pop("sticky_hold", None)
        temp = f.with_suffix(".tmp")
        temp.write_text(json.dumps(ov, indent=1)); os.replace(temp, f)
        gate(f"#{n} HIL hold set @ {head[:8]}: {why}")
        return True
PROC_LOCKS = Path("/proc/locks")
def held_lock_ids(proc_locks=None):
    """(major, minor, inode) of every file with a held lock (flock/POSIX/OFD, any mode), or None if unreadable."""
    try: text = Path(proc_locks or PROC_LOCKS).read_text()
    except OSError: return None
    ids = set()
    for line in text.splitlines():
        if "->" in line.split(): continue  # blocked waiter, not a holder
        for tok in line.split():
            m = re.fullmatch(r"([0-9a-f]+):([0-9a-f]+):(\d+)", tok)
            if m: ids.add((int(m.group(1), 16), int(m.group(2), 16), int(m.group(3)))); break
    return ids
def lock_held(path, held=None):
    """True if another process holds a lock on path. Never creates the file and never acquires it
    (a probe-acquire could make a manual job's own `flock -n` fail). A missing file cannot be held."""
    try: st = os.stat(path)
    except FileNotFoundError: return False
    if held is None: held = held_lock_ids()
    if held is not None: return (os.major(st.st_dev), os.minor(st.st_dev), st.st_ino) in held
    fd = os.open(path, os.O_RDONLY)  # fallback only if /proc/locks is unreadable
    try: fcntl.flock(fd, fcntl.LOCK_SH | fcntl.LOCK_NB); fcntl.flock(fd, fcntl.LOCK_UN); return False
    except BlockingIOError: return True
    finally: os.close(fd)
KIT_STATE_RE = re.compile(r"\bKIT \S+ (FREE|IN USE|HELD|HOLD|RESTORE_INCOMPLETE|CLAIMED)\b")
def heading_held(heading):
    """Bob 2026-12-10: a deliberate HELD keep-out (kit_hold.py) is never free, like a claim."""
    m = KIT_STATE_RE.search(heading or "")
    return bool(m) and m.group(1) in ("HELD", "HOLD")
def de25_ledger_free(board):
    """Dispatch is stricter than the pool: the runners only start from 'KIT D25 FREE (baseline verified)'."""
    try: lines = [l for l in DE25_BOARDS[board]["status"].read_text().splitlines() if l.startswith("## ")]
    except OSError: return False
    return bool(lines) and not heading_held(lines[-1]) and "KIT D25 FREE (baseline verified)" in lines[-1]
def de25_pool_busy(board):
    """Only queue behind a live pool claim holding every board lock; uncertainty blocks dispatch."""
    if board in DE25_OUT_OF_DISPATCH: return False
    try:
        info = DE25_BOARDS[board]
        headings = [l for l in info["status"].read_text().splitlines() if l.startswith("## ")]
        if not headings or not re.search(r"\bKIT D25 IN USE\b", headings[-1]): return False
        keys = {(os.major(s.st_dev), os.minor(s.st_dev), s.st_ino) for s in (p.stat() for p in info["locks"])}
        owners = {}
        for line in Path('/proc/locks').read_text().splitlines():
            fields = line.split()
            if len(fields) < 6 or '->' in fields or fields[1] != 'FLOCK': continue
            dev = fields[5].split(':')
            if len(dev) != 3: continue
            key = (int(dev[0], 16), int(dev[1], 16), int(dev[2]))
            if key in keys: owners[key] = int(fields[4])
        if set(owners) != keys or len(set(owners.values())) != 1: return False
        pid = next(iter(owners.values()))
        args = Path(f'/proc/{pid}/cmdline').read_bytes().decode().split('\0')
        return any(Path(arg).name == 'de25_pool.py' for arg in args) and '--run' in args
    except (OSError, ValueError, KeyError, UnicodeError): return False
FORCED_HDMI_CORES = frozenset({"fes.ramtest"})
NATIVE_AUDIO_CORES = frozenset({"fes.pc386", "fes.pcp5"})

def normalize_needs_video(needs):
    """Map an override needs_video (bool or string) to de25_pool's mode vocabulary.
    Unset/None/'default' stay None so the caller can apply the pool default (network)."""
    if needs is None: return None
    if isinstance(needs, bool): return "hdmi" if needs else "none"
    val = str(needs).strip().lower()
    if val == "default": return None
    if val in ("yes", "hdmi"): return "hdmi"
    if val == "network": return "network"
    if val in ("no", "none"): return "none"
    return "hdmi"

def de25_plan_cores(e):
    """Package core ids that this entry's seal plan builds (None when not planned yet)."""
    try:
        plan = json.loads((Path(e.get("build_dir") or "") / "de25-plan.json").read_text())
    except (OSError, ValueError):
        return None
    cores = set()
    for job in plan.get("jobs") or []:
        if isinstance(job, dict):
            core = job.get("package_core_id") or job.get("core_id")
            if core: cores.add(str(core))
    if not cores:
        cores = {str(c) for c in (plan.get("scope") or []) if c}
    return cores or None

def de25_head_supports_network_video(e):
    """Exact-head worktree has the #689 network frame capture path (FogCast endpoint + video mode)."""
    wt = Path(e.get("build_dir") or "") / "wt-seal"
    try:
        sh = (wt / "scripts/powerboat/hil-de25-core.sh").read_text()
    except OSError:
        return False
    return "DE25_VIDEO_MODE" in sh and (wt / "sources/FogCast/internal/httpapi/display_frame.go").exists()

def de25_head_supports_native_audio(e):
    """Exact-head smoke can verify Quake audio through the pc386-native PCM1 ring (#713)."""
    wt = Path(e.get("build_dir") or "") / "wt-seal"
    try:
        smoke = (wt / "scripts/de25_pc386_smoke.py").read_text()
    except OSError:
        return False
    return "NATIVE_AUDIO_MIN_RMS" in smoke and "audio_source" in smoke

def effective_needs_serial(e):
    """Whether a queued DE25 job requires a local USB-serial console."""
    explicit = e.get("needs_serial")
    if isinstance(explicit, bool): return explicit
    return e.get("kind") == "de25-fesos"

def effective_video_mode(e):
    """Needs-video mode for de25_pool: 'hdmi'/'network'/'none', or None when the job is not DE25.
    An explicit override always wins. FesOS Contract 5 HIL runs without physical HDMI capture
    ('none'). Unspecified DE25 jobs default to network frame capture so they can run on any
    DE25 kit. HDMI is required when a built package core is in FORCED_HDMI_CORES, when
    pc386/pcp5 lack #713 native PCM audio qualification in the exact head, when the exact
    head lacks #689's network capture support, or when the seal plan has no cores yet.
    In those fallback cases the job waits for the HDMI capture kit (J8G)."""
    explicit = normalize_needs_video(e.get("needs_video"))
    if explicit is not None: return explicit
    if e.get("kind") == "de25-fesos": return "none"
    if e.get("kit_target") != "D25": return None
    if e.get("kind") not in ("core", "core+sw", "de25-core"): return "network"
    cores = de25_plan_cores(e)
    if not cores or cores & FORCED_HDMI_CORES: return "hdmi"
    if cores & NATIVE_AUDIO_CORES and not de25_head_supports_native_audio(e): return "hdmi"
    return "network" if de25_head_supports_network_video(e) else "hdmi"

def pick_de25(cands, free, switch=None):
    """(job, board, why): first job, in queue order, that some free DE25 kit can take.
    Video defaults to network frame capture on any DE25 kit; HDMI jobs (explicit override,
    FORCED_HDMI_CORES, or an exact head that cannot do network capture) wait for J8G.
    Network and no-video jobs go to a free kit without HDMI capture, CBL or a joined one
    (de25_choice). FesOS jobs require a kit with a local USB-serial console."""
    for x in cands:
        mode = effective_video_mode(x[1])
        serial = effective_needs_serial(x[1])
        b = de25_choice(mode, free, switch, needs_serial=serial)
        if b: return x, b, ""
    why = next((r for r in (de25_refusal(effective_video_mode(x[1]), free, switch, needs_serial=effective_needs_serial(x[1])) for x in cands) if r), "")
    return None, None, why or "no free DE25 kit (no ledger FREE (baseline verified) or locks held)"
def de10_kit_order():
    """DE10 Kit A and B are equivalent: try the kit whose last dispatched run is oldest first (A on a tie)."""
    last = {}
    try:
        for p in (Q / "runs").iterdir():
            f = p.name.split("-")
            if len(f) == 5 and f[0].isdigit() and f[2] in ("A", "B"): last[f[2]] = max(last.get(f[2], ""), f[3] + f[4])
    except OSError: pass
    return tuple(sorted(("A", "B"), key=lambda k: (last.get(k, ""), k)))
def kit_free(k):
    lines = [l for l in KITS[k]["status"].read_text().splitlines() if l.startswith("## ")]
    if lines and heading_held(lines[-1]): return False, "HELD: " + lines[-1][:90]
    if not lines or f"KIT {k} FREE" not in lines[-1]: return False, "STATUS: " + (lines[-1][:90] if lines else "?")
    held = held_lock_ids()
    for p in KITS[k].get("locks") or (KITS[k]["lock"],):
        if lock_held(p, held): return False, f"kit lock held: {p}"
    return True, ""
RUN_UNIT = re.compile(r"hilq-run-([A-Z0-9]+)-(\d+-[0-9a-f]{8})-(\d{8}-\d{6})\.service")
def run_waits_for_de25(unit):
    """Whether this run unit is a DE25 job that de25_pool.py has not given a kit yet. hilq-de25-pool.py writes
    pool-watch-started once the job has its kit. A DE10 run or an unknown unit name is never a waiting one."""
    m = RUN_UNIT.fullmatch(unit)
    if not m or m[1] in ("A", "B"): return False
    run_dir = Q / f"runs/{m[2]}-{m[1]}-{m[3]}"
    return run_dir.is_dir() and not (run_dir / "pool-watch-started").exists()
def dispatch_order(running):
    """Kits to offer the next run, given the active run units: the DE25 pool first, then the DE10 kits. Runs start
    one at a time, but a DE25 job that only waits for a kit uses none, so it leaves the DE10 kits to other jobs."""
    if not all(run_waits_for_de25(u) for u in running): return ()
    return (() if running else ("D25",)) + de10_kit_order()
def job_fogcast(e, baseline):
    """fogcast tool for a DE10 core test: the one built with the job's software, or for a core-only job the one built
    with the baseline host it runs against. Never checked here: hil-core.sh ends NOTSTARTED when the file is missing."""
    if e["kind"] == "core": return baseline["built_image_release"].partition("/wt/")[0] + "/bin/fogcast"
    return e["build_dir"] + "/bin/fogcast"
def manual_job_prs(jobs_dir=None):
    """{PR: job} for live manual lander-watch jobs named <ts>-k<PR>-<tag>: supervisor.pid alive and its
    cmdline names the job dir (guards against pid reuse). Dispatch never starts a run for such a PR:
    the manual job owns that PR's kit HIL (no duplicate runs). Read-only."""
    prs = {}
    d = Path(jobs_dir or MANUAL_JOBS)
    try: jobs = list(d.iterdir())
    except OSError: return prs
    for j in jobs:
        m = re.match(r"^\d{8}-\d{6}-k(\d+)-", j.name)
        if not m: continue
        try:
            pid = int((j / "supervisor.pid").read_text().split()[0])
            cmd = Path(f"/proc/{pid}/cmdline").read_bytes().replace(b"\0", b" ").decode(errors="replace")
        except (OSError, ValueError, IndexError): continue
        if j.name in cmd: prs.setdefault(m.group(1), j.name)
    return prs
def main():
    cmd = sys.argv[1] if len(sys.argv) > 1 else "tick"
    if cmd == "status":
        print((Q / "board.txt").read_text())
        # Bob 2026-12-10: kit states, HELD shown apart from RESTORE_INCOMPLETE (read-only).
        try: print(subprocess.run([sys.executable, str(Q / "kit_hold.py"), "status"], capture_output=True, text=True, timeout=20).stdout, end="")
        except (OSError, subprocess.SubprocessError): pass
        return
    if cmd == "check-de25-pool":
        result = check_de25_pool()
        print(json.dumps(result, indent=2, sort_keys=True))
        if not result["passed"]: raise SystemExit(1)
        return
    if cmd == "hold":
        args = sys.argv[4:]
        sticky = "--sticky" in args
        why = " ".join(a for a in args if a != "--sticky") or "hold"
        set_hold(sys.argv[2], sys.argv[3], why, sticky=sticky); return
    if cmd == "release": release_hold(sys.argv[2]); return
    lk = None
    if not DRY:
        lk = open(Q / "tmp/hilq.lock", "w")
        try: fcntl.flock(lk, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError: print("another tick running"); return
    baseline = observe_baseline()
    st = json.loads(QF.read_text()) if QF.exists() else {}
    ov = json.loads((Q / "overrides.json").read_text()) if (Q / "overrides.json").exists() else {}
    prs = json.loads(sh("gh", "pr", "list", "-R", "fes-system/fes", "--state", "open", "--limit", "100",
                        "--json", "number,title,headRefOid,isDraft,files,labels", check=True).stdout)
    open_nums = {str(p["number"]) for p in prs}
    dropped_holds = drop_stale_holds(ov, {str(p["number"]): p["headRefOid"] for p in prs}, st)
    dropped_by_number = {hn: (old, new) for hn, old, new in dropped_holds}
    for hn, old, new in dropped_holds:
        gate(f"#{hn} hold auto-dropped: head moved {old[:8]} -> {new[:8]}")
        if not DRY: (Q / "overrides.json").write_text(json.dumps(ov, indent=1))
    for n in list(st):
        if n not in open_nums: gate(f"#{n} closed/merged: dropped from queue"); del st[n]
    for p in prs:
        n, head = str(p["number"]), p["headRefOid"]
        o = ov.get(n, {})
        kind, why, is_pc386 = effective_classification(p, o)
        files = [f["path"] for f in p.get("files") or []]
        labels = [l.get("name", "") for l in p.get("labels") or []]
        e = st.get(n)
        if e and e["head"] != head:
            plain_hold_dropped = n in dropped_by_number
            gate(f"#{n} head changed {e['head'][:8]} -> {head[:8]}: dropped {e.get('run','-')} entry" +
                 ("; plain hold released, recheck delayed" if plain_hold_dropped else ""))
            e = new_head_entry(head, e, plain_hold_dropped=plain_hold_dropped)
        if not e: e = new_head_entry(head)
        previous_kind = e.get("kind")
        if not is_pc386 and kind not in ("draft", "exempt") and e.get("pc386_cells") and e.get("run") != "running":
            e = new_head_entry(head, e)
        if is_pc386 and not e.get("pc386_cells") and e.get("run") != "running":
            # Old pc386-hold and generic smoke verdicts are not FreeDOS evidence.
            e = new_head_entry(head, e)
        if is_pc386:
            pc386_cells_init(e, de25_kit_target(files, labels) == "D25")
        if previous_kind is not None and previous_kind != kind and (kind in ("core+sw", "de25-fesos", "mixed-fesos") or previous_kind in ("de25-fesos", "mixed-fesos")) and e.get("run") != "running" and e.get("build") != "building":
            e.update(build="none", run="none")
        e.update(kind=kind, why=why, title=p["title"][:70], prefer=o.get("prefer"), needs_video=o.get("needs_video"), needs_serial=o.get("needs_serial"), prio=o.get("priority", 9),
                 seal_producer=o.get("seal_producer") or (None if kind in ("de25-fesos", "mixed-fesos") else (de25_producer(files, labels) or seal_producer(files))),
                 kit_target=o.get("kit_target") or de25_kit_target(files, labels))
        if is_pc386:
            pc386_advance(e)
            if e["pc386_lane"] == "DE10":
                e.update(kit_target=None, seal_producer=PC386_PRODUCER)
            else:
                e.update(kit_target="D25", seal_producer=de25_producer(files, labels) or "de25:pr")
        apply_hold_override(e, o)
        if entry_held(e) and e.get("run") == "queued":
            e["run"] = "none"
            e.pop("held_notstarted", None)
        st[n] = e
    # collect finished builds/runs
    for n, e in st.items():
        s8 = e["head"][:8]; scope = pc386_scope(e)
        bd = (Q / scope if scope else Q) / f"builds/{n}-{s8}"; e["build_dir"] = str(bd)
        r = (bd / "build.result").read_text().strip() if (bd / "build.result").exists() else ""
        if e["kind"] == "core+sw" and e["build"] == "ready" and not (bd / "ks/status.txt").exists():
            e["build"] = "none"
        if e["build"] in ("none", "building", "waiting for sealed core") and core_wait_state(e, bd, r):
            ws = core_wait_state(e, bd, r)
            if ws != e["build"]:
                if ws == "failed": e["build_err"] = (bd / "core-build.result").read_text().strip()[:200]
                gate(f"#{n} core+sw {ws} @ {s8}")
            e["build"] = ws
        elif e["build"] in ("none", "building"):
            if r.startswith("DONE") and e["kind"] != "core+sw": e["build"] = "ready"; gate(f"#{n} build ready for {s8}")
            elif r.startswith("DONE") and e["kind"] == "core+sw" and (bd / "core-build.result").exists() and (bd / "ks/status.txt").exists():
                e["build"] = "ready"; gate(f"#{n} combined core+sw build ready for {s8}")
            elif r.startswith("FAIL") and not unit_active(f"hilq-build-{n}-{s8}.service"): e["build"] = "failed"; e["build_err"] = r[:200]; gate(f"#{n} build FAILED {s8}: {r[:120]}")
            elif e["build"] == "building" and not unit_active(f"hilq-build-{n}-{s8}.service"): e["build"] = "none"
        if e["run"] == "running": settle_kit(e)
        if e["run"] == "running" and not unit_active(e["unit"]):
            v = (Path(e["run_dir"]) / "verdict").read_text().strip() if (Path(e["run_dir"]) / "verdict").exists() else "NOVERDICT"
            if v in ("NOTSTARTED", "NOVERDICT"):
                e["last_note"] = sh("tail", "-n", "1", e["run_dir"] + "/logs/driver.log").stdout.strip()[-160:]
                if hold_notstarted(e, e["last_note"]):
                    gate(f"#{n} kit {e['kit']} run not started while held ({hold_reason(e)}); run=none")
                elif needs_sw_build(e, bd, e["last_note"]):
                    e.update(build="none", run="none"); gate(f"#{n} kit {e['kit']} combined build incomplete but sealed core DONE; starting software build @ {s8} instead of requeuing HIL")
                else:
                    delay = record_notstarted(e, e["last_note"])
                    gate(f"#{n} kit {e['kit']} run not started ({e['last_note'][-90:]}); back-off {delay}s for unchanged observed state")
            else:
                if v == "PASS" and e.get("pc386_lane") == "DE10" and not pc386_evidence_ok(e, e["run_dir"]):
                    v = "FAIL"
                    e["last_note"] = "DE10 PASS lacked exact-head pc386 FreeDOS prompt evidence"
                e["run"] = v.lower(); e["history"].append({"head": e["head"], "kit": e["kit"], "verdict": v, "dir": e["run_dir"], "at": now(), "baseline": e.get("baseline"), "baseline_id": e.get("baseline_id", "unrecorded"), **({"cell": e["pc386_lane"]} if e.get("pc386_lane") else {})})
                if e.get("pc386_lane"):
                    gate(f"#{n} pc386 {e['pc386_lane']} {v} on kit {e['kit']} @ {e['head']} baseline={e.get('baseline_id', 'unrecorded')} ({e['run_dir']})")
                else:
                    gate(f"#{n} HIL {v} on kit {e['kit']} @ {e['head']} baseline={e.get('baseline_id', 'unrecorded')} ({e['run_dir']})")
                if pc386_advance(e):
                    e.update(kit_target="D25", seal_producer="de25:pr")
                    bd = Q / f"builds/{n}-{s8}"; e["build_dir"] = str(bd)
    dispatch_seals(st)
    # builds: one at a time
    if not active_units("hilq-build-"):
        for n, e in sorted(st.items(), key=lambda x: (x[1].get("prio", 9), int(x[0]))):
            if e["kind"] in ("kit-sw", "core+sw", "de25-fesos") and not entry_held(e) and e["build"] == "none" and e["run"] == "none":
                u = f"hilq-build-{n}-{e['head'][:8]}"
                builder = "build-de25-fesos.sh" if e["kind"] == "de25-fesos" else "build-sw.sh"
                if DRY: print(f"DRY would build #{n} {e['head'][:8]} as {u} ({builder})")
                else:
                    scope = pc386_scope(e)
                    if scope:
                        try: ensure_owner(Q / scope, "isolated DE10 pc386 seals and software builds")
                        except (OSError, RuntimeError) as exc: e["build_err"] = str(exc); gate(f"#{n} {exc}"); continue
                    env = (f"--setenv=HILQ_BUILD_SCOPE={scope}",) if scope else ()
                    if not start_unit(u, "--collect", "-p", "TimeoutStartSec=0", *env, str(Q / builder), n, e["head"]): break
                    e["build"] = "building"; gate(f"#{n} build started {e['head'][:8]} ({u}, {builder})")
                break
    for n, e in st.items():
        if queue_hil(e):
            if e["kind"] == "core": gate(f"#{n} core package sealed; queued for core HIL @ {e['head'][:8]}")
            else: gate(f"#{n} queued for HIL @ {e['head'][:8]}")
    # Owner, 2026-10-30: re-run a single FAIL once; after 2 FAILs on the same head stop and launch a Codex fix
    for n, e in st.items():
        if e["run"] != "fail" or e.get("autofix"): continue
        fails = [h for h in e["history"] if h["head"] == e["head"] and h["verdict"] == "FAIL" and (not e.get("pc386_lane") or h.get("cell") == e["pc386_lane"])]
        if len(fails) < 2:
            if DRY: print(f"DRY would re-queue #{n} @ {e['head'][:8]} after 1st FAIL")
            else: e["run"] = "queued"; gate(f"#{n} 1st HIL FAIL @ {e['head'][:8]}: re-queued once")
            continue
        if DRY: print(f"DRY would launch Codex fix for #{n} @ {e['head'][:8]} after {len(fails)} FAILs"); continue
        td = Q / "tmp/autofix"; td.mkdir(parents=True, exist_ok=True); tf = td / f"hilfix-{n}-{e['head'][:8]}.md"
        tails = "\n".join(f"- {h['dir']} (kit {h['kit']}): " + sh("tail", "-n", "15", h["dir"] + "/logs/driver.log").stdout.strip()[-1200:] for h in fails)
        tf.write_text(f"Fix fes-system/fes PR {n} (head {e['head']}). It FAILED kit HIL twice on this exact head. Push normal commits to the PR branch. "
                      "Do NOT rebase or force-push, do not merge the PR, and do not merge main unless GitHub reports the PR CONFLICTING. "
                      "Do not touch the kits, kit baseline/promotion, ~/lander-hilq or ~/kit-status.\n"
                      f"Find the root cause from the run logs (read the full run dirs) and fix it with a test where possible.\n\nFailed runs:\n{tails}\n")
        r = sh(str(Path.home() / "bin/lander-fixjob"), "fes-system/fes", n, str(tf), "--tool", "codex")
        e["autofix"] = (r.stdout.split("started ")[1].split()[0] if "started " in r.stdout else "LAUNCH-FAILED: " + r.stderr[-150:])
        gate(f"#{n} HIL FAIL x{len(fails)} @ {e['head'][:8]}: stopped re-running, Codex fix {e['autofix']}")
    # Dispatch starts one run at a time overall, including DE25's private host, except next to a waiting DE25 job.
    order = dispatch_order(active_units("hilq-run-"))
    promote_lock = None
    try:
        if DRY:
            held = lock_held(baseline_hstate("baseline-promote.lock"))
        else:
            promote_lock = open(baseline_hstate("baseline-promote.lock"), "a")
            try: fcntl.flock(promote_lock, fcntl.LOCK_EX | fcntl.LOCK_NB); held = False
            except BlockingIOError: held = True
        blocked = baseline_hold_scope(held, Q / "baseline-transactions")
    except OSError:
        blocked = None
    if blocked is None: print("baseline promote/rollback active; dispatch waits")
    elif blocked: print(f"baseline promote/rollback active on kits {','.join(sorted(blocked))}; dispatch to those kits waits")
    if order and blocked is not None:
        q = dispatch_queue(st)
        manual = manual_job_prs()
        for n, _ in q:
            if n in manual: print(f"#{n} not dispatched: live manual job {manual[n]} owns its kit HIL")
        q = [x for x in q if x[0] not in manual]
        for k in order:
            if k in blocked: continue
            board = None; untied = False
            if k == "D25":
                ok, why = True, ""
                hold = Q / "DE25_HOLD"
                if hold.exists():
                    ok, why = False, "DE25 hold: " + hold.read_text().strip()[:200]
                cand = sorted([x for x in q if x[1].get("kit_target") == "D25"], key=lambda x: (x[1].get("prio", 9), int(x[0])))
                if cand and ok:
                    free = tuple(b for b in de25_available() if de25_ledger_free(b))
                    x, board, why = pick_de25(cand, free)
                    if x is None:
                        busy = tuple(b for b in DE25_BOARDS if de25_run(b) and de25_pool_busy(b))
                        x, board, _ = pick_de25(cand, busy)
                        # Every suitable kit is busy: wait in the pool for whichever comes free first.
                        untied = x is not None
                    if x is None: ok = False
                    else: cand = [x]
                    if board and not de25_run(board):
                        ok, why = False, f"DE25 kit {board} has no runner (see de25_run)"
            else:
                ok, why = kit_free(k)
                # 2026-12-10 (#133): DE10 Kit A and B are equivalent, so any free kit takes the next DE10 job (no prefer filter)
                cand = sorted([x for x in q if x[1].get("kit_target") != "D25"], key=lambda x: (x[1].get("prio", 9), int(x[0])))
            if not cand: continue
            if not ok: print(f"kit {'DE25 pool' if k == 'D25' else k} busy: {why}"); continue
            kit_arg = k
            if untied: k = kit_arg = "POOL"
            elif board:
                k = de25_run(board)["label"]; kit_arg = de25_run(board).get("kit_arg", k)
            n, e = cand[0]; s8 = e["head"][:8]; ts = time.strftime("%Y%m%d-%H%M%S")
            baseline_path = (Path(DE25_BOARDS[board]["restore_baseline"]) if board else Q / "current.json")
            baseline = None if untied else json.loads(baseline_path.read_text())
            rd = Q / f"runs/{n}-{s8}-{k}-{ts}"; u = f"hilq-run-{k}-{n}-{s8}-{ts}.service"
            runner = Q / (de25_run(board)["runner"] if board else RUNNER.get(e["kind"], "hil-run.sh"))
            if DRY:
                print(f"DRY would run #{n} {s8} on kit {k} as {u}")
                if board:
                    print(f"  would claim {'any suitable kit' if untied else board} through de25_pool ({d25_wait_seconds()}s wait); DE25 runner has no dry-run mode")
                break
            if e.get("pc386_cells"): ensure_owner(rd, "exact-head pc386 kit run and restore evidence")
            else: rd.mkdir(parents=True)
            # An untied run gets its baseline.json from hilq-de25-pool.py, with its kit.
            if not untied: (rd / "baseline.json").write_text(json.dumps(baseline, indent=1))
            if board:
                wait_seconds = d25_wait_seconds()
                needs_serial = effective_needs_serial(e)
                is_fesos = e["kind"] == "de25-fesos"
                run_cap = 3600 if is_fesos else d25_run_cap(e["build_dir"])
                extra_env = (f"--setenv=HILQ_DE25_RUNNER={Q / 'hil-de25-fesos.sh'}", "--setenv=HILQ_DE25_CAP=3600") if is_fesos else ()
                serial_flag = ("--needs-serial",) if needs_serial else ()
                args = ("--collect", "-p", "TimeoutStartSec=0", "-p", f"RuntimeMaxSec={run_cap + wait_seconds + 120}",
                        f"--setenv=LW_REPO=fes-system/fes", f"--setenv=LW_PR={n}",
                        f"--setenv=LW_HEAD={e['head']}", f"--setenv=DE25_RUN_DIR={rd}",
                        *extra_env,
                        sys.executable, str(Q / "hilq-de25-pool.py"),
                        "--kit", k, "--wait-seconds", str(wait_seconds),
                        "--needs-video", effective_video_mode(e) or "network",
                        *serial_flag,
                        kit_arg, n, e["head"], e["build_dir"], str(rd))
            else:
                runner_env = [f"--setenv=HIL_KIND={e['kind']}", f"--setenv=HILQ_FOGCAST_BIN={job_fogcast(e, baseline)}"]
                if e.get("pc386_lane") == "DE10": runner_env.append("--setenv=HIL_PC386=1")
                args = ("--collect", "-p", "TimeoutStartSec=0", *runner_env,
                        str(runner), k, n, e["head"], e["build_dir"], str(rd))
            if not start_unit(u, *args): break
            e.update(run="running", kit=k, unit=u, run_dir=str(rd), started=now(), baseline=baseline, baseline_id="unrecorded" if untied else baseline_id(baseline))
            gate(f"#{n} HIL {'waiting for any free DE25 kit' if untied else f'running on kit {k}'} @ {e['head'][:8]} baseline={e['baseline_id']} ({rd})")
            break
    if promote_lock: promote_lock.close()
    # board
    rows, board = [], {}
    for n, e in sorted(st.items(), key=lambda x: -int(x[0])):
        pc386_record_lane(e)
        state = board_state(e)
        board[n] = {"head": e["head"], "state": state, "title": e["title"]}
        rows.append(f"#{n:<5} {e['head'][:8]}  {state}   | {e['title']}")
    txt = f"lander-hilq board {now()}\n" + "\n".join(rows) + "\n"
    if DRY: print(txt)
    else:
        QF.write_text(json.dumps(st, indent=1)); (Q / "board.txt").write_text(txt)
        (Path.home() / "lander-poller/hil-board.json").write_text(json.dumps({"updated": now(), "prs": board}, indent=1))
    try:
        org_hilq.tick(Q, sh, active_units, unit_active, start_unit, prs, dry=DRY)
    except Exception as exc:
        # A GitHub/org failure must not corrupt or suppress the FES board.
        print(f"org hardware poll failed: {exc}")
    if lk: lk.close()
if __name__ == "__main__":
    main()
