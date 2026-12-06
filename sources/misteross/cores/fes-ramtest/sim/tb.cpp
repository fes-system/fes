// SPDX-License-Identifier: GPL-2.0-or-later
#include "Vbench.h"
#include "Vbench_bench.h"
#include "Vbench_top.h"
#include "Vbench_cyclonev_hps_interface_mpu_general_purpose.h"
#include "verilated.h"
#include <cstdint>
#include <iostream>
#include <fstream>
#include <string>

static void require(bool ok, const char* message) {
    if (!ok) {
        std::cerr << message << '\n';
        std::exit(1);
    }
}

static void tick(Vbench& top) {
    // One memory-clock period. The capture clock is its inverse (board_models.v).
    top.FPGA_CLK1_50 = 1;
    top.eval();
    top.FPGA_CLK1_50 = 0;
    top.eval();
    require(!top.ddr_violation, "HPS DDR model saw a protocol or address violation");
}

static uint32_t command(Vbench& top, bool& toggle, unsigned opcode, unsigned index, unsigned argument) {
    const uint32_t fields = (opcode << 24) | (index << 16) | argument;
    auto* mailbox = top.bench->dut->hps_gp;
    mailbox->gpo = fields | (static_cast<uint32_t>(toggle) << 31);
    top.eval();
    tick(top);
    toggle = !toggle;
    mailbox->gpo = fields | (static_cast<uint32_t>(toggle) << 31);
    top.eval();
    for (int i = 0; i < 16 && ((mailbox->observed & 0x00800000u) != 0u) != toggle; ++i)
        tick(top);
    require(((mailbox->observed & 0x00800000u) != 0u) == toggle, "fes.application ACK timeout");
    require((mailbox->observed & 0x00400000u) == 0u, "fes.application rejected the command");
    return mailbox->observed & 0x0000ffffu;
}

static void report(Vbench& top) {
    auto* dut = top.bench->dut;
    std::cerr << "sdram pass=" << int(dut->sdram_pass) << " fail=" << int(dut->sdram_fail)
              << " errors=" << dut->sdram_errors << '\n';
    std::cerr << "byte expect/got=" << std::hex << top.byte_status[0] << std::dec << '\n';
    const int done[3] = {dut->ddr0_done, dut->ddr1_done, dut->ddr2_done};
    const int nack[3] = {dut->ddr0_nack, dut->ddr1_nack, dut->ddr2_nack};
    const uint32_t errors[3] = {dut->ddr0_errors, dut->ddr1_errors, dut->ddr2_errors};
    for (int port = 0; port < 3; ++port)
        std::cerr << "ddr" << port << " done=" << done[port] << " nack=" << nack[port]
                  << " errors=" << errors[port] << '\n';
}

static bool ddr_done(Vbench& top) {
    auto* dut = top.bench->dut;
    return dut->ddr0_done && dut->ddr1_done && dut->ddr2_done;
}

static bool ddr_clean(Vbench& top) {
    auto* dut = top.bench->dut;
    return !dut->ddr0_nack && !dut->ddr1_nack && !dut->ddr2_nack
        && dut->ddr0_errors == 0 && dut->ddr1_errors == 0 && dut->ddr2_errors == 0;
}

// Each 64-bit lane at byte address a ends the scan holding {~a, a}.
static void require_signature(Vbench& top, uint32_t address) {
    top.peek_slot = ((address >> 26) & 3u) << 9 | ((address >> 3) & 0x1ffu);
    top.eval();
    const uint64_t expected = (static_cast<uint64_t>(~address) << 32) | address;
    require(top.peek_data == expected, "HPS DDR lane does not hold the ADDR signature");
}

// One latency result in decimal: target 0-2 is a DDR port, 3 the SDRAM;
// slots 0-3 are first-data min, median, p99 and max, 4-7 the same for the
// last data. Returns -1 when a digit is not decimal.
static int latency_value(Vbench& top, int target, int slot) {
    const unsigned field = static_cast<unsigned>(target * 8 + slot);
    const uint32_t bcd = (top.bench->dut->lat_results[field / 2] >> ((field % 2) * 16)) & 0xffffu;
    int value = 0;
    for (int nibble = 3; nibble >= 0; --nibble) {
        const uint32_t digit = (bcd >> (nibble * 4)) & 0xfu;
        if (digit > 9)
            return -1;
        value = value * 10 + static_cast<int>(digit);
    }
    return value;
}

