#!/usr/bin/env python3
"""kit-status: read-only live status board for the four FES kits.

Never takes, alters or releases a kit lock (lock holders are read from
/proc/locks) and never writes to a ledger. Kit access is limited to a
read-only ssh status command (boot id + uptime) with a 3 s timeout.
"""
from __future__ import annotations

import argparse
import concurrent.futures
import datetime as dt
import glob
import html
import json
import os
import re
import shutil
import socket
import subprocess
import sys
import tempfile

try:
    from zoneinfo import ZoneInfo
    TZ = ZoneInfo("Europe/Sofia")
except Exception:  # pragma: no cover
    TZ = None

HOME = os.path.expanduser("~")
LEDGERS = os.path.join(HOME, "kit-status")
LOCKDIR = os.path.join(HOME, "fes-hil", "locks")
QUEUE_JSON = os.path.join(HOME, "lander-hilq", "queue.json")
KIT_LOGIN = os.path.join(HOME, ".config", "fes", "kit-login")  # the kits' root password, mode 0600
KITS_KSSH = os.path.join(HOME, "lander-hilq", "kits", "kssh")
POOL_PY = os.path.join(HOME, "lander-hilq", "de25_pool.py")

KITS = [
    {"key": "A", "name": "Kit A", "ledger": "kitA-STATUS.md", "ssh": "A", "host": "192.168.10.84",
     "locks": [LOCKDIR + "/kitA.lock", LOCKDIR + "/lander-kitA.lock", LEDGERS + "/kitA.lock"]},
    {"key": "B", "name": "Kit B", "ledger": "kitB-STATUS.md", "ssh": "B", "host": "fes-kit-b",
     "locks": [LOCKDIR + "/kitB.lock", LOCKDIR + "/lander-kitB.lock", LEDGERS + "/kitB.lock",
               LEDGERS + "/lander-kitB.lock"]},
    {"key": "J8G", "name": "J8G (TRWU8J8G)", "ledger": "de25-TRWU8J8G-STATUS.md", "ssh": "D25",
     "host": "192.168.10.119",
     "locks": [LOCKDIR + "/de25-j8g.lock", LEDGERS + "/de25-TRWU8J8G-STATUS.lock",
               LEDGERS + "/de25-TRWU8J8G-STATUS.md.lock", LEDGERS + "/de25-TRWU8J8G.lock"]},
    {"key": "CBL", "name": "CBL (TRWU8CBL)", "ledger": "de25-TRWU8CBL-STATUS.md", "ssh": "CBL",
     "host": "192.168.10.20",
     "locks": [LOCKDIR + "/de25-cbl.lock", LEDGERS + "/de25-TRWU8CBL-STATUS.lock",
               LEDGERS + "/de25-TRWU8CBL-STATUS.md.lock", LEDGERS + "/de25-TRWU8CBL.lock"]},
]
SHADOW_LOCKS = [LOCKDIR + "/shadowcast.lock"]


def joined_kits() -> list[dict]:
    """DE25 kits that joined the pool by themselves (kit_join.py), read afresh each run."""
    out = []
    for path in sorted(glob.glob(os.path.join(LEDGERS, "joined-de25-*-STATUS.md"))):
        m = re.fullmatch(r"joined-de25-([A-Za-z0-9]{4,32})-STATUS\.md", os.path.basename(path))
        if not m:
            continue
        serial = m.group(1)
        try:
            with open(os.path.join(HOME, "fes-hil", "baselines", f"current-restore-de25-{serial}.json")) as f:
                rec = json.load(f)
            host, kit_id = str(rec["address"]), str(rec["kit_id"])
        except Exception:
            host, kit_id = "", "de25-" + serial[-3:].lower()
        key = serial[-3:].upper()
        out.append({"key": key, "name": f"{key} ({serial})", "ledger": os.path.basename(path), "ssh": key, "host": host,
                    "locks": [f"{LOCKDIR}/{kit_id}.lock", f"{LEDGERS}/de25-{serial}-STATUS.lock",
                              f"{LEDGERS}/de25-{serial}-STATUS.md.lock"]})
    return out


ISO_RE = re.compile(r"(\d{4}-\d{2}-\d{2})[T ](\d{2}:\d{2}(?::\d{2})?)(?:\.\d+)?(Z|[+-]\d{2}:?\d{2})?")
HM_RE = re.compile(r"(?:^|\s)(\d{1,2}):(\d{2})(?::\d{2})?\s+(EET|EEST)\b")
STATE_RE = re.compile(r"\bKIT\s+\S+\s+(IN USE|FREE|[A-Z][A-Z0-9]*(?:_[A-Z0-9]+)+|HELD|HOLD|CLAIMED|BLOCKED|"
                      r"OFFLINE|HALTED|RESERVED|QUARANTINED)\b")
BAD_STATES = {"RESTORE_INCOMPLETE", "HELD", "HOLD", "BLOCKED", "OFFLINE", "HALTED",
              "BASELINE_CHECK_INCOMPLETE", "RESTORE_RECOVERY", "RESTORE_PENDING"}


def now_local() -> dt.datetime:
    return dt.datetime.now(TZ) if TZ else dt.datetime.now().astimezone()


def to_local(d: dt.datetime) -> dt.datetime:
    return d.astimezone(TZ) if TZ else d.astimezone()


def fmt_time(d: dt.datetime | None, approx: bool = False) -> str:
    if d is None:
        return "unknown"
    n = now_local()
    s = d.strftime("%H:%M") if d.date() == n.date() else d.strftime("%b %d %H:%M")
    return ("~" + s) if approx else s


def fmt_dur(seconds: float | None) -> str:
    if seconds is None:
        return "unknown"
    seconds = int(max(0, seconds))
    d, r = divmod(seconds, 86400)
    h, r = divmod(r, 3600)
    m = r // 60
    if d:
        return f"{d}d {h}h"
    if h:
        return f"{h}h {m:02d}m"
    return f"{m}m"


def short(s: str, n: int) -> str:
    s = " ".join((s or "").split())
    return s if len(s) <= n else s[: n - 1] + "…"


# ---------------------------------------------------------------- ledgers
class Event:
    __slots__ = ("line", "body", "state", "time", "approx", "lineno")

    def __init__(self, line, lineno):
        self.line = line
        self.body = []
        self.lineno = lineno
        m = STATE_RE.search(line)
        self.state = m.group(1).replace(" ", "_") if m else None
        self.time = None
        self.approx = False


def parse_time(text: str, ref_date: dt.date) -> dt.datetime | None:
    text = text.partition("; held ")[2] or text  # kit_hold.py puts the hold's end before its start
    m = ISO_RE.search(text)
    if m:
        t = m.group(2) if len(m.group(2)) == 8 else m.group(2) + ":00"
        tz = m.group(3)
        try:
            if tz:
                tz = "+00:00" if tz == "Z" else (tz if ":" in tz else tz[:3] + ":" + tz[3:])
                d = dt.datetime.fromisoformat(f"{m.group(1)}T{t}{tz}")
                return to_local(d)
            d = dt.datetime.fromisoformat(f"{m.group(1)}T{t}")
            return d.replace(tzinfo=TZ) if TZ else d.astimezone()
        except ValueError:
            return None
    m = HM_RE.search(text)
    if m:
        hh, mm = int(m.group(1)), int(m.group(2))
        if hh > 23 or mm > 59:
            return None
        d = dt.datetime.combine(ref_date, dt.time(hh, mm))
        return d.replace(tzinfo=TZ) if TZ else d.astimezone()
    return None


def read_ledger(path: str) -> tuple[list[Event], float | None, str | None]:
    try:
        st = os.stat(path)
        with open(path, "r", encoding="utf-8", errors="replace") as f:
            lines = f.read().splitlines()
    except Exception as e:
        return [], None, f"{type(e).__name__}: {e}"
    events: list[Event] = []
    for i, ln in enumerate(lines, 1):
        if ln.startswith("## "):
            events.append(Event(ln[3:].strip(), i))
        elif events and ln.strip():
            events[-1].body.append(ln.strip())
    mtime = st.st_mtime
    # Assign times; "HH:MM EET" headings take their date from the nearest ISO
    # timestamp (or the file mtime for the tail).
    iso_idx = []
    for idx, ev in enumerate(events):
        m = ISO_RE.search(ev.line)
        if m:
            iso_idx.append(idx)
    mt = dt.datetime.fromtimestamp(mtime, TZ) if TZ else dt.datetime.fromtimestamp(mtime).astimezone()
    for idx, ev in enumerate(events):
        ref = mt.date()
        if not ISO_RE.search(ev.line) and HM_RE.search(ev.line):
            nxt = next((j for j in iso_idx if j > idx), None)
            prv = next((j for j in reversed(iso_idx) if j < idx), None)
            src = nxt if nxt is not None else prv
            if src is not None:
                t = parse_time(events[src].line, ref)
                if t:
                    ref = t.date()
                    hm = HM_RE.search(ev.line)
                    cand = dt.datetime.combine(ref, dt.time(int(hm.group(1)), int(hm.group(2))))
                    cand = cand.replace(tzinfo=TZ) if TZ else cand.astimezone()
                    if nxt is not None and cand > t + dt.timedelta(hours=2):
                        cand -= dt.timedelta(days=1)
                    if nxt is None and cand < t - dt.timedelta(hours=2):
                        cand += dt.timedelta(days=1)
                    ev.time = cand
                    continue
        ev.time = parse_time(ev.line, ref)
    # Untimed headings: bracket between neighbours; the tail uses file mtime.
    for idx, ev in enumerate(events):
        if ev.time is not None:
            continue
        ev.approx = True
        if idx == len(events) - 1:
            ev.time = mt
            continue
        prev_t = next((events[j].time for j in range(idx - 1, -1, -1) if events[j].time and not events[j].approx), None)
        next_t = next((events[j].time for j in range(idx + 1, len(events)) if events[j].time and not events[j].approx), None)
        ev.time = prev_t or next_t
    return events, mtime, None


def text_of(ev: Event) -> str:
    return ev.line + " " + " ".join(ev.body)


def holder_of(ev: Event) -> str:
    t = strip_lead_time(ev.line)
    req = re.search(r"requested_by=([^;\s]+)", t)
    own = re.search(r"\bowner[= ]+(.+?)(?:[;,]|,? re-verify| evidence|$)", t)
    parts = []
    if own:
        o = own.group(1).strip().rstrip(",")
        o = re.split(r";", o)[0].strip()
        parts.append(o)
    if req and (not parts or req.group(1) not in parts[0]):
        parts.append(f"requested_by {req.group(1)}")
    if not parts:
        m = re.search(r"lander-hilq\s+[AB]\s+fes#\S+\s+@\s+\S+", t)
        if m:
            parts.append(m.group(0))
        else:
            m = re.search(r"baseline (?:maintenance|activation)[^;(]*(?:\(lander-hilq baseline\.py pid \d+\))?", t)
            if m:
                parts.append(short(m.group(0), 80))
    if not parts:
        m = re.search(r"(?:held|claimed|hold) by ([^;,]+)", t, re.I)
        if m:
            parts.append(m.group(1).strip())
    if not parts:
        # fall back to the text right after the dash
        m = re.search(r"[—-]\s*(.+)", t)
        parts.append(short(m.group(1) if m else t, 70))
    return " / ".join(parts)


def pr_head(ev: Event) -> str:
    t = text_of(ev)
    out = []
    m = re.search(r"fes#([\w.-]+)\s*@\s*([0-9a-f]{7,40})", t)
    if m:
        out.append(f"#{m.group(1)} @ {m.group(2)[:8]}")
    else:
        m = re.search(r"\bPR\s*#?(\d+)", t)
        b = re.search(r"branch[= ]+([^,;\s]+)", t)
        if m:
            out.append(f"#{m.group(1)}")
        elif b:
            out.append(b.group(1))
        h = re.search(r"\b(?:exact-head|head)[= ]+([0-9a-f]{7,40})", t)
        if h:
            out.append(f"@ {h.group(1)[:8]}")
    if not out:
        m = re.search(r"baseline (?:activation|maintenance holds the kit \(lander-hilq baseline\.py pid \d+\))?\s*([0-9a-f]{8,40})?", t)
        if "baseline" in t and m and m.group(1):
            out.append(f"baseline {m.group(1)[:8]}")
    return " ".join(out)


KIT_IDS = {"de25-j8g", "de25-cbl", "kita", "kitb", "de25", "d25", "trwu8j8g", "trwu8cbl"}


def strip_lead_time(t: str) -> str:
    t = re.sub(r"^\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}(?::\d{2})?(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?\s+", "", t)
    t = re.sub(r"^\d{1,2}:\d{2}(?::\d{2})?\s+(?:EET|EEST)\s+", "", t)
    return t


def actor_of(ev: Event) -> str:
    t = strip_lead_time(ev.line)
    for pat in (r"cleared by ([^:;]+?)(?: at | after|:|;|$)", r"released by ([^;,]+)",
                r"requested_by=([^;\s]+)", r"\bowner[= ]+([^;,]+?)(?:[;,]| re-verify|$)"):
        m = re.search(pat, t)
        if m:
            a = m.group(1).strip()
            if a == "de25-pool-run" or a.lower() in KIT_IDS:
                continue
            return short(a, 60)
    m = re.search(r"lander-hilq\s+[AB]\b", t)
    if m:
        return "lander-hilq"
    if re.search(r"\bbaseline (?:maintenance|activation|[0-9a-f]{8,40}\b)", t):
        return "lander-hilq baseline"
    m = re.search(r"^KIT \S+ \S+(?: \([^)]*\))?\s*[—-]\s*([^;,—(]+)", t)
    if m:
        a = m.group(1).strip()
        if a.lower() not in KIT_IDS and not a.startswith("de25-pool-run"):
            return short(a, 60)
    return ""


