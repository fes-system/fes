// SPDX-License-Identifier: GPL-3.0-or-later
// A CD-i player's processor and system controller: the SCC68070 and the
// MCD212, with the memories and the board's devices outside. The board is
// the Philips CDI 490's, as far as its system ROM and the documents show
// it. See ../README.md for what is and is not here, and for the sources.
//
// The board's devices are at h300000 (CD and audio), h310000 (the slave
// processor) and h320000 (the clock and non-volatile RAM): the port
// addresses in the system ROM's device descriptors. That is inside the
// MCD212's DRAM range, so the board's decoder must deselect the MCD212
// there.
// The clock and non-volatile RAM is here: an M48T08 on the upper data
// byte, so its bytes are at the even addresses of h320000-h32FFFF and
// repeat every h4000. The ROM's driver reads and writes it so, and looks
// for the repeat at h324010. An odd byte address there is not answered.
// CHOICE: the part is the M48T08 of the CDI 210's parts list; the 490's
// own is not documented. A word read's lower byte is ones.
// CHOICE: it does so for all of h300000-h3FFFFF. The decoder's equations
// are not published; the CDI 210's decoder works on A23-A15.
//
// The MCD212's INT drives INT1N: the ROM's video driver sets INT1's level
// in LIR, and its CD driver sets INT2's. INT2N, the slave's IN2N and the
// digital-video slot's IN4N are ports.
//
// CHOICE: the MCD212 is selected for everything else below h800000, and
// everything above is the `ext_*` ports'.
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
    output logic        board_cs,          // h300000-h3FFFFF: a board device, answered through ext_*
    output logic        nvram_cs,          // but not this one: it is in here
    input  logic        second,            // one clk each second, for the clock

    input  logic        in2_n, in4_n, in5_n, nmi_n, int2_n,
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
    assign board_cs = !acknowledge && bus_addr[31:20] == 12'h003;
    assign nvram_cs = board_cs && bus_addr[19:16] == 4'h2 && (bus_word || !bus_addr[0]);
    logic       nvram_ack;
    logic [7:0] nvram_rdata;
    cdi_m48t08 nvram (
        .clk, .second, .cs(bus_req && nvram_cs), .we(bus_we), .addr(bus_addr[13:1]),
        .wdata(bus_word ? bus_wdata[15:8] : bus_wdata[7:0]), .ack(nvram_ack), .rdata(nvram_rdata)
    );
    wire video_cs = !acknowledge && bus_addr[31:23] == 9'd0 && !board_cs;

    // verilator lint_off PINCONNECTEMPTY
    fes_68070 cpu (
        .clk, .reset,
        .bus_req, .bus_we, .bus_word, .bus_addr, .bus_wdata, .bus_fc, .bus_lock(), .bus_dma,
        .bus_ack, .bus_err, .bus_rdata, .bus_avec(ext_avec),
        .in2_n, .in4_n, .in5_n, .nmi_n, .int1_n(!video_irq), .int2_n,
        .timer_tick, .uart_tick, .i2c_tick, .t1_in, .t2_in, .t1_out, .t2_out, .t1_oe, .t2_oe,
        .rxd, .cts_n, .txd, .scl_in, .sda_in, .scl_low, .sda_low,
        .req1_n, .req2_n, .rdy_n, .done_n, .dma_wdata, .ack1, .ack2, .dtc, .done_low,
        .reset_out(), .halted, .stopped, .boundary(), .fault()
    );

    cdi_mcd212 video (
        .clk, .reset, .bank1, .bank2,
        .req(bus_req && !acknowledge), .cs(video_cs), .we(bus_we), .word(bus_word), .addr(bus_addr[22:0]),
        .wdata(bus_wdata), .other_ack(ext_ack || nvram_ack),
        .ack(video_ack), .err(video_err), .rdata(video_rdata),
        .ram_req, .ram_bank, .ram_addr, .ram_ack, .ram_rdata,
        .rom_cs, .rom_addr, .rom_rdata, .io_cs, .io_ack, .io_rdata,
        .it1_set(1'b0), .it2_set(1'b0), .irq(video_irq),
        .da, .pa, .line_start(), .line(),
        .dcr1(), .dcr2(), .ddr1(), .ddr2(), .vsr1(), .vsr2(), .dcp1(), .dcp2(), .standard()
    );
    // verilator lint_on PINCONNECTEMPTY

    assign bus_ack = ext_ack || nvram_ack || video_ack;
    assign bus_err = ext_ack ? ext_err : nvram_ack ? 1'b0 : video_err;
    assign bus_rdata = ext_ack ? ext_rdata : nvram_ack ? (bus_word ? {nvram_rdata, 8'hff} : {8'd0, nvram_rdata}) : video_rdata;
endmodule
