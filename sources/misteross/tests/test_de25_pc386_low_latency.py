"""Focused Verilator tests for DE25 low-latency pc386 derivations (TRAILER+3/4, suppress_ddr)."""
from pathlib import Path
import importlib.util
import shutil
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
PC386 = ROOT / 'boards/de25nano/pc386'


def load(path: Path, name: str):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


SCANOUT_TB_CPP = r"""
#include "Vpc386_vga_scanout.h"
#include "verilated.h"
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <unordered_map>
#include <vector>

static void require(bool cond, const char* msg) {
    if (!cond) {
        std::fprintf(stderr, "FAIL scanout_tb: %s\n", msg);
        std::exit(1);
    }
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    Vpc386_vga_scanout dut;
    dut.clk = 0;
    dut.reset = 1;
    dut.system_clocks = 0;
    dut.misc = 0;
    dut.video_enable = 1;
    dut.crtc_written = 1;
    dut.seq_reset = 3;
    dut.seq_clocking = 1; // 8-dot mode
    dut.char_map = 0;
    dut.shift_mode = 0; // 1 pixel per dot (crtc1=39 -> 320 px wide)
    dut.graphics = 1;
    dut.crtc0 = 44;  // htotal = 49 chars (392 px)
    dut.crtc1 = 39;  // hde = 40 chars (320 px)
    dut.crtc6 = 52;  // vtotal = 54 lines
    dut.crtc7 = 0;
    dut.crtc8 = 0;
    dut.crtc9 = 0;
    dut.crtc10 = 0; dut.crtc11 = 0; dut.crtc12 = 0; dut.crtc13 = 0;
    dut.crtc14 = 0; dut.crtc15 = 0; dut.crtc16 = 49; dut.crtc17 = 0;
    dut.crtc18 = 47; // vde = 48 lines
    dut.crtc19 = 40; dut.crtc20 = 0; dut.crtc23 = 0; dut.crtc24 = 255;
    dut.attr_pas = 1; dut.attr_mode = 0; dut.overscan = 0;
    dut.plane_enable = 15; dut.pel_pan = 0; dut.color_select = 0; dut.pel_mask = 0xff;
    dut.palette_value = 0;
    dut.dac_write = 0; dut.dac_write_index = 0; dut.dac_write_data = 0; dut.dac_8bit = 1;
    dut.dac_read_index = 0; dut.dac_read_cycle = 0;
    dut.vbe_enabled = 0; dut.vbe_bpp = 8; dut.vbe_xres = 0; dut.vbe_yres = 0;
    dut.vbe_line_offset = 0; dut.vbe_start = 0;
    dut.fetch_grant = 1;
    dut.fetch_valid = 0;
    dut.fetch_data = 0x1122334455667788ull;
    dut.cap_waitrequest = 0;
    dut.present_buffer = 0;
    dut.beacon_valid = 0;
    dut.beacon_word = 0;

    std::unordered_map<uint32_t, uint64_t> mem;
    std::vector<uint64_t> slot0_progress_writes;
    std::vector<uint64_t> beacon_writes;
    uint32_t burst_left = 0;
    uint32_t burst_addr = 0;
    bool commit_seen = false;
    bool beacon_sent_mid = false;
    bool beacon_sent_end = false;

    const uint32_t kCapBase = 0x06140000u;
    const uint32_t kSlot0Trailer = kCapBase + 0x3fff8u;

    for (uint64_t cyc = 0; cyc < 180000; ++cyc) {
        dut.clk = 0;
        if (cyc == 8) dut.reset = 0;
        dut.system_clocks = cyc;
        dut.fetch_valid = dut.fetch_request;
        dut.fetch_data = 0x0102030405060708ull ^ cyc;
        dut.beacon_valid = 0;
        if (!dut.reset && slot0_progress_writes.size() == 2 && !beacon_sent_mid) {
            dut.beacon_valid = 1;
            dut.beacon_word = (12u << 10) | 128u;
            beacon_sent_mid = true;
        } else if (!dut.reset && dut.frame_done && !beacon_sent_end) {
            // Also inject right on frame completion boundary for frame 2 stress.
            dut.beacon_valid = 1;
            dut.beacon_word = (13u << 10) | 725u;
            beacon_sent_end = true;
        }
        dut.eval();

        if (!dut.reset && dut.cap_write && !dut.cap_waitrequest) {
            if (burst_left == 0) {
                require(dut.cap_burstcount >= 1 && dut.cap_burstcount <= 16, "burstcount range");
                burst_left = dut.cap_burstcount;
                burst_addr = dut.cap_address;
            } else {
                burst_addr += 1;
            }
            mem[burst_addr] = dut.cap_writedata;
            if (cyc > 30) {
                uint32_t offset_from_base = burst_addr - kCapBase;
                uint32_t wr_slot = offset_from_base >> 18;
                uint32_t wr_off = offset_from_base & 0x3ffffu;
                if (wr_slot <= 2 && wr_off == 0x3fff8u + 3u && (dut.cap_writedata >> 63)) {
                    require(dut.cap_burstcount == 1, "PROGRESS must be 1-beat");
                    slot0_progress_writes.push_back(dut.cap_writedata);
                }
                if (burst_addr == kSlot0Trailer + 4u) {
                    require(dut.cap_burstcount == 1, "BEACON must be 1-beat");
                    beacon_writes.push_back(dut.cap_writedata);
                }
                if (wr_slot <= 2 && wr_off == 0x3fff8u + 0u && dut.cap_writedata != 0) {
                    require(dut.cap_burstcount == 1, "COMMIT must be 1-beat");
                    uint32_t w = (dut.cap_writedata >> 32) & 0xffffu;
                    uint32_t h = (dut.cap_writedata >> 48) & 0xffffu;
                    uint32_t tok = dut.cap_writedata & 0xffffffffu;
                    require(tok >= 1 && w == 320 && h == 48, "COMMIT dims mismatch");
                    require((mem[(kCapBase + (wr_slot << 18) + 0x3fff8u + 2u)] & 0xffffffffu) == 0x31435646u,
                            "FVC1 signature missing before COMMIT");
                    commit_seen = true;
                }
            }
            --burst_left;
        }

        dut.clk = 1;
        dut.eval();
        if (commit_seen && beacon_writes.size() >= 1 && cyc > 120000) break;
    }

    require(burst_left == 0, "unterminated Avalon write burst");
    require(commit_seen, "frame COMMIT not seen");
    require(slot0_progress_writes.size() >= 3, "expected >=3 TRAILER+3 stripe watermarks");
    uint32_t prev_line = 0, prev_tok = 0;
    for (uint64_t pw : slot0_progress_writes) {
        uint32_t tok = uint32_t(pw & 0xffffffffu);
        uint32_t line = uint32_t((pw >> 32) & 0x3ffu);
        uint32_t w = uint32_t((pw >> 42) & 0x3ffu);
        uint32_t vde = uint32_t((pw >> 52) & 0x3ffu);
        bool valid = (pw >> 62) & 1u;
        require(tok >= 1 && tok >= prev_tok && valid && w == 320 && vde == 48, "PROGRESS payload mismatch");
        if (tok != prev_tok) { prev_tok = tok; prev_line = 0; }
        require(line > prev_line, "PROGRESS write_line not monotonic");
        prev_line = line;
    }
    require(beacon_writes.size() >= 1, "RAST beacon write missing");
    require((beacon_writes[0] >> 32) == 0x52415354u, "RAST magic mismatch");
    require((beacon_writes[0] & 0xffffffffu) == ((12u << 10) | 128u), "RAST beacon word mismatch");
    std::printf("PASS scanout TRAILER+3 (%zu updates) & TRAILER+4 RAST beacon & COMMIT intact\n",
                slot0_progress_writes.size());
    return 0;
}
"""

