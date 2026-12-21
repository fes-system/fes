// SPDX-License-Identifier: MIT
// pc386 system bench: pc386_system (the fes.computer 1.1 mailbox, the machine,
// its audio and fes_i386_cpu with the firmware ROM) with the three DDR ports on
// one window model, and a host that does what libmister-runtime does for a
// pc386 library launch, through the GP mailbox and the window only
// (libmister-runtime docs/computer-io.md, "ATA hard disk"):
//
//   1. identity, words 0-16;
//   2. the fes.pc386.machine record: DataControl Begin, 72 DataWrites, Commit;
//   3. the wall clock, four words;
//   4. DiskControl Prepare; the image into the window at 0x08000000;
//      DiskCommit and Commit with a wrong CRC first, which must leave the unit
//      loading with the CRC error flag; then the right CRC, polling DiskInfo
//      until the core's pass ends;
//   5. a launch floppy (fes.media.pc-floppy), still held, as the runtime
//      inserts it after the disk: DiskControl Prepare on the unit, the image
//      into the window at 0x01800000 + (unit-1)*0x00400000, DiskCommit and
//      Commit, polling DiskInfo until its pass ends; Execution release. The
//      floppy's CRC pass reads port 2 while the machine is held, as the disk's
//      does; by default B: gets a 1.2M pattern image (B: is never a boot drive,
//      so the boot is unchanged). Optional --floppy, --swap and --floppy-out
//      flags drive A:/B: floppy boot and swap suites.
//
// It then follows the boot until the prompt. So that the boot writes the disk,
// the bench's copy of the FreeDOS fixture runs MD C:\M5 in AUTOEXEC.BAT in
// place of PATH C:\ (the same length, so the file's size stands). At the
// prompt it types as the runtime sends a keyboard, KeyboardEvent requests
// from the host of key_events_host.h (each key held 8 ms, 8 ms apart, Shift
// pressed with it): ECHO M5:Kb!, whose
// output must be M5:Kb!, then INPUT, which runs the disk's INPUT.COM
// (input_test.asm). Enter's break reaches the 8042 during INPUT.COM's INT 15h
// C205h, which must still report MOUSE READY (#1330). Then it sends ten
// MouseRelative packets 20 ms apart (moves of 127 and -128, button presses
// and releases on zero moves) and taps Up, F1, Delete, Shift+A and q; the
// guest's sums must be the host's, with Y counted up, and its key codes the
// BIOS's for those keys. At Stop it
// saves as the runtime does: DiskControl Freeze, the 128 DiskDirty words, the
// dirty chunks read from the window, Saved; DataControl Freeze and the 72
// DataReads; Execution hold. Every chunk the guest changed must be dirty.
// Last it restores that record into the held machine, releases it until the
// RTC's CMOS setup is done, and reads the record back, so the CMOS RAM bytes
// make the round trip through the RTC. Then it sweeps holds across port 2's
// write bursts, the capture's (#1372): each trial releases the machine, runs
// it one clock longer than the last and holds it again, until HOLD_CUTS holds
// have cut a burst, and port 2 must go on writing after each. Nothing else
// reaches inside the system, and no oracle backs the CPU: a CPU stop ends the
// run. fes_hps_ddr is two synchronising flops from ddr_hold to each port's
// reset; a held port is its guard's, which finishes an open write burst with
// byte enables clear and hides read data (pc386_ddr_model.h hold()). The pixel
// clock runs throughout, so the presenter and plane load port 2 as on a kit.
// Throughout, it reads the status ring (pc386_status) from the window as the
// HPS does: every record must hold the status words the bench saw before the
// edge of the clock its stamp names, and at most one, the first, may come too
// late to check.
//
// It prints:
//   WRITE-TEST <offset>|absent              where the AUTOEXEC.BAT change went
//   IDENTITY <17 words>                     identity words 0-16
//   RESTORE <cycle>                          the record committed
//   CLOCK <cycle>                            the wall clock applied
//   CRC-REJECTED <cycle> flags=<n>           the wrong CRC left the unit loading
//   DISK <cycle> sectors=<n> verify_cycles=<n>  the unit ready
//   FLOPPY <cycle> unit=<n> sectors=<n> verify_cycles=<n>  the launch floppy ready
//   RELEASE <cycle>
//   POST <code> <cycle>                      each new POST code
//   COUNTER <name>=<value> <cycle>           each change of an underflow or drop counter
//   DEBUG <text>                             each line of debug-port text
//   PROMPT <cycle>                           the prompt on the screen's last row
//   TYPED <cycle> <text>                     a line typed through KeyboardEvent
//   MOUSE <cycle> <dx> <dy> <buttons>        a MouseRelative packet sent
//   SCREEN <row> |<80 characters>|           the text screen at the end, from VRAM
//   STATUS <field>=<value> ...               the status words at the end
//   SAVE dirty=<n> chunks=<list> epoch=<n> changed_bytes=<n> changed_chunks=<list>
//                                            the Stop's disk save
//   RECORD <72 words>                        the Stop's record
//   ROUNDTRIP <72 words>                     the record after the restore and setup
//   HOLD <cycle> owed=<p0>,<p1>,<p2>         a hold that cut a write burst: the beats
//                                            each port's guard sends, byte enables clear
//   RING-MISMATCH <n> stamp=<clock> word=<w> ring=<hex> status=<hex>
//                                            a status ring record that is not the status
//   CHECK <PASS|FAIL> <what>                 the record, round-trip, hold and status ring checks
//   END <reason> cycles=<n> seconds=<simulated>
// reason: prompt, stopped (the CPU stopped for good), stalled (no
// instruction retired for 2 s: a hang, or HLT with interrupts off), limit,
// or a mailbox step that failed.
//
// --seed N changes every DDR port's timing draws (pc386_ddr_model.h), so a
// rare latency tail lands elsewhere. --preset, --frequency and --turbo set
// the restored record's words 0, 1 and 3, the governor's settings, as
// FogCast writes them (default 0: max). --exercise-input 0 skips the
// FreeDOS keyboard and mouse exercise for a synthetic-disk prompt.
//
// usage: system_tb --disk F [--clock-hz N] [--limit-seconds S] [--prompt TEXT] [--seed N]
//                  [--preset N] [--frequency N] [--turbo N] [--exercise-input 0|1]
#include "Vpc386_system.h"
#include "Vpc386_system___024root.h"
#include "key_events_host.h"
#include "pc386_ddr_model.h"

#include <algorithm>
#include <array>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <fstream>
#include <functional>
#include <iterator>
#include <stdexcept>
#include <string>
#include <vector>

