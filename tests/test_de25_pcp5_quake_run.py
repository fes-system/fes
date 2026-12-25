"""scripts/powerboat/de25-pcp5-quake-run.py without a kit: its ledger discipline, its guard, its
dry run, and what it will and will not read out of the guest's saved files."""
import contextlib
import fcntl
import hashlib
import importlib.util
import io
import json
import os
from pathlib import Path
import subprocess
import tarfile
import tempfile
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[1]
SPEC = importlib.util.spec_from_file_location("de25_pcp5_quake_run", ROOT / "scripts/powerboat/de25-pcp5-quake-run.py")
run = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(run)
restore = run.load_module(ROOT / "scripts/de25_restore.py", "de25_restore_under_test")

HEAD = "2" * 40
PACKAGE_ID = "a" * 64
FREE_LINE = "## KIT D25 FREE (baseline verified) — de25-j8g; image=i kit_sw=k boot=b restore=PASS; released t. Evidence e"
NATIVE = ("boot_id=boot\n\nkernel=6.12.11-fes-de25-owner\n\nmac=" + run.MAC + "\n\nmounts\n"
          "/dev/mmcblk0p1 /media/fat vfat rw 0 0\n/dev/loop0 / ext4 ro 0 0\n")
BASELINE = {"kit_id": "de25-j8g", "serial": "TRWU8J8G", "target_id": run.TARGET_ID, "image_sha256": "i" * 64,
            "kit_sw": "k" * 64, "boot_id": "boot", "schema": 1,
            "baseline_state_sha256": hashlib.sha256(NATIVE.encode()).hexdigest()}
LOG = ("execing config.cfg\nexecing mode0.cfg\nbenchready \n3 demo(s) in loop\n\nVERSION 1.06 SERVER (24778 CRC)\n\n"
       "Introduction\n]toggleconsole;timedemo demo1\nPlaying demo from demo1.dem.\n\nthe Necropolis\n"
       "You got the shells\n969 frames 193.2 seconds   5.0 fps\n]vid_describecurrentmode\n320x200\n]quit\n")
CLOCK_A, CLOCK_B = b"Current time is  9:56:21.40 am\r\n", b"Current time is 10:01:58.40 am\r\n"
CAPTURE_INTERFACE = '[[interfaces]]\nid = "fes.capture.pc386-native"\nmajor = 1\nminor = 0\nrequired = false\n'
MANIFEST = ('format = 2\n[core]\nid = "{core}"\nname = "FES pcp5"\ndescription = "DE25 Pentium-class PC"\n'
            '[target]\nplatform = "de25_nano"\n[build]\nrevision = "{head}"\nid = "build"\n'
            '[[interfaces]]\nid = "fes.media.pc-floppy"\nmajor = 1\nminor = 0\nrequired = true\n'
            '[[interfaces]]\nid = "fes.media.atapi-cd"\nmajor = 1\nminor = 0\nrequired = true\n')


def quiet():
    return contextlib.redirect_stdout(io.StringIO())


