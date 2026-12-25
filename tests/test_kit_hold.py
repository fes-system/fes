"""HELD keep-outs: kit_hold.py, and the schedulers' free checks treating HELD as not free."""
from __future__ import annotations

import datetime as dt
import fcntl
import importlib.util
import io
import os
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[1]
FREE_D25 = "## KIT D25 FREE (baseline verified) — de25-j8g; image=abc kit_sw=def boot=b1; released 2026-12-10T10:00:00+02:00."
FREE_A = "## 13:22 EET KIT A FREE — lander-pr2592-control done, baseline verified (MENU confirmed)"


def load(name: str, path: Path):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class KitHoldTests(unittest.TestCase):
    def setUp(self) -> None:
        self.tmp = tempfile.TemporaryDirectory(prefix="fes-kit-hold-")
        self.home = Path(self.tmp.name)
        (self.home / "kit-status").mkdir()
        (self.home / "fes-hil/locks").mkdir(parents=True)
        with patch.dict(os.environ, {"KIT_HOLD_HOME": str(self.home)}):
            self.kh = load("kit_hold_under_test", ROOT / "scripts/powerboat/kit_hold.py")
        self.ledger("J8G").write_text(f"{FREE_D25}\n")
        self.ledger("A").write_text(f"{FREE_A}\n")

    def tearDown(self) -> None:
        self.tmp.cleanup()

    def ledger(self, kit: str) -> Path:
        return self.kh.KITS[kit]["status"]

    def last(self, kit: str) -> str:
        return self.kh.headings(self.ledger(kit))[-1]

    def run_cli(self, *argv: str) -> tuple[int, str, str]:
        out, err = io.StringIO(), io.StringIO()
        with redirect_stdout(out), redirect_stderr(err):
            rc = self.kh.main(list(argv))
        return rc, out.getvalue(), err.getvalue()

    def test_hold_writes_held_and_every_scheduler_sees_not_free(self) -> None:
        rc, out, err = self.run_cli("hold", "J8G", "--owner", "Antigravity-dualboot",
                                    "--reason", "bench card 298cb173 installed (Deano OK)", "--for", "4h")
        self.assertEqual(rc, 0, err)
        last = self.last("J8G")
        self.assertTrue(last.startswith("## KIT D25 HELD (de25-j8g) — owner Antigravity-dualboot; reason bench card"))
        self.assertEqual(self.kh.heading_state(last), "HELD")
        # The runner/hilq marker check and the pool, which nightly DE25 cells use, refuse it.
        self.assertNotIn("KIT D25 FREE (baseline verified)", last)
        pool = load("de25_pool_hold", ROOT / "scripts/powerboat/de25_pool.py")
        with patch.dict(os.environ, {"DE25_KIT_STATUS_DIR": str(self.home / "kit-status"),
                                     "DE25_LOCKS_DIR": str(self.home / "fes-hil/locks"),
                                     "DE25_BASELINES_DIR": str(self.home / "baselines")}):
            self.assertNotIn("TRWU8J8G", pool.available_boards())
            with self.ledger("J8G").open("a") as h:
                h.write(f"\n{FREE_D25}\n")
            self.assertIn("TRWU8J8G", pool.available_boards())
        # The nightly worker reads the DE10 ledgers itself.
        self.assertEqual(self.run_cli("hold", "A", "--owner", "bob", "--reason", "bench")[0], 0)
        worker = load("nightly_kit_worker_hold", ROOT / "scripts/powerboat/nightly-kit-worker.py")
        with patch.object(Path, "home", return_value=self.home):
            self.assertEqual(worker.kit_is_free("A"), (self.last("A"), False))

    def test_a_joined_kit_is_held_by_its_short_name_or_serial(self) -> None:
        ledger = self.home / "kit-status/joined-de25-NET254461-STATUS.md"
        ledger.write_text(FREE_D25.replace("j8g", "461") + "\n")
        self.assertIn("unknown kit '461'", self.run_cli("hold", "461", "--owner", "bob", "--reason", "bench")[2])
        with patch.dict(os.environ, {"KIT_HOLD_HOME": str(self.home)}):
            self.kh = load("kit_hold_joined", ROOT / "scripts/powerboat/kit_hold.py")
        pool = load("de25_pool_joined", ROOT / "scripts/powerboat/de25_pool.py")
        with patch.dict(os.environ, {"DE25_KIT_STATUS_DIR": str(self.home / "kit-status"),
                                     "DE25_LOCKS_DIR": str(self.home / "fes-hil/locks"),
                                     "DE25_BASELINES_DIR": str(self.home / "baselines")}):
            # Both tools must take the same locks, or a hold could land in the middle of a job.
            board = pool.discover_boards()["NET254461"]
            self.assertEqual(set(self.kh.KITS["461"]["locks"]), set(board["locks"]))
            self.assertEqual((self.ledger("461"), self.kh.KITS["461"]["kit_id"]), (board["status"], board["kit_id"]))
            for name in ("461", "net254461"):
                self.assertEqual(self.run_cli("hold", name, "--owner", "bob", "--reason", "bench")[0], 0)
                self.assertTrue(self.last("461").startswith("## KIT D25 HELD (de25-461) — owner bob"))
                self.assertFalse(pool._heading_free(board, self.last("461")))
                self.assertEqual(self.run_cli("release", name, "--owner", "bob", "--unchanged")[0], 0)
                self.assertTrue(pool._heading_free(board, self.last("461")))
        self.assertTrue(any(line.startswith("461 ") for line in self.kh.status_lines()))

    def test_status_shows_held_apart_from_restore_incomplete(self) -> None:
        self.run_cli("hold", "J8G", "--owner", "bob", "--reason", "card swap")
        with self.ledger("A").open("a") as h:
            h.write("\n## 19:52 EET KIT A RESTORE_INCOMPLETE — Lander-k106-full. SW_OK=1 IMG_OK=0 HOST_OK=1.\n")
        lines = self.kh.status_lines()
        j8g = next(l for l in lines if l.startswith("J8G"))
        kit_a = next(l for l in lines if l.startswith("A "))
        self.assertIn("HELD", j8g)
        self.assertIn("owner bob; reason card swap; until none", j8g)
        self.assertIn("RESTORE_INCOMPLETE", kit_a)
        self.assertNotIn("HELD", kit_a)

    def test_expired_hold_is_flagged_but_still_not_free(self) -> None:
        self.run_cli("hold", "CBL", "--owner", "bob", "--reason", "tamago probe", "--until", "2026-12-10T12:00:00+02:00",
                     "--force")
        later = dt.datetime(2026, 12, 10, 13, 0, tzinfo=self.kh.SOFIA)
        state = self.kh.describe("CBL", self.kh.KITS["CBL"], at=later)
        self.assertEqual(state["state"], "HELD")
        self.assertTrue(state["expired"])
        self.assertIn("EXPIRED", next(l for l in self.kh.status_lines(at=later) if l.startswith("CBL")))

    def test_hold_refuses_a_kit_that_is_not_free_without_force(self) -> None:
        with self.ledger("A").open("a") as h:
            h.write("\n## 17:09 EET KIT A RESTORE_INCOMPLETE — Lander-k76 B fes#76. POST=FAIL.\n")
        rc, _, err = self.run_cli("hold", "A", "--owner", "bob", "--reason", "recovery")
        self.assertEqual(rc, 3)
        self.assertIn("is RESTORE_INCOMPLETE, not FREE", err)
        rc, _, err = self.run_cli("hold", "A", "--owner", "bob", "--reason", "recovery", "--force")
        self.assertEqual(rc, 0, err)

    def test_hold_refuses_while_a_job_holds_a_kit_lock(self) -> None:
        lock = self.home / "kit-status/kitA.lock"
        fd = os.open(lock, os.O_RDWR | os.O_CREAT)
        try:
            fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
            rc, _, err = self.run_cli("hold", "A", "--owner", "bob", "--reason", "x", "--force")
        finally:
            os.close(fd)
        self.assertEqual(rc, 3)
        self.assertIn("kit lock held", err)
        self.assertEqual(self.last("A"), FREE_A)

    def test_reason_cannot_smuggle_a_state_word(self) -> None:
        for reason in ("keep FREE later", "x; until never", "RESTORE_INCOMPLETE hold"):
            rc, _, err = self.run_cli("hold", "J8G", "--owner", "bob", "--reason", reason)
            self.assertEqual(rc, 3, reason)
        self.assertEqual(self.last("J8G"), FREE_D25)

    def test_only_the_holder_releases_unless_forced(self) -> None:
        self.run_cli("hold", "J8G", "--owner", "alice", "--reason", "bench")
        rc, _, err = self.run_cli("release", "J8G", "--owner", "bob", "--unchanged")
        self.assertEqual(rc, 3)
        self.assertIn("held by alice", err)
        rc, out, err = self.run_cli("release", "J8G", "--owner", "bob", "--unchanged", "--force")
        self.assertEqual(rc, 0, err)
        self.assertIn("forced over holder alice", self.last("J8G"))

    def test_unchanged_release_reissues_the_pre_hold_free_heading(self) -> None:
        self.run_cli("hold", "J8G", "--owner", "alice", "--reason", "bench")
        self.run_cli("hold", "J8G", "--owner", "alice", "--reason", "bench, renewed", "--for", "1h")
        rc, _, err = self.run_cli("release", "J8G", "--owner", "alice", "--unchanged")
        self.assertEqual(rc, 0, err)
        last = self.last("J8G")
        self.assertTrue(last.startswith(FREE_D25))
        self.assertIn("KIT D25 FREE (baseline verified)", last)
        self.assertEqual(self.kh.heading_state(last), "FREE")

    def test_unchanged_release_refused_when_kit_was_not_free_before(self) -> None:
        with self.ledger("A").open("a") as h:
            h.write("\n## 17:09 EET KIT A RESTORE_INCOMPLETE — x.\n")
        self.run_cli("hold", "A", "--owner", "bob", "--reason", "recovery", "--force")
        rc, _, err = self.run_cli("release", "A", "--owner", "bob", "--unchanged")
        self.assertEqual(rc, 3)
        self.assertIn("pass --verified EVIDENCE", err)
        evidence = self.home / "evidence"
        evidence.mkdir()
        rc, _, err = self.run_cli("release", "A", "--owner", "bob", "--verified", str(evidence))
        self.assertEqual(rc, 0, err)
        last = self.last("A")
        self.assertIn("KIT A FREE (baseline verified)", last)
        self.assertIn(str(evidence), last)

    def test_release_requires_a_hold(self) -> None:
        rc, _, err = self.run_cli("release", "J8G", "--owner", "bob", "--unchanged")
        self.assertEqual(rc, 3)
        self.assertIn("not HELD", err)


if __name__ == "__main__":
    unittest.main()