static bool latency_published(Vbench& top, uint32_t windows) {
    for (int target = 0; target < 4; ++target)
        if (top.lat_checked[target] < windows * 256u || latency_value(top, target, 3) <= 0)
            return false;
    return true;
}

// Every target publishes ordered values, and the core's counts agree with
// the bench's recount of each read's handshakes.
static void check_latency(Vbench& top) {
    static const char* const names[4] = {"P0", "P1", "P2", "SD"};
    for (int i = 0; i < 3000000 && !latency_published(top, 3); ++i)
        tick(top);
    require(latency_published(top, 3), "latency windows did not publish every target");
    require(top.lat_mismatch == 0, "a reported latency differs from the handshake recount");
    for (int target = 0; target < 4; ++target) {
        int value[8];
        for (int slot = 0; slot < 8; ++slot) {
            value[slot] = latency_value(top, target, slot);
            require(value[slot] > 0, "a latency value is empty or not decimal");
        }
        for (int group = 0; group < 8; group += 4)
            require(value[group] <= value[group + 1] && value[group + 1] <= value[group + 2]
                    && value[group + 2] <= value[group + 3], "latency min, median, p99 and max out of order");
        require(value[4] >= value[0] && value[7] >= value[3], "last data came before first data");
        std::cout << "latency " << names[target] << " first " << value[0] << ' ' << value[1] << ' '
                  << value[2] << ' ' << value[3] << " last " << value[4] << ' ' << value[5] << ' '
                  << value[6] << ' ' << value[7] << '\n';
    }
    auto* dut = top.bench->dut;
    // The line reads check their data; every scan still passes.
    require(dut->sdram_pass && !dut->sdram_fail && ddr_done(top) && ddr_clean(top),
            "a latency read returned the wrong data");
}

static uint32_t byte_field(Vbench& top, unsigned first, unsigned width) {
    uint32_t result = 0;
    for (unsigned i = 0; i < width; ++i)
        result |= ((top.byte_status[(first + i) / 32] >> ((first + i) % 32)) & 1u) << i;
    return result;
}

// Optional settled HDMI frame for inspecting the retained on-screen receipt.
static void capture(Vbench& top, const std::string& filename) {
    const char* directory = std::getenv("RAMTEST_CAPTURE_DIR");
    if (!directory) return;
    for (int i = 0; i < 2000000 && !top.HDMI_TX_VS; ++i) tick(top);
    require(top.HDMI_TX_VS, "capture VSYNC timeout");
    while (top.HDMI_TX_VS) tick(top);
    while (!top.HDMI_TX_DE) tick(top);
    std::ofstream file(std::string(directory) + "/" + filename, std::ios::binary);
    require(bool(file), "cannot write optional capture");
    file << "P6\n1280 720\n255\n";
    unsigned pixels = 0;
    for (int i = 0; i < 2000000 && pixels < 1280 * 720; ++i) {
        if (top.HDMI_TX_DE) {
            const char rgb[] = {char(top.HDMI_TX_D >> 16), char(top.HDMI_TX_D >> 8), char(top.HDMI_TX_D)};
            file.write(rgb, 3); ++pixels;
        }
        tick(top);
    }
    require(pixels == 1280 * 720, "capture lacks a complete active frame");
}

