import json
import unittest
from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]
RECORD = ROOT / "docs/validation/2026-11-08-spectrum-game-acceptance"


class SpectrumGameAcceptanceRecordTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.runs = json.loads((RECORD / "kit-runs.json").read_text())
        cls.summary = (RECORD / "summary.md").read_text()

    def test_c1_cannot_pass_without_key_collection_evidence(self):
        for run_id in ("c1r1", "c1r2"):
            run = self.runs[run_id]
            self.assertNotEqual(run["result"], "pass")
            self.assertEqual(
                run["objective_evidence"]["key_collection"],
                "not documented in retained run evidence",
            )

        c1_row = next(line for line in self.summary.splitlines() if line.startswith("| C1 |"))
        self.assertIn("**inconclusive**", c1_row)
        self.assertIn("not counted as passes", c1_row)
        normalized_summary = " ".join(self.summary.split())
        self.assertIn("does not complete the matrix or close #1530", normalized_summary)


LOST_ORBIT = ROOT / "docs/validation/2026-12-14-lost-orbit-pentagon-acceptance"


class LostOrbitPentagonAcceptanceRecordTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.runs = json.loads((LOST_ORBIT / "kit-runs.json").read_text())
        cls.summary = (LOST_ORBIT / "summary.md").read_text()

    def test_media_identity_is_recorded(self):
        media = self.runs["common"]["media"]
        self.assertEqual(
            media["sha256"],
            "cb579c828a9b381db3ce1a643be0fad07c0de7f4379c76116897ec951d151a68",
        )
        self.assertEqual(media["source"], "https://zxart.ee/releasefile/id:607079/lost_ru.trd")
        self.assertIn(media["sha256"], self.summary)
        self.assertIn(media["source"], self.summary)

    def test_counted_runs_pass_with_ten_minutes_of_play(self):
        for run_id in ("lo-kbd-b", "lo-kemp"):
            run = self.runs[run_id]
            self.assertEqual(run["result"], "pass")
            self.assertGreaterEqual(run["loop_seconds"], 600)
            row = next(line for line in self.summary.splitlines() if line.startswith(f"| `{run_id}` |"))
            self.assertIn("**pass**", row)

    def test_driver_affected_keyboard_run_is_not_counted(self):
        self.assertNotEqual(self.runs["lo-kbd-a"]["result"], "pass")
        row = next(line for line in self.summary.splitlines() if line.startswith("| `lo-kbd-a` |"))
        self.assertIn("not counted", row)

    def test_restore_is_recorded(self):
        self.assertIn("KIT B FREE", self.runs["common"]["restore"])
        self.assertIn("FREE", self.summary)


if __name__ == "__main__":
    unittest.main()
