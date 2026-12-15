// SPDX-License-Identifier: GPL-3.0-or-later
// The MCD221 CD interface and audio processor (CIAP), as far as it is
// written: the path of a sector from the drive to the host. See
// ../README.md for where each fact comes from; in short, Motorola's
// technical summary gives the register and buffer addresses and nothing of
// their bits, Philips' CDI 470 service manual gives the identification
// register, and the rest is how the CDI 490's system ROM uses the chip,
// read twice: by this project, and in the notes of the cdichips repository.
//
// A frame from the drive is 2340 main channel bytes (a sector without its
// sync) and 10 subcode Q bytes, or the Q bytes alone. While decoding is on,
// each frame goes into the buffers of one of the two sets in turn:
//   h1200 data 0   h1B24 Q 0      h1BC2 data 1   h24E6 Q 1
// and the chip then sets that set's flags in BMAN and bits in ISR.
//   h2584 IER   an ISR bit set here requests the interrupt
//   h2586 ISR   bit 0 a sector is in a data buffer, bit 2 Q bytes are in a
//               Q buffer; reading it clears it
//   h2594 BMAN  bit 2/3 data buffer 0/1 holds a sector, bit 4/5 Q buffer 0/1
//   h2596 CCR   h0100 stops decoding; a word with bit 2 or bit 4 starts it
//   h25A6 APCR  a word with bit 5 asks the audio processor for its
//               interrupt: ISR bit 3 and ASTAT bit 7 are set at once
//   h25AA ASTAT h0400, and bit 7 once the audio processor has interrupted
//   h25C2 DMACTL bit 14 starts a DMA transfer (REQ), bit 13 is its
//               direction (set: chip to memory), bits 12-0 the word it
//               starts at; the word steps with each operand and DONE ends it
//   h25C4       identification register: hCD02, CIAP 1.5
// Every other address holds what is written to it, the microcode the host
// downloads included, and does nothing.
//
// Not written: the audio processor beyond that answer (ADPCM, CD-DA,
// mixing: there is no sound), file and channel selection, the error flags of a sector or of
// Q, the R-W subcode, the self test, the vector the chip can give.
//
// CHOICE, where the ROM's use does not settle it:
//   - A written one clears a BMAN flag of bits 7-2. The ROM writes both
//     flags of a pair after it has used a buffer. The cdichips notes say a
//     written one toggles the bit.
//   - The sets are filled in turn whether or not the host has taken the
//     last, starting with set 0 after reset.
//   - CCR's words are known only by when the ROM writes them: h0100 at the
//     end of every operation, and h00C4, h0094, h0044 or h0010 where one
//     starts. Decoding turns on with the frame after the write.
//   - The ROM writes APCR h00A0 for an interrupt now and h0020 for one when
//     playing is done, and then waits for ISR bit 3 with ASTAT bit 7. With
//     nothing ever playing, both are answered at once. ASTAT's bit 7 is not
//     cleared again, and its h0400 is the reset value the cdichips notes
//     give; the ROM is not seen to need either.
//   - The registers repeat every 16 KB: the chip has address pins A13-A1.
module cdi_mcd221 (
    input  logic        clk,
    input  logic        reset,

    input  logic        cs,
    input  logic        we,
    input  logic [13:1] addr,
    input  logic [15:0] wdata,
    output logic        ack,
    output logic [15:0] rdata,
    output logic        irq,

    // The 68070's DMA channel: a single-address cycle with `dma_ack` up.
    output logic        dma_req,
    input  logic        dma_ack,
    input  logic        dma_dtc,           // the cycle ending now moved its operand
    input  logic        dma_done,          // and it is the last
    output logic [15:0] dma_wdata,         // chip to memory
    input  logic [15:0] dma_rdata,         // memory to chip

    // A frame from the drive: its main channel bytes, then its Q bytes,
    // then `rx_end` for a clock.
    input  logic        rx_valid,
    input  logic        rx_q,
    input  logic [7:0]  rx_data,
    input  logic        rx_end
);
    localparam logic [12:0] IER = 13'h12c2, ISR = 13'h12c3, BMAN = 13'h12ca, CCR = 13'h12cb, APCR = 13'h12d3,
                            ASTAT = 13'h12d5, DMACTL = 13'h12e1, IDR = 13'h12e2;

    logic [15:0] ram [8192];
    logic [15:0] ier, isr;
    logic [7:0]  bman;
    logic        decoding, taking, set, between, audio_int;
    logic [11:0] main_n;
    logic [3:0]  q_n;
    logic [7:0]  high;
    logic        dma_out;
    logic [12:0] dma_at;

    assign irq = |(isr & ier);
    wire [12:0] data_base = set ? 13'h0de1 : 13'h0900;
    wire [12:0] q_base = set ? 13'h1273 : 13'h0d92;
    wire        mine = cs && !ack;
    wire        rx_word = rx_valid && (taking || (!between && decoding)) && (rx_q ? q_n[0] : main_n[0]);
    wire        dma_step = dma_req && dma_ack && dma_dtc;
    wire [12:0] dma_next = dma_at + 13'(dma_step);

    always_ff @(posedge clk) begin
        ack <= 1'b0;
        dma_wdata <= ram[dma_next];
        dma_at <= dma_next;
        if (dma_step && dma_done) dma_req <= 1'b0;

        // One write a clock: the drive's first, then the DMA's, then the host's.
        if (rx_word) ram[rx_q ? q_base + 13'(q_n[3:1]) : data_base + 13'(main_n[11:1])] <= {high, rx_data};
        else if (dma_step && !dma_out) ram[dma_at] <= dma_rdata;
        else if (mine && we) ram[addr] <= wdata;

        if (mine && !(we && (rx_word || (dma_step && !dma_out)))) begin
            ack <= 1'b1;
            unique case (addr)
                ISR: rdata <= isr;
                BMAN: rdata <= {8'd0, bman};
                IDR: rdata <= 16'hcd02;
                ASTAT: rdata <= {8'h04, audio_int, 7'd0};
                default: rdata <= ram[addr];
            endcase
            if (!we && addr == ISR) isr <= 16'd0;
            if (we) unique case (addr)
                IER: ier <= wdata;
                BMAN: bman <= {bman[7:2] & ~wdata[7:2], bman[1:0] | wdata[1:0]};
                CCR: if (wdata[8]) decoding <= 1'b0;
                     else if (wdata[2] || wdata[4]) decoding <= 1'b1;
                APCR: if (wdata[5]) begin
                    isr[3] <= 1'b1;
                    audio_int <= 1'b1;
                end
                DMACTL: begin
                    dma_req <= wdata[14];
                    dma_out <= wdata[13];
                    dma_at <= wdata[12:0];
                end
                default: ;
            endcase
        end

        if (rx_valid) begin
            between <= 1'b1;
            if (!between) taking <= decoding;
            high <= rx_data;
            if (rx_q) q_n <= q_n + 4'd1;
            else main_n <= main_n + 12'd1;
        end
        if (rx_end) begin
            if (taking) begin
                if (main_n != 12'd0) begin
                    bman[set ? 3 : 2] <= 1'b1;
                    isr[0] <= 1'b1;
                end
                if (q_n != 4'd0) begin
                    bman[set ? 5 : 4] <= 1'b1;
                    isr[2] <= 1'b1;
                end
                set <= !set;
            end
            between <= 1'b0;
            taking <= 1'b0;
            main_n <= 12'd0;
            q_n <= 4'd0;
        end

        if (reset) begin
            ack <= 1'b0;
            ier <= 16'd0;
            isr <= 16'd0;
            bman <= 8'd0;
            decoding <= 1'b0;
            audio_int <= 1'b0;
            taking <= 1'b0;
            between <= 1'b0;
            set <= 1'b0;
            main_n <= 12'd0;
            q_n <= 4'd0;
            dma_req <= 1'b0;
            dma_out <= 1'b0;
            dma_at <= 13'd0;
        end
    end
endmodule
