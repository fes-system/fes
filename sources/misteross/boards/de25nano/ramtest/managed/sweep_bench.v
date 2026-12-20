// SPDX-License-Identifier: GPL-2.0-or-later
// The read-window sweep against the board SDRAM model, for simulation only.
//
// fes_de25_ramtest_sweep drives fes_sdram_de25_avalon (SWEEP=1) and two
// timing-checking chips. The capture stepper is a model of
// fes_de25_capture_step: a step request moves the phase on by STEP (mod
// PHASE_STEPS) after a few clocks, a home request back to 0, each
// acknowledged with a level held until the request drops; cap_step says where
// cap_clk's rising edge now sits, in steps after clk's, for the driver to
// place it. It starts at INITIAL, as steps before the sweep may leave it.
//
// The chips keep the bus at its last beat between reads, as the board's
// floating bus does. Their read word reaches the capture register delayed on step_clk, as
// fes_sdram_bench delays it: it holds one clock centred READ_SAMPLE_PS after
// the DRAM_CLK edge that launches it. The sweep must find that clock-wide
// window and set the sample in its middle.
module fes_de25_ramtest_sweep_bench #(
    parameter integer CLK_PS = 10000,
    parameter integer CAS = 2,
    parameter integer PHASE_STEPS = 25,
    parameter integer STEP = 11,
    parameter integer CLOCK_MIN = 2,
    parameter integer CLOCK_MAX = 4,
    parameter integer READ_SAMPLE_PS = 17500,
    parameter integer INITIAL = 0,
    parameter integer WORDS = 32,
    parameter integer PASSES = 2,
    parameter integer SETTLE = 4,
    parameter integer POWERUP_CYCLES = 64,
    parameter integer CELLS = (CLOCK_MAX - CLOCK_MIN + 1) * PHASE_STEPS
) (
    input wire clk, cap_clk, step_clk, reset_n, run_permitted, hold_requested,
    output wire done, found, quiet,
    output wire [2:0] asking,
    output wire [7:0] cap_phase,
    output wire [3:0] cap_clock,
    output reg [7:0] cap_step = INITIAL,
    output wire [2*CELLS-1:0] eye,
    output wire [19:0] window_start_ps, window_width_ps, sample_ps,
    output wire [31:0] violations
);
    // The capture stepper.
    wire step_req, home_req;
    reg step_ack = 1'b0, home_ack = 1'b0;
    reg [2:0] pll_wait = 3'd0;
    wire [8:0] ahead = {1'b0, cap_step} + STEP % PHASE_STEPS;
    always @(posedge clk) begin
        if (step_ack && !step_req) step_ack <= 1'b0;
        if (home_ack && !home_req) home_ack <= 1'b0;
        if ((step_req && !step_ack) || (home_req && !home_ack)) begin
            if (pll_wait == 3'd4) begin
                pll_wait <= 3'd0;
                if (step_req) begin
                    step_ack <= 1'b1;
                    cap_step <= ahead >= PHASE_STEPS ? ahead - PHASE_STEPS : ahead;
                end else begin
                    home_ack <= 1'b1;
                    cap_step <= 8'd0;
                end
            end else pll_wait <= pll_wait + 1'b1;
        end
    end

    wire [31:0] address;
    wire [4:0] burstcount;
    wire read, write, waitrequest, readdatavalid, writeresponsevalid, initialized;
    wire [15:0] writedata, readdata;
    wire [1:0] byteenable;
    // What the sweep is asking for: {capture clock move, read, write}.
    assign asking = {step_req || home_req, read, write};
    fes_de25_ramtest_sweep #(
        .CLK_PS(CLK_PS), .CAS(CAS), .PHASE_STEPS(PHASE_STEPS), .STEP(STEP), .CLOCK_MIN(CLOCK_MIN),
        .CLOCK_MAX(CLOCK_MAX), .WORDS(WORDS), .PASSES(PASSES), .SETTLE(SETTLE)
    ) sweep (
        .clk(clk), .reset_n(reset_n), .calibrated(initialized), .run_permitted(run_permitted),
        .hold_requested(hold_requested), .done(done), .found(found),
        .quiet(quiet), .cap_phase(cap_phase), .cap_clock(cap_clock),
        .pll_ready(1'b1), .pll_fault(1'b0), .step_req(step_req), .home_req(home_req), .step_ack(step_ack), .home_ack(home_ack),
        .eye(eye), .window_start_ps(window_start_ps), .window_width_ps(window_width_ps),
        .sample_ps(sample_ps), .address(address), .burstcount(burstcount), .read(read),
        .write(write), .writedata(writedata), .byteenable(byteenable), .waitrequest(waitrequest),
        .readdatavalid(readdatavalid), .writeresponsevalid(writeresponsevalid), .readdata(readdata)
    );

    wire chip_clk, cke, ras_n, cas_n, we_n, dq_oe;
    wire [12:0] a;
    wire [1:0] ba, cs_n, dqm;
    wire [15:0] dq_o, board_dq;
    fes_sdram_de25_avalon #(
        .CLK_PS(CLK_PS), .CAS(CAS), .POWERUP_CYCLES(POWERUP_CYCLES), .SWEEP(1),
        .PHASE_STEPS(PHASE_STEPS), .CLOCK_MIN(CLOCK_MIN), .CLOCK_MAX(CLOCK_MAX)
    ) sdram (
        .clk(clk), .cap_clk(cap_clk), .reset_n(reset_n), .cap_phase(cap_phase), .cap_clock(cap_clock),
        .address(address), .burstcount(burstcount), .read(read), .write(write),
        .writedata(writedata), .byteenable(byteenable), .waitrequest(waitrequest),
        .readdata(readdata), .readdatavalid(readdatavalid), .writeresponsevalid(writeresponsevalid),
        .response(), .initialized(initialized),
        .dram_clk(chip_clk), .dram_cke(cke), .dram_addr(a), .dram_ba(ba), .dram_cs_n(cs_n),
        .dram_dqm(dqm), .dram_ras_n(ras_n), .dram_cas_n(cas_n), .dram_we_n(we_n),
        .dq_i(board_dq), .dq_o(dq_o), .dq_oe(dq_oe)
    );

    wire [15:0] chip_dq [0:1];
    wire [1:0] chip_drive;
    wire [31:0] chip_violations [0:1];
    genvar c;
    generate
        for (c = 0; c < 2; c = c + 1) begin : chip
            fes_sdram_chip #(.CHIP(c), .CLK_PS(CLK_PS), .T_INIT_PS(POWERUP_CYCLES * CLK_PS),
                             .EXPECT_EMRS(1), .BUS_HOLD(1)) model (
                .clk(chip_clk), .cke(cke), .cs_n(cs_n[c]), .ras_n(ras_n), .cas_n(cas_n),
                .we_n(we_n), .ba(ba), .a(a), .dqm(dqm), .dq_in(dq_o), .dq_in_oe(dq_oe),
                .fault(4'd0), .dq_out(chip_dq[c]), .drive(chip_drive[c]),
                .violations(chip_violations[c]), .refreshes(), .activates(), .columns()
            );
        end
    endgenerate
    wire [15:0] bus = chip_drive[1] ? chip_dq[1] : chip_dq[0];
    assign violations = chip_violations[0] + chip_violations[1] + {31'd0, &chip_drive};

    // The board's read path, as fes_sdram_bench models it.
    localparam integer RETURN_STEPS = ((2 * READ_SAMPLE_PS - CLK_PS) * PHASE_STEPS) / (2 * CLK_PS);
    reg [15:0] stage [0:RETURN_STEPS-1];
    integer index;
    initial for (index = 0; index < RETURN_STEPS; index = index + 1) stage[index] = 16'd0;
    always @(posedge step_clk or negedge step_clk) begin
        stage[0] <= bus;
        for (index = 1; index < RETURN_STEPS; index = index + 1)
            stage[index] <= stage[index - 1];
    end
    assign board_dq = stage[RETURN_STEPS - 1];
endmodule
