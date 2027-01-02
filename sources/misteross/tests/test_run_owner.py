"""OWNER expiry parsing and protect-path scans."""
from pathlib import Path
import sys
import tempfile
import unittest

MISTEROSS = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(MISTEROSS))

from scripts import run_owner  # noqa: E402


class RunOwnerTests(unittest.TestCase):
    def test_calendar_date_expires_at_the_next_utc_midnight(self):
        stamp = run_owner.parse_expires("2027-01-05")
        self.assertEqual(stamp, run_owner.parse_expires("2027-01-06T00:00:00+00:00"))

    def test_datetime_and_invalid_values(self):
        self.assertIsNotNone(run_owner.parse_expires("2027-01-05T12:30:00Z"))
        self.assertIsNone(run_owner.parse_expires("next tuesday"))
        self.assertIsNone(run_owner.parse_expires(""))

    def test_when_is_not_an_expiry(self):
        record = run_owner.parse_owner_text(
            "owner: agent\npurpose: hold\nwhen: PR 948 merged\n")
        self.assertTrue(record.missing_expiry)
        self.assertIsNone(record.expires_at)

    def test_referenced_runs_reads_retained_notes(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp) / "runs"
            run = root / "abc"
            run.mkdir(parents=True)
            retained = Path(temp) / "retained"
            retained.mkdir()
            (retained / "keep.txt").write_text(f"see {run}\n")
            found, error = run_owner.referenced_runs(root, [run], (retained,))
            self.assertIsNone(error)
            self.assertEqual(found, {run})

    def test_nested_protect_path_keeps_the_containing_run(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp) / "runs"
            run = root / "abc"
            artifact = run / "artifact"
            artifact.mkdir(parents=True)
            (artifact / "core.rbf").write_bytes(b"rbf")
            found, error = run_owner.referenced_runs(root, [run], (artifact,))
            self.assertIsNone(error)
            self.assertEqual(found, {run})


class VerilatorPruneTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name) / "runs"
        self.root.mkdir()
        self.now = 2_000_000_000.0

    def run_dir(self, name, *, age=0, owner=None):
        path = self.root / name
        path.mkdir()
        result = path / "result.json"
        result.write_text('{"status":"finished"}')
        import os
        os.utime(result, (self.now - age, self.now - age))
        (path / "run.pid").write_text("finished\n")
        if owner is not None:
            (path / "OWNER").write_text(owner)
        (path / "payload.bin").write_bytes(b"x" * 100)
        return path

    def prune(self, **kwargs):
        from scripts import verilator_jobs
        kwargs.setdefault("handover_age", 0)
        kwargs.setdefault("live_paths", set())
        kwargs.setdefault("protect_roots", ())
        return verilator_jobs.prune_runs(
            self.root, now=self.now, lease_check=lambda _run: False,
            pid_check=lambda _pid, _start: False, **kwargs)

    def test_unowned_and_owner_expiry(self):
        unowned = self.run_dir("unowned", age=7 * 3600)
        owned = self.run_dir("owned", age=7 * 3600,
                             owner="owner: verilator\nexpires: 2033-05-18\n")
        result = self.prune(keep_last=0, max_age=6 * 3600, dry_run=True)
        self.assertTrue(unowned.exists())
        names = {Path(item["path"]).name for item in result["deleted"]}
        self.assertEqual(names, {"unowned"})
        self.assertGreater(result["deleted_bytes"], 0)
        self.prune(keep_last=0, max_age=6 * 3600)
        self.assertFalse(unowned.exists())
        self.assertTrue(owned.exists())

    def test_open_artifact_keeps_a_finished_run(self):
        run = self.run_dir("open-artifact", age=10000)
        handle = open(run / "payload.bin", "rb")
        self.addCleanup(handle.close)
        from scripts import verilator_jobs
        result = verilator_jobs.prune_runs(
            self.root, keep_last=0, max_age=0, now=self.now, dry_run=True,
            lease_check=lambda _run: False, pid_check=lambda _pid, _start: False,
            handover_age=0, protect_roots=())
        self.assertTrue(run.exists())
        self.assertEqual(result["deleted"], [])
        reasons = {Path(item["path"]).name: item["reason"] for item in result["skipped"]}
        self.assertIn("live path", reasons["open-artifact"])

    def test_queued_run_without_result_is_kept(self):
        queued = self.root / "queued"
        queued.mkdir()
        (queued / "run.pid").write_text("finished\n")
        result = self.prune(keep_last=0, max_age=0)
        self.assertTrue(queued.exists())
        self.assertEqual(result["skipped"][0]["reason"], "missing result.json")
