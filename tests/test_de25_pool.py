from __future__ import annotations

from contextlib import ExitStack, contextmanager, redirect_stderr
import fcntl
import io
import json
import os
from pathlib import Path
import signal
import subprocess
import sys
import tempfile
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
        env = patch.dict(os.environ, {}, clear=False)
        env.start()
        os.environ.pop("DE25_HDMI_SWITCH", None)
        self.addCleanup(env.stop)
        switch = patch.object(pool, "SWITCH_FILE", Path("/no/such/de25-hdmi-switch"))
        switch.start()
        self.addCleanup(switch.stop)

    def test_capability_routing_matrix_passes(self) -> None:
        report = pool.check()
        self.assertTrue(report["passed"], report)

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
        self.assertEqual(pool.choose_board(None, ("TRWU8J8G", "TRWU8CBL")), "TRWU8J8G")
        self.assertEqual(pool.choose_board(False, ("TRWU8J8G", "TRWU8CBL")), "TRWU8CBL")
        self.assertIsNone(pool.choose_board(True, ("TRWU8CBL",)))
        self.assertEqual(pool._ticket_candidates(True, "CBL"), ())
        self.assertEqual(pool._ticket_candidates(None, "CBL"), ())
        self.assertEqual(pool._ticket_candidates(False, "CBL"), ("TRWU8CBL",))
        err = io.StringIO()
        with redirect_stderr(err):
            refused = pool.run_job(True, [sys.executable, "-c", "pass"], only="CBL")
        self.assertEqual(refused, 4)
        self.assertIn("refused: CBL", err.getvalue())
        with redirect_stderr(err):
            undeclared = pool.run_job(None, [sys.executable, "-c", "pass"], only="CBL")
        self.assertEqual(undeclared, 4)

        with tempfile.TemporaryDirectory() as tmp:
            switch = Path(tmp) / "DE25_HDMI_SWITCH"
            switch.write_text("cbl\n")
            with patch.object(pool, "SWITCH_FILE", switch):
                self.assertEqual(pool.hdmi_switch(), "TRWU8CBL")
            with patch.dict(os.environ, {"DE25_HDMI_SWITCH": "J8G"}), patch.object(pool, "SWITCH_FILE", switch):
                self.assertEqual(pool.hdmi_switch(), "TRWU8J8G")
        with patch.dict(os.environ, {"DE25_HDMI_SWITCH": "TRWU8CBL"}):
            self.assertEqual(pool.hdmi_switch(), "TRWU8CBL")
            self.assertEqual(pool.choose_board(True, ("TRWU8J8G", "TRWU8CBL")), "TRWU8CBL")
        with patch.dict(os.environ, {"DE25_HDMI_SWITCH": "J8G"}):
            self.assertEqual(pool.hdmi_switch(), "TRWU8J8G")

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
            verification = {"passed": True, "checks": {"baseline": True},
                "boot_id_changed": False, "boot_ids": {"baseline": "b", "before": "b", "after": "b"},
                "serial": "TRWU8CBL"}
            verify = run / "kit/restore-after.json"
            verify.write_text(json.dumps(verification))
            (run / "out/menu-baseline-package.txt").write_text("baseline")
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
                    return pool._release_text(board, "TRWU8CBL", 1, "now", command)
            self.assertIn("KIT D25 FREE", release())
            marker.unlink()
            self.assertIn("RESTORE_INCOMPLETE", release())
            receipt = {"kind": "de25_pool restore receipt", "restore_verified": True,
                       "kit": "de25-cbl", "head_match": True}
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
            (run / "state.json").write_text(json.dumps({"mutated": True}))
            verdict.write_text(json.dumps({"kind": "de25_pool restore receipt", "kit": "de25-cbl"}))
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
            verification = {"passed": True, "checks": {"baseline": True},
                "boot_id_changed": False, "boot_ids": {"baseline": "b", "before": "b", "after": "b"},
                "serial": "TRWU8CBL"}
            (run / "kit/restore-after.json").write_text(json.dumps(verification))
            (run / "out/menu-baseline-package.txt").write_text("baseline")
            marker = evidence_dir / "serial.txt"
            marker.write_text("FES_MENU_READY seq=1 package=baseline\n")
            statuses = evidence_dir / "statuses.jsonl"
            command = ["python3", "verifier", "--run-dir", str(run)]

            def release(heading: str = "## KIT D25 IN USE (TRWU8CBL)\n") -> str:
                board["status"].write_text(heading)
                with patch.dict(os.environ, {}, clear=False):
                    os.environ.pop("DE25_RUN_DIR", None)
                    return pool._release_text(board, "TRWU8CBL", 1, "now", command)

            # Healthy statuses + matching marker -> accepted (no regression).
            statuses.write_text(status_line() + "\n" + status_line(displayed_sequence=3) + "\n")
            self.assertTrue(pool._restore_evidence(board, run)[0])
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
                    ok, _detail = pool._restore_evidence(board, run)
                    self.assertFalse(ok)
                    self.assertIn("RESTORE_INCOMPLETE", release())
                    self.assertEqual(release("## KIT D25 RESTORE_INCOMPLETE — runner\n"), "")

            # Missing or unreadable statuses.jsonl -> fail-closed rejection.
            statuses.unlink()
            self.assertFalse(pool._restore_evidence(board, run)[0])
            self.assertIn("RESTORE_INCOMPLETE", release())
            self.assertEqual(release("## KIT D25 RESTORE_INCOMPLETE — runner\n"), "")

            statuses.write_text("{not valid json\n")
            self.assertFalse(pool._restore_evidence(board, run)[0])
            self.assertIn("RESTORE_INCOMPLETE", release())

            # Faulted status + valid receipt verdict -> rejected.
            receipt = {"kind": "de25_pool restore receipt", "restore_verified": True,
                       "kit": "de25-cbl", "head_match": True}
            (run / "verdict.json").write_text(json.dumps(receipt))
            statuses.write_text(status_line(faulted=True) + "\n")
            self.assertFalse(pool._restore_evidence(board, run)[0])
            self.assertIn("RESTORE_INCOMPLETE", release())
            self.assertEqual(release("## KIT D25 RESTORE_INCOMPLETE — runner\n"), "")

            # Valid receipt verdict with no restore-menu.* dir (TamaGo run) -> accepted.
            statuses.unlink()
            marker.unlink()
            evidence_dir.rmdir()
            self.assertTrue(pool._restore_evidence(board, run)[0])
            self.assertIn("KIT D25 FREE", release())


if __name__ == "__main__":
    unittest.main()