PRESENTER_TB_CPP = r"""
#include "Vpc386_presenter.h"
#include "verilated.h"
#include <cstdint>
#include <cstdio>
#include <cstdlib>

static void require(bool cond, const char* msg) {
    if (!cond) {
        std::fprintf(stderr, "FAIL presenter_tb: %s\n", msg);
        std::exit(1);
    }
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    Vpc386_presenter dut;
    dut.clk = 0; dut.reset = 1;
    dut.pixel_clk = 0; dut.pixel_reset = 1; dut.timing_reset = 1;
    dut.frame_buffer = 0; dut.frame_width = 320; dut.frame_height = 200; dut.frame_sequence = 1;
    dut.ddr_waitrequest = 0; dut.ddr_readdata = 0x0010203000405060ull; dut.ddr_readdatavalid = 0;
    dut.suppress_ddr = 0;

    int pending_beats = 0;
    auto tick = [&](int pclk_div) {
        dut.clk = 1;
        if (pclk_div == 0) dut.pixel_clk = 1;
        dut.eval();
        if (dut.ddr_read && !dut.ddr_waitrequest) {
            pending_beats += dut.ddr_burstcount;
        }
        if (pending_beats > 0) {
            dut.ddr_readdatavalid = 1;
            --pending_beats;
        } else {
            dut.ddr_readdatavalid = 0;
        }
        dut.clk = 0;
        if (pclk_div == 0) dut.pixel_clk = 0;
        dut.eval();
    };

    for (int i = 0; i < 16; ++i) tick(i & 1);
    dut.reset = 0; dut.pixel_reset = 0; dut.timing_reset = 0;

    // Frame 1: suppress_ddr = 0 -> presenter must issue DDR reads.
    uint64_t reads_active = 0;
    for (int i = 0; i < 2 * 1650 * 750; ++i) {
        if (dut.ddr_read) ++reads_active;
        tick(i & 1);
    }
    require(reads_active > 0, "presenter failed to read DDR when suppress_ddr=0");

    // Suppress DDR before frame_setup -> settle current frame, then verify
    // an entire 720p60 frame performs 0 DDR reads while HDMI sync continues.
    dut.suppress_ddr = 1;
    // Also check 300 lines with valid capture; after frame_setup, reads stop.
    for (int i = 0; i < 2 * 1650 * 750; ++i) tick(i & 1);
    require(pending_beats == 0, "presenter left pending DDR beats before suppressed frame");

    uint64_t reads_suppressed = 0, vs_edges = 0, de_edges = 0;
    bool prev_vs = false, prev_de = false;
    for (int i = 0; i < 2 * 1650 * 750; ++i) {
        if (dut.ddr_read) ++reads_suppressed;
        if ((i & 1) == 0) {
            bool vs = (dut.video >> 26) & 1u;
            bool de = (dut.video >> 24) & 1u;
            if (vs && !prev_vs) ++vs_edges;
            if (de && !prev_de) ++de_edges;
            prev_vs = vs; prev_de = de;
        }
        tick(i & 1);
    }
    if (reads_suppressed != 0) {
        std::fprintf(stderr, "reads_suppressed=%llu\n", (unsigned long long)reads_suppressed);
        return 1;
    }
    require(vs_edges >= 1 && de_edges >= 700, "HDMI timing dropped while suppress_ddr=1");

    // Re-enable -> presenter resumes DDR reads (need 2 frames for frame_setup).
    dut.suppress_ddr = 0;
    dut.frame_sequence = 2;
    uint64_t reads_resumed = 0;
    for (int i = 0; i < 4 * 1650 * 750; ++i) {
        if (dut.ddr_read) ++reads_resumed;
        tick(i & 1);
    }
    require(reads_resumed > 0, "presenter failed to resume DDR reads after suppress_ddr=0");
    std::printf("PASS presenter suppress_ddr (active=%llu, suppressed=%llu, resumed=%llu)\n",
                (unsigned long long)reads_active, (unsigned long long)reads_suppressed,
                (unsigned long long)reads_resumed);
    return 0;
}
"""


