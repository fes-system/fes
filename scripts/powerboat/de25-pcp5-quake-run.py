#!/usr/bin/env python3
"""One bounded Kit D25 claim (the kit the pool chose, or --kit): a DOS Quake timedemo (demo1 by default) on a sealed fes.pcp5 package.

A core-only diagnostic timing run. It is not issue #40 qualification, installs no kit-software
bundle and changes no image or boot configuration. The kits are interchangeable here: the run
never reads the HDMI capture node: the keyboard is driven blind on fixed, bounded waits and the verdict
comes only from the guest's own files, read back from the saved ATA delta after Stop.
A kit that joined the pool by itself is added from the pool's restore record.

  1. no kit access: the package's digest and manifest (core fes.pcp5, the given head), the pinned
     bench.img, the baseline record, the restore tool, the tools, a fresh evidence directory;
  2. both ledger locks, the last ledger line FREE, a KIT D25 IN USE line; under `de25_pool.py --run`
     (DE25_POOL_HELD=1) the pool holds the locks and chose the kit, and its own claim line counts as FREE;
  3. the kit's MAC, a private FogCast host, the pre-state snapshot and its restore check against
     the baseline: unless all pass, nothing is installed or launched;
  4. the package imported and checked against the kit's ACTIVE bundle (a refusal ends the run),
     the pinned bench.img imported through FogCast's hard-disk install;
  5. one muted arm (and with --sound-on one audible arm), each its own library entry and launch:
     fixed wait for FreeDOS, `time /t > clocka.log`, Quake to a ready console, fixed wait,
     `toggleconsole;timedemo <demo>`, fixed wait with no key sent, the mode query, quit,
     `time /t > clockb.log`, Stop, then QCONSOLE.LOG and both clock files read from the delta;
  6. Stop, removal of the package if this run put it on the kit (the bench.img media and the
     saved-disk deltas stay: FogCast has no removal for them), a fresh post-state snapshot and
     scripts/de25_restore.py. Only on a pass is KIT D25 FREE (baseline verified) appended;
     otherwise KIT D25 RESTORE_INCOMPLETE, with the claim kept. A clean reboot (the boot ID
     changed and every other restore check passed) is re-recorded on the baseline. It never
     reboots, reimages, writes QSPI or a JIC, installs a bundle, sends SysRq or cycles power,
     and it names no kit other than the one --kit selects.

--dry-run makes every local check and prints every command and ledger line in order; it contacts
no kit, takes no lock and writes nothing. SIGKILL of this script is the one exit it cannot close
the ledger on.
"""
from __future__ import annotations

import argparse
import datetime
import fcntl
import hashlib
import importlib.util
import ipaddress
import json
import os
from pathlib import Path
import re
import secrets
import shlex
import shutil
import signal
import socket
import struct
import subprocess
import sys
import tarfile
import tempfile
import time
import tomllib
import urllib.error
import urllib.request
import zlib

HERE = Path(__file__).resolve().parent
REPOSITORY = HERE.parents[1]
SCRIPTS = REPOSITORY / "scripts"
sys.path.insert(0, str(SCRIPTS))
import de25_conformance as conformance  # noqa: E402
import de25_pc386_smoke as smoke  # noqa: E402
import de25_quake_benchmark as benchmark  # noqa: E402

KIT_STATUS = Path("/home/deano/kit-status")
DRIVES = Path("/home/deano/fes-drives/pc386/by-name")
KSSH = "/home/deano/lander-hilq/kits/kssh"
TARGET = "de25"
# Each kit's ledger, serial-bound baseline and identity, as scripts/powerboat/hil-de25-core.sh holds
# them, and a private API port of its own: other kit sessions on this host use 19789, 19791 and 19889.
KITS = {
    "J8G": {"kssh": "D25", "kit_id": "de25-j8g", "serial": "TRWU8J8G",
            "target_id": "e2a51a4f-bae2-4041-a4e4-51f6774d4e45",
            # The card J8G has run since 2026-12-08 18:27 UTC. The baseline's state hash covers this MAC too.
            "address": "192.168.10.119", "mac": "02:69:84:5a:00:43", "api": "127.0.0.1:19847",
            "baseline": Path("/home/deano/fes-hil/baselines/current-restore-de25.json")},
    "CBL": {"kssh": "CBL", "kit_id": "de25-cbl", "serial": "TRWU8CBL",
            "target_id": "bcb19027-e010-4b23-b750-e4224d36a33b",
            "address": "192.168.10.20", "mac": "02:40:91:cd:2a:a5", "api": "127.0.0.1:19947",
            "baseline": Path("/home/deano/fes-hil/baselines/current-restore-de25-TRWU8CBL.json")},
}
# Ledger holder: --owner, else $DE25_OWNER, else this neutral default (never impersonate another session).
DEFAULT_OWNER = "de25-pcp5-quake-run (unset owner)"
OWNER = os.environ.get("DE25_OWNER") or DEFAULT_OWNER
SCOPE = ("core-only diagnostic DOS Quake timedemo timing of a sealed fes.pcp5 package (not issue #40 "
         "qualification); package and pinned bench.img delivered through the private FogCast host; no "
         "kit-software install, no image or boot-config change, no QSPI/JIC/reimage; HDMI not used")
FREE = "KIT D25 FREE (baseline verified)"
# de25_pool.py --run holds both ledger locks and writes this claim before it starts the command.
POOL_HELD = "DE25_POOL_HELD"


def pool_claim():
    return f"KIT D25 IN USE ({SERIAL}) \u2014 owner de25-pool-run"
HDMI = "hdmi=NOT_CHECKED(not read by this runner)"
CORE = "fes.pcp5"
BENCH_SHA, BENCH_CYLINDERS = smoke.DISKS["bench"]
GEOMETRY = f"{BENCH_CYLINDERS}/16/63"
MEDIA_ROOT = "/media/fat/fogcast/core-data/media"
FILES = (("qconsole", "ID1/QCONSOLE.LOG"), ("clock_a", "CLOCKA.LOG"), ("clock_b", "CLOCKB.LOG"))
QUAKE = {"sound_off": "quake -condebug -nojoy -nosound -nocdaudio +exec mode0.cfg "
                      "+map start +toggleconsole +echo benchready",
         "sound_on": "quake -condebug -nojoy -nocdaudio +exec mode0.cfg "
                     "+map start +toggleconsole +echo benchready"}
DOS_KEY_SECONDS = 0.15          # as de25_pc386_smoke.Smoke.keys
QUAKE_KEY_SECONDS = 0.4         # as the k38 CBL run typed into the Quake console at about 5 FPS
POLL_SECONDS = 10               # the session is read this often during a wait
DEMO_LOAD_SECONDS = 10          # allowed for the demo's map to load before its first timed frame
# demo1's frame count is pinned. Another demo's count is the one its unique score line reports.
DEMOS = {"demo1": 969, "demo2": None, "demo3": None}
SCORE = re.compile(r"\b(\d+)\s+frames\s+(\d+\.\d)\s+seconds\s+(\d+\.\d)\s+fps\b", re.I)


def pak_demo(image, demo):
    """The digest of `demo`.dem in the pinned PAK, which must hold it exactly once."""
    pak = benchmark.file_from_disk(image, "ID1/PAK0.PAK")
    _, start, size = struct.unpack_from("<4sII", pak)
    found = [(pos, length) for name, pos, length in struct.iter_unpack("<56sII", pak[start:start + size])
             if name.rstrip(b"\0") == demo.encode() + b".dem"]
    if len(found) != 1 or sum(found[0]) > len(pak):
        raise ValueError(f"expected {demo}.dem in the pinned PAK")
    pos, length = found[0]
    return benchmark.digest(pak[pos:pos + length])