namespace {

constexpr uint32_t IMAGE = 0x08000000u, CHUNK = 65536;
constexpr double PIXEL_HZ = 74.25e6;
// fes.computer 1.1 opcodes, errors and states (mister-packages fes_computer.yaml).
enum : uint8_t {
    OP_IDENTITY = 1, OP_EXECUTION = 2, OP_CONTROLLER_BUTTONS = 4, OP_KEYBOARD_EVENT = 33, OP_KEYBOARD_STATUS = 34, OP_MOUSE_RELATIVE = 11, OP_DISK_INFO = 16,
    OP_DISK_CONTROL = 17, OP_DISK_COMMIT = 22, OP_DISK_DIRTY = 23, OP_DATA_CONTROL = 24, OP_DATA_READ = 25,
    OP_DATA_WRITE = 26, OP_WALL_CLOCK = 28,
};
enum : uint16_t { PREPARE = 0, COMMIT = 1, EJECT = 2, FREEZE = 3, SAVED = 5 };
enum : uint16_t { DATA_FREEZE = 0, DATA_BEGIN = 1, DATA_COMMIT = 2 };
constexpr uint16_t EMPTY = 1, LOADING = 2, READY = 3, VERIFYING = 4, FLAG_ERROR = 8, INVALID_INDEX = 2, INVALID_STATE = 4;
constexpr bool FITTED_FLOPPIES = true;
constexpr unsigned WORDS = 72;
// Holds swept across port 2's write bursts after the round trip, one clock
// apart, until HOLD_CUTS have cut one or HOLD_TRIALS have run. After a
// release the capture writes a short burst every 220 clocks or so, on the
// VGA's reset raster. The CPU's memory traffic moves a hold a clock or two,
// so one pass over that period can cut as few as two.
constexpr unsigned HOLD_CUTS = 4, HOLD_TRIALS = 1024;
// The record the bench restores: preset max unless --preset says, the Sound
// Blaster at 240h, IRQ 5, DMA 1, and a byte in the free CMOS (50h) that only
// the record writes.
constexpr uint16_t SETTINGS[8] = {0, 0, 0, 0, 0x240, 5, 1, 0};
constexpr unsigned MARKER_BYTE = 0x50, MARKER = 0xa5;
// The record also carries CMOS 0Fh = 09h, the shutdown status DOS/4GW leaves
// while it runs, as a record saved at a Stop mid-game holds it. A launch is a
// power-on: POST must boot and clear it, not resume through it (#2353).
constexpr unsigned SHUTDOWN_BYTE = 0x0f, SHUTDOWN_STATUS = 0x09;
// The status ring (pc386_status.sv): the head, then 256 records of 8 words.
constexpr uint32_t RING_HEAD = 0x01000000u, RING_RECORDS = 0x01001000u, RING_MAGIC = 0x50333836u;
constexpr unsigned RING_SLOTS = 256, HISTORY = 1u << 18;  // clocks of status the bench keeps
// The input exercise: the echoed text, INPUT.COM's mouse packets (dx, dy
// screen-down, buttons) and its expected report. The sums are 172 right and
// 72 down, which PS/2 counts as Y -72.
const char *const ECHO_TEXT = "M5:Kb!";
constexpr int PACKETS[10][3] = {{127, 0, 0}, {127, 100, 0}, {46, 100, 0}, {0, 0, 1}, {-128, -128, 1},
                                {0, 0, 0},   {0, 0, 2},     {0, 0, 0},    {0, 0, 1}, {0, 0, 0}};
const char *const MOUSE_REPORT = "MOUSE X=+172 Y=-72 LEFT=2/2 RIGHT=1/1 PACKETS=10";
// INT 16h AH=10h: Up and Delete with the E0 prefix (AL E0h), F1, Shift+A.
const char *const KEYS_REPORT = "KEYS 48E0 3B00 53E0 1E41";

// Port 0 as fes_i386_cpu names it, for pc386::Port0.
struct Port0Signals {
    IData &ddr_address;
    CData &ddr_burstcount, &ddr_read, &ddr_write;
    VlWide<4> &ddr_writedata;
    SData &ddr_byteenable;
    CData &ddr_waitrequest;
    VlWide<4> &ddr_readdata;
    CData &ddr_readdatavalid;
};

// The window as pc386::Port0 reads and writes it: every offset is memory.
struct Port0Memory {
    pc386::Window &window;
    uint8_t *at(uint32_t offset, bool) { return window.at(offset); }
};

pc386::PortSignals port1(Vpc386_system &top) {
    return {&top.p1_address, &top.p1_burstcount, &top.p1_read, &top.p1_write, &top.p1_writedata,
            &top.p1_byteenable, &top.p1_waitrequest, &top.p1_readdata, &top.p1_readdatavalid};
}
pc386::PortSignals port2(Vpc386_system &top) {
    return {&top.p2_address, &top.p2_burstcount, &top.p2_read, &top.p2_write, &top.p2_writedata,
            &top.p2_byteenable, &top.p2_waitrequest, &top.p2_readdata, &top.p2_readdatavalid};
}

std::vector<uint8_t> read_file(const std::string &path) {
    std::ifstream input(path, std::ios::binary);
    if (!input) throw std::runtime_error("cannot read " + path);
    return {std::istreambuf_iterator<char>(input), std::istreambuf_iterator<char>()};
}

uint32_t crc32(const uint8_t *bytes, size_t length) {
    uint32_t c = 0xffffffffu;
    for (size_t n = 0; n < length; ++n) {
        c ^= bytes[n];
        for (int i = 0; i < 8; ++i) c = (c & 1) ? (c >> 1) ^ 0xedb88320u : c >> 1;
    }
    return c ^ 0xffffffffu;
}

// A mailbox step the runtime would fail the launch on.
struct MailboxError : std::runtime_error {
    using std::runtime_error::runtime_error;
};

struct FloppySpec {
    uint8_t unit = 1;
    std::string path;
    bool wp = false;
};

struct SwapSpec {
    std::string prefix;
    uint8_t unit = 1;
    std::string path;
    bool wp = false;
    bool done = false;
};

struct FloppyOutSpec {
    uint8_t unit = 1;
    std::string path;
};

class Bench {
public:
    Bench(std::vector<uint8_t> image, uint32_t clock_hz, double limit_seconds, std::string prompt, uint64_t seed,
          const uint16_t (&governor)[3], bool do_input_exercise, bool do_write_test = true,
          std::vector<FloppySpec> floppies = {}, std::vector<SwapSpec> swaps = {},
          std::vector<FloppyOutSpec> floppy_outs = {}, std::string run_command = {},
          std::vector<std::string> expect_debug = {}, std::vector<std::string> expect_screen = {})
        : ddr0{port0_memory, 0x5eed0020 ^ seed, "port 0"}, ddr1{window, 0x5eed0021 ^ seed, "port 1"},
          ddr2{window, 0x5eed0022 ^ seed, "port 2"}, image(std::move(image)), clock_hz(clock_hz),
          prompt(std::move(prompt)), do_input_exercise(do_input_exercise),
          floppies(std::move(floppies)), swaps(std::move(swaps)), floppy_outs(std::move(floppy_outs)),
          run_command(std::move(run_command)), expect_debug(std::move(expect_debug)),
          expect_screen(std::move(expect_screen)) {
        std::copy(SETTINGS, SETTINGS + 8, settings);
        settings[0] = governor[0];
        settings[1] = governor[1];
        settings[3] = governor[2];
        if (this->image.size() % 512 || this->image.size() < (1u << 20) || this->image.size() > (128u << 20))
            throw std::runtime_error("bad disk image size");
        sys_ps = 1e12 / clock_hz;
        limit = uint64_t(limit_seconds * clock_hz);
        geometry();
#ifdef FES_PCP5_QUAKE
        settings[4] = 0x220;  // Match the guest BLASTER setting.
        quake_open();
#else
        if (do_write_test) write_test();
#endif
    }

    std::string run(const std::string &bios_cpu) {
        // The 1.1 build ID is the package's; the bench's is a pattern.
        for (int word = 0; word < 4; ++word) top.build_id[word] = 0x01234567u * (word + 1);
        top.gpo = 0;
        top.pixel_locked = 0;
        for (int n = 0; n < 32; ++n) clock();
        top.pixel_locked = 1;
        try {
            launch();
            if (!bios_cpu.empty()) return bios_probe(bios_cpu);
            while (reason.empty()) {
                clock();
                if (cycles % 16 == 0) watch();
#ifdef FES_PCP5_QUAKE
                if (reason.empty() && cycles >= quake_next) quake_poll();
#endif
                if (cycles > limit) reason = "limit";
            }
            if (reason == "prompt" && do_input_exercise) exercise_input();
            if (reason == "prompt" && (!run_command.empty() || !expect_debug.empty() || !expect_screen.empty()))
                exercise_command();
            if (reason == "prompt") {
                // The picture must still be live at the end: four more 720p
                // frame times after the exercise, whose rasters the gate counts.
                final_rasters = static_cast<long long>(rasters);
                const uint64_t until = cycles + uint64_t(clock_hz * 4.0 / 60.0) + 1;
                while (cycles < until) clock();
            }
            for (int row = 0; row < 25; ++row) std::printf("SCREEN %d |%s|\n", row, screen_row(row).c_str());
            print_status();
            if (reason == "prompt") stop();
            check_ring();
            check(ring_checked > 0 && ring_mismatches == 0 && ring_late <= 1,
                  "the status ring's " + std::to_string(ring_checked) + " records checked hold the status words (" +
                      std::to_string(ring_late) + " late)");
        } catch (const MailboxError &error) {
            std::printf("MAILBOX %s\n", error.what());
            reason = "mailbox";
        }
#ifdef FES_PCP5_QUAKE
        quake_sync();
        quake_frontier();
#endif
        report_raster();
        std::printf("END %s cycles=%llu seconds=%.3f\n", reason.c_str(), (unsigned long long)cycles,
                    double(cycles) / clock_hz);
        return checks_failed && (reason == "prompt" || reason == "quake-finished") ? "checks-failed" : reason;
    }

private:
#ifdef FES_PCP5_QUAKE
#include "quake_system.inc"
#endif
    // The machine's 720p video word, as machine_tb reads it: complete rasters,
    // and the last one written when FES_PC386_FRAME_OUT names a PPM.
    std::vector<uint32_t> raster = std::vector<uint32_t>(1280 * 720, 0), last_raster;
    unsigned raster_x = 0, raster_y = 0;
    bool raster_started = false, raster_last_de = false, raster_last_vs = false;
    uint64_t rasters = 0, video_de_edges = 0, video_vs_edges = 0;
    long long prompt_rasters = -1, final_rasters = -1;
    void raster_edge(uint32_t word) {
        bool de = word & (1u << 24), vs = word & (1u << 26);
        if (vs && !raster_last_vs) {
            ++video_vs_edges;
            if (raster_started && raster_y == 720) { last_raster = raster; ++rasters; }
            raster_started = true;
            raster_y = 0;
        }
        if (de && !raster_last_de) { raster_x = 0; ++video_de_edges; }
        if (de && raster_started && raster_y < 720 && raster_x < 1280) raster[raster_y * 1280 + raster_x] = word & 0xffffff;
        if (de) ++raster_x;
        if (!de && raster_last_de) ++raster_y;
        raster_last_de = de;
        raster_last_vs = vs;
    }
    void report_raster() {
        uint64_t lit = 0;
        for (uint32_t px : last_raster) lit += px != 0;
        std::printf("FRAME rasters=%llu prompt_rasters=%lld final_rasters=%lld vs_edges=%llu de_edges=%llu nonblack=%llu\n",
                    (unsigned long long)rasters, prompt_rasters, final_rasters, (unsigned long long)video_vs_edges,
                    (unsigned long long)video_de_edges, (unsigned long long)lit);
        save_raster(std::getenv("FES_PC386_FRAME_OUT"));
    }
    void save_raster(const char *out) {
        if (!out || last_raster.empty()) return;
        std::ofstream f(out, std::ios::binary);
        if (!f) throw std::runtime_error(std::string("cannot open the frame output ") + out);
        f << "P6\n1280 720\n255\n";
        for (uint32_t px : last_raster) { char rgb[3] = {char(px >> 16), char(px >> 8), char(px)}; f.write(rgb, 3); }
        f.close();
        if (!f) throw std::runtime_error(std::string("cannot write the frame output ") + out);
    }
    Vpc386_system top;
    pc386::Window window;
    Port0Memory port0_memory{window};
    Port0Signals p0{top.p0_address, top.p0_burstcount, top.p0_read, top.p0_write, top.p0_writedata,
                    top.p0_byteenable, top.p0_waitrequest, top.p0_readdata, top.p0_readdatavalid};
    pc386::Port0<Port0Memory> ddr0;
    pc386::Port ddr1;
    pc386::Port ddr2;
    std::vector<uint8_t> image;
#ifdef FES_PC386_DE25
    std::vector<uint8_t> paged_image;
    std::vector<uint8_t> paged_dirty;
    uint32_t paged_last_seq = 0;
#endif
    uint32_t clock_hz;
    std::string prompt, reason, debug_line;
    uint16_t settings[8];
    uint16_t cylinders = 0;
    uint8_t heads = 0, spt = 0;
    uint8_t hold_sync[2] = {1, 1};  // fes_hps_ddr's synchroniser from ddr_hold
    bool port_held = true, hold_rose = false;
    bool st_busy = false, st_own = false, st_verify = false, st_written = false;
    uint64_t st_latch = 0, st_verify_start = 0, st_idle = 0;
    unsigned hold_owed = 0;          // port 2's write beats owed at the last hold
    double sys_ps = 0, now_ps = 0, pixel_ps = 0;
    uint64_t cycles = 0, limit = 0, progress_at = 0, retired = 0, last_screen = 0;
    int last_post = -1, checks_failed = 0;
    bool write_tested = false;
    uint64_t counters[5] = {};
    bool prompt_seen = false, toggle = false, booted = false, do_input_exercise = true;
    std::vector<FloppySpec> floppies;
    std::vector<SwapSpec> swaps;
    std::vector<FloppyOutSpec> floppy_outs;
    std::string run_command;
    std::vector<std::string> expect_debug, expect_screen;
    std::array<uint32_t, 2> floppy_bytes = {0, 0};
    std::vector<std::string> debug_lines;
    KeyEventsHost keys;
    // The status words before each clock's edge, by clock; the next record
    // to check, and the counts.
    std::vector<std::array<uint64_t, 6>> history = std::vector<std::array<uint64_t, 6>>(HISTORY);
    uint32_t ring_next = 0;
    uint64_t ring_checked = 0, ring_mismatches = 0, ring_late = 0;
    // Each slot's last checked stamp; ~0 before any (no record is stamped ~0).
    std::array<uint64_t, RING_SLOTS> ring_stamp = [] { std::array<uint64_t, RING_SLOTS> a; a.fill(~0ull); return a; }();

