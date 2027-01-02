// SPDX-License-Identifier: GPL-3.0-or-later
module tb_timer (
    input wire clk, cpu_clk, reset, run, ready, cpu_ack,
    input wire [255:0] cpu_reply,
    output wire idle, valid, cpu_request, cpu_store,
    output wire [20:0] cpu_line,
    output wire [56:0] word,
    output wire [255:0] cpu_payload,
    output wire [31:0] ticks, elapsed, post_data,
    output wire [23:0] post_addr,
    output wire blocked, waiting_swap, accepted, completed, executing,
    output wire [7:0] fault,
    output wire [12:0] number
);
    wire [31:0] status = 32'h0ffff03f;
    wire delivered = valid && ready && !word[56];
    wire delivered_swap = delivered && word[55:32] == 24'h128;
    fes_ia32_host dut (.clk,.cpu_clk,.reset,.run,.idle,.status,.delivered,.delivered_swap,.cpu_request,
        .cpu_store,.cpu_line,.cpu_payload,.cpu_ack,.cpu_reply,.valid,.word,.ready);
    assign executing = dut.stage == 3'd3; // EXECUTE in fes_ia32_host
    assign ticks = dut.ticks;
    assign elapsed = dut.elapsed;
    assign number = dut.number;
    assign post_data = dut.bar_data;
    assign post_addr = dut.bar_addr;
    assign completed = dut.completed;
    assign blocked = dut.posted && !dut.bar_ready;
    assign waiting_swap = dut.posted && dut.swap && !dut.bar_ready;
    assign accepted = dut.accepted;
    assign fault = dut.fault;
endmodule