def console_demo(demo):
    return f"toggleconsole;timedemo {demo}"


def demo_result(log, demo):
    """The score, when it is self-consistent, has the demo's pinned frame count if it has one, and the
    mode query after it answered 320x200."""
    match = SCORE.search(log)
    if not match:
        return None
    frames, seconds, fps = int(match[1]), float(match[2]), float(match[3])
    mode = re.search(r"(?im)vid_describecurrentmode[ \t\r]*\n[ \t]*320[ \t]*x[ \t]*200[ \t\r]*$", log[match.end():])
    # Quake rounds seconds and FPS to one decimal each, so the score is consistent when some
    # elapsed time inside the seconds' rounding interval gives a rate inside the FPS's.
    half = 0.05 + 1e-9
    if (mode and frames >= 100 and DEMOS[demo] in (None, frames) and seconds > half and fps > 0
            and frames / (seconds + half) <= fps + half and frames / (seconds - half) >= fps - half):
        return {"frames": frames, "seconds": seconds, "fps": fps, "mode": "320x200"}
    return None


def bound_demo(log, demo):
    marker = re.search(r"(?m)^benchready[ \t]*$", log)
    entered = list(re.finditer(r"(?m)^\]" + re.escape(console_demo(demo)) + r"[ \t]*$", log))
    started = list(re.finditer(r"(?m)^Playing demo from " + re.escape(demo) + r"\.dem\.$", log))
    scores = list(SCORE.finditer(log))
    return bool(marker and len(entered) == len(started) == len(scores) == 1
                and marker.end() < entered[0].start() < started[0].start() < scores[0].start())
WAITS = {"boot_wait": (60, 10, 300), "ready_wait": (120, 30, 600), "demo_wait": (300, 60, 1200),
         "exit_wait": (30, 5, 120)}          # name: default, least, most (seconds)
RESTORE_TRIES, RESTORE_PAUSE = 6, 10

# Tags of lines that are not sent to a kit; every other line passes the guard below.
LOCAL_TAGS = {"LOCAL", "LEDGER", "WAIT"}
FORBIDDEN_BASE = (
    r"\b(reboot|poweroff|halt|shutdown|sysrq|sysrq-trigger|kexec|reimage|fes-update|fes-software|"
    r"fes-kit-software|fes-os-select|quartus_pgm|jic|qspi|flashcp|flash_erase|u-boot|activate|"
    r"takeover|pkill|killall)\b"
    r"|--action|/v1/update|/v1/boot|kit/software|kit/maintenance|core-catalog/install"
    r"|\bdd\b[^|;&]*\bof=/dev/(?!null\b)|\brm\s|\bmv\s|>\s*/(?!dev/null\b)")


def add_joined_kit(baseline, serial):
    """Add the kit that joined the pool by itself (kit_join.py) to KITS from the record the pool hands
    over, and return its name there. Only the pool can choose such a kit: it checks its developer mode."""
    record = json.loads(Path(baseline).read_text())
    if not isinstance(record.get("joined"), dict) or record.get("serial") != serial:
        raise ValueError("not this joined kit's record")
    name = serial[-3:].upper()
    if name in KITS or record["kit_id"] != f"de25-{name.lower()}":
        raise ValueError(f"unexpected kit name {name}")
    if not re.fullmatch(r"[0-9a-f]{2}(:[0-9a-f]{2}){5}", record["mac"]) or not record["target_id"]:
        raise ValueError("incomplete identity")
    KITS[name] = {"kssh": name, "kit_id": record["kit_id"], "serial": serial, "target_id": record["target_id"],
                  "address": str(ipaddress.ip_address(record["address"])), "mac": record["mac"],
                  # The port hil-de25-core.sh gives a kit that is not in its own table.
                  "api": f"127.0.0.1:{19900 + zlib.crc32(serial.encode()) % 500}",
                  "baseline": Path(baseline), "joined": True}
    return name


def use_kit(name):
    """Bind this module's kit globals to one kit. The guard then refuses any line that names another
    kit: its serial, its short name, its kssh target or its address."""
    global KIT, KIT_NAME, KIT_ID, SERIAL, TARGET_ID, ADDRESS, MAC, API, BASELINE, STATUS, LOCKS, FORBIDDEN
    kit = KITS[name]
    KIT_NAME, KIT, KIT_ID, SERIAL = name, kit["kssh"], kit["kit_id"], kit["serial"]
    TARGET_ID, ADDRESS, MAC, API, BASELINE = kit["target_id"], kit["address"], kit["mac"], kit["api"], kit["baseline"]
    STATUS = KIT_STATUS / f"{'joined-' if kit.get('joined') else ''}de25-{SERIAL}-STATUS.md"
    LOCKS = (KIT_STATUS / f"de25-{SERIAL}-STATUS.lock", KIT_STATUS / f"de25-{SERIAL}-STATUS.md.lock")
    others = [KITS[other] | {"name": other} for other in KITS if other != name]
    names = [re.escape(o["serial"]) for o in others]
    names += [rf"(?<![a-z0-9]){re.escape(o['name'])}(?![a-z0-9])" for o in others]
    # A kit's kssh alias may be the kit type both kits share (D25), so it is refused only as a kssh target.
    names += [rf"kssh\s+{re.escape(o['kssh'])}(?![a-z0-9])" for o in others]
    names += [re.escape(o["address"]) + r"\b" for o in others]
    FORBIDDEN = re.compile(FORBIDDEN_BASE + "|" + "|".join(names), re.I)


use_kit("J8G")
ALLOWED_API = {("GET", "/api/v1/health"), ("GET", "/api/v1/session"), ("GET", "/api/v1/session/input"),
               ("GET", "/api/v1/target/core-packages"), ("POST", "/api/v1/session/launch"),
               ("POST", "/api/v1/session/stop"), ("POST", "/api/v1/session/input/tap")}
ALLOWED_CLI = {"core-install", "core-check", "core-hard-disk-install", "core-entry", "core-disk-geometry"}

# The state the baseline's hash was taken over: these exact bytes, as every D25 runner captures them.
NATIVE = (r"printf 'boot_id='; cat /proc/sys/kernel/random/boot_id; printf '\nkernel='; uname -r; "
          r"printf '\nmac='; cat /sys/class/net/eth0/address; printf '\nmounts\n'; "
          r"""awk '$2=="/" || $2=="/media/fat" || $2=="/run/fogcast/fesdata3"' /proc/mounts""")
# The agent's own view, asked on the kit: its credential stays in a shell variable there.
AGENT = ('T=$(grep "^token" /media/fat/fogcast/agent.toml | cut -d= -f2 | xargs); '
         'curl -fsS -H "Authorization: Bearer $T" http://127.0.0.1:8182')


class Abort(RuntimeError):
    """The session cannot go on; what follows is the restore and the ledger."""


class Interrupted(BaseException):
    pass