static void negative_byte_cases() {
    const uint16_t words[] = {0, 0x3cc7, 0xa5c7, 0xa500, 0x005a, 0x0000};
    for (unsigned fault = 1; fault <= 5; ++fault) {
        Vbench top;
        top.mask_fault = fault;
        top.ddr_fault = 0;
        top.ddr_last_only = 0;
        top.ddr_pause = 0;
        top.FPGA_CLK1_50 = 0;
        top.peek_slot = 0;
        top.eval();
        bool toggle = false;
        command(top, toggle, 2, 0, 1);
        for (int i = 0; i < 50000 && !top.bench->dut->byte_fail; ++i) tick(top);
        require(top.bench->dut->byte_fail, "mask fault escaped the byte test");
        require(!top.bench->dut->sdram_pass && top.bench->dut->sdram_fail,
                "byte failure did not gate overall SDRAM PASS");
        require(byte_field(top, 53, 26) == 0, "wrong byte failure address");
        require(byte_field(top, 50, 3) == (fault <= 2 ? 3u : 1u), "wrong byte failure step");
        require(byte_field(top, 48, 2) == (fault <= 2 ? 2u : 3u), "wrong retained BE");
        require(byte_field(top, 32, 16) == (fault <= 2 ? 0x3cc7u : 0xa55au), "wrong retained payload");
        require(byte_field(top, 16, 16) == (fault <= 2 ? 0x3c5au : 0xa55au), "wrong expected word");
        require(byte_field(top, 0, 16) == words[fault], "wrong actual failure word");
        require(byte_field(top, 103, 1) == 0, "data failure reported a timeout");
        const auto retained = top.byte_status;
        if (fault == 1) capture(top, "byte-mask-ignored.ppm");
        bool red = false;
        for (int i = 0; i < 2000000 && !red; ++i) {
            tick(top);
            red = top.HDMI_TX_DE && top.HDMI_TX_D == 0xe03028;
        }
        require(red, "HDMI did not show a failing status");
        for (unsigned i = 0; i < 4; ++i)
            require(top.byte_status[i] == retained[i], "byte failure record changed after stopping");
        std::cout << "PASS: byte-mask fault " << fault << " retained BE, payload and actual word\n";
    }
}

static uint32_t ddr_errors(Vbench& top, unsigned port) {
    auto* dut = top.bench->dut;
    return port == 0 ? dut->ddr0_errors : port == 1 ? dut->ddr1_errors : dut->ddr2_errors;
}

// Faults on a scan and on the final beat of a latency window must never
// produce latency digits for that port. The other ports must keep running.
static void negative_ddr_latency_cases() {
    for (unsigned port = 0; port < 3; ++port) {
        for (bool scan_fault : {true, false}) {
            Vbench top;
            top.FPGA_CLK1_50 = 0;
            top.mask_fault = 0;
            top.peek_slot = 0;
            top.ddr_fault = scan_fault ? (1u << port) : 0;
            top.ddr_last_only = scan_fault ? 0 : (1u << port);
            top.ddr_pause = 0;
            top.eval();
            bool toggle = false;
            command(top, toggle, 2, 0, 1);
            for (int i = 0; i < 30000000 && !(ddr_done(top) && top.bench->dut->sdram_pass); ++i)
                tick(top);
            require(ddr_done(top) && top.bench->dut->sdram_pass, "fault test scans did not finish");

            if (!scan_fault) {
                require(ddr_clean(top), "fault test expected clean scans");
                for (int i = 0; i < 3000000 && top.lat_checked[port] < 255u; ++i)
                    tick(top);
                require(top.lat_checked[port] == 255u, "did not reach the final latency read");
                // Only the last beat is corrupt: the compare pipeline must
                // finish before the monitor accepts the final sample.
                top.ddr_fault = 1u << port;
            }
            const unsigned other = (port + 1) % 3;
            for (int i = 0; i < 3000000 &&
                 (!ddr_errors(top, port) || top.lat_checked[other] < 256u || latency_value(top, other, 3) <= 0 ||
                  (!scan_fault && top.lat_checked[port] < 256u)); ++i)
                tick(top);
            require(ddr_errors(top, port) != 0, "injected DDR fault was not counted");
            require(ddr_errors(top, other) == 0, "DDR fault contaminated another port");
            require(top.lat_checked[other] >= 256u && latency_value(top, other, 3) > 0,
                    "healthy DDR port did not publish latency");
            for (int i = 0; i < 1000; ++i) tick(top);
            require(latency_value(top, port, 3) == 0, "failed DDR port published latency");
            if (scan_fault)
                require(top.lat_checked[port] == 0, "failed scan still started latency reads");
            std::cout << "PASS: DDR" << port << (scan_fault ? " scan fault" : " last-beat fault")
                      << " prevents its latency window\n";
        }
    }
}