class Fixture(unittest.TestCase):
    def setUp(self):
        self._owner = run.OWNER
        self.tmp = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.status = self.tmp / "STATUS.md"
        self.status.write_text("# J8G\n\n" + FREE_LINE + "\n")
        (self.tmp / "baseline.json").write_text(json.dumps(BASELINE))
        for name, value in (("STATUS", self.status), ("LOCKS", (self.tmp / "a.lock", self.tmp / "b.lock")),
                            ("BASELINE", self.tmp / "baseline.json")):
            self.enterContext(mock.patch.object(run, name, value))

    def tearDown(self):
        run.OWNER = self._owner

    def args(self, **changes):
        values = dict(dry_run=False, evidence=self.tmp / "evidence", head=HEAD, branch="claude/pcp5-kit-1way", sound_on=False, demo="demo1", keep_installed=False,
                      package=Path("/x/" + PACKAGE_ID + ".fcore"), package_sha256="p" * 64, drives=self.tmp,
                      restore_tool=ROOT / "scripts/de25_restore.py", fogcast_source=self.tmp / "FogCast",
                      **{name: default for name, (default, _, _) in run.WAITS.items()})
        return mock.Mock(**{**values, **changes})

    def session(self, **stubs):
        """A session whose stages are stubs that record their order; the ledger code is real."""
        session = run.Session(self.args())
        session.baseline, session.calls, session.host = BASELINE, [], mock.Mock(pid=1)

        def stage(name, effect=None):
            def call(*a, **k):
                session.calls.append(name)
                if isinstance(effect, BaseException):
                    raise effect
                return effect(*a, **k) if callable(effect) else effect
            return call

        def prestate():
            session.before, session.boot = True, "boot"

        def measure():
            session.launches = 1
            session.arms["sound_off"] = {"complete": True, "frames": 969, "seconds": 193.2, "fps": 5.0}
        defaults = {"preflight": None, "prepare": None, "start_host": None, "prestate": prestate, "admit": None,
                    "measure": measure, "final_stop": None, "remove_package": "", "settle": (True, "")}
        for name, effect in {**defaults, **stubs}.items():
            setattr(session, name, stage(name, effect))
        return session

    def execute(self, session):
        with quiet(), contextlib.redirect_stderr(io.StringIO()), mock.patch.object(run.signal, "signal"):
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

    def test_under_the_pool_its_claim_counts_as_free_and_its_locks_are_left_alone(self):
        self.status.write_text(self.status.read_text() + "## " + run.pool_claim() + "; needs_video=False\n")
        with run.LOCKS[0].open("a") as first, run.LOCKS[1].open("a") as second:
            fcntl.flock(first, fcntl.LOCK_EX)
            fcntl.flock(second, fcntl.LOCK_EX)
            with mock.patch.dict(os.environ, {run.POOL_HELD: "1", "DE25_SERIAL": run.SERIAL}):
                session = self.session()
                self.assertEqual(self.execute(session), 0)
        self.assertIn(run.FREE, self.headings()[-1])

    def test_under_the_pool_another_kit_or_owner_is_refused(self):
        with mock.patch.dict(os.environ, {run.POOL_HELD: "1", "DE25_SERIAL": "TRWU0000"}):
            session = self.session()
            self.assertEqual(self.execute(session), 3)
        self.status.write_text("## KIT D25 IN USE (de25-j8g) \u2014 owner someone\n")
        before = self.status.read_bytes()
        with mock.patch.dict(os.environ, {run.POOL_HELD: "1", "DE25_SERIAL": run.SERIAL}):
            session = self.session()
            self.assertEqual(self.execute(session), 3)
        self.assertEqual(self.status.read_bytes(), before)

    def test_a_clean_session_claims_then_frees(self):
        run.OWNER = run.DEFAULT_OWNER
        session = self.session()
        self.assertEqual(self.execute(session), 0)
        claim, free = self.headings()[-2:]
        self.assertIn("KIT D25 IN USE (de25-j8g) — owner " + run.DEFAULT_OWNER
                      + ", branch claude/pcp5-kit-1way, head " + HEAD, claim)
        self.assertNotIn("Claude", claim)
        for words in ("core-only diagnostic", "not issue #40 qualification", "no kit-software install",
                      "no image or boot-config change", "evidence " + str(self.tmp / "evidence")):
            self.assertIn(words, claim)
        self.assertIn(run.FREE, free)
        self.assertIn(f"image={'i' * 64} kit_sw={'k' * 64} boot=boot", free)
        self.assertIn("quake=PASS (sound_off 969 frames 193.2 s 5.0 fps) [bench.img media and 1 saved-disk delta(s) "
                      "left on the kit: FogCast has no removal for them] hdmi=NOT_CHECKED", free)
        self.assertIn("restore=PASS", free)
        self.assertEqual(run.last_heading(self.status.read_text()), free)
        self.assertLess(session.calls.index("final_stop"), session.calls.index("settle"))
        session.host.terminate.assert_called_once()

    def test_a_refused_package_installs_nothing_and_still_restores(self):
        session = self.session(admit=run.Abort("the kit's active bundle refuses the package"))
        self.assertEqual(self.execute(session), 1)
        self.assertNotIn("measure", session.calls)
        self.assertNotIn("final_stop", session.calls)    # nothing was launched, so there is nothing to stop
        self.assertIn("settle", session.calls)
        self.assertIn(run.FREE, self.headings()[-1])
        self.assertIn("quake=FAIL", self.headings()[-1])
        self.assertIn("refuses the package", self.headings()[-1])

    def test_an_arm_the_log_does_not_prove_frees_the_kit_without_a_number(self):
        def measure():
            session.launches = 1
            session.arms["sound_off"] = {"complete": False, "unverified_score": "969 frames 80.0 seconds 12.1 fps"}
        session = self.session(measure=measure)
        self.assertEqual(self.execute(session), 1)
        self.assertIn("quake=FAIL (sound_off INCOMPLETE) [bench.img", self.headings()[-1])
        self.assertNotIn("12.1", self.headings()[-1])

    def test_a_failed_restore_keeps_the_claim(self):
        def measure():
            session.launches = 1
            raise TypeError("launch broke")
        session = self.session(measure=measure, settle=(False, "after_lease_free"))
        self.assertEqual(self.execute(session), 1)
        self.assertLess(session.calls.index("final_stop"), session.calls.index("settle"))
        last = self.headings()[-1]
        self.assertIn("KIT D25 RESTORE_INCOMPLETE", last)
        self.assertIn("branch claude/pcp5-kit-1way, head " + HEAD, last)
        self.assertIn("after_lease_free", last)
        self.assertIn("launch broke", last)
        self.assertEqual(sum("IN USE" in line for line in self.headings()), 1)
        self.assertEqual(len(self.headings()), 3)

    def test_a_stop_that_fails_keeps_the_claim_even_if_the_state_then_verifies(self):
        session = self.session(final_stop=run.Abort("the session did not go idle after the final Stop"))
        self.assertEqual(self.execute(session), 1)
        self.assertIn("RESTORE_INCOMPLETE", self.headings()[-1])
        self.assertNotIn("remove_package", session.calls)

    def test_the_real_final_stop_waits_for_idle_and_gives_up_bounded(self):
        class Clock:
            now = 0.0

            def monotonic(self):
                return self.now

            def sleep(self, seconds):
                self.now += seconds
        clock = Clock()
        session = run.Session(self.args())
        replies = iter([{}, {"state": "active"}, {"state": "idle"}])
        session.http = mock.Mock(side_effect=lambda *a: next(replies))
        session.launched = True
        with quiet(), mock.patch.object(run.time, "monotonic", clock.monotonic), \
                mock.patch.object(run.time, "sleep", clock.sleep):
            session.final_stop()
            self.assertFalse(session.launched)
            self.assertEqual(session.http.call_args_list[0].args[:3], ("POST", "/api/v1/session/stop", {"target": "de25"}))
            session.http = mock.Mock(return_value={"error": 503})
            with self.assertRaisesRegex(run.Abort, "did not go idle"):
                session.final_stop()
        self.assertLessEqual(clock.now, 200)

    def test_an_interrupt_still_restores_and_closes_the_ledger(self):
        session = self.session(measure=run.Interrupted("SIGTERM"))
        self.assertEqual(self.execute(session), 1)
        self.assertIn(run.FREE, self.headings()[-1])
        self.assertIn("interrupted by SIGTERM", self.headings()[-1])

    def test_a_host_that_never_started_cannot_free_the_kit(self):
        session = self.session(start_host=run.Abort("a kit command failed rc=1"))
        session.host = None
        self.assertEqual(self.execute(session), 1)
        self.assertIn("RESTORE_INCOMPLETE", self.headings()[-1])
        self.assertIn("never started", self.headings()[-1])

    def test_a_package_that_could_not_be_removed_is_named_and_does_not_block_the_release(self):
        session = self.session(remove_package="package left installed on the kit (removal refused: 409)")
        self.assertEqual(self.execute(session), 0)
        self.assertIn("[package left installed on the kit (removal refused: 409); bench.img media", self.headings()[-1])
        session = self.session(remove_package=OSError("connection reset"))
        self.status.write_text(self.status.read_text() + "\n" + FREE_LINE + "\n")
        self.assertEqual(self.execute(session), 0)
        self.assertIn("may be left installed", self.headings()[-1])

    def test_a_dead_terminal_does_not_cost_the_ledger_its_line(self):
        class Gone(io.StringIO):
            def write(self, _text):
                raise BrokenPipeError("terminal gone")
        session = self.session()
        with contextlib.redirect_stdout(Gone()), contextlib.redirect_stderr(Gone()), \
                mock.patch.object(run.signal, "signal"):
            self.assertEqual(session.execute(), 0)
        self.assertIn("KIT D25 IN USE", self.headings()[-2])
        self.assertIn(run.FREE, self.headings()[-1])

    def test_a_runner_that_breaks_while_closing_still_closes_the_ledger(self):
        session = self.session()
        session.finish = mock.Mock(side_effect=AttributeError("broken"))
        self.assertEqual(self.execute(session), 1)
        self.assertIn("RESTORE_INCOMPLETE", self.headings()[-1])
        self.assertIn("failed while closing", self.headings()[-1])

    def test_the_written_ledger_names_the_owner_current_when_the_line_is_written(self):
        run.OWNER = "Lander"
        session = self.session()
        self.assertEqual(self.execute(session), 0)
        self.assertIn("owner Lander,", self.headings()[-2])
        self.status.write_text("# J8G\n\n" + FREE_LINE + "\n")
        run.OWNER = "other-agent"

        def measure():
            session.launches = 1
            raise TypeError("launch broke")

        session = self.session(measure=measure, settle=(False, "after_lease_free"))
        self.assertEqual(self.execute(session), 1)
        last = self.headings()[-1]
        self.assertIn("KIT D25 RESTORE_INCOMPLETE", last)
        self.assertIn("owner other-agent,", last)
        self.assertNotIn("Lander", last)


