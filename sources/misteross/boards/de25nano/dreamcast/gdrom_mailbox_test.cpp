#include "Vfes_dreamcast_gdrom.h"
#include "native/dreamcast/gdrom_host.h"

#include <array>
#include <cassert>
#include <filesystem>
#include <fstream>
#include <string>

static void check_aica_release_irq() {
    AicaStartup aica;
    constexpr uint32_t base = 0x00700000;
    uint32_t reply;
    auto write = [&](unsigned offset, unsigned data) {
        assert(aica.access(base + offset, true, true, 3, data, reply));
    };
    write(0x2c00, 0x301);
    write(0x28a8, 0x20);
    write(0x289c, 0x20);
    write(0x28a0, 0x20);
    write(0x2c00, 0x300);
    assert(!aica.arm_fiq());
    assert(aica.access(base + 0x28a0, true, false, 3, 0, reply));
    assert(reply == 0x20 && !aica.arm_fiq());
    write(0x28b8, 0x20);
    assert(!aica.arm_fiq());
    aica.arm_write(0x802d04, 2, 1);
    assert(!aica.arm_fiq());
    aica.tick(false);
    assert(aica.arm_fiq() && aica.arm_read(0x802d00, 2) == 1);
}

static void check_arm_fiq_return() {
    struct Bus {
        std::array<uint32_t, 0x404 / 4> ram{};
        bool pending = false;
        bool arm_fiq() const { return pending; }
        uint32_t arm_read(uint32_t addr, unsigned size) const {
            assert(size == 4 && (addr & 3) == 0 && addr / 4 < ram.size());
            return ram[addr / 4];
        }
        void arm_write(uint32_t addr, unsigned size, uint32_t data) {
            assert(size == 4 && (addr & 3) == 0 && addr / 4 < ram.size());
            ram[addr / 4] = data;
            if (addr == 0x104) pending = false;
        }
    } bus;
    bus.ram[0] = 0xea000006; // Reset vector to 0x20.
    bus.ram[0x1c / 4] = 0xea00000f; // FIQ vector to 0x60.
    const std::array<uint32_t, 8> main{
        0xe321f0d1, 0xe3a0dc02, // FIQ mode, sp = 0x200.
        0xe321f0d3, 0xe3a0db01, // Supervisor mode, sp = 0x400.
        0xe321f093, 0xe3a00c01, // Enable FIQ, r0 = 0x100.
        0xe580d000, 0xeafffffd, // Repeatedly publish supervisor sp.
    };
    const std::array<uint32_t, 5> handler{
        0xe24ee004, 0xe52de004, // Push the return address on the FIQ stack.
        0xe3a08f41, 0xe588d000, // Publish the FIQ sp and acknowledge.
        0xe8fd8000, // LDMIA sp!, {pc}^ writes back to the FIQ bank.
    };
    for (unsigned i = 0; i < main.size(); ++i) bus.ram[0x20 / 4 + i] = main[i];
    for (unsigned i = 0; i < handler.size(); ++i) bus.ram[0x60 / 4 + i] = handler[i];
    AicaArm arm;
    arm.reset_pin(false);
    arm.tick(bus);
    assert(!arm.fault() && bus.ram[0x100 / 4] == 0x400);
    for (unsigned i = 0; i < 2; ++i) {
        bus.pending = true;
        arm.tick(bus);
        assert(!arm.fault() && !bus.pending);
        assert(bus.ram[0x104 / 4] == 0x1fc && bus.ram[0x100 / 4] == 0x400);
    }
}

static uint32_t audio_pair(unsigned frame) {
    // Distinct signed channels detect swapped halfwords and byte order.
    return (0x8021 + frame) | ((0x7012 - frame) << 16);
}

class Test {
public:
    explicit Test(bool native_aica = false, bool pcm = false) {
        dut_.cdda_enabled = pcm;
        dut_.cdda_tick = 0;
        dut_.reset = 1;
        dut_.running = 0;
        dut_.host_address = dut_.host_read = dut_.host_write = 0;
        dut_.host_writedata = 0;
        dut_.host_byteenable = 15;
        dut_.pio_valid = dut_.pio_address = dut_.pio_mask = dut_.pio_write = 0;
        dut_.g2_valid = dut_.g2_pio = dut_.g2_write = dut_.g2_address = dut_.g2_mask = dut_.g2_wdata = 0;
        dut_.aica_native = native_aica;
        dut_.aica_running = dut_.aica_fault = dut_.aica_release = 0;
        dut_.aica_pc = dut_.aica_mailbox = dut_.aica_fault_op = 0;
        dut_.pio_wdata = dut_.dma_ready = 0;
        dut_.maple_tx_valid = dut_.maple_tx_last = dut_.maple_cancel = dut_.maple_rx_ready = 0;
        dut_.maple_port = dut_.maple_tx_operation = dut_.maple_tx_data = 0;
        dut_.trace_retired_pc = dut_.trace_fault_pc = dut_.trace_fault = 0;
        dut_.trace_render = dut_.scanout_latch = dut_.scanout_field = dut_.scanout_address = 0;
        dut_.trace_fb_register = dut_.trace_ta = 0;
        dut_.trace_video_events = dut_.trace_fb_control = dut_.trace_fb_size = 0;
        dut_.trace_bus_flags = dut_.trace_bus_address = dut_.trace_bus_rdata = 0;
        for (unsigned word = 0; word < 3; ++word)
            dut_.trace_c2dma[word] = 0;
        tick();
        dut_.reset = 0;
        assert(read(DreamcastGdromHost::Id) == DreamcastGdromHost::id);
        dut_.running = 1;
        tick();
        tick();
    }

    void mount(const char* path) { assert(drive_.mount(path)); }

    uint32_t read(unsigned offset) {
        dut_.host_address = offset;
        dut_.host_read = 1;
        tick();
        assert(dut_.host_readdatavalid);
        dut_.host_read = 0;
        return dut_.host_readdata;
    }

    void write(unsigned offset, uint32_t data) {
        dut_.host_address = offset;
        dut_.host_writedata = data;
        dut_.host_write = 1;
        tick();
        assert(dut_.host_writeresponsevalid);
        dut_.host_write = 0;
    }

    uint32_t access(unsigned address, unsigned mask, bool write = false, uint32_t value = 0) {
        dut_.pio_valid = 1;
        dut_.pio_address = 0x005f7000 | address;
        dut_.pio_mask = mask;
        dut_.pio_write = write;
        dut_.pio_wdata = value;
        tick();
        assert(!dut_.pio_ready && !dut_.dma_valid);
        // A stalled request remains stable even if the host does not poll.
        tick();
        assert(!dut_.pio_ready);
        poll();
        assert(dut_.pio_ready);
        tick();
        assert(bool(dut_.pio_rvalid) == !write);
        dut_.pio_valid = 0;
        dut_.eval();
        const auto reply = dut_.pio_rdata;
        tick();
        return reply;
    }

