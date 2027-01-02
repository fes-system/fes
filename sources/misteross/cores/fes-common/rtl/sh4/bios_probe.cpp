#if FES_BIOS_AXI_VRAM
#include "Vfes_de25_dreamcast_system.h"
#include "bios_checkpoint.h"
using BiosSystem = Vfes_de25_dreamcast_system;
#else
#include "Vfes_sh4_bram_system.h"
using BiosSystem = Vfes_sh4_bram_system;
#endif
#if FES_BIOS_BOARD_GDROM
#include "native/dreamcast/gdrom_host.h"
#endif
#include "bios_scene_capture.h"
#include "native/dreamcast/bios_gdrom.h"
#include "native/dreamcast/bios_g2_devices.h"
#include "bios_maple_pad.h"

#include <algorithm>
#include <array>
#include <charconv>
#include <cinttypes>
#include <cstdio>
#include <cstdlib>
#include <fstream>
#include <iomanip>
#include <string>
#include <string_view>
#include <vector>

#ifndef FES_BIOS_BOARD_GDROM
#define FES_BIOS_BOARD_GDROM 0
#endif

#ifndef FES_BIOS_BOARD_LOADER
#define FES_BIOS_BOARD_LOADER 0
#endif

namespace {
constexpr uint32_t rom_capacity = 2 * 1024 * 1024;
constexpr uint32_t flash_base = 0x00200000;
constexpr uint32_t flash_size = 128 * 1024;
constexpr uint32_t ram_base = 0x0c000000;
constexpr uint32_t ram_end = 0x10000000;
constexpr uint32_t ram_capacity = 16 * 1024 * 1024;
constexpr uint32_t physical_mask = 0x1fffffff;
constexpr uint32_t cpu_hz = 200000000;
#if FES_BIOS_AXI_VRAM
constexpr unsigned cpu_clocks_per_bus = 2;
#else
constexpr unsigned cpu_clocks_per_bus = 1;
#endif
constexpr uint32_t rtc_hz = 32768;
constexpr uint32_t aica_sample_hz = 44100;
constexpr uint32_t pvr_reference_mhz = 27;
constexpr bool internal_holly = FES_BIOS_INTERNAL_HOLLY != 0;
constexpr unsigned frame_width = 640, frame_height = 480;

std::vector<uint8_t> japanese_flash_settings() {
    constexpr std::string_view factory_record = "00000Dreamcast  ";
    constexpr std::string_view partition_signature = "KATANA_FLASH____";
    std::vector<uint8_t> flash(flash_size, 0xff);

    // The factory record has a second copy within the protected sector.
    for (const auto offset : {0x1a000u, 0x1a0a0u})
        std::copy(factory_record.begin(), factory_record.end(), flash.begin() + offset);

    constexpr std::array<uint32_t, 3> partition_offsets{0x1c000, 0x10000, 0x00000};
    for (unsigned i = 0; i < partition_offsets.size(); ++i) {
        const auto offset = partition_offsets[i];
        std::copy(partition_signature.begin(), partition_signature.end(), flash.begin() + offset);
        flash[offset + 16] = 2 + i;
        flash[offset + 17] = 0;
    }
    return flash;
}

class PvrMemory {
    static constexpr uint32_t bank_size = 4 * 1024 * 1024;
    std::vector<uint8_t> vram_ = std::vector<uint8_t>(2 * bank_size);
    std::array<uint8_t, 4096> palette_{};
    std::array<std::array<uint8_t, 2>, 128> fog_{};

public:
    template<class Archive> void checkpoint(Archive& a) {
        a(vram_, palette_, fog_);
    }
    const std::vector<uint8_t>& bytes() const { return vram_; }
    uint32_t access(uint32_t address, bool write, uint8_t mask, uint32_t wdata) {
        uint8_t* word;
        unsigned lanes = 4;
        if (address >= 0x005f9000 && address < 0x005fa000) {
            word = &palette_[address - 0x005f9000];
        } else if (address >= 0x005f8200 && address < 0x005f8400) {
            auto& entry = fog_[(address - 0x005f8200) >> 2];
            word = entry.data();
            lanes = entry.size();
        } else {
            // Each 16 MiB aperture has 8 MiB populated on a retail Dreamcast.
            if (address & (2 * bank_size))
                return 0xffffffff;
            const uint32_t offset = address & (2 * bank_size - 1);
            // Store in 64-bit aperture order, with four bytes from each bank.
            const bool linear_aperture = (address & 0x01000000) != 0;
            const uint32_t interleaved = ((offset & (bank_size - 4)) << 1) |
                                         ((offset & bank_size) >> 20) | (offset & 3);
            word = &vram_[linear_aperture ? interleaved : offset];
        }

        uint32_t rdata = 0;
        for (unsigned lane = 0; lane < lanes; ++lane) {
            if (write && (mask & (1u << lane)))
                word[lane] = static_cast<uint8_t>(wdata >> (8 * lane));
            rdata |= uint32_t(word[lane]) << (8 * lane);
        }
        return rdata;
    }
};

#if FES_BIOS_AXI_VRAM
// Functional 256-bit LPDDR4 user-port model. AW and W can arrive in
// either order. Return separate responses and insert independent stalls.
class AxiMemory {
    static constexpr uint32_t bios_offset = 0x800000, flash_offset = 0xa00000, ram_offset = 0x1000000;
    static constexpr uint32_t wave_offset = 0xc00000, wave_size = 0x200000;
    std::vector<uint8_t>& rom_;
    std::vector<uint8_t>& flash_;
    std::vector<uint8_t>& ram_;
    std::vector<uint8_t> wave_ = std::vector<uint8_t>(FES_BIOS_NATIVE_AICA ? wave_size : 0);
#if FES_BIOS_AICA_SDRAM
    // Model the common controller's command/response port, not SDRAM pins.
    // The focused board test uses the real controller and timing-checking chips.
    bool sdram_clock_ = false, sdram_write_ = false;
    unsigned sdram_edges_ = 0, sdram_left_ = 0;
    std::array<uint32_t, 4> sdram_reply_{};

