"""Baseline boot-ID re-record after a clean reboot that restore verification accepted."""
import contextlib
import hashlib
import importlib.util
import io
import json
from pathlib import Path
import tempfile
import unittest


ROOT = Path(__file__).resolve().parents[1]


def load(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


restore = load(ROOT / "scripts/de25_restore.py", "de25_restore_for_rerecord")
rerecord = load(ROOT / "scripts/powerboat/de25_boot_rerecord.py", "de25_boot_rerecord_under_test")


def native(boot, kernel="6.1"):
    return f"boot_id={boot}\nkernel={kernel}\nmac=02:69:84:5a:00:43\nmounts\n/ ext4 ro\n"


def state(boot, kernel="6.1", core=None, lease="free"):
    text = native(boot, kernel)
    return {
        "kit": "de25-j8g", "serial": "TRWU8J8G", "target_id": "target", "boot_id": boot,
        "agent_health": {"ready": True}, "agent_status": {"state": "idle", "observed_core": core},
        "lease": {"state": lease},
        "host_health": {"target": {
            "artifacts": {"image_sha256": "image"},
            "software": {"active_bundle": "bundle"},
        }},
        "native_readonly": text, "native_sha256": hashlib.sha256(text.encode()).hexdigest(),
    }


class BootRerecordTests(unittest.TestCase):
    def setUp(self):
        recorded = native("boot-1")
        self.baseline = {
            "schema": 1, "kit_id": "de25-j8g", "serial": "TRWU8J8G", "target_id": "target",
            "image_sha256": "image", "kit_sw": "bundle", "boot_id": "boot-1",
            "baseline_state_sha256": hashlib.sha256(recorded.encode()).hexdigest(),
            "source": "recorded",
        }

    def verification(self, before, after):
        return restore.verify(self.baseline, before, after)

    def test_passing_reboot_before_the_run_is_rerecorded(self):
        current = state("boot-2")
        verdict = self.verification(current, current)
        self.assertTrue(verdict["passed"], verdict["checks"])
        self.assertTrue(verdict["boot_id_changed"])
        self.assertIsNone(rerecord.eligibility(self.baseline, current, verdict))
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "current-restore-de25.json"
            path.write_text(json.dumps(self.baseline))
            result = rerecord.rerecord(path, current, "hilq-2246-01234567", directory, stamp="20261211T150000Z")
            updated = json.loads(path.read_text())
            backed_up = json.loads(Path(result["backup"]).read_text())
        self.assertEqual(result["old_boot_id"], "boot-1")
        self.assertEqual(result["new_boot_id"], "boot-2")
        self.assertEqual(updated["boot_id"], "boot-2")
        self.assertEqual(updated["baseline_state_sha256"], current["native_sha256"])
        self.assertEqual(backed_up["boot_id"], "boot-1")
        self.assertIn("boot-1 -> boot-2", updated["source"])

    def test_reboot_during_the_run_records_the_after_boot(self):
        before, after = state("boot-1"), state("boot-2")
        verdict = self.verification(before, after)
        self.assertTrue(verdict["passed"], verdict["checks"])
        self.assertIsNone(rerecord.eligibility(self.baseline, after, verdict))
        self.assertEqual(rerecord.eligibility(self.baseline, before, verdict), "boot ID matches the record")

    def test_real_drift_and_a_running_core_are_refused(self):
        changed = state("boot-2", kernel="6.2")
        verdict = self.verification(changed, changed)
        self.assertFalse(verdict["passed"])
        self.assertIsNotNone(rerecord.eligibility(self.baseline, changed, verdict))
        clean = state("boot-2")
        passed = self.verification(clean, clean)
        self.assertEqual(rerecord.eligibility(self.baseline, state("boot-2", core="fes.zx81"), passed),
                         "kit is not idle at the MENU")
        self.assertEqual(rerecord.eligibility(self.baseline, state("boot-2", lease="held"), passed),
                         "lease is not free")

    def test_cli_refuses_drift_and_ignores_an_unchanged_boot(self):
        current = state("boot-1")
        verdict = self.verification(current, current)
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            baseline = root / "baseline.json"
            snapshot = root / "before.json"
            report = root / "verification.json"
            baseline.write_text(json.dumps(self.baseline))
            snapshot.write_text(json.dumps(current))
            report.write_text(json.dumps(verdict))
            with contextlib.redirect_stdout(io.StringIO()):
                code = rerecord.main(["--baseline", str(baseline), "--before", str(snapshot),
                                      "--verification", str(report), "--run-id", "hilq-1", "--evidence", directory])
            self.assertEqual(code, 0)
            self.assertEqual(json.loads(baseline.read_text())["boot_id"], "boot-1")
            drifted = state("boot-2", kernel="6.2")
            bad = self.verification(drifted, drifted)
            snapshot.write_text(json.dumps(drifted))
            report.write_text(json.dumps(bad))
            with contextlib.redirect_stdout(io.StringIO()):
                code = rerecord.main(["--baseline", str(baseline), "--before", str(snapshot),
                                      "--verification", str(report), "--run-id", "hilq-1", "--evidence", directory])
            self.assertEqual(code, 1)
            self.assertEqual(json.loads(baseline.read_text())["boot_id"], "boot-1")


if __name__ == "__main__":
    unittest.main()
