"""Hermetic policy tests for Quartus run retention and slimming."""
import fcntl
import json
import os
from pathlib import Path
import stat
import sys
import tempfile
import time
import unittest
from unittest import mock

MISTEROSS = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(MISTEROSS))

from scripts import quartus_jobs  # noqa: E402


class QuartusPruneTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name) / "runs"
        self.root.mkdir()
        self.now = 2_000_000_000.0
        self.idle_pid = lambda _pid, _start: False
        self.clear_leases = lambda: True

    def run_dir(self, name, *, result=True, age=0, pid="999999 1\n"):
        path = self.root / name
        path.mkdir()
        if result:
            result_path = path / "result.json"
            result_path.write_text(json.dumps({"status": "finished"}))
            os.utime(result_path, (self.now - age, self.now - age))
        if pid is not None:
            (path / "run.pid").write_text(pid)
        return path

    def prune(self, **kwargs):
        return quartus_jobs.prune_runs(self.root, now=self.now, lease_check=self.clear_leases,
                                       pid_check=self.idle_pid, **kwargs)

    def test_keep_last_retains_newest_and_deletes_older_completed_runs(self):
        old = self.run_dir("old", age=300)
        middle = self.run_dir("middle", age=200)
        newest = self.run_dir("newest", age=100)
        result = self.prune(keep_last=2, max_age=None)
        self.assertFalse(old.exists())
        self.assertTrue(middle.exists())
        self.assertTrue(newest.exists())
        self.assertEqual([Path(item) for item in result["kept"]], [newest, middle])

    def test_max_age_retains_recent_runs_and_deletes_expired_runs(self):
        expired = self.run_dir("expired", age=7200)
        recent = self.run_dir("recent", age=300)
        self.prune(keep_last=0, max_age=3600)
        self.assertFalse(expired.exists())
        self.assertTrue(recent.exists())

    def test_live_pid_and_held_or_unknown_lease_skip_deletion(self):
        live = self.run_dir("live", age=10000)
        held = self.run_dir("held", age=10000, pid="999998 1\n")
        with mock.patch.object(quartus_jobs, "_leases_clear", return_value=False):
            result = quartus_jobs.prune_runs(
                self.root, keep_last=0, max_age=None, now=self.now,
                lease_check=lambda: False,
                pid_check=lambda pid, start: True if pid == 999999 else False)
        self.assertTrue(live.exists())
        self.assertTrue(held.exists())
        self.assertEqual(len(result["skipped"]), 2)
        self.assertIn("live", result["skipped"][0]["reason"])
        self.assertIn("lease held", result["skipped"][1]["reason"])

    def test_missing_result_and_unverifiable_pid_are_preserved(self):
        no_result = self.run_dir("no-result", result=False)
        unknown = self.run_dir("unknown", age=10000, pid="not-a-pid\n")
        result = self.prune(keep_last=0, max_age=None)
        self.assertTrue(no_result.exists())
        self.assertTrue(unknown.exists())
        self.assertEqual(len(result["skipped"]), 2)

    def test_write_protected_tree_is_removed(self):
        old = self.run_dir("readonly", age=10000)
        nested = old / "build" / "nested"
        nested.mkdir(parents=True)
        protected = nested / "intermediate.qdb"
        protected.write_text("build output")
        protected.chmod(stat.S_IRUSR)
        nested.chmod(stat.S_IRUSR | stat.S_IXUSR)
        self.prune(keep_last=0, max_age=None)
        self.assertFalse(old.exists())

    def test_symlink_escape_is_never_followed_or_deleted(self):
        old = self.run_dir("with-link", age=10000)
        external = Path(self.temp.name) / "outside.txt"
        external.write_text("keep me")
        (old / "escape").symlink_to(external)
        self.prune(keep_last=0, max_age=None)
        self.assertTrue(external.exists())
        self.assertEqual(external.read_text(), "keep me")

    def test_symlink_result_is_not_treated_as_completion_evidence(self):
        run = self.run_dir("linked-result", result=False)
        external = Path(self.temp.name) / "result.json"
        external.write_text('{"status":"finished"}')
        (run / "result.json").symlink_to(external)
        result = self.prune(keep_last=0, max_age=None)
        self.assertTrue(run.exists())
        self.assertTrue(external.exists())
        self.assertIn("missing result.json", result["skipped"][0]["reason"])

    def test_slim_does_not_follow_artifacts_symlink(self):
        run = self.run_dir("slim-link", age=100)
        src = run / "src"
        src.mkdir()
        (src / "core.rbf").write_bytes(b"rbf")
        external = Path(self.temp.name) / "outside"
        external.mkdir()
        (run / "artifacts").symlink_to(external, target_is_directory=True)
        self.prune(keep_last=1, max_age=None, slim=True)
        self.assertFalse((run / "artifacts").is_symlink())
        self.assertTrue((run / "artifacts" / "src" / "core.rbf").exists())
        self.assertEqual(list(external.iterdir()), [])

    def test_host_config_retention_and_environment_override(self):
        config = Path(self.temp.name) / "quartus-pool.toml"
        config.write_text("[runs]\nkeep_last = 4\nmax_age_hours = 12\nauto_prune = true\n")
        with mock.patch.object(quartus_jobs.quartus_tools, "pool_file_candidates", return_value=(config,)), \
                mock.patch.dict(os.environ, {}, clear=True):
            self.assertEqual(quartus_jobs._prune_settings(), (True, 4, 12 * 3600))
        with mock.patch.object(quartus_jobs.quartus_tools, "pool_file_candidates", return_value=(config,)), \
                mock.patch.dict(os.environ, {
                    quartus_jobs.PRUNE_KEEP_LAST_ENV: "2",
                    quartus_jobs.PRUNE_MAX_AGE_ENV: "off",
                    quartus_jobs.PRUNE_ENV: "0",
                }, clear=True):
            self.assertEqual(quartus_jobs._prune_settings(), (False, 2, None))

    def test_auto_prune_requires_toml_boolean_and_defaults_to_enabled(self):
        config = Path(self.temp.name) / "quartus-pool.toml"
        with mock.patch.object(quartus_jobs.quartus_tools, "pool_file_candidates", return_value=(config,)), \
                mock.patch.dict(os.environ, {}, clear=True):
            for value, expected in (("true", True), ("false", False)):
                with self.subTest(value=value):
                    config.write_text(f"[runs]\nauto_prune = {value}\n")
                    self.assertEqual(quartus_jobs._prune_settings()[0], expected)

            for value in ('"false"', "1"):
                with self.subTest(value=value):
                    config.write_text(f"[runs]\nauto_prune = {value}\n")
                    with self.assertRaisesRegex(ValueError, r"runs\.auto_prune must be a boolean"):
                        quartus_jobs._prune_settings()

            config.write_text("[runs]\nkeep_last = 4\n")
            self.assertTrue(quartus_jobs._prune_settings()[0])

    def test_slim_keeps_core_reports_logs_result_and_final_bitstreams(self):
        run = self.run_dir("kept", age=100)
        package = run / "package"
        package.mkdir()
        (package / "manifest.toml").write_text("package metadata")
        (package / "rom-map.json").write_text("companion metadata")
        (package / "companion.bin").write_bytes(b"companion")
        (package / "core.rbf").write_bytes(b"package rbf")
        build = run / "src" / "build" / "fit-managed"
        build.mkdir(parents=True)
        (build / "core.rbf").write_bytes(b"rbf")
        (build / "timing.rpt").write_text("report")
        (build / "fit.summary").write_text("summary")
        (run / "job.log").write_text("log")
        (build / "intermediate.qdb").write_text("large")
        self.prune(keep_last=1, max_age=None, slim=True)
        self.assertTrue((run / "result.json").exists())
        self.assertTrue((run / "job.log").exists())
        artifacts = run / "artifacts" / "src" / "build" / "fit-managed"
        self.assertFalse((run / "src").exists())
        self.assertTrue((artifacts / "core.rbf").exists())
        self.assertTrue((artifacts / "timing.rpt").exists())
        self.assertTrue((artifacts / "fit.summary").exists())
        self.assertEqual((package / "manifest.toml").read_text(), "package metadata")
        self.assertEqual((package / "rom-map.json").read_text(), "companion metadata")
        self.assertEqual((package / "companion.bin").read_bytes(), b"companion")
        self.assertEqual((package / "core.rbf").read_bytes(), b"package rbf")

    def test_slim_preserves_run_pid_for_injected_process_table(self):
        run = self.run_dir("pid-preserved", age=100, pid="4321 987\n")
        intermediate = run / "src" / "build" / "intermediate.qdb"
        intermediate.parent.mkdir(parents=True)
        intermediate.write_text("remove this")
        process_table = {(4321, "987"): False}

        def process_is_live(pid, start):
            return process_table.get((pid, start))

        with mock.patch.object(quartus_jobs, "_start_time", side_effect=AssertionError("unexpected /proc lookup")), \
                mock.patch.object(quartus_jobs.os, "kill", side_effect=AssertionError("unexpected process probe")):
            result = quartus_jobs.prune_runs(
                self.root, keep_last=1, max_age=None, now=self.now,
                lease_check=self.clear_leases, pid_check=process_is_live, slim=True)

            self.assertTrue(run.exists())
            self.assertFalse(intermediate.exists())
            self.assertEqual((run / "run.pid").read_text(encoding="ascii"), "4321 987\n")
            self.assertEqual(quartus_jobs._run_pid_state(run, process_is_live), "idle")
            self.assertEqual(result["slimmed"][0]["path"], str(run))

    def test_auto_slim_leaves_current_run_intact_until_remote_returns(self):
        returned = self.run_dir("returned", age=0, pid="finished\n")
        current = self.run_dir("current", age=100)
        for run in (returned, current):
            package = run / "package"
            package.mkdir()
            (package / "manifest.toml").write_text("package metadata")
            (package / "rom-map.json").write_text("companion metadata")
            (package / "core.rbf").write_bytes(b"rbf")
            build = run / "src" / "build"
            build.mkdir(parents=True)
            (build / "intermediate.qdb").write_text("large intermediate")
            (run / "job.json").write_text("job metadata")

        pro_slot = Path(self.temp.name) / "missing-pro.lock"
        lite_slot = Path(self.temp.name) / "missing-lite.lock"
        slots = {"pro": (str(pro_slot),), "lite": (str(lite_slot),)}
        with mock.patch.object(quartus_jobs, "_prune_settings", return_value=(True, 1, None)), \
                mock.patch.object(quartus_jobs.quartus_tools, "lease_pool",
                                  side_effect=lambda edition: slots[edition]), \
                mock.patch.dict(os.environ, {
                    "FES_QUARTUS_RUN_DIR": str(current),
                    "FES_QUARTUS_RUNS_ROOT": str(self.root),
                }):
            quartus_jobs.auto_prune_best_effort()

        self.assertFalse((returned / "src").exists())
        self.assertTrue((returned / "package" / "manifest.toml").exists())
        self.assertTrue((returned / "package" / "rom-map.json").exists())
        self.assertEqual((returned / "package" / "core.rbf").read_bytes(), b"rbf")
        self.assertTrue((current / "src").is_dir())
        self.assertTrue((current / "job.json").exists())
        self.assertTrue((current / "package" / "manifest.toml").exists())
        self.assertEqual((current / "run.pid").read_text(), "finished\n")
        self.assertFalse(pro_slot.exists())
        self.assertFalse(lite_slot.exists())

    def test_lease_probe_does_not_create_missing_slots_and_detects_a_held_slot(self):
        pro_slot = Path(self.temp.name) / "missing-pro.lock"
        lite_slot = Path(self.temp.name) / "missing-lite.lock"
        slots = {"pro": (str(pro_slot),), "lite": (str(lite_slot),)}
        with mock.patch.object(quartus_jobs.quartus_tools, "lease_pool",
                              side_effect=lambda edition: slots[edition]):
            self.assertTrue(quartus_jobs._leases_clear())
            self.assertFalse(pro_slot.exists())
            self.assertFalse(lite_slot.exists())

            pro_slot.touch()
            fd = os.open(pro_slot, os.O_RDWR)
            try:
                fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
                self.assertFalse(quartus_jobs._leases_clear())
            finally:
                fcntl.flock(fd, fcntl.LOCK_UN)
                os.close(fd)
        self.assertFalse(lite_slot.exists())

    def test_dry_run_reports_deletion_without_changing_tree(self):
        old = self.run_dir("old", age=10000)
        result = self.prune(keep_last=0, max_age=None, dry_run=True)
        self.assertTrue(old.exists())
        self.assertEqual(result["deleted"][0]["action"], "would-delete")

    def test_auto_prune_failure_does_not_change_successful_job_status(self):
        with mock.patch.object(quartus_jobs, "run", return_value=0), \
                mock.patch.object(quartus_jobs, "_prune_settings", return_value=(True, 10, 86400)), \
                mock.patch.object(quartus_jobs, "prune_runs", side_effect=OSError("disk busy")):
            self.assertEqual(quartus_jobs.main(["run", "--edition", "pro", "--", "true"]), 0)


if __name__ == "__main__":
    unittest.main()
