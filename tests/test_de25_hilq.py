import importlib.util
from pathlib import Path
import unittest

from scripts.de25_hilq import (de25_producer, kit_target, recovery_write_allowed,
                               selected_kits)

ROOT = Path(__file__).resolve().parents[1]


def load_powerboat_hilq():
    path = ROOT / "scripts/powerboat/de25_hilq.py"
    spec = importlib.util.spec_from_file_location("powerboat_de25_hilq", path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class De25HilqTests(unittest.TestCase):
    def test_deployed_de25_selects_only_d25(self):
        paths = ["sources/misteross/boards/de25nano/zx81/build.py"]
        target = kit_target(paths)
        self.assertEqual(target, "D25")
        self.assertEqual(selected_kits(target), ("D25",))

    def test_a_core_registered_only_for_de25_selects_d25(self):
        for core in ("cdi", "pcp5"):
            paths = [f"sources/misteross/cores/fes-{core}/rtl/top.sv"]
            self.assertEqual(kit_target(paths), "D25")
            self.assertEqual(load_powerboat_hilq().kit_target(paths), "D25")

    def test_core_label_selects_d25(self):
        self.assertEqual(kit_target(["README.md"], ["core:de25-zx81"]), "D25")

    def test_non_deployed_de25_diagnostics_do_not_select_kit(self):
        paths = ["sources/misteross/boards/de25nano/test_build.py",
                 "docs/de25-kit-hil.md"]
        self.assertIsNone(kit_target(paths))

    def test_existing_de10_selection_is_unchanged(self):
        self.assertIsNone(kit_target(["sources/misteross/cores/zx81/rtl/cpu.v"]))
        self.assertIsNone(kit_target(["sources/misteross/cores/fes-nes/rtl/nes.sv"]))
        self.assertIsNone(kit_target(["sources/misteross/cores/fes-pc386/rtl/cpu.v"]))
        self.assertIsNone(kit_target(["sources/misteross/cores/fes-common/rtl/fes_audio_output.v"]))
        self.assertEqual(selected_kits(None), ("B", "A"))

    def test_pcp5_core_directory_routes_to_d25_and_de25_pr(self):
        pb = load_powerboat_hilq()
        for path in (
            "sources/misteross/cores/fes-pcp5/rtl/pcp5_boot16.sv",
            "sources/misteross/cores/fes-pcp5/sim/pcp5_tb.cpp",
        ):
            with self.subTest(path=path):
                self.assertEqual(kit_target([path], ["lane:lander"]), "D25")
                self.assertEqual(pb.kit_target([path], ["lane:lander"]), "D25")
                self.assertEqual(pb.de25_producer([path], ["lane:lander"]), "de25:pr")
        for path in (
            "sources/misteross/cores/fes-pcp5/README.md",
            "sources/misteross/cores/fes-pcp5/sim/test_pcp5.py",
            "sources/misteross/cores/fes-pcp5-other/rtl/cpu.sv",
            "sources/misteross/cores/fes-nes/rtl/nes.sv",
            "sources/misteross/cores/fes-pc386/rtl/cpu.v",
            "sources/misteross/cores/fes-common/rtl/fes_audio_output.v",
        ):
            with self.subTest(non_d25_path=path):
                self.assertIsNone(kit_target([path], ["lane:lander"]))
                self.assertIsNone(pb.kit_target([path], ["lane:lander"]))
                self.assertIsNone(pb.de25_producer([path], ["lane:lander"]))

    def test_core_family_fes_metadata_routes_to_d25_and_de25_pr(self):
        pb = load_powerboat_hilq()
        for path in (
            "sources/misteross/cores/fes-atari-st/fes/core.toml",
            "sources/misteross/cores/fes-c64/fes/core.toml",
            "sources/misteross/cores/pong/fes/core.toml",
        ):
            with self.subTest(path=path):
                self.assertEqual(kit_target([path], ["lane:lander"]), "D25")
                self.assertEqual(pb.kit_target([path], ["lane:lander"]), "D25")
                self.assertEqual(pb.de25_producer([path], ["lane:lander"]), "de25:pr")
        for path in (
            "sources/misteross/cores/fes-c64/rtl/c64.sv",
            "sources/misteross/cores/fes-atari-st/rtl/atari.sv",
            "sources/misteross/cores/fes-c64/rtl/fes/helper.sv",
            "sources/misteross/cores/fes-atari-st/fes/README.md",
            "sources/misteross/cores/fes-atari-st/fes/test_core.py",
        ):
            with self.subTest(non_d25_path=path):
                self.assertIsNone(kit_target([path], ["lane:lander"]))
                self.assertIsNone(pb.kit_target([path], ["lane:lander"]))
                self.assertIsNone(pb.de25_producer([path], ["lane:lander"]))

    def test_quartus_producer_mapping_and_ambiguity(self):
        self.assertEqual(de25_producer([
            "sources/misteross/boards/de25nano/producers/build_menu_package.py"]),
            "build_menu_package.py")
        self.assertEqual(de25_producer([
            "sources/misteross/boards/de25nano/producers/build_zx81_package.py"]),
            "build_zx81_package.py")
        self.assertIsNone(de25_producer([
            "sources/misteross/boards/other/producers/build_menu_package.py"]))
        self.assertIsNone(de25_producer(["scripts/build_zx81_package.py"]))
        self.assertIsNone(de25_producer([
            "sources/misteross/boards/de25nano/producers/build_menu_package.py",
            "sources/misteross/boards/de25nano/producers/build_zx81_package.py"]))

    def test_target_labels_select_the_matching_quartus_producer(self):
        self.assertEqual(de25_producer([], ["core:de25-menu"]), "build_menu_package.py")
        self.assertEqual(de25_producer([], ["core:de25-zx81"]), "build_zx81_package.py")
        self.assertIsNone(de25_producer([], ["core:de25-menu", "core:de25-zx81"]))

    def test_recovery_requires_matching_board_and_card_identity(self):
        good = recovery_write_allowed(
            "TRWU8J8G", "TRWU8J8G", "de25-j8g", "de25-j8g",
            "/dev/disk/by-id/usb-TRWU8J8G-SD", "TRWU8J8G", "USB TRWU8J8G card")
        self.assertTrue(good)
        self.assertFalse(recovery_write_allowed(
            "TRWU8J8G", "TRWU8CBL", "de25-j8g", "de25-j8g",
            "/dev/disk/by-id/usb-TRWU8J8G-SD", "TRWU8J8G", "USB TRWU8J8G card"))
        self.assertFalse(recovery_write_allowed(
            "TRWU8J8G", "TRWU8J8G", "de25-j8g", "de25-j8g",
            "/dev/sdb", "TRWU8J8G", "USB TRWU8J8G card"))
        self.assertFalse(recovery_write_allowed(
            "TRWU8J8G", "TRWU8J8G", "de25-j8g", "de25-j8g",
            "/dev/disk/by-id/usb-unrelated-SD", "TRWU8J8G", "USB TRWU8J8G card"))
        self.assertFalse(recovery_write_allowed(
            "TRWU8J8G", "TRWU8J8G", "de25-j8g", "de25-j8g",
            "/dev/disk/by-id/usb-TRWU8J8G-SD", "TRWU8J8G", "USB unrelated card"))

    def test_fesos_paths_route_to_d25_without_quartus_seal(self):
        pb = load_powerboat_hilq()
        for path in (
            "platform/embedded/fesos/ext4/expand.go",
            "platform/embedded/fesos/board/de25nano/display.go",
            "platform/embedded/entry/entry.S",
            "platform/embedded/firmware/nano_sd.c",
        ):
            with self.subTest(path=path):
                self.assertTrue(pb.fesos_path(path))
                self.assertEqual(kit_target([path]), "D25")
                self.assertEqual(pb.kit_target([path]), "D25")
                self.assertIsNone(pb.de25_producer([path]))
        for path in (
            "platform/embedded/fesos/ext4/expand_test.go",
            "platform/embedded/fesos/README.md",
            "platform/embedded/ARCHITECTURE.md",
        ):
            with self.subTest(non_deployed=path):
                self.assertFalse(pb.fesos_path(path))
                self.assertIsNone(kit_target([path]))
                self.assertIsNone(pb.kit_target([path]))
                self.assertIsNone(pb.de25_producer([path]))
        # Mixed FesOS + DE25 Linux image path still triggers de25:pr sealing.
        self.assertEqual(
            pb.de25_producer([
                "platform/embedded/fesos/ext4/expand.go",
                "image/de25-nano/config.toml",
            ]),
            "de25:pr",
        )


if __name__ == "__main__":
    unittest.main()
