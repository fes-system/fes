import io
import json
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, call, patch

from scripts import de25_conformance  # Adds the sibling scripts directory to sys.path.
from scripts import de25_pc386_smoke as smoke


class Pc386SmokeTests(unittest.TestCase):
    def test_dos_command_clears_input_without_changing_normal_command(self):
        run = smoke.Smoke.__new__(smoke.Smoke)
        run.keys = Mock()
        with patch.object(smoke.time, "sleep"):
            run.dos_command("cls")
            run.command("quit")
        self.assertEqual(run.keys.call_args_list, [
            call("escape"), call("c", "l", "s", "enter"), call("q", "u", "i", "t", "enter"),
        ])

    def test_quake_console_does_not_clear_dos_input_until_after_exit(self):
        run = smoke.Smoke.__new__(smoke.Smoke)
        run.entry = Mock(return_value="bench")
        run.boot = Mock()
        run.dos_command = Mock()
        run.command = Mock()
        run.keys = Mock()
        run.wait_for = Mock(return_value={})
        run.record = Mock()
        run.stop = Mock()
        with patch.object(smoke.time, "sleep"):
            run.quake()
        self.assertEqual(run.command.call_args_list, [call("vid_describecurrentmode"), call("quit")])
        self.assertEqual(run.dos_command.call_args_list, [
            call("cd marks"), call("cd quakes"), call(smoke.benchmark.SB16_BLASTER_COMMAND),
            call(smoke.QUAKE_COMMAND), call("cls"),
            call(r"type id1\qconsole.log"),
        ])
        run.keys.assert_called_once_with("y")

    def test_timedemo_requires_complete_consistent_result_and_mode(self):
        score = "969 frames 122.6 seconds   7.9 fps"
        mode = "\nlvid_describecurrentmode\n320x200"
        self.assertEqual(smoke.timedemo_result(score + mode),
                         {"frames": 969, "seconds": 122.6, "fps": 7.9, "mode": "320x200"})
        self.assertIsNone(smoke.timedemo_result(score))
        self.assertIsNone(smoke.timedemo_result("320x200\n" + score + mode.replace("320x200", "640x480")))
        for text in ("6 frames 1.0 seconds 6.0 fps", "969 frames 123.6 seconds 7.9 fps",
                     "969 frames 0.0 seconds 7.9 fps", "969 frames 122.6 seconds"):
            with self.subTest(text=text):
                self.assertIsNone(smoke.timedemo_result(text + mode))

    def test_timedemo_end_is_a_still_screen_timed_from_its_first_frame(self):
        self.assertIsNone(smoke.timedemo_result("969 frames 116.2 seconds"))
        clock = iter([0.0, 3.0, 4.0, 10.0, 18.9, 19.0])
        digests = iter(["demo-a", "demo-b", "console", "console", "console", "console"])
        settle = smoke.ScreenSettle(seconds=15, clock=lambda: next(clock), digest=lambda frame: next(digests))
        self.assertEqual([settle(Path("f.png")) for _ in range(5)], [None] * 5)
        self.assertEqual(settle(Path("f.png")),
                         {"screen_settled": True, "settled_from_monotonic": 4.0, "settled_seconds": 15.0})

    def test_timedemo_end_restarts_when_the_screen_changes(self):
        clock = iter([0.0, 14.0, 15.0, 29.0, 30.0])
        digests = iter(["loading", "loading", "demo", "demo", "demo"])
        settle = smoke.ScreenSettle(seconds=15, clock=lambda: next(clock), digest=lambda frame: next(digests))
        self.assertEqual([settle(Path("f.png")) for _ in range(4)], [None] * 4)
        self.assertEqual(settle(Path("f.png"))["settled_from_monotonic"], 15.0)

    def test_screen_digest_leaves_out_the_console_cursor_rows(self):
        with patch.object(smoke.subprocess, "run", return_value=SimpleNamespace(stdout="MD5=ab\n")) as run:
            self.assertEqual(smoke.screen_digest(Path("f.png")), "MD5=ab")
        self.assertIn("crop=iw:ih*0.9:0:0", run.call_args.args[0])

    def test_quake_bounds_the_demo_by_the_settled_screen(self):
        run = smoke.Smoke.__new__(smoke.Smoke)
        run.args = SimpleNamespace(console_timing=False, out=Path(tempfile.gettempdir()))
        run.receipt = {"model": "pcp5"}
        run.entry = Mock(return_value="bench")
        run.boot = Mock()
        run.dos_command = Mock(return_value=4.0)
        run.command = Mock(return_value=10.0)
        run.keys = Mock()
        run.record = Mock()
        run.stop = Mock()
        run.sample_quake_audio = Mock(return_value=0)
        run.record_quake_arm = Mock()

        def fake_wait_for(name, predicate, timeout, *, timestamp=False):
            if name.endswith("-console"):
                self.assertIsInstance(predicate, smoke.ScreenSettle)
                self.assertEqual(timeout, 210 + smoke.QUAKE_SETTLE_SECONDS)
                return {"screen_settled": True, "settled_from_monotonic": 58.0, "settled_seconds": 15.0}
            return {}

        run.wait_for = Mock(side_effect=fake_wait_for)
        run.quake("sound_off")
        self.assertEqual(run.record_quake_arm.call_args.args[3], 48.0)

    def test_quake_return_to_dos_falls_back_to_cpu_hdmi_filter(self):
        run = smoke.Smoke.__new__(smoke.Smoke)
        run.args = SimpleNamespace(console_timing=False, out=Path(tempfile.gettempdir()))
        run.receipt = {"model": "pcp5"}
        run.entry = Mock(return_value="bench")
        run.boot = Mock()
        run.dos_command = Mock(return_value=4.0)
        run.command = Mock(return_value=10.0)
        run.keys = Mock()
        run.record = Mock()
        run.stop = Mock()
        run.sample_quake_audio = Mock(return_value=0)
        run.record_quake_arm = Mock()
        observed = {}

        def fake_wait_for(name, predicate, timeout, *, timestamp=False):
            if name.endswith("-return-to-dos"):
                frame = Path("return.png")
                with patch.object(smoke, "read_region", side_effect=[
                    "aC: \\MARKS‘\\ QUAKES > pee",
                    "C:\\MARKS\\QUAKES >,",
                ]) as region:
                    observed["result"] = predicate(frame)
                    observed["calls"] = region.call_args_list
                return observed["result"]
            if name.endswith("-console"):
                return {"settled_from_monotonic": 58.0}
            return {}

        run.wait_for = Mock(side_effect=fake_wait_for)
        run.quake("sound_off")
        self.assertEqual(observed["result"], {"prompt": "C:\\MARKS\\QUAKES>"})
        self.assertEqual(observed["calls"], [
            call(Path("return.png"), "crop=iw*0.23:ih*0.035:iw*0.12:ih*0.88,extractplanes=r,negate,scale=900:-1", 7),
            call(
                Path("return.png"),
                "crop=iw*0.155:ih*0.036:iw*0.125:ih*0.882,extractplanes=r,eq=contrast=3:brightness=0.3,"
                "scale=900:-1:flags=neighbor,pad=iw+80:ih+80:40:40:white",
                7,
            ),
        ])

    def test_quake_dos_prompt_visible_accepts_psm8_ocr_variants(self):
        self.assertTrue(smoke.quake_dos_prompt_visible("C!\\MARKS\\QUAKES? my"))
        self.assertTrue(smoke.quake_dos_prompt_visible("CI\\MARKS\\QUAKES)"))
        self.assertFalse(smoke.quake_dos_prompt_visible("CO NMARKSS QUAKES? ge"))

    def test_quake_return_to_dos_retries_with_psm8(self):
        run = smoke.Smoke.__new__(smoke.Smoke)
        run.args = SimpleNamespace(console_timing=False, out=Path(tempfile.gettempdir()))
        run.receipt = {"model": "486dx"}
        run.entry = Mock(return_value="bench")
        run.boot = Mock()
        run.dos_command = Mock(return_value=4.0)
        run.command = Mock(return_value=10.0)
        run.keys = Mock()
        run.record = Mock()
        run.stop = Mock()
        run.sample_quake_audio = Mock(return_value=0)
        run.record_quake_arm = Mock()
        observed = {}

        def fake_wait_for(name, predicate, timeout, *, timestamp=False):
            if name.endswith("-return-to-dos"):
                frame = Path("return.png")
                with patch.object(smoke, "read_region", side_effect=[
                    "CO NMARKSS QUAKES? ge",
                    "CO NMARKSS QUAKES? ge",
                    "C!\\MARKS\\QUAKES? my",
                ]) as region:
                    observed["result"] = predicate(frame)
                    observed["calls"] = region.call_args_list
                return observed["result"]
            if name.endswith("-console"):
                return {"settled_from_monotonic": 58.0}
            return {}

        run.wait_for = Mock(side_effect=fake_wait_for)
        run.quake("sound_off")
        self.assertEqual(observed["result"], {"prompt": "C:\\MARKS\\QUAKES>"})
        self.assertEqual([c.args[2] for c in observed["calls"]], [7, 7, 8])

    def test_model_is_bound_to_package_manifest(self):
        for model, description in (("486sx", "Standard DE25 pc386: CPU as a 486SX (I486 = 1)"),
                                   ("486dx", "Standard DE25 pc386: the i486DX (387 on)")):
            with self.subTest(model=model), tempfile.TemporaryDirectory() as tmp:
                package = Path(tmp) / "test.fcore"
                base_toml = (f'[core]\nid = "fes.pc386"\ndescription = "{description}"\n'
                             '[target]\nplatform = "de25_nano"\n[build]\nrevision = "head"\n')
                with tarfile.open(package, "w") as archive:
                    member = tarfile.TarInfo("manifest.toml")
                    raw = base_toml.encode()
                    member.size = len(raw)
                    archive.addfile(member, io.BytesIO(raw))
                with self.assertRaisesRegex(RuntimeError, "fes.media.pc-floppy"):
                    smoke.package_contract(package, "head", f"fes.pc386-{model}")
                floppy_only = (base_toml + '\n[[interfaces]]\nid = "fes.media.pc-floppy"\n'
                               'major = 1\nminor = 0\nrequired = true\n').encode()
                with tarfile.open(package, "w") as archive:
                    member = tarfile.TarInfo("manifest.toml")
                    member.size = len(floppy_only)
                    archive.addfile(member, io.BytesIO(floppy_only))
                with self.assertRaisesRegex(RuntimeError, "fes.media.atapi-cd"):
                    smoke.package_contract(package, "head", f"fes.pc386-{model}")
                content = (floppy_only.decode() + '\n[[interfaces]]\nid = "fes.media.atapi-cd"\n'
                           'major = 1\nminor = 0\nrequired = true\n').encode()
                with tarfile.open(package, "w") as archive:
                    member = tarfile.TarInfo("manifest.toml")
                    member.size = len(content)
                    archive.addfile(member, io.BytesIO(content))
                self.assertEqual(smoke.package_contract(package, "head", f"fes.pc386-{model}"), (model, False))
                with self.assertRaisesRegex(RuntimeError, "disagrees"):
                    smoke.package_contract(package, "head", "fes.pc386-other")
                with self.assertRaisesRegex(RuntimeError, "revision"):
                    smoke.package_contract(package, "base", f"fes.pc386-{model}")

    def test_native_capture_contract_accepts_486sx_486dx_and_pcp5_only_with_optional_marker(self):
        base_ifaces = [
            {'id': 'fes.media.pc-floppy', 'major': 1, 'minor': 0, 'required': True},
            {'id': 'fes.media.atapi-cd', 'major': 1, 'minor': 0, 'required': True},
        ]
        case = {'build': {'revision': 'head'}, 'target': {'platform': 'de25_nano'},
                'core': {'id': 'fes.pcp5'}, 'interfaces': list(base_ifaces)}
        with patch.object(smoke.tarfile, 'open'), patch.object(smoke.tomllib, 'loads', return_value=case):
            self.assertEqual(smoke.package_contract(None, 'head', 'fes.pcp5'), ('pcp5', False))
            case['interfaces'] = base_ifaces[:1]
            with self.assertRaisesRegex(RuntimeError, 'fes.media.atapi-cd'):
                smoke.package_contract(None, 'head', 'fes.pcp5')
            case['interfaces'] = base_ifaces[1:]
            with self.assertRaisesRegex(RuntimeError, 'fes.media.pc-floppy'):
                smoke.package_contract(None, 'head', 'fes.pcp5')
            case['interfaces'] = list(base_ifaces)
            with self.assertRaisesRegex(RuntimeError, 'pcp5 package and slug'):
                smoke.package_contract(None, 'head', 'fes.pc386')
            case['interfaces'] = [smoke.CAPTURE, *base_ifaces]
            self.assertEqual(smoke.package_contract(None, 'head', 'fes.pcp5'), ('pcp5', True))
            case['interfaces'] = [{**smoke.CAPTURE, 'required': True}, *base_ifaces]
            with self.assertRaisesRegex(RuntimeError, 'fixed DE25 pc386-native contract'):
                smoke.package_contract(None, 'head', 'fes.pcp5')
            case['interfaces'] = [smoke.CAPTURE, *base_ifaces]
            case['core'] = {'id': 'fes.pc386', 'description': '486SX'}
            self.assertEqual(smoke.package_contract(None, 'head', 'fes.pc386-486sx'), ('486sx', True))
            case['core'] = {'id': 'fes.pc386', 'description': '486DX'}
            self.assertEqual(smoke.package_contract(None, 'head', 'fes.pc386-486dx'), ('486dx', True))
            case['interfaces'] = [{**smoke.CAPTURE, 'required': True}, *base_ifaces]
            with self.assertRaisesRegex(RuntimeError, 'fixed DE25 pc386-native contract'):
                smoke.package_contract(None, 'head', 'fes.pc386-486dx')

    def test_only_fixed_read_only_capture_views_with_no_setup_fd(self):
        maps = ("reader 22 456\n"
                "00100000-00700000 r--s 00a00000 00:01 123 [anon_inode:fes-de25-window]\n"
                "00800000-00811000 r--s 01005000 00:01 123 [anon_inode:fes-de25-window]\n")
        self.assertEqual(smoke.capture_views(maps)["start_ticks"], 456)
        for wrong in ("", maps.replace("r--s", "rw-s"), maps + "fd anon_inode:fes-de25-window\n",
                      maps.replace("01005000", "00000000"), maps + "reader 30 543\n"):
            with self.subTest(wrong=wrong), self.assertRaises(RuntimeError):
                smoke.capture_views(wrong)

    def test_freedos_boot_ocr_accepts_j8g_and_cbl_readings(self):
        # J8G read the real C:\> prompt as these lines (backslash is a real character).
        j8g_prompts = ("Ci\\}-", "Ci}-", "Cid", "Ci\\d4i-", "C'\\}-")
        for prompt in j8g_prompts:
            with self.subTest(prompt=prompt):
                self.assertTrue(smoke.freedos_visible(f"FreeCon version 8.86\n{prompt}\n"))
        self.assertTrue(smoke.freedos_visible("FreeCom version 0.86\nCi\\>\n"))
        self.assertTrue(smoke.freedos_visible("free com\nC:\\>\n"))
        self.assertTrue(smoke.freedos_visible(
            "FreeCom version 0.86 - WATCOMC - XMS_Swap [Dec 30 2024 22:10:51]\nC:\\>_\n"))
        self.assertTrue(smoke.freedos_visible("FreeCon version O.86\n  C1\\>\n"))
        self.assertTrue(smoke.freedos_visible("FreeCon version 8.86\nC:/_\n"))
        self.assertTrue(smoke.freedos_visible(
            "HimemX 3.38 (XMS 3.00, Fast A20 method used)\nCi\\>\n"))
        self.assertTrue(smoke.freedos_visible(
            "H1memX\nInterface : XMS 3.00 80386 4G\nCid\n"))

    def test_freedos_boot_ocr_rejects_partial_and_garbage(self):
        rejected = (
            "",
            "\n\n",
            "|\n.\nI\n",
            "Video Signal is abnormal\nNo input",
            "FreeCon version 8.86",
            "FreeCom version 0.86",
            "FreeCom version 0.86 - WATCOMC - XMS_Swap [Dec 30 2024 22:10:51]",
            "C:\\>",
            "Ci\\>",
            "Cid",
            "Ci\\}-",
            "HimemX 3.38",
            "Interface : XMS 3.00 80386 4G",
            "HimemX 3.38\nFast A20 method used",
            "HimemX 3.38 (XMS 3.00, Fast A20 method used)",
            "H1memX\nInterface : XMS 3.00 80386 4G",
            "Select from Menu\n1 - Games: DOS in conventional memory (default; Ultima VII needs this)",
            "Booting from 0000:7c00\nC: HD1 Master 127 MB",
            "free command\nC:\\>",
            "Free commercial software\nC:\\>",
            "FreeCon version 8.86\nC:\\MARKS\\QUAKES>",
            "FreeCon version 8.86\nC:\\WINDOWS",
            "the screen is black\ncon c: i \\",
        )
        for text in rejected:
            with self.subTest(text=text):
                self.assertFalse(smoke.freedos_visible(text))

    def test_freedos_boot_reading_keeps_a_hit_and_retries_the_text_block(self):
        frame = Path("freedos-01.png")
        hit = "FreeCom version 0.86\nCi\\>"
        with patch.object(smoke, "read_region") as region:
            self.assertEqual(smoke.freedos_boot_reading(frame, hit), hit)
        region.assert_not_called()
        with patch.object(smoke, "read_region", return_value=hit) as region:
            self.assertEqual(smoke.freedos_boot_reading(frame, "FreeCon version 8.86"), hit)
        region.assert_called_once_with(frame, smoke.FREEDOS_OCR_FILTER, 6)
        self.assertTrue(smoke.freedos_visible(hit))

    def test_wait_for_dos_skips_menu_key_when_freecom_prompt_visible(self):
        ocr = (
            "1 - Games: DOS in conventional memory\n"
            "Select from Menu [0123]\n"
            "FreeCom version 0.86\n"
            "C'\\}-\n"
        )
        runner = object.__new__(smoke.Smoke)
        runner.host = type("Host", (), {"req": staticmethod(lambda _path: {"id": "s1", "core_package": {"generation": 3}})})()
        runner.keys = unittest.mock.Mock()
        runner.record = unittest.mock.Mock()
        runner.wait_for = lambda _name, read, _timeout: read(Path("freedos-03.png"))
        with patch.object(smoke, "tesseract", return_value=ocr):
            result = runner.wait_for_dos("freedos")
        self.assertEqual(result, {"session": "s1", "generation": 3})
        runner.keys.assert_not_called()
        runner.record.assert_called_once_with("freedos", {"session": "s1", "generation": 3})

    def test_freedos_boot_reading_falls_back_to_psm11_on_network_frame_miss(self):
        frame = Path("freedos-03.png")
        psm6_miss = "FreeCom version 0.86\nCt}\n"
        psm11_hit = "FreeCom version 0.86\nCi\\}\n"
        with patch.object(smoke, "read_region", side_effect=[psm6_miss, psm11_hit]) as region:
            self.assertEqual(smoke.freedos_boot_reading(frame, "FreeCom version 0.86\n)\n"), psm11_hit)
        self.assertEqual(region.call_args_list, [
            call(frame, smoke.FREEDOS_OCR_FILTER, 6),
            call(frame, smoke.FREEDOS_OCR_FILTER, 11),
        ])

    def test_wait_for_dos_does_not_press_menu_key_when_prompt_or_boot_is_visible(self):
        menu = "Select from Menu [0123]\n1 - Games: DOS in conventional memory\n"

        def make_smoke():
            run = smoke.Smoke.__new__(smoke.Smoke)
            run.host = Mock()
            run.host.req.return_value = {"id": "sess-1", "core_package": {"generation": 2}}
            run.keys = Mock()
            run.record = Mock()
            return run

        def run_frames(run, frames):
            def fake_wait(name, pred, timeout):
                for idx, f in enumerate(frames, 1):
                    res = pred(Path(f"{name}-{idx:02d}.png"))
                    if res is not None:
                        return {**res, "frame": f"{name}-{idx:02d}.png"}
                return None

            run.wait_for = Mock(side_effect=fake_wait)
            return run.wait_for_dos("freedos")

        # Case A1: scrollback menu + prompt visible in raw OCR.
        run = make_smoke()
        with patch.object(smoke, "tesseract", return_value=menu + "FreeCom version 0.86\nC:\\>\n"):
            result = run_frames(run, ["f1", "f2"])
        self.assertEqual(result, {"session": "sess-1", "generation": 2, "frame": "freedos-01.png"})
        run.keys.assert_not_called()

        # Case A2: scrollback menu + prompt only detected by filtered PSM 11 fallback.
        run = make_smoke()
        with patch.object(smoke, "tesseract", return_value=menu + "FreeCom version 0.86\n)\n"), \
             patch.object(smoke, "read_region", side_effect=[
                 menu + "FreeCom version 0.86\nCt}\n",
                 menu + "FreeCom version 0.86\nCi\\}\n",
             ]):
            result = run_frames(run, ["f1", "f2"])
        self.assertEqual(result, {"session": "sess-1", "generation": 2, "frame": "freedos-01.png"})
        run.keys.assert_not_called()

        # Case B: scrollback menu + HimemX already running (no prompt yet) for 2 frames.
        run = make_smoke()
        with patch.object(smoke, "tesseract", return_value=menu + "HimemX 3.38\n"), \
             patch.object(smoke, "read_region", return_value=menu + "HimemX 3.38\n"):
            result = run_frames(run, ["f1", "f2"])
        self.assertIsNone(result)
        run.keys.assert_not_called()

        # Case C: 2 consecutive genuine menu-only frames still select profile "1".
        run = make_smoke()
        with patch.object(smoke, "tesseract", return_value=menu), \
             patch.object(smoke, "read_region", return_value=menu):
            result = run_frames(run, ["f1", "f2"])
        self.assertIsNone(result)
        run.keys.assert_called_once_with("1")
        run.record.assert_any_call("freedos_selected_game_profile", {"frame": "freedos-02.png", "key": "1"})


