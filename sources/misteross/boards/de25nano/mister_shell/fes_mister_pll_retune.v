// SPDX-License-Identifier: GPL-3.0-or-later
// fes.mister-shell 1.2: the core PLL, retuned in place.
//
// A core that retunes its PLL gets one Agilex 5 HVIO IOPLL with its
// reconfiguration port (gui_en_hvio_reconf), built at the start setting's
// counters. Every setting the port lists (fes/pll.toml) shares N and the
// charge-pump band of M (port.pll_counters), so a retune writes only M and
// the C counters, then resets and recalibrates the PLL (Agilex 5 Clocking and
// PLL User Guide 25.1.1, sections 6.2.2 and 6.3). This module, in the
// reference clock's domain, is that sequence and upstream's answer to it.
//
// The port: register word address = byte offset >> 2 (production silicon);
// a 32-bit write is five cycles of write with the bytes low first and a
// zero, a read five cycles of read whose last four bytes are the word low
// first, and five idle cycles follow each (as ../../../cores/fes-common/rtl/
// clock/fes_dps_hvio_avl.v, proven on DE25 silicon). Every write but the
// first enable is a read-modify-write of only the fields it sets.
//
// Once the IOPLL first locks, the module enables the registers and reads M
// and each C back: they must be the start setting's (`verified`), or the
// field layout is not what this module writes and it retunes nothing
// (`mismatch`). pll_cfg (sys/pll_cfg.v) then hands over requests: the K
// written since the last start, if any. A K that is the current setting's,
// or that no setting has, or no K at all, changes nothing (an unlisted K sets
// `unmatched`). Any other K retunes: `locked` falls, the fields are written,
// the PLL is reset and recalibrated, and `locked` rises once the IOPLL has
// held lock for HOLD reference clocks, as upstream's PLL drops lock while it
// retunes. The answer toggle goes back after that.
module fes_mister_pll_retune #(
    parameter SETTINGS = 2,
    parameter OUTPUTS = 1,
    parameter [127:0] K_TABLE = 128'd0,  // setting s's K in bits 32*s+31 to 32*s
    parameter [35:0] M_TABLE = 36'd0,    // setting s's M in bits 9*s+8 to 9*s
    parameter [251:0] C_TABLE = 252'd0,  // setting s's output o C in bits 9*(7*s+o)+8 to 9*(7*s+o)
    parameter HOLD = 1024
) (
    input  wire        clk,
    input  wire [63:0] reconfig_to_pll,
    output wire [63:0] reconfig_from_pll,
    input  wire        pll_locked,
    output wire        locked,
    output reg  [8:0]  avl_address = 9'd0,
    output reg         avl_read = 1'b0,
    output reg         avl_write = 1'b0,
    output reg  [7:0]  avl_writedata = 8'd0,
    input  wire [7:0]  avl_readdata
);
    // Register word addresses (byte offset >> 2) and fields.
    localparam [8:0] ENABLE = 9'h004, M_COUNTER = 9'h010, PERMIT_CAL = 9'h012, C0_COUNTER = 9'h017,
                     CAL_STATUS = 9'h016, RESET = 9'h020, CAL_REQUEST = 9'h022;
    localparam [31:0] M_MASK = 32'h9FF0_0000;      // bypass [31], total count [28:20]
    localparam [31:0] C_MASK = 32'hFF80_01FF;      // odd [31], low [30:23], bypass [8], high [7:0]
    localparam [31:0] CAL_STATUS_MASK = 32'h0020_0080, PERMIT_BIT = 32'h0000_4000,
                      RESET_BIT = 32'h0000_0004, REQUEST_BIT = 32'h0000_0800;

    function [31:0] m_field(input [8:0] m);
        m_field = {3'b000, m, 20'd0};
    endfunction
    function [31:0] c_field(input [8:0] c);
        // high = ceil(c / 2), low = floor(c / 2), odd division for an odd c.
        c_field = {c[0], c[8:1], 14'd0, 1'b0, c[8:1] + {7'd0, c[0]}};
    endfunction

    reg [1:0] request_sync = 2'b00;
    reg [1:0] lock_sync = 2'b00;
    reg answer = 1'b0;
    reg [1:0] current = 2'd0, target = 2'd0;
    reg retuning = 1'b0;
    // Bench-visible states (nothing reads them in a build).
    reg verified /*verilator public_flat_rd*/ = 1'b0;
    reg mismatch /*verilator public_flat_rd*/ = 1'b0;
    reg unmatched /*verilator public_flat_rd*/ = 1'b0;

    wire [31:0] k = reconfig_to_pll[31:0];
    wire k_written = reconfig_to_pll[33];
    reg found;
    reg [1:0] match;
    integer i;
    always @* begin
        found = 1'b0;
        match = 2'd0;
        for (i = 0; i < SETTINGS; i = i + 1)
            if (!found && K_TABLE[32 * i +: 32] == k) begin
                found = 1'b1;
                match = i[1:0];
            end
    end

    // The core's locked and pll_cfg's are registers of their own, each from the
    // synchronised lock: the core's is the one register the shell's
    // constraints name as asynchronous (mister-shell-clocks.sdc), and
    // pll_cfg's, in this clock's domain as upstream clocks pll_cfg, stays timed.
    reg locked_q = 1'b0, cfg_locked = 1'b0;
    assign locked = locked_q;
    assign reconfig_from_pll = {62'd0, cfg_locked, answer};

    // The program: its steps, each an operation on one register.
    localparam [1:0] OP_WRITE = 2'd0, OP_CHECK = 2'd1, OP_MODIFY = 2'd2, OP_LOCK = 2'd3;
    localparam [4:0] STEPS_CHECK = 5'd2 + OUTPUTS[4:0];       // enable, M, each C
    localparam [4:0] STEPS_RETUNE = 5'd9 + OUTPUTS[4:0];      // see below
    reg running = 1'b0, checking = 1'b0;
    reg [4:0] step = 5'd0;
    reg [1:0] op;
    reg [8:0] address;
    reg [31:0] mask, value;
    always @* begin
        op = OP_MODIFY;
        address = M_COUNTER;
        mask = 32'd0;
        value = 32'd0;
        if (checking) begin
            if (step == 5'd0) begin
                op = OP_WRITE; address = ENABLE; value = 32'd1;
            end else if (step == 5'd1) begin
                op = OP_CHECK; address = M_COUNTER; mask = M_MASK; value = m_field(M_TABLE[8:0]);
            end else begin
                op = OP_CHECK; address = C0_COUNTER + {4'd0, step} - 9'd2; mask = C_MASK;
                value = c_field(C_TABLE[9 * ({4'd0, step} - 9'd2) +: 9]);
            end
        end else if (step == 5'd0) begin
            address = CAL_STATUS; mask = CAL_STATUS_MASK;
        end else if (step == 5'd1) begin
            address = PERMIT_CAL; mask = PERMIT_BIT; value = PERMIT_BIT;
        end else if (step == 5'd2) begin
            address = M_COUNTER; mask = M_MASK; value = m_field(M_TABLE[9 * target +: 9]);
        end else if (step < 5'd3 + OUTPUTS[4:0]) begin
            address = C0_COUNTER + {4'd0, step} - 9'd3; mask = C_MASK;
            value = c_field(C_TABLE[9 * (7 * target + {4'd0, step} - 9'd3) +: 9]);
        end else case (step - OUTPUTS[4:0])
            5'd3: begin address = RESET; mask = RESET_BIT; value = RESET_BIT; end
            5'd4: begin address = RESET; mask = RESET_BIT; end
            5'd5: begin address = CAL_REQUEST; mask = REQUEST_BIT; value = REQUEST_BIT; end
            5'd6: op = OP_LOCK;
            5'd7: begin address = CAL_REQUEST; mask = REQUEST_BIT; end
            default: begin address = PERMIT_CAL; mask = PERMIT_BIT; end
        endcase
    end

    // One register transfer at a time: phase 0 read (for a check or modify),
    // phase 1 write, each followed by its idle cycles.
    localparam [2:0] IDLE = 3'd0, READ = 3'd1, WRITE = 3'd2, GAP = 3'd3, LOCK = 3'd4;
    reg [2:0] state = IDLE;
    reg [2:0] cycle = 3'd0;
    reg wrote = 1'b0;
    reg [31:0] word = 32'd0;
    reg [15:0] count = 16'd0;

    always @(posedge clk) begin
        request_sync <= {request_sync[0], reconfig_to_pll[32]};
        lock_sync <= {lock_sync[0], pll_locked};
        locked_q <= lock_sync[1] && !retuning;
        cfg_locked <= lock_sync[1] && !running;
        case (state)
            IDLE: if (running) begin
                cycle <= 3'd0;
                wrote <= 1'b0;
                avl_address <= address;
                if (op == OP_LOCK) begin
                    count <= 16'd0;
                    state <= LOCK;
                end else if (op == OP_WRITE) begin
                    word <= value;
                    avl_writedata <= value[7:0];
                    avl_write <= 1'b1;
                    wrote <= 1'b1;
                    state <= WRITE;
                end else begin
                    avl_read <= 1'b1;
                    state <= READ;
                end
            end
            READ: begin
                case (cycle)
                    3'd1: word[7:0] <= avl_readdata;
                    3'd2: word[15:8] <= avl_readdata;
                    3'd3: word[23:16] <= avl_readdata;
                    3'd4: word[31:24] <= avl_readdata;
                    default: ;
                endcase
                if (cycle == 3'd4) begin
                    avl_read <= 1'b0;
                    cycle <= 3'd0;
                    state <= GAP;
                end else begin
                    cycle <= cycle + 3'd1;
                end
            end
            WRITE: if (cycle == 3'd4) begin
                avl_write <= 1'b0;
                avl_writedata <= 8'd0;
                cycle <= 3'd0;
                state <= GAP;
            end else begin
                cycle <= cycle + 3'd1;
                case (cycle)
                    3'd0: avl_writedata <= word[15:8];
                    3'd1: avl_writedata <= word[23:16];
                    3'd2: avl_writedata <= word[31:24];
                    default: avl_writedata <= 8'd0;
                endcase
            end
            GAP: if (cycle == 3'd4) begin
                cycle <= 3'd0;
                if (op == OP_MODIFY && !wrote) begin
                    word <= (word & ~mask) | (value & mask);
                    avl_writedata <= (word[7:0] & ~mask[7:0]) | (value[7:0] & mask[7:0]);
                    avl_write <= 1'b1;
                    wrote <= 1'b1;
                    state <= WRITE;
                end else begin
                    if (op == OP_CHECK && (word & mask) != value) mismatch <= 1'b1;
                    state <= IDLE;
                    if (step == (checking ? STEPS_CHECK : STEPS_RETUNE) - 5'd1) begin
                        running <= 1'b0;
                        step <= 5'd0;
                        if (checking) begin
                            checking <= 1'b0;
                            verified <= !mismatch && !(op == OP_CHECK && (word & mask) != value);
                        end else begin
                            current <= target;
                            retuning <= 1'b0;
                            answer <= !answer;
                        end
                    end else begin
                        step <= step + 5'd1;
                    end
                end
            end else begin
                cycle <= cycle + 3'd1;
            end
            // The PLL relocks: lock must hold for HOLD clocks running.
            LOCK: begin
                count <= lock_sync[1] ? count + 16'd1 : 16'd0;
                if (count == HOLD[15:0]) begin
                    step <= step + 5'd1;
                    state <= IDLE;
                end
            end
            default: state <= IDLE;
        endcase

        // The first lock starts the check; requests wait for it.
        if (state == IDLE && !running && !verified && !mismatch && !checking && lock_sync[1]) begin
            checking <= 1'b1;
            running <= 1'b1;
            step <= 5'd0;
        end else if (state == IDLE && !running && !checking && request_sync[1] != answer
                     && (verified || mismatch)) begin
            if (!k_written || !verified || (found && match == current)) begin
                answer <= !answer;
            end else if (!found) begin
                unmatched <= 1'b1;
                answer <= !answer;
            end else begin
                target <= match;
                retuning <= 1'b1;
                running <= 1'b1;
                step <= 5'd0;
            end
        end
    end
endmodule
