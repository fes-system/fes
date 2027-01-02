"""Verified Quartus workload classes and fail-closed measurement matching."""
from pathlib import Path
import subprocess
import sys
import tempfile
import tomllib
import unittest
from unittest import mock

MISTEROSS = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(MISTEROSS))

from scripts import quartus_workloads as workloads  # noqa: E402


class WorkloadClassificationTests(unittest.TestCase):
    @staticmethod
    def _repo():
        temporary = tempfile.TemporaryDirectory()
        repo = Path(temporary.name)
        source = repo / "sources/misteross"
        source.mkdir(parents=True)
        (source / "project.qsf").write_text("set_global_assignment -name FAMILY Agilex 5\n")
        ledger = source / "scripts/quartus-workload-measurements.toml"
        ledger.parent.mkdir(parents=True)
        ledger.write_text("schema_version = 1\n")
        subprocess.run(["git", "init", "-q", str(repo)], check=True)
        subprocess.run(["git", "-C", str(repo), "config", "user.email", "test@example.invalid"], check=True)
        subprocess.run(["git", "-C", str(repo), "config", "user.name", "test"], check=True)
        subprocess.run(["git", "-C", str(repo), "add", "sources/misteross"], check=True)
        subprocess.run(["git", "-C", str(repo), "commit", "-qm", "initial inputs"], check=True)
        return temporary, repo, source, ledger

    @staticmethod
    def _commit(repo, message):
        subprocess.run(["git", "-C", str(repo), "add", "sources/misteross"], check=True)
        subprocess.run(["git", "-C", str(repo), "commit", "-qm", message], check=True)

    @staticmethod
    def _fit(command, tree):
        return {"id": "test-fit", "edition": "pro", "source_tree": tree,
                "command_sha256": workloads._command_digest(command),
                "measured_peak_kib": 6 * workloads.GIB_KIB,
                "headroom_kib": 2 * workloads.GIB_KIB,
                "source": "synthetic reproducibility fixture"}

    def test_exact_identity_probe_uses_recorded_peak_plus_headroom(self):
        result = workloads.classify(["quartus_sh", "--version"], "pro", 26)

        self.assertEqual(result["class"], "identity-probe")
        self.assertEqual(result["reserved_peak_gib"], 1)
        self.assertEqual(result["evidence"]["measured_peak_kib"], 283116)
        self.assertEqual(result["evidence"]["headroom_kib"], 764108)

    def test_wrappers_extra_modes_and_non_pro_jobs_do_not_get_probe_class(self):
        commands = (
            ["sh", "-c", "quartus_sh --version"],
            ["quartus_sh", "--version", "--flow", "compile"],
            ["quartus_fit", "--version"],
        )
        for command in commands[:2]:
            with self.subTest(command=command):
                result = workloads.classify(command, "pro", 26)
                self.assertEqual((result["class"], result["reserved_peak_gib"]), ("full-pro", 26))
        lite = workloads.classify(["quartus_sh", "--version"], "lite", 6)
        self.assertEqual((lite["class"], lite["reserved_peak_gib"]), ("full", 6))

    def test_fit_class_requires_exact_source_tree_command_and_headroom(self):
        with tempfile.TemporaryDirectory() as temporary:
            repo = Path(temporary)
            source = repo / "sources/misteross"
            source.mkdir(parents=True)
            project = source / "project.qsf"
            project.write_text("set_global_assignment -name FAMILY Agilex 5\n")
            subprocess.run(["git", "init", "-q", str(repo)], check=True)
            subprocess.run(["git", "-C", str(repo), "config", "user.email", "test@example.invalid"], check=True)
            subprocess.run(["git", "-C", str(repo), "config", "user.name", "test"], check=True)
            subprocess.run(["git", "-C", str(repo), "add", "sources/misteross/project.qsf"], check=True)
            subprocess.run(["git", "-C", str(repo), "commit", "-qm", "test input"], check=True)
            commit = subprocess.check_output(
                ["git", "-C", str(repo), "rev-parse", "HEAD"], text=True).strip()
            tree = workloads._source_tree(repo, "HEAD")
            command = ["python3", "scripts/pc386_device_fit.py", "--device", "de25", "--design", "machine"]
            command_digest = workloads._command_digest(command)
            record = {"id": "test-fit", "edition": "pro", "source_tree": tree,
                      "command_sha256": command_digest, "measured_peak_kib": 6 * workloads.GIB_KIB,
                      "headroom_kib": 2 * workloads.GIB_KIB, "source": "synthetic reproducibility fixture"}
            with mock.patch.object(workloads, "_measurement_rows", return_value=[record]):
                verified = workloads.classify(command, "pro", 26, repo=repo)
                changed_command = workloads.classify(command + ["--seed", "2"], "pro", 26, repo=repo)
                self.assertEqual((verified["class"], verified["reserved_peak_gib"]), ("measured-fit", 8))
                self.assertEqual((changed_command["class"], changed_command["reserved_peak_gib"]), ("full-pro", 26))

                project.write_text("changed inputs\n")
                stale = workloads.classify(command, "pro", 26, repo=repo)
                self.assertEqual((stale["class"], stale["reserved_peak_gib"]), ("full-pro", 26))
                stale_revision = workloads.classify(command, "pro", 26, repo=repo, revision=commit)
                self.assertEqual((stale_revision["class"], stale_revision["reserved_peak_gib"]),
                                 ("full-pro", 26))

    def test_committed_ledger_entry_preserves_identity_and_enables_recorded_fit(self):
        temporary, repo, _source, ledger = self._repo()
        with temporary:
            command = ["python3", "scripts/pc386_device_fit.py", "--device", "de25", "--design", "machine"]
            recorded_tree = workloads._source_tree(repo, "HEAD")
            record = self._fit(command, recorded_tree)
            ledger.write_text(
                "schema_version = 1\n\n[[fit_measurements]]\n"
                f'id = "{record["id"]}"\nedition = "pro"\n'
                f'source_tree = "{record["source_tree"]}"\n'
                f'command_sha256 = "{record["command_sha256"]}"\n'
                f'measured_peak_kib = {record["measured_peak_kib"]}\n'
                f'headroom_kib = {record["headroom_kib"]}\n')
            self._commit(repo, "record reproducible fit")

            self.assertEqual(workloads._source_tree(repo, "HEAD"), recorded_tree)
            self.assertEqual(tomllib.loads(ledger.read_text())["fit_measurements"][0]["source_tree"], recorded_tree)
            real_measurement_rows = workloads._measurement_rows
            with mock.patch.object(workloads, "_measurement_rows",
                                   side_effect=lambda: real_measurement_rows(ledger)):
                result = workloads.classify(command, "pro", 26, repo=repo)

            self.assertEqual((result["class"], result["reserved_peak_gib"]), ("measured-fit", 8))

    def test_tracked_edits_added_sources_and_untracked_sources_refuse_fit_class(self):
        temporary, repo, source, _ledger = self._repo()
        with temporary:
            command = ["build-fit"]
            baseline = workloads._source_tree(repo, "HEAD")
            record = self._fit(command, baseline)
            with mock.patch.object(workloads, "_measurement_rows", return_value=[record]):
                project = source / "project.qsf"
                project.write_text("dirty tracked build input\n")
                self.assertIsNone(workloads._source_tree(repo, "HEAD"))
                self.assertEqual(workloads.classify(command, "pro", 26, repo=repo)["class"], "full-pro")

                project.write_text("set_global_assignment -name FAMILY Agilex 5\n")
                (source / "new-build-input.tcl").write_text(
                    "set_global_assignment -name OPTIMIZATION_MODE SPEED\n")
                self._commit(repo, "add build input")
                changed_tree = workloads._source_tree(repo, "HEAD")
                self.assertNotEqual(changed_tree, baseline)
                self.assertEqual(workloads.classify(command, "pro", 26, repo=repo)["class"], "full-pro")

                (source / "local-untracked.qsf").write_text("untracked build input\n")
                self.assertIsNone(workloads._source_tree(repo, "HEAD"))
                self.assertEqual(workloads.classify(command, "pro", 26, repo=repo)["class"], "full-pro")

    def test_dirty_ledger_is_ignored_but_dirty_other_source_refuses_fit(self):
        temporary, repo, source, ledger = self._repo()
        with temporary:
            command = ["build-fit"]
            tree = workloads._source_tree(repo, "HEAD")
            record = self._fit(command, tree)
            with mock.patch.object(workloads, "_measurement_rows", return_value=[record]):
                ledger.write_text("uncommitted ledger edit\n")
                self.assertEqual(workloads._source_tree(repo, "HEAD"), tree)
                self.assertEqual(workloads.classify(command, "pro", 26, repo=repo)["class"], "measured-fit")

                (source / "local-build-change.sv").write_text("dirty source\n")
                self.assertIsNone(workloads._source_tree(repo, "HEAD"))
                self.assertEqual(workloads.classify(command, "pro", 26, repo=repo)["class"], "full-pro")

    def test_peak_at_or_above_full_pro_estimate_stays_full(self):
        record = {"id": "large-fit", "edition": "pro", "source_tree": "tree",
                  "command_sha256": "digest", "measured_peak_kib": 27 * workloads.GIB_KIB,
                  "headroom_kib": workloads.GIB_KIB}
        with mock.patch.object(workloads, "_source_tree", return_value="tree"), \
                mock.patch.object(workloads, "_measurement_rows", return_value=[record]), \
                mock.patch.object(workloads, "_command_digest", return_value="digest"):
            result = workloads.classify(["build"], "pro", 26)

        self.assertEqual((result["class"], result["reserved_peak_gib"]), ("full-pro", 26))

    def test_recorded_dreamcast_peaks_cannot_be_promoted_to_a_smaller_class(self):
        with mock.patch.object(workloads, "_source_tree", return_value="dreamcast-tree"), \
                mock.patch.object(workloads, "_measurement_rows", return_value=[
                    {"id": "dreamcast-a", "edition": "pro", "source_tree": None,
                     "command_sha256": None, "measured_peak_kib": 27231519,
                     "headroom_kib": 0},
                    {"id": "dreamcast-b", "edition": "pro", "source_tree": None,
                     "command_sha256": None, "measured_peak_kib": 27273462,
                     "headroom_kib": 0},
                ]):
            result = workloads.classify(["build_dreamcast"], "pro", 26)

        self.assertEqual((result["class"], result["reserved_peak_gib"]), ("full-pro", 26))

    def test_declared_peak_only_lowers_the_reservation(self):
        command = ["quartus_syn", "core"]
        small = workloads.classify(command, "pro", 26, declared_peak_gib=8)
        self.assertEqual((small["class"], small["reserved_peak_gib"]), ("declared", 8))
        self.assertEqual(small["evidence"], {"kind": "caller-declared", "declared_peak_gib": 8})
        for declared in (26, 40):
            with self.subTest(declared=declared):
                result = workloads.classify(command, "pro", 26, declared_peak_gib=declared)
                self.assertEqual((result["class"], result["reserved_peak_gib"]), ("full-pro", 26))
        for declared in (0, -1, True, 8.5):
            with self.subTest(declared=declared):
                result = workloads.classify(command, "pro", 26, declared_peak_gib=declared)
                self.assertEqual((result["class"], result["reserved_peak_gib"]), ("full-pro", 26))
        lite = workloads.classify(command, "lite", 6, declared_peak_gib=2)
        self.assertEqual((lite["class"], lite["reserved_peak_gib"]), ("full", 6))
        empty = workloads.classify([], "pro", 26, declared_peak_gib=8)
        self.assertEqual((empty["class"], empty["reserved_peak_gib"]), ("full-pro", 26))

    def test_holder_metadata_accepts_a_declared_job(self):
        record = {"schema_version": 1, "pid": 42, "start_time": "current",
                  "class": "declared", "reserved_peak_gib": 8,
                  "evidence": {"kind": "caller-declared", "declared_peak_gib": 8}}
        self.assertEqual(workloads.valid_holder_metadata(
            record, pid=42, start_time="current", full_peak_gib=26), 8)
        self.assertIsNone(workloads.valid_holder_metadata(
            dict(record, reserved_peak_gib=30), pid=42, start_time="current", full_peak_gib=26))

    def test_holder_metadata_requires_current_schema_and_process_start(self):
        record = {"schema_version": 1, "pid": 42, "start_time": "current",
                  "class": "identity-probe", "reserved_peak_gib": 1,
                  "evidence": {"kind": "recorded-rss-measurement"}}

        self.assertEqual(workloads.valid_holder_metadata(
            record, pid=42, start_time="current", full_peak_gib=26), 1)
        self.assertIsNone(workloads.valid_holder_metadata(
            record, pid=42, start_time="reused-pid", full_peak_gib=26))
        old_format = {"pid": 42, "start_time": "current", "peak": 1}
        self.assertIsNone(workloads.valid_holder_metadata(
            old_format, pid=42, start_time="current", full_peak_gib=26))


if __name__ == "__main__":
    unittest.main()
