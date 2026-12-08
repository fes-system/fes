"""scripts/powerboat/de25-ddrlat-run.py without a kit: its ledger discipline, its commands and its load."""
import contextlib
import fcntl
import hashlib
import importlib.util
import io
import json
from pathlib import Path
import struct
import subprocess
import sys
import tempfile
import time
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "scripts"))
import de25_quake_benchmark as benchmark  # noqa: E402

SPEC = importlib.util.spec_from_file_location("de25_ddrlat_run", ROOT / "scripts/powerboat/de25-ddrlat-run.py")
run = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(run)

HEAD = "2" * 40
FREE_LINE = "## KIT D25 FREE (baseline verified) — de25-j8g; image=i kit_sw=k boot=b restore=PASS; released t. Evidence e"
BASELINE = {"kit_id": "de25-j8g", "serial": "TRWU8J8G", "target_id": run.TARGET_ID, "image_sha256": "i" * 64,
            "kit_sw": "k" * 64, "boot_id": "boot", "baseline_state_sha256": "s" * 64, "schema": 1}


class Fixture(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.status = self.tmp / "STATUS.md"
        self.status.write_text("# J8G\n\n" + FREE_LINE + "\n")
        locks = (self.tmp / "a.lock", self.tmp / "b.lock")
        for name, value in (("STATUS", self.status), ("LOCKS", locks)):
            self.enterContext(mock.patch.object(run, name, value))

    def session(self, **stubs):
        args = mock.Mock(dry_run=False, evidence=self.tmp / "evidence", head=HEAD, windows=2,
                         package=Path("/x/" + "a" * 64 + ".fcore"), package_sha256="p" * 64)
        session = run.Session(args)
        session.baseline = BASELINE
        session.calls = []

        def stage(name, effect=None):
            def call(*a, **k):
                session.calls.append(name)
                if isinstance(effect, BaseException):
                    raise effect
                return effect(*a, **k) if callable(effect) else effect
            return call

        def prestate():
            session.before, session.boot = True, "boot"
        defaults = {"preflight": None, "prepare": None, "start_host": None, "prestate": prestate, "admit": None,
                    "measure": None, "snapshot": {}, "verify_restore": (True, ""), "menu": True, "api": {},
                    "sleep": None, "stop_load": None}
        for name, effect in {**defaults, **stubs}.items():
            setattr(session, name, stage(name, effect))
        return session

    def execute(self, session):
        with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()), \
                mock.patch.object(run.signal, "signal"):
            return session.execute()

    def headings(self):
        return [line for line in self.status.read_text().splitlines() if line.startswith("## ")]


class Ledger(Fixture):
    def test_a_ledger_that_is_not_free_is_refused_and_left_alone(self):
        self.status.write_text("## KIT D25 IN USE (de25-j8g) — owner someone\n")
        before = self.status.read_bytes()
        session = self.session()
        self.assertEqual(self.execute(session), 3)
        self.assertEqual(self.status.read_bytes(), before)
        self.assertNotIn("start_host", session.calls)

    def test_a_busy_lock_is_refused_and_the_ledger_left_alone(self):
        before = self.status.read_bytes()
        with run.LOCKS[1].open("a") as held:
            fcntl.flock(held, fcntl.LOCK_EX)
            session = self.session()
            self.assertEqual(self.execute(session), 3)
        self.assertEqual(self.status.read_bytes(), before)
        self.assertNotIn("start_host", session.calls)

    def test_a_clean_session_claims_then_frees(self):
        def measure():
            session.results["launches"] = {phase: {"records": 2, "faults": 0} for phase in ("idle", "loaded")}
        session = self.session(measure=measure)
        self.assertEqual(self.execute(session), 0)
        claim, free = self.headings()[-2:]
        self.assertIn("KIT D25 IN USE (de25-j8g) — owner Claude pcp5 session, branch claude/de25-p0-latency-probe, "
                      "head " + HEAD, claim)
        self.assertIn("evidence " + str(self.tmp / "evidence"), claim)
        self.assertIn(run.FREE, free)
        self.assertIn(f"image={'i' * 64} kit_sw={'k' * 64} boot=boot", free)
        self.assertIn("ddrlat=PASS hdmi=PASS restore=PASS", free)
        self.assertEqual(run.last_heading(self.status.read_text()), free)

    def test_a_refused_package_installs_nothing_and_still_restores(self):
        session = self.session(admit=run.Abort("the kit's active bundle refuses the package"))
        self.assertEqual(self.execute(session), 1)
        self.assertNotIn("measure", session.calls)
        self.assertEqual(session.calls[-3:], ["snapshot", "verify_restore", "menu"])
        self.assertIn(run.FREE, self.headings()[-1])
        self.assertIn("ddrlat=FAIL", self.headings()[-1])
        self.assertIn("refuses the package", self.headings()[-1])

    def test_a_failure_mid_run_stops_the_load_and_a_failed_restore_keeps_the_claim(self):
        def measure():
            session.load = ([11, 12, 13], 10)
            raise RuntimeError("launch broke")
        session = self.session(measure=measure, verify_restore=(False, "after_runtime_idle"))
        self.assertEqual(self.execute(session), 1)
        self.assertLess(session.calls.index("stop_load"), session.calls.index("snapshot"))
        self.assertNotIn("menu", session.calls)
        last = self.headings()[-1]
        self.assertIn("KIT D25 RESTORE_INCOMPLETE", last)
        self.assertIn("after_runtime_idle", last)
        self.assertIn("launch broke", last)
        self.assertEqual(sum("IN USE" in line for line in self.headings()), 1)
        self.assertEqual(len(self.headings()), 3)

    def test_an_interrupt_and_a_missing_menu_end_in_one_honest_line(self):
        session = self.session(measure=run.Interrupted("SIGTERM"), menu=False)
        self.assertEqual(self.execute(session), 1)
        self.assertIn("RESTORE_INCOMPLETE", self.headings()[-1])
        self.assertIn("MENU not verified", self.headings()[-1])
        session = self.session(start_host=run.Abort("network MAC identity check failed"))
        self.status.write_text(self.status.read_text() + "\n" + FREE_LINE + "\n")
        self.assertEqual(self.execute(session), 1)
        self.assertIn("no pre-state snapshot", self.headings()[-1])

    def test_a_forbidden_kit_command_is_refused(self):
        session = self.session()
        for command in ("reboot", "echo b > /proc/sysrq-trigger", "fes-software --action activate",
                        "dd if=/dev/zero of=/dev/mmcblk0"):
            with self.assertRaises(run.Abort), contextlib.redirect_stdout(io.StringIO()):
                session.note("KIT", command)


