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
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))

from scripts.verilator_waivers import lint_config  # noqa: E402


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
    dut.font_shadow_data = 0;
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
    dut.vbe_yres = 0; dut.vbe_line_offset = 0; dut.vbe_start = 0; dut.fetch_grant = 0; dut.fetch_valid = 0;
    dut.fetch_data = 0; dut.font_shadow_data = 0; dut.cap_waitrequest = 0; dut.present_buffer = 0; dut.beacon_valid = 0; dut.beacon_word = 0;

    const uint32_t kCapBase = 0x06140000u;
    const uint32_t kBeaconAddr = kCapBase + 0x3fff8u + 4u;
    const unsigned kBeaconState = 12;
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

    def test_vga_text_font_shadow_and_burst_fetch(self):
        derive = load(PC386 / 'derive.py', 'test_low_latency_derive_vga_burst')
        vga_tb_cpp = r"""
#include "Vpc386_vga.h"
#include "verilated.h"
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <deque>
#include <unordered_map>

static void require(bool cond, const char* msg) {
    if (!cond) {
        std::fprintf(stderr, "FAIL vga_burst_tb: %s\n", msg);
        std::exit(1);
    }
}

struct PendingBeat {
    uint64_t ready_cyc;
    uint64_t data;
};

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    Vpc386_vga dut;
    dut.clk = 0; dut.reset = 1; dut.system_clocks = 0;
    dut.io_valid = 0; dut.io_write = 0; dut.io_word = 0; dut.io_port = 0; dut.io_wdata = 0;
    dut.mem_valid = 0; dut.mem_write = 0; dut.mem_lfb = 0; dut.mem_address = 0; dut.mem_byteenable = 0; dut.mem_wdata = 0;
    dut.p1_waitrequest = 0; dut.p1_readdata = 0; dut.p1_readdatavalid = 0;
    dut.cap_waitrequest = 0; dut.present_buffer = 0; dut.compact_index8 = 0; dut.beacon_valid = 0; dut.beacon_word = 0;

    std::unordered_map<uint32_t, uint64_t> vram;
    const uint32_t kVramBase = 0x06100000u;
    const uint32_t kCapBase  = 0x06140000u;
    std::deque<PendingBeat> p1_fifo;
    bool wr_active = false;
    uint32_t wr_addr = 0, wr_left = 0;
    uint32_t max_burst_seen = 0, burst32_count = 0, total_p1_reads = 0, font_ddr_reads = 0;
    uint32_t nonblack_cap_px = 0, cap_beats = 0, p1_rd_nonzero = 0;
    uint32_t first_wr_off = 0xffffffffu, first_rd_off = 0xffffffffu;
    uint64_t first_wr_val = 0;
    bool record_stats = false;
    const uint64_t kLatency = 500; // 500-cycle DDR read stall per burst!

    uint64_t cyc = 0;
    auto tick = [&]() {
        dut.clk = 0;
        dut.system_clocks = cyc;
        dut.p1_readdatavalid = 0;
        if (!p1_fifo.empty() && cyc >= p1_fifo.front().ready_cyc) {
            dut.p1_readdata = p1_fifo.front().data;
            dut.p1_readdatavalid = 1;
            p1_fifo.pop_front();
        }
        dut.eval();
        if (dut.p1_write && !dut.p1_waitrequest) {
            if (!wr_active) {
                wr_active = true;
                wr_addr = dut.p1_address;
                wr_left = dut.p1_burstcount;
            }
            uint64_t old = vram.count(wr_addr) ? vram[wr_addr] : 0ull;
            uint64_t mask = 0;
            for (int b = 0; b < 8; ++b) if ((dut.p1_byteenable >> b) & 1) mask |= (0xffull << (8 * b));
            uint64_t nw = (old & ~mask) | (dut.p1_writedata & mask);
            vram[wr_addr] = nw;
            if (nw != 0 && first_wr_off == 0xffffffffu) { first_wr_off = wr_addr - kVramBase; first_wr_val = nw; }
            ++wr_addr;
            if (--wr_left == 0) wr_active = false;
        }
        if (dut.p1_read && !dut.p1_waitrequest) {
            uint32_t off = dut.p1_address - kVramBase;
            if (record_stats) {
                ++total_p1_reads;
                if (first_rd_off == 0xffffffffu) first_rd_off = off;
                if (dut.p1_burstcount > max_burst_seen) max_burst_seen = dut.p1_burstcount;
                if (dut.p1_burstcount == 32) ++burst32_count;
                if (off >= 0x2000u) ++font_ddr_reads;
            }
            for (uint32_t b = 0; b < dut.p1_burstcount; ++b) {
                uint64_t val = vram.count(dut.p1_address + b) ? vram[dut.p1_address + b] : 0ull;
                if (record_stats && val != 0) ++p1_rd_nonzero;
                p1_fifo.push_back({cyc + kLatency + b, val});
            }
        }
        if (record_stats && dut.cap_write && !dut.cap_waitrequest) {
            uint32_t off = dut.cap_address - kCapBase;
            if (off < 3u * 0x40000u && (off & 0x3ffffu) < 0x3fff0u) {
                ++cap_beats;
                uint64_t wd = dut.cap_writedata;
                if ((wd & 0xffffffull) != 0) ++nonblack_cap_px;
                if (((wd >> 32) & 0xffffffull) != 0) ++nonblack_cap_px;
            }
        }
        dut.clk = 1;
        dut.eval();
        ++cyc;
    };
    for (int i = 0; i < 8; ++i) tick();
    dut.reset = 0;
    tick();

    auto outb = [&](uint16_t port, uint8_t val) {
        dut.io_valid = 1; dut.io_write = 1; dut.io_word = 0; dut.io_port = port; dut.io_wdata = val;
        for (int g = 0; g < 64 && !dut.io_done; ++g) tick();
        require(dut.io_done, "io write timeout");
        dut.io_valid = 0; tick();
    };
    auto wr_seq = [&](uint8_t idx, uint8_t val) { outb(0x3c4, idx); outb(0x3c5, val); };
    auto wr_gc  = [&](uint8_t idx, uint8_t val) { outb(0x3ce, idx); outb(0x3cf, val); };
    auto wr_crtc = [&](uint8_t idx, uint8_t val) { outb(0x3d4, idx); outb(0x3d5, val); };
    auto wr_attr = [&](uint8_t idx, uint8_t val) {
        dut.io_valid = 1; dut.io_write = 0; dut.io_word = 0; dut.io_port = 0x3da;
        for (int g = 0; g < 64 && !dut.io_done; ++g) tick();
        dut.io_valid = 0; tick();
        outb(0x3c0, idx); outb(0x3c0, val);
    };
    auto wr_mmio = [&](uint32_t dword_addr, uint8_t be, uint32_t wdata) {
        dut.mem_valid = 1; dut.mem_write = 1; dut.mem_lfb = 0;
        dut.mem_address = (dword_addr >> 2) & 0x7ffffu;
        dut.mem_byteenable = be; dut.mem_wdata = wdata;
        for (int g = 0; g < 128 && !dut.mem_ready; ++g) tick();
        require(dut.mem_ready, "mmio write timeout");
        dut.mem_valid = 0; tick();
    };

    // Basic Mode 3 (80 cols, 8x16, 32 lines active so simulation finishes quickly) + font in plane 2.
    outb(0x3c2, 0x67); // color mode, enable RAM
    outb(0x3c3, 0x01); // video enable
    wr_seq(0x00, 0x03); wr_seq(0x01, 0x00); // 9-dot char, dot clock /1
    wr_seq(0x02, 0x04); // map mask = plane 2 (font)
    wr_seq(0x03, 0x00); // char map 0
    wr_seq(0x04, 0x06); // extended, sequential (planar) for font load
    wr_gc(0x05, 0x00);  // write mode 0
    wr_gc(0x06, 0x04);  // map A0000-AFFFF, planar
    wr_gc(0x08, 0xff);  // bit mask = all 8 bits enabled
    for (uint32_t r = 0; r < 16; r += 4) {
        wr_mmio(0x00000u + 0x41u * 32u + r, 0x0f, 0xAAAAAAAAu);
    }

    wr_seq(0x02, 0x03); // planes 0 & 1
    wr_seq(0x04, 0x02); // odd/even enabled
    wr_gc(0x05, 0x10);  // host odd/even
    wr_gc(0x06, 0x0e);  // map B8000-BFFFF (32K, odd/even)
    for (uint32_t i = 0; i < 82 * 3; i += 2) {
        wr_mmio(0x18000u + i * 2u, 0x0f, 0x07410741u);
    }
    wr_crtc(0x11, 0x00);
    for (int i = 0; i < 16; ++i) wr_crtc(uint8_t(i), 0);
    wr_crtc(0x00, 94);  // htotal = 99 chars
    wr_crtc(0x01, 79);  // hde = 80 chars -> columns_wanted = 82!
    wr_crtc(0x06, 36);  // vtotal = 38 lines
    wr_crtc(0x07, 0x00);
    wr_crtc(0x09, 15);  // 16 scanlines/row
    wr_crtc(0x11, 0x00);
    wr_crtc(0x12, 31);  // vde = 32 lines
    wr_crtc(0x10, 34);  // vrs = 34 (in vblank)
    wr_crtc(0x13, 40);  // offset = 80 words/row
    wr_crtc(0x14, 0x00);
    wr_crtc(0x17, 0xa3); // word mode (bit 6 = 0, bits 1:0 = 11 -> crtc23 = 0xa3)
    wr_crtc(0x0e, 0x00); wr_crtc(0x0f, 0x02); // cursor at col 2
    wr_crtc(0x0a, 0x00); wr_crtc(0x0b, 0x0f); // cursor rows 0..15

    wr_attr(0x10, 0x04); // LGE on, text
    wr_attr(0x12, 0x0f); // color plane enable = all 4 planes!
    wr_attr(0x07, 0x07); // palette 7 -> DAC 7
    wr_attr(0x00, 0x00); // palette 0 -> DAC 0
    outb(0x3da, 0x00);
    outb(0x3c0, 0x20);   // PAS=1
    outb(0x3c6, 0xff);   // pel_mask
    outb(0x3c8, 0x07); outb(0x3c9, 0x3f); outb(0x3c9, 0x3f); outb(0x3c9, 0x3f); // white DAC 7

    // Let coalescer drain and CRTC align for one frame before counting stats cleanly.
    for (int i = 0; i < 150000; ++i) tick();
    uint32_t uf_before = dut.scanout_underflows;
    record_stats = true;
    bool collision_injected = false;

    for (uint64_t c = 0; c < 400000; ++c) {
        if (!collision_injected && c == 50000) {
            dut.mem_valid = 1; dut.mem_write = 1; dut.mem_lfb = 0;
            dut.mem_address = (0x00000u + 0x41u * 32u + 8u) >> 2;
            dut.mem_byteenable = 0x0f; dut.mem_wdata = 0x55555555u;
        } else if (dut.mem_valid && dut.mem_ready) {
            dut.mem_valid = 0;
            collision_injected = true;
        }
        tick();
        if (dut.frame_count >= 6 && c > 250000) break;
    }

    uint32_t uf_delta = dut.scanout_underflows - uf_before;
    require(max_burst_seen == 32, "expected 32-beat scanout burst reads");
    require(burst32_count >= 20, "too few 32-beat bursts issued");
    require(font_ddr_reads == 0, "unexpected Port-1 DDR read in font region");
    require(uf_delta == 0, "scanout_underflows under 500-cycle DDR stall");
    require(nonblack_cap_px >= 1000, "captured text picture had too few lit pixels");
    std::printf("PASS vga burst+font_shadow: reads=%u burst32=%u font_ddr=%u uf=%u cap_px=%u\n",
                total_p1_reads, burst32_count, font_ddr_reads, uf_delta, nonblack_cap_px);
    return 0;
}
"""
        with tempfile.TemporaryDirectory(prefix='de25-ll-vga-burst-') as tmp:
            work = Path(tmp)
            for name, fn in (('pc386_vga.sv', derive.retarget_vga), ('pc386_vga_scanout.sv', derive.retarget_vga_scanout)):
                (work / name).write_bytes(fn((ROOT / 'cores/fes-pc386/rtl' / name).read_bytes())[0])
            cpp = work / 'vga_burst_tb.cpp'
            cpp.write_text(vga_tb_cpp)
            mdir = work / 'obj'
            subprocess.run([
                'verilator', '--cc', '--exe', '--build', '-O3', '-Wall', '-Wno-DECLFILENAME',
                '-Wno-UNUSEDSIGNAL', '-Wno-WIDTHTRUNC', '-DPC386_RAM_COLLISION',
                '--top-module', 'pc386_vga',
                '-GNATIVE_CAPTURE=1', '-GVBE=1', '-GDOT0_N=1', '-GDOT0_D=2', '-GDOT1_N=1', '-GDOT1_D=2',
                '--Mdir', str(mdir),
                str(ROOT / 'cores/fes-pc386/rtl/pc386_rate.sv'),
                str(ROOT / 'cores/fes-pc386/rtl/pc386_ram.sv'),
                str(ROOT / 'cores/fes-pc386/rtl/pc386_dispi.sv'),
                str(work / 'pc386_vga_scanout.sv'),
                str(work / 'pc386_vga.sv'),
                str(cpp),
            ], check=True)
            res = subprocess.run([str(mdir / 'Vpc386_vga')], check=False, capture_output=True, text=True)
            self.assertEqual(res.returncode, 0, f'stdout={res.stdout}\nstderr={res.stderr}')
            self.assertIn('PASS vga burst+font_shadow', res.stdout)


    def test_standard_wrapper_explicit_cpu_hdmi_suppress_presenter(self):
        stubs = r"""
module fes_de25_computer_transport(
    input wire clk, reset_n, video_ready,
    input wire [4:0] address, input wire read, write,
    input wire [3:0] byteenable, input wire [31:0] writedata,
    output wire [31:0] readdata, output wire readdatavalid, writeresponsevalid, waitrequest,
    output wire [1:0] response, output reg [31:0] gpo = 0, input wire [31:0] gpi,
    output wire transport_ready, faulted
);
    assign readdata = 0; assign readdatavalid = 0; assign writeresponsevalid = 0;
    assign waitrequest = 0; assign response = 0; assign transport_ready = 1; assign faulted = 0;
endmodule
module fes_gp_crossing(
    input wire transport_clk, machine_clk, input wire [31:0] gpo,
    output wire [31:0] gpi, machine_gpo, input wire [31:0] machine_gpi
);
    assign gpi = 0; assign machine_gpo = gpo;
endmodule
module fes_de25_hps_window(
    input wire reset_n, hold, grant_valid, input wire [31:0] grant_base,
    input wire fault_clear, output wire [2:0] fault_port,
    output wire fault_no_grant, fault_outside,
    input wire p0_clk, p0_reset, output wire p0_drained,
    input wire [27:0] p0_address, input wire [7:0] p0_burstcount, output wire p0_waitrequest,
    output wire [127:0] p0_readdata, output wire p0_readdatavalid, input wire p0_read,
    input wire [127:0] p0_writedata, input wire [15:0] p0_byteenable, input wire p0_write,
    input wire p1_clk, p1_reset, output wire p1_drained,
    input wire [28:0] p1_address, input wire [7:0] p1_burstcount, output wire p1_waitrequest,
    output wire [63:0] p1_readdata, output wire p1_readdatavalid, input wire p1_read,
    input wire [63:0] p1_writedata, input wire [7:0] p1_byteenable, input wire p1_write,
    input wire p2_clk, p2_reset, output wire p2_drained,
    input wire [28:0] p2_address, input wire [7:0] p2_burstcount, output wire p2_waitrequest,
    output wire [63:0] p2_readdata, output wire p2_readdatavalid, input wire p2_read,
    input wire [63:0] p2_writedata, input wire [7:0] p2_byteenable, input wire p2_write,
    output wire [31:0] m0_address, output wire [7:0] m0_burstcount, output wire m0_read, m0_write,
    output wire [127:0] m0_writedata, output wire [15:0] m0_byteenable,
    input wire m0_waitrequest, input wire [127:0] m0_readdata, input wire m0_readdatavalid,
    output wire [31:0] m1_address, output wire [7:0] m1_burstcount, output wire m1_read, m1_write,
    output wire [63:0] m1_writedata, output wire [7:0] m1_byteenable,
    input wire m1_waitrequest, input wire [63:0] m1_readdata, input wire m1_readdatavalid,
    output wire [31:0] m2_address, output wire [7:0] m2_burstcount, output wire m2_read, m2_write,
    output wire [63:0] m2_writedata, output wire [7:0] m2_byteenable,
    input wire m2_waitrequest, input wire [63:0] m2_readdata, input wire m2_readdatavalid
);
    assign fault_port = 0; assign fault_no_grant = 0; assign fault_outside = 0;
    assign p0_drained = 1; assign p0_waitrequest = 0; assign p0_readdata = 0; assign p0_readdatavalid = 0;
    assign p1_drained = 1; assign p1_waitrequest = 0; assign p1_readdata = 0; assign p1_readdatavalid = 0;
    assign p2_drained = 1; assign p2_waitrequest = 0; assign p2_readdata = 0; assign p2_readdatavalid = 0;
    assign m0_address = 0; assign m0_burstcount = 0; assign m0_read = 0; assign m0_write = 0;
    assign m0_writedata = 0; assign m0_byteenable = 0;
    assign m1_address = 0; assign m1_burstcount = 0; assign m1_read = 0; assign m1_write = 0;
    assign m1_writedata = 0; assign m1_byteenable = 0;
    assign m2_address = 0; assign m2_burstcount = 0; assign m2_read = 0; assign m2_write = 0;
    assign m2_writedata = 0; assign m2_byteenable = 0;
endmodule
module fes_de25_window_arbiter(
    input wire clk, reset,
    input wire [31:0] s0_address, input wire [7:0] s0_burstcount, input wire s0_read, s0_write,
    input wire [127:0] s0_writedata, input wire [15:0] s0_byteenable,
    output wire s0_waitrequest, output wire [127:0] s0_readdata, output wire s0_readdatavalid,
    input wire [31:0] s1_address, input wire [7:0] s1_burstcount, input wire s1_read, s1_write,
    input wire [63:0] s1_writedata, input wire [7:0] s1_byteenable,
    output wire s1_waitrequest, output wire [63:0] s1_readdata, output wire s1_readdatavalid,
    input wire [31:0] s2_address, input wire [7:0] s2_burstcount, input wire s2_read, s2_write,
    input wire [63:0] s2_writedata, input wire [7:0] s2_byteenable,
    output wire s2_waitrequest, output wire [63:0] s2_readdata, output wire s2_readdatavalid,
    output wire [31:0] m_address, output wire [7:0] m_burstcount, output wire m_read, m_write,
    output wire [127:0] m_writedata, output wire [15:0] m_byteenable,
    input wire m_waitrequest, input wire [127:0] m_readdata,
    input wire m_readdatavalid, m_writeresponsevalid, output wire idle
);
    assign s0_waitrequest = 0; assign s0_readdata = 0; assign s0_readdatavalid = 0;
    assign s1_waitrequest = 0; assign s1_readdata = 0; assign s1_readdatavalid = 0;
    assign s2_waitrequest = 0; assign s2_readdata = 0; assign s2_readdatavalid = 0;
    assign m_address = 0; assign m_burstcount = 0; assign m_read = 0; assign m_write = 0;
    assign m_writedata = 0; assign m_byteenable = 0; assign idle = 1;
endmodule
module fes_de25_hps_window_control(
    input wire clk_sys, reset_n, input wire [5:0] address, input wire read, write,
    input wire [3:0] byteenable, input wire [31:0] writedata,
    output wire [31:0] readdata, output wire readdatavalid, writeresponsevalid, waitrequest,
    output wire [1:0] response,
    input wire machine_clk, machine_reset_n, output wire grant_valid,
    output wire [31:0] grant_base, output wire fault_clear,
    input wire machine_drained, machine_held,
    input wire [2:0] fault_port, input wire fault_no_grant, fault_outside
);
    assign readdata = 0; assign readdatavalid = 0; assign writeresponsevalid = 0;
    assign waitrequest = 0; assign response = 0; assign grant_valid = 1;
    assign grant_base = 0; assign fault_clear = 0;
endmodule
module pc386_de25_ata_paged(
    input wire clk, reset, output wire waitrequest, input wire read, write,
    input wire [2:0] address, input wire [15:0] writedata, output wire [15:0] readdata,
    output wire [28:0] disk_address, output wire [7:0] disk_burstcount,
    output wire disk_read, disk_write, output wire [63:0] disk_writedata,
    output wire [7:0] disk_byteenable, input wire disk_waitrequest,
    input wire [63:0] disk_readdata, input wire disk_readdatavalid
);
    assign waitrequest = 0; assign readdata = 0;
    assign disk_address = 0; assign disk_burstcount = 0; assign disk_read = 0;
    assign disk_write = 0; assign disk_writedata = 0; assign disk_byteenable = 0;
endmodule
module pc386_system(
    input wire clk, pixel_clk, pixel_locked, input wire [31:0] gpo,
    input wire [127:0] build_id, output wire [31:0] gpi,
    output reg exec_reset = 0, input wire ddr_hold, p0_reset, p1_reset, p2_reset,
    output wire [27:0] video, output wire signed [15:0] sample, sample_left, sample_right,
    output wire [31:0] status, output wire debug_valid, output wire [7:0] debug_byte,
    output reg display_request = 0, output reg [6:0] display_opcode = 0,
    output reg [7:0] display_index = 0, output reg [15:0] display_argument = 0,
    input wire display_response_valid, display_response_error,
    input wire [15:0] display_response_data, input wire display_quiesced,
    input wire suppress_presenter, compact_index8, beacon_valid, input wire [31:0] beacon_word,
    output wire [27:0] p0_address, output wire [7:0] p0_burstcount, output wire p0_read, p0_write,
    output wire [127:0] p0_writedata, output wire [15:0] p0_byteenable,
    input wire p0_waitrequest, input wire [127:0] p0_readdata, input wire p0_readdatavalid,
    output wire [28:0] p1_address, output wire [7:0] p1_burstcount, output wire p1_read, p1_write,
    output wire [63:0] p1_writedata, output wire [7:0] p1_byteenable,
    input wire p1_waitrequest, input wire [63:0] p1_readdata, input wire p1_readdatavalid,
    output wire [28:0] p2_address, output wire [7:0] p2_burstcount, output wire p2_read, p2_write,
    output wire [63:0] p2_writedata, output wire [7:0] p2_byteenable,
    input wire p2_waitrequest, input wire [63:0] p2_readdata, input wire p2_readdatavalid
);
    assign gpi = 0; assign video = 0; assign sample = 16'sh0000; assign sample_left = 16'sh1234; assign sample_right = -16'sh5678; assign status = 0;
    assign debug_valid = 0; assign debug_byte = 0;
    assign p0_address = 0; assign p0_burstcount = 0; assign p0_read = 0; assign p0_write = 0;
    assign p0_writedata = 0; assign p0_byteenable = 0;
    assign p1_address = 0; assign p1_burstcount = 0; assign p1_read = 0; assign p1_write = 0;
    assign p1_writedata = 0; assign p1_byteenable = 0;
    assign p2_address = 0; assign p2_burstcount = 0; assign p2_read = 0; assign p2_write = 0;
    assign p2_writedata = 0; assign p2_byteenable = 0;
endmodule
module fes_build_id_rom #(
    parameter DEVICE_FAMILY = ""
) (input wire clk, input wire [1:0] word, output wire [31:0] data);
    assign data = 32'd0;
endmodule
module fes_de25_min_session_display #(
    parameter [127:0] BUILD_ID = 128'd0,
    parameter [15:0] PICTURE_LEFT = 16'd0, PICTURE_TOP = 16'd0,
    parameter [15:0] PICTURE_WIDTH = 16'd0, PICTURE_HEIGHT = 16'd0,
    parameter [31:0] FIXED_GRANT_BASE = 32'd0,
    parameter [0:0] COMPLETE_FRAME_ACK = 1'b0
) (
    input wire machine_clk, clk_sys, reset_n, pixel_clk, pixel_reset_n, exec_reset,
    input wire clock_fault, display_ready, stream_ready, crop_960,
    input wire request, input wire [6:0] opcode,
    input wire [7:0] index, input wire [15:0] argument,
    output reg response_valid = 0, output reg response_error = 0, output reg [15:0] response_data = 0,
    output reg quiesced_sys = 1, output wire [27:0] video,
    output wire [23:0] video_rgb, output wire video_de, video_hs, video_vs,
    output reg hdmi_vsync_toggle = 0, output reg hdmi_line16_toggle = 0,
    output reg ui_active = 0, output wire locked, faulted,
    input wire [6:0] address, input wire read, write, input wire [3:0] byteenable,
    input wire [31:0] writedata, output wire [31:0] readdata,
    output wire readdatavalid, writeresponsevalid, output wire [1:0] response, output wire waitrequest,
    output wire [31:0] avm_address, output wire [6:0] avm_burstcount, output wire avm_read,
    output wire [15:0] avm_byteenable, input wire avm_waitrequest,
    input wire [127:0] avm_readdata, input wire avm_readdatavalid, input wire [1:0] avm_response
);
    assign video_rgb = 0; assign video_de = 0; assign video_hs = 0; assign video_vs = 0;
    assign video = 28'h8000000; assign locked = 1; assign faulted = 0;
    assign readdata = 0; assign readdatavalid = 0; assign writeresponsevalid = 0;
    assign response = 0; assign waitrequest = 0; assign avm_address = 0;
    assign avm_burstcount = 0; assign avm_read = 0; assign avm_byteenable = 0;
endmodule
"""
        tb_cpp = r"""
#include "Vfes_de25_pc386_standard.h"
#include "Vfes_de25_pc386_standard___024root.h"
#include "verilated.h"
#include <cstdint>
#include <cstdio>
#include <cstdlib>

static void require(bool cond, const char* msg) {
    if (!cond) {
        std::fprintf(stderr, "FAIL standard_tb: %s\n", msg);
        std::exit(1);
    }
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    Vfes_de25_pc386_standard dut;
    auto* r = dut.rootp;
    dut.clk_sys = 0; dut.machine_clk = 0; dut.pixel_clk = 0;
    dut.reset_n = 1; dut.scanout_reset_n = 1; dut.pixel_reset_n = 1; dut.machine_reset_n = 1;
    dut.video_ready = 1; dut.stream_ready = 1; dut.clock_fault = 0;
    auto tick = [&](unsigned n = 1) {
        for (unsigned i = 0; i < n; ++i) {
            dut.machine_clk = 0; dut.clk_sys = 0; dut.pixel_clk = 0; dut.eval();
            dut.machine_clk = 1; dut.clk_sys = 1; dut.pixel_clk = 1; dut.eval();
        }
    };
    auto send = [&](uint8_t op, uint8_t idx, uint16_t arg, bool* out_err, uint16_t* out_data) {
        r->fes_de25_pc386_standard__DOT__system__DOT__display_opcode = op;
        r->fes_de25_pc386_standard__DOT__system__DOT__display_index = idx;
        r->fes_de25_pc386_standard__DOT__system__DOT__display_argument = arg;
        r->fes_de25_pc386_standard__DOT__system__DOT__display_request = 1;
        bool seen_valid = false;
        for (unsigned t = 0; t < 10; ++t) {
            tick();
            if (r->fes_de25_pc386_standard__DOT__display_mux_response_valid) {
                seen_valid = true;
                *out_err = r->fes_de25_pc386_standard__DOT__display_mux_response_error != 0;
                *out_data = r->fes_de25_pc386_standard__DOT__display_mux_response_data;
                break;
            }
        }
        r->fes_de25_pc386_standard__DOT__system__DOT__display_request = 0;
        tick(2);
        require(seen_valid, "display_mux_response_valid did not assert");
    };

    tick(4);
    // 1. Tenfoot/room overlay (ui_active=1, display_quiesced=0) WITHOUT CPU HDMI ownership keeps suppress_presenter=0.
    r->fes_de25_pc386_standard__DOT__display__DOT__quiesced_sys = 0;
    r->fes_de25_pc386_standard__DOT__display__DOT__ui_active = 1;
    tick(6);
    require(r->fes_de25_pc386_standard__DOT__suppress_presenter_sys == 0,
            "ui_active alone must not suppress presenter (Tenfoot overlay visibility)");

    // 2. MENU_CONTROL(1, 1) rejected with INVALID_STATE (4) while display_quiesced=1.
    r->fes_de25_pc386_standard__DOT__display__DOT__quiesced_sys = 1;
    bool err = false; uint16_t data = 0;
    send(0x14, 1, 1, &err, &data);
    require(err && data == 4, "MENU_CONTROL(1,1) must reject with INVALID_STATE while quiesced");
    tick(6);
    require(r->fes_de25_pc386_standard__DOT__suppress_presenter_sys == 0,
            "rejected enable must not assert suppress_presenter");

    // 3. Invalid arguments return INVALID_ARGUMENT (3).
    r->fes_de25_pc386_standard__DOT__display__DOT__quiesced_sys = 0;
    send(0x14, 1, 2, &err, &data);
    require(err && data == 3, "MENU_CONTROL(1,2) must reject with INVALID_ARGUMENT");
    send(0x14, 1, 4, &err, &data);
    require(err && data == 3, "MENU_CONTROL(1,4) must reject with INVALID_ARGUMENT");

    // 4. MENU_CONTROL(1, 3) claims scanout with compact index8 enabled.
    send(0x14, 1, 3, &err, &data);
    require(!err && data == 0, "MENU_CONTROL(1,3) failed on active session display");
    tick(6);
    require(r->fes_de25_pc386_standard__DOT__suppress_presenter_sys == 1,
            "suppress_presenter_sys did not assert for MENU_CONTROL(1,3)");
    require(r->fes_de25_pc386_standard__DOT__cpu_hdmi_compact_index8 == 1,
            "cpu_hdmi_compact_index8 did not assert for MENU_CONTROL(1,3)");
    require(r->fes_de25_pc386_standard__DOT__crop_960_sys == 0,
            "crop_960_sys must stay 0 for MENU_CONTROL(1,3)");

    // 4a. MENU_CONTROL(1, 7) enables crop_960 alongside compact index8, even before ui_active rises.
    r->fes_de25_pc386_standard__DOT__display__DOT__ui_active = 0;
    send(0x14, 1, 7, &err, &data);
    require(!err && data == 0, "MENU_CONTROL(1,7) failed on active session display");
    tick(6);
    require(r->fes_de25_pc386_standard__DOT__cpu_hdmi_compact_index8 == 1,
            "cpu_hdmi_compact_index8 did not assert for MENU_CONTROL(1,7)");
    require(r->fes_de25_pc386_standard__DOT__crop_960_sys == 1,
            "crop_960_sys did not assert for MENU_CONTROL(1,7) with ui_active=0");
    require(r->fes_de25_pc386_standard__DOT__suppress_presenter_sys == 0,
            "suppress_presenter_sys must wait for ui_active=1");
    r->fes_de25_pc386_standard__DOT__display__DOT__ui_active = 1;
    tick(6);
    require(r->fes_de25_pc386_standard__DOT__suppress_presenter_sys == 1,
            "suppress_presenter_sys did not assert after ui_active=1");

    // 4a2. MENU_CONTROL(1, 5) keeps crop_960 and clears compact index8.
    send(0x14, 1, 5, &err, &data);
    require(!err && data == 0, "MENU_CONTROL(1,5) failed on active session display");
    tick(6);
    require(r->fes_de25_pc386_standard__DOT__crop_960_sys == 1,
            "crop_960_sys did not stay 1 for MENU_CONTROL(1,5)");
    require(r->fes_de25_pc386_standard__DOT__cpu_hdmi_compact_index8 == 0,
            "cpu_hdmi_compact_index8 did not clear for MENU_CONTROL(1,5)");

    // 4b. MENU_CONTROL(1, 1) keeps scanout claimed and clears compact index8 and crop_960.
    send(0x14, 1, 1, &err, &data);
    require(!err && data == 0, "MENU_CONTROL(1,1) failed on active session display");
    tick(6);
    require(r->fes_de25_pc386_standard__DOT__suppress_presenter_sys == 1,
            "suppress_presenter_sys did not assert for CPU HDMI");
    require(r->fes_de25_pc386_standard__DOT__cpu_hdmi_compact_index8 == 0,
            "cpu_hdmi_compact_index8 did not clear for MENU_CONTROL(1,1)");
    require(r->fes_de25_pc386_standard__DOT__crop_960_sys == 0,
            "crop_960_sys did not clear for MENU_CONTROL(1,1)");

    // 5. MENU_CONTROL(1, 0) clears all three flags even if quiesced.
    send(0x14, 1, 7, &err, &data);
    require(!err && data == 0, "MENU_CONTROL(1,7) re-enable failed");
    tick(6);
    require(r->fes_de25_pc386_standard__DOT__cpu_hdmi_compact_index8 == 1,
            "cpu_hdmi_compact_index8 did not re-enable");
    require(r->fes_de25_pc386_standard__DOT__crop_960_sys == 1,
            "crop_960_sys did not re-enable");
    r->fes_de25_pc386_standard__DOT__display__DOT__quiesced_sys = 1;
    send(0x14, 1, 0, &err, &data);
    require(!err && data == 0, "MENU_CONTROL(1,0) must always succeed");
    tick(6);
    require(r->fes_de25_pc386_standard__DOT__suppress_presenter_sys == 0,
            "MENU_CONTROL(1,0) did not clear suppress_presenter_sys");
    require(r->fes_de25_pc386_standard__DOT__cpu_hdmi_compact_index8 == 0,
            "MENU_CONTROL(1,0) did not clear cpu_hdmi_compact_index8");
    require(r->fes_de25_pc386_standard__DOT__crop_960_sys == 0,
            "MENU_CONTROL(1,0) did not clear crop_960_sys");

    // 6. Display quiescing automatically clears ownership, compact index8, and crop_960.
    r->fes_de25_pc386_standard__DOT__display__DOT__quiesced_sys = 0;
    send(0x14, 1, 7, &err, &data);
    tick(6);
    require(r->fes_de25_pc386_standard__DOT__suppress_presenter_sys == 1, "re-enable failed");
    require(r->fes_de25_pc386_standard__DOT__cpu_hdmi_compact_index8 == 1, "compact re-enable failed");
    require(r->fes_de25_pc386_standard__DOT__crop_960_sys == 1, "crop re-enable failed");
    r->fes_de25_pc386_standard__DOT__display__DOT__quiesced_sys = 1;
    tick(6);
    require(r->fes_de25_pc386_standard__DOT__suppress_presenter_sys == 0,
            "quiesce did not auto-clear suppress_presenter_sys");
    require(r->fes_de25_pc386_standard__DOT__cpu_hdmi_compact_index8 == 0,
            "quiesce did not auto-clear cpu_hdmi_compact_index8");
    require(r->fes_de25_pc386_standard__DOT__crop_960_sys == 0,
            "quiesce did not auto-clear crop_960_sys");

    // 7. Beacon toggles from display propagate into machine_clk beacon_valid/beacon_word.
    r->fes_de25_pc386_standard__DOT__display__DOT__hdmi_vsync_toggle = 1;
    bool saw_vsync = false;
    for (unsigned t = 0; t < 6; ++t) {
        tick(1);
        if (r->fes_de25_pc386_standard__DOT__beacon_valid &&
            (r->fes_de25_pc386_standard__DOT__beacon_word & 0x3ffu) == 725u) {
            saw_vsync = true;
            break;
        }
    }
    require(saw_vsync, "hdmi_vsync_toggle did not drive beacon_v=725");
    r->fes_de25_pc386_standard__DOT__display__DOT__hdmi_line16_toggle = 1;
    bool saw_line16 = false;
    for (unsigned t = 0; t < 6; ++t) {
        tick(1);
        if (r->fes_de25_pc386_standard__DOT__beacon_valid &&
            (r->fes_de25_pc386_standard__DOT__beacon_word & 0x3ffu) == 0u) {
            saw_line16 = true;
            break;
        }
    }
    require(saw_line16, "hdmi_line16_toggle did not reset beacon_v=0");
    require(static_cast<uint16_t>(dut.audio_left) == 0x1234u, "audio_left did not pass through sample_left");
    require(static_cast<uint16_t>(dut.audio_right) == 0xa988u, "audio_right did not pass through sample_right");

    std::puts("PASS standard wrapper explicit CPU HDMI suppress_presenter");
    return 0;
}
"""
        with tempfile.TemporaryDirectory(prefix='de25-ll-std-') as tmp:
            work = Path(tmp)
            stub_v = work / 'stubs.sv'
            stub_v.write_text(stubs)
            cpp = work / 'standard_tb.cpp'
            cpp.write_text(tb_cpp)
            mdir = work / 'obj'
            subprocess.run([
                'verilator', *lint_config(), '--cc', '--exe', '--build', '-O2', '-Wall', '-Wno-DECLFILENAME',
                '-Wno-UNUSEDSIGNAL', '-Wno-UNUSEDPARAM', '--public-flat-rw', '--top-module', 'fes_de25_pc386_standard',
                '--Mdir', str(mdir),
                str(PC386 / 'fes_de25_pc386_standard.v'),
                str(stub_v), str(cpp),
            ], check=True)
            res = subprocess.run([str(mdir / 'Vfes_de25_pc386_standard')], check=True, capture_output=True, text=True)
            self.assertIn('PASS standard wrapper explicit CPU HDMI suppress_presenter', res.stdout)

    def test_vga_scanout_compact_index8_palette_and_fallback(self):
        derive = load(PC386 / 'derive.py', 'test_low_latency_derive_compact_index8')
        tb_cpp = r"""
#include "Vpc386_vga_scanout.h"
#include "Vpc386_vga_scanout___024root.h"
#include "verilated.h"
#include <array>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <deque>
#include <vector>

static void require(bool cond, const char* msg) {
    if (!cond) {
        std::fprintf(stderr, "FAIL compact_index8_tb: %s\n", msg);
        std::exit(1);
    }
}

static uint32_t fvi1_expanded_crc(const std::vector<uint64_t>& words, uint32_t width, uint32_t height) {
    uint32_t crc = 0xffffffffu;
    for (uint32_t y = 0; y < height; ++y) {
        for (uint32_t x = 0; x < width; ++x) {
            uint64_t fvi_word = words[y * 100u + (x >> 3)];
            uint8_t idx = uint8_t((fvi_word >> (8u * (x & 7u))) & 0xffu);
            uint64_t pal_word = words[0x3ff00u + (idx >> 1)];
            uint32_t px = uint32_t((pal_word >> (32u * (idx & 1u))) & 0xffffffffu);
            for (int b = 0; b < 4; ++b) {
                crc ^= (px >> (8 * b)) & 0xffu;
                for (int i = 0; i < 8; ++i) crc = (crc >> 1) ^ ((crc & 1u) ? 0xedb88320u : 0u);
            }
        }
    }
    return ~crc;
}

struct CapturedFrame {
    std::array<std::vector<uint64_t>, 0x40000> unused;
};

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    Vpc386_vga_scanout dut;
    dut.clk = 0; dut.reset = 1; dut.system_clocks = 0; dut.misc = 0; dut.video_enable = 1;
    dut.crtc_written = 1; dut.seq_reset = 3; dut.seq_clocking = 1; dut.char_map = 0; dut.shift_mode = 0;
    dut.graphics = 1; dut.crtc0 = 44; dut.crtc1 = 39; dut.crtc6 = 52; dut.crtc7 = 0; dut.crtc8 = 0;
    dut.crtc9 = 0; dut.crtc10 = 0; dut.crtc11 = 0; dut.crtc12 = 0; dut.crtc13 = 0; dut.crtc14 = 0;
    dut.crtc15 = 0; dut.crtc16 = 49; dut.crtc17 = 0; dut.crtc18 = 47; dut.crtc19 = 40; dut.crtc20 = 0;
    dut.crtc23 = 0; dut.crtc24 = 255; dut.attr_pas = 1; dut.attr_mode = 0; dut.overscan = 0;
    dut.plane_enable = 15; dut.pel_pan = 0; dut.color_select = 0; dut.pel_mask = 0xff; dut.palette_value = 0;
    dut.dac_write = 0; dut.dac_write_index = 0; dut.dac_write_data = 0; dut.dac_8bit = 0;
    dut.dac_read_index = 0; dut.dac_read_cycle = 0; dut.vbe_enabled = 0; dut.vbe_bpp = 8; dut.vbe_xres = 0;
    dut.vbe_yres = 0; dut.vbe_line_offset = 0; dut.vbe_start = 0; dut.fetch_grant = 0; dut.fetch_valid = 0;
    dut.fetch_data = 0; dut.font_shadow_data = 0; dut.cap_waitrequest = 0; dut.present_buffer = 0;
    dut.compact_index8 = 0; dut.beacon_valid = 0; dut.beacon_word = 0;

    const uint32_t kCapBase = 0x06140000u;
    const uint32_t kMagicFvc1 = 0x31435646u;
    const uint32_t kMagicFvi1 = 0x31495646u;

    struct SlotMem {
        std::vector<uint64_t> words = std::vector<uint64_t>(0x40000u, 0ull);
        uint32_t commit_count = 0;
        uint32_t format_magic = 0;
        uint32_t format_token = 0;
        uint32_t sig_crc = 0;
        uint32_t sig_magic = 0;
        uint32_t dims = 0;
    };
    std::array<SlotMem, 3> slots;

    uint32_t burst_left = 0, burst_addr = 0;
    uint32_t committed_frames = 0;
    int last_committed_slot = -1;
    struct PendingFetch { uint64_t ready_cyc; uint64_t beat; };
    std::deque<PendingFetch> fetch_q;
    bool inject_midframe_dac_write = false;
    bool midframe_dac_pulsed = false;
    uint32_t dac_pulse_cyc = 0;
    bool blank_on_next_commit = false;
    bool inject_midframe_unblank = false;
    bool midframe_unblank_done = false;

    auto tick = [&](uint64_t cyc) {
        dut.clk = 0;
        dut.system_clocks = cyc;
        const bool had_fetch = !fetch_q.empty() && cyc >= fetch_q.front().ready_cyc;
        dut.fetch_valid = had_fetch ? 1 : 0;
        if (had_fetch) {
            dut.fetch_data = 0x0123456789abcdefull ^ (fetch_q.front().beat * 0x0101010101010101ull);
        }
        dut.fetch_grant = 0;
        dut.eval();
        dut.fetch_grant = (!dut.reset && dut.fetch_request) ? 1 : 0;
        dut.palette_value = dut.palette_index;
        dut.eval();
        const uint32_t accepted_burst = dut.fetch_grant ? dut.fetch_burst : 0u;
        const uint64_t accepted_base = dut.fetch_beat;
        if (!dut.reset && dut.cap_write && !dut.cap_waitrequest) {
            if (burst_left == 0) {
                burst_left = dut.cap_burstcount;
                burst_addr = dut.cap_address;
            } else {
                burst_addr += 1;
            }
            uint32_t off = burst_addr - kCapBase;
            uint32_t slot = off >> 18;
            uint32_t word = off & 0x3ffffu;
            if (slot < 3) {
                slots[slot].words[word] = dut.cap_writedata;
                if (inject_midframe_dac_write && !midframe_dac_pulsed && word >= 16u && word < 40u) {
                    dac_pulse_cyc = 1;
                }
                if (inject_midframe_unblank && !midframe_unblank_done && word >= 100u && word < 0x3ff00u) {
                    dut.video_enable = 1;
                    midframe_unblank_done = true;
                }
                if (word == 0x3fff8u && dut.cap_writedata != 0) {
                    slots[slot].dims = uint32_t(dut.cap_writedata >> 32);
                    slots[slot].commit_count++;
                    last_committed_slot = int(slot);
                    committed_frames++;
                    if (blank_on_next_commit) {
                        dut.video_enable = 0;
                        blank_on_next_commit = false;
                    }
                } else if (word == 0x3fffau) {
                    slots[slot].sig_magic = uint32_t(dut.cap_writedata & 0xffffffffu);
                    slots[slot].sig_crc = uint32_t(dut.cap_writedata >> 32);
                } else if (word == 0x3fffdu) {
                    slots[slot].format_token = uint32_t(dut.cap_writedata & 0xffffffffu);
                    slots[slot].format_magic = uint32_t(dut.cap_writedata >> 32);
                }
            }
            --burst_left;
        }
        dut.clk = 1;
        dut.eval();
        if (had_fetch) fetch_q.pop_front();
        for (uint32_t b = 0; b < accepted_burst; ++b)
            fetch_q.push_back({cyc + 4u + b, accepted_base + b});
    };

    uint64_t cyc = 0;
    for (int i = 0; i < 16; ++i) tick(cyc++);
    dut.reset = 0;

    // Program distinct non-zero 6-bit RGB DAC entries for indices 0..15 (stored in [23:18],[15:10],[7:2]).
    for (uint8_t i = 0; i < 16; ++i) {
        dut.dac_write = 1;
        dut.dac_write_index = i;
        uint32_t r = (i * 4u + 3u) & 0x3fu;
        uint32_t g = (63u - i * 3u) & 0x3fu;
        uint32_t b = (i * 3u + 7u) & 0x3fu;
        dut.dac_write_data = (r << 18) | (g << 10) | (b << 2);
        tick(cyc++);
    }
    dut.dac_write = 0;

    // 0. Discard Frame 0 warmup after reset (line 0 starts before slot_done populates).
    uint32_t prev_commits = committed_frames;
    while (committed_frames == prev_commits && cyc < 300000) tick(cyc++);
    require(committed_frames == prev_commits + 1, "warmup frame did not commit");

    // 1. Capture baseline FVC1 frame (compact_index8 = 0).
    prev_commits = committed_frames;
    while (committed_frames == prev_commits && cyc < 450000) tick(cyc++);
    require(committed_frames == prev_commits + 1, "baseline FVC1 frame did not commit");
    SlotMem fvc1 = slots[last_committed_slot];
    require(fvc1.format_magic == kMagicFvc1, "baseline frame FORMAT magic != FVC1");
    require(fvc1.sig_magic == kMagicFvc1, "baseline frame SIGNATURE magic != FVC1");

    // 2. Enable compact_index8 = 1 and capture FVI1 frame on same pixel pattern.
    dut.compact_index8 = 1;
    prev_commits = committed_frames;
    while (committed_frames == prev_commits && cyc < 600000) tick(cyc++);
    require(committed_frames == prev_commits + 1, "FVI1 frame did not commit");
    SlotMem fvi1 = slots[last_committed_slot];
    require(fvi1.format_magic == kMagicFvi1, "compact frame FORMAT magic != FVI1");
    require(fvi1.sig_magic == kMagicFvi1, "compact frame SIGNATURE magic != FVI1");
    require(fvi1.dims == fvc1.dims, "FVI1 dims mismatch FVC1");
    require(fvi1.sig_crc == fvc1.sig_crc, "FVI1 SIGNATURE CRC32 != FVC1 CRC32");

    // Verify FVI1 palette-expanded pixels match FVC1 bit-for-bit and contain non-zero pixels!
    uint32_t width = fvi1.dims & 0x3ffu;
    uint32_t height = (fvi1.dims >> 16) & 0x3ffu;
    require(width > 0 && height > 0, "invalid captured frame dimensions");
    uint32_t nonzero_px = 0;
    for (uint32_t y = 0; y < height; ++y) {
        for (uint32_t x = 0; x < width; ++x) {
            uint64_t fvi_word = fvi1.words[y * 100u + (x >> 3)];
            uint8_t idx = uint8_t((fvi_word >> (8u * (x & 7u))) & 0xffu);
            uint64_t pal_word = fvi1.words[0x3ff00u + (idx >> 1)];
            uint32_t pal_px = uint32_t((pal_word >> (32u * (idx & 1u))) & 0xffffffffu);

            uint64_t fvc_word = fvc1.words[y * 400u + (x >> 1)];
            uint32_t fvc_px = uint32_t((fvc_word >> (32u * (x & 1u))) & 0xffffffffu);
            if (pal_px != 0) ++nonzero_px;
            if (pal_px != fvc_px) {
                std::fprintf(stderr, "MISMATCH (%u,%u) idx=%u pal=0x%08x fvc=0x%08x\n",
                             x, y, idx, pal_px, fvc_px);
                return 1;
            }
        }
    }
    require(nonzero_px > 0, "all captured pixels were zero");

    // 3. Inject scanline-0 dac_write -> in-flight FVI1 MUST commit cleanly with frozen SOF palette
    //    and bit-exact CRC32, and the next frame commits as FVC1 (63-frame cooldown).
    inject_midframe_dac_write = true;
    prev_commits = committed_frames;
    while (committed_frames == prev_commits && cyc < 900000) {
        if (dac_pulse_cyc == 1 && !midframe_dac_pulsed) {
            dut.dac_write = 1;
            dut.dac_write_index = 1;
            dut.dac_write_data = 0x3ffffu;
            midframe_dac_pulsed = true;
            dac_pulse_cyc = 2;
        } else {
            dut.dac_write = 0;
        }
        tick(cyc++);
    }
    dut.dac_write = 0;
    inject_midframe_dac_write = false;
    require(midframe_dac_pulsed, "line-0 dac_write was not injected");
    require(committed_frames == prev_commits + 1, "in-flight FVI1 frame did not commit after line-0 dac_write");
    SlotMem inflight_dac = slots[last_committed_slot];
    require(inflight_dac.format_magic == kMagicFvi1, "in-flight frame aborted instead of staying FVI1 on dac_write");
    require(inflight_dac.sig_magic == kMagicFvi1, "in-flight frame SIGNATURE magic != FVI1 on dac_write");
    require(inflight_dac.sig_crc == fvc1.sig_crc, "in-flight FVI1 CRC32 drifted from frozen SOF palette");
    require(inflight_dac.sig_crc == fvi1_expanded_crc(inflight_dac.words, width, height),
            "in-flight FVI1 DDR pixels/palette CRC32 mismatch");
    prev_commits = committed_frames;
    while (committed_frames == prev_commits && cyc < 1100000) tick(cyc++);
    require(committed_frames == prev_commits + 1, "fallback FVC1 frame did not commit");
    SlotMem fallback = slots[last_committed_slot];
    require(fallback.format_magic == kMagicFvc1, "frame after line-0 dac_write did not fall back to FVC1 FORMAT");
    require(fallback.sig_magic == kMagicFvc1, "frame after line-0 dac_write did not fall back to FVC1 SIGNATURE");
    require(fallback.sig_crc != inflight_dac.sig_crc, "post-dac FVC1 did not reflect updated DAC entry");

    // 4. After the 63-frame midframe_fallback cooldown expires, clean frames return to FVI1
    //    with the synced updated palette and bit-exact CRC32; setting compact_index8=0 reverts to FVC1.
    for (int f = 0; f < 66; ++f) {
        prev_commits = committed_frames;
        while (committed_frames == prev_commits && cyc < 3000000) tick(cyc++);
        require(committed_frames == prev_commits + 1, "cooldown frame did not commit");
        if (slots[last_committed_slot].format_magic == kMagicFvi1) break;
    }
    SlotMem recovered = slots[last_committed_slot];
    require(recovered.format_magic == kMagicFvi1, "clean frame did not recover FVI1");
    require(recovered.sig_crc == fallback.sig_crc, "recovered FVI1 did not sync updated palette");
    require(recovered.sig_crc == fvi1_expanded_crc(recovered.words, width, height),
            "recovered FVI1 DDR pixels/palette CRC32 mismatch");

    dut.compact_index8 = 0;
    // Allow at most one in-flight frame already opened with compact_index8=1 to settle.
    for (int f = 0; f < 2; ++f) {
        prev_commits = committed_frames;
        while (committed_frames == prev_commits && cyc < 3200000) tick(cyc++);
        require(committed_frames == prev_commits + 1, "revert frame did not commit");
    }
    require(slots[last_committed_slot].format_magic == kMagicFvc1, "compact_index8=0 did not revert to FVC1");

    // 5. Re-enable compact_index8=1, blank at COMMIT so next frame opens with sof_black=1,
    //    then unblank mid-frame (b_black=0 != sof_black): in-flight FVI1 aborts and next commit is non-black FVC1.
    dut.compact_index8 = 1;
    for (int f = 0; f < 3; ++f) {
        prev_commits = committed_frames;
        while (committed_frames == prev_commits && cyc < 3400000) tick(cyc++);
        require(committed_frames == prev_commits + 1, "re-enable FVI1 frame did not commit");
        if (slots[last_committed_slot].format_magic == kMagicFvi1) break;
    }
    require(slots[last_committed_slot].format_magic == kMagicFvi1, "re-enabled frame did not return to FVI1");

    blank_on_next_commit = true;
    prev_commits = committed_frames;
    while (committed_frames == prev_commits && cyc < 3600000) tick(cyc++);
    require(committed_frames == prev_commits + 1, "pre-blank frame did not commit");
    // Now commit an all-black FVI1 frame so sof_black=1 across a full frame without false fallback.
    prev_commits = committed_frames;
    while (committed_frames == prev_commits && cyc < 3800000) tick(cyc++);
    require(committed_frames == prev_commits + 1, "blank FVI1 frame did not commit");
    require(slots[last_committed_slot].format_magic == kMagicFvi1, "blank frame did not stay FVI1");

    inject_midframe_unblank = true;
    prev_commits = committed_frames;
    while (committed_frames == prev_commits && cyc < 4100000) tick(cyc++);
    inject_midframe_unblank = false;
    require(midframe_unblank_done, "mid-frame unblank was not injected");
    require(committed_frames == prev_commits + 1, "in-flight blank FVI1 frame did not commit");
    SlotMem inflight_blank = slots[last_committed_slot];
    require(inflight_blank.format_magic == kMagicFvi1, "mid-frame unblank aborted in-flight blank FVI1");
    require(inflight_blank.sig_crc == fvi1_expanded_crc(inflight_blank.words, width, height),
            "in-flight blank FVI1 CRC32 mismatch");
    prev_commits = committed_frames;
    while (committed_frames == prev_commits && cyc < 4300000) tick(cyc++);
    require(committed_frames == prev_commits + 1, "unblank fallback FVC1 frame did not commit");
    SlotMem unblank_fb = slots[last_committed_slot];
    require(unblank_fb.format_magic == kMagicFvc1, "frame after mid-frame unblank did not fall back to FVC1 FORMAT");
    require(unblank_fb.sig_magic == kMagicFvc1, "frame after mid-frame unblank did not fall back to FVC1 SIGNATURE");
    uint32_t unblank_nz = 0;
    for (uint32_t y = 0; y < height; ++y) {
        for (uint32_t x = 0; x < width; ++x) {
            uint64_t fvc_word = unblank_fb.words[y * 400u + (x >> 1)];
            uint32_t fvc_px = uint32_t((fvc_word >> (32u * (x & 1u))) & 0xffffffffu);
            if (fvc_px != 0) ++unblank_nz;
        }
    }
    require(unblank_nz > 0, "post-unblank FVC1 frame had all-zero pixels");

    std::printf("PASS compact FVI1 palette %ux%u bit-exact + line-0 dac / unblank fallback + revert\n",
                width, height);
    return 0;
}
"""
        with tempfile.TemporaryDirectory(prefix='de25-ll-index8-') as tmp:
            work = Path(tmp)
            derived = work / 'pc386_vga_scanout.sv'
            derived.write_bytes(derive.retarget_vga_scanout(
                (ROOT / 'cores/fes-pc386/rtl/pc386_vga_scanout.sv').read_bytes())[0])
            cpp = work / 'index8_tb.cpp'
            cpp.write_text(tb_cpp)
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
            self.assertIn('PASS compact FVI1 palette', res.stdout)

    def test_menu_video_crop_960_active_box_and_switch(self):
        display = load(ROOT / 'boards/de25nano/display/build.py', 'test_low_latency_crop_display')
        tb_cpp = r"""
#include "Vfes_menu_video.h"
#include "verilated.h"
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <deque>
#include <vector>

static void require(bool cond, const char* msg) {
    if (!cond) {
        std::fprintf(stderr, "FAIL crop_tb: %s\n", msg);
        std::exit(1);
    }
}

static inline uint32_t packed_crop_px(uint32_t slot, uint32_t x, uint32_t y) {
    uint32_t idx = y * 960u + x;
    uint8_t r = uint8_t((x + slot * 31u + 17u) & 0xffu);
    uint8_t g = uint8_t((y + slot * 53u + 29u) & 0xffu);
    uint8_t b = uint8_t((idx ^ (idx >> 8) ^ (slot * 0x5au)) & 0xffu);
    return 0xff000000u | (uint32_t(r) << 16) | (uint32_t(g) << 8) | b;
}

static inline uint32_t full_px(uint32_t slot, uint32_t x, uint32_t y) {
    uint8_t r = uint8_t(((x ^ 0x44u) + slot * 19u + 7u) & 0xffu);
    uint8_t g = uint8_t((y + 91u) & 0xffu);
    uint8_t b = uint8_t((x + y + 11u) & 0xffu);
    return 0x80000000u | (uint32_t(r) << 16) | (uint32_t(g) << 8) | b;
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    Vfes_menu_video dut;
    dut.clk = 0; dut.rst = 1; dut.enable = 1; dut.quiesce = 0;
    dut.presentation_ready = 1;
    dut.window_base = 0x20000000u; dut.window_base_valid = 1;
    dut.raster_h = 0; dut.raster_v = 0;
    dut.submit_valid = 0; dut.submit_slot = 0; dut.submit_sequence = 0;
    dut.crop_960 = 1;
    dut.waitrequest = 0; dut.readdatavalid = 0; dut.response = 0;
    for (int i = 0; i < 4; ++i) dut.readdata[i] = 0;

    std::deque<uint32_t> pending_addrs;
    uint32_t h = 0, v = 720;
    uint64_t frame_beats = 0;

    auto step_frame = [&](bool expect_crop, uint32_t expected_slot, bool check_pixels) {
        frame_beats = 0;
        uint64_t checked_active = 0, checked_pillarbox = 0;
        for (uint32_t cyc = 0; cyc < 1650u * 750u; ++cyc) {
            dut.clk = 0;
            dut.raster_h = h;
            dut.raster_v = v;
            dut.readdatavalid = 0;
            if (!pending_addrs.empty()) {
                uint32_t word_addr = pending_addrs.front();
                pending_addrs.pop_front();
                uint32_t slot_words = word_addr - (0x20000000u >> 4);
                uint32_t slot = slot_words >> 18;
                uint32_t beat = slot_words & 0x3ffffu;
                for (uint32_t lane = 0; lane < 4; ++lane) {
                    uint32_t px_idx = beat * 4u + lane;
                    uint32_t px = 0;
                    if (slot == 0) {
                        uint32_t px_y = px_idx / 960u;
                        uint32_t px_x = px_idx % 960u;
                        px = (px_y < 720u) ? packed_crop_px(slot, px_x, px_y) : 0u;
                    } else {
                        uint32_t px_y = px_idx / 1280u;
                        uint32_t px_x = px_idx % 1280u;
                        px = (px_y < 720u) ? full_px(slot, px_x, px_y) : 0u;
                    }
                    dut.readdata[lane] = px;
                }
                dut.readdatavalid = 1;
            }
            dut.eval();
            if (dut.read && !dut.waitrequest) {
                frame_beats += dut.burstcount;
                for (uint32_t b = 0; b < dut.burstcount; ++b) {
                    pending_addrs.push_back(dut.address + b);
                }
            }
            if (check_pixels && v < 720u && h < 1280u) {
                require(dut.de == 1, "DE expected in active raster");
                if (expect_crop) {
                    if (h < 160u || h >= 1120u) {
                        require(dut.rgb == 0u && dut.alpha == 0xffu, "crop pillarbox must output black with opaque alpha");
                        ++checked_pillarbox;
                    } else {
                        uint32_t exp = packed_crop_px(expected_slot, h - 160u, v);
                        require(dut.rgb == (exp & 0xffffffu) && dut.alpha == ((exp >> 24) & 0xffu),
                                "crop active-box pixel mismatch");
                        ++checked_active;
                    }
                } else {
                    uint32_t exp = full_px(expected_slot, h, v);
                    require(dut.rgb == (exp & 0xffffffu) && dut.alpha == ((exp >> 24) & 0xffu),
                            "full-frame pixel mismatch");
                    ++checked_active;
                }
            }
            dut.clk = 1;
            dut.eval();
            if (++h == 1650u) { h = 0; if (++v == 750u) v = 0; }
        }
        require(dut.underflows == 0, "unexpected scanout underflows");
        if (check_pixels) {
            if (expect_crop) {
                require(checked_active == 960u * 720u && checked_pillarbox == 320u * 720u, "checked count mismatch (crop)");
            } else {
                require(checked_active == 1280u * 720u, "checked count mismatch (full)");
            }
        }
    };

    for (int i = 0; i < 8; ++i) { dut.clk = 0; dut.eval(); dut.clk = 1; dut.eval(); }
    dut.rst = 0;

    auto submit_wait = [&](bool crop, uint32_t slot, uint32_t seq) {
        dut.crop_960 = crop ? 1 : 0;
        dut.submit_valid = 1;
        dut.submit_slot = slot;
        dut.submit_sequence = seq;
        for (uint32_t guard = 0; guard < 1650u * 750u * 2u; ++guard) {
            dut.clk = 0;
            dut.raster_h = h;
            dut.raster_v = v;
            dut.readdatavalid = 0;
            if (!pending_addrs.empty()) {
                uint32_t word_addr = pending_addrs.front();
                pending_addrs.pop_front();
                uint32_t slot_words = word_addr - (0x20000000u >> 4);
                uint32_t s = slot_words >> 18;
                uint32_t beat = slot_words & 0x3ffffu;
                for (uint32_t lane = 0; lane < 4; ++lane) {
                    uint32_t px_idx = beat * 4u + lane;
                    uint32_t px = 0;
                    if (s == 0) {
                        uint32_t px_y = px_idx / 960u;
                        uint32_t px_x = px_idx % 960u;
                        px = (px_y < 720u) ? packed_crop_px(s, px_x, px_y) : 0u;
                    } else {
                        uint32_t px_y = px_idx / 1280u;
                        uint32_t px_x = px_idx % 1280u;
                        px = (px_y < 720u) ? full_px(s, px_x, px_y) : 0u;
                    }
                    dut.readdata[lane] = px;
                }
                dut.readdatavalid = 1;
            }
            if (dut.read && !dut.waitrequest) {
                for (uint32_t b = 0; b < dut.burstcount; ++b) pending_addrs.push_back(dut.address + b);
            }
            dut.eval();
            bool accepted = (dut.submit_valid && dut.submit_ready);
            dut.clk = 1;
            dut.eval();
            if (++h == 1650u) { h = 0; if (++v == 750u) v = 0; }
            if (accepted) {
                dut.submit_valid = 0;
                break;
            }
        }
        require(dut.submit_valid == 0, "submit_ready timeout");
        while (dut.displayed_sequence != seq) step_frame(crop, slot, false);
    };

    // Frame 1: crop_960 = 1 -> verify exact 172,800 DDR beats & opaque black pillarboxes.
    submit_wait(true, 0, 1);
    // Wait until frame boundary (v=720, h=0) cleanly, then verify one full frame.
    for (uint32_t cyc = 0; cyc < 1650u * 750u && !(v == 720u && h == 0u); ++cyc) {
        dut.clk = 0; dut.raster_h = h; dut.raster_v = v; dut.readdatavalid = 0;
        if (!pending_addrs.empty()) {
            uint32_t word_addr = pending_addrs.front(); pending_addrs.pop_front();
            uint32_t slot_words = word_addr - (0x20000000u >> 4);
            uint32_t beat = slot_words & 0x3ffffu;
            for (uint32_t lane = 0; lane < 4; ++lane) {
                uint32_t px_idx = beat * 4u + lane;
                uint32_t px_y = px_idx / 960u, px_x = px_idx % 960u;
                dut.readdata[lane] = (px_y < 720u) ? packed_crop_px(0, px_x, px_y) : 0u;
            }
            dut.readdatavalid = 1;
        }
        if (dut.read && !dut.waitrequest)
            for (uint32_t b = 0; b < dut.burstcount; ++b) pending_addrs.push_back(dut.address + b);
        dut.eval(); dut.clk = 1; dut.eval();
        if (++h == 1650u) { h = 0; if (++v == 750u) v = 0; }
    }
    step_frame(true, 0, true);
    require(frame_beats == 172800u, "crop_960=1 must fetch exactly 172,800 beats");
    require(dut.displayed_sequence == 1u, "sequence 1 not displayed");

    // Atomic transition: switch to full 1280x720 slot 1 with crop_960 = 0.
    submit_wait(false, 1, 2);
    for (uint32_t cyc = 0; cyc < 1650u * 750u && !(v == 720u && h == 0u); ++cyc) {
        dut.clk = 0; dut.raster_h = h; dut.raster_v = v; dut.readdatavalid = 0;
        if (!pending_addrs.empty()) {
            uint32_t word_addr = pending_addrs.front(); pending_addrs.pop_front();
            uint32_t slot_words = word_addr - (0x20000000u >> 4);
            uint32_t beat = slot_words & 0x3ffffu;
            for (uint32_t lane = 0; lane < 4; ++lane) {
                uint32_t px_idx = beat * 4u + lane;
                uint32_t px_y = px_idx / 1280u, px_x = px_idx % 1280u;
                dut.readdata[lane] = (px_y < 720u) ? full_px(1, px_x, px_y) : 0u;
            }
            dut.readdatavalid = 1;
        }
        if (dut.read && !dut.waitrequest)
            for (uint32_t b = 0; b < dut.burstcount; ++b) pending_addrs.push_back(dut.address + b);
        dut.eval(); dut.clk = 1; dut.eval();
        if (++h == 1650u) { h = 0; if (++v == 750u) v = 0; }
    }
    step_frame(false, 1, true);
    require(frame_beats == 230400u, "crop_960=0 overlay frame must fetch 230,400 beats");
    require(dut.displayed_sequence == 2u, "sequence 2 not displayed");

    // Switch back to crop_960 = 1 on slot 0.
    submit_wait(true, 0, 3);
    for (uint32_t cyc = 0; cyc < 1650u * 750u && !(v == 720u && h == 0u); ++cyc) {
        dut.clk = 0; dut.raster_h = h; dut.raster_v = v; dut.readdatavalid = 0;
        if (!pending_addrs.empty()) {
            uint32_t word_addr = pending_addrs.front(); pending_addrs.pop_front();
            uint32_t slot_words = word_addr - (0x20000000u >> 4);
            uint32_t beat = slot_words & 0x3ffffu;
            for (uint32_t lane = 0; lane < 4; ++lane) {
                uint32_t px_idx = beat * 4u + lane;
                uint32_t px_y = px_idx / 960u, px_x = px_idx % 960u;
                dut.readdata[lane] = (px_y < 720u) ? packed_crop_px(0, px_x, px_y) : 0u;
            }
            dut.readdatavalid = 1;
        }
        if (dut.read && !dut.waitrequest)
            for (uint32_t b = 0; b < dut.burstcount; ++b) pending_addrs.push_back(dut.address + b);
        dut.eval(); dut.clk = 1; dut.eval();
        if (++h == 1650u) { h = 0; if (++v == 750u) v = 0; }
    }
    step_frame(true, 0, true);
    require(frame_beats == 172800u, "return to crop_960=1 must fetch 172,800 beats");
    require(dut.displayed_sequence == 3u, "sequence 3 not displayed");

    std::puts("PASS fes_menu_video crop_960=1 active-box (172800 beats) & overlay 0<->1 switch");
    return 0;
}
"""
        with tempfile.TemporaryDirectory(prefix='de25-ll-crop-') as tmp:
            work = Path(tmp)
            reader, _ = display.retarget_menu_ram(
                (ROOT / 'boards/de25nano/shared-rtl/fes_menu_reader.v').read_bytes())
            reader_v = work / 'fes_menu_reader_de25.v'
            reader_v.write_bytes(reader)
            cpp = work / 'crop_tb.cpp'
            cpp.write_text(tb_cpp)
            mdir = work / 'obj'
            subprocess.run([
                'verilator', *lint_config(), '--cc', '--exe', '--build', '-O3', '-Wall', '-Wno-DECLFILENAME',
                '-Wno-UNUSEDSIGNAL', '-Wno-PINCONNECTEMPTY', '--top-module', 'fes_menu_video',
                '-GDYNAMIC_BASE=1\'b1', '-GMAX_BURST_BEATS=8\'d64', '-GMAX_OUTSTANDING_BEATS=9\'d511',
                '-GEXTERNAL_RASTER=1\'b1', '-GCOMPLETE_FRAME_ACK=1\'b0', '-GCHECK_PRESENTATION=1\'b1',
                '-GREAD_AHEAD=1\'b1', '-GRESET_ABORTS_TRAFFIC=1\'b1', '-GFIFO_ADDR_BITS=11',
                '--Mdir', str(mdir),
                str(reader_v),
                str(ROOT / 'boards/de25nano/shared-rtl/fes_menu_video.v'),
                str(cpp),
            ], check=True)
            res = subprocess.run([str(mdir / 'Vfes_menu_video')], check=False, capture_output=True, text=True)
            self.assertEqual(res.returncode, 0, f'stdout={res.stdout}\nstderr={res.stderr}')
            self.assertIn('PASS fes_menu_video crop_960=1 active-box', res.stdout)

    def test_de25_machine_pure_black_720p60_and_present_buffer_rotation(self):
        """retarget_machine removes pc386_presenter, embeds PRESENTER_AFTER pure-black CEA-861 720p60 timing, and rotates 3-slot present_buffer behind frame_buffer."""
        derive = load(PC386 / 'derive.py', 'pc386_derive')
        machine_sv, _ = derive.retarget_machine(
            (ROOT / 'cores/fes-pc386/rtl/pc386_machine.sv').read_bytes())
        self.assertNotIn(b'pc386_presenter ', machine_sv)
        self.assertIn(derive.PRESENTER_AFTER, machine_sv)
        system_sv, _ = derive.retarget_system(
            (ROOT / 'cores/fes-pc386/rtl/pc386_system.sv').read_bytes())
        self.assertNotIn(b'pc386_presenter ', system_sv)
        self.assertNotIn(b'pc386_snapshot #', system_sv)

        harness_sv = (
            "module machine_timing_check (\n"
            "    input  wire        pixel_clk,\n"
            "    input  wire        pixel_locked,\n"
            "    input  wire  [1:0] frame_buffer,\n"
            "    input  wire        suppress_presenter,\n"
            "    output wire [27:0] presenter_video,\n"
            "    output wire  [1:0] present_buffer,\n"
            "    output wire [31:0] present_underflows,\n"
            "    output wire [31:0] frames_shown\n"
            ");\n"
            "    assign present_waitrequest = 1'b0;\n"
            "    assign present_readdatavalid = 1'b0;\n"
            + derive.PRESENTER_AFTER.decode()
            + "endmodule\n"
        )

        tb_cpp = r"""
#include "Vmachine_timing_check.h"
#include "verilated.h"
#include <cstdint>
#include <cstdio>
#include <cstdlib>

static void require(bool cond, const char* msg) {
    if (!cond) {
        std::fprintf(stderr, "FAIL machine_black_tb: %s\n", msg);
        std::exit(1);
    }
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    Vmachine_timing_check dut;
    dut.pixel_clk = 0; dut.pixel_locked = 0;
    dut.frame_buffer = 0; dut.suppress_presenter = 0;
    dut.eval();

    // Combinational 3-slot present_buffer rotation (0->2, 1->0, 2->1; default 1 for 3).
    const uint8_t expected_slot[4] = {2u, 0u, 1u, 1u};
    for (uint8_t fb = 0; fb < 4; ++fb) {
        dut.frame_buffer = fb;
        dut.eval();
        require(dut.present_buffer == expected_slot[fb], "present_buffer rotation mismatch");
        if (fb < 3u) require(dut.present_buffer != fb, "present_buffer collided with frame_buffer");
    }

    auto step_pixel = [&]() {
        dut.pixel_clk = 0; dut.eval();
        dut.pixel_clk = 1; dut.eval();
    };
    for (int i = 0; i < 4; ++i) step_pixel();
    require(dut.presenter_video == 0x08000000u, "reset presenter_video must be pure black with ce=1");
    dut.pixel_locked = 1;
    // Two synchronization cycles release timing_reset.
    step_pixel();
    step_pixel();

    uint64_t de_high = 0, hs_high = 0, vs_high = 0;
    const uint64_t kFrames = 2u;
    const uint64_t kTotalCycles = kFrames * 1650u * 750u;
    for (uint64_t c = 0; c < kTotalCycles; ++c) {
        step_pixel();
        uint32_t v = dut.presenter_video;
        require((v >> 27) == 1u, "pixel clock enable must remain 1");
        require((v & 0x00FFFFFFu) == 0u, "non-black RGB emitted");
        if ((v >> 24) & 1u) ++de_high;
        if ((v >> 25) & 1u) ++hs_high;
        if ((v >> 26) & 1u) ++vs_high;
    }
    require(de_high == kFrames * 1280u * 720u, "720p60 DE pixel count mismatch");
    require(hs_high == kFrames * 750u * 40u, "720p60 HS cycle count mismatch");
    require(vs_high == kFrames * 5u * 1650u, "720p60 VS cycle count mismatch");
    require(dut.present_underflows == 0u && dut.frames_shown == 0u, "non-zero removed status");
    std::puts("PASS pc386_machine pure-black 720p60 & 3-slot present_buffer");
    return 0;
}
"""
        with tempfile.TemporaryDirectory(prefix='de25-ll-black-') as tmp:
            work = Path(tmp)
            harness_path = work / 'machine_timing_check.sv'
            harness_path.write_text(harness_sv)
            cpp = work / 'machine_black_tb.cpp'
            cpp.write_text(tb_cpp)
            mdir = work / 'obj'
            subprocess.run([
                'verilator', '--cc', '--exe', '--build', '-O3', '-Wall',
                '-Wno-UNUSEDSIGNAL', '-Wno-DECLFILENAME', '--top-module', 'machine_timing_check',
                '--Mdir', str(mdir), str(harness_path), str(cpp),
            ], check=True)
            res = subprocess.run([str(mdir / 'Vmachine_timing_check')], check=False, capture_output=True, text=True)
            self.assertEqual(res.returncode, 0, f'stdout={res.stdout}\nstderr={res.stderr}')
            self.assertIn('PASS pc386_machine pure-black 720p60 & 3-slot present_buffer', res.stdout)

    def test_vga_scanout_index8_crtc_transition_no_orphan_beat_deadlock(self):
        derive = load(PC386 / 'derive.py', 'test_low_latency_index8_crtc_derive')
        tb_cpp = r"""
#include "Vpc386_vga_scanout.h"
#include "Vpc386_vga_scanout___024root.h"
#include "verilated.h"
#include <cstdint>
#include <cstdio>
#include <cstdlib>

static void require(bool cond, const char* msg) {
    if (!cond) {
        std::fprintf(stderr, "FAIL index8_crtc_tb: %s\n", msg);
        std::exit(1);
    }
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    Vpc386_vga_scanout dut;
    dut.reset = 1; dut.clk = 0; dut.system_clocks = 0;
    dut.misc = 0; dut.video_enable = 1; dut.crtc_written = 1;
    dut.seq_reset = 3; dut.seq_clocking = 0; dut.char_map = 0;
    dut.shift_mode = 0; dut.graphics = 0;
    // Start in 9x1 with htotal=20 chars so frame_open drops before the next SOF.
    dut.crtc0 = 15; dut.crtc1 = 0; dut.crtc6 = 2; dut.crtc7 = 0;
    dut.crtc8 = 0; dut.crtc9 = 0; dut.crtc10 = 0; dut.crtc11 = 0;
    dut.crtc12 = 0; dut.crtc13 = 0; dut.crtc14 = 0; dut.crtc15 = 0;
    dut.crtc16 = 0; dut.crtc17 = 0; dut.crtc18 = 0; dut.crtc19 = 0;
    dut.crtc20 = 0; dut.crtc23 = 0; dut.crtc24 = 0;
    dut.attr_pas = 1; dut.attr_mode = 0; dut.overscan = 0;
    dut.plane_enable = 0xf; dut.pel_pan = 0; dut.color_select = 0; dut.pel_mask = 0xff;
    dut.palette_value = 0; dut.dac_write = 0; dut.dac_write_index = 0;
    dut.dac_write_data = 0; dut.dac_8bit = 0; dut.dac_read_index = 0; dut.dac_read_cycle = 0;
    dut.vbe_enabled = 0; dut.vbe_bpp = 0; dut.vbe_xres = 0; dut.vbe_yres = 0;
    dut.vbe_line_offset = 0; dut.vbe_start = 0;
    dut.fetch_grant = 1; dut.fetch_valid = 1; dut.fetch_data = 0;
    dut.font_shadow_data = 0;
    dut.cap_waitrequest = 0; dut.present_buffer = 0;
    dut.compact_index8 = 1; dut.beacon_valid = 0; dut.beacon_word = 0;

    auto tick = [&]() {
        dut.present_buffer = (dut.frame_buffer == 0) ? 2 : (dut.frame_buffer == 1) ? 0 : 1;
        dut.clk = 0; dut.eval();
        dut.clk = 1; dut.eval();
        dut.system_clocks++;
    };

    for (int i = 0; i < 20; ++i) tick();
    dut.reset = 0;

    auto* r = dut.rootp;
    bool switched = false;
    bool saw_720x400_commit = false;
    uint32_t commits = 0;
    for (int cyc = 0; cyc < 5000000; ++cyc) {
        dut.beacon_valid = (cyc % 1300 == 55) ? 1 : 0;
        dut.beacon_word = cyc;
        if (!switched && commits >= 70 &&
            r->pc386_vga_scanout__DOT__frame_open == 0 &&
            r->pc386_vga_scanout__DOT__slot_index8 == 1) {
            dut.crtc0 = 95; dut.crtc1 = 79; dut.crtc6 = 191; dut.crtc7 = 0x1f; dut.crtc18 = 143;
            switched = true;
        }
        tick();
        if (dut.cap_write && !dut.cap_waitrequest) {
            uint32_t off = dut.cap_address & 0x3ffffu;
            if (off == 0x3fff8u && (dut.cap_writedata & 0xffffffffu) != 0u) {
                ++commits;
                uint32_t w = (dut.cap_writedata >> 32) & 0xffffu;
                uint32_t h = (dut.cap_writedata >> 48) & 0xffffu;
                if (switched && w == 720u && h == 400u) {
                    saw_720x400_commit = true;
                    break;
                }
            }
        }
    }
    require(switched, "never hit slot_index8=1 frame_open==0 switch point");
    require(saw_720x400_commit, "720x400 did not commit after index8 CRTC transition");
    std::printf("PASS index8 CRTC 9x1->720x400 transition committed cleanly (commits=%u, beat_count=%u)\n",
                commits, static_cast<unsigned>(r->pc386_vga_scanout__DOT__beat_count));
    return 0;
}
"""
        with tempfile.TemporaryDirectory(prefix='de25-ll-idx8-crtc-') as tmp:
            work = Path(tmp)
            derived = work / 'pc386_vga_scanout.sv'
            derived.write_bytes(derive.retarget_vga_scanout(
                (ROOT / 'cores/fes-pc386/rtl/pc386_vga_scanout.sv').read_bytes())[0])
            cpp = work / 'index8_crtc_tb.cpp'
            cpp.write_text(tb_cpp)
            mdir = work / 'obj'
            subprocess.run([
                'verilator', '--cc', '--exe', '--build', '-O3', '-Wall', '-Wno-DECLFILENAME',
                '-Wno-UNUSEDSIGNAL', '-Wno-WIDTHTRUNC',
                # --public costs optimization on purpose; 5.054 warns, 5.032 rejects the waiver.
                *(('-Wno-UNOPTPUBLIC',) if lint_config() else ()), '--public', '--top-module', 'pc386_vga_scanout',
                '-GNATIVE_CAPTURE=1',
                '--Mdir', str(mdir),
                str(ROOT / 'cores/fes-pc386/rtl/pc386_rate.sv'),
                str(ROOT / 'cores/fes-pc386/rtl/pc386_ram.sv'),
                str(derived), str(cpp),
            ], check=True)
            res = subprocess.run([str(mdir / 'Vpc386_vga_scanout')], check=False, capture_output=True, text=True)
            self.assertEqual(res.returncode, 0, f'stdout={res.stdout}\nstderr={res.stderr}')
            self.assertIn('PASS index8 CRTC 9x1->720x400 transition committed cleanly', res.stdout)

    def test_vga_scanout_byte_mode_paired_bursts(self):
        derive = load(PC386 / 'derive.py', 'test_low_latency_byte_burst_derive')
        tb_cpp = r"""
#include "Vpc386_vga_scanout.h"
#include "Vpc386_vga_scanout___024root.h"
#include "verilated.h"
#include <array>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <deque>
#include <vector>

static void require(bool cond, const char* msg) {
    if (!cond) {
        std::fprintf(stderr, "FAIL byte_burst_tb: %s\n", msg);
        std::exit(1);
    }
}

static uint64_t pattern_beat(uint32_t beat) {
    uint64_t v = 0;
    for (int b = 0; b < 8; ++b) {
        uint8_t val = uint8_t(((beat * 7u) + (b * 29u) + 0x13u) & 0xffu);
        v |= uint64_t(val) << (8 * b);
    }
    return v;
}

static uint32_t dac_expected(uint8_t idx) {
    uint8_t r = idx;
    uint8_t g = uint8_t(~idx);
    uint8_t b = uint8_t(idx ^ 0x55u);
    return (uint32_t(r) << 16) | (uint32_t(g) << 8) | uint32_t(b);
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    Vpc386_vga_scanout dut;
    dut.clk = 0; dut.reset = 1; dut.system_clocks = 0; dut.misc = 0; dut.video_enable = 1;
    dut.crtc_written = 1; dut.seq_reset = 3; dut.seq_clocking = 1; dut.char_map = 0;
    dut.shift_mode = 2; dut.graphics = 1;
    dut.crtc0 = 95; dut.crtc1 = 79; dut.crtc6 = 25; dut.crtc7 = 0; dut.crtc8 = 0;
    dut.crtc9 = 0; dut.crtc10 = 0; dut.crtc11 = 0; dut.crtc12 = 0; dut.crtc13 = 0;
    dut.crtc14 = 0; dut.crtc15 = 0; dut.crtc16 = 20; dut.crtc17 = 0;
    dut.crtc18 = 15; // 320x16 Mode X/13h (80 chars * 4 px = 320 px, columns=82)
    dut.crtc19 = 40; dut.crtc20 = 0; dut.crtc23 = 0x43; dut.crtc24 = 255;
    dut.attr_pas = 1; dut.attr_mode = 0; dut.overscan = 0;
    dut.plane_enable = 15; dut.pel_pan = 0; dut.color_select = 0; dut.pel_mask = 0xff;
    dut.palette_value = 0; dut.dac_write = 0; dut.dac_write_index = 0; dut.dac_write_data = 0;
    dut.dac_8bit = 1; dut.dac_read_index = 0; dut.dac_read_cycle = 0;
    dut.vbe_enabled = 0; dut.vbe_bpp = 8; dut.vbe_xres = 0; dut.vbe_yres = 0;
    dut.vbe_line_offset = 0; dut.vbe_start = 0;
    dut.fetch_grant = 0; dut.fetch_valid = 0; dut.fetch_data = 0;
    dut.font_shadow_data = 0; dut.cap_waitrequest = 0; dut.present_buffer = 0;
    dut.compact_index8 = 0; dut.beacon_valid = 0; dut.beacon_word = 0;

    const uint32_t kCapBase = 0x06140000u;
    std::array<std::vector<uint64_t>, 3> slots;
    for (auto& s : slots) s.assign(0x40000u, 0ull);
    struct PendingFetch { uint64_t ready_cyc; uint64_t data; };
    std::deque<PendingFetch> fetch_q;
    uint32_t burst_left = 0, burst_addr = 0;
    uint32_t committed = 0;
    int last_slot = -1;
    std::vector<uint32_t> frame_bursts;
    bool recording_bursts = false;

    auto tick = [&](uint64_t cyc) {
        dut.clk = 0;
        dut.system_clocks = cyc;
        const bool had_fetch = !fetch_q.empty() && cyc >= fetch_q.front().ready_cyc;
        dut.fetch_valid = had_fetch ? 1 : 0;
        dut.fetch_data = had_fetch ? fetch_q.front().data : 0ull;
        dut.fetch_grant = 0;
        dut.eval();
        dut.fetch_grant = (!dut.reset && dut.fetch_request) ? 1 : 0;
        dut.palette_value = dut.palette_index;
        dut.eval();
        if (dut.fetch_grant) {
            if (recording_bursts) frame_bursts.push_back(dut.fetch_burst);
            for (uint32_t b = 0; b < dut.fetch_burst; ++b)
                fetch_q.push_back({cyc + 4u + b, pattern_beat((dut.fetch_beat + b) & 0x7fffu)});
        }
        if (!dut.reset && dut.cap_write && !dut.cap_waitrequest) {
            if (burst_left == 0) {
                burst_left = dut.cap_burstcount;
                burst_addr = dut.cap_address;
            } else {
                burst_addr += 1;
            }
            uint32_t off = burst_addr - kCapBase;
            uint32_t slot = off >> 18;
            uint32_t word = off & 0x3ffffu;
            if (slot < 3) {
                slots[slot][word] = dut.cap_writedata;
                if (word == 0x3fff8u && (dut.cap_writedata & 0xffffffffu) != 0u) {
                    last_slot = int(slot);
                    ++committed;
                }
            }
            --burst_left;
        }
        dut.clk = 1;
        dut.eval();
        if (had_fetch) fetch_q.pop_front();
    };

    uint64_t cyc = 0;
    for (int i = 0; i < 16; ++i) tick(cyc++);
    dut.reset = 0;
    for (uint32_t i = 0; i < 256; ++i) {
        dut.dac_write = 1;
        dut.dac_write_index = uint8_t(i);
        dut.dac_write_data = dac_expected(uint8_t(i));
        tick(cyc++);
    }
    dut.dac_write = 0;

    auto run_case = [&](uint16_t start_addr, uint32_t expected_max_burst, uint32_t max_grants_per_frame, bool check_wrap_8) {
        dut.crtc12 = uint8_t(start_addr >> 8);
        dut.crtc13 = uint8_t(start_addr & 0xffu);
        uint32_t prev = committed;
        uint64_t limit = cyc + 1000000u;
        while (committed == prev && cyc < limit) tick(cyc++);
        while (committed == prev + 1 && cyc < limit) tick(cyc++);
        frame_bursts.clear();
        recording_bursts = true;
        prev = committed;
        limit = cyc + 1000000u;
        while (committed == prev && cyc < limit) tick(cyc++);
        recording_bursts = false;
        require(committed == prev + 1 && last_slot >= 0, "frame did not commit");
        require(!frame_bursts.empty(), "no fetch bursts recorded");
        uint32_t max_b = 0;
        bool saw_8 = false;
        for (uint32_t b : frame_bursts) {
            if (b > max_b) max_b = b;
            if (b == 8u) saw_8 = true;
        }
        require(max_b == expected_max_burst, "unexpected max fetch_burst");
        require(frame_bursts.size() <= max_grants_per_frame, "too many fetch grants for paired lines");
        if (check_wrap_8) require(saw_8, "wrap boundary burst=8 not observed");

        const auto& mem = slots[last_slot];
        uint32_t w = uint32_t((mem[0x3fff8u] >> 32) & 0xffffu);
        uint32_t h = uint32_t((mem[0x3fff8u] >> 48) & 0xffffu);
        require(w == 320u && h == 16u, "unexpected Mode X dimensions");
        for (uint32_t y = 0; y < h; ++y) {
            uint16_t line_base = uint16_t(start_addr + y * 80u);
            for (uint32_t x = 0; x < w; ++x) {
                uint16_t cval = uint16_t(line_base + (x >> 2));
                uint32_t beat = (cval >> 1) & 0x7fffu;
                uint64_t bdata = pattern_beat(beat);
                uint32_t dword_word = uint32_t((cval & 1u) ? (bdata >> 32) : (bdata & 0xffffffffu));
                uint8_t idx = uint8_t((dword_word >> (8u * (x & 3u))) & 0xffu);
                uint32_t exp_px = dac_expected(idx);
                uint64_t cap_w = mem[y * 400u + (x >> 1)];
                uint32_t got_px = uint32_t((cap_w >> (32u * (x & 1u))) & 0xffffffffu);
                if (got_px != exp_px) {
                    std::fprintf(stderr, "PIXEL MISMATCH start=0x%04x (%u,%u) got=0x%08x exp=0x%08x\n",
                                 start_addr, x, y, got_px, exp_px);
                    std::exit(1);
                }
            }
        }
    };

    run_case(0x0000u, 32u, 40u, false); // 16 lines * 2 bursts/line (32+9) = 32 grants
    run_case(0x0001u, 1u, 1500u, false); // odd start falls back cleanly to 1-beat
    run_case(0xfff0u, 32u, 60u, true);   // wraps at 0x10000 after burst of 8
    std::puts("PASS byte-mode paired bursts (even=32, odd=1, wrap=8+32, bit-exact pixels)");
    return 0;
}
"""
        with tempfile.TemporaryDirectory(prefix='de25-ll-byteburst-') as tmp:
            work = Path(tmp)
            derived = work / 'pc386_vga_scanout.sv'
            derived.write_bytes(derive.retarget_vga_scanout(
                (ROOT / 'cores/fes-pc386/rtl/pc386_vga_scanout.sv').read_bytes())[0])
            cpp = work / 'byte_burst_tb.cpp'
            cpp.write_text(tb_cpp)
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
            self.assertIn('PASS byte-mode paired bursts', res.stdout)

    def test_vga_scanout_index8_fallback_reclaims_token_and_real_drop_still_skips(self):
        derive = load(PC386 / 'derive.py', 'test_low_latency_token_reclaim_derive')
        tb_cpp = r"""
#include "Vpc386_vga_scanout.h"
#include "Vpc386_vga_scanout___024root.h"
#include "verilated.h"
#include <array>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <vector>

static void require(bool cond, const char* msg) {
    if (!cond) {
        std::fprintf(stderr, "FAIL token_reclaim_tb: %s\n", msg);
        std::exit(1);
    }
}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    Vpc386_vga_scanout dut;
    dut.clk = 0; dut.reset = 1; dut.system_clocks = 0; dut.misc = 0; dut.video_enable = 1;
    dut.crtc_written = 1; dut.seq_reset = 3; dut.seq_clocking = 1; dut.char_map = 0; dut.shift_mode = 0;
    dut.graphics = 1; dut.crtc0 = 44; dut.crtc1 = 39; dut.crtc6 = 52; dut.crtc7 = 0; dut.crtc8 = 0;
    dut.crtc9 = 0; dut.crtc10 = 0; dut.crtc11 = 0; dut.crtc12 = 0; dut.crtc13 = 0; dut.crtc14 = 0;
    dut.crtc15 = 0; dut.crtc16 = 49; dut.crtc17 = 0; dut.crtc18 = 47; dut.crtc19 = 40; dut.crtc20 = 0;
    dut.crtc23 = 0; dut.crtc24 = 255; dut.attr_pas = 1; dut.attr_mode = 0; dut.overscan = 0;
    dut.plane_enable = 15; dut.pel_pan = 0; dut.color_select = 0; dut.pel_mask = 0xff; dut.palette_value = 0;
    dut.dac_write = 0; dut.dac_write_index = 0; dut.dac_write_data = 0; dut.dac_8bit = 0;
    dut.dac_read_index = 0; dut.dac_read_cycle = 0; dut.vbe_enabled = 0; dut.vbe_bpp = 8; dut.vbe_xres = 0;
    dut.vbe_yres = 0; dut.vbe_line_offset = 0; dut.vbe_start = 0; dut.fetch_grant = 1; dut.fetch_valid = 1;
    dut.fetch_data = 0x1122334455667788ull; dut.font_shadow_data = 0; dut.cap_waitrequest = 0;
    dut.present_buffer = 0; dut.compact_index8 = 1; dut.beacon_valid = 0; dut.beacon_word = 0;

    const uint32_t kCapBase = 0x06140000u;
    const uint32_t kMagicFvc1 = 0x31435646u;
    const uint32_t kMagicFvi1 = 0x31495646u;
    std::array<uint32_t, 3> slot_fmt_magic = {0, 0, 0};
    std::array<uint64_t, 3> slot_stamp = {0, 0, 0};
    struct CommitRec { uint32_t token; uint32_t magic; uint64_t stamp; };
    std::vector<CommitRec> commits;

    uint32_t burst_left = 0, burst_addr = 0;
    bool arm_dac_abort = false, dac_pulsed = false;
    bool blank_next = false, arm_unblank_abort = false, unblank_pulsed = false;
    bool arm_drop = false, dropping = false;
    uint64_t drop_start_cyc = 0;

    auto tick = [&](uint64_t cyc) {
        dut.clk = 0;
        dut.system_clocks = cyc;
        dut.eval();
        if (dropping && dut.capture_drops > 0) {
            dut.cap_waitrequest = 0;
            dropping = false;
            arm_drop = false;
        }
        bool start_drop = false;
        if (!dut.reset && dut.cap_write && !dut.cap_waitrequest) {
            if (burst_left == 0) {
                burst_left = dut.cap_burstcount;
                burst_addr = dut.cap_address;
            } else {
                burst_addr += 1;
            }
            uint32_t off = burst_addr - kCapBase;
            uint32_t slot = off >> 18;
            uint32_t word = off & 0x3ffffu;
            if (slot < 3) {
                if (arm_dac_abort && !dac_pulsed && word >= 16u && word < 40u) {
                    dut.dac_write = 1;
                    dut.dac_write_index = 2;
                    dut.dac_write_data = 0x15555u;
                    dac_pulsed = true;
                }
                if (arm_unblank_abort && !unblank_pulsed && word >= 100u && word < 0x3ff00u) {
                    dut.video_enable = 1;
                    unblank_pulsed = true;
                }
                if (arm_drop && !dropping && word >= 16u && word < 0x3ff00u) {
                    start_drop = true;
                }
                if (word == 0x3fffdu) {
                    slot_fmt_magic[slot] = uint32_t(dut.cap_writedata >> 32);
                } else if (word == 0x3fff9u) {
                    slot_stamp[slot] = dut.cap_writedata;
                } else if (word == 0x3fff8u && (dut.cap_writedata & 0xffffffffu) != 0u) {
                    uint32_t tok = uint32_t(dut.cap_writedata & 0xffffffffu);
                    commits.push_back({tok, slot_fmt_magic[slot], slot_stamp[slot]});
                    if (blank_next) {
                        dut.video_enable = 0;
                        blank_next = false;
                    }
                }
            }
            --burst_left;
        }
        dut.clk = 1;
        dut.eval();
        dut.dac_write = 0;
        if (start_drop) {
            dut.cap_waitrequest = 1;
            dropping = true;
            drop_start_cyc = cyc;
        }
        if (dropping && cyc - drop_start_cyc > 50000) {
            dut.cap_waitrequest = 0;
            dropping = false;
            arm_drop = false;
        }
    };

    uint64_t cyc = 0;
    for (int i = 0; i < 16; ++i) tick(cyc++);
    dut.reset = 0;

    // Warmup + 2 clean FVI1 commits.
    while (commits.size() < 4 && cyc < 500000) tick(cyc++);
    require(commits.size() == 4, "missing warmup FVI1 commits");
    require(commits[2].token == commits[1].token + 1 && commits[3].token == commits[2].token + 1,
            "initial FVI1 tokens not contiguous");
    require(commits[3].magic == kMagicFvi1, "expected FVI1 before fallback test");
    const uint64_t frame_period = commits[3].stamp - commits[2].stamp;
    require(frame_period > 0, "invalid frame period");

    // 1. Mid-frame dac_write keeps in-flight FVI1 intact (no dropped frame, exact period),
    //    and the next frame commits as FVC1 with token+1 and exact period.
    arm_dac_abort = true;
    size_t n_before = commits.size();
    while (commits.size() == n_before && cyc < 800000) tick(cyc++);
    arm_dac_abort = false;
    require(dac_pulsed && commits.size() == n_before + 1, "in-flight FVI1 frame did not commit on dac_write");
    require(commits.back().magic == kMagicFvi1, "in-flight frame must stay FVI1 on dac_write");
    require(commits.back().token == commits[n_before - 1].token + 1u, "dac_write dropped a token");
    require(commits.back().stamp - commits[n_before - 1].stamp == frame_period, "dac_write dropped a frame period");
    n_before = commits.size();
    while (commits.size() == n_before && cyc < 1000000) tick(cyc++);
    require(commits.size() == n_before + 1, "dac_write fallback FVC1 frame did not commit");
    require(commits.back().magic == kMagicFvc1, "post-dac frame must be FVC1");
    require(commits.back().token == commits[n_before - 1].token + 1u, "post-dac FVC1 burned a token");
    require(commits.back().stamp - commits[n_before - 1].stamp == frame_period, "post-dac FVC1 dropped a frame period");

    // 2. Run through 63-frame cooldown back to FVI1; every single commit must be strictly +1 and exact period.
    for (int f = 0; f < 66; ++f) {
        n_before = commits.size();
        uint64_t f_limit = cyc + 200000u;
        while (commits.size() == n_before && cyc < f_limit) tick(cyc++);
        require(commits.size() == n_before + 1, "cooldown frame missing");
        require(commits.back().token == commits[n_before - 1].token + 1u, "gap during cooldown");
        require(commits.back().stamp - commits[n_before - 1].stamp == frame_period, "period gap during cooldown");
        if (commits.back().magic == kMagicFvi1) break;
    }
    require(commits.back().magic == kMagicFvi1, "did not recover FVI1 after cooldown");

    // 3. Inject mid-frame unblank (b_black != sof_black); in-flight blank FVI1 commits cleanly,
    //    then next FVC1 commits with token+1 and exact frame period (zero dropped frames).
    blank_next = true;
    n_before = commits.size();
    uint64_t c3_limit = cyc + 400000u;
    while (commits.size() == n_before && cyc < c3_limit) tick(cyc++);
    n_before = commits.size();
    c3_limit = cyc + 400000u;
    while (commits.size() == n_before && cyc < c3_limit) tick(cyc++); // sof_black=1 blank FVI1 commits
    arm_unblank_abort = true;
    n_before = commits.size();
    c3_limit = cyc + 600000u;
    while (commits.size() == n_before && cyc < c3_limit) tick(cyc++);
    arm_unblank_abort = false;
    require(unblank_pulsed && commits.size() == n_before + 1, "in-flight blank FVI1 did not commit on unblank");
    require(commits.back().magic == kMagicFvi1, "in-flight frame must stay FVI1 on unblank");
    require(commits.back().token == commits[n_before - 1].token + 1u, "unblank dropped a token");
    require(commits.back().stamp - commits[n_before - 1].stamp == frame_period, "unblank dropped a frame period");
    n_before = commits.size();
    c3_limit = cyc + 600000u;
    while (commits.size() == n_before && cyc < c3_limit) tick(cyc++);
    require(commits.size() == n_before + 1, "unblank fallback FVC1 did not commit");
    require(commits.back().magic == kMagicFvc1, "post-unblank frame must be FVC1");
    require(commits.back().token == commits[n_before - 1].token + 1u, "post-unblank FVC1 burned a token");
    require(commits.back().stamp - commits[n_before - 1].stamp == frame_period, "post-unblank FVC1 dropped a frame period");

    // 4. Genuine beat_dropped stall must NOT reclaim its token (real loss still leaves token gap >= 2).
    arm_drop = true;
    n_before = commits.size();
    uint64_t c4_limit = cyc + 1000000u;
    while ((commits.size() == n_before || dut.capture_drops == 0) && cyc < c4_limit) tick(cyc++);
    require(dut.capture_drops > 0, "did not observe beat_dropped");
    require(commits.size() == n_before + 1, "post-drop frame did not commit");
    require(commits.back().token == commits[n_before - 1].token + 2u,
            "genuine capture drop unexpectedly reclaimed token");

    std::printf("PASS index8 fallback reclaims token on dac_write+unblank while real capture_drop still skips (commits=%zu)\n",
                commits.size());
    return 0;
}
"""
        with tempfile.TemporaryDirectory(prefix='de25-ll-reclaim-') as tmp:
            work = Path(tmp)
            derived = work / 'pc386_vga_scanout.sv'
            derived.write_bytes(derive.retarget_vga_scanout(
                (ROOT / 'cores/fes-pc386/rtl/pc386_vga_scanout.sv').read_bytes())[0])
            cpp = work / 'token_reclaim_tb.cpp'
            cpp.write_text(tb_cpp)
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
            self.assertIn('PASS index8 fallback reclaims token on dac_write+unblank while real capture_drop still skips', res.stdout)

    def test_vga_scanout_uncompressed_capture_rides_out_write_stalls(self):
        # Mode 13h at the fes.pcp5 package clock (76.42 MHz). DDR can refuse
        # capture writes for tens of microseconds; a BGRX8888 frame must keep
        # its token through that, or strict native recording sees a gap.
        derive = load(PC386 / 'derive.py', 'test_low_latency_stall_derive')
        tb_cpp = r"""
#include "Vpc386_vga_scanout.h"
#include "verilated.h"
#include <cstdint>
#include <cstdio>

int main() {
    const uint64_t kStall = 4585;  // 60 us
    Vpc386_vga_scanout d;
    d.clk=0; d.reset=1; d.system_clocks=0; d.misc=0x63; d.video_enable=1; d.crtc_written=1; d.seq_reset=3; d.seq_clocking=1;
    d.char_map=0; d.shift_mode=2; d.graphics=1; d.crtc0=0x5f; d.crtc1=0x4f; d.crtc6=0xbf; d.crtc7=0x1f; d.crtc8=0; d.crtc9=0x41;
    d.crtc10=0; d.crtc11=0; d.crtc12=0; d.crtc13=0; d.crtc14=0; d.crtc15=0; d.crtc16=0x9c; d.crtc17=0x8e; d.crtc18=0x8f; d.crtc19=0x28;
    d.crtc20=0x40; d.crtc23=0xa3; d.crtc24=0xff; d.attr_pas=1; d.attr_mode=0x41; d.overscan=0; d.plane_enable=15; d.pel_pan=0;
    d.color_select=0; d.pel_mask=0xff; d.palette_value=0; d.dac_write=0; d.dac_write_index=0; d.dac_write_data=0; d.dac_8bit=0;
    d.dac_read_index=0; d.dac_read_cycle=0; d.vbe_enabled=0; d.vbe_bpp=8; d.vbe_xres=0; d.vbe_yres=0; d.vbe_line_offset=0; d.vbe_start=0;
    d.fetch_grant=1; d.fetch_valid=1; d.fetch_data=0x1122334455667788ull; d.font_shadow_data=0; d.cap_waitrequest=0;
    d.present_buffer=0; d.compact_index8=0; d.beacon_valid=0; d.beacon_word=0;
    uint64_t cycle = 0;
    uint32_t left = 0, address = 0, beats = 0, commits = 0, token = 0;
    auto tick = [&] {
        d.clk = 0; d.system_clocks = cycle; d.eval();
        if (!d.reset && d.cap_write && !d.cap_waitrequest) {
            if (!left) { left = d.cap_burstcount; address = d.cap_address; } else ++address;
            const uint32_t word = (address - 0x06140000u) & 0x3ffffu;
            if (word < 0x3ff00u) ++beats;
            if (word == 0x3fff8u && uint32_t(d.cap_writedata)) { ++commits; token = uint32_t(d.cap_writedata); }
            --left;
        }
        d.clk = 1; d.eval(); ++cycle;
    };
    auto next_commit = [&] {
        const uint32_t n = commits;
        for (uint64_t end = cycle + 3000000; commits == n && cycle < end;) tick();
    };
    for (int i = 0; i < 16; ++i) tick();
    d.reset = 0;
    next_commit(); next_commit();
    const uint32_t before = token;
    beats = 0;
    for (int i = 0; i < 6; ++i) {  // each stall at another place in a line
        for (uint64_t end = cycle + 3000000; beats < 8000u * (i + 1) + 11u * i && cycle < end;) tick();
        d.cap_waitrequest = 1;
        for (uint64_t n = 0; n < kStall; ++n) tick();
        d.cap_waitrequest = 0;
    }
    next_commit(); next_commit();
    if (d.capture_drops || token != before + 2 || commits != 4) {
        std::printf("FAIL drops=%u token=%u after %u commits=%u\n", d.capture_drops, token, before, commits);
        return 1;
    }
    std::printf("PASS uncompressed capture rides out 60 us stalls\n");
    return 0;
}
"""
        with tempfile.TemporaryDirectory(prefix='de25-ll-stall-') as tmp:
            work = Path(tmp)
            derived = work / 'pc386_vga_scanout.sv'
            derived.write_bytes(derive.retarget_vga_scanout(
                (ROOT / 'cores/fes-pc386/rtl/pc386_vga_scanout.sv').read_bytes())[0])
            cpp = work / 'stall_tb.cpp'
            cpp.write_text(tb_cpp)
            mdir = work / 'obj'
            subprocess.run([
                'verilator', '--cc', '--exe', '--build', '-O3', '-Wall', '-Wno-DECLFILENAME',
                '-Wno-UNUSEDSIGNAL', '-Wno-WIDTHTRUNC', '--top-module', 'pc386_vga_scanout',
                '-GNATIVE_CAPTURE=1', '-GDOT0_N=123861', '-GDOT0_D=376000',
                '--Mdir', str(mdir),
                str(ROOT / 'cores/fes-pc386/rtl/pc386_rate.sv'),
                str(ROOT / 'cores/fes-pc386/rtl/pc386_ram.sv'),
                str(derived), str(cpp),
            ], check=True)
            res = subprocess.run([str(mdir / 'Vpc386_vga_scanout')], check=False, capture_output=True, text=True)
            self.assertEqual(res.returncode, 0, f'stdout={res.stdout}\nstderr={res.stderr}')


if __name__ == '__main__':
    unittest.main()
