"""The Spectrum family's own checks of its fes/core.toml rows (ADR 0013).

This file moves with the family. fes's tests check the registry, recipe and
P&R mechanisms on fixtures and on cores that stay in fes; what is true only of
the Spectrum is checked here, in fes's tree or in an assembled family tree.
"""
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import shutil
import sys
import tempfile
import subprocess
import tomllib
import unittest
import unittest.mock

from scripts import core_family, pnr_recipe
from boards.de25nano.producers import build_spectrum_package
from scripts.verilator_waivers import lint_config
from tests import (test_build_de25_machine_package, test_de25_async_inputs, test_de25_machine_constraints, test_de25_machine_findings,
                   test_de25nano_machines, test_pnr_recipes, test_source_closure)

ROOT = Path(__file__).resolve().parents[1]
FES = ROOT.parents[1]

FAMILY = "sources/misteross/cores/fes-spectrum/fes/core.toml"
LOCK_SHA256 = "adfc45aebd07d4dbae3591c4ff2c12b72886dfdb458f6727cd19f540d7be3e1d"
RECIPE_SHA256, ARGV_SHA256 = ("09c8a0e75e87113ac9cfd5a05071d62431ce8427b4d7b95c38897d5e95305c29",
                              "df1e8572d39b1baa8febcd96bee550765c2d5451b27baea60682e52a5d87f21d")
ARGV_MATRIX_SHA256 = "e3836e041f0ebefcf4eeff1c8969849321ce5f9ada1ed30e499cc2064febe060"


class SpectrumFamilyTest(unittest.TestCase):
    def registry(self):
        return tomllib.loads((FES / "config/core-recipes.toml").read_text())

    def test_rows_come_from_the_family_file(self):
        registry = self.registry()
        self.assertIn(FAMILY, registry["families"])
        self.assertFalse(any(row["core_id"] == "fes.spectrum" for row in registry["recipes"]))
        rows = [row for row in core_family.recipes(registry, FES) if row["core_id"] == "fes.spectrum"]
        self.assertEqual(sorted(row.get("board", "de10-nano") for row in rows), ["de10-nano", "de25-nano"])
        self.assertEqual(core_family.simulations(registry, FES)["spectrum"],
                         {"full": ("sim-fes-spectrum",), "smoke": ("sim-fes-spectrum-smoke",)})
        self.assertIn("boards/de25nano/spectrum/hdmi_pr_persona/persona_spectrum.py",
                      core_family.hdmi_pr_personas(registry, FES))

    def test_review_tables_come_from_the_family_file(self):
        from boards.de25nano.scanout import async_inputs, machine_findings
        self.assertNotIn("fes.spectrum", machine_findings.TABLES)
        self.assertEqual(machine_findings.table_path("fes.spectrum"), "boards/de25nano/spectrum/signoff_bases.py")
        self.assertEqual(async_inputs._family_selection("fes.spectrum"),
                         ("computer", "boards/de25nano/producers/build_spectrum_package.py"))

    def test_recipes_name_the_family_producers_and_lock(self):
        rows = {row.get("board", "de10-nano"): row for row in core_family.recipes(self.registry(), FES)
                if row["core_id"] == "fes.spectrum"}
        de10 = rows["de10-nano"]
        self.assertEqual((de10["producer_script"], de10["producer_module"]),
                         ("scripts/build_fes_spectrum_oss.py", "scripts.build_fes_spectrum_oss"))
        self.assertEqual(de10["lock_path"], "cores/fes-spectrum/toolchain.lock")
        self.assertEqual(de10["selection_filename"], "fes-spectrum.package-selection.toml")
        self.assertEqual(de10["authenticate"], "_authenticate_spectrum_tools")
        self.assertEqual((de10["package_dir_env"], de10["package_selection_env"]),
                         ("FES_SPECTRUM_PACKAGE_DIR", "FES_SPECTRUM_PACKAGE_SELECTION"))
        self.assertEqual((de10["gpu_router"], de10["hip_architectures"]), ("HIP", "gfx1100;gfx1201"))
        self.assertEqual(de10["quartus_role"], "no oracle required")
        de25 = rows["de25-nano"]
        self.assertEqual(de25["producer_module"], "boards.de25nano.producers.build_spectrum_package")
        self.assertEqual(de25["toolchain"], "quartus")

    def test_pnr_recipe_lock_and_argv_goldens(self):
        registry = self.registry()
        entry = next(row for row in core_family.recipes(registry, FES)
                     if row["core_id"] == "fes.spectrum" and row.get("toolchain", "oss") == "oss")
        test_pnr_recipes.check_lock(self, entry, LOCK_SHA256)
        test_pnr_recipes.check_goldens(self, "fes.spectrum", RECIPE_SHA256, ARGV_SHA256, ARGV_MATRIX_SHA256)
        self.assertEqual(pnr_recipe.recipe_for("fes.spectrum")["backend"], "HIP")

    def test_signoff_table_reviews_the_min_scanout_frame_status_rows(self):
        test_de25_machine_findings.check_min_scanout_frame_status(
            self, "fes.spectrum", "spectrum/spectrum-clocks.sdc")