class Guard(Fixture):
    def test_forbidden_commands_are_refused_on_every_kit_facing_path(self):
        session = run.Session(self.args())
        commands = ("reboot", "echo b > /proc/sysrq-trigger", "fes-software --action install --bundle b.tar",
                    "fes-software --action activate --candidate x", "fes-update stage image", "fes-os-select fesos",
                    "dd if=/dev/zero of=/dev/mmcblk0", "quartus_pgm -c 1 -m jtag -o p;x.jic", "flashcp x /dev/mtd0",
                    "curl -X POST http://127.0.0.1:8182/v1/update/stage", "curl -X POST http://127.0.0.1:8182/v1/boot/os",
                    "POST http://127.0.0.1:19847/api/v1/kit/software/activate", "rm -rf /media/fat/fogcast",
                    "echo x > /media/fat/linux/u-boot.txt", "pkill -f run.sh", "killall fogcast-api",
                    "kssh CBL true", "ssh root@192.168.10.20 true", "picocom usb-TERASIC_DE25-Nano_TRWU8CBL-if02-port0",
                    "poweroff", "POST /v1/kit/takeover")
        for command in commands:
            for tag in ("KIT", "KIT via private host", "HID", "HDMI"):
                with self.subTest(command=command, tag=tag), self.assertRaises(run.Abort), quiet():
                    session.note(tag, command)
            with self.subTest(kit=command), self.assertRaises(run.Abort), quiet(), \
                    mock.patch.object(run.subprocess, "run", side_effect=AssertionError("it ran")):
                session.kit(command, quiet=True)

    def test_only_the_listed_api_calls_and_cli_commands_go_out(self):
        session = run.Session(self.args(dry_run=True))
        session.fogcast = "fogcast"
        for method, path in (("POST", "/api/v1/session/development-rbf"), ("POST", "/api/v1/session/development-core"),
                             ("POST", "/api/v1/core-packages"), ("DELETE", "/api/v1/target/core-packages/" + "b" * 64),
                             ("DELETE", "/api/v1/target/core-selections/fes.menu"), ("POST", "/api/v1/session/recording"),
                             ("POST", "/api/v1/target/core-packages/prune")):
            with self.subTest(path=path), self.assertRaises(run.Abort), quiet():
                session.api(method, path, {})
        for command in ("core-load", "core-select", "core-remove", "launch", "stop"):
            with self.subTest(command=command), self.assertRaises(run.Abort), quiet():
                session.cli(command, "x")
        with quiet():
            self.assertEqual(session.api("DELETE", "/api/v1/target/core-packages/" + PACKAGE_ID), {})

    def test_the_guest_text_is_typed_with_keys_that_exist(self):
        self.assertEqual(run.key_tokens("+a;b>_"), ["shift+equal", "a", "semicolon", "b", "shift+period", "shift+minus"])
        for text in (*run.QUAKE.values(), run.benchmark.CONSOLE_DEMO, "time /t > clocka.log"):
            self.assertEqual(len(run.key_tokens(text)), len(text))
        with self.assertRaises(ValueError):
            run.key_tokens("quit!")
        self.assertIn("-nosound", run.QUAKE["sound_off"])
        self.assertNotIn("-nosound", run.QUAKE["sound_on"])
        self.assertIn("-nojoy", run.QUAKE["sound_off"])
        self.assertIn("-nojoy", run.QUAKE["sound_on"])
        self.assertEqual(run.QUAKE["sound_off"].replace(" -nosound", ""), run.QUAKE["sound_on"])


