"""The shared producer tests run over the ZX81's producers, and its own cases (ADR 0013).

This file moves with the family. The shared tests keep the mechanism in fes and
take the producers to check from class attributes, which are the ZX81's here.
"""
import contextlib
import io
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

from boards.de25nano.producers import build_hdmi_pr_shell_package as shell
from boards.de25nano.producers import build_menu_package as menu, build_zx81_package as zx81_de25
from boards.de25nano.zx81 import firmware
from scripts import build_fes_zx81_oss as zx81, link_static_rbf as link, zx81_rom
from tests import test_de25_production_identity as identity_tests
from tests import test_de25_quartus_license as license_tests
from tests import test_de25_quartus_tools as tool_tests
from tests import test_fes_hip_lane as lane_tests
from tests import test_fes_package_only as package_tests
from tests import test_functional_identity as functional_tests
from tests.producer_fixture import EXECUTION

ROOT = Path(__file__).resolve().parents[1]


class Zx81LaneTests(lane_tests.ProducerLaneTests):
    producers = (zx81,)
    local_toolchains = {
        zx81: (zx81.SOCKET_TOOLCHAIN_LOCK, "build/toolchain/zx81-expansion", "toolchain-fes-zx81"),
    }
    toolchain_targets = {"fes.zx81": "toolchain-fes-zx81"}
    make_producers = (("build-fes-zx81", "scripts/build_fes_zx81_oss.py"),)

    def test_commands_and_records_use_hip_gpu_router(self):
        tools = {"yosys": Path("/yosys"), "nextpnr-mistral": Path("/nextpnr-mistral")}
        _, nextpnr = zx81.build_commands(ROOT, ROOT / zx81.OUTPUT_RELATIVE, "00112233445566778899aabbccddeeff", tools)
        self.assertEqual(nextpnr[nextpnr.index("--router") + 1], "gpu")
        record = json.loads(zx81.create_build_record(ROOT, "https://example.invalid/m.git", "a" * 40,
                                                     {"yosys": "x"}, execution=EXECUTION))
        self.assertEqual({name: record["parameters"][name] for name in ("router", "gpu_backend", "gpu_architectures")},
                         {"router": "gpu", "gpu_backend": "hip", "gpu_architectures": lane_tests.HIP_ARCHITECTURES})

    def test_socket_toolchain_has_its_own_lock_and_directory(self):
        made = subprocess.run(["make", "-n", "toolchain-fes-zx81"], cwd=ROOT, text=True, capture_output=True, check=False)
        self.assertEqual(made.returncode, 0, made.stderr)
        self.assertNotIn(f'FES_TOOLCHAIN_LOCKFILE="{ROOT}/toolchain.lock"', made.stdout)
        self.assertIn("build/toolchain/zx81-expansion", made.stdout)


class Zx81CudaLaneTests(lane_tests.CudaLaneConfigurationTests):
    producers = ("build_fes_zx81_oss",)


class Zx81PackageOnlyTests(package_tests.PackageOnlyTests):
    producers = ("zx81_oss",)

    def test_cli_rejects_the_legacy_option(self):
        with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit) as raised:
            zx81.main(["--legacy"])
        self.assertEqual(raised.exception.code, 2)


class Zx81ModuleRootIdentityTests(functional_tests.ModuleRootIdentityTests):
    producers = {zx81: ()}


class Zx81QuartusLicenseTests(license_tests.QuartusLicenseTests):
    producers = (zx81_de25,)


class Zx81QuartusToolLookupTests(tool_tests.QuartusToolLookupTests):
    producers = (zx81_de25,)


class Zx81ProductionIdentityTests(identity_tests.ProductionIdentityTests):
    producers = (zx81_de25,)
    core = 'cores/fes-zx81'

    def capture(self, producer):
        return producer.computer(ROOT).capture_standard_board()

    def test_relocated_common_helper_changes_identity(self):
        with tempfile.TemporaryDirectory() as temp:
            directory = Path(temp)
            root, captured = self.repository(zx81_de25, directory)
            original = self.record(zx81_de25, root, captured)
            self.assertIn(menu.RECIPE, identity_tests.verify_record_source_at_revision(root, original)['source_inputs'])
            helper = root / menu.RECIPE
            helper.write_bytes(helper.read_bytes() + b'\n# Changed authentication/timing helper.\n')
            self.commit(directory)
            changed = self.record(zx81_de25, root, captured)
            self.assertNotEqual(identity_tests.build_identity(original), identity_tests.build_identity(changed))


