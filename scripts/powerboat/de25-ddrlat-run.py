#!/usr/bin/env python3
"""One bounded Kit D25 session of the pc386 DDR port 0 latency probe (diagnostic only).

It follows scripts/powerboat/hil-de25-core.sh and docs/de25-kit-hil.md, and takes that
runner's state snapshot and restored-MENU check from its text, so the restore verification
sees the bytes the baseline was recorded with:

  1. no kit access: the package's digest and manifest, the baseline record and its card
     receipt, a fresh evidence directory, the tools, a blank disk image, the private host;
  2. both ledger locks, the last ledger line FREE, a KIT D25 IN USE line;
  3. the kit's identity, the pre-state snapshot, MENU on HDMI, and the restore check of that
     pre-state against the baseline: unless all pass, nothing is launched;
  4. a private FogCast host: the package imported and checked against the kit's ACTIVE
     bundle. No bundle is ever installed or activated; a refused package ends the session;
  5. two launches on blank disks, an idle one and one under HPS memory load. Each is stopped
     and its saved-disk delta read and decoded (a Hold starts the probe again at window 0);
  6. Stop, the post-state snapshot, scripts/de25_restore.py and MENU on HDMI. Only on a pass
     is KIT D25 FREE (baseline verified) appended; otherwise KIT D25 RESTORE_INCOMPLETE,
     with the claim kept. It never reboots, reimages, sends SysRq or cycles power.

--dry-run prints every command and ledger line in order and touches nothing. SIGKILL of
this script is the one exit it cannot close the ledger on.
"""
from __future__ import annotations

import argparse
import datetime
import fcntl
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import re
import shlex
import shutil
import signal
import socket
import subprocess
import sys
import time

HERE = Path(__file__).resolve().parent
REPOSITORY = HERE.parents[1]
SCRIPTS = REPOSITORY / "scripts"
CORE_RUNNER = HERE / "hil-de25-core.sh"

KIT_STATUS = Path("/home/deano/kit-status")
STATUS = KIT_STATUS / "de25-TRWU8J8G-STATUS.md"
LOCKS = (KIT_STATUS / "de25-TRWU8J8G-STATUS.lock", KIT_STATUS / "de25-TRWU8J8G-STATUS.md.lock")
BASELINE = Path("/home/deano/fes-hil/baselines/current-restore-de25.json")
KSSH = "/home/deano/lander-hilq/kits/kssh"
KIT, KIT_ID, SERIAL = "D25", "de25-j8g", "TRWU8J8G"
TARGET, TARGET_ID = "de25", "e2a51a4f-bae2-4041-a4e4-51f6774d4e45"
ADDRESS, MAC = "192.168.10.119", "02:8e:2a:b1:d3:bd"
API = "127.0.0.1:19789"
VIDEO = "/dev/v4l/by-id/fes-ms2109-hil"
OWNER, BRANCH = "Claude pcp5 session", "claude/de25-p0-latency-probe"
SCOPE = ("port 0 DDR read latency probe, package install-free launch, bundle install-then-restore "
         "only if compatibility refuses")
FREE = "KIT D25 FREE (baseline verified)"
CORE, SLUG = "fes.pc386", "fes.pc386"
# The blank disk: the probe writes LBA 2048 + 16 * (window mod 256), under 3.1 MiB.
CYLINDERS, HEADS, SECTORS = 17, 16, 63
DISK_BYTES = CYLINDERS * HEADS * SECTORS * 512
WINDOW_SECONDS = 1.114          # 2^27 clocks at 120.512821 MHz
RECORD_SECONDS = 0.4            # allowed for a record's 16 paged sectors
MAX_WINDOWS = 200               # the record slots come round at 256
LOAD_DIR = "/run/fes-ddrlat-load"
LOAD_SETTLE = 15                # seconds of load before its windows count, as the DE10 record took
FORBIDDEN = re.compile(r"\b(reboot|poweroff|halt|shutdown|sysrq|sysrq-trigger|fes-update|fes-software|"
                       r"--action|activate|reimage|kexec)\b|\bdd\b[^|;&]*\bof=/dev/(?!null\b)", re.I)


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


# ---- What is taken from hil-de25-core.sh, by text

def snapshot_script(text):
    """The runner's state snapshot (its snapshot.py heredoc), whose native string the baseline hashes."""
    start = 'cat > "$D/snapshot.py" <<\'PY\'\n'
    if text.count(start) != 1:
        raise Abort("hil-de25-core.sh: the snapshot heredoc changed")
    body = text.split(start, 1)[1].split("\nPY\n", 1)[0] + "\n"
    if "native_readonly" not in body or "native_sha256" not in body or KSSH not in body:
        raise Abort("hil-de25-core.sh: the snapshot heredoc is not the state snapshot")
    compile(body, "snapshot.py", "exec")
    return body