class Preflight(Fixture):
    def setUp(self):
        super().setUp()
        self.bench = self.tmp / "bench.img"
        self.bench.write_bytes(bytes(16 * 63 * 512))
        self.kssh = self.tmp / "kssh"
        self.kssh.write_text("")
        for program in ("fogcast-api", "fogcast"):
            (self.tmp / "FogCast/cmd" / program).mkdir(parents=True)
        for name, value in (("BENCH_SHA", run.sha256(self.bench)), ("BENCH_CYLINDERS", 1), ("KSSH", str(self.kssh))):
            self.enterContext(mock.patch.object(run, name, value))
        self.enterContext(mock.patch.object(run.benchmark, "fixture_inputs", return_value={"quake_exe_sha256": "q"}))
        self.enterContext(mock.patch.object(run.shutil, "which", return_value="/usr/bin/tool"))
        # A real run on this host may hold the private API port; preflight is tested apart from it.
        self.enterContext(mock.patch.object(run.socket.socket, "connect_ex", return_value=111))

    def package(self, core="fes.pcp5", head=HEAD, capture=False):
        path = self.tmp / (PACKAGE_ID + ".fcore")
        manifest = (MANIFEST.format(core=core, head=head) + (CAPTURE_INTERFACE if capture else "")).encode()
        with tarfile.open(path, "w") as archive:
            info = tarfile.TarInfo("manifest.toml")
            info.size = len(manifest)
            archive.addfile(info, io.BytesIO(manifest))
        return path

    def preflight(self, package, **changes):
        session = run.Session(self.args(dry_run=True, package=package, package_sha256=run.sha256(package), **changes))
        with quiet():
            session.preflight()
        return session

    def test_this_heads_pcp5_package_and_the_pinned_fixture_pass(self):
        session = self.preflight(self.package())
        self.assertEqual(session.results["build_id"], "build")
        self.assertEqual(session.results["fixture"], {"quake_exe_sha256": "q"})
        self.assertFalse((self.tmp / "evidence").exists())

    def test_a_package_that_offers_native_capture_passes_and_is_recorded(self):
        self.assertIs(self.preflight(self.package()).results["native_capture_offered"], False)
        self.assertIs(self.preflight(self.package(capture=True)).results["native_capture_offered"], True)

    def test_what_is_not_this_heads_pcp5_package_is_refused(self):
        for reason, package in (("core", self.package(core="fes.pc386")), ("head", self.package(head="3" * 40))):
            with self.subTest(reason), self.assertRaises(run.Abort):
                self.preflight(package)
        package = self.package()
        for reason, changes in (("digest", {"package_sha256": "0" * 64}), ("short head", {"head": HEAD[:12]}),
                                ("demo wait", {"demo_wait": 5000}), ("boot wait", {"boot_wait": 0}),
                                ("empty branch", {"branch": ""}), ("branch with a space", {"branch": "claude/pcp5 kit"}),
                                ("branch with a newline", {"branch": "claude/pcp5-kit\n## KIT D25 FREE"}),
                                ("branch with ..", {"branch": "claude/../main"})):
            session = run.Session(self.args(dry_run=True, package=package, **{"package_sha256": run.sha256(package), **changes}))
            with self.subTest(reason), self.assertRaises(run.Abort), quiet():
                session.preflight()

    def test_a_fixture_that_is_not_the_pinned_one_is_refused(self):
        self.bench.write_bytes(b"\1" + bytes(16 * 63 * 512 - 1))
        with self.assertRaisesRegex(run.Abort, "fixture identity mismatch"):
            self.preflight(self.package())

    def test_a_path_the_guard_would_refuse_after_the_claim_is_refused_before_it(self):
        for name in ("cbl", "run-jic-1", "reimage"):
            with self.subTest(name), self.assertRaisesRegex(run.Abort, "command guard"):
                self.preflight(self.package(), evidence=self.tmp / name / "evidence")

    def test_a_baseline_of_another_kit_and_a_used_evidence_directory_are_refused(self):
        (self.tmp / "evidence").mkdir()
        (self.tmp / "evidence/old").write_text("")
        with self.assertRaisesRegex(run.Abort, "not fresh"):
            self.preflight(self.package())
        run.BASELINE.write_text(json.dumps({**BASELINE, "serial": "TRWU8CBL"}))
        with self.assertRaisesRegex(run.Abort, "not J8G's"):
            self.preflight(self.package())

    def test_a_dry_run_prints_the_whole_session_and_touches_nothing(self):
        package = self.package()
        before = self.status.read_bytes()
        session = run.Session(self.args(dry_run=True, sound_on=True, package=package, package_sha256=run.sha256(package)))
        with mock.patch.object(run.subprocess, "run", side_effect=AssertionError("a dry run ran a command")), \
                mock.patch.object(run.subprocess, "Popen", side_effect=AssertionError("a dry run started a process")), \
                mock.patch.object(run.time, "sleep", side_effect=AssertionError("a dry run waited")):
            self.assertEqual(self.execute(session), 0)
        self.assertEqual(self.status.read_bytes(), before)
        self.assertFalse((self.tmp / "evidence").exists())
        self.assertFalse(any(lock.exists() for lock in run.LOCKS))
        tags = [tag for tag, _ in session.commands]
        text = [line for _, line in session.commands]
        kit = [index for index, tag in enumerate(tags) if tag not in run.LOCAL_TAGS]
        claim = next(index for index, line in enumerate(text) if "KIT D25 IN USE" in line)
        self.assertLess(claim, kit[0])
        self.assertIn(run.FREE, text[-1])
        self.assertLess(kit[-1], len(text) - 1)
        joined = "\n".join(text)
        for absent in ("TOKEN", "v4l", "tesseract", "ffmpeg", "CBL", "192.168.10.20", "fes-software", "development"):
            self.assertNotIn(absent, joined)
        # The package is checked against the active bundle before anything is launched.
        order = [next(index for index, line in enumerate(text) if words in line) for words in
                 ("eth0/address)\" = " + run.MAC, "restore-precheck.json", "GET http://" + run.API + "/api/v1/target/core-packages",
                  "core-install", "core-check", "core-hard-disk-install", "core-entry", "session/launch")]
        self.assertEqual(order, sorted(order))
        # After the timedemo's Enter no key is sent until the whole demo wait has passed.
        for arm in (0, 1):
            demo = [index for index, line in enumerate(text) if repr(run.benchmark.CONSOLE_DEMO) in line][arm]
            self.assertEqual(tags[demo + 1], "WAIT")
            self.assertIn("300s: timedemo demo1", text[demo + 1])
            self.assertIn("every 0.4s", text[demo])
        self.assertEqual(sum("'soundinfo'" in line for line in text), 1)
        self.assertEqual(sum("session/launch" in line for line in text), 2)
        self.assertEqual(sum(line.startswith("DELETE ") for line in text), 1)
        blaster = [index for index, line in enumerate(text)
                   if repr(run.benchmark.SB16_BLASTER_COMMAND) in line]
        clock_a = [index for index, line in enumerate(text) if repr("time /t > clocka.log") in line]
        self.assertEqual(len(blaster), 2)
        self.assertEqual(len(clock_a), 2)
        self.assertTrue(all(config < clock for config, clock in zip(blaster, clock_a)))
        tail = text[next(index for index, line in enumerate(text) if line.startswith("DELETE ")):]
        self.assertTrue(any("restore-verification.json" in line for line in tail))
        # Escape clears FreeCOM's line; inside Quake it would close the console.
        for line in text:
            if tags[text.index(line)] == "HID" and "every 0.4s" in line:
                self.assertNotIn("Escape", line)


