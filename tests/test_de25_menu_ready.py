from __future__ import annotations

import json
import os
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

    def test_unknown_advances_and_mismatch_is_a_hard_failure(self) -> None:
        unknown = status(scanout="unknown")
        advancing = status(scanout="unknown", live_seq=5, top_seq=5)
        self.assertTrue(self.mod.statuses_settled([unknown, advancing])[0])
        self.assertFalse(self.mod.statuses_settled([unknown, unknown])[0])
        mismatch = status(scanout="mismatched")
        self.assertFalse(self.mod.statuses_settled([status(), mismatch, status()])[0])
        self.assertFalse(self.mod.judge([status(), mismatch, status()],
            "FES_MENU_READY seq=1 package=menu", serial_if_not_ready=True)[0])
        faulted = status(faulted=True)
        abandoned = status(abandoned=True)
        self.assertFalse(self.mod.judge([status(), status(), faulted],
            "FES_MENU_READY seq=1 package=menu", serial_if_not_ready=True)[0])
        self.assertFalse(self.mod.judge([status(), status(), abandoned],
            "FES_MENU_READY seq=1 package=menu", serial_if_not_ready=True)[0])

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
        # The menu smoke is still waiting for the first present. Sequence 0
        # does not hide the serial line.
        ready, detail = self.mod.judge(
            [status(live_seq=0, top_seq=0), status(live_seq=0, top_seq=0)],
            "FES_MENU_READY seq=1 package=menu", serial_if_not_ready=True)
        self.assertTrue(ready, detail)
        self.assertIn("seq=1", detail)
        ready, detail = self.mod.judge(
            [status(faulted=True)],
            "FES_MENU_READY seq=1 package=menu", serial_if_not_ready=True)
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


