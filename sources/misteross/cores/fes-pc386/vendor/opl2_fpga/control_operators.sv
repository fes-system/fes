/*******************************************************************************
#   +html+<pre>
#
#   FILENAME: control_operators.sv
#   AUTHOR: Greg Taylor     CREATION DATE: 17 Nov 2014
#
#   DESCRIPTION:
#   Implement the state-machine for time-sharing operator resources across
#   all 36 OPL3 operator slots (two banks of 18).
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
/* altera message_off 10958 */

module control_operators
    import opl2_pkg::*;
(
    input wire clk,
    input wire reset,
    input wire sample_clk_en,
    input var opl2_reg_wr_t opl2_reg_wr,
    input wire ryt,
    input wire newm,
    input wire [5:0] connection_sel,
    output operator_out_t operator_out,
    output logic ops_done_pulse = 0
);
    localparam PIPELINE_DELAY = 6;
    localparam MODULATION_DELAY = 1; // output of operator k must be ready by cycle 2 of operator k+3
    localparam NUM_OPERATOR_UPDATE_STATES = NUM_OPERATORS + 1; // 36 operators + idle state
    logic [$clog2(MODULATION_DELAY)-1:0] delay_counter = 0;

    logic [$clog2(NUM_OPERATOR_UPDATE_STATES)-1:0] state = 0;
    logic [$clog2(NUM_OPERATOR_UPDATE_STATES)-1:0] next_state;

    logic [OP_NUM_WIDTH-1:0] op_num;
    logic op_bank;
    logic [4:0] op_local;
    logic [3:0] ch_local;
    logic [CH_NUM_WIDTH-1:0] op_ch;
    logic op_is_4op2;
    logic [3:0] fnum_rd_ch_local;

    logic op_bank_p1 = 0;
    logic [4:0] op_local_p1 = 0;
    logic op_is_4op2_p1 = 0;
    logic [1:0] alg4_p1 = 0;

    logic use_feedback_p1 = 0;
    logic signed [OP_OUT_WIDTH-1:0] modulation_p1;
    logic signed [OP_OUT_WIDTH-1:0] out_p6;
    logic signed [OP_OUT_WIDTH-1:0] modulation_out_p1;

    logic op_sample_clk_en;
    logic [PIPELINE_DELAY:1] op_sample_clk_en_p;
    logic [PIPELINE_DELAY:1] [OP_NUM_WIDTH-1:0] op_num_p;
    logic ryt_p1 = 0;

    logic am;  // amplitude modulation (tremolo on/off)
    logic vib; // vibrato on/off
    logic egt; // envelope type (select sustain/decay)
    logic ksr; // key scale rate
    logic [REG_MULT_WIDTH-1:0] mult; // frequency data multiplier
    logic [REG_KSL_WIDTH-1:0] ksl;   // key scale level
    logic [REG_TL_WIDTH-1:0] tl;     // total level (modulation, volume setting)
    logic [REG_ENV_WIDTH-1:0] ar;    // attack rate
    logic [REG_ENV_WIDTH-1:0] dr;    // decay rate
    logic [REG_ENV_WIDTH-1:0] sl;    // sustain level
    logic [REG_ENV_WIDTH-1:0] rr;    // release rate
    logic [REG_WS_WIDTH-1:0] ws;     // waveform select
    logic [4:0] local_mem_rd_addr;
    logic [5:0] operator_mem_rd_address;

    logic [REG_FNUM_WIDTH-1:0] fnum;   // f-number (scale data within the octave)
    logic [REG_BLOCK_WIDTH-1:0] block; // octave data
    logic kon;                         // key-on (sound generation on/off)
    logic [REG_FB_WIDTH-1:0] fb_p1;    // feedback (modulation for slot 1 FM feedback)
    logic cnt_p1;                      // operator connection
    logic [4:0] fnum_rd_addr;
    logic [4:0] fb_rd_addr;

    logic [CH_NUM_WIDTH-1:0] wr_ch;
    logic wr_ch_valid;
    logic wr_is_4op;
    logic wr_is_4op2;

    logic nts = 0; // keyboard split selection
    // NTS as it was at each channel's last f-number write (or 4-op mode switch),
    // which is when Nuked-OPL3 derives the channel's key scale value.
    logic [NUM_CHANNELS-1:0] nts_channel = 0;
    logic [NUM_CHANNELS-1:0] kon_ch = 0;
    logic [NUM_CHANNELS-1:0] cnt_ch = 0;
    logic nts_op;
    logic dvb = 0; // vibrato depth
    logic dam = 0; // depth of tremolo
    logic bd = 0;  // bass drum key-on
    logic sd = 0;  // snare drum key-on
    logic tom = 0; // tom-tom key-on
    logic tc = 0;  // top-cymbal key-on
    logic hh = 0;  // hi-hat key-on

    always_comb begin
        wr_ch_valid = opl2_reg_wr.address[3:0] <= 4'd8;
        wr_ch = opl2_reg_wr.bank ? ({1'b0, opl2_reg_wr.address[3:0]} + 5'd9) : {1'b0, opl2_reg_wr.address[3:0]};
        wr_is_4op = (opl2_reg_wr.address[3:0] <= 4'd2) &&
                    connection_sel[opl2_reg_wr.bank ? (opl2_reg_wr.address[2:0] + 3'd3) : opl2_reg_wr.address[2:0]];
        wr_is_4op2 = (opl2_reg_wr.address[3:0] >= 4'd3 && opl2_reg_wr.address[3:0] <= 4'd5) &&
                     connection_sel[opl2_reg_wr.bank ? opl2_reg_wr.address[2:0] : (opl2_reg_wr.address[2:0] - 3'd3)];
    end

    always_ff @(posedge clk) begin
        if (reset) begin
            nts <= 0;
            nts_channel <= 0;
            kon_ch <= 0;
            cnt_ch <= 0;
            dam <= 0;
            dvb <= 0;
            bd <= 0;
            sd <= 0;
            tom <= 0;
            tc <= 0;
            hh <= 0;
        end else if (opl2_reg_wr.valid) begin
            if (!opl2_reg_wr.bank && opl2_reg_wr.address == 8'h08)
                nts <= opl2_reg_wr.data[6];

            if (opl2_reg_wr.bank && opl2_reg_wr.address == 8'h04) begin
                nts_channel[3]  <= nts;
                nts_channel[4]  <= nts;
                nts_channel[5]  <= nts;
                nts_channel[12] <= nts;
                nts_channel[13] <= nts;
                nts_channel[14] <= nts;
            end

            if (wr_ch_valid && (opl2_reg_wr.address & 8'hEF) >= 8'hA0 && (opl2_reg_wr.address & 8'hEF) <= 8'hA8) begin
                if (!wr_is_4op2) begin
                    nts_channel[wr_ch] <= nts;
                    if (wr_is_4op)
                        nts_channel[wr_ch + 5'd3] <= nts;
                end
            end

            if (wr_ch_valid && opl2_reg_wr.address >= 8'hB0 && opl2_reg_wr.address <= 8'hB8) begin
                if (wr_is_4op) begin
                    kon_ch[wr_ch] <= opl2_reg_wr.data[5];
                    kon_ch[wr_ch + 5'd3] <= opl2_reg_wr.data[5];
                end else if (!wr_is_4op2) begin
                    kon_ch[wr_ch] <= opl2_reg_wr.data[5];
                end
            end

            if (wr_ch_valid && opl2_reg_wr.address >= 8'hC0 && opl2_reg_wr.address <= 8'hC8)
                cnt_ch[wr_ch] <= opl2_reg_wr.data[0];

            if (!opl2_reg_wr.bank && opl2_reg_wr.address == 8'hBD) begin
                dam <= opl2_reg_wr.data[7];
                dvb <= opl2_reg_wr.data[6];
                bd  <= opl2_reg_wr.data[4];
                sd  <= opl2_reg_wr.data[3];
                tom <= opl2_reg_wr.data[2];
                tc  <= opl2_reg_wr.data[1];
                hh  <= opl2_reg_wr.data[0];
            end
        end
    end

    always_comb begin
        op_bank = op_num >= 6'd18;
        op_local = op_bank ? 5'(op_num - 6'd18) : op_num[4:0];
        if (op_local < 5'd6)
            local_mem_rd_addr = op_local;
        else if (op_local < 5'd12)
            local_mem_rd_addr = op_local + 5'd2;
        else
            local_mem_rd_addr = op_local + 5'd4;
        operator_mem_rd_address = {op_bank, local_mem_rd_addr};
    end

    mem_single_bank #(
        .DATA_WIDTH(REG_FILE_DATA_WIDTH),
        .DEPTH(64),
        .OUTPUT_DELAY(0),
        .DEFAULT_VALUE(0),
        .RAMSTYLE_MLAB(1)
    ) am_vib_egt_ksr_mult_mem (
        .clk,
        .wea(opl2_reg_wr.valid && opl2_reg_wr.address >= 8'h20 && opl2_reg_wr.address <= 8'h35),
        .reb(op_sample_clk_en),
        .addra({opl2_reg_wr.bank, opl2_reg_wr.address[4:0]}),
        .addrb(operator_mem_rd_address),
        .dia(opl2_reg_wr.data),
        .dob({am, vib, egt, ksr, mult})
    );

    mem_single_bank #(
        .DATA_WIDTH(REG_FILE_DATA_WIDTH),
        .DEPTH(64),
        .OUTPUT_DELAY(0),
        .DEFAULT_VALUE(0)
    ) ksl_tl_mem (
        .clk,
        .wea(opl2_reg_wr.valid && opl2_reg_wr.address >= 8'h40 && opl2_reg_wr.address <= 8'h55),
        .reb(op_sample_clk_en),
        .addra({opl2_reg_wr.bank, opl2_reg_wr.address[4:0]}),
        .addrb(operator_mem_rd_address),
        .dia(opl2_reg_wr.data),
        .dob({ksl, tl})
    );

    mem_single_bank #(
        .DATA_WIDTH(REG_FILE_DATA_WIDTH),
        .DEPTH(64),
        .OUTPUT_DELAY(0),
        .DEFAULT_VALUE(0),
        .RAMSTYLE_MLAB(1)
    ) ar_dr_mem (
        .clk,
        .wea(opl2_reg_wr.valid && opl2_reg_wr.address >= 8'h60 && opl2_reg_wr.address <= 8'h75),
        .reb(op_sample_clk_en),
        .addra({opl2_reg_wr.bank, opl2_reg_wr.address[4:0]}),
        .addrb(operator_mem_rd_address),
        .dia(opl2_reg_wr.data),
        .dob({ar, dr})
    );

    mem_single_bank #(
        .DATA_WIDTH(REG_FILE_DATA_WIDTH),
        .DEPTH(64),
        .OUTPUT_DELAY(0),
        .DEFAULT_VALUE(0),
        .RAMSTYLE_MLAB(1)
    ) sl_rr_mem (
        .clk,
        .wea(opl2_reg_wr.valid && opl2_reg_wr.address >= 8'h80 && opl2_reg_wr.address <= 8'h95),
        .reb(op_sample_clk_en),
        .addra({opl2_reg_wr.bank, opl2_reg_wr.address[4:0]}),
        .addrb(operator_mem_rd_address),
        .dia(opl2_reg_wr.data),
        .dob({sl, rr})
    );

    mem_single_bank #(
        .DATA_WIDTH(REG_WS_WIDTH),
        .DEPTH(64),
        .OUTPUT_DELAY(0),
        .DEFAULT_VALUE(0)
    ) ws_mem (
        .clk,
        .wea(opl2_reg_wr.valid && opl2_reg_wr.address >= 8'hE0 && opl2_reg_wr.address <= 8'hF5),
        .reb(op_sample_clk_en),
        .addra({opl2_reg_wr.bank, opl2_reg_wr.address[4:0]}),
        .addrb(operator_mem_rd_address),
        .dia({newm ? opl2_reg_wr.data[2] : 1'b0, opl2_reg_wr.data[1:0]}),
        .dob(ws)
    );

    always_comb begin
        unique case (op_local)
        5'd0, 5'd3:   ch_local = 4'd0;
        5'd1, 5'd4:   ch_local = 4'd1;
        5'd2, 5'd5:   ch_local = 4'd2;
        5'd6, 5'd9:   ch_local = 4'd3;
        5'd7, 5'd10:  ch_local = 4'd4;
        5'd8, 5'd11:  ch_local = 4'd5;
        5'd12, 5'd15: ch_local = 4'd6;
        5'd13, 5'd16: ch_local = 4'd7;
        5'd14, 5'd17: ch_local = 4'd8;
        default:      ch_local = 4'd0;
        endcase
        op_ch = op_bank ? ({1'b0, ch_local} + 5'd9) : {1'b0, ch_local};
        op_is_4op2 = (ch_local >= 4'd3 && ch_local <= 4'd5) &&
                     connection_sel[op_bank ? ch_local[2:0] : (ch_local[2:0] - 3'd3)];
        fnum_rd_ch_local = op_is_4op2 ? (ch_local - 4'd3) : ch_local;
        fnum_rd_addr = {op_bank, fnum_rd_ch_local};
        fb_rd_addr = {op_bank, ch_local};
        nts_op = nts_channel[op_ch];
        kon = kon_ch[op_ch];
    end

    mem_single_bank #(
        .DATA_WIDTH(REG_FILE_DATA_WIDTH),
        .DEPTH(32),
        .OUTPUT_DELAY(0),
        .DEFAULT_VALUE(0),
        .RAMSTYLE_MLAB(1)
    ) fnum_low_mem (
        .clk,
        .wea(opl2_reg_wr.valid && opl2_reg_wr.address >= 8'hA0 && opl2_reg_wr.address <= 8'hA8),
        .reb(op_sample_clk_en),
        .addra({opl2_reg_wr.bank, opl2_reg_wr.address[3:0]}),
        .addrb(fnum_rd_addr),
        .dia(opl2_reg_wr.data),
        .dob(fnum[7:0])
    );

    localparam block_fnum_high_mem_width = 5; // $bits(block) + $bits(fnum[9:8])

    mem_single_bank #(
        .DATA_WIDTH(block_fnum_high_mem_width),
        .DEPTH(32),
        .OUTPUT_DELAY(0),
        .DEFAULT_VALUE(0),
        .RAMSTYLE_MLAB(1)
    ) block_fnum_high_mem (
        .clk,
        .wea(opl2_reg_wr.valid && opl2_reg_wr.address >= 8'hB0 && opl2_reg_wr.address <= 8'hB8),
        .reb(op_sample_clk_en),
        .addra({opl2_reg_wr.bank, opl2_reg_wr.address[3:0]}),
        .addrb(fnum_rd_addr),
        .dia(opl2_reg_wr.data[block_fnum_high_mem_width-1:0]),
        .dob({block, fnum[9:8]})
    );

    localparam fb_cnt_mem_width = 4; // $bits(fb_p1) + $bits(cnt_p1)

    mem_single_bank #(
        .DATA_WIDTH(fb_cnt_mem_width),
        .DEPTH(32),
        .OUTPUT_DELAY(1),
        .DEFAULT_VALUE(0)
    ) fb_cnt_mem (
        .clk,
        .wea(opl2_reg_wr.valid && opl2_reg_wr.address >= 8'hC0 && opl2_reg_wr.address <= 8'hC8),
        .reb(op_sample_clk_en),
        .addra({opl2_reg_wr.bank, opl2_reg_wr.address[3:0]}),
        .addrb(fb_rd_addr),
        .dia(opl2_reg_wr.data[fb_cnt_mem_width-1:0]),
        .dob({fb_p1, cnt_p1})
    );

    always_ff @(posedge clk) begin
        unique case (op_local)
        5'd0, 5'd1, 5'd2, 5'd12:           use_feedback_p1 <= 1'b1;
        5'd6, 5'd7, 5'd8:                  use_feedback_p1 <= !op_is_4op2;
        5'd13, 5'd14:                      use_feedback_p1 <= op_bank ? 1'b1 : !ryt;
        default:                           use_feedback_p1 <= 1'b0;
        endcase
        ryt_p1 <= ryt;
        op_bank_p1 <= op_bank;
        op_local_p1 <= op_local;
        op_is_4op2_p1 <= op_is_4op2;
        alg4_p1 <= op_is_4op2 ? {cnt_ch[op_ch - 5'd3], cnt_ch[op_ch]} : 2'b00;
    end

    always_comb begin
        unique case (op_local_p1)
        5'd0, 5'd1, 5'd2, 5'd12, 5'd13, 5'd14: modulation_p1 = 0;
        5'd3, 5'd4, 5'd5, 5'd15:               modulation_p1 = cnt_p1 ? 0 : modulation_out_p1;
        5'd6, 5'd7, 5'd8:                      modulation_p1 = op_is_4op2_p1 ? (alg4_p1 == 2'b01 ? 0 : modulation_out_p1) : 0;
        5'd9, 5'd10, 5'd11:                    modulation_p1 = op_is_4op2_p1 ? (alg4_p1 == 2'b11 ? 0 : modulation_out_p1) : (cnt_p1 ? 0 : modulation_out_p1);
        5'd16, 5'd17:                          modulation_p1 = (cnt_p1 || (!op_bank_p1 && ryt_p1)) ? 0 : modulation_out_p1;
        default:                               modulation_p1 = 0;
        endcase
    end

    always_ff @(posedge clk)
        state <= next_state;

    always_comb
        if (state == 0)
            next_state = sample_clk_en;
        else if (delay_counter == MODULATION_DELAY) begin
            if (state == NUM_OPERATOR_UPDATE_STATES - 1)
                next_state = 0;
            else
                next_state = state + 1;
        end
        else
            next_state = state;

    always_ff @(posedge clk)
        if (next_state != state)
            delay_counter <= 0;
        else if (delay_counter == MODULATION_DELAY)
            delay_counter <= 0;
        else
            delay_counter <= delay_counter + 1;

    always_comb
        if (state == 0)
            op_num = 0;
        else
            op_num = OP_NUM_WIDTH'(state - 1);

    always_comb op_sample_clk_en = state != 0 && delay_counter == 0;

    operator operator (
        .clk,
        .reset,
        .sample_clk_en(op_sample_clk_en),
        .op_num,
        .fnum,
        .mult,
        .block,
        .ws,
        .vib,
        .dvb,
        .kon,
        .ar,
        .dr,
        .sl,
        .rr,
        .tl,
        .ksr,
        .ksl,
        .egt,
        .am,
        .dam,
        .nts(nts_op),
        .bd,
        .sd,
        .tom,
        .tc,
        .hh,
        .ryt,
        .use_feedback_p1,
        .fb_p1,
        .modulation_p1,
        .out_p6
    );

    pipeline_sr #(
        .ENDING_CYCLE(PIPELINE_DELAY)
    ) sample_clk_en_sr (
        .clk,
        .in(op_sample_clk_en),
        .out(op_sample_clk_en_p)
    );

    pipeline_sr #(
        .DATA_WIDTH(OP_NUM_WIDTH),
        .ENDING_CYCLE(PIPELINE_DELAY)
    ) op_num_sr (
        .clk,
        .in(op_num),
        .out(op_num_p)
    );

    always_ff @(posedge clk)
        modulation_out_p1 <= out_p6;

`ifndef SYNTHESIS
    ERROR_operators_not_aligned_for_modulation:
    assert property (@(posedge clk)
        op_sample_clk_en && op_num == 3 |-> operator_out.valid && operator_out.op_num == 0);
`endif

    always_comb begin
        operator_out.valid = op_sample_clk_en_p[6];
        operator_out.op_num = op_num_p[6];
        operator_out.op_out = out_p6;
    end

    always_ff @(posedge clk)
        ops_done_pulse <= operator_out.valid && operator_out.op_num == NUM_OPERATORS - 1;
endmodule
`default_nettype wire