    bool tick_sdram(BiosSystem& cpu) {
        sdram_clock_ = !sdram_clock_;
        if (sdram_clock_) {
            ++sdram_edges_;
            const bool busy = sdram_left_ != 0;
            cpu.sdram_phy_initialized = sdram_edges_ >= 16;
            cpu.sdram_req_ready = cpu.sdram_phy_initialized && !busy && sdram_edges_ % 5 != 0;
            cpu.sdram_rd_valid = sdram_left_ == 1 && !sdram_write_;
            cpu.sdram_wr_ack = sdram_left_ == 4 && sdram_write_;
            cpu.sdram_phy_busy = busy;
            for (unsigned i = 0; i < sdram_reply_.size(); ++i)
                cpu.sdram_rd_data[i] = sdram_reply_[i];
            cpu.eval();
            if (busy) {
                --sdram_left_;
            } else if (cpu.sdram_req_ready && cpu.sdram_req_valid) {
                const uint32_t offset = cpu.sdram_req_addr * 16;
                if (offset > wave_size - 16) return false;
                sdram_write_ = cpu.sdram_req_write;
                sdram_left_ = 6;
                sdram_reply_.fill(0);
                for (unsigned i = 0; i < 16; ++i) {
                    if (sdram_write_ && (cpu.sdram_req_be & (1u << i)))
                        wave_[offset + i] = cpu.sdram_req_wdata[i / 4] >> (8 * (i % 4));
                    sdram_reply_[i / 4] |= uint32_t(wave_[offset + i]) << (8 * (i % 4));
                }
            }
        }
        cpu.sdram_clk = sdram_clock_;
        cpu.eval();
        return true;
    }
#endif
    bool have_address_ = false, have_data_ = false;
    bool read_reply_ = false, write_reply_ = false;
    bool read_visible_ = false, write_visible_ = false;
    unsigned write_beats_left_ = 0;
    unsigned read_beats_left_ = 0;
    uint32_t read_base_ = 0;
    bool write_last_ = false;
    uint32_t write_base_ = 0, write_mask_ = 0;
    std::array<uint32_t, 8> write_line_{}, read_line_{};

public:
    uint64_t bios_reads = 0, flash_reads = 0, ram_writes = 0;
    uint32_t highest_rom_word = 0;
    bool payload_marker = false;

    template<class Archive> void checkpoint(Archive& a) {
        a(have_address_, have_data_, read_reply_, write_reply_, read_visible_, write_visible_,
          write_beats_left_, write_last_, write_base_, write_mask_, write_line_,
          read_beats_left_, read_base_, read_line_, bios_reads, flash_reads,
          ram_writes, highest_rom_word, payload_marker, wave_);
#if FES_BIOS_AICA_SDRAM
        a(sdram_clock_, sdram_write_, sdram_edges_, sdram_left_, sdram_reply_);
#endif
    }
    AxiMemory(std::vector<uint8_t>& rom, std::vector<uint8_t>& flash, std::vector<uint8_t>& ram)
        : rom_(rom), flash_(flash), ram_(ram) {}

#if FES_BIOS_BOARD_LOADER
    bool calibrated = true, controller_reset = false, stall_write_data = false, stall_read_reply = false;
    bool waiting_for_write_data() const { return have_address_ && !have_data_; }
    bool waiting_for_read_reply() const { return read_reply_ && !read_visible_; }
#endif

    void drive(BiosSystem& cpu, uint64_t cycle) {
        cpu.memory_ready = cycle >= 12;
        cpu.axi_awready = cpu.memory_ready && !have_address_ && !write_reply_ && cycle % 3 != 0;
        cpu.axi_wready = cpu.memory_ready && !have_data_ && !write_reply_ && cycle % 5 != 0;
        cpu.axi_arready = cpu.memory_ready && !read_reply_ && cycle % 4 != 0;
        bool allow_read_reply = true;
#if FES_BIOS_BOARD_LOADER
        cpu.memory_reset = controller_reset;
        cpu.memory_ready &= calibrated && !controller_reset;
        if (controller_reset) {
            have_address_ = have_data_ = false;
            read_reply_ = write_reply_ = read_visible_ = write_visible_ = false;
            read_beats_left_ = 0;
            cpu.axi_awready = cpu.axi_wready = cpu.axi_arready = 0;
        }
        cpu.axi_wready &= !stall_write_data;
        allow_read_reply = !stall_read_reply;
#endif
        read_visible_ |= read_reply_ && cycle % 3 != 1 && allow_read_reply;
        write_visible_ |= write_reply_ && cycle % 5 != 1;
        cpu.axi_rvalid = read_visible_;
        cpu.axi_bvalid = write_visible_;
        cpu.axi_rlast = read_beats_left_ == 1;
        cpu.axi_rresp = 0;
        cpu.axi_bresp = 0;
        for (unsigned word = 0; word < read_line_.size(); ++word)
            cpu.axi_rdata[word] = read_line_[word];
    }