class MenuSmokeSettleTests(unittest.TestCase):
    def setUp(self) -> None:
        import importlib.util
        spec = importlib.util.spec_from_file_location(
            "hil_de25_menu", ROOT / "scripts/powerboat/hil-de25-menu.py")
        self.menu = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(self.menu)
        self._saved = {key: os.environ.get(key) for key in (
            "C_MENU_STATUS_CMD", "C_MENU_SERIAL_CMD", "C_MENU_READY_TOOL")}

    def tearDown(self) -> None:
        for key, value in self._saved.items():
            if value is None:
                os.environ.pop(key, None)
            else:
                os.environ[key] = value

    def _clock(self):
        state = {"now": 0.0, "sleeps": []}

        def clock():
            return state["now"]

        def sleep(seconds):
            state["sleeps"].append(seconds)
            state["now"] += seconds

        return state, clock, sleep

    def test_settle_waits_through_sequence_zero_and_a_dropped_socket(self) -> None:
        import os
        from subprocess import CompletedProcess
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            status_cmd = root / "status"
            serial_cmd = root / "serial"
            status_cmd.write_text("#!/bin/sh\n")
            serial_cmd.write_text("#!/bin/sh\n")
            status_cmd.chmod(0o755)
            serial_cmd.chmod(0o755)
            os.environ["C_MENU_STATUS_CMD"] = str(status_cmd)
            os.environ["C_MENU_SERIAL_CMD"] = str(serial_cmd)
            os.environ["C_MENU_READY_TOOL"] = str(TOOL)
            answers = [
                CompletedProcess([str(status_cmd)], 1, stdout="", stderr="socket down"),
                CompletedProcess([str(status_cmd)], 0, stdout=json.dumps(status(live_seq=0, top_seq=0)) + "\n", stderr=""),
                CompletedProcess([str(status_cmd)], 0, stdout=json.dumps(status(live_seq=1, top_seq=1)) + "\n", stderr=""),
                CompletedProcess([str(status_cmd)], 0, stdout=json.dumps(status(live_seq=1, top_seq=1)) + "\n", stderr=""),
            ]
            seen = {"status": 0}

            def run(args, **kwargs):
                if args[0] == str(status_cmd):
                    item = answers[min(seen["status"], len(answers) - 1)]
                    seen["status"] += 1
                    return item
                if args[0] == str(serial_cmd):
                    return CompletedProcess(args, 0, stdout="", stderr="")
                return subprocess.run(args, **kwargs)

            state, clock, sleep = self._clock()
            ready = self.menu.wait_for_structured_menu(
                timeout=45, interval=1, clock=clock, sleep=sleep, run=run)
            self.assertTrue(ready)
            self.assertGreaterEqual(seen["status"], 4)
            self.assertGreater(sum(state["sleeps"]), 0)
            self.assertLess(sum(state["sleeps"]), 45)

    def test_serial_marker_passes_while_status_stays_not_ready(self) -> None:
        import os
        from subprocess import CompletedProcess
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            status_cmd = root / "status"
            serial_cmd = root / "serial"
            status_cmd.write_text("#!/bin/sh\n")
            serial_cmd.write_text("#!/bin/sh\n")
            status_cmd.chmod(0o755)
            serial_cmd.chmod(0o755)
            os.environ["C_MENU_STATUS_CMD"] = str(status_cmd)
            os.environ["C_MENU_SERIAL_CMD"] = str(serial_cmd)
            os.environ["C_MENU_READY_TOOL"] = str(TOOL)
            serial_reads = {"n": 0}

            def run(args, **kwargs):
                if args[0] == str(status_cmd):
                    return CompletedProcess(args, 0, stdout=json.dumps(status(live_seq=0, top_seq=0)) + "\n", stderr="")
                if args[0] == str(serial_cmd):
                    serial_reads["n"] += 1
                    text = "" if serial_reads["n"] < 3 else "FES_MENU_READY seq=1 package=menu\n"
                    return CompletedProcess(args, 0, stdout=text, stderr="")
                return subprocess.run(args, **kwargs)

            state, clock, sleep = self._clock()
            ready = self.menu.wait_for_structured_menu(
                timeout=45, interval=1, clock=clock, sleep=sleep, run=run)
            self.assertTrue(ready)
            self.assertGreaterEqual(serial_reads["n"], 3)
            self.assertLess(state["now"], 45)

    def test_settle_fails_when_the_window_ends_without_a_marker(self) -> None:
        import os
        from subprocess import CompletedProcess
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            status_cmd = root / "status"
            status_cmd.write_text("#!/bin/sh\n")
            status_cmd.chmod(0o755)
            os.environ["C_MENU_STATUS_CMD"] = str(status_cmd)
            os.environ.pop("C_MENU_SERIAL_CMD", None)
            os.environ["C_MENU_READY_TOOL"] = str(TOOL)

            def run(args, **kwargs):
                if args[0] == str(status_cmd):
                    return CompletedProcess(args, 0, stdout=json.dumps(status(live_seq=0, top_seq=0)) + "\n", stderr="")
                return subprocess.run(args, **kwargs)

            state, clock, sleep = self._clock()
            ready = self.menu.wait_for_structured_menu(
                timeout=45, interval=1, clock=clock, sleep=sleep, run=run)
            self.assertFalse(ready)
            self.assertGreaterEqual(state["now"], 45)

    def test_each_check_records_its_boundary_before_reading_serial(self) -> None:
        import os
        from subprocess import CompletedProcess
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            status_cmd = root / "status"
            serial_cmd = root / "serial"
            boundary_cmd = root / "boundary"
            for path in (status_cmd, serial_cmd, boundary_cmd):
                path.write_text("#!/bin/sh\n")
                path.chmod(0o755)
            os.environ["C_MENU_STATUS_CMD"] = str(status_cmd)
            os.environ["C_MENU_SERIAL_CMD"] = str(serial_cmd)
            os.environ["C_MENU_BOUNDARY_CMD"] = str(boundary_cmd)
            os.environ["C_MENU_READY_TOOL"] = str(TOOL)
            order = []

            def run(args, **kwargs):
                order.append(args[0])
                if args[0] == str(status_cmd):
                    return CompletedProcess(args, 0, stdout=json.dumps(status(live_seq=0, top_seq=0)) + "\n", stderr="")
                if args[0] == str(serial_cmd):
                    text = "" if order.count(str(boundary_cmd)) < 1 else "FES_MENU_READY seq=1 package=menu\n"
                    return CompletedProcess(args, 0, stdout=text, stderr="")
                if args[0] == str(boundary_cmd):
                    return CompletedProcess(args, 0, stdout="recorded\n", stderr="")
                return subprocess.run(args, **kwargs)

            state, clock, sleep = self._clock()
            ready = self.menu.wait_for_structured_menu(
                timeout=45, interval=1, clock=clock, sleep=sleep, run=run)
            self.assertTrue(ready)
            self.assertLess(order.index(str(boundary_cmd)), order.index(str(serial_cmd)))
            recorded = len(order)
            self.menu.refresh_live_boundary(run)
            self.assertEqual(order[recorded], str(boundary_cmd))
            ready = self.menu.wait_for_structured_menu(
                timeout=45, interval=1, clock=clock, sleep=sleep, run=run, refresh_boundary=False)
            self.assertNotIn(str(boundary_cmd), order[recorded + 1:])
            self.assertTrue(ready)

    def test_unconfigured_commands_do_not_wait(self) -> None:
        import os
        os.environ.pop("C_MENU_STATUS_CMD", None)
        os.environ.pop("C_MENU_SERIAL_CMD", None)
        state, clock, sleep = self._clock()
        ready = self.menu.wait_for_structured_menu(clock=clock, sleep=sleep, run=subprocess.run)
        self.assertIsNone(ready)
        self.assertEqual(state["sleeps"], [])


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