    uint32_t g2(unsigned address, bool write, uint32_t value = 0) {
        dut_.g2_valid = dut_.g2_pio = 1;
        dut_.g2_address = address;
        dut_.g2_mask = 15;
        dut_.g2_write = write;
        dut_.g2_wdata = value;
        tick();
        assert(!dut_.g2_ready && !dut_.pio_ready);
        poll();
        assert(dut_.g2_ready && !dut_.pio_ready);
        const auto reply = dut_.g2_rdata;
        tick();
        dut_.g2_valid = 0;
        assert(!dut_.pio_rvalid);
        tick();
        return reply;
    }

    void check_unsupported_command() {
        access(0x9c, 1, true, 0xfd);
        cycle_ += 128;
        assert(!drive_.poll(*this, cycle_, &transaction_));
        assert(std::string(drive_.failure()) == "Unsupported GD-ROM ATA fd");
    }

    void send(bool dma, const std::array<uint8_t, 12>& packet) {
        access(0x84, 1, true, dma);
        access(0x9c, 1, true, 0xa0);
        assert(access(0x18, 1) == 0x80);
        cycle_ += 128;
        poll();
        assert(access(0x18, 1) == 0x48);
        for (unsigned index = 0; index < packet.size(); index += 2)
            access(0x80, 3, true, packet[index] | (packet[index + 1] << 8));
    }

    uint32_t audio_sample(bool service = true) {
        if (service) poll();
        // Synchronous FIFO read precedes the next 44.1 kHz edge.
        tick();
        const uint32_t pair = dut_.cdda_sample;
        dut_.cdda_tick = 1;
        tick();
        dut_.cdda_tick = 0;
        return pair;
    }

    void check_cd_audio() {
        auto fill = [&] { return (read(DreamcastGdromHost::Status) >> 6) & 1023; };
        assert(read(DreamcastGdromHost::Status) & 16);
        assert(audio_sample() == 0);
        const std::array<uint8_t, 12> first{0x20, 1, 0, 2, 88, 0, 1, 0, 0, 2, 89};
        send(false, first); // FAD 600, one repeat
        assert(access(0x9c, 1) == 0x40);
        for (unsigned i = 0; i < 80; ++i) poll();
        assert(fill() == 512);
        // Full writes cannot corrupt the first queued pair.
        write(DreamcastGdromHost::AudioData, 0xdeadbeef);
        for (unsigned i = 0; i < 512; ++i)
            assert(audio_sample(false) == audio_pair(i));
        assert(fill() == 0 && audio_sample(false) == 0);
        cycle_ += 200000000;
        assert(audio_sample() == audio_pair(512)); // no skip on starvation
        send(false, {0x21, 4});
        const auto held = fill();
        assert(held > 0 && access(0x8c, 1) == 0x81);
        for (unsigned i = 0; i < 4; ++i) assert(audio_sample() == 0);
        // Plasma Sword asks for all 96 raw symbols between pause and resume.
        send(false, {0x40, 0, 0, 0, 100});
        assert(access(0x9c, 1) == 0x48);
        assert(access(0x80, 3) == 0x1200 && access(0x80, 3) == 0x6400);
        for (unsigned i = 0; i < 48; ++i)
            assert((access(0x80, 3) & 0xbfbf) == 0);
        assert(access(0x9c, 1) == 0x40 && fill() == held);
        send(false, {0x20, 7});
        for (unsigned i = 513; i < 2 * 588; ++i)
            assert(audio_sample() == audio_pair(i % 588));
        assert(audio_sample() == 0 && fill() == 0 && access(0x8c, 1) == 0x81);

        // Prefetch crosses into the next sector early. Q changes only
        // after the 588th pair has reached AICA.
        send(false, {0x20, 1, 0, 2, 88, 0, 0, 0, 0, 2, 90});
        auto subcode_fad = [&] {
            send(false, {0x40, 1, 0, 0, 14});
            assert(access(0x9c, 1) == 0x48);
            for (unsigned i = 0; i < 5; ++i) access(0x80, 3);
            const auto upper = access(0x80, 3) >> 8;
            const auto lower = access(0x80, 3);
            return (upper << 16) | ((lower & 255) << 8) | (lower >> 8);
        };
        for (unsigned i = 0; i < 587; ++i) assert(audio_sample() == audio_pair(i));
        assert(subcode_fad() == 600);
        assert(audio_sample() == audio_pair(587));
        assert(subcode_fad() == 601 && audio_sample() == audio_pair(588));
        send(false, {0x30, 0x24, 0, 0xb0, 0x5e, 0, 0, 0, 0, 0, 1});
        assert(fill() == 0 && audio_sample() == 0);
        check_word(false, 0x65, 0);
        reset_drive(false);

        send(false, {0x20, 1, 0, 2, 89, 0, 15, 0, 0, 2, 90});
        for (unsigned i = 0; i < 3 * 588 + 13; ++i)
            assert(audio_sample() == audio_pair(588 + i % 588));
        send(false, first);
        assert(audio_sample() == audio_pair(0));
        send(false, first);
        assert(audio_sample() == audio_pair(0));
        reset_drive(false);
        assert(fill() == 0 && audio_sample() == 0);
        send(false, first);
        assert(audio_sample() == audio_pair(0));
        reset_drive(false, true);
        assert(fill() == 0 && audio_sample() == 0);

        send(false, first);
        const auto epoch = read(DreamcastGdromHost::Status) & 0xffff0000;
        dut_.running = 0;
        tick();
        dut_.running = 1;
        write(DreamcastGdromHost::AudioControl, epoch | 3);
        write(DreamcastGdromHost::AudioData, 0xdeadbeef);
        assert(fill() == 0 && audio_sample() == 0);
    }

    void check_word(bool dma, unsigned pattern, unsigned offset) {
        uint32_t expected = 0;
        for (unsigned lane = 0; lane < (dma ? 4u : 2u); ++lane)
            expected |= uint32_t(uint8_t((offset + lane) ^ pattern)) << (lane * 8);
        if (!dma) {
            assert(access(0x80, 3) == expected);
            return;
        }
        poll();
        assert(dut_.dma_valid && dut_.dma_data == expected);
        const auto consumed = read(DreamcastGdromHost::Consumed);
        poll();
        assert(dut_.dma_valid && dut_.dma_data == expected && read(DreamcastGdromHost::Consumed) == consumed);
        dut_.dma_ready = 1;
        tick();
        dut_.dma_ready = 0;
        assert(!dut_.dma_valid);
        poll();
        assert(read(DreamcastGdromHost::Consumed) == consumed + 1);
    }

