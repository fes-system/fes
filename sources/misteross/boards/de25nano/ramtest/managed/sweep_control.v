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
// (fes_sdram_de25_sweep). PHASE_STEPS is the capture counter's C, so a step
// is one VCO period. The capture clock moves only through
// fes_de25_capture_step: home brings it to phase 0, and each step moves it on
// STEP phases (mod PHASE_STEPS; STEP and PHASE_STEPS are coprime), so
// PHASE_STEPS steps visit every phase of a clock once and come back. After
// each move the sweep waits SETTLE clocks, and only then reads. No read is in
// flight while the clock moves.
//
// The eye holds one cell per position, p = (cap_clock - CLOCK_MIN) *
// PHASE_STEPS + cap_phase: 2'b11 when it passed, 2'b00 when not. After the
// sweep the capture clock is set to the middle of the longest run of passing
// positions, and done rises; found says whether there was one. The window's
// start, its width and the chosen sample are also given in decimal picoseconds
// (5 digits each), the start and the sample after the DRAM_CLK edge that
// launches the word (CAS - 0.5 clocks after the READ is registered).
//
// It starts only while run_permitted is high and hold_requested low, and
// starts by homing the capture clock, so that the phase it counts is the
// PLL's whatever happened before. Either one changing mid-sweep stops it: it
// finishes the write burst it has open, takes back every read word and write
// response already accepted, drops any pending request and then sits quiet. It
// runs again from the start only after run_permitted has gone low (the next
// execution release), as the scan does.
module fes_de25_ramtest_sweep #(
    parameter integer CLK_PS = 10000,
    parameter integer CAS = 2,
    parameter integer PHASE_STEPS = 30,
    parameter integer STEP = 11,
    parameter integer CLOCK_MIN = 2,
    parameter integer CLOCK_MAX = 4,
    parameter integer WORDS = 1024,
    parameter integer PASSES = 16,
    parameter integer SETTLE = 1024,
    // Derived; do not override.
    parameter integer CLOCKS = CLOCK_MAX - CLOCK_MIN + 1,
    parameter integer POSITIONS = CLOCKS * PHASE_STEPS,
    parameter integer CELLS = POSITIONS
) (
    input wire clk, reset_n, calibrated, run_permitted, hold_requested,
    output reg done = 1'b0,
    output reg found = 1'b0,
    // Low while traffic or a capture clock move of the sweep may be outstanding.
    output wire quiet,
    output reg [7:0] cap_phase = 8'd0,
    output reg [3:0] cap_clock = CLOCK_MIN,
    // The capture clock's moves, through fes_de25_capture_step: each request
    // a level held until its acknowledgement rises.
    // pll_fault: the stepper read the counter's word back changed after a
    // step; the sweep then reports no window.
    input wire pll_ready, pll_fault,
    output reg step_req = 1'b0,
    output reg home_req = 1'b0,
    input wire step_ack, home_ack,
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
        if (PHASE_STEPS < 2 || PHASE_STEPS > 255 || STEP % PHASE_STEPS == 0 || WORDS % BURST != 0 || WORDS > 4096 ||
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
                     S_HELD = 4'd12, S_HOME = 4'd13, S_RUNS = 4'd14, S_SEEK = 4'd15;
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
    reg [9:0] position = 10'd0;       // the cell of cap_clock and cap_phase
    reg [7:0] visited = 8'd0;         // phases of this clock read so far
    reg ok = 1'b1;
    reg [9:0] run_start = 10'd0, run_length = 10'd0;
    reg [9:0] best_start = 10'd0, best_length = 10'd0;
    reg [9:0] chosen = 10'd0;
    reg [7:0] chosen_phase = 8'd0;
    assign quiet = state == S_IDLE || state == S_DONE || state == S_HELD;

    // The phase a step leaves, and the cell of a clock and phase.
    localparam integer MOVE_INT = STEP % PHASE_STEPS;
    localparam [8:0] MOVE = MOVE_INT[8:0];
    localparam [8:0] COUNT = PHASE_STEPS[8:0];
    wire [8:0] ahead = {1'b0, cap_phase} + MOVE;
    wire [8:0] wrapped = ahead >= COUNT ? ahead - COUNT : ahead;
    function [9:0] cell_of;
        input [3:0] which_clock;
        input [7:0] which_phase;
        cell_of = (which_clock - CLOCK_MIN) * PHASE_STEPS + which_phase;
    endfunction

    // The decimal conversion: one value at a time, femtoseconds down to whole
    // picoseconds, by repeated subtraction.
    reg [1:0] conv_index = 2'd0;
    reg [2:0] conv_digit = 3'd0;
    reg [31:0] conv_value = 32'd0;
    // The digits so far; four shifts replace all of it, so it needs no clear.
    reg [15:0] conv_bcd = 16'd0;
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

    // Reset is a synchronous override after the state machine, so only the
    // registers it names take it: the rest take no enable from reset_n, which
    // also drives asynchronous clears elsewhere (Design Assistant LNT-30010).
    always @(posedge clk) begin
        case (state)
            S_IDLE: if (calibrated && pll_ready && !done && !stopping) begin
                issued <= 12'd0;
                responses <= 9'd0;
                beat <= 5'd0;
                best_length <= 10'd0;
                run_length <= 10'd0;
                eye <= 0;
                found <= 1'b0;
                choosing <= 1'b0;
                cap_clock <= CLOCK_MIN;
                state <= S_HOME;
            end
            S_HOME: begin
                // A request rises only once both acknowledgements are low.
                if (stopping) begin
                    home_req <= 1'b0;
                    state <= S_HELD;
                end else if (home_req && home_ack) begin
                    home_req <= 1'b0;
                    cap_phase <= 8'd0;
                    state <= S_WRITE;
                end else if (!home_ack && !step_ack) home_req <= 1'b1;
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
                end else if (responses == BURSTS) begin
                    visited <= 8'd0;
                    position <= cell_of(CLOCK_MIN, cap_phase);
                    settle <= SETTLE;
                    state <= S_SETTLE;
                end
            end
            S_STEP: begin
                // Hold the request until the stepper acknowledges it.
                if (stopping) begin
                    step_req <= 1'b0;
                    state <= S_HELD;
                end else if (step_req && step_ack) begin
                    step_req <= 1'b0;
                    cap_phase <= wrapped[7:0];
                    position <= cell_of(cap_clock, wrapped[7:0]);
                    settle <= SETTLE;
                    state <= S_SETTLE;
                end else if (!step_ack && !home_ack) step_req <= 1'b1;
            end
            S_SETTLE: begin
                if (stopping) state <= S_HELD;
                else if (settle == 16'd0) begin
                    issued <= 12'd0;
                    returned <= 12'd0;
                    pass <= 5'd0;
                    ok <= 1'b1;
                    state <= choosing ? (cap_phase == chosen_phase ? S_DECIMAL : S_SEEK) : S_READ;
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
                // Record the position, then move on: a step at a time through
                // the clock's phases, then to the next clock at the same phase.
                eye[2*position +: 2] <= {ok, ok};
                if (visited == PHASE_STEPS - 1) begin
                    visited <= 8'd0;
                    if (cap_clock == CLOCK_MAX) begin
                        position <= 10'd0;
                        state <= S_RUNS;
                    end else begin
                        cap_clock <= cap_clock + 1'b1;
                        position <= cell_of(cap_clock + 1'b1, cap_phase);
                        settle <= SETTLE;
                        state <= S_SETTLE;
                    end
                end else begin
                    visited <= visited + 1'b1;
                    state <= S_STEP;
                end
            end
            S_RUNS: begin
                // The longest run of passing cells, in position order.
                if (eye[2*position + 1]) begin
                    if (run_length == 10'd0) run_start <= position;
                    run_length <= run_length + 1'b1;
                    if (run_length + 1'b1 > best_length) begin
                        best_length <= run_length + 1'b1;
                        best_start <= run_length == 10'd0 ? position : run_start;
                    end
                end else run_length <= 10'd0;
                if (position == POSITIONS - 1) state <= S_CHOOSE;
                else position <= position + 1'b1;
            end
            S_CHOOSE: begin
                chosen <= best_start + best_length / 2;
                cap_clock <= CLOCK_MIN + (best_start + best_length / 2) / PHASE_STEPS;
                chosen_phase <= (best_start + best_length / 2) % PHASE_STEPS;
                found <= best_length != 10'd0 && !pll_fault;
                choosing <= 1'b1;
                conv_index <= 2'd0;
                conv_digit <= 3'd0;
                conv_count <= 4'd0;
                conv_load <= 1'b1;
                state <= S_SEEK;
            end
            S_SEEK: begin
                // Step until the capture clock is at the chosen phase.
                if (stopping) state <= S_HELD;
                else if (cap_phase == chosen_phase) begin
                    settle <= SETTLE;
                    state <= S_SETTLE;
                end else state <= S_STEP;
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
                    conv_bcd <= {conv_bcd[11:0], conv_count};
                    conv_count <= 4'd0;
                    if (conv_digit == 3'd4) begin
                        case (conv_index)
                            2'd0: window_start_ps <= {conv_bcd, conv_count};
                            2'd1: window_width_ps <= {conv_bcd, conv_count};
                            default: sample_ps <= {conv_bcd, conv_count};
                        endcase
                        conv_digit <= 3'd0;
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
            home_req <= 1'b0;
            choosing <= 1'b0;
        end
    end
endmodule
