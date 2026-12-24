// SPDX-License-Identifier: GPL-2.0-or-later
// SCRATCH, never for a release. Says over one serial wire (115200 baud 8N1)
// what two chained PLLs and the sequencers in front of them do: lines "P=" and
// eight hex digits, [30:29] which line, [28:0] what it says.
//   line 0  [28:24] the lowest active state of fes_pll_reconfig_hvio, 31 = none
//           [23:22] how many of its states are active: 0, 1, 2 = more
//           [21:19] fes_clock_cascade_ctrl's state, 7 = none or several
//           [18] the first PLL's lock, [17] the second one's, [16] s1_ready,
//           [15] init_done, [14] lock_timeout, [13] the first PLL's clock runs,
//           [12:11] the second one's first two clocks run, [10] the register
//           port is idle, [9] its last read was all ones,
//           [8:5] recalibrations asked for, [4:2] rises of the second PLL's
//           lock, [1:0] rises of the first one's
//   line 1  [28:15] CLK_50M periods / 256 to the first PLL's first lock,
//           [14:1] periods / 4096 to the second one's, [0] the second one's reset
//   line 2  [28:21] reads of all ones, [20:19] calibration statuses 0x58[21,7]
//           as last read, [18] reset 0x80[2], [17] permit 0x48[14],
//           [16] request 0x88[11], [15] permit after the attempt,
//           [14:0] periods / 64 until `hold` ended for the first time
// Everything counts from the end of the configuration and stops at its top.
// `hold` only keeps the serial line quiet.
module fes_pll_diag #(
    parameter integer CLOCK_HZ = 50_000_000,
    parameter integer BAUD = 115_200,
    parameter integer FIRST_CYCLES = 5_000_000, // before the first set of lines
    parameter integer GAP_CYCLES = 50_000_000   // between two sets of lines
) (
    input  wire        clk,
    input  wire        hold,
    input  wire [4:0]  casc,
    input  wire [25:0] fsm,
    input  wire        s1_ready, s2_rst, lock1, lock2, init_done, lock_timeout, port_idle, all_ones,
    input  wire [7:0]  tries, ones,
    input  wire [5:0]  found,
    input  wire        s1_clk,
    input  wire [1:0]  out_clk,
    output reg         txd = 1'b1
);
    // `hold` drives no reset and no enable here itself, and neither of these two does both (LNT-30010).
    (* preserve, dont_merge *) reg quiet = 1'b1, over = 1'b0;
    always @(posedge clk) begin
        quiet <= hold;
        over <= !hold;
    end

    // ------------------------------------------------------ do the clocks run
    reg [11:0] count_s1 = 12'd0, count_o0 = 12'd0, count_o1 = 12'd0;
    always @(posedge s1_clk)     count_s1 <= count_s1 + 12'd1;
    always @(posedge out_clk[0]) count_o0 <= count_o0 + 12'd1;
    always @(posedge out_clk[1]) count_o1 <= count_o1 + 12'd1;
    (* preserve, dont_merge *) reg top_s1 = 1'b0, top_o0 = 1'b0, top_o1 = 1'b0;
    always @(posedge s1_clk)     top_s1 <= count_s1[11];
    always @(posedge out_clk[0]) top_o0 <= count_o0[11];
    always @(posedge out_clk[1]) top_o1 <= count_o1[11];
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] diag_sync_s1 = 2'b00;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] diag_sync_o0 = 2'b00;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] diag_sync_o1 = 2'b00;
    reg [2:0] was = 3'd0, moved = 3'd0, alive = 3'd0;
    reg [16:0] window = 17'd0;
    wire [2:0] top = {diag_sync_s1[1], diag_sync_o0[1], diag_sync_o1[1]};
    always @(posedge clk) begin
        diag_sync_s1 <= {diag_sync_s1[0], top_s1};
        diag_sync_o0 <= {diag_sync_o0[0], top_o0};
        diag_sync_o1 <= {diag_sync_o1[0], top_o1};
        was <= top;
        window <= window + 17'd1;
        if (window == 17'd0) begin
            alive <= moved;
            moved <= top ^ was;
        end else moved <= moved | (top ^ was);
    end

    // --------------------------------------------------- the counts and times
    reg [25:0] ticks = 26'd0;
    reg [14:0] start = 15'd0;
    reg [13:0] first1 = 14'd0, first2 = 14'd0;
    reg begun = 1'b0, had1 = 1'b0, had2 = 1'b0, lock1_d = 1'b0, lock2_d = 1'b0;
    reg [2:0] rises2 = 3'd0;
    reg [1:0] rises1 = 2'd0;
    always @(posedge clk) begin
        if (!(&ticks)) ticks <= ticks + 26'd1;
        begun <= begun | over;
        if (!begun) start <= |ticks[25:21] ? 15'h7fff : ticks[20:6];
        lock1_d <= lock1;
        lock2_d <= lock2;
        had1 <= had1 | lock1;
        had2 <= had2 | lock2;
        if (!had1) first1 <= |ticks[25:22] ? 14'h3fff : ticks[21:8];
        if (!had2) first2 <= ticks[25:12];
        if (lock1 && !lock1_d && !(&rises1)) rises1 <= rises1 + 2'd1;
        if (lock2 && !lock2_d && !(&rises2)) rises2 <= rises2 + 3'd1;
    end
    reg [1:0] active;
    reg [4:0] lowest;
    reg [2:0] stage;
    integer i;
    always @* begin
        active = 2'd0;
        lowest = 5'd31;
        for (i = 25; i >= 0; i = i - 1)
            if (fsm[i]) begin
                active = active == 2'd0 ? 2'd1 : 2'd2;
                lowest = i[4:0];
            end
        case (casc)
            5'b00001: stage = 3'd0;
            5'b00010: stage = 3'd1;
            5'b00100: stage = 3'd2;
            5'b01000: stage = 3'd3;
            5'b10000: stage = 3'd4;
            default:  stage = 3'd7;
        endcase
    end
    reg [1:0] line = 2'd0;
    reg [30:0] word;
    always @* begin
        case (line)
            2'd0: word = {2'd0, lowest, active, stage, lock1, lock2, s1_ready, init_done, lock_timeout, alive, port_idle, all_ones,
                          |tries[7:4] ? 4'd15 : tries[3:0], rises2, rises1};
            2'd1: word = {2'd1, first1, first2, s2_rst};
            default: word = {2'd2, ones, found, start};
        endcase
    end

    // -------------------------------------------------------------- the line
    function [7:0] hexc;
        input [3:0] n;
        hexc = n < 4'd10 ? 8'h30 + {4'd0, n} : 8'h57 + {4'd0, n};
    endfunction
    localparam integer DIVISOR = CLOCK_HZ / BAUD;
    localparam [31:0] LAST_TICK = DIVISOR - 1, LAST_GAP = GAP_CYCLES - 1, FIRST_GAP = GAP_CYCLES - FIRST_CYCLES;
    reg [30:0] held = 31'd0;
    reg [3:0]  char = 4'd0;                      // 0 "P", 1 "=", 2..9 digits, 10 newline
    reg [3:0]  bit_index = 4'd0;                 // 0 start, 1..8 data, 9 stop
    reg [15:0] tick = 16'd0;
    reg [31:0] gap = 32'd0;
    reg        sending = 1'b0;
    reg [7:0]  now;
    always @* begin
        case (char)
            4'd0: now = 8'h50;
            4'd1: now = 8'h3d;
            4'd2: now = hexc({1'b0, held[30:28]});
            4'd3: now = hexc(held[27:24]);
            4'd4: now = hexc(held[23:20]);
            4'd5: now = hexc(held[19:16]);
            4'd6: now = hexc(held[15:12]);
            4'd7: now = hexc(held[11:8]);
            4'd8: now = hexc(held[7:4]);
            4'd9: now = hexc(held[3:0]);
            default: now = 8'h0a;
        endcase
    end
    always @(posedge clk) begin
        if (quiet) begin
            txd <= 1'b1;
            sending <= 1'b0;
            gap <= FIRST_GAP;
            line <= 2'd0;
            char <= 4'd0;
            bit_index <= 4'd0;
            tick <= 16'd0;
        end else if (!sending) begin
            txd <= 1'b1;
            if (gap >= LAST_GAP) begin
                gap <= 32'd0;
                held <= word;
                sending <= 1'b1;
            end else gap <= gap + 32'd1;
        end else begin
            txd <= bit_index == 4'd0 ? 1'b0 : bit_index == 4'd9 ? 1'b1 : now[bit_index - 4'd1];
            if (tick < LAST_TICK[15:0]) tick <= tick + 16'd1;
            else begin
                tick <= 16'd0;
                if (bit_index != 4'd9) bit_index <= bit_index + 4'd1;
                else begin
                    bit_index <= 4'd0;
                    if (char != 4'd10) char <= char + 4'd1;
                    else begin
                        char <= 4'd0;
                        line <= line == 2'd2 ? 2'd0 : line + 2'd1;
                        sending <= 1'b0;
                        // The next line follows at once, the next set after the gap.
                        gap <= line == 2'd2 ? 32'd0 : LAST_GAP;
                    end
                end
            end
        end
    end
endmodule