    // The geometry machine_tb infers: the first partition's end head and
    // sector, else 16 heads of 63 sectors.
    void geometry() {
        heads = 16; spt = 63;
        if (image[510] == 0x55 && image[511] == 0xaa && image[0x1be + 4]) {
            uint8_t end_head = image[0x1be + 5], end_sector = image[0x1be + 6] & 0x3f;
            if (end_sector) { heads = uint8_t(end_head + 1); spt = end_sector; }
        }
        uint64_t per_cylinder = uint64_t(heads) * spt;
        cylinders = uint16_t(std::min<uint64_t>(image.size() / 512 / per_cylinder, 16383));
    }

    // The fixture's AUTOEXEC.BAT (build_pc386_freedos_image.py) with MD C:\M5
    // for PATH C:\: the directory's entry and cluster are guest sector writes.
    void write_test() {
        static const char before[] = "@ECHO OFF\r\nPROMPT $P$G\r\nPATH C:\\\r\nVER\r\n";
        static const char after[] = "@ECHO OFF\r\nPROMPT $P$G\r\nMD C:\\M5\r\nVER\r\n";
        const size_t length = sizeof before - 1;
        auto at = std::search(image.begin(), image.end(), before, before + length);
        if (at == image.end()) { std::printf("WRITE-TEST absent\n"); return; }
        std::copy(after, after + length, at);
        write_tested = true;
        std::printf("WRITE-TEST %zu\n", size_t(at - image.begin()));
    }

    void clock() {
        bool held = hold_sync[1];
        if (held && !port_held) {
#ifdef FES_PC386_DE25
            // The guards are inside the DE25 window; port 2's open burst is
            // pc386_system's own (pc386_de25_sim's dbg_p2_owed).
            hold_owed = top.dbg_p2_owed;
#else
            hold_owed = ddr2.beats_owed();
#endif
            hold_rose = true;
            if (ddr0.beats_owed() || ddr1.beats_owed() || hold_owed)
                std::printf("HOLD %llu owed=%u,%u,%u\n", (unsigned long long)cycles, ddr0.beats_owed(),
                            ddr1.beats_owed(), hold_owed);
        }
        port_held = held;
        top.p0_reset = top.p1_reset = top.p2_reset = held;
#ifdef FES_PC386_DE25
        // The board's fabric beyond the window's guards is never held: port 0
        // is the arbiter's master and runs on, and ports 1 and 2 are idle.
        ddr0.drive(p0, cycles);
        ddr1.drive(port1(top), cycles);
        ddr2.drive(port2(top), cycles);
#else
        if (held) {
            ddr0.hold(p0);
            ddr1.hold(port1(top));
            ddr2.hold(port2(top));
        } else {
            ddr0.drive(p0, cycles);
            ddr1.drive(port1(top), cycles);
            ddr2.drive(port2(top), cycles);
        }
#endif
        for (unsigned n = 0; n < 6; ++n) history[cycles % HISTORY][n] = status(n);
        probe_status();
#ifdef FES_PCP5_QUAKE
        quake_audio();
#endif
        top.clk = 1;
        top.eval();
        hold_sync[1] = hold_sync[0];
        hold_sync[0] = top.ddr_hold;
        top.clk = 0;
        top.eval();
        ++cycles;
#ifdef FES_PC386_DE25
        service_paged_ata();
#endif
        if (cycles % 32768 == 0) check_ring();
        now_ps += sys_ps;
        while (pixel_ps <= now_ps) {
            top.pixel_clk = !top.pixel_clk;
            top.eval();
            if (top.pixel_clk) raster_edge(top.video);
            pixel_ps += 1e12 / PIXEL_HZ / 2;
        }
        if (top.debug_valid) {
            char c = char(top.debug_byte);
            if (c == '\n') {
                std::printf("DEBUG %s\n", debug_line.c_str());
                debug_lines.push_back(debug_line);
                debug_line.clear();
            }
            else if (c != '\r') debug_line.push_back(c);
        }
    }

    // One GP transaction, as the runtime's: the fields with the old toggle,
    // then the toggle inverted, then the ACK; error bit 22, data 15:0.
    uint16_t exchange(uint8_t opcode, uint8_t index, uint16_t argument, uint16_t *error = nullptr) {
        uint32_t fields = uint32_t(opcode) << 24 | uint32_t(index) << 16 | argument;
        top.gpo = (toggle ? 0x80000000u : 0) | fields;
        for (int n = 0; n < 4; ++n) clock();
        toggle = !toggle;
        top.gpo = (toggle ? 0x80000000u : 0) | fields;
        for (int n = 0; n < 100000; ++n) {
            clock();
            if ((top.gpi >> 24) != 0xf5) throw MailboxError("GPI lost its signature");
            if (bool((top.gpi >> 23) & 1) == toggle) {
                uint16_t code = (top.gpi >> 22) & 1 ? uint16_t(top.gpi) : 0;
                if (error) *error = code;
                else if (code)
                    throw MailboxError("opcode " + std::to_string(opcode) + " index " + std::to_string(index) +
                                       " argument " + std::to_string(argument) + ": error " + std::to_string(code));
                return code ? 0 : uint16_t(top.gpi);
            }
        }
        throw MailboxError("no acknowledgement for opcode " + std::to_string(opcode));
    }