class SpectrumAsyncInputTest(unittest.TestCase):
    setUp = test_de25_async_inputs.AsyncInputBindingTests.setUp

    def test_binds_to_the_spectrum_computer_recipe(self):
        record = json.dumps({'format': 1, 'recipe':
            'boards/de25nano/producers/build_spectrum_package.py', 'revision': 'a' * 40,
            'parameters': {'core_id': 'fes.spectrum'}}).encode()
        identity = hashlib.sha256(record).hexdigest()[:32]
        (self.root / 'build-inputs.json').write_bytes(record)
        (self.hps / 'inputs.json').write_text(json.dumps({
            'fes_revision': 'a' * 40, 'computer': {'build_id': identity}}))

        result = test_de25_async_inputs.async_inputs.bindings(self.fit)

        self.assertEqual(result['build_record_sha256'], hashlib.sha256(record).hexdigest())


BOARD = ROOT / "boards/de25nano"
_board_spec = importlib.util.spec_from_file_location("de25_spectrum_family_board", BOARD / "machine/board.py")
board = importlib.util.module_from_spec(_board_spec)
_board_spec.loader.exec_module(board)
SpectrumDerivations = test_de25nano_machines.suite("de25_spectrum_build_tests", "spectrum")


class SpectrumMachineTest(unittest.TestCase):
    """The Spectrum's DE25 machine against the shared DE25 machine rules."""

    @unittest.skipUnless(shutil.which("tclsh"), "Tcl required")
    def test_sdc_gp_endpoint_patterns_are_literal(self):
        test_de25_machine_constraints.check_sdc(self, BOARD / "spectrum/spectrum-clocks.sdc")

    def test_uses_the_window_and_no_response_fifo_storage(self):
        source = (BOARD / "spectrum/build.py").read_text()
        self.assertIn("\nWINDOW = True\n", source)
        self.assertNotIn("RESPONSE_FIFO_STORAGE", source)
        self.assertTrue(board.has_window(board.load(BOARD / "spectrum/build.py", "de25_spectrum_window"), "48"))

    def test_transport_slice_matches_the_shared_slice(self):
        lanes = {}
        for name, path in (("spectrum", "spectrum/derive.py"), ("shared", "machine/transport.py")):
            spec = importlib.util.spec_from_file_location(f"de25_{name}_transport", BOARD / path)
            lanes[name] = importlib.util.module_from_spec(spec)
            spec.loader.exec_module(lanes[name])
        source = (BOARD / "zx81-hps/fes_de25_computer.v").read_bytes()
        self.assertEqual(lanes["spectrum"].transport(source), lanes["shared"].transport(source))

    @unittest.skipUnless(test_de25nano_machines.TOOLS, "requires Verilator and C++")
    def test_models_on_the_standard_shell(self):
        test_de25nano_machines.MachineSimulationTests.simulate(self, "spectrum", 1800)


