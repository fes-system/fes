// SPDX-License-Identifier: GPL-2.0-or-later
// Sets the RAM Tester's capture clock phase by relocking its own PLL.
//
// On the DE25's Agilex 5 HVIO I/O PLLs a live write to a C counter's
// counter_preset has no effect, and a live write to its phase_mux injects runt
// edges (cores/fes-common/rtl/clock/README.md). A phase that the PLL takes is a
// static one: the C counter starts from its preset and phase mux when the PLL
// leaves reset. So each step writes the counter's word, pulses the PLL reset
// (0x80[2]) and waits for the PLL to lock again. The capture clock has a PLL of
// its own for this; the machine clock, which this logic runs on, never stops.
//
// The HVIO core_avl bus moves one word in 5 cycles (bytes [7:0] to [31:24], then
// a commit cycle) and needs 5 idle cycles between transfers. A read's first
// cycle returns nothing, then the four bytes. For a while after a lock the bus
// ignores writes and reads all ones (fes_pll_reconfig_hvio.v), so after every
// lock this polls the counter's word until it reads back real, then enables
// writes again.
//
// initial_word is the counter's word as the PLL first locked; the requester
// splices its phase into that word. step_ack pulses once the PLL has locked
// with the new phase and the bus is ready again. mismatch latches when a word
// read back after a lock differs from the one written; timeout latches when a
// relock takes longer than LOCK_TIMEOUT cycles.
module fes_de25_capture_pll_phase #(
    parameter integer COUNTER_INDEX = 2,
    parameter integer RST_PULSE_CYCLES = 64,
    parameter integer LOCK_TIMEOUT = 1000000,
    parameter integer RETRY_CYCLES = 50000
) (
    input wire clk, reset_n,
    input wire pll_locked,
    output reg ready = 1'b0,
    output reg [31:0] initial_word = 32'd0,
    input wire step_req,
    input wire [2:0] phase_mux,
    input wire [7:0] counter_preset,
    output reg step_ack = 1'b0,
    output reg mismatch = 1'b0,
    output reg timeout = 1'b0,
    output reg [8:0] core_avl_address = 9'd0,
    output reg core_avl_read = 1'b0,
    output reg core_avl_write = 1'b0,
    output reg [7:0] core_avl_writedata = 8'd0,
    input wire [7:0] core_avl_readdata
);
    localparam [8:0] ADDR_ENABLE = 9'h010 >> 2;
    localparam [8:0] ADDR_CK = (9'h05C + COUNTER_INDEX * 4) >> 2;
    localparam [8:0] ADDR_RESET = 9'h080 >> 2;

    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] lock_sync = 2'b00;
    always @(posedge clk) lock_sync <= {lock_sync[0], pll_locked};
    wire locked = lock_sync[1];

    // The bus: one transfer at a time, then the idle gap.
    localparam [1:0] B_IDLE = 2'd0, B_WRITE = 2'd1, B_READ = 2'd2, B_GAP = 2'd3;
    reg [1:0] bus = B_IDLE;
    reg [2:0] cyc = 3'd0;
    reg [31:0] tx = 32'd0, rx = 32'd0;
    wire bus_free = bus == B_IDLE;

    // The sequence.
    localparam [3:0] S_LOCK = 4'd0, S_POLL = 4'd1, S_ENABLE = 4'd2, S_INITIAL = 4'd3, S_READY = 4'd4,
                     S_WORD = 4'd5, S_RESET_READ = 4'd6, S_RESET_SET = 4'd7, S_RESET_HOLD = 4'd8,
                     S_RESET_CLEAR = 4'd9, S_UNLOCK = 4'd10, S_RELOCK = 4'd11;
    reg [3:0] state = S_LOCK;
    reg [31:0] wait_count = 32'd0;
    reg [31:0] word = 32'd0;
    reg stepping = 1'b0;            // the lock that S_POLL waits for follows a step
    reg issued = 1'b0;              // this state's transfer has been started

    always @(posedge clk) begin
        step_ack <= 1'b0;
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
                ready <= 1'b0;
                issued <= 1'b0;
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
                    else state <= S_ENABLE;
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
                    state <= S_INITIAL;
                end
            end
            S_INITIAL: begin
                // rx holds the word S_POLL read: the first lock's is the
                // initial word; after a step it must be the word written.
                if (!stepping) initial_word <= rx;
                else begin
                    if (rx != word) mismatch <= 1'b1;
                    step_ack <= 1'b1;
                end
                stepping <= 1'b0;
                ready <= 1'b1;
                state <= S_READY;
            end
            S_READY: if (step_req && !step_ack) begin
                word <= {initial_word[31:22], phase_mux, counter_preset, initial_word[10:0]};
                ready <= 1'b0;
                stepping <= 1'b1;
                state <= S_WORD;
            end
            S_WORD: if (bus_free) begin
                if (!issued) begin
                    tx <= word;
                    core_avl_address <= ADDR_CK;
                    core_avl_writedata <= word[7:0];
                    core_avl_write <= 1'b1;
                    bus <= B_WRITE;
                    issued <= 1'b1;
                end else begin
                    issued <= 1'b0;
                    state <= S_RESET_READ;
                end
            end
            S_RESET_READ: if (bus_free) begin
                if (!issued) begin
                    core_avl_address <= ADDR_RESET;
                    core_avl_read <= 1'b1;
                    bus <= B_READ;
                    issued <= 1'b1;
                end else begin
                    issued <= 1'b0;
                    state <= S_RESET_SET;
                end
            end
            S_RESET_SET, S_RESET_CLEAR: if (bus_free) begin
                if (!issued) begin
                    tx <= state == S_RESET_SET ? rx | 32'd4 : rx & ~32'd4;
                    core_avl_address <= ADDR_RESET;
                    core_avl_writedata <= state == S_RESET_SET ? rx[7:0] | 8'd4 : rx[7:0] & ~8'd4;
                    core_avl_write <= 1'b1;
                    bus <= B_WRITE;
                    issued <= 1'b1;
                end else begin
                    issued <= 1'b0;
                    wait_count <= RST_PULSE_CYCLES;
                    state <= state == S_RESET_SET ? S_RESET_HOLD : S_UNLOCK;
                end
            end
            S_RESET_HOLD: begin
                if (wait_count == 32'd0) state <= S_RESET_CLEAR;
                else wait_count <= wait_count - 1'b1;
            end
            // The lock must fall (the reset took) and then rise again.
            S_UNLOCK, S_RELOCK: begin
                if (state == S_UNLOCK ? !locked : locked) begin
                    wait_count <= LOCK_TIMEOUT;
                    if (state == S_UNLOCK) state <= S_RELOCK;
                    else begin
                        wait_count <= 32'd0;
                        state <= S_POLL;
                    end
                end else if (wait_count == 32'd0) begin
                    timeout <= 1'b1;
                    wait_count <= 32'd0;
                    state <= S_POLL;
                end else wait_count <= wait_count - 1'b1;
            end
            default: state <= S_LOCK;
        endcase

        if (!reset_n) begin
            state <= S_LOCK;
            bus <= B_IDLE;
            cyc <= 3'd0;
            ready <= 1'b0;
            stepping <= 1'b0;
            issued <= 1'b0;
            mismatch <= 1'b0;
            timeout <= 1'b0;
            core_avl_read <= 1'b0;
            core_avl_write <= 1'b0;
        end
    end
endmodule
