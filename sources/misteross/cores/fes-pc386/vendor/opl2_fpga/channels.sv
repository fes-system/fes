/*******************************************************************************
#   +html+<pre>
#
#   FILENAME: channels.sv
#   AUTHOR: Greg Taylor     CREATION DATE: 7 Nov 2014
#
#   DESCRIPTION:
#   Accumulates all 18 OPL3 channels (2-op, 4-op, and Bank 0 rhythm) into
#   stereo Left/Right outputs matching Nuked-OPL3's OPL_QUIRK_CHANNELSAMPLEDELAY.
#
#   Copyright (C) 2014 Greg Taylor <gtaylor@sonic.net>
#
#   This file is part of OPL3 FPGA.
#
#   OPL3 FPGA is free software: you can redistribute it and/or modify
#   it under the terms of the GNU Lesser General Public License as published by
#   the Free Software Foundation, either version 3 of the License, or
#   (at your option) any later version.
#
#   OPL3 FPGA is distributed in the hope that it will be useful,
#   but WITHOUT ANY WARRANTY; without even the implied warranty of
#   MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
#   GNU Lesser General Public License for more details.
#
#   You should have received a copy of the GNU Lesser General Public License
#   along with OPL3 FPGA.  If not, see <http://www.gnu.org/licenses/>.
#
#   Original Java Code:
#   Copyright (C) 2008 Robson Cozendey <robson@cozendey.com>
#
#   Original C++ Code:
#   Copyright (C) 2012  Steffen Ohrendorf <steffen.ohrendorf@gmx.de>
#
#   Some code based on forum posts in:
#   http://forums.submarine.org.uk/phpBB/viewforum.php?f=9,
#   Copyright (C) 2010-2013 by carbon14 and opl3
#
#******************************************************************************/
`timescale 1ns / 1ps
`default_nettype none
/* altera message_off 10230 */

module channels
    import opl2_pkg::*;