class MenuSmokeNetworkVideoTests(unittest.TestCase):
    def setUp(self) -> None:
        import importlib.util
        spec = importlib.util.spec_from_file_location(
            "hil_de25_menu", ROOT / "scripts/powerboat/hil-de25-menu.py")
        self.menu = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(self.menu)
        self.package_id = "ab" * 32

    def runtime_status(self, *, package_id=None, sequence=0, underflows=0,
                       live=None) -> dict:
        value = {
            "protocol": 2,
            "ok": True,
            "state": "running_development",
            "active_package": {
                "package_id": package_id or self.package_id,
                "descriptor": {"core": {"id": "fes.menu"}},
            },
            "menu_display": {
                "available": True,
                "package_id": package_id or self.package_id,
                "displayed_sequence": sequence,
                "underflows": underflows,
                "error": None,
            },
        }
        if live is not None:
            value["menu_display"]["live"] = live
        return value

    def test_network_mode_uses_the_host_frame_endpoint(self) -> None:
        self.assertEqual(
            self.menu.selected_video_source("http://127.0.0.1:8787/", "network", "/dev/video0"),
            "http://127.0.0.1:8787/api/v1/session/frame?source=auto&format=png",
        )
        for mode in ("none", "no"):
            with self.subTest(mode=mode):
                self.assertEqual(
                    self.menu.selected_video_source("http://127.0.0.1:8787", mode, "/dev/video0"),
                    "http://127.0.0.1:8787/api/v1/session/frame?source=auto&format=png",
                )
        self.assertEqual(
            self.menu.selected_video_source("http://127.0.0.1:8787", "hdmi", "/dev/video0"),
            "/dev/video0",
        )

    def test_network_frame_fetch_accepts_only_png_responses(self) -> None:
        class Headers:
            def __init__(self, content_type):
                self.content_type = content_type

            def get_content_type(self):
                return self.content_type

        class Response:
            status = 200

            def __init__(self, content_type, payload):
                self.headers = Headers(content_type)
                self.payload = payload

            def __enter__(self):
                return self

            def __exit__(self, *_args):
                return False

            def read(self, _limit):
                return self.payload

        class Opener:
            def __init__(self, response):
                self.response = response
                self.calls = []

            def open(self, url, timeout):
                self.calls.append((url, timeout))
                return self.response

        png = b"\x89PNG\r\n\x1a\nfixture"
        with tempfile.TemporaryDirectory() as temporary:
            path = Path(temporary) / "frame.png"
            opener = Opener(Response("image/png", png))
            self.assertTrue(self.menu.fetch_network_frame("http://host/frame", path, 2, opener))
            self.assertEqual(path.read_bytes(), png)
            self.assertEqual(opener.calls, [("http://host/frame", 2)])
            wrong_type = Opener(Response("application/json", png))
            self.assertFalse(self.menu.fetch_network_frame("http://host/frame", path, 2, wrong_type))

    def test_network_safe_black_requires_exact_package_and_two_stable_statuses(self) -> None:
        healthy_live = {
            "enabled": True,
            "faulted": False,
            "quiesced": False,
            "displayed_sequence": 0,
            "scanout_frame": "matching",
            "underflows_total": 0,
            "recovery_abandoned": False,
        }
        good = self.runtime_status(live=healthy_live)
        self.assertTrue(self.menu.safe_black_status(good, self.package_id)[0])
        self.assertFalse(self.menu.safe_black_status(
            self.runtime_status(package_id="cd" * 32), self.package_id)[0])
        self.assertFalse(self.menu.safe_black_status(
            self.runtime_status(sequence=1), self.package_id)[0])
        self.assertFalse(self.menu.safe_black_status(
            self.runtime_status(underflows=1), self.package_id)[0])
        self.assertFalse(self.menu.safe_black_status(
            self.runtime_status(live={"enabled": True, "faulted": True}), self.package_id)[0])
        unmeasured = self.runtime_status()
        self.assertFalse(self.menu.safe_black_status(unmeasured, self.package_id)[0])

        state = {"now": 0.0, "sleeps": []}

        def clock():
            return state["now"]

        def sleep(seconds):
            state["sleeps"].append(seconds)
            state["now"] += seconds

        answers = iter([self.runtime_status(sequence=1, live=healthy_live), good, good])
        result = self.menu.wait_for_safe_black_status(
            lambda: next(answers), self.package_id, clock, sleep, timeout=1, interval=0.25)
        self.assertTrue(result["ok"], result)
        self.assertEqual(result["attempts"], 3)
        self.assertEqual(result["status"], good)


if __name__ == "__main__":
    unittest.main()
