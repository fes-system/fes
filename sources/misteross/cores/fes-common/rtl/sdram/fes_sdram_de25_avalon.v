// SPDX-License-Identifier: GPL-2.0-or-later
// fes_sdram_de25 behind fes_de25_sdram's Avalon-MM port, so a DE25 client of
// the old controller moves to the shared one without changing its side.
//
// - Addresses are bytes; the controller takes address[26:1], halfwords. Bit
//   26 picks the chip; below it the controller's {row, bank, column} order,
//   so a linear stream fills a row in each bank in turn.
// - A read burst of N beats is N controller requests at consecutive
//   halfwords. waitrequest stays high until the last of them is accepted;
//   the data returns in order on readdatavalid.
// - A write burst is N write beats; the first carries the address and
//   burstcount, later beats only data. A read waits while a write burst is
//   open, as before. writeresponsevalid pulses once per burst, a clock after
//   the controller issues the burst's last column command, when the chip has
//   sampled its data.
// - initialized is the controller's ready. response is always OKAY.
// - reset_n low resets the controller and this wrapper on the next clock.
// - cap_clk is the PHY's read-capture clock, CAPTURE_PS after clk; a client
//   at the old controller's timing ties it to ~clk with the defaults.
// - SWEEP=1 puts fes_sdram_de25_sweep in place of fes_sdram_de25: the read
//   sample is cap_clock clocks plus cap_phase steps after the READ, and the
//   caller moves cap_clk to match (READ_SAMPLE_PS and CAPTURE_PS unused).
//   With SWEEP=0 cap_phase and cap_clock are unused.
module fes_sdram_de25_avalon #(
    parameter integer CLK_PS = 19148,
    parameter integer CAS = 2,
    // The PHY's read sample and capture phase (fes_sdram_de25).
    parameter integer READ_SAMPLE_PS = CLK_PS,
    parameter integer CAPTURE_PS = CLK_PS / 2,
    // The chips' power-up wait in controller clocks (at least 100 us).
    parameter integer POWERUP_CYCLES = 10000,
    parameter integer OPEN_ROW = 1,
    parameter integer SWEEP = 0,
    parameter integer PHASE_STEPS = 240,
    parameter integer CLOCK_MIN = 2,
    parameter integer CLOCK_MAX = 3
) (
    input wire clk, cap_clk, reset_n,
    input wire [7:0] cap_phase,
    input wire [3:0] cap_clock,
    input wire [31:0] address,
    input wire [4:0] burstcount,
    input wire read, write,
    input wire [15:0] writedata,
    input wire [1:0] byteenable,
    output wire waitrequest,
    output wire [15:0] readdata,
    output wire readdatavalid,
    output reg writeresponsevalid = 1'b0,
    output wire [1:0] response,
    output wire initialized,
    output wire dram_clk,
    output wire dram_cke,
    output wire [12:0] dram_addr,
    output wire [1:0] dram_ba, dram_cs_n, dram_dqm,
    output wire dram_ras_n, dram_cas_n, dram_we_n,
    input wire [15:0] dq_i,
    output wire [15:0] dq_o,
    output wire dq_oe
);
    wire reset = !reset_n;
    wire ready, req_ready, wr_ack;
    // Beats of the open read burst still to request, and their address.
    reg [4:0] read_left = 5'd0;
    reg [25:0] read_next = 26'd0;
    // Beats of the open write burst still to come, and their address.
    reg [4:0] write_left = 5'd0;
    reg [25:0] write_next = 26'd0;
    // Accepted writes whose column command has not issued, oldest in bit 0:
    // 1 where the write ends its burst. The controller holds at most two
    // requests, so four places are enough.
    reg [3:0] last_beat = 4'd0;
    reg [2:0] writes_waiting = 3'd0;

    wire bursting = read_left != 5'd0;
    wire take = ready && req_ready && !bursting && !(read && write_left != 5'd0);
    assign waitrequest = !take;
    wire accept_read = read && take;
    wire accept_write = write && !read && take;
    wire req_valid = bursting || accept_read || accept_write;
    wire req_write = !bursting && accept_write;
    wire [25:0] req_addr = bursting ? read_next :
                           accept_write && write_left != 5'd0 ? write_next : address[26:1];
    wire ends_burst = write_left != 5'd0 ? write_left == 5'd1 : burstcount <= 5'd1;

    generate
        if (SWEEP) begin : sweep
            fes_sdram_de25_sweep #(
                .CLK_PS(CLK_PS), .CAS(CAS), .OPEN_ROW(OPEN_ROW), .BANK_LOW(OPEN_ROW ? 0 : 1),
                .T_INIT_PS(POWERUP_CYCLES * CLK_PS), .PHASE_STEPS(PHASE_STEPS),
                .CLOCK_MIN(CLOCK_MIN), .CLOCK_MAX(CLOCK_MAX)
            ) phy (
                .clk(clk), .cap_clk(cap_clk), .reset(reset), .cap_phase(cap_phase),
                .cap_clock(cap_clock), .ready(ready),
                .req_valid(req_valid), .req_ready(req_ready), .req_write(req_write),
                .req_addr(req_addr), .req_wdata(writedata), .req_be(byteenable),
                .rd_valid(readdatavalid), .rd_data(readdata), .wr_ack(wr_ack),
                .stop(1'b0), .busy(),
                .dram_clk(dram_clk), .dram_cke(dram_cke), .dram_addr(dram_addr), .dram_ba(dram_ba),
                .dram_cs_n(dram_cs_n), .dram_dqm(dram_dqm), .dram_ras_n(dram_ras_n),
                .dram_cas_n(dram_cas_n), .dram_we_n(dram_we_n),
                .dq_i(dq_i), .dq_o(dq_o), .dq_oe(dq_oe)
            );
        end else begin : fixed
            fes_sdram_de25 #(
                .CLK_PS(CLK_PS), .CAS(CAS), .OPEN_ROW(OPEN_ROW), .BANK_LOW(OPEN_ROW ? 0 : 1),
                .T_INIT_PS(POWERUP_CYCLES * CLK_PS), .READ_SAMPLE_PS(READ_SAMPLE_PS), .CAPTURE_PS(CAPTURE_PS)
            ) phy (
                .clk(clk), .cap_clk(cap_clk), .reset(reset), .ready(ready),
                .req_valid(req_valid), .req_ready(req_ready), .req_write(req_write),
                .req_addr(req_addr), .req_wdata(writedata), .req_be(byteenable),
                .rd_valid(readdatavalid), .rd_data(readdata), .wr_ack(wr_ack),
                .stop(1'b0), .refresh_allow(1'b1), .refresh_owed(), .busy(),
                .dram_clk(dram_clk), .dram_cke(dram_cke), .dram_addr(dram_addr), .dram_ba(dram_ba),
                .dram_cs_n(dram_cs_n), .dram_dqm(dram_dqm), .dram_ras_n(dram_ras_n),
                .dram_cas_n(dram_cas_n), .dram_we_n(dram_we_n),
                .dq_i(dq_i), .dq_o(dq_o), .dq_oe(dq_oe)
            );
        end
    endgenerate
    assign initialized = ready;
    assign response = 2'b00;

    // The write the controller just issued, before this clock's pushes.
    wire [2:0] waiting_after_ack = writes_waiting - (wr_ack ? 3'd1 : 3'd0);
    always @(posedge clk) begin
        writeresponsevalid <= wr_ack && last_beat[0];
        if (accept_read) begin
            read_left <= burstcount > 5'd1 ? burstcount - 5'd1 : 5'd0;
            read_next <= address[26:1] + 1'b1;
        end else if (bursting && req_ready) begin
            read_left <= read_left - 1'b1;
            read_next <= read_next + 1'b1;
        end
        if (accept_write) begin
            write_left <= write_left != 5'd0 ? write_left - 1'b1 :
                          burstcount > 5'd1 ? burstcount - 5'd1 : 5'd0;
            write_next <= req_addr + 1'b1;
        end
        // Retire the issued write, then queue the accepted one behind the rest.
        last_beat <= (wr_ack ? last_beat >> 1 : last_beat) |
                     (accept_write && ends_burst ? 4'd1 << waiting_after_ack : 4'd0);
        writes_waiting <= waiting_after_ack + (accept_write ? 3'd1 : 3'd0);
        if (reset) begin
            read_left <= 5'd0;
            write_left <= 5'd0;
            last_beat <= 4'd0;
            writes_waiting <= 3'd0;
            writeresponsevalid <= 1'b0;
        end
    end
endmodule
