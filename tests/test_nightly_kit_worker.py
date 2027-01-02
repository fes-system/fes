from contextlib import redirect_stderr, redirect_stdout
import importlib.util
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile
import unittest
from unittest.mock import patch

from tests import family_recipes

SCRIPTS = Path(__file__).resolve().parents[1] / "scripts"
sys.path.insert(0, str(SCRIPTS))
import nightly_qualification as nq
spec = importlib.util.spec_from_file_location("nightly_kit_worker", SCRIPTS / "powerboat/nightly-kit-worker.py")
worker = importlib.util.module_from_spec(spec)
REAL_RUN = subprocess.run
_IMPORT_HOME = tempfile.TemporaryDirectory()
with patch.object(Path, "home", return_value=Path(_IMPORT_HOME.name)):
    spec.loader.exec_module(worker)
CANDIDATE_ARGUMENTS_SOURCE = Path(worker.candidate_arguments.__code__.co_filename).resolve()
REAL_SUBPROCESS_RUN = subprocess.run
REAL_SUBPROCESS_CHECK_OUTPUT = subprocess.check_output
REAL_PATH = os.environ.get("PATH", os.defpath)


setUpModule, tearDownModule = family_recipes.registered(lambda: nq.recipes)


class SimulatedClock:
    def __init__(self):
        self.now = 0.0
        self.sleeps = []
        self.on_sleep = None

    def monotonic(self):
        return self.now

    def sleep(self, seconds):
        self.sleeps.append(seconds)
        self.now += seconds
        if self.on_sleep:
            self.on_sleep(len(self.sleeps), seconds)