def load_module(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def now():
    return datetime.datetime.now().astimezone().isoformat(timespec="seconds")


def sha256(path):
    with Path(path).open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def key_tokens(text):
    """One HID token a character, as de25_pc386_smoke types DOS and Quake console text."""
    tokens = [smoke.DOS_KEYS.get(char, char) for char in text]
    for token in tokens:
        conformance.key_tap(token)            # ValueError for a character with no key
    return tokens


def delta_directory(game):
    namespace = benchmark.digest("\0".join(("fes-media-data-v1", CORE, game, "0", BENCH_SHA)).encode())
    return f"{MEDIA_ROOT}/{namespace}"


def compose_state(health, agent_health, agent_status, lease, native):
    """The snapshot scripts/de25_restore.py verifies, as hil-de25-core.sh composes it. The serial is
    granted only to the MAC of the kit's current card."""
    connection = (health.get("target") or {}).get("connection") or {}
    mac = native.split("mac=", 1)[-1].splitlines()[0] if "mac=" in native else ""
    return {"kit": KIT_ID, "serial": SERIAL if mac == MAC else "", "target_id": connection.get("target_id"),
            "boot_id": connection.get("boot_id"), "host_health": health, "agent_health": agent_health,
            "agent_status": agent_status, "lease": lease, "native_readonly": native,
            "native_sha256": hashlib.sha256(native.encode()).hexdigest()}


def evaluate(raw, clock_a, clock_b, host_bracket, sound_on, demo="demo1"):
    """What the guest's own files prove. A frame rate is reported only when every stage is in the
    log in order, the score is unique and self-consistent, the mode query after it answered
    320x200, and the DOS clock tracked the host across the bracket."""
    log = raw.decode("latin-1").replace("\r", "") if raw is not None else ""
    score = SCORE.search(log)
    result = demo_result(log, demo)
    stages = [
        ("DOS wrote CLOCKA.LOG before Quake", clock_a is not None),
        ("Quake wrote QCONSOLE.LOG", raw is not None),
        ("the Quake console printed benchready", re.search(r"(?m)^benchready[ \t]*$", log) is not None),
        ("the console took the timedemo command",
         re.search(r"(?m)^\]" + re.escape(console_demo(demo)) + r"[ \t]*$", log) is not None),
        (f"{demo} started", f"Playing demo from {demo}.dem." in log),
        ("the timedemo printed its score before any later key", score is not None),
        ("the score is self-consistent and the mode query after it answered 320x200", result is not None),
        ("Quake took quit", re.search(r"(?m)^\]quit[ \t]*$", log) is not None),
        ("DOS wrote CLOCKB.LOG after Quake", clock_b is not None),
    ]
    out = {"stages": {name: ok for name, ok in stages},
           "first_missing": next((name for name, ok in stages if not ok), None),
           "host_bracket_seconds": round(host_bracket, 3)}
    if raw is not None:
        out["log_sha256"] = benchmark.digest(raw)
    problems = []
    if result and (len(SCORE.findall(log)) != 1 or not bound_demo(log, demo)):
        problems.append("the log does not bind one timedemo to the ready console")
    clock = None
    if clock_a is not None and clock_b is not None:
        try:
            first, last = benchmark.dos_clock(clock_a), benchmark.dos_clock(clock_b)
            clock = {"first": clock_a.decode("ascii", "replace").strip(), "last": clock_b.decode("ascii", "replace").strip(),
                     "guest_seconds": (last - first) % 86400}
            out["dos_clock"] = clock
            out["clock_calibration"] = benchmark.clock_calibration(clock_a, clock_b, host_bracket)
        except ValueError as error:
            problems.append(str(error))
    if result and clock and clock["guest_seconds"] + 1 < result["seconds"]:
        problems.append("the DOS bracket is shorter than the demo it brackets")
    if sound_on and raw is not None:
        try:
            out["soundinfo"] = benchmark.sound_info(log)
        except ValueError as error:
            problems.append(str(error))
    out["complete"] = out["first_missing"] is None and not problems
    out["problems"] = problems
    if out["complete"]:
        out.update(result)
    elif score:
        out["unverified_score"] = score[0]
    return out


def arm_summary(name, record):
    if record.get("complete"):
        return f"{name} {record['frames']} frames {record['seconds']} s {record['fps']} fps"
    return f"{name} INCOMPLETE"


# ---- The ledger

def last_heading(text):
    lines = [line for line in text.splitlines() if line.startswith("## ")]
    return lines[-1] if lines else ""


def claim_line(head, branch, evidence, started):
    return (f"## KIT D25 IN USE ({KIT_ID}) — owner {OWNER}, branch {branch}, head {head}, scope {SCOPE}; "
            f"evidence {evidence}; started {started}.")


def free_line(baseline, boot, summary, evidence, released):
    return (f"## {FREE} — {KIT_ID}; image={baseline['image_sha256']} kit_sw={baseline['kit_sw']} boot={boot} "
            f"{summary} {HDMI} restore=PASS; released {released}. Evidence {evidence}")


def incomplete_line(head, branch, reason, evidence, released):
    reason = " ".join(str(reason).split())[:600]
    return (f"## KIT D25 RESTORE_INCOMPLETE ({KIT_ID}) — owner {OWNER}, branch {branch}, head {head}: {reason}. "
            f"Claim kept; keep D25 out of dispatch. No reboot, reimage, serial or power action was attempted. "
            f"Evidence {evidence}; recorded {released}.")


class Session:
    def __init__(self, args):
        self.args = args
        self.dry = args.dry_run
        self.out = args.evidence
        self.package_id = args.package.stem
        self.run_id = secrets.token_hex(6)
        self.commands = []            # every command, in order: (tag, text)
        self.logging = False          # the evidence directory is this session's
        self.claimed = False
        self.closed = False           # the final ledger line is written
        self.locks = []
        self.host = None              # the private host's Popen
        self.config = None            # the private host's configuration, which holds the credential
        self.library = None           # the private host's library, which holds a copy of bench.img
        self.launches = 0             # launches sent to the kit
        self.before = False           # baseline-before.json was captured
        self.admitted = False         # the package went to the private host
        self.on_kit_before = None     # whether the kit already held the package; None when not known
        self.launched = False
        self.input = ""
        self.boot = ""
        self.arms = {}
        self.notes = []
        self.results = {"head": args.head, "package": args.package.name, "package_sha256": args.package_sha256,
                        "package_id": self.package_id, "kit": KIT_ID, "serial": SERIAL, "run_id": self.run_id,
                        "hdmi": "NOT_CHECKED", "arms": self.arms}

    # -- One way out for every command: tagged, guarded, bounded, and printed in a dry run.
    def note(self, tag, text):
        if tag not in LOCAL_TAGS and FORBIDDEN.search(text):
            raise Abort(f"refusing a forbidden command: {text[:300]}")
        self.commands.append((tag, text))
        line = f"[{tag}] {text}"
        try:
            print(line, flush=True)
            if self.logging:
                with (self.out / "logs" / "commands.log").open("a") as log:
                    log.write(f"{now()} {line}\n")
        except (OSError, ValueError):
            pass                      # a closed terminal or a full disk: the session goes on to its end

    def run(self, tag, argv, *, timeout, dry="", env=None, cwd=None, stdout=None):
        self.note(tag, " ".join(shlex.quote(str(word)) for word in argv) + f"  (timeout {timeout}s)")
        if self.dry:
            return dry
        result = subprocess.run([str(word) for word in argv], text=True, capture_output=stdout is None,
                                stdout=stdout, stderr=subprocess.STDOUT if stdout else None,
                                timeout=timeout, env=env, cwd=cwd)
        if result.returncode:
            raise Abort(f"{tag} command failed rc={result.returncode}: {(result.stdout or '')[-300:]} "
                        f"{(result.stderr or '')[-300:]}")
        return result.stdout or ""

    def kit(self, command, *, timeout=30, dry="", check=True, tries=1, binary=False, quiet=False):
        """One read-only command on the kit over kssh. Its output is never logged."""
        shown = (f"{KSSH} {KIT} {shlex.quote(command)}  (timeout {timeout}s"
                 + (f", up to {tries} tries" if tries > 1 else "") + ")")
        if FORBIDDEN.search(command):
            raise Abort(f"refusing a forbidden command: {command[:300]}")
        if not quiet:
            self.note("KIT", shown)
        if self.dry:
            return dry
        result = None
        for attempt in range(tries):
            try:
                result = subprocess.run([KSSH, KIT, command], capture_output=True, timeout=timeout)
            except subprocess.TimeoutExpired:
                result = None
            if result is not None and result.returncode == 0:
                return result.stdout if binary else result.stdout.decode(errors="replace")
            if attempt + 1 < tries:
                time.sleep(2 * (attempt + 1))
        if check:
            raise Abort("a kit command " + ("timed out" if result is None else f"failed rc={result.returncode}")
                        + f": {command[:120]}")
        return b"" if binary else ""

    def http(self, method, path, data, timeout):
        body = None if data is None else json.dumps(data).encode()
        request = urllib.request.Request("http://" + API + path, data=body, method=method,
                                         headers={} if data is None else {"Content-Type": "application/json"})
        opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
        try:
            with opener.open(request, timeout=timeout) as reply:
                raw = reply.read(1 << 20)
        except urllib.error.HTTPError as error:
            return {"error": error.code, "body": error.read(4096).decode(errors="replace")}
        return json.loads(raw) if raw else {}

    def api(self, method, path, data=None, *, timeout=45, dry=None, quiet=False):
        """The private host's API, and only the calls this runner is for."""
        removal = method == "DELETE" and path == f"/api/v1/target/core-packages/{self.package_id}"
        if (method, path) not in ALLOWED_API and not removal:
            raise Abort(f"refusing an API call outside this runner's list: {method} {path}")
        if not quiet:
            self.note("KIT via private host", f"{method} http://{API}{path}"
                      + (" " + json.dumps(data) if data is not None else "") + f"  (timeout {timeout}s)")
        if self.dry:
            return dry if dry is not None else {}
        return self.http(method, path, data, timeout)

    def cli(self, *words, dry=None):
        if words[0] not in ALLOWED_CLI:
            raise Abort(f"refusing a FogCast command outside this runner's list: {words[0]}")
        self.note("KIT via private host", f"{self.fogcast} --api http://{API} --json "
                  + " ".join(shlex.quote(str(word)) for word in words) + "  (timeout 300s)")
        if self.dry:
            return dry if dry is not None else {}
        rc, value, output = self.fog.cli(*map(str, words))
        if rc:
            raise Abort(f"fogcast {words[0]} failed: {output[:400]}")
        return value

    def ledger(self, line):
        # The line first: nothing about reporting it may come between the session and its ledger.
        if not self.dry:
            with STATUS.open("a") as ledger:
                ledger.write("\n" + line + "\n")
                ledger.flush()
                os.fsync(ledger.fileno())
        self.note("LEDGER", f"append to {STATUS}: {line}")

    def keep(self, name, data):
        """An evidence file: its failure must not cost the ledger its line."""
        if self.dry:
            return
        try:
            path = self.out / name
            path.write_bytes(data) if isinstance(data, bytes) else path.write_text(data)
        except OSError as error:
            self.note("LOCAL", f"could not write {name}: {error}")

    # -- 1. Preflight: nothing here reaches the kit or the ledger.
    def preflight(self):
        args = self.args
        self.note("LOCAL", f"verify {args.package} sha256 {args.package_sha256}; manifest core {CORE}, platform "
                           f"de25_nano, revision {args.head}")
        if not re.fullmatch(r"[0-9a-f]{40}", args.head):
            raise Abort("the full 40-hex head is required")
        if not re.fullmatch(r"[A-Za-z0-9._/-]{1,100}", args.branch) or ".." in args.branch:
            raise Abort("--branch must name the branch the head was built from")
        for name, (_, least, most) in WAITS.items():
            if not least <= getattr(args, name) <= most:
                raise Abort(f"--{name.replace('_', '-')} must be {least}..{most} seconds")
        if not args.package.is_file() or sha256(args.package) != args.package_sha256:
            raise Abort("the package's digest is not the one given")
        if not re.fullmatch(r"[0-9a-f]{64}", self.package_id):
            raise Abort("the package file is not named by its package ID")
        try:
            model, capture = smoke.package_contract(args.package, args.head, CORE)
            with tarfile.open(args.package) as archive:
                manifest = tomllib.loads(archive.extractfile("manifest.toml").read().decode())
        except (RuntimeError, KeyError, OSError, tarfile.TarError, tomllib.TOMLDecodeError) as error:
            raise Abort(f"the package is not this head's fes.pcp5 package: {error}") from None
        # A package may offer native capture (fes.capture.pc386-native). This run starts no
        # recording, so the core's capture port stays idle either way.
        if model != "pcp5" or manifest["core"]["id"] != CORE:
            raise Abort(f"the package is not a {CORE} package")
        self.results["native_capture_offered"] = capture
        self.results["build_id"] = manifest.get("build", {}).get("id")

        self.bench = (args.drives / "bench.img").resolve()
        self.note("LOCAL", f"verify the pinned Quake fixture {self.bench}: sha256 {BENCH_SHA}, {GEOMETRY}; mtype "
                           "QUAKE.EXE, MODE0.CFG and PAK0.PAK from it")
        if not shutil.which("mtype"):
            raise Abort("required tool missing: mtype (mtools)")
        if (not self.bench.is_file() or self.bench.stat().st_size != BENCH_CYLINDERS * 16 * 63 * 512
                or sha256(self.bench) != BENCH_SHA):
            raise Abort(f"fixture identity mismatch: {self.bench}")
        try:
            self.results["fixture"] = benchmark.fixture_inputs(self.bench)
            if self.args.demo != "demo1":
                self.results["fixture"][self.args.demo + "_sha256"] = pak_demo(self.bench, self.args.demo)
        except (ValueError, subprocess.SubprocessError) as error:
            raise Abort(f"the fixture's Quake files could not be read: {error}") from None
        for text in (*QUAKE.values(), console_demo(self.args.demo), "cd marks", "cd quakes",
                     benchmark.SB16_BLASTER_COMMAND, "time /t > clocka.log",
                     "time /t > clockb.log", "soundinfo", "vid_describecurrentmode", "quit", "y"):
            key_tokens(text)

        self.note("LOCAL", f"verify baseline {BASELINE} is {KIT_NAME}'s, and restore tool {args.restore_tool}")
        self.baseline = json.loads(BASELINE.read_text())
        if (self.baseline.get("kit_id"), self.baseline.get("serial"), self.baseline.get("target_id")) != (
                KIT_ID, SERIAL, TARGET_ID):
            raise Abort(f"the baseline record is not {KIT_NAME}'s")
        self.restore = load_module(args.restore_tool, "de25_restore_tool")
        if "image_identity" in self.baseline:
            if not hasattr(self.restore, "card_receipt_image"):
                raise Abort(f"the baseline names a card receipt, which {args.restore_tool} cannot check: "
                            "use origin/main's scripts/de25_restore.py (--restore-tool)")
            if not self.restore.card_receipt_image(self.baseline):
                raise Abort("the baseline's card receipt is missing or is not the recorded one")
        self.results["baseline"] = {key: self.baseline.get(key) for key in ("image_sha256", "kit_sw", "boot_id")}

        for path in (self.out, args.package, self.bench):
            if FORBIDDEN.search(str(path)):
                raise Abort(f"this path would trip the runner's own command guard after the claim; use another: {path}")
        self.note("LOCAL", f"require tools sshpass and go, {KSSH}, {args.fogcast_source}/cmd/fogcast-api, "
                           f"port {API} free, and a fresh evidence directory {self.out}")
        for tool in ("sshpass", "go"):
            if not shutil.which(tool):
                raise Abort(f"required tool missing: {tool}")
        for path in (Path(KSSH), args.fogcast_source / "cmd/fogcast-api", args.fogcast_source / "cmd/fogcast"):
            if not path.exists():
                raise Abort(f"missing: {path}")
        with socket.socket() as probe:
            if probe.connect_ex(("127.0.0.1", int(API.rsplit(":", 1)[1]))) == 0:
                raise Abort(f"something already listens on {API}")
        if self.out.exists() and any(self.out.iterdir()):
            raise Abort(f"the evidence directory is not fresh: {self.out}")
        arms = len(self.arm_names())
        each = (self.args.boot_wait + self.args.ready_wait + self.args.demo_wait + self.args.exit_wait
                + 90 + 180 + 90 + 60)        # typing, launch, Stop, read-back
        self.note("LOCAL", f"{arms} arm(s), at most {each}s each; a key follows the timedemo only after "
                           f"{self.args.demo_wait}s, so a demo slower than "
                           f"{(DEMOS[self.args.demo] or 969) / (self.args.demo_wait - DEMO_LOAD_SECONDS):.1f} FPS "
                           f"(for about {DEMOS[self.args.demo] or 969} frames) reports INCOMPLETE, not a number")
        if self.dry:
            return
        if not STATUS.parent.is_dir():
            raise Abort(f"missing: {STATUS.parent}")
        for name in ("logs", "out", "private-home/.config/fogcast", "private-home/bin"):
            (self.out / name).mkdir(parents=True)
        (self.out / "verdict").write_text("NOTSTARTED\n")
        self.logging = True

    def arm_names(self):
        return ("sound_off", "sound_on") if self.args.sound_on else ("sound_off",)

    def prepare(self):
        """The private host's programs, still without the kit."""
        self.fogcast = self.out / "private-home/bin/fogcast"
        env = {**os.environ, "GOFLAGS": "-mod=readonly -buildvcs=false"}
        for program in ("fogcast-api", "fogcast"):
            with (open(os.devnull, "w") if self.dry else (self.out / "logs/private-host-build.log").open("a")) as log:
                self.run("LOCAL", ["go", "build", "-buildvcs=false", "-o", self.out / "private-home/bin" / program,
                                   "./cmd/" + program], timeout=900, env=env, cwd=self.args.fogcast_source, stdout=log)
        if not self.dry:
            self.fog = conformance.Host("http://" + API, str(self.fogcast), self.out / "out")

    # -- 2. The claim.
    def claim(self):
        self.note("LEDGER", f"flock -n {LOCKS[0]} and {LOCKS[1]} (held to the end); require the last '## ' line of "
                            f"{STATUS} to contain '{FREE}'")
        if not self.dry:
            pooled = os.environ.get(POOL_HELD) == "1"
            for path in () if pooled else LOCKS:
                handle = path.open("a")
                try:
                    fcntl.flock(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)
                except OSError:
                    handle.close()
                    raise Abort(f"{KIT_NAME} lock busy: {path}") from None
                self.locks.append(handle)
            last = last_heading(STATUS.read_text())
            if pooled and os.environ.get("DE25_SERIAL") != SERIAL:
                raise Abort(f"the pool holds {os.environ.get('DE25_SERIAL')}, not {SERIAL}")
            if FREE not in last and not (pooled and pool_claim() in last):
                raise Abort(f"the {KIT_NAME} ledger is not FREE: {last[:200]}")
            if json.loads(BASELINE.read_text()) != self.baseline:
                raise Abort("the baseline record changed between the preflight and the claim")
        self.ledger(claim_line(self.args.head, self.args.branch, self.out, now()))
        self.claimed = True

    # -- 3. The private host and the pre-state.
    def start_host(self):
        self.kit(f'test "$(cat /sys/class/net/eth0/address)" = {MAC}', timeout=20, tries=3)
        # check=False: a failure's output must never reach an error text, which reaches the ledger.
        token = self.kit('grep "^token" /media/fat/fogcast/agent.toml | cut -d= -f2 | xargs', timeout=20,
                         dry="TOKEN", check=False).strip()
        self.config = self.out / "private-home/.config/fogcast/config.toml"
        self.note("LOCAL", f"write {self.config} (mode 0600, removed at exit): target de25 at http://{ADDRESS}:8182, "
                           f"target_id {TARGET_ID}, the agent credential just read (never printed), remote_input enabled")
        home = self.out / "private-home"
        command = [str(home / "bin/fogcast-api"), "--config", str(self.config), "--listen", API, "--headless"]
        self.note("LOCAL", "the private host's library (XDG_DATA_HOME), which will hold a copy of bench.img, is a "
                           "temporary directory outside the evidence, removed at exit")
        self.note("KIT via private host", " ".join(command) + "  (background; ended by its PID at exit)")
        if self.dry:
            return
        self.library = Path(tempfile.mkdtemp(prefix="de25-pcp5-quake-library-"))
        env = {**os.environ, "HOME": str(home), "XDG_CONFIG_HOME": str(home / ".config"),
               "XDG_DATA_HOME": str(self.library), "FOGCAST_RECORDING_DIR": str(self.out / "out/recordings")}
        if not re.fullmatch(r"[A-Za-z0-9._~-]{32,256}", token):
            raise Abort(f"could not read a valid {KIT_NAME} API credential")
        self.config.touch(mode=0o600)
        self.config.write_text('selected_target = "de25"\nrequest_timeout_seconds = 5\nupload_timeout_seconds = 60\n\n'
                               f'[[targets]]\nname = "de25"\nenabled = true\naddress = "http://{ADDRESS}:8182"\n'
                               f'target_id = "{TARGET_ID}"\nagent = "{token}"\n\n[remote_input]\nenabled = true\n')
        del token
        (self.out / "out/recordings").mkdir()
        log = (self.out / "logs/private-host.log").open("w")
        self.host = subprocess.Popen(command, env=env, stdout=log, stderr=subprocess.STDOUT)
        deadline = time.monotonic() + 60
        while time.monotonic() < deadline:
            try:
                health = self.http("GET", "/api/v1/health", None, 5) if self.host.poll() is None else {"error": "exited"}
            except (OSError, ValueError):
                health = {"error": "not listening"}
            if not health.get("error"):
                self.keep("out/host-health-before.json", json.dumps(health, indent=2) + "\n")
                return
            time.sleep(1)
        raise Abort("the private D25 host did not become ready")

    def snapshot(self, name):
        """Agent health, status and lease, the boot ID, kernel, MAC and mounts; read-only."""
        health = self.api("GET", "/api/v1/health", timeout=15)
        parts = [self.kit(AGENT + path, timeout=20, tries=4, dry="{}")
                 for path in ("/v1/health", "/v1/status", "/v1/kit/lease")]
        native = self.kit(NATIVE, timeout=20, tries=4)
        if self.dry:
            return {}
        if health.get("error"):
            raise Abort(f"the private host could not report the target: {health}")
        try:
            state = compose_state(health, *map(json.loads, parts), native)
        except ValueError:
            raise Abort("the agent did not answer its state in JSON") from None
        (self.out / "out" / name).write_text(json.dumps(state, indent=2, sort_keys=True) + "\n")
        if state["serial"] != SERIAL or state["target_id"] != TARGET_ID:
            raise Abort(f"{KIT_NAME} identity mismatch: the MAC or target ID is not the claimed kit's")
        return state

    def verify_restore(self, before_name, after_name, output):
        self.note("LOCAL", f"{self.args.restore_tool} verify() in this process: --baseline {BASELINE} --before "
                           f"{self.out}/out/{before_name} --after {self.out}/out/{after_name} > out/{output}")
        if self.dry:
            return True, ""
        result = self.restore.verify(self.baseline, json.loads((self.out / "out" / before_name).read_text()),
                                     json.loads((self.out / "out" / after_name).read_text()))
        (self.out / "out" / output).write_text(json.dumps(result, indent=2, sort_keys=True) + "\n")
        self.rebase_recorded_boot(after_name, result)
        failed = sorted(name for name, ok in result["checks"].items() if not ok)
        return result["passed"], ",".join(failed)

    def rebase_recorded_boot(self, snapshot_name, verification):
        """Move the baseline's boot ID when a clean reboot is the only change."""
        if self.dry or not verification.get("passed") or not verification.get("boot_id_changed"):
            return
        tool = load_module(HERE / "de25_boot_rerecord.py", "de25_boot_rerecord_tool")
        snapshot = json.loads((self.out / "out" / snapshot_name).read_text())
        reason = tool.eligibility(self.baseline, snapshot, verification)
        if reason:
            if reason.startswith("boot ID matches the record"):
                return
            raise Abort(f"baseline boot re-record refused: {reason}")
        phase = re.sub(r"[^A-Za-z0-9._-]", "_", snapshot_name)[:24]
        run_id = "quake-" + re.sub(r"[^A-Za-z0-9._-]", "_", (self.args.head or "run")[:12]) + "-" + phase
        recorded = tool.rerecord(BASELINE, snapshot, run_id, str(self.out))
        self.baseline = json.loads(BASELINE.read_text())
        if isinstance(self.results.get("baseline"), dict):
            self.results["baseline"]["boot_id"] = self.baseline.get("boot_id")
        self.note("LOCAL", f"baseline boot ID re-recorded: {recorded['old_boot_id']} -> {recorded['new_boot_id']} "
                           f"(backup {recorded['backup']})")

    def prestate(self):
        state = self.snapshot("baseline-before.json")
        self.before = True
        self.boot = state.get("boot_id", "BOOT")
        passed, failed = self.verify_restore("baseline-before.json", "baseline-before.json", "restore-precheck.json")
        if not passed:
            raise Abort(f"the kit is not at its baseline before the run ({failed}); nothing was installed or launched")

    # -- 4. Import and compatibility. No bundle is installed, whatever the answer.
    def kit_packages(self):
        listed = self.api("GET", "/api/v1/target/core-packages", timeout=30, dry={"packages": []})
        if listed.get("error") or not isinstance(listed.get("packages"), list):
            raise Abort(f"the kit's package list could not be read: {str(listed)[:200]}")
        return {item.get("package_id") for item in listed["packages"] if isinstance(item, dict)}

    def admit(self):
        try:
            self.on_kit_before = self.package_id in self.kit_packages()
        except (Abort, OSError, ValueError) as error:
            self.notes.append(f"the kit's package list was not readable before the install ({str(error)[:120]}); "
                              "the package will not be removed")
        self.admitted = True
        installed = self.cli("core-install", self.args.package, dry={"package_id": self.package_id})
        if installed.get("package_id") != self.package_id:
            raise Abort("the imported package ID differs")
        check = self.cli("core-check", self.package_id, dry={"state": "compatible", "target_id": TARGET_ID})
        self.keep("out/compatibility.json", json.dumps(check, indent=2, sort_keys=True) + "\n")
        self.results["compatibility"] = check.get("state")
        if check.get("state") != "compatible" or check.get("target_id") != TARGET_ID:
            raise Abort(f"the kit's active bundle refuses the package (state {check.get('state')}); no bundle "
                        "was installed and nothing was launched")
        disk = self.cli("core-hard-disk-install", self.bench, dry={"media_id": BENCH_SHA})
        if disk.get("media_id") != BENCH_SHA:
            raise Abort("the imported bench.img differs from its pinned SHA-256")

    # -- 5. An arm: its own entry and launch, the blind keyboard flow, Stop, the delta read.
    def session_state(self, game, quiet=True):
        live = self.api("GET", "/api/v1/session", dry={"state": "active", "game_id": game}, quiet=quiet)
        if live.get("state") != "active" or live.get("game_id") != game:
            raise Abort(f"the session is no longer this run's Quake: {str(live)[:300]}")
        return live

    def wait(self, seconds, why, game):
        """A fixed wait with no key sent. The session is read every POLL_SECONDS and must stay active."""
        self.note("WAIT", f"{seconds:.0f}s: {why}; GET /api/v1/session every {POLL_SECONDS}s must stay active")
        if self.dry:
            return
        deadline = time.monotonic() + seconds
        while (left := deadline - time.monotonic()) > 0:
            time.sleep(min(POLL_SECONDS, left))
            self.session_state(game)

    def tap(self, token):
        code, modifiers = conformance.key_tap(token)
        body = {"session_id": self.input,
                "event": {"Player": 0, "Device": 0, "Kind": 0, "Action": 1, "Code": code, "Value": 0}}
        if modifiers:
            body["modifiers"] = modifiers
        reply = self.api("POST", "/api/v1/session/input/tap", body, dry={"ok": True}, quiet=True)
        if reply.get("ok") is not True:
            raise Abort(f"HID {token} was not acknowledged: {str(reply)[:200]}")

    def type_text(self, text, *, pace, escape=False, enter=True):
        """Type text a key at a time and return the moment before its Enter. escape first clears
        FreeCOM's pending input, as de25_pc386_smoke.dos_command; never inside Quake, where it
        closes the console."""
        tokens = (["escape"] if escape else []) + key_tokens(text)
        self.note("HID", f"POST http://{API}/api/v1/session/input/tap, a key every {pace}s: "
                         + ("Escape, " if escape else "") + repr(text) + (", Enter" if enter else ""))
        if self.dry:
            return 0.0
        for token in tokens:
            self.tap(token)
            time.sleep(pace)
        at = time.monotonic()
        if enter:
            self.tap("enter")
            time.sleep(0.5)
        return at

    def stop(self):
        """As de25_pc386_smoke.Smoke.stop: Stop, then idle within 90 s."""
        reply = self.api("POST", "/api/v1/session/stop", {"target": TARGET}, timeout=90)
        deadline = time.monotonic() + 90
        while True:
            live = self.api("GET", "/api/v1/session", dry={"state": "idle"}, quiet=True)
            if live.get("error") or reply.get("error"):
                raise Abort(f"the session failed to stop: {str(reply)[:200]} {str(live)[:200]}")
            if live.get("state") == "idle":
                self.launched = False
                return
            if time.monotonic() >= deadline:
                raise Abort(f"the session did not go idle: {str(live)[:200]}")
            time.sleep(0.5)

    def arm(self, name):
        sound_on = name == "sound_on"
        record = {"command": QUAKE[name], "console_command": console_demo(self.args.demo), "demo": self.args.demo,
                  "complete": False}
        self.arms[name] = record
        entry = self.cli("core-entry", f"D25 pcp5 quake {name} {self.args.head[:12]} {self.run_id}", self.package_id,
                         "hard-disk", BENCH_SHA, dry={"game_id": f"GAME-{name}"})
        game = record["game_id"] = entry["game_id"]
        self.cli("core-disk-geometry", game, self.package_id, BENCH_SHA, GEOMETRY)
        # A new entry has no saved disk. One left by an earlier run would be booted in place of the fixture.
        self.kit(f"test ! -e {delta_directory(game)}", timeout=20, tries=2)
        self.launched = True
        self.launches += 1
        response = self.api("POST", "/api/v1/session/launch", {"game_id": game, "target": TARGET}, timeout=180,
                            dry={"state": "active"})
        if response.get("state") != "active":
            raise Abort(f"launch failed: {str(response)[:300]}")
        live = self.api("GET", "/api/v1/session", dry={"state": "active", "game_id": game, "target_id": TARGET_ID,
                                                       "core_package": {"package_id": self.package_id}})
        core = live.get("core_package") or {}
        if (live.get("state"), live.get("game_id"), live.get("target_id"), core.get("package_id")) != (
                "active", game, TARGET_ID, self.package_id):
            raise Abort(f"the session is not the requested package and entry: {str(live)[:300]}")
        record.update(launched=now(), generation=core.get("generation"))
        self.input = ""
        for _ in range(10):
            attached = self.api("GET", "/api/v1/session/input", dry={"state": "attached", "ready": True,
                                                                     "session_id": "INPUT"})
            if attached.get("state") == "attached" and attached.get("ready") and attached.get("session_id"):
                self.input = attached["session_id"]
                break
            time.sleep(1)
        if not self.input:
            raise Abort("the session's HID input did not attach")

        args = self.args
        self.wait(args.boot_wait, "FreeDOS boots from the managed ATA disk to its prompt", game)
        self.type_text("cd marks", pace=DOS_KEY_SECONDS, escape=True)
        self.type_text("cd quakes", pace=DOS_KEY_SECONDS, escape=True)
        self.type_text(benchmark.SB16_BLASTER_COMMAND, pace=DOS_KEY_SECONDS, escape=True)
        clock_a = self.type_text("time /t > clocka.log", pace=DOS_KEY_SECONDS, escape=True)
        self.type_text(QUAKE[name], pace=DOS_KEY_SECONDS, escape=True)
        self.wait(args.ready_wait, "Quake loads the start map and opens its console (benchready)", game)
        demo_enter = self.type_text(console_demo(args.demo), pace=QUAKE_KEY_SECONDS)
        self.wait(args.demo_wait, f"timedemo {args.demo} runs all its frames; no key is sent before this ends", game)
        record["demo_wait_seconds"] = args.demo_wait if self.dry else round(time.monotonic() - demo_enter, 1)
        if sound_on:
            self.type_text("soundinfo", pace=QUAKE_KEY_SECONDS)
        self.type_text("vid_describecurrentmode", pace=QUAKE_KEY_SECONDS)
        self.type_text("quit", pace=QUAKE_KEY_SECONDS)
        self.type_text("y", pace=QUAKE_KEY_SECONDS, enter=False)     # DOS Quake confirms quit after a demo
        self.wait(args.exit_wait, "Quake exits to the DOS prompt", game)
        clock_b = self.type_text("time /t > clockb.log", pace=DOS_KEY_SECONDS, escape=True)
        self.wait(5, "FreeDOS writes CLOCKB.LOG", game)
        record["host_bracket_seconds"] = clock_b - clock_a
        self.session_state(game, quiet=False)
        self.stop()
        record["stopped"] = now()
        self.readback(name, record)

    def readback(self, name, record):
        """The stopped entry's disk, rebuilt from its saved delta in a temporary directory that is
        never kept: only QCONSOLE.LOG and the two clock files reach the evidence."""
        game, directory = record["game_id"], delta_directory(record["game_id"])
        self.note("KIT", f"{KSSH} {KIT} 'cat {directory}/record.bin' and each chunk-<sha256> it names  "
                         "(read-only; 25s a file, the whole read retried for 30s)")
        self.note("LOCAL", f"rebuild the saved disk in a temporary directory, mtype {', '.join(f for _, f in FILES)} "
                           f"into {self.out}/out/quake_{name}-*.log, delete the disk, evaluate the log")
        if self.dry:
            return
        record["read"] = True

        def read(file):
            return self.kit(f"cat {directory}/{file}", timeout=25, binary=True, quiet=True)
        files = dict.fromkeys((key for key, _ in FILES))
        with tempfile.TemporaryDirectory(prefix="de25-pcp5-quake-") as tmp:
            saved = Path(tmp) / "saved.img"
            deadline = time.monotonic() + 30
            while True:
                try:
                    record["delta_sha256"] = benchmark.saved_disk(self.bench, BENCH_SHA, CORE, game, saved, read)
                    break
                except (Abort, ValueError, OSError, subprocess.SubprocessError) as error:
                    if time.monotonic() >= deadline:
                        record["error"] = f"saved disk unreadable: {error}"
                        self.notes.append(f"{name}: no saved disk")
                        return
                    time.sleep(0.25)
            for key, file in FILES:
                try:
                    files[key] = benchmark.file_from_disk(saved, file)
                except subprocess.SubprocessError:
                    pass                           # the guest never wrote it: evaluate() says which stage is missing
        for key, _ in FILES:
            if files[key] is not None:
                self.keep(f"out/quake_{name}-{key.replace('_', '-')}.log", files[key])
        record.update(evaluate(files["qconsole"], files["clock_a"], files["clock_b"],
                               record.get("host_bracket_seconds", 0.0), name == "sound_on", self.args.demo))
        if not record["complete"]:
            self.notes.append(f"{name}: {record['first_missing'] or '; '.join(record['problems'])} — not shown by the saved disk")

    def measure(self):
        for name in self.arm_names():
            self.arm(name)

    # -- 6. Whatever happened: Stop, removal, the restore check, one final ledger line.
    def final_stop(self):
        """Stop again, which is idempotent, and wait for idle as stop() does."""
        self.api("POST", "/api/v1/session/stop", {"target": TARGET}, timeout=30)
        deadline = time.monotonic() + 90
        while not self.dry:
            if self.api("GET", "/api/v1/session", quiet=True).get("state") == "idle":
                self.launched = False
                return
            if time.monotonic() >= deadline:
                raise Abort("the session did not go idle after the final Stop")
            time.sleep(1)

    def remove_package(self):
        """Take the package off the kit again, if this run put it there. Through the host's own
        removal call only; a refusal is reported and the package left installed."""
        if not self.admitted or self.args.keep_installed:
            return ""
        if self.on_kit_before is None:
            return "package left installed on the kit (not known whether it was there before)"
        if self.on_kit_before:
            return "package was on the kit before this run and was left there"
        if not self.dry and self.package_id not in self.kit_packages():
            return ""
        reply = self.api("DELETE", f"/api/v1/target/core-packages/{self.package_id}", timeout=60)
        if reply.get("error"):
            return f"package left installed on the kit (removal refused: {str(reply)[:160]})"
        if not self.dry and self.package_id in self.kit_packages():
            return "package left installed on the kit (still listed after removal)"
        return ""

    def settle(self):
        """A fresh post-state and scripts/de25_restore.py, retried while a lease is still closing.
        With no pre-state the post-state alone is checked against the baseline record."""
        before = "baseline-before.json" if self.before else "baseline-after.json"
        verdict = (False, "no post-state snapshot")
        for attempt in range(RESTORE_TRIES):
            try:
                self.snapshot("baseline-after.json")
                verdict = self.verify_restore(before, "baseline-after.json", "restore-verification.json")
            except (Abort, OSError, ValueError, subprocess.SubprocessError) as error:
                verdict = (False, str(error))
            if verdict[0] or self.dry or attempt + 1 == RESTORE_TRIES:
                break
            self.note("WAIT", f"{RESTORE_PAUSE}s: restore check {attempt + 1} of {RESTORE_TRIES} failed ({verdict[1][:200]})")
            time.sleep(RESTORE_PAUSE)
        return verdict

    def finish(self, failure):
        problems = [failure] if failure else []

        def attempt(what, action):
            try:
                return action()
            except BaseException as error:       # the ledger line must still be written
                problems.append(f"{what}: {error}")
                return None

        def soft(what, action):
            try:
                return action()
            except BaseException as error:       # evidence and tidying: reported, never the restore's verdict
                self.notes.append(f"{what}: {error}")
                return None

        restored, left = False, ""
        if self.claimed and (self.host is not None or self.dry):
            # With no launch sent there is no session of this run to stop: the restore check's
            # runtime-idle and lease-free checks decide alone.
            stopped = attempt("final Stop", lambda: self.final_stop() or True) if self.launches else True
            if stopped:
                for name, record in self.arms.items():
                    if "launched" in record and not record.get("read") and not self.dry:
                        soft(f"late read of {name}", lambda: self.readback(name, record))
                left = soft("package removal", self.remove_package)
                left = "package may be left installed on the kit (removal failed)" if left is None else left
            verdict = attempt("restore verification", self.settle)
            if verdict and not verdict[0]:
                problems.append("scripts/de25_restore.py failed: " + verdict[1])
            elif verdict:
                restored = not problems or problems == [failure]
            if not self.before:
                self.notes.append("no pre-state snapshot: the post-state was checked against the baseline record alone")
        elif self.claimed:
            problems.append("the private host never started, so the kit's state could not be read")
        if self.host is not None:
            self.note("LOCAL", f"end private host PID {self.host.pid}")
            self.host.terminate()
            try:
                self.host.wait(timeout=15)
            except subprocess.TimeoutExpired:
                self.host.kill()
        if self.config is not None and not self.dry:
            self.config.unlink(missing_ok=True)   # it holds the agent credential
        if self.library is not None:
            shutil.rmtree(self.library, ignore_errors=True)      # it holds a copy of the private fixture
            if self.library.exists():
                self.notes.append(f"the private host's library could not be removed: {self.library}")
        if not self.claimed:
            return 3
        measured = (self.dry or all(self.arms.get(name, {}).get("complete") for name in self.arm_names())) and not failure
        if self.launches:
            left = "; ".join(filter(None, (left, f"bench.img media and {self.launches} saved-disk delta(s) left on the "
                                                 "kit: FogCast has no removal for them")))
        if left:
            self.notes.append(left)
        self.results.update(restored=restored, measured=measured, problems=problems, notes=self.notes)
        muted = self.arms.get("sound_off", {})
        if muted.get("complete"):
            self.results.update({key: muted[key] for key in ("frames", "seconds", "fps")}, dos_clock=muted.get("dos_clock"))
        self.keep("out/result.json", json.dumps(self.results, indent=2, sort_keys=True, default=str) + "\n")
        if restored:
            label = "" if self.args.demo == "demo1" else f" {self.args.demo}"
            scores = "; ".join(f"{name}{label} {DEMOS[self.args.demo] or '<frames>'} frames <seconds> s <fps> fps"
                               if self.dry else f"{name}{label} " + arm_summary(name, self.arms.get(name, {})).split(" ", 1)[1]
                               for name in self.arm_names())
            summary = (f"head={self.args.head} package={self.args.package.name} sha256={self.args.package_sha256} "
                       f"quake={'PASS' if measured else 'FAIL'} ({scores})"
                       + (f" ({' '.join(str(failure).split())[:200]})" if failure else "")
                       + (f" [{left}]" if left else ""))
            self.ledger(free_line(self.baseline, self.boot, summary, self.out, now()))
            code = 0 if measured else 1
        else:
            self.ledger(incomplete_line(self.args.head, self.args.branch, "; ".join(map(str, problems)) or "restore not verified",
                                        self.out, now()))
            code = 1
        self.closed = True
        self.keep("verdict", ("PASS" if code == 0 else "FAIL") + "\n")
        return code

    def execute(self):
        failure, code = None, 1
        try:
            self.preflight()
            self.prepare()
            self.claim()
            self.start_host()
            self.prestate()
            self.admit()
            self.measure()
        except Interrupted as signal_received:
            failure = f"interrupted by {signal_received}"
        except BaseException as error:           # whatever it is, the restore check and the ledger follow
            failure = f"{type(error).__name__}: {error}"
        finally:
            # From here nothing may stop the restore check and the ledger's final line.
            for number in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
                signal.signal(number, signal.SIG_IGN)
            try:
                code = self.finish(failure)
            except BaseException as error:       # finish() itself broke: the ledger must still say so
                if self.claimed and not self.closed:
                    self.ledger(incomplete_line(self.args.head, self.args.branch, f"the runner failed while closing: {error!r}; "
                                                f"earlier: {failure}", self.out, now()))
                code = 1
            finally:
                for handle in self.locks:
                    handle.close()
        try:
            if failure:
                print("de25-pcp5-quake:", failure, file=sys.stderr)
            if self.dry and not failure:
                print("DRY RUN: every local check passed; no kit was contacted, no lock taken, nothing written.")
        except (OSError, ValueError):
            pass
        return code


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--kit", choices=tuple(KITS), default="J8G", help="the DE25 kit to claim")
    parser.add_argument("--owner", default=None,
                        help="ledger holder name written to the status ledger (default: $DE25_OWNER, then a neutral label)")
    parser.add_argument("--package", type=Path, required=True, help="the fes.pcp5 .fcore, named by its package ID")
    parser.add_argument("--package-sha256", required=True)
    parser.add_argument("--head", required=True, help="the 40-hex revision the package was built from")
    parser.add_argument("--branch", required=True, help="the branch the head was built from, named in the ledger")
    parser.add_argument("--evidence", "--run-dir", dest="evidence", type=Path, required=True, help="a fresh directory for this session")
    parser.add_argument("--drives", type=Path, default=Path(os.environ.get("FES_DE25_PC386_DRIVES", DRIVES)),
                        help="the directory holding the pinned bench.img")
    parser.add_argument("--sound-on", action="store_true", help="after the muted arm, run one audible arm")
    parser.add_argument("--demo", choices=tuple(DEMOS), default="demo1",
                        help="the timedemo to run (default demo1, whose 969 frames are pinned)")
    for name, (default, least, most) in WAITS.items():
        parser.add_argument("--" + name.replace("_", "-"), type=int, default=default,
                            help=f"seconds, {least}..{most} (default {default})")
    parser.add_argument("--keep-installed", action="store_true",
                        help="do not ask the host to remove the package from the kit afterwards")
    parser.add_argument("--restore-tool", type=Path, default=SCRIPTS / "de25_restore.py",
                        help="scripts/de25_restore.py, as on origin/main")
    parser.add_argument("--fogcast-source", type=Path, default=REPOSITORY / "sources/FogCast",
                        help="the FogCast tree the private host is built from")
    parser.add_argument("--dry-run", action="store_true",
                        help="make the local checks and print every command and ledger line; contact nothing")
    args = parser.parse_args(argv)
    global OWNER
    OWNER = args.owner or os.environ.get("DE25_OWNER") or DEFAULT_OWNER
    if os.environ.get(POOL_HELD) == "1":
        # The pool chose the kit. Its ledger locks are held by the pool for the whole command.
        serial = os.environ.get("DE25_SERIAL", "")
        held = [name for name, kit in KITS.items() if kit["serial"] == serial]
        try:
            args.kit = held[0] if held else add_joined_kit(os.environ.get("DE25_RESTORE_BASELINE", ""), serial)
        except (OSError, ValueError, KeyError, TypeError, AttributeError) as error:
            parser.error(f"{POOL_HELD}=1 without a DE25_SERIAL this runner knows ({error})")
    use_kit(args.kit)
    args.evidence = args.evidence.resolve()
    env_run_dir = os.environ.get("DE25_RUN_DIR", "")
    if env_run_dir:
        if not env_run_dir.strip():
            parser.error("DE25_RUN_DIR is set but blank")
        if Path(env_run_dir).expanduser().resolve() != args.evidence:
            parser.error(f"DE25_RUN_DIR ({env_run_dir}) disagrees with --evidence/--run-dir ({args.evidence})")

    def interrupt(number, _frame):
        raise Interrupted(signal.Signals(number).name)
    for number in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
        signal.signal(number, interrupt)
    return Session(args).execute()


if __name__ == "__main__":
    sys.exit(main())