def menu_function(text):
    """The runner's capture_restored_menu shell function: MENU on HDMI by OCR, 12 tries."""
    match = re.search(r"^capture_restored_menu\(\)\{\n.*?^\}\n", text, re.M | re.S)
    if not match or VIDEO not in match[0] or "tesseract" not in match[0]:
        raise Abort("hil-de25-core.sh: capture_restored_menu changed")
    return match[0]


# ---- The HPS memory load, as docs/validation/2026-10-25-hps-ddr-latency.md ran it

def load_start_command():
    """Two 8 MiB dd writers and a cat loop over a 64 MiB tmpfs file, in a session of their own.
    The kit keeps the session and the three PIDs in LOAD_DIR (sid, pids), so a stop needs nothing
    from this side; the PIDs are printed too. What a failed start made is removed."""
    quiet = "</dev/null >/dev/null 2>&1"
    inner = (f"echo $$ > {LOAD_DIR}/sid; "
             f"dd if=/dev/zero of=/dev/null bs=8M {quiet} & echo $!; "
             f"dd if=/dev/zero of=/dev/null bs=8M {quiet} & echo $!; "
             f"(while :; do cat {LOAD_DIR}/f; done) {quiet} & echo $!")
    return (f"command -v setsid >/dev/null || exit 7; mkdir {LOAD_DIR} || exit 9; "
            f"dd if=/dev/zero of={LOAD_DIR}/f bs=1M count=64 2>/dev/null || "
            f"{{ rm -f {LOAD_DIR}/f; rmdir {LOAD_DIR}; exit 8; }}; "
            f"setsid sh -c {shlex.quote(inner)} > {LOAD_DIR}/pids </dev/null; cat {LOAD_DIR}/pids")


SESSION_OF = "sed 's/.*) //' \"$f\" 2>/dev/null | awk '{print $4}'"


def load_identify_command(pids):
    """Each PID with its command name and session."""
    return ("for p in " + " ".join(map(str, pids)) + "; do f=/proc/$p/stat; "
            "echo \"$p $(sed 's/.*(\\(.*\\)).*/\\1/' $f) $(" + SESSION_OF + ")\"; done")


def load_stop_command():
    """Kill the PIDs LOAD_DIR records, each only while it is still in the session LOAD_DIR records;
    then nothing may remain in that session, and only then does LOAD_DIR go. Exit 0 if there is
    no LOAD_DIR left."""
    return (f"d={LOAD_DIR}; [ -e $d ] || exit 0; sid=$(cat $d/sid 2>/dev/null); left=0; "
            "case \"$sid\" in ''|*[!0-9]*) ;; *) "
            f"for p in $(cat $d/pids 2>/dev/null); do f=/proc/$p/stat; [ \"$({SESSION_OF})\" = \"$sid\" ] && kill $p; done; "
            "sleep 2; for f in /proc/[0-9]*/stat; do "
            f"[ \"$({SESSION_OF})\" = \"$sid\" ] && {{ left=1; cat \"$f\"; }}; done;; esac; "
            "[ $left = 0 ] && { rm -f $d/f $d/pids $d/sid; rmdir $d; }; [ ! -e $d ]")


def load_gone_command():
    return f"test ! -e {LOAD_DIR}"


def parse_load(pids_text, identity_text):
    """The load's PIDs and its one session, or Abort."""
    pids = pids_text.split()
    if len(pids) != 3 or not all(pid.isdecimal() and int(pid) > 1 for pid in pids) or len(set(pids)) != 3:
        raise Abort(f"the load did not report three PIDs: {pids_text!r}")
    rows = [line.split() for line in identity_text.splitlines() if line.strip()]
    if [row[0] for row in rows if len(row) == 3] != pids:
        raise Abort(f"the load's processes are not all running: {identity_text!r}")
    sessions = {row[2] for row in rows}
    names = [row[1] for row in rows]
    if len(sessions) != 1 or not next(iter(sessions)).isdecimal() or names[:2] != ["dd", "dd"] or names[2] not in ("sh", "ash"):
        raise Abort(f"the load is not two dd and a shell in one session: {identity_text!r}")
    return [int(pid) for pid in pids], int(sessions.pop())


# ---- The ledger

def last_heading(text):
    lines = [line for line in text.splitlines() if line.startswith("## ")]
    return lines[-1] if lines else ""