def job_actor(events: list[Event], idx: int) -> str:
    """Who ran the job that ended at events[idx]; falls back to the preceding claim."""
    a = actor_of(events[idx])
    if a:
        return a
    for prev in reversed(events[max(0, idx - 6):idx]):
        if prev.state in ("IN_USE", "CLAIMED", "HELD", "HOLD"):
            h = holder_of(prev)
            if h:
                return h
        if prev.state == "FREE":
            break
    return actor_of(events[idx]) or "unknown"


def result_of(ev: Event) -> str:
    t = text_of(ev)
    bits = []
    m = re.search(r"HIL_VERDICT\s+(\w+)", t)
    if m:
        bits.append(m.group(1))
    m = re.search(r"\bverdict[=: ]+(PASS|FAIL|INCONCLUSIVE|NOTSTARTED)\b", t)
    if m and m.group(1) not in bits:
        bits.append(m.group(1))
    m = re.search(r"\bsmoke=(PASS|FAIL|SKIP\w*|NOT_RUN|N/A)", t)
    if m:
        bits.append(f"smoke {m.group(1)}")
    m = re.search(r"\brestore=(PASS|FAIL)", t)
    if m:
        bits.append(f"restore {m.group(1)}")
    m = re.search(r"\brc=(\d+)", t)
    if m:
        bits.append(f"rc={m.group(1)}")
    m = re.search(r"\bquake=(PASS|FAIL)", t)
    if m:
        bits.append(f"quake {m.group(1)}")
    if not bits and re.search(r"FREE[^—-]*[—-]\s*baseline [0-9a-f]{8,40}\b", strip_lead_time(ev.line)):
        bits.append("baseline activated")
    if not bits:
        if re.search(r"baseline restored|baseline verified|done, baseline", t, re.I):
            bits.append("done, baseline restored")
        elif re.search(r"\bPASS\b", t):
            bits.append("PASS")
        elif re.search(r"\bFAIL", t):
            bits.append("FAIL")
    return ", ".join(bits) if bits else "no result recorded"


def reason_of(ev: Event) -> str:
    t = ev.line
    m = re.search(r"[—-]\s*(.*)", t)
    r = m.group(1) if m else t
    rm = re.search(r"\breason ([^;]+(?:;[^;]+)?)", t)
    if rm:
        own = re.search(r"\bowner ([^;]+)", t)
        r = rm.group(1).strip()
    r = re.sub(r"^(de25-j8g|de25-cbl|kitA|kitB)\s*;\s*", "", r)
    r = re.sub(r"\s*Evidence\s+\S+\s*$", "", r)
    return short(r, 260)


# ---------------------------------------------------------------- locks
def lock_holders() -> dict[int, list[dict]]:
    held: dict[int, list[dict]] = {}
    try:
        with open("/proc/locks") as f:
            rows = f.read().splitlines()
    except Exception:
        return held
    for line in rows:
        p = line.split()
        waiting = False
        if p and p[0] == "->":
            p = p[1:]
            waiting = True
        elif len(p) > 1 and p[1] == "->":
            p = p[2:]
            waiting = True
        try:
            i = p.index("ADVISORY")
            pid = int(p[i + 2])
            ino = int(p[i + 3].rsplit(":", 1)[1])
        except Exception:
            continue
        cmd = "?"
        try:
            with open(f"/proc/{pid}/cmdline", "rb") as c:
                cmd = c.read().replace(b"\0", b" ").decode(errors="replace").strip()
            if not cmd:
                cmd = "(process exited or no cmdline)"
        except FileNotFoundError:
            cmd = "(holder process already exited)"
        except Exception:
            pass
        held.setdefault(ino, []).append({"pid": pid, "waiting": waiting, "cmd": cmd})
    return held


def locks_for(paths: list[str], held: dict[int, list[dict]]) -> list[dict]:
    out = []
    for p in paths:
        try:
            ino = os.stat(p).st_ino
        except Exception:
            continue
        for h in held.get(ino, []):
            item = {"lock": os.path.basename(p), **h}
            if not any(o["pid"] == item["pid"] and o["waiting"] == item["waiting"] for o in out):
                out.append(item)
    return out


def lock_text(hs: list[dict]) -> str:
    if not hs:
        return "none held"
    parts = []
    for h in hs:
        cmd = h["cmd"]
        m = re.search(r"--kit\s+(\S+)", cmd)
        parts.append(("waiting " if h["waiting"] else "") + f"pid {h['pid']}: {short(cmd, 90)}")
    return "; ".join(parts)


# ---------------------------------------------------------------- ssh
def ssh_check(kit: dict, timeout: int = 3) -> dict:
    remote = "cat /proc/sys/kernel/random/boot_id; cat /proc/uptime; cat /media/fat/fogcast/dev-mode.json 2>/dev/null; true"
    cmds = []
    if shutil.which("sshpass") and os.path.isfile(KIT_LOGIN):
        cmds.append(["sshpass", "-f", KIT_LOGIN, "ssh", "-n", "-o", f"ConnectTimeout={timeout}",
                     "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null",
                     "-o", "LogLevel=ERROR", "-o", "PubkeyAuthentication=no",
                     "-o", "PreferredAuthentications=password", f"root@{kit['host']}", remote])
    cmds.append(["ssh", "-n", "-o", "BatchMode=yes", "-o", f"ConnectTimeout={timeout}",
                 "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null",
                 "-o", "LogLevel=ERROR", f"root@{kit['host']}", remote])
    err = "unknown"
    for cmd in cmds:
        try:
            r = subprocess.run(cmd, capture_output=True, text=True, timeout=timeout + 2)
        except subprocess.TimeoutExpired:
            err = f"timeout ({timeout}s)"
            continue
        except Exception as e:
            err = f"{type(e).__name__}"
            continue
        if r.returncode == 0 and r.stdout.strip():
            lines = r.stdout.split()
            boot = lines[0] if lines else "?"
            up = None
            try:
                up = float(lines[1])
            except Exception:
                pass
            return {"ok": True, "boot_id": boot, "uptime_s": up, "detail": "",
                    "hold": bool(re.search(r'"hold"\s*:\s*true', r.stdout))}
        err = short((r.stderr or r.stdout).strip().splitlines()[-1] if (r.stderr or r.stdout).strip() else f"rc={r.returncode}", 80)
    return {"ok": False, "boot_id": None, "uptime_s": None, "detail": err}


def reach_text(r: dict | None) -> str:
    if not r:
        return "unknown"
    if not r.get("ok"):
        return f"unreachable ({r.get('detail') or 'unknown'})"
    up = r.get("uptime_s")
    ups = fmt_dur(up) if up is not None else "unknown"
    b = r.get("boot_id") or "?"
    hold = ", held by the person at the kit" if r.get("hold") else ""
    return f"up, boot {b[:8]}, uptime {ups}{hold}"


# ---------------------------------------------------------------- queues
def pool_queue() -> list[dict] | str:
    d = os.path.join(LOCKDIR, "de25-queue")
    try:
        files = sorted(f for f in glob.glob(os.path.join(d, "*.json")))
    except Exception as e:
        return f"unknown ({e})"
    out = []
    for f in files:
        try:
            with open(f) as fh:
                t = json.load(fh)
        except Exception:
            out.append({"file": os.path.basename(f), "error": "unreadable"})
            continue
        alive = None
        try:
            alive = os.path.exists(f"/proc/{int(t.get('pid'))}")
        except Exception:
            pass
        created = None
        try:
            created = to_local(dt.datetime.fromisoformat(t["created_utc"]))
        except Exception:
            pass
        cmd = t.get("command") or []
        out.append({"owner": t.get("owner", "?"), "only": t.get("only"), "needs_video": t.get("needs_video"),
                    "pid": t.get("pid"), "alive": alive, "created": created,
                    "cmd": short(" ".join(map(str, cmd)), 110)})
    return out


def hilq_queue() -> list[dict] | str:
    try:
        with open(QUEUE_JSON) as f:
            q = json.load(f)
    except Exception as e:
        return f"unknown ({type(e).__name__})"
    out = []
    if isinstance(q, dict):
        items = q.items()
    elif isinstance(q, list):
        items = [(str(i), v) for i, v in enumerate(q)]
    else:
        return "unknown (unexpected format)"
    def order(item):
        k = item[0]
        return (0, int(k)) if str(k).isdigit() else (1, str(k))
    for k, v in sorted(items, key=order):
        if not isinstance(v, dict):
            continue
        b, r = v.get("build"), v.get("run")
        kind = v.get("kind")
        if kind == "draft" or v.get("why") == "draft PR":
            continue
        out.append({"pr": k, "head": str(v.get("head", ""))[:8], "build": b or "-", "run": r or "-",
                    "kind": kind, "target": v.get("kit_target"),
                    "title": short(v.get("title", ""), 70),
                    "why": short(v.get("seal_note") or v.get("build_err") or v.get("why") or "", 120)})
    return out


# ---------------------------------------------------------------- collect
def analyse_kit(kit: dict, held: dict, reach: dict | None, hist_n: int) -> dict:
    path = os.path.join(LEDGERS, kit["ledger"])
    info = {"kit": kit, "ledger": path, "errors": []}
    events, mtime, err = read_ledger(path)
    info["locks"] = locks_for(kit["locks"], held)
    info["reach"] = reach
    if err or not events:
        info["errors"].append(err or "no ledger headings")
        info["state"] = "unknown"
        return info
    cur = events[-1]
    info["state"] = cur.state or "unknown"
    info["current"] = cur
    # since: walk back while the state stays the same; each hold heading is a hold of its own
    j = len(events) - 1
    while j > 0 and cur.state not in ("HELD", "HOLD") and events[j - 1].state == cur.state:
        j -= 1
    since_ev = events[j]
    info["since"] = since_ev.time
    info["since_approx"] = since_ev.approx
    info["since_dur"] = (now_local() - since_ev.time).total_seconds() if since_ev.time else None
    # holder: for IN USE use the claim; otherwise show who released/marked it
    if cur.state in ("IN_USE", "CLAIMED", "HELD", "HOLD"):
        info["holder"] = holder_of(since_ev if since_ev.state == cur.state else cur)
        info["pr"] = pr_head(since_ev) or pr_head(cur)
    else:
        info["holder"] = "— (released by " + job_actor(events, len(events) - 1) + ")"
        info["pr"] = pr_head(cur)
    # last finished job: last FREE heading
    fin = next((e for e in reversed(events) if e.state == "FREE"), None)
    if fin:
        info["last_finished"] = {"time": fin.time, "approx": fin.approx, "who": job_actor(events, events.index(fin)),
                                 "result": result_of(fin), "pr": pr_head(fin), "text": short(fin.line, 300)}
    else:
        info["last_finished"] = None
    bad = next((e for e in reversed(events) if e.state in BAD_STATES), None)
    if bad:
        who = actor_of(bad)
        if not who:
            who = job_actor(events, events.index(bad))
        info["last_bad"] = {"time": bad.time, "approx": bad.approx, "state": bad.state, "who": who,
                            "reason": reason_of(bad)}
    else:
        info["last_bad"] = None
    info["history"] = events[-hist_n:]
    return info


def not_taking_jobs() -> dict | str:
    """FREE DE25 kits the pool passes over, and why (fes PR 1108); a string when the pool did not answer."""
    try:
        r = subprocess.run([sys.executable, "-B", POOL_PY, "--queue"], capture_output=True, text=True, timeout=25)
        return dict(json.loads(r.stdout).get("not_taking_jobs") or {})
    except Exception as e:
        return f"unknown ({type(e).__name__})"


def join_refusals(known: list[dict]) -> list[dict] | str:
    """Kits the last join pass (kit_join.py) turned away, and why; kits that already have a card are left out."""
    unit = "lander-kitjoin.service"
    try:
        run = subprocess.run(["systemctl", "--user", "show", unit, "-p", "InvocationID", "--value"],
                             capture_output=True, text=True, timeout=5).stdout.strip()
        if not run:
            return []
        r = subprocess.run(["journalctl", "--user", "-o", "cat", "--no-pager", f"_SYSTEMD_INVOCATION_ID={run}"],
                           capture_output=True, text=True, timeout=10)
    except Exception as e:
        return f"unknown ({type(e).__name__})"
    hosts = set()
    for k in known:
        try:
            hosts.add(socket.gethostbyname(k["host"]))
        except OSError:
            pass
    out = []
    for line in r.stdout.splitlines():
        m = re.fullmatch(r"kit_join: ([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}) at (\S+) left as it is: (.+)", line)
        if m and m.group(2) not in hosts and m.group(3) not in ("it is not a DE25 kit running Linux", "developer mode is off"):
            out.append({"target": m.group(1), "host": m.group(2), "reason": m.group(3)})
    return out


def mark_not_taking(kits: list[dict], pool: dict | str) -> None:
    for k in kits:
        if k.get("state") == "FREE" and isinstance(pool, dict) and k["kit"]["key"] in pool:
            k["state"], k["not_taking"] = "NOT_TAKING_JOBS", str(pool[k["kit"]["key"]])


def _quartus_safe():
    try:
        return quartus_collect()
    except Exception as ex:
        return f"{type(ex).__name__}: {ex}"