// Hold the last latency read in the model, request Stop, then let it drain.
// A bad last beat must be discarded even though Stop masks lat_ready. A clean
// final sample retains the completed window and no new read may start.
static void ddr_latency_stop_cases() {
    for (unsigned port = 0; port < 3; ++port) {
        for (bool corrupt : {true, false}) {
            Vbench top;
            top.FPGA_CLK1_50 = 0;
            top.mask_fault = 0;
            top.peek_slot = 0;
            top.ddr_fault = 0;
            top.ddr_last_only = 1u << port;
            top.ddr_pause = 0;
            top.eval();
            bool toggle = false;
            command(top, toggle, 2, 0, 1);
            for (int i = 0; i < 30000000 && !(ddr_done(top) && top.bench->dut->sdram_pass); ++i)
                tick(top);
            require(ddr_done(top) && top.bench->dut->sdram_pass && ddr_clean(top), "stop case scans did not pass");
            for (int i = 0; i < 3000000 && top.lat_checked[port] < 255u; ++i)
                tick(top);
            require(top.lat_checked[port] == 255u, "stop case did not reach final latency read");
            top.ddr_pause = 1u << port;
            top.ddr_fault = corrupt ? (1u << port) : 0;
            for (int i = 0; i < 10000 && !(top.ddr_pending & (1u << port)); ++i)
                tick(top);
            require(top.ddr_pending & (1u << port), "final latency read did not reach model");
            require(command(top, toggle, 3, 0, 0x10) == 0, "stop case gamepad command failed");
            for (int i = 0; i < 100 && !top.core_stopping; ++i) tick(top);
            require(top.core_stopping && (top.ddr_pending & (1u << port)), "stop did not precede read drain");
            top.ddr_pause = 0;
            for (int i = 0; i < 10000 && (top.lat_checked[port] < 256u || top.ddr_pending); ++i)
                tick(top);
            require(top.lat_checked[port] == 256u && !top.ddr_pending, "stopped read did not drain");
            for (int i = 0; i < 1000; ++i) tick(top);
            require((ddr_errors(top, port) != 0) == corrupt, "stop case mismatch accounting failed");
            if (corrupt)
                require(latency_value(top, port, 3) == 0, "stop published a failed latency window");
            else
                require(latency_value(top, port, 3) > 0, "stop discarded a clean completed window");
            for (int i = 0; i < 10000; ++i) tick(top);
            require(top.lat_checked[port] == 256u && !top.ddr_pending, "read restarted after stop");
            std::cout << "PASS: DDR" << port << (corrupt ? " bad" : " clean")
                      << " final latency read drains under stop\n";
        }
    }
}

