"""Hermetic policy tests for Quartus run retention and slimming."""
import fcntl
import io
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
        # False: this run does not hold a lease, even if another slot is held.
        self.clear_leases = lambda _run: False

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
        # The retention tests use short ages; the hand-over tests set this.
        kwargs.setdefault("handover_age", 0)
        kwargs.setdefault("live_paths", set())
        kwargs.setdefault("protect_roots", ())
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
        unknown = self.run_dir("unknown-lease", age=10000, pid="finished\n")

        def lease_check(run):
            if run.name == "held":
                return True
            if run.name == "unknown-lease":
                return None
            return False

        result = quartus_jobs.prune_runs(
            self.root, keep_last=0, max_age=None, now=self.now,
            lease_check=lease_check, live_paths=set(), protect_roots=(),
            pid_check=lambda pid, start: True if pid == 999999 else False)
        self.assertTrue(live.exists())
        self.assertTrue(held.exists())
        self.assertTrue(unknown.exists())
        reasons = {Path(item["path"]).name: item["reason"] for item in result["skipped"]}
        self.assertIn("live", reasons["live"])
        self.assertEqual(reasons["held"], "run holds Quartus lease")
        self.assertEqual(reasons["unknown-lease"], "lease state unknown")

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
            self.assertEqual(quartus_jobs._prune_settings(),
                             (True, 4, 12 * 3600, quartus_jobs.PRUNE_OWNER_MAX_AGE_SECONDS))
        with mock.patch.object(quartus_jobs.quartus_tools, "pool_file_candidates", return_value=(config,)), \
                mock.patch.dict(os.environ, {
                    quartus_jobs.PRUNE_KEEP_LAST_ENV: "2",
                    quartus_jobs.PRUNE_MAX_AGE_ENV: "off",
                    quartus_jobs.PRUNE_ENV: "0",
                }, clear=True):
            self.assertEqual(quartus_jobs._prune_settings(),
                             (False, 2, None, quartus_jobs.PRUNE_OWNER_MAX_AGE_SECONDS))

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

    def test_slim_preserves_fcore_and_build_evidence_from_src(self):
        run = self.run_dir("pkg-evidence", age=100)
        src_mod = run / "src" / "sources" / "misteross"
        pkg_dir = src_mod / "build" / "packages"
        pkg_hash = "927ebde462d1f1d2854823361bd255ab212461687c5c124c68646522552e95f4"
        (pkg_dir / pkg_hash).mkdir(parents=True)
        (pkg_dir / f"{pkg_hash}.fcore").write_bytes(b"fcore-bytes")
        (pkg_dir / f"{pkg_hash}.build-inputs.json").write_text('{"id":"1"}')
        (pkg_dir / f"{pkg_hash}.cfg.build-inputs.json").write_text('{"cfg":"1"}')
        (pkg_dir / pkg_hash / "manifest.toml").write_text("pkg-manifest")
        (pkg_dir / pkg_hash / "core.rbf").write_bytes(b"pkg-rbf")
        attempt = src_mod / "build" / "de25-pc386" / "bid" / "attempt-1"
        attempt.mkdir(parents=True)
        evidence_files = {
            "signoff-timing.json": '{"unreviewed_failed_rules":0}',
            "build-summary.json": '{"package_timing_admission":true}',
            "build-inputs.json": '{"revision":"abc"}',
            "execution.json": '{"env":"ok"}',
            "rom-map.json": '{"roms":[]}',
            "manifest.toml": "attempt-manifest",
        }
        for fname, content in evidence_files.items():
            (attempt / fname).write_text(content)
        (attempt / "core.rbf").write_bytes(b"attempt-rbf")
        (attempt / "intermediate.qdb").write_text("drop-me")
        # Tracked source files outside build/ must not be rescued into artifacts/src/.
        (src_mod / "manifest.toml").write_text("source-manifest")
        (src_mod / "other.json").write_text('{"drop":true}')
        # Symlinked .fcore outside runs/ must never be followed or copied.
        external = Path(self.temp.name) / "outside.fcore"
        external.write_bytes(b"external-secret")
        (pkg_dir / "linked.fcore").symlink_to(external)
        # Direct run_dir outputs outside src/ also survive slimming.
        direct_out = run / "out"
        direct_out.mkdir()
        (direct_out / "foo.fcore").write_bytes(b"direct-fcore")
        (direct_out / "signoff-timing.json").write_text('{"direct":true}')
        (direct_out / "scratch.tmp").write_text("drop-direct")

        self.prune(keep_last=1, max_age=None, slim=True)

        self.assertFalse((run / "src").exists())
        art_mod = run / "artifacts" / "src" / "sources" / "misteross"
        self.assertEqual((art_mod / "build" / "packages" / f"{pkg_hash}.fcore").read_bytes(), b"fcore-bytes")
        self.assertEqual((art_mod / "build" / "packages" / f"{pkg_hash}.build-inputs.json").read_text(), '{"id":"1"}')
        self.assertEqual((art_mod / "build" / "packages" / f"{pkg_hash}.cfg.build-inputs.json").read_text(), '{"cfg":"1"}')
        self.assertEqual((art_mod / "build" / "packages" / pkg_hash / "manifest.toml").read_text(), "pkg-manifest")
        self.assertEqual((art_mod / "build" / "packages" / pkg_hash / "core.rbf").read_bytes(), b"pkg-rbf")
        art_attempt = art_mod / "build" / "de25-pc386" / "bid" / "attempt-1"
        for fname, content in evidence_files.items():
            self.assertEqual((art_attempt / fname).read_text(), content)
        self.assertEqual((art_attempt / "core.rbf").read_bytes(), b"attempt-rbf")
        self.assertFalse((art_attempt / "intermediate.qdb").exists())
        self.assertFalse((art_mod / "manifest.toml").exists())
        self.assertFalse((art_mod / "other.json").exists())
        self.assertFalse((art_mod / "build" / "packages" / "linked.fcore").exists())
        self.assertTrue(external.exists())
        self.assertEqual(external.read_bytes(), b"external-secret")
        self.assertEqual((direct_out / "foo.fcore").read_bytes(), b"direct-fcore")
        self.assertEqual((direct_out / "signoff-timing.json").read_text(), '{"direct":true}')
        self.assertFalse((direct_out / "scratch.tmp").exists())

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
                lease_check=self.clear_leases, pid_check=process_is_live, slim=True,
                handover_age=0, live_paths=set(), protect_roots=())

            self.assertTrue(run.exists())
            self.assertFalse(intermediate.exists())
            self.assertEqual((run / "run.pid").read_text(encoding="ascii"), "4321 987\n")
            self.assertEqual(quartus_jobs._run_pid_state(run, process_is_live), "idle")
            self.assertEqual(result["slimmed"][0]["path"], str(run))

    def test_handover_window_overrides_retention_limits(self):
        window = quartus_jobs.PRUNE_HANDOVER_SECONDS
        fresh = self.run_dir("fresh", age=window - 1)
        expired = self.run_dir("expired", age=window)
        report = self.prune(keep_last=0, max_age=None, slim=True, dry_run=True, handover_age=window)
        self.assertEqual([Path(item["path"]) for item in report["deleted"]], [expired])
        result = self.prune(keep_last=0, max_age=None, slim=True, handover_age=window)
        self.assertTrue(fresh.exists())
        self.assertFalse(expired.exists())
        self.assertEqual(result["kept"], [str(fresh)])
        self.assertIn("finished recently", result["skipped"][0]["reason"])

    def test_auto_prune_leaves_runs_that_finished_close_together_intact(self):
        # auto_prune_best_effort uses the real clock.
        self.now = time.time()
        old = self.run_dir("old", age=quartus_jobs.PRUNE_HANDOVER_SECONDS + 60, pid="finished\n")
        other = self.run_dir("other", age=13, pid="finished\n")
        current = self.run_dir("current", age=0)
        evidence = ("result/package-out/ab12/manifest.toml", "result/package-out/ab12/build-inputs.json",
                    "result/evidence/signoff-timing.json")
        for run in (old, other, current):
            for name in evidence:
                (run / name).parent.mkdir(parents=True, exist_ok=True)
                (run / name).write_text(name)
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
        with mock.patch.object(quartus_jobs, "_prune_settings",
                               return_value=(True, 3, None, None)), \
                mock.patch.object(quartus_jobs, "_extra_root_settings", return_value=()), \
                mock.patch.object(quartus_jobs.quartus_tools, "lease_pool",
                                  side_effect=lambda edition: slots[edition]), \
                mock.patch.dict(os.environ, {
                    "FES_QUARTUS_RUN_DIR": str(current),
                    "FES_QUARTUS_RUNS_ROOT": str(self.root),
                }):
            quartus_jobs.auto_prune_best_effort()

        self.assertFalse((old / "src").exists())
        self.assertFalse((old / "result").exists())
        self.assertTrue((old / "package" / "manifest.toml").exists())
        self.assertTrue((old / "package" / "rom-map.json").exists())
        self.assertEqual((old / "package" / "core.rbf").read_bytes(), b"rbf")
        for run in (other, current):
            self.assertTrue((run / "src" / "build" / "intermediate.qdb").exists())
            self.assertTrue((run / "job.json").exists())
            self.assertTrue((run / "package" / "manifest.toml").exists())
            for name in evidence:
                self.assertEqual((run / name).read_text(), name)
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
        self.assertGreater(result["deleted"][0]["bytes"], 0)
        self.assertEqual(result["deleted_bytes"], result["deleted"][0]["bytes"])

    def test_slim_unlinks_a_read_only_package_out_directory(self):
        run = self.run_dir("readonly-out", age=100)
        nested = run / "result" / "package-out" / ("ab" * 32)
        nested.mkdir(parents=True)
        manifest = nested / "manifest.toml"
        manifest.write_text("manifest")
        nested.chmod(0o555)
        manifest.chmod(0o444)
        try:
            self.prune(keep_last=1, max_age=None, slim=True)
        finally:
            for path in (nested, nested.parent, nested.parent.parent):
                if path.exists():
                    path.chmod(0o755)
        self.assertFalse(nested.exists())
        self.assertTrue((run / "result.json").exists())
        self.assertTrue((run / "run.pid").exists())

    def test_one_run_error_does_not_abort_the_pass(self):
        good = self.run_dir("good", age=10000)
        bad = self.run_dir("bad", age=50)
        real_slim = quartus_jobs._slim_run

        def boom(path):
            if path.name == "bad":
                raise PermissionError("denied")
            return real_slim(path)

        with mock.patch.object(quartus_jobs, "_slim_run", side_effect=boom):
            result = self.prune(keep_last=1, max_age=None, slim=True)
        self.assertFalse(good.exists())
        self.assertTrue(bad.exists())
        self.assertTrue(any("PermissionError" in item["reason"] for item in result["skipped"]))

    def test_another_slots_lease_does_not_keep_an_idle_run(self):
        idle = self.run_dir("idle", age=10000, pid="finished\n")
        attributed = self.run_dir("attributed", age=10000, pid=f"{os.getpid()} 1\n")
        slot = Path(self.temp.name) / "pro.lock"
        slot.touch()
        descriptor = os.open(slot, os.O_RDWR)
        self.addCleanup(os.close, descriptor)
        fcntl.flock(descriptor, fcntl.LOCK_EX | fcntl.LOCK_NB)
        metadata = Path(str(slot) + ".quartus-job.json")
        metadata.write_text(json.dumps({"pid": os.getpid(), "start_time": "1"}))
        with mock.patch.object(quartus_jobs.quartus_tools, "lease_pool", return_value=(str(slot),)):
            result = quartus_jobs.prune_runs(
                self.root, keep_last=0, max_age=None, now=self.now,
                pid_check=lambda _pid, _start: False, live_paths=set(),
                protect_roots=())
        self.assertFalse(idle.exists())
        self.assertTrue(attributed.exists())
        reasons = {Path(item["path"]).name: item["reason"] for item in result["skipped"]}
        self.assertEqual(reasons["attributed"], "run holds Quartus lease")

    def test_extra_roots_stay_a_dry_run_until_apply(self):
        builds = Path(self.temp.name) / "k38-v2-builds"
        old = builds / "old-build"
        young = builds / "young-build"
        old.mkdir(parents=True)
        young.mkdir()
        os.utime(old, (self.now - 100000, self.now - 100000))
        os.utime(young, (self.now - 10, self.now - 10))
        reported = self.prune(
            keep_last=0, max_age=None, live_paths=set(),
            extra_roots=(quartus_jobs.ExtraRoot(str(builds), 3600, False),))
        self.assertTrue(old.exists())
        actions = {Path(item["path"]).name: item["action"] for item in reported["extra_roots"]}
        self.assertEqual(actions.get("old-build"), "would-delete")
        self.assertNotIn("young-build", actions)
        applied = self.prune(
            keep_last=0, max_age=None, live_paths=set(),
            extra_roots=(quartus_jobs.ExtraRoot(str(builds), 3600, True),))
        self.assertFalse(old.exists())
        self.assertTrue(young.exists())
        self.assertTrue(any(item["action"] == "delete" for item in applied["extra_roots"]))

    def test_extra_root_glob_and_live_paths_are_selective(self):
        parent = Path(self.temp.name) / "projects"
        old = parent / "fes-pcp5-dx-old"
        young = parent / "fes-pcp5-dx-young"
        other = parent / "unrelated"
        for path, age in ((old, 100000), (young, 10), (other, 100000)):
            path.mkdir(parents=True)
            os.utime(path, (self.now - age, self.now - age))
        busy = parent / "fes-pcp5-dx-busy"
        busy.mkdir()
        (busy / "marker").write_text("open")
        os.utime(busy, (self.now - 100000, self.now - 100000))
        os.utime(busy / "marker", (self.now - 100000, self.now - 100000))
        spec = quartus_jobs.ExtraRoot(str(parent / "fes-pcp5-dx-*"), 3600, True)
        result = self.prune(
            keep_last=0, max_age=None, extra_roots=(spec,),
            live_paths={busy.resolve()})
        self.assertFalse(old.exists())
        self.assertTrue(young.exists())
        self.assertTrue(other.exists())
        self.assertTrue(busy.exists())
        reasons = {Path(item["path"]).name: item["reason"] for item in result["extra_roots"]
                   if item["action"] == "skip"}
        self.assertIn("live path", reasons["fes-pcp5-dx-busy"])

    def test_ancestor_cwd_does_not_block_extra_roots(self):
        builds = Path(self.temp.name) / "k38-v2-builds"
        old = builds / "old-build"
        nested = old / "work"
        nested.mkdir(parents=True)
        for path in (builds, old, nested):
            os.utime(path, (self.now - 100000, self.now - 100000))
        spec = quartus_jobs.ExtraRoot(str(builds), 3600, True)
        blocked = self.prune(keep_last=0, max_age=None, extra_roots=(spec,),
                             live_paths={nested})
        self.assertTrue(old.exists())
        self.assertTrue(any("live path" in item.get("reason", "") for item in blocked["extra_roots"]))
        cleared = self.prune(keep_last=0, max_age=None, extra_roots=(spec,),
                             live_paths={Path("/"), builds})
        self.assertFalse(old.exists())
        self.assertFalse(any(item["action"] == "skip" for item in cleared["extra_roots"]))

    def test_failed_process_discovery_does_not_delete_extra_roots(self):
        builds = Path(self.temp.name) / "k38-v2-builds"
        old = builds / "old-build"
        old.mkdir(parents=True)
        os.utime(old, (self.now - 100000, self.now - 100000))
        spec = quartus_jobs.ExtraRoot(str(builds), 3600, True)
        with mock.patch.object(quartus_jobs, "_discover_live_paths", return_value=None):
            missing = quartus_jobs.prune_runs(
                self.root, keep_last=0, max_age=None, now=self.now,
                lease_check=self.clear_leases, pid_check=self.idle_pid,
                handover_age=0, protect_roots=(), extra_roots=(spec,))
        self.assertTrue(old.exists())
        self.assertTrue(any(item.get("reason") == "could not list live processes"
                            for item in missing["extra_roots"]))
        self.assertFalse(any(item["action"] in {"delete", "would-delete"}
                             for item in missing["extra_roots"]))
        with mock.patch.object(quartus_jobs, "_discover_live_paths", return_value=(set(), False)):
            unknown = quartus_jobs.prune_runs(
                self.root, keep_last=0, max_age=None, now=self.now,
                lease_check=self.clear_leases, pid_check=self.idle_pid,
                handover_age=0, protect_roots=(), extra_roots=(spec,))
        self.assertTrue(old.exists())
        self.assertTrue(any(item.get("reason") == "live process or lease could not be checked"
                            for item in unknown["extra_roots"]))
        self.assertFalse(any(item["action"] in {"delete", "would-delete"}
                             for item in unknown["extra_roots"]))

    def test_nested_protect_path_keeps_the_containing_run(self):
        run = self.run_dir("nested-protect", age=10000)
        artifact = run / "artifact"
        artifact.mkdir()
        (artifact / "core.rbf").write_bytes(b"rbf")
        result = self.prune(keep_last=0, max_age=None, protect_roots=(artifact,))
        self.assertTrue(run.exists())
        reasons = {Path(item["path"]).name: item["reason"] for item in result["skipped"]}
        self.assertEqual(reasons["nested-protect"], "referenced by a retained or baseline path")

    def test_open_artifact_keeps_a_finished_run(self):
        run = self.run_dir("open-artifact", age=10000)
        handle = open(run / "result.json", "rb")
        self.addCleanup(handle.close)
        result = quartus_jobs.prune_runs(
            self.root, keep_last=0, max_age=None, now=self.now, dry_run=True,
            lease_check=self.clear_leases, pid_check=self.idle_pid,
            handover_age=0, protect_roots=())
        self.assertTrue(run.exists())
        self.assertEqual(result["deleted"], [])
        reasons = {Path(item["path"]).name: item["reason"] for item in result["skipped"]}
        self.assertIn("live path", reasons["open-artifact"])

    def test_extra_roots_do_not_delete_inside_the_runs_root(self):
        kept = self.run_dir("kept", age=10000)
        result = self.prune(
            keep_last=5, max_age=None, live_paths=set(),
            extra_roots=(quartus_jobs.ExtraRoot(str(self.root), 0, True),))
        self.assertTrue(kept.exists())
        self.assertTrue(any(item["reason"] == "inside runs root" for item in result["extra_roots"]))

    def test_cli_prune_uses_host_keep_last_when_the_flag_is_omitted(self):
        config = Path(self.temp.name) / "quartus-pool.toml"
        config.write_text("[runs]\nkeep_last = 0\nmax_age_hours = 0\n")
        old = self.run_dir("old", age=10000)
        # The CLI uses the real clock. The fixture stamp is a fixed future time.
        real_now = time.time()
        os.utime(old / "result.json", (real_now - 10000, real_now - 10000))

        def report(argv):
            stdout = io.StringIO()
            with mock.patch.object(quartus_jobs.quartus_tools, "pool_file_candidates", return_value=(config,)), \
                    mock.patch.object(quartus_jobs.quartus_tools, "lease_pool", return_value=()), \
                    mock.patch.dict(os.environ, {}, clear=True), \
                    mock.patch("sys.stdout", stdout):
                code = quartus_jobs.main(argv)
            self.assertEqual(code, 0, stdout.getvalue())
            return json.loads(stdout.getvalue())

        omitted = report(["prune", "--dry-run", "--json", "--runs-root", str(self.root)])
        self.assertEqual(omitted["keep_last"], 0)
        self.assertEqual(omitted["deleted"][0]["action"], "would-delete")
        self.assertTrue(old.exists())
        explicit = report([
            "prune", "--dry-run", "--json", "--runs-root", str(self.root), "--keep-last", "1"])
        self.assertEqual(explicit["keep_last"], 1)
        self.assertEqual(explicit["deleted"], [])
        self.assertIn(str(old), explicit["kept"])

    def test_bad_extra_root_config_is_ignored(self):
        config = Path(self.temp.name) / "quartus-pool.toml"
        config.write_text("[runs]\nkeep_last = 1\nextra_roots = 1\n")
        with mock.patch.object(quartus_jobs.quartus_tools, "pool_file_candidates", return_value=(config,)), \
                mock.patch.dict(os.environ, {}, clear=True):
            with self.assertRaisesRegex(ValueError, "extra_roots"):
                quartus_jobs._extra_root_settings(None)
            stderr = io.StringIO()
            with mock.patch("sys.stderr", stderr), mock.patch("sys.stdout", io.StringIO()):
                code = quartus_jobs.main(["prune", "--json", "--runs-root", str(self.root)])
        self.assertEqual(code, 0)
        self.assertIn("extra-root config ignored", stderr.getvalue())

    def test_scheduled_prune_units_are_persistent_and_slim(self):
        root = Path(__file__).resolve().parents[3]
        service = (root / "scripts/gcp-burst/systemd/fes-quartus-prune.service").read_text(encoding="utf-8")
        timer = (root / "scripts/gcp-burst/systemd/fes-quartus-prune.timer").read_text(encoding="utf-8")
        self.assertIn("quartus_jobs.py prune --slim", service)
        self.assertIn("Persistent=true", timer)
        self.assertIn("OnCalendar=hourly", timer)

    def write_owner(self, run, text):
        (run / "OWNER").write_text(text)

    def test_unowned_finished_run_expires_after_max_age(self):
        expired = self.run_dir("expired", age=7 * 3600)
        recent = self.run_dir("recent", age=300)
        self.prune(keep_last=0, max_age=6 * 3600)
        self.assertFalse(expired.exists())
        self.assertTrue(recent.exists())

    def test_owner_expires_keeps_an_old_run_until_the_date(self):
        kept = self.run_dir("kept", age=10 * 24 * 3600)
        self.write_owner(kept, "owner: test\npurpose: keep\nexpires: 2033-05-18\n")
        gone = self.run_dir("gone", age=10 * 24 * 3600)
        self.write_owner(gone, "owner: test\npurpose: done\nexpires: 2020-01-01\n")
        self.prune(keep_last=0, max_age=0)
        self.assertTrue(kept.exists())
        self.assertFalse(gone.exists())

    def test_owner_without_expires_uses_default_age_and_is_reported(self):
        young = self.run_dir("young-owner", age=2 * 24 * 3600)
        self.write_owner(young, "owner: test\npurpose: still needed\nwhen: PR 1 merged\n")
        old = self.run_dir("old-owner", age=10 * 24 * 3600)
        self.write_owner(old, "owner: test\npurpose: forgotten\n")
        result = self.prune(keep_last=0, max_age=0, owner_max_age=7 * 24 * 3600)
        self.assertTrue(young.exists())
        self.assertFalse(old.exists())
        reported = {Path(item["path"]).name for item in result["owner_without_expiry"]}
        self.assertEqual(reported, {"young-owner", "old-owner"})

    def test_owner_run_is_not_slimmed(self):
        run = self.run_dir("owned", age=100)
        self.write_owner(run, "owner: test\npurpose: keep tree\nexpires: 2033-05-18\n")
        build = run / "src" / "build"
        build.mkdir(parents=True)
        (build / "intermediate.qdb").write_text("keep")
        self.prune(keep_last=0, max_age=0, slim=True)
        self.assertTrue((build / "intermediate.qdb").exists())

    def test_retained_record_protects_a_named_run(self):
        run = self.run_dir("evidence", age=10000)
        retained = Path(self.temp.name) / "retained"
        retained.mkdir()
        (retained / "note.txt").write_text(f"keep {run}\n")
        result = self.prune(keep_last=0, max_age=None, protect_roots=(retained,))
        self.assertTrue(run.exists())
        reasons = {Path(item["path"]).name: item["reason"] for item in result["skipped"]}
        self.assertEqual(reasons["evidence"], "referenced by a retained or baseline path")

    def test_live_path_skips_a_finished_run(self):
        run = self.run_dir("busy", age=10000)
        nested = run / "src"
        nested.mkdir()
        result = self.prune(keep_last=0, max_age=None, live_paths={nested})
        self.assertTrue(run.exists())
        reasons = {Path(item["path"]).name: item["reason"] for item in result["skipped"]}
        self.assertIn("live path", reasons["busy"])

    def test_symlink_owner_is_not_trusted(self):
        run = self.run_dir("linked-owner", age=10000)
        external = Path(self.temp.name) / "OWNER"
        external.write_text("owner: other\nexpires: 2033-05-18\n")
        (run / "OWNER").symlink_to(external)
        result = self.prune(keep_last=0, max_age=None)
        self.assertTrue(run.exists())
        self.assertIn("OWNER is not a regular file", result["skipped"][0]["reason"])

    def test_auto_prune_failure_does_not_change_successful_job_status(self):
        with mock.patch.object(quartus_jobs, "run", return_value=0), \
                mock.patch.object(quartus_jobs, "_prune_settings",
                                 return_value=(True, 10, 86400, 86400)), \
                mock.patch.object(quartus_jobs, "prune_runs", side_effect=OSError("disk busy")):
            self.assertEqual(quartus_jobs.main(["run", "--edition", "pro", "--", "true"]), 0)


if __name__ == "__main__":
    unittest.main()