def collect(args) -> dict:
    _vex = concurrent.futures.ThreadPoolExecutor(max_workers=1)
    _vfut = _vex.submit(_verilator_safe)
    held = lock_holders()
    all_kits = KITS + joined_kits()
    reach: dict[str, dict] = {}
    if not args.no_ssh:
        with concurrent.futures.ThreadPoolExecutor(max_workers=4) as ex:
            futs = {ex.submit(ssh_check, k, 3): k["key"] for k in all_kits}
            for f in concurrent.futures.as_completed(futs, timeout=20):
                try:
                    reach[futs[f]] = f.result()
                except Exception as e:
                    reach[futs[f]] = {"ok": False, "detail": type(e).__name__}
    kits = []
    for k in all_kits:
        try:
            kits.append(analyse_kit(k, held, reach.get(k["key"]), args.history))
        except Exception as e:
            kits.append({"kit": k, "state": "unknown", "errors": [f"{type(e).__name__}: {e}"],
                         "locks": [], "reach": reach.get(k["key"])})
    if not args.no_ssh:
        mark_not_taking(kits, not_taking_jobs())
    return {"generated": now_local(), "kits": kits, "refused": join_refusals(KITS), "shadow": locks_for(SHADOW_LOCKS, held),
            "pool": pool_queue(), "hilq": hilq_queue(), "quartus": _quartus_safe(),
            "verilator": _vfut.result()}



# ---------------------------------------------------------------- quartus
# Read-only view of the Quartus lease pools on every build host. Holders and
# blocked waiters come from /proc/locks, slot waiters from open descriptors,
# memory-admission waiters from /tmp/fes-quartus-admission-waiting. Nothing
# here opens a lock file for locking, and nothing is written anywhere.
QUARTUS_LOCAL_HOSTS = ("powerboat", "chip-30x0-ai-dev", "fes-hetzner")
QUARTUS_BURST_HOSTS = ("fes-gcp-burst",)
QUARTUS_SSH_TIMEOUT = 6
QUARTUS_LEGACY_CHIP = "/tmp/lander-quartus-3090.lock"
# Fallback pools from quartus_tools.LEASE_POOLS, used only when a host has no pool file.
QUARTUS_FALLBACK_POOLS = {
    "chip-30x0-ai-dev": {"pro": [QUARTUS_LEGACY_CHIP], "lite": ["/tmp/fes-quartus-lite-1.lock", QUARTUS_LEGACY_CHIP]},
    "powerboat": {"pro": ["/tmp/fes-quartus-pro-1.lock", "/tmp/lander-quartus-powerboat-pro.lock"],
                  "lite": ["/tmp/fes-quartus-lite-1.lock", "/tmp/fes-quartus-lite-2.lock", "/tmp/lander-quartus-lite.lock"]},
    "fes-hetzner": {"pro": 4, "lite": 4},
    "fes-gcp-burst": {"pro": 2, "lite": 3},
}
QUARTUS_STAGE_ORDER = [
    ("quartus_asm", "assembler"), ("quartus_sta", "timing analysis"), ("quartus_fit", "fitter"),
    ("quartus_syn", "synthesis"), ("quartus_map", "synthesis (map)"), ("quartus_cdb", "synthesis (cdb)"),
    ("quartus_ipgenerate", "IP generation"), ("qsys-generate", "IP generation"),
    ("quartus_sh", "compile flow"),
]


QUARTUS_PROBE = r"""
import json, os, re, sys, time

def rd(p, n=65536):
    try:
        with open(p, "rb") as f:
            return f.read(n)
    except OSError:
        return b""

def stat_fields(pid):
    b = rd("/proc/%d/stat" % pid, 4096)
    try:
        return b.rsplit(b")", 1)[1].split()
    except IndexError:
        return None

def start_ticks(pid):
    f = stat_fields(pid)
    return f[19].decode() if f and len(f) > 19 else ""

def cmdline(pid):
    return rd("/proc/%d/cmdline" % pid, 8192).replace(b"\0", b" ").decode(errors="replace").strip()

def cwd_of(pid):
    try:
        return os.readlink("/proc/%d/cwd" % pid)
    except OSError:
        return ""

def environ_value(pid, key):
    for item in rd("/proc/%d/environ" % pid, 262144).split(b"\0"):
        if item.startswith(key.encode() + b"="):
            return item.split(b"=", 1)[1].decode(errors="replace")
    return None

out = {"hostname": os.uname().nodename, "epoch": time.time()}
try:
    out["boot"] = float(re.search(r"^btime (\d+)", rd("/proc/stat", 1 << 20).decode(), re.M).group(1))
except Exception:
    out["boot"] = None
hz = os.sysconf("SC_CLK_TCK")

# pool file (host-owned), raw text only
pool_text, pool_src = None, None
for p in (os.environ.get("FES_QUARTUS_POOL_FILE"), os.path.expanduser("~/.config/fes/quartus-pool.toml"),
          "/etc/fes/quartus-pool.toml"):
    if p and os.path.isfile(p):
        pool_text, pool_src = rd(p).decode(errors="replace"), p
        break
out["pool_text"], out["pool_src"] = pool_text, pool_src

# locks: holders and blocked waiters, keyed by inode
held, blocked = {}, {}
for line in rd("/proc/locks", 1 << 22).decode(errors="replace").splitlines():
    f = line.split()
    is_blocked = False
    if f and f[0] == "->":
        f, is_blocked = f[1:], True
    elif len(f) > 1 and f[1] == "->":
        f, is_blocked = f[2:], True
    if len(f) >= 6 and f[1] == "FLOCK":
        try:
            ino = int(f[5].rsplit(":", 1)[1]); pid = int(f[4])
        except ValueError:
            continue
        (blocked if is_blocked else held).setdefault(ino, set()).add(pid)
out["held"] = {str(k): sorted(v) for k, v in held.items()}
out["blocked"] = {str(k): sorted(v) for k, v in blocked.items()}

slot_files = {}
for name in os.listdir("/tmp"):
    if re.fullmatch(r"(fes-quartus-(lite|pro)-\d+|lander-quartus-[\w.-]+)\.lock", name):
        p = "/tmp/" + name
        try:
            slot_files[p] = os.stat(p).st_ino
        except OSError:
            pass
out["slot_files"] = slot_files
meta = {}
for name in os.listdir("/tmp"):
    if name.endswith(".lock.quartus-job.json"):
        try:
            meta["/tmp/" + name[: -len(".quartus-job.json")]] = json.loads(rd("/tmp/" + name))
        except Exception:
            pass
out["meta"] = meta

waiters = {}
wd = "/tmp/fes-quartus-admission-waiting"
try:
    names = os.listdir(wd)
except OSError:
    names = []
for name in names:
    if not name.isdigit():
        continue
    pid = int(name)
    rec = rd(os.path.join(wd, name), 64).decode(errors="replace").strip()
    try:
        mtime = os.stat(os.path.join(wd, name)).st_mtime
    except OSError:
        mtime = None
    waiters[name] = {"recorded": rec, "start": start_ticks(pid), "alive": os.path.exists("/proc/%d" % pid),
                     "mtime": mtime}
out["admission_waiters"] = waiters

# processes that have a slot file open (slot waiters poll with LOCK_NB and keep them open)
opens = {}
for entry in os.listdir("/proc"):
    if not entry.isdigit():
        continue
    fdd = "/proc/%s/fd" % entry
    try:
        fds = os.listdir(fdd)
    except OSError:
        continue
    for fd in fds:
        try:
            t = os.readlink(os.path.join(fdd, fd))
        except OSError:
            continue
        if t in slot_files:
            opens.setdefault(entry, set()).add(t)
out["opens"] = {k: sorted(v) for k, v in opens.items()}

# full process table (cheap)
procs = {}
for entry in os.listdir("/proc"):
    if not entry.isdigit():
        continue
    f = stat_fields(int(entry))
    if not f:
        continue
    try:
        procs[entry] = [int(f[1]), f[0].decode(), int(f[19])]
    except (ValueError, IndexError):
        continue
out["procs"] = procs
out["hz"] = hz

children = {}
for pid, (pp, st, stk) in procs.items():
    children.setdefault(str(pp), []).append(pid)

def tree(root):
    seen, stack = [], [str(root)]
    while stack:
        p = stack.pop()
        if p in seen:
            continue
        seen.append(p)
        stack.extend(children.get(p, []))
    return seen

TOOL = re.compile(r"^(quartus_[a-z]+|qsys-generate|qsys-script|quartus_ipgenerate)$")
def base(pid):
    raw = rd("/proc/%s/cmdline" % pid, 4096).split(b"\0", 1)[0].decode(errors="replace")
    return os.path.basename(raw)

def tools_in_tree(root):
    found = []
    for p in tree(root):
        if procs.get(p, [0, "", 0])[1] == "Z":
            continue
        b = base(p)
        if TOOL.match(b):
            found.append(b)
    return found

def owner_file(paths):
    for start in paths:
        if not start:
            continue
        d = start if os.path.isdir(start) else os.path.dirname(start)
        for _ in range(7):
            f = os.path.join(d, "OWNER")
            if os.path.isfile(f):
                txt = rd(f, 4096).decode(errors="replace")
                m = re.search(r"^owner:\s*(.+)$", txt, re.M)
                if m:
                    return {"owner": m.group(1).strip()[:160], "file": f}
            nd = os.path.dirname(d)
            if nd == d or d in ("/home/deano", "/home", "/"):
                break
            d = nd
    return None

def git_head(d):
    if not d:
        return None
    try:
        import subprocess
        r = subprocess.run(["git", "-C", d, "rev-parse", "HEAD"], capture_output=True, text=True, timeout=3)
        if r.returncode == 0:
            return r.stdout.strip()
    except Exception:
        pass
    return None

interesting = set(int(k) for k in opens) | set(int(k) for k in waiters if k.isdigit())
for v in held.values():
    interesting |= v
for v in blocked.values():
    interesting |= v
dispatchers = []
quartus_procs = []
for pid, (pp, st, stk) in procs.items():
    b = base(pid)
    if b.startswith("python"):
        c = cmdline(int(pid))
        if re.search(r"quartus_jobs(\.py)?\s+(remote|run|pick)\b", c):
            interesting.add(int(pid))
            if re.search(r"quartus_jobs(\.py)?\s+remote\b", c):
                dispatchers.append(int(pid))
    if TOOL.match(b) and st != "Z":
        quartus_procs.append(int(pid))

def ancestors(pid):
    anc, p = [], pid
    for _ in range(40):
        pp = procs.get(str(p), [0])[0]
        if pp <= 1:
            break
        anc.append(pp)
        p = pp
    return anc

details = {}
for pid in sorted(interesting):
    if not os.path.exists("/proc/%d" % pid):
        continue
    c = cmdline(pid)
    cwd = cwd_of(pid)
    run_dir = environ_value(pid, "FES_QUARTUS_RUN_DIR")
    job = None
    if run_dir:
        try:
            job = json.loads(rd(os.path.join(run_dir, "job.json"), 65536))
            if isinstance(job, dict):
                job = {k: job.get(k) for k in ("commit", "host", "edition", "label")}
        except Exception:
            job = None
    outs = re.findall(r"(?:--output|--package-output|--fetch)[= ]+(\S+)", c)
    log = None
    try:
        t = os.readlink("/proc/%d/fd/2" % pid)
        if os.path.isfile(t):
            log = t
    except OSError:
        pass
    log_tail = ""
    if log:
        try:
            with open(log, "rb") as fh:
                fh.seek(0, 2)
                size = fh.tell()
                fh.seek(max(0, size - 6000))
                log_tail = fh.read().decode(errors="replace")
        except OSError:
            pass
    details[str(pid)] = {
        "cmd": c[:1500], "cwd": cwd, "run_dir": run_dir, "job": job,
        "owner": owner_file([cwd] + outs + ([run_dir] if run_dir else [])),
        "git_head": git_head(cwd),
        "ancestors": ancestors(pid),
        "kid_cmds": [cmdline(int(k))[:200] for k in children.get(str(pid), [])],
        "ancestor_cmds": [cmdline(a)[:300] for a in ancestors(pid)[:12]],
        "tools": tools_in_tree(pid),
        "log": log, "log_tail": log_tail[-3000:],
        "start_epoch": (out["boot"] + procs[str(pid)][2] / hz) if out["boot"] and str(pid) in procs else None,
        "kids": [cmdline(int(k))[:200] for k in children.get(str(pid), [])],
    }
out["details"] = details
out["dispatchers"] = dispatchers

qp = []
for pid in quartus_procs:
    anc, p = [], pid
    for _ in range(40):
        pp = procs.get(str(p), [0])[0]
        if pp <= 1:
            break
        anc.append(pp)
        p = pp
    qp.append({"pid": pid, "name": base(pid), "ancestors": anc, "cwd": cwd_of(pid),
               "start_epoch": (out["boot"] + procs[str(pid)][2] / hz) if out["boot"] else None,
               "cmd": cmdline(pid)[:200]})
out["quartus_procs"] = qp
print(json.dumps(out))
"""


def _q_epoch(ts):
    if ts is None:
        return None
    return dt.datetime.fromtimestamp(ts, TZ) if TZ else dt.datetime.fromtimestamp(ts).astimezone()


def _q_run_probe_local() -> dict:
    r = subprocess.run([sys.executable, "-c", QUARTUS_PROBE], capture_output=True, text=True, timeout=15)
    if r.returncode != 0:
        lines = (r.stderr or "").strip().splitlines()
        raise RuntimeError(short(lines[-1] if lines else f"rc={r.returncode}", 120))
    return json.loads(r.stdout)


def _q_run_probe_remote(host: str) -> dict:
    cmd = ["ssh", "-o", "BatchMode=yes", "-o", f"ConnectTimeout={QUARTUS_SSH_TIMEOUT}",
           "-o", "ServerAliveInterval=3", "-o", "ServerAliveCountMax=2", host, "python3 -"]
    r = subprocess.run(cmd, input=QUARTUS_PROBE, capture_output=True, text=True, timeout=QUARTUS_SSH_TIMEOUT + 4)
    if r.returncode != 0:
        msg = (r.stderr or r.stdout).strip().splitlines()
        raise RuntimeError(short(msg[-1] if msg else f"ssh rc={r.returncode}", 120))
    return json.loads(r.stdout)