    void abort_read(bool dma) {
        const auto consumed = read(DreamcastGdromHost::Consumed);
        if (dma) {
            poll();
            assert(dut_.dma_valid && (read(DreamcastGdromHost::Status) & 4));
        }
        // The guest can stop G1 and send ATA NOP with data still in the mailbox.
        access(0x9c, 1, true, 0);
        assert(!dut_.irq && !dut_.dma_valid && !(read(DreamcastGdromHost::Status) & 4));
        cycle_ += 128;
        poll();
        assert(access(0x18, 1) == 0x41 && dut_.irq);
        assert(access(0x84, 1) == 4 && access(0x88, 1) == 3);
        assert(access(0x9c, 1) == 0x41 && !dut_.irq);
        assert(!dut_.dma_valid && read(DreamcastGdromHost::Consumed) == consumed);
    }

    void reset_drive(bool dma, bool device_command = false) {
        const auto consumed = read(DreamcastGdromHost::Consumed);
        if (dma) {
            poll();
            assert(dut_.dma_valid); // Abort with a staged but unaccepted word.
        }
        if (device_command)
            access(0x9c, 1, true, 0x08);
        else
            access(0x18, 1, true, 4);
        assert(transaction_.valid && transaction_.data == (device_command ? 0x08u : 4u));
        assert(transaction_.address == (device_command ? 0x005f709cu : 0x005f7018u));
        assert(access(0x18, 1) == 0x80);
        assert(!dut_.dma_valid && !dut_.irq);
        assert(!(read(DreamcastGdromHost::Status) & 4));
        assert(read(DreamcastGdromHost::Consumed) == consumed);
        if (!device_command)
            access(0x18, 1, true, 0);
        cycle_ += 128;
        poll();
        assert(access(0x18, 1) == 0);
        assert(access(0x84, 1) == 1);
        assert(access(0x8c, 1) == 0x81);
    }

    void check_arm_boot() {
        // Stock-style ARM vector, reset prologue and a result written to wave RAM.
        const std::array<uint32_t, 9> driver{
            0xea000000, 0x00000000, 0xe10f1000, 0xe3811040, 0xe121f001,
            0xe3a000f8, 0xe3a020a7, 0xe5802000, 0xeafffffe,
        };
        g2(0x00702c00, true, 1);
        for (unsigned i = 0; i < driver.size(); ++i)
            g2(0x00800000 + 4 * i, true, driver[i]);
        for (unsigned i = 0; i < 20000; ++i) tick();
        assert(g2(0x008000f8, false) == 0);
        g2(0x00702c00, true, 0);
        for (unsigned i = 0; i < 20000; ++i) tick();
        assert(g2(0x008000f8, false) == 0xa7);
        g2(0x00702c00, true, 1);
        g2(0x008000f8, true, 0);
        for (unsigned i = 0; i < 20000; ++i) tick();
        assert(g2(0x008000f8, false) == 0);
        g2(0x00702c00, true, 0);
        for (unsigned i = 0; i < 20000; ++i) tick();
        assert(g2(0x008000f8, false) == 0xa7);
    }

