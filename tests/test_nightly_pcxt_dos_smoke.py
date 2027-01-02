import importlib.util
import json
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "scripts"))
import nightly_qualification as nq  # noqa: E402
from tests import family_recipes, pcxt_core_tree  # noqa: E402

spec = importlib.util.spec_from_file_location(
    "nightly_pcxt_dos_smoke", ROOT / "scripts/powerboat/nightly-pcxt-dos-smoke.py")
smoke = importlib.util.module_from_spec(spec)
spec.loader.exec_module(smoke)
set_up_tree, tear_down_tree = pcxt_core_tree.installed(smoke.visual)
set_up_recipes, tear_down_recipes = family_recipes.registered(lambda: nq.recipes)


def setUpModule():
    set_up_tree()
    set_up_recipes()


def tearDownModule():
    tear_down_recipes()
    tear_down_tree()


PROMPT = "A:\\>"
READY = [PROMPT + "fescom", "", smoke.READY]


class FakeHost:
    """A kit whose program prints READY after the command and PASS after the key."""

    def __init__(self, package, *, media=smoke.FLOPPY_SHA256, result=smoke.PASS, restarts=False):
        self.package, self.media, self.result, self.restarts = package, media, result, restarts
        self.keys, self.commands, self.active = [], [], False

    def cli(self, *args):
        self.commands.append(args)
        return 0, {"core-install": {"package_id": self.package}, "core-media-install": {"media_id": self.media},
                   "core-entry": {"game_id": "game-1"}}[args[0]], ""

    def req(self, path, data=None, timeout=None):
        if path.endswith("/stop"):
            self.active = False
            return {"state": "idle"}
        if path.endswith("/launch"):
            self.active = True
        if not self.active:
            return {"state": "idle"}
        generation = 4 if self.restarts and "k" in self.keys else 3
        return {"id": "s1", "state": "active", "game_id": "game-1",
                "core_package": {"package_id": self.package, "generation": generation}}

    def input_session(self):
        return "input-1"

    def tap(self, session, key):
        self.keys.append(key)
        return {"ok": True}

    def screen(self):
        if self.keys[-1:] == ["k"]:
            return [*READY[:2], smoke.READY, "k", self.result, "", PROMPT]
        return READY if self.keys[-1:] == ["enter"] else [PROMPT]


class NightlyPcxtDosSmokeTest(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.out = Path(temporary.name)
        (self.out / "hil-check.json").write_text('{"prompt": "seen"}')
        self.package = "a" * 64

    def run_check(self, **fake):
        host = FakeHost(self.package, **fake)
        env = {"C_OUT": str(self.out), "C_PKG": f"/pkg/{self.package}.fcore", "C_TARGET": "kit-a",
               "C_VID": "video", "C_API": "http://127.0.0.1:1", "C_FOGCAST": "fogcast"}
        with patch.dict(smoke.os.environ, env), \
                patch.object(smoke.sys, "argv", ["smoke", "hil-check.json"]), \
                patch.object(smoke, "build_floppy", side_effect=lambda path: path), \
                patch.object(smoke.conformance, "Host", return_value=host), \
                patch.object(smoke.conformance, "grab", return_value=True), \
                patch.object(smoke.visual, "decode_capture", return_value=(1920, 1080, b"", "digest")), \
                patch.object(smoke.visual, "find_prompt", return_value={"row": 0}), \
                patch.object(smoke.visual, "read_anchored", side_effect=lambda *a: host.screen()), \
                patch.object(smoke, "PROGRAM_SECONDS", 0), patch.object(smoke.time, "sleep"), \
                patch("builtins.print"):
            code = smoke.main()
        return code, json.loads((self.out / "hil-check.json").read_text()), host

    def test_program_runs_and_returns_to_dos(self):
        code, receipt, host = self.run_check()
        self.assertEqual(code, 0, receipt)
        self.assertEqual(receipt["prompt"], "seen")  # The boot check's result is kept.
        self.assertEqual((receipt["dos_program"]["verdict"], receipt["dos_program"]["package_id"]),
                         ("PASS", self.package))
        self.assertEqual(host.keys, [*"fescom", "enter", "k"])
        self.assertEqual(host.commands[-1][2:], (self.package, "disk", smoke.FLOPPY_SHA256))
        self.assertFalse(host.active)

    def test_failures_are_reported_and_stop_the_session(self):
        for fake, message in (
                (dict(result=smoke.FAIL), "reported a failure"),
                (dict(result="garbage"), "did not appear"),
                (dict(restarts=True), "session changed"),
                (dict(media="0" * 64), "differs from its pinned")):
            with self.subTest(fake=fake):
                code, receipt, host = self.run_check(**fake)
                self.assertEqual((code, receipt["dos_program"]["verdict"]), (1, "FAIL"))
                self.assertIn(message, receipt["dos_program"]["error"])
                self.assertFalse(host.active)

    def test_result_needs_the_prompt_after_it(self):
        self.assertEqual(smoke.program_result([PROMPT]), "")
        self.assertEqual(smoke.program_result(READY), "ready")
        self.assertEqual(smoke.program_result([*READY, smoke.PASS]), "ready")
        self.assertEqual(smoke.program_result([*READY, smoke.PASS, PROMPT]), "pass")

    def test_reads_an_unscaled_frame(self):
        font, screen = smoke.visual.load_font(), ["", *READY, "k", smoke.PASS, "", PROMPT]
        pixels = bytearray(640 * 200 * 3)
        for row, line in enumerate(screen):
            for column, character in enumerate(line):
                for y in range(8):
                    for x in range(8):
                        if font[ord(character) * 16 + y] & (0x80 >> x):
                            at = ((row * 8 + y) * 640 + column * 8 + x) * 3
                            pixels[at:at + 3] = b"\xaa\xaa\xaa"
        frame = (640, 200, bytes(pixels))
        lines = smoke.visual.read_anchored(frame, font, smoke.visual.find_prompt(*frame, font), frame[:2])
        self.assertEqual([line.rstrip() for line in lines[:len(screen)]], screen)
        self.assertEqual(smoke.program_result(lines), "pass")

    def test_both_boards_bind_the_program_check(self):
        for board in ("de10-nano", "de25-nano"):
            recipe = nq.recipes.recipe_for("fes.pcxt-dos", board=board)
            self.assertTrue(set(nq.PCXT_PROGRAM_INPUTS) <= set(nq.hil_requirements(recipe)["smoke_adapters"]))
        self.assertNotIn(nq.PCXT_PROGRAM_INPUTS[0],
                         nq.hil_requirements(nq.recipes.recipe_for("fes.pong"))["smoke_adapters"])


if __name__ == "__main__":
    unittest.main()