class DryRun(Fixture):
    def test_it_prints_the_whole_session_and_touches_nothing(self):
        package = self.tmp / ("a" * 64 + ".fcore")
        package.write_bytes(b"x")
        before = self.status.read_bytes()
        args = mock.Mock(dry_run=True, evidence=self.tmp / "evidence", head=HEAD, windows=40, package=package,
                         package_sha256="p" * 64, restore_tool=ROOT / "scripts/de25_restore.py",
                         fogcast_source=ROOT / "sources/FogCast")
        session = run.Session(args)

        def preflight():
            # The package and baseline checks need the real files; everything after them is the dry run's own.
            session.baseline = BASELINE
            runner = run.CORE_RUNNER.read_text()
            session.snapshot_text, session.menu_text = run.snapshot_script(runner), run.menu_function(runner)
        session.preflight = preflight
        with mock.patch.object(run.subprocess, "run", side_effect=AssertionError("a dry run ran a command")), \
                mock.patch.object(run.subprocess, "Popen", side_effect=AssertionError("a dry run started a process")):
            self.assertEqual(self.execute(session), 0)
        self.assertEqual(self.status.read_bytes(), before)
        self.assertFalse((self.tmp / "evidence").exists())
        self.assertFalse(any(lock.exists() for lock in run.LOCKS))
        tags = [tag for tag, _ in session.commands]
        text = [line for _, line in session.commands]
        first_kit = next(n for n, tag in enumerate(tags) if tag.startswith("KIT"))
        claim = next(n for n, line in enumerate(text) if "KIT D25 IN USE" in line)
        self.assertLess(claim, first_kit)
        self.assertEqual(tags[-1], "LEDGER")
        self.assertIn(run.FREE, text[-1])
        self.assertEqual(sum("KIT D25" in line and tag == "LEDGER" and "append" in line
                             for tag, line in session.commands), 2)
        kit = [line for tag, line in session.commands if tag.startswith("KIT")]
        self.assertFalse([line for line in kit if run.FORBIDDEN.search(line)])
        self.assertFalse([line for line in kit if "install" in line and "core-install" not in line
                          and "core-hard-disk-install" not in line])
        self.assertTrue(all("timeout" in line or "background" in line or "25s a file" in line for line in kit))
        launches = [n for n, line in enumerate(text) if "/api/v1/session/launch" in line]
        load = next(n for n, line in enumerate(text) if "setsid" in line)
        kill = next(n for n, line in enumerate(text) if "kill $p" in line)
        readouts = [n for n, line in enumerate(text) if "record.bin" in line]
        self.assertEqual(len(launches), 2)
        self.assertLess(readouts[0], launches[1])          # the idle records are read before the second launch
        self.assertLess(launches[1], load)
        self.assertLess(load, kill)
        self.assertLess(kill, readouts[1])


