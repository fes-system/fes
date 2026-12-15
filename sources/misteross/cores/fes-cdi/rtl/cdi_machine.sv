// SPDX-License-Identifier: GPL-3.0-or-later
// A CD-i player's processor and system controller: the SCC68070 and the
// MCD212, with the memories and the system I/O devices outside. See
// ../README.md for what is and is not here.
//
// CHOICE: the MCD212 has address lines to A22; it is selected here for
// everything below h800000. No document read so far gives a player's
// decode above that, the devices on CSIO, or where the MCD212's INT goes,
// so `video_irq` is brought out and not connected to the processor.
//
// CHOICE: the processor's RESET instruction does not reset the MCD212. An
// interrupt acknowledge cycle is kept from the MCD212, so its watchdog does
// not end one that nothing answers.
module cdi_machine (
    input  logic        clk,
    input  logic        reset,

    // The DRAM: 16 bits wide, in two banks, on the processor's bus.
    output logic        ram_req,
    output logic        ram_bank,
    output logic [20:0] ram_addr,
    input  logic        ram_ack,
    input  logic [15:0] ram_rdata,
    output logic        rom_cs,
    output logic [19:0] rom_addr,
    input  logic [15:0] rom_rdata,
    output logic        io_cs,
    input  logic        io_ack,
    input  logic [15:0] io_rdata,
    input  logic        bank1, bank2,

    // The processor's bus, for the memories and devices above.
    output logic        bus_req,
    output logic        bus_we,
    output logic        bus_word,
    output logic [31:0] bus_addr,
    output logic [15:0] bus_wdata,
    output logic [2:0]  bus_fc,
    output logic        bus_dma,
    input  logic        ext_ack,           // a device outside the MCD212's selects answers
    input  logic        ext_err,
    input  logic [15:0] ext_rdata,
    input  logic        ext_avec,

    input  logic        in2_n, in4_n, in5_n, nmi_n, int1_n, int2_n,
    input  logic        timer_tick, uart_tick, i2c_tick,
    input  logic        t1_in, t2_in,
    output logic        t1_out, t2_out, t1_oe, t2_oe,
    input  logic        rxd, cts_n,
    output logic        txd,
    input  logic        scl_in, sda_in,
    output logic        scl_low, sda_low,
    input  logic        req1_n, req2_n, rdy_n, done_n,
    input  logic [15:0] dma_wdata,
    output logic        ack1, ack2, dtc, done_low,

    output logic        video_irq,
    output logic        da, pa,
    output logic        halted, stopped
);
    logic        bus_ack, bus_err, video_ack, video_err;
    logic [15:0] bus_rdata, video_rdata;
    wire acknowledge = bus_fc == 3'b111;
    wire video_cs = !acknowledge && bus_addr[31:23] == 9'd0;

    // verilator lint_off PINCONNECTEMPTY
    fes_68070 cpu (
        .clk, .reset,
        .bus_req, .bus_we, .bus_word, .bus_addr, .bus_wdata, .bus_fc, .bus_lock(), .bus_dma,
        .bus_ack, .bus_err, .bus_rdata, .bus_avec(ext_avec),
        .in2_n, .in4_n, .in5_n, .nmi_n, .int1_n, .int2_n,
        .timer_tick, .uart_tick, .i2c_tick, .t1_in, .t2_in, .t1_out, .t2_out, .t1_oe, .t2_oe,
        .rxd, .cts_n, .txd, .scl_in, .sda_in, .scl_low, .sda_low,
        .req1_n, .req2_n, .rdy_n, .done_n, .dma_wdata, .ack1, .ack2, .dtc, .done_low,
        .reset_out(), .halted, .stopped, .boundary(), .fault()
    );

    cdi_mcd212 video (
        .clk, .reset, .bank1, .bank2,
        .req(bus_req && !acknowledge), .cs(video_cs), .we(bus_we), .word(bus_word), .addr(bus_addr[22:0]),
        .wdata(bus_wdata), .other_ack(ext_ack),
        .ack(video_ack), .err(video_err), .rdata(video_rdata),
        .ram_req, .ram_bank, .ram_addr, .ram_ack, .ram_rdata,
        .rom_cs, .rom_addr, .rom_rdata, .io_cs, .io_ack, .io_rdata,
        .it1_set(1'b0), .it2_set(1'b0), .irq(video_irq),
        .da, .pa, .line_start(), .line(),
        .dcr1(), .dcr2(), .ddr1(), .ddr2(), .vsr1(), .vsr2(), .dcp1(), .dcp2(), .standard()
    );
    // verilator lint_on PINCONNECTEMPTY

    assign bus_ack = ext_ack || video_ack;
    assign bus_err = ext_ack ? ext_err : video_err;
    assign bus_rdata = ext_ack ? ext_rdata : video_rdata;
endmodule