def _q_tailscale_offline(host: str):
    """'offline, last seen ...' when tailscale knows the peer is offline; None otherwise."""
    try:
        r = subprocess.run(["tailscale", "status"], capture_output=True, text=True, timeout=4)
    except Exception:
        return None
    for line in r.stdout.splitlines():
        parts = line.split()
        if len(parts) >= 2 and parts[1] == host and "offline" in line:
            m = re.search(r"offline(?:, last seen [^,;]+)?", line)
            return m.group(0) if m else "offline"
    return None


def _q_pool(host: str, data: dict):
    text = data.get("pool_text")
    slots = None
    if text:
        try:
            import tomllib
            parsed = tomllib.loads(text)
            if parsed.get("hostname") in (None, data.get("hostname"), host):
                slots = parsed.get("slots")
        except Exception:
            slots = None
    src = f"pool file {data.get('pool_src')}" if slots else "built-in fallback pool"
    if not slots:
        slots = QUARTUS_FALLBACK_POOLS.get(host)
    if not slots:
        return {}, "no pool known"
    out = {}
    for ed in ("pro", "lite"):
        v = slots.get(ed)
        if isinstance(v, int) and not isinstance(v, bool):
            out[ed] = [f"/tmp/fes-quartus-{ed}-{n}.lock" for n in range(1, v + 1)]
        elif isinstance(v, list):
            out[ed] = [str(x) for x in v]
        else:
            out[ed] = []
    return out, src


def _q_label(cmd: str):
    m = re.search(r"--label[= ]+(\S+)", cmd)
    return m.group(1) if m else None


def _q_edition(cmd: str):
    m = re.search(r"--edition[= ]+(\S+)", cmd)
    return m.group(1) if m else None


def _q_commit(det: dict):
    cmd = det.get("cmd") or ""
    m = re.search(r"--commit[= ]+([0-9a-f]{7,40})", cmd)
    if m:
        return m.group(1)
    job = det.get("job") or {}
    if isinstance(job, dict) and job.get("commit"):
        return str(job["commit"])
    m = re.search(r"--fes-rev[= ]+([0-9a-f]{7,40})", cmd)
    if m:
        return m.group(1)
    for a in det.get("ancestor_cmds") or []:
        m = re.search(r"--commit[= ]+([0-9a-f]{7,40})", a)
        if m:
            return m.group(1)
    return det.get("git_head")


def _q_board(det: dict):
    text = " ".join([det.get("cmd") or "", det.get("cwd") or "", det.get("run_dir") or ""])
    found = set()
    if re.search(r"de25", text, re.I):
        found.add("DE25")
    if re.search(r"de10", text, re.I):
        found.add("DE10")
    return found.pop() if len(found) == 1 else None


def _q_stage(tools: list):
    s = set(tools or [])
    for tool, name in QUARTUS_STAGE_ORDER:
        if tool in s:
            return name
    return None


def _q_name(det: dict) -> str:
    cmd = det.get("cmd") or ""
    lab = _q_label(cmd)
    if lab:
        return lab
    tail = cmd.split(" -- ", 1)[-1]
    m = re.search(r"([\w.-]+\.py|[\w.-]+\.sh)\b", tail)
    if m:
        return os.path.basename(m.group(1))
    parts = cmd.split()
    return os.path.basename(parts[1]) if len(parts) > 1 else (parts[0] if parts else "?")


def _q_owner(pid: int, det: dict, details: dict):
    if det.get("owner"):
        return det["owner"]["owner"]
    for a in det.get("ancestors") or []:
        ad = details.get(str(a))
        if ad and ad.get("owner"):
            return ad["owner"]["owner"]
    return None

def _q_analyse_host(host: str, data: dict, checked) -> dict:
    pool, pool_src = _q_pool(host, data)
    slot_files = data.get("slot_files") or {}
    held = {int(k): v for k, v in (data.get("held") or {}).items()}
    blocked = {int(k): v for k, v in (data.get("blocked") or {}).items()}
    details = data.get("details") or {}
    procs = data.get("procs") or {}
    aw = data.get("admission_waiters") or {}
    live_aw = {int(p): w for p, w in aw.items()
               if w.get("alive") and w.get("recorded") and w.get("recorded") == w.get("start")}

    def parent(pid: int) -> int:
        return (procs.get(str(pid)) or [0])[0]

    def ancestors(pid: int) -> list:
        out, p = [], pid
        for _ in range(40):
            p = parent(p)
            if p <= 1:
                break
            out.append(p)
        return out

    slots = []
    holder_slots: dict = {}
    for ed in ("pro", "lite"):
        for path in pool.get(ed, []):
            ino = slot_files.get(path)
            hs = list(held.get(ino, [])) if ino is not None else []
            slots.append({"edition": ed, "path": path, "exists": ino is not None, "holders": hs,
                          "blocked": list(blocked.get(ino, [])) if ino is not None else []})
            for h in hs:
                holder_slots.setdefault(h, []).append((ed, path))
    holder_pids = set(holder_slots)

    def base_rec(pid: int, det: dict) -> dict:
        started = _q_epoch(det.get("start_epoch"))
        return {"host": host, "pid": pid, "name": _q_name(det), "board": _q_board(det),
                "owner": _q_owner(pid, det, details), "commit": _q_commit(det),
                "started": started, "cmd": det.get("cmd") or ""}

    running, waiting = [], []
    for pid, hs in holder_slots.items():
        det = details.get(str(pid)) or {}
        eds = sorted({e for e, _ in hs})
        rec = base_rec(pid, det)
        rec["edition"] = eds[0] if len(eds) == 1 else "+".join(eds)
        rec["slots"] = sorted({os.path.basename(p) for _, p in hs})
        rec["elapsed"] = (checked - rec["started"]).total_seconds() if rec["started"] else None
        if pid in live_aw:
            since = rec["started"]  # the marker is rewritten on every retry, so the process start is the wait start
            reason = "holds its slot but is waiting for memory admission"
            last = None
            for last in re.finditer(r"quartus_jobs: waiting for memory: ([^\n]*)", det.get("log_tail") or ""):
                pass
            if last:
                reason += ": " + short(last.group(1), 170)
            rec.update({"reason": reason, "waiting_since": since,
                        "waited": (checked - since).total_seconds() if since else None})
            waiting.append(rec)
        else:
            stage = _q_stage(det.get("tools") or [])
            if not stage:
                for _, p in hs:
                    mm = (data.get("meta") or {}).get(p)
                    if mm and mm.get("pid") == pid and mm.get("stage"):
                        stage = "lease stage " + str(mm["stage"])
            if not stage:
                stage = "no Quartus program running yet"
            rec["stage"] = stage
            running.append(rec)

    pool_paths = {p for ed in pool.values() for p in ed}
    opener_pids = {int(k) for k in (data.get("opens") or {})}
    for spid, paths in (data.get("opens") or {}).items():
        pid = int(spid)
        if pid in holder_pids or not (set(paths) & pool_paths):
            continue
        anc = set(ancestors(pid))
        if anc & holder_pids or anc & opener_pids:
            continue
        det = details.get(spid) or {}
        rec = base_rec(pid, det)
        eds = sorted({s["edition"] for s in slots if s["path"] in paths})
        rec.update({"edition": "+".join(eds) or None,
                    "reason": "waiting for a free slot (tries every 2 s; no queue order is kept)",
                    "waiting_since": rec["started"],
                    "waited": (checked - rec["started"]).total_seconds() if rec["started"] else None})
        waiting.append(rec)
    for s in slots:
        for pid in s["blocked"]:
            if any(w["pid"] == pid for w in waiting):
                continue
            det = details.get(str(pid)) or {}
            rec = base_rec(pid, det)
            rec.update({"edition": s["edition"], "reason": "blocked on " + os.path.basename(s["path"]),
                        "waiting_since": rec["started"],
                        "waited": (checked - rec["started"]).total_seconds() if rec["started"] else None})
            waiting.append(rec)

    outside = []
    for q in data.get("quartus_procs") or []:
        anc = set(q.get("ancestors") or [])
        if anc & holder_pids or q["pid"] in holder_pids:
            continue
        st = _q_epoch(q.get("start_epoch"))
        outside.append({"host": host, "pid": q["pid"], "name": q["name"], "cwd": q.get("cwd"),
                        "started": st, "elapsed": (checked - st).total_seconds() if st else None})

    used, total = {}, {}
    for ed in ("pro", "lite"):
        ss = [s for s in slots if s["edition"] == ed]
        total[ed] = len(ss)
        used[ed] = sum(1 for s in ss if s["holders"])
    return {"host": host, "state": "ok", "checked": checked, "pool_src": pool_src, "slots": slots,
            "used": used, "total": total, "running": running, "waiting": waiting, "outside": outside,
            "stale_admission_markers": sum(1 for p, w in aw.items()
                                           if not (w.get("alive") and w.get("recorded") == w.get("start"))),
            "dispatchers": data.get("dispatchers") or [], "details": details, "procs": procs}


def _q_remote_waiters(hosts: list, checked) -> list:
    # quartus_jobs.py remote calls (usually on Powerboat) not yet placed on a build host.
    out = []
    for h in hosts:
        if h.get("state") != "ok":
            continue
        details = h["details"]
        procs = h["procs"]
        holder_pids = {r["pid"] for r in h["running"]} | {w["pid"] for w in h["waiting"]}
        for pid in h["dispatchers"]:
            det = details.get(str(pid))
            if not det:
                continue
            tail = det.get("log_tail") or ""
            placed = "running on " in tail or "Quartus lease: holding" in tail
            if not placed:
                for kc in det.get("kid_cmds") or []:
                    first = (kc.split() or [""])[0]
                    if os.path.basename(first) == "ssh" or re.search(r"quartus_jobs(\.py)?\s+run\b", kc):
                        placed = True
            if not placed:
                for k, d2 in details.items():
                    if pid in (d2.get("ancestors") or []) and (
                            re.search(r"quartus_jobs(\.py)?\s+run\b", d2.get("cmd") or "") or int(k) in holder_pids):
                        placed = True
            if placed:
                continue
            started = _q_epoch(det.get("start_epoch"))
            lines = [l for l in tail.splitlines() if l.startswith("quartus_jobs:")]
            last = short(lines[-1], 200) if lines else ""
            cmd = det.get("cmd") or ""
            out.append({"host": h["host"] + " (caller)", "pid": pid, "edition": _q_edition(cmd),
                        "name": _q_label(cmd) or "remote job", "board": _q_board(det),
                        "owner": _q_owner(pid, det, details), "commit": _q_commit(det),
                        "reason": "remote job not yet placed on a build host" + (": " + last if last else ""),
                        "waiting_since": started, "waited": (checked - started).total_seconds() if started else None,
                        "started": started, "cmd": cmd})
    return out


def socket_hostname() -> str:
    import socket
    return socket.gethostname()


def quartus_collect() -> dict:
    checked = now_local()
    names = list(QUARTUS_LOCAL_HOSTS) + list(QUARTUS_BURST_HOSTS)
    local = socket_hostname()
    results: dict = {}

    def one(host: str) -> dict:
        t = now_local()
        try:
            data = _q_run_probe_local() if host == local else _q_run_probe_remote(host)
            return _q_analyse_host(host, data, t)
        except Exception as ex:
            if isinstance(ex, subprocess.TimeoutExpired):
                detail = "no answer within %d s" % (QUARTUS_SSH_TIMEOUT + 4)
            elif isinstance(ex, RuntimeError):
                detail = str(ex)
            else:
                detail = type(ex).__name__
            state = "unreachable"
            if host in QUARTUS_BURST_HOSTS:
                off = _q_tailscale_offline(host)
                if off:
                    state, detail = "off", "Tailscale: " + off
            return {"host": host, "state": state, "checked": t, "detail": detail, "running": [], "waiting": [],
                    "outside": [], "burst": host in QUARTUS_BURST_HOSTS}

    ex = concurrent.futures.ThreadPoolExecutor(max_workers=len(names))
    try:
        futs = {ex.submit(one, h): h for h in names}
        done, _ = concurrent.futures.wait(futs, timeout=QUARTUS_SSH_TIMEOUT + 12)
        for f, h in futs.items():
            if f in done:
                try:
                    results[h] = f.result()
                except Exception as e:
                    results[h] = {"host": h, "state": "unknown", "checked": checked, "detail": type(e).__name__,
                                  "running": [], "waiting": [], "outside": []}
    finally:
        ex.shutdown(wait=False, cancel_futures=True)
    hosts = [results.get(h) or {"host": h, "state": "unknown", "checked": checked, "detail": "no result in time",
                                "running": [], "waiting": [], "outside": []} for h in names]
    _q_fill_from_callers(hosts)
    remote_waiting = _q_remote_waiters(hosts, checked)
    running = [r for h in hosts for r in h["running"]]
    waiting = [w for h in hosts for w in h["waiting"]] + remote_waiting
    outside = [o for h in hosts for o in h["outside"]]
    running.sort(key=lambda r: (names.index(r["host"]), r["started"] or checked))
    waiting.sort(key=lambda w: w["waiting_since"] or checked)
    for h in hosts:
        for k in ("details", "procs", "dispatchers"):
            h.pop(k, None)
    return {"checked": checked, "hosts": hosts, "running": running, "waiting": waiting, "outside": outside}


def _q_when(d) -> str:
    return fmt_time(d) if d else "unknown"


def _q_slots_text(h: dict) -> str:
    return " · ".join("%s %d/%d slots used" % (ed.capitalize(), h["used"][ed], h["total"][ed]) for ed in ("pro", "lite"))