    bool accept(BiosSystem& cpu, PvrMemory& vram) {
#if FES_BIOS_AICA_SDRAM
        if (!tick_sdram(cpu)) return false;
#endif
        constexpr uint32_t aperture = 0x04000000, vram_size = 8 * 1024 * 1024;
        const auto wave_address = [](uint32_t base) {
            return FES_BIOS_NATIVE_AICA && !FES_BIOS_AICA_SDRAM && base >= wave_offset && base < wave_offset + wave_size;
        };
        const auto valid_line = [&](uint32_t base) {
            return (base & 31) == 0 && (base < flash_offset + flash_size ||
                   (base >= ram_offset && base < ram_offset + ram_capacity) || wave_address(base));
        };
        if (cpu.vram_fault)
            return false;
        if (cpu.axi_bvalid && cpu.axi_bready)
            write_reply_ = write_visible_ = false;
        const bool consumed = cpu.axi_rvalid && cpu.axi_rready;
        if (consumed) {
            read_visible_ = false;
            read_reply_ = --read_beats_left_ != 0;
        }
        if (cpu.axi_awvalid && cpu.axi_awready) {
            write_base_ = cpu.axi_awaddr;
            write_beats_left_ = cpu.axi_awlen + 1u;
            if ((write_base_ & 4095) + 32 * write_beats_left_ > 4096)
                return false;
            if (!valid_line(write_base_))
                return false;
            have_address_ = true;
        }
        if (cpu.axi_wvalid && cpu.axi_wready) {
            for (unsigned word = 0; word < write_line_.size(); ++word)
                write_line_[word] = cpu.axi_wdata[word];
            write_mask_ = cpu.axi_wstrb;
            write_last_ = cpu.axi_wlast;
            have_data_ = true;
        }
        if (have_address_ && have_data_) {
            if (write_last_ != (write_beats_left_ == 1) || !valid_line(write_base_))
                return false;
            if (write_base_ < vram_size) {
                for (unsigned word = 0; word < write_line_.size(); ++word)
                    vram.access(aperture + write_base_ + word * 4, true,
                                (write_mask_ >> (4 * word)) & 15, write_line_[word]);
            } else {
                const bool bios = write_base_ < flash_offset;
                if (bios && !FES_BIOS_BOARD_LOADER)
                    return false;
                const bool work_ram = write_base_ >= ram_offset;
                const bool wave_ram = wave_address(write_base_);
                auto& bytes = bios ? rom_ : work_ram ? ram_ : wave_ram ? wave_ : flash_;
                const uint32_t offset = write_base_ -
                    (bios ? bios_offset : work_ram ? ram_offset : wave_ram ? wave_offset : flash_offset);
                for (unsigned byte = 0; byte < 32; ++byte)
                    if ((write_mask_ >> byte) & 1)
                        bytes[offset + byte] = uint8_t(write_line_[byte / 4] >> (8 * (byte % 4)));
                ram_writes += work_ram;
                payload_marker |= work_ram && offset == 0x40000 && (write_mask_ & 15) == 15 &&
                                  write_line_[0] == 0x46455344;
            }
            have_data_ = false;
            if (--write_beats_left_ == 0) {
                have_address_ = false;
                write_reply_ = true;
            } else {
                write_base_ += 32;
            }
        }
        // The texture lookahead can request a complete 256-byte block.
        // Preserve the current beat, including RLAST, until RREADY.
        const bool issued = cpu.axi_arvalid && cpu.axi_arready;
        if (issued) {
            read_base_ = cpu.axi_araddr;
            read_beats_left_ = cpu.axi_arlen + 1u;
            if ((read_base_ & 4095) + 32 * read_beats_left_ > 4096)
                return false;
        }
        if (issued || (consumed && read_reply_)) {
            const uint32_t base = read_base_;
            if (!valid_line(base))
                return false;
            read_base_ += 32;
            if (base < vram_size) {
                for (unsigned word = 0; word < read_line_.size(); ++word)
                    read_line_[word] = vram.access(aperture + base + word * 4, false, 0, 0);
            } else {
                const bool bios = base < flash_offset, work_ram = base >= ram_offset;
                const bool wave_ram = wave_address(base);
                const auto& bytes = bios ? rom_ : work_ram ? ram_ : wave_ram ? wave_ : flash_;
                const uint32_t offset = base -
                    (bios ? bios_offset : work_ram ? ram_offset : wave_ram ? wave_offset : flash_offset);
                for (unsigned word = 0; word < read_line_.size(); ++word) {
                    uint32_t value = 0;
                    for (unsigned lane = 0; lane < 4; ++lane)
                        value |= uint32_t(bytes[offset + word * 4 + lane]) << (8 * lane);
                    read_line_[word] = value;
                }
                bios_reads += bios;
                flash_reads += !bios && !work_ram && !wave_ram;
                if (bios)
                    highest_rom_word = std::max(highest_rom_word, offset + 28);
            }
            read_reply_ = true;
        }
        return true;
    }
};

#if FES_BIOS_BOARD_LOADER
bool test_board_loader(BiosSystem& cpu, AxiMemory& memory, uint64_t limit, uint64_t& bus_clocks,
                       const std::vector<uint8_t>& rom, const std::vector<uint8_t>& flash) {
    constexpr uint32_t result_address = 0x01040000, pass = 0x44435244;
    constexpr uint32_t scratch = 0x00800100, first_word = 0x13579bdf, second_word = 0x2468ace0;
    PvrMemory vram;
    bool retired = false;
    bool waiting = false;
    const auto tick = [&] {
        cpu.clk = 0;
        cpu.cpu_clk = 0;
        cpu.eval();
        cpu.cpu_clk = 1;
        cpu.eval();
        retired |= cpu.retired;
        cpu.cpu_clk = 0;
        cpu.bus_tick = 1;
        cpu.peripheral_tick = bus_clocks % 2;
        memory.drive(cpu, bus_clocks++);
        cpu.eval();
        waiting = cpu.host_waitrequest;
        if (!memory.accept(cpu, vram))
            return false;
        cpu.clk = 1;
        cpu.cpu_clk = 1;
        cpu.eval();
        retired |= cpu.retired;
        return cpu.fault == 0;
    };
    const auto access = [&](uint32_t address, bool write, uint32_t& data) -> bool {
        cpu.host_address = address;
        cpu.host_read = !write;
        cpu.host_write = write;
        cpu.host_byteenable = 15;
        cpu.host_writedata = data;
        for (unsigned wait = 0; wait < 1024; ++wait) {
            if (!tick())
                return false;
            if (waiting)
                continue;
            cpu.host_read = cpu.host_write = 0;
            if (write)
                return true;
            data = cpu.host_readdata;
            return cpu.host_readdatavalid;
        }
        return false;
    };
    const auto write = [&](uint32_t address, uint32_t value) { return access(address, true, value); };
    const auto matches = [&](uint32_t address, uint32_t expected) {
        uint32_t value = 0;
        return access(address, false, value) && value == expected;
    };
    const auto stage = [&](uint32_t base, const std::vector<uint8_t>& image) {
        for (size_t offset = 0; offset < image.size(); offset += 4) {
            uint32_t word = 0;
            for (unsigned byte = 0; byte < 4; ++byte)
                word |= uint32_t(image[offset + byte]) << (8 * byte);
            if (!write(base + offset, word) || !matches(base + offset, word))
                return false;
        }
        return true;
    };
    const auto await_axi = [&](auto pending) {
        for (unsigned wait = 0; wait < 32; ++wait) {
            if (!tick() || !waiting || cpu.host_readdatavalid)
                return false;
            if ((memory.*pending)())
                return true;
        }
        return false;
    };

    if (!matches(0, 0x44434c31) || !write(8, 0x52554e21) || !matches(4, 0))
        return false;
    // Board SDRAM's initialization is independently synchronized into the
    // loader clock. The model announces it after sixteen SDRAM edges.
    for (unsigned wait = 0; wait < (FES_BIOS_AICA_SDRAM ? 40u : 16u); ++wait)
        if (!tick())
            return false;
    if (!matches(4, 1) || !write(scratch + 4, second_word))
        return false;

    // Reset the Avalon master after AW has reached the target and before W.
    // The accepted write must drain before an unrelated read can complete.
    memory.stall_write_data = true;
    cpu.host_address = scratch;
    cpu.host_writedata = first_word;
    cpu.host_write = 1;
    if (!await_axi(&AxiMemory::waiting_for_write_data))
        return false;
    cpu.host_write = 0;
    if (!tick() || cpu.host_readdatavalid)
        return false;
    memory.stall_write_data = false;
    if (!matches(scratch + 4, second_word) || !matches(scratch, first_word))
        return false;

    // Reset the Avalon master after AR. Its stale R must never complete the
    // next read, even when the next read is already waiting during the drain.
    memory.stall_read_reply = true;
    cpu.host_address = scratch;
    cpu.host_read = 1;
    if (!await_axi(&AxiMemory::waiting_for_read_reply))
        return false;
    cpu.host_read = 0;
    if (!tick() || cpu.host_readdatavalid)
        return false;
    memory.stall_read_reply = false;
    if (!matches(scratch + 4, second_word))
        return false;

    // A calibration-only drop leaves the AXI target live. A full controller
    // reset flushes both sides instead. Keep the Avalon read asserted so it
    // has to retry once the port is available in either case.
    for (const bool reset_controller : {false, true}) {
        memory.stall_read_reply = true;
        cpu.host_address = scratch + 4;
        cpu.host_read = 1;
        if (!await_axi(&AxiMemory::waiting_for_read_reply))
            return false;
        const auto reads_before_retry = memory.bios_reads;
        memory.calibrated = false;
        memory.controller_reset = reset_controller;
        memory.stall_read_reply = false;
        for (unsigned wait = 0; wait < 12; ++wait) {
            if (!tick() || !waiting || cpu.host_readdatavalid || retired)
                return false;
        }
        memory.calibrated = true;
        memory.controller_reset = false;
        if (!matches(scratch + 4, second_word) || memory.bios_reads != reads_before_retry + 1 || retired)
            return false;
    }
    std::puts("Board loader drained cancelled AW/W and AR/R, and retried after calibration and controller reset");

    uint32_t reset_word = 0;
    if (!stage(0x00800000, rom) || !stage(0x00a00000, flash) ||
        !write(result_address, 0) || !write(result_address + 4, 0x12345678) ||
        !matches(result_address, 0) || !matches(result_address + 4, 0) || retired ||
        !access(0x00800000, false, reset_word) || !write(8, 0x52554e21) || !matches(4, 3) ||
        !write(0x00800000, ~reset_word) || !matches(0x00800000, reset_word))
        return false;

    if (FES_BIOS_BOARD_GDROM) return true; // Firmware staged and guest released.
    for (uint64_t run = 0; run < limit; run += cpu_clocks_per_bus) {
        if (!tick())
            return false;
        if (run % 256 == 0 && matches(result_address, pass))
            break;
    }
    if (!retired || !matches(result_address, pass) || !write(result_address, 0) ||
        !matches(result_address, pass) || !matches(4, 3))
        return false;

    for (const uint32_t offset : {0x80u, 0x7ffffcu}) {
        const uint32_t expected = vram.access(0x05000000 + offset, false, 0, 0);
        const uint32_t address = 0x02000000 + offset;
        if (!matches(address, expected) || !write(address, ~expected) || !matches(address, expected))
            return false;
    }
    if (!matches(0x02800000, 0xffffffff))
        return false;
    const uint32_t framebuffer_size = cpu.pvr_fb_read_size;
    if (!matches(12, cpu.pvr_fb_read_control) || !matches(16, framebuffer_size))
        return false;

    memory.calibrated = false;
    if (!tick())
        return false;
    retired = false;
    if (!matches(4, 0) || !write(8, 0x52554e21))
        return false;
    memory.calibrated = true;
    if (!matches(4, 1) || !write(result_address, 0) || !matches(result_address, 0) || retired ||
        !write(8, 0x52554e21))
        return false;
    for (uint64_t run = 0; run < limit; run += cpu_clocks_per_bus) {
        if (!tick())
            return false;
        if (run % 256 == 0 && matches(result_address, pass))
            return retired && matches(4, 3);
    }
    return false;
}
#endif
#endif

class HollyOutput {
    struct Framebuffer {
        uint32_t base = 0, stride = 0, clip_x = (frame_width - 1) << 16;
        uint32_t clip_y = (frame_height - 1) << 16;
    };
    std::vector<uint16_t> pixels_ = std::vector<uint16_t>(frame_width * frame_height);
    Framebuffer programmed_, active_;
    unsigned count_ = 0;

