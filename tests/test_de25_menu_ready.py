from __future__ import annotations

import json
from pathlib import Path
import subprocess
import tempfile
import unittest


ROOT = Path(__file__).resolve().parents[1]
TOOL = ROOT / "scripts/de25_menu_ready.py"


def status(*, available=True, enabled=True, faulted=False, abandoned=False,
           scanout="matching", live_seq=4, top_seq=4, live=True) -> dict:
    menu = {
        "available": available,
        "package_id": "ab" * 32,
        "generation": 2,
        "displayed_sequence": top_seq,
    }
    if live:
        menu["live"] = {
            "enabled": enabled,
            "faulted": faulted,
            "quiesced": False,
            "displayed_sequence": live_seq,
            "scanout_frame": scanout,
            "recovery_abandoned": abandoned,
        }
    return {"protocol": 2, "ok": True, "state": "idle", "menu_display": menu}


class MenuReadyTests(unittest.TestCase):
    def setUp(self) -> None:
        import importlib.util
        spec = importlib.util.spec_from_file_location("de25_menu_ready", TOOL)
        self.mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(self.mod)

    def test_two_stable_polls_are_ready_including_first_run_display(self) -> None:
        # The status has no pixels. A first-run screen with this display is restored.
        ready, detail = self.mod.statuses_settled([status(), status(live_seq=4, top_seq=4)])
        self.assertTrue(ready, detail)
        self.assertIn("4 then 4", detail)

    def test_advancing_sequence_is_ready_and_a_rewind_is_not(self) -> None:
        ready, detail = self.mod.statuses_settled([
            status(live_seq=3, top_seq=3), status(live_seq=5, top_seq=5)])
        self.assertTrue(ready, detail)
        ready, detail = self.mod.statuses_settled([
            status(live_seq=5, top_seq=5), status(live_seq=4, top_seq=4)])
        self.assertFalse(ready)
        self.assertIn("went from 5 to 4", detail)

    def test_unhealthy_display_is_not_ready(self) -> None:
        cases = (
            status(available=False),
            status(enabled=False),
            status(faulted=True),
            status(abandoned=True),
            status(scanout="mismatched"),
            status(scanout="unknown"),
            status(live_seq=0, top_seq=0),
            status(live=False),
        )
        for doc in cases:
            with self.subTest(doc=doc):
                self.assertIsNone(self.mod.ready_sequence(doc))
                ready, _detail = self.mod.statuses_settled([doc, doc])
                self.assertFalse(ready)

    def test_one_ready_poll_is_not_enough_until_a_second_arrives(self) -> None:
        ready, detail = self.mod.statuses_settled([None, status()])
        self.assertFalse(ready)
        self.assertIn("fewer than two", detail)
        ready, detail = self.mod.statuses_settled([status(available=False), status(), status()])
        self.assertTrue(ready, detail)

    def test_serial_marker_accepts_first_run_and_ignores_ocr_words(self) -> None:
        text = "\n".join((
            "Step 1 of 4",
            "Some computers have their built-in software",
            "tenfoot: menu present acknowledged seq=1 generation=1 displayed_sequence=2 path=present suppressed=0",
            "FES_MENU_READY seq=2 package=" + ("cd" * 32),
            "Room failed: Welcome",
        ))
        ready, detail = self.mod.serial_ready(text)
        self.assertTrue(ready, detail)
        self.assertIn("seq=2", detail)
        self.assertIn("package=" + "cd" * 32, detail)
        ready, detail = self.mod.serial_ready("Step 1 of 4\nRoom failed: Home\n")
        self.assertFalse(ready)

    def test_serial_marker_rejects_a_stale_sequence_and_a_foreign_package(self) -> None:
        text = "\n".join((
            "FES_MENU_READY seq=4 package=baseline-menu",
            "FES_MENU_READY seq=9 package=candidate",
            "FES_MENU_READY seq=2 package=baseline-menu",
        ))
        ready, detail = self.mod.serial_ready(text, after_seq=4, package="baseline-menu")
        self.assertFalse(ready, detail)
        ready, detail = self.mod.serial_ready(text, package="baseline-menu")
        self.assertTrue(ready, detail)
        self.assertIn("seq=2", detail)
        self.assertNotIn("candidate", detail)
        ready, detail = self.mod.serial_ready(
            "FES_MENU_READY seq=3 package=candidate\n", package="baseline-menu")
        self.assertFalse(ready)
        ready, detail = self.mod.serial_ready(
            "FES_MENU_READY seq=3 package=baseline-menu\n", package="")
        self.assertFalse(ready)
        self.assertIn("no baseline menu package", detail)

    def test_status_wins_over_serial_and_serial_covers_a_missing_status(self) -> None:
        docs = [status(), status(live_seq=6, top_seq=6)]
        ready, detail = self.mod.judge(docs, "FES_MENU_READY seq=1 package=other")
        self.assertTrue(ready)
        self.assertIn("displayed_sequence", detail)
        ready, detail = self.mod.judge([], "noise\nFES_MENU_READY seq=9 package=-\n")
        self.assertTrue(ready)
        self.assertIn("seq=9", detail)
        self.assertIn("package=-", detail)
        ready, _detail = self.mod.judge([status(faulted=True)], "")
        self.assertFalse(ready)
        # A readable faulted status is the answer. A leftover console line does not pass it.
        ready, detail = self.mod.judge(
            [status(faulted=True), status(faulted=True)],
            "FES_MENU_READY seq=1 package=menu")
        self.assertFalse(ready)
        self.assertNotIn("seq=1", detail)

    def test_cli_exits_for_settled_status_and_serial_fallback(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            statuses = root / "status.jsonl"
            statuses.write_text(json.dumps(status()) + "\n" + json.dumps(status(live_seq=7, top_seq=7)) + "\n")
            serial = root / "console.txt"
            serial.write_text("FES_MENU_READY seq=3 package=menu\n")
            ok = subprocess.run(["python3", str(TOOL), "--statuses", str(statuses), "--serial", str(serial)],
                                check=False, capture_output=True, text=True)
            self.assertEqual(ok.returncode, 0, ok.stdout + ok.stderr)
            self.assertIn("4 then 7", ok.stdout)
            missing = root / "empty.jsonl"
            missing.write_text("")
            fallback = subprocess.run(["python3", str(TOOL), "--statuses", str(missing), "--serial", str(serial)],
                                      check=False, capture_output=True, text=True)
            self.assertEqual(fallback.returncode, 0, fallback.stdout)
            self.assertIn("seq=3", fallback.stdout)
            neither = subprocess.run(["python3", str(TOOL), "--statuses", str(missing)],
                                     check=False, capture_output=True, text=True)
            self.assertEqual(neither.returncode, 1)


class MenuSmokeMarkerTests(unittest.TestCase):
    def test_marker_decides_and_a_missing_command_keeps_the_picture_check(self) -> None:
        import importlib.util
        spec = importlib.util.spec_from_file_location(
            "hil_de25_menu", ROOT / "scripts/powerboat/hil-de25-menu.py")
        menu = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(menu)
        bright = {"settled": True, "bright_fraction": 0.2}
        dark = {"settled": True, "bright_fraction": 0.0}
        self.assertTrue(menu.menu_up(bright, None))
        self.assertFalse(menu.menu_up(dark, None))
        self.assertTrue(menu.menu_up(dark, True))
        self.assertFalse(menu.menu_up(bright, False))


if __name__ == "__main__":
    unittest.main()