def _q_job_bits(r: dict) -> list:
    bits = []
    if r.get("edition"):
        bits.append(str(r["edition"]).capitalize())
    if r.get("board"):
        bits.append(r["board"])
    if r.get("owner"):
        bits.append("owner: " + r["owner"])
    if r.get("commit"):
        bits.append("@ " + str(r["commit"])[:8])
    return bits


def quartus_text(q) -> str:
    L = ["", "== Quartus jobs (lease pools)"]
    if isinstance(q, str):
        L.append("   unknown (" + q + ")")
        return "\n".join(L) + "\n"
    L.append("   checked %s EET" % q["checked"].strftime("%H:%M:%S"))
    for h in q["hosts"]:
        if h["state"] == "ok":
            extra = ""
            L.append("   %-17s %s%s" % (h["host"], _q_slots_text(h), extra))
        else:
            L.append("   %-17s %s (checked %s EET): %s" % (h["host"], h["state"], h["checked"].strftime("%H:%M:%S"),
                                                         h.get("detail") or ""))
    L.append("   running:")
    if not q["running"]:
        L.append("     none")
    for r in q["running"]:
        L.append("     %-17s %s [%s] started %s (%s) stage: %s pid %s" % (
            r["host"], r["name"], "; ".join(_q_job_bits(r)), _q_when(r["started"]), fmt_dur(r["elapsed"]),
            r.get("stage") or "unknown", r["pid"]))
    L.append("   waiting (listed by how long each has waited; these waits keep no queue order):")
    if not q["waiting"]:
        L.append("     none")
    for w in q["waiting"]:
        L.append("     %-17s %s [%s] waiting %s since %s: %s" % (
            w["host"], w["name"], "; ".join(_q_job_bits(w)), fmt_dur(w.get("waited")), _q_when(w.get("waiting_since")),
            w.get("reason") or ""))
    if q["outside"]:
        L.append("   Quartus programs running outside any lease:")
        for o in q["outside"]:
            L.append("     %-17s %s pid %s started %s (%s) %s" % (o["host"], o["name"], o["pid"], _q_when(o["started"]),
                                                               fmt_dur(o["elapsed"]), o.get("cwd") or ""))
    return "\n".join(L) + "\n"


def quartus_html(q) -> str:
    H = ["<section class='extra'><h2>Quartus jobs (lease pools)</h2>"]
    if isinstance(q, str):
        H.append("<div class='bad'>unknown (" + e(q) + ")</div></section>")
        return "".join(H)
    H.append("<div class='gen'>Checked at %s EET (Europe/Sofia)</div>" % e(q["checked"].strftime("%H:%M:%S")))
    H.append("<table><tr><td class='t'><b>Machine</b></td><td><b>Slots</b></td></tr>")
    for h in q["hosts"]:
        if h["state"] == "ok":
            idle = all(h["used"][ed] == 0 for ed in ("pro", "lite")) and not h["outside"]
            txt = _q_slots_text(h) + (" · idle" if idle else "")
            if h.get("burst"):
                txt += " · burst (paid cloud)"
            H.append("<tr><td class='t'>%s</td><td>%s</td></tr>" % (e(h["host"]), e(txt)))
        else:
            H.append("<tr><td class='t'>%s</td><td class='bad'>%s (checked %s EET): %s</td></tr>" % (
                e(h["host"]), e(h["state"]), e(h["checked"].strftime("%H:%M:%S")), e(h.get("detail") or "")))
    H.append("</table>")
    H.append("<h3 style='font-size:14px;margin:10px 0 4px'>Running now</h3>")
    if not q["running"]:
        H.append("<div>none</div>")
    else:
        H.append("<table><tr><td class='t'><b>Machine</b></td><td><b>Job</b></td><td><b>Started</b></td><td><b>Stage</b></td></tr>")
        for r in q["running"]:
            H.append("<tr><td class='t'>%s</td><td><b>%s</b><br><span class='gen'>%s</span></td>"
                     "<td class='t'>%s<br>%s</td><td>%s</td></tr>" % (
                         e(r["host"]), e(r["name"]), e(" · ".join(_q_job_bits(r))), e(_q_when(r["started"])),
                         e(fmt_dur(r["elapsed"])), e(r.get("stage") or "unknown")))
        H.append("</table>")
    H.append("<h3 style='font-size:14px;margin:10px 0 4px'>Waiting</h3>")
    if not q["waiting"]:
        H.append("<div>none</div>")
    else:
        H.append("<div class='gen'>Listed by how long each has waited. Slot and memory waits retry on a timer and "
                 "keep no queue order, so this is not a turn order.</div><table>"
                 "<tr><td class='t'><b>Where</b></td><td><b>Job</b></td><td><b>Waiting</b></td><td><b>Why</b></td></tr>")
        for w in q["waiting"]:
            H.append("<tr><td class='t'>%s</td><td><b>%s</b><br><span class='gen'>%s</span></td>"
                     "<td class='t'>%s<br>since %s</td><td>%s</td></tr>" % (
                         e(w["host"]), e(w["name"]), e(" · ".join(_q_job_bits(w))), e(fmt_dur(w.get("waited"))),
                         e(_q_when(w.get("waiting_since"))), e(w.get("reason") or "")))
        H.append("</table>")
    if q["outside"]:
        H.append("<h3 style='font-size:14px;margin:10px 0 4px'>Quartus programs running outside any lease</h3><ul>")
        for o in q["outside"]:
            H.append("<li>%s · %s pid %s · started %s (%s)<br><code>%s</code></li>" % (
                e(o["host"]), e(o["name"]), e(o["pid"]), e(_q_when(o["started"])), e(fmt_dur(o["elapsed"])),
                e(o.get("cwd") or "")))
        H.append("</ul>")
    H.append("</section>")
    return "".join(H)


def _q_fill_from_callers(hosts: list) -> None:
    # A job placed on another host by 'quartus_jobs.py remote' records its owner only
    # on the calling machine; match the caller by --label.
    callers = {}
    for h in hosts:
        if h.get("state") != "ok":
            continue
        for pid in h.get("dispatchers") or []:
            det = (h.get("details") or {}).get(str(pid))
            if not det:
                continue
            lab = _q_label(det.get("cmd") or "")
            if lab:
                callers.setdefault(lab, []).append((h["host"], pid, det, h.get("details") or {}))
    for h in hosts:
        if h.get("state") != "ok":
            continue
        for rec in h["running"] + h["waiting"]:
            lab = _q_label(rec.get("cmd") or "")
            if not lab or lab not in callers:
                continue
            for chost, cpid, det, details in callers[lab]:
                if chost == h["host"] and cpid == rec["pid"]:
                    continue
                if not rec.get("owner"):
                    o = _q_owner(cpid, det, details)
                    if o:
                        rec["owner"] = o + " (caller on " + chost + ")"
                if not rec.get("board"):
                    rec["board"] = _q_board(det)
                break




# ---------------------------------------------------------------- verilator
# Read-only view of the Verilator simulation lease pools (verilator_jobs.py) on
# every local build host. Pools are the built-in verilator_tools.LEASE_POOLS:
# slot files /tmp/fes-verilator-slot-N.lock. Holders and blocked waiters come
# from /proc/locks, slot waiters from open descriptors (a waiter keeps every
# slot file of its pool open while it polls), memory/load admission waiters from
# /tmp/fes-verilator-admission-waiting, and job labels from
# <slot>.verilator-job.json. Nothing here locks a file or writes anything.
VERILATOR_HOSTS = ("fes-hetzner", "powerboat", "chip-30x0-ai-dev")
VERILATOR_SSH_TIMEOUT = 6
VERILATOR_POOLS = {"powerboat": 4, "chip-30x0-ai-dev": 2, "fes-hetzner": 8}
VERILATOR_ALIASES = {"fes-build-3090": "chip-30x0-ai-dev"}

VERILATOR_PROBE = r"""
import json, os, re, sys, time

def rd(p, n=65536):
    try:
        with open(p, "rb") as f:
            return f.read(n)
    except OSError:
        return b""

def stat_fields(pid):
    b = rd("/proc/%d/stat" % pid, 4096)
    try:
        return b.rsplit(b")", 1)[1].split()
    except IndexError:
        return None

def start_ticks(pid):
    f = stat_fields(pid)
    return f[19].decode() if f and len(f) > 19 else ""

def cmdline(pid):
    return rd("/proc/%d/cmdline" % pid, 8192).replace(b"\0", b" ").decode(errors="replace").strip()

def cwd_of(pid):
    try:
        return os.readlink("/proc/%d/cwd" % pid)
    except OSError:
        return ""

def environ_value(pid, key):
    for item in rd("/proc/%d/environ" % pid, 262144).split(b"\0"):
        if item.startswith(key.encode() + b"="):
            return item.split(b"=", 1)[1].decode(errors="replace")
    return None

out = {"hostname": os.uname().nodename, "epoch": time.time()}
try:
    out["boot"] = float(re.search(r"^btime (\d+)", rd("/proc/stat", 1 << 20).decode(), re.M).group(1))
except Exception:
    out["boot"] = None
hz = os.sysconf("SC_CLK_TCK")
out["load_1m"] = round(os.getloadavg()[0], 2)
out["cpus"] = os.cpu_count() or 1
try:
    mem = {l.split(":")[0]: int(l.split()[1]) for l in rd("/proc/meminfo", 1 << 16).decode().splitlines()}
    out["available_gib"] = round(mem.get("MemAvailable", 0) / 1048576.0, 1)
except Exception:
    out["available_gib"] = None

held, blocked = {}, {}
for line in rd("/proc/locks", 1 << 22).decode(errors="replace").splitlines():
    f = line.split()
    is_blocked = False
    if f and f[0] == "->":
        f, is_blocked = f[1:], True
    elif len(f) > 1 and f[1] == "->":
        f, is_blocked = f[2:], True
    if len(f) >= 6 and f[1] == "FLOCK":
        try:
            ino = int(f[5].rsplit(":", 1)[1]); pid = int(f[4])
        except ValueError:
            continue
        (blocked if is_blocked else held).setdefault(ino, set()).add(pid)
out["held"] = {str(k): sorted(v) for k, v in held.items()}
out["blocked"] = {str(k): sorted(v) for k, v in blocked.items()}

slot_files, meta = {}, {}
for name in os.listdir("/tmp"):
    if re.fullmatch(r"fes-verilator-slot-\d+\.lock", name):
        p = "/tmp/" + name
        try:
            slot_files[p] = os.stat(p).st_ino
        except OSError:
            pass
    elif re.fullmatch(r"fes-verilator-slot-\d+\.lock\.verilator-job\.json", name):
        try:
            meta["/tmp/" + name[: -len(".verilator-job.json")]] = json.loads(rd("/tmp/" + name))
        except Exception:
            pass
out["slot_files"], out["meta"] = slot_files, meta

waiters = {}
wd = "/tmp/fes-verilator-admission-waiting"
try:
    names = os.listdir(wd)
except OSError:
    names = []
for name in names:
    if not name.isdigit():
        continue
    pid = int(name)
    rec = rd(os.path.join(wd, name), 64).decode(errors="replace").strip()
    waiters[name] = {"recorded": rec, "start": start_ticks(pid), "alive": os.path.exists("/proc/%d" % pid)}
out["admission_waiters"] = waiters

claims = 0
cd = "/tmp/fes-verilator-dispatch-claims"
try:
    cnames = os.listdir(cd)
except OSError:
    cnames = []
now = time.time()
for name in cnames:
    if name.endswith(".json"):
        try:
            if float(json.loads(rd(os.path.join(cd, name)))["expires"]) > now:
                claims += 1
        except Exception:
            pass
out["dispatch_claims"] = claims

opens = {}
for entry in os.listdir("/proc"):
    if not entry.isdigit():
        continue
    fdd = "/proc/%s/fd" % entry
    try:
        fds = os.listdir(fdd)
    except OSError:
        continue
    for fd in fds:
        try:
            t = os.readlink(os.path.join(fdd, fd))
        except OSError:
            continue
        if t in slot_files:
            opens.setdefault(entry, set()).add(t)
out["opens"] = {k: sorted(v) for k, v in opens.items()}

procs = {}
for entry in os.listdir("/proc"):
    if not entry.isdigit():
        continue
    f = stat_fields(int(entry))
    if not f:
        continue
    try:
        procs[entry] = [int(f[1]), f[0].decode(), int(f[19])]
    except (ValueError, IndexError):
        continue
out["procs"] = procs
out["hz"] = hz
children = {}
for pid, (pp, st, stk) in procs.items():
    children.setdefault(str(pp), []).append(pid)

def tree(root):
    seen, stack = [], [str(root)]
    while stack:
        p = stack.pop()
        if p in seen:
            continue
        seen.append(p)
        stack.extend(children.get(p, []))
    return seen

SIMBIN = re.compile(r"^V[A-Za-z0-9_]*$")
def base(pid):
    raw = rd("/proc/%s/cmdline" % pid, 4096).split(b"\0", 1)[0].decode(errors="replace")
    return os.path.basename(raw)

def exe_base(pid):
    try:
        return os.path.basename(os.readlink("/proc/%s/exe" % pid))
    except OSError:
        return ""

def sims_in_tree(root):
    found = []
    for p in tree(root):
        if procs.get(p, [0, "", 0])[1] == "Z":
            continue
        b, eb = base(p), exe_base(p)
        if b == "verilator" or eb == "verilator":
            found.append("verilator")
        elif SIMBIN.match(b) or SIMBIN.match(eb):
            try:
                ex = os.readlink("/proc/%s/exe" % p)
            except OSError:
                ex = ""
            argv0 = rd("/proc/%s/cmdline" % p, 4096).split(b"\0", 1)[0].decode(errors="replace")
            if any(("/obj/" in t or "obj_dir" in t or "/sim/" in t or "/sim_" in t) for t in (ex, argv0)):
                found.append(b if SIMBIN.match(b) else eb)
    return found

def owner_file(paths):
    for start in paths:
        if not start:
            continue
        d = start if os.path.isdir(start) else os.path.dirname(start)
        for _ in range(7):
            f = os.path.join(d, "OWNER")
            if os.path.isfile(f):
                txt = rd(f, 4096).decode(errors="replace")
                m = re.search(r"^owner:\s*(.+)$", txt, re.M)
                if m:
                    return {"owner": m.group(1).strip()[:160], "file": f}
            nd = os.path.dirname(d)
            if nd == d or d in ("/home/deano", "/home", "/"):
                break
            d = nd
    return None

def git_head(d):
    if not d:
        return None
    try:
        import subprocess
        r = subprocess.run(["git", "-C", d, "rev-parse", "HEAD"], capture_output=True, text=True, timeout=3)
        if r.returncode == 0:
            return r.stdout.strip()
    except Exception:
        pass
    return None

def ancestors(pid):
    anc, p = [], pid
    for _ in range(40):
        pp = procs.get(str(p), [0])[0]
        if pp <= 1:
            break
        anc.append(pp)
        p = pp
    return anc

interesting = set(int(k) for k in opens) | set(int(k) for k in waiters if k.isdigit())
for v in held.values():
    interesting |= v
for v in blocked.values():
    interesting |= v
dispatchers = []
sim_procs = []
for pid, (pp, st, stk) in procs.items():
    b = base(pid)
    if b.startswith("python"):
        c = cmdline(int(pid))
        if re.search(r"verilator_jobs(\.py)?\s+(remote|run|pick)\b", c):
            interesting.add(int(pid))
            if re.search(r"verilator_jobs(\.py)?\s+remote\b", c):
                dispatchers.append(int(pid))
    eb0 = exe_base(pid)
    if st != "Z" and (b in ("verilator", "verilator_bin") or eb0 in ("verilator", "verilator_bin")):
        sim_procs.append({"pid": int(pid), "name": "verilator"})
    elif st != "Z" and (SIMBIN.match(b) or SIMBIN.match(eb0)):
        try:
            ex0 = os.readlink("/proc/%s/exe" % pid)
        except OSError:
            ex0 = ""
        a0 = rd("/proc/%s/cmdline" % pid, 4096).split(b"\0", 1)[0].decode(errors="replace")
        if any(("/obj/" in t or "obj_dir" in t or "/sim/" in t or "/sim_" in t) for t in (ex0, a0)):
            sim_procs.append({"pid": int(pid), "name": b if SIMBIN.match(b) else eb0})

details = {}
for pid in sorted(interesting):
    if not os.path.exists("/proc/%d" % pid):
        continue
    c = cmdline(pid)
    cwd = cwd_of(pid)
    run_dir = environ_value(pid, "FES_VERILATOR_RUN_DIR")
    job = None
    owner_env = None
    for item in rd("/proc/%d/environ" % pid, 262144).split(b"\0"):
        if item.startswith(b"FES_WORK_OWNER="):
            owner_env = item.split(b"=", 1)[1].decode(errors="replace")[:160]
    if run_dir:
        try:
            job = json.loads(rd(os.path.join(run_dir, "job.json"), 65536))
            if isinstance(job, dict):
                job = {k: job.get(k) for k in ("commit", "host", "label")}
        except Exception:
            job = None
    log = None
    try:
        t = os.readlink("/proc/%d/fd/2" % pid)
        if os.path.isfile(t):
            log = t
    except OSError:
        pass
    log_tail = ""
    if log:
        try:
            with open(log, "rb") as fh:
                fh.seek(0, 2)
                size = fh.tell()
                fh.seek(max(0, size - 6000))
                log_tail = fh.read().decode(errors="replace")
        except OSError:
            pass
    details[str(pid)] = {
        "cmd": c[:1500], "cwd": cwd, "run_dir": run_dir, "job": job,
        "owner": owner_file([cwd] + ([run_dir] if run_dir else [])),
        "owner_env": owner_env,
        "git_head": git_head(cwd),
        "ancestors": ancestors(pid),
        "ancestor_cmds": [cmdline(a)[:400] for a in ancestors(pid)[:12]],
        "kid_cmds": [cmdline(int(k))[:200] for k in children.get(str(pid), [])],
        "sims": sims_in_tree(pid),
        "log": log, "log_tail": log_tail[-3000:],
        "start_epoch": (out["boot"] + procs[str(pid)][2] / hz) if out["boot"] and str(pid) in procs else None,
    }
out["details"] = details
out["dispatchers"] = dispatchers

sp = []
for pid in sim_procs:
    sp.append({"pid": pid["pid"], "name": pid["name"], "ancestors": ancestors(pid["pid"]), "cwd": cwd_of(pid["pid"]),
               "start_epoch": (out["boot"] + procs[str(pid["pid"])][2] / hz) if out["boot"] and str(pid["pid"]) in procs else None})
out["sim_procs"] = sp
print(json.dumps(out))
"""