    static bool within(unsigned value, uint32_t clip) {
        return value >= (clip & 0x3ff) && value <= ((clip >> 16) & 0x3ff);
    }

public:
    template<class Archive> void checkpoint(Archive& a) {
        a(pixels_, programmed_, active_, count_);
    }
    void reg(unsigned word, uint32_t data) {
        switch (word) {
        case 0x4c / 4: programmed_.stride = data * 8; break;
        case 0x60 / 4: programmed_.base = data & 0x7ffffc; break;
        case 0x68 / 4: programmed_.clip_x = data; break;
        case 0x6c / 4: programmed_.clip_y = data; break;
        case 0x14 / 4: active_ = programmed_; break;
        }
    }

    uint32_t render_base() const { return active_.base; }

    void pixel(unsigned x, unsigned y, uint16_t color) {
        pixels_[y * frame_width + x] = color;
        ++count_;
    }

    bool finish(unsigned frame_number, unsigned triangles, PvrMemory& vram, const char* output) {
        unsigned verified = 0;
        for (unsigned y = 0; active_.stride && y < frame_height; ++y) {
            if (!within(y, active_.clip_y))
                continue;
            for (unsigned x = 0; x < frame_width; ++x) {
                if (!within(x, active_.clip_x))
                    continue;
                const uint32_t address = 0x05000000 |
                    ((active_.base + active_.stride * y + 2 * x) & 0x7fffff);
                const unsigned lane = address & 2;
                const auto value = uint16_t(vram.access(address & ~3u, false, 0, 0) >> (8 * lane));
                if (value != pixels_[y * frame_width + x]) {
                    std::fprintf(stderr, "VRAM readback mismatch at (%u, %u), address %08" PRIx32 "\n",
                                 x, y, address);
                    return false;
                }
                ++verified;
            }
        }
        const auto colored = std::count_if(pixels_.begin(), pixels_.end(), [](auto p) { return p != 0; });
        uint32_t hash = 2166136261u;
        for (const auto pixel : pixels_)
            hash = (hash ^ pixel) * 16777619u;
        std::printf("RTL Holly frame %u: %u triangles, %u pixels, %zu colored, "
                    "%u VRAM pixels verified, checksum %08" PRIx32 "\n",
                    frame_number, triangles, count_, static_cast<size_t>(colored), verified, hash);
        if (output) {
            std::string path(output);
            if (frame_number > 1)
                path += "." + std::to_string(frame_number);
            std::ofstream frame(path, std::ios::binary);
            for (const auto pixel : pixels_) {
                frame.put(static_cast<char>(pixel));
                frame.put(static_cast<char>(pixel >> 8));
            }
            if (!frame) {
                std::fputs("Could not write BIOS_FRAME_OUT\n", stderr);
                return false;
            }
        }
        const bool complete = count_ == frame_width * frame_height;
        count_ = 0;
        return complete;
    }
};


}