class QuakeBenchmarkTests(unittest.TestCase):
    def test_saved_logs_uses_selected_kit_and_keeps_d25_default(self):
        for kit, kwargs in (("CBL", {"kit": "CBL"}), ("D25", {})):
            with self.subTest(kit=kit), tempfile.TemporaryDirectory() as temporary:
                image = Path(temporary) / "bench.img"
                image.write_bytes(b"")
                failure = subprocess.CalledProcessError(1, ["kssh"])
                with patch.object(smoke.benchmark.subprocess, "check_output", side_effect=failure) as ssh:
                    with self.assertRaises(subprocess.CalledProcessError):
                        smoke.benchmark.saved_logs(image, "base-id", "fes.pcp5", "quake-game", **kwargs)

                ssh.assert_called_once()
                command = ssh.call_args.args[0]
                self.assertEqual(command[:2], ["/home/deano/lander-hilq/kits/kssh", kit])
                self.assertTrue(command[2].startswith("cat /media/fat/fogcast/core-data/media/"))

    def test_wait_for_quake_record_passes_claimed_kit(self):
        run = smoke.Smoke.__new__(smoke.Smoke)
        run.args = SimpleNamespace(kit="CBL")
        image = Path("bench.img")
        expected = ([b"qconsole", b"clock-a", b"clock-b"], "delta")
        with patch.object(smoke.benchmark, "saved_logs", return_value=expected) as saved_logs:
            self.assertEqual(run.wait_for_quake_record(image, "fes.pcp5", "quake-game"), expected)

        saved_logs.assert_called_once_with(image, smoke.DISKS["bench"][0], "fes.pcp5", "quake-game", kit="CBL")

    def test_receipt_names_the_claimed_de25_kit(self):
        for kit in (None, "CBL"):
            with self.subTest(kit=kit), tempfile.TemporaryDirectory() as temporary:
                out = Path(temporary)
                package = out / ("a" * 64 + ".fcore")
                package.write_bytes(b"mock package")
                run = smoke.Smoke.__new__(smoke.Smoke)
                run.package = package.stem
                run.launched = False
                run.run = Mock()
                seen = {}

                def make_run(args, receipt):
                    seen["kit"] = args.kit
                    run.args, run.receipt = args, receipt
                    return run

                argv = ["smoke", "--package", str(package), "--head", "head", "--slug", "fes.486dx",
                        "--drives", str(out), "--api", "mock", "--fogcast", "mock", "--target-id", "mock",
                        "--out", str(out), *(["--kit", kit] if kit else [])]
                with patch.object(sys, "argv", argv), \
                     patch.object(smoke, "package_contract", return_value=("486dx", False)), \
                     patch.object(smoke, "Smoke", side_effect=make_run), \
                     patch("builtins.print"):
                    smoke.main()
                self.assertEqual(seen["kit"], kit or "D25")
                self.assertEqual(json.loads((out / "result.json").read_text())["kit"], kit or "D25")

    def test_completed_measurement_does_not_pass_hil(self):
        for model in ("486dx", "pcp5"):
            with self.subTest(model=model), tempfile.TemporaryDirectory() as temporary:
                out = Path(temporary)
                package = out / ("a" * 64 + ".fcore")
                package.write_bytes(b"mock package")
                run = smoke.Smoke.__new__(smoke.Smoke)
                run.package = package.stem
                run.launched = False
                run.cli = Mock(return_value={"package_id": package.stem})
                run.quake = Mock()

                def make_run(args, receipt):
                    run.args, run.receipt = args, receipt
                    return run

                argv = ["smoke", "--quake-pair", "--package", str(package), "--head", "head",
                        "--slug", f"fes.{model}", "--drives", str(out), "--api", "mock",
                        "--fogcast", "mock", "--target-id", "mock", "--out", str(out)]
                with patch.object(sys, "argv", argv), \
                     patch.object(smoke, "package_contract", return_value=(model, False)), \
                     patch.object(smoke, "Smoke", side_effect=make_run), \
                     patch.object(smoke.benchmark, "fixture_inputs", return_value={}), \
                     patch("builtins.print"):
                    self.assertEqual(smoke.main(), 3)

                receipt = json.loads((out / "result.json").read_text())
                self.assertEqual(run.quake.call_args_list, [call("sound_off"), call("sound_on")])
                self.assertEqual(receipt["benchmark_mode"], "measurement")
                self.assertTrue(receipt["measurement_completed"])
                self.assertFalse(receipt["pass"])
                self.assertNotIn("quake_20fps", receipt["checks"])

    def test_pcp5_quake_uses_dos_escape_only_before_the_console(self):
        run = smoke.Smoke.__new__(smoke.Smoke)
        run.args = SimpleNamespace(console_timing=False)
        run.receipt = {'model': 'pcp5'}
        run.entry = Mock(return_value='bench')
        run.boot = Mock()
        run.command = Mock(return_value=10.0)
        run.dos_command = Mock(return_value=4.0)
        run.keys = Mock()
        run.wait_for = Mock(side_effect=[{}, {'settled_from_monotonic': 58.0}, {}])
        run.record = Mock()
        run.stop = Mock()
        run.sample_quake_audio = Mock(return_value=4)
        run.record_quake_arm = Mock()
        run.quake('sound_on')
        start = smoke.QUAKE_SOUND_ON.removesuffix(' +timedemo demo1') + ' +map start +toggleconsole +echo benchready'
        self.assertEqual(run.dos_command.call_args_list, [call('cd marks'), call('cd quakes'),
                                                          call(smoke.benchmark.SB16_BLASTER_COMMAND),
                                                          call('time /t > clocka.log', timestamp=True), call(start),
                                                          call('time /t > clockb.log', timestamp=True)])
        self.assertEqual(run.command.call_args_list, [call(smoke.benchmark.CONSOLE_DEMO, timestamp=True),
                                                      call('soundinfo'), call('vid_describecurrentmode'), call('quit')])
        run.stop.assert_called_once_with('quake_sound_on_stop')
        run.record_quake_arm.assert_called_once_with('quake_sound_on', 'bench', start, 48.0, 4, True,
                                                     4.0, 4.0, True)

    def test_quake_arms_stop_and_persist_before_the_next_launch(self):
        with tempfile.TemporaryDirectory() as temporary:
            events = []
            run = smoke.Smoke.__new__(smoke.Smoke)
            run.args = SimpleNamespace(console_timing=False, out=Path(temporary), drives=Path(temporary), kit="D25")
            run.receipt = {'model': 'pcp5'}
            run.entry = Mock(return_value='bench')

            def launch(game, name):
                events.append('launch')
                run.launched = True

            run.boot = Mock(side_effect=launch)
            run.dos_command = Mock(return_value=4.0)
            run.command = Mock(return_value=10.0)
            run.keys = Mock()

            def wait_for(name, read, seconds, *, timestamp=False):
                if name.endswith('-console'):
                    return {'settled_from_monotonic': 58.0}
                return {}

            run.wait_for = Mock(side_effect=wait_for)
            run.record = Mock()
            run.sample_quake_audio = Mock(side_effect=[0, 4])
            run.launched = False
            stop_state = {'polls': 0}

            def host_req(path, data=None, timeout=45):
                if path == '/api/v1/session/stop':
                    events.append('stop')
                    stop_state['polls'] = 0
                    return {}
                stop_state['polls'] += 1
                if stop_state['polls'] == 1:
                    events.append('stop_wait')
                    return {'state': 'stopping'}
                events.append('stopped')
                return {'state': 'idle'}

            run.host = SimpleNamespace(req=Mock(side_effect=host_req))
            raw = (b'benchready\n]toggleconsole;timedemo demo1\nPlaying demo from demo1.dem.\n'
                   b'969 frames 48.4 seconds 20.0 fps\nvid_describecurrentmode\n320x200\n')
            saved_reads = {'count': 0}

            def saved_logs(*args, **kwargs):
                events.append('read_record')
                saved_reads['count'] += 1
                if saved_reads['count'] == 1:
                    raise ValueError('saved ATA record failed its identity or checksum')
                events.append('record_persisted')
                return (raw, b'clock-a', b'clock-b'), 'delta'

            with patch.object(smoke.benchmark, 'saved_logs', side_effect=saved_logs), \
                 patch.object(smoke.benchmark, 'clock_calibration', return_value={}), \
                 patch.object(smoke.benchmark, 'sound_info', return_value={}), \
                 patch.object(smoke.time, 'sleep'):
                run.quake('sound_off')
                run.quake('sound_on')

            self.assertEqual(events, [
                'launch', 'stop', 'stop_wait', 'stopped', 'read_record', 'read_record', 'record_persisted',
                'launch', 'stop', 'stop_wait', 'stopped', 'read_record', 'record_persisted',
            ])

    def test_quake_ready_waits_for_engine_console(self):
        self.assertFalse(smoke.quake_console_ready("C:\\>quake +echo benchready"))
        self.assertFalse(smoke.quake_console_ready("toggleconsole +echo benchready"))
        self.assertTrue(smoke.quake_console_ready("BEN CHREADY — = ir |"))
        self.assertFalse(smoke.quake_console_ready("benchreadyx"))

    def test_finished_demo_is_bound_to_a_full_screen_console_command(self):
        lines = ["benchready ", "]toggleconsole;timedemo demo1", "Playing demo from demo1.dem.",
                 "969 frames 48.4 seconds 20.0 fps"]
        self.assertTrue(smoke.bound_console_demo("\n".join(lines)))
        for invalid in (lines[:1] + ["]timedemo demo1"] + lines[2:], lines + lines[2:],
                        [lines[1], lines[0], *lines[2:]], [*lines[:2], lines[-1]]):
            self.assertFalse(smoke.bound_console_demo("\n".join(invalid)))
        self.assertEqual(de25_conformance.key_tap(smoke.DOS_KEYS[";"]), (0x1033, 0))

    def test_inputs_differ_only_by_sound(self):
        self.assertEqual(smoke.QUAKE_COMMAND.split(), [
            "quake", "-condebug", "-nojoy", "-nosound", "-nocdaudio", "+exec", "mode0.cfg", "+timedemo", "demo1"])
        self.assertEqual(smoke.QUAKE_COMMAND.replace(" -nosound", ""), smoke.QUAKE_SOUND_ON)

    def test_sound_requires_guest_sb16_and_post_run_high_dma(self):
        header = "Using DMA channel 5\nVersion 4 SB startup\n"
        dma = "   1 stereo\n2048 samples\n16 samplebits\n11025 speed\n"
        valid = header + "]soundinfo\n" + dma
        self.assertEqual(smoke.benchmark.sound_info(valid)["speed"], 11025)
        for bad in (header + dma, valid.replace("11025", "0"), valid.replace("channel 5", "channel 1"),
                    valid.replace("1 stereo", "0 stereo"), valid.replace("16 samplebits", "8 samplebits"),
                    valid.replace("Version 4", "Version 2"), valid.replace("]soundinfo", "]unknown")):
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                smoke.benchmark.sound_info(bad)

    def test_free_dos_clock_wraps_and_refuses_drift(self):
        first = b"Current time is 11:59:13.37 pm"
        last = b"Current time is 12:00:48.01 am"
        self.assertEqual(smoke.benchmark.clock_calibration(first, last, 95.7)["guest_seconds"], 95)
        for start, end, wall in ((first, last, 99), (first, last, 2), (b"27:00:00", last, 95),
                                 (first, b"invalid", 95)):
            with self.subTest(start=start), self.assertRaises(ValueError):
                smoke.benchmark.clock_calibration(start, end, wall)

    def test_performance_requires_two_unambiguous_scores(self):
        row = {"frames": 969, "seconds": 48.4, "fps": 20.0, "mode": "320x200"}
        row.update(game_id="first", guest_console_command=smoke.benchmark.CONSOLE_DEMO, loud_windows=80,
                   soundinfo=smoke.benchmark.SB16_SOUNDINFO,
                   clock_calibration={"host_seconds": 95.6})
        row["host_timedemo_upper_seconds"] = 48.44
        repeat = {**row, "game_id": "second"}
        self.assertTrue(smoke.benchmark.met_target([row, repeat]))
        self.assertFalse(smoke.benchmark.met_target([row, row]))
        self.assertFalse(smoke.benchmark.met_target([row]))
        for change in ({"frames": 968}, {"seconds": 48.5}, {"fps": 19.9}, {"mode": "640x480"},
                       {"host_timedemo_upper_seconds": 48.6}, {"host_timedemo_upper_seconds": 0}, {"loud_windows": 0},
                       {"soundinfo": {}}, {"guest_console_command": "timedemo demo1"}, {"clock_calibration": {}}):
            with self.subTest(change=change):
                self.assertFalse(smoke.benchmark.met_target([row, {**repeat, **change}]))

    def test_completed_pair_records_fps_without_gating_it(self):
        # Deano, 7 Dec 2026 (#38): the pcp5 smoke records FPS and does not gate on 20 FPS.
        row = {"frames": 969, "seconds": 195.4, "fps": 4.96, "mode": "320x200", "game_id": "first",
               "guest_console_command": smoke.benchmark.CONSOLE_DEMO, "loud_windows": 80,
               "soundinfo": smoke.benchmark.SB16_SOUNDINFO,
               "clock_calibration": {"host_seconds": 210.0}, "host_timedemo_upper_seconds": 197.0}
        repeat = {**row, "game_id": "second"}
        self.assertTrue(smoke.benchmark.completed_pair([row, repeat]))
        self.assertFalse(smoke.benchmark.met_target([row, repeat]))
        self.assertFalse(smoke.benchmark.completed_pair([row, row]))
        self.assertFalse(smoke.benchmark.completed_pair([row]))
        for change in ({"frames": 968}, {"seconds": 0}, {"fps": 0}, {"mode": "640x480"},
                       {"host_timedemo_upper_seconds": 0}, {"loud_windows": 2}, {"soundinfo": {}},
                       {"guest_console_command": "timedemo demo1"}, {"clock_calibration": {}}):
            with self.subTest(change=change):
                self.assertFalse(smoke.benchmark.completed_pair([row, {**repeat, **change}]))

    def test_pcp5_run_passes_slow_complete_audible_runs(self):
        run = smoke.Smoke.__new__(smoke.Smoke)
        run.args = SimpleNamespace(quake_pair=False, drives=Path("/nonexistent"), package=Path("p.fcore"))
        run.package = "a" * 64
        run.receipt = {"model": "pcp5", "checks": {}}
        run.cli = Mock(return_value={"package_id": run.package})
        cd_fx = {"boot_iso": {"media_id": "1" * 64}}
        run._build_cd_fixtures = Mock(return_value=cd_fx)
        run.cd_boot_smoke = Mock()
        run.entry = Mock(return_value="cd-game")
        run.boot = Mock()
        run.cd_live_smoke = Mock()
        run.stop = Mock()
        slow = {"frames": 969, "seconds": 195.4, "fps": 4.96, "mode": "320x200",
                "guest_console_command": smoke.benchmark.CONSOLE_DEMO, "loud_windows": 80,
                "soundinfo": smoke.benchmark.SB16_SOUNDINFO,
                "clock_calibration": {"host_seconds": 210.0}, "host_timedemo_upper_seconds": 197.0}

        def quake(arm, trial=""):
            name = f"quake_{arm}{trial}_demo1"
            run.receipt["checks"][name] = {**slow, "game_id": name, "loud_windows": 0 if arm == "sound_off" else 80}
        run.quake = Mock(side_effect=quake)
        with patch.object(smoke.benchmark, "fixture_inputs", return_value={}):
            run.run("pcp5", native=True)
        run.cd_boot_smoke.assert_called_once_with("1" * 64)
        run.entry.assert_called_once_with("bench", "cdrom")
        run.boot.assert_called_once_with("cd-game", "cdrom_freedos")
        run.cd_live_smoke.assert_called_once_with("cd-game", cd_fx, True)
        run.stop.assert_called_once_with("cdrom_stop")
        self.assertEqual(run.quake.call_args_list, [call("sound_off"), call("sound_on"), call("sound_on", "_repeat")])
        fps = run.receipt["checks"]["quake_fps"]
        self.assertTrue(fps["pass"])
        self.assertFalse(fps["fps_gated"])
        self.assertFalse(fps["met_target"])
        self.assertEqual(fps["fps"], [4.96, 4.96])
        self.assertNotIn("quake_20fps", run.receipt["checks"])
        run.receipt["checks"].clear()

        def short(arm, trial=""):
            quake(arm, trial)
            if trial:
                run.receipt["checks"][f"quake_{arm}{trial}_demo1"]["loud_windows"] = 0
        run.quake = Mock(side_effect=short)
        with patch.object(smoke.benchmark, "fixture_inputs", return_value={}), \
                self.assertRaisesRegex(RuntimeError, "969 frames"):
            run.run("pcp5")

    def test_marker_visible_uses_raw_fast_path_and_falls_back_to_inverted_2x_ocr(self):
        frame = Path("save-before-stop-02.png")
        with patch.object(smoke, "tesseract", return_value="C:\\>type feshil.txt\n60987037\nC:\\>"), \
                patch.object(smoke, "read_region") as region:
            self.assertTrue(smoke.marker_visible(frame, "60987037"))
        region.assert_not_called()

        with patch.object(smoke, "tesseract", return_value="C:\\>echo 60987037 > feshil.txt\nC:\\>type feshil.txt\n6098703?\nC:\\>"), \
                patch.object(smoke, "read_region", return_value="C:\\>type feshil.txt\n60987037\nC:\\)>") as region:
            self.assertTrue(smoke.marker_visible(frame, "60987037"))
        self.assertEqual(region.call_args_list, [call(frame, smoke.MARKER_OCR_FILTER, 6)])

        with patch.object(smoke, "tesseract", return_value="6098703?"), \
                patch.object(smoke, "read_region", side_effect=["6098703?", "C:\\>type feshil.txt\n60987037\nC:\\>"]) as region:
            self.assertTrue(smoke.marker_visible(frame, "60987037"))
        self.assertEqual(region.call_args_list, [
            call(frame, smoke.MARKER_OCR_FILTER, 6),
            call(frame, smoke.MARKER_OCR_FILTER, 11),
        ])

        with patch.object(smoke, "tesseract", return_value="C:\\>echo 60987037 > feshil.txt\n6098703?"), \
                patch.object(smoke, "read_region", side_effect=["C:\\>echo 60987037 > feshil.txt", "6098703?"]):
            self.assertFalse(smoke.marker_visible(frame, "60987037"))

    def test_wait_for_dos_accepts_vga_8x16_ocr_variants_and_inverted_fallback(self):
        out = Path("/tmp")
        frame = out / "floppy_boot_first-01.png"

        def make_run():
            run = smoke.Smoke.__new__(smoke.Smoke)
            run.args = SimpleNamespace(out=out)
            run.host = Mock()
            run.host.req.return_value = {"id": "sess-1", "core_package": {"generation": 3}}
            run.keys = Mock()
            run.record = Mock()
            run.frame = Mock(return_value=frame)
            return run

        for transcript in (
            "FreeCon version 0.86\nAN\\}-",
            "FreeCon version 0.86\nAi\\)",
        ):
            run = make_run()
            with patch.object(smoke, "tesseract", return_value=transcript), \
                    patch.object(smoke, "read_region") as region:
                result = run.wait_for_dos("floppy_boot_first", drive="a", timeout=5)
            self.assertEqual(result["generation"], 3)
            region.assert_not_called()

        run = make_run()
        with patch.object(smoke, "tesseract", return_value="FreeCom booting..."), \
                patch.object(smoke, "read_region", return_value="FreeCon version 0.86\nAi\\)") as region:
            result = run.wait_for_dos("floppy_boot_first", drive="a", timeout=5)
        self.assertEqual(result["generation"], 3)
        self.assertEqual(region.call_args_list, [call(frame, smoke.FREEDOS_OCR_FILTER, 6)])

        for bad_transcript in (
            "FreeCom version 0.86\nC:\\>",
            "MS-DOS\nA:\\>",
        ):
            run = make_run()
            with patch.object(smoke, "tesseract", return_value=bad_transcript), \
                    patch.object(smoke, "read_region", return_value=bad_transcript), \
                    patch.object(smoke.time, "monotonic", side_effect=[0.0, 0.0, 0.0, 6.0]), \
                    self.assertRaisesRegex(RuntimeError, "HDMI evidence timed out: floppy_boot_first"):
                run.wait_for_dos("floppy_boot_first", drive="a", timeout=5)

    def test_word_markers_use_verified_vocabulary_and_normalize_spaces(self):
        token = smoke.numeric_marker()
        words = token.split(" ")
        self.assertEqual(len(words), 3)
        self.assertTrue(all(word in smoke.MARKER_WORDS for word in words))

        frame = Path("floppy-boot-before-stop-01.png")
        with patch.object(smoke, "tesseract", return_value=f"A:\\>echo {token} > a:\\persist.txt\nA:\\>"), \
                patch.object(smoke, "read_region", return_value=f"A:\\>type a:\\persist.txt\n{'  '.join(words)}\nA:\\>"):
            self.assertTrue(smoke.marker_visible(frame, token))

        with patch.object(smoke, "tesseract", return_value=f"A:\\>echo {token} > a:\\persist.txt\nA:\\>"), \
                patch.object(smoke, "read_region", return_value=f"A:\\>echo {token} > a:\\persist.txt\nA:\\>"):
            self.assertFalse(smoke.marker_visible(frame, token))

    def test_clear_wp_prompt_retries_fail_and_cls_until_prompt_clears(self):
        out = Path("/tmp")
        frames = [out / "wp-1.png", out / "wp-2.png", out / "wp-3.png"]
        run = smoke.Smoke.__new__(smoke.Smoke)
        run.args = SimpleNamespace(out=out)
        run.keys = Mock()
        run.dos_command = Mock()
        run.frame = Mock(side_effect=frames)

        wp_screen = (
            "Error writing to drive A: DOS area: write-protection violation attempted\n"
            "(A)bort, (Ignore, (Retry, (Fail?"
        )
        with patch.object(smoke, "tesseract", side_effect=[wp_screen, wp_screen, "C:\\>"]), \
                patch.object(smoke.time, "sleep"), \
                patch.object(smoke.time, "monotonic", return_value=0.0):
            run.clear_wp_prompt(timeout=45)

        self.assertEqual(run.keys.call_args_list, [call("f"), call("f"), call("f")])
        self.assertEqual(run.dos_command.call_args_list, [call("cls"), call("cls"), call("cls")])

    def test_quake_return_to_dos_accepts_vga_8x16_ocr_punctuation(self):
        run = smoke.Smoke.__new__(smoke.Smoke)
        run.args = SimpleNamespace(console_timing=False, out=Path(tempfile.gettempdir()))
        run.receipt = {"model": "486dx"}
        run.entry = Mock(return_value="bench")
        run.boot = Mock()
        run.dos_command = Mock()
        run.command = Mock()
        run.keys = Mock()
        run.record = Mock()
        run.stop = Mock()
        observed = {}

        def fake_wait_for(name, predicate, timeout, *, timestamp=False):
            if name.endswith("-return-to-dos"):
                frame = Path("return.png")
                with patch.object(smoke, "read_region", side_effect=[
                    "aC: \\MARKS‘\\ QUAKES > pee",
                    "C!\\MARKS\\ QUAKES)»",
                ]):
                    observed["rejected_first"] = predicate(frame)
                with patch.object(smoke, "read_region", side_effect=[
                    "C:\\MARKS\\QUAKES>",
                ]):
                    observed["accepted_clean"] = predicate(frame)
                return observed["rejected_first"]
            return {}

        run.wait_for = Mock(side_effect=fake_wait_for)
        with patch.object(smoke.time, "sleep"):
            run.quake()
        self.assertEqual(observed["rejected_first"], {"prompt": "C:\\MARKS\\QUAKES>"})
        self.assertEqual(observed["accepted_clean"], {"prompt": "C:\\MARKS\\QUAKES>"})

    def test_quake_demo1_falls_back_to_saved_qconsole_on_ocr_timeout(self):
        run = smoke.Smoke.__new__(smoke.Smoke)
        run.args = SimpleNamespace(console_timing=False, out=Path(tempfile.gettempdir()))
        run.receipt = {"model": "486dx"}
        run.entry = Mock(return_value="bench")
        run.boot = Mock()
        run.dos_command = Mock()
        run.command = Mock()
        run.keys = Mock()
        run.record = Mock()
        run.stop = Mock()
        fallback = {"frames": 969, "seconds": 73.0, "fps": 13.3, "mode": "320x200", "log_sha256": "abc"}
        run.read_saved_quake_qconsole = Mock(return_value=fallback)

        def fake_wait_for(name, predicate, timeout, *, timestamp=False):
            if name == "quake-demo1":
                raise RuntimeError("HDMI evidence timed out: quake-demo1")
            return {}

        run.wait_for = Mock(side_effect=fake_wait_for)
        with patch.object(smoke.time, "sleep"):
            run.quake()
        run.stop.assert_called_once_with("quake_stop")
        run.read_saved_quake_qconsole.assert_called_once_with("bench")
        run.record.assert_any_call("quake_demo1", {**fallback, "command": smoke.QUAKE_COMMAND})

    def test_record_quake_arm_allows_single_transient_click_on_nosound_and_rejects_sustained_audio(self):
        log = (
            b"Using DMA channel 5\nVersion 4 SB startup\nbenchready\n"
            b"]toggleconsole;timedemo demo1\nPlaying demo from demo1.dem.\n"
            b"969 frames 71.9 seconds 13.5 fps\n"
            b"]soundinfo\n    1 stereo\n 2048 samples\n   16 samplebits\n11025 speed\n"
            b"]vid_describecurrentmode\n320x200\n]quit\n"
        )
        for loud, sound_on, should_pass in (
            (0, False, True),
            (1, False, True),
            (2, False, False),
            (81, False, False),
            (2, True, False),
            (3, True, True),
            (81, True, True),
        ):
            with self.subTest(loud=loud, sound_on=sound_on), tempfile.TemporaryDirectory() as tmp:
                run = smoke.Smoke.__new__(smoke.Smoke)
                run.args = SimpleNamespace(out=Path(tmp), drives=Path(tmp), kit="D25")
                run.receipt = {"model": "pcp5", "checks": {}}
                run.record = Mock()
                run.wait_for_quake_record = Mock(return_value=((log, b"ca", b"cb"), "delta"))
                with patch.object(smoke.benchmark, "clock_calibration", return_value={"guest_seconds": 187}):
                    if should_pass:
                        run.record_quake_arm("quake_arm", "bench", "quake", 80.0, loud, sound_on, 0.0, 187.0, True)
                        self.assertEqual(run.record.call_args.args[1]["loud_windows"], loud)
                    else:
                        expected = "sustained HDMI game audio" if sound_on else "-nosound control produced HDMI audio"
                        with self.assertRaisesRegex(RuntimeError, expected):
                            run.record_quake_arm("quake_arm", "bench", "quake", 80.0, loud, sound_on, 0.0, 187.0, True)

    def test_sample_quake_audio_detects_dark_demo_motion_and_rejects_frozen_demos(self):
        def dark_frame(offset, fraction=0.05, rgb_val=(12, 10, 8)):
            pixels = bytearray(3000)
            count = int(250 * fraction)
            for idx in range(offset, offset + count):
                pos = (idx % 250) * 12
                pixels[pos:pos + 3] = bytes(rgb_val)
            return bytes(pixels)

        def run_sample(frames_rgb, windows):
            with tempfile.TemporaryDirectory() as tmp:
                out = Path(tmp)
                run = smoke.Smoke.__new__(smoke.Smoke)
                run.args = SimpleNamespace(out=out, kit="D25")
                run.receipt = {"model": "pcp5", "checks": {}}
                run.record = Mock()
                run.frame = Mock(side_effect=[out / f"{name}.png" for name in ("before", "mid", "after")])

                class FakeRecorder:
                    def __init__(self, audio_dir, kit):
                        self.path = audio_dir / "hdmi-audio.wav"

                    def start(self):
                        pass

                    def stop(self):
                        pass

                with patch.object(smoke, "AudioRecorder", FakeRecorder), \
                     patch.object(smoke, "rgb", side_effect=frames_rgb), \
                     patch.object(smoke, "audio_windows", return_value=windows), \
                     patch.object(smoke.time, "sleep"):
                    return run.sample_quake_audio("quake_sound_on_repeat", 4), run.record.call_args

        # Dark demo frames (sum RGB diff = 30 < 96 default, > 24 Quake threshold) pass.
        loud, recorded = run_sample(
            [dark_frame(0), dark_frame(20), dark_frame(40)],
            [(900.0, 320.0)] * 82 + [(0.0, None)] * 18,
        )
        self.assertEqual(loud, 82)
        self.assertGreaterEqual(recorded.args[1]["frame_delta"], smoke.QUAKE_MOTION_MIN_DELTA)
        self.assertGreaterEqual(recorded.args[1]["mid_frame_delta"], smoke.QUAKE_MOTION_MIN_DELTA)

        # Console-close/settling jitter on `before` still passes when `mid` -> `after` moves.
        loud, _ = run_sample(
            [dark_frame(0, fraction=0.8, rgb_val=(120, 20, 10)), dark_frame(0), dark_frame(25)],
            [(0.0, None)] * 99,
        )
        self.assertEqual(loud, 0)

        # Frozen demo (all identical, console closing into a frozen `mid == after`,
        # or tiny blinking-cursor flicker < 0.008) fails.
        for label, frozen in (
            ("identical", [dark_frame(0), dark_frame(0), dark_frame(0)]),
            ("console_then_frozen", [dark_frame(0, fraction=0.8, rgb_val=(120, 20, 10)), dark_frame(0), dark_frame(0)]),
            ("cursor_blink", [bytes(3000), bytes(3000), dark_frame(0, fraction=0.004)]),
        ):
            with self.subTest(case=label), self.assertRaisesRegex(RuntimeError, "Quake demo frames did not change"):
                run_sample(frozen, [(800.0, 320.0)] * 80)

    def test_doom_hud_crop_filter_handles_raw_and_pillarboxed_frames(self):
        import struct
        def write_png_hdr(path, w, h):
            ihdr = struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0)
            path.write_bytes(b"\x89PNG\r\n\x1a\n" + struct.pack(">I", 13) + b"IHDR" + ihdr + b"\x00" * 16)

        with tempfile.TemporaryDirectory() as tmp:
            raw_vga = Path(tmp) / "raw.png"
            scaled_16x9 = Path(tmp) / "scaled.png"
            write_png_hdr(raw_vga, 320, 400)
            write_png_hdr(scaled_16x9, 1280, 720)
            self.assertIn("iw*0.170", smoke.doom_hud_crop_filter(raw_vga))
            self.assertIn("iw*0.11", smoke.doom_hud_crop_filter(scaled_16x9))

    def test_dos_prompt_crop_filters_handles_raw_cropped_and_pillarboxed_frames(self):
        import struct
        def write_png_hdr(path, w, h):
            ihdr = struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0)
            path.write_bytes(b"\x89PNG\r\n\x1a\n" + struct.pack(">I", 13) + b"IHDR" + ihdr + b"\x00" * 16)

        with tempfile.TemporaryDirectory() as tmp:
            for w, h, expect_unpillarboxed in (
                (720, 400, True),
                (960, 720, True),
                (1280, 720, False),
                (1920, 1080, False),
            ):
                frame = Path(tmp) / f"f-{w}x{h}.png"
                write_png_hdr(frame, w, h)
                filters = smoke.dos_prompt_crop_filters(frame)
                self.assertEqual(len(filters), 2)
                if expect_unpillarboxed:
                    self.assertTrue(all(":0:ih*0.88" in f for f in filters), (w, h, filters))
                else:
                    self.assertTrue(all(":iw*0.12" in f for f in filters), (w, h, filters))

    def test_no_hdmi_audio_skips_doom_recorder_and_refuses_quake_audio(self):
        from unittest import mock
        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp)
            args = mock.MagicMock(out=out, kit="CBL", no_hdmi_audio=True)
            receipt = {"checks": {}}
            runner = smoke.Smoke(args, receipt)
            runner.dos_command = mock.MagicMock()
            runner.keys = mock.MagicMock()
            before, after = out / "b.png", out / "a.png"
            before.write_bytes(b"")
            after.write_bytes(b"")
            runner.frame = mock.MagicMock(side_effect=[out / "t.png", before, after])
            with mock.patch.object(smoke, "time"), \
                 mock.patch.object(smoke, "read_region", return_value="HEALTH 100%"), \
                 mock.patch.object(smoke, "rgb", side_effect=[b"\x00" * 300, b"\xff" * 300]), \
                 mock.patch.object(smoke, "AudioRecorder", side_effect=AssertionError("should not record HDMI audio")):
                runner.doom("doom", native=False)
            self.assertEqual(receipt["checks"]["doom_e1m1"]["audio"], "skipped_network_capture")
            self.assertEqual(receipt["checks"]["doom_e1m1"]["midi_music"], "general_midi_330h")
            self.assertEqual(
                runner.dos_command.call_args_list,
                [
                    mock.call("cd doom"),
                    mock.call("copy default.cfg gm.cfg"),
                    mock.call("echo snd_musicdevice 8 >> gm.cfg"),
                    mock.call("echo snd_mport 816 >> gm.cfg"),
                    mock.call("echo music_volume 12 >> gm.cfg"),
                    mock.call("doom -config gm.cfg"),
                ],
            )
            with self.assertRaisesRegex(RuntimeError, r"fes\.capture\.pc386-native"):
                runner.sample_quake_audio("nosound", 0)

    def test_native_quake_audio_uses_pc386_native_capture_and_stops_on_error(self):
        for label, windows, expected_loud in (
            ("sound_off", [(0.0, None)] * 80, 0),
            ("sound_on", [(300.0, 220.0)] * 4 + [(0.0, None)] * 76, 4),
        ):
            with self.subTest(arm=label), tempfile.TemporaryDirectory() as tmp:
                out = Path(tmp)
                wav = out / f"{label}_native-native.wav"
                run = smoke.Smoke.__new__(smoke.Smoke)
                run.args = SimpleNamespace(out=out, kit="CBL", no_hdmi_audio=True)
                run.receipt = {"model": "pcp5", "checks": {}}
                run.native = True
                run.record = Mock()
                run.start_capture = Mock(return_value="a" * 64)
                run.stop_capture = Mock(return_value=wav)
                run.cli = Mock()
                run.frame = Mock(side_effect=[out / "b.png", out / "m.png", out / "a.png"])
                with patch.object(smoke, "AudioRecorder", side_effect=AssertionError("must not open HDMI audio")), \
                     patch.object(smoke, "rgb", side_effect=[bytes(300), bytes([100]) * 300, bytes([200]) * 300]), \
                     patch.object(smoke, "audio_windows", return_value=windows), \
                     patch.object(smoke.time, "sleep"):
                    loud = run.sample_quake_audio(label, 0)
                self.assertEqual(loud, expected_loud)
                run.start_capture.assert_called_once_with(f"{label}_native")
                run.stop_capture.assert_called_once_with(f"{label}_native", "a" * 64, require_audible=False)
                run.cli.assert_not_called()
                recorded = run.record.call_args.args[1]
                self.assertEqual(recorded["audio_source"], "pc386-native")
                self.assertEqual(recorded["loud_windows"], expected_loud)

        # If grabbing a frame fails mid-sample, the capture reader must be stopped.
        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp)
            run = smoke.Smoke.__new__(smoke.Smoke)
            run.args = SimpleNamespace(out=out, kit="CBL", no_hdmi_audio=True)
            run.receipt = {"model": "486dx", "checks": {}}
            run.native = True
            run.record = Mock()
            run.start_capture = Mock(return_value="b" * 64)
            run.stop_capture = Mock()
            run.cli = Mock()
            run.frame = Mock(side_effect=RuntimeError("frame timeout"))
            with patch.object(smoke.time, "sleep"), self.assertRaisesRegex(RuntimeError, "frame timeout"):
                run.sample_quake_audio("sound_on", 0)
            run.stop_capture.assert_not_called()
            run.cli.assert_called_once_with("recording", "stop", "b" * 64)

    def test_stop_capture_require_audible_controls_silent_pcm_gate(self):
        import json as _json
        probe = _json.dumps({
            "streams": [
                {"codec_name": "ffv1", "width": 320, "height": 400, "nb_read_frames": "120"},
                {"codec_name": "pcm_s16le", "sample_rate": "48000", "channels": 1},
            ]
        })
        for require_audible, should_pass in ((False, True), (True, False)):
            with self.subTest(require_audible=require_audible), tempfile.TemporaryDirectory() as tmp:
                out = Path(tmp)
                rec_dir = out / "recordings"
                rec_dir.mkdir()
                cap = "c" * 64
                filename = f"pc386-{cap}.mkv"
                (rec_dir / filename).write_bytes(b"mkv")
                run = smoke.Smoke.__new__(smoke.Smoke)
                run.args = SimpleNamespace(out=out, recordings=rec_dir)
                run.receipt = {"checks": {}}
                run.record = Mock()
                run.readers = Mock(return_value="")
                run.cli = Mock(side_effect=[
                    {"capture_id": cap},
                    {"capture_id": cap, "state": "complete", "filename": filename},
                ])
                with patch.object(smoke.subprocess, "check_output", return_value=probe), \
                     patch.object(smoke.subprocess, "run"), \
                     patch.object(smoke, "audio_windows", return_value=[(0.0, None)] * 80):
                    if should_pass:
                        wav = run.stop_capture("arm_native", cap, require_audible=require_audible)
                        self.assertEqual(wav, out / "arm_native-native.wav")
                        run.record.assert_called_once()
                    else:
                        with self.assertRaisesRegex(RuntimeError, "native PCM was silent"):
                            run.stop_capture("arm_native", cap, require_audible=require_audible)

    def test_kit_cli_accepts_future_de25_alias_and_rejects_invalid_names(self):
        with tempfile.TemporaryDirectory() as temporary:
            out = Path(temporary)
            package = out / ("a" * 64 + ".fcore")
            package.write_bytes(b"mock package")
            run = smoke.Smoke.__new__(smoke.Smoke)
            run.package = package.stem
            run.launched = False
            run.run = Mock()
            seen = {}

            def make_run(args, receipt):
                seen["kit"] = args.kit
                run.args, run.receipt = args, receipt
                return run

            argv = ["smoke", "--package", str(package), "--head", "head", "--slug", "fes.pcp5",
                    "--drives", str(out), "--api", "mock", "--fogcast", "mock", "--target-id", "mock",
                    "--out", str(out), "--kit", "K3"]
            with patch.object(sys, "argv", argv), \
                 patch.object(smoke, "package_contract", return_value=("pcp5", False)), \
                 patch.object(smoke, "Smoke", side_effect=make_run), \
                 patch("builtins.print"):
                smoke.main()
            self.assertEqual(seen["kit"], "K3")

            bad_argv = argv[:-1] + ["../bad"]
            with patch.object(sys, "argv", bad_argv), \
                 patch("sys.stderr", new=io.StringIO()), \
                 self.assertRaises(SystemExit) as ctx:
                smoke.main()
            self.assertEqual(ctx.exception.code, 2)

    def test_atapi_smoke_com_matches_assembled_source(self):
        self.assertEqual(len(smoke.ATAPI_SMOKE_COM), 880)
        self.assertIn(b"FESpc386 CD-ROM", smoke.ATAPI_SMOKE_COM)
        repo_root = Path(__file__).resolve().parents[1]
        nasm = repo_root / "sources/misteross/build/sim/fes-i386-test386/nasm-2.16.03/nasm"
        asm = repo_root / "scripts/atapi_smoke.asm"
        if nasm.is_file() and asm.is_file():
            with tempfile.TemporaryDirectory() as tmp:
                out = Path(tmp) / "atapitst.com"
                subprocess.run([str(nasm), "-f", "bin", "-o", str(out), str(asm)], check=True)
                self.assertEqual(out.read_bytes(), smoke.ATAPI_SMOKE_COM)

    def test_cd_fixture_builders_produce_valid_iso_and_cue_bin(self):
        boot = smoke.make_eltorito_iso(b"\xeb\xfe" + bytes(2046), media_type=2)
        self.assertEqual(len(boot), 32 * 2048)
        self.assertEqual(boot[16 * 2048:16 * 2048 + 7], b"\x01CD001\x01")
        self.assertEqual(boot[17 * 2048:17 * 2048 + 7], b"\x00CD001\x01")
        self.assertEqual(boot[17 * 2048 + 7:17 * 2048 + 30], b"EL TORITO SPECIFICATION")
        self.assertEqual(boot[19 * 2048 + 32:19 * 2048 + 34], bytes((0x88, 0x02)))

        data = smoke.make_data_iso({21: b"apple baker chair\r\n$"})
        self.assertEqual(len(data), 32 * 2048)
        self.assertTrue(data[21 * 2048:].startswith(b"apple baker chair\r\n$"))

        with tempfile.TemporaryDirectory() as tmp:
            cue = smoke.make_atapi_cue_bin(tmp, "disc", b"cedar coral delta\r\n$", audio_sectors=10)
            cue_text = cue.read_text()
            self.assertIn("TRACK 01 MODE1/2352", cue_text)
            self.assertIn("TRACK 02 AUDIO", cue_text)
            self.assertIn("INDEX 01 00:00:32", cue_text)
            raw = cue.with_suffix(".bin").read_bytes()
            self.assertEqual(len(raw), 42 * 2352)
            # LBA 21 user data starts after 12-byte sync + 4-byte header
            self.assertTrue(raw[21 * 2352 + 16:].startswith(b"cedar coral delta\r\n$"))
            # Audio track has nonzero 1 kHz sine PCM samples
            audio = raw[32 * 2352:33 * 2352]
            import struct as _struct
            samples = [s[0] for s in _struct.iter_unpack("<hh", audio)]
            rms = (sum(x * x for x in samples) / len(samples)) ** 0.5
            self.assertGreater(rms, 10000)

    def test_cd_probe_floppy_carries_its_own_copied_marker(self):
        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp)
            boot = out / "boot.img"
            boot.write_bytes(b"\xeb\xfe" + bytes(2046))
            run = smoke.Smoke.__new__(smoke.Smoke)
            run.args = SimpleNamespace(out=out)
            run.cli = Mock(return_value={"media_id": "a" * 64})
            run.record = Mock()
            run._ensure_boot_floppy = Mock(return_value=boot)
            words = ["apple baker chair", "apple baker chair", "delta frost house", "delta frost house",
                     "coral wheel shore"]
            with patch.object(smoke, "numeric_marker", side_effect=words), \
                    patch.object(smoke.subprocess, "run") as mtools:
                fixtures = run._build_cd_fixtures()
            self.assertEqual([fixtures[name]["marker"] for name in ("disc1_iso", "disc2_cue", "probe_floppy")],
                             ["apple baker chair", "delta frost house", "coral wheel shore"])
            stage = out / "cdrom/stage"
            self.assertEqual((stage / "COPIED.TXT").read_bytes(), b"coral wheel shore\r\n")
            self.assertEqual((stage / "ATAPITST.COM").read_bytes(), smoke.ATAPI_SMOKE_COM)
            self.assertEqual([c.args[0][-1] for c in mtools.call_args_list],
                             ["::", "::ATAPITST.COM", "::COPIED.TXT"])

    def cd_probe_copy(self, screen):
        """Run cd_live_smoke up to the copy check, with `screen` as every OCR reading."""
        run = smoke.Smoke.__new__(smoke.Smoke)
        run.cli = Mock(return_value={})
        run.record = Mock()
        run.dos_command = Mock()
        run.frame = Mock(return_value=Path("cd_probe_copied-01.png"))
        fixtures = {"probe_floppy": {"media_id": "2" * 64, "marker": "coral wheel shore"},
                    "disc1_iso": {"media_id": "3" * 64, "marker": "alpha beta gamma"}}

        class Copied(Exception):
            pass

        # Ejecting A: is the first step after the copy check has passed.
        run.cli.side_effect = lambda *args: (_ for _ in ()).throw(Copied()) if args[0] == "eject-floppy" else {}
        clock = iter(range(0, 1000, 5))
        with patch.object(smoke.time, "sleep"), \
                patch.object(smoke.time, "monotonic", side_effect=lambda: next(clock)), \
                patch.object(smoke, "tesseract", return_value=screen), \
                patch.object(smoke, "read_region", return_value=screen):
            try:
                run.cd_live_smoke("game", fixtures)
            except Copied:
                pass
        return run

    # Tesseract's reading of the J8G 720x400 network frame, 2026-12-22: "=>>" came out as "=))".
    J8G_COPY = "Ci\\)copy /y a!\\atapitst.com c!\\atapitst.com\na!\\atapitst.com =)) c!\\atapitst.com\n"
    CHECK_ECHO = "Ci\\)if exist c!\\atapitst.com type a!\\copied.txt\n"

    def test_cd_probe_copy_passes_when_ocr_misreads_the_freecom_arrow(self):
        run = self.cd_probe_copy(self.J8G_COPY + self.CHECK_ECHO + "coral wheel shore\nCi\\)")
        self.assertEqual([c.args[0] for c in run.dos_command.call_args_list], [
            "cls",
            "copy /y a:\\atapitst.com c:\\atapitst.com",
            "if exist c:\\atapitst.com type a:\\copied.txt",
        ])
        self.assertFalse(any("coral" in c.args[0] for c in run.dos_command.call_args_list))
        self.assertEqual(run.record.call_args.args[0], "cd_probe_copied")

    def test_cd_probe_copy_fails_without_the_copied_file(self):
        # FreeCOM prints the "=>>" line before copying, so a failed copy shows it too.
        arrow = "a:\\atapitst.com =>> c:\\atapitst.com\n"
        for screen in (
                self.J8G_COPY + self.CHECK_ECHO + "Ci\\)",
                self.J8G_COPY + arrow + "Unable to write to file 'c:\\atapitst.com'\n" + self.CHECK_ECHO + "C:\\>",
                "Ci\\)copy /y a!\\atapitst.com c!\\atapitst.com\nUnable to open file 'a:\\atapitst.com'\n"
                + self.CHECK_ECHO + "Ci\\)",
        ):
            with self.subTest(screen=screen), \
                    self.assertRaisesRegex(RuntimeError, "HDMI evidence timed out: cd_probe_copied"):
                self.cd_probe_copy(screen)

    def test_cd_boot_and_live_smoke_exercise_atapi_and_cdda_with_cleanup(self):
        run = smoke.Smoke.__new__(smoke.Smoke)
        run.package = "a" * 64
        run.run_id = "run1"
        run.args = SimpleNamespace(no_hdmi_audio=True, out=Path(tempfile.gettempdir()), kit="CBL")
        run.receipt = {"checks": {}}
        run.cli = Mock(side_effect=lambda *args: {"game_id": "cd-boot-game"} if args[0] == "core-entry" else {})
        run.record = Mock()
        run.boot = Mock()
        run.dos_command = Mock()
        run.wait_ocr = Mock()
        run.wait_marker = Mock()
        run.stop = Mock()
        run.start_capture = Mock(return_value="e" * 64)
        run.stop_capture = Mock(return_value=Path("cdda.wav"))
        run.cd_boot_smoke("1" * 64)
        self.assertEqual(run.cli.call_args.args, ("core-entry", "D25 pc386 HIL cd-boot run1", run.package, "cd", "1" * 64))
        run.boot.assert_called_once_with("cd-boot-game", "cd_boot", drive="a")
        run.stop.assert_called_once_with("cd_boot_stop")

        fixtures = {
            "probe_floppy": {"media_id": "2" * 64, "marker": "coral wheel shore"},
            "disc1_iso": {"media_id": "3" * 64, "marker": "alpha beta gamma"},
            "disc2_cue": {"media_id": "4" * 64, "marker": "delta echo foxtrot"},
        }
        with patch.object(smoke.time, "sleep"), \
             patch.object(smoke, "audio_windows", return_value=[(9000.0, 1000.0)] * 60):
            run.cd_live_smoke("game", fixtures, native=True)
        self.assertEqual(run.wait_marker.call_args_list[0], call("cd_probe_copied", "coral wheel shore"))
        cli_ops = [c.args[0] for c in run.cli.call_args_list]
        self.assertIn("insert-floppy", cli_ops)
        self.assertIn("eject-floppy", cli_ops)
        self.assertEqual(cli_ops.count("insert-cd"), 2)
        self.assertIn("eject-cd", cli_ops)
        dos_cmds = [c.args[0] for c in run.dos_command.call_args_list]
        self.assertLess(dos_cmds.index("c:\\atapitst p"), dos_cmds.index("c:\\atapitst g"))
        self.assertLess(dos_cmds.index("c:\\atapitst g"), dos_cmds.index("c:\\atapitst t"))
        self.assertLess(dos_cmds.index("c:\\atapitst t"), dos_cmds.index("c:\\atapitst s"))
        run.stop_capture.assert_called_once_with("cd_cdda_native", "e" * 64, require_audible=True)

        # Single transient click or wrong frequency must fail CD-DA native tone validation.
        with patch.object(smoke.time, "sleep"), \
             patch.object(smoke, "audio_windows", return_value=[(9000.0, 300.0)] + [(0.0, None)] * 59), \
             self.assertRaisesRegex(RuntimeError, "CD-DA native audio tone not detected"):
            run.cd_live_smoke("game", fixtures, native=True)

        # Error during CD-DA capture must still stop the active native capture and restore text mode.
        run.cli.reset_mock()
        run.dos_command.reset_mock()
        run.stop_capture = Mock(side_effect=RuntimeError("capture failed"))
        with patch.object(smoke.time, "sleep"), self.assertRaisesRegex(RuntimeError, "capture failed"):
            run.cd_live_smoke("game", fixtures, native=True)
        self.assertIn(call("recording", "stop", "e" * 64), run.cli.call_args_list)
        self.assertIn(call("c:\\atapitst t"), run.dos_command.call_args_list)
