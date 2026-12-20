// SPDX-License-Identifier: MIT
// Joins the Verilated pc386_audio to the Verilated AT core (or machine) in a
// bench: the AT core's sound port, DMA channels 1 & 5, sb_irq/sb_dma and the
// speaker in; the DSP's DRQ1/DRQ5, IRQ and read data out. Other 8-bit DMA
// channels have no device, so their acknowledges complete with FFh.
//
// Each clock: carry() after setting the bench's own AT core inputs, then
// edge() on both models. carry() evaluates the audio block once so that its
// read data, a function of the AT core's registered cycle, reaches the AT
// core in the same clock, as wires would.
#pragma once

#include "Vpc386_audio.h"

#include <cstdint>
#include <vector>

template <class AtCore>
class AudioLink {
public:
    explicit AudioLink(AtCore &at_core) : at(at_core) {}

    Vpc386_audio audio;
    std::vector<int16_t> samples;          // mono downmix at 48 kHz
    std::vector<int16_t> left_samples;     // stereo Left at 48 kHz
    std::vector<int16_t> right_samples;    // stereo Right at 48 kHz
    bool capture = true;
    int16_t cdda_left = 0;
    int16_t cdda_right = 0;
    int16_t midi_left = 0;
    int16_t midi_right = 0;
    uint64_t dacks = 0;                    // channel-1 acknowledges completed
    uint64_t dacks16 = 0;                  // channel-5 acknowledges completed
    uint64_t dsp_resets = 0, dsp_commands = 0, dsp_irqs = 0;

    void carry(uint64_t cycle) {
        audio.reset = at.reset;
        audio.access = at.sound_access;
        audio.write = at.sound_write;
        audio.adlib = at.sound_adlib;
        audio.address = at.sound_address;
        audio.wdata = at.sound_wdata;
        audio.sb_irq = at.sb_irq;
        audio.sb_dma = at.sb_dma;
        audio.cdda_left = uint16_t(cdda_left);
        audio.cdda_right = uint16_t(cdda_right);
        audio.midi_left = uint16_t(midi_left);
        audio.midi_right = uint16_t(midi_right);
        audio.speaker = at.speaker;
        bool channel1 = at.dma_ack_valid && at.dma_ack_channel == 1;
        audio.dack_valid = channel1;
        audio.dack_write = at.dma_ack_write;
        audio.dack_wdata = at.dma_ack_wdata;
        audio.dack16_valid = at.dma_ack16_valid;
        audio.dack16_write = at.dma_ack16_write;
        audio.dack16_wdata = at.dma_ack16_wdata;
        // The 48 kHz frame request: 3 every 6250 clocks of 100 MHz.
        request_phase += 3;
        audio.request = request_phase >= 6250;
        if (audio.request) request_phase -= 6250;
        audio.eval();
        at.sound_rdata = audio.rdata;
        at.dma_drq = audio.drq1 ? 1 : 0;
        at.dma_drq5 = audio.drq5 ? 1 : 0;
        at.device_irq = audio.irq;
        at.dma_ack_done = channel1 ? audio.dack_done : other_pending;
        at.dma_ack_rdata = channel1 ? audio.dack_rdata : 0xff;
        at.dma_ack16_done = audio.dack16_done;
        at.dma_ack16_rdata = audio.dack16_rdata;
        other_pending = at.dma_ack_valid && !channel1 && !other_pending;
        if (channel1 && audio.dack_done) ++dacks;
        if (at.dma_ack16_valid && audio.dack16_done) ++dacks16;
        if (at.sound_access && at.sound_write && !at.sound_adlib) {
            unsigned pair = at.sound_address >> 1;
            if (pair == 3 && (at.sound_wdata & 1)) ++dsp_resets;
            if (pair == 6) ++dsp_commands;
        }
        bool irq = audio.irq != 0;
        if (irq && !irq_before) ++dsp_irqs;
        irq_before = irq;
        (void)cycle;
    }
    void edge() {
        at.clk = 1; audio.clk = 1;
        at.eval(); audio.eval();
        at.clk = 0; audio.clk = 0;
        at.eval(); audio.eval();
        if (capture && audio.sample_valid) {
            samples.push_back(int16_t(audio.sample));
            left_samples.push_back(int16_t(audio.sample_left));
            right_samples.push_back(int16_t(audio.sample_right));
        }
    }

private:
    AtCore &at;
    uint32_t request_phase = 0;
    bool other_pending = false;
    bool irq_before = false;
};
