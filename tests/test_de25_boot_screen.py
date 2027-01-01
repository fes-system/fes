import gzip
import json
import shutil
import subprocess
import tempfile
import unittest
from contextlib import redirect_stdout
from io import StringIO
from pathlib import Path

from scripts import de25_boot_screen as boot
from scripts.de25_boot_screen import HEIGHT, WIDTH, gem_desktop, luma

FIXTURES = Path(__file__).parent / "fixtures" / "de25-boot-screen"


def frame(name):
    """A J8G capture at WIDTH x HEIGHT, as de25_boot_screen.decode returns it."""
    return gzip.decompress((FIXTURES / (name + ".rgb.gz")).read_bytes())


def edit(raw, change):
    """Apply change(x, y, pixel) -> pixel to every cell."""
    out = bytearray(raw)
    for y in range(HEIGHT):
        for x in range(WIDTH):
            i = (y * WIDTH + x) * 3
            out[i:i + 3] = bytes(change(x, y, tuple(out[i:i + 3])))
    return bytes(out)


def bounds(raw, test):
    cells = [(x, y) for y in range(HEIGHT) for x in range(WIDTH)
             if test(tuple(raw[(y * WIDTH + x) * 3:(y * WIDTH + x) * 3 + 3]))]
    xs, ys = [c[0] for c in cells], [c[1] for c in cells]
    return min(xs), min(ys), max(xs), max(ys)


DESKTOP = frame("atari-st-emutos-desktop")
GREEN = (lambda p: p[1] > 200 and p[0] < 160 and p[2] < 180)
FIELD = bounds(DESKTOP, GREEN)