int main(int argc, char** argv) {
    Verilated::commandArgs(argc, argv);
    if (argc != 3 && argc != 4) {
        std::fprintf(stderr, "Usage: %s bios.bin cycle-limit [flash.bin]\n", argv[0]);
        return 2;
    }
    const std::string_view cycles(argv[2]);
    uint64_t limit = 0;
    const auto parsed = std::from_chars(cycles.data(), cycles.data() + cycles.size(), limit);
    if (parsed.ec != std::errc{} || parsed.ptr != cycles.data() + cycles.size() || limit == 0) {
        std::fputs("Expected a positive simulation cycle limit\n", stderr);
        return 2;
    }

    std::ifstream input(argv[1], std::ios::binary | std::ios::ate);
    const auto size = input.tellg();
    if (!input || size <= 0 || size > rom_capacity || size % 4 != 0) {
        std::fputs("Expected a readable, word-aligned ROM image of up to 2 MiB\n", stderr);
        return 2;
    }
    input.seekg(0);
    std::vector<unsigned char> rom(static_cast<size_t>(size));
    if (!input.read(reinterpret_cast<char*>(rom.data()), size)) {
        std::fputs("Could not read the ROM image\n", stderr);
        return 2;
    }
    std::vector<uint8_t> flash = japanese_flash_settings();
    if (argc == 4) {
        std::ifstream flash_input(argv[3], std::ios::binary | std::ios::ate);
        if (!flash_input || flash_input.tellg() != flash_size) {
            std::fputs("Expected a readable 128 KiB Dreamcast flash image\n", stderr);
            return 2;
        }
        flash_input.seekg(0);
        if (!flash_input.read(reinterpret_cast<char*>(flash.data()), flash.size())) {
            std::fputs("Could not read the flash image\n", stderr);
            return 2;
        }
    }
    std::vector<unsigned char> ram(ram_capacity);
    std::setvbuf(stdout, nullptr, _IOLBF, 0);

    BiosSystem cpu;
    uint64_t loader_bus_clocks = 0;
#if FES_BIOS_AXI_VRAM
#if FES_BIOS_BOARD_LOADER
    const auto rom_image = rom;
    const auto flash_image = flash;
    rom.assign(rom_capacity, 0);
    std::fill(flash.begin(), flash.end(), 0);
    cpu.host_read = cpu.host_write = 0;
#endif
    rom.resize(rom_capacity, 0xff);
    AxiMemory axi_vram(rom, flash, ram);
    axi_vram.drive(cpu, 0);
#endif
    cpu.cpu_clk = 0;
    cpu.clk = 0;
    cpu.reset = 1;
    cpu.bus_tick = 0;
    cpu.watchdog_tick = 0;
    cpu.peripheral_tick = 0;
    cpu.rtc_tick = 0;
    cpu.sci_rxd = 1;
    cpu.sci_sck = 1;
    cpu.scif_rxd = 1;
    cpu.scif_cts_n = 0;
    cpu.scif_tick = 0;
    cpu.gpio_in = 0xfffff;
    cpu.ddt_valid = 0;
    cpu.ddt_kind = 0;
    cpu.ddt_command = 0;
    cpu.device_ready = 0;
    cpu.device_rdata = 0;
    cpu.pvr_ready = internal_holly;
    cpu.holly_frame_ready = internal_holly;
    cpu.pvr_ta_progress = 0;
    cpu.pvr_ta_next_opb = 0;
    cpu.pvr_ta_itp_current = 0;
    cpu.pvr_mem_ready = 0;
    cpu.pvr_reference_tick = 0;
    cpu.pvr_mem_rdata = 0;
#if !FES_BIOS_AXI_VRAM
    // Row RAM supplies one eight-pixel beat on the next bus clock.
    bool row_pending = false;
    uint32_t row_offset = 0;
    cpu.framebuffer_read = 0;
    cpu.framebuffer_read_beat = 0;
    // Scalar memory replies inline. No speculative hints or posted bin writes.
    cpu.pvr_hint_taken = 0;
    cpu.pvr_bin_pending = cpu.pvr_bin_done = cpu.pvr_bin_unretired = 0;
    // The scalar scene-memory model does not publish VRAM write snoops.
    cpu.pvr_region_line_available = 0;
    cpu.pvr_region_snoop = 0;
    cpu.pvr_region_snoop_line = 0;
#endif
    cpu.maple_tx_ready = 1;
    cpu.maple_rx_valid = 0;
    cpu.maple_rx_last = 0;
    cpu.maple_rx_data = 0;
    cpu.gd_dmarq = 0;
    cpu.gd_rx_valid = 0;
    cpu.gd_rx_data = 0;
    cpu.gd_tx_ready = 0;
    cpu.g2_hardware_trigger = 1; // The modeled AICA wave memory is always requesting DMA.
    cpu.g2_ready = 0;
    cpu.g2_rdata = 0;
    cpu.g2_timeout = 0;
    cpu.holly_normal_event = 0;
    cpu.holly_external_level = 0;
    cpu.holly_error_event = 0;
    cpu.load_we = 0;
    cpu.load_word_addr = 0;
    cpu.load_data = 0;
    cpu.irq_level = 0;
    cpu.irq_event = 0;
    cpu.nmi = 0;
    cpu.nmi_while_blocked = 0;
    cpu.ext_mem_ready = 1;
#if !FES_BIOS_AXI_VRAM
    cpu.gd_task_ready = cpu.ext_mem_ready;
#endif
    cpu.ext_mem_line_done = 1;
    cpu.ext_mem_rvalid = 0;
    cpu.ext_mem_rdata = 0;
    cpu.eval();
#if FES_BIOS_AICA_SDRAM
    cpu.sdram_reset = 1;
    cpu.sdram_clk = 1;
    cpu.eval();
    cpu.sdram_clk = 0;
    cpu.sdram_reset = 0;
#endif
    cpu.cpu_clk = 1;
    cpu.clk = 1;
    cpu.eval();
    cpu.reset = 0;

#if FES_BIOS_BOARD_LOADER
    if (!test_board_loader(cpu, axi_vram, limit, loader_bus_clocks, rom_image, flash_image)) {
        std::fputs("DE25 Dreamcast boot loader/readback failed\n", stderr);
        return 3;
    }
#if FES_BIOS_BOARD_GDROM
    std::puts("DE25 firmware staged, using the FPGA GD-ROM/G2 mailbox");
#else
    std::puts("DE25 Dreamcast boot loader staged firmware and read back guest signature 0x44435244");
    return 0;
#endif
#endif

    bool read_pending = false;
    uint32_t read_word = 0;
    uint32_t rtc_phase = 0;
    uint32_t aica_phase = 0;
    uint32_t pvr_phase = 0;
    uint32_t last_retired = 0xa0000000;
    uint64_t retired = 0;
#if !FES_BIOS_AXI_VRAM
    uint32_t highest_rom_word = 0;
    uint64_t rom_reads = 0;
    uint64_t ram_writes = 0;
#endif
#if FES_BIOS_BOARD_GDROM
    DreamcastGdromHost media;
    const char* image = std::getenv("BIOS_GDROM_IMAGE");
    if (image && !media.mount(image, std::getenv("BIOS_GDROM_TRACE") != nullptr)) return 2;
#else
    BiosGdrom gdrom;
    if (const char* path = std::getenv("BIOS_GDROM_IMAGE"); path && !gdrom.mount(path, std::getenv("BIOS_GDROM_HIGH_DENSITY") != nullptr)) {
        std::fprintf(stderr, "Expected a readable GDI disc with track files or a flat image of 2048-byte sectors: %s\n", path);
        return 2;
    }
    gdrom.trace(std::getenv("BIOS_GDROM_TRACE") != nullptr);
#endif
    std::vector<uint8_t> expected_payload;
    const char* app_binary = std::getenv("BIOS_APP_BINARY");
    const char* diagnostic_binary = std::getenv("BIOS_BOOT_PAYLOAD");
    if (app_binary && diagnostic_binary) {
        std::fputs("Select one executable to verify at boot\n", stderr);
        return 2;
    }
    if (const char* path = app_binary ? app_binary : diagnostic_binary) {
        std::ifstream file(path, std::ios::binary | std::ios::ate);
        const auto payload_size = file.tellg();
        if (payload_size <= 0 || payload_size > (app_binary ? ram_capacity - 0x10000 : 0x30000))
            return 2;
        expected_payload.resize(static_cast<size_t>(payload_size));
        file.seekg(0);
        if (!file.read(reinterpret_cast<char*>(expected_payload.data()), payload_size))
            return 2;
    }
    const bool trace_presentation = std::getenv("BIOS_TRACE_PRESENT") != nullptr;
    uint32_t display_address = cpu.pvr_fb_read_address;
    bool payload_entered = false;
    const auto check_payload_entry = [&](uint32_t pc) {
        if (!payload_entered && !expected_payload.empty() && (pc & physical_mask) == ram_base + 0x10000) {
            if (app_binary) {
                if (!std::equal(expected_payload.begin(), expected_payload.end(), ram.begin() + 0x10000)) {
                    std::fputs("Disc application differs from the expected binary at entry\n", stderr);
                    return false;
                }
                std::printf("Verified %zu application bytes at entry %08" PRIx32 "\n", expected_payload.size(), pc);
            }
            payload_entered = true;
            if (diagnostic_binary) std::printf("Diagnostic payload entry at %08" PRIx32 "\n", pc);
        }
        return true;
    };
    BiosMaplePad pad(std::getenv("BIOS_MAPLE_BUTTONS"));
    OfflineModem modem;
    AicaStartup aica;
    PvrMemory pvr_memory;
    HollyOutput holly_output;
    BiosSceneCapture scene(std::getenv("BIOS_SCENE_OUT"));
    std::ofstream ta_capture;
    unsigned frames = 0, application_frames = 0, frame_limit = 1;
    if (internal_holly) {
        if (const char* setting = std::getenv("BIOS_FRAMES")) {
            const std::string_view value(setting);
            const auto parsed = std::from_chars(value.data(), value.data() + value.size(), frame_limit);
            if (parsed.ec != std::errc{} || parsed.ptr != value.data() + value.size()) {
                std::fputs("Expected a nonnegative integer for BIOS_FRAMES\n", stderr);
                return 2;
            }
        }
        if (const char* path = std::getenv("BIOS_TA_OUT")) {
            ta_capture.open(path);
            if (!ta_capture) {
                std::fputs("Could not open BIOS_TA_OUT\n", stderr);
                return 2;
            }
            ta_capture << std::hex << std::setfill('0');
        }
    }
    const auto report = [&](uint64_t cycle) {
        std::printf("Cycle %" PRIu64 ", retired %" PRIu64 ", last PC %08" PRIx32
                    ", ROM reads %" PRIu64 " through %08" PRIx32 ", RAM writes %" PRIu64 "\n",
#if FES_BIOS_AXI_VRAM
                    cycle, retired, last_retired, axi_vram.bios_reads, axi_vram.highest_rom_word, axi_vram.ram_writes);
        std::printf("LPDDR4 flash read beats %" PRIu64 "\n", axi_vram.flash_reads);
#else
                    cycle, retired, last_retired, rom_reads, highest_rom_word, ram_writes);
#endif
    };
    uint64_t cycle = 0;