class SpectrumSourceClosureTest(unittest.TestCase):
    def test_closure_lives_beside_the_family(self):
        self.assertNotIn("build_fes_spectrum_oss", json.loads((ROOT / "scripts/source_closures.json").read_text()))
        self.assertIn("build_fes_spectrum_oss", json.loads((ROOT / "cores/fes-spectrum/source_closures.json").read_text()))

    def test_session_display_closure_excludes_the_menu_producer(self):
        test_source_closure.check_session_display_closure(
            self, test_source_closure.load_manifest(), "build_fes_spectrum_oss")


class SpectrumToolchainTest(unittest.TestCase):
    def test_make_target_selects_the_family_lock(self):
        result = subprocess.run(["make", "-n", "toolchain-fes-spectrum"], cwd=ROOT, text=True,
                                capture_output=True, check=False)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn(str(ROOT / "cores/fes-spectrum/toolchain.lock"), result.stdout)

    def test_cuda_lane_uses_the_shared_configuration(self):
        from scripts import build_fes_spectrum_oss, fes_build_common
        with unittest.mock.patch.dict(os.environ, {}, clear=False):
            os.environ.pop("FES_TOOLCHAIN_CUDA_ARCHITECTURES", None)
            self.assertEqual(build_fes_spectrum_oss.gpu_choice("CUDA"),
                             ("cuda", "unused", fes_build_common.FES_CUDA_TOOLCHAIN_CONFIGURATION))


SPECTRUM_MEDIA = {
    "fes.media.spectrum-tape", "fes.media.spectrum-disk", "fes.media.spectrum-disk-plus3",
    "fes.media.spectrum-disk-trdos", "fes.media.spectrum-snapshot", "fes.media.spectrum-snapshot-128",
    "fes.media.spectrum-snapshot-plus3", "fes.persistence.words", "fes.machine.model",
}
# A disk controller, declared beside its disk unit, the snapshot classes the
# cassette unit runs, and the native capture are optional.
SPECTRUM_OPTIONAL = {
    "fes.media.spectrum-disk-plus3", "fes.media.spectrum-disk-trdos", "fes.media.spectrum-snapshot",
    "fes.media.spectrum-snapshot-128", "fes.media.spectrum-snapshot-plus3", "fes.capture.de25-native",
}


class SpectrumPackageTest(test_build_de25_machine_package.MachineProducerFixture):
    PRODUCERS = (build_spectrum_package,)

    def test_record_binds_model_memory_clock_and_firmware(self):
        test_build_de25_machine_package.check_record(
            self, build_spectrum_package, "spectrum", 163840, "fes.spectrum", "spectrum-firmware",
            guest_memory="hps-window", machine_clock_hz=52222222)
        changed = dict(self.captured[build_spectrum_package])
        changed["sources/misteross/cores/fes-spectrum/rtl/spectrum_ula.sv"] = b"changed"
        with self.assertRaisesRegex(test_build_de25_machine_package.shared.BuildError, "differs from canonical closure"):
            build_spectrum_package.create_build_record(self.root, test_build_de25_machine_package.REPOSITORY,
                                                       self.revision, self.tools, self.execution, changed)

    def test_manifest_is_the_runtime_contract(self):
        manifest = test_build_de25_machine_package.check_manifest(
            self, build_spectrum_package, "spectrum", 163840, "fes.spectrum", "spectrum-firmware",
            SPECTRUM_MEDIA | test_build_de25_machine_package.WINDOW_INTERFACES, SPECTRUM_OPTIONAL, 1)
        versions = {i["id"]: (i["major"], i["minor"]) for i in manifest["interfaces"]}
        self.assertEqual(versions["fes.media.spectrum-tape"], (2, 0))
        self.assertNotIn("source", manifest)

    def test_audio_is_mono(self):
        test_build_de25_machine_package.check_mono_audio(self, build_spectrum_package, "spectrum")


