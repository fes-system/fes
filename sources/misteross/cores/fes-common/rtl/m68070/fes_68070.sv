// SPDX-License-Identifier: GPL-3.0-or-later
// The SCC68070 as one part: the CPU engine with its on-chip side. The bus is
// fes_68070_cpu's, less what the on-chip registers and autovectors answer.
// See README.md beside this file.
module fes_68070 (
    input  logic        clk,
    input  logic        reset,

    output logic        bus_req,
    output logic        bus_we,
    output logic        bus_word,
    output logic [31:0] bus_addr,
    output logic [15:0] bus_wdata,
    output logic [2:0]  bus_fc,
    output logic        bus_lock,
    input  logic        bus_ack,
    input  logic        bus_err,
    input  logic [15:0] bus_rdata,
    input  logic        bus_avec,

    input  logic        in2_n, in4_n, in5_n, nmi_n,
    input  logic        int1_n, int2_n,

    input  logic        timer_tick,
    input  logic        uart_tick,
    input  logic        i2c_tick,
    input  logic        t1_in, t2_in,
    output logic        t1_out, t2_out, t1_oe, t2_oe,
    input  logic        rxd, cts_n,
    output logic        txd,
    input  logic        scl_in, sda_in,
    output logic        scl_low, sda_low,

    output logic        reset_out,
    output logic        halted,
    output logic        stopped,
    output logic        boundary,
    output logic        fault
);
    logic        cpu_req, cpu_ack, cpu_err, cpu_avec;
    logic [15:0] cpu_rdata;
    logic [2:0]  cpu_ipl;

    fes_68070_cpu cpu (
        .clk, .reset,
        .bus_req(cpu_req), .bus_we, .bus_word, .bus_addr, .bus_wdata, .bus_fc, .bus_lock,
        .bus_ack(cpu_ack), .bus_err(cpu_err), .bus_rdata(cpu_rdata), .bus_avec(cpu_avec),
        .ipl(cpu_ipl), .reset_out, .halted, .stopped, .boundary, .fault
    );

    fes_68070_onchip onchip (
        .clk, .reset(reset || reset_out),
        .cpu_req, .cpu_we(bus_we), .cpu_word(bus_word), .cpu_addr(bus_addr), .cpu_wdata(bus_wdata),
        .cpu_fc(bus_fc), .cpu_ack, .cpu_err, .cpu_rdata, .cpu_avec, .cpu_ipl,
        .ext_req(bus_req), .ext_ack(bus_ack), .ext_err(bus_err), .ext_rdata(bus_rdata), .ext_avec(bus_avec),
        .in2_n, .in4_n, .in5_n, .nmi_n, .int1_n, .int2_n,
        .timer_tick, .uart_tick, .i2c_tick, .scl_in, .sda_in, .scl_low, .sda_low, .t1_in, .t2_in, .t1_out, .t2_out, .t1_oe, .t2_oe,
        .rxd, .cts_n, .txd
    );
endmodule