def _v_run_probe_local() -> dict:
    r = subprocess.run([sys.executable, "-c", VERILATOR_PROBE], capture_output=True, text=True, timeout=15)
    if r.returncode != 0:
        lines = (r.stderr or "").strip().splitlines()
        raise RuntimeError(short(lines[-1] if lines else f"rc={r.returncode}", 120))
    return json.loads(r.stdout)


def _v_run_probe_remote(host: str) -> dict:
    cmd = ["ssh", "-o", "BatchMode=yes", "-o", f"ConnectTimeout={VERILATOR_SSH_TIMEOUT}",
           "-o", "ServerAliveInterval=3", "-o", "ServerAliveCountMax=2", host, "python3 -"]
    r = subprocess.run(cmd, input=VERILATOR_PROBE, capture_output=True, text=True, timeout=VERILATOR_SSH_TIMEOUT + 4)
    if r.returncode != 0:
        msg = (r.stderr or r.stdout).strip().splitlines()
        raise RuntimeError(short(msg[-1] if msg else f"ssh rc={r.returncode}", 120))
    return json.loads(r.stdout)


def _v_label(cmd: str):
    m = re.search(r"--label[= ]+(\S+)", cmd or "")
    return m.group(1) if m else None


def _v_jobs(cmd: str):
    m = re.search(r"--jobs[= ]+(\d+)", cmd or "")
    return int(m.group(1)) if m else None


def _v_commit(det: dict):
    cmd = det.get("cmd") or ""
    m = re.search(r"--commit[= ]+([0-9a-f]{7,40})", cmd)
    if m:
        return m.group(1)
    job = det.get("job") or {}
    if isinstance(job, dict) and job.get("commit"):
        return str(job["commit"])
    for a in det.get("ancestor_cmds") or []:
        m = re.search(r"--commit[= ]+([0-9a-f]{7,40})", a)
        if m:
            return m.group(1)
    return None


def _v_owner(pid: int, det: dict, details: dict):
    if det.get("owner"):
        return det["owner"]["owner"]
    if det.get("owner_env"):
        return det["owner_env"]
    for a in det.get("ancestors") or []:
        ad = details.get(str(a))
        if ad and ad.get("owner"):
            return ad["owner"]["owner"]
        if ad and ad.get("owner_env"):
            return ad["owner_env"]
    for c in [det.get("cmd") or ""] + list(det.get("ancestor_cmds") or []):
        m = re.search(r"FES_WORK_OWNER=(\"[^\"]+\"|'[^']+'|\S+)", c)
        if m:
            return m.group(1).strip("\"'")[:160]
    return None


def _v_name(det: dict, meta_label=None) -> str:
    if meta_label:
        return str(meta_label)
    cmd = det.get("cmd") or ""
    lab = _v_label(cmd)
    if lab:
        return lab
    tail = cmd.split(" -- ", 1)[-1] if " -- " in cmd else cmd
    m = re.search(r"([\w.-]+\.py|[\w.-]+\.sh)\b", tail)
    if m:
        return os.path.basename(m.group(1))
    parts = tail.split()
    return short(" ".join(parts[:3]), 60) if parts else "?"


def _v_command(det: dict) -> str:
    cmd = det.get("cmd") or ""
    if " -- " in cmd:
        return short(cmd.split(" -- ", 1)[1], 160)
    return short(cmd, 160)


def _v_analyse_host(host: str, data: dict, checked) -> dict:
    slot_files = data.get("slot_files") or {}
    held = {int(k): v for k, v in (data.get("held") or {}).items()}
    blocked = {int(k): v for k, v in (data.get("blocked") or {}).items()}
    details = data.get("details") or {}
    procs = data.get("procs") or {}
    meta = data.get("meta") or {}
    aw = data.get("admission_waiters") or {}
    live_aw = {int(p) for p, w in aw.items()
               if w.get("alive") and w.get("recorded") and w.get("recorded") == w.get("start")}
    canon = VERILATOR_ALIASES.get((data.get("hostname") or "").split(".")[0], host)
    n = VERILATOR_POOLS.get(host) or VERILATOR_POOLS.get(canon) or 1
    pool = ["/tmp/fes-verilator-slot-%d.lock" % i for i in range(1, n + 1)]
    for p in sorted(slot_files):
        if p not in pool:
            pool.append(p)

    def parent(pid: int) -> int:
        return (procs.get(str(pid)) or [0])[0]

    def ancestors(pid: int) -> list:
        out, p = [], pid
        for _ in range(40):
            p = parent(p)
            if p <= 1:
                break
            out.append(p)
        return out

    slots, holder_slots = [], {}
    for path in pool:
        ino = slot_files.get(path)
        hs = list(held.get(ino, [])) if ino is not None else []
        slots.append({"path": path, "exists": ino is not None, "holders": hs,
                      "blocked": list(blocked.get(ino, [])) if ino is not None else []})
        for h in hs:
            holder_slots.setdefault(h, []).append(path)
    holder_pids = set(holder_slots)

    def base_rec(pid: int, det: dict, meta_label=None, meta_jobs=None) -> dict:
        started = _q_epoch(det.get("start_epoch"))
        return {"host": host, "pid": pid, "name": _v_name(det, meta_label),
                "owner": _v_owner(pid, det, details), "commit": _v_commit(det),
                "jobs": meta_jobs if meta_jobs is not None else _v_jobs(det.get("cmd") or ""),
                "command": _v_command(det), "started": started, "cmd": det.get("cmd") or ""}

    running, waiting = [], []
    for pid, hs in holder_slots.items():
        det = details.get(str(pid)) or {}
        ml = mj = None
        for p in hs:
            mm = meta.get(p)
            if mm and mm.get("pid") == pid:
                ml, mj = mm.get("label"), mm.get("jobs")
        rec = base_rec(pid, det, ml, mj)
        rec["slots"] = sorted(os.path.basename(p) for p in hs)
        rec["elapsed"] = (checked - rec["started"]).total_seconds() if rec["started"] else None
        if pid in live_aw:
            reason = "holds its slot but is waiting for memory/load admission"
            last = None
            for last in re.finditer(r"verilator_jobs: waiting for memory/load: ([^\n]*)", det.get("log_tail") or ""):
                pass
            if last:
                reason += ": " + short(last.group(1), 170)
            rec.update({"reason": reason, "waiting_since": rec["started"],
                        "waited": (checked - rec["started"]).total_seconds() if rec["started"] else None})
            waiting.append(rec)
        else:
            sims = det.get("sims") or []
            if "verilator" in sims:
                stage = "Verilator build running"
            elif sims:
                stage = "simulation running (" + ", ".join(sorted(set(sims))[:3]) + ")"
            else:
                stage = "job running (no Verilator or simulation binary seen yet)"
            rec["stage"] = stage
            running.append(rec)

    pool_set = set(pool)
    opener_pids = {int(k) for k in (data.get("opens") or {})}
    for spid, paths in (data.get("opens") or {}).items():
        pid = int(spid)
        if pid in holder_pids or not (set(paths) & pool_set):
            continue
        anc = set(ancestors(pid))
        if anc & holder_pids or anc & opener_pids:
            continue
        det = details.get(spid) or {}
        if not re.search(r"verilator_jobs(\.py)?\s+(run|remote)\b", det.get("cmd") or "") and \
                not any(re.search(r"verilator", a) for a in det.get("ancestor_cmds") or []):
            # something else merely opened a slot file; not a queued job
            if not det:
                continue
        rec = base_rec(pid, det)
        rec.update({"reason": "waiting for a free slot (tries every 2 s; no queue order is kept)",
                    "waiting_since": rec["started"],
                    "waited": (checked - rec["started"]).total_seconds() if rec["started"] else None})
        waiting.append(rec)
    for s in slots:
        for pid in s["blocked"]:
            if any(w["pid"] == pid for w in waiting):
                continue
            det = details.get(str(pid)) or {}
            rec = base_rec(pid, det)
            rec.update({"reason": "blocked on " + os.path.basename(s["path"]),
                        "waiting_since": rec["started"],
                        "waited": (checked - rec["started"]).total_seconds() if rec["started"] else None})
            waiting.append(rec)

    outside = []
    for q in data.get("sim_procs") or []:
        anc = set(q.get("ancestors") or [])
        if anc & holder_pids or q["pid"] in holder_pids:
            continue
        st = _q_epoch(q.get("start_epoch"))
        outside.append({"host": host, "pid": q["pid"], "name": q["name"], "cwd": q.get("cwd"),
                        "started": st, "elapsed": (checked - st).total_seconds() if st else None})

    used = sum(1 for s in slots if s["holders"])
    return {"host": host, "state": "ok", "checked": checked, "slots": slots, "used": used, "total": len(slots),
            "claims": int(data.get("dispatch_claims") or 0), "load_1m": data.get("load_1m"),
            "cpus": data.get("cpus"), "available_gib": data.get("available_gib"),
            "running": running, "waiting": waiting, "outside": outside,
            "dispatchers": data.get("dispatchers") or [], "details": details, "procs": procs}


