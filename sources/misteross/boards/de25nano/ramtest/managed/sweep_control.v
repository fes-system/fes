// SPDX-License-Identifier: GPL-2.0-or-later
// The RAM Tester's read-window sweep. Before the full scan, it measures where
// in time the board SDRAM's read words can be sampled, then leaves the
// capture clock in the middle of the widest window it found.
//
// It writes a WORDS-halfword block once (writes do not depend on the capture
// clock), then for every sample position reads the block back PASSES times.
// A position passes when every word reads back exactly. A position is
// cap_clock whole clocks (CLOCK_MIN to CLOCK_MAX) plus cap_phase steps of
// CLK_PS / PHASE_STEPS after the clock edge that registers a READ
// (fes_sdram_de25_sweep). For each position the sweep moves the capture clock
// through the PLL's C counter (phase_mux and counter_preset, in eighths of a
// VCO period and whole VCO periods, as fes_de25_capture_pll_phase writes them; one VCO
// period is 8 steps), waits SETTLE clocks, and only then reads. No read is
// in flight while the clock moves. The PLL takes a phase only by relocking
// (fes_de25_capture_pll_phase), so step_ack comes after the relock.
//
// The eye is kept per 8 steps (one VCO period): 2'b11 every step passed,
// 2'b01 some did, 2'b00 none. Positions are linear, p = (cap_clock -
// CLOCK_MIN) * PHASE_STEPS + cap_phase. After the sweep the capture clock is
// set to the middle of the longest run of passing positions, and done rises;
// found says whether there was one. The window's start, its width and the
// chosen sample are also given in decimal picoseconds (5 digits each), the
// start and the sample after the DRAM_CLK edge that launches the word
// (CAS - 0.5 clocks after the READ is registered).
//
// It starts only while run_permitted is high and hold_requested low. Either
// one changing mid-sweep stops it: it finishes the write burst it has open,
// takes back every read word and write response already accepted, drops any
// pending PLL step and then sits quiet. It runs again from the start only
// after run_permitted has gone low (the next execution release), as the scan
// does.
module fes_de25_ramtest_sweep #(
    parameter integer CLK_PS = 10000,
    parameter integer CAS = 2,
    parameter integer PHASE_STEPS = 240,
    parameter integer CLOCK_MIN = 2,
    parameter integer CLOCK_MAX = 4,
    parameter integer WORDS = 1024,
    parameter integer PASSES = 16,
    parameter integer SETTLE = 1024,
    // Derived; do not override.
    parameter integer CLOCKS = CLOCK_MAX - CLOCK_MIN + 1,
    parameter integer POSITIONS = CLOCKS * PHASE_STEPS,
    parameter integer CELLS = POSITIONS / 8
) (
    input wire clk, reset_n, calibrated, run_permitted, hold_requested,
    output reg done = 1'b0,
    output reg found = 1'b0,
    // Low while traffic or a PLL step of the sweep may be outstanding.
    output wire quiet,
    output reg [7:0] cap_phase = 8'd0,
    output reg [3:0] cap_clock = CLOCK_MIN,
    // The capture PLL's C counter, through fes_de25_capture_pll_phase.
    input wire pll_ready,
    input wire [31:0] pll_initial,
    output reg step_req = 1'b0,
    output reg [2:0] phase_mux = 3'd0,
    output reg [7:0] counter_preset = 8'd0,
    input wire step_ack,
    output reg [2*CELLS-1:0] eye = 0,
    output reg [19:0] window_start_ps = 20'd0,
    output reg [19:0] window_width_ps = 20'd0,
    output reg [19:0] sample_ps = 20'd0,
    // Avalon-MM master, 16-bit, as fes_sdram_de25_avalon takes it.
    output reg [31:0] address = 32'd0,
    output reg [4:0] burstcount = 5'd0,
    output reg read = 1'b0,
    output reg write = 1'b0,
    output reg [15:0] writedata = 16'd0,
    output wire [1:0] byteenable,
    input wire waitrequest, readdatavalid, writeresponsevalid,
    input wire [15:0] readdata
);
    localparam integer BURST = 16;
    localparam integer BURSTS = WORDS / BURST;
    // One step in femtoseconds, rounded, and the first position's sample after the launching edge.
    localparam integer STEP_FS = (CLK_PS * 1000 + PHASE_STEPS / 2) / PHASE_STEPS;
    localparam integer FIRST_PS = CLOCK_MIN * CLK_PS - (2 * CAS - 1) * CLK_PS / 2;
    generate
        if (PHASE_STEPS % 8 != 0 || PHASE_STEPS > 256 || WORDS % BURST != 0 || WORDS > 4096 ||
            CLOCK_MIN < CAS || CLOCK_MAX > 13 || CLOCK_MIN > CLOCK_MAX || POSITIONS > 1023) begin : bad_parameters
            fes_de25_ramtest_sweep_parameters mismatch ();
        end
    endgenerate
    assign byteenable = 2'b11;

    // The test word for halfword i: every bit toggles from one word to the
    // next, under a slower count that varies the pattern.
    function [15:0] pattern;
        input [11:0] i;
        pattern = {i[8:1], ~i[8:1]} ^ (i[0] ? 16'hffff : 16'h0000) ^ (i[9] ? 16'haaaa : 16'h0000) ^
                  (i[10] ? 16'h3333 : 16'h0000) ^ (i[11] ? 16'h0f0f : 16'h0000);
    endfunction

    localparam [3:0] S_IDLE = 4'd0, S_WRITE = 4'd1, S_WRITE_WAIT = 4'd2, S_STEP = 4'd3,
                     S_SETTLE = 4'd4, S_READ = 4'd5, S_READ_WAIT = 4'd6, S_NEXT = 4'd7,
                     S_CHOOSE = 4'd8, S_DECIMAL = 4'd9, S_DONE = 4'd10, S_DRAIN = 4'd11,
                     S_HELD = 4'd12;
    reg [3:0] state = S_IDLE;
    wire stopping = hold_requested || !run_permitted;
    reg drain_writes = 1'b0;          // S_DRAIN waits for write responses, else read words
    reg choosing = 1'b0;
    reg [11:0] issued = 12'd0;        // words issued in this pass
    reg [11:0] returned = 12'd0;      // words back in this pass
    reg [4:0] beat = 5'd0;            // write beats left in the open burst
    reg [8:0] responses = 9'd0;       // write bursts not yet answered
    reg [4:0] pass = 5'd0;
    reg [15:0] settle = 16'd0;
    reg [9:0] position = 10'd0;
    reg ok = 1'b1;
    reg cell_all = 1'b1, cell_any = 1'b0;
    reg [9:0] run_start = 10'd0, run_length = 10'd0;
    reg [9:0] best_start = 10'd0, best_length = 10'd0;
    reg [9:0] chosen = 10'd0;
    assign quiet = state == S_IDLE || state == S_DONE || state == S_HELD;

    // The PLL setting for a phase: the counter's initial phase plus the step,
    // wrapped to one clock that starts at the initial preset, so the preset
    // stays in the range the IP's own setting uses (first + 0 to C - 1).
    wire [10:0] initial_eighths = {pll_initial[18:11], pll_initial[21:19]};
    wire [10:0] wrap_base = {pll_initial[18:11], 3'd0};
    wire [10:0] eighths_raw = initial_eighths + {3'd0, cap_phase};
    wire [10:0] eighths = eighths_raw >= wrap_base + PHASE_STEPS ? eighths_raw - PHASE_STEPS : eighths_raw;

    // The decimal conversion: one value at a time, femtoseconds down to whole
    // picoseconds, by repeated subtraction.
    reg [1:0] conv_index = 2'd0;
    reg [2:0] conv_digit = 3'd0;
    reg [31:0] conv_value = 32'd0;
    reg [19:0] conv_bcd = 20'd0;
    reg [3:0] conv_count = 4'd0;
    reg conv_load = 1'b0;
    function [31:0] power;
        input [2:0] digit;
        case (digit)
            3'd0: power = 32'd10000000;
            3'd1: power = 32'd1000000;
            3'd2: power = 32'd100000;
            3'd3: power = 32'd10000;
            default: power = 32'd1000;
        endcase
    endfunction
    function [31:0] femto;
        input [1:0] which;
        case (which)
            2'd0: femto = FIRST_PS * 1000 + best_start * STEP_FS;
            2'd1: femto = best_length * STEP_FS;
            default: femto = FIRST_PS * 1000 + chosen * STEP_FS;
        endcase
    endfunction

    // Move to a position: its clock and phase, and the PLL write.
    task go_to;
        input [9:0] p;
        begin
            cap_clock <= CLOCK_MIN + p / PHASE_STEPS;
            cap_phase <= p % PHASE_STEPS;
        end
    endtask

    // Reset is a synchronous override after the state machine, so only the
    // registers it names take it: the rest take no enable from reset_n, which
    // also drives asynchronous clears elsewhere (Design Assistant LNT-30010).
    always @(posedge clk) begin
        case (state)
            S_IDLE: if (calibrated && pll_ready && !done && !stopping) begin
                issued <= 12'd0;
                responses <= 9'd0;
                beat <= 5'd0;
                position <= 10'd0;
                best_length <= 10'd0;
                run_length <= 10'd0;
                cell_all <= 1'b1;
                cell_any <= 1'b0;
                eye <= 0;
                found <= 1'b0;
                choosing <= 1'b0;
                go_to(10'd0);
                state <= S_WRITE;
            end
            S_WRITE: begin
                if (!write || !waitrequest) begin
                    // Stop only between bursts: a write burst must get all its beats.
                    if (stopping && beat == 5'd0) begin
                        write <= 1'b0;
                        drain_writes <= 1'b1;
                        state <= S_DRAIN;
                    end else if (issued == WORDS) begin
                        write <= 1'b0;
                        state <= S_WRITE_WAIT;
                    end else begin
                        write <= 1'b1;
                        writedata <= pattern(issued);
                        if (beat == 5'd0) begin
                            address <= {19'd0, issued, 1'b0};
                            burstcount <= BURST;
                            beat <= BURST - 1;
                        end else beat <= beat - 1'b1;
                        issued <= issued + 1'b1;
                    end
                end
                if (writeresponsevalid) responses <= responses + 1'b1;
            end
            S_WRITE_WAIT: begin
                if (writeresponsevalid) responses <= responses + 1'b1;
                if (stopping) begin
                    drain_writes <= 1'b1;
                    state <= S_DRAIN;
                end else if (responses == BURSTS) state <= S_STEP;
            end
            S_STEP: begin
                // Hold the request until the controller acknowledges it.
                if (stopping) begin
                    step_req <= 1'b0;
                    state <= S_HELD;
                end else if (step_ack) begin
                    step_req <= 1'b0;
                    settle <= SETTLE;
                    state <= S_SETTLE;
                end else begin
                    step_req <= 1'b1;
                    phase_mux <= eighths[2:0];
                    counter_preset <= eighths[10:3];
                end
            end
            S_SETTLE: begin
                if (stopping) state <= S_HELD;
                else if (settle == 16'd0) begin
                    issued <= 12'd0;
                    returned <= 12'd0;
                    pass <= 5'd0;
                    ok <= 1'b1;
                    state <= choosing ? S_DECIMAL : S_READ;
                end else settle <= settle - 1'b1;
            end
            S_READ: begin
                if (!read || !waitrequest) begin
                    if (stopping) begin
                        read <= 1'b0;
                        drain_writes <= 1'b0;
                        state <= S_DRAIN;
                    end else if (issued == WORDS) begin
                        read <= 1'b0;
                        state <= S_READ_WAIT;
                    end else begin
                        read <= 1'b1;
                        address <= {19'd0, issued, 1'b0};
                        burstcount <= BURST;
                        issued <= issued + BURST;
                    end
                end
                if (readdatavalid) begin
                    if (readdata != pattern(returned)) ok <= 1'b0;
                    returned <= returned + 1'b1;
                end
            end
            S_READ_WAIT: begin
                if (readdatavalid) begin
                    if (readdata != pattern(returned)) ok <= 1'b0;
                    returned <= returned + 1'b1;
                end
                if (stopping) begin
                    drain_writes <= 1'b0;
                    state <= S_DRAIN;
                end else if (returned == WORDS) begin
                    if (pass == PASSES - 1 || !ok) state <= S_NEXT;
                    else begin
                        pass <= pass + 1'b1;
                        issued <= 12'd0;
                        returned <= 12'd0;
                        state <= S_READ;
                    end
                end
            end
            S_NEXT: begin
                // Record the position, then move on.
                if (position[2:0] == 3'd7)
                    eye[2*position[9:3] +: 2] <= {cell_all && ok, cell_any || ok};
                cell_all <= position[2:0] == 3'd7 ? 1'b1 : cell_all && ok;
                cell_any <= position[2:0] == 3'd7 ? 1'b0 : cell_any || ok;
                if (ok) begin
                    if (run_length == 10'd0) run_start <= position;
                    run_length <= run_length + 1'b1;
                    if (run_length + 1'b1 > best_length) begin
                        best_length <= run_length + 1'b1;
                        best_start <= run_length == 10'd0 ? position : run_start;
                    end
                end else run_length <= 10'd0;
                if (position == POSITIONS - 1) state <= S_CHOOSE;
                else begin
                    position <= position + 1'b1;
                    go_to(position + 1'b1);
                    state <= S_STEP;
                end
            end
            S_CHOOSE: begin
                chosen <= best_start + best_length / 2;
                go_to(best_start + best_length / 2);
                found <= best_length != 10'd0;
                choosing <= 1'b1;
                conv_index <= 2'd0;
                conv_digit <= 3'd0;
                conv_count <= 4'd0;
                conv_bcd <= 20'd0;
                conv_load <= 1'b1;
                state <= S_STEP;
            end
            S_DECIMAL: begin
                // conv_value is one more than the value, so that "more than
                // the power" is "at least the power" of the value.
                if (conv_load) begin
                    conv_value <= femto(conv_index) + 32'd1;
                    conv_load <= 1'b0;
                end else if (conv_value > power(conv_digit)) begin
                    conv_value <= conv_value - power(conv_digit);
                    conv_count <= conv_count + 1'b1;
                end else begin
                    conv_bcd <= {conv_bcd[15:0], conv_count};
                    conv_count <= 4'd0;
                    if (conv_digit == 3'd4) begin
                        case (conv_index)
                            2'd0: window_start_ps <= {conv_bcd[15:0], conv_count};
                            2'd1: window_width_ps <= {conv_bcd[15:0], conv_count};
                            default: sample_ps <= {conv_bcd[15:0], conv_count};
                        endcase
                        conv_digit <= 3'd0;
                        conv_bcd <= 20'd0;
                        conv_load <= 1'b1;
                        if (conv_index == 2'd2) begin
                            done <= 1'b1;
                            state <= S_DONE;
                        end else conv_index <= conv_index + 1'b1;
                    end else conv_digit <= conv_digit + 1'b1;
                end
            end
            S_DRAIN: begin
                // Every accepted request is answered before the sweep is quiet.
                if (readdatavalid) returned <= returned + 1'b1;
                if (writeresponsevalid) responses <= responses + 1'b1;
                if (drain_writes ? responses == issued / BURST : returned == issued) state <= S_HELD;
            end
            S_HELD: if (!run_permitted) state <= S_IDLE;
            default: ;
        endcase
        if (!reset_n) begin
            state <= S_IDLE;
            done <= 1'b0;
            found <= 1'b0;
            read <= 1'b0;
            write <= 1'b0;
            step_req <= 1'b0;
            choosing <= 1'b0;
        end
    end
endmodule
