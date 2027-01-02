"""Composition guards using the real retained HPS/display producer implementations."""
from pathlib import Path
import json
import os
import tempfile
import unittest
from unittest import mock
import zipfile
import importlib.util

SPEC = importlib.util.spec_from_file_location("de25_combined_builder_tests", Path(__file__).with_name("build.py"))
B = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(B)


class CombinedBuildTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix="de25-combined-test-")
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        cache = self.root / "share-cache"
        cache.mkdir()
        previous = os.environ.get("FES_RUN_SHARE_CACHE")
        os.environ["FES_RUN_SHARE_CACHE"] = str(cache)
        self.addCleanup(lambda: os.environ.__setitem__("FES_RUN_SHARE_CACHE", previous)
                        if previous is not None else os.environ.pop("FES_RUN_SHARE_CACHE", None))
        self.hps = B.load(B.HERE.parent / "hps/test_build.py", "combined_hps_fixtures")
        display_tests = B.load(B.HERE.parent / "display/test_build.py", "combined_display_fixtures")
        self.ip_file = display_tests.ip_file
        fixture = display_tests.DisplayBuildTests()
        fixture.setUp()
        self.addCleanup(fixture.doCleanups)
        self.sources = B.capture()
        self.files = self.hps.vendor_files()
        self.archive = self.root / "vendor.zip"
        with zipfile.ZipFile(self.archive, "w") as z:
            for name, data in self.files.items():
                z.writestr(self.hps.PREFIX + name, data)
            for name, data in fixture.files.items():
                z.writestr("Demonstration/FPGA/HDMI_ASx4/" + name, data)
        for prefix in (B.HPS, B.DISPLAY):
            key = prefix + "vendor.lock.toml"
            lock = B.tomllib.loads(self.sources[key].decode())
            self.sources[key] = self.sources[key].replace(lock["archive"]["sha256"].encode(), B.sha(self.archive.read_bytes()).encode())

    def prepare(self, mode="idle", revision=None):
        with mock.patch.object(B, "capture", return_value=self.sources):
            return B.prepare(self.archive, mode, self.root / mode, revision)

    def test_makes_the_checked_pixel_pll_before_the_systems(self):
        for wrong in (False, True):
            self.root = Path(tempfile.mkdtemp(dir=self.temp.name))
            output, hps, display = self.prepare()
            directory, steps = output / "hps", []
            local = directory / "project/fes_combined"
            self.assertFalse((local / "sys_pll.ip").exists())
            expected = json.loads((directory / "inputs.json").read_text())["combined_display"]["pixel_pll_parameters"]
            def make(argv, cwd, log, env):
                steps.append("pll")
                self.assertEqual(argv, [Path("/q/qsys/bin/qsys-script"), "--quartus-project=none",
                    "--cmd=set folder {%s}; set files {sys_pll}" % local, "--script=%s/ip_files.tcl" % local])
                self.assertEqual((local / "ip_files.tcl").read_bytes(), self.sources[B.IP_FILES])
                data = self.ip_file(expected)
                (local / "sys_pll.ip").write_bytes(data.replace(b">74.25<", b">75.0<") if wrong else data)
            def systems(directory, tool, version):
                steps.append("systems")
                (directory / "generation.json").write_text("{}")
            with mock.patch.object(hps, "run_logged", side_effect=make), \
                 mock.patch.object(hps, "generate_project", side_effect=systems):
                if wrong:
                    with self.assertRaisesRegex(ValueError, "gui_output_clock_frequency0"):
                        B.generate(output, hps, display, Path("/q/quartus/bin/quartus_sh"), "test")
                else:
                    B.generate(output, hps, display, Path("/q/quartus/bin/quartus_sh"), "test")
            self.assertEqual(steps, ["pll"] if wrong else ["pll", "systems"])

    def test_prepares_both_real_modes_preserving_hps_and_explicit_inactive_ack(self):
        for mode in ("idle", "menu-pattern"):
            output, hps, _ = self.prepare(mode)
            project = output / "hps/project"
            inputs = json.loads((output / "hps/inputs.json").read_text())
            top = (project / "golden_top.v").read_text()
            self.assertIn(".h2f_warm_reset_handshake_reset_ack (1'b1)", top)
            selected_pattern = str(int(mode == "menu-pattern"))
            self.assertIn(".MENU_PATTERN(1'b" + selected_pattern, top)
            self.assertEqual((project / self.hps.BOOT).read_bytes(), self.files[self.hps.BOOT])
            self.assertIn("fes_ddr_probe.avm", (project / "integrate-mailbox.tcl").read_text())
            self.assertNotIn("agilex_reset_release", (project / "fes_combined/video.v").read_text())
            self.assertIn("input wire ninit_done", (project / "fes_combined/video.v").read_text())
            self.assertEqual(inputs["combined_display"]["ddr_scanout"], False)
            self.assertEqual(set(hps.fes_sources()), set(inputs["source_sha256"]))
            qsf = (project / "golden_top.qsf").read_text()
            self.assertEqual("fes_combined/fes_menu_reader_de25.v" in qsf, mode == "menu-pattern")
            self.assertEqual("fes_combined/fes_splash_core.v" in qsf, mode == "idle")
            if mode == "menu-pattern":
                self.assertIn(b'ramstyle = "M20K"', (project / "fes_combined/fes_menu_reader_de25.v").read_bytes())

    def test_retained_vendor_archive_is_a_read_only_hardlink(self):
        first, _, _ = self.prepare("idle")
        with mock.patch.object(B, "capture", return_value=self.sources):
            second, _, _ = B.prepare(self.archive, "menu-pattern", self.root / "menu-again")
        retained = first / "vendor.zip"
        other = second / "vendor.zip"
        self.assertEqual(retained.read_bytes(), self.archive.read_bytes())
        self.assertEqual(retained.stat().st_ino, other.stat().st_ino)
        self.assertEqual(retained.stat().st_mode & 0o222, 0)
        with self.assertRaises(PermissionError):
            retained.write_bytes(b"edited")

    def test_selected_source_snapshot_is_immutable_and_receipted(self):
        revision = "a" * 40
        output, hps, _ = self.prepare(revision=revision)
        copied = output / "functional-source" / B.HPS / "fes_de25_ddr_probe.v"
        original = copied.read_bytes()
        self.sources[B.HPS + "fes_de25_ddr_probe.v"] = b"unselected edit"
        self.assertEqual(hps.fes_sources()["fes_de25_ddr_probe.v"], original)
        self.assertEqual((output / "hps/project/fes_mailbox/fes_de25_ddr_probe.v").read_bytes(), original)
        inputs = json.loads((output / "hps/inputs.json").read_text())
        self.assertEqual(inputs["fes_revision"], revision)
        self.assertNotIn("base_revision", inputs)
        self.assertEqual(inputs["functional_snapshot_sha256"][B.HPS + "fes_de25_ddr_probe.v"], B.sha(original))

    def test_hps_first_splash_uses_split_configuration_order(self):
        with mock.patch.object(B, "capture", return_value=self.sources):
            output, _, _ = B.prepare(self.archive, "idle", self.root / "split", hps_first=True)
        qsf = (output / "hps/project/golden_top.qsf").read_text()
        self.assertEqual(qsf.count('set_global_assignment -name HPS_INITIALIZATION "HPS FIRST"'), 1)
        inputs = json.loads((output / "hps/inputs.json").read_text())
        self.assertTrue(inputs["combined_display"]["hps_first"])
        self.assertEqual(inputs["prepared_combined_qsf_sha256"], B.sha(qsf.encode()))

    def test_pin_change_fails_closed(self):
        # Our pins must be those of the vendor's HDMI example.
        with zipfile.ZipFile(self.archive) as z:
            entries = {name: z.read(name) for name in z.namelist()}
        name = "Demonstration/FPGA/HDMI_ASx4/golden_top.qsf"
        entries[name] = entries[name].replace(b"PIN_DJ24", b"PIN_WRONG")
        before = B.sha(self.archive.read_bytes()).encode()
        with zipfile.ZipFile(self.archive, "w") as z:
            for name, data in entries.items(): z.writestr(name, data)
        for prefix in (B.HPS, B.DISPLAY):
            key = prefix + "vendor.lock.toml"
            self.sources[key] = self.sources[key].replace(before, B.sha(self.archive.read_bytes()).encode())
        with self.assertRaisesRegex(ValueError, "pin/IO"):
            self.prepare()

    def test_display_and_top_derivation_reject_changed_targets(self):
        for before in (b"module de25nano_display #(", b"input wire CLOCK0_50,", b"wire ninit_done, pixel_clk,",
                       b"agilex_reset_release configuration_release (.ninit_done(ninit_done));"):
            with self.subTest(before=before), self.assertRaisesRegex(ValueError, "patch target changed"):
                B.derive_video(self.sources[B.DISPLAY + "top.v"].replace(before, b"changed"))
        with self.assertRaisesRegex(ValueError, "module boundary"):
            B.attach_video("module golden_top; endmodule module other; endmodule", "idle")

    def test_constraints_keep_exact_child_clocks_and_clear_only_exceptions(self):
        constraints = B.derive_constraints(self.sources[B.DISPLAY + "clocks.sdc"].decode())
        self.assertIn("[format {fes_video_inst|%s[0]|d} $head]", constraints)
        self.assertIn("fes_video_inst|pixel_reset|sync_regs*|aclr", constraints)
        self.assertIn("$display_reset_pins != 4", constraints)
        self.assertNotIn("set_output_delay", constraints)
        self.assertNotIn("set_clock_groups", constraints)
        with self.assertRaisesRegex(ValueError, "constraint target changed"):
            B.derive_constraints(constraints)

    def test_archive_must_match_both_locked_consumers(self):
        key = B.DISPLAY + "vendor.lock.toml"
        self.sources[key] = self.sources[key].replace(B.sha(self.archive.read_bytes()).encode(), b"f" * 64)
        with self.assertRaisesRegex(ValueError, "selected HPS/display lock"):
            self.prepare()


if __name__ == "__main__":
    unittest.main()