class Evidence(Fixture):
    def test_a_complete_log_gives_the_score_and_the_dos_bracket(self):
        result = run.evaluate(LOG.encode(), CLOCK_A, CLOCK_B, 337.4, False)
        self.assertTrue(result["complete"], result)
        self.assertEqual((result["frames"], result["seconds"], result["fps"], result["mode"]), (969, 193.2, 5.0, "320x200"))
        self.assertEqual(result["dos_clock"]["guest_seconds"], 337)
        self.assertAlmostEqual(result["clock_calibration"]["difference_seconds"], -0.4, places=3)

    def test_another_demo_takes_its_frame_count_from_its_own_score(self):
        log = LOG.replace("timedemo demo1", "timedemo demo3").replace("demo1.dem", "demo3.dem").replace(
            "969 frames 193.2 seconds   5.0 fps", "1066 frames 213.2 seconds   5.0 fps")
        result = run.evaluate(log.encode(), CLOCK_A, CLOCK_B, 337.4, False, "demo3")
        self.assertTrue(result["complete"], result)
        self.assertEqual((result["frames"], result["seconds"], result["fps"]), (1066, 213.2, 5.0))
        # demo1 keeps its pinned 969 frames, and a log must name the demo the run asked for.
        self.assertFalse(run.evaluate(log.replace("demo3", "demo1").encode(), CLOCK_A, CLOCK_B, 337.4, False)["complete"])
        self.assertFalse(run.evaluate(LOG.encode(), CLOCK_A, CLOCK_B, 337.4, False, "demo3")["complete"])
        inconsistent = log.replace("213.2 seconds", "193.2 seconds")
        self.assertFalse(run.evaluate(inconsistent.encode(), CLOCK_A, CLOCK_B, 337.4, False, "demo3")["complete"])

    def test_score_rounding_allows_both_printed_measurements_their_interval(self):
        # 969 frames in 48.3292 s prints 48.3 s and 20.0 fps; 969 / 48.3 is 20.062.
        rounded = LOG.replace("193.2 seconds   5.0 fps", "48.3 seconds  20.0 fps")
        self.assertEqual(run.demo_result(rounded, "demo1")["fps"], 20.0)
        self.assertEqual(run.demo_result(LOG.replace("193.2 seconds   5.0 fps", "53.2 seconds  18.2 fps"),
                                         "demo1")["seconds"], 53.2)
        # No time inside 48.25..48.35 s gives a rate inside 19.85..19.95 fps.
        self.assertIsNone(run.demo_result(LOG.replace("193.2 seconds   5.0 fps", "48.3 seconds  19.9 fps"), "demo1"))

    def test_each_missing_stage_is_named_and_gives_no_number(self):
        cases = {
            "DOS wrote CLOCKA.LOG before Quake": (LOG, None, CLOCK_B),
            "Quake wrote QCONSOLE.LOG": (None, CLOCK_A, CLOCK_B),
            "the Quake console printed benchready": (LOG.replace("benchready \n", ""), CLOCK_A, CLOCK_B),
            "the console took the timedemo command": (LOG.replace("]toggleconsole;timedemo demo1\n", ""), CLOCK_A, CLOCK_B),
            "demo1 started": (LOG.replace("Playing demo from demo1.dem.\n", ""), CLOCK_A, CLOCK_B),
            "the timedemo printed its score before any later key":
                (LOG.split("969 frames")[0] + "]vid_describecurrentmode\n320x200\n]quit\n", CLOCK_A, CLOCK_B),
            "the score is self-consistent and the mode query after it answered 320x200":
                (LOG.replace("]vid_describecurrentmode\n320x200\n", ""), CLOCK_A, CLOCK_B),
            "Quake took quit": (LOG.replace("]quit\n", ""), CLOCK_A, CLOCK_B),
            "DOS wrote CLOCKB.LOG after Quake": (LOG, CLOCK_A, None),
        }
        for missing, (log, first, last) in cases.items():
            with self.subTest(missing):
                result = run.evaluate(None if log is None else log.encode(), first, last, 337.4, False)
                self.assertFalse(result["complete"])
                self.assertEqual(result["first_missing"], missing)
                self.assertNotIn("fps", result)

    def test_a_log_that_cannot_be_trusted_gives_no_number(self):
        twice = LOG.replace("]vid_describecurrentmode", "969 frames 193.2 seconds   5.0 fps\n]vid_describecurrentmode")
        inconsistent = LOG.replace("193.2 seconds   5.0 fps", "193.2 seconds  12.0 fps")
        for reason, arguments in (("two scores", (twice.encode(), CLOCK_A, CLOCK_B, 337.4, False)),
                                  ("fps disagrees with seconds", (inconsistent.encode(), CLOCK_A, CLOCK_B, 337.4, False)),
                                  ("the DOS clock ran fast", (LOG.encode(), CLOCK_A, CLOCK_B, 300.0, False)),
                                  ("a bracket shorter than the demo", (LOG.encode(), CLOCK_A, b"Current time is  9:57:21.40 am\r\n", 60.2, False)),
                                  ("no sound device", (LOG.encode(), CLOCK_A, CLOCK_B, 337.4, True))):
            with self.subTest(reason):
                result = run.evaluate(*arguments)
                self.assertFalse(result["complete"])
                self.assertNotIn("fps", result)
        self.assertEqual(run.evaluate(inconsistent.encode(), CLOCK_A, CLOCK_B, 337.4, False)["unverified_score"],
                         "969 frames 193.2 seconds  12.0 fps")

    def test_a_guest_that_never_wrote_its_second_clock_still_yields_its_console_log(self):
        session = run.Session(self.args())
        session.bench = self.tmp / "bench.img"
        (self.tmp / "evidence/out").mkdir(parents=True)
        kept = []

        def saved_disk(image, base, core, game, saved, read):
            kept.append(saved)
            saved.write_bytes(b"private media")
            return "d" * 64

        def file_from_disk(saved, name):
            if name == "CLOCKB.LOG":
                raise subprocess.CalledProcessError(1, "mtype")
            return LOG.encode() if name.endswith("QCONSOLE.LOG") else CLOCK_A
        record = {"game_id": "game", "host_bracket_seconds": 337.4}
        with quiet(), mock.patch.object(run.benchmark, "saved_disk", side_effect=saved_disk), \
                mock.patch.object(run.benchmark, "file_from_disk", side_effect=file_from_disk):
            session.readback("sound_off", record)
        self.assertEqual(record["first_missing"], "DOS wrote CLOCKB.LOG after Quake")
        self.assertFalse(record["complete"])
        self.assertEqual(record["unverified_score"], "969 frames 193.2 seconds   5.0 fps")
        out = self.tmp / "evidence/out"
        self.assertEqual(sorted(path.name for path in out.iterdir()),
                         ["quake_sound_off-clock-a.log", "quake_sound_off-qconsole.log"])
        self.assertFalse(kept[0].exists())
        self.assertNotIn(self.tmp / "evidence", kept[0].parents)

    def test_the_delta_directory_is_the_runtimes_namespace_for_this_core_and_entry(self):
        expected = hashlib.sha256("\0".join(("fes-media-data-v1", "fes.pcp5", "game", "0", run.BENCH_SHA)).encode())
        self.assertEqual(run.delta_directory("game"), "/media/fat/fogcast/core-data/media/" + expected.hexdigest())


class Owner(unittest.TestCase):
    """--owner beats $DE25_OWNER, which beats the neutral default. Ledger lines read that name when written."""
    def setUp(self):
        self._owner = run.OWNER

    def tearDown(self):
        run.OWNER = self._owner
        run.use_kit("J8G")

    def main(self, extra, env_owner):
        argv = ["--package", "p.fcore", "--package-sha256", "x", "--head", HEAD, "--branch", "b",
                "--evidence", "e", "--dry-run", *extra]
        with mock.patch.dict(os.environ, {} if env_owner is None else {"DE25_OWNER": env_owner}):
            if env_owner is None:
                os.environ.pop("DE25_OWNER", None)
            with mock.patch.object(run, "Session") as session, mock.patch.object(run.signal, "signal"):
                session.return_value.execute.return_value = 0
                self.assertEqual(run.main(argv), 0)
                session.return_value.execute.assert_called_once()
        return run.OWNER

    def test_the_owner_flag_beats_the_environment(self):
        self.assertEqual(self.main(["--owner", "from-flag"], "from-env"), "from-flag")
        self.assertIn("owner from-flag,", run.claim_line(HEAD, "b", "e", "t"))
        self.assertIn("owner from-flag,", run.incomplete_line(HEAD, "b", "why", "e", "t"))

    def test_the_environment_beats_the_default(self):
        self.assertEqual(self.main([], "from-env"), "from-env")
        self.assertIn("owner from-env,", run.claim_line(HEAD, "b", "e", "t"))
        self.assertIn("owner from-env,", run.incomplete_line(HEAD, "b", "why", "e", "t"))
        self.assertNotEqual(run.OWNER, run.DEFAULT_OWNER)

    def test_neither_set_uses_the_neutral_default(self):
        self.assertEqual(self.main([], None), run.DEFAULT_OWNER)
        self.assertNotIn("Claude", run.OWNER)
        self.assertIn("owner " + run.DEFAULT_OWNER + ",", run.claim_line(HEAD, "b", "e", "t"))
        self.assertIn("owner " + run.DEFAULT_OWNER + ",", run.incomplete_line(HEAD, "b", "why", "e", "t"))

    def test_ledger_lines_read_the_owner_when_called(self):
        run.OWNER = "first"
        self.assertIn("owner first,", run.claim_line(HEAD, "b", "e", "t"))
        self.assertIn("owner first,", run.incomplete_line(HEAD, "b", "why", "e", "t"))
        run.OWNER = "second"
        self.assertIn("owner second,", run.claim_line(HEAD, "b", "e", "t"))
        self.assertNotIn("first", run.claim_line(HEAD, "b", "e", "t"))
        self.assertIn("owner second,", run.incomplete_line(HEAD, "b", "why", "e", "t"))
        self.assertNotIn("first", run.incomplete_line(HEAD, "b", "why", "e", "t"))