class GemDesktopTests(unittest.TestCase):
    def assertDesktop(self, raw):
        ok, detail = gem_desktop(raw)
        self.assertTrue(ok, detail)

    def assertNotDesktop(self, raw):
        ok, detail = gem_desktop(raw)
        self.assertFalse(ok, detail)

    def test_the_emutos_desktop_j8g_captured_is_recognised(self):
        self.assertDesktop(DESKTOP)

    def test_other_screens_the_kit_shows_are_refused(self):
        for name in ("home", "spectrum-48k", "spectrum-128k-menu"):
            with self.subTest(name):
                self.assertNotDesktop(frame(name))

    def test_a_black_frame_is_refused(self):
        self.assertNotDesktop(bytes(WIDTH * HEIGHT * 3))

    def test_a_desktop_without_its_menu_rule_is_refused(self):
        left, top, right, _ = FIELD
        rule = range(top - 3, top)

        def paint(x, y, p):
            return (255, 255, 255) if y in rule and left <= x <= right else p
        self.assertNotDesktop(edit(DESKTOP, paint))

    def test_a_desktop_without_menu_titles_is_refused(self):
        left, top, right, _ = FIELD
        strip = range(top - 12, top - 3)

        def blank(x, y, p):
            return (255, 255, 255) if y in strip and left <= x <= right else p
        self.assertNotDesktop(edit(DESKTOP, blank))

    def test_any_desktop_colour_is_accepted(self):
        def grey(x, y, p):
            return (150, 150, 150) if GREEN(p) else p
        self.assertDesktop(edit(DESKTOP, grey))

    def test_a_smaller_picture_elsewhere_on_screen_is_accepted(self):
        # Half size, moved to the bottom right, on black. Each cell averages
        # the 2x2 block it replaces, as the area filter would.
        def shrink(x, y, p):
            sx, sy = (x - WIDTH // 2) * 2, (y - HEIGHT // 2) * 2
            if 0 <= sx < WIDTH and 0 <= sy < HEIGHT:
                block = [DESKTOP[((sy + dy) * WIDTH + sx + dx) * 3:((sy + dy) * WIDTH + sx + dx) * 3 + 3]
                         for dy in (0, 1) for dx in (0, 1)]
                return tuple(sum(c[i] for c in block) // 4 for i in range(3))
            return (0, 0, 0)
        self.assertDesktop(edit(DESKTOP, shrink))

    def test_a_window_over_the_desktop_is_refused(self):
        left, top, right, bottom = FIELD

        def window(x, y, p):
            inside = left + 10 <= x <= right - 10 and top + 10 <= y <= bottom - 10
            return (255, 255, 255) if inside else p
        self.assertNotDesktop(edit(DESKTOP, window))

    def test_luma_weights(self):
        self.assertEqual(luma((255, 255, 255)), 255)
        self.assertEqual(luma((0, 0, 0)), 0)


def resize(raw, size, source=(WIDTH, HEIGHT)):
    """A frame resampled to size by nearest neighbour, for checks that read another frame size."""
    if size == source:
        return raw
    (w, h), (sw, sh) = size, source
    out = bytearray(w * h * 3)
    for y in range(h):
        row = (y * sh // h) * sw
        for x in range(w):
            i = (row + x * sw // w) * 3
            out[(y * w + x) * 3:(y * w + x) * 3 + 3] = raw[i:i + 3]
    return bytes(out)


def check_size(core):
    return boot.SIZES.get(core, (WIDTH, HEIGHT))


class RamtestScreenTests(unittest.TestCase):
    WHITE, GREY = (255, 255, 255), (160, 160, 160)
    COLOURS = {"waiting": (128, 128, 255), "running": (255, 176, 0), "pass": (64, 255, 64),
               "fail": (255, 64, 64), "stopped": (255, 255, 255)}

    @classmethod
    def result_frame(cls, state="pass", colour=None, missing=None, errors="00000000"):
        """The tester's text screen at 720p, drawn with its font as status_video.v draws it."""
        font = boot.ram_font()
        lines = {1: ("DE25 RAM TEST", cls.WHITE), 3: ("BOARD SDRAM 128M  100 MHZ CAS 3", cls.WHITE),
                 5: (boot.RAMTEST_RESULTS[state], colour or cls.COLOURS[state]),
                 9: ("ERRORS   " + errors, cls.WHITE),
                 18: ("FPGA LPDDR NOT TESTED", cls.GREY), 19: ("HPS LPDDR NOT TESTED", cls.GREY)}
        width, height = boot.RAMTEST_SIZE
        raw = bytearray(width * height * 3)
        for row, (text, rgb) in lines.items():
            if row == missing:
                continue
            for column, ch in enumerate(text):
                bits = font[ch]
                for by in range(8):
                    for bx in range(8):
                        if bits >> (63 - by * 8 - bx) & 1:
                            for y in range(3 * (row * 8 + by), 3 * (row * 8 + by) + 3):
                                x = 160 + 3 * (16 + column * 8 + bx)
                                raw[(y * width + x) * 3:(y * width + x + 3) * 3] = bytes(rgb) * 3
        return bytes(raw)

    def test_only_pass_is_accepted_and_reports_scope(self):
        ok, detail = boot.ramtest_screen(self.result_frame())
        self.assertTrue(ok, detail)
        self.assertIn("FPGA LPDDR and HPS LPDDR not tested", detail)
        for state in ("waiting", "running", "fail", "stopped"):
            with self.subTest(state=state):
                ok, detail = boot.ramtest_screen(self.result_frame(state))
                self.assertFalse(ok)
                self.assertTrue(detail.startswith(f"SDRAM 128 MiB {state};"), detail)

    def test_the_error_count_is_read(self):
        ok, detail = boot.ramtest_screen(self.result_frame("fail", errors="0001F3A0"))
        self.assertFalse(ok)
        self.assertTrue(detail.endswith("errors 0001F3A0"), detail)

    def test_a_pass_line_that_is_not_green_is_refused(self):
        self.assertFalse(boot.ramtest_screen(self.result_frame(colour=(255, 255, 255)))[0])

    def test_font_is_the_testers(self):
        font = boot.ram_font()
        self.assertEqual(font["0"], 0x7E666E7E76667E00)
        self.assertTrue(set("DE25RAMTESTPASFILNOGWUHXBC0123456789 ") <= set(font))

    def test_stale_pass_and_discontinuous_results_are_refused(self):
        advance = boot.ramtest_transition
        run = "SDRAM 128 MiB running; FPGA LPDDR and HPS LPDDR not tested"
        ok = "SDRAM 128 MiB pass; FPGA LPDDR and HPS LPDDR not tested"
        state = advance(False, 0, True, ok)
        self.assertEqual(advance(*state, True, ok), (False, 0))
        state = advance(False, 0, False, run)
        state = advance(*state, True, ok)
        self.assertEqual(state, (True, 1))
        self.assertEqual(advance(*state, True, ok), (True, 2))
        self.assertEqual(advance(*state, False, "unknown"), (True, 0))

    def test_a_finished_result_settles_without_counting_as_a_pass(self):
        settle = boot.ramtest_settled
        run = "SDRAM 128 MiB running; FPGA LPDDR and HPS LPDDR not tested"
        ok = "SDRAM 128 MiB pass; FPGA LPDDR and HPS LPDDR not tested; errors 00000000"
        bad = "SDRAM 128 MiB fail; FPGA LPDDR and HPS LPDDR not tested; errors 00000000"
        state = ("", 0)
        for _ in range(boot.RAMTEST_SETTLED_FRAMES):
            state = settle(*state, ok)
        self.assertEqual(state, (ok, boot.RAMTEST_SETTLED_FRAMES))
        self.assertEqual(settle(*state, run), (run, 0))
        wait = "SDRAM 128 MiB waiting; FPGA LPDDR and HPS LPDDR not tested; errors 00000000"
        self.assertEqual(settle(*state, wait), (wait, 0))
        self.assertEqual(settle(*state, bad), (bad, 1))
        self.assertEqual(settle(*state, "line 2 is not 'DE25 RAM TEST'"), ("line 2 is not 'DE25 RAM TEST'", 0))
        # Settling ends the wait; the pass itself still needs RUNNING first.
        self.assertEqual(boot.ramtest_transition(False, 0, True, ok), (False, 0))

    def test_package_session_and_runtime_incarnation_must_remain_bound(self):
        status = {"id": "session", "flight_id": "flight", "target": "de25", "target_id": "kit-id",
                  "state": "active", "game_id": "game", "core_package":
                  {"package_id": "pkg", "generation": 9, "build_id": "build"},
                  "runtime_input": {"kind": "described", "runtime_instance": "1"*32,
                                    "package_id": "pkg", "generation": 9},
                  "connection": {"target_id": "kit-id", "boot_id": "boot"}}
        self.assertTrue(boot.ramtest_session_bound(status, status, "game", "pkg", "de25", "kit-id"))
        self.assertFalse(boot.ramtest_session_bound(status, status, "game", "pkg", "de25", "different-kit"))
        for field in ("id", "flight_id", "target", "target_id", "game_id"):
            with self.subTest(field=field):
                self.assertFalse(boot.ramtest_session_bound(status, {**status, field: "changed"}, "game", "pkg", "de25", "kit-id"))
        for field, value in (("generation", 10), ("generation", 0),
                             ("build_id", "other"), ("package_id", "other")):
            end = {**status, "core_package": {**status["core_package"], field: value}}
            self.assertFalse(boot.ramtest_session_bound(status, end, "game", "pkg", "de25", "kit-id"))
        for field, value in (("runtime_instance", "2"*32), ("runtime_instance", ""),
                             ("generation", 10), ("package_id", "other"), ("kind", "development")):
            end = {**status, "runtime_input": {**status["runtime_input"], field: value}}
            self.assertFalse(boot.ramtest_session_bound(status, end, "game", "pkg", "de25", "kit-id"))
        self.assertFalse(boot.ramtest_session_bound(status, {**status, "runtime_input": None}, "game", "pkg", "de25", "kit-id"))
        self.assertFalse(boot.ramtest_session_bound(status, {**status, "state": "idle"}, "game", "pkg", "de25", "kit-id"))

    def test_missing_title_or_untested_bank_is_not_a_pass(self):
        for missing in (1, 5, 18, 19):
            with self.subTest(missing=missing):
                self.assertFalse(boot.ramtest_screen(self.result_frame(missing=missing))[0])
        width, height = boot.RAMTEST_SIZE
        self.assertFalse(boot.ramtest_screen(bytes(width * height * 3))[0])


FRAMES = {
    "fes.zx81": "zx81-k-cursor",
    "fes.spectrum": "spectrum-48k",
    "fes.c64": "c64-basic-ready",
    "fes.pcxt-dos": "pcxt-glabios-post",
    "fes.atari-st": "atari-st-emutos-desktop",
}


class BootScreenTests(unittest.TestCase):
    """The J8G boot frame of each core, against every core's check."""

    def test_each_check_accepts_its_own_core_and_refuses_every_other_screen(self):
        frames = {core: frame(name) for core, name in FRAMES.items()}
        frames["fes.ramtest"] = resize(RamtestScreenTests.result_frame(), (WIDTH, HEIGHT), boot.RAMTEST_SIZE)
        self.assertEqual(set(frames), set(boot.CHECKS))
        frames["home"] = frame("home")
        frames["spectrum-128k-menu"] = frame("spectrum-128k-menu")
        for core, check in boot.CHECKS.items():
            for other, raw in frames.items():
                with self.subTest(core=core, frame=other):
                    if other == "fes.ramtest" and check_size(core) == boot.RAMTEST_SIZE:
                        raw = RamtestScreenTests.result_frame()
                    else:
                        raw = resize(raw, check_size(core))
                    ok, detail = check(raw)
                    self.assertEqual(ok, core == other, detail)

    def test_a_smaller_centred_picture_is_still_recognised(self):
        # The picture scaled about the frame centre on black, area-averaged as
        # a capture's scaler would.
        if not shutil.which("ffmpeg"):
            self.skipTest("ffmpeg is not installed")
        for core, name in FRAMES.items():
            for scale in (0.75, 0.6):
                vf = (f"scale=trunc(iw*{scale}/2)*2:trunc(ih*{scale}/2)*2:flags=area,"
                      f"pad={WIDTH}:{HEIGHT}:(ow-iw)/2:(oh-ih)/2:black")
                small = subprocess.run(
                    ["ffmpeg", "-loglevel", "error", "-f", "rawvideo", "-pix_fmt", "rgb24",
                     "-s", f"{WIDTH}x{HEIGHT}", "-i", "-", "-vf", vf, "-f", "rawvideo",
                     "-pix_fmt", "rgb24", "-"], input=frame(name), capture_output=True, check=True).stdout
                with self.subTest(core=core, scale=scale):
                    ok, detail = boot.CHECKS[core](small)
                    self.assertTrue(ok, detail)

    def test_a_black_frame_is_refused_by_every_check(self):
        for core, check in boot.CHECKS.items():
            with self.subTest(core):
                width, height = check_size(core)
                self.assertFalse(check(bytes(width * height * 3))[0])

    def test_zx81_accepts_a_timex_model_boot_frame(self):
        ok, detail = boot.zx81_k_cursor(frame("ts1000-k-cursor"))
        self.assertTrue(ok, detail)

    def test_zx81_refuses_a_listing_on_the_screen(self):
        def text(x, y, p):
            return (0, 0, 0) if 60 <= y <= 64 and 130 <= x <= 220 and x % 3 else p
        self.assertFalse(boot.zx81_k_cursor(edit(frame("zx81-k-cursor"), text))[0])

    def test_zx81_refuses_a_two_by_two_black_speck_on_white(self):
        raw = bytearray(bytes((255, 255, 255)) * (WIDTH * HEIGHT))
        for y in range(HEIGHT - 16, HEIGHT - 14):
            for x in range(20, 22):
                i = (y * WIDTH + x) * 3
                raw[i:i + 3] = b"\0\0\0"
        self.assertFalse(boot.zx81_k_cursor(bytes(raw))[0])

    def test_spectrum_48k_refuses_ink_above_the_copyright_line(self):
        def text(x, y, p):
            return (0, 0, 0) if 40 <= y <= 44 and 100 <= x <= 300 and x % 3 else p
        self.assertFalse(boot.spectrum_48k(edit(frame("spectrum-48k"), text))[0])

    def test_spectrum_48k_refuses_two_isolated_bottom_specks(self):
        raw = bytearray(bytes((210, 210, 210)) * (WIDTH * HEIGHT))
        for x in (20, WIDTH - 21):
            i = ((HEIGHT - 20) * WIDTH + x) * 3
            raw[i:i + 3] = b"\0\0\0"
        self.assertFalse(boot.spectrum_48k(bytes(raw))[0])

    def test_c64_accepts_the_ntsc_palette_as_a_capture_reads_it(self):
        def ntsc(x, y, p):
            if p[2] < 100:
                return p
            # Field $212E78 and border $5665B3 (c64_vic.v), a few levels low.
            return (32, 44, 114) if boot.luma(p) < 70 else (84, 98, 174)
        raw = edit(frame("c64-basic-ready"), ntsc)
        ok, detail = boot.c64_basic_ready(raw)
        self.assertTrue(ok, detail)
        self.assertFalse(boot.c64_basic_ready(edit(raw, lambda x, y, p: tuple(c // 2 for c in p)))[0])

    def test_c64_refuses_text_lower_down_the_field(self):
        def text(x, y, p):
            return (112, 112, 255) if 180 <= y <= 184 and 120 <= x <= 300 and x % 3 else p
        self.assertFalse(boot.c64_basic_ready(edit(frame("c64-basic-ready"), text))[0])

    def test_pcxt_default_requires_the_bundle_digest_and_no_saved_rom(self):
        digest = "a" * 64
        default = {"bundled_default": True, "media_id": "", "bundled_media_id": digest}
        self.assertTrue(boot.pcxt_default_rom(default, digest))
        self.assertFalse(boot.pcxt_default_rom({**default, "media_id": digest}, digest))
        self.assertFalse(boot.pcxt_default_rom({**default, "bundled_media_id": "b" * 64}, digest))
        self.assertFalse(boot.pcxt_default_rom({**default, "bundled_default": False}, digest))

    def test_pcxt_post_is_recognised_shifted_or_smaller(self):
        if not shutil.which("ffmpeg"):
            self.skipTest("ffmpeg is not installed")
        post = frame("pcxt-glabios-post")
        for vf in ("pad=iw+50:ih:50:0:black,crop=" + f"{WIDTH}:{HEIGHT}:0:0",
                   f"scale=trunc(iw*0.55/2)*2:trunc(ih*0.55/2)*2:flags=area,pad={WIDTH}:{HEIGHT}:60:40:black"):
            moved = subprocess.run(
                ["ffmpeg", "-loglevel", "error", "-f", "rawvideo", "-pix_fmt", "rgb24",
                 "-s", f"{WIDTH}x{HEIGHT}", "-i", "-", "-vf", vf, "-f", "rawvideo",
                 "-pix_fmt", "rgb24", "-"], input=post, capture_output=True, check=True).stdout
            with self.subTest(vf):
                ok, detail = boot.pcxt_glabios_post(moved)
                self.assertTrue(ok, detail)

    def test_pcxt_post_with_freedos_booting_below_it(self):
        # A host with its bundled FreeDOS disk boots on past the POST table.
        ok, detail = boot.pcxt_glabios_post(frame("pcxt-glabios-freedos"))
        self.assertTrue(ok, detail)

    def test_pcxt_refuses_grey_text_drowning_the_table(self):
        # Grey text through the table's own rows drowns the POST colours.
        def fill(x, y, p):
            return (200, 200, 200) if x % 2 == 0 and y % 2 == 0 and y < 100 and 70 <= x <= 300 else p
        ok, detail = boot.pcxt_glabios_post(edit(frame("pcxt-glabios-post"), fill))
        self.assertFalse(ok)
        self.assertIn("too little", detail)

    def test_pcxt_refuses_a_screenful_of_dos_text(self):
        # A DOS screen with no POST table left on it: grey text, no colours.
        def dos(x, y, p):
            level = luma(p)
            return (level, level, level) if level >= 50 else ((200, 200, 200) if x % 4 == 0 and y % 6 == 0 else p)
        ok, detail = boot.pcxt_glabios_post(edit(frame("pcxt-glabios-freedos"), dos))
        self.assertFalse(ok)
        self.assertIn("no colour", detail)

    def test_pcxt_refuses_a_solid_text_block(self):
        def block(x, y, p):
            return (0, 200, 200) if 100 <= x <= 250 and 60 <= y <= 150 else p
        ok, detail = boot.pcxt_glabios_post(edit(frame("pcxt-glabios-post"), block))
        self.assertFalse(ok)
        self.assertIn("ink", detail)

    def test_pcxt_refuses_post_text_in_one_colour(self):
        def grey(x, y, p):
            level = luma(p)
            return (level, level, level)
        self.assertFalse(boot.pcxt_glabios_post(edit(frame("pcxt-glabios-post"), grey))[0])


@unittest.skipUnless(shutil.which("ffmpeg"), "ffmpeg is not installed")
class AmigaDiagnosticTests(unittest.TestCase):
    """The screens are rendered by simulations: an A500 (PAL) that passes, and an A1200 (NTSC) with a failed test."""
    PASSED, FAILED = str(FIXTURES / "amiga-passed.png"), str(FIXTURES / "amiga-failed.png")

    @classmethod
    def setUpClass(cls):
        cls.size = boot.AMIGA_SIZE
        cls.passed, cls.failed = (boot.decode(name, *cls.size) for name in (cls.PASSED, cls.FAILED))

    def blank(self, raw, top, bottom):
        """The frame with some of its lines, in 200ths of the diagnostic's picture, in the text's background."""
        width, height = self.size
        # A PAL frame has 286 lines, and the diagnostic's 200 start at line 42.
        first, last = (round((42 + line) * height / 286) for line in (top, bottom))
        out = bytearray(raw)
        out[first * width * 3:last * width * 3] = bytes((0, 0x11, 0x77)) * (width * (last - first))
        return bytes(out)

    def test_every_test_passed(self):
        ok, detail = boot.amiga_diagnostic(self.passed)
        self.assertTrue(ok, detail)
        self.assertFalse(boot.amiga_unfinished(self.PASSED))

    def test_one_failed_test_on_the_screen_fails_the_core(self):
        ok, detail = boot.amiga_diagnostic(self.failed)
        self.assertFalse(ok)
        self.assertIn("1 marked red", detail)
        self.assertFalse(boot.amiga_unfinished(self.FAILED))

    def test_a_screen_without_the_last_line_is_not_a_pass(self):
        ok, detail = boot.amiga_diagnostic(self.blank(self.passed, 147, 157))
        self.assertFalse(ok)
        self.assertIn(boot.AMIGA_RUNNING, detail)

    def test_the_last_line_alone_is_not_a_pass(self):
        ok, detail = boot.amiga_diagnostic(self.blank(self.passed, 67, 146))
        self.assertFalse(ok)
        self.assertIn("only 0 tests", detail)

    def test_other_screens_are_refused_and_worth_another_look(self):
        self.assertIn("not the Amiga", boot.amiga_diagnostic(bytes(self.size[0] * self.size[1] * 3))[1])
        self.assertTrue(boot.amiga_unfinished("/nonexistent/frame.png"))

    def test_every_model_has_the_check(self):
        for core in ("fes.amiga", "fes.amiga-cd32-ntsc"):
            self.assertIs(boot.core_check(core), boot.amiga_diagnostic)
        self.assertIsNone(boot.core_check("fes.amigo"))


class CommandLineTests(unittest.TestCase):
    def run_main(self, *args):
        out = StringIO()
        with redirect_stdout(out):
            code = boot.main(list(args))
        return code, json.loads(out.getvalue())

    def test_a_core_without_a_check_says_so(self):
        code, result = self.run_main("--core", "fes.pc386", "unused.png")
        self.assertEqual((code, result["checked"]), (3, False))

    def test_pce_waiting_for_a_cartridge_has_no_boot_screen(self):
        code, result = self.run_main("--core", "mister.fes-pce")
        self.assertEqual(code, 3)
        self.assertEqual(result, {"core": "mister.fes-pce", "checked": False})

    def test_a_registered_check_cannot_pass_without_frames(self):
        for core in [*boot.CHECKS, "fes.amiga"]:
            with self.subTest(core=core):
                code, result = self.run_main("--core", core)
                self.assertEqual((code, result["checked"]), (2, False))
                self.assertIn("no boot frames", result["error"])
        code, result = self.run_main("--core", "fes.pcxt-dos", "--pcxt-fes-xt")
        self.assertEqual((code, result["checked"]), (2, False))

    def test_an_unreadable_frame_is_an_error_not_a_pass(self):
        if not shutil.which("ffmpeg"):
            self.skipTest("ffmpeg is not installed")
        code, result = self.run_main("--core", "fes.atari-st", "/nonexistent/frame.png")
        self.assertEqual((code, result["checked"]), (2, False))

    def test_full_size_captures_through_ffmpeg(self):
        if not shutil.which("ffmpeg"):
            self.skipTest("ffmpeg is not installed")
        with tempfile.TemporaryDirectory() as tmp:
            paths = {}
            for name in ("atari-st-emutos-desktop", "home"):
                paths[name] = str(Path(tmp) / (name + ".png"))
                subprocess.run(
                    ["ffmpeg", "-loglevel", "error", "-f", "rawvideo", "-pix_fmt", "rgb24",
                     "-s", f"{WIDTH}x{HEIGHT}", "-i", "-", "-vf", "scale=1920:1080:flags=neighbor",
                     paths[name]], input=frame(name), check=True)
            code, result = self.run_main("--core", "fes.atari-st", paths["atari-st-emutos-desktop"])
            self.assertEqual((code, result["ok"]), (0, True), result)
            code, result = self.run_main("--core", "fes.atari-st",
                                         paths["atari-st-emutos-desktop"], paths["home"])
            self.assertEqual((code, result["ok"]), (1, False), result)


if __name__ == "__main__":
    unittest.main()
