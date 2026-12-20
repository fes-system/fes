// SPDX-License-Identifier: GPL-2.0-or-later
// Moves the RAM Tester's capture clock against the machine clock by whole VCO
// periods, live, through the machine PLL's HVIO reconfiguration bus.
//
// The capture clock is an output of the machine PLL (its C counter
// COUNTER_INDEX), so the two share one VCO and keep a fixed phase apart. On the
// DE25's Agilex 5 HVIO I/O PLLs a live write to a C counter's counter_preset has
// no effect and one to its phase_mux injects runt edges, but a live change of
// its low_count between C and C + 1 is glitch-free
// (cores/fes-common/rtl/clock/README.md). A cycle the counter runs with
// low_count + 1 is one VCO period longer, so the capture clock falls one VCO
// period further behind the machine clock. A step writes low_count + 1 and,
// STEP cycles later, low_count back: STEP cycles of the capture clock each run
// one VCO period long, a move of exactly STEP VCO periods. For that count to be
// exact this logic runs on the capture clock itself, which is also the bus's
// clock (core_avl_clk), so both writes land at the same point of the
// counter's cycle. With STEP and the counter's C coprime, C steps visit each
// of the C phases (a VCO period apart) once: phase p moves to (p + STEP) mod
// C. The PLL leaves lock with the capture clock in phase with the machine
// clock (phase 0).
//
// The requests come from the machine clock, each one a level held until its
// acknowledgement rises and released before the next: step_req moves the
// phase on by STEP; home_req steps until the phase is 0 again. A step, once
// started, runs to the end whatever the requester does, and only the PLL's
// lock resets this logic, so the phase the PLL holds and the phase this logic
// counts never part. ready says the bus is set up; mismatch latches when the
// counter's word reads back other than its own after a step.
//
// The HVIO core_avl bus moves one word in 5 cycles (bytes [7:0] to [31:24], then
// a commit cycle) and needs 5 idle cycles between transfers. A read's first
// cycle returns nothing, then the four bytes. For a while after a lock the bus
// ignores writes and reads all ones (fes_pll_reconfig_hvio.v), so after the
// lock this polls the counter's word until it reads back real, then enables
// writes.
module fes_de25_capture_step #(
    parameter integer COUNTER_INDEX = 2,
    // The capture counter's C (its phases per clock) and the move per step.
    parameter integer PHASES = 25,
    parameter integer STEP = 11,
    parameter integer RETRY_CYCLES = 50000
) (
    // The capture clock, also the PLL's core_avl_clk.
    input wire cap_clk,
    input wire pll_locked,
    output reg [8:0] core_avl_address = 9'd0,
    output reg core_avl_read = 1'b0,
    output reg core_avl_write = 1'b0,
    output reg [7:0] core_avl_writedata = 8'd0,
    input wire [7:0] core_avl_readdata,
    // The requester's side, on the machine clock.
    input wire clk,
    input wire step_req, home_req,
    output wire step_ack, home_ack, ready, mismatch
);
    function integer gcd;
        input integer a, b;
        integer x, y, t;
        begin
            x = a;
            y = b;
            while (y != 0) begin
                t = x % y;
                x = y;
                y = t;
            end
            gcd = x;
        end
    endfunction
    generate
        // The second write starts STEP cycles after the first: the bus takes
        // a write's 5 cycles and the gap's 5, and is free the cycle after.
        if (STEP < 11 || STEP >= 256 || PHASES < 2 || PHASES > 255 || gcd(PHASES, STEP) != 1) begin : bad_parameters
            fes_de25_capture_step_parameters mismatch ();
        end
    endgenerate
    localparam [8:0] ADDR_ENABLE = 9'h010 >> 2;
    localparam integer CK_BYTE = 'h05C + COUNTER_INDEX * 4;
    localparam [8:0] ADDR_CK = CK_BYTE[10:2];
    localparam integer MOVE_INT = STEP % PHASES;
    localparam [8:0] MOVE = MOVE_INT[8:0];
    localparam [8:0] COUNT = PHASES[8:0];
    localparam integer HOLD_INT = STEP - 1;
    localparam [7:0] HOLD = HOLD_INT[7:0];

    // Into the capture clock: the lock and both requests, each through two
    // stages whose first D pin alone is cut.
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] lock_sync = 2'b00;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] step_sync = 2'b00;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] home_sync = 2'b00;
    always @(posedge cap_clk) begin
        lock_sync <= {lock_sync[0], pll_locked};
        step_sync <= {step_sync[0], step_req};
        home_sync <= {home_sync[0], home_req};
    end
    wire locked = lock_sync[1];

    // Out to the machine clock: four levels, each launched from a register.
    (* preserve, dont_merge *) reg step_done = 1'b0;
    (* preserve, dont_merge *) reg home_done = 1'b0;
    (* preserve, dont_merge *) reg set_up = 1'b0;
    (* preserve, dont_merge *) reg read_wrong = 1'b0;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] step_ack_sync = 2'b00;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] home_ack_sync = 2'b00;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] ready_sync = 2'b00;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] mismatch_sync = 2'b00;
    always @(posedge clk) begin
        step_ack_sync <= {step_ack_sync[0], step_done};
        home_ack_sync <= {home_ack_sync[0], home_done};
        ready_sync <= {ready_sync[0], set_up};
        mismatch_sync <= {mismatch_sync[0], read_wrong};
    end
    assign step_ack = step_ack_sync[1];
    assign home_ack = home_ack_sync[1];
    assign ready = ready_sync[1];
    assign mismatch = mismatch_sync[1];

    // The bus: one transfer at a time, then the idle gap.
    localparam [1:0] B_IDLE = 2'd0, B_WRITE = 2'd1, B_READ = 2'd2, B_GAP = 2'd3;
    reg [1:0] bus = B_IDLE;
    reg [2:0] cyc = 3'd0;
    reg [31:0] tx = 32'd0, rx = 32'd0;
    wire bus_free = bus == B_IDLE;

    localparam [3:0] S_LOCK = 4'd0, S_POLL = 4'd1, S_ENABLE = 4'd2, S_READY = 4'd3, S_LONG = 4'd4,
                     S_HOLD = 4'd5, S_SHORT = 4'd6, S_VERIFY = 4'd7, S_CHECK = 4'd8, S_RELEASE = 4'd9;
    reg [3:0] state = S_LOCK;
    reg [31:0] wait_count = 32'd0;
    reg [31:0] word = 32'd0;          // the counter's own word, as the PLL locked
    reg [7:0] hold = 8'd0;
    reg [7:0] phase = 8'd0;
    reg homing = 1'b0;
    reg issued = 1'b0;
    wire [31:0] longer = {word[31], word[30:23] + 8'd1, word[22:0]};
    wire [8:0] ahead = {1'b0, phase} + MOVE;
    wire [8:0] wrapped = ahead >= COUNT ? ahead - COUNT : ahead;
    wire [7:0] moved = wrapped[7:0];

    // Start a write of w to the counter's word.
    task write_word;
        input [31:0] w;
        begin
            tx <= w;
            core_avl_address <= ADDR_CK;
            core_avl_writedata <= w[7:0];
            core_avl_write <= 1'b1;
            bus <= B_WRITE;
        end
    endtask

    always @(posedge cap_clk) begin
        // The bus engine.
        case (bus)
            B_WRITE: begin
                if (cyc == 3'd4) begin
                    core_avl_write <= 1'b0;
                    core_avl_writedata <= 8'd0;
                    cyc <= 3'd0;
                    bus <= B_GAP;
                end else begin
                    cyc <= cyc + 1'b1;
                    case (cyc)
                        3'd0: core_avl_writedata <= tx[15:8];
                        3'd1: core_avl_writedata <= tx[23:16];
                        3'd2: core_avl_writedata <= tx[31:24];
                        default: core_avl_writedata <= 8'd0;
                    endcase
                end
            end
            B_READ: begin
                case (cyc)
                    3'd1: rx[7:0] <= core_avl_readdata;
                    3'd2: rx[15:8] <= core_avl_readdata;
                    3'd3: rx[23:16] <= core_avl_readdata;
                    3'd4: rx[31:24] <= core_avl_readdata;
                    default: ;
                endcase
                if (cyc == 3'd4) begin
                    core_avl_read <= 1'b0;
                    cyc <= 3'd0;
                    bus <= B_GAP;
                end else cyc <= cyc + 1'b1;
            end
            B_GAP: begin
                if (cyc == 3'd4) begin
                    cyc <= 3'd0;
                    bus <= B_IDLE;
                end else cyc <= cyc + 1'b1;
            end
            default: ;
        endcase

        case (state)
            S_LOCK: begin
                set_up <= 1'b0;
                issued <= 1'b0;
                phase <= 8'd0;
                wait_count <= 32'd0;
                if (locked) state <= S_POLL;
            end
            // Read the counter's word until the bus answers with a real one.
            S_POLL: if (bus_free) begin
                if (!issued) begin
                    if (wait_count == 32'd0) begin
                        core_avl_address <= ADDR_CK;
                        core_avl_read <= 1'b1;
                        bus <= B_READ;
                        issued <= 1'b1;
                    end else wait_count <= wait_count - 1'b1;
                end else begin
                    issued <= 1'b0;
                    if (rx == 32'hffff_ffff) wait_count <= RETRY_CYCLES;
                    else begin
                        word <= rx;
                        state <= S_ENABLE;
                    end
                end
            end
            S_ENABLE: if (bus_free) begin
                if (!issued) begin
                    tx <= 32'h0000_0001;
                    core_avl_address <= ADDR_ENABLE;
                    core_avl_writedata <= 8'h01;
                    core_avl_write <= 1'b1;
                    bus <= B_WRITE;
                    issued <= 1'b1;
                end else begin
                    issued <= 1'b0;
                    set_up <= 1'b1;
                    state <= S_READY;
                end
            end
            S_READY: begin
                if (step_sync[1] && !step_done) begin
                    homing <= 1'b0;
                    state <= S_LONG;
                end else if (home_sync[1] && !home_done) begin
                    homing <= 1'b1;
                    if (phase == 8'd0) state <= S_RELEASE;
                    else state <= S_LONG;
                end
            end
            // The step: low_count + 1, held STEP cycles from this write's start
            // to the next's, then low_count again.
            S_LONG: if (bus_free) begin
                write_word(longer);
                hold <= HOLD;
                state <= S_HOLD;
            end
            S_HOLD: begin
                if (hold == 8'd1) state <= S_SHORT;
                hold <= hold - 1'b1;
            end
            S_SHORT: begin
                // The bus is free: the first write and its gap ended a cycle ago.
                write_word(word);
                phase <= moved;
                state <= S_VERIFY;
            end
            S_VERIFY: if (bus_free) begin
                core_avl_address <= ADDR_CK;
                core_avl_read <= 1'b1;
                bus <= B_READ;
                state <= S_CHECK;
            end
            S_CHECK: if (bus_free) begin
                if (rx != word) read_wrong <= 1'b1;
                if (homing && phase != 8'd0) state <= S_LONG;
                else state <= S_RELEASE;
            end
            // Acknowledge, and wait for the request to go.
            S_RELEASE: begin
                if (homing) home_done <= 1'b1;
                else step_done <= 1'b1;
                if (homing ? !home_sync[1] : !step_sync[1]) begin
                    home_done <= 1'b0;
                    step_done <= 1'b0;
                    state <= S_READY;
                end
            end
            default: state <= S_LOCK;
        endcase

        if (!locked) begin
            state <= S_LOCK;
            bus <= B_IDLE;
            cyc <= 3'd0;
            set_up <= 1'b0;
            issued <= 1'b0;
            step_done <= 1'b0;
            home_done <= 1'b0;
            read_wrong <= 1'b0;
            core_avl_read <= 1'b0;
            core_avl_write <= 1'b0;
        end
    end
endmodule
