from __future__ import annotations

from contextlib import ExitStack, contextmanager, redirect_stderr
import fcntl
import io
import json
import os
from pathlib import Path
import shutil
import signal
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from unittest.mock import patch


ROOT = Path(__file__).resolve().parents[1]
SCRIPTS_POWERBOAT = ROOT / "scripts/powerboat"
if str(SCRIPTS_POWERBOAT) not in sys.path:
    sys.path.insert(0, str(SCRIPTS_POWERBOAT))

import de25_pool as pool  # noqa: E402


_WAITER_SHIM = """
import pathlib, sys
sys.path.insert(0, sys.argv[1])
import de25_pool as pool
root = pathlib.Path(sys.argv[2])
pool.BOARDS = {
    serial: {
        "kit_id": kit_id,
        "serial": serial,
        "capabilities": frozenset({"serial", "ssh"}),
        "status": root / f"de25-{serial}-STATUS.md",
        "locks": (
            root / f"de25-{serial}-STATUS.lock",
            root / f"de25-{serial}-STATUS.md.lock",
            root / f"de25-{serial}-UART.lock",
            root / f"{kit_id}.lock",
        ),
        "free_marker": "KIT D25 FREE (baseline verified)",
        "free_markers": ("KIT D25 FREE (baseline verified)",),
        "restore_baseline": str(root / f"baseline-{serial}.json"),
    }
    for serial, kit_id in (("TRWU8J8G", "de25-j8g"), ("TRWU8CBL", "de25-cbl"))
}
sys.argv = [sys.argv[0], *sys.argv[3:]]
sys.exit(pool.main())
"""


def _make_boards(root: Path, initial: str = "## KIT D25 FREE (baseline verified)\n") -> dict:
    boards = {}
    for serial, kit_id in (("TRWU8J8G", "de25-j8g"), ("TRWU8CBL", "de25-cbl")):
        status = root / f"de25-{serial}-STATUS.md"
        status.write_text(initial)
        boards[serial] = {
            "kit_id": kit_id,
            "serial": serial,
            "capabilities": frozenset({"serial", "ssh"}),
            "status": status,
            "locks": (
                root / f"de25-{serial}-STATUS.lock",
                root / f"de25-{serial}-STATUS.md.lock",
                root / f"de25-{serial}-UART.lock",
                root / f"{kit_id}.lock",
            ),
            "free_marker": "KIT D25 FREE (baseline verified)",
            "free_markers": ("KIT D25 FREE (baseline verified)", "KIT D25 FREE (Linux image verified)"),
            "restore_baseline": str(root / f"baseline-{serial}.json"),
        }
    return boards


@contextmanager
def _lock_board(board: dict):
    fds = []
    try:
        for lock in board["locks"]:
            lock.parent.mkdir(parents=True, exist_ok=True)
            fd = os.open(lock, os.O_RDWR | os.O_CREAT, 0o664)
            fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
            fds.append(fd)
        yield
    finally:
        for fd in reversed(fds):
            fcntl.flock(fd, fcntl.LOCK_UN)
            os.close(fd)


def _spawn_waiter(root: Path, qdir: Path, order_log: Path, label: str, *,
                  needs_video: str = "yes", hold_seconds: float = 0.2,
                  kit: str | None = None, owner: str | None = None,
                  wait_timeout: float = 15.0) -> subprocess.Popen[str]:
    child_code = (
        "import os, pathlib, time; "
        "p = pathlib.Path(os.environ['ORDER_LOG']); "
        "p.open('a').write(f\"{os.environ['WAITER_LABEL']}:{os.environ['DE25_SERIAL']}:{os.environ.get('DE25_POOL_HELD','')}\\n\"); "
        f"time.sleep({hold_seconds!r})"
    )
    runner_args = [
        sys.executable, "-c", _WAITER_SHIM,
        str(SCRIPTS_POWERBOAT), str(root),
        "--wait",
        "--needs-video", needs_video,
        "--wait-timeout", str(wait_timeout),
        *(["--kit", kit] if kit else []),
        *(["--owner", owner] if owner else []),
        "--run", "--", sys.executable, "-c", child_code,
    ]
    env = os.environ.copy()
    env.update({
        "DE25_QUEUE_DIR": str(qdir),
        "DE25_QUEUE_POLL_SECONDS": "0.05",
        "ORDER_LOG": str(order_log),
        "WAITER_LABEL": label,
    })
    return subprocess.Popen(runner_args, env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)


def _wait_for_tickets(qdir: Path, count: int, procs: list[subprocess.Popen[str]], timeout: float = 5.0) -> None:
    deadline = time.monotonic() + timeout
    while len(list(qdir.glob("*.json"))) < count:
        for proc in procs:
            if proc.poll() is not None:
                out, err = proc.communicate()
                raise AssertionError(f"waiter exited early (rc={proc.returncode}): stdout={out!r} stderr={err!r}")
        if time.monotonic() >= deadline:
            raise AssertionError(f"timed out waiting for {count} queue tickets in {qdir}")
        time.sleep(0.02)