    void check_arm_catchup() {
        // Increment a wave RAM word continuously as a measure of ARM time.
        const std::array<uint32_t, 4> driver{0xe3a000f8, 0xe2811001, 0xe5801000, 0xeafffffc};
        g2(0x00702c00, true, 1);
        for (unsigned i = 0; i < driver.size(); ++i)
            g2(0x00800000 + 4 * i, true, driver[i]);
        g2(0x00702c00, true, 0);

        // The helper was off-CPU for 10 ms. Serve the pending GD-ROM access
        // without processing all 441 overdue AICA ticks in one host poll.
        cycle_ += 2'000'000;
        assert(access(0x8c, 1) == 0x81);
        const auto first = g2(0x008000f8, false);
        assert(first > 0 && first < 4'000);

        // Repay the debt on later polls rather than skipping timer/ARM ticks.
        for (unsigned i = 0; i < 80; ++i)
            poll();
        const auto final = g2(0x008000f8, false);
        assert(final > 37'000 && final < 38'000);
    }

    void check_arm_release_with_debt() {
        const std::array<uint32_t, 4> driver{0xe3a000f8, 0xe3a010a7, 0xe5801000, 0xeafffffe};
        constexpr unsigned timer_a = 0x00702890;
        g2(0x00702c00, true, 1);
        for (unsigned i = 0; i < driver.size(); ++i)
            g2(0x00800000 + 4 * i, true, driver[i]);

        cycle_ += 2'000'000; // 441 samples accrued while the ARM was held in reset.
        g2(0x00702c00, true, 0);
        const auto released = drive_.boot_status(cycle_);
        assert(released.arm_running && released.arm_pc == 0 && released.sample_debt == 433);
        assert(g2(0x008000f8, false) == 0);
        for (unsigned i = 0; i < 80; ++i)
            poll();
        assert((g2(timer_a, false) & 0xff) == (441 & 0xff));
        assert(g2(0x008000f8, false) == 0); // Old timer samples cannot run the new program.
        cycle_ += 4'536;
        assert(g2(0x008000f8, false) == 0xa7);
        const auto running = drive_.boot_status(cycle_);
        assert(running.arm_running && !running.arm_fault && running.arm_mailbox == 0xa7 && !running.sample_debt);
    }

    void check_dma_aica_slice() {
        const std::array<uint8_t, 12> read_sector{0x30, 0x24, 0, 0xb0, 0x5e, 0, 0, 0, 0, 0, 1};
        constexpr unsigned timer_a = 0x00702890, timer_b = 0x00702894;
        const auto due_at = [](uint64_t cycle) { return cycle * 44'100 / 200'000'000; };
        send(true, read_sector);
        g2(timer_b, true, 0x100); // Prescale by two to distinguish wrap from dropped ticks.
        const auto initial_cycle = cycle_ + 1; // g2() polls after one clock.
        const auto initial = g2(timer_a, false) & 0xff;

        cycle_ += 2'000'000; // 441 audio ticks become due while the host is off-CPU.
        poll();
        assert(dut_.dma_valid); // An overdue tick must not defer the first DMA word.
        assert((g2(timer_a, false) & 0xff) == ((initial + 2) & 0xff));
        check_word(true, 0x65, 0);

        // The next DMA word remains staged while polling repays the debt.
        for (unsigned i = 0; i < 500; ++i)
            poll();
        const auto recovered_cycle = cycle_ + 1;
        const auto recovered = g2(timer_a, false) & 0xff;
        assert(recovered == ((initial + due_at(recovered_cycle) - due_at(initial_cycle)) & 0xff));
        assert((g2(timer_b, false) & 0xff) == 220);
        check_word(true, 0x65, 4);
    }

    void check_native_aica() {
        assert(read(DreamcastGdromHost::Status) & 8);
        assert(g2(0x00600004, false) == 0x10); // Modem stays on the HPS.
        cycle_ += 2'000'000;
        poll();
        assert(drive_.native_aica() && !drive_.boot_status(cycle_).sample_debt);
        const std::array<uint8_t, 12> read_sector{0x30, 0x24, 0, 0xb0, 0x5e, 0, 0, 0, 0, 0, 1};
        send(true, read_sector);
        check_word(true, 0x65, 0);
    }

#ifndef FES_DC_LEAN_TELEMETRY
    void check_aica_trace() {
        assert(read(0x34) == 0 && read(0x38) == 0xa1ca0000);
        g2(0x00702c00, true, 0x301);
        assert(read(0x34) == 0);

        dut_.trace_retired_pc = 0x8c00b9ac;
        g2(0x00702c00, true, 0x300);
        const auto token = read(0x08) >> 16;
        assert(read(0x38) == (0xa1ca0000 | token));
        assert(trace(0, 0) == 0x8c00b9ac && trace(0, 3) == 0x78);
        assert(trace(0, 5) == 0x00702c00 && trace(0, 6) == 0x300 && trace(0, 7) == 0);
        assert(trace(1, 7) == 1);

        dut_.trace_retired_pc = 0x8c00b9b2;
        dut_.trace_bus_address = 0x0021a000;
        dut_.trace_bus_flags = 0x03080181;
        while (cycle_ < 1049000)
            tick();
        assert(read(0x34) == 0x00010039);
        assert(trace(2, 2) == 0x0021a000 && trace(2, 3) == 0x03080181);
        assert(trace(12, 7) == 32 && trace(13, 7) == 1024);
        assert(trace(14, 7) == 32768 && trace(15, 7) == 1048576);
        assert(trace(15, 0) == 0x8c00b9b2 && trace(15, 2) == 0x0021a000);

        assert(trace(16, 0) == 0x8c00b9b2);
        dut_.trace_bus_address = 0x0021a004;
        dut_.trace_fault_pc = 0x8c00b9b4;
        dut_.trace_fault = 2;
        tick();
        tick();
        assert(trace(16, 2) == 0x0021a000);
        assert(trace(16, 0) == 0x8c00b9b2 && trace(16, 2) == 0x0021a004);
        assert(trace(16, 1) == 0x8c00b9b4 && trace(16, 3) == 0x23080181);

        g2(0x00702c00, true, 0x300);
        assert(read(0x34) >> 16 == 2 && trace(15, 7) == 0);
        assert(trace(0, 2) == 0x0021a004 && trace(0, 7) == 0);
        dut_.trace_bus_flags = dut_.trace_fault = 0;
    }

    void check_frame_profile() {
        auto word = [&](unsigned index) { write(0x2c, index); return read(0x30); };
        assert(word(0x99) == 0x50524631);
        dut_.trace_render = 1;
        tick();
        dut_.trace_render = 0x1c;
        tick();
        tick();
        dut_.trace_render = 4;
        tick();
        dut_.trace_render = 0x20;
        tick();
        dut_.trace_render = 2;
        tick();
        dut_.trace_render = 0;
        dut_.scanout_latch = dut_.scanout_field = 1;
        dut_.scanout_address = 0x4f6780;
        tick();
        dut_.scanout_latch = 0;
        assert(word(0x90) == 1);
        const uint32_t start = word(0x91);
        assert(word(0x92) - start == 5);
        assert(word(0x93) == 3 && word(0x94) == 2 && word(0x95) == 2);
        dut_.scanout_latch = 1;
        tick();
        dut_.scanout_latch = 0;
        assert(word(0x96) == 1 && word(0x97) - start == 6 && word(0x98) == 0x14f6780);
        assert(word(0x90) == 1 && word(0x96) == 2);
    }

    void check_profile_timestamp_slots() {
        constexpr unsigned start = 1, written = 2, drained = 0x20;
        auto events = [&](unsigned mask) {
            dut_.trace_render = mask;
            tick();
            dut_.trace_render = 0;
        };
        auto capture = [&] { write(0x2c, 0x90); };
        auto start_tick = [&] { write(0x2c, 0x91); return read(0x30); };

        events(start);
        events(drained);
        events(written);
        capture();
        assert(read(0x30) == 1);
        const uint32_t first = start_tick();

        events(start);
        // All three events overlap. The writer still completes raster 1,
        // raster 2 retires, raster 3 starts, and the host sees the old profile.
        dut_.trace_render = start | drained | written;
        capture();
        dut_.trace_render = 0;
        assert(read(0x30) == 1 && start_tick() == first);
        capture();
        assert(read(0x30) == 1 && start_tick() == first);

        events(start | drained | written);
        capture();
        assert(read(0x30) == 2);
        const uint32_t second = start_tick();
        events(written);
        capture();
        assert(read(0x30) == 3 && start_tick() == second + 1);

        events(drained);
        events(written);
        capture();
        assert(read(0x30) == 4 && start_tick() > second + 1);

        // A restart while already active replaces that unretired timestamp.
        events(start);
        events(start);
        events(drained);
        events(written);
        capture();
        assert(read(0x30) == 6);

        // The !running edge clears both slots but the host snapshot on that
        // edge still observes the most recently completed old record.
        dut_.running = 0;
        dut_.trace_render = start | drained | written;
        capture();
        dut_.trace_render = 0;
        assert(read(0x30) == 6);
        dut_.running = 1;
        events(written);
        capture();
        assert(read(0x30) == 0 && start_tick() == 0);
    }

    void check_profile_snapshot_wrap() {
        auto word = [&](unsigned index) { write(0x2c, index); return read(0x30); };
        assert(word(0x96) == 0 && word(0xab) == 0);
        for (unsigned i = 1; i <= 36; ++i) {
            dut_.scanout_latch = 1;
            dut_.scanout_field = i & 1;
            dut_.scanout_address = 32 * i;
            dut_.trace_fb_register = (uint64_t{1} << 32) | (uint64_t{5} << 25);
            tick();
            dut_.scanout_latch = 0;
            dut_.trace_fb_register = 0;
            write(0x2c, 0x90);
            assert(read(0x30) == 0);
            assert(word(0x96) == i && word(0xab) == i);
            assert(word(0x98) == (((i & 1) << 24) | (32 * i)));
        }
        const uint32_t held = word(0x98);
        assert(held == 32 * 36);
        // Observe the response throughout more than one full slot wrap,
        // including writes to the original read slot. No new read occurs.
        for (unsigned i = 0; i < 20; ++i) {
            dut_.scanout_latch = 1;
            dut_.scanout_address = 0x123400 + i;
            tick();
            dut_.scanout_latch = 0;
            assert(dut_.host_readdata == held);
            write(0x2c, 0x90);
            assert(dut_.host_readdata == held);
        }
        dut_.reset = 1;
        tick();
        dut_.reset = 0;
        assert(word(0x96) == 0 && word(0x98) == 0 && word(0xab) == 0);
    }

    void check_ta_bank_trace() {
        auto word = [&](unsigned index) { write(0x2c, index); return read(0x30); };
        auto pvr = [&](unsigned reg, uint32_t data) {
            dut_.trace_fb_register = (uint64_t{1} << 32) | (uint64_t(reg) << 25) | data;
            tick();
            dut_.trace_fb_register = 0;
        };
        auto render = [&](unsigned events) {
            dut_.trace_render = events;
            tick();
            dut_.trace_render = 0;
        };
        auto ta = [&](unsigned events) {
            dut_.trace_ta = events;
            tick();
            dut_.trace_ta = 0;
        };
        constexpr unsigned init = 8, upper_init = 4, upper_submit = 2;
        constexpr unsigned packet = 0x20, strip = 1, dma = 0x80, soft_reset = 0x40, cont = 0x10;
        constexpr unsigned begin = 1, written = 2, drained = 0x20, write_stall = 4;
        assert(word(0xa8) == 0x54415431);
        const uint32_t before = word(0x90);

        ta(init);
        ta(packet | strip | dma | (5u << 8));
        ta(packet);
        pvr(0x18, 0x1600000); // Keep the RTT bit even though the writer ignores it.
        pvr(0x0b, 0x1403c8);
        pvr(0x05, 1);
        ta(packet);
        render(begin);
        render(0x1c);
        render(0x18);
        assert(word(0x90) == before && word(0x9a) == before + 1);
        assert(word(0x9b) == 1 && word(0x9c) == 0x1600000 && word(0x9d) == 0x1403c8);
        assert(word(0x9e) == 0x00010002 && word(0x9f) == 0x05010001);
        assert(word(0xa9) == 0x00010003 && word(0xaa) == 0x05010001 && word(0xab) == 1);

        // A reset on the shared TA prepares the other physical bank. It does
        // not clear the first bank's recorded counts. The held level is one reset.
        ta(soft_reset);
        ta(soft_reset);
        ta(init | upper_init);
        ta(upper_submit | packet);
        ta(upper_submit | packet);
        pvr(0x08, 0x400000);
        pvr(0x0b, 0x5403c8);
        pvr(0x18, 0x200000);
        pvr(0x05, 1);
        ta(upper_submit | cont);
        ta(upper_submit | strip | dma | (16u << 8));
        render(drained | begin);
        assert(word(0x9a) == before + 1); // The earlier frozen host sample is intact.
        assert(word(0x90) == before && word(0x9a) == before + 2);
        assert(word(0x9b) == 2 && word(0x9c) == 0x200000 && word(0x9d) == 0x025403c8);
        assert(word(0x9e) == 2 && word(0x9f) == 0x00000101);
        assert(word(0xa9) == 0x00010002 && word(0xaa) == 0x30010101 && word(0xab) == 2);

        // The old framebuffer row can be outstanding after the new raster
        // starts. Retire the old profile by its own sequence and stall counts.
        render(write_stall);
        render(written);
        assert(word(0x90) == before + 1 && word(0x9a) == before + 2);
        assert(word(0x93) == 2 && word(0x94) == 2 && word(0x95) == 2);
        render(drained);
        render(written);
        assert(word(0x90) == before + 2 && word(0x93) == 0);

        // Reinitializing this bank after kick destroys its submission. A real
        // observation must distinguish that from an empty kick.
        pvr(0x05, 1);
        ta(init | upper_init | upper_submit);
        render(begin);
        assert(word(0x90) == before + 2 && word(0x9a) == before + 3);
        assert(word(0x9e) == 0x00010002 && word(0x9f) == 0x30010101);
        assert(word(0xa9) == 0 && word(0xaa) == 0x00000102);

        // A kick freezes the three register versions independently. Later
        // writes, including a write concurrent with raster begin, cannot
        // change its original address tuple or TA bank.
        pvr(0x18, 0x1000080);
        pvr(0x08, 0);
        pvr(0x05, 1);
        pvr(0x0b, 0x123456);
        pvr(0x0b, 0x235678);
        pvr(0x08, 0x500000);
        dut_.trace_render = begin;
        pvr(0x18, 0x1400000);
        dut_.trace_render = 0;
        word(0x90);
        assert(word(0x9b) == 4 && word(0x9c) == 0x1000080 && word(0x9d) == 0x005403c8);
        assert(word(0xa9) == 0x00010003);

        // Kick and raster begin share an edge. Begin still uses the
        // old pending tuple; the following begin sees the new one.
        dut_.trace_render = begin;
        pvr(0x05, 1);
        dut_.trace_render = 0;
        word(0x90);
        assert(word(0x9b) == 4 && word(0x9c) == 0x1000080 && word(0x9d) == 0x005403c8);
        render(begin);
        word(0x90);
        assert(word(0x9b) == 5 && word(0x9c) == 0x1400000 && word(0x9d) == 0x02a35678);
        assert(word(0xa9) == 0);

        pvr(0x05, 1);
        render(begin);
        word(0x90);
        assert(word(0x9b) == 6 && word(0x9c) == 0x1400000 && word(0x9d) == 0x02a35678);
    }

    void check_boot_video() {
        auto word = [&](unsigned index) { write(0x2c, index); return read(0x30); };
        assert(word(0xa0) == 0x56425431 && !dut_.scanout_239_enable && word(0xa6) == 2);
        write(0x30, 0x56494400);
        assert(word(0xa6) == 2); // Live writes are ignored.
        dut_.running = 0;
        tick();
        write(0x30, 0x56494400);
        assert(!dut_.scanout_239_enable && word(0xa1) == 0);
        dut_.host_byteenable = 1;
        write(0x30, 0x56494401);
        dut_.host_byteenable = 15;
        assert(!dut_.scanout_239_enable);
        dut_.running = 1;
        tick();
        assert(!dut_.scanout_239_enable);
        dut_.trace_video_events = 4;
        tick();
        dut_.trace_video_events = 1;
        dut_.trace_fb_control = 5;
        tick();
        tick(); // Identical writes still occupy distinct slots.
        dut_.trace_video_events = 8;
        tick();
        dut_.trace_video_events = 2;
        dut_.trace_fb_size = 0x1413b93f;
        tick();
        dut_.trace_video_events = 0;
        assert((word(0xa1) & 0x7f) == 3 && word(0xa2) == 0x00010001);
        assert(word(0xa4) > word(0xa3));
        const auto start = word(0xc0);
        assert(word(0xc1) == 0x00020001 && word(0xc2) == 5 && word(0xc3) == 0);
        assert(word(0xc4) == start + 1 && word(0xc6) == 5);
        assert(word(0xc9) == 0x00020006 && word(0xcb) == 0x1413b93f && word(0xcf) == 0);
        dut_.trace_video_events = 2;
        for (unsigned i = 0; i < 15; ++i) tick();
        dut_.trace_video_events = 0;
        assert((word(0xa1) & 0x3f) == 0x30 && word(0xc0) == start);
        dut_.running = 0;
        tick();
        assert((word(0xa1) & 0x3f) == 0x30); // Readable after guest stop.
        write(0x30, 0x56494401);
        dut_.running = 1;
        tick();
        assert(dut_.scanout_239_enable && word(0xa1) == 0xc0 && word(0xa2) == 0 && word(0xc3) == 0);

        // A reset coincident with an event invalidates the history even if
        // the resetless RAM write port accepts the word on that edge.
        dut_.trace_video_events = 2;
        dut_.trace_fb_size = 0x1413b93f;
        dut_.reset = 1;
        tick();
        dut_.trace_video_events = 0;
        dut_.reset = 0;
        tick();
        assert(word(0xa1) == 0xc0 && word(0xc3) == 0);
        dut_.trace_video_events = 2;
        dut_.trace_fb_size = 0x1413b53f;
        tick();
        dut_.trace_video_events = 0;
        assert(word(0xa1) == 0x81 && word(0xc3) == 0x1413b53f && word(0xc7) == 0);

        // The newly staged slot is still hidden at the exact edge the RAM
        // writes it. The next accepted request can see the same full word.
        write(0x2c, 0xc7);
        dut_.trace_video_events = 2;
        dut_.trace_fb_size = 0x1413b93f;
        tick();
        dut_.trace_video_events = 0;
        assert(read(0x30) == 0);
        assert(read(0x30) == 0x1413b93f);

        // A published slot remains readable while another slot writes.
        // Idle and index-select edges keep the prior read data available.
        write(0x2c, 0xc3);
        dut_.trace_video_events = 2;
        dut_.trace_fb_size = 0x1413bd3f;
        tick();
        dut_.trace_video_events = 0;
        assert(read(0x30) == 0x1413b53f);
        write(0x2c, 0xcb);
        assert(!dut_.host_readdatavalid && dut_.host_readdata == 0x1413b53f);
        assert(read(0x30) == 0x1413bd3f);
    }

    void check_on_demand_scanout() {
        auto word = [&](unsigned index) { write(0x2c, index); return read(0x30); };
        dut_.running = 0;
        tick();
        write(0x30, 0x56494402);
        write(0x30, 0x56494403); // Reserved command does not change policy.
        assert((word(0xa6) & 0x13) == 2);
        dut_.trace_fb_control = 4;
        dut_.trace_fb_size = 0x1413b93f;
        dut_.running = 1;
        tick();
        assert(word(0xa6) == 2 && !dut_.scanout_239_enable);
        dut_.trace_video_events = 4;
        tick();
        dut_.trace_video_events = 0;
        dut_.trace_fb_control = 5;
        dut_.trace_fb_size = 0x1413b53f; // 238 lines do not arm the 239-line path.
        tick();
        assert(word(0xa6) == 2 && !dut_.scanout_239_enable);
        dut_.trace_fb_size = 0x1413b93f;
        tick();
        assert(word(0xa6) == 0x16 && dut_.scanout_239_enable);
        assert(word(0xa7) == 0x00010000);
        dut_.scanout_latch = 1;
        tick();
        dut_.scanout_latch = 0;
        assert(word(0xa6) == 0x1e && word(0xa7) == 0x00010001);
        dut_.trace_fb_size = 0x1413bd3f; // A switch back to 240 lines disarms the gate.
        tick();
        assert(word(0xa6) == 0x0e && !dut_.scanout_239_enable);
    }

    void check_c2_trace() {
        assert(trace(17, 3) == 0x43324431);
        dut_.trace_c2dma[0] = 0x04400072;
        dut_.trace_c2dma[1] = 0x12414011;
        dut_.trace_c2dma[2] = 1;
        assert(trace(17, 0) == 0x04400072);
        dut_.trace_c2dma[1] = 0x12414000;
        dut_.trace_c2dma[2] = 0;
        assert(trace(17, 1) == 0x12414011);
        assert(trace(17, 2) == 1);
        assert(trace(17, 0) == 0x04400072);
        assert(trace(17, 1) == 0x12414000);
        assert(trace(17, 2) == 0);
        assert(trace(16, 2) == 0x0021a004);
        assert(trace(16, 0) == 0x8c00b9b2);
        assert(trace(16, 2) == 0);
        assert(read(0x34) >> 16 == 2);
    }

#else
    // The lean image keeps the 239-line control, its live status and three
    // free-running counters. Every removed report reads as absent.
    void check_render_history() {
        auto word = [&](unsigned index) { write(0x2c, index); return read(0x30); };
#ifdef FES_DC_PLAYABLE
        dut_.running = 1;
        dut_.trace_render = 1;
        tick();
        dut_.trace_render = 0;
        tick();
        for (unsigned slot : {0u, 1u, 511u})
            for (unsigned i = 0x93; i <= 0x96; ++i)
                assert(word((slot << 8) | i) == 0);
#else
        assert(word(0x93) == 0x52434c31);
        dut_.running = 0;
        tick();
        dut_.running = 1;
        std::array<uint64_t, 512> history{};
        unsigned head = 0, prior = 0;
        for (unsigned i = 0; i < 72000; ++i) {
            unsigned mask = (i * 937u) & 4095u;
            if (mask & 2048) mask &= ~1u; // Only one register write per edge.
            if (i % 31 == 0) mask = 0;
            dut_.trace_fb_register = uint64_t((mask & 1) ? 0x85 : (mask & 2048) ? 0xd1 : 0x05) << 25;
            dut_.trace_render = ((mask & 2) >> 1) | ((mask & 4) << 3) | ((mask & 8) >> 2);
            dut_.trace_video_events = (mask & 16) >> 2;
            dut_.trace_ta = ((prior & 0x3e0) << 3) | ((prior & 1024) >> 3);
            tick();
            if (mask) history[head++ % 512] = (uint64_t(mask) << 28) | (i + 1);
            prior = mask;
        }
        dut_.trace_fb_register = dut_.trace_render = dut_.trace_video_events = 0;
        dut_.trace_ta = ((prior & 0x3e0) << 3) | ((prior & 1024) >> 3);
        tick();
        dut_.trace_ta = 0;
        assert(head > 65536 && word(0x94) == (head & 0xffff));
        for (unsigned i = 0; i < 512; ++i) {
            const uint64_t low = word(0x95 | (i << 8));
            const uint64_t high = word(0x96 | (i << 8));
            assert(((high << 32) | low) == history[i]);
        }
        dut_.running = 0;
        tick();
        assert(word(0x94) == 0);
#endif
    }

    void check_lean_telemetry() {
        auto word = [&](unsigned index) { write(0x2c, index); return read(0x30); };
        assert(word(0x99) == 0x4c544d31 && word(0xa0) == 0x56425431);
        assert(word(0xa8) == 0 && word(0x8b) == 0 && read(0x34) == 0 && read(0x38) == 0);
        dut_.trace_retired_pc = 0x8c00b9ac;
        dut_.trace_bus_address = 0x0021a000;
        dut_.trace_bus_flags = 0x03080181;
        dut_.trace_c2dma[0] = 0x04400072;
        g2(0x00702c00, true, 0x300);
        assert(read(0x34) == 0 && read(0x38) == 0);
        for (unsigned index = 0; index < 256; ++index) {
            const bool kept = (index >= 0x90 && index <= 0x96) || index == 0x99 || index == 0xa0 ||
                              index == 0xa1 || index == 0xa6 || (index >= 0xac && index <= 0xaf);
            assert(kept || word(index) == 0);
        }
        dut_.trace_retired_pc = dut_.trace_bus_address = dut_.trace_bus_flags = dut_.trace_c2dma[0] = 0;

        const uint32_t first = word(0x90), frames = word(0x91), scans = word(0x92);
        dut_.trace_render = 1;
        tick();
        dut_.trace_render = 0x3e; // Only a render start counts a frame.
        dut_.scanout_latch = 1;
        tick();
        tick();
        dut_.trace_render = dut_.scanout_latch = 0;
        assert(word(0x91) == frames + 1 && word(0x92) == scans + 2);
        const uint32_t later = word(0x90);
        assert(word(0x90) - later == 2 && later - first > 4); // One select and one read per sample.

        dut_.aica_pc = 0x1234;
        dut_.aica_mailbox = 0x89abcdef;
        dut_.aica_fault_op = 0xe7f000f0;
        dut_.aica_running = dut_.aica_fault = 1;
        assert(word(0xac) == 0x1234 && word(0xad) == 0x89abcdef && word(0xae) == 3 && word(0xaf) == 0xe7f000f0);
        dut_.aica_pc = dut_.aica_mailbox = dut_.aica_fault_op = dut_.aica_running = dut_.aica_fault = 0;

        // The mode commands read live status: running in bit 7, enable in bit 6.
        assert(word(0xa1) == 0x80 && word(0xa6) == 2);
        write(0x30, 0x56494401);
        assert(word(0xa6) == 2); // Live writes are ignored.
        dut_.running = 0;
        tick();
        assert(word(0xa1) == 0 && word(0x90) == 0 && word(0x91) == 0 && word(0x92) == 0);
        dut_.host_byteenable = 1;
        write(0x30, 0x56494401);
        dut_.host_byteenable = 15;
        assert(word(0xa6) == 2);
        write(0x30, 0x56494401);
        assert(word(0xa6) == 0x11 && word(0xa1) == 0x40 && dut_.scanout_239_enable);
        write(0x30, 0x56494400);
        assert(word(0xa6) == 0 && !dut_.scanout_239_enable);
        write(0x30, 0x56494402);
        write(0x30, 0x56494403); // Reserved command does not change policy.
        assert(word(0xa6) == 2);
        dut_.trace_fb_control = 5;
        dut_.trace_fb_size = 0x1413b53f; // 238 lines do not arm the 239-line path.
        dut_.running = 1;
        tick();
        assert(word(0xa6) == 2 && word(0xa1) == 0x80 && !dut_.scanout_239_enable);
        dut_.trace_fb_size = 0x1413b93f;
        tick();
        assert(word(0xa6) == 0x12 && word(0xa1) == 0xc0 && dut_.scanout_239_enable);
        dut_.trace_fb_size = 0x1413bd3f; // A switch back to 240 lines disarms the gate.
        tick();
        assert(word(0xa6) == 2 && !dut_.scanout_239_enable);
        dut_.trace_fb_control = dut_.trace_fb_size = 0;
        tick();
    }
#endif

    void check_menu_controller() {
        maple_request(0x00002001, true, 1);
        assert(!dut_.maple_rx_valid);
        maple_request(0x00002001, true);
        assert(maple_reply(false) == 0x1c200005);
        assert(maple_reply(false) == 0x01000000);
        assert(maple_reply(false) == 0xfe060f00);
        assert(maple_reply(false) == 0 && maple_reply(false) == 0);
        // DEVINFO starts with area and connector, then a 30-byte product name.
        std::string info;
        for (unsigned word = 5; word < 13; ++word) {
            const auto data = maple_reply(false);
            for (unsigned shift = 0; shift < 32; shift += 8)
                info.push_back(static_cast<char>((data >> shift) & 0xff));
        }
        assert(static_cast<unsigned char>(info[0]) == 0xff && info[1] == 0);
        assert(info.substr(2) == "Dreamcast Controller          ");
        for (unsigned word = 13; word < 28; ++word)
            maple_reply(false);
        assert(maple_reply(true) == 0x01f401ae);
        assert(!dut_.maple_rx_valid);

        write(0x3c, 0x40800080); // signed X=-128, Y=64, Right held
        assert(read(0x3c) == 0x00000080);
        maple_request(0x01002009, false);
        assert(!dut_.maple_rx_valid);
        maple_request(0x01000000, true);
        assert(maple_reply(false) == 0x03200008);
        assert(read(0x3c) == 0x00800080);
        write(0x3c, 0);
        assert(maple_reply(false) == 0x01000000);
        assert(maple_reply(false) == 0x0000ff7f);
        assert(maple_reply(true) == 0x8080c000); // Snapshot survives HPS release mid-reply.
        maple_request(0x01002009, false);
        dut_.maple_cancel = 1;
        tick();
        dut_.maple_cancel = 0;
        maple_request(0x01002009, false);
        maple_request(0x01000000, true);
        assert(maple_reply(false) == 0x03200008);
        assert(maple_reply(false) == 0x01000000);
        assert(maple_reply(false) == 0x0000ffff);
        assert(maple_reply(true) == 0x80808080);
        assert(read(0x3c) == 0);
    }

private:
    void maple_request(uint32_t word, bool last, unsigned port = 0) {
        assert(dut_.maple_tx_ready);
        dut_.maple_port = port;
        dut_.maple_tx_data = word;
        dut_.maple_tx_last = last;
        dut_.maple_tx_valid = 1;
        tick();
        dut_.maple_tx_valid = 0;
    }

    uint32_t maple_reply(bool last) {
        assert(dut_.maple_rx_valid && dut_.maple_rx_last == last && !dut_.maple_tx_ready);
        const uint32_t word = dut_.maple_rx_data;
        tick();
        assert(dut_.maple_rx_valid && dut_.maple_rx_data == word);
        dut_.maple_rx_ready = 1;
        tick();
        dut_.maple_rx_ready = 0;
        return word;
    }

    Vfes_dreamcast_gdrom dut_;
    DreamcastGdromHost drive_;
    DreamcastGdromHost::Transaction transaction_{};
    uint64_t cycle_ = 0;

    uint32_t trace(unsigned slot, unsigned word) {
        write(0x2c, slot * 8 + word);
        return read(0x30);
    }

    void tick() {
        dut_.clk = 0;
        dut_.cpu_clk = 0;
        dut_.eval();
        dut_.trace_bus_flags &= ~0x78;
        if (dut_.g2_valid)
            dut_.trace_bus_flags |= 8 | (dut_.g2_ready << 4) | (dut_.g2_pio << 5) | (dut_.g2_write << 6);
        dut_.cpu_clk = 1;
        dut_.eval();
        dut_.cpu_clk = 0;
        dut_.eval();
        dut_.cpu_clk = 1;
        dut_.clk = 1;
        dut_.eval();
        ++cycle_;
    }

    void poll() { assert(drive_.poll(*this, cycle_, &transaction_)); }
};

int main(int argc, char** argv) {
    check_aica_release_irq();
    assert(argc == 2);
    check_arm_fiq_return();
    const auto media = std::filesystem::path(argv[1]);
    {
        std::ofstream gdi(media);
        gdi << "3\n1 0 4 2048 low.bin 0\n2 450 0 2352 audio.raw 16\n3 45000 4 2048 high.bin 0\n";
        std::ofstream low(media.parent_path() / "low.bin", std::ios::binary);
        std::ofstream audio(media.parent_path() / "audio.raw", std::ios::binary);
        std::ofstream high(media.parent_path() / "high.bin", std::ios::binary);
        low.seekp(450 * 2048 - 1);
        low.put(0);
        audio.seekp(16); // GDI file offset
        for (unsigned frame = 0; frame < 2 * 588; ++frame)
            for (unsigned byte = 0; byte < 4; ++byte)
                audio.put(static_cast<char>(audio_pair(frame) >> (byte * 8)));
        audio.seekp(16 + 750 * 2352 - 1);
        audio.put(0);
        for (unsigned pattern : {0x65u, 0x3cu})
            for (unsigned index = 0; index < 2048; ++index)
                high.put(static_cast<char>(index ^ pattern));
    }
    {
        Test pcm(true, true);
        pcm.mount(argv[1]);
        pcm.check_cd_audio();
    }
    {
        Test audio(true);
        audio.mount(argv[1]);
        audio.send(true, {0x21, 4});
        assert(audio.access(0x9c, 1) == 0x40);
        audio.send(true, {0x20, 1, 0, 2, 88, 0, 0, 0, 0, 3, 0});
        assert(audio.access(0x9c, 1) == 0x40 && audio.access(0x8c, 1) == 0x83);
        audio.send(false, {0x40, 1, 0, 0, 14});
        assert(audio.access(0x9c, 1) == 0x48 && audio.access(0x90, 1) == 14);
        for (unsigned word : {0x1100u, 0x0e00u, 0x0201u, 1u, 0u, 0u, 0x5802u})
            assert(audio.access(0x80, 3) == word);
        assert(audio.access(0x9c, 1) == 0x40);
        audio.send(false, {0x21, 4});
        assert(audio.access(0x9c, 1) == 0x40 && audio.access(0x8c, 1) == 0x81);
        audio.check_unsupported_command();
    }
    Test test;
    test.mount(argv[1]);
    assert(test.access(0x8c, 1) == 0x81);
    test.g2(0x00702800, true, 0x010d);
    assert(test.g2(0x00702800, false) == 0x010d);
    assert(test.g2(0x00600004, false) == 0x10);
    assert(test.g2(0x01000400, false) == 0);
    test.g2(0x01000400, true, 0xfeedface);
    assert(test.g2(0x01000400, false) == 0);
    assert(test.g2(0x01000000, false) == 0 && test.g2(0x01fffffc, false) == 0);
    uint32_t expansion = 0xffffffff;
    assert(!empty_g2_expansion_access(0x01000400, false, expansion));
    assert(!empty_g2_expansion_access(0x00fffffc, true, expansion));
    assert(!empty_g2_expansion_access(0x02000000, true, expansion));
    assert(expansion == 0xffffffff);
    {
        Test arm;
        arm.check_arm_boot();
    }
    {
        Test arm;
        arm.mount(argv[1]);
        arm.check_arm_catchup();
    }
    {
        Test arm;
        arm.check_arm_release_with_debt();
    }
    {
        Test arm_dma;
        arm_dma.mount(argv[1]);
        arm_dma.check_dma_aica_slice();
    }
    {
        Test native(true);
        native.mount(argv[1]);
        native.check_native_aica();
    }
#ifdef FES_DC_LEAN_TELEMETRY
    {
        Test lean;
        lean.check_lean_telemetry();
        lean.check_render_history();
    }
#else
    test.check_aica_trace();
    test.check_c2_trace();
    test.check_frame_profile();
    test.check_ta_bank_trace();
    {
        Test profile;
        profile.check_profile_timestamp_slots();
    }
    {
        Test profile;
        profile.check_profile_snapshot_wrap();
    }
    {
        Test boot;
        boot.check_boot_video();
        boot.check_on_demand_scanout();
    }
#endif
    test.check_menu_controller();
    const std::array<uint8_t, 12> read_sectors{0x30, 0x24, 0, 0xb0, 0x5e, 0, 0, 0, 0, 0, 2};
    for (bool dma : {false, true}) {
        test.send(dma, read_sectors);
        const unsigned width = dma ? 4 : 2;
        for (unsigned offset = 0; offset < 64; offset += width)
            test.check_word(dma, 0x65, offset);
        test.reset_drive(dma);
        test.send(dma, read_sectors);
        test.check_word(dma, 0x65, 0);
        test.reset_drive(dma, true);
        test.send(dma, read_sectors);
        for (unsigned offset = 0; offset < 2048 - 64; offset += width)
            test.check_word(dma, 0x65, offset);
        test.abort_read(dma);
        test.send(dma, read_sectors);
        for (unsigned pattern : {0x65u, 0x3cu}) {
            if (!dma)
                assert(test.access(0x9c, 1) == 0x48);
            for (unsigned offset = 0; offset < 2048; offset += width)
                test.check_word(dma, pattern, offset);
        }
        assert(test.access(0x9c, 1) == 0x40);
    }
#ifdef FES_DC_LEAN_TELEMETRY
    std::puts("PASS Dreamcast lean-telemetry HPS GDI PIO and DMA sector reads with reset-and-retry");
#else
    std::puts("PASS Dreamcast HPS GDI PIO and DMA sector reads with reset-and-retry");
#endif
}