    void identify() {
        std::string words;
        uint16_t w[17];
        for (uint8_t n = 0; n < 17; ++n) {
            w[n] = exchange(OP_IDENTITY, n, 0);
            words += (n ? " " : "") + std::to_string(w[n]);
        }
        std::printf("IDENTITY %s\n", words.c_str());
        // Magic, transport 1.0, fes.computer 1.1, then the capability words:
        // video, gamepad ports, audio, mouse, HPS DDR and session display; bits 16-19,
        // 24 (key events) and 25 (atapi-cd), plus 22 where floppy drives are fitted.
        constexpr uint16_t high = FITTED_FLOPPIES ? 0x034f : 0x030f;
        if (w[0] != 0x4546 || w[1] != 0x3153 || w[2] != 1 || w[3] != 0 || w[4] != 4 || w[5] != 1 || w[6] != 1 ||
            w[7] != 0x310d || w[16] != high)
            throw MailboxError("identity is not fes.computer 1.1 with the pc386 interfaces");
    }

    void restore(const std::vector<uint16_t> &words) {
        exchange(OP_DATA_CONTROL, 0, DATA_BEGIN);
        for (unsigned n = 0; n < WORDS; ++n) exchange(OP_DATA_WRITE, uint8_t(n), words[n]);
        exchange(OP_DATA_CONTROL, 0, DATA_COMMIT);
    }

    std::vector<uint16_t> capture() {
        exchange(OP_DATA_CONTROL, 0, DATA_FREEZE);
        std::vector<uint16_t> words;
        for (unsigned n = 0; n < WORDS; ++n) words.push_back(exchange(OP_DATA_READ, uint8_t(n), 0));
        return words;
    }

    uint16_t poll_disk(uint64_t *since = nullptr, uint8_t unit = 0) {
        uint64_t start = cycles;
        for (;;) {
            if (cycles > limit) throw MailboxError("disk verification exceeded --limit-seconds");
            uint16_t state = exchange(OP_DISK_INFO, uint8_t(unit * 8 + 5), 0);
            if (state != VERIFYING) {
                if (since) *since = cycles - start;
                return state;
            }
            for (int n = 0; n < 4096; ++n) clock();
            if (cycles > limit) throw MailboxError("disk verification exceeded --limit-seconds");
        }
    }

    void commit_disk(uint32_t crc) {
        uint32_t sectors = uint32_t(image.size() / 512);
        const uint16_t words[8] = {uint16_t(sectors), uint16_t(sectors >> 16), cylinders, heads, spt,
                                   uint16_t(crc), uint16_t(crc >> 16), 0};
        for (uint8_t n = 0; n < 8; ++n) exchange(OP_DISK_COMMIT, n, words[n]);
        exchange(OP_DISK_CONTROL, 0, COMMIT);
    }

    static void floppy_geometry(uint32_t bytes, uint16_t &cyls, uint16_t &fheads, uint16_t &fspt) {
        switch (bytes) {
        case 163840u:  cyls = 40; fheads = 1; fspt = 8;  return;
        case 184320u:  cyls = 40; fheads = 1; fspt = 9;  return;
        case 327680u:  cyls = 40; fheads = 2; fspt = 8;  return;
        case 368640u:  cyls = 40; fheads = 2; fspt = 9;  return;
        case 737280u:  cyls = 80; fheads = 2; fspt = 9;  return;
        case 1228800u: cyls = 80; fheads = 2; fspt = 15; return;
        case 1474560u: cyls = 80; fheads = 2; fspt = 18; return;
        case 1720320u: cyls = 80; fheads = 2; fspt = 21; return;
        default: throw MailboxError("unsupported floppy size " + std::to_string(bytes));
        }
    }

    uint64_t stage_floppy(uint8_t unit, const std::vector<uint8_t> &bytes, bool wp) {
        if (unit != 1 && unit != 2) throw MailboxError("bad floppy unit");
        const uint32_t AT = 0x01800000u + uint32_t(unit - 1) * 0x00400000u;
        uint16_t cyls = 0, fheads = 0, fspt = 0;
        floppy_geometry(uint32_t(bytes.size()), cyls, fheads, fspt);
        exchange(OP_DISK_CONTROL, unit, PREPARE);
        for (uint32_t at = 0; at < bytes.size(); at += 1u << 20)
            std::memcpy(window.at(AT + at), bytes.data() + at, std::min<uint32_t>(1u << 20, uint32_t(bytes.size()) - at));
        const uint32_t crc = crc32(bytes.data(), bytes.size());
        const uint16_t words[8] = {uint16_t(bytes.size() / 512), 0, cyls, fheads, fspt,
                                   uint16_t(crc), uint16_t(crc >> 16), uint16_t(wp ? 1 : 0)};
        for (uint8_t n = 0; n < 8; ++n) exchange(OP_DISK_COMMIT, uint8_t(unit * 8 + n), words[n]);
        exchange(OP_DISK_CONTROL, unit, COMMIT);
        uint64_t took = 0;
        if (poll_disk(&took, unit) != READY) throw MailboxError("the core did not match the floppy's CRC");
        floppy_bytes[unit - 1] = uint32_t(bytes.size());
        return took;
    }

    // Launch floppies (step 5): explicit --floppy specs, or the default 1.2M
    // pattern image in B: (unit 2).
    void insert_floppy() {
        if (!floppies.empty()) {
            for (const auto &spec : floppies) {
                const auto bytes = read_file(spec.path);
                const uint64_t took = stage_floppy(spec.unit, bytes, spec.wp);
                std::printf("FLOPPY %llu unit=%u sectors=%zu verify_cycles=%llu wp=%u\n", (unsigned long long)cycles,
                            unsigned(spec.unit), bytes.size() / 512, (unsigned long long)took, unsigned(spec.wp));
            }
            return;
        }
        constexpr uint8_t UNIT = 2;
        constexpr uint32_t BYTES = 1228800u;
        std::vector<uint8_t> floppy(BYTES);
        for (uint32_t n = 0; n < BYTES; ++n) floppy[n] = uint8_t(n * 7 + (n >> 9));
        const uint64_t took = stage_floppy(UNIT, floppy, false);
        std::printf("FLOPPY %llu unit=%u sectors=%u verify_cycles=%llu\n", (unsigned long long)cycles, unsigned(UNIT),
                    BYTES / 512, (unsigned long long)took);
    }

    void launch() {
        identify();
        if (!FITTED_FLOPPIES) {
            for (const uint8_t unit : {1, 2}) {
                uint16_t control_error = 0, commit_error = 0;
                exchange(OP_DISK_CONTROL, unit, PREPARE, &control_error);
                exchange(OP_DISK_COMMIT, uint8_t(unit * 8), 1, &commit_error);
                if (control_error != INVALID_INDEX || commit_error != INVALID_INDEX ||
                    exchange(OP_DISK_INFO, uint8_t(unit * 8), 0) != 0)
                    throw MailboxError("an unfitted floppy has a live storage endpoint");
            }
            std::printf("CHECK PASS only ATA unit zero exposes storage\n");
        }
        if (FITTED_FLOPPIES) {
            // Unit 3 ATAPI CD starts unattached with empty tray until Prepare/Eject.
            if (exchange(OP_DISK_INFO, 3 * 8 + 5, 0) != EMPTY ||
                exchange(OP_DISK_INFO, 3 * 8 + 0, 0) != 2048u)
                throw MailboxError("unexpected initial ATAPI CD unit 3 info");
        }
        std::vector<uint16_t> record(WORDS, 0);
        std::copy(settings, settings + 8, record.begin());
        record[8 + MARKER_BYTE / 2] = uint16_t(MARKER << (8 * (MARKER_BYTE & 1)));
        record[8 + SHUTDOWN_BYTE / 2] |= uint16_t(SHUTDOWN_STATUS << (8 * (SHUTDOWN_BYTE & 1)));
        restore(record);
        std::printf("RESTORE %llu\n", (unsigned long long)cycles);
        // 2026-10-31 12:00:00, a Saturday (7).
        const uint16_t clock_words[4] = {2026, 10 | 31 << 8, 12, 0 | 7 << 8};
        for (uint8_t n = 0; n < 4; ++n) exchange(OP_WALL_CLOCK, n, clock_words[n]);
        std::printf("CLOCK %llu\n", (unsigned long long)cycles);
        exchange(OP_CONTROLLER_BUTTONS, 0, 0x0015);
        exchange(OP_CONTROLLER_BUTTONS, 1, 0x002a);
        exchange(OP_CONTROLLER_BUTTONS, 0, 0);
        exchange(OP_CONTROLLER_BUTTONS, 1, 0);
        exchange(OP_DISK_CONTROL, 0, PREPARE);
#ifdef FES_PC386_DE25
        // DE25 demand-paged ATA (fes.fabric.de25-ata-paged 1.0): zero the 8 KiB
        // control/data region and serve sectors out of paged_image on demand.
        paged_image = image;
        paged_dirty.assign((image.size() + CHUNK - 1) / CHUNK, 0);
        paged_last_seq = 0;
        std::memset(window.at(IMAGE), 0, 0x2000u);
        uint32_t max_bytes = uint32_t(exchange(OP_DISK_INFO, 2, 0)) | (uint32_t(exchange(OP_DISK_INFO, 3, 0)) << 16);
        if (max_bytes != 0x80000000u)
            throw MailboxError("DE25 paged ATA DiskInfo max_bytes is not 2 GiB");
        commit_disk(0);
        uint64_t took = 0;
        if (poll_disk(&took) != READY) throw MailboxError("DE25 paged ATA Commit did not reach ready");
        std::printf("DISK %llu sectors=%zu verify_cycles=%llu\n", (unsigned long long)cycles, image.size() / 512,
                    (unsigned long long)took);
#else
        for (size_t at = 0; at < image.size(); at += 1u << 20) {
            size_t length = std::min<size_t>(1u << 20, image.size() - at);
            std::memcpy(window.at(IMAGE + uint32_t(at)), image.data() + at, length);
        }
        const uint32_t crc = crc32(image.data(), image.size());
        commit_disk(~crc);
        uint16_t state = poll_disk(), flags = exchange(OP_DISK_INFO, 6, 0);
        if (state != LOADING || !(flags & FLAG_ERROR)) throw MailboxError("a wrong CRC did not leave the unit loading");
        std::printf("CRC-REJECTED %llu flags=%u\n", (unsigned long long)cycles, flags);
        commit_disk(crc);
        uint64_t took = 0;
        if (poll_disk(&took) != READY) throw MailboxError("the core did not match the image's CRC");
        std::printf("DISK %llu sectors=%zu verify_cycles=%llu\n", (unsigned long long)cycles, image.size() / 512,
                    (unsigned long long)took);
#endif
        if (FITTED_FLOPPIES) insert_floppy();
        exchange(OP_EXECUTION, 0, 1);
        progress_at = cycles;
        std::printf("RELEASE %llu\n", (unsigned long long)cycles);
    }