class De25PoolQueueTests(unittest.TestCase):
    def setUp(self) -> None:
        # Queue waiters import de25_pool in a fresh process. Keep their kit
        # inventory and helper local too. kits() supplies its own fake kssh.
        root = Path(self.enterContext(tempfile.TemporaryDirectory(prefix="fes-pool-test-")))
        _make_boards(root)
        self.enterContext(patch.dict(os.environ, {
            "DE25_KIT_STATUS_DIR": str(root),
            "DE25_LOCKS_DIR": str(root / "locks"),
            "DE25_BASELINES_DIR": str(root / "baselines"),
            "DE25_QUEUE_DIR": str(root / "queue"),
            "DE25_CONDITIONS_DIR": str(root / "conditions"),
            "DE25_SERIAL_BY_ID_DIR": str(root / "by-id"),
            "DE25_KSSH": str(root / "no-kssh"),
        }))
        os.environ.pop("DE25_RUN_DIR", None)
        os.environ.pop("DE25_HDMI_SWITCH", None)
        os.environ.pop("DE25_NO_CAPTURE_KITS", None)
        os.environ.pop("DE25_CAPTURE_KITS", None)
        switch = patch.object(pool, "SWITCH_FILE", Path("/no/such/de25-hdmi-switch"))
        switch.start()
        self.addCleanup(switch.stop)

    def test_capability_routing_matrix_passes(self) -> None:
        report = pool.check()
        self.assertTrue(report["passed"], report)

    @contextmanager
    def kits(self, modes: dict[str, str | None]):
        """Boards whose kits answer kssh from a directory: modes maps short name to dev-mode.json.

        None is a kit that does not answer.
        """
        with tempfile.TemporaryDirectory(prefix="fes-pool-dev-") as tmp:
            root = Path(tmp)
            for name, mode in modes.items():
                if mode is not None:
                    (root / name).mkdir()
                    if mode:
                        (root / name / "dev-mode.json").write_text(mode)
            kssh = root / "kssh"
            kssh.write_text("#!/bin/sh\n"
                            f"cd {root}/$1 2>/dev/null || exit 255\n"
                            "shift; [ \"$1\" = -i ] && shift\n"
                            "command=$(printf '%s' \"$1\" | sed 's|/media/fat/fogcast/||g; s|/run/fogcast|run|g')\n"
                            "exec bash -c \"$command\"\n")
            kssh.chmod(0o755)
            boards = _make_boards(root)
            with patch.object(pool, "BOARDS", boards), patch.dict(os.environ, {
                    "DE25_KSSH": str(kssh), "DE25_CONDITIONS_DIR": str(root / "conditions")}), \
                    patch.dict(pool._KEEP_OUT_SEEN, clear=True):
                yield root, boards

    def run_pool(self, root: Path, code: str = "pass", **kwargs) -> tuple[int, str]:
        errors = io.StringIO()
        with patch("sys.stderr", errors), patch("sys.stdout", io.StringIO()):
            status = pool.run_job(False, [sys.executable, "-c", code], queue_dir_override=root / "queue", **kwargs)
        return status, errors.getvalue()

    def test_held_kit_takes_no_new_job(self) -> None:
        held = '{"enabled":true,"hold":true}'
        with self.kits({"CBL": held, "J8G": '{"enabled":true,"hold":false}'}) as (root, boards):
            before = boards["TRWU8CBL"]["status"].read_text()
            status, errors = self.run_pool(root)
            self.assertEqual(status, 0)
            self.assertIn("CBL is not taking jobs: held by the person at the kit", errors)
            self.assertEqual(boards["TRWU8CBL"]["status"].read_text(), before)
            self.assertIn("IN USE", boards["TRWU8J8G"]["status"].read_text())
            self.assertEqual(self.run_pool(root, only="CBL")[0], 3)

    def test_waiting_job_starts_when_the_hold_ends(self) -> None:
        with self.kits({"CBL": '{"enabled":true,"hold":true}'}) as (root, _):
            self.enterContext(patch.dict(os.environ, {"DE25_KEEP_OUT_SECONDS": "0.2"}))
            timer = threading.Timer(0.5, (root / "CBL/dev-mode.json").write_text, ['{"enabled":true,"hold":false}'])
            timer.start()
            self.addCleanup(timer.join)
            started = time.monotonic()
            status, errors = self.run_pool(root, only="CBL", wait=True, wait_timeout=20, poll_seconds=0.05)
            self.assertEqual(status, 0, errors)
            self.assertGreaterEqual(time.monotonic() - started, 0.4)
            self.assertEqual(errors.count("not taking jobs"), 1)

    def test_waiting_jobs_ask_a_held_kit_once_a_minute_together(self) -> None:
        with self.kits({"CBL": '{"enabled":true,"hold":true}'}) as (root, boards):
            board, ask = boards["TRWU8CBL"], pool._ask_keep_out
            with patch.object(pool, "_ask_keep_out", side_effect=ask) as asked:
                for _ in range(2):
                    status, errors = self.run_pool(root, only="CBL", wait=True, wait_timeout=0.3, poll_seconds=0.02)
                    self.assertEqual(status, 124)
                    self.assertIn("held by the person at the kit", errors)
                    pool._KEEP_OUT_SEEN.clear()
                self.assertEqual(asked.call_count, 1)
                note = board["status"].with_name("de25-TRWU8CBL-KEEP-OUT.txt")
                os.utime(note, (time.time() - 61,) * 2)
                self.assertEqual(pool._keep_out(board), "held by the person at the kit")
                self.assertEqual(asked.call_count, 2)
                # A job that does not wait asks for itself, and a yes is never kept.
                (root / "CBL/dev-mode.json").write_text('{"enabled":true,"hold":false}')
                self.assertEqual(self.run_pool(root, only="CBL")[0], 0)
                self.assertFalse(note.exists())
                (root / "CBL/dev-mode.json").write_text('{"enabled":true,"hold":true}')
                self.assertEqual(pool._keep_out(board), "held by the person at the kit")

    def test_menu_that_is_down_is_asked_every_time(self) -> None:
        with self.kits({"CBL": ""}) as (root, boards):
            (root / "CBL/run/software").mkdir(parents=True)
            self.assertEqual(pool._keep_out(boards["TRWU8CBL"]), pool.MENU_DOWN)
            (root / "CBL/run/software/launcher-ready.json").write_text("{}")
            self.assertEqual(pool._keep_out(boards["TRWU8CBL"]), "")

    def test_kit_outside_developer_mode_takes_no_job(self) -> None:
        for mode in ('{"enabled":false,"hold":false}', "{broken", "[]"):
            with self.subTest(mode), self.kits({"CBL": mode}) as (root, _):
                self.assertEqual(self.run_pool(root, only="CBL")[0], 3)

    def test_kit_without_developer_mode_or_answer_stays_in_the_pool(self) -> None:
        for mode in ("", None):
            with self.subTest(mode), self.kits({"CBL": mode}) as (root, _):
                self.assertEqual(self.run_pool(root, only="CBL")[0], 0)

    def test_kit_whose_menu_is_down_takes_only_a_repair_job(self) -> None:
        for mode in ("", '{"enabled":true,"hold":false}'):
            with self.subTest(mode), self.kits({"CBL": mode, "J8G": ""}) as (root, _):
                software = root / "CBL/run/software"
                software.mkdir(parents=True)
                status, errors = self.run_pool(root, only="CBL")
                self.assertEqual(status, 3)
                self.assertIn("CBL is not taking jobs: its Menu is not up", errors)
                snap = pool.queue_status(root / "queue")
                self.assertEqual(snap["available"], ("TRWU8J8G",))
                self.assertEqual(snap["not_taking_jobs"], {"CBL": "its Menu is not up"})
                self.assertEqual(self.run_pool(root, only="CBL", menu_down_ok=True)[0], 0)
                (software / "launcher-ready.json").write_text("{}")
                self.assertEqual(pool.queue_status(root / "queue")["not_taking_jobs"], {})

    def test_repair_job_passes_the_jobs_that_wait_for_the_kit(self) -> None:
        with self.kits({"CBL": ""}) as (root, _):
            software = root / "CBL/run/software"
            software.mkdir(parents=True)
            qdir = root / "queue"
            qdir.mkdir()
            _, path, fd = pool._create_ticket(qdir, False, "CBL", "earlier", ["true"])
            self.addCleanup(pool._drop_ticket, path, fd)
            repair = dict(only="CBL", wait=True, wait_timeout=0.3, poll_seconds=0.05, menu_down_ok=True)
            self.assertEqual(self.run_pool(root, **repair)[0], 0)
            (software / "launcher-ready.json").write_text("{}")
            self.assertEqual(self.run_pool(root, **repair)[0], 124)

    def test_repair_job_respects_a_hold(self) -> None:
        with self.kits({"CBL": '{"enabled":true,"hold":true}'}) as (root, _):
            (root / "CBL/run/software").mkdir(parents=True)
            self.assertEqual(self.run_pool(root, only="CBL", menu_down_ok=True)[0], 3)

    def test_kit_shows_the_job_only_while_it_runs(self) -> None:
        with self.kits({"CBL": '{"enabled":true,"hold":false}'}) as (root, _):
            user = root / "CBL/run/dev-user"
            code = f"import pathlib; assert pathlib.Path({str(user)!r}).read_text() == \"pr-1 'x'; exit\\n\""
            self.assertEqual(self.run_pool(root, code, only="CBL", owner="pr-1 'x'; exit")[0], 0)
            self.assertFalse(user.exists())
            self.assertEqual(self.run_pool(root, "raise SystemExit(7)", only="CBL")[0], 7)
            self.assertFalse(user.exists())

    def test_job_conditions_are_recorded_with_its_evidence(self) -> None:
        with self.kits({"CBL": ""}) as (root, boards):
            run = root / "run"
            run.mkdir()
            code = "import time; time.sleep(1); raise SystemExit(3)"
            with patch.dict(os.environ, {"DE25_RUN_DIR": str(run)}):
                status, errors = self.run_pool(root, code, only="CBL")
            self.assertEqual(status, 3)
            self.assertIn("de25_pool: conditions: ", errors)
            self.assertEqual(json.loads((run / "conditions.json").read_text())["kit"], "CBL")
            self.assertEqual(len(list((root / "conditions/CBL").iterdir())), 1)

    def test_recorder_trouble_does_not_touch_the_job(self) -> None:
        with self.kits({"CBL": ""}) as (root, boards):
            (root / "conditions").write_text("in the way")
            status, errors = self.run_pool(root, "raise SystemExit(7)", only="CBL")
            self.assertEqual(status, 7)
            self.assertIn("conditions are not recorded", errors)
            self.assertNotIn("IN USE", pool._last_heading(boards["TRWU8CBL"]["status"]))

    def test_quiet_job_has_a_quiet_kit_only_while_it_runs(self) -> None:
        with self.kits({"CBL": '{"enabled":true,"hold":false}'}) as (root, _):
            file = root / "CBL/run/quiet"
            file.parent.mkdir()
            Path(f"{file}-ready").write_text(f"{os.getpid()}\n")
            code = f"import os; assert not os.path.exists({str(file)!r}) and os.environ['DE25_QUIET'] == '0'"
            self.assertEqual(self.run_pool(root, code, only="CBL")[0], 0)
            code = (f"import os, pathlib; text = pathlib.Path({str(file)!r}).read_text(); "
                    "assert text.endswith(' psx-frames\\n') and os.environ['DE25_QUIET'] == '1', text; raise SystemExit(7)")
            status, errors = self.run_pool(root, code, only="CBL", owner="psx-frames", quiet=True)
            self.assertEqual(status, 7, errors)
            self.assertIn("the kit is in quiet mode", errors)
            self.assertFalse(file.exists())

    def test_kit_software_without_quiet_mode_is_reported(self) -> None:
        with self.kits({"CBL": ""}) as (root, _), patch.object(pool, "QUIET_START_SECONDS", 0.5):
            status, errors = self.run_pool(root, "import time; time.sleep(1)", only="CBL", quiet=True)
            self.assertEqual(status, 0)
            self.assertIn("did not confirm quiet mode", errors)
            self.assertFalse((root / "CBL/run/quiet").exists())
            result, = (root / "conditions/CBL").glob("*/conditions.json")
            self.assertEqual(json.loads(result.read_text())["quiet_samples"], 0)

    def test_quiet_kit_that_does_not_answer_still_runs_the_job(self) -> None:
        with self.kits({"CBL": None}) as (root, boards), patch.object(pool, "QUIET_START_SECONDS", 0.5):
            status, errors = self.run_pool(root, "raise SystemExit(7)", only="CBL", quiet=True)
            self.assertEqual(status, 7)
            self.assertIn("did not confirm quiet mode", errors)
            self.assertNotIn("IN USE", pool._last_heading(boards["TRWU8CBL"]["status"]))

    def test_old_conditions_are_cleared(self) -> None:
        with self.kits({"CBL": ""}) as (root, _), patch.object(pool, "CONDITIONS_KEPT_PER_KIT", 2):
            for name in ("20260101T000000", "20260102T000000", "20260103T000000"):
                (root / "conditions/CBL" / name).mkdir(parents=True)
            self.run_pool(root, "import time; time.sleep(1)", only="CBL")
            kept = sorted(path.name for path in (root / "conditions/CBL").iterdir())
            self.assertEqual((len(kept), kept[0]), (2, "20260103T000000"))

    def test_wait_preserves_strict_fifo_order_and_sets_pool_held_env(self) -> None:
        with tempfile.TemporaryDirectory(prefix="fes-pool-fifo-") as tmp:
            root = Path(tmp)
            qdir = root / "queue"
            boards = _make_boards(root)
            order_log = root / "order.log"
            procs: list[subprocess.Popen[str]] = []

            try:
                with ExitStack() as stack:
                    stack.enter_context(_lock_board(boards["TRWU8J8G"]))
                    p1 = _spawn_waiter(root, qdir, order_log, "first", owner="pr-1")
                    procs.append(p1)
                    _wait_for_tickets(qdir, 1, procs)
                    p2 = _spawn_waiter(root, qdir, order_log, "second", owner="pr-2")
                    procs.append(p2)
                    _wait_for_tickets(qdir, 2, procs)
                    p3 = _spawn_waiter(root, qdir, order_log, "third", owner="pr-3")
                    procs.append(p3)
                    _wait_for_tickets(qdir, 3, procs)

                    with patch.object(pool, "BOARDS", boards), patch.dict(os.environ, {"DE25_QUEUE_DIR": str(qdir)}):
                        snap = pool.queue_status(qdir)
                        self.assertEqual([w["owner"] for w in snap["waiters"]], ["pr-1", "pr-2", "pr-3"])

                        # Even if J8G unlocks outside the test, a non-waiting caller cannot cut ahead of waiters.
                        self.assertEqual(pool.run_job(True, [sys.executable, "-c", "pass"],
                                                      queue_dir_override=qdir), 3)

                for proc in procs:
                    out, err = proc.communicate(timeout=15)
                    self.assertEqual(proc.returncode, 0, f"out={out}\nerr={err}")

                self.assertEqual(
                    order_log.read_text().splitlines(),
                    ["first:TRWU8J8G:1", "second:TRWU8J8G:1", "third:TRWU8J8G:1"],
                )
                self.assertEqual(list(qdir.glob("*.json")), [])
            finally:
                for proc in procs:
                    if proc.poll() is None:
                        proc.kill()
                        proc.wait()

    def test_crashed_sigkill_waiter_ticket_is_pruned_for_next_waiter(self) -> None:
        with tempfile.TemporaryDirectory(prefix="fes-pool-crash-") as tmp:
            root = Path(tmp)
            qdir = root / "queue"
            boards = _make_boards(root)
            order_log = root / "order.log"
            procs: list[subprocess.Popen[str]] = []

            try:
                with ExitStack() as stack:
                    stack.enter_context(_lock_board(boards["TRWU8J8G"]))
                    p_crash = _spawn_waiter(root, qdir, order_log, "doomed", owner="crashed-pr")
                    procs.append(p_crash)
                    _wait_for_tickets(qdir, 1, procs)
                    p_live = _spawn_waiter(root, qdir, order_log, "survivor", owner="live-pr")
                    procs.append(p_live)
                    _wait_for_tickets(qdir, 2, procs)

                    os.kill(p_crash.pid, signal.SIGKILL)
                    p_crash.wait(timeout=5)
                    procs.remove(p_crash)

                out, err = p_live.communicate(timeout=15)
                self.assertEqual(p_live.returncode, 0, f"out={out}\nerr={err}")
                self.assertEqual(order_log.read_text().splitlines(), ["survivor:TRWU8J8G:1"])
                self.assertEqual(list(qdir.glob("*.json")), [])
            finally:
                for proc in procs:
                    if proc.poll() is None:
                        proc.kill()
                        proc.wait()

    def test_nonvideo_job_runs_on_cbl_even_while_video_waiter_queues_for_j8g(self) -> None:
        with tempfile.TemporaryDirectory(prefix="fes-pool-cap-") as tmp:
            root = Path(tmp)
            qdir = root / "queue"
            boards = _make_boards(root)
            order_log = root / "order.log"
            procs: list[subprocess.Popen[str]] = []

            try:
                with _lock_board(boards["TRWU8J8G"]):
                    p_vid = _spawn_waiter(root, qdir, order_log, "video-waiter", hold_seconds=0.05)
                    procs.append(p_vid)
                    _wait_for_tickets(qdir, 1, procs)

                    p_nonvid = _spawn_waiter(root, qdir, order_log, "nonvideo", needs_video="no", hold_seconds=0.05)
                    procs.append(p_nonvid)
                    out, err = p_nonvid.communicate(timeout=10)
                    self.assertEqual(p_nonvid.returncode, 0, f"out={out}\nerr={err}")
                    self.assertEqual(order_log.read_text().splitlines(), ["nonvideo:TRWU8CBL:1"])

                out, err = p_vid.communicate(timeout=10)
                self.assertEqual(p_vid.returncode, 0, f"out={out}\nerr={err}")
                self.assertEqual(order_log.read_text().splitlines(), ["nonvideo:TRWU8CBL:1", "video-waiter:TRWU8J8G:1"])
            finally:
                for proc in procs:
                    if proc.poll() is None:
                        proc.kill()
                        proc.wait()

    def test_wait_timeout_exits_124_and_cleans_up_ticket(self) -> None:
        with tempfile.TemporaryDirectory(prefix="fes-pool-timeout-") as tmp:
            root = Path(tmp)
            qdir = root / "queue"
            boards = _make_boards(root)

            with _lock_board(boards["TRWU8J8G"]), patch.object(pool, "BOARDS", boards):
                rc = pool.run_job(
                    True, [sys.executable, "-c", "pass"],
                    wait=True, wait_timeout=0.15, owner="timeout-pr",
                    queue_dir_override=qdir, poll_seconds=0.04,
                )
            self.assertEqual(rc, 124)
            self.assertEqual(list(qdir.glob("*.json")), [])

    def test_release_text_respects_child_free_and_restore_incomplete_headings(self) -> None:
        with tempfile.TemporaryDirectory(prefix="fes-pool-release-") as tmp:
            root = Path(tmp)
            boards = _make_boards(root)
            board = boards["TRWU8CBL"]

            board["status"].write_text(
                "## KIT D25 FREE (baseline verified) — de25-cbl; smoke=PASS restore=PASS\n"
            )
            self.assertEqual(pool._release_text(board, "TRWU8CBL", 0, "now"), "")

            board["status"].write_text(
                "## KIT D25 RESTORE_INCOMPLETE — PR 201 head abc\n"
            )
            self.assertEqual(pool._release_text(board, "TRWU8CBL", 1, "now"), "")

            board["status"].write_text(
                "## KIT D25 IN USE (TRWU8CBL) — owner de25-pool-run\n"
            )
            with patch.dict(os.environ, {}, clear=False):
                os.environ.pop("DE25_RUN_DIR", None)
                self.assertIn("KIT D25 FREE (baseline verified)", pool._release_text(board, "TRWU8CBL", 0, "now"))
                self.assertIn("KIT D25 RESTORE_INCOMPLETE", pool._release_text(board, "TRWU8CBL", 1, "now"))

            board["status"].write_text(
                "## KIT D25 FREE (baseline verified) — released after rc=1 cleanup\n"
            )
            self.assertEqual(pool._release_text(board, "TRWU8CBL", 1, "now"), "")

            board["status"].write_text(
                "## KIT D25 IN USE (TRWU8CBL) — owner de25-pool-run\n"
            )
            run_dir = root / "child-run"
            run_dir.mkdir()
            with patch.dict(os.environ, {"DE25_RUN_DIR": str(run_dir)}):
                (run_dir / "state.json").write_text(json.dumps({"mutated": False}))
                self.assertIn("KIT D25 FREE (baseline verified)", pool._release_text(board, "TRWU8CBL", 3, "now"))

                (run_dir / "state.json").write_text(json.dumps({"mutated": True}))
                self.assertIn("KIT D25 RESTORE_INCOMPLETE", pool._release_text(board, "TRWU8CBL", 0, "now"))

    def test_hdmi_switch_defaults_to_j8g_and_cbl_is_explicit(self) -> None:
        self.assertEqual(pool.hdmi_switch(), "TRWU8J8G")
        self.assertEqual(pool.choose_board(True, ("TRWU8J8G", "TRWU8CBL")), "TRWU8J8G")
        self.assertEqual(pool.choose_board(None, ("TRWU8J8G", "TRWU8CBL")), "TRWU8CBL")
        self.assertEqual(pool.choose_board(False, ("TRWU8J8G", "TRWU8CBL")), "TRWU8CBL")
        self.assertIsNone(pool.choose_board(True, ("TRWU8CBL",)))
        self.assertEqual(pool._ticket_candidates(True, "CBL"), ())
        self.assertEqual(pool._ticket_candidates(None, "CBL"), ("TRWU8CBL",))
        self.assertEqual(pool._ticket_candidates(False, "CBL"), ("TRWU8CBL",))
        err = io.StringIO()
        with redirect_stderr(err):
            refused = pool.run_job(True, [sys.executable, "-c", "pass"], only="CBL")
        self.assertEqual(refused, 4)
        self.assertIn("refused: CBL", err.getvalue())
        self.assertNotIn("flip the shared", err.getvalue())
        self.assertNotIn("DE25_HDMI_SWITCH", err.getvalue())
        undeclared = pool.run_job(None, [sys.executable, "-c", "pass"], only="CBL")
        self.assertEqual(undeclared, 0)

        with tempfile.TemporaryDirectory() as tmp:
            switch = Path(tmp) / "DE25_HDMI_SWITCH"
            switch.write_text("cbl\n")
            # CBL is capture-incapable by default: switch file and env naming CBL fall back to J8G.
            with patch.object(pool, "SWITCH_FILE", switch):
                self.assertEqual(pool.hdmi_switch(), "TRWU8J8G")
            with patch.dict(os.environ, {"DE25_HDMI_SWITCH": "TRWU8CBL"}):
                self.assertEqual(pool.hdmi_switch(), "TRWU8J8G")
                self.assertEqual(pool.choose_board(True, ("TRWU8J8G", "TRWU8CBL")), "TRWU8J8G")
            # Once CBL is marked capture-capable (DE25_NO_CAPTURE_KITS=""), CBL can take the switch.
            with patch.dict(os.environ, {"DE25_NO_CAPTURE_KITS": ""}):
                with patch.object(pool, "SWITCH_FILE", switch):
                    self.assertEqual(pool.hdmi_switch(), "TRWU8CBL")
                with patch.dict(os.environ, {"DE25_HDMI_SWITCH": "J8G"}), patch.object(pool, "SWITCH_FILE", switch):
                    self.assertEqual(pool.hdmi_switch(), "TRWU8J8G")
                with patch.dict(os.environ, {"DE25_HDMI_SWITCH": "TRWU8CBL"}):
                    self.assertEqual(pool.hdmi_switch(), "TRWU8CBL")
                    self.assertEqual(pool.choose_board(True, ("TRWU8J8G", "TRWU8CBL")), "TRWU8CBL")
        with patch.dict(os.environ, {"DE25_HDMI_SWITCH": "J8G"}):
            self.assertEqual(pool.hdmi_switch(), "TRWU8J8G")

    def test_capture_capability_refusal_and_env_precedence(self) -> None:
        with tempfile.TemporaryDirectory(prefix="fes-pool-capflag-") as tmp:
            sdir = Path(tmp)
            for serial in ("TRWU8J8G", "TRWU8CBL", "TRWU8NEW"):
                (sdir / f"de25-{serial}-STATUS.md").write_text("## KIT D25 FREE (baseline verified)\n")

            with patch.dict(os.environ, {"DE25_KIT_STATUS_DIR": str(sdir)}):
                boards = pool.discover_boards()
                self.assertTrue(boards["TRWU8J8G"]["capture_capable"])
                self.assertFalse(boards["TRWU8CBL"]["capture_capable"])
                self.assertTrue(boards["TRWU8NEW"]["capture_capable"])

                # (a) J8G busy + CBL free (CBL incapable) -> no flip advice, waits for J8G.
                note_cbl = pool.refusal(True, ("TRWU8CBL",))
                self.assertIn("J8G", note_cbl)
                self.assertIn("CBL", note_cbl)
                self.assertIn("Waiting for J8G", note_cbl)
                self.assertNotIn("flip the shared HDMI switch", note_cbl)
                self.assertNotIn("DE25_HDMI_SWITCH", note_cbl)

                # (b) J8G busy + CBL free with DE25_NO_CAPTURE_KITS="" -> flip advice returns.
                with patch.dict(os.environ, {"DE25_NO_CAPTURE_KITS": ""}):
                    self.assertTrue(pool.discover_boards()["TRWU8CBL"]["capture_capable"])
                    note_cbl_cap = pool.refusal(True, ("TRWU8CBL",))
                    self.assertIn("flip the shared HDMI switch to CBL", note_cbl_cap)
                    self.assertIn("DE25_HDMI_SWITCH=CBL", note_cbl_cap)

                # (c) J8G busy + NEW free (alone or alongside incapable CBL) -> flip advice names NEW.
                note_new_only = pool.refusal(True, ("TRWU8NEW",))
                self.assertIn("flip the shared HDMI switch to NEW", note_new_only)
                self.assertIn("DE25_HDMI_SWITCH=NEW", note_new_only)
                note_both = pool.refusal(True, ("TRWU8CBL", "TRWU8NEW"))
                self.assertIn("flip the shared HDMI switch to NEW", note_both)
                self.assertIn("DE25_HDMI_SWITCH=NEW", note_both)

                # (d) hdmi_switch ignores an incapable kit named by DE25_HDMI_SWITCH.
                with patch.dict(os.environ, {"DE25_HDMI_SWITCH": "CBL"}):
                    self.assertEqual(pool.hdmi_switch(), "TRWU8J8G")
                with patch.dict(os.environ, {"DE25_NO_CAPTURE_KITS": "CBL,NEW", "DE25_HDMI_SWITCH": "NEW"}):
                    self.assertEqual(pool.hdmi_switch(), "TRWU8J8G")
                    note_both_incap = pool.refusal(True, ("TRWU8CBL", "TRWU8NEW"))
                    self.assertIn("Waiting for J8G", note_both_incap)
                    self.assertNotIn("flip the shared HDMI switch", note_both_incap)
                    self.assertNotIn("DE25_HDMI_SWITCH", note_both_incap)

                # DE25_CAPTURE_KITS overrides DE25_NO_CAPTURE_KITS and DEFAULT_NO_CAPTURE_SERIALS.
                with patch.dict(os.environ, {
                    "DE25_NO_CAPTURE_KITS": "CBL,NEW",
                    "DE25_CAPTURE_KITS": "NEW",
                    "DE25_HDMI_SWITCH": "J8G",
                }):
                    self.assertFalse(pool.is_capture_capable("TRWU8J8G"))
                    self.assertFalse(pool.is_capture_capable("TRWU8CBL"))
                    self.assertTrue(pool.is_capture_capable("TRWU8NEW"))
                    self.assertEqual(pool.hdmi_switch(), "TRWU8NEW")

    def test_release_text_trusts_verified_restore_and_untouched_preflight(self) -> None:
        with tempfile.TemporaryDirectory(prefix="fes-pool-release-verdict-") as tmp:
            root = Path(tmp)
            boards = _make_boards(root)
            board = boards["TRWU8CBL"]
            board["status"].write_text(
                "## KIT D25 IN USE (TRWU8CBL) — owner de25-pool-run\n"
            )
            run_dir = root / "child-run"
            run_dir.mkdir()

            def release(rc: int, state: dict | None, verdict: dict | None) -> str:
                if state is None:
                    (run_dir / "state.json").unlink(missing_ok=True)
                else:
                    (run_dir / "state.json").write_text(json.dumps(state))
                if verdict is None:
                    (run_dir / "verdict.json").unlink(missing_ok=True)
                else:
                    (run_dir / "verdict.json").write_text(json.dumps(verdict))
                with patch.dict(os.environ, {"DE25_RUN_DIR": str(run_dir)}):
                    return pool._release_text(board, "TRWU8CBL", rc, "now")

            verified = {"restore_verified": True, "serial": "TRWU8CBL", "kit_id": "de25-cbl"}
            text = release(1, {"mutated": True, "claimed": True}, verified)
            self.assertIn("KIT D25 FREE (baseline verified)", text)
            self.assertIn("restore_verified=true job_rc=1", text)
            self.assertNotIn("RESTORE_INCOMPLETE", text)

            text = release(75, {"mutated": True}, {"restore_verified": True, "kit": "CBL"})
            self.assertIn("KIT D25 FREE (baseline verified)", text)
            self.assertIn("job_rc=75", text)

            text = release(1, {"mutated": True}, {"restore_verified": True, "serial": "TRWU8J8G"})
            self.assertIn("KIT D25 RESTORE_INCOMPLETE", text)
            self.assertNotIn("job_rc=", text)

            # Harnesses write the kit as "NAME (SERIAL)"; both halves must name this kit.
            text = release(1, {"mutated": True}, {"restore_verified": True, "kit": "CBL (TRWU8CBL)"})
            self.assertIn("KIT D25 FREE (baseline verified)", text)

            for kit in ("J8G (TRWU8CBL)", "CBL (TRWU8J8G)", "CBL (TRWU8CBL) x", "CBL ()"):
                text = release(1, {"mutated": True}, {"restore_verified": True, "kit": kit})
                self.assertIn("KIT D25 RESTORE_INCOMPLETE", text, kit)

            text = release(1, {"mutated": True}, {"restore_verified": True})
            self.assertIn("KIT D25 RESTORE_INCOMPLETE", text)

            text = release(3, None, None)
            self.assertIn("KIT D25 FREE (baseline verified)", text)
            self.assertIn("preflight rc=3 before claim or mutation", text)
            self.assertNotIn("RESTORE_INCOMPLETE", text)

            text = release(3, {"claimed": False, "mutated": False}, None)
            self.assertIn("preflight rc=3 before claim or mutation", text)

            text = release(3, {"claimed": True}, None)
            self.assertIn("KIT D25 RESTORE_INCOMPLETE", text)

            text = release(3, {"mutated": True}, None)
            self.assertIn("KIT D25 RESTORE_INCOMPLETE", text)

            text = release(1, None, None)
            self.assertIn("KIT D25 RESTORE_INCOMPLETE", text)
            self.assertNotIn("preflight", text)

            with patch.dict(os.environ, {}, clear=False):
                os.environ.pop("DE25_RUN_DIR", None)
                text = pool._release_text(board, "TRWU8CBL", 3, "now")
            self.assertIn("preflight rc=3 before claim or mutation", text)
            self.assertIn("KIT D25 FREE (baseline verified)", text)

    def test_failed_job_restore_proof(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            board = _make_boards(root)["TRWU8CBL"]
            run = root / "run"
            (run / "kit").mkdir(parents=True)
            (run / "out/restore-menu.1").mkdir(parents=True)
            token = "TRWU8CBL-claim-1"
            verification = {"passed": True, "checks": {"baseline": True},
                "boot_id_changed": False, "boot_ids": {"baseline": "b", "before": "b", "after": "b"},
                "serial": "TRWU8CBL", "claim_token": token}
            verify = run / "kit/restore-after.json"
            verify.write_text(json.dumps(verification))
            (run / "out/menu-baseline-package.txt").write_text("baseline")
            (run / "out/menu-baseline-package.claim").write_text(token + "\n")
            (run / "out/restore-menu.1/claim-token.txt").write_text(token + "\n")
            statuses = run / "out/restore-menu.1/statuses.jsonl"
            healthy = {"protocol": 2, "ok": True, "menu_display": {"available": True,
                "live": {"enabled": True, "faulted": False, "recovery_abandoned": False,
                         "scanout_frame": "matching", "displayed_sequence": 2}}}
            statuses.write_text(json.dumps(healthy) + "\n")
            marker = run / "out/restore-menu.1/serial.txt"
            marker.write_text("FES_MENU_READY seq=1 package=baseline\n")
            command = ["python3", "verifier", "--run-dir", str(run)]
            def release():
                board["status"].write_text("## KIT D25 IN USE (TRWU8CBL)\n")
                with patch.dict(os.environ, {}, clear=False):
                    os.environ.pop("DE25_RUN_DIR", None)
                    return pool._release_text(board, "TRWU8CBL", 1, "now", command, claim_token=token)
            self.assertIn("KIT D25 FREE", release())
            marker.unlink()
            self.assertIn("RESTORE_INCOMPLETE", release())
            receipt = {"kind": "de25_pool restore receipt", "restore_verified": True,
                       "kit": "de25-cbl", "head_match": True, "claim_token": token}
            verdict = run / "verdict.json"
            verdict.write_text(json.dumps(receipt))
            self.assertIn("KIT D25 FREE", release())
            for change in ({"restore_verified": False}, {"restore_verified": None},
                           {"kit": "de25-j8g"}, {"head_match": False}):
                verdict.write_text(json.dumps(receipt | change))
                self.assertIn("RESTORE_INCOMPLETE", release())
            verdict.write_text(json.dumps(receipt))
            verify.write_text(json.dumps(verification | {"passed": False}))
            self.assertIn("RESTORE_INCOMPLETE", release())
            verify.write_text(json.dumps(verification))
            (run / "state.json").write_text(json.dumps({"mutated": True, "claim_token": token}))
            verdict.write_text(json.dumps({"kind": "de25_pool restore receipt", "kit": "de25-cbl", "claim_token": token}))
            self.assertIn("RESTORE_INCOMPLETE", release())

    def test_restore_evidence_rejects_menu_status_hard_failures(self) -> None:
        def status_line(**live_overrides) -> str:
            live = {"enabled": True, "faulted": False, "recovery_abandoned": False,
                    "scanout_frame": "matching", "displayed_sequence": 2}
            live.update(live_overrides)
            return json.dumps({"protocol": 2, "ok": True,
                               "menu_display": {"available": True, "live": live}})

        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            board = _make_boards(root)["TRWU8CBL"]
            run = root / "run"
            (run / "kit").mkdir(parents=True)
            evidence_dir = run / "out/restore-menu.1"
            evidence_dir.mkdir(parents=True)
            token = "TRWU8CBL-claim-2"
            verification = {"passed": True, "checks": {"baseline": True},
                "boot_id_changed": False, "boot_ids": {"baseline": "b", "before": "b", "after": "b"},
                "serial": "TRWU8CBL", "claim_token": token}
            (run / "kit/restore-after.json").write_text(json.dumps(verification))
            (run / "out/menu-baseline-package.txt").write_text("baseline")
            (run / "out/menu-baseline-package.claim").write_text(token + "\n")
            (evidence_dir / "claim-token.txt").write_text(token + "\n")
            marker = evidence_dir / "serial.txt"
            marker.write_text("FES_MENU_READY seq=1 package=baseline\n")
            statuses = evidence_dir / "statuses.jsonl"
            command = ["python3", "verifier", "--run-dir", str(run)]

            def release(heading: str = "## KIT D25 IN USE (TRWU8CBL)\n") -> str:
                board["status"].write_text(heading)
                with patch.dict(os.environ, {}, clear=False):
                    os.environ.pop("DE25_RUN_DIR", None)
                    return pool._release_text(board, "TRWU8CBL", 1, "now", command, claim_token=token)

            # Healthy statuses + matching marker -> accepted (no regression).
            statuses.write_text(status_line() + "\n" + status_line(displayed_sequence=3) + "\n")
            self.assertTrue(pool._restore_evidence(board, run, claim_token=token)[0])
            self.assertIn("KIT D25 FREE", release())
            self.assertIn("KIT D25 FREE", release("## KIT D25 RESTORE_INCOMPLETE — runner\n"))

            # Hard failures with matching marker -> rejected, release stays RESTORE_INCOMPLETE.
            for label, override in (
                ("faulted", {"faulted": True}),
                ("scanout_mismatched", {"scanout_frame": "mismatched"}),
                ("recovery_abandoned", {"recovery_abandoned": True}),
            ):
                with self.subTest(case=label):
                    statuses.write_text(status_line() + "\n" + status_line(**override) + "\n")
                    ok, _detail = pool._restore_evidence(board, run, claim_token=token)
                    self.assertFalse(ok)
                    self.assertIn("RESTORE_INCOMPLETE", release())
                    self.assertEqual(release("## KIT D25 RESTORE_INCOMPLETE — runner\n"), "")

            # Missing or unreadable statuses.jsonl -> fail-closed rejection.
            statuses.unlink()
            self.assertFalse(pool._restore_evidence(board, run, claim_token=token)[0])
            self.assertIn("RESTORE_INCOMPLETE", release())
            self.assertEqual(release("## KIT D25 RESTORE_INCOMPLETE — runner\n"), "")

            statuses.write_text("{not valid json\n")
            self.assertFalse(pool._restore_evidence(board, run, claim_token=token)[0])
            self.assertIn("RESTORE_INCOMPLETE", release())

            # Faulted status + valid receipt verdict -> rejected.
            receipt = {"kind": "de25_pool restore receipt", "restore_verified": True,
                       "kit": "de25-cbl", "head_match": True, "claim_token": token}
            (run / "verdict.json").write_text(json.dumps(receipt))
            statuses.write_text(status_line(faulted=True) + "\n")
            self.assertFalse(pool._restore_evidence(board, run, claim_token=token)[0])
            self.assertIn("RESTORE_INCOMPLETE", release())
            self.assertEqual(release("## KIT D25 RESTORE_INCOMPLETE — runner\n"), "")

            # Valid receipt verdict with no restore-menu.* dir (TamaGo run) -> accepted.
            statuses.unlink()
            marker.unlink()
            (evidence_dir / "claim-token.txt").unlink()
            evidence_dir.rmdir()
            self.assertTrue(pool._restore_evidence(board, run, claim_token=token)[0])
            self.assertIn("KIT D25 FREE", release())

    def test_invocation_bound_claim_token_rejects_stale_reused_run_dir_proof(self) -> None:
        def status_line(**live_overrides) -> str:
            live = {"enabled": True, "faulted": False, "recovery_abandoned": False,
                    "scanout_frame": "matching", "displayed_sequence": 2}
            live.update(live_overrides)
            return json.dumps({"protocol": 2, "ok": True,
                               "menu_display": {"available": True, "live": live}})

        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            board = _make_boards(root)["TRWU8CBL"]
            run = root / "run"
            old_dir = run / "out/restore-menu.old"
            old_dir.mkdir(parents=True)
            t1, t2 = "TRWU8CBL-run1", "TRWU8CBL-run2"
            verification = {"passed": True, "checks": {"baseline": True},
                "boot_id_changed": False, "boot_ids": {"baseline": "b", "before": "b", "after": "b"},
                "serial": "TRWU8CBL", "claim_token": t1}
            (run / "out/restore-verification.json").write_text(json.dumps(verification))
            (run / "out/menu-baseline-package.txt").write_text("baseline")
            (run / "out/menu-baseline-package.claim").write_text(t1 + "\n")
            (old_dir / "claim-token.txt").write_text(t1 + "\n")
            (old_dir / "statuses.jsonl").write_text(status_line() + "\n")
            (old_dir / "serial.txt").write_text("FES_MENU_READY seq=1 package=baseline\n")
            command = ["python3", "runner", "--run-dir", str(run)]

            # 1. Run-1 proof (T1) is rejected for Run-2 (T2).
            ok, detail = pool._restore_evidence(board, run, claim_token=t2)
            self.assertFalse(ok)
            self.assertIn("claim_token", detail)
            board["status"].write_text("## KIT D25 IN USE (TRWU8CBL)\n")
            with patch.dict(os.environ, {}, clear=False):
                os.environ.pop("DE25_RUN_DIR", None)
                self.assertIn("RESTORE_INCOMPLETE",
                              pool._release_text(board, "TRWU8CBL", 1, "now", command, claim_token=t2))

            # 2. Run-2 has fresh verification + baseline claim + new restore-menu without marker ->
            #    Run-1's FES_MENU_READY in restore-menu.old must not satisfy Run-2.
            (run / "out/restore-verification.json").write_text(json.dumps(verification | {"claim_token": t2}))
            (run / "out/menu-baseline-package.claim").write_text(t2 + "\n")
            new_dir = run / "out/restore-menu.new"
            new_dir.mkdir()
            (new_dir / "claim-token.txt").write_text(t2 + "\n")
            (new_dir / "statuses.jsonl").write_text(status_line() + "\n")
            ok, detail = pool._restore_evidence(board, run, claim_token=t2)
            self.assertFalse(ok)
            self.assertIn("no FES_MENU_READY", detail)

            # 3. Run-1's failed restore-menu.old (T1) does not poison Run-2 (T2) when Run-2's
            #    own restore-menu.new (T2) is healthy with a marker.
            (old_dir / "statuses.jsonl").write_text(status_line(faulted=True) + "\n")
            (new_dir / "serial.txt").write_text("FES_MENU_READY seq=2 package=baseline\n")
            self.assertTrue(pool._restore_evidence(board, run, claim_token=t2)[0])
            board["status"].write_text("## KIT D25 RESTORE_INCOMPLETE — runner\n")
            with patch.dict(os.environ, {}, clear=False):
                os.environ.pop("DE25_RUN_DIR", None)
                self.assertIn("KIT D25 FREE",
                              pool._release_text(board, "TRWU8CBL", 1, "now", command, claim_token=t2))

            # 4. An untagged restore-menu.old (no claim-token.txt) is rejected as proof for T2
            #    and still vetoes if faulted.
            (old_dir / "claim-token.txt").unlink()
            self.assertFalse(pool._restore_evidence(board, run, claim_token=t2)[0])
            (old_dir / "statuses.jsonl").write_text(status_line() + "\n")
            (new_dir / "serial.txt").unlink()
            ok, detail = pool._restore_evidence(board, run, claim_token=t2)
            self.assertFalse(ok)
            self.assertIn("no FES_MENU_READY", detail)

    def test_run_job_exports_claim_token_and_blocks_stale_verdict(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            boards = _make_boards(root)
            board = boards["TRWU8CBL"]
            qdir = root / "queue"
            reused = root / "reused-run"
            reused.mkdir()
            (reused / "verdict.json").write_text(json.dumps({
                "restore_verified": True, "serial": "TRWU8CBL", "kit_id": "de25-cbl",
            }))
            (reused / "state.json").write_text(json.dumps({"mutated": True}))

            with patch.object(pool, "BOARDS", boards):
                # Stale untagged verdict.json in reused dir fails to release rc=1.
                rc = pool.run_job(
                    False,
                    [sys.executable, "-c",
                     "import os, sys; assert os.environ.get('DE25_CLAIM_TOKEN'); sys.exit(1)"],
                    queue_dir_override=qdir,
                )
                self.assertEqual(rc, 1)
                board["status"].write_text("## KIT D25 FREE (baseline verified)\n")

                # Same stale verdict.json with DE25_RUN_DIR set -> rejected as stale.
                with patch.dict(os.environ, {"DE25_RUN_DIR": str(reused)}):
                    rc = pool.run_job(
                        False,
                        [sys.executable, "-c", "import sys; sys.exit(1)"],
                        queue_dir_override=qdir,
                    )
                self.assertEqual(rc, 1)
                self.assertIn("RESTORE_INCOMPLETE", pool._last_heading(board["status"]))

                # Reset ledger: fresh dir with untagged verdict.json written during job -> accepted.
                board["status"].write_text("## KIT D25 FREE (baseline verified)\n")
                fresh = root / "fresh-run"
                fresh.mkdir()
                child = (
                    "import json, pathlib, sys; "
                    "d = pathlib.Path(sys.argv[1]); "
                    "(d / 'state.json').write_text(json.dumps({'mutated': True})); "
                    "(d / 'verdict.json').write_text(json.dumps({'restore_verified': True, 'serial': 'TRWU8CBL'})); "
                    "sys.exit(1)"
                )
                rc = pool.run_job(
                    False,
                    [sys.executable, "-c", child, str(fresh), "--run-dir", str(fresh)],
                    queue_dir_override=qdir,
                )
                self.assertEqual(rc, 1)
                self.assertIn("KIT D25 FREE", pool._last_heading(board["status"]))

                # Child writes RESTORE_INCOMPLETE, then stamps token-bound evidence -> overrides FREE.
                stamped = root / "stamped-run"
                child_stamped = (
                    "import json, os, pathlib, sys; "
                    "d = pathlib.Path(sys.argv[1]); "
                    "tok = os.environ['DE25_CLAIM_TOKEN']; "
                    "(d / 'out/restore-menu.1').mkdir(parents=True); "
                    "(d / 'out/restore-verification.json').write_text(json.dumps({"
                    "'passed': True, 'checks': {'baseline': True}, 'boot_id_changed': False, "
                    "'boot_ids': {'baseline': 'b', 'before': 'b', 'after': 'b'}, "
                    "'serial': 'TRWU8CBL', 'claim_token': tok})); "
                    "(d / 'out/menu-baseline-package.txt').write_text('baseline'); "
                    "(d / 'out/menu-baseline-package.claim').write_text(tok); "
                    "(d / 'out/restore-menu.1/claim-token.txt').write_text(tok); "
                    "(d / 'out/restore-menu.1/statuses.jsonl').write_text(''); "
                    "(d / 'out/restore-menu.1/serial.txt').write_text('FES_MENU_READY seq=1 package=baseline\\n'); "
                    "pathlib.Path(sys.argv[2]).write_text('## KIT D25 RESTORE_INCOMPLETE — runner\\n'); "
                    "sys.exit(1)"
                )
                rc = pool.run_job(
                    False,
                    [sys.executable, "-c", child_stamped, str(stamped), str(board["status"]),
                     "--run-dir", str(stamped)],
                    queue_dir_override=qdir,
                )
                self.assertEqual(rc, 1)
                self.assertIn("KIT D25 FREE", pool._last_heading(board["status"]))

    def test_resolve_job_run_dirs_dedupe_and_ambiguity(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            existing = root / "existing"
            existing.mkdir()
            other = root / "other"
            other.mkdir()
            link = root / "existing-link"
            link.symlink_to(existing)
            alias_through_missing = root / "missing" / ".." / "existing"

            # missing/../existing must NOT normalize onto existing -> fails closed as ambiguous.
            with patch.dict(os.environ, {"DE25_RUN_DIR": str(existing)}):
                resolved, err = pool._resolve_job_run_dirs(["cmd", "--run-dir", str(alias_through_missing)])
            self.assertIsNone(resolved)
            self.assertIn("ambiguous", err)

            # Two distinct existing dirs -> fails closed as ambiguous.
            with patch.dict(os.environ, {"DE25_RUN_DIR": str(existing)}):
                resolved, err = pool._resolve_job_run_dirs(["cmd", "--run-dir", str(other)])
            self.assertIsNone(resolved)
            self.assertIn("ambiguous", err)

            # Malformed --run-dir / --run-dir= -> fails closed.
            with patch.dict(os.environ, {}, clear=False):
                os.environ.pop("DE25_RUN_DIR", None)
                self.assertIn("malformed", pool._resolve_job_run_dirs(["cmd", "--run-dir"])[1])
                self.assertIn("malformed", pool._resolve_job_run_dirs(["cmd", "--run-dir="])[1])
                self.assertIn("malformed", pool._resolve_job_run_dirs(["cmd", "--run-dir", "   "])[1])

            # Symlink to same existing dir dedupes cleanly.
            with patch.dict(os.environ, {"DE25_RUN_DIR": str(existing)}):
                resolved, err = pool._resolve_job_run_dirs(["cmd", f"--run-dir={link}"])
            self.assertEqual(err, "")
            self.assertEqual(resolved, existing.resolve())

    def test_legacy_and_child_free_vetoed_by_hard_failures_and_unreadable_out(self) -> None:
        def status_line(**live_overrides) -> str:
            live = {"enabled": True, "faulted": False, "recovery_abandoned": False,
                    "scanout_frame": "matching", "displayed_sequence": 2}
            live.update(live_overrides)
            return json.dumps({"protocol": 2, "ok": True,
                               "menu_display": {"available": True, "live": live}})

        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            board = _make_boards(root)["TRWU8CBL"]
            run = root / "run"
            ev = run / "out/restore-menu.1"
            ev.mkdir(parents=True)
            verdict = {"restore_verified": True, "serial": "TRWU8CBL", "kit_id": "de25-cbl"}
            (run / "verdict.json").write_text(json.dumps(verdict))
            statuses = ev / "statuses.jsonl"

            # Second Opinion P1: IN USE + DE25_RUN_DIR + valid verdict.json + bad statuses -> RESTORE_INCOMPLETE.
            for label, content in (
                ("faulted", status_line(faulted=True) + "\n"),
                ("mismatched", status_line(scanout_frame="mismatched") + "\n"),
                ("abandoned", status_line(recovery_abandoned=True) + "\n"),
                ("malformed", "{bad json\n"),
                ("missing", None),
            ):
                with self.subTest(p1=label):
                    if content is None:
                        statuses.unlink(missing_ok=True)
                    else:
                        statuses.write_text(content)
                    board["status"].write_text("## KIT D25 IN USE (TRWU8CBL)\n")
                    with patch.dict(os.environ, {"DE25_RUN_DIR": str(run)}):
                        text = pool._release_text(board, "TRWU8CBL", 1, "now")
                    self.assertIn("RESTORE_INCOMPLETE", text)

            # Second Opinion P1 (#484): rc=3 + DE25_RUN_DIR unset + --run-dir with mutated=true -> RESTORE_INCOMPLETE.
            statuses.write_text(status_line() + "\n")
            (run / "verdict.json").unlink()
            (run / "state.json").write_text(json.dumps({"mutated": True}))
            board["status"].write_text("## KIT D25 IN USE (TRWU8CBL)\n")
            with patch.dict(os.environ, {}, clear=False):
                os.environ.pop("DE25_RUN_DIR", None)
                text = pool._release_text(board, "TRWU8CBL", 3, "now", ["runner", "--run-dir", str(run)])
            self.assertIn("RESTORE_INCOMPLETE", text)

            # #485: child-written FREE with faulted/unreadable statuses or failed verification -> RESTORE_INCOMPLETE.
            (run / "state.json").unlink()
            statuses.write_text(status_line(faulted=True) + "\n")
            board["status"].write_text("## KIT D25 FREE (baseline verified)\n")
            with patch.dict(os.environ, {}, clear=False):
                os.environ.pop("DE25_RUN_DIR", None)
                text = pool._release_text(board, "TRWU8CBL", 0, "now", ["runner", "--run-dir", str(run)])
            self.assertIn("RESTORE_INCOMPLETE", text)
            self.assertIn("child wrote FREE", text)

            # Healthy statuses + child-written FREE -> returns "".
            statuses.write_text(status_line() + "\n")
            with patch.dict(os.environ, {}, clear=False):
                os.environ.pop("DE25_RUN_DIR", None)
                self.assertEqual(pool._release_text(board, "TRWU8CBL", 0, "now", ["runner", "--run-dir", str(run)]), "")

            # Failed restore-verification.json + child-written FREE -> RESTORE_INCOMPLETE.
            (run / "out/restore-verification.json").write_text(json.dumps({
                "passed": False, "checks": {"baseline": False}, "serial": "TRWU8CBL",
            }))
            with patch.dict(os.environ, {}, clear=False):
                os.environ.pop("DE25_RUN_DIR", None)
                self.assertIn("RESTORE_INCOMPLETE",
                              pool._release_text(board, "TRWU8CBL", 0, "now", ["runner", "--run-dir", str(run)]))
            (run / "out/restore-verification.json").unlink()

            # Second Opinion P2: unreadable out/ (os.scandir PermissionError, chmod 0o111 if non-root,
            # out as regular file, broken symlink) + valid receipt -> RESTORE_INCOMPLETE.
            receipt = {"kind": "de25_pool restore receipt", "restore_verified": True,
                       "kit": "de25-cbl", "head_match": True, "claim_token": "tok"}
            (run / "verdict.json").write_text(json.dumps(receipt))
            (run / "kit").mkdir(exist_ok=True)
            (run / "kit/restore-after.json").write_text(json.dumps({
                "passed": True, "checks": {"baseline": True},
                "boot_id_changed": False, "boot_ids": {"baseline": "b", "before": "b", "after": "b"},
                "serial": "TRWU8CBL", "claim_token": "tok",
            }))
            board["status"].write_text("## KIT D25 IN USE (TRWU8CBL)\n")
            with patch("de25_pool.os.scandir", side_effect=PermissionError("denied")):
                self.assertFalse(pool._restore_evidence(board, run, claim_token="tok")[0])
                with patch.dict(os.environ, {}, clear=False):
                    os.environ.pop("DE25_RUN_DIR", None)
                    self.assertIn("RESTORE_INCOMPLETE",
                                  pool._release_text(board, "TRWU8CBL", 1, "now",
                                                     ["runner", "--run-dir", str(run)], claim_token="tok"))
            if os.geteuid() != 0:
                (run / "out").chmod(0o111)
                try:
                    self.assertFalse(pool._restore_evidence(board, run, claim_token="tok")[0])
                finally:
                    (run / "out").chmod(0o755)
            # Broken symlink / regular file for out/.
            shutil.rmtree(run / "out")
            (run / "out").write_text("not a dir")
            self.assertFalse(pool._restore_evidence(board, run, claim_token="tok")[0])
            (run / "out").unlink()
            (run / "out").symlink_to(run / "missing-target")
            self.assertFalse(pool._restore_evidence(board, run, claim_token="tok")[0])

    def test_488_rc0_failed_verification_and_kindless_verdict_kit_identity(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            board = _make_boards(root)["TRWU8CBL"]
            run = root / "run"
            (run / "out").mkdir(parents=True)
            (run / "kit").mkdir()

            # #488 item 1: rc=0 + IN USE + no state.json + failed out/restore-verification.json -> RESTORE_INCOMPLETE.
            (run / "out/restore-verification.json").write_text(json.dumps({
                "passed": False, "checks": {"baseline": False}, "serial": "TRWU8CBL",
            }))
            board["status"].write_text("## KIT D25 IN USE (TRWU8CBL)\n")
            with patch.dict(os.environ, {}, clear=False):
                os.environ.pop("DE25_RUN_DIR", None)
                text = pool._release_text(board, "TRWU8CBL", 0, "now", ["runner", "--run-dir", str(run)])
            self.assertIn("RESTORE_INCOMPLETE", text)
            (run / "out/restore-verification.json").unlink()

            # #488 item 2: rc=0 + IN USE + mutated=true + kindless verdict.json naming wrong kit -> RESTORE_INCOMPLETE.
            (run / "state.json").write_text(json.dumps({"mutated": True}))
            (run / "verdict.json").write_text(json.dumps({"restore_verified": True, "serial": "TRWU8J8G"}))
            board["status"].write_text("## KIT D25 IN USE (TRWU8CBL)\n")
            with patch.dict(os.environ, {}, clear=False):
                os.environ.pop("DE25_RUN_DIR", None)
                text = pool._release_text(board, "TRWU8CBL", 0, "now", ["runner", "--run-dir", str(run)])
            self.assertIn("RESTORE_INCOMPLETE", text)

            # _restore_evidence with mutated=true + kindless verdict.json naming wrong kit -> rejected.
            tok = "TRWU8CBL-488"
            (run / "kit/restore-after.json").write_text(json.dumps({
                "passed": True, "checks": {"baseline": True},
                "boot_id_changed": False, "boot_ids": {"baseline": "b", "before": "b", "after": "b"},
                "serial": "TRWU8CBL", "claim_token": tok,
            }))
            (run / "verdict.json").write_text(json.dumps({
                "restore_verified": True, "serial": "TRWU8J8G", "claim_token": tok,
            }))
            ok, detail = pool._restore_evidence(board, run, claim_token=tok)
            self.assertFalse(ok)
            self.assertIn("another kit", detail)

    def test_489_positional_arguments_are_not_inferred_as_run_dirs(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            board = _make_boards(root)["TRWU8CBL"]
            old_good = root / "old-good"
            (old_good / "kit").mkdir(parents=True)
            (old_good / "verdict.json").write_text(json.dumps({
                "kind": "de25_pool restore receipt", "restore_verified": True,
                "kit": "de25-cbl", "head_match": True, "claim_token": "tok",
            }))
            (old_good / "kit/restore-after.json").write_text(json.dumps({
                "passed": True, "checks": {"baseline": True},
                "boot_id_changed": False, "boot_ids": {"baseline": "b", "before": "b", "after": "b"},
                "serial": "TRWU8CBL", "claim_token": "tok",
            }))
            with patch.dict(os.environ, {}, clear=False):
                os.environ.pop("DE25_RUN_DIR", None)
                resolved, err = pool._resolve_job_run_dirs(["runner", "--baseline-dir", str(old_good), str(old_good)])
                self.assertIsNone(resolved)
                self.assertEqual(err, "")
                board["status"].write_text("## KIT D25 IN USE (TRWU8CBL)\n")
                text = pool._release_text(board, "TRWU8CBL", 1, "now",
                                          ["runner", "--baseline-dir", str(old_good), str(old_good)],
                                          claim_token="tok")
            self.assertIn("RESTORE_INCOMPLETE", text)

    def test_489_powerboat_callers_pass_and_validate_explicit_run_dir(self) -> None:
        import subprocess
        scripts_dir = Path(__file__).resolve().parents[1] / "scripts/powerboat"
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            run_dir = root / "run"
            wrong_dir = root / "wrong"
            run_dir.mkdir()
            wrong_dir.mkdir()
            seen = root / "seen.txt"
            watch_dir = root / "watch"
            watch_dir.mkdir()
            (watch_dir / "result.txt").write_text("DONE\n")

            lw_stub = root / "lw-start"
            lw_stub.write_text(
                "#!/bin/bash\n"
                "shift 3\n"
                '"$@" >/dev/null\n'
                f'echo "{watch_dir}"\n'
            )
            lw_stub.chmod(0o755)

            core_stub = root / "hil-de25-core.sh"
            core_stub.write_text(
                "#!/bin/bash\n"
                f'printf "%s\\n" "${{DE25_RUN_DIR:-}}" > "{seen}"\n'
                'echo PASS > "$5/verdict"\n'
            )
            core_stub.chmod(0o755)

            env = dict(os.environ, LW_REPO="fes-system/fes", LW_PR="123", LW_HEAD="a" * 40,
                       LW_START=str(lw_stub), FES_NIGHTLY_HIL_DE25_CORE=str(core_stub))
            env.pop("DE25_RUN_DIR", None)
            proc = subprocess.run(
                ["bash", str(scripts_dir / "hil-de25-watch.sh"), "CBL", "123", "a" * 40, str(root / "build"), str(run_dir)],
                env=env, capture_output=True, text=True, check=False,
            )
            self.assertEqual(proc.returncode, 0, proc.stderr)
            self.assertEqual(seen.read_text(encoding="utf-8").strip(), str(run_dir))

            core_script = (scripts_dir / "hil-de25-core.sh").read_text(encoding="utf-8")
            start = core_script.index('if [ "${DE25_POOL_HELD:-0}" = 1 ]; then')
            end = core_script.index("\nelse\n", start)
            guard = core_script[start:end] + "\nfi\n"
            status_file = root / "STATUS.md"
            status_file.write_text("## KIT D25 FREE (baseline verified)\n")
            mismatch = subprocess.run(
                ["bash", "-euo", "pipefail", "-c", guard],
                env=dict(os.environ, DE25_POOL_HELD="1", DE25_SERIAL="TRWU8CBL",
                         SERIAL="TRWU8CBL", D=str(run_dir), DE25_RUN_DIR=str(wrong_dir),
                         STATUS=str(status_file)),
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(mismatch.returncode, 3, mismatch.stdout + mismatch.stderr)
            self.assertIn("DE25_RUN_DIR mismatch", mismatch.stdout + mismatch.stderr)
            self.assertEqual((run_dir / "verdict").read_text(encoding="utf-8").strip(), "NOTSTARTED")

            (run_dir / "verdict").unlink()
            match = subprocess.run(
                ["bash", "-euo", "pipefail", "-c", guard],
                env=dict(os.environ, DE25_POOL_HELD="1", DE25_SERIAL="TRWU8CBL",
                         SERIAL="TRWU8CBL", D=str(run_dir), DE25_RUN_DIR=str(run_dir),
                         STATUS=str(status_file)),
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(match.returncode, 0, match.stdout + match.stderr)

    def test_discover_boards_from_status_dir_with_three_kits(self) -> None:
        with tempfile.TemporaryDirectory(prefix="fes-pool-discover-") as tmp:
            root = Path(tmp)
            sdir = root / "kit-status"
            ldir = root / "locks"
            bdir = root / "baselines"
            sdir.mkdir()
            bdir.mkdir()
            for serial in ("TRWU8J8G", "TRWU8CBL", "TRWU8NEW"):
                (sdir / f"de25-{serial}-STATUS.md").write_text("## KIT D25 FREE (baseline verified)\n")
            # Non-DE25 or lock files must be ignored by discovery.
            (sdir / "kitA-STATUS.md").write_text("## KIT A FREE\n")
            (sdir / "de25-TRWU8J8G-STATUS.lock").write_text("")
            (sdir / "notes.txt").write_text("ignore")

            with patch.dict(os.environ, {
                "DE25_KIT_STATUS_DIR": str(sdir),
                "DE25_LOCKS_DIR": str(ldir),
                "DE25_BASELINES_DIR": str(bdir),
            }):
                boards = pool.discover_boards()
                self.assertEqual(set(boards), {"TRWU8J8G", "TRWU8CBL", "TRWU8NEW"})
                self.assertEqual(set(pool.BOARDS), {"TRWU8J8G", "TRWU8CBL", "TRWU8NEW"})
                self.assertEqual(dict(pool.SHORT), {
                    "TRWU8CBL": "CBL",
                    "TRWU8J8G": "J8G",
                    "TRWU8NEW": "NEW",
                })
                self.assertEqual(pool.short_name("TRWU8XYZ"), "XYZ")

                new_board = pool.BOARDS["TRWU8NEW"]
                self.assertEqual(new_board["kit_id"], "de25-new")
                self.assertEqual(new_board["status"], sdir / "de25-TRWU8NEW-STATUS.md")
                self.assertEqual(new_board["locks"], (
                    sdir / "de25-TRWU8NEW-STATUS.lock",
                    sdir / "de25-TRWU8NEW-STATUS.md.lock",
                    sdir / "de25-TRWU8NEW-UART.lock",
                    ldir / "de25-new.lock",
                ))
                self.assertEqual(
                    new_board["restore_baseline"],
                    str(bdir / "current-restore-de25-TRWU8NEW.json"),
                )
                self.assertEqual(
                    pool.BOARDS["TRWU8CBL"]["restore_baseline"],
                    str(bdir / "current-restore-de25-TRWU8CBL.json"),
                )

                # Legacy J8G filename fallback applies only when serial-named file is absent.
                (bdir / "current-restore-de25.json").write_text("{}")
                self.assertEqual(
                    pool.BOARDS["TRWU8J8G"]["restore_baseline"],
                    str(bdir / "current-restore-de25.json"),
                )
                (bdir / "current-restore-de25-TRWU8J8G.json").write_text("{}")
                self.assertEqual(
                    pool.BOARDS["TRWU8J8G"]["restore_baseline"],
                    str(bdir / "current-restore-de25-TRWU8J8G.json"),
                )

    def test_third_discovered_kit_selectable_and_runnable_for_non_video_job(self) -> None:
        with tempfile.TemporaryDirectory(prefix="fes-pool-three-") as tmp:
            root = Path(tmp)
            sdir = root / "kit-status"
            ldir = root / "locks"
            bdir = root / "baselines"
            qdir = root / "queue"
            sdir.mkdir()
            bdir.mkdir()
            for serial in ("TRWU8J8G", "TRWU8CBL", "TRWU8NEW"):
                (sdir / f"de25-{serial}-STATUS.md").write_text("## KIT D25 FREE (baseline verified)\n")
            # Mark J8G busy in ledger, hold lock on CBL, leave NEW free.
            (sdir / "de25-TRWU8J8G-STATUS.md").write_text("## KIT D25 IN USE (TRWU8J8G) — owner other\n")

            with patch.dict(os.environ, {
                "DE25_KIT_STATUS_DIR": str(sdir),
                "DE25_LOCKS_DIR": str(ldir),
                "DE25_BASELINES_DIR": str(bdir),
                "DE25_QUEUE_DIR": str(qdir),
            }):
                with _lock_board(pool.BOARDS["TRWU8CBL"]):
                    avail = pool.available_boards()
                    self.assertEqual(avail, ("TRWU8NEW",))
                    self.assertEqual(pool.choose_board(False, avail), "TRWU8NEW")
                    self.assertIsNone(pool.choose_board(True, avail))
                    note = pool.refusal(True, avail)
                    self.assertIn("J8G", note)
                    self.assertIn("NEW", note)
                    self.assertNotIn("D25", note)

                    out_file = root / "picked.txt"
                    child = (
                        "import os, pathlib; "
                        f"pathlib.Path({str(out_file)!r}).write_text("
                        "f\"{os.environ['DE25_SERIAL']}:{os.environ['DE25_KIT_ID']}:{os.environ['DE25_RESTORE_BASELINE']}\")"
                    )
                    rc = pool.run_job(False, [sys.executable, "-c", child], queue_dir_override=qdir)
                    self.assertEqual(rc, 0)
                    self.assertEqual(
                        out_file.read_text(),
                        f"TRWU8NEW:de25-new:{bdir / 'current-restore-de25-TRWU8NEW.json'}",
                    )

                    # --kit NEW works via CLI for non-video and refuses video with real short names.
                    rc_cli = pool.main(["--needs-video", "no", "--kit", "NEW", "--run", "--", sys.executable, "-c", "pass"])
                    self.assertEqual(rc_cli, 0)

                    err = io.StringIO()
                    with redirect_stderr(err):
                        rc_vid = pool.main(["--needs-video", "yes", "--kit", "NEW", "--run", "--", sys.executable, "-c", "pass"])
                    self.assertEqual(rc_vid, 4)
                    self.assertIn("J8G", err.getvalue())
                    self.assertIn("NEW", err.getvalue())
                    self.assertNotIn("D25", err.getvalue())

                # Moving HDMI switch to NEW enables video selection on TRWU8NEW.
                with patch.dict(os.environ, {"DE25_HDMI_SWITCH": "NEW"}):
                    self.assertEqual(pool.hdmi_switch(), "TRWU8NEW")
                    self.assertEqual(pool.choose_board(True, ("TRWU8CBL", "TRWU8NEW")), "TRWU8NEW")
                    self.assertEqual(pool.choose_board(False, ("TRWU8CBL", "TRWU8NEW")), "TRWU8CBL")
                    self.assertEqual(pool.queue_status(qdir)["hdmi_switch"], "NEW")

    def test_empty_discovery_dir_returns_no_boards(self) -> None:
        with tempfile.TemporaryDirectory(prefix="fes-pool-empty-") as tmp:
            with patch.dict(os.environ, {"DE25_KIT_STATUS_DIR": tmp}):
                self.assertEqual(pool.discover_boards(), {})
                self.assertEqual(dict(pool.BOARDS), {})
                self.assertEqual(pool.available_boards(), ())
                self.assertIsNone(pool.choose_board(False))

    def test_network_video_uses_any_kit_and_exports_mode(self) -> None:
        with tempfile.TemporaryDirectory(prefix="fes-pool-net-") as tmp:
            root = Path(tmp)
            sdir, ldir, bdir, qdir = root / "status", root / "locks", root / "base", root / "queue"
            for d in (sdir, ldir, bdir, qdir):
                d.mkdir()
            for serial in ("TRWU8J8G", "TRWU8CBL"):
                (sdir / f"de25-{serial}-STATUS.md").write_text("## KIT D25 FREE (baseline verified)\n")
            picked = root / "mode.txt"
            env = {
                "DE25_KIT_STATUS_DIR": str(sdir),
                "DE25_LOCKS_DIR": str(ldir),
                "DE25_BASELINES_DIR": str(bdir),
                "DE25_QUEUE_DIR": str(qdir),
            }
            with patch.dict(os.environ, env):
                self.assertEqual(pool.choose_board("network", ("TRWU8J8G", "TRWU8CBL"), "TRWU8J8G"), "TRWU8CBL")
                self.assertEqual(pool.choose_board(None, ("TRWU8J8G", "TRWU8CBL"), "TRWU8J8G"), "TRWU8CBL")
                self.assertEqual(pool.choose_board("network", ("TRWU8J8G",), "TRWU8J8G"), "TRWU8J8G")
                self.assertEqual(pool.refusal("network", ("TRWU8CBL",), "TRWU8J8G"), "")
                self.assertEqual(pool._ticket_candidates("network", "CBL", "TRWU8J8G"), ("TRWU8CBL",))
                self.assertIsNone(pool.choose_board("hdmi", ("TRWU8CBL",), "TRWU8J8G"))
                rc = pool.main([
                    "--needs-video", "network", "--run", "--",
                    sys.executable, "-c",
                    f"import os, pathlib; pathlib.Path({str(picked)!r}).write_text(os.environ['DE25_SERIAL'] + ':' + os.environ['DE25_VIDEO_MODE'])",
                ])
                self.assertEqual(rc, 0)
                self.assertEqual(picked.read_text(), "TRWU8CBL:network")
                omitted = root / "omitted.txt"
                rc_omitted = pool.main([
                    "--run", "--",
                    sys.executable, "-c",
                    f"import os, pathlib; pathlib.Path({str(omitted)!r}).write_text(os.environ['DE25_SERIAL'] + ':' + os.environ['DE25_VIDEO_MODE'])",
                ])
                self.assertEqual(rc_omitted, 0)
                self.assertEqual(omitted.read_text(), "TRWU8CBL:network")

    def test_live_serial_console_detection_and_routing(self) -> None:
        with tempfile.TemporaryDirectory(prefix="fes-pool-serial-") as tmp:
            root = Path(tmp)
            sdir, ldir, bdir, qdir, by_id = (
                root / "status", root / "locks", root / "base", root / "queue", root / "by-id"
            )
            for d in (sdir, ldir, bdir, qdir, by_id):
                d.mkdir()
            for serial in ("TRWU8J8G", "TRWU8CBL"):
                (sdir / f"de25-{serial}-STATUS.md").write_text("## KIT D25 FREE (baseline verified)\n")
            (sdir / "joined-de25-NET254461-STATUS.md").write_text("## KIT D25 FREE (baseline verified)\n")
            # Only J8G has a local USB-serial symlink; CBL's USB is attached elsewhere.
            (by_id / "usb-TERASIC_DE25-Nano_TRWU8J8G-if02-port0").write_text("")
            (by_id / "usb-TERASIC_DE25-Nano_NET254461-if02-port0").write_text("")

            env = {
                "DE25_KIT_STATUS_DIR": str(sdir),
                "DE25_LOCKS_DIR": str(ldir),
                "DE25_BASELINES_DIR": str(bdir),
                "DE25_QUEUE_DIR": str(qdir),
                "DE25_SERIAL_BY_ID_DIR": str(by_id),
            }
            with patch.dict(os.environ, env):
                os.environ.pop("DE25_SERIAL_KITS", None)
                os.environ.pop("DE25_NO_SERIAL_KITS", None)

                self.assertTrue(pool.has_serial_console("TRWU8J8G"))
                self.assertFalse(pool.has_serial_console("TRWU8CBL"))
                self.assertFalse(pool.has_serial_console("NET254461"))
                self.assertIn("serial", pool.board_capabilities("TRWU8J8G"))
                self.assertNotIn("serial", pool.board_capabilities("TRWU8CBL"))
                self.assertNotIn("serial", pool.board_capabilities("NET254461"))

                # Non-serial jobs still route to CBL (and joined kits with --joined-kits).
                self.assertEqual(pool.choose_board(False, ("TRWU8J8G", "TRWU8CBL"), "TRWU8J8G"), "TRWU8CBL")
                self.assertEqual(pool.choose_board("network", ("TRWU8J8G", "TRWU8CBL"), "TRWU8J8G"), "TRWU8CBL")
                self.assertIn(
                    "NET254461",
                    pool.eligible_boards(False, "TRWU8J8G", joined_kits=True, needs_serial=False),
                )

                # Serial jobs skip CBL and joined kits, routing to J8G.
                self.assertEqual(
                    pool.choose_board(False, ("TRWU8J8G", "TRWU8CBL"), "TRWU8J8G", needs_serial=True),
                    "TRWU8J8G",
                )
                self.assertNotIn(
                    "NET254461",
                    pool.eligible_boards(False, "TRWU8J8G", joined_kits=True, needs_serial=True),
                )
                self.assertIsNone(
                    pool.choose_board(False, ("TRWU8CBL",), "TRWU8J8G", needs_serial=True)
                )
                note = pool.refusal(False, ("TRWU8CBL",), "TRWU8J8G", needs_serial=True)
                self.assertIn("CBL", note)
                self.assertIn("J8G", note)
                self.assertIn("USB-serial", note)

                # --kit CBL --needs-serial refuses with exit 4 naming the missing path.
                err = io.StringIO()
                with redirect_stderr(err):
                    rc_refuse = pool.main([
                        "--needs-video", "no", "--needs-serial", "--kit", "CBL",
                        "--run", "--", sys.executable, "-c", "pass",
                    ])
                self.assertEqual(rc_refuse, 4)
                self.assertIn("no local USB-serial console", err.getvalue())

                # Running with --needs-serial without --kit selects J8G and exports DE25_NEEDS_SERIAL=1.
                picked = root / "picked.txt"
                rc_run = pool.main([
                    "--needs-video", "no", "--needs-serial", "--joined-kits", "--run", "--",
                    sys.executable, "-c",
                    f"import os, pathlib; pathlib.Path({str(picked)!r}).write_text(os.environ['DE25_SERIAL'] + ':' + os.environ['DE25_NEEDS_SERIAL'])",
                ])
                self.assertEqual(rc_run, 0)
                self.assertEqual(picked.read_text(), "TRWU8J8G:1")

                # When both J8G and CBL have USB-serial, non-capture kit (CBL) is preferred.
                (by_id / "usb-TERASIC_DE25-Nano_TRWU8CBL-if02-port0").write_text("")
                self.assertEqual(
                    pool.choose_board(False, ("TRWU8J8G", "TRWU8CBL"), "TRWU8J8G", needs_serial=True),
                    "TRWU8CBL",
                )

                # DE25_NO_SERIAL_KITS and DE25_SERIAL_KITS env overrides take precedence.
                with patch.dict(os.environ, {"DE25_NO_SERIAL_KITS": "CBL"}):
                    self.assertFalse(pool.has_serial_console("TRWU8CBL"))
                    self.assertTrue(pool.has_serial_console("TRWU8J8G"))
                with patch.dict(os.environ, {"DE25_SERIAL_KITS": "CBL", "DE25_NO_SERIAL_KITS": "CBL"}):
                    self.assertTrue(pool.has_serial_console("TRWU8CBL"))
                    self.assertFalse(pool.has_serial_console("TRWU8J8G"))

                # Earlier FIFO ticket with needs_serial reserves J8G only, not CBL.
                tickets = [{"id": "001", "needs_video": False, "needs_serial": True, "only": None, "joined_kits": False}]
                with patch.dict(os.environ, {"DE25_NO_SERIAL_KITS": "CBL"}):
                    self.assertTrue(pool._board_reserved_by_earlier("TRWU8J8G", "002", tickets, "TRWU8J8G"))
                    self.assertFalse(pool._board_reserved_by_earlier("TRWU8CBL", "002", tickets, "TRWU8J8G"))

    def test_joined_kit_with_verified_usb_serial_binding_serves_needs_serial(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            sdir, ldir, bdir, by_id = root / "status", root / "locks", root / "base", root / "by-id"
            for d in (sdir, ldir, bdir, by_id):
                d.mkdir(parents=True)
            (sdir / "de25-TRWU8J8G-STATUS.md").write_text("\n## KIT D25 FREE (baseline verified)\n")
            (sdir / "joined-de25-NETDDEE96-STATUS.md").write_text("\n## KIT D25 FREE (baseline verified)\n")
            (sdir / "joined-de25-NET254461-STATUS.md").write_text("\n## KIT D25 FREE (baseline verified)\n")
            j8g_uart = by_id / "usb-TERASIC_DE25-Nano_TRWU8J8G-if02-port0"
            e96_uart = by_id / "usb-TERASIC_DE25-Nano_TRWJP4P7-if02-port0"
            j8g_uart.write_text("")
            e96_uart.write_text("")
            (bdir / "current-restore-de25-NETDDEE96.json").write_text(json.dumps({
                "serial": "NETDDEE96",
                "usb_serial": "TRWJP4P7",
                "uart_dev": str(e96_uart),
                "joined": {"mac": "02:00:00:dd:ee:96"},
            }))
            (bdir / "current-restore-de25-NET254461.json").write_text(json.dumps({
                "serial": "NET254461",
                "joined": {"mac": "02:00:00:25:44:61"},
            }))

            env = {
                "DE25_KIT_STATUS_DIR": str(sdir),
                "DE25_LOCKS_DIR": str(ldir),
                "DE25_BASELINES_DIR": str(bdir),
                "DE25_SERIAL_BY_ID_DIR": str(by_id),
                "DE25_HDMI_SWITCH": "TRWU8J8G",
            }
            with patch.dict(os.environ, env, clear=False):
                self.assertTrue(pool.has_serial_console("TRWU8J8G"))
                self.assertTrue(pool.has_serial_console("NETDDEE96"))
                self.assertFalse(pool.has_serial_console("NET254461"))
                self.assertIn("serial", pool.board_capabilities("NETDDEE96"))
                self.assertNotIn("serial", pool.board_capabilities("NET254461"))
                self.assertEqual(
                    pool.eligible_boards(False, "TRWU8J8G", joined_kits=True, needs_serial=True),
                    ("NETDDEE96", "TRWU8J8G"),
                )
                self.assertEqual(
                    pool.eligible_boards(False, "TRWU8J8G", joined_kits=False, needs_serial=True),
                    ("TRWU8J8G",),
                )
                self.assertEqual(
                    pool.choose_board(False, ("NETDDEE96", "TRWU8J8G"), "TRWU8J8G", joined_kits=True, needs_serial=True),
                    "NETDDEE96",
                )
                self.assertIn(sdir / "de25-TRWJP4P7-UART.lock", pool.discover_boards()["NETDDEE96"]["locks"])
                picked = root / "picked-env"
                with patch.object(pool, "_keep_out", return_value=""):
                    rc = pool.main([
                        "--needs-video", "no", "--needs-serial", "--joined-kits", "--quiet", "--run", "--",
                        sys.executable, "-c",
                        f"import os, pathlib; pathlib.Path({str(picked)!r}).write_text(os.environ['DE25_SERIAL'] + '|' + os.environ.get('DE25_UART_DEV', ''))",
                    ])
                self.assertEqual(rc, 0)
                self.assertEqual(picked.read_text(), f"NETDDEE96|{e96_uart}")

                # If the bound USB-serial symlink disappears, the joined kit loses serial capability.
                e96_uart.unlink()
                self.assertFalse(pool.has_serial_console("NETDDEE96"))
                self.assertEqual(
                    pool.eligible_boards(False, "TRWU8J8G", joined_kits=True, needs_serial=True),
                    ("TRWU8J8G",),
                )


if __name__ == "__main__":
    unittest.main()
