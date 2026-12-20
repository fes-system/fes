// SPDX-License-Identifier: GPL-2.0-or-later
// Two-to-one 128-bit Avalon-MM window arbiter for DE25 PR-slot personas that
// share slot_win_* between machine RAM/ROM/media (Port A: R/W single-beat) and
// raw-capture DDR writes (Port B: W-only single- or multi-beat bursts).
//
// Design rules for Agilex 5 PR partition hygiene:
//   - 100 MHz synchronous active-high reset (drive from slot_reset, not guest
//     warm/cold reset, so in-flight write responses stay tracked).
//   - Zero inline register initializers.
//   - Holds grant to Port B across all remaining beats of an active burst,
//     tolerating waitrequest stalls and mid-burst bubbles on b_win_write.
//   - Tracks one write response per accepted write burst (matching
//     fes_de25_pr_core_bridge) in a 32-entry 1-bit FIFO so
//     win_writeresponsevalid routes back to Port A or Port B in issue order.
module fes_pr_window_capture_arbiter #(
    parameter [0:0] A_PRIORITY = 1'b0
) (
    input  wire         clk,
    input  wire         reset,

    // Port A: Machine RAM/ROM/media client (read/write, single-beat)
    input  wire         a_hold_b,
    input  wire [27:0]  a_win_address,
    input  wire [7:0]   a_win_burstcount,
    input  wire         a_win_read,
    input  wire         a_win_write,
    input  wire [127:0] a_win_writedata,
    input  wire [15:0]  a_win_byteenable,
    output wire         a_win_waitrequest,
    output wire [127:0] a_win_readdata,
    output wire         a_win_readdatavalid,
    output wire         a_win_writeresponsevalid,

    // Port B: Raw-capture client (write-only, burst-capable)
    input  wire [27:0]  b_win_address,
    input  wire [7:0]   b_win_burstcount,
    input  wire         b_win_write,
    input  wire [127:0] b_win_writedata,
    input  wire [15:0]  b_win_byteenable,
    output wire         b_win_waitrequest,
    output wire         b_win_writeresponsevalid,

    // Shared downstream master -> PR slot boundary (fes_de25_pr_core_bridge)
    output wire [27:0]  win_address,
    output wire [7:0]   win_burstcount,
    output wire         win_read,
    output wire         win_write,
    output wire [127:0] win_writedata,
    output wire [15:0]  win_byteenable,
    input  wire         win_waitrequest,
    input  wire [127:0] win_readdata,
    input  wire         win_readdatavalid,
    input  wire         win_writeresponsevalid
);
    reg        last_grant;
    reg [7:0]  b_burst_rem;

    // 32-entry 1-bit write-response owner FIFO (0 = Port A, 1 = Port B).
    reg [31:0] wresp_fifo;
    reg [4:0]  wresp_wr_ptr;
    reg [4:0]  wresp_rd_ptr;
    reg [5:0]  wresp_count;

    wire wresp_full  = (wresp_count == 6'd32);
    wire wresp_empty = (wresp_count == 6'd0);
    wire wresp_head  = wresp_fifo[wresp_rd_ptr];

    wire a_req  = a_win_read || a_win_write;
    wire a_elig = a_req && !(a_win_write && wresp_full);
    wire b_active = (b_burst_rem != 8'd0);
    wire b_elig = b_active || (b_win_write && !wresp_full && !a_hold_b);

    wire sel_b = b_active ? 1'b1 :
                 (a_elig && b_elig) ? (A_PRIORITY ? 1'b0 : ~last_grant) :
                 b_elig;
    wire sel_a = b_active ? 1'b0 :
                 (a_elig && b_elig) ? (A_PRIORITY ? 1'b1 : last_grant) :
                 a_elig;

    wire [7:0] b_eff_burst = (b_win_burstcount == 8'd0) ? 8'd1 : b_win_burstcount;
    wire [7:0] a_eff_burst = (a_win_burstcount == 8'd0) ? 8'd1 : a_win_burstcount;

    assign win_address    = sel_b ? b_win_address    : a_win_address;
    assign win_burstcount = sel_b ? b_eff_burst      : a_eff_burst;
    assign win_read       = sel_a && a_win_read;
    assign win_write      = sel_b ? b_win_write      : (sel_a && a_win_write);
    assign win_writedata  = sel_b ? b_win_writedata  : a_win_writedata;
    assign win_byteenable = sel_b ? b_win_byteenable : a_win_byteenable;

    assign a_win_waitrequest = win_waitrequest || !sel_a;
    assign b_win_waitrequest = win_waitrequest || !sel_b;

    // Reads originate exclusively from Port A.
    assign a_win_readdata      = win_readdata;
    assign a_win_readdatavalid = win_readdatavalid;

    // Write responses route strictly in issue order.
    wire wresp_pop = win_writeresponsevalid && !wresp_empty;
    assign a_win_writeresponsevalid = wresp_pop && !wresp_head;
    assign b_win_writeresponsevalid = wresp_pop &&  wresp_head;

    wire a_accept = sel_a && !win_waitrequest && a_req;
    wire b_accept = sel_b && !win_waitrequest && b_win_write;
    wire a_wpush  = a_accept && a_win_write;
    wire b_wpush  = b_accept && !b_active;
    wire wresp_push = a_wpush || b_wpush;

    always @(posedge clk) begin
        if (reset) begin
            last_grant   <= 1'b0;
            b_burst_rem  <= 8'd0;
            wresp_fifo   <= 32'd0;
            wresp_wr_ptr <= 5'd0;
            wresp_rd_ptr <= 5'd0;
            wresp_count  <= 6'd0;
        end else begin
            if (a_accept) begin
                last_grant <= 1'b0;
            end else if (b_accept) begin
                last_grant <= 1'b1;
                if (!b_active) begin
                    b_burst_rem <= b_eff_burst - 8'd1;
                end else begin
                    b_burst_rem <= b_burst_rem - 8'd1;
                end
            end

            if (wresp_push) begin
                wresp_fifo[wresp_wr_ptr] <= b_wpush;
                wresp_wr_ptr <= wresp_wr_ptr + 5'd1;
            end
            if (wresp_pop) begin
                wresp_rd_ptr <= wresp_rd_ptr + 5'd1;
            end
            case ({wresp_push, wresp_pop})
                2'b10:   wresp_count <= wresp_count + 6'd1;
                2'b01:   wresp_count <= wresp_count - 6'd1;
                default: wresp_count <= wresp_count;
            endcase
        end
    end
endmodule