    void process_swaps() {
        for (auto &sw : swaps) {
            if (sw.done) continue;
            bool matched = false;
            for (const std::string &text : debug_lines)
                if (text.compare(0, sw.prefix.size(), sw.prefix) == 0) { matched = true; break; }
            if (!matched) continue;
            sw.done = true;
            const auto bytes = read_file(sw.path);
            const uint64_t took = stage_floppy(sw.unit, bytes, sw.wp);
            std::printf("SWAP %llu unit=%u prefix=%s bytes=%zu verify_cycles=%llu wp=%u\n",
                        (unsigned long long)cycles, unsigned(sw.unit), sw.prefix.c_str(), bytes.size(),
                        (unsigned long long)took, unsigned(sw.wp));
        }
    }

    // Clocks, following the machine, for `seconds`, or until `done`; false
    // if the CPU stopped or stalled first, or time ran out.
    bool run_until(double seconds, const std::function<bool()> &done = nullptr) {
        uint64_t end = cycles + uint64_t(seconds * clock_hz);
        while (cycles < end) {
            clock();
            if (cycles % 16 == 0) {
                watch();
                if (!reason.empty() && reason != "prompt") return false;
                if (cycles % 4096 == 0) {
                    process_swaps();
                    if (done && done()) return true;
                }
            }
        }
        return !done;
    }
    // A key's change, sent as the runtime sends it: the host's steps, a
    // millisecond apart, until the core has accepted the difference and every
    // queued event is delivered or dropped.
    bool key_change(uint8_t usage, bool shift, bool down) {
        keys.desired[usage] = down;
        if (shift) keys.desired[0xe1] = down;   // left Shift
        for (int steps = 0; !keys.settled(); ++steps) {
            if (steps == 200) {
                reason = "keyboard";
                return false;
            }
            keys.step([&](uint8_t code, bool press) { return exchange(OP_KEYBOARD_EVENT, code, press); },
                      [&] { return exchange(OP_KEYBOARD_STATUS, 0, 0); });
            if (!keys.settled() && !run_until(0.001)) return false;
        }
        return true;
    }
    bool tap(uint8_t usage, bool shift) {
        return key_change(usage, shift, true) && run_until(0.008) && key_change(usage, shift, false) &&
               run_until(0.008);
    }
    bool type(const std::string &text) {
        std::string shown = text;
        std::replace(shown.begin(), shown.end(), '\n', '|');
        std::printf("TYPED %llu %s\n", (unsigned long long)cycles, shown.c_str());
        for (char c : text) {
            bool shift = (c >= 'A' && c <= 'Z') || c == ':' || c == '!';
            char lower = c >= 'A' && c <= 'Z' ? char(c - 'A' + 'a') : c;
            uint8_t usage = lower >= 'a' && lower <= 'z' ? uint8_t(0x04 + lower - 'a')
                          : lower >= '1' && lower <= '9' ? uint8_t(0x1e + lower - '1')
                          : lower == '!' ? 0x1e : lower == ':' ? 0x33 : lower == ' ' ? 0x2c : lower == '\n' ? 0x28 : 0;
            if (!usage) throw std::runtime_error("system_tb cannot type that");
            if (!tap(usage, shift)) return false;
        }
        return true;
    }
    bool debug_seen(const std::string &prefix, std::string *line = nullptr) {
        for (const std::string &text : debug_lines)
            if (text.compare(0, prefix.size(), prefix) == 0) { if (line) *line = text; return true; }
        return false;
    }
    bool screen_contains(const std::string &needle) {
        for (int row = 0; row < 25; ++row)
            if (screen_row(row).find(needle) != std::string::npos) return true;
        return false;
    }
    bool debug_contains(const std::string &needle) {
        for (const std::string &text : debug_lines)
            if (text.find(needle) != std::string::npos) return true;
        return false;
    }
    void exercise_command() {
        booted = true;
        if (!run_command.empty() && !type(run_command + "\n")) {
            check(false, "failed to type command " + run_command);
            return;
        }
        const double remaining = limit > cycles ? double(limit - cycles) / clock_hz : 0.1;
        bool ok = run_until(remaining, [&] {
            for (const auto &d : expect_debug)
                if (!debug_contains(d)) return false;
            for (const auto &s : expect_screen)
                if (!screen_contains(s)) return false;
            return last_row() == prompt;
        });
        check(ok, "command completed and satisfied expectations");
    }
    bool screen_has(const std::string &text) {
        for (int row = 0; row < 25; ++row) {
            std::string line = screen_row(row);
            line.erase(line.find_last_not_of(' ') + 1);
            if (line == text) return true;
        }
        return false;
    }

    // A separate short ROM test. The guest is the disposable probe.asm
    // image, never a user's disk. Send ordinary mailbox key events. A guest
    // PASS is distinct from the FreeDOS, video and Stop checks in run().
    std::string bios_probe(const std::string &cpu) {
        const auto contains = [&](const std::string &text) {
            for (int row = 0; row < 25; ++row)
                if (screen_row(row).find(text) != std::string::npos) return true;
            return false;
        };
        bool post = run_until(0.5, [&] { return last_post == 0x51; }) &&
                    contains("FES AT System BIOS") && contains("Main Processor  : " + cpu);
        check(post, "FES AT POST identifies " + cpu);
        bool setup = post && tap(0x4c, false) && contains("CMOS SETUP UTILITY");
        check(setup, "Delete opens Setup");
        bool saved = setup && tap(0x51, false) && tap(0x28, false) && contains("[Off]") &&
                     tap(0x43, false) && contains("Save to CMOS") && tap(0x1c, false);
        check(saved, "Down, Enter, F10, Y disable NumLock and save");
        bool guest = saved && run_until(2.5, [&] { return debug_seen("AT "); }) && debug_seen("AT BIOS PASS");
        check(guest, "guest BIOS services and CHS write / packet read");
        check(counters[4] == 1, "8042 CPU reset and CMOS 0Ah resume");
        if (!guest)
            for (int row = 0; row < 25; ++row) std::printf("SCREEN %d |%s|\n", row, screen_row(row).c_str());
        print_status();
        return guest && !checks_failed ? "bios-pass" : "bios-failed";
    }

    // Keyboard and mouse at the prompt, as the runtime delivers them.
    void exercise_input() {
        booted = true;
        bool echoed = type(std::string("echo ") + ECHO_TEXT + "\n") &&
                      run_until(2, [&] { return screen_has(ECHO_TEXT) && last_row() == prompt; });
        check(echoed, std::string("the typed echo printed ") + ECHO_TEXT);
        if (reason != "prompt") return;
        // Enter is tapped like every other key, so its break reaches the 8042
        // while INPUT.COM's INT 15h C205h runs (#1330).
        bool ready = type("input\n") && run_until(3, [&] { return debug_seen("MOUSE READY"); });
        check(ready, "INPUT.COM enabled the mouse through INT 15h C2xx");
        if (!ready) return;
        for (const auto &packet : PACKETS) {
            std::printf("MOUSE %llu %d %d %d\n", (unsigned long long)cycles, packet[0], packet[1], packet[2]);
            exchange(OP_MOUSE_RELATIVE, uint8_t(packet[2]), uint16_t(uint8_t(packet[1]) << 8 | uint8_t(packet[0])));
            if (!run_until(0.02)) return;
        }
        // Up, F1, Delete, Shift+A, then q ends it.
        for (auto [usage, shift] : {std::pair<uint8_t, bool>{0x52, false}, {0x3a, false}, {0x4c, false},
                                    {0x04, true}, {0x14, false}})
            if (!tap(usage, shift)) return;
        std::string mouse, keys;
        bool reported = run_until(2, [&] { return debug_seen("KEYS") && last_row() == prompt; });
        debug_seen("MOUSE X=", &mouse);
        debug_seen("KEYS", &keys);
        check(reported && mouse == MOUSE_REPORT, "the guest's mouse sums, button changes and Y sign: " + mouse);
        check(reported && keys == KEYS_REPORT, "the guest's codes for Up, F1, Delete and Shift+A: " + keys);
    }