def _v_remote_waiters(hosts: list, checked) -> list:
    # verilator_jobs.py remote calls (usually on Powerboat) not yet placed on a build host.
    out = []
    for h in hosts:
        if h.get("state") != "ok":
            continue
        details = h["details"]
        holder_pids = {r["pid"] for r in h["running"]} | {w["pid"] for w in h["waiting"]}
        for pid in h["dispatchers"]:
            det = details.get(str(pid))
            if not det:
                continue
            tail = det.get("log_tail") or ""
            placed = "running on " in tail or "lease: holding" in tail or "Verilator lease: holding" in tail
            if not placed:
                for kc in det.get("kid_cmds") or []:
                    first = (kc.split() or [""])[0]
                    if os.path.basename(first) == "ssh" or re.search(r"verilator_jobs(\.py)?\s+run\b", kc):
                        placed = True
            if not placed:
                for k, d2 in details.items():
                    if pid in (d2.get("ancestors") or []) and (
                            re.search(r"verilator_jobs(\.py)?\s+run\b", d2.get("cmd") or "") or int(k) in holder_pids):
                        placed = True
            if placed:
                continue
            started = _q_epoch(det.get("start_epoch"))
            lines = [l for l in tail.splitlines() if l.startswith("verilator_jobs:")]
            last = short(lines[-1], 200) if lines else ""
            cmd = det.get("cmd") or ""
            out.append({"host": h["host"] + " (caller)", "pid": pid, "name": _v_label(cmd) or "remote job",
                        "owner": _v_owner(pid, det, details), "commit": _v_commit(det), "jobs": _v_jobs(cmd),
                        "command": _v_command(det),
                        "reason": "remote job not yet placed on a build host" + (": " + last if last else ""),
                        "waiting_since": started, "waited": (checked - started).total_seconds() if started else None,
                        "started": started, "cmd": cmd})
    return out


def _v_fill_from_callers(hosts: list) -> None:
    # A job placed on another host by 'verilator_jobs.py remote' records its owner only
    # on the calling machine; match the caller by --label.
    callers = {}
    for h in hosts:
        if h.get("state") != "ok":
            continue
        for pid in h.get("dispatchers") or []:
            det = (h.get("details") or {}).get(str(pid))
            if not det:
                continue
            lab = _v_label(det.get("cmd") or "")
            if lab:
                callers.setdefault(lab, []).append((h["host"], pid, det, h.get("details") or {}))
    for h in hosts:
        if h.get("state") != "ok":
            continue
        for rec in h["running"] + h["waiting"]:
            lab = rec.get("name") or _v_label(rec.get("cmd") or "")
            if not lab or lab not in callers:
                continue
            for chost, cpid, det, details in callers[lab]:
                if chost == h["host"] and cpid == rec["pid"]:
                    continue
                if not rec.get("owner"):
                    o = _v_owner(cpid, det, details)
                    if o:
                        rec["owner"] = o + " (caller on " + chost + ")"
                if not rec.get("commit"):
                    rec["commit"] = _v_commit(det)
                break


def verilator_collect() -> dict:
    checked = now_local()
    names = list(VERILATOR_HOSTS)
    local = socket_hostname()
    local = VERILATOR_ALIASES.get(local, local)
    results: dict = {}

    def one(host: str) -> dict:
        t = now_local()
        try:
            data = _v_run_probe_local() if host == local else _v_run_probe_remote(host)
            return _v_analyse_host(host, data, t)
        except Exception as ex:
            if isinstance(ex, subprocess.TimeoutExpired):
                detail = "no answer within %d s" % (VERILATOR_SSH_TIMEOUT + 4)
            elif isinstance(ex, RuntimeError):
                detail = str(ex)
            else:
                detail = type(ex).__name__
            return {"host": host, "state": "unreachable", "checked": t, "detail": detail,
                    "running": [], "waiting": [], "outside": []}

    ex = concurrent.futures.ThreadPoolExecutor(max_workers=len(names))
    try:
        futs = {ex.submit(one, h): h for h in names}
        done, _ = concurrent.futures.wait(futs, timeout=VERILATOR_SSH_TIMEOUT + 12)
        for f, h in futs.items():
            if f in done:
                try:
                    results[h] = f.result()
                except Exception as e:
                    results[h] = {"host": h, "state": "unknown", "checked": checked, "detail": type(e).__name__,
                                  "running": [], "waiting": [], "outside": []}
    finally:
        ex.shutdown(wait=False, cancel_futures=True)
    hosts = [results.get(h) or {"host": h, "state": "unknown", "checked": checked, "detail": "no result in time",
                                "running": [], "waiting": [], "outside": []} for h in names]
    _v_fill_from_callers(hosts)
    remote_waiting = _v_remote_waiters(hosts, checked)
    running = [r for h in hosts for r in h["running"]]
    waiting = [w for h in hosts for w in h["waiting"]] + remote_waiting
    outside = [o for h in hosts for o in h["outside"]]
    running.sort(key=lambda r: (names.index(r["host"]), r["started"] or checked))
    waiting.sort(key=lambda w: w["waiting_since"] or checked)
    for h in hosts:
        for k in ("details", "procs", "dispatchers"):
            h.pop(k, None)
    return {"checked": checked, "hosts": hosts, "running": running, "waiting": waiting, "outside": outside}


def _verilator_safe():
    try:
        return verilator_collect()
    except Exception as ex:
        return f"{type(ex).__name__}: {ex}"


def _v_slots_text(h: dict) -> str:
    t = "%d/%d slots used" % (h["used"], h["total"])
    if h.get("claims"):
        t += " · %d dispatch claim%s reserved" % (h["claims"], "" if h["claims"] == 1 else "s")
    if h.get("load_1m") is not None and h.get("cpus"):
        t += " · load %.1f/%d CPUs" % (h["load_1m"], h["cpus"])
    if h.get("available_gib") is not None:
        t += " · %.1f GiB RAM available" % h["available_gib"]
    return t


def _v_job_bits(r: dict) -> list:
    bits = []
    if r.get("owner"):
        bits.append("owner: " + r["owner"])
    if r.get("jobs"):
        bits.append("--jobs %s" % r["jobs"])
    if r.get("commit"):
        bits.append("@ " + str(r["commit"])[:8])
    if r.get("slots"):
        bits.append(", ".join(s.replace("fes-verilator-", "").replace(".lock", "") for s in r["slots"]))
    return bits


def verilator_text(v) -> str:
    L = ["", "== Verilator jobs (simulation lease pools)"]
    if isinstance(v, str):
        L.append("   unknown (" + v + ")")
        return "\n".join(L) + "\n"
    L.append("   checked %s EET" % v["checked"].strftime("%H:%M:%S"))
    for h in v["hosts"]:
        if h["state"] == "ok":
            L.append("   %-17s %s" % (h["host"], _v_slots_text(h)))
        else:
            L.append("   %-17s %s (checked %s EET): %s" % (h["host"], h["state"], h["checked"].strftime("%H:%M:%S"),
                                                         h.get("detail") or ""))
    L.append("   running:")
    if not v["running"]:
        L.append("     none")
    for r in v["running"]:
        L.append("     %-17s %s [%s] started %s (%s) stage: %s pid %s" % (
            r["host"], r["name"], "; ".join(_v_job_bits(r)), _q_when(r["started"]), fmt_dur(r["elapsed"]),
            r.get("stage") or "unknown", r["pid"]))
        if r.get("command"):
            L.append("       cmd: " + r["command"])
    L.append("   waiting (listed by how long each has waited; these waits keep no queue order):")
    if not v["waiting"]:
        L.append("     none")
    for w in v["waiting"]:
        L.append("     %-17s %s [%s] waiting %s since %s: %s" % (
            w["host"], w["name"], "; ".join(_v_job_bits(w)), fmt_dur(w.get("waited")), _q_when(w.get("waiting_since")),
            w.get("reason") or ""))
    if v["outside"]:
        L.append("   Verilator programs running outside any lease:")
        for o in v["outside"]:
            L.append("     %-17s %s pid %s started %s (%s) %s" % (o["host"], o["name"], o["pid"], _q_when(o["started"]),
                                                               fmt_dur(o["elapsed"]), o.get("cwd") or ""))
    return "\n".join(L) + "\n"


def verilator_html(v) -> str:
    H = ["<section class='extra'><h2>Verilator jobs (simulation lease pools)</h2>"]
    if isinstance(v, str):
        H.append("<div class='bad'>unknown (" + e(v) + ")</div></section>")
        return "".join(H)
    H.append("<div class='gen'>Checked at %s EET (Europe/Sofia)</div>" % e(v["checked"].strftime("%H:%M:%S")))
    H.append("<table><tr><td class='t'><b>Machine</b></td><td><b>Slots</b></td></tr>")
    for h in v["hosts"]:
        if h["state"] == "ok":
            txt = _v_slots_text(h) + (" · idle" if h["used"] == 0 and not h["outside"] else "")
            H.append("<tr><td class='t'>%s</td><td>%s</td></tr>" % (e(h["host"]), e(txt)))
        else:
            H.append("<tr><td class='t'>%s</td><td class='bad'>%s (checked %s EET): %s</td></tr>" % (
                e(h["host"]), e(h["state"]), e(h["checked"].strftime("%H:%M:%S")), e(h.get("detail") or "")))
    H.append("</table>")
    H.append("<h3 style='font-size:14px;margin:10px 0 4px'>Running now</h3>")
    if not v["running"]:
        H.append("<div>none</div>")
    else:
        H.append("<table><tr><td class='t'><b>Machine</b></td><td><b>Job</b></td><td><b>Started</b></td><td><b>Stage</b></td></tr>")
        for r in v["running"]:
            cmd = ("<br><code>" + e(r["command"]) + "</code>") if r.get("command") else ""
            H.append("<tr><td class='t'>%s</td><td><b>%s</b><br><span class='gen'>%s</span>%s</td>"
                     "<td class='t'>%s<br>%s</td><td>%s</td></tr>" % (
                         e(r["host"]), e(r["name"]), e(" · ".join(_v_job_bits(r))), cmd, e(_q_when(r["started"])),
                         e(fmt_dur(r["elapsed"])), e(r.get("stage") or "unknown")))
        H.append("</table>")
    H.append("<h3 style='font-size:14px;margin:10px 0 4px'>Waiting</h3>")
    if not v["waiting"]:
        H.append("<div>none</div>")
    else:
        H.append("<div class='gen'>Listed by how long each has waited. Slot and memory waits retry on a timer and "
                 "keep no queue order, so this is not a turn order.</div><table>"
                 "<tr><td class='t'><b>Where</b></td><td><b>Job</b></td><td><b>Waiting</b></td><td><b>Why</b></td></tr>")
        for w in v["waiting"]:
            H.append("<tr><td class='t'>%s</td><td><b>%s</b><br><span class='gen'>%s</span></td>"
                     "<td class='t'>%s<br>since %s</td><td>%s</td></tr>" % (
                         e(w["host"]), e(w["name"]), e(" · ".join(_v_job_bits(w))), e(fmt_dur(w.get("waited"))),
                         e(_q_when(w.get("waiting_since"))), e(w.get("reason") or "")))
        H.append("</table>")
    if v["outside"]:
        H.append("<h3 style='font-size:14px;margin:10px 0 4px'>Verilator programs running outside any lease</h3><ul>")
        for o in v["outside"]:
            H.append("<li>%s · %s pid %s · started %s (%s)<br><code>%s</code></li>" % (
                e(o["host"]), e(o["name"]), e(o["pid"]), e(_q_when(o["started"])), e(fmt_dur(o["elapsed"])),
                e(o.get("cwd") or "")))
        H.append("</ul>")
    H.append("</section>")
    return "".join(H)


# ---------------------------------------------------------------- text
def render_text(d: dict) -> str:
    L = []
    g = d["generated"]
    L.append(f"FES kit status — generated {g.strftime('%Y-%m-%d %H:%M:%S')} EET (Europe/Sofia)")
    L.append("")
    for k in d["kits"]:
        kit = k["kit"]
        L.append(f"== {kit['name']}: {k.get('state', 'unknown')}")
        if k.get("errors"):
            L.append("   ledger: unknown (" + "; ".join(k["errors"]) + ")")
        if k.get("not_taking"):
            L.append(f"   not taking jobs: {k['not_taking']}")
        if "holder" in k:
            pr = f"  [{k['pr']}]" if k.get("pr") else ""
            L.append(f"   holder : {k['holder']}{pr}")
            L.append(f"   since  : {fmt_time(k.get('since'), k.get('since_approx', False))} EET ({fmt_dur(k.get('since_dur'))})")
        lf = k.get("last_finished")
        if lf:
            pr = f" [{lf['pr']}]" if lf["pr"] else ""
            L.append(f"   last finished: {fmt_time(lf['time'], lf['approx'])} by {lf['who']}{pr} -> {lf['result']}")
        elif "last_finished" in k:
            L.append("   last finished: none found")
        lb = k.get("last_bad")
        if lb:
            L.append(f"   last bad mark: {lb['state']} {fmt_time(lb['time'], lb['approx'])} by {lb['who']}: {short(lb['reason'], 170)}")
        elif "last_bad" in k:
            L.append("   last bad mark: none found")
        L.append(f"   locks  : {lock_text(k.get('locks', []))}")
        L.append(f"   reach  : {reach_text(k.get('reach')) if k.get('reach') is not None else 'skipped'}")
        hist = k.get("history") or []
        if hist:
            L.append("   recent :")
            for ev in hist:
                L.append(f"     {fmt_time(ev.time, ev.approx):>12}  {short(ev.state or '?', 19):<19} {short(strip_lead_time(ev.line), 120)}")
        L.append("")
    L.append(f"ShadowCast/HDMI lock: {lock_text(d['shadow'])}")
    pq = d["pool"]
    if isinstance(pq, str):
        L.append(f"DE25 pool queue: {pq}")
    elif not pq:
        L.append("DE25 pool queue: empty")
    else:
        L.append("DE25 pool queue tickets:")
        for t in pq:
            if "error" in t:
                L.append(f"   {t['file']}: {t['error']}")
                continue
            alive = "" if t["alive"] is None else (" alive" if t["alive"] else " DEAD")
            L.append(f"   {fmt_time(t['created'])} owner={t['owner']} only={t['only']} video={t['needs_video']} pid={t['pid']}{alive}: {t['cmd']}")
    hq = d["hilq"]
    if isinstance(hq, str):
        L.append(f"lander-hilq queue.json: {hq}")
    elif not hq:
        L.append("lander-hilq queue.json: no non-draft PRs")
    else:
        L.append("lander-hilq queue.json (non-draft PRs):")
        for e in hq:
            L.append(f"   #{e['pr']} @ {e['head']} build={e['build']} run={e['run']} kind={e['kind']} target={e['target']}: {e['title']} ({e.get('why', '')})")
    return "\n".join(L) + "\n" + quartus_text(d.get("quartus", "not collected")) + verilator_text(d.get("verilator", "not collected"))