class Kits(unittest.TestCase):
    """--kit picks one kit's ledger, baseline and identity; the guard then refuses every other kit."""
    def setUp(self):
        self._owner = run.OWNER

    def tearDown(self):
        run.OWNER = self._owner
        run.use_kit("J8G")

    def test_cbl_binds_its_own_ledger_baseline_and_identity(self):
        run.use_kit("CBL")
        self.assertEqual((run.KIT, run.KIT_ID, run.SERIAL, run.ADDRESS, run.MAC),
                         ("CBL", "de25-cbl", "TRWU8CBL", "192.168.10.20", "02:40:91:cd:2a:a5"))
        self.assertEqual(run.TARGET_ID, "bcb19027-e010-4b23-b750-e4224d36a33b")
        self.assertEqual(run.STATUS.name, "de25-TRWU8CBL-STATUS.md")
        self.assertEqual([lock.name for lock in run.LOCKS], ["de25-TRWU8CBL-STATUS.lock", "de25-TRWU8CBL-STATUS.md.lock"])
        self.assertEqual(run.BASELINE.name, "current-restore-de25-TRWU8CBL.json")
        self.assertNotEqual(run.API, run.KITS["J8G"]["api"])

    def test_each_kit_refuses_the_other_and_accepts_its_own(self):
        cases = {"J8G": (("kssh CBL true", "ssh root@192.168.10.20 true", "TRWU8CBL"),
                         ("kssh D25 true", "ssh root@192.168.10.119 true")),
                 "CBL": (("kssh D25 true", "kssh J8G true", "ssh root@192.168.10.119 true", "TRWU8J8G"),
                         ("kssh CBL true", "ssh root@192.168.10.20 true", "core-entry 'D25 pcp5 quake'"))}
        for kit, (refused, allowed) in cases.items():
            run.use_kit(kit)
            for line in refused:
                with self.subTest(kit=kit, line=line):
                    self.assertTrue(run.FORBIDDEN.search(line))
            for line in allowed:
                with self.subTest(kit=kit, line=line):
                    self.assertIsNone(run.FORBIDDEN.search(line))
            self.assertTrue(run.FORBIDDEN.search("reboot"))

    def test_the_command_line_selects_the_kit_before_the_session(self):
        with mock.patch.object(run, "Session") as session, mock.patch.object(run.signal, "signal"):
            run.main(["--kit", "CBL", "--package", "p.fcore", "--package-sha256", "x", "--head", HEAD,
                      "--branch", "b", "--evidence", "e", "--dry-run"])
        self.assertEqual(run.SERIAL, "TRWU8CBL")
        session.assert_called_once()

    def joined(self, **changes):
        """main() under the pool's claim on a kit that joined by itself; returns its exit code or 0."""
        record = {"kit_id": "de25-461", "serial": "NET254461", "target_id": "t" * 8, "address": "192.168.10.13",
                  "mac": "02:00:00:25:44:61", "joined": {"mac": "02:00:00:25:44:61"}, **changes}
        path = Path(self.enterContext(tempfile.TemporaryDirectory())) / "record.json"
        path.write_text(json.dumps(record))
        self.enterContext(mock.patch.dict(run.KITS))
        env = {"DE25_POOL_HELD": "1", "DE25_SERIAL": "NET254461", "DE25_RESTORE_BASELINE": str(path)}
        with mock.patch.dict(os.environ, env), mock.patch.object(run, "Session") as session, \
                mock.patch.object(run.signal, "signal"), contextlib.redirect_stderr(io.StringIO()):
            os.environ.pop("DE25_RUN_DIR", None)
            session.return_value.execute.return_value = 0
            try:
                return run.main(["--package", "p.fcore", "--package-sha256", "x", "--head", HEAD,
                                 "--branch", "b", "--evidence", "e", "--dry-run"]), path
            except SystemExit as stop:
                session.assert_not_called()
                return stop.code, path

    def test_the_pool_can_choose_a_kit_that_joined_by_itself(self):
        code, path = self.joined()
        self.assertEqual(code, 0)
        self.assertEqual((run.KIT, run.KIT_ID, run.SERIAL, run.ADDRESS, run.MAC, run.BASELINE),
                         ("461", "de25-461", "NET254461", "192.168.10.13", "02:00:00:25:44:61", path))
        self.assertEqual(run.STATUS.name, "joined-de25-NET254461-STATUS.md")
        self.assertEqual(run.LOCKS[0].name, "de25-NET254461-STATUS.lock")
        for line in ("kssh CBL true", "kssh D25 true", "ssh root@192.168.10.119 true", "TRWU8CBL"):
            self.assertTrue(run.FORBIDDEN.search(line), line)
        self.assertIsNone(run.FORBIDDEN.search("kssh 461 true"))

    def test_a_record_that_is_not_that_joined_kits_is_refused(self):
        for changes in ({"joined": None}, {"serial": "NET000461"}, {"kit_id": "de25-cbl"}, {"mac": ""},
                        {"address": "somewhere"}, {"target_id": ""}):
            with self.subTest(changes=changes):
                self.assertEqual(self.joined(**changes)[0], 2)

    def test_run_dir_alias_and_env_validation(self):
        import importlib.util
        import tempfile
        pool_path = Path(run.__file__).with_name("de25_pool.py")
        spec = importlib.util.spec_from_file_location("de25_pool_for_quake_test", pool_path)
        pool = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(pool)
        with tempfile.TemporaryDirectory() as tmp:
            run_dir = Path(tmp) / "run-a"
            other_dir = Path(tmp) / "run-b"
            run_dir.mkdir()
            other_dir.mkdir()
            argv = ["--package", "p.fcore", "--package-sha256", "x", "--head", HEAD,
                    "--branch", "b", "--run-dir", str(run_dir), "--dry-run"]
            with mock.patch.dict(os.environ, {}, clear=False):
                os.environ.pop("DE25_RUN_DIR", None)
                resolved, err = pool._resolve_job_run_dirs(["python3", "de25-pcp5-quake-run.py", *argv])
                self.assertEqual(err, "")
                self.assertEqual(resolved, run_dir.resolve())
                with mock.patch.object(run, "Session") as session, mock.patch.object(run.signal, "signal"):
                    session.return_value.execute.return_value = 0
                    self.assertEqual(run.main(argv), 0)
                    session.assert_called_once()
                    self.assertEqual(session.call_args.args[0].evidence, run_dir.resolve())
            with mock.patch.dict(os.environ, {"DE25_RUN_DIR": str(run_dir)}):
                with mock.patch.object(run, "Session") as session, mock.patch.object(run.signal, "signal"):
                    session.return_value.execute.return_value = 0
                    self.assertEqual(run.main(argv), 0)
                    session.assert_called_once()
            for bad_env in (str(other_dir), "   "):
                with self.subTest(env=bad_env), mock.patch.dict(os.environ, {"DE25_RUN_DIR": bad_env}):
                    with mock.patch.object(run, "Session") as session, mock.patch.object(run.signal, "signal"):
                        with self.assertRaises(SystemExit) as ctx:
                            run.main(argv)
                        self.assertEqual(ctx.exception.code, 2)
                        session.assert_not_called()