    void check(bool ok, const std::string &what) {
        std::printf("CHECK %s %s\n", ok ? "PASS" : "FAIL", what.c_str());
        if (!ok) ++checks_failed;
    }
    static unsigned cmos(const std::vector<uint16_t> &words, unsigned byte) {
        return (words[8 + byte / 2] >> (8 * (byte & 1))) & 0xff;
    }
    static bool valid_bcd(unsigned value, unsigned max_tens) {
        return (value & 0x0f) <= 9 && (value >> 4) <= max_tens;
    }
    static std::string join(const std::vector<uint16_t> &words) {
        std::string text;
        for (size_t n = 0; n < words.size(); ++n) text += (n ? " " : "") + std::to_string(words[n]);
        return text;
    }

    // The runtime's Stop: the disk saved, then the record, then Hold.
    void stop() {
        exchange(OP_DISK_CONTROL, 0, FREEZE);
        std::vector<unsigned> chunks;
#ifdef FES_PC386_DE25
        for (size_t idx = 0; idx < paged_dirty.size(); ++idx)
            if (paged_dirty[idx]) chunks.push_back(unsigned(idx));
        std::vector<unsigned> changed_chunks;
        size_t changed = 0;
        for (size_t at = 0; at < image.size(); at += CHUNK) {
            size_t length = std::min<size_t>(CHUNK, image.size() - at), differ = 0;
            for (size_t n = 0; n < length; ++n) differ += paged_image[at + n] != image[at + n];
            if (differ) changed_chunks.push_back(unsigned(at / CHUNK));
            changed += differ;
        }
#else
        for (uint8_t word = 0; word < 128; ++word) {
            uint16_t bits = exchange(OP_DISK_DIRTY, word, 0);
            for (unsigned bit = 0; bit < 16; ++bit)
                if (bits & (1u << bit)) chunks.push_back(word * 16u + bit);
        }
        // What the guest changed, chunk by chunk, against the image staged.
        std::vector<unsigned> changed_chunks;
        size_t changed = 0;
        for (size_t at = 0; at < image.size(); at += CHUNK) {
            size_t length = std::min<size_t>(CHUNK, image.size() - at), differ = 0;
            for (size_t n = 0; n < length; ++n) differ += window.byte(IMAGE + uint32_t(at + n)) != image[at + n];
            if (differ) changed_chunks.push_back(unsigned(at / CHUNK));
            changed += differ;
        }
#endif
        auto join_chunks = [](const std::vector<unsigned> &list) {
            std::string text;
            for (unsigned chunk : list) text += (text.empty() ? "" : ",") + std::to_string(chunk);
            return text.empty() ? std::string("-") : text;
        };
        uint16_t epoch = exchange(OP_DISK_INFO, 7, 0);
        exchange(OP_DISK_CONTROL, 0, SAVED);
        std::printf("SAVE dirty=%zu chunks=%s epoch=%u changed_bytes=%zu changed_chunks=%s\n", chunks.size(),
                    join_chunks(chunks).c_str(), epoch, changed, join_chunks(changed_chunks).c_str());
        check(std::includes(chunks.begin(), chunks.end(), changed_chunks.begin(), changed_chunks.end()),
              "every chunk the guest changed is in the dirty map");
        if (write_tested)
            check(!changed_chunks.empty() && epoch != 0, "MD C:\\M5 wrote the disk, and the epoch counted it");
        check(exchange(OP_DISK_DIRTY, 0, 0) == 0 && (exchange(OP_DISK_INFO, 6, 0) & 1) == 0,
              "Saved clears the dirty map and flag");

        std::vector<uint16_t> record = capture();
        std::printf("RECORD %s\n", join(record).c_str());
        for (const auto &fo : floppy_outs) {
            if (exchange(OP_DISK_INFO, uint8_t(fo.unit * 8 + 5), 0) != READY)
                throw MailboxError("floppy output unit is not ready");
            exchange(OP_DISK_CONTROL, fo.unit, FREEZE);
            const uint32_t len = floppy_bytes[fo.unit - 1];
            const uint32_t AT = 0x01800000u + uint32_t(fo.unit - 1) * 0x00400000u;
            std::ofstream out(fo.path, std::ios::binary);
            if (!out) throw std::runtime_error("cannot open --floppy-out " + fo.path);
            for (uint32_t at = 0; at < len; at += 1u << 20)
                out.write(reinterpret_cast<const char *>(window.at(AT + at)),
                          std::min<uint32_t>(1u << 20, len - at));
            out.close();
            if (!out) throw std::runtime_error("cannot write --floppy-out " + fo.path);
            exchange(OP_DISK_CONTROL, fo.unit, SAVED);
            std::printf("FLOPPY-OUT %u %s bytes=%u\n", unsigned(fo.unit), fo.path.c_str(), len);
        }
        exchange(OP_EXECUTION, 0, 0);
#ifdef FES_PC386_DE25
        wait_window_drain();
        check(true, "Stop holds and drains the DE25 window");
#endif
        check(cmos(record, 0x10) == 0x42, "CMOS 10h holds A: 1.44M and B: 1.2M floppy types");
        check(std::equal(settings, settings + 8, record.begin()), "the record keeps the restored settings");
        check(cmos(record, MARKER_BYTE) == MARKER, "CMOS 50h keeps the restored byte");
        check(cmos(record, SHUTDOWN_BYTE) == 0,
              "CMOS 0Fh: the launch's POST took the restored shutdown status 09h as a power-on and cleared it");
        check(cmos(record, 0x60) == 0x24 && cmos(record, 0x61) == 5 && cmos(record, 0x62) == 1,
              "CMOS 60h-62h hold the restored Sound Blaster setting");
        check(cmos(record, 0x12) == 0xf0 && cmos(record, 0x15) == (640 & 0xff) && cmos(record, 0x16) == (640 >> 8),
              "CMOS 12h and 15h-16h hold the disk and base memory");
        unsigned sum = 0;
        for (unsigned byte = 0x10; byte <= 0x2d; ++byte) sum += cmos(record, byte);
        check(cmos(record, 0x2e) == (sum >> 8 & 0xff) && cmos(record, 0x2f) == (sum & 0xff),
              "CMOS 2Eh-2Fh hold the checksum of 10h-2Dh");
        check(cmos(record, 0x32) == 0x20, "CMOS 32h holds the wall clock's century");
        check(valid_bcd(cmos(record, 0x00), 5) && cmos(record, 0x00) != 0 && cmos(record, 0x02) == 0 &&
                  cmos(record, 0x04) == 0x12 && cmos(record, 0x06) == 7 && cmos(record, 0x07) == 0x31 &&
                  cmos(record, 0x08) == 0x10 && cmos(record, 0x09) == 0x26 && cmos(record, 0x0b) == 0x02 &&
                  cmos(record, 0x0d) == 0x80,
              "CMOS 00h-0Dh retain seconds, minutes, hours, weekday, day and the 2026-10 clock mode");

        // The record back through the RTC: restore, release until the CMOS
        // setup has run, and read it again.
        restore(record);
        exchange(OP_EXECUTION, 0, 1);
        for (int n = 0; n < 1024; ++n) clock();
        std::vector<uint16_t> again = capture();
        exchange(OP_EXECUTION, 0, 0);
        std::printf("ROUNDTRIP %s\n", join(again).c_str());
        // The settings and CMOS RAM (0Eh-7Fh) come back; 00h-0Dh are the
        // running clock's.
        check(std::equal(record.begin(), record.begin() + 8, again.begin()) &&
                  std::equal(record.begin() + 15, record.end(), again.begin() + 15),
              "the record's settings and CMOS RAM make the round trip through the RTC");
        check(valid_bcd(cmos(again, 0x00), 5) && valid_bcd(cmos(again, 0x02), 5) &&
                  valid_bcd(cmos(again, 0x04), 2) && cmos(again, 0x04) <= 0x23 && cmos(again, 0x06) == 7 &&
                  cmos(again, 0x07) == 0x31 && cmos(again, 0x08) == 0x10 && cmos(again, 0x09) == 0x26,
              "the running clock keeps valid seconds, minutes, hours, weekday and date after restore");
        hold_trials();
        if (FITTED_FLOPPIES) {
            // Exercise unit 3 ATAPI CD mailbox transitions while held at teardown.
            exchange(OP_DISK_CONTROL, 3, PREPARE);
            check(exchange(OP_DISK_INFO, 3 * 8 + 5, 0) == LOADING,
                  "ATAPI CD unit 3 enters LOADING on Prepare");
            uint16_t freeze_err = 0;
            exchange(OP_DISK_CONTROL, 3, FREEZE, &freeze_err);
            check(freeze_err == INVALID_STATE, "ATAPI CD unit 3 rejects Freeze");
            exchange(OP_DISK_CONTROL, 3, COMMIT);
            check(exchange(OP_DISK_INFO, 3 * 8 + 5, 0) == READY &&
                  exchange(OP_DISK_INFO, 3 * 8 + 7, 0) == 1,
                  "ATAPI CD unit 3 enters READY with epoch 1 on Commit");
            exchange(OP_DISK_CONTROL, 3, EJECT);
            check(exchange(OP_DISK_INFO, 3 * 8 + 5, 0) == EMPTY &&
                  exchange(OP_DISK_INFO, 3 * 8 + 7, 0) == 2,
                  "ATAPI CD unit 3 returns to EMPTY with epoch 2 on Eject");
        }
    }

#ifdef FES_PC386_DE25
    void service_paged_ata() {
        if (paged_image.empty()) return;
        uint64_t req = 0;
        std::memcpy(&req, window.at(IMAGE + 0x0000u), 8);
        const uint32_t seq = uint32_t(req & 0xffffffffu);
        if (seq == 0 || seq == paged_last_seq) return;
        const bool is_write = ((req >> 32) & 1u) != 0;
        const uint64_t lba = req >> 36;
        uint32_t status = 0;
        const uint64_t byte_offset = lba * 512ull;
        if (byte_offset + 512ull > paged_image.size()) {
            status = 2u;  // OUT_OF_RANGE
        } else if (is_write) {
            std::memcpy(paged_image.data() + byte_offset, window.at(IMAGE + 0x1000u), 512);
            paged_dirty[size_t(byte_offset / CHUNK)] = 1;
        } else {
            std::memcpy(window.at(IMAGE + 0x1000u), paged_image.data() + byte_offset, 512);
        }
        const uint64_t rsp = (uint64_t(status) << 32) | uint64_t(seq);
        std::memcpy(window.at(IMAGE + 0x0008u), &rsp, 8);
        paged_last_seq = seq;
    }