class Zx81PersonaTests(unittest.TestCase):
    def test_persona_roots_cover_the_files_its_staging_copies(self):
        roots = shell.persona_source_roots('zx81')
        for path in ('boards/de25nano/pc386/derive.py',
                     'boards/de25nano/producers/build_zx81_package.py',
                     'boards/de25nano/zx81/rtl/fes_zx81_min_core.v',
                     'boards/de25nano/zx81/rtl/fes_zx81_raw_capture.v',
                     'boards/de25nano/shared-rtl/fes_de25_raw_capture_dyn.v',
                     'boards/de25nano/shared-rtl/fes_de25_hps_window_capture.v',
                     'cores/fes-common/rtl/fes_hps_ddr_guard.v',
                     *(name.removeprefix('sources/misteross/') for name in firmware.INPUTS)):
            self.assertTrue(shell._under(path, roots), path)


class Zx81RomLinkTests(unittest.TestCase):
    def test_zx81_basic_rom_fills_1024x10_lanes(self) -> None:
        path = os.environ.get("FES_ZX81_ROM")
        if not path:
            self.skipTest("set FES_ZX81_ROM to the ZX81 edition 3 BASIC ROM")
        image = zx81_rom.load(Path(path))
        rom = link.zx81_basic_rom(image)
        self.assertEqual(rom[:8].hex(), "d3fd01ff7fc3cb03")
        with tempfile.TemporaryDirectory() as temporary:
            hex_path = Path(temporary) / "zx81.hex"
            hex_path.write_text(zx81_rom.hex_text(image))
            self.assertEqual(link.load_hex_bytes(hex_path), image)
            self.assertEqual(link.lane_from_hex(hex_path), rom[:1024])
        bels = link.zx81_basic_bels()
        self.assertEqual(len(bels), link.ZX81_BASIC_BLOCKS)
        self.assertEqual(
            bels,
            [f"MISTRAL_M10K.26.{index}.0" for index in (1, 2, 5, 6, 9, 10, 13, 14)],
        )
        machine = link.zx81_machine_rom_bels()
        self.assertEqual(machine, [f"MISTRAL_M10K.5.{index}.0" for index in range(73, 81)])
        self.assertEqual({bel.split(".")[1] for bel in machine}, {"5"})
        stored = link.encoded_rom_blocks(image, machine)
        self.assertEqual(len(stored), 8)
        self.assertEqual(link.decode_m10k_ram_word(stored[0][1][0]) & 0x3FF, 0x0D3)
        lines = ["s LAB.027.001:LUT_MASK.0 0"]
        for bel in bels:
            name = link.bel_to_bt_name(bel)
            lines.append(f"s {name}:TOP_CLK_SEL 1")
            lines.extend(f"s {name}:RAM.{index} 00.00000000" for index in range(256))
        blank = "\n".join(lines) + "\n"
        composed = link.overlay_zx81_basic_bt(blank, image)
        self.assertIn("s M10K.026.001:TOP_CLK_SEL 1", composed)
        self.assertIn("s LAB.027.001:LUT_MASK.0 0", composed)
        self.assertIn("s M10K.026.001:RAM.0 3f.c013f4d3", composed)
        restored = bytearray()
        for index, bel in enumerate(bels):
            block = link.unpack_1024x10(link.read_m10k_init_bt(composed, bel))
            self.assertEqual(block, rom[index * 1024 : (index + 1) * 1024])
            restored.extend(block)
        self.assertEqual(bytes(restored), rom)
        first = link.pack_1024x10(rom[:1024])
        self.assertEqual(first[0] & 0x3FF, 0x0D3)
        self.assertEqual((first[0] >> 10) & 0x3FF, 0x0FD)
        self.assertEqual(link.decode_m10k_ram_word(link.encode_m10k_ram_word(first[0])), first[0])
        with self.assertRaisesRegex(link.LinkError, "RAM muxes"):
            link.overlay_m10k_init_bt("s LAB.027.001:LUT_MASK.0 0\n", bels[0], first)


if __name__ == '__main__':
    unittest.main()