# A 1-beat BEACON write held by cap_waitrequest across the source start-of-frame must not stop
# that frame from being captured (review k72-r1 P2): every SOF where the writer is idle and no
# frame is open begins capture, and the frame commits with a consecutive token.
SCANOUT_SOF_BEACON_TB_CPP = r"""
#include "Vpc386_vga_scanout.h"
#include "Vpc386_vga_scanout___024root.h"
#include "verilated.h"
#include <cstdint>
#include <cstdio>
#include <cstdlib>

static void require(bool cond, const char* msg) {
    if (!cond) {
        std::fprintf(stderr, "FAIL scanout_sof_beacon_tb: %s\n", msg);
        std::exit(1);
    }
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    Vpc386_vga_scanout dut;
    auto* r = dut.rootp;
    dut.clk = 0; dut.reset = 1; dut.system_clocks = 0; dut.misc = 0; dut.video_enable = 1;
    dut.crtc_written = 1; dut.seq_reset = 3; dut.seq_clocking = 1; dut.char_map = 0; dut.shift_mode = 0;
    dut.graphics = 1; dut.crtc0 = 44; dut.crtc1 = 39; dut.crtc6 = 52; dut.crtc7 = 0; dut.crtc8 = 0;
    dut.crtc9 = 0; dut.crtc10 = 0; dut.crtc11 = 0; dut.crtc12 = 0; dut.crtc13 = 0; dut.crtc14 = 0;
    dut.crtc15 = 0; dut.crtc16 = 49; dut.crtc17 = 0; dut.crtc18 = 47; dut.crtc19 = 40; dut.crtc20 = 0;
    dut.crtc23 = 0; dut.crtc24 = 255; dut.attr_pas = 1; dut.attr_mode = 0; dut.overscan = 0;
    dut.plane_enable = 15; dut.pel_pan = 0; dut.color_select = 0; dut.pel_mask = 0xff; dut.palette_value = 0;
    dut.dac_write = 0; dut.dac_write_index = 0; dut.dac_write_data = 0; dut.dac_8bit = 1;
    dut.dac_read_index = 0; dut.dac_read_cycle = 0; dut.vbe_enabled = 0; dut.vbe_bpp = 8; dut.vbe_xres = 0;
    dut.vbe_yres = 0; dut.vbe_line_offset = 0; dut.vbe_start = 0; dut.fetch_grant = 1; dut.fetch_valid = 0;
    dut.fetch_data = 0; dut.cap_waitrequest = 0; dut.present_buffer = 0; dut.beacon_valid = 0; dut.beacon_word = 0;

    const uint32_t kCapBase = 0x06140000u;
    const uint32_t kBeaconAddr = kCapBase + 0x3fff8u + 4u;
    const unsigned kBeaconState = 7;
    const unsigned kBeaconHold = 24;
    uint32_t burst_left = 0, burst_addr = 0, beacon_wait = 0;
    uint32_t commits = 0, last_token = 0, sof_eligible = 0, sof_during_beacon = 0, beacon_writes = 0;
    bool stress = false;

    for (uint64_t cyc = 0; cyc < 900000; ++cyc) {
        dut.clk = 0;
        if (cyc == 8) dut.reset = 0;
        dut.system_clocks = cyc;
        dut.fetch_valid = dut.fetch_request;
        dut.fetch_data = 0x0102030405060708ull ^ cyc;
        // After the first commit, keep a beacon pending through every vblank.
        dut.beacon_valid = stress && !r->pc386_vga_scanout__DOT__frame_open;
        dut.beacon_word = uint32_t(cyc & 0x3ff);
        dut.cap_waitrequest = 0;
        dut.eval();
        const bool beacon_beat = dut.cap_write && dut.cap_address == kBeaconAddr && burst_left == 0;
        if (beacon_beat) {
            dut.cap_waitrequest = beacon_wait < kBeaconHold;
            ++beacon_wait;
            dut.eval();
        } else beacon_wait = 0;

        if (!dut.reset && r->pc386_vga_scanout__DOT__source_sof && r->pc386_vga_scanout__DOT__writer_idle &&
            !r->pc386_vga_scanout__DOT__frame_open && !r->pc386_vga_scanout__DOT__frame_end_pending) {
            ++sof_eligible;
            if (r->pc386_vga_scanout__DOT__native_capture__DOT__state == kBeaconState) ++sof_during_beacon;
            require(r->pc386_vga_scanout__DOT__begin_capture, "start-of-frame lost to an in-flight BEACON write");
        }

        if (!dut.reset && dut.cap_write && !dut.cap_waitrequest) {
            if (burst_left == 0) { burst_left = dut.cap_burstcount; burst_addr = dut.cap_address; }
            else burst_addr += 1;
            if (burst_addr == kBeaconAddr) { beacon_wait = 0; ++beacon_writes; }
            uint32_t off = burst_addr - kCapBase;
            uint32_t slot = off >> 18, word = off & 0x3ffffu;
            if (cyc > 30 && slot <= 2 && word == 0x3fff8u && dut.cap_writedata != 0) {
                uint32_t tok = uint32_t(dut.cap_writedata & 0xffffffffu);
                require(last_token == 0 || tok == last_token + 1, "COMMIT token skipped a frame");
                last_token = tok;
                ++commits;
                stress = true;
            }
            --burst_left;
        }
        dut.clk = 1;
        dut.eval();
        if (sof_during_beacon >= 2 && commits >= 6) break;
    }
    require(dut.capture_drops == 0, "capture_drops under beacon stress");
    require(beacon_writes >= 4, "beacon stress did not issue BEACON writes");
    require(sof_during_beacon >= 1, "no start-of-frame landed on a BEACON write (case not exercised)");
    require(commits >= 4, "too few committed frames under beacon stress");
    std::printf("PASS scanout SOF during BEACON (%u of %u SOFs, %u commits, %u beacons)\n",
                sof_during_beacon, sof_eligible, commits, beacon_writes);
    return 0;
}
"""


