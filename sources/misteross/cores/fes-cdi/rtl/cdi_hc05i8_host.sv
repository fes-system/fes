// SPDX-License-Identifier: GPL-3.0-or-later
// The MC68HC05i8's M68000 interface module, as the host sees it: four
// channels, each a four-byte FIFO in each direction, with their status,
// interrupt status, interrupt mask and mode registers. Motorola MC68HC05i8
// advance information, section 10. The microcontroller's side is the
// `mcu_*` ports; its program is not here.
//
// Registers by RS4-RS1, table 10-2. On a CD-i board they are the odd byte
// addresses h01-h1F.
//   0-3   data write, to the microcontroller, one per channel
//   4-7   data read, from the microcontroller
//   8-11  status: ROR RRDY RFULL REMTY TOR TRDY TFULL TEMTY
//   12    ISRH interrupt status   13 IMRH interrupt mask   14 MRH mode
//
// Channel n here is the one whose registers are n, 4 + n and 8 + n.
//
// The document and the CDI 490's system ROM disagree on one thing. Table
// 10-2 and figure 10-3 letter the interrupt bits RA TA RB TB RC TC RD TD
// from bit 7 and the data registers A to D from RS 0. The ROM's handlers
// read data register 7 when bit 7 is set, 6 on bit 5, 5 on bit 3 and 4 on
// bit 1. The ROM is followed: channel n's receive bit is bit 2n + 1 and its
// transmit bit is bit 2n, in ISRH and IMRH.
//
// The document leaves these open; the choices are marked CHOICE below.
//   - MRH's enable for channel n is bit n, by the same pairing. The ROM
//     sets all four at once.
//   - A disabled channel takes no data and gives none; its data register
//     reads ones and its FIFOs keep what they hold.
//   - FCLR holds every FIFO and overrun flag clear while it is set.
//   - Figure 10-2 has each side's status read clear that side's transmit
//     overrun, and the text has the microcontroller clear both. The figure
//     is followed: the host reading a status register clears its TOR.
//   - A read of an empty FIFO returns the byte last read and changes
//     nothing; the document calls the data undefined.
//   - A byte sent to a full FIFO is lost.
module cdi_hc05i8_host (
    input  logic        clk,
    input  logic        reset,

    input  logic        cs,
    input  logic        we,
    input  logic [3:0]  rs,
    input  logic [7:0]  wdata,
    output logic        ack,
    output logic [7:0]  rdata,
    output logic        irq,               // IRQ68K, as a level

    // The microcontroller's side, by channel.
    input  logic [3:0]  mcu_send,          // put mcu_wdata in the FIFO to the host
    input  logic [7:0]  mcu_wdata [4],
    output logic [3:0]  mcu_full,          // TFULL as the microcontroller sees it
    output logic [3:0]  mcu_sent,          // TEMTY: the host has read everything
    output logic [3:0]  mcu_ready,         // RRDY: a byte from the host is waiting
    output logic [7:0]  mcu_rdata [4],
    input  logic [3:0]  mcu_take,          // remove that byte
    input  logic [3:0]  mcu_status_read,   // it read its status register: clears its TOR
    input  logic        mcu_imod,
    input  logic [3:0]  mcu_mask,          // its receive masks, RMx in IMR05
    output logic [3:0]  mcu_host_mask,     // the host's, TMx in IMR05: sending on the channel interrupts the host
    output logic        mcu_cleared        // FCLR is set: the FIFOs are held empty
);
    // FIFOs: `down` is host to microcontroller, `up` the other way.
    logic [7:0] down [4][4], up [4][4];
    logic [1:0] down_rd [4], down_wr [4], up_rd [4], up_wr [4];
    logic [2:0] down_n [4], up_n [4];
    logic [3:0] host_tor, host_ror;
    logic [7:0] last [4];
    logic       imod, fclr;
    logic [3:0] enable, mask;

    logic [7:0] status [4];
    logic [7:0] isr, imr;
    always_comb for (int n = 0; n < 4; ++n) begin
        status[n] = {host_ror[n], up_n[n] != 3'd0, up_n[n] == 3'd4, up_n[n] == 3'd0,
                     host_tor[n], down_n[n] != 3'd0, down_n[n] == 3'd4, down_n[n] == 3'd0};
        isr[2 * n + 1] = imod ? up_n[n] != 3'd0 : up_n[n] == 3'd4;
        isr[2 * n] = mcu_imod ? down_n[n] != 3'd0 : down_n[n] == 3'd4;
        imr[2 * n + 1] = mask[n];
        imr[2 * n] = mcu_mask[n];
        mcu_full[n] = up_n[n] == 3'd4;
        mcu_sent[n] = up_n[n] == 3'd0;
        mcu_ready[n] = down_n[n] != 3'd0;
        mcu_rdata[n] = down[n][down_rd[n]];
    end
    assign mcu_host_mask = mask;
    assign mcu_cleared = fclr;
    assign irq = |{isr[7] && mask[3], isr[5] && mask[2], isr[3] && mask[1], isr[1] && mask[0]};

    wire [1:0] ch = rs[1:0];
    wire       go = cs && !ack;
    always_ff @(posedge clk) begin
        ack <= go;
        if (go && !we) case (rs[3:2])
            2'd0: rdata <= 8'hff;
            2'd1: rdata <= !enable[ch] ? 8'hff : up_n[ch] != 3'd0 ? up[ch][up_rd[ch]] : last[ch];
            2'd2: rdata <= status[ch];
            2'd3: rdata <= ch == 2'd0 ? isr : ch == 2'd1 ? imr : ch == 2'd2 ? {imod, fclr, 2'b00, enable} : 8'hff;
        endcase

        for (int n = 0; n < 4; ++n) begin
            logic host_put, host_get;
            host_put = go && we && rs == 4'(n) && enable[n];
            host_get = go && !we && rs == 4'(4 + n) && enable[n];
            // Host to microcontroller.
            if (host_put) begin
                if (down_n[n] == 3'd4) host_tor[n] <= 1'b1;
                else begin
                    down[n][down_wr[n]] <= wdata;
                    down_wr[n] <= down_wr[n] + 2'd1;
                end
            end
            if (mcu_take[n] && down_n[n] != 3'd0) down_rd[n] <= down_rd[n] + 2'd1;
            down_n[n] <= down_n[n] + 3'(host_put && down_n[n] != 3'd4) - 3'(mcu_take[n] && down_n[n] != 3'd0);
            // Microcontroller to host.
            if (mcu_send[n]) begin
                if (up_n[n] == 3'd4) host_ror[n] <= 1'b1;
                else begin
                    up[n][up_wr[n]] <= mcu_wdata[n];
                    up_wr[n] <= up_wr[n] + 2'd1;
                end
            end
            if (host_get && up_n[n] != 3'd0) begin
                up_rd[n] <= up_rd[n] + 2'd1;
                last[n] <= up[n][up_rd[n]];
            end
            up_n[n] <= up_n[n] + 3'(mcu_send[n] && up_n[n] != 3'd4) - 3'(host_get && up_n[n] != 3'd0);
            // CHOICE: each side's status read clears its own transmit overrun.
            if (go && !we && rs == 4'(8 + n)) host_tor[n] <= 1'b0;
            if (mcu_status_read[n]) host_ror[n] <= 1'b0;
            if (reset || fclr) begin
                down_rd[n] <= 2'd0;
                down_wr[n] <= 2'd0;
                down_n[n] <= 3'd0;
                up_rd[n] <= 2'd0;
                up_wr[n] <= 2'd0;
                up_n[n] <= 3'd0;
                host_tor[n] <= 1'b0;
                host_ror[n] <= 1'b0;
            end
        end

        if (go && we && rs == 4'd13) mask <= {wdata[7], wdata[5], wdata[3], wdata[1]};
        if (go && we && rs == 4'd14) {imod, fclr, enable} <= {wdata[7:6], wdata[3:0]};
        if (reset) begin
            {imod, fclr} <= 2'b00;
            enable <= 4'd0;
            mask <= 4'd0;
        end
    end
endmodule