class State(Fixture):
    def state(self, native=NATIVE, lease="free", status="idle"):
        health = {"target": {"connection": {"target_id": run.TARGET_ID, "boot_id": "boot"},
                             "artifacts": {"image_sha256": "i" * 64}, "software": {"active_bundle": "k" * 64}}}
        return run.compose_state(health, {"ready": True}, {"state": status}, {"state": lease}, native)

    def test_the_snapshot_is_what_the_restore_tool_verifies(self):
        state = self.state()
        self.assertEqual(state["serial"], "TRWU8J8G")
        result = restore.verify(BASELINE, state, state)
        self.assertTrue(result["passed"], result)
        self.assertFalse(result["boot_id_changed"])
        for name, after in (("after_lease_free", self.state(lease="held")), ("after_runtime_idle", self.state(status="active")),
                            ("native_state_unchanged", self.state(native=NATIVE + "/dev/sda1 /mnt vfat rw 0 0\n"))):
            with self.subTest(name):
                self.assertFalse(restore.verify(BASELINE, state, after)["checks"][name])

    def test_a_clean_reboot_passes_and_the_runner_rerecords_the_baseline(self):
        before = self.state()
        native = NATIVE.replace("boot_id=boot\n", "boot_id=boot-2\n", 1)
        health = {"target": {"connection": {"target_id": run.TARGET_ID, "boot_id": "boot-2"},
                             "artifacts": {"image_sha256": "i" * 64},
                             "software": {"active_bundle": "k" * 64}}}
        after = run.compose_state(health, {"ready": True}, {"state": "idle"}, {"state": "free"}, native)
        self.assertTrue(restore.verify(BASELINE, before, after)["passed"])
        session = run.Session.__new__(run.Session)
        session.dry = False
        session.logging = False
        session.commands = []
        session.out = self.tmp / "evidence"
        (session.out / "out").mkdir(parents=True)
        session.baseline = json.loads((self.tmp / "baseline.json").read_text())
        session.restore = restore
        session.results = {"baseline": {"boot_id": "boot"}}
        session.args = mock.Mock(head="a" * 40, restore_tool=ROOT / "scripts/de25_restore.py")
        (session.out / "out" / "baseline-before.json").write_text(json.dumps(before))
        (session.out / "out" / "baseline-after.json").write_text(json.dumps(after))
        with quiet():
            passed, failed = session.verify_restore(
                "baseline-before.json", "baseline-after.json", "restore-verification.json")
        self.assertTrue(passed, failed)
        record = json.loads((self.tmp / "baseline.json").read_text())
        self.assertEqual(record["boot_id"], "boot-2")
        self.assertEqual(record["baseline_state_sha256"], after["native_sha256"])
        self.assertTrue(list(self.tmp.glob("baseline.before-boot-rerecord-*.json")))
        self.assertEqual(session.results["baseline"]["boot_id"], "boot-2")

    def test_another_cards_mac_is_not_j8g(self):
        self.assertEqual(self.state(native=NATIVE.replace(run.MAC, "02:8e:2a:b1:d3:bd"))["serial"], "")
        self.assertEqual(self.state(native="")["serial"], "")

    def test_the_state_command_is_the_one_the_baseline_was_hashed_over(self):
        self.assertEqual(run.NATIVE, "printf 'boot_id='; cat /proc/sys/kernel/random/boot_id; printf '\\nkernel='; "
                         "uname -r; printf '\\nmac='; cat /sys/class/net/eth0/address; printf '\\nmounts\\n'; "
                         "awk '$2==\"/\" || $2==\"/media/fat\" || $2==\"/run/fogcast/fesdata3\"' /proc/mounts")

    def test_the_restore_check_is_retried_and_without_a_pre_state_checks_the_post_state_alone(self):
        session = run.Session(self.args())
        session.snapshot = mock.Mock(return_value={})
        session.verify_restore = mock.Mock(side_effect=[(False, "after_lease_free"), (False, "after_lease_free"), (True, "")])
        with quiet(), mock.patch.object(run.time, "sleep") as sleep:
            self.assertEqual(session.settle(), (True, ""))
        self.assertEqual(session.verify_restore.call_count, 3)
        self.assertEqual(sleep.call_count, 2)
        session.verify_restore.assert_called_with("baseline-after.json", "baseline-after.json", "restore-verification.json")
        session.before = True
        session.verify_restore = mock.Mock(return_value=(False, "after_bundle"))
        with quiet(), mock.patch.object(run.time, "sleep"):
            self.assertEqual(session.settle(), (False, "after_bundle"))
        self.assertEqual(session.verify_restore.call_count, run.RESTORE_TRIES)
        session.verify_restore.assert_called_with("baseline-before.json", "baseline-after.json", "restore-verification.json")

    def test_only_a_package_this_run_put_on_the_kit_is_removed(self):
        def session(before, after, **changes):
            made = run.Session(self.args(**changes))
            made.admitted, made.on_kit_before = True, before
            made.kit_packages = mock.Mock(side_effect=[set(item) for item in after])
            made.http = mock.Mock(return_value={})
            return made
        with quiet():
            unknown = session(None, [])
            self.assertIn("not known", unknown.remove_package())
            unknown.http.assert_not_called()
            there = session(True, [])
            self.assertIn("before this run", there.remove_package())
            there.http.assert_not_called()
            kept = session(False, [], keep_installed=True)
            self.assertEqual(kept.remove_package(), "")
            kept.http.assert_not_called()
            never = session(False, [[]])
            self.assertEqual(never.remove_package(), "")
            never.http.assert_not_called()
            removed = session(False, [[PACKAGE_ID], []])
            self.assertEqual(removed.remove_package(), "")
            removed.http.assert_called_once_with("DELETE", "/api/v1/target/core-packages/" + PACKAGE_ID, None, 60)
            refused = session(False, [[PACKAGE_ID]])
            refused.http.return_value = {"error": 409, "body": "selected"}
            self.assertIn("left installed", refused.remove_package())


    def test_an_unreadable_package_list_does_not_stop_the_run(self):
        session = run.Session(self.args())
        session.bench, session.fog = self.tmp / "bench.img", mock.Mock()
        session.fogcast = "fogcast"
        session.http = mock.Mock(return_value={"error": 501, "body": "unavailable"})
        session.fog.cli.side_effect = [(0, {"package_id": PACKAGE_ID}, ""),
                                       (0, {"state": "compatible", "target_id": run.TARGET_ID}, ""),
                                       (0, {"media_id": run.BENCH_SHA}, "")]
        (self.tmp / "evidence/out").mkdir(parents=True)
        with quiet():
            session.admit()
        self.assertIsNone(session.on_kit_before)
        self.assertIn("will not be removed", session.notes[0])
        session.fog.cli.side_effect = [(0, {"package_id": PACKAGE_ID}, ""), (0, {"state": "incompatible"}, "")]
        with quiet(), self.assertRaisesRegex(run.Abort, "refuses the package"):
            session.admit()
        self.assertEqual(session.fog.cli.call_count, 5)      # no disk was imported after the refusal

    def test_the_private_library_which_holds_the_fixture_is_outside_the_evidence_and_removed(self):
        session = run.Session(self.args())
        session.claimed, session.baseline, session.before = True, BASELINE, True
        session.host = mock.Mock(pid=1)
        session.library = self.tmp / "library"
        (session.library / "fogcast").mkdir(parents=True)
        (session.library / "fogcast/library.sqlite3").write_bytes(b"bench.img")
        session.config = self.tmp / "config.toml"
        session.config.write_text('agent = "secret"')
        session.settle = mock.Mock(return_value=(True, ""))
        with quiet():
            self.assertEqual(session.finish(None), 1)        # nothing measured, the kit released
        self.assertFalse(session.library.exists())
        self.assertFalse(session.config.exists())
        self.assertIn(run.FREE, self.headings()[-1])