def claim_line(head, evidence, started):
    return (f"## KIT D25 IN USE ({KIT_ID}) — owner {OWNER}, branch {BRANCH}, head {head}, scope {SCOPE}; "
            f"evidence {evidence}; started {started}.")


def free_line(baseline, boot, summary, evidence, released):
    return (f"## {FREE} — {KIT_ID}; image={baseline['image_sha256']} kit_sw={baseline['kit_sw']} boot={boot} "
            f"{summary} hdmi=PASS restore=PASS; released {released}. Evidence {evidence}")


def incomplete_line(head, reason, evidence, released):
    reason = " ".join(str(reason).split())[:600]
    return (f"## KIT D25 RESTORE_INCOMPLETE ({KIT_ID}) — owner {OWNER}, branch {BRANCH}, head {head}: {reason}. "
            f"Claim kept; keep D25 out of dispatch. No reboot, reimage, serial or power action was attempted. "
            f"Evidence {evidence}; recorded {released}.")


class Session:
    def __init__(self, args):
        self.args = args
        self.dry = args.dry_run
        self.out = args.evidence
        self.package_id = args.package.stem
        self.commands = []            # every command, in order: (tag, text)
        self.logging = False          # the evidence directory is this session's
        self.claimed = False
        self.closed = False           # the final ledger line is written
        self.locks = []
        self.host = None              # the private host's Popen
        self.before = False           # baseline-before.json was captured
        self.launched = False
        self.load_attempted = False   # a load start was sent to the kit and not yet undone
        self.boot = ""
        self.results = {"head": args.head, "package_sha256": args.package_sha256, "launches": {}}
        self.notes = []

    # -- One way out for every command: tagged, bounded, and printed in a dry run.
    def note(self, tag, text):
        if tag.startswith("KIT") and FORBIDDEN.search(text):
            raise Abort(f"refusing a forbidden command: {text}")
        self.commands.append((tag, text))
        line = f"[{tag}] {text}"
        try:
            print(line, flush=True)
            if self.logging:
                with (self.out / "logs" / "commands.log").open("a") as log:
                    log.write(f"{now()} {line}\n")
        except (OSError, ValueError):
            pass                      # a closed terminal or a full disk: the session goes on to its end

    def run(self, tag, argv, *, timeout, dry="", shown=None, check=True, env=None, cwd=None, stdout=None):
        self.note(tag, shown or " ".join(shlex.quote(str(word)) for word in argv) + f"  (timeout {timeout}s)")
        if self.dry:
            return dry
        result = subprocess.run([str(word) for word in argv], text=True, capture_output=stdout is None,
                                stdout=stdout, stderr=subprocess.STDOUT if stdout else None,
                                timeout=timeout, env=env, cwd=cwd)
        if check and result.returncode:
            raise Abort(f"{tag} command failed rc={result.returncode}: {(result.stdout or '')[-300:]} "
                        f"{(result.stderr or '')[-300:]}")
        return result.stdout or ""

    def kit(self, command, *, timeout=30, dry="", check=True):
        shown = f"{KSSH} {KIT} {shlex.quote(command)}  (timeout {timeout}s)"
        return self.run("KIT", [KSSH, KIT, command], timeout=timeout, dry=dry, shown=shown, check=check)

    def api(self, path, data=None, *, timeout=45, dry=None):
        verb = "GET" if data is None else "POST " + json.dumps(data)
        self.note("KIT via private host", f"{verb} http://{API}{path}  (timeout {timeout}s)")
        if self.dry:
            return dry if dry is not None else {}
        return self.fog.req(path, data, timeout=timeout)

    def cli(self, *words, dry=None, tag="KIT via private host"):
        self.note(tag, f"{self.fogcast} --api http://{API} --json " + " ".join(shlex.quote(str(w)) for w in words)
                  + "  (timeout 300s)")
        if self.dry:
            return dry if dry is not None else {}
        rc, value, output = self.fog.cli(*map(str, words))
        if rc:
            raise Abort(f"fogcast {words[0]} failed: {output[:400]}")
        return value

    def sleep(self, seconds, why):
        self.note("WAIT", f"sleep {seconds:.0f}s: {why}")
        if not self.dry:
            time.sleep(seconds)

    def ledger(self, line):
        # The line first: nothing about reporting it may come between the session and its ledger.
        if not self.dry:
            with STATUS.open("a") as ledger:
                ledger.write("\n" + line + "\n")
                ledger.flush()
                os.fsync(ledger.fileno())
        self.note("LEDGER", f"append to {STATUS}: {line}")

    # -- 1. Preflight: nothing here reaches the kit or the ledger.
    def preflight(self):
        args = self.args
        self.note("LOCAL", f"verify {args.package} sha256 {args.package_sha256}, manifest revision {args.head}, "
                           "DE25 pc386 486SX, diagnostic ddrlat")
        self.note("LOCAL", f"verify baseline {BASELINE}, its card receipt, and restore tool {args.restore_tool}")
        self.note("LOCAL", f"require a fresh evidence directory {self.out}; tools ffmpeg tesseract sshpass go; "
                           f"{VIDEO}; port {API} free")
        if not re.fullmatch(r"[0-9a-f]{40}", args.head):
            raise Abort("the full 40-hex head is required")
        if not 1 <= args.windows <= MAX_WINDOWS:
            raise Abort(f"--windows must be 1..{MAX_WINDOWS}: the record slots come round at 256")
        sys.path.insert(0, str(SCRIPTS))
        import de25_pc386_smoke as smoke
        import de25_quake_benchmark as benchmark
        self.smoke, self.benchmark = smoke, benchmark
        self.decode = load_module(SCRIPTS / "de25_ddrlat_decode.py", "de25_ddrlat_decode")
        runner = CORE_RUNNER.read_text()
        self.snapshot_text, self.menu_text = snapshot_script(runner), menu_function(runner)
        if sha256(args.package) != args.package_sha256:
            raise Abort("the package's digest is not the one given")
        if not re.fullmatch(r"[0-9a-f]{64}", self.package_id):
            raise Abort("the package file is not named by its package ID")
        model, _ = smoke.package_contract(args.package, args.head, SLUG)
        import tarfile
        import tomllib
        with tarfile.open(args.package) as archive:
            manifest = tomllib.loads(archive.extractfile("manifest.toml").read().decode())
        if model != "486sx" or "ddrlat" not in manifest["core"]["name"] or manifest["core"]["id"] != CORE:
            raise Abort("the package is not the 486SX ddrlat diagnostic")
        self.results["build_id"] = manifest["build"]["id"]
        self.baseline = json.loads(BASELINE.read_text())
        if (self.baseline.get("kit_id"), self.baseline.get("serial"), self.baseline.get("target_id")) != (
                KIT_ID, SERIAL, TARGET_ID):
            raise Abort("the baseline record is not Kit D25's")
        self.restore = load_module(args.restore_tool, "de25_restore_tool")
        if "image_identity" in self.baseline:
            if not hasattr(self.restore, "card_receipt_image"):
                raise Abort(f"the baseline names a card receipt, which {args.restore_tool} cannot check: "
                            "use origin/main's scripts/de25_restore.py (--restore-tool)")
            if not self.restore.card_receipt_image(self.baseline):
                raise Abort("the baseline's card receipt is missing or is not the recorded one")
        for tool in ("ffmpeg", "tesseract", "sshpass", "go"):
            if not shutil.which(tool):
                raise Abort(f"required tool missing: {tool}")
        if self.dry:
            return
        for path in (Path(KSSH), Path(VIDEO), STATUS.parent, args.fogcast_source / "cmd/fogcast-api"):
            if not path.exists():
                raise Abort(f"missing: {path}")
        with socket.socket() as probe:
            if probe.connect_ex(("127.0.0.1", int(API.rsplit(":", 1)[1]))) == 0:
                raise Abort(f"something already listens on {API}")
        self.open_evidence()

    def open_evidence(self):
        if self.out.exists() and any(self.out.iterdir()):
            raise Abort(f"the evidence directory is not fresh: {self.out}")
        for name in ("logs", "out", "private-home/.config/fogcast", "private-home/.local/share", "private-home/bin"):
            (self.out / name).mkdir(parents=True)
        (self.out / "verdict").write_text("NOTSTARTED\n")
        self.logging = True

    def prepare(self):
        """The blank disk and the private host's programs, still without the kit."""
        self.disk = self.out / "blank.img"
        self.fogcast = self.out / "private-home/bin/fogcast"
        self.note("LOCAL", f"create blank disk {self.disk}: {DISK_BYTES} bytes ({CYLINDERS}/{HEADS}/{SECTORS})")
        self.disk_id = hashlib.sha256(bytes(DISK_BYTES)).hexdigest()
        if not self.dry:
            self.disk.write_bytes(bytes(DISK_BYTES))
        env = {**os.environ, "GOFLAGS": "-mod=readonly -buildvcs=false"}
        for program in ("fogcast-api", "fogcast"):
            with (open(os.devnull, "w") if self.dry else (self.out / "logs/private-host-build.log").open("a")) as log:
                self.run("LOCAL", ["go", "build", "-buildvcs=false", "-o", self.out / "private-home/bin" / program,
                                   "./cmd/" + program], timeout=900, env=env, cwd=self.args.fogcast_source, stdout=log)
        if not self.dry:
            from de25_conformance import Host
            self.fog = Host("http://" + API, str(self.fogcast), self.out / "out")

    # -- 2. The claim.
    def claim(self):
        self.note("LEDGER", f"flock -n {LOCKS[0]} and {LOCKS[1]} (held to the end); require the last '## ' line of "
                            f"{STATUS} to contain '{FREE}'")
        if not self.dry:
            for path in LOCKS:
                handle = path.open("a")
                try:
                    fcntl.flock(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)
                except OSError:
                    handle.close()
                    raise Abort(f"J8G lock busy: {path}") from None
                self.locks.append(handle)
            last = last_heading(STATUS.read_text())
            if FREE not in last:
                raise Abort(f"the J8G ledger is not FREE: {last[:200]}")
            if json.loads(BASELINE.read_text()) != self.baseline:
                raise Abort("the baseline record changed between the preflight and the claim")
        self.ledger(claim_line(self.args.head, self.out, now()))
        self.claimed = True

    # -- 3. Pre-state.
    def snapshot(self, name):
        path = self.out / "out" / name
        if not self.dry:
            (self.out / "snapshot.py").write_text(self.snapshot_text)
        self.run("KIT", [sys.executable, self.out / "snapshot.py", "http://" + API, KIT, path], timeout=150,
                 shown=f"python3 {self.out}/snapshot.py http://{API} {KIT} {path}  (hil-de25-core.sh's snapshot: "
                       "agent health, status and lease, boot_id, kernel, MAC and mounts over kssh; timeout 150s)")
        return {} if self.dry else json.loads(path.read_text())

    def menu(self, label):
        """MENU on HDMI, by the runner's own function. Reads the capture device only."""
        script = f"D={shlex.quote(str(self.out))}\n{self.menu_text}\ncapture_restored_menu\n"
        self.note("HDMI", f"bash: hil-de25-core.sh capture_restored_menu ({label}): ffmpeg -f v4l2 -i {VIDEO}, "
                          "tesseract, up to 12 tries  (timeout 480s)")
        if self.dry:
            return True
        with (self.out / "logs" / f"menu-{label}.log").open("w") as log:
            return subprocess.run(["bash", "-c", script], stdout=log, stderr=subprocess.STDOUT, timeout=480).returncode == 0

    def verify_restore(self, after_name, output):
        self.note("LOCAL", f"{self.args.restore_tool} verify() in this process: --baseline {BASELINE} --before "
                           f"{self.out}/out/baseline-before.json --after {self.out}/out/{after_name} > out/{output}")
        if self.dry:
            return True, ""
        result = self.restore.verify(self.baseline, json.loads((self.out / "out/baseline-before.json").read_text()),
                                     json.loads((self.out / "out" / after_name).read_text()))
        (self.out / "out" / output).write_text(json.dumps(result, indent=2, sort_keys=True) + "\n")
        failed = sorted(name for name, ok in result["checks"].items() if not ok)
        return result["passed"], ",".join(failed)

    def start_host(self):
        self.kit(f'test "$(cat /sys/class/net/eth0/address)" = {MAC}', timeout=20)
        # check=False: a failure's output must never reach an error text, which reaches the ledger.
        token = self.kit('grep "^token" /media/fat/fogcast/agent.toml | cut -d= -f2 | xargs', timeout=20,
                         dry="TOKEN", check=False).strip()
        config = self.out / "private-home/.config/fogcast/config.toml"
        self.note("LOCAL", f"write {config} (mode 0600): target de25 at http://{ADDRESS}:8182, target_id {TARGET_ID}, "
                           "the agent credential just read (never printed), remote_input enabled")
        home = self.out / "private-home"
        env = {**os.environ, "HOME": str(home), "XDG_CONFIG_HOME": str(home / ".config"),
               "XDG_DATA_HOME": str(home / ".local/share"), "FOGCAST_RECORDING_DIR": str(self.out / "out/recordings")}
        command = [str(home / "bin/fogcast-api"), "--config", str(config), "--listen", API, "--headless"]
        self.note("KIT via private host", " ".join(command) + "  (background; killed by PID at exit)")
        if self.dry:
            return
        if not re.fullmatch(r"[A-Za-z0-9._~-]{32,256}", token):
            raise Abort("could not read a valid J8G API credential")
        config.write_text('selected_target = "de25"\nrequest_timeout_seconds = 5\nupload_timeout_seconds = 60\n\n'
                          f'[[targets]]\nname = "de25"\nenabled = true\naddress = "http://{ADDRESS}:8182"\n'
                          f'target_id = "{TARGET_ID}"\nagent = "{token}"\n\n[remote_input]\nenabled = true\n')
        config.chmod(0o600)
        del token
        (self.out / "out/recordings").mkdir()
        log = (self.out / "logs/private-host.log").open("w")
        self.host = subprocess.Popen(command, env=env, stdout=log, stderr=subprocess.STDOUT)
        deadline = time.monotonic() + 60
        while time.monotonic() < deadline:
            try:
                health = self.fog.req("/api/v1/health", timeout=5) if self.host.poll() is None else {"error": "exited"}
            except (OSError, ValueError):
                health = {"error": "not listening"}
            if not health.get("error"):
                (self.out / "out/host-health-before.json").write_text(json.dumps(health, indent=2) + "\n")
                return
            time.sleep(1)
        raise Abort("the private D25 host did not become ready")

    def prestate(self):
        state = self.snapshot("baseline-before.json")
        self.before = True
        self.boot = state.get("boot_id", "BOOT")
        if not self.menu("before"):
            raise Abort("MENU was not on HDMI before the run")
        passed, failed = self.verify_restore("baseline-before.json", "restore-precheck.json")
        if not passed:
            raise Abort(f"the kit is not at its baseline before the run ({failed}); nothing was launched")

    # -- 4. Import and compatibility. No bundle is installed, whatever the answer.
    def admit(self):
        installed = self.cli("core-install", self.args.package, dry={"package_id": self.package_id})
        if installed.get("package_id") != self.package_id:
            raise Abort("the imported package ID differs")
        check = self.cli("core-check", self.package_id, dry={"state": "compatible", "target_id": TARGET_ID})
        if not self.dry:
            (self.out / "out/compatibility.json").write_text(json.dumps(check, indent=2, sort_keys=True) + "\n")
        self.results["compatibility"] = check.get("state")
        if check.get("state") != "compatible" or check.get("target_id") != TARGET_ID:
            raise Abort(f"the kit's active bundle refuses the package (state {check.get('state')}); no bundle "
                        "was installed and nothing was launched")
        disk = self.cli("core-hard-disk-install", self.disk, dry={"media_id": self.disk_id})
        if disk.get("media_id") != self.disk_id:
            raise Abort("the imported blank disk differs from the image written")

    # -- 5. A launch: its own entry, N windows, Stop, the delta read and decoded.
    def entry(self, phase):
        entry = self.cli("core-entry", f"D25 ddrlat {phase} {self.args.head[:12]}", self.package_id, "hard-disk",
                         self.disk_id, dry={"game_id": f"GAME-{phase}"})
        game = entry["game_id"]
        self.cli("core-disk-geometry", game, self.package_id, self.disk_id, f"{CYLINDERS}/{HEADS}/{SECTORS}")
        return game

    def stop(self):
        """As de25_pc386_smoke.Smoke.stop: Stop, then idle within 90 s."""
        reply = self.api("/api/v1/session/stop", {"target": TARGET}, timeout=90)
        deadline = time.monotonic() + 90
        while True:
            live = self.api("/api/v1/session", dry={"state": "idle"})
            if live.get("error") or reply.get("error"):
                raise Abort(f"the probe failed to stop: {reply} {live}")
            if live.get("state") == "idle":
                self.launched = False
                return
            if time.monotonic() >= deadline:
                raise Abort(f"the session did not go idle: {live}")
            time.sleep(0.5)

    def start_load(self):
        self.load_attempted = True    # from here the exit path stops the load, whatever this returns
        pids_text = self.kit(load_start_command(), timeout=40, dry="PID1 PID2 PID3")
        if self.dry:
            self.kit(load_identify_command(["PID1", "PID2", "PID3"]), timeout=20)
            return
        pids = [word for word in pids_text.split() if word.isdecimal()]
        pids, session = parse_load(pids_text, self.kit(load_identify_command(pids), timeout=20))
        self.keep("out/load-processes.json", json.dumps({"pids": pids, "session": session, "started": now()}) + "\n")

    def stop_load(self):
        """The PIDs the kit recorded, and no others; LOAD_DIR gone is the proof."""
        if not self.load_attempted:
            return
        self.kit(load_stop_command(), timeout=40)
        self.load_attempted = False

    def launch(self, phase, loaded):
        game = self.entry(phase)
        record = {"game_id": game, "loaded": loaded}
        self.results["launches"][phase] = record
        self.launched = True
        response = self.api("/api/v1/session/launch", {"game_id": game, "target": TARGET}, timeout=180,
                            dry={"state": "active"})
        if response.get("state") != "active":
            raise Abort(f"launch failed: {response}")
        live = self.api("/api/v1/session", dry={"state": "active", "game_id": game, "target_id": TARGET_ID,
                                                "core_package": {"package_id": self.package_id, "generation": 1}})
        core = live.get("core_package") or {}
        if (live.get("state"), live.get("game_id"), live.get("target_id"), core.get("package_id")) != (
                "active", game, TARGET_ID, self.package_id):
            raise Abort(f"the session is not the requested probe: {live}")
        released = time.monotonic()   # the probe's clock count starts within a second or two of this
        record.update(launched=now(), generation=core.get("generation"))
        seconds = self.args.windows * (WINDOW_SECONDS + RECORD_SECONDS) + 8
        window = [0.0, None]          # seconds after the launch in which a window counts for this phase
        if loaded:
            self.start_load()
            record["load_started"] = now()
            window[0] = time.monotonic() - released + LOAD_SETTLE
            seconds += LOAD_SETTLE
        self.sleep(seconds, f"{self.args.windows} windows of the probe, {phase}")
        live = self.api("/api/v1/session", dry={"state": "active", "game_id": game})
        record["state_before_stop"] = live.get("state")
        window[1] = time.monotonic() - released
        if loaded:
            self.stop_load()
            record["load_stopped"] = now()
        if live.get("state") != "active" or live.get("game_id") != game:
            raise Abort(f"the probe's session ended by itself: {live}")
        self.stop()
        record.update(stopped=now(), counted_seconds=window)
        self.readout(phase, game, record, window)

    def readout(self, phase, game, record, window):
        saved = self.out / "out" / f"ddrlat-{phase}-disk.img"
        self.note("KIT", f"{KSSH} {KIT} 'cat /media/fat/fogcast/core-data/media/<sha256 of fes-media-data-v1, {CORE}, "
                         f"{game}, 0, {self.disk_id[:12]}...>/record.bin' and each chunk-<sha256> it names  "
                         "(de25_quake_benchmark.saved_disk; 25s a file, retried for 30s)")
        self.note("LOCAL", f"python3 scripts/de25_ddrlat_decode.py {saved} --output {self.out}/out/ddrlat-{phase}.json")
        if self.dry:
            return
        deadline = time.monotonic() + 30
        while True:
            try:
                record["delta_sha256"] = self.benchmark.saved_disk(self.disk, self.disk_id, CORE, game, saved)
                break
            except (subprocess.SubprocessError, ValueError) as error:
                if time.monotonic() >= deadline:
                    record["error"] = f"saved disk unreadable: {error}"
                    self.notes.append(f"{phase}: no saved disk")
                    return
                time.sleep(0.25)
        decoded = [self.decode.summary(item) for item in self.decode.records([saved])]
        for item in decoded:
            item["faults"] = self.decode.faults(item)
            # By the record's own clock, good to a second or two: wholly inside the phase's seconds.
            began = item["start_clock"] / item["clock_hz"]
            item["counted"] = window[0] <= began and began + item["run_seconds"] <= window[1]
        (self.out / "out" / f"ddrlat-{phase}.json").write_text(
            json.dumps({"format": "fes-ddrlat-v1", "records": decoded}, indent=1, sort_keys=True) + "\n")
        counted = [item for item in decoded if item["counted"]]
        record.update(records=len(decoded), counted=len(counted), faults=sum(bool(item["faults"]) for item in counted),
                      refused=max((item["records_refused"] for item in decoded), default=0))
        if len(counted) < self.args.windows:
            self.notes.append(f"{phase}: measurement short, {len(counted)} of {self.args.windows} windows")

    def measure(self):
        self.launch("idle", False)
        if not self.args.idle_only:
            self.launch("loaded", True)

    # -- 7. Whatever happened: the load gone, Stop, the restore check, one final ledger line.
    def finish(self, failure):
        problems = [failure] if failure else []

        def attempt(what, action):
            try:
                return action()
            except BaseException as error:       # the ledger line must still be written
                problems.append(f"{what}: {error}")
                return None

        if self.load_attempted:
            attempt("stopping the HPS load", self.stop_load)
        restored = False
        if self.before:
            if self.host is not None or self.dry:
                attempt("final Stop", self.final_stop)
            if attempt("HPS load gone", lambda: self.kit(load_gone_command(), timeout=20)) is None:
                problems.append(f"{LOAD_DIR} is still on the kit or could not be checked")
            attempt("post-state snapshot", lambda: self.snapshot("baseline-after.json"))
            verdict = attempt("restore verification",
                              lambda: self.verify_restore("baseline-after.json", "restore-verification.json"))
            if verdict and not verdict[0]:
                problems.append("scripts/de25_restore.py failed: " + verdict[1])
            elif verdict and attempt("restored MENU", lambda: self.menu("after")):
                restored = not problems or problems == [failure]
            elif verdict:
                problems.append("MENU not verified on HDMI after Stop")
        elif self.claimed:
            problems.append("no pre-state snapshot was captured, so the restore cannot be verified")
        if self.host is not None:
            self.note("LOCAL", f"kill private host PID {self.host.pid}")
            self.host.terminate()
            try:
                self.host.wait(timeout=15)
            except subprocess.TimeoutExpired:
                self.host.kill()
        if not self.claimed:
            return 3
        measured = all(self.results["launches"].get(phase, {}).get("counted", 0) >= self.args.windows
                       and not self.results["launches"][phase].get("faults")
                       for phase in (("idle",) if self.args.idle_only else ("idle", "loaded")))
        measured = (measured or self.dry) and not failure
        self.results.update(restored=restored, measured=measured, problems=problems, notes=self.notes)
        self.keep("out/result.json", json.dumps(self.results, indent=2, sort_keys=True, default=str) + "\n")
        if restored and not [p for p in problems if p != failure]:
            summary = (f"head={self.args.head} package={self.args.package.name} sha256={self.args.package_sha256} "
                       f"ddrlat={'PASS' if measured else 'FAIL'}"
                       + (f" ({' '.join(str(failure).split())[:200]})" if failure else ""))
            self.ledger(free_line(self.baseline, self.boot, summary, self.out, now()))
            self.closed = True
            code = 0 if measured else 1
        else:
            self.ledger(incomplete_line(self.args.head, "; ".join(map(str, problems)) or "restore not verified",
                                        self.out, now()))
            self.closed = True
            code = 1
        self.keep("verdict", ("PASS" if code == 0 else "FAIL") + "\n")
        return code

    def final_stop(self):
        """Stop again, which is idempotent, and wait for idle as stop() does."""
        self.api("/api/v1/session/stop", {"target": TARGET}, timeout=30)
        deadline = time.monotonic() + 90
        while not self.dry:
            if self.api("/api/v1/session").get("state") == "idle":
                return
            if time.monotonic() >= deadline:
                raise Abort("the session did not go idle after the final Stop")
            time.sleep(1)
        self.sleep(2, "after Stop")

    def keep(self, name, text):
        """An evidence file of the closing steps: its failure must not cost the ledger its line."""
        if self.dry:
            return
        try:
            (self.out / name).write_text(text)
        except OSError as error:
            self.note("LOCAL", f"could not write {name}: {error}")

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
                    self.ledger(incomplete_line(self.args.head, f"the runner failed while closing: {error!r}; "
                                                f"earlier: {failure}", self.out, now()))
                code = 1
            finally:
                for handle in self.locks:
                    handle.close()
        if failure:
            try:
                print("de25-ddrlat:", failure, file=sys.stderr)
            except (OSError, ValueError):
                pass
        return code


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--package", type=Path, required=True, help="the ddrlat .fcore, named by its package ID")
    parser.add_argument("--package-sha256", required=True)
    parser.add_argument("--head", required=True, help="the 40-hex revision the package was built from")
    parser.add_argument("--evidence", type=Path, required=True, help="a fresh directory for this session")
    parser.add_argument("--windows", type=int, default=40, help="windows a launch (default 40)")
    parser.add_argument("--restore-tool", type=Path, default=SCRIPTS / "de25_restore.py",
                        help="scripts/de25_restore.py; origin/main's while the baseline names a card receipt")
    parser.add_argument("--fogcast-source", type=Path, default=REPOSITORY / "sources/FogCast",
                        help="the FogCast tree the private host is built from")
    parser.add_argument("--idle-only", action="store_true",
                        help="one launch with the HPS idle; start no load on the kit")
    parser.add_argument("--dry-run", action="store_true", help="print every command and ledger line; touch nothing")
    args = parser.parse_args(argv)
    args.evidence = args.evidence.resolve()

    def interrupt(number, _frame):
        raise Interrupted(signal.Signals(number).name)
    for number in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
        signal.signal(number, interrupt)
    return Session(args).execute()


if __name__ == "__main__":
    sys.exit(main())