@unittest.skipUnless(shutil.which('verilator'), 'Verilator is required for DE25 low-latency RTL tests')
class De25Pc386LowLatencyTests(unittest.TestCase):
    def test_vga_scanout_stripe_watermark_and_beacon(self):
        derive = load(PC386 / 'derive.py', 'test_low_latency_derive_scanout')
        with tempfile.TemporaryDirectory(prefix='de25-ll-scanout-') as tmp:
            work = Path(tmp)
            derived = work / 'pc386_vga_scanout.sv'
            derived.write_bytes(derive.retarget_vga_scanout(
                (ROOT / 'cores/fes-pc386/rtl/pc386_vga_scanout.sv').read_bytes())[0])
            cpp = work / 'scanout_tb.cpp'
            cpp.write_text(SCANOUT_TB_CPP)
            mdir = work / 'obj'
            subprocess.run([
                'verilator', '--cc', '--exe', '--build', '-O3', '-Wall', '-Wno-DECLFILENAME',
                '-Wno-UNUSEDSIGNAL', '-Wno-WIDTHTRUNC', '--top-module', 'pc386_vga_scanout',
                '-GNATIVE_CAPTURE=1', '-GDOT0_N=1', '-GDOT0_D=2',
                '--Mdir', str(mdir),
                str(ROOT / 'cores/fes-pc386/rtl/pc386_rate.sv'),
                str(ROOT / 'cores/fes-pc386/rtl/pc386_ram.sv'),
                str(derived), str(cpp),
            ], check=True)
            res = subprocess.run([str(mdir / 'Vpc386_vga_scanout')], check=False, capture_output=True, text=True)
            self.assertEqual(res.returncode, 0, f'stdout={res.stdout}\nstderr={res.stderr}')
            self.assertIn('PASS scanout TRAILER+3', res.stdout)

    def test_vga_scanout_sof_during_beacon_still_captures(self):
        derive = load(PC386 / 'derive.py', 'test_low_latency_derive_scanout_sof')
        with tempfile.TemporaryDirectory(prefix='de25-ll-scanout-sof-') as tmp:
            work = Path(tmp)
            derived = work / 'pc386_vga_scanout.sv'
            derived.write_bytes(derive.retarget_vga_scanout(
                (ROOT / 'cores/fes-pc386/rtl/pc386_vga_scanout.sv').read_bytes())[0])
            cpp = work / 'scanout_sof_tb.cpp'
            cpp.write_text(SCANOUT_SOF_BEACON_TB_CPP)
            mdir = work / 'obj'
            subprocess.run([
                'verilator', '--cc', '--exe', '--build', '-O3', '-Wall', '-Wno-DECLFILENAME',
                '-Wno-UNUSEDSIGNAL', '-Wno-WIDTHTRUNC', '--public-flat-rw', '--top-module', 'pc386_vga_scanout',
                '-GNATIVE_CAPTURE=1', '-GDOT0_N=1', '-GDOT0_D=2',
                '--Mdir', str(mdir),
                str(ROOT / 'cores/fes-pc386/rtl/pc386_rate.sv'),
                str(ROOT / 'cores/fes-pc386/rtl/pc386_ram.sv'),
                str(derived), str(cpp),
            ], check=True)
            res = subprocess.run([str(mdir / 'Vpc386_vga_scanout')], check=False, capture_output=True, text=True)
            self.assertEqual(res.returncode, 0, f'stdout={res.stdout}\nstderr={res.stderr}')
            self.assertIn('PASS scanout SOF during BEACON', res.stdout)

    def test_presenter_suppress_ddr_stops_reads_and_keeps_sync(self):
        derive = load(PC386 / 'derive.py', 'test_low_latency_derive_presenter')
        with tempfile.TemporaryDirectory(prefix='de25-ll-presenter-') as tmp:
            work = Path(tmp)
            derived = work / 'pc386_presenter.sv'
            derived.write_bytes(derive.retarget_presenter_loaded(
                (ROOT / 'cores/fes-pc386/rtl/pc386_presenter.sv').read_bytes())[0])
            cpp = work / 'presenter_tb.cpp'
            cpp.write_text(PRESENTER_TB_CPP)
            mdir = work / 'obj'
            subprocess.run([
                'verilator', '--cc', '--exe', '--build', '-O3', '-Wall', '-Wno-DECLFILENAME',
                '-Wno-UNUSEDSIGNAL', '--top-module', 'pc386_presenter',
                '--Mdir', str(mdir),
                str(ROOT / 'cores/fes-pc386/rtl/pc386_ram.sv'),
                str(derived), str(cpp),
            ], check=True)
            res = subprocess.run([str(mdir / 'Vpc386_presenter')], check=True, capture_output=True, text=True)
            self.assertIn('PASS presenter suppress_ddr', res.stdout)


if __name__ == '__main__':
    unittest.main()