# ---------------------------------------------------------------- html
CSS = """
:root{--bg:#0f1115;--card:#181b22;--fg:#e8eaf0;--mut:#9aa3b2;--line:#2a2f3a}
*{box-sizing:border-box}body{margin:0;background:var(--bg);color:var(--fg);font:15px/1.4 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif}
header{padding:14px 16px 6px}h1{font-size:20px;margin:0}.gen{color:var(--mut);font-size:13px}
main{padding:8px 12px 24px;display:grid;gap:12px;grid-template-columns:repeat(auto-fit,minmax(300px,1fr))}
.card{background:var(--card);border:1px solid var(--line);border-left:8px solid #666;border-radius:10px;padding:10px 12px}
.card h2{margin:0 0 6px;font-size:17px;display:flex;justify-content:space-between;gap:8px;align-items:center}
.badge{font-size:13px;padding:2px 8px;border-radius:999px;color:#0b0d10;font-weight:700;white-space:nowrap}
.s-FREE{border-left-color:#2ecc71}.s-FREE .badge{background:#2ecc71}
.s-IN_USE{border-left-color:#3498db}.s-IN_USE .badge{background:#3498db;color:#fff}
.s-CLAIMED{border-left-color:#3498db}.s-CLAIMED .badge{background:#3498db;color:#fff}
.s-RESTORE_INCOMPLETE{border-left-color:#e74c3c}.s-RESTORE_INCOMPLETE .badge{background:#e74c3c;color:#fff}
.s-NOT_TAKING_JOBS{border-left-color:#e74c3c}.s-NOT_TAKING_JOBS .badge{background:#e74c3c;color:#fff}
.s-HELD,.s-HOLD{border-left-color:#f39c12}.s-HELD .badge,.s-HOLD .badge{background:#f39c12}
.s-unknown{border-left-color:#7f8c8d}.s-unknown .badge{background:#7f8c8d;color:#fff}
dl{display:grid;grid-template-columns:auto 1fr;gap:3px 10px;margin:6px 0}dt{color:var(--mut);white-space:nowrap}dd{margin:0;overflow-wrap:anywhere}
.bad{color:#ff8a80}.ok{color:#7ee2a0}
details{margin-top:6px}summary{cursor:pointer;color:var(--mut)}
table{width:100%;border-collapse:collapse;font-size:12.5px;margin-top:4px}td{border-top:1px solid var(--line);padding:3px 4px;vertical-align:top}
td.t{white-space:nowrap;color:var(--mut)}
section.extra{grid-column:1/-1;background:var(--card);border:1px solid var(--line);border-radius:10px;padding:10px 12px}
section.extra h2{font-size:16px;margin:0 0 6px}ul{margin:4px 0;padding-left:18px}li{overflow-wrap:anywhere}
code{font-size:12.5px;color:#cfd6e4}
"""


SCRIPT = """<script>
(function(){
  var KEY='kitboard-details-v1';
  function load(){try{return JSON.parse(localStorage.getItem(KEY)||'{}')}catch(e){return {}}}
  function save(v){try{localStorage.setItem(KEY,JSON.stringify(v))}catch(e){}}
  function apply(){var s=load();document.querySelectorAll('main details[data-k]').forEach(function(d){var k=d.getAttribute('data-k');if(Object.prototype.hasOwnProperty.call(s,k))d.open=!!s[k];});}
  document.addEventListener('toggle',function(ev){var d=ev.target;if(d&&d.matches&&d.matches('main details[data-k]')){var s=load();s[d.getAttribute('data-k')]=d.open;save(s);}},true);
  apply();
  setInterval(function(){
    fetch(location.pathname+'?t='+Date.now(),{cache:'no-store'}).then(function(r){return r.ok?r.text():null;}).then(function(t){if(!t)return;var doc=new DOMParser().parseFromString(t,'text/html');var nm=doc.querySelector('main'),ng=doc.querySelector('.gen'),om=document.querySelector('main'),og=document.querySelector('.gen');if(nm&&om)om.innerHTML=nm.innerHTML;if(ng&&og)og.textContent=ng.textContent;apply();}).catch(function(){});
  }, %d*1000);
})();
</script>"""


def e(s) -> str:
    return html.escape("" if s is None else str(s))


def render_html(d: dict, refresh: int) -> str:
    g = d["generated"]
    H = ["<!doctype html><html lang='en'><head><meta charset='utf-8'>",
         "<meta name='viewport' content='width=device-width,initial-scale=1'>",
         "<title>FES kit status</title>", f"<style>{CSS}</style></head><body>",
         f"<header><h1>FES kit status</h1><div class='gen'>Generated at {e(g.strftime('%Y-%m-%d %H:%M:%S'))} EET (Europe/Sofia) · refreshes every {int(refresh)}s</div></header><main>"]
    for k in d["kits"]:
        kit = k["kit"]
        st = k.get("state", "unknown")
        cls = st if st in ("FREE", "IN_USE", "CLAIMED", "RESTORE_INCOMPLETE", "HELD", "HOLD", "NOT_TAKING_JOBS") else "unknown"
        H.append(f"<div class='card s-{e(cls)}'><h2><span>{e(kit['name'])}</span><span class='badge'>{e(st.replace('_', ' '))}</span></h2><dl>")
        if k.get("errors"):
            H.append(f"<dt>ledger</dt><dd>unknown ({e('; '.join(k['errors']))})</dd>")
        if k.get("not_taking"):
            H.append(f"<dt>Not taking jobs</dt><dd class='bad'>{e(k['not_taking'])}</dd>")
        if "holder" in k:
            pr = f" <code>{e(k['pr'])}</code>" if k.get("pr") else ""
            if st in ("HELD", "HOLD"):
                H.append(f"<dt>Held in the pool</dt><dd class='bad'>by {e(k['holder'])}: {e(k['last_bad']['reason'])}"
                         "<br>The hold button on the kit does not end this one.</dd>")
            else:
                H.append(f"<dt>Holder</dt><dd>{e(k['holder'])}{pr}</dd>")
            H.append(f"<dt>Since</dt><dd>{e(fmt_time(k.get('since'), k.get('since_approx', False)))} EET · {e(fmt_dur(k.get('since_dur')))}</dd>")
        lf = k.get("last_finished")
        if lf:
            pr = f" <code>{e(lf['pr'])}</code>" if lf["pr"] else ""
            H.append(f"<dt>Last finished</dt><dd>{e(fmt_time(lf['time'], lf['approx']))} by {e(lf['who'])}{pr} → {e(lf['result'])}</dd>")
        lb = k.get("last_bad")
        if lb:
            lb_cls = " class='bad'" if st == "RESTORE_INCOMPLETE" else ""
            H.append(f"<dt>Last bad mark</dt><dd{lb_cls}>{e(lb['state'])} {e(fmt_time(lb['time'], lb['approx']))} by {e(lb['who'])}<br>{e(lb['reason'])}</dd>")
        H.append(f"<dt>Locks</dt><dd>{e(lock_text(k.get('locks', [])))}</dd>")
        r = k.get("reach")
        rc = "" if r is None else ("ok" if r.get("ok") else "bad")
        H.append(f"<dt>Reachable</dt><dd class='{rc}'>{e(reach_text(r) if r is not None else 'skipped')}</dd>")
        H.append("</dl>")
        hist = k.get("history") or []
        if hist:
            H.append(f"<details data-k='{e(kit['name'])}|history'><summary>Recent history ({len(hist)})</summary><table>")
            for ev in reversed(hist):
                H.append(f"<tr><td class='t'>{e(fmt_time(ev.time, ev.approx))}</td><td><b>{e((ev.state or '?').replace('_', ' '))}</b> {e(short(strip_lead_time(ev.line), 220))}</td></tr>")
            H.append("</table></details>")
        H.append("</div>")
    if d["refused"]:
        H.append("<section class='extra'><h2>Kits that want to join the pool</h2>")
        if isinstance(d["refused"], str):
            H.append(e(d["refused"]))
        else:
            H.append("<ul>" + "".join(f"<li class='bad'>{e(r['host'])} (ID {e(r['target'][:8])}) wants to join; refused because "
                                      f"{e(r['reason'])}</li>" for r in d["refused"]) + "</ul>")
        H.append("</section>")
    H.append("<section class='extra'><h2>ShadowCast / HDMI lock</h2><div>" + e(lock_text(d["shadow"])) + "</div></section>")
    pq = d["pool"]
    H.append("<section class='extra'><h2>DE25 pool queue tickets</h2>")
    if isinstance(pq, str):
        H.append(e(pq))
    elif not pq:
        H.append("<div>empty</div>")
    else:
        H.append("<ul>")
        for t in pq:
            if "error" in t:
                H.append(f"<li>{e(t['file'])}: {e(t['error'])}</li>")
                continue
            alive = "" if t["alive"] is None else ("alive" if t["alive"] else "DEAD")
            H.append(f"<li>{e(fmt_time(t['created']))} · <b>{e(t['owner'])}</b> · only={e(t['only'])} · video={e(t['needs_video'])} · pid {e(t['pid'])} {alive}<br><code>{e(t['cmd'])}</code></li>")
        H.append("</ul>")
    H.append("</section>")
    hq = d["hilq"]
    H.append("<section class='extra'><h2>lander-hilq queue.json (non-draft PRs)</h2>")
    if isinstance(hq, str):
        H.append(e(hq))
    elif not hq:
        H.append("<div>no non-draft PRs</div>")
    else:
        H.append("<table><tr><td class='t'><b>PR</b></td><td><b>State</b></td><td><b>Kind</b></td><td><b>Title / wait reason</b></td></tr>")
        for q in hq:
            H.append(f"<tr><td class='t'>#{e(q['pr'])}<br><code>{e(q['head'])}</code></td>"
                     f"<td>build={e(q['build'])}<br>run={e(q['run'])}</td>"
                     f"<td>{e(q['kind'])}<br>target={e(q.get('target') or '-')}</td>"
                     f"<td><b>{e(q['title'])}</b>" + (f"<br><span class='gen'>{e(q['why'])}</span>" if q.get('why') else "") + "</td></tr>")
        H.append("</table>")
    try:
        H.append(quartus_html(d.get("quartus", "not collected")))
    except Exception as ex:
        H.append("<section class='extra'><h2>Quartus jobs (lease pools)</h2><div class='bad'>unknown (" + e(type(ex).__name__) + ")</div></section>")
    try:
        H.append(verilator_html(d.get("verilator", "not collected")))
    except Exception as ex:
        H.append("<section class='extra'><h2>Verilator jobs (simulation lease pools)</h2><div class='bad'>unknown (" + e(type(ex).__name__) + ")</div></section>")
    H.append("</section></main>" + (SCRIPT % int(refresh)) + "</body></html>")
    return "".join(H)


def write_atomic(path: str, content: str) -> None:
    d = os.path.dirname(os.path.abspath(path))
    os.makedirs(d, exist_ok=True)
    fd, tmp = tempfile.mkstemp(prefix=".kit-status.", dir=d)
    with os.fdopen(fd, "w", encoding="utf-8") as f:
        f.write(content)
    os.chmod(tmp, 0o644)
    os.replace(tmp, path)


def main(argv=None) -> int:
    ap = argparse.ArgumentParser(description="Read-only live status of the four FES kits.")
    ap.add_argument("--html", metavar="OUT", help="also write a self-contained HTML page to OUT")
    ap.add_argument("--refresh", type=int, default=45, help="HTML auto-refresh seconds (default 45)")
    ap.add_argument("--history", type=int, default=10, help="ledger events per kit (default 10)")
    ap.add_argument("--no-ssh", action="store_true", help="skip kit reachability checks")
    ap.add_argument("--quiet", action="store_true", help="do not print the terminal table")
    ap.add_argument("--json", action="store_true", help="print JSON instead of the table")
    args = ap.parse_args(argv)
    d = collect(args)
    if args.html:
        try:
            write_atomic(args.html, render_html(d, args.refresh))
        except Exception as ex:
            print(f"kit-status: could not write {args.html}: {ex}", file=sys.stderr)
    if not args.quiet:
        if args.json:
            def conv(o):
                if isinstance(o, dt.datetime):
                    return o.isoformat()
                if isinstance(o, Event):
                    return {"time": o.time.isoformat() if o.time else None, "state": o.state, "line": o.line}
                return str(o)
            print(json.dumps(d, default=conv, indent=1))
        else:
            sys.stdout.write(render_text(d))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