int main() {
    Vbench top;
    top.FPGA_CLK1_50 = 0;
    top.peek_slot = 0;
    top.mask_fault = 0;
    top.ddr_fault = 0;
    top.ddr_last_only = 0;
    top.ddr_pause = 0;
    top.eval();
    bool toggle = false;
    require(command(top, toggle, 1, 0, 0) == 0x4546, "fes.application magic mismatch");
    require(command(top, toggle, 1, 7, 0) == 0x0103, "video, gamepad and HPS DDR capabilities missing");
    require(command(top, toggle, 2, 0, 1) == 0, "execution release failed");
    bool both = false;
    bool green = false;
    for (int i = 0; i < 30000000 && !green && !top.bench->dut->sdram_fail; ++i) {
        tick(top);
        both = top.bench->dut->sdram_pass && !top.bench->dut->sdram_fail
            && top.bench->dut->sdram_errors == 0 && ddr_done(top) && ddr_clean(top);
        const uint32_t pixel = top.HDMI_TX_D;
        if (both && top.HDMI_TX_DE && ((pixel >> 8) & 0xff) == 0xc0 && ((pixel >> 16) & 0xff) == 0x20)
            green = true;
    }
    if (!both) {
        const uint32_t expected = byte_field(top, 16, 16);
        const uint32_t actual = byte_field(top, 0, 16);
        if (top.bench->dut->byte_fail && !byte_field(top, 103, 1) && actual != expected)
            std::cerr << "RAMTEST_BYTE_PREFLIGHT_READ_MISMATCH addr=" << std::hex
                      << byte_field(top, 53, 26) << " step=" << byte_field(top, 50, 3)
                      << " expected=" << expected << " got=" << actual << std::dec << '\n';
        report(top);
    }
    require(both, "memory scan did not pass");
    require(top.sdram_violations == 0, "the SDRAM chip model saw a timing or protocol violation");
    require(byte_field(top, 95, 8) == 128 && byte_field(top, 79, 16) == 512,
            "byte test did not complete both orders and every readback");
    require(top.byte_coverage == 0xfff, "byte test omitted a bank, row or column");
    require(top.byte_high_rows == 3, "byte test omitted a shared DQM/high row bit");
    require(top.masked_writes == 256 && top.no_writes == 128,
            "byte test did not issue all partial and inhibited writes");
    require(top.refresh_masked_writes != 0, "no byte write followed a refresh");
    require(green, "HDMI did not show a passing status");
    capture(top, "byte-mask-correct.ppm");
    require(!top.ddr_open, "an HPS DDR write burst was left open");
    // Six MB/s readings, one divider in turn: each is four decimal digits.
    for (int i = 0; i < 1000; ++i)
        tick(top);
    const auto& digits = top.bench->dut->ddr_rate_digits;
    for (int slot = 0; slot < 6; ++slot) {
        const uint32_t word = (digits[slot / 2] >> ((slot % 2) * 16)) & 0xffffu;
        require(word != 0, "an HPS DDR pass has no MB/s reading");
        for (int nibble = 0; nibble < 4; ++nibble)
            require(((word >> (nibble * 4)) & 0xfu) <= 9u, "an HPS DDR MB/s reading is not decimal");
    }
    for (uint32_t base : {0x30000000u, 0x38000000u, 0x3c000000u})
        for (uint32_t offset : {0x0u, 0x8u, 0xff8u})
            require_signature(top, base + offset);

    check_latency(top);
    capture(top, "latency.ppm");
    // A button stops the windows and the results stay on screen.
    require(command(top, toggle, 3, 0, 0x10) == 0, "gamepad button was rejected");
    bool halted = false;
    for (int i = 0; i < 20000 && !halted; ++i) {
        tick(top);
        auto* dut = top.bench->dut;
        halted = dut->sdram_stopped && dut->ddr0_stopped && dut->ddr1_stopped && dut->ddr2_stopped;
    }
    require(halted, "button did not stop the latency windows");
    // The byte lane reports STOP at once; a line already started finishes.
    for (int i = 0; i < 2000; ++i)
        tick(top);
    const auto held = top.bench->dut->lat_results;
    const auto held_checked = top.lat_checked;
    for (int i = 0; i < 200000; ++i)
        tick(top);
    for (int word = 0; word < 16; ++word)
        require(top.bench->dut->lat_results[word] == held[word], "latency results changed after a stop");
    for (int target = 0; target < 4; ++target)
        require(top.lat_checked[target] == held_checked[target], "a latency read ran after a stop");

    // Hold execution mid-scan at varied points until a guard has finished a
    // write burst and drained reads issued before a hold. The restarted scan
    // must still pass with every burst complete.
    bool finished = false;
    bool drained = false;
    for (int round = 0; round < 40 && !(finished && drained); ++round) {
        require(command(top, toggle, 2, 0, 0) == 0, "execution hold failed");
        for (int i = 0; i < 8; ++i) {
            tick(top);
            finished = finished || top.ddr_finishing;
            drained = drained || top.ddr_draining_reads;
        }
        require(command(top, toggle, 2, 0, 1) == 0, "execution release failed");
        for (int i = 0; i < 97 + round * 131; ++i)
            tick(top);
    }
    require(finished, "no hold landed inside a write burst");
    require(drained, "no hold landed while reads were in flight");
    bool again = false;
    for (int i = 0; i < 2000000 && !again; ++i) {
        tick(top);
        again = ddr_done(top);
    }
    if (!again || !ddr_clean(top))
        report(top);
    require(again && ddr_clean(top), "HPS DDR scan did not pass after mid-scan holds");
    require(!top.ddr_open, "an HPS DDR write burst was left open after a hold");

    require(command(top, toggle, 3, 0, 0x10) == 0, "gamepad button was rejected");
    bool stopped = false;
    for (int i = 0; i < 64 && !stopped; ++i) {
        tick(top);
        auto* dut = top.bench->dut;
        stopped = dut->sdram_stopped && dut->ddr0_stopped && dut->ddr1_stopped && dut->ddr2_stopped;
    }
    require(stopped, "button did not stop the scan");
    require(top.sdram_violations == 0, "the SDRAM chip model saw a timing or protocol violation");
    std::cout << "PASS: SDRAM and three HPS DDR port scans, signatures, latency windows, holds, status text, button stop\n";
    negative_byte_cases();
    // The runner selects the shipped OSS-100 configuration for the DDR
    // fault matrix. Its HPS path is shared by the other SDRAM configurations.
    if (std::getenv("RAMTEST_DDR_FAULT_CASES")) {
        negative_ddr_latency_cases();
        ddr_latency_stop_cases();
        std::cout << "PASS: twelve DDR latency fault and stop cases\n";
    }
    return 0;
}
