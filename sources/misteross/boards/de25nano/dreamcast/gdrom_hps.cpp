// Private exact-package diagnostic client. Run on the leased DE25 HPS after
// the volatile package is active, before releasing the Dreamcast guest.
#include "native/dreamcast/gdrom_host.h"
#include "native/linux/mmio.hpp"
#include "framebuffer_capture.h"

#include <array>
#include <chrono>
#include <csignal>
#include <cstdint>
#include <cstdio>
#include <stdexcept>
#include <string_view>
#include <thread>

namespace {
volatile std::sig_atomic_t stop = 0;

void request_stop(int) { stop = 1; }

class MediaRegisters {
public:
    uint32_t read(DreamcastGdromHost::Register reg) {
        uint32_t result = 0;
        __sync_synchronize();
        const auto error = mmio_.Read32(DreamcastGdromHost::cpu_base + reg, &result);
        __sync_synchronize();
        if (!error.ok())
            throw std::runtime_error("GD-ROM register read failed");
        return result;
    }

    void write(DreamcastGdromHost::Register reg, uint32_t data) {
        __sync_synchronize();
        const auto error = mmio_.Write32(DreamcastGdromHost::cpu_base + reg, data);
        __sync_synchronize();
        if (!error.ok())
            throw std::runtime_error("GD-ROM register write failed");
    }

    uint32_t trace(unsigned index) {
        write(DreamcastGdromHost::TraceIndex, index);
        return read(DreamcastGdromHost::TraceData);
    }

private:
    mister::native::LinuxMmio mmio_;
};

// The runtime owns the cursor while staging and stopping. During play the
// drive services separate registers, so one diagnostic may use the cursor.
class FramebufferCursor {
public:
    explicit FramebufferCursor(MediaRegisters& regs) : regs_(regs) {
        if (regs_.read(DreamcastGdromHost::Id) != DreamcastGdromHost::id ||
            !(regs_.read(DreamcastGdromHost::Status) & 1) ||
            regs_.read(static_cast<Register>(0x10)) != 0xc4434231 ||
            at(28) != 0x46425231 || at(4) != 3)
            throw std::runtime_error("active Dreamcast package has no ready FBR1 framebuffer aperture");
    }

