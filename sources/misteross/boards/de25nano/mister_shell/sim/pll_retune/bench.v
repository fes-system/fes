// SPDX-License-Identifier: GPL-3.0-or-later
// fes.mister-shell 1.2 bench: upstream's pll_cfg protocol into the shell's
// stand-in (sys/pll_cfg.v) and the module pll build.py generates for a
// retuned PLL (fes_mister_core_pll.v, here for port/: NES's NTSC start and
// PAL setting), with a model of the Agilex 5 HVIO IOPLL's reconfiguration
// port and lock.
module pll_retune_bench (
    input  wire        clk,
    input  wire        wrong_start,
    input  wire        mgmt_write,
    input  wire [5:0]  mgmt_address,
    input  wire [31:0] mgmt_writedata,
    input  wire        mgmt_read,
    output wire        mgmt_waitrequest,
    output wire [31:0] mgmt_readdata,
    output wire        locked,
    // What the bench checks: the model's registers and the controller's states.
    output wire [31:0] m_reg, c0_reg, c1_reg, c2_reg, permit_reg, status_reg, reset_reg, request_reg,
    output wire        protocol_error, verified, mismatch, unmatched, retuning, pll_locked
);
    wire [63:0] to_pll, from_pll;
    wire [2:0] outclk;
    pll_cfg cfg (
        .mgmt_clk(clk), .mgmt_reset(1'b0), .mgmt_waitrequest(mgmt_waitrequest),
        .mgmt_read(mgmt_read), .mgmt_write(mgmt_write), .mgmt_readdata(mgmt_readdata),
        .mgmt_address(mgmt_address), .mgmt_writedata(mgmt_writedata),
        .reconfig_to_pll(to_pll), .reconfig_from_pll(from_pll));
    fes_mister_core_pll core_pll (
        .refclk(clk), .rst(1'b0), .outclk_0(outclk[0]), .outclk_1(outclk[1]), .outclk_2(outclk[2]),
        .locked(locked), .reconfig_to_pll(to_pll), .reconfig_from_pll(from_pll));
    assign m_reg = core_pll.iopll.regs[16];
    assign c0_reg = core_pll.iopll.regs[23];
    assign c1_reg = core_pll.iopll.regs[24];
    assign c2_reg = core_pll.iopll.regs[25];
    assign permit_reg = core_pll.iopll.regs[18];
    assign status_reg = core_pll.iopll.regs[22];
    assign reset_reg = core_pll.iopll.regs[32];
    assign request_reg = core_pll.iopll.regs[34];
    assign protocol_error = core_pll.iopll.protocol_error;
    assign verified = core_pll.retune.verified;
    assign mismatch = core_pll.retune.mismatch;
    assign unmatched = core_pll.retune.unmatched;
    assign retuning = core_pll.retune.retuning;
    assign pll_locked = core_pll.iopll.locked;
endmodule

// The HVIO IOPLL's reconfiguration port and lock, as fes_mister_pll_retune.v
// drives them: 32-bit registers at word addresses, five-cycle transfers and
// gaps (a protocol slip is an error), reads before the enable return zero,
// and the PLL unlocks under reset and relocks a while after a recalibration
// request with recalibration permitted. Reserved bits beside each field the
// controller writes start set, so a whole-register write shows.
module fes_mister_core_pll_iopll (
    input  wire       refclk,
    input  wire       rst,
    output wire       outclk_0,
    output wire       outclk_1,
    output wire       outclk_2,
    output reg        locked = 1'b0,
    input  wire       core_avl_clk,
    input  wire [8:0] core_avl_address,
    input  wire       core_avl_read,
    output reg  [7:0] core_avl_readdata = 8'd0,
    input  wire       core_avl_write,
    input  wire [7:0] core_avl_writedata
);
    assign {outclk_0, outclk_1, outclk_2} = 3'b000;
    function [31:0] c_word(input [8:0] c);
        c_word = {c[0], c[8:1], 1'b1, 3'b000, 8'd1, 2'b00, 1'b0, c[8:1] + {7'd0, c[0]}};  // reserved [22], preset 1
    endfunction
    reg [31:0] regs [0:63];
    reg enabled = 1'b0;
    reg protocol_error = 1'b0;
    reg [2:0] wc = 3'd0, rc = 3'd0, gap = 3'd5;
    reg [8:0] address = 9'd0;
    reg [31:0] word = 32'd0;
    reg [15:0] timer = 16'd0;
    reg calibrating = 1'b0;
    integer i;
    initial begin
        for (i = 0; i < 64; i = i + 1) regs[i] = 32'd0;
        regs[9'h004] = 32'd0;
        regs[9'h010] = {3'b001, 9'd134, 2'b10, 1'b1, 8'd1, 1'b0, 8'd2};  // M 134, N 2+1 odd, reserved [29] [19]
        regs[9'h012] = 32'h0000_0008;
        regs[9'h016] = 32'h0020_0081;
        regs[9'h017] = c_word(9'd26);
        regs[9'h018] = c_word(9'd52);
        regs[9'h019] = c_word(9'd104);
    end
    always @(posedge core_avl_clk) begin
        if (pll_retune_bench.wrong_start && timer == 16'd1 && !enabled) regs[9'h010][28:20] <= 9'd135;
        // Writes: five cycles, the bytes low first and a zero, then a gap.
        if (core_avl_write) begin
            if (core_avl_read || (wc == 3'd0 && gap < 3'd5)) protocol_error <= 1'b1;
            if (wc == 3'd0) address <= core_avl_address;
            else if (core_avl_address != address) protocol_error <= 1'b1;
            case (wc)
                3'd0: word[7:0] <= core_avl_writedata;
                3'd1: word[15:8] <= core_avl_writedata;
                3'd2: word[23:16] <= core_avl_writedata;
                3'd3: word[31:24] <= core_avl_writedata;
                default: if (core_avl_writedata != 8'd0) protocol_error <= 1'b1;
            endcase
            if (wc == 3'd4) begin
                if (address == 9'h004) enabled <= word[0];
                else if (enabled) regs[address[5:0]] <= word;
                else protocol_error <= 1'b1;
                if (enabled && address == 9'h022 && word[11] && !regs[9'h022][11]) begin
                    if (!regs[9'h012][14] || regs[9'h020][2]) protocol_error <= 1'b1;
                    calibrating <= 1'b1;
                end
                wc <= 3'd0;
                gap <= 3'd0;
            end else begin
                wc <= wc + 3'd1;
            end
        end else if (core_avl_read) begin
            if (rc == 3'd0 && gap < 3'd5) protocol_error <= 1'b1;
            if (rc == 3'd0) address <= core_avl_address;
            else if (core_avl_address != address) protocol_error <= 1'b1;
            core_avl_readdata <= rc == 3'd4 ? 8'd0 :
                (enabled ? regs[(rc == 3'd0 ? core_avl_address : address) & 9'h03F] >> (8 * rc) : 32'd0);
            if (rc == 3'd4) begin
                rc <= 3'd0;
                gap <= 3'd0;
            end else begin
                rc <= rc + 3'd1;
            end
        end else begin
            if (wc != 3'd0 || rc != 3'd0) protocol_error <= 1'b1;
            if (gap != 3'd5) gap <= gap + 3'd1;
        end
        // Lock: 32 clocks after power-up; lost under reset; back 300 clocks after recalibration.
        timer <= timer + 16'd1;
        if (regs[9'h020][2]) begin
            locked <= 1'b0;
        end else if (calibrating) begin
            if (timer == 16'd300) begin
                locked <= 1'b1;
                calibrating <= 1'b0;
            end
        end else if (timer == 16'd32 && !enabled) begin
            locked <= 1'b1;
        end
        if (regs[9'h020][2] || (enabled && address == 9'h022 && wc == 3'd4 && core_avl_write)) timer <= 16'd0;
    end
endmodule