class SpectrumQuartusVendorTest(unittest.TestCase):
    def test_de25_build_and_producer_declare_the_vendor_archive(self):
        from scripts import quartus_jobs
        for relative in ("boards/de25nano/spectrum/build.py", "boards/de25nano/producers/build_spectrum_package.py"):
            with self.subTest(path=relative):
                self.assertIsNotNone(quartus_jobs._VENDOR_DECL.search((ROOT / relative).read_text(encoding="utf-8")))
                self.assertEqual(quartus_jobs.resolve_vendor_need(None, ["python3", relative]), "de25")


class SpectrumHdmiPersonaTest(unittest.TestCase):
    """The Spectrum's HDMI+PR shell persona, which the shell finds through the family file."""

    @classmethod
    def setUpClass(cls):
        from boards.de25nano.producers import build_hdmi_pr_shell_package
        cls.producer = build_hdmi_pr_shell_package

    def test_persona_is_registered_from_the_family(self):
        producer = self.producer
        self.assertEqual(producer.selected_personas("spectrum,idle"), ("idle", "spectrum"))
        self.assertEqual((producer.PERSONAS["spectrum"]["hardware_id"], producer.PERSONAS["spectrum"]["revision"]),
                         (0xC0030006, "persona_spectrum_b2"))

    def test_build_record_captures_the_persona_closure(self):
        identities = {k: "Version 26.3.0 Build 114 10/14/2026 SC Pro Edition sha256:" + "b" * 64
                      for k in ("quartus", "qsys", "ipgenerate", "pfg")}
        revision = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=ROOT, text=True).strip()
        record = self.producer.create_build_record(ROOT, "https://github.com/fes-system/fes.git", revision, identities,
                                                   {"version": 2, "toolchain": "quartus"}, personas=("idle", "spectrum"))
        closure = set(json.loads(record)["source_inputs"])
        for path in ("boards/de25nano/spectrum/hdmi_pr_persona/spectrum_pr_tape_store.v",
                     "boards/de25nano/spectrum/hdmi_pr_persona/persona_spectrum_wrapper.v",
                     "boards/de25nano/spectrum/hdmi_pr_persona/persona_spectrum.py",
                     "boards/de25nano/spectrum/derive.py",
                     "boards/de25nano/spectrum/fes_spectrum_firmware_rom.v",
                     "cores/fes-spectrum/rtl/spectrum_machine.sv",
                     "cores/fes-spectrum/rtl/spectrum_ula.sv"):
            self.assertIn(path, closure)

    def test_persona_roots_carry_the_window_guard(self):
        from boards.de25nano.producers import hdmi_pr_shell_personas
        self.assertIn("boards/de25nano/pc386/derive.py", hdmi_pr_shell_personas.persona_module("spectrum").source_roots())

    def test_persona_rtl_passes_verilator_lint(self):
        if shutil.which("verilator") is None:
            self.skipTest("verilator unavailable")
        with self.subTest(file="spectrum_pr_tape_store.v"):
            res = subprocess.run(
                ["verilator", *lint_config(), "--lint-only", "-Wall", "-Wno-DECLFILENAME",
                 str(BOARD / "spectrum/hdmi_pr_persona/spectrum_pr_tape_store.v")],
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)

        with self.subTest(file='persona_spectrum_wrapper.v'):
            explore = self.producer._load_explore(ROOT)
            with tempfile.TemporaryDirectory() as temp:
                stage_root = Path(temp)
                explore.stage_spectrum_sources(stage_root, stage_root / 'out')
                spec_dir = stage_root / 'fes_spectrum'
                res = subprocess.run(
                    [
                        'verilator', *lint_config(), '--lint-only', '-Wall', '-Wno-DECLFILENAME',
                        '-Wno-PINCONNECTEMPTY', '-Wno-UNUSEDSIGNAL', '-Wno-UNUSEDPARAM',
                        '-Wno-WIDTHTRUNC', '-Wno-WIDTHEXPAND', '-Wno-BLKSEQ', '-Wno-SYNCASYNCNET',
                        f'-I{spec_dir}',
                        '-DQUARTUS=1',
                        '-DFES_HPS_DDR_GUARD_RESET=1',
                        '--top-module', 'hdmi_pr_realcore_slot_spectrum',
                        *(str(spec_dir / name) for name in (
                            'fes_z80_alu.sv', 'fes_z80_engine.sv', 'fes_z80_bus.sv', 'fes_z80_nmos.sv',
                            'spectrum_contention.sv', 'spectrum_ula.sv', 'spectrum_beta.sv',
                            'spectrum_fdd.sv', 'spectrum_upd765.sv', 'spectrum_machine.sv',
                            'fes_pr_computer_mailbox.v', 'fes_pr_firmware_upload.v',
                            'fes_spectrum_firmware_rom.v', 'spectrum_pr_tape_store.v',
                            'spectrum_ram.v', 'spectrum_tape.v', 'spectrum_snapshot.v',
                            'spectrum_keyboard.v', 'spectrum_audio.v',
                            'fes_de25_raw_capture.v', 'fes_hps_ddr_guard.v',
                            'fes_de25_hps_window_capture.v',
                            'zonx_ay.v', 'persona_spectrum_wrapper.v',
                        )),
                    ],
                    capture_output=True, text=True, check=False,
                )
                self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)


    def test_firmware_video_and_tape_sim(self):
        if shutil.which('verilator') is None:
            self.skipTest('verilator unavailable')
        explore = self.producer._load_explore(ROOT)
        spec_tb = r'''
#include "Vhdmi_pr_realcore_slot_spectrum.h"
#include "Vhdmi_pr_realcore_slot_spectrum___024root.h"
#include "verilated.h"
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <fstream>
#include <iterator>
#include <string>
#include <vector>

[[noreturn]] static void fail(const char* msg, uint64_t tick) {
    std::fprintf(stderr, "FAIL[spectrum] tick=%llu: %s\n", static_cast<unsigned long long>(tick), msg);
    std::exit(1);
}

static uint32_t crc32(const std::vector<uint8_t>& bytes) {
    uint32_t c = 0xffffffffu;
    for (uint8_t b : bytes) {
        c ^= b;
        for (int i = 0; i < 8; ++i) c = (c & 1u) ? (c >> 1) ^ 0xedb88320u : (c >> 1);
    }
    return c ^ 0xffffffffu;
}

static std::vector<uint8_t> read_bin(const char* path) {
    std::ifstream in(path, std::ios::binary);
    return {std::istreambuf_iterator<char>(in), {}};
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    if (argc != 3) return 2;
    const auto firmware = read_bin(argv[1]);
    const auto tape = read_bin(argv[2]);
    if (firmware.size() != 16384 || tape.size() <= 16) fail("missing diagnostic inputs", 0);

    auto* top = new Vhdmi_pr_realcore_slot_spectrum;
    auto& root = *top->rootp;
    top->clk = 0;
    top->reset = 1;
    top->pr_req = 0;
    top->pr_address = 0;
    top->gpo = 0;
    top->win_grant_valid = 0;
    top->win_waitrequest = 0;
    top->win_grant_valid = 1;
    top->win_waitrequest = 0;
    top->win_readdata = {};
    top->win_readdatavalid = 0;
    top->win_writeresponsevalid = 0;
    top->eval();

    uint64_t next_sys = 0, next_pix = 0, tick = 0;
    uint32_t cap_writes = 0;
    uint32_t wburst_rem = 0, wburst_addr = 0;
    bool cap_magic_seen = false;
    std::vector<uint8_t> ddr(16u * 1024u * 1024u, 0u);
    auto step_tick = [&]() {
        next_sys += 5000;
        if (!top->clk) {
            top->win_writeresponsevalid = 0;
            if (top->win_write) {
                const uint32_t bc = top->win_burstcount ? top->win_burstcount : 1u;
                const uint32_t addr = (wburst_rem == 0) ? (top->win_address & ~0xfu) : wburst_addr;
                if (addr + 16u > ddr.size()) fail("capture write out of 16 MiB range", tick);
                ++cap_writes;
                for (int w = 0; w < 4; ++w) {
                    const uint32_t val = top->win_writedata[w];
                    for (int b = 0; b < 4; ++b) {
                        if ((top->win_byteenable >> (w * 4 + b)) & 1u)
                            ddr[addr + w * 4 + b] = static_cast<uint8_t>((val >> (b * 8)) & 0xffu);
                    }
                }
                if (wburst_rem == 0) wburst_rem = bc - 1u; else --wburst_rem;
                wburst_addr = addr + 16u;
                if (wburst_rem == 0) top->win_writeresponsevalid = 1;
                for (uint32_t slot = 0; slot < 3u; ++slot) {
                    const uint32_t tr = 0x00a00000u + slot * 0x00200000u + 0x00200000u - 64u + 44u;
                    const uint32_t magic = uint32_t(ddr[tr]) | (uint32_t(ddr[tr + 1]) << 8) |
                                           (uint32_t(ddr[tr + 2]) << 16) | (uint32_t(ddr[tr + 3]) << 24);
                    if (magic == 0x31495646u) cap_magic_seen = true;
                }
            }
        }
        top->clk = !top->clk;
        top->eval();
        ++tick;
    };
    auto step_sys = [&](uint64_t cycles) {
        for (uint64_t i = 0; i < cycles;) {
            step_tick();
            if (top->clk && next_sys <= next_pix + 5000) {
                // count only rising clk edges cleanly below
            }
            if (top->clk) {
                // Only advance when clk actually rose on this step_tick:
                // checked by caller via clk==1 and even transition count
                ++i;
            }
        }
    };
    (void)step_sys;
    auto run_sys_cycles = [&](uint64_t cycles) {
        int prev = top->clk;
        for (uint64_t i = 0; i < cycles;) {
            step_tick();
            if (top->clk && !prev) ++i;
            prev = top->clk;
        }
    };

    // Simulate dirty Agilex 5 PR flip-flop power-up state before slot reset.
    root.hdmi_pr_realcore_slot_spectrum__DOT__firmware__DOT__state = 2u;
    root.hdmi_pr_realcore_slot_spectrum__DOT__firmware__DOT__armed = 1u;
    root.hdmi_pr_realcore_slot_spectrum__DOT__firmware__DOT__begin_next = 2u;
    root.hdmi_pr_realcore_slot_spectrum__DOT__firmware__DOT__received = 0x1234u;
    root.hdmi_pr_realcore_slot_spectrum__DOT__firmware__DOT__acknowledged = 1u;
    root.hdmi_pr_realcore_slot_spectrum__DOT__firmware__DOT__forwarded = 1u;
    root.hdmi_pr_realcore_slot_spectrum__DOT__unit0_state = 3u;
    root.hdmi_pr_realcore_slot_spectrum__DOT__gp_mailbox__DOT__begin_next = 2u;
    root.hdmi_pr_realcore_slot_spectrum__DOT__gp_mailbox__DOT__active = 1u;
    root.hdmi_pr_realcore_slot_spectrum__DOT__gp_mailbox__DOT__acknowledged_toggle = 1u;
    root.hdmi_pr_realcore_slot_spectrum__DOT__gp_mailbox__DOT__response_error = 1u;
    root.hdmi_pr_realcore_slot_spectrum__DOT__gp_mailbox__DOT__response_data = 0x0003u;
    top->gpo = 0x82000000u;
    run_sys_cycles(24);
    top->gpo = 0;
    top->reset = 0;
    run_sys_cycles(16);

    // 1. Check PR slot register ID 0xc0030006.
    top->pr_address = 0;
    top->pr_req = 1;
    bool got_id = false;
    for (int i = 0; i < 16; ++i) {
        run_sys_cycles(1);
        if (top->pr_rsp_valid) {
            if (top->pr_rsp_data != 0xc0030006u) fail("PR ID mismatch", tick);
            got_id = true;
            break;
        }
    }
    top->pr_req = 0;
    if (!got_id) fail("PR ID response missing", tick);

    // 2. GP exchange helper.
    bool toggle = false;
    auto gp = [&](uint32_t op, uint32_t idx, uint32_t arg, bool expect_err = false, uint32_t err_code = 0) -> uint16_t {
        toggle = !toggle;
        top->gpo = (toggle ? 0x80000000u : 0u) | (op << 24) | (idx << 16) | (arg & 0xffffu);
        for (int i = 0; i < 8192; ++i) {
            run_sys_cycles(1);
            const uint32_t w = top->gpi;
            if ((w >> 24) == 0xf5 && (((w >> 23) & 1u) == static_cast<uint32_t>(toggle))) {
                const bool is_err = (w & 0x400000u) != 0;
                if (expect_err) {
                    if (!is_err || (w & 0xffffu) != err_code) fail("expected GP error missing or mismatched", tick);
                    return static_cast<uint16_t>(w);
                }
                if (is_err) {
                    std::fprintf(stderr, "GP op=%u idx=%u err=%u\n", op, idx, w & 0xffffu);
                    fail("GP command rejected", tick);
                }
                return static_cast<uint16_t>(w);
            }
        }
        fail("GP exchange timed out", tick);
    };

    if (gp(1, 0, 0) != 0x4546) fail("identity magic mismatch", tick);
    if (gp(1, 4, 0) != 4) fail("ABI tag mismatch", tick);
    if (gp(1, 7, 0) != 0x302fu) fail("capabilities mismatch (expected 0x302f)", tick);
    if (gp(1, 8, 0) != 0x0000u || gp(1, 14, 0) != 0x03c0u || gp(1, 15, 0) != 0x0600u)
        fail("build_id words mismatch", tick);

    // 3. Execution release refused before firmware upload.
    gp(2, 0, 1, true, 4);

    // 4. Firmware upload (16 KiB) + commit + release.
    if (gp(29, 0, 0) != 16384u) fail("firmware bytes low mismatch", tick);
    if (gp(29, 2, 0) != 0u) fail("firmware initial state not empty", tick);
    if (gp(29, 3, 0) != 0u || gp(29, 4, 0) != 0u) fail("firmware received not reset", tick);
    const uint32_t fw_crc = crc32(firmware);
    gp(30, 0, firmware.size() & 0xffffu);
    gp(30, 1, firmware.size() >> 16);
    gp(30, 2, fw_crc & 0xffffu);
    gp(30, 3, fw_crc >> 16);
    for (size_t i = 0; i < firmware.size(); i += 2) {
        const uint16_t word = static_cast<uint16_t>(firmware[i]) |
            (static_cast<uint16_t>(firmware[i + 1]) << 8);
        gp(31, static_cast<uint32_t>((i / 2) & 0xffu), word);
    }
    gp(32, 0, 0);
    if (gp(29, 2, 0) != 2u) fail("firmware state not ready after commit", tick);
    gp(2, 0, 1);

    // 5. Upload PZX tape into BRAM unit 0 (using unaligned 7 + tail chunks).
    const uint32_t tape_crc = crc32(tape);
    gp(6, 0, tape.size() & 0xffffu);
    gp(6, 1, tape.size() >> 16);
    gp(6, 2, tape_crc & 0xffffu);
    gp(6, 3, tape_crc >> 16);
    for (size_t offset = 0, len = 7; offset < tape.size();
         offset += len, len = std::min<size_t>(512, tape.size() - offset)) {
        gp(7, 0, offset & 0xffffu);
        gp(7, 1, offset >> 16);
        gp(7, 2, len);
        for (size_t i = 0; i < len; i += 2) {
            const uint16_t lo = tape[offset + i];
            const uint16_t hi = (i + 1 < len) ? tape[offset + i + 1] : 0u;
            gp(8, static_cast<uint32_t>(i / 2), lo | (hi << 8));
        }
    }
    gp(9, 0, 0);
    if (gp(5, 5, 0) != 3u) fail("tape state did not reach ready", tick);

    // 6. Wait for FVI1 raw capture writes and turbo tape decode into $8100..$8103.
    const uint8_t expected[4] = {0xa5, 0x3c, 0x81, 0x7e};
    auto ram = [&](unsigned off) {
        return root.hdmi_pr_realcore_slot_spectrum__DOT__machine__DOT__ram__DOT__bank__BRA__1__KET____DOT__mem[off];
    };
    bool tape_decoded = false;
    for (uint64_t step_n = 0; step_n < 120000000ull; ++step_n) {
        run_sys_cycles(10000ull);
        if (ram(0x100) == expected[0] && ram(0x101) == expected[1] &&
            ram(0x102) == expected[2] && ram(0x103) == expected[3]) {
            tape_decoded = true;
            if (cap_magic_seen && cap_writes > 0) break;
        }
        if (step_n * 10000ull >= 55000000ull) fail("timed out waiting for Spectrum capture + PZX tape load", tick);
    }
    if (!cap_magic_seen || cap_writes == 0 || !tape_decoded)
        fail("Spectrum PR capture checks incomplete", tick);

    std::printf("PASS spectrum_pr_slot cap_writes=%u FVI1=1 tape_decoded=1\n", cap_writes);
    delete top;
    return 0;
}
'''
        with tempfile.TemporaryDirectory() as temp:
            work = Path(temp)
            explore.stage_spectrum_sources(work, work / 'out')
            spec_dir = work / 'fes_spectrum'
            diag_dir = work / 'diag'
            subprocess.run(
                [sys.executable, str(ROOT / 'cores/fes-spectrum/diagnostic/firmware.py'),
                 '--output-dir', str(diag_dir)],
                check=True,
            )
            tb_path = work / 'spec_tb.cpp'
            tb_path.write_text(spec_tb, encoding='utf-8')
            subprocess.run(
                [
                    'verilator', *lint_config(), '--cc', '--exe', '--build', '-O2', '-Wall', '-Wno-DECLFILENAME',
                    '-Wno-PINCONNECTEMPTY', '-Wno-UNUSEDSIGNAL', '-Wno-UNUSEDPARAM',
                    '-Wno-WIDTHTRUNC', '-Wno-WIDTHEXPAND', '-Wno-BLKSEQ', '-Wno-SYNCASYNCNET',
                    f'-I{spec_dir}',
                    '-DFES_HPS_DDR_GUARD_RESET=1',
                    '--top-module', 'hdmi_pr_realcore_slot_spectrum',
                    '--Mdir', str(work / 'obj-spectrum'),
                    *(str(spec_dir / name) for name in (
                        'fes_z80_alu.sv', 'fes_z80_engine.sv', 'fes_z80_bus.sv', 'fes_z80_nmos.sv',
                        'spectrum_contention.sv', 'spectrum_ula.sv', 'spectrum_beta.sv',
                        'spectrum_fdd.sv', 'spectrum_upd765.sv', 'spectrum_machine.sv',
                        'fes_pr_computer_mailbox.v', 'fes_pr_firmware_upload.v',
                        'fes_spectrum_firmware_rom.v', 'spectrum_pr_tape_store.v',
                        'spectrum_ram.v', 'spectrum_tape.v', 'spectrum_snapshot.v',
                        'spectrum_keyboard.v', 'spectrum_audio.v',
                        'fes_de25_raw_capture.v', 'fes_hps_ddr_guard.v',
                        'fes_de25_hps_window_capture.v',
                        'zonx_ay.v', 'persona_spectrum_wrapper.v',
                    )),
                    str(tb_path),
                ],
                check=True, capture_output=True, text=True,
            )
            res = subprocess.run(
                [str(work / 'obj-spectrum' / 'Vhdmi_pr_realcore_slot_spectrum'),
                 str(diag_dir / 'firmware.rom'), str(diag_dir / 'tape.pzx')],
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)
            self.assertIn('PASS spectrum_pr_slot', res.stdout)


if __name__ == "__main__":
    unittest.main()