#if FES_BIOS_AXI_VRAM
    const char* save_path = std::getenv("BIOS_SAVE");
    const char* load_path = std::getenv("BIOS_RESTORE");
    unsigned save_frame = 0;
    if (save_path) {
        const char* setting = std::getenv("BIOS_SAVE_FRAME");
        std::string_view value(setting ? setting : "");
        const auto result = std::from_chars(value.data(), value.data()+value.size(), save_frame);
        if (result.ec != std::errc{} || result.ptr != value.data()+value.size() || !save_frame) {
            std::fputs("BIOS_SAVE requires a positive BIOS_SAVE_FRAME\n", stderr);
            return 2;
        }
    }
    std::array<uint64_t, 6> identity{};
    if (save_path || load_path) {
        identity = {checkpoint_file_hash("/proc/self/exe"), checkpoint_hash(rom.data(), rom.size()),
#if FES_BIOS_BOARD_GDROM
                    media.media_identity(checkpoint_file_hash),
#else
                    gdrom.media_identity(checkpoint_file_hash),
#endif
                    uint64_t(std::getenv("BIOS_MAPLE_BUTTONS") != nullptr),
                    uint64_t(app_binary != nullptr), checkpoint_hash(expected_payload.data(), expected_payload.size())};
    }
    auto host_state = [&](auto& archive) {
        archive(cycle, frames, application_frames, retired, last_retired, rtc_phase, aica_phase, pvr_phase,
                read_pending, read_word, payload_entered, display_address, ram, flash);
        axi_vram.checkpoint(archive);
        pvr_memory.checkpoint(archive);
        holly_output.checkpoint(archive);
#if FES_BIOS_BOARD_GDROM
        media.checkpoint(archive);
#else
        aica.checkpoint(archive);
        modem.checkpoint(archive);
        gdrom.checkpoint(archive);
#endif
        pad.checkpoint(archive);
        scene.checkpoint(archive);
    };
    if (load_path) {
        RestoreHost reader;
        reader.stream.open(load_path);
        if (!reader.stream.isOpen()) return 2;
        decltype(identity) saved{};
        reader(saved);
        if (saved != identity) {
            std::fputs("Checkpoint simulator, BIOS, disc, application or controller configuration differs\n", stderr);
            return 2;
        }
        host_state(reader);
        reader.stream >> cpu;
        reader.stream.close();
        std::printf("Restored after frame %u at cycle %" PRIu64 "\n", frames, cycle);
    }