class Borrowed(unittest.TestCase):
    def test_the_core_runner_still_has_the_snapshot_and_the_menu_check(self):
        text = run.CORE_RUNNER.read_text()
        snapshot = run.snapshot_script(text)
        self.assertIn("boot_id=", snapshot)
        self.assertIn("/v1/kit/lease", snapshot)
        menu = run.menu_function(text)
        self.assertTrue(menu.startswith("capture_restored_menu(){\n") and menu.endswith("}\n"))
        self.assertEqual(subprocess.run(["bash", "-n", "-c", menu]).returncode, 0)
        with self.assertRaises(run.Abort):
            run.snapshot_script(text.replace("snapshot.py", "other.py"))

    def test_the_restore_tool_must_know_a_card_receipt(self):
        tool = run.load_module(ROOT / "scripts/de25_restore.py", "restore_under_test")
        session = run.Session(mock.Mock(dry_run=True, evidence=Path("/nonexistent"), head=HEAD, windows=40,
                                        package=Path("/x/" + "a" * 64 + ".fcore"), package_sha256="p"))
        self.assertTrue(hasattr(tool, "verify"))
        self.assertEqual(session.commands, [])


class Load(unittest.TestCase):
    def test_the_load_starts_in_its_own_session_and_only_its_pids_are_killed(self):
        with tempfile.TemporaryDirectory() as tmp, mock.patch.object(run, "LOAD_DIR", tmp + "/load"):
            bystander = subprocess.Popen(["sleep", "30"])
            try:
                pids_text = subprocess.run(["sh", "-c", run.load_start_command()], capture_output=True, text=True,
                                           timeout=30, check=True).stdout
                identity = subprocess.run(["sh", "-c", run.load_identify_command(pids_text.split())],
                                          capture_output=True, text=True, timeout=10, check=True).stdout
                pids, session = run.parse_load(pids_text, identity)
                self.assertNotEqual(session, int(Path("/proc/self/stat").read_text().rsplit(") ", 1)[1].split()[3]))
                self.assertTrue(all(Path(f"/proc/{pid}").exists() for pid in pids))
                stopped = subprocess.run(["sh", "-c", run.load_stop_command(pids, session)], capture_output=True,
                                         text=True, timeout=30)
                self.assertEqual(stopped.returncode, 0, stopped.stdout + stopped.stderr)
                time.sleep(0.2)
                for pid in pids:
                    stat = Path(f"/proc/{pid}/stat")
                    self.assertFalse(stat.exists() and stat.read_text().rsplit(") ", 1)[1][0] != "Z")
                self.assertIsNone(bystander.poll())
                self.assertFalse(Path(tmp, "load").exists())
            finally:
                bystander.kill()
                bystander.wait()

    def test_a_load_that_is_not_the_one_started_is_refused(self):
        with self.assertRaises(run.Abort):
            run.parse_load("11 12", "")
        with self.assertRaises(run.Abort):
            run.parse_load("11 12 13", "11 dd 10\n12 dd 10\n13 sh 9\n")
        with self.assertRaises(run.Abort):
            run.parse_load("11 12 13", "11 dd 10\n12 dropbear 10\n13 sh 10\n")
        self.assertEqual(run.parse_load("11 12 13\n", "11 dd 10\n12 dd 10\n13 sh 10\n"), ([11, 12, 13], 10))


class SavedDisk(unittest.TestCase):
    def test_the_delta_is_applied_to_a_copy_and_a_damaged_one_refused(self):
        with tempfile.TemporaryDirectory() as tmp:
            image = Path(tmp) / "blank.img"
            image.write_bytes(bytes(run.DISK_BYTES))
            base = hashlib.sha256(bytes(run.DISK_BYTES)).hexdigest()
            chunk = bytes(range(256)) * 256
            body = (b"FESDELT1" + bytes.fromhex(benchmark.digest(b"fes.pc386") + benchmark.digest(b"game") + base)
                    + struct.pack("<4H3I", 0, 1, 0, 18, run.DISK_BYTES, 65536, 1) + b"fes.ata-disk.delta"
                    + struct.pack("<I32s", 16, hashlib.sha256(chunk).digest()))
            files = {"record.bin": body + hashlib.sha256(body).digest(),
                     "chunk-" + hashlib.sha256(chunk).hexdigest(): chunk}
            saved = Path(tmp) / "saved.img"
            delta = benchmark.saved_disk(image, base, "fes.pc386", "game", saved, files.__getitem__)
            self.assertEqual(delta, benchmark.digest(files["record.bin"]))
            data = saved.read_bytes()
            self.assertEqual(data[16 * 65536:17 * 65536], chunk)     # LBA 2048, where the probe's records start
            self.assertEqual(data[:16 * 65536], bytes(16 * 65536))
            self.assertEqual(image.read_bytes(), bytes(run.DISK_BYTES))
            with self.assertRaises(ValueError):
                benchmark.saved_disk(image, base, "fes.pc386", "other", saved, files.__getitem__)
            files["chunk-" + hashlib.sha256(chunk).hexdigest()] = chunk[:-1] + b"\0"
            with self.assertRaises(ValueError):
                benchmark.saved_disk(image, base, "fes.pc386", "game", saved, files.__getitem__)


if __name__ == "__main__":
    unittest.main()