(
    input wire clk,
    input wire reset,
    input wire clk_dac,
    input var opl2_reg_wr_t opl2_reg_wr,
    input wire sample_clk_en,
    output logic sample_valid,
    output logic signed [DAC_OUTPUT_WIDTH-1:0] sample_left,
    output logic signed [DAC_OUTPUT_WIDTH-1:0] sample_right
);
    localparam CHANNEL_ACCUMULATOR_WIDTH = 20;

    operator_out_t operator_out;
    logic signed [OP_OUT_WIDTH-1:0] operator_mem_out;
    logic signed [SAMPLE_WIDTH-1:0] channel_left = 0;
    logic signed [SAMPLE_WIDTH-1:0] channel_right = 0;
    logic signed [SAMPLE_WIDTH-1:0] prev_right = 0;
    logic channel_valid = 0;
    logic ops_done_pulse;

    logic newm = 0;
    logic [5:0] connection_sel = 0;
    logic ryt = 0;
    logic [NUM_CHANNELS-1:0] cnt_ch = 0;
    logic [NUM_CHANNELS-1:0] cha_ch;
    logic [NUM_CHANNELS-1:0] chb_ch;
    initial begin
        cha_ch = {NUM_CHANNELS{1'b1}};
        chb_ch = {NUM_CHANNELS{1'b1}};
    end

    logic page = 0;

    enum {
        IDLE,
        CH_START,
        LOAD_OP_WAIT,
        ACCUMULATE,
        DONE
    } state, next_state;
    initial state = IDLE;

    struct packed {
        logic pass;                                         // 0 = Left (A), 1 = Right (B)
        logic [CH_NUM_WIDTH-1:0] ch_num;                    // 0..17
        logic [OP_NUM_WIDTH-1:0] base_op;                   // slotz[0] of ch_num
        logic [1:0] op_step;                                // 0..3 operators fetched
        logic signed [15:0] ch_sum;                         // int16_t accm in Nuked-OPL3
        logic signed [CHANNEL_ACCUMULATOR_WIDTH-1:0] acc_l;
        logic signed [CHANNEL_ACCUMULATOR_WIDTH-1:0] acc_r;
    } self, next_self;
    initial self = 0;

    // verilator lint_off UNOPTFLAT
    struct packed {
        logic [OP_NUM_WIDTH-1:0] op_mem_op_num;
        logic op_mem_rd;
        logic latch_channels;
    } signals;
    // verilator lint_on UNOPTFLAT

    logic [CH_NUM_WIDTH-1:0] wr_ch;
    always_comb
        wr_ch = opl2_reg_wr.bank ? ({1'b0, opl2_reg_wr.address[3:0]} + 5'd9) : {1'b0, opl2_reg_wr.address[3:0]};

    always_ff @(posedge clk) begin
        if (reset) begin
            newm <= 0;
            connection_sel <= 0;
            ryt <= 0;
            cnt_ch <= 0;
            cha_ch <= {NUM_CHANNELS{1'b1}};
            chb_ch <= {NUM_CHANNELS{1'b1}};
        end else if (opl2_reg_wr.valid) begin
            if (opl2_reg_wr.bank && opl2_reg_wr.address == 8'h04)
                connection_sel <= opl2_reg_wr.data[5:0];
            if (opl2_reg_wr.bank && opl2_reg_wr.address == 8'h05)
                newm <= opl2_reg_wr.data[0];
            if (!opl2_reg_wr.bank && opl2_reg_wr.address == 8'hBD)
                ryt <= opl2_reg_wr.data[5];
            if (opl2_reg_wr.address >= 8'hC0 && opl2_reg_wr.address <= 8'hC8 && opl2_reg_wr.address[3:0] <= 4'd8) begin
                cnt_ch[wr_ch] <= opl2_reg_wr.data[0];
                cha_ch[wr_ch] <= newm ? opl2_reg_wr.data[4] : 1'b1;
                chb_ch[wr_ch] <= newm ? opl2_reg_wr.data[5] : 1'b1;
            end
        end
    end

    control_operators control_operators (
        .clk,
        .reset,
        .sample_clk_en,
        .opl2_reg_wr,
        .ryt,
        .newm,
        .connection_sel,
        .operator_out,
        .ops_done_pulse
    );

    // Double-buffered operator output memory for OPL_QUIRK_CHANNELSAMPLEDELAY.
    // `page` holds the current sample's operators; `~page` holds the previous.
    always_ff @(posedge clk) begin
        if (reset)
            page <= 0;
        else if (sample_clk_en)
            page <= ~page;
    end

    logic rd_page;
    always_comb
        rd_page = (signals.op_mem_op_num < (self.pass ? 6'd33 : 6'd15)) ? page : ~page;

    mem_single_bank #(
        .DATA_WIDTH(OP_OUT_WIDTH),
        .DEPTH(128),
        .OUTPUT_DELAY(1),
        .DEFAULT_VALUE(0)
    ) operator_out_mem (
        .clk,
        .wea(operator_out.valid),
        .reb(signals.op_mem_rd),
        .addra({page, operator_out.op_num}),
        .addrb({rd_page, signals.op_mem_op_num}),
        .dia(operator_out.op_out),
        .dob(operator_mem_out)
    );

    // Per-channel classification for self.ch_num
    logic [3:0] ch_local;
    logic ch_bank;
    logic ch_is_4op;
    logic ch_is_4op2;
    logic ch_is_drum;
    logic [1:0] ch_alg4;
    logic ch_con;
    logic ch_pan_en;
    always_comb begin
        ch_bank = self.ch_num >= 5'd9;
        ch_local = ch_bank ? 4'(self.ch_num - 5'd9) : self.ch_num[3:0];
        ch_is_4op = (ch_local <= 4'd2) && connection_sel[ch_bank ? (ch_local[2:0] + 3'd3) : ch_local[2:0]];
        ch_is_4op2 = (ch_local >= 4'd3 && ch_local <= 4'd5) &&
                     connection_sel[ch_bank ? ch_local[2:0] : (ch_local[2:0] - 3'd3)];
        ch_is_drum = !ch_bank && ryt && ch_local >= 4'd6 && ch_local <= 4'd8;
        ch_con = cnt_ch[self.ch_num];
        ch_alg4 = ch_is_4op2 ? {cnt_ch[self.ch_num - 5'd3], ch_con} : 2'b00;
        ch_pan_en = self.pass ? chb_ch[self.ch_num] : cha_ch[self.ch_num];
    end

    // Returns which operator (offset from base_op) is needed at each step, and
    // whether that operator is included in the channel's sum (with weight 1 or 2).
    logic [OP_NUM_WIDTH-1:0] step_op;
    logic step_last;
    logic step_weight2;
    always_comb begin
        step_op = self.base_op;
        step_last = 1'b1;
        step_weight2 = 1'b0;
        if (ch_is_drum) begin
            step_weight2 = 1'b1;
            if (ch_local == 4'd6) begin
                // Bass drum: 2 * s1
                step_op = self.base_op + 6'd3;
                step_last = 1'b1;
            end else begin
                // Hi-hat/snare or tom/cymbal: 2 * (s0 + s1)
                step_op = (self.op_step == 2'd0) ? self.base_op : (self.base_op + 6'd3);
                step_last = (self.op_step == 2'd1);
            end
        end else if (ch_is_4op2) begin
            unique case (ch_alg4)
            2'b00: begin
                // b.s1
                step_op = self.base_op + 6'd3;
                step_last = 1'b1;
            end
            2'b01: begin
                // a.s1 + b.s1
                step_op = (self.op_step == 2'd0) ? (self.base_op - 6'd3) : (self.base_op + 6'd3);
                step_last = (self.op_step == 2'd1);
            end
            2'b10: begin
                // a.s0 + b.s1
                step_op = (self.op_step == 2'd0) ? (self.base_op - 6'd6) : (self.base_op + 6'd3);
                step_last = (self.op_step == 2'd1);
            end
            2'b11: begin
                // a.s0 + b.s0 + b.s1
                if (self.op_step == 2'd0) begin
                    step_op = self.base_op - 6'd6;
                    step_last = 1'b0;
                end else if (self.op_step == 2'd1) begin
                    step_op = self.base_op;
                    step_last = 1'b0;
                end else begin
                    step_op = self.base_op + 6'd3;
                    step_last = 1'b1;
                end
            end
            endcase
        end else begin
            // 2-op: con=0 -> s1; con=1 -> s0 + s1
            if (ch_con) begin
                step_op = (self.op_step == 2'd0) ? self.base_op : (self.base_op + 6'd3);
                step_last = (self.op_step == 2'd1);
            end else begin
                step_op = self.base_op + 6'd3;
                step_last = 1'b1;
            end
        end
    end

    function automatic [OP_NUM_WIDTH-1:0] next_base_op(input [CH_NUM_WIDTH-1:0] ch, input [OP_NUM_WIDTH-1:0] cur);
        begin
            unique case (ch)
            5'd2:  next_base_op = 6'd6;
            5'd5:  next_base_op = 6'd12;
            5'd8:  next_base_op = 6'd18;
            5'd11: next_base_op = 6'd24;
            5'd14: next_base_op = 6'd30;
            default: next_base_op = cur + 6'd1;
            endcase
        end
    endfunction

    function automatic signed [SAMPLE_WIDTH-1:0] clamp16(input signed [CHANNEL_ACCUMULATOR_WIDTH-1:0] v);
        begin
            if (v > 20'sd32767)
                clamp16 = 16'sd32767;
            else if (v < -20'sd32768)
                clamp16 = -16'sd32768;
            else
                clamp16 = v[15:0];
        end
    endfunction

    always_ff @(posedge clk) begin
        if (reset) begin
            state <= IDLE;
            self <= 0;
        end else if (sample_clk_en) begin
            state <= IDLE;
            self <= 0;
        end else begin
            state <= next_state;
            self <= next_self;
        end
    end

    logic signed [15:0] op_term;
    logic signed [15:0] ch_sum_next;

    always_comb begin
        next_state = state;
        next_self = self;
        signals = 0;
        op_term = step_weight2 ? ($signed({{3{operator_mem_out[OP_OUT_WIDTH-1]}}, operator_mem_out}) <<< 1)
                               : $signed({{3{operator_mem_out[OP_OUT_WIDTH-1]}}, operator_mem_out});
        ch_sum_next = self.ch_sum + op_term;

        unique case (state)
        IDLE: begin
            if (ops_done_pulse) begin
                next_state = CH_START;
                next_self = 0;
            end
        end
        CH_START: begin
            if (ch_is_4op || !ch_pan_en) begin
                // Skip first half of a 4-op pair and channels muted on this side.
                next_self.op_step = 2'd0;
                next_self.ch_sum = 16'sd0;
                if (self.ch_num == NUM_CHANNELS - 1) begin
                    if (!self.pass) begin
                        next_self.pass = 1'b1;
                        next_self.ch_num = 5'd0;
                        next_self.base_op = 6'd0;
                        next_state = CH_START;
                    end else begin
                        next_state = DONE;
                    end
                end else begin
                    next_self.ch_num = self.ch_num + 5'd1;
                    next_self.base_op = next_base_op(self.ch_num, self.base_op);
                    next_state = CH_START;
                end
            end else begin
                signals.op_mem_op_num = step_op;
                signals.op_mem_rd = 1'b1;
                next_state = ACCUMULATE;
            end
        end
        LOAD_OP_WAIT: begin
            signals.op_mem_op_num = step_op;
            signals.op_mem_rd = 1'b1;
            next_state = ACCUMULATE;
        end
        ACCUMULATE: begin
            if (step_last) begin
                if (!self.pass)
                    next_self.acc_l = self.acc_l + {{4{ch_sum_next[15]}}, ch_sum_next};
                else
                    next_self.acc_r = self.acc_r + {{4{ch_sum_next[15]}}, ch_sum_next};
                next_self.ch_sum = 16'sd0;
                next_self.op_step = 2'd0;
                if (self.ch_num == NUM_CHANNELS - 1) begin
                    if (!self.pass) begin
                        next_self.pass = 1'b1;
                        next_self.ch_num = 5'd0;
                        next_self.base_op = 6'd0;
                        next_state = CH_START;
                    end else begin
                        next_state = DONE;
                    end
                end else begin
                    next_self.ch_num = self.ch_num + 5'd1;
                    next_self.base_op = next_base_op(self.ch_num, self.base_op);
                    next_state = CH_START;
                end
            end else begin
                next_self.ch_sum = ch_sum_next;
                next_self.op_step = self.op_step + 2'd1;
                next_state = LOAD_OP_WAIT;
            end
        end
        DONE: begin
            next_state = IDLE;
            next_self = 0;
            signals.latch_channels = 1'b1;
        end
        endcase
    end

    always_ff @(posedge clk)
        channel_valid <= signals.latch_channels;

    // Nuked-OPL3 emits (left[n], right[n-1]) per sample call (OPL3_Generate4Ch).
    always_ff @(posedge clk) begin
        if (reset) begin
            channel_left <= 0;
            channel_right <= 0;
            prev_right <= 0;
        end else if (signals.latch_channels) begin
            channel_left <= clamp16(self.acc_l);
            channel_right <= prev_right;
            prev_right <= clamp16(self.acc_r);
        end
    end

    dac_prep dac_prep (
        .clk,
        .clk_dac,
        .channel_valid,
        .channel_left,
        .channel_right,
        .sample_valid,
        .sample_left,
        .sample_right
    );
endmodule
`default_nettype wire
