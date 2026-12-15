// SPDX-License-Identifier: GPL-3.0-or-later
// The SCC68070 timer: a free-running 16-bit reference timer T0 with a reload
// register, and two 16-bit registers T1 and T2 that each match T0, capture
// it, or count events on a pin. SCC68070 data sheet section 12.
//
// `tick` is one clk-wide pulse for each timer period, 96 CPU clocks on the
// part. The machine supplies it; nothing here counts clk.
//
// Registers, by word offset from $80002020 (high byte at the even address):
//   0  TSR | TCR      2  RRH | RRL      4  T0      6  T1      8  T2
// TSR bits are set by the timer and cleared by writing 1 to them.
//
// The data sheet leaves these open; the choices are marked CHOICE below.
//   - Reset values of every register: zero.
//   - "When T0 reaches FFFFH, OV is set and RR is loaded": the tick that
//     finds T0 at $FFFF loads RR, so a period is $10000 - RR ticks.
//   - The match is taken when T0 arrives at the register's value.
module fes_68070_timer (
    input  logic        clk,
    input  logic        reset,
    input  logic        tick,

    input  logic [3:1]  addr,
    input  logic        wr_hi, wr_lo,      // write the even-address byte, the odd-address byte
    input  logic [15:0] wdata,
    output logic [15:0] rdata,

    input  logic        t1_in, t2_in,
    output logic        t1_out, t2_out,
    output logic        t1_oe, t2_oe,      // the pin is an output: match mode
    output logic        irq                // one clk: a status bit was set
);
    logic [15:0] t0, reload;
    logic [15:0] tn [2];
    logic [7:0]  control;
    logic [6:0]  status;                   // TSR bits 15..9
    logic [1:0]  pin_q, out;

    wire [1:0] pin = {t2_in, t1_in};
    wire       overflow = tick && t0 == 16'hffff;
    wire [15:0] t0_next = overflow ? reload : t0 + 16'd1;   // CHOICE: period

    always_comb begin
        case (addr)
            3'd0: rdata = {status, 1'b0, control};
            3'd1: rdata = reload;
            3'd2: rdata = t0;
            3'd3: rdata = tn[0];
            3'd4: rdata = tn[1];
            default: rdata = 16'd0;
        endcase
    end

    assign {t2_out, t1_out} = out;
    assign t1_oe = control[5:4] == 2'b01;
    assign t2_oe = control[1:0] == 2'b01;

    always_ff @(posedge clk) begin
        logic [6:0] set;
        set = 7'd0;
        pin_q <= pin;
        if (tick) begin
            t0 <= t0_next;
            set[6] = overflow;
        end
        for (int n = 0; n < 2; n++) begin
            logic [1:0] mode, edges;
            logic event_seen;
            mode = n == 0 ? control[5:4] : control[1:0];
            edges = n == 0 ? control[7:6] : control[3:2];
            event_seen = (edges[0] && pin[n] && !pin_q[n]) || (edges[1] && !pin[n] && pin_q[n]);
            case (mode)
                2'b01: if (tick) begin
                    if (overflow) out[n] <= 1'b1;
                    if (t0_next == tn[n]) begin       // CHOICE: match on arrival
                        out[n] <= 1'b0;
                        set[5 - 3 * n] = 1'b1;
                    end
                end
                2'b10: if (event_seen) begin
                    tn[n] <= t0;
                    set[4 - 3 * n] = 1'b1;
                end
                2'b11: if (event_seen) begin
                    tn[n] <= tn[n] + 16'd1;
                    set[3 - 3 * n] = tn[n] == 16'hffff;
                end
                default: ;
            endcase
        end
        // A CPU write wins over the timer's own update of the same byte.
        if (wr_hi) case (addr)
            3'd1: reload[15:8] <= wdata[15:8];
            3'd2: t0[15:8] <= wdata[15:8];
            3'd3: tn[0][15:8] <= wdata[15:8];
            3'd4: tn[1][15:8] <= wdata[15:8];
            default: ;
        endcase
        if (wr_lo) case (addr)
            3'd0: control <= wdata[7:0];
            3'd1: reload[7:0] <= wdata[7:0];
            3'd2: t0[7:0] <= wdata[7:0];
            3'd3: tn[0][7:0] <= wdata[7:0];
            3'd4: tn[1][7:0] <= wdata[7:0];
            default: ;
        endcase
        status <= (status & ~(wr_hi && addr == 3'd0 ? wdata[15:9] : 7'd0)) | set;
        irq <= set != 7'd0;
        if (reset) begin                   // CHOICE: reset values
            t0 <= 16'd0;
            reload <= 16'd0;
            tn[0] <= 16'd0;
            tn[1] <= 16'd0;
            control <= 8'd0;
            status <= 7'd0;
            out <= 2'b00;
            irq <= 1'b0;
        end
    end
endmodule