    void seek(uint32_t address) { regs_.write(static_cast<Register>(0x34), address); }
    uint32_t next() { return regs_.read(static_cast<Register>(0x18)); }
    uint32_t at(uint32_t address) { seek(address); return next(); }

private:
    using Register = DreamcastGdromHost::Register;
    MediaRegisters& regs_;
};

void capture_framebuffer(MediaRegisters& regs, bool sparse) {
    using namespace std::chrono;
    using namespace std::chrono_literals;
    using namespace dreamcast_framebuffer;
    FramebufferCursor read(regs);
    if (!sparse) {
        const auto mode = read_field(read);
        const auto pixels = rgb_field(read, mode);
        if (read.at(4) != 3)
            throw std::runtime_error("Dreamcast VRAM stopped during capture");
        std::fprintf(stderr, "Dreamcast field=%u base=0x%06x width=%u rows=%u stride=%u format=%s\n",
                     mode.parity(), mode.base, mode.width(), mode.rows, mode.stride,
                     mode.rgb32 ? "XRGB8888" : "RGB565");
        std::printf("P6\n%u %u\n255\n", mode.width(), mode.rows);
        if (std::fwrite(pixels.data(), 1, pixels.size(), stdout) != pixels.size() || std::fflush(stdout) != 0)
            throw std::runtime_error("could not write Dreamcast framebuffer");
        return;
    }

    const auto now_ns = [] { return duration_cast<nanoseconds>(system_clock::now().time_since_epoch()).count(); };
    const auto deadline = steady_clock::now() + 10s;
    std::puts("begin_ns,end_ns,control,size,field,address,nonzero_words,sampled_words,checksum");
    while (!stop && steady_clock::now() < deadline) {
        const auto begin = now_ns();
        const auto mode = read_field(read);
        const auto sample = probe_field(read, mode);
        const auto end = now_ns();
        if (read.at(4) != 3)
            throw std::runtime_error("Dreamcast VRAM stopped during probe");
        std::printf("%lld,%lld,%08x,%08x,%u,%06x,%u,%u,%08x\n", static_cast<long long>(begin),
                    static_cast<long long>(end), mode.control, mode.size, mode.parity(), mode.base,
                    sample.nonzero_words, Probe::samples, sample.checksum);
        std::this_thread::sleep_for(6ms);
    }
}

// Trace control traffic and sound-driver progress without recording wave RAM
// uploads or GD-ROM data words, which can fill a trace before the BIOS handoff.
class BootTrace {
public:
    void observe(MediaRegisters& regs, DreamcastGdromHost& drive,
                 const DreamcastGdromHost::Transaction& transaction, uint64_t cycle) {
        const auto time = static_cast<unsigned long long>(cycle);
        if (const auto& [request, address, data, reply, valid] = transaction; valid && (request & 0x10)) {
            const bool g2 = request & 0x40;
            if ((g2 && (address == 0x00702c00 || address == 0x008000f8)) ||
                (!g2 && (address == 0x005f7018 || address == 0x005f7084 || address == 0x005f709c)))
                std::printf("BOOT_BUS cycle=%llu device=%s address=%08x mask=%x data=%08x reply=%08x\n",
                            time, g2 ? "aica" : "gdrom", unsigned(address), unsigned(request & 0xf),
                            unsigned(data), unsigned(reply));
        }
        auto status = drive.boot_status(cycle);
        if (drive.native_aica()) {
            if (cycle >= next_aica_sample_) {
                next_aica_sample_ = cycle + 1'000'000; // 5 ms, without loading the DMA poll loop.
                aica_mailbox_ = regs.trace(0xad);
                aica_pc_ = regs.trace(0xac);
                aica_flags_ = regs.trace(0xae);
                if ((aica_flags_ & 2) && !aica_fault_reported_) {
                    aica_fault_reported_ = true;
                    std::printf("BOOT_AICA_FAULT cycle=%llu pc=%08x op=%08x\n",
                                time, unsigned(aica_pc_), unsigned(regs.trace(0xaf)));
                } else if (!(aica_flags_ & 2)) {
                    aica_fault_reported_ = false;
                }
            }
            status.arm_mailbox = aica_mailbox_;
            status.arm_pc = aica_pc_;
            status.arm_running = (aica_flags_ & 1) != 0;
            status.arm_fault = (aica_flags_ & 2) != 0;
        }
        if (status.arm_mailbox != mailbox_) {
            mailbox_ = status.arm_mailbox;
            std::printf("BOOT_AICA_MAILBOX cycle=%llu pc=%08x value=%08x\n",
                        time, unsigned(status.arm_pc), unsigned(mailbox_));
        }
        if (status.gd_dma != dma_active_) {
            dma_active_ = status.gd_dma;
            std::printf("BOOT_GD_DMA cycle=%llu active=%u words=%u\n",
                        time, unsigned(dma_active_), unsigned(status.dma_words));
        }
        if (cycle >= next_snapshot_) {
            next_snapshot_ = cycle + 200'000'000;
            std::printf("BOOT_PROGRESS cycle=%llu arm=%u pc=%08x fault=%u mailbox=%08x debt=%llu "
                        "gd_dma=%u words=%u irq=%x\n",
                        time, unsigned(status.arm_running), unsigned(status.arm_pc), unsigned(status.arm_fault),
                        unsigned(status.arm_mailbox), static_cast<unsigned long long>(status.sample_debt),
                        unsigned(status.gd_dma), unsigned(status.dma_words), unsigned(status.irq));
        }
    }

private:
    uint64_t next_snapshot_ = 0, next_aica_sample_ = 0;
    uint32_t mailbox_ = 0, aica_mailbox_ = 0, aica_pc_ = 0, aica_flags_ = 0;
    bool dma_active_ = false, aica_fault_reported_ = false;
};

void video_boot_control(MediaRegisters& regs, std::string_view command) {
    if (regs.trace(0xa0) != 0x56425431)
        throw std::runtime_error("boot video trace is missing from the active bitstream");
    uint32_t status = regs.trace(0xa1);
    if (command != "--video-boot-report") {
        if (status & 0x80)
            throw std::runtime_error("select the 239-line mode before releasing the Dreamcast guest");
        const unsigned mode = command == "--demand-scanout-239" ? 2 : command == "--enable-scanout-239" ? 1 : 0;
        regs.write(DreamcastGdromHost::TraceData, 0x56494400 | mode);
        if ((regs.trace(0xa6) & 0x13) != (mode | (mode == 1 ? 0x10 : 0)))
            throw std::runtime_error("239-line scanout control did not take effect");
        std::printf("scanout_239_mode=%u\n", mode);
        return;
    }
    const uint32_t counts = regs.trace(0xa2);
    const uint32_t last_in = regs.trace(0xa3), last_out = regs.trace(0xa4), tick = regs.trace(0xa5);
    const unsigned length = status & 31;
    if (length > 16)
        throw std::runtime_error("invalid video boot trace length");
    std::printf("tick=%u scanout_239=%u running=%u overflow=%u vblank_in=%u vblank_out=%u "
                "last_vblank_in=%u last_vblank_out=%u\n", tick, (status >> 6) & 1, (status >> 7) & 1,
                (status >> 5) & 1, counts >> 16, counts & 0xffff, last_in, last_out);
    const uint32_t demand = regs.trace(0xa6), demand_vblanks = regs.trace(0xa7);
    std::printf("scanout_239_mode=%u requested=%u latched=%u first_request_vblank=%u first_latch_vblank=%u\n",
                demand & 3, (demand >> 2) & 1, (demand >> 3) & 1, demand_vblanks >> 16, demand_vblanks & 0xffff);
    std::puts("tick,writes,vblank_in,vblank_out,fb_r_ctrl,fb_r_size");
    for (unsigned i = 0; i < length; ++i) {
        const unsigned base = 0xc0 + i * 4;
        const uint32_t at = regs.trace(base), labels = regs.trace(base + 1);
        const uint32_t control = regs.trace(base + 2), size = regs.trace(base + 3);
        std::printf("%u,%u,%u,%u,%08x,%08x\n", at, labels & 3, labels >> 17,
                    (labels >> 2) & 0x7fff, control, size);
    }
}
// Exclusive owner of the trace selector while sampling. GD-ROM service uses
// independent registers and can run concurrently.
void frame_profile(MediaRegisters& regs, bool ta_trace) {
    using namespace std::chrono_literals;
    if (regs.trace(0x99) != 0x50524631)
        throw std::runtime_error("frame profiler is missing from the active bitstream");
    if (ta_trace && regs.trace(0xa8) != 0x54415431)
        throw std::runtime_error("TA bank trace is missing from the active bitstream");
    std::printf("frame,start,done,write_stalls,texture_stalls,divisions,scan,scan_tick,field_address%s\n",
        ta_trace ? ",unix_ns,raster,render_request,fb_w_sof1,region_base,param_base,latest_request,"
                   "kick_packets,kick_strips,kick_init,kick_reset,kick_c2,kick_lists,kick_cont,"
                   "begin_packets,begin_strips,begin_init,begin_reset,begin_c2,begin_lists,begin_cont" : "");
    uint32_t prev_frame = ~0u, prev_scan = ~0u, prev_raster = ~0u;
    const auto end = std::chrono::steady_clock::now() + 60s;
    while (!stop && std::chrono::steady_clock::now() < end) {
        const auto now = std::chrono::system_clock::now().time_since_epoch();
        std::array<uint32_t, 9> data;
        for (unsigned i = 0; i < data.size(); ++i)
            data[i] = regs.trace(0x90 + i);
        const uint32_t raster = ta_trace ? regs.trace(0x9a) : 0;
        if (data[0] != prev_frame || data[6] != prev_scan || raster != prev_raster) {
            std::printf("%u,%u,%u,%u,%u,%u,%u,%u,%u", data[0], data[1], data[2],
                        data[3], data[4], data[5], data[6], data[7], data[8]);
            if (ta_trace) {
                const uint32_t request = regs.trace(0x9b), fb = regs.trace(0x9c), bases = regs.trace(0x9d);
                const uint32_t kick_low = regs.trace(0x9e), kick_high = regs.trace(0x9f);
                const uint32_t begin_low = regs.trace(0xa9), begin_high = regs.trace(0xaa);
                const uint32_t latest = regs.trace(0xab);
                std::printf(",%lld,%u,%u,%u,%u,%u,%u",
                    static_cast<long long>(std::chrono::duration_cast<std::chrono::nanoseconds>(now).count()),
                    raster, request, fb, bases & 0x7fffff, (bases >> 23) << 20, latest);
                const auto counts = [](uint32_t low, uint32_t high) {
                    std::printf(",%u,%u,%u,%u,%u,%u,%u", low & 0xffff, low >> 16,
                                high & 0xff, (high >> 8) & 0xff, (high >> 16) & 0xff,
                                (high >> 24) & 0x1f, (high >> 29) & 1);
                };
                counts(kick_low, kick_high);
                counts(begin_low, begin_high);
            }
            std::putchar('\n');
            prev_frame = data[0];
            prev_scan = data[6];
            prev_raster = raster;
        }
        std::this_thread::sleep_for(2ms);
    }
}
}