class Keyboard(Fixture):
    def test_a_key_the_host_does_not_acknowledge_ends_the_arm(self):
        session = run.Session(self.args())
        session.input = "input"
        session.http = mock.Mock(return_value={"ok": True})
        session.tap("shift+period")
        method, path, body, _ = session.http.call_args.args
        self.assertEqual((method, path, body["session_id"], body["modifiers"]), ("POST", "/api/v1/session/input/tap", "input", 2))
        session.http.return_value = {"error": 409}
        with self.assertRaisesRegex(run.Abort, "not acknowledged"):
            session.tap("y")

    def test_a_session_that_ends_during_a_wait_ends_the_arm(self):
        session = run.Session(self.args())
        session.http = mock.Mock(return_value={"state": "active", "game_id": "game"})
        with quiet(), mock.patch.object(run, "POLL_SECONDS", 0.01):
            session.wait(0.03, "the demo", "game")
            self.assertGreaterEqual(session.http.call_count, 1)
            session.http.return_value = {"state": "idle"}
            with self.assertRaisesRegex(run.Abort, "no longer this run's Quake"):
                session.wait(0.03, "the demo", "game")
            session.http.return_value = {"state": "active", "game_id": "another"}
            with self.assertRaises(run.Abort):
                session.wait(0.03, "the demo", "game")

    def test_an_arm_sends_no_key_between_the_timedemo_and_the_end_of_its_wait(self):
        class Clock:
            now = 1000.0

            def monotonic(self):
                return self.now

            def sleep(self, seconds):
                self.now += seconds
        clock = Clock()
        session = run.Session(self.args(boot_wait=60, ready_wait=120, demo_wait=300, exit_wait=30))
        session.fogcast, taps, calls = "fogcast", [], []

        def http(method, path, data, timeout):
            calls.append((method, path))
            if path.endswith("/tap"):
                taps.append((clock.now, data["event"]["Code"]))
                return {"ok": True}
            if path.endswith("/launch"):
                session.live = "active"
                return {"state": "active"}
            if path.endswith("/stop"):
                session.live = "idle"
                return {}
            if path.endswith("/input"):
                return {"state": "attached", "ready": True, "session_id": "input"}
            return {"state": session.live, "game_id": "game", "target_id": run.TARGET_ID,
                    "core_package": {"package_id": PACKAGE_ID, "generation": 1}}
        session.http = http
        session.fog = mock.Mock(cli=mock.Mock(return_value=(0, {"game_id": "game"}, "")))
        session.kit = mock.Mock(return_value="")
        session.readback = mock.Mock()
        with quiet(), mock.patch.object(run.time, "monotonic", clock.monotonic), \
                mock.patch.object(run.time, "sleep", clock.sleep):
            session.arm("sound_off")
        session.kit.assert_called_once_with("test ! -e " + run.delta_directory("game"), timeout=20, tries=2)
        self.assertGreaterEqual(taps[0][0] - 1000.0, 60)
        enter = run.conformance.key_tap("enter")[0]
        enters = [at for at, code in taps if code == enter]
        self.assertEqual(len(enters), 9)                 # five DOS lines, the timedemo, the mode query, quit, clock b
        demo = enters[5]
        after = min(at for at, _ in taps if at > demo)
        self.assertGreaterEqual(after - demo, 300)
        self.assertGreaterEqual(demo - enters[4], 120)
        record = session.arms["sound_off"]
        self.assertGreater(record["host_bracket_seconds"], 300 + 120)
        self.assertEqual(calls[-2][1], "/api/v1/session/stop")
        self.assertFalse(session.launched)
        session.readback.assert_called_once_with("sound_off", record)

    def test_escape_goes_before_dos_text_and_never_into_quake(self):
        session = run.Session(self.args())
        session.tap = mock.Mock()
        with quiet(), mock.patch.object(run.time, "sleep") as sleep:
            session.type_text("cd marks", pace=run.DOS_KEY_SECONDS, escape=True)
            self.assertEqual([call.args[0] for call in session.tap.call_args_list][:3], ["escape", "c", "d"])
            self.assertEqual(session.tap.call_args_list[-1].args[0], "enter")
            session.tap.reset_mock()
            session.type_text("y", pace=run.QUAKE_KEY_SECONDS, enter=False)
            self.assertEqual([call.args[0] for call in session.tap.call_args_list], ["y"])
        self.assertIn(mock.call(run.QUAKE_KEY_SECONDS), sleep.call_args_list)


if __name__ == "__main__":
    unittest.main()