#endif
    auto frame_boundary = [&]() -> int {
        const unsigned completed = app_binary ? application_frames : frames;
#if FES_BIOS_AXI_VRAM
        if (save_path && completed == save_frame) {
            const std::string temporary = std::string(save_path) + "." + std::to_string(::getpid()) + ".tmp";
            SaveHost writer;
            writer.stream.open(temporary);
            if (!writer.stream.isOpen()) return 2;
            writer(identity);
            host_state(writer);
            writer.stream << cpu;
            writer.stream.close();
            std::filesystem::rename(temporary, save_path);
            std::printf("Saved after frame %u at cycle %" PRIu64 "\n", frames, cycle);
            save_path = nullptr;
        }
#endif
        return frame_limit && completed >= frame_limit ? 0 : -1;
    };
    auto tick = [&]() -> int {
        if (cycle && cycle % 10000000 == 0)
            report(cycle);

        cpu.cpu_clk = 0;
        cpu.clk = 0;
#if FES_BIOS_AXI_VRAM
        // CPU-only edge halfway between successive system-bus rising edges.
        cpu.eval();
        cpu.cpu_clk = 1;
        cpu.eval();
        if (cpu.retired) {
            ++retired;
            last_retired = cpu.retired_pc;
            if (!check_payload_entry(last_retired)) return 3;
        }
        cpu.cpu_clk = 0;
#endif
        // The VA0 board ties the SH-4 A0/A1 pins together with a pull-up.
        // The BIOS tests this connection with the pins configured as GPIO.
        const bool gpio_pair_low = (cpu.gpio_oe & ~cpu.gpio_out & 3u) != 0;
        cpu.gpio_in = gpio_pair_low ? 0xffffc : 0xfffff;
        cpu.bus_tick = cycle % 2 == 0;
        cpu.peripheral_tick = cycle % 4 == 0;
        cpu.watchdog_tick = cpu.peripheral_tick;
        pvr_phase += pvr_reference_mhz * cpu_clocks_per_bus;
        cpu.pvr_reference_tick = pvr_phase >= cpu_hz / 1000000;
        if (cpu.pvr_reference_tick)
            pvr_phase -= cpu_hz / 1000000;
        rtc_phase += rtc_hz * cpu_clocks_per_bus;
        cpu.rtc_tick = rtc_phase >= cpu_hz;
        if (cpu.rtc_tick)
            rtc_phase -= cpu_hz;
#if !FES_BIOS_BOARD_GDROM
        aica_phase += aica_sample_hz * cpu_clocks_per_bus;
        if (aica_phase >= cpu_hz) {
            aica_phase -= cpu_hz;
            aica.tick();
        }
        gdrom.tick(cycle);
        cpu.gd_dmarq = cpu.gd_rx_valid = gdrom.dma_valid();
        cpu.gd_rx_data = cpu.gd_rx_valid ? gdrom.dma_word() : 0;
        if (gdrom.unsupported()) {
            report(cycle);
            return 3;
        }
        cpu.holly_external_level = (aica.interrupt() ? 2 : 0) | gdrom.interrupt();
#endif
        cpu.ext_mem_rvalid = read_pending;
        cpu.ext_mem_rdata = read_word;
        pad.drive(cpu);
        cpu.g2_ready = 0;
        cpu.pvr_mem_ready = 0;
#if FES_BIOS_AXI_VRAM
        axi_vram.drive(cpu, loader_bus_clocks + cycle / cpu_clocks_per_bus);
#endif
        cpu.eval();
        read_pending = false;

        bool payload_marker = false;
        if (cpu.ext_mem_valid && cpu.ext_mem_ready) {
            const uint32_t address = cpu.ext_mem_addr & physical_mask;
            const bool write = cpu.ext_mem_wstrb != 0;
#if !FES_BIOS_AXI_VRAM
            const bool rom_read = !write && address < rom.size();
            const bool flash_read = !write && address >= flash_base && address < flash_base + flash_size;
            const bool main_ram = address >= ram_base && address < ram_end;
#endif
#if !FES_BIOS_BOARD_GDROM
            const bool aligned = (address & 3) == 0;
            if (aligned && gdrom.access(address, cycle, write ? cpu.ext_mem_wstrb : cpu.ext_mem_rmask,
                                        write, cpu.ext_mem_wdata, read_word)) {
                read_pending = !write;
#if !FES_BIOS_AXI_VRAM
            } else if (aligned && write && main_ram) {
                const auto offset = address & (ram_capacity - 1);
                for (unsigned lane = 0; lane < 4; ++lane)
                    if (cpu.ext_mem_wstrb & (1u << lane))
                        ram[offset + lane] = cpu.ext_mem_wdata >> (8 * lane);
                ++ram_writes;
                payload_marker = offset == 0x40000 && cpu.ext_mem_wdata == 0x46455344 && cpu.ext_mem_wstrb == 15;
            } else if (aligned && (rom_read || flash_read || (!write && main_ram))) {
                const auto* word = rom_read ? &rom[address] : flash_read ? &flash[address - flash_base] :
                                               &ram[address & (ram_capacity - 1)];
                read_pending = true;
                read_word = 0;
                for (unsigned lane = 0; lane < 4; ++lane)
                    read_word |= uint32_t(word[lane]) << (8 * lane);
                if (rom_read) {
                    ++rom_reads;
                    highest_rom_word = std::max(highest_rom_word, address);
                }
#endif
            } else
#endif
            {
                std::printf("First unmodeled %s at %08" PRIx32 ", mask %x, data %08" PRIx32 "\n",
                            write ? "write" : "read", cpu.ext_mem_addr,
                            unsigned(write ? cpu.ext_mem_wstrb : cpu.ext_mem_rmask), cpu.ext_mem_wdata);
                report(cycle);
                return 3;
            }
        }

        if (internal_holly) {
            if (trace_presentation && cpu.pvr_fb_read_address != display_address) {
                display_address = cpu.pvr_fb_read_address;
                if (payload_entered)
                    std::printf("Scanout base %06x vblank %u line %u\n", display_address,
                                unsigned(cpu.pvr_vblank), unsigned(cpu.pvr_raster_y));
            }
            if (cpu.holly_scene_fault) {
                std::puts("Unsupported parameter or overflow in the RTL Holly scene");
                report(cycle);
                return 3;
            }
            if (cpu.holly_frame_accept)
                holly_output.pixel(cpu.holly_frame_x, cpu.holly_frame_y, cpu.holly_frame_color);
            if (cpu.holly_frame_done) {
                const char* output = payload_entered ? std::getenv("BIOS_PAYLOAD_FRAME_OUT") : nullptr;
                ++frames;
                if (payload_entered && app_binary) ++application_frames;
                const unsigned output_frame = output && app_binary ? application_frames : frames;
                if (!output) output = std::getenv("BIOS_FRAME_OUT");
                const bool complete = holly_output.finish(output_frame, cpu.holly_primitive_count, pvr_memory, output);
                report(cycle);
                if (!complete)
                    return 3;
            }
            if (cpu.pvr_render_update) {
                scene.reg(cpu.pvr_render_word, cpu.pvr_render_data, cycle, pvr_memory.bytes());
                holly_output.reg(cpu.pvr_render_word, cpu.pvr_render_data);
                if (payload_entered && trace_presentation && cpu.pvr_render_word == 0x14 / 4)
                    std::printf("Render base %06x scanout %06x\n", holly_output.render_base(), display_address);
                if (cpu.pvr_render_word == 0x14 / 4)
                    std::printf("RTL Holly STARTRENDER at cycle %" PRIu64 "\n", cycle);
            }
            if (cpu.pvr_accept) {
                const unsigned window = cpu.pvr_address >> 23;
                if (window == 0x20 || window == 0x24) {
                    scene.ta(cycle, cpu.pvr_data, cpu.pvr_last);
                    if (ta_capture.is_open())
                        ta_capture << std::setw(8) << cpu.pvr_data << (cpu.pvr_last ? '\n' : ' ');
                } else if (window != 0x22 && window != 0x23 && window != 0x26 && window != 0x27) {
                    std::printf("First unmodeled PVR write at %08" PRIx32 "\n", cpu.pvr_address);
                    report(cycle);
                    return 3;
                }
            }
        } else {
            if (cpu.pvr_render_update && cpu.pvr_render_word == 0x14 / 4) {
                std::puts("First unmodeled PVR render command");
                report(cycle);
                return 3;
            }
            if (cpu.pvr_valid) {
                std::printf("First unmodeled PVR write at %08" PRIx32 ", data %08" PRIx32 "\n",
                            cpu.pvr_address, cpu.pvr_data);
                report(cycle);
                return 3;
            }
        }
#if !FES_BIOS_AXI_VRAM
        cpu.framebuffer_read = 0;
#endif
        if (cpu.pvr_mem_valid) {
            cpu.pvr_mem_ready = 1;
#if !FES_BIOS_AXI_VRAM
            if (cpu.framebuffer_write) {
                // Keep the grant through the final registered read, including
                // the wrap from beat three to zero on unaligned spans.
                const uint32_t first = cpu.pvr_mem_address & 0x7ffffe;
                if (!row_pending) {
                    row_offset = first;
                    row_pending = true;
                } else {
                    do {
                        const unsigned lane = (row_offset >> 1) & 31;
                        const uint32_t packed = cpu.framebuffer_row_beat[(lane >> 1) & 3];
                        unsigned enable = 3;
                        if (row_offset == first && (cpu.pvr_mem_mask & 1)) enable &= 2;
                        if (lane == cpu.framebuffer_last_lane && (cpu.pvr_mem_mask & 2)) enable &= 1;
                        pvr_memory.access(0x05000000 | (row_offset & ~3u), true, enable << (2 * (lane & 1)), packed);
                        row_pending = lane != cpu.framebuffer_last_lane;
                        row_offset = (row_offset + 2) & 0x7ffffe;
                    } while (row_pending && (row_offset & 15));
                }
                cpu.framebuffer_read = row_pending;
                cpu.framebuffer_read_beat = (row_offset >> 4) & 3;
                cpu.pvr_mem_ready = !row_pending;
            } else
#endif
            {
#if !FES_BIOS_AXI_VRAM
                if (!cpu.pvr_mem_write && (cpu.pvr_mem_address >> 23) == 8) {
                    const uint32_t base = cpu.pvr_mem_address & ~31u;
                    for (unsigned i = 0; i < 8; ++i)
                        cpu.texture_line[i] = pvr_memory.access(base + i * 4, false, 15, 0);
                }
#endif
                cpu.pvr_mem_rdata = pvr_memory.access(cpu.pvr_mem_address, cpu.pvr_mem_write,
                                                      cpu.pvr_mem_mask, cpu.pvr_mem_wdata);
            }
            cpu.eval();
        }
        if (!FES_BIOS_BOARD_GDROM && cpu.g2_valid) {
            uint32_t data = 0;
            if (!aica.access(cpu.g2_address, cpu.g2_pio, cpu.g2_write, cpu.g2_mask, cpu.g2_wdata, data) &&
                (!cpu.g2_pio || !modem.access(cycle, cpu.g2_address, cpu.g2_write, cpu.g2_mask, cpu.g2_wdata, data)) &&
                !empty_g2_expansion_access(cpu.g2_address, cpu.g2_pio, data)) {
                std::printf("First unmodeled G2 %s at %08" PRIx32 ", mask %x\n",
                            cpu.g2_write ? "write" : "read", cpu.g2_address, unsigned(cpu.g2_mask));
                report(cycle);
                return 3;
            }
            cpu.g2_rdata = data;
            cpu.g2_ready = 1;
            cpu.eval();
        }
#if FES_BIOS_AXI_VRAM
        if (!axi_vram.accept(cpu, pvr_memory)) {
            std::puts("Invalid transaction on the shared FPGA LPDDR4 port");
            report(cycle);
            return 3;
        }
        payload_marker = axi_vram.payload_marker;
#endif
        if (payload_marker && diagnostic_binary) {
            if (!payload_entered || !std::equal(expected_payload.begin(), expected_payload.end(), ram.begin() + 0x10000)) {
                std::puts("Diagnostic disc payload entry or RAM byte verification failed");
                return 3;
            }
            std::printf("Diagnostic disc payload executed, %zu bytes verified at 8c010000, last PC %08" PRIx32 "\n",
                        expected_payload.size(), last_retired);
            if (const char* path = std::getenv("BIOS_BOOT_FRAME")) {
                std::ofstream frame(path, std::ios::binary);
                const uint32_t bands[] = {0xf800f800, 0x07e007e0, 0x001f001f};
                for (unsigned y = 0; y < frame_height; ++y) {
                    for (unsigned x = 0; x < frame_width; x += 2) {
                        const uint32_t address = 0x05000000 + 2 * (y * frame_width + x);
                        const uint32_t pixels = pvr_memory.access(address, false, 0, 0);
                        if (pixels != bands[y / 160]) {
                            std::fprintf(stderr, "Payload framebuffer mismatch at (%u,%u): %08x\n", x, y, pixels);
                            return 3;
                        }
                        for (unsigned lane = 0; lane < 4; ++lane)
                            frame.put(static_cast<char>(pixels >> (8 * lane)));
                    }
                }
                frame.close();
                if (!frame) return 3;
                std::puts("Payload framebuffer PASS: 307200 RGB565 pixels verified in LPDDR4 VRAM");
            }
            report(cycle);
            return 0;
        }
        if (!pad.accept(cpu, frames)) return 3;
#if !FES_BIOS_BOARD_GDROM
        if (cpu.gd_rx_valid && cpu.gd_rx_ready && gdrom.dma_valid())
            gdrom.accept_word();
#endif
        cpu.cpu_clk = 1;
        cpu.clk = 1;
        cpu.eval();
        if (cpu.retired) {
            ++retired;
            last_retired = cpu.retired_pc;
            if (!check_payload_entry(last_retired)) return 3;
        }
        if (cpu.fault) {
            std::printf("Diagnostic fault %u at %08" PRIx32 "\n", unsigned(cpu.fault), cpu.fault_pc);
            report(cycle);
            return 4;
        }
        cycle += cpu_clocks_per_bus;
        return -1;
    };