int main(int argc, char* argv[]) {
    const bool trace_boot = argc == 3 && std::string_view(argv[1]) == "--boot-trace";
    const char* input = argc == 2 ? argv[1] : trace_boot ? argv[2] : "";
    const std::string_view image = input;
    const bool empty_drive = image == "--no-disc";
    const bool framebuffer = image == "--framebuffer" || image == "--framebuffer-probe";
    const bool frame_trace = image == "--frame-profile" || image == "--ta-bank-trace";
    const bool video_boot = image == "--video-boot-report" ||
                            image == "--disable-scanout-239" || image == "--enable-scanout-239" ||
                            image == "--demand-scanout-239";
    if ((trace_boot || (!frame_trace && !video_boot && !framebuffer)) && !empty_drive &&
        (image.size() < 4 || image.substr(image.size() - 4) != ".gdi")) {
        std::fprintf(stderr, "usage: gdrom-hps [--boot-trace] <read-only .gdi | --no-disc>\n"
                            "       gdrom-hps <--frame-profile | --ta-bank-trace | --video-boot-report | "
                            "--disable-scanout-239 | --enable-scanout-239 | --demand-scanout-239 | "
                            "--framebuffer | --framebuffer-probe>\n");
        return 2;
    }
    try {
        // Preserve the last completed drive command when the guest stalls.
        std::setvbuf(stdout, nullptr, _IOLBF, 0);
        MediaRegisters registers;
        if (framebuffer) {
            std::signal(SIGINT, request_stop);
            std::signal(SIGTERM, request_stop);
            capture_framebuffer(registers, image == "--framebuffer-probe");
            return 0;
        }
        if (frame_trace) {
            std::signal(SIGINT, request_stop);
            std::signal(SIGTERM, request_stop);
            frame_profile(registers, image == "--ta-bank-trace");
            return 0;
        }
        if (video_boot) {
            video_boot_control(registers, image);
            return 0;
        }
        DreamcastGdromHost drive;
        if (!empty_drive && !drive.mount(input, true))
            throw std::runtime_error("could not mount GDI");
        if (registers.read(DreamcastGdromHost::Id) != DreamcastGdromHost::id)
            throw std::runtime_error("the active FPGA does not expose the Dreamcast GD-ROM endpoint");
        std::signal(SIGINT, request_stop);
        std::signal(SIGTERM, request_stop);
        std::puts("READY Dreamcast HPS GD-ROM");
        std::fflush(stdout);
        using Clock = std::chrono::steady_clock;
        using namespace std::chrono_literals;
        const auto start = Clock::now();
        BootTrace boot;
        DreamcastGdromHost::Transaction transaction{};
        while (!stop) {
            const auto elapsed = Clock::now() - start;
            if (elapsed >= 10min)
                throw std::runtime_error("diagnostic exceeded its 10 minute cap");
            const uint64_t cycle = std::chrono::duration_cast<std::chrono::nanoseconds>(elapsed).count() / 5;
            if (!drive.poll(registers, cycle, trace_boot ? &transaction : nullptr))
                throw std::runtime_error("unexpected Dreamcast GD-ROM transaction");
            if (!(registers.read(DreamcastGdromHost::Status) & 1)) {
                std::this_thread::sleep_for(1ms);
            } else if (trace_boot) {
                boot.observe(registers, drive, transaction, cycle);
            }
        }
    } catch (const std::exception& error) {
        std::fprintf(stderr, "%s\n", error.what());
        return 1;
    }
}