    void wait_window_drain() {
        for (unsigned n = 0; n < 100000; ++n) {
            if (top.ddr_hold && top.window_drained) return;
            clock();
        }
        std::printf("WINDOW drain exec_reset=%u hold=%u dbg=%08x\n",
                    unsigned(top.exec_reset), unsigned(top.ddr_hold), unsigned(top.dbg_window));
        throw MailboxError("Execution hold did not drain the DE25 window");
    }
#endif

    // Holds swept across port 2's write bursts: HOLD_CUTS of them must cut
    // one, and the trial after each must see port 2 take write beats again.
    // The trial after the last cut only follows up.
    void hold_trials() {
        unsigned trials = 0, cuts = 0, resumed = 0;
        bool cut = false;
        do {
            exchange(OP_EXECUTION, 0, 1);
#ifdef FES_PC386_DE25
            uint64_t written = top.dbg_p2_written;
#else
            uint64_t written = ddr2.beats_written;
#endif
            for (unsigned n = 0; n < 1024 + trials; ++n) clock();
#ifdef FES_PC386_DE25
            resumed += cut && top.dbg_p2_written > written;
#else
            resumed += cut && ddr2.beats_written > written;
#endif
            hold_rose = false;
            exchange(OP_EXECUTION, 0, 0);
            for (unsigned n = 0; !hold_rose; ++n) {
                if (n == 100000) {
#ifdef FES_PC386_DE25
                    std::printf("WINDOW trial=%u dbg=%08x status0=%016llx\n", trials, unsigned(top.dbg_window),
                                (unsigned long long)status(0));
                    std::fflush(stdout);
#endif
                    throw MailboxError("Execution hold did not hold the DDR ports");
                }
                clock();
            }
            cut = hold_owed != 0 && cuts < HOLD_CUTS;
#ifdef FES_PC386_DE25
            wait_window_drain();
#endif
            cuts += cut;
        } while ((++trials < HOLD_TRIALS && cuts < HOLD_CUTS) || cut);
        check(cuts == HOLD_CUTS && resumed == cuts,
              "holds cut a port 2 write burst in " + std::to_string(cuts) + " of " + std::to_string(trials) +
                  " trials, and port 2 took write beats after each release");
    }

    // Text mode: character n at planar offset 2n in plane 0.
    std::string screen_row(int row) {
        std::string text;
        for (int column = 0; column < 80; ++column) {
            uint8_t c = pc386::vram_byte(window, 2 * (row * 80 + column), 0);
            text.push_back(c >= 0x20 && c < 0x7f ? char(c) : ' ');
        }
        return text;
    }
    std::string last_row() {
        for (int row = 24; row >= 0; --row) {
            std::string text = screen_row(row);
            text.erase(text.find_last_not_of(' ') + 1);
            if (!text.empty()) return text;
        }
        return "";
    }

    uint64_t ring_word(uint32_t offset) {
        uint64_t value;
        std::memcpy(&value, window.at(offset), 8);
        return value;
    }

    // The status ring's writer against the disk on the aux port they share
    // (system_probe.vlt): each CRC pass's idle aux clocks, every record that
    // waits over 1,000 clocks for the port, and every record a port 2 reset
    // clears before it is written.
    void probe_status() {
#ifdef FES_PC386_DE25
        // pc386_de25_sim exports the same four signals (dbg_status).
        unsigned s = top.dbg_status;
        bool busy = s & 1, own = s & 2, aux = s & 12, verify = s & 16;
#else
        const auto *root = top.rootp;
        bool busy = root->pc386_system__DOT__ring__DOT__status_ring__DOT__busy;
        bool own = root->pc386_system__DOT__ring__DOT__status_ring__DOT__own;
        bool aux = root->pc386_system__DOT__disk_aux_read || root->pc386_system__DOT__disk_aux_write;
        bool verify = root->pc386_system__DOT__verifying;
#endif
        if (verify && !st_verify) { st_verify_start = cycles; st_idle = 0; }
        if (verify && !aux) ++st_idle;
        if (!verify && st_verify)
            std::printf("STATUS-VERIFY %llu..%llu idle_clocks=%llu\n", (unsigned long long)st_verify_start,
                        (unsigned long long)cycles, (unsigned long long)st_idle);
        if (busy && !st_busy) { st_latch = cycles; st_written = false; }
        if (own && !st_own) {
            if (!st_written && cycles - st_latch > 1000)
                std::printf("STATUS-WAIT latched=%llu own=%llu verify=%d\n", (unsigned long long)st_latch,
                            (unsigned long long)cycles, int(verify));
            st_written = true;
        }
        if (!busy && st_busy && !st_written)
            std::printf("STATUS-CLEARED latched=%llu at=%llu verify=%d\n", (unsigned long long)st_latch,
                        (unsigned long long)cycles, int(verify));
        st_busy = busy; st_own = own; st_verify = verify;
    }

    // The records written since the last look, as the HPS reads them: the
    // head's count, then each record whose word 0 names it. A port 2 reset
    // starts the count again, so each slot's stamp says what is new. 32768
    // clocks is half a period, so no record is missed or overwritten between
    // looks. The core's clock count is one
    // behind cycles: the bench's first clock() is Verilator's settle, not a
    // rising edge. A record the disk's CRC pass kept off the port until its
    // clock left the history is counted late, not checked.
    void check_ring() {
        uint64_t head = ring_word(RING_HEAD);
        if (uint32_t(head >> 32) != RING_MAGIC) return;
        uint32_t count = uint32_t(head);
        // A port 2 reset restarts the writer's count but not the head word in
        // memory, so the count alone can't say which records are new: a ring
        // rewritten back up to the count the bench last read looked like
        // nothing new (#2038). Every check scans the slots the count names, and
        // a record is new when its stamp differs from the one last checked in
        // its slot; a rewritten record's stamp is always later. A record the
        // count newly names must be there: a slot that doesn't name its
        // record is a mismatch the first time the count covers it.
        uint32_t fresh = count < ring_next ? 0 : ring_next;
        if (count - fresh > RING_SLOTS) {
            for (uint32_t n = fresh; n < count - RING_SLOTS; ++n)
                std::printf("RING-MISMATCH %u lapped before the bench read it\n", n);
            ring_mismatches += count - RING_SLOTS - fresh;
        }
        ring_next = count;
        for (uint32_t n = count > RING_SLOTS ? count - RING_SLOTS : 0; n < count; ++n) {
            uint32_t at = RING_RECORDS + 64 * (n % RING_SLOTS);
            uint64_t stamp = ring_word(at + 56);
            if (ring_word(at) != (uint64_t(n) << 32 | RING_MAGIC)) {
                if (n >= fresh) {
                    std::printf("RING-MISMATCH %u stamp=%llu word=0 ring=%016llx status=-\n", n,
                                (unsigned long long)stamp, (unsigned long long)ring_word(at));
                    ++ring_mismatches;
                }
                continue;
            }
            if (stamp == ring_stamp[n % RING_SLOTS]) continue;
            ring_stamp[n % RING_SLOTS] = stamp;
            if (stamp + 1 < cycles && cycles - stamp - 1 >= HISTORY) {
                std::printf("RING-LATE %u stamp=%llu seen=%llu\n", n, (unsigned long long)stamp,
                            (unsigned long long)cycles);
                ++ring_late;
                continue;
            }
            if (stamp + 1 >= cycles) {
                std::printf("RING-MISMATCH %u stamp=%llu word=0 ring=%016llx status=-\n", n,
                            (unsigned long long)stamp, (unsigned long long)ring_word(at));
                ++ring_mismatches;
                continue;
            }
            const auto &seen = history[(stamp + 1) % HISTORY];
            for (unsigned w = 0; w < 6; ++w)
                if (ring_word(at + 8 * (w + 1)) != seen[w] && ++ring_mismatches <= 16)
                    std::printf("RING-MISMATCH %u stamp=%llu word=%u ring=%016llx status=%016llx\n", n,
                                (unsigned long long)stamp, w + 1, (unsigned long long)ring_word(at + 8 * (w + 1)),
                                (unsigned long long)seen[w]);
            ++ring_checked;
        }
    }