#if FES_BIOS_BOARD_GDROM
    // Each HPS MMIO transaction advances the entire machine by one bus edge.
    // A terminal guest result during a transaction exits the polling call.
    struct Stop { int result; };
    auto edge = [&] {
        if (cycle >= limit) throw Stop{5};
        const int result = tick();
        if (result >= 0) throw Stop{result};
    };
    struct Registers {
        BiosSystem& cpu;
        decltype(edge)& advance;
        uint32_t read(unsigned reg) {
            cpu.gdrom_address = reg;
            cpu.gdrom_read = 1;
            advance();
            cpu.gdrom_read = 0;
            if (!cpu.gdrom_readdatavalid) throw Stop{3};
            return cpu.gdrom_readdata;
        }
        void write(unsigned reg, uint32_t value) {
            cpu.gdrom_address = reg;
            cpu.gdrom_byteenable = 15;
            cpu.gdrom_writedata = value;
            cpu.gdrom_write = 1;
            advance();
            cpu.gdrom_write = 0;
            if (!cpu.gdrom_writeresponsevalid) throw Stop{3};
        }
    } registers{cpu, edge};
    try {
        // A restored snapshot resumes immediately before a new poll. An
        // extra ID read here would advance the machine by a bus edge.
        if (!load_path && registers.read(media.Id) != media.id) return 3;
        while (cycle < limit) {
            const int boundary = frame_boundary();
            if (boundary >= 0) return boundary;
            if (!media.poll(registers, cycle)) { report(cycle); return 3; }
            for (unsigned idle = 0; idle < 16; ++idle) edge();
        }
    } catch (const Stop& stop) {
        if (stop.result != 5) return stop.result;
    }
#else
    while (cycle < limit) {
        const int boundary = frame_boundary();
        if (boundary >= 0) return boundary;
        const int result = tick();
        if (result >= 0) return result;
    }
#endif
    std::puts("Reached the cycle limit");
    report(limit);
    return 5;
}