class NightlyKitWorkerTest(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        root = Path(self.temporary.name)
        self.home = root / "home"
        self.home.mkdir()
        self.base = self.home / ".local/share/fes-qualification"
        self.repo = self.home / "fes"
        self.queue = self.home / "lander-hilq"
        self.clock = SimulatedClock()
        self.driver_calls = []
        self.pool_calls = []
        self.driver_envs = []
        self.driver_builds = []
        self.driver_effect = self.pass_driver
        self.checker_result = None
        self.client_inspected_package = None
        self.request = None
        self.binding = None
        self.config_count = 0

        environment = patch.dict(os.environ, {"HOME": str(self.home)}, clear=True)
        environment.start()
        self.addCleanup(environment.stop)
        for name, value in (("BASE", self.base), ("REPO", self.repo), ("QUEUE", self.queue)):
            p = patch.object(worker, name, value)
            p.start()
            self.addCleanup(p.stop)
        monotonic = patch.object(worker.time, "monotonic", self.clock.monotonic)
        sleep = patch.object(worker.time, "sleep", self.clock.sleep)
        monotonic.start()
        sleep.start()
        self.addCleanup(monotonic.stop)
        self.addCleanup(sleep.stop)
        switch = patch.object(worker.de25_pool, "SWITCH_FILE", self.home / "no-de25-hdmi-switch")
        switch.start()
        self.addCleanup(switch.stop)
        # Until the fixture installs its own ledgers, discover the pool's
        # test defaults even on a worker that hosts additional live kits.
        ledgers = patch.object(worker.de25_pool, "DEFAULT_KIT_STATUS_DIR", self.home / "kit-status")
        ledgers.start()
        self.addCleanup(ledgers.stop)
        self._patch(worker, "fetch", side_effect=self.fetch)
        self._patch(worker, "candidate_arguments", side_effect=self.candidate_arguments)
        self._patch(worker.subprocess, "run", side_effect=self.subprocess_run)
        self._patch(worker.subprocess, "check_output", side_effect=self.check_output)
        # Every DE10 run builds its FogCast client; tests stand in for the Go build.
        self.real_stage_fogcast_client = worker.stage_fogcast_client
        self._patch(worker, "stage_fogcast_client", side_effect=self.stage_client)

    def _patch(self, obj, name, **kwargs):
        p = patch.object(obj, name, **kwargs)
        self.addCleanup(p.stop)
        return p.start()

    def configure(self, board="de10-nano", kits=("B", "A"), core="fes.pong", video=None):
        self.config_count += 1
        head = "a" * 40
        self.request = {
            "main": head,
            "board": board,
            "core": core,
            "build": f"{self.config_count:064x}",
            "inputs": f"{self.config_count:064x}",
            "package_id": "c" * 64,
            "prepared_sha256": "d" * 64,
            "archive_sha256": "e" * 64,
            "hil": {"kits": list(kits), "check": None},
        }
        if video is not None:
            self.request["hil"]["video"] = video
        simulation = {
            "main": head,
            "run_url": "https://github.com/fes-system/fes/actions/runs/1/attempts/1",
        }
        simulation_raw = json.dumps(simulation).encode()
        self.request["simulations_sha256"] = worker.sha(simulation_raw)
        self.binding = worker.sha(worker.canonical(self.request))
        folder = self.base / "runs" / self.binding
        build = folder / ("main-" + head[:8])
        build.mkdir(parents=True)
        prepared = {"sources": {"misteross": head}, "core_id": core}
        (build / "prepared.json").write_text(json.dumps(prepared))
        (build / "simulations.json").write_bytes(simulation_raw)
        platform = board.replace("-", "_")
        with tarfile.open(build / "core.fcore", "w") as archive:
            data = f'[target]\nplatform = "{platform}"\n[core]\nid = "{core}"\n'.encode()
            info = tarfile.TarInfo("manifest.toml")
            info.size = len(data)
            archive.addfile(info, io.BytesIO(data))
        self.kit_status = self.home / "kit-status"
        self.kit_status.mkdir(exist_ok=True)
        self.ledger_paths = {}
        for kit in worker.concrete_kits(board, kits):
            ledger = (f"de25-{worker.DE25_SERIALS[kit]}-STATUS.md" if kit in worker.DE25_SERIALS
                      else f"kit{kit}-STATUS.md")
            path = self.kit_status / ledger
            path.write_text(f"## KIT {kit} CLAIMED by test\n")
            self.ledger_paths[kit] = path
        return folder, build

    def set_status(self, kit, heading):
        self.ledger_paths[kit].write_text(heading + "\n")

    def fetch(self, relative):
        self.assertEqual(relative, "requests/" + self.binding)
        return worker.canonical({"request": self.request})

    def candidate_arguments(self, prepared, provenance, **kwargs):
        if self.request.get("native") is not None:
            self.assertEqual(kwargs, {"native": self.request["native"]})
        else:
            self.assertEqual(kwargs, {})
        provenance.update({key: self.request[key] for key in
                           ("package_id", "prepared_sha256", "archive_sha256")})

    def check_output(self, argv, **kwargs):
        if "core-inspect" in argv:
            package_id = (self.request["package_id"] if self.client_inspected_package is None
                          else self.client_inspected_package)
            return json.dumps({"package_id": package_id}).encode()
        if "--paginate" in argv:
            return b"completed"
        return json.dumps({
            "head_sha": self.request["main"],
            "head_branch": "main",
            "path": ".github/workflows/nightly.yml",
            "event": "schedule",
        }).encode()

    def subprocess_run(self, argv, **kwargs):
        if argv[0] == "git":
            return subprocess.CompletedProcess(argv, 0)
        if argv[0] == sys.executable and argv[-1] == "--preflight":
            return subprocess.CompletedProcess(argv, 0)
        env = kwargs.get("env", {})
        kit_index = 1
        if len(argv) > 1 and argv[1] == worker.de25_pool.__file__:
            split = argv.index("--run") + 1
            self.pool_calls.append(argv[2:split - 1])
            serial = self.pool_claim(argv[2:split - 1])
            if serial is None:
                return subprocess.CompletedProcess(argv, 124)
            argv = argv[split:]
            self.assertEqual((argv[0], Path(argv[1]).name, argv[2]), ("bash", "hil-de25-watch.sh", "POOL"))
            kit = worker._de25_kit_maps()[0][serial]
            kit_index = 2
            (Path(argv[6]) / "claimed-kit").write_text(kit + "\n")
        else:
            self.assertEqual(Path(argv[0]).name, "hil-core.sh")
            kit = argv[1]
        self.driver_envs.append(env)
        self.driver_builds.append(Path(argv[kit_index + 3]))
        evidence = Path(argv[kit_index + 4])
        self.driver_calls.append(kit)
        returncode = self.driver_effect(kit, evidence, len(self.driver_calls))
        if env.get("FES_NIGHTLY_CHECKER") and returncode == 0:
            result = self.checker_result or {"verdict": "PASS", "package_id": self.request["package_id"]}
            (evidence / "out/hil-check.json").write_text(json.dumps(result))
        return subprocess.CompletedProcess(argv, returncode)

    def pool_claim(self, options):
        """Stand in for de25_pool.py --run: its own routing, over the test's ledgers."""
        need = options[options.index("--needs-video") + 1]
        only = options[options.index("--kit") + 1] if "--kit" in options else None
        boards = worker.de25_pool.discover_boards(self.kit_status)
        for serial in worker.de25_pool._ticket_candidates(False if need == "no" else need, only, boards=boards,
                                                          joined_kits="--joined-kits" in options):
            ledger = boards[serial]["status"]
            if ledger.exists() and "KIT D25 FREE" in ledger.read_text():
                return serial
        if "--wait-timeout" in options:
            self.clock.now += float(options[options.index("--wait-timeout") + 1])
        return None

    def write_driver_result(self, evidence, verdict="PASS", returncode=0, identity=None):
        (evidence / "verdict").write_text(verdict + "\n")
        if verdict == "PASS":
            out = evidence / "out"
            out.mkdir()
            result = {
                "verdict": "PASS",
                "kit": identity or evidence.name.split("-")[0],
                "head": self.request.get("package_revision", self.request["main"]),
                "package_id": self.request["package_id"],
            }
            filename = ("menu-result.json" if result["kit"] in worker.DE25_SERIALS and self.request["core"] == "fes.menu"
                        else "result.json")
            (out / filename).write_text(json.dumps(result))
        return returncode

    def pass_driver(self, kit, evidence, call_number):
        return self.write_driver_result(evidence, identity=kit)

    def stage_client(self, revision, root):
        root.mkdir(parents=True)
        client = root / "fogcast"
        client.write_bytes(b"a source-bound pc386 client")
        client.chmod(0o755)
        return client

    def invoke(self):
        stdout, stderr = io.StringIO(), io.StringIO()
        try:
            with redirect_stdout(stdout), redirect_stderr(stderr):
                raw = worker.accept(self.binding)
            error = None
        except Exception as caught:
            raw, error = None, caught
        return raw, error, stdout.getvalue(), stderr.getvalue()

    def test_environment_defaults_overrides_zero_and_invalid_values(self):
        self.assertEqual(CANDIDATE_ARGUMENTS_SOURCE, (SCRIPTS / "core_dev_accept.py").resolve())
        with patch.dict(os.environ, {}, clear=True):
            self.assertEqual(worker.kit_wait_settings(), (8 * 3600, 60))
        with patch.dict(os.environ, {
            "FES_NIGHTLY_KIT_WAIT_SECONDS": "125",
            "FES_NIGHTLY_KIT_POLL_SECONDS": "7",
        }, clear=True):
            self.assertEqual(worker.kit_wait_settings(), (125, 7))
        with patch.dict(os.environ, {"FES_NIGHTLY_KIT_WAIT_SECONDS": "0"}, clear=True):
            self.assertEqual(worker.kit_wait_settings(), (0, 60))
        for name, value in (
            ("FES_NIGHTLY_KIT_WAIT_SECONDS", "abc"),
            ("FES_NIGHTLY_KIT_WAIT_SECONDS", "-1"),
            ("FES_NIGHTLY_KIT_POLL_SECONDS", "1.5"),
            ("FES_NIGHTLY_KIT_POLL_SECONDS", "0"),
            ("FES_NIGHTLY_KIT_POLL_SECONDS", "-2"),
        ):
            with self.subTest(name=name, value=value), patch.dict(os.environ, {name: value}, clear=True):
                with self.assertRaisesRegex(ValueError, name):
                    worker.kit_wait_settings()

    def test_free_on_first_check_runs_once_without_sleep_and_logs_to_stderr(self):
        self.configure(kits=("B", "A"))
        self.set_status("B", "## KIT B FREE")
        raw, error, stdout, stderr = self.invoke()
        self.assertIsNone(error)
        self.assertEqual(self.driver_calls, ["B"])
        self.assertEqual(self.clock.sleeps, [])
        self.assertEqual(stdout, "")
        self.assertEqual(json.loads(raw)["kit"], "B")
        self.assertIn("wait start: kits=B, A timeout=28800s", stderr)
        self.assertIn("kit B is FREE", stderr)

    def test_busy_kit_is_rechecked_until_free(self):
        self.configure(kits=("B",))
        os.environ["FES_NIGHTLY_KIT_WAIT_SECONDS"] = "5"
        os.environ["FES_NIGHTLY_KIT_POLL_SECONDS"] = "1"
        self.clock.on_sleep = lambda count, seconds: self.set_status("B", "## KIT B FREE") if count == 2 else None
        raw, error, _, stderr = self.invoke()
        self.assertIsNone(error)
        self.assertEqual(json.loads(raw)["kit"], "B")
        self.assertEqual(self.clock.sleeps, [1, 1])
        self.assertEqual(self.driver_calls, ["B"])

    def test_never_free_times_out_with_clipped_final_sleep_and_read_only_ledger(self):
        self.configure(kits=("B",))
        os.environ["FES_NIGHTLY_KIT_WAIT_SECONDS"] = "5"
        os.environ["FES_NIGHTLY_KIT_POLL_SECONDS"] = "2"
        path = self.ledger_paths["B"]
        original_bytes = path.read_bytes()
        original_open = Path.open
        ledger_modes = []

        def track_ledger_open(target, mode="r", *args, **kwargs):
            if target == path:
                ledger_modes.append(mode)
            return original_open(target, mode, *args, **kwargs)

        with patch.object(Path, "open", new=track_ledger_open):
            raw, error, _, stderr = self.invoke()
        self.assertIsNone(raw)
        self.assertIsInstance(error, ValueError)
        self.assertEqual(str(error), "designated kits unavailable")
        self.assertEqual(self.clock.sleeps, [2, 2, 1])
        self.assertLessEqual(sum(self.clock.sleeps), 5)
        self.assertEqual(ledger_modes, ["r"] * 4)
        self.assertEqual(path.read_bytes(), original_bytes)
        self.assertEqual(self.driver_calls, [])
        self.assertIn("wait timed out after 5s", stderr)

    def test_zero_wait_does_not_queue(self):
        self.configure(board="de25-nano", kits=("DE25",), core="fes.menu")
        os.environ["FES_NIGHTLY_KIT_WAIT_SECONDS"] = "0"
        raw, error, _, _ = self.invoke()
        self.assertIsNone(raw)
        self.assertEqual(str(error), "designated kits unavailable")
        self.assertEqual(self.clock.sleeps, [])
        self.assertEqual(self.pool_calls, [["--owner", "nightly-fes.menu", "--needs-video", "hdmi"]])

    def test_de25_cell_joins_the_fifo_queue_and_waits_its_turn(self):
        self.configure(board="de25-nano", kits=("DE25",), core="fes.menu")
        self.set_status("CBL", "## KIT D25 FREE")  # CBL cannot capture HDMI.
        self.set_status("D25", "## KIT D25 IN USE")
        raw, error, stdout, stderr = self.invoke()
        self.assertIsNone(raw)
        self.assertEqual(str(error), "designated kits unavailable")
        self.assertEqual(self.pool_calls, [["--owner", "nightly-fes.menu", "--needs-video", "hdmi",
                                            "--wait", "--wait-timeout", "28800.0"]])
        self.assertEqual(self.clock.sleeps, [])  # One ticket holds the place; no polling.
        self.assertEqual((self.driver_calls, stdout), ([], ""))
        self.assertIn("queueing for a DE25 kit: video=hdmi", stderr)

    def test_de25_not_started_rejoins_the_queue_at_most_three_times(self):
        self.configure(board="de25-nano", kits=("DE25",), core="fes.pc386")
        self.set_status("CBL", "## KIT D25 FREE")
        self.driver_effect = lambda kit, evidence, call: self.write_driver_result(
            evidence, "PASS" if call == 2 else "NOTSTARTED", identity=kit)
        raw, error, _, _ = self.invoke()
        self.assertIsNone(error)
        self.assertEqual(self.driver_calls, ["CBL", "CBL"])
        self.assertTrue(json.loads(raw)["evidence_dir"].endswith("/DE25-2"))

    def test_de25_stops_after_three_runs_that_did_not_start(self):
        self.configure(board="de25-nano", kits=("DE25",), core="fes.pc386")
        self.set_status("CBL", "## KIT D25 FREE")
        self.driver_effect = lambda kit, evidence, call: self.write_driver_result(evidence, "NOTSTARTED")
        raw, error, _, _ = self.invoke()
        self.assertIsNone(raw)
        self.assertIn("3 kit runs did not start", str(error))
        self.assertEqual(self.driver_calls, ["CBL"] * 3)

    def run_real_pool(self, core_script):
        """Run a DE25 cell through the real pool and watcher around a stand-in kit runner."""
        self.configure(board="de25-nano", kits=("CBL",), core="fes.pc386")
        root = Path(self.temporary.name) / "pool"
        for name in ("status", "locks", "baselines", "queue", "watch"):
            (root / name).mkdir(parents=True)
        ledger = root / "status/de25-TRWU8CBL-STATUS.md"
        ledger.write_text("## KIT D25 FREE (baseline verified)\n")
        lw_start = root / "lw-start"
        lw_start.write_text(f'#!/bin/bash\nshift 3\n"$@"\necho OK > {root}/watch/result.txt\necho {root}/watch\n')
        core = root / "core.sh"
        core.write_text(core_script)
        for script in (lw_start, core):
            script.chmod(0o755)

        def run(argv, **kwargs):
            if len(argv) > 1 and argv[1] == worker.de25_pool.__file__:
                kwargs["env"] = dict(
                    kwargs["env"], DE25_KIT_STATUS_DIR=str(root / "status"), DE25_LOCKS_DIR=str(root / "locks"),
                    DE25_BASELINES_DIR=str(root / "baselines"), DE25_QUEUE_DIR=str(root / "queue"),
                    DE25_KSSH="/bin/false", LW_START=str(lw_start), FES_NIGHTLY_HIL_DE25_CORE=str(core),
                    TEST_PACKAGE=self.request["package_id"], TEST_LEDGER=str(ledger))
                return REAL_RUN(argv, **kwargs)
            return self.subprocess_run(argv, **kwargs)
        with patch.object(worker.subprocess, "run", side_effect=run):
            raw, error, _, stderr = self.invoke()
        self.assertEqual(list((root / "queue").glob("*.json")), [])
        return raw, error, stderr, ledger

    def test_de25_cell_runs_through_the_real_pool_and_watcher(self):
        raw, error, stderr, ledger = self.run_real_pool('''#!/bin/bash
set -e
[ "$DE25_POOL_HELD $DE25_SERIAL $C_KIT" = "1 TRWU8CBL $1" ]
mkdir -p "$5/out"
printf '{"verdict":"PASS","kit":"%s","head":"%s","package_id":"%s"}' "$1" "$3" "$TEST_PACKAGE" > "$5/out/result.json"
echo PASS > "$5/verdict"
echo "## KIT D25 FREE (baseline verified) — restored" >> "$TEST_LEDGER"
''')
        self.assertIsNone(error, stderr)
        self.assertEqual(json.loads(raw)["kit"], "TRWU8CBL")
        self.assertIn("requested_by=nightly-fes.pc386", ledger.read_text())
        # The pool must accept the run's evidence and leave the kit released.
        self.assertTrue(ledger.read_text().rstrip().endswith("FREE (baseline verified) — restored"), ledger.read_text())

    def test_de25_run_that_never_started_releases_the_kit(self):
        _, error, _, ledger = self.run_real_pool('#!/bin/bash\necho NOTSTARTED > "$5/verdict"\nexit 3\n')
        self.assertIn("3 kit runs did not start", str(error))
        self.assertNotIn("RESTORE_INCOMPLETE", ledger.read_text())
        self.assertIn("FREE (baseline verified)", ledger.read_text().rstrip().splitlines()[-1])

    def test_de25_kit_library_newer_than_the_software_holds_the_cell(self):
        _, error, _, ledger = self.run_real_pool('''#!/bin/bash
mkdir -p "$5/out"
echo "needs software: the kit games library is catalog schema 35; kit software from 36f84dec7b1a opens schema 33 at most" > "$5/out/needs-software.txt"
echo NEEDSSOFTWARE > "$5/verdict"
exit 3
''')
        self.assertIsInstance(error, worker.NeedsImage)
        self.assertIn("catalog schema 35", str(error))
        self.assertIn("kit CBL left unchanged", str(error))
        self.assertNotIn("RESTORE_INCOMPLETE", ledger.read_text())
        self.assertIn("FREE (baseline verified)", ledger.read_text().rstrip().splitlines()[-1])

    def test_result_is_kept_when_the_farm_hangs_up(self):
        self.configure(board="de25-nano", kits=("DE25",), core="fes.pc386")
        self.set_status("CBL", "## KIT D25 FREE")

        class Closed(io.StringIO):
            def write(self, text):
                raise BrokenPipeError
        with redirect_stderr(Closed()):
            raw = worker.accept(self.binding)
        self.assertEqual((self.base / "runs" / self.binding / "pass.json").read_bytes(), raw)

    def test_explicit_de25_kit_is_passed_to_the_pool(self):
        for requested in ("TRWU8CBL", "CBL"):
            with self.subTest(requested=requested):
                self.driver_calls.clear()
                self.pool_calls.clear()
                self.configure(board="de25-nano", kits=(requested,), core="fes.pc386")
                self.set_status("CBL", "## KIT D25 FREE")
                raw, error, _, _ = self.invoke()
                self.assertIsNone(error)
                self.assertEqual(json.loads(raw)["kit"], "TRWU8CBL")
                self.assertEqual(self.pool_calls[0][4:6], ["--kit", "TRWU8CBL"])

    def test_no_video_de25_prefers_cbl_while_capture_is_on_j8g(self):
        for env in ({}, {"DE25_HDMI_SWITCH": "J8G"}):
            with self.subTest(env=env), patch.dict(os.environ, env):
                self.driver_calls.clear()
                self.configure(board="de25-nano", kits=("DE25",), core="fes.menu", video=False)
                self.set_status("CBL", "## KIT D25 FREE")
                self.set_status("D25", "## KIT D25 FREE")
                raw, error, _, stderr = self.invoke()
                self.assertIsNone(error)
                self.assertEqual(json.loads(raw)["kit"], "TRWU8CBL")
                self.assertEqual(self.driver_calls, ["CBL"])
                self.assertIn("wait start: kits=CBL, D25 ", stderr)

    def test_no_video_prefers_j8g_when_capture_switch_is_on_cbl(self):
        self.configure(board="de25-nano", kits=("DE25",), core="fes.menu", video=False)
        self.set_status("CBL", "## KIT D25 FREE")
        self.set_status("D25", "## KIT D25 FREE")
        with patch.dict(os.environ, {"DE25_HDMI_SWITCH": "CBL", "DE25_NO_CAPTURE_KITS": ""}):
            raw, error, _, stderr = self.invoke()
        self.assertIsNone(error)
        self.assertEqual(json.loads(raw)["kit"], "TRWU8J8G")
        self.assertEqual(self.driver_calls, ["D25"])

    def test_busy_b_then_free_a_uses_a_and_both_free_uses_b_first(self):
        # A DE10 type request still falls through from busy B to free A.
        self.configure(kits=("DE10",))
        self.set_status("B", "## KIT B IN USE")
        self.set_status("A", "## KIT A FREE")
        raw, error, _, _ = self.invoke()
        self.assertIsNone(error)
        self.assertEqual(json.loads(raw)["kit"], "A")
        self.assertEqual(self.driver_calls, ["A"])

        self.driver_calls.clear()
        self.configure(kits=("B", "A"))
        self.set_status("B", "## KIT B FREE")
        self.set_status("A", "## KIT A FREE")
        raw, error, _, _ = self.invoke()
        self.assertIsNone(error)
        self.assertEqual(json.loads(raw)["kit"], "B")
        self.assertEqual(self.driver_calls, ["B"])

    def test_de10_overlay_links_every_installed_driver_helper(self):
        self.configure(kits=("B",))
        self.set_status("B", "## KIT B FREE")
        self.queue.mkdir()
        for name in ("hil_host.py", "hil_private.py", "hil_private.sh", "hil_private.sh.bak-1", "hilcore.py"):
            (self.queue / name).write_text(name)
        _, error, _, _ = self.invoke()
        self.assertIsNone(error)
        overlay = Path(self.driver_envs[0]["HILQ_HOME"])
        for name in ("hil_host.py", "hil_private.py", "hil_private.sh"):
            self.assertEqual((overlay / name).read_text(), name)
        self.assertFalse((overlay / "hil_private.sh.bak-1").is_symlink())
        self.assertEqual((overlay / "hilcore.py").resolve().name, "nightly-de10-smoke.py")

    def test_notstarted_keeps_waiting_and_driver_time_uses_same_deadline(self):
        self.configure(kits=("B",))
        self.set_status("B", "## KIT B FREE")
        os.environ["FES_NIGHTLY_KIT_WAIT_SECONDS"] = "6"
        os.environ["FES_NIGHTLY_KIT_POLL_SECONDS"] = "5"

        def notstarted_then_pass(kit, evidence, call_number):
            if call_number == 1:
                self.write_driver_result(evidence, verdict="NOTSTARTED")
                self.clock.now += 4
                return 0
            return self.write_driver_result(evidence, identity=kit)

        self.driver_effect = notstarted_then_pass
        raw, error, _, stderr = self.invoke()
        self.assertIsNone(error)
        self.assertEqual(json.loads(raw)["kit"], "B")
        self.assertEqual(self.driver_calls, ["B", "B"])
        self.assertEqual(self.clock.sleeps, [2])

    def not_started_because(self, reason):
        def driver(kit, evidence, call_number):
            (evidence / "logs").mkdir()
            (evidence / "logs/driver.log").write_text(f"2026-12-23 DONE verdict=NOTSTARTED {reason}\n")
            return self.write_driver_result(evidence, verdict="NOTSTARTED", returncode=3)
        return driver

    def test_de10_setup_error_stops_after_three_runs_and_names_the_reason(self):
        self.configure(kits=("B", "A"))
        self.set_status("B", "## KIT B FREE")
        self.set_status("A", "## KIT A FREE")
        self.driver_effect = self.not_started_because("private host helper unavailable")
        _, error, _, _ = self.invoke()
        self.assertIn("3 kit runs did not start: private host helper unavailable", str(error))
        self.assertEqual(self.driver_calls, ["B", "A", "B"])

    def test_de10_kit_taken_by_another_job_is_waited_for(self):
        self.configure(kits=("B",))
        self.set_status("B", "## KIT B FREE")
        reasons = ["kit B lock held", "kit B paired lock held (/x)", "kit B not FREE: ## KIT B IN USE"] * 3

        def driver(kit, evidence, call_number):
            if call_number <= len(reasons):
                return self.not_started_because(reasons[call_number - 1])(kit, evidence, call_number)
            return self.write_driver_result(evidence, identity=kit)

        self.driver_effect = driver
        raw, error, _, _ = self.invoke()
        self.assertIsNone(error)
        self.assertEqual(json.loads(raw)["kit"], "B")
        self.assertEqual(len(self.driver_calls), 10)

    def test_de10_menu_needs_an_image_that_holds_it_and_claims_no_kit(self):
        self.configure(core="fes.menu", kits=("B",))
        self.set_status("B", "## KIT B FREE")
        self._patch(worker, "baseline_menu_package", return_value=("1" * 64, "f" * 64))
        raw, error, _, _ = self.invoke()
        self.assertIsNone(raw)
        self.assertIsInstance(error, worker.NeedsImage)
        self.assertIn("needs image: the DE10 kits' baseline image 11111111 boots MENU ffffffffffff", str(error))
        self.assertEqual(self.driver_calls, [])

    def test_de10_menu_runs_when_the_baseline_image_holds_it(self):
        self.configure(core="fes.menu", kits=("B",))
        self.set_status("B", "## KIT B FREE")
        self._patch(worker, "baseline_menu_package", return_value=("1" * 64, self.request["package_id"]))
        raw, error, _, _ = self.invoke()
        self.assertIsNone(error)
        self.assertEqual(json.loads(raw)["kit"], "B")
        self.assertEqual(self.driver_calls, ["B"])

    def test_baseline_menu_is_read_from_the_baseline_rootfs(self):
        image = "2" * 64
        self.queue.mkdir(parents=True)
        rootfs = self.home / "baselines" / ("image-" + image[:8]) / "rootfs.img"
        (self.queue / "current.json").write_text(json.dumps(dict(image_good=image, image_rootfs=str(rootfs))))
        selection = f'core_id = "fes.menu"\npackage_id = "{"3" * 64}"\n'.encode()
        reads = []

        def debugfs(argv, **kwargs):
            reads.append(argv)
            return selection
        worker.subprocess.check_output.side_effect = debugfs
        self.assertEqual(worker.baseline_menu_package(), (image, "3" * 64))
        self.assertEqual(reads, [["/sbin/debugfs", "-R", "cat " + worker.DE10_MENU_SELECTION, str(rootfs)]])
        for name, value, message in (("image_rootfs", str(self.home / "image-99999999/rootfs.img"), "not the baseline"),
                                     (None, None, "no readable MENU")):
            with self.subTest(message=message):
                if name:
                    (self.queue / "current.json").write_text(json.dumps({"image_good": image, name: value}))
                else:
                    (self.queue / "current.json").write_text(json.dumps(dict(image_good=image, image_rootfs=str(rootfs))))
                    selection = b""
                with self.assertRaisesRegex(ValueError, message):
                    worker.baseline_menu_package()

    def test_real_driver_failure_is_not_retried(self):
        for verdict, returncode in (("FAIL", 0), ("PASS", 1)):
            with self.subTest(verdict=verdict, returncode=returncode):
                self.clock.now = 0
                self.clock.sleeps.clear()
                self.driver_calls.clear()
                self.configure(kits=("B",))
                self.set_status("B", "## KIT B FREE")
                self.driver_effect = lambda kit, evidence, call, v=verdict, rc=returncode: self.write_driver_result(
                    evidence, verdict=v, returncode=rc, identity=kit)
                raw, error, _, _ = self.invoke()
                self.assertIsNone(raw)
                self.assertIsInstance(error, ValueError)
                self.assertIn("kit B failed, see", str(error))
                self.assertEqual(self.driver_calls, ["B"])
                self.assertEqual(self.clock.sleeps, [])

    def test_d25_reads_serial_bound_ledger_and_accepts_d25_heading(self):
        folder, _build = self.configure(board="de25-nano", kits=("TRWU8J8G",), core="fes.menu")
        self.request["hil"]["check"] = "scripts/pcxt_dos_hil_acceptance.py"
        self.request["hil"]["sha256"] = "f" * 64
        self.binding = worker.sha(worker.canonical(self.request))
        folder.rename(self.base / "runs" / self.binding)
        # The host test exercises hook dispatch without staging/running a kit
        # checker or invoking either hardware driver.
        self._patch(worker, "stage_hil_check", return_value=Path("/frozen/checker.py"))
        path = self.ledger_paths["D25"]
        self.assertEqual(path.name, "de25-TRWU8J8G-STATUS.md")
        self.set_status("D25", "## KIT D25 FREE")
        raw, error, _, stderr = self.invoke()
        self.assertIsNone(error)
        self.assertEqual(json.loads(raw)["kit"], "TRWU8J8G")
        self.assertEqual(self.driver_calls, ["D25"])
        env = self.driver_envs[0]
        self.assertEqual(env["FES_NIGHTLY_CORE"], "fes.menu")
        self.assertEqual(env["FES_NIGHTLY_CHECKER"], "/frozen/checker.py")
        self.assertEqual(Path(env["FES_NIGHTLY_HIL_DE25_CORE"]).name, "hil-de25-core.sh")
        self.assertEqual(env["DE25_RUN_DIR"], str(Path(env["C_OUT"]).parent))
        self.assertTrue(str(env["C_PKG"]).endswith(self.request["package_id"] + ".fcore"))

    def reuse_at_revision(self, folder, build, revision):
        """Turn the configured request into a reused package sealed at an older revision."""
        self.request["package_revision"] = revision
        self.binding = worker.sha(worker.canonical(self.request))
        build.rename(folder / ("main-" + revision[:8]))
        folder.rename(self.base / "runs" / self.binding)

    def test_reused_package_build_folder_names_the_recorded_revision(self):
        folder, build = self.configure()
        self.reuse_at_revision(folder, build, "b" * 40)
        self.set_status("A", "## KIT A FREE")
        raw, error, _, _ = self.invoke()
        self.assertIsNone(error)
        self.assertEqual([build.name for build in self.driver_builds], ["main-bbbbbbbb"])
        self.assertEqual(json.loads(raw)["smoke"]["head"], "b" * 40)

    def test_reused_package_is_checked_at_its_recorded_revision(self):
        folder, build = self.configure(board="de25-nano", kits=("TRWU8CBL",), core="fes.pc386")
        self.reuse_at_revision(folder, build, "b" * 40)
        git_calls = []
        driver = self.subprocess_run

        def run(argv, **kwargs):
            if argv[0] == "git":
                git_calls.append(argv)
            return driver(argv, **kwargs)
        worker.subprocess.run.side_effect = run
        self.set_status("CBL", "## KIT D25 FREE")
        raw, error, _, _ = self.invoke()
        self.assertIsNone(error)
        self.assertIn(["git", "-C", self.repo, "merge-base", "--is-ancestor", "b" * 40, "a" * 40], git_calls)
        env = self.driver_envs[0]
        self.assertEqual((env["C_HEAD"], env["LW_HEAD"]), ("b" * 40, "b" * 40))
        self.assertEqual(json.loads(raw)["smoke"]["head"], "b" * 40)

    def test_de25_kit_runs_the_policy_revisions_software(self):
        folder, build = self.configure(board="de25-nano", kits=("TRWU8CBL",), core="fes.pc386")
        self.request["policy_main"] = "c" * 40
        self.reuse_at_revision(folder, build, "b" * 40)
        self.set_status("CBL", "## KIT D25 FREE")
        # Older frozen checkouts export a validator without the native keyword.
        def legacy_validator(prepared, provenance=None, *, board=None):
            return self.candidate_arguments(prepared, provenance)
        with patch.object(worker, "candidate_arguments", side_effect=legacy_validator):
            raw, error, _, _ = self.invoke()
        self.assertIsNone(error)
        env = self.driver_envs[0]
        self.assertEqual((env["C_HEAD"], env["FES_NIGHTLY_SOFTWARE_HEAD"]), ("b" * 40, "c" * 40))
        smoke = json.loads(raw)["smoke"]
        self.assertEqual((smoke["head"], smoke["software_revision"]), ("b" * 40, "c" * 40))

    def test_reused_package_result_must_name_its_recorded_revision(self):
        folder, build = self.configure(board="de25-nano", kits=("TRWU8CBL",), core="fes.pc386")
        self.reuse_at_revision(folder, build, "b" * 40)
        # The driver reports the nightly main, not the package's revision.
        original = self.write_driver_result

        def stale(evidence, **kwargs):
            saved = self.request.pop("package_revision")
            try:
                return original(evidence, **kwargs)
            finally:
                self.request["package_revision"] = saved
        self.driver_effect = lambda kit, evidence, n: stale(evidence, identity=kit)
        self.set_status("CBL", "## KIT D25 FREE")
        raw, error, _, _ = self.invoke()
        self.assertIsNone(raw)
        self.assertIn("kit result identity mismatch", str(error))

    def test_invalid_package_revision_is_refused(self):
        folder, _build = self.configure(board="de25-nano", kits=("TRWU8CBL",), core="fes.pc386")
        self.request["package_revision"] = "not-a-sha"
        self.binding = worker.sha(worker.canonical(self.request))
        folder.rename(self.base / "runs" / self.binding)
        raw, error, _, _ = self.invoke()
        self.assertIsNone(raw)
        self.assertIn("invalid package revision", str(error))
        self.assertEqual(self.driver_calls, [])

    def test_distribution_request_must_match_its_simulation_receipt(self):
        folder, _build = self.configure()
        self.request["distribution"] = "d" * 40
        self.binding = worker.sha(worker.canonical(self.request))
        folder.rename(self.base / "runs" / self.binding)
        # The receipt is fes's own nightly's, which names no distribution commit.
        with patch.object(worker, "check_distribution"):
            raw, error, _, _ = self.invoke()
        self.assertIsNone(raw)
        self.assertIn("different distribution commits", str(error))
        self.assertEqual(self.driver_calls, [])

    def test_distribution_checkout_must_be_the_requested_commit(self):
        pins = Path(self.temporary.name) / "pins"
        for args in (["init", "-q"], ["-c", "user.name=t", "-c", "user.email=t@example.com",
                                       "commit", "-q", "--allow-empty", "-m", "pins"]):
            REAL_SUBPROCESS_RUN(["git", "-C", pins, *args] if pins.exists() else ["git", *args, pins],
                                check=True)
        commit = REAL_SUBPROCESS_RUN(["git", "-C", pins, "rev-parse", "HEAD"], capture_output=True,
                                     text=True, check=True).stdout.strip()
        # check_output runs through subprocess.run, which setUp replaces.
        with patch.object(worker.subprocess, "run", REAL_SUBPROCESS_RUN), \
                patch.object(worker.subprocess, "check_output", REAL_SUBPROCESS_CHECK_OUTPUT):
            worker.check_distribution({})
            with patch.dict(os.environ, {"FES_DISTRIBUTION": str(pins)}):
                worker.check_distribution({"distribution": commit})
                for request, message in (({}, "names no distribution"),
                                         ({"distribution": "f" * 40}, "not the request's distribution"),
                                         ({"distribution": "pins"}, "invalid distribution commit")):
                    with self.subTest(request=request), self.assertRaisesRegex(ValueError, message):
                        worker.check_distribution(request)
            with self.assertRaisesRegex(ValueError, "invalid distribution commit"):
                worker.check_distribution({"distribution": commit})

    def native_request(self, folder, build, assembled="f" * 40, native=None):
        """Turn the configured request into a native family cell built in an assembled tree."""
        self.request["native"] = native or dict(repo="https://github.com/fes-system/fes-demo", commit="c" * 40,
                                                fes_ref="b" * 40, assembled=assembled)
        prepared = json.loads((build / "prepared.json").read_text())
        prepared["sources"]["misteross"] = assembled
        (build / "prepared.json").write_text(json.dumps(prepared))
        self.binding = worker.sha(worker.canonical(self.request))
        folder.rename(self.base / "runs" / self.binding)

    def test_native_cell_runs_the_kit_at_the_nightly_main(self):
        folder, build = self.configure(board="de25-nano", kits=("TRWU8CBL",), core="fes.pc386")
        self.native_request(folder, build)
        self.set_status("CBL", "## KIT D25 FREE")
        with patch("native_core.assemble", return_value={"fes_ref": "b" * 40, "assembled_commit": "f" * 40}):
            raw, error, _, _ = self.invoke()
        self.assertIsNone(error)
        env = self.driver_envs[0]
        self.assertEqual((env["C_HEAD"], env["LW_HEAD"]), ("a" * 40, "a" * 40))
        self.assertEqual(json.loads(raw)["smoke"]["head"], "a" * 40)

    def test_native_core_check_reads_the_files_of_the_packaged_core(self):
        folder, build = self.configure(board="de25-nano", kits=("TRWU8CBL",), core="fes.pcxt-dos")
        self.native_request(folder, build)
        self.set_status("CBL", "## KIT D25 FREE")
        record = {"fes_ref": "b" * 40, "assembled_commit": "f" * 40}
        with patch("native_core.assemble", return_value=record) as assemble:
            _, error, _, _ = self.invoke()
            self.assertIsNone(error)
            tree = assemble.call_args.args[3]
            self.assertEqual(assemble.call_args.args[:3],
                             (self.repo, "https://github.com/fes-system/fes-demo", "c" * 40))
            env = self.driver_envs[0]
            self.assertEqual((env["FES_NIGHTLY_CORE_TREE"], env["FES_NIGHTLY_PACKAGE_REVISION"]), (str(tree), "f" * 40))
            self.assertFalse(tree.parent.exists())
        with patch("native_core.assemble", return_value=dict(record, assembled_commit="e" * 40)), \
                self.assertRaisesRegex(ValueError, "differs from the request"):
            worker.stage_native_tree(self.request["native"], self.base / "tree")

    def test_pcxt_checker_copies_only_the_check(self):
        check = "scripts/pcxt_dos_hil_acceptance.py"
        with patch.object(worker.subprocess, "check_output", return_value=b"checker") as shown:
            path = worker.stage_hil_check("b" * 40, {"check": check, "sha256": worker.sha(b"checker")},
                                          self.base / "checker")
        self.assertEqual(shown.call_count, 1)
        self.assertFalse((path.parents[1] / "sources").exists())

    def test_native_cell_prepared_elsewhere_is_refused(self):
        folder, build = self.configure(board="de25-nano", kits=("TRWU8CBL",), core="fes.pc386")
        self.native_request(folder, build)
        self.request["native"]["assembled"] = "e" * 40
        self.binding = worker.sha(worker.canonical(self.request))
        (self.base / "runs").iterdir().__next__().rename(self.base / "runs" / self.binding)
        raw, error, _, _ = self.invoke()
        self.assertIsNone(raw)
        self.assertIn("kit inputs differ", str(error))
        self.assertEqual(self.driver_calls, [])

    def test_invalid_native_build_location_is_refused(self):
        folder, build = self.configure(board="de25-nano", kits=("TRWU8CBL",), core="fes.pc386")
        self.native_request(folder, build, native=dict(repo="x", commit="c" * 40, fes_ref="main",
                                                         assembled="f" * 40))
        raw, error, _, _ = self.invoke()
        self.assertIsNone(raw)
        self.assertIn("invalid native build location", str(error))
        self.assertEqual(self.driver_calls, [])

    def test_hil_requirements_expand_to_the_kits_this_worker_drives(self):
        de10 = nq.recipes.recipe_for("fes.pong")
        de25 = nq.recipes.recipe_for("fes.menu", board="de25-nano")
        de10_kits = nq.hil_requirements(de10)["kits"]
        de25_kits = nq.hil_requirements(de25)["kits"]
        self.assertEqual(de10_kits, ["DE10"])
        self.assertEqual(de25_kits, ["DE25"])
        self.assertEqual(worker.concrete_kits("de10-nano", ["A", "B"]), ["A", "B"])
        self.assertEqual(worker.concrete_kits("de25-nano", ["TRWU8J8G"]), ["D25"])
        self.assertEqual(worker.concrete_kits("de25-nano", ["TRWU8CBL"]), ["CBL"])
        self.assertEqual(worker.concrete_kits("de25-nano", de25_kits), ["CBL", "D25"])
        with self.assertRaisesRegex(ValueError, "registered kit incompatible with board"):
            worker.concrete_kits("de10-nano", de25_kits)
        with self.assertRaisesRegex(ValueError, "registered kit incompatible with board"):
            worker.concrete_kits("de25-nano", ["B"])

        self.configure(board="de10-nano", kits=de10_kits, core=de10.core_id)
        self.set_status("B", "## KIT B FREE")
        self.set_status("A", "## KIT A FREE")
        raw, error, _, stderr = self.invoke()
        self.assertIsNone(error)
        self.assertEqual(json.loads(raw)["kit"], "B")
        self.assertEqual(self.driver_calls, ["B"])
        self.assertIn("wait start: kits=B, A ", stderr)

        self.driver_calls.clear()
        self.configure(board="de25-nano", kits=de25_kits, core=de25.core_id)
        self.set_status("D25", "## KIT D25 FREE")
        raw, error, _, stderr = self.invoke()
        self.assertIsNone(error)
        self.assertEqual(json.loads(raw)["kit"], "TRWU8J8G")
        self.assertEqual(self.driver_calls, ["D25"])
        self.assertIn("wait start: kits=CBL, D25 ", stderr)

    def test_old_pc386_na_request_cannot_claim_a_pass(self):
        with patch.object(worker, "concrete_kits", return_value=[]):
            self.configure(board="de10-nano", kits=("N/A",), core="fes.pc386")
        raw, error, _, _ = self.invoke()
        self.assertIsNone(raw)
        self.assertIn("needs its registered FreeDOS boot check", str(error))
        self.assertEqual(self.driver_calls, [])

    def test_pc386_requires_the_checker_result_for_the_exact_package(self):
        folder, _build = self.configure(board="de10-nano", kits=("A",), core="fes.pc386")
        self.request["hil"].update(check=nq.DE10_PC386_CHECK_PATH, sha256="f" * 64)
        self.binding = worker.sha(worker.canonical(self.request))
        folder.rename(self.base / "runs" / self.binding)
        self.set_status("A", "## KIT A FREE")
        self._patch(worker, "stage_hil_check", return_value=Path("/frozen/nightly-pc386-smoke.py"))
        self._patch(worker, "stage_fogcast_client", side_effect=self.stage_client)
        self.checker_result = {"verdict": "PASS", "package_id": "0" * 64}
        raw, error, _, _ = self.invoke()
        self.assertIsNone(raw)
        self.assertIn("did not pass for this package", str(error))
        self.assertEqual(self.driver_calls, ["A"])

    def test_pc386_uses_policy_client_and_records_its_identity(self):
        folder, _build = self.configure(board="de10-nano", kits=("A",), core="fes.pc386")
        self.request["hil"].update(check=nq.DE10_PC386_CHECK_PATH, sha256="f" * 64)
        self.request["policy_main"] = "b" * 40
        self.binding = worker.sha(worker.canonical(self.request))
        folder.rename(self.base / "runs" / self.binding)
        self.set_status("A", "## KIT A FREE")
        self._patch(worker, "stage_hil_check", return_value=Path("/frozen/nightly-pc386-smoke.py"))
        staged = self._patch(worker, "stage_fogcast_client", side_effect=self.stage_client)
        raw, error, _, _ = self.invoke()
        self.assertIsNone(error)
        result = json.loads(raw)
        client = Path(self.driver_envs[0]["HILQ_FOGCAST_BIN"])
        self.assertEqual(staged.call_args.args[0], "b" * 40)
        self.assertEqual(result["smoke"]["fogcast_client"],
                         {"revision": "b" * 40, "sha256": worker.sha(client.read_bytes())})
        self.assertEqual(self.driver_calls, ["A"])

    def test_every_de10_cell_installs_with_the_policy_client(self):
        self.configure(board="de10-nano", kits=("B",), core="fes.pc286")
        self.set_status("B", "## KIT B FREE")
        raw, error, _, _ = self.invoke()
        self.assertIsNone(error)
        result = json.loads(raw)
        client = Path(self.driver_envs[0]["HILQ_FOGCAST_BIN"])
        self.assertEqual(result["smoke"]["fogcast_client"],
                         {"revision": self.request["main"], "sha256": worker.sha(client.read_bytes())})
        self.assertEqual(self.driver_calls, ["B"])

    def test_pc386_client_rejects_another_package_before_claim(self):
        folder, _build = self.configure(board="de10-nano", kits=("A",), core="fes.pc386")
        self.request["hil"].update(check=nq.DE10_PC386_CHECK_PATH, sha256="f" * 64)
        self.binding = worker.sha(worker.canonical(self.request))
        folder.rename(self.base / "runs" / self.binding)
        self.set_status("A", "## KIT A FREE")
        self._patch(worker, "stage_hil_check", return_value=Path("/frozen/nightly-pc386-smoke.py"))
        self._patch(worker, "stage_fogcast_client", side_effect=self.stage_client)
        self.client_inspected_package = "0" * 64
        raw, error, _, _ = self.invoke()
        self.assertIsNone(raw)
        self.assertIn("inspected a different package", str(error))
        self.assertEqual(self.driver_calls, [])

    def test_fogcast_client_build_uses_committed_policy_source(self):
        self.repo.mkdir()
        app = self.repo / "sources/FogCast"
        command = app / "cmd/fogcast/main.go"
        command.parent.mkdir(parents=True)
        (app / "go.mod").write_text("module example.test/cli\n\ngo 1.24\n")
        command.write_text('package main\nfunc main() { println("committed") }\n')
        expansion = self.repo / "sources/misteross/expansion"
        expansion.mkdir(parents=True)
        (expansion / "go.mod").write_text("module example.test/expansion\n\ngo 1.24\n")
        with patch.dict(os.environ, {"PATH": REAL_PATH}), \
             patch.object(worker.subprocess, "run", REAL_SUBPROCESS_RUN), \
             patch.object(worker.subprocess, "check_output", REAL_SUBPROCESS_CHECK_OUTPUT):
            subprocess.run(["git", "init", "-q", self.repo], check=True)
            subprocess.run(["git", "-C", self.repo, "add", "."], check=True)
            subprocess.run(["git", "-C", self.repo, "-c", "user.name=FES test", "-c",
                            "user.email=test@example.invalid", "commit", "-qm", "fixture"], check=True)
            revision = subprocess.check_output(["git", "-C", self.repo, "rev-parse", "HEAD"]).decode().strip()
            command.write_text('package main\nfunc main() { println("uncommitted") }\n')
            client = self.real_stage_fogcast_client(revision, self.base / "client")
            result = subprocess.run([client], check=True, capture_output=True, text=True)
        self.assertEqual(result.stderr.strip(), "committed")

    def test_pc386_checker_stages_and_verifies_each_frozen_input(self):
        names = (nq.DE10_PC386_CHECK_PATH, *nq.DE10_PC386_CHECK_INPUTS)
        files = {name: ("frozen " + name).encode() for name in names}
        hil = {"check": names[0], "sha256": worker.sha(files[names[0]]),
               "smoke_adapters": {name: worker.sha(files[name]) for name in names[1:]}}
        with patch.object(worker.subprocess, "check_output",
                          side_effect=lambda argv: files[argv[-1].split(":", 1)[1]]):
            root = self.base / "checker"
            path = worker.stage_hil_check("b" * 40, hil, root)
            self.assertEqual(path.read_bytes(), files[names[0]])
            self.assertEqual((root / names[-1]).read_bytes(), files[names[-1]])
            files[names[-1]] = b"changed"
            with self.assertRaisesRegex(ValueError, "input differs from request"):
                worker.stage_hil_check("b" * 40, hil, root)

    def test_no_video_de25_cell_can_fall_back_to_j8g_without_opt_in(self):
        self.configure(board="de25-nano", kits=("DE25",), core="fes.menu", video=False)
        self.set_status("CBL", "## KIT D25 IN USE")
        self.set_status("D25", "## KIT D25 FREE")
        raw, error, _, stderr = self.invoke()
        self.assertIsNone(error)
        self.assertEqual(json.loads(raw)["kit"], "TRWU8J8G")
        self.assertEqual(self.driver_calls, ["D25"])

    def test_de25_type_video_runs_on_j8g_when_its_ledger_is_free(self):
        de25 = nq.recipes.recipe_for("fes.menu", board="de25-nano")
        self.configure(board="de25-nano", kits=nq.hil_requirements(de25)["kits"], core=de25.core_id)
        path = self.ledger_paths["D25"]
        self.assertEqual(path.name, "de25-TRWU8J8G-STATUS.md")
        # Both DE25 ledgers record the kit as "KIT D25" in their headings.
        self.set_status("D25", "## KIT D25 FREE (baseline verified) — de25-j8g")
        raw, error, _, stderr = self.invoke()
        self.assertIsNone(error)
        self.assertEqual(json.loads(raw)["kit"], "TRWU8J8G")
        self.assertEqual(self.driver_calls, ["D25"])
        env = self.driver_envs[0]
        self.assertEqual(Path(env["FES_NIGHTLY_HIL_DE25_CORE"]).name, "hil-de25-core.sh")

    def test_de25_network_video_prefers_cbl_and_keeps_menu_on_hdmi(self):
        from unittest import mock
        pcxt = nq.recipes.recipe_for("fes.pcxt-dos", board="de25-nano")
        self.configure(board="de25-nano", kits=nq.hil_requirements(pcxt)["kits"], core=pcxt.core_id)
        self.set_status("CBL", "## KIT D25 FREE (baseline verified) — de25-cbl")
        with mock.patch.dict(os.environ, {"FES_DE25_NETWORK_VIDEO": "1"}):
            raw, error, _, _ = self.invoke()
        self.assertIsNone(error)
        self.assertEqual(json.loads(raw)["kit"], "TRWU8CBL")
        self.assertEqual(self.driver_envs[0]["DE25_VIDEO_MODE"], "network")
        menu = nq.recipes.recipe_for("fes.menu", board="de25-nano")
        with mock.patch.dict(os.environ, {"FES_DE25_NETWORK_VIDEO": "1"}):
            self.assertEqual(worker.cell_video_mode({"board": "de25-nano", "core": menu.core_id, "hil": {"video": True}}), "hdmi")
            self.assertEqual(worker.cell_video_mode({"board": "de25-nano", "core": "fes.ramtest", "hil": {"video": True}}), "hdmi")
            self.assertEqual(worker.cell_video_mode({"board": "de25-nano", "core": "fes.pcp5", "hil": {"video": True}}), "network")
            self.assertEqual(worker.cell_video_mode({"board": "de25-nano", "core": "fes.pc386", "hil": {"video": True}}), "network")
            self.assertEqual(worker.cell_video_mode({"board": "de25-nano", "core": pcxt.core_id, "hil": {"video": "network"}}), "network")

        # Also verify explicit hdmi / env opt-out and dynamic 3rd kit discovery.
        self.assertEqual(worker.cell_video_mode({"board": "de25-nano", "core": "fes.pcxt-dos", "hil": {"video": "hdmi"}}), "hdmi")
        with mock.patch.dict(os.environ, {"FES_DE25_NETWORK_VIDEO": "0"}):
            self.assertEqual(worker.cell_video_mode({"board": "de25-nano", "core": "fes.pcxt-dos", "hil": {"video": True}}), "hdmi")
            self.assertEqual(worker.cell_video_mode({"board": "de25-nano", "core": "fes.pc386", "hil": {"video": True}}), "hdmi")
            self.assertEqual(worker.cell_video_mode({"board": "de25-nano", "core": "fes.pcxt-dos", "hil": {"video": "network"}}), "network")

    def test_de25_cpu_hdmi_cores_default_to_network_video(self):
        from unittest import mock
        with mock.patch.dict(os.environ, {}, clear=False):
            os.environ.pop("FES_DE25_NETWORK_VIDEO", None)
            for core in ("fes.pc386", "fes.pcp5", "fes.c64", "fes.zx81", "fes.pcxt-dos"):
                self.assertEqual(worker.cell_video_mode({"board": "de25-nano", "core": core, "hil": {"video": True}}), "network")
            for core in ("fes.menu", "fes.ramtest"):
                self.assertEqual(worker.cell_video_mode({"board": "de25-nano", "core": core, "hil": {"video": True}}), "hdmi")
            self.assertEqual(worker.cell_video_mode({"board": "de25-nano", "core": "fes.pcxt-dos", "hil": {"video": "hdmi"}}), "hdmi")
            self.assertEqual(worker.cell_video_mode({"board": "de25-nano", "core": "fes.pcp5", "hil": {"video": False}}), "none")
            self.assertEqual(worker.cell_video_mode({"board": "de10-nano", "core": "fes.pc386", "hil": {"video": True}}), "none")
        pcp5 = nq.recipes.recipe_for("fes.pcp5", board="de25-nano")
        self.configure(board="de25-nano", kits=nq.hil_requirements(pcp5)["kits"], core=pcp5.core_id)
        self.set_status("CBL", "## KIT D25 FREE (baseline verified) — de25-cbl")
        raw, error, _, _ = self.invoke()
        self.assertIsNone(error)
        self.assertEqual(json.loads(raw)["kit"], "TRWU8CBL")
        self.assertEqual(self.driver_envs[0]["DE25_VIDEO_MODE"], "network")

    def test_de25_dynamic_third_kit_runs_network_video(self):
        from unittest import mock
        pcxt = nq.recipes.recipe_for("fes.pcxt-dos", board="de25-nano")
        self.configure(board="de25-nano", kits=nq.hil_requirements(pcxt)["kits"], core=pcxt.core_id)
        (self.kit_status / "de25-TRWU8J8G-STATUS.md").write_text("## KIT D25 IN USE — busy\n")
        (self.kit_status / "de25-TRWU8CBL-STATUS.md").write_text("## KIT D25 IN USE — busy\n")
        (self.kit_status / "de25-TRWU8K03-STATUS.md").write_text("## KIT D25 FREE (baseline verified) — de25-k03\n")
        with mock.patch.dict(os.environ, {"DE25_KIT_STATUS_DIR": str(self.kit_status)}):
            raw, error, _, _ = self.invoke()
        self.assertIsNone(error)
        self.assertEqual(json.loads(raw)["kit"], "TRWU8K03")
        self.assertEqual(self.driver_calls, ["K03"])
        self.assertEqual(self.driver_envs[0]["DE25_VIDEO_MODE"], "network")

    def test_a_joined_kit_takes_a_cell_before_the_capture_kit(self):
        self.configure(board="de25-nano", kits=("DE25",), core="fes.pcxt-dos")
        self.set_status("CBL", "## KIT D25 IN USE — busy")
        self.set_status("D25", "## KIT D25 FREE")
        (self.kit_status / "joined-de25-NET254461-STATUS.md").write_text("## KIT D25 FREE (baseline verified) — de25-461\n")
        with patch.dict(os.environ, {"DE25_KIT_STATUS_DIR": str(self.kit_status)}):
            raw, error, _, _ = self.invoke()
        self.assertIsNone(error)
        receipt = json.loads(raw)
        self.assertEqual((receipt["kit"], self.driver_calls), ("NET254461", ["461"]))
        self.assertTrue(nq.kit_matches(receipt["kit"], self.request["hil"]["kits"]))
        self.assertFalse(nq.kit_matches(receipt["kit"], ["DE10"]))


class NightlyRunsTest(unittest.TestCase):
    """Receipts from fes's nightly, or from the distribution repository's (ADR 0015)."""
    HEAD = "a" * 40
    FES = "https://github.com/fes-system/fes/actions/runs/1/attempts/1"
    DIST = "https://github.com/fes-system/fes-distribution/actions/runs/2/attempts/1"

    def check(self, simulation, pinned=HEAD, fes_head=HEAD, qualification=b"in_progress"):
        def check_output(argv, **kwargs):
            path = argv[2] if argv[2] != "--paginate" else argv[3]
            if "--paginate" in argv:
                return qualification
            if "/contents/" in path:
                self.assertIn("?ref=" + "d" * 40, path)
                return f'commit = "{pinned}"\n'.encode()
            run = {"head_branch": "main", "path": ".github/workflows/nightly.yml", "event": "schedule",
                   "head_sha": "d" * 40 if "fes-distribution" in path else fes_head}
            return json.dumps(run).encode()
        with patch.object(worker.subprocess, "check_output", side_effect=check_output):
            worker.check_nightly_runs(simulation, self.HEAD)

    def test_fes_nightly_at_head(self):
        self.check({"run_url": self.FES})
        with self.assertRaises(ValueError):
            self.check({"run_url": self.FES}, fes_head="b" * 40)
        with self.assertRaises(ValueError):
            self.check({"run_url": self.FES, "fes_run_url": self.FES})
        with self.assertRaises(ValueError):
            self.check({"run_url": self.FES}, qualification=b"queued")

    def test_distribution_nightly_pinning_head(self):
        receipt = {"run_url": self.DIST, "fes_run_url": self.FES, "distribution": "d" * 40}
        self.check(receipt)
        with self.assertRaisesRegex(ValueError, "does not pin"):
            self.check(receipt, pinned="b" * 40)
        with self.assertRaisesRegex(ValueError, "another distribution commit"):
            self.check(dict(receipt, distribution="e" * 40))
        with self.assertRaises(ValueError):
            self.check({"run_url": self.DIST, "distribution": "d" * 40})
        with self.assertRaises(ValueError):
            self.check(receipt, fes_head="b" * 40)
        with self.assertRaises(ValueError):
            self.check(dict(receipt, run_url=self.DIST.replace("fes-system", "someone")))
        with self.assertRaises(ValueError):
            self.check({"run_url": self.FES, "distribution": "d" * 40})


class De25WatchWrapperTest(unittest.TestCase):
    def test_de25_watch_wrapper_accepts_dynamic_kit_and_rejects_non_de25(self):
        watcher = Path(__file__).resolve().parents[1] / "scripts/powerboat/hil-de25-watch.sh"
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            build = root / "build"
            build.mkdir()
            (build / "core-build.result").write_text("DONE core.fcore abc\n")
            run_dir = root / "run"
            watch_dir = root / "watch"
            watch_dir.mkdir()
            core_runner = root / "fake-core.sh"
            core_runner.write_text("#!/bin/bash\nset -euo pipefail\necho \"$1\" > \"$5/seen-kit\"\necho PASS > \"$5/verdict\"\n")
            core_runner.chmod(0o755)
            lw_start = root / "fake-lw-start.sh"
            lw_start.write_text(
                f"#!/bin/bash\nset -euo pipefail\n"
                f"shift 3\n"
                f"\"$@\"\n"
                f"echo OK > {watch_dir}/result.txt\n"
                f"echo {watch_dir}\n"
            )
            lw_start.chmod(0o755)
            base_env = dict(
                os.environ,
                LW_REPO="fes-system/fes",
                LW_PR="main",
                LW_HEAD="a" * 40,
                LW_START=str(lw_start),
                FES_NIGHTLY_HIL_DE25_CORE=str(core_runner),
            )
            ok = subprocess.run(
                ["bash", str(watcher), "K03", "main", "a" * 40, str(build), str(run_dir)],
                env=base_env,
                capture_output=True,
                text=True,
            )
            self.assertEqual(ok.returncode, 0, ok.stderr + ok.stdout)
            self.assertEqual((run_dir / "seen-kit").read_text().strip(), "K03")
            for bad_kit in ("A", "B", "bad-kit"):
                bad = subprocess.run(
                    ["bash", str(watcher), bad_kit, "main", "a" * 40, str(build), str(root / f"bad-{bad_kit}")],
                    env=base_env,
                    capture_output=True,
                    text=True,
                )
                self.assertEqual(bad.returncode, 2, bad_kit)
                self.assertIn(f"DE25 watcher received kit={bad_kit}", bad.stderr)


if __name__ == "__main__":
    unittest.main()
