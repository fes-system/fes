"""The PC family's DE25 HDMI+PR shell personas: the PC/XT, the 286 and the 486SX.

This file moves with the family. fes's tests/test_de25_hdmi_pr_shell_producer.py
checks the shell, and every registered persona's common contract.
"""
from __future__ import annotations

import importlib.util
import json
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest

MISTEROSS = Path(__file__).resolve().parents[1]
if str(MISTEROSS) not in sys.path:
    sys.path.insert(0, str(MISTEROSS))

from boards.de25nano.producers import build_hdmi_pr_shell_package as producer  # noqa: E402
from scripts.verilator_waivers import lint_config  # noqa: E402


def load_mod(rel: str, name: str):
    spec = importlib.util.spec_from_file_location(name, MISTEROSS / rel)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class PcPersonaTests(unittest.TestCase):
    def test_personas_keep_their_order_and_toolchain_need(self):
        self.assertEqual(producer.selected_personas('pc286,pcxt,486sx,idle'), ('idle', '486sx', 'pcxt', 'pc286'))
        self.assertLessEqual({'486sx', 'pc286'}, producer.TOOLCHAIN_CACHE_PERSONAS)
        self.assertNotIn('pcxt', producer.TOOLCHAIN_CACHE_PERSONAS)

    def test_build_record_binds_the_machines_sources(self):
        identities = {k: 'Version 26.3.0 Build 114 10/14/2026 SC Pro Edition sha256:' + 'b' * 64
                      for k in ('quartus', 'qsys', 'ipgenerate', 'pfg')}
        rev = subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=MISTEROSS, text=True).strip()
        record = producer.create_build_record(MISTEROSS, 'https://github.com/fes-system/fes.git', rev, identities,
                                              {'version': 2, 'toolchain': 'quartus'})
        closure = set(json.loads(record)['source_inputs'])
        from boards.de25nano.pc386 import build as pc386_build
        from scripts import pc386_quartus
        for src in pc386_quartus.MACHINE_SOURCES:
            self.assertIn(src, closure)
        for src in pc386_build.SOURCES:
            rel = src[len('sources/misteross/'):] if src.startswith('sources/misteross/') else src
            self.assertIn(rel, closure)
        for required in (
            'cores/fes-common/rtl/i386/fes_i386_cpu.sv',
            'cores/fes-pc386/toolchain.lock',
            'scripts/build_pc386_firmware.py',
            'boards/de25nano/pcxt/hdmi_pr_persona/pcxt_pr_window_memory.v',
            'boards/de25nano/pcxt/hdmi_pr_persona/persona_pcxt_wrapper.v',
            'boards/de25nano/pcxt/derive.py',
            'boards/de25nano/shared-rtl/fes_pcxt_firmware.v',
            'cores/fes-pcxt/rtl/pcxt_machine.sv',
            'cores/fes-pcxt/vendor/mcl86/i8088.sv',
            'cores/fes-common/generated/fes_pcxt_isa.vh',
            'boards/de25nano/pc286/hdmi_pr_persona/persona_pc286_wrapper.v',
            'boards/de25nano/pc286/hdmi_pr_persona/persona_pc286.py',
            'cores/fes-pc286/rtl/pc286_system.sv',
            'cores/fes-pc286/firmware.lock',
            'cores/fes-pc286/firmware/fes_at286/vga.lock',
            'cores/fes-pc386/firmware/fes_at/vga.asm',
            'cores/fes-pc386/firmware/fes_at/COPYING',
            'scripts/test_fes_i386_test386.py',
            'scripts/pc286_pipeline.py',
        ):
            self.assertIn(required, closure)

    def need_verilator(self):
        if shutil.which('verilator') is None:
            self.skipTest('verilator unavailable')

    def test_pcxt_wrapper_passes_verilator_lint(self):
        self.need_verilator()
        explore = producer._load_explore(MISTEROSS)
        with tempfile.TemporaryDirectory() as temp:
            stage_root = Path(temp)
            qsf = explore.stage_pcxt_sources(stage_root, stage_root / 'out')
            pcxt_dir = stage_root / 'fes_pcxt'
            rtl_files = [
                str(pcxt_dir / line.split('fes_pcxt/', 1)[1])
                for line in qsf.splitlines()
                if 'fes_pcxt/' in line and line.endswith(('.sv', '.v'))
            ]
            res = subprocess.run(
                [
                    'verilator', *lint_config(), '--lint-only', '-Wall',
                    *(f'-Wno-{w}' for w in (
                        'UNUSEDSIGNAL', 'UNUSEDPARAM', 'UNOPTFLAT', 'CASEINCOMPLETE',
                        'CASEOVERLAP', 'WIDTHTRUNC', 'WIDTHEXPAND', 'SYNCASYNCNET',
                        'PINCONNECTEMPTY', 'DECLFILENAME', 'IMPLICITSTATIC', 'VARHIDDEN',
                        'CASEX', 'BLKSEQ', 'BLKANDNBLK', 'MULTITOP', 'IMPLICIT',
                        'PINMISSING', 'WIDTH', 'UNDRIVEN', 'LATCH', 'MULTIDRIVEN',
                        'COMBDLY', 'INITIALDLY', 'SELRANGE', 'TIMESCALEMOD',
                        'UNUSEDGENVAR', 'GENUNNAMED', 'ASCRANGE', 'LITENDIAN',
                        'PROCASSWIRE',
                    )),
                    f'-I{pcxt_dir}',
                    '-DQUARTUS=1',
                    '-DFES_HPS_DDR_GUARD_RESET=1',
                    '--top-module', 'hdmi_pr_realcore_slot_pcxt',
                    *rtl_files,
                ],
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)

    def test_pc286_wrapper_passes_verilator_lint(self):
        self.need_verilator()
        with tempfile.TemporaryDirectory() as temp:
            pc286_dir, rtl_files, include_flags = self._prepare_pc286_behavioral(Path(temp))
            res = subprocess.run(
                [
                    'verilator', *lint_config(), '--lint-only', '-Wall',
                    '-Wno-DECLFILENAME', '-Wno-PINCONNECTEMPTY', '-Wno-UNUSEDSIGNAL',
                    '-Wno-UNUSEDPARAM', '-Wno-WIDTHTRUNC', '-Wno-WIDTHEXPAND',
                    '-Wno-BLKSEQ', '-Wno-CASEINCOMPLETE', '-Wno-SYNCASYNCNET',
                    str(MISTEROSS / 'cores/fes-pc386/sim/pc386.vlt'),
                    str(MISTEROSS / 'cores/fes-pc286/sim/pc286.vlt'),
                    *include_flags,
                    f'-I{pc286_dir}',
                    '-DQUARTUS=1',
                    '--top-module', 'hdmi_pr_realcore_slot_pc286',
                    *rtl_files,
                ],
                cwd=pc286_dir,
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)

    def test_pcxt_pr_slot_functional_sim(self):
        if shutil.which('verilator') is None:
            self.skipTest('verilator unavailable')
        res = subprocess.run(
            [sys.executable, str(MISTEROSS / 'tests/sim_pcxt_pr.py')],
            capture_output=True, text=True, check=False,
        )
        self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)
        self.assertIn('PASS[pcxt-pr]:', res.stdout)

    @staticmethod
    def _prepare_pc286_behavioral(work: Path):
        from scripts import pc286_diagnostic as diag

        p286 = load_mod('boards/de25nano/pc286/hdmi_pr_persona/persona_pc286.py', 'test_persona_pc286')
        derive = load_mod('boards/de25nano/pc386/derive.py', 'test_pc386_derive')

        stage_dir = work / 'fes_pc286'
        stage_dir.mkdir(parents=True, exist_ok=True)
        rom_hex = stage_dir / 'pc286-rom.hex'
        # At the reset vector enter protected mode and publish the resulting MSW
        # through DS's preserved real-mode cache. ROM lines are little endian.
        reset = bytes.fromhex('b8 01 00 0f 01 f0 0f 01 e0 a3 00 05 f4').ljust(16, b'\0')
        rom_hex.write_text(('0' * 32 + '\n') * 6143 + reset[::-1].hex() + '\n', encoding='utf-8')

        storage_derived, _ = derive.retarget_storage(
            (MISTEROSS / 'cores/fes-common/rtl/fes_computer_storage.v').read_bytes()
        )
        ata_derived, _ = derive.retarget_ata((MISTEROSS / 'cores/fes-pc386/rtl/pc386_ata.sv').read_bytes())
        rtc_derived, _ = derive.retarget_rtc((MISTEROSS / 'cores/fes-pc386/rtl/pc386_rtc.sv').read_bytes())
        vga_derived, _ = derive.retarget_vga(
            (MISTEROSS / 'cores/fes-pc386/rtl/pc386_vga.sv').read_bytes()
        )
        vga_scanout_derived, _ = derive.retarget_vga_scanout(
            (MISTEROSS / 'cores/fes-pc386/rtl/pc386_vga_scanout.sv').read_bytes()
        )
        derived_map = {
            'cores/fes-common/rtl/fes_computer_mailbox.v': p286.retarget_pr_computer_mailbox(
                (MISTEROSS / 'boards/de25nano/shared-rtl/fes_computer_mailbox.v').read_bytes()
            ),
            'cores/fes-common/rtl/fes_computer_storage.v': p286.retarget_pc286_storage(storage_derived),
            'cores/fes-pc386/rtl/pc386_ata.sv': ata_derived,
            'cores/fes-pc386/rtl/pc386_rtc.sv': rtc_derived,
            'cores/fes-pc386/rtl/pc386_vga.sv': vga_derived,
            'cores/fes-pc386/rtl/pc386_vga_scanout.sv': vga_scanout_derived,
            'cores/fes-pc286/rtl/pc286_at.sv': p286.retarget_pc286_at(
                (MISTEROSS / 'cores/fes-pc286/rtl/pc286_at.sv').read_bytes()
            ),
            'cores/fes-pc286/rtl/pc286_vga.sv': p286.retarget_pc286_vga(
                (MISTEROSS / 'cores/fes-pc286/rtl/pc286_vga.sv').read_bytes()
            ),
            'cores/fes-pc286/rtl/pc286_machine.sv': p286.retarget_pc286_machine(
                (MISTEROSS / 'cores/fes-pc286/rtl/pc286_machine.sv').read_bytes()
            ),
            'cores/fes-pc286/rtl/pc286_system.sv': p286.retarget_pc286_system(
                (MISTEROSS / 'cores/fes-pc286/rtl/pc286_system.sv').read_bytes(),
                rom_hex=rom_hex.as_posix(),
            ),
        }
        drop = {
            'cores/fes-pc386/rtl/pc386_presenter.sv',
            'cores/fes-pc386/rtl/pc386_plane_bridge.sv',
            'cores/fes-pc386/rtl/pc386_disk.sv',
            'cores/fes-common/rtl/fes_display_plane.v',
            'cores/fes-common/rtl/fes_display_cdc.v',
            'cores/fes-menu/rtl/fes_menu_control.v',
            'cores/fes-menu/rtl/fes_menu_video.v',
            'cores/fes-menu/rtl/fes_menu_reader.v',
        }
        rtl_files: list[str] = []
        for path in diag.CPU:
            rtl_files.append(str(MISTEROSS / path))
        for path in diag.DE10_MACHINE:
            if path in drop:
                continue
            if path in derived_map:
                out_file = stage_dir / Path(path).name
                out_file.write_bytes(derived_map[path])
                rtl_files.append(str(out_file))
            else:
                rtl_files.append(str(MISTEROSS / path))
        rtl_files.append(str(MISTEROSS / 'boards/de25nano/pc386/pc386_de25_ata_paged.sv'))

        window = load_mod('boards/de25nano/machine/window_guard.py', 'test_window_guard')
        guard_derived, _ = window.retarget_window_guard(
            (MISTEROSS / 'cores/fes-common/rtl/fes_hps_ddr_guard.v').read_bytes()
        )
        (stage_dir / 'fes_hps_ddr_guard.v').write_bytes(guard_derived)
        rtl_files.append(str(stage_dir / 'fes_hps_ddr_guard.v'))
        for rel in (
            'boards/de25nano/shared-rtl/fes_de25_hps_window.v',
            'boards/de25nano/shared-rtl/fes_de25_window_arbiter.v',
            'boards/de25nano/shared-rtl/fes_de25_window_unpack.v',
            'boards/de25nano/pc286/hdmi_pr_persona/persona_pc286_wrapper.v',
        ):
            rtl_files.append(str(MISTEROSS / rel))

        include_flags = [
            *(f'-I{MISTEROSS / inc}' for inc in diag.INCLUDES),
            f'-I{MISTEROSS / "boards/de25nano/pc386/generated"}',
        ]
        return stage_dir, rtl_files, include_flags

    def test_pc286_and_486sx_retarget_and_pc286_pr_slot_sim(self):

        derive = load_mod('boards/de25nano/pc386/derive.py', 'test_pc386_derive_retarget')
        p486 = load_mod('boards/de25nano/pc386/hdmi_pr_persona/persona_486sx.py', 'test_persona_486sx')
        p486_roots = p486.source_roots()
        for required in (
            'cores/fes-pc386/firmware/fes_at/roms.lock',
            'cores/fes-pc386/firmware/fes_at/bios.asm',
            'cores/fes-pc386/firmware/fes_at/vga.asm',
        ):
            self.assertIn(required, p486_roots)
        self.assertNotIn('scripts/build_pc386_firmware.py', p486_roots)
        self.assertEqual(p486.SPEC.get('capture'), 'pc386-native')
        machine_486, _ = derive.retarget_machine(
            (MISTEROSS / 'cores/fes-pc386/rtl/pc386_machine.sv').read_bytes()
        )
        self.assertNotIn(b'pc386_presenter presenter (', machine_486)
        self.assertIn(b'.suppress_presenter(suppress_presenter),',
                      derive.retarget_system((MISTEROSS / 'cores/fes-pc386/rtl/pc386_system.sv').read_bytes())[0])
        self.assertIn(".suppress_presenter(1'b1),",
                      (MISTEROSS / 'boards/de25nano/pc386/hdmi_pr_persona/persona_486sx_wrapper.v').read_text(encoding='utf-8'))

        if shutil.which('verilator') is None:
            self.skipTest('verilator unavailable')

        pc286_tb = r'''
#include "Vhdmi_pr_realcore_slot_pc286.h"
#include "verilated.h"
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <deque>

[[noreturn]] static void fail(const char* msg, uint64_t tick) {
    std::fprintf(stderr, "FAIL[pc286] tick=%llu: %s\n", static_cast<unsigned long long>(tick), msg);
    std::exit(1);
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    auto* top = new Vhdmi_pr_realcore_slot_pc286;
    top->clk = 0;
    top->reset = 1;
    top->pr_req = 0;
    top->pr_address = 0;
    top->gpo = 0;
    top->win_grant_valid = 1;
    top->win_waitrequest = 0;
    top->win_readdata = {};
    top->win_readdatavalid = 0;
    top->win_writeresponsevalid = 0;
    top->eval();

    uint64_t tick = 0;
    bool saw_ddr_clear = false, saw_msw = false;
    std::deque<uint64_t> reads, writes;
    unsigned write_left = 0;
    auto step_cycle = [&]() {
        top->clk = 0;
        top->win_readdatavalid = !reads.empty() && reads.front() <= tick;
        if (top->win_readdatavalid) reads.pop_front();
        top->win_writeresponsevalid = !writes.empty() && writes.front() <= tick;
        if (top->win_writeresponsevalid) writes.pop_front();
        top->win_readdata = {};
        top->eval();
        if (top->win_write && top->win_address == 0x04000000u) {
            saw_ddr_clear = true;
        }
        if (top->win_read && !top->win_waitrequest) {
            uint64_t due = tick + 5;
            if (!reads.empty() && due <= reads.back()) due = reads.back() + 1;
            for (unsigned i = 0; i < top->win_burstcount; ++i) reads.push_back(due + i);
        }
        if (top->win_write && !top->win_waitrequest) {
            if (top->win_address == 0x04000500u && top->win_byteenable == 3 &&
                (top->win_writedata[0] & 0xffffu) == 0xfff1u) saw_msw = true;
            if (!write_left) write_left = top->win_burstcount;
            if (!write_left) fail("zero DDR write burst", tick);
            if (!--write_left) writes.push_back(tick + 5);
        }
        top->clk = 1;
        top->eval();
        ++tick;
    };
    auto run_sys_cycles = [&](uint64_t cycles) {
        for (uint64_t i = 0; i < cycles; ++i) step_cycle();
    };

    run_sys_cycles(16);
    top->reset = 0;
    run_sys_cycles(16);

    top->pr_address = 0;
    top->pr_req = 1;
    bool got_id = false;
    for (int i = 0; i < 16; ++i) {
        run_sys_cycles(1);
        if (top->pr_rsp_valid) {
            if (top->pr_rsp_data != 0xc003000bu) fail("PR ID mismatch", tick);
            got_id = true;
            break;
        }
    }
    top->pr_req = 0;
    if (!got_id) fail("PR ID missing", tick);

    bool toggle = false;
    auto gp = [&](uint32_t op, uint32_t idx, uint32_t arg) -> uint16_t {
        toggle = !toggle;
        top->gpo = (toggle ? 0x80000000u : 0u) | (op << 24) | (idx << 16) | (arg & 0xffffu);
        for (int i = 0; i < 8192; ++i) {
            run_sys_cycles(1);
            const uint32_t w = top->gpi;
            if ((w >> 24) == 0xf5 && (((w >> 23) & 1u) == static_cast<uint32_t>(toggle))) {
                if (w & 0x400000u) fail("GP command rejected", tick);
                return static_cast<uint16_t>(w);
            }
        }
        fail("GP exchange timed out", tick);
    };

    if (gp(1, 0, 0) != 0x4546) fail("identity magic mismatch", tick);
    if (gp(1, 4, 0) != 4) fail("ABI tag mismatch", tick);
    if (gp(1, 5, 0) != 1 || gp(1, 6, 0) != 1) fail("ABI version mismatch", tick);
    if (gp(1, 7, 0) != 0x3009u) fail("low capabilities mismatch", tick);
    if (gp(1, 16, 0) != 0x0101u) fail("high capabilities mismatch", tick);
    if (gp(1, 8, 0) != 0x0000u || gp(1, 14, 0) != 0x03c0u || gp(1, 15, 0) != 0x0b00u)
        fail("build_id words mismatch", tick);

    gp(2, 0, 0);
    gp(2, 0, 1);
    run_sys_cycles(64);
    if (!saw_ddr_clear) fail("pc286_memory did not initiate DDR clear after execution release", tick);

    for (unsigned i = 0; i < 5000000 && !saw_msw; ++i) step_cycle();
    if (!saw_msw) fail("no protected MSW write after DDR clear", tick);

    // A reconfigured slot can retain a running persona's drained=0. Hold
    // slot reset while that state is present, then attach a paged ATA disk.
    // The disk's verify write and read barrier must reach the DDR window.
    for (unsigned launch = 0; launch < 2; ++launch) {
        top->reset = 1;
        top->gpo = 0;
        run_sys_cycles(32);
        reads.clear(); writes.clear(); write_left = 0;
        top->reset = 0;
        toggle = false;
        run_sys_cycles(64);
        gp(2, 0, 0);
        if (gp(16, 5, 0) != 1) fail("ATA disk not empty on slot entry", tick);
        if (gp(16, 6, 0) != 0 || gp(16, 7, 0) != 0) fail("stale ATA flags or epoch", tick);
        gp(17, 0, 0);
        const uint16_t disk_words[] = {2048, 0, 16, 4, 32, 0, 0, 0};
        for (unsigned i = 0; i < 8; ++i) gp(22, i, disk_words[i]);
        gp(17, 0, 1);
        bool disk_ready = false;
        for (unsigned i = 0; i < 100; ++i) {
            const uint16_t state = gp(16, 5, 0);
            if (state == 3) { disk_ready = true; break; }
            if (state != 4) fail("unexpected paged disk state after slot reset", tick);
        }
        if (!disk_ready) fail("paged disk verification stuck after slot reset", tick);

        // Save and hold the machine as Linux does before switching to idle.
        // Execution reset must retain media. Only slot reset starts a new session.
        gp(2, 0, 1);
        run_sys_cycles(64);
        gp(17, 0, 3);  // Freeze
        gp(17, 0, 5);  // Saved
        gp(2, 0, 0);
        if (gp(16, 5, 0) != 3 || !(gp(16, 6, 0) & 2)) fail("lost frozen ATA disk", tick);
    }

    std::printf("PASS pc286_pr_slot id=0xc003000b caps=0x01013009 ddr_clear=1 disk_relaunch=1\n");
    delete top;
    return 0;
}
'''
        with tempfile.TemporaryDirectory() as temp:
            work = Path(temp)
            pc286_dir, rtl_files, include_flags = self._prepare_pc286_behavioral(work)
            tb_path = work / 'pc286_tb.cpp'
            tb_path.write_text(pc286_tb, encoding='utf-8')
            subprocess.run(
                [
                    'verilator', *lint_config(), '--cc', '--exe', '--build', '-O2', '-Wall',
                    '-Wno-DECLFILENAME', '-Wno-PINCONNECTEMPTY', '-Wno-UNUSEDSIGNAL',
                    '-Wno-UNUSEDPARAM', '-Wno-WIDTHTRUNC', '-Wno-WIDTHEXPAND',
                    '-Wno-BLKSEQ', '-Wno-CASEINCOMPLETE', '-Wno-SYNCASYNCNET',
                    str(MISTEROSS / 'cores/fes-pc386/sim/pc386.vlt'),
                    str(MISTEROSS / 'cores/fes-pc286/sim/pc286.vlt'),
                    *include_flags,
                    f'-I{pc286_dir}',
                    '-DQUARTUS=1',
                    '--top-module', 'hdmi_pr_realcore_slot_pc286',
                    '--Mdir', str(work / 'obj-pc286'),
                    *rtl_files,
                    str(tb_path),
                ],
                cwd=pc286_dir,
                check=True, capture_output=True, text=True,
            )
            res = subprocess.run(
                [str(work / 'obj-pc286' / 'Vhdmi_pr_realcore_slot_pc286')],
                cwd=pc286_dir,
                capture_output=True, text=True, check=False,
            )
            self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)
            self.assertIn('PASS pc286_pr_slot', res.stdout)

    def test_pcxt_window_guard_resets_in_the_slot(self):
        mod = load_mod('boards/de25nano/pcxt/hdmi_pr_persona/persona_pcxt.py', 'pr_guard_test_pcxt')
        self.assertIn('boards/de25nano/machine/window_guard.py', mod.source_roots())
        with tempfile.TemporaryDirectory() as temp:
            work = Path(temp)
            qsf = mod.stage_sources(work, work / 'out')
            self.assertIn('set_global_assignment -name VERILOG_MACRO FES_HPS_DDR_GUARD_RESET=1', qsf)
            staged_guards = list(work.rglob('fes_hps_ddr_guard.v'))
            self.assertEqual(len(staged_guards), 1, staged_guards)
            self.assertIn('input  wire                reset, hold,', staged_guards[0].read_text(encoding='utf-8'))

    def test_486sx_passes_stereo_audio(self):
        sx_text = (MISTEROSS / 'boards/de25nano/pc386/hdmi_pr_persona/persona_486sx_wrapper.v').read_text(encoding='utf-8')
        self.assertIn('.sample_left(sys_sample_left),', sx_text)
        self.assertIn('.sample_right(sys_sample_right),', sx_text)
        self.assertIn('audio_left   <= sys_sample_left;', sx_text)
        self.assertIn('audio_right  <= sys_sample_right;', sx_text)


if __name__ == '__main__':
    unittest.main()