    uint64_t status(unsigned n) {
        return uint64_t(top.status[2 * n]) | uint64_t(top.status[2 * n + 1]) << 32;
    }

    void watch() {
        uint64_t s0 = status(0);
        int post = int((s0 >> 8) & 0xff);
        if (post != last_post) {
            std::printf("POST %02x %llu\n", post, (unsigned long long)cycles);
            last_post = post;
        }
        static const char *const names[] = {"scanout_underflows", "capture_drops", "present_underflows",
                                            "plane_underflows", "cpu_resets"};
        const uint64_t now[5] = {status(2) >> 32, uint32_t(status(3)), status(3) >> 32, uint32_t(status(4)),
                                 (s0 >> 16) & 0xff};
        for (int n = 0; n < 5; ++n)
            if (now[n] != counters[n]) {
                std::printf("COUNTER %s=%llu %llu\n", names[n], (unsigned long long)now[n], (unsigned long long)cycles);
                counters[n] = now[n];
            }
        if (s0 & 2) { reason = "stopped"; return; }
        if ((s0 >> 32) != retired) { retired = s0 >> 32; progress_at = cycles; }
        else if (cycles - progress_at > uint64_t(clock_hz) * 2) { reason = "stalled"; return; }
        // The screen, every 50 ms: the prompt alone on the last row, twice.
        if (!booted && cycles - last_screen >= clock_hz / 20) {
            last_screen = cycles;
            bool shown = last_row() == prompt;
            if (shown && prompt_seen) { reason = "prompt"; prompt_rasters = static_cast<long long>(rasters); }
            else if (shown) std::printf("PROMPT %llu\n", (unsigned long long)cycles);
            prompt_seen = shown;
        }
    }

    void print_status() {
        uint64_t s0 = status(0), s1 = status(1);
        std::printf("STATUS running=%llu halted=%llu stopped=%llu a20m=%llu intr=%llu governed=%llu post=%02llx cpu_resets=%llu "
                    "retired=%llu cs=%04llx vector=%02llx eip=%08llx frames_shown=%llu scanout_underflows=%llu "
                    "capture_drops=%llu present_underflows=%llu plane_underflows=%llu samples=%llu "
                    "dma_cycles=%llu opl2_samples=%llu\n",
                    (unsigned long long)((s0 >> 4) & 1), (unsigned long long)(s0 & 1),
                    (unsigned long long)((s0 >> 1) & 1), (unsigned long long)((s0 >> 2) & 1),
                    (unsigned long long)((s0 >> 3) & 1), (unsigned long long)((s0 >> 5) & 1),
                    (unsigned long long)((s0 >> 8) & 0xff),
                    (unsigned long long)((s0 >> 16) & 0xff), (unsigned long long)(s0 >> 32),
                    (unsigned long long)(s1 & 0xffff), (unsigned long long)((s1 >> 24) & 0xff),
                    (unsigned long long)(s1 >> 32), (unsigned long long)uint32_t(status(2)),
                    (unsigned long long)(status(2) >> 32), (unsigned long long)uint32_t(status(3)),
                    (unsigned long long)(status(3) >> 32), (unsigned long long)uint32_t(status(4)),
                    (unsigned long long)(status(4) >> 32), (unsigned long long)uint32_t(status(5)),
                    (unsigned long long)(status(5) >> 32));
    }
};

}  // namespace

int main(int argc, char **argv) {
    std::setvbuf(stdout, nullptr, _IOLBF, 0);  // the log fills as the boot runs
    std::string disk, bios_cpu, prompt = "C:\\>", run_command;
    double limit_seconds = 12;
    uint32_t clock_hz = 61440000;
    uint64_t seed = 0;
    uint16_t governor[3] = {0, 0, 0};  // the record's words 0, 1 and 3
    bool do_input_exercise = true, do_write_test = true;
    std::vector<FloppySpec> floppies;
    std::vector<SwapSpec> swaps;
    std::vector<FloppyOutSpec> floppy_outs;
    std::vector<std::string> expect_debug, expect_screen;
    auto parse_unit = [](const std::string &s) -> uint8_t {
        if (s == "A" || s == "a" || s == "1") return 1;
        if (s == "B" || s == "b" || s == "2") return 2;
        throw std::runtime_error("invalid floppy unit: " + s);
    };
    auto parse_floppy = [&](const std::string &spec, uint8_t &unit, std::string &path, bool &wp) {
        size_t c1 = spec.find(':');
        if (c1 == std::string::npos) throw std::runtime_error("invalid floppy spec: " + spec);
        unit = parse_unit(spec.substr(0, c1));
        path = spec.substr(c1 + 1);
        wp = false;
        if (path.size() > 3 && path.compare(path.size() - 3, 3, ":wp") == 0) {
            wp = true;
            path.resize(path.size() - 3);
        }
    };
    for (int n = 1; n + 1 < argc; n += 2) {
        std::string flag = argv[n], value = argv[n + 1];
        if (flag == "--disk") disk = value;
        else if (flag == "--clock-hz") clock_hz = uint32_t(std::stoul(value));
        else if (flag == "--limit-seconds") limit_seconds = std::stod(value);
        else if (flag == "--bios-probe") bios_cpu = value;
        else if (flag == "--prompt") prompt = value;
        else if (flag == "--seed") seed = std::stoull(value, nullptr, 0);
        else if (flag == "--preset") governor[0] = uint16_t(std::stoul(value));
        else if (flag == "--frequency") governor[1] = uint16_t(std::stoul(value));
        else if (flag == "--turbo") governor[2] = uint16_t(std::stoul(value));
        else if (flag == "--exercise-input") do_input_exercise = std::stoul(value) != 0;
        else if (flag == "--write-test") do_write_test = std::stoul(value) != 0;
        else if (flag == "--run-command") run_command = value;
        else if (flag == "--expect-debug") expect_debug.push_back(value);
        else if (flag == "--expect-screen") expect_screen.push_back(value);
        else if (flag == "--floppy") {
            FloppySpec fs;
            parse_floppy(value, fs.unit, fs.path, fs.wp);
            floppies.push_back(std::move(fs));
        } else if (flag == "--swap") {
            size_t eq = value.find('=');
            if (eq == std::string::npos) throw std::runtime_error("invalid --swap spec: " + value);
            SwapSpec sw;
            sw.prefix = value.substr(0, eq);
            parse_floppy(value.substr(eq + 1), sw.unit, sw.path, sw.wp);
            swaps.push_back(std::move(sw));
        } else if (flag == "--floppy-out") {
            size_t c1 = value.find(':');
            if (c1 == std::string::npos) throw std::runtime_error("invalid --floppy-out spec: " + value);
            floppy_outs.push_back({parse_unit(value.substr(0, c1)), value.substr(c1 + 1)});
        } else { std::fprintf(stderr, "system_tb: unknown flag %s\n", flag.c_str()); return 2; }
    }
    if (disk.empty()) {
        std::fprintf(stderr, "usage: system_tb --disk F [--clock-hz N] [--limit-seconds S] [--prompt TEXT] [--seed N] "
                             "[--preset N] [--frequency N] [--turbo N] [--exercise-input 0|1] [--bios-probe CPU] "
                             "[--write-test 0|1] [--floppy UNIT:PATH[:wp]] [--swap PREFIX=UNIT:PATH[:wp]] "
                             "[--floppy-out UNIT:PATH] [--run-command CMD] [--expect-debug TEXT] [--expect-screen TEXT]\n");
        return 2;
    }
    try {
        Bench bench(read_file(disk), clock_hz, limit_seconds, prompt, seed, governor, do_input_exercise, do_write_test,
                    std::move(floppies), std::move(swaps), std::move(floppy_outs), std::move(run_command),
                    std::move(expect_debug), std::move(expect_screen));
        const auto result = bench.run(bios_cpu);
        if (!bios_cpu.empty()) return result == "bios-pass" ? 0 : 1;
        return result == "prompt" || result == "quake-finished" ? 0 : 1;
    } catch (const std::exception &error) {
        std::fprintf(stderr, "system_tb: %s\n", error.what());
        return 1;
    }
}
