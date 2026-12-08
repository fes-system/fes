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
        (self.tmp / "baseline.json").write_text(json.dumps(BASELINE))
        for name, value in (("STATUS", self.status), ("LOCKS", locks), ("BASELINE", self.tmp / "baseline.json")):
            self.enterContext(mock.patch.object(run, name, value))

    def session(self, **stubs):
        args = mock.Mock(idle_only=False, dry_run=False, evidence=self.tmp / "evidence", head=HEAD, windows=2,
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
                    "sleep": None, "stop_load": None, "kit": ""}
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
            session.results["launches"] = {phase: {"counted": 2, "faults": 0} for phase in ("idle", "loaded")}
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
            session.load_attempted = True
            raise TypeError("launch broke")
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

    def test_a_dead_terminal_does_not_cost_the_ledger_its_line(self):
        class Gone(io.StringIO):
            def write(self, _text):
                raise BrokenPipeError("terminal gone")
        session = self.session()
        with contextlib.redirect_stdout(Gone()), contextlib.redirect_stderr(Gone()), \
                mock.patch.object(run.signal, "signal"):
            self.assertEqual(session.execute(), 1)       # nothing was measured, but the kit is released
        self.assertIn("KIT D25 IN USE", self.headings()[-2])
        self.assertIn(run.FREE, self.headings()[-1])

    def test_a_runner_that_breaks_while_closing_still_closes_the_ledger(self):
        session = self.session()
        session.finish = mock.Mock(side_effect=AttributeError("broken"))
        session.finish.__name__ = "finish"
        real_claim = run.Session.claim.__get__(session)
        self.assertEqual(self.execute(session), 1)
        self.assertIn("RESTORE_INCOMPLETE", self.headings()[-1])
        self.assertIn("failed while closing", self.headings()[-1])
        self.assertTrue(callable(real_claim))

    def test_a_load_left_on_the_kit_keeps_the_claim(self):
        session = self.session()
        session.host = None
        session.kit = mock.Mock(side_effect=run.Abort("KIT command failed rc=1"))
        self.assertEqual(self.execute(session), 1)
        self.assertIn("RESTORE_INCOMPLETE", self.headings()[-1])
        self.assertIn(run.LOAD_DIR, self.headings()[-1])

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
        args = mock.Mock(idle_only=False, dry_run=True, evidence=self.tmp / "evidence", head=HEAD, windows=40, package=package,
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


class Whole(Fixture):
    """Every real branch once, with the kit, the private host and the clock faked."""

    def records(self, seconds):
        decode = run.load_module(ROOT / "scripts/de25_ddrlat_decode.py", "decode_for_records")
        chunk = bytearray(65536)
        for number, began in enumerate(seconds):
            record = bytearray(decode.RECORD_BYTES)
            decode.HEADER.pack_into(record, 0, decode.MAGIC, 1, 16, 6, 256, number, number % 3, 1, 1,
                                    int(began * 9.4e9 / 78), 1 << 27, 1 << 27, 39, 47000, 0, 0, 0, 0, 0,
                                    2048 + 16 * number, 5, 0x100000, 0x1000000, 0)
            struct.pack_into("<I", record, len(record) - 4, run.hashlib.sha256(b"").digest()[0] * 0
                             + __import__("zlib").crc32(bytes(record[:-4])))
            chunk[8192 * number:8192 * (number + 1)] = record
        return bytes(chunk)

    def test_two_launches_are_measured_and_the_kit_released(self):
        clock = [1000.0]
        base = hashlib.sha256(bytes(run.DISK_BYTES)).hexdigest()
        state = {"session": {"state": "idle"}, "games": [], "kit": [], "deltas": {}}
        package = "a" * 64

        def delta(game, seconds):
            chunk = self.records(seconds)
            body = (b"FESDELT1" + bytes.fromhex(benchmark.digest(b"fes.pc386") + benchmark.digest(game.encode()) + base)
                    + struct.pack("<4H3I", 0, 1, 0, 18, run.DISK_BYTES, 65536, 1) + b"fes.ata-disk.delta"
                    + struct.pack("<I32s", 16, hashlib.sha256(chunk).digest()))
            namespace = benchmark.digest("\0".join(("fes-media-data-v1", "fes.pc386", game, "0", base)).encode())
            state["deltas"][namespace] = {"record.bin": body + hashlib.sha256(body).digest(),
                                          "chunk-" + hashlib.sha256(chunk).hexdigest(): chunk}

        class Host:
            def __init__(self, *_):
                pass

            def req(self, path, data=None, timeout=45):
                if path == "/api/v1/session/launch":
                    state["session"] = {"state": "active", "game_id": data["game_id"], "target_id": run.TARGET_ID,
                                        "core_package": {"package_id": package, "generation": len(state["games"])}}
                    return {"state": "active"}
                if path == "/api/v1/session/stop":
                    state["session"] = {"state": "idle"}
                    return {}
                return dict(state["session"]) if path == "/api/v1/session" else {"ok": True}

            def cli(self, *words):
                if words[0] == "core-entry":
                    state["games"].append(f"game{len(state['games'])}")
                    # idle: windows at 1 s and 3 s; loaded: two before the load settles, two after
                    delta(state["games"][-1], (1, 3) if len(state["games"]) == 1 else (1, 3, 17, 19))
                    return 0, {"game_id": state["games"][-1]}, ""
                reply = {"core-install": {"package_id": package}, "core-hard-disk-install": {"media_id": base},
                         "core-check": {"state": "compatible", "target_id": run.TARGET_ID}}
                return 0, reply.get(words[0], {}), ""

        def fake_run(argv, **_):
            argv = [str(word) for word in argv]
            out = ""
            if argv[0] == "go":
                Path(argv[argv.index("-o") + 1]).write_text("")
            elif argv[0] == run.KSSH:
                state["kit"].append(argv[2])
                if "agent.toml" in argv[2]:
                    out = "t" * 40 + "\n"
                elif "setsid" in argv[2]:
                    out = "101 102 103\n"
                elif argv[2].startswith("for p in 101"):
                    out = "101 dd 100\n102 dd 100\n103 sh 100\n"
            elif argv[1].endswith("snapshot.py"):
                Path(argv[4]).write_text(json.dumps({"boot_id": "boot"}))
            return subprocess.CompletedProcess(argv, 0, out, "")

        def fake_output(argv, **_):
            namespace, name = argv[2].removeprefix("cat ").rsplit("/", 2)[1:]
            return state["deltas"][namespace][name]

        args = mock.Mock(idle_only=False, dry_run=False, evidence=self.tmp / "evidence", head=HEAD, windows=2,
                         package=Path("/x/" + package + ".fcore"), package_sha256="p" * 64, restore_tool="tool",
                         fogcast_source=ROOT / "sources/FogCast")
        session = run.Session(args)

        def preflight():
            import de25_pc386_smoke
            session.smoke, session.benchmark = de25_pc386_smoke, benchmark
            session.decode = run.load_module(ROOT / "scripts/de25_ddrlat_decode.py", "decode_under_test")
            runner = run.CORE_RUNNER.read_text()
            session.snapshot_text, session.menu_text = run.snapshot_script(runner), run.menu_function(runner)
            session.baseline = BASELINE
            session.restore = mock.Mock(verify=lambda *_: {"passed": True, "checks": {"after_runtime_idle": True}})
            session.open_evidence()
        session.preflight = preflight
        baseline = self.tmp / "baseline.json"
        baseline.write_text(json.dumps(BASELINE))
        popen = mock.Mock(pid=4242, poll=lambda: None)
        fake_time = mock.Mock(monotonic=lambda: clock[0], sleep=lambda seconds: clock.__setitem__(0, clock[0] + seconds))
        with mock.patch.object(run, "BASELINE", baseline), mock.patch.object(run, "time", fake_time), \
                mock.patch.object(run.subprocess, "run", side_effect=fake_run), \
                mock.patch.object(run.subprocess, "check_output", side_effect=fake_output), \
                mock.patch.object(run.subprocess, "Popen", return_value=popen), \
                mock.patch("de25_conformance.Host", Host):
            code = self.execute(session)
        result = json.loads((self.tmp / "evidence/out/result.json").read_text())
        self.assertEqual((code, result["problems"], result["notes"]), (0, [], []), result)
        self.assertEqual(result["launches"]["idle"]["counted"], 2)
        self.assertEqual((result["launches"]["loaded"]["records"], result["launches"]["loaded"]["counted"]), (4, 2))
        loaded = json.loads((self.tmp / "evidence/out/ddrlat-loaded.json").read_text())["records"]
        self.assertEqual([item["counted"] for item in loaded], [False, False, True, True])
        self.assertIn(run.FREE, self.headings()[-1])
        self.assertIn("boot=boot", self.headings()[-1])
        self.assertIn("ddrlat=PASS", self.headings()[-1])
        self.assertEqual((self.tmp / "evidence/verdict").read_text(), "PASS\n")
        config = self.tmp / "evidence/private-home/.config/fogcast/config.toml"
        self.assertEqual(config.stat().st_mode & 0o777, 0o600)
        everything = (self.tmp / "evidence/logs/commands.log").read_text() + self.status.read_text()
        self.assertNotIn("t" * 40, everything)
        kit = state["kit"]
        start = next(n for n, command in enumerate(kit) if "setsid" in command)
        stop = next(n for n, command in enumerate(kit) if "kill $p" in command)
        self.assertLess(start, stop)
        self.assertEqual(kit[-1], run.load_gone_command())
        popen.terminate.assert_called_once()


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

    def test_a_restore_tool_that_cannot_check_the_card_receipt_is_refused_before_the_claim(self):
        package = next(Path("/data/projects/fes-de25-ddrlat").glob("*/packages/*.fcore"), None) \
            if Path("/data/projects/fes-de25-ddrlat").is_dir() else None
        if package is None or hasattr(run.load_module(ROOT / "scripts/de25_restore.py", "t"), "card_receipt_image"):
            self.skipTest("needs the built ddrlat package and a restore tool older than the card receipt")
        with tempfile.TemporaryDirectory() as tmp:
            baseline = Path(tmp) / "baseline.json"
            baseline.write_text(json.dumps({**BASELINE, "image_identity": {"kind": "card-receipt", "receipt": "/x",
                                                                           "receipt_sha256": "0" * 64}}))
            import tarfile
            import tomllib
            with tarfile.open(package) as archive:
                head = tomllib.loads(archive.extractfile("manifest.toml").read().decode())["build"]["revision"]
            args = mock.Mock(idle_only=False, dry_run=True, evidence=Path(tmp) / "e", head=head, windows=40, package=package,
                             package_sha256=hashlib.sha256(package.read_bytes()).hexdigest(),
                             restore_tool=ROOT / "scripts/de25_restore.py", fogcast_source=ROOT / "sources/FogCast")
            session = run.Session(args)
            with mock.patch.object(run, "BASELINE", baseline), contextlib.redirect_stdout(io.StringIO()), \
                    contextlib.redirect_stderr(io.StringIO()) as errors, mock.patch.object(run.signal, "signal"):
                self.assertEqual(session.execute(), 3)
            self.assertIn("cannot check", errors.getvalue())
            self.assertFalse([line for tag, line in session.commands if tag in ("LEDGER", "KIT")])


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
                self.assertEqual(Path(tmp, "load/sid").read_text().split(), [str(session)])
                self.assertEqual(Path(tmp, "load/pids").read_text().split(), [str(pid) for pid in pids])
                self.assertNotEqual(subprocess.run(["sh", "-c", run.load_gone_command()]).returncode, 0)
                self.assertEqual(subprocess.run(["sh", "-c", run.load_start_command()], capture_output=True).returncode, 9)
                stopped = subprocess.run(["sh", "-c", run.load_stop_command()], capture_output=True,
                                         text=True, timeout=30)
                self.assertEqual(stopped.returncode, 0, stopped.stdout + stopped.stderr)
                self.assertEqual(subprocess.run(["sh", "-c", run.load_gone_command()]).returncode, 0)
                self.assertEqual(subprocess.run(["sh", "-c", run.load_stop_command()]).returncode, 0)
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
