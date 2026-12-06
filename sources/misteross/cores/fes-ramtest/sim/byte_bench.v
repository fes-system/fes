// SPDX-License-Identifier: GPL-2.0-or-later
// Controller-level byte-lane, timeout and stop checks without a video or CPU
// shell: the preflight, fes_sdram_de10 and a timing-checking chip at one rate.
module byte_bench (
    input wire clk, reset, stop, stall_ack,
    output wire pass, fail, stopped, timed_out,
    output wire [7:0] completed,
    output wire [15:0] checks,
    output wire [25:0] fault_addr,
    output wire [2:0] fault_step,
    output wire [1:0] fault_be,
    output wire [15:0] fault_payload, fault_expect, fault_got,
    output reg [31:0] refresh_masked_writes = 32'd0,
    output reg [1:0] high_rows_seen = 2'd0,
    output wire [31:0] violations
);
    localparam integer MHZ = `RAM_MHZ;
    localparam integer CLK_PS =
        MHZ == 50 ? 20000 : MHZ == 100 ? 10000 : MHZ == 120 ? 8333 :
        MHZ == 133 ? 7500 : MHZ == 143 ? 7000 : MHZ == 167 ? 6000 : 0;
    localparam integer CAS = CLK_PS >= 10000 ? 2 : 3;
    // When the pad samples a read word after its launch edge (top.v's table),
    // the one the controller is built for, which differs only in a negative
    // control, and the capture phase that follows from it.
    localparam integer READ_SAMPLE_PS =
        MHZ == 50 ? 19167 : MHZ == 100 ? 14167 : MHZ == 120 ? 13194 :
        MHZ == 133 ? 12812 : MHZ == 143 ? 12542 : MHZ == 167 ? 12000 : 0;
    parameter integer PHY_READ_SAMPLE_PS = READ_SAMPLE_PS;
    localparam integer CAPTURE_PS = (((2 * CAS + 1) * CLK_PS) / 2 + PHY_READ_SAMPLE_PS) % CLK_PS;
    // The board model holds the chip's word one clock, centred on the table's
    // sample time, to the half clock at or before it. It checks the capture
    // edge and read depth; the window itself is checked by timing analysis.
    localparam integer BOARD_HALF_CLOCKS = (2 * READ_SAMPLE_PS - CLK_PS) / CLK_PS;
    // The capture clock to the nearest half clock at or before its phase.
    wire cap_clk = 2 * CAPTURE_PS >= CLK_PS ? ~clk : clk;
    wire start, write, done, rd_valid, wr_ack, req_ready, ready;
    wire [25:0] addr;
    wire [15:0] wdata, rdata;
    wire [1:0] be;
    wire pin_clk, cke, ncs, nras, ncas, nwe;
    wire [1:0] ba;
    wire [12:0] a;
    wire [15:0] dq, chip_dq;
    wire chip_drive;
    reg sent = 1'b0;
    always @(posedge clk)
        if (reset || !start) sent <= 1'b0;
        else if (start && req_ready) sent <= 1'b1;
    assign done = rd_valid || wr_ack;
    sdram_byte_lane lane (
        .clk(clk), .reset(reset), .stop(stop), .ready(ready), .start(start), .write(write),
        .addr(addr), .wdata(wdata), .byte_enable(be), .done(done && !stall_ack), .rdata(rdata),
        .pass(pass), .fail(fail), .stopped(stopped), .timed_out(timed_out),
        .completed(completed), .checks(checks), .fault_addr(fault_addr), .fault_step(fault_step),
        .fault_be(fault_be), .fault_payload(fault_payload), .fault_expect(fault_expect), .fault_got(fault_got)
    );
    fes_sdram_de10 #(.CLK_PS(CLK_PS), .CAS(CAS), .READ_SAMPLE_PS(PHY_READ_SAMPLE_PS),
                     .CAPTURE_PS(CAPTURE_PS)) controller (
        .clk(clk), .cap_clk(cap_clk), .reset(reset), .ready(ready),
        .req_valid(start && !sent), .req_ready(req_ready), .req_write(write),
        .req_addr(addr), .req_wdata(wdata), .req_be(be),
        .rd_valid(rd_valid), .rd_data(rdata), .wr_ack(wr_ack), .stop(1'b0), .busy(),
        .SDRAM_CLK(pin_clk), .SDRAM_CKE(cke), .SDRAM_nCS(ncs), .SDRAM_nRAS(nras),
        .SDRAM_nCAS(ncas), .SDRAM_nWE(nwe), .SDRAM_DQML(), .SDRAM_DQMH(),
        .SDRAM_BA(ba), .SDRAM_A(a), .SDRAM_DQ(dq)
    );
    fes_sdram_chip #(
        .CLK_PS(CLK_PS), .T_RCD_PS(21000), .T_RP_PS(21000), .T_RAS_PS(42000),
        .T_RC_PS(63000), .T_RRD_PS(14000), .T_WR_PS(14000), .T_RFC_PS(63000),
        .T_MRD_PS(14000), .T_MRD_CK(0), .T_INIT_PS(200000000), .T_REFI_PS(7812500),
        .INIT_ORDER(1)
    ) chip (
        .clk(pin_clk), .cke(cke), .cs_n(ncs), .ras_n(nras), .cas_n(ncas), .we_n(nwe),
        .ba(ba), .a(a), .dqm(a[12:11]), .dq_in(dq), .dq_in_oe(controller.dq_oe_p),
        .fault(4'd0), .dq_out(chip_dq), .drive(chip_drive), .violations(violations),
        .refreshes(), .activates(), .columns()
    );
    wire [15:0] board_dq;
    wire board_drive;
    sdram_board_return #(.HALF_CLOCKS(BOARD_HALF_CLOCKS)) board (
        .clk(clk), .chip_dq(chip_dq), .chip_drive(chip_drive), .fpga_drive(controller.dq_oe_p),
        .bus(dq), .dq(board_dq), .drive(board_drive)
    );
    assign dq = board_drive ? board_dq : 16'hzzzz;
    // Shared-pin and refresh coverage, from the pins as the chip samples them.
    reg [12:0] open_row [0:3];
    reg refreshed = 1'b0;
    always @(posedge pin_clk)
        if (cke && !ncs) begin
            case ({nras, ncas, nwe})
                3'b001: refreshed <= 1'b1;
                3'b011: open_row[ba] <= a;
                3'b100: begin
                    high_rows_seen <= high_rows_seen | open_row[ba][12:11];
                    if (a[11] != a[12] && refreshed)
                        refresh_masked_writes <= refresh_masked_writes + 32'd1;
                    refreshed <= 1'b0;
                end
                default: begin
                end
            endcase
        end
endmodule
