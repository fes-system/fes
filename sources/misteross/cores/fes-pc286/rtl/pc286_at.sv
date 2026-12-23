// SPDX-License-Identifier: MIT

// AT devices for the native 286, on a 100 MHz fabric. The CPU supplies
// *both* INTA requests, including the intervening inactive bus time.
module pc286_at #(
    parameter bit PROTECTED_ENTRY = 0
) (
    input wire clk, reset, cpu_tick, hlda,
    output wire hold, ram_wait,
    output wire [1:0] rom_waits,
    input wire io_valid, io_write,
    input wire [15:0] io_port,
    input wire [1:0] io_size,
    input wire [31:0] io_wdata,
    output wire io_done,
    output wire [31:0] io_rdata,
    input wire inta_valid,
    output wire inta_done,
    output wire [7:0] inta_vector,
    output wire intr, a20m, speaker,
    output wire vga_valid, vga_write,
    output wire [15:0] vga_port, vga_wdata,
    input wire vga_done,
    input wire [15:0] vga_rdata,
    output wire debug_valid,
    output wire [7:0] debug_byte,
    input wire key_event_valid, key_event_press,
    input wire [7:0] key_event_code,
    output wire key_event_accept,
    output wire key_event_queued,
    output wire [11:0] key_event_status,
    input wire [6:0] dirty_index,
    output wire [15:0] dirty_word,
    input wire frozen, dirty_clear,
    output wire dirty_clearing, writer_busy, fenced, written,
    input wire [15:0] extended_kib,
    input wire [31:0] disk_sectors,
    input wire [15:0] disk_cylinders,
    input wire [4:0] disk_heads,
    input wire [5:0] disk_spt,
    output wire disk_valid, disk_write,
    output wire [23:0] disk_address,
    output wire [63:0] disk_wdata,
    input wire disk_ready, disk_rvalid,
    input wire [63:0] disk_rdata
);
    wire cycle_inta, cycle_write, cycle_word, cs, strobe, cycle_access;
    wire [15:0] port, cycle_wdata, cycle_rdata;
    wire [7:0] pic_data;
    wire sysclk, refresh_active;
    wire [15:0] data;
    assign io_rdata = {16'hffff, data};
    assign inta_vector = data[7:0];
    assign vga_write = cycle_write;
    assign vga_port = port;
    assign vga_wdata = cycle_wdata;
    wire [15:0] decoder_data = vga_valid ? vga_rdata : cycle_rdata;
    pc286_neat_io decoder (
        .clk(clk), .reset(reset), .cpu_tick(cpu_tick), .sysclk(sysclk),
        .io_valid(io_valid), .io_write(io_write), .io_port(io_port),
        .io_word(io_size[0]), .io_wdata(io_wdata[15:0]), .inta_valid(inta_valid),
        .io_done(io_done), .inta_done(inta_done), .io_rdata(data),
        .port(port), .cycle_write(cycle_write), .cycle_word(cycle_word), .cycle_inta(cycle_inta),
        .cycle_wdata(cycle_wdata), .cs(cs), .strobe(strobe),
        .cycle_access(cycle_access), .cycle_rdata(decoder_data),
        .vga_valid(vga_valid), .vga_done(vga_done), .ram_wait(ram_wait), .rom_waits(rom_waits)
    );
    wire unused = ^{io_size[1], io_wdata[31:16]};

    /* verilator lint_off PINCONNECTEMPTY */
    wire io_cs = cs && !cycle_inta;
    wire read_strobe = strobe && !cycle_inta && !cycle_write;
    wire write_strobe = strobe && !cycle_inta && cycle_write;
    wire inta_strobe = strobe && cycle_inta;
    wire access = cycle_access && !cycle_inta;
    wire select_pic1 = port[15:1] == 15'h10;
    wire select_pic2 = port[15:1] == 15'h50;
    wire select_pit = port[15:2] == 14'h10;
    wire select_port_b = port == 16'h61;
    wire select_port_a = port == 16'h92;
    wire select_post = port == 16'h80;
    wire select_kbc = port == 16'h60 || port == 16'h64;
    wire select_rtc = port[15:1] == 15'h38;
    wire select_fdc = PROTECTED_ENTRY && (port == 16'h3f2 || port == 16'h3f4 ||
                                          port == 16'h3f5 || port == 16'h3f7);
    wire select_ata_block = port[15:3] == 13'h3e;
    wire select_ata = select_ata_block || port == 16'h3f6;
    assign debug_valid = access && cycle_write && port == 16'he9;
    assign debug_byte = cycle_wdata[7:0];

    wire pit_out0, pit_out1, pit_out2, irq1, irq6, irq8, irq12, irq14;
    pc386_pic pic (
        .clk(clk), .reset(reset),
        .master_cs(io_cs && select_pic1), .slave_cs(io_cs && select_pic2),
        .read_strobe(read_strobe), .write_strobe(write_strobe), .inta_strobe(inta_strobe),
        .a0(port[0]), .wdata(cycle_wdata[7:0]), .rdata(pic_data),
        .irq({1'b0, irq14, 1'b0, irq12, 3'd0, irq8, 1'b0, irq6, 4'd0, irq1, pit_out0}), .intr(intr)
    );

    wire [7:0] pit_data, sysctl_data, kbc_data, rtc_data;
    wire pit_tick, gate, enabled, port_a_a20, kbc_a20;
    logic pit_clock;
    pc386_rate #(.N(21), .D(880)) rate (.clk(clk), .reset(reset), .tick(pit_tick));
    always @(posedge clk) begin
        if (reset) pit_clock <= 0;
        else if (pit_tick) pit_clock <= !pit_clock;
    end
    KF8253 #(.READ_BACK(1)) pit (
        .clock(clk), .reset(reset), .chip_select_n(!(io_cs && select_pit)),
        .read_enable_n(!read_strobe), .write_enable_n(!write_strobe),
        .address(port[1:0]), .data_bus_in(cycle_wdata[7:0]), .data_bus_out(pit_data),
        .counter_0_clock(pit_clock), .counter_0_gate(1'b1), .counter_0_out(pit_out0),
        .counter_1_clock(pit_clock), .counter_1_gate(1'b1), .counter_1_out(pit_out1),
        .counter_2_clock(pit_clock), .counter_2_gate(gate), .counter_2_out(pit_out2)
    );
    pc286_neat_refresh refresh (
        .clk(clk), .reset(reset), .cpu_tick(cpu_tick), .pit_out1(pit_out1),
        .hlda(hlda), .hold(hold), .active(refresh_active), .sysclk(sysclk)
    );
    // Port B bit 4 observes the granted refresh, not the timer request.
    pc386_sysctl sysctl (
        .clk(clk), .reset(reset), .access(access), .write(cycle_write),
        .select_b(select_port_b), .select_a(select_port_a), .select_post(select_post),
        .wdata(cycle_wdata[7:0]), .rdata(sysctl_data), .pit_out1(refresh_active),
        .pit_out2(pit_out2), .pit_gate2(gate), .speaker_enable(enabled), .port_a_a20(port_a_a20),
        .fast_reset(), .post_valid(), .post_code()
    );
    assign speaker = enabled && pit_out2;
    assign a20m = !port_a_a20 && !kbc_a20;

    pc386_kbc kbc (
        .clk(clk), .reset(reset), .access(access && select_kbc), .write(cycle_write), .a2(port[2]),
        .wdata(cycle_wdata[7:0]), .rdata(kbc_data), .irq1(irq1), .irq12(irq12), .a20(kbc_a20), .cpu_reset(),
        .key_event_valid(key_event_valid), .key_event_code(key_event_code), .key_event_press(key_event_press),
        .key_event_accept(key_event_accept), .key_event_queued(key_event_queued), .key_event_status(key_event_status),
        .mouse_valid(1'b0), .mouse_dx(8'sd0), .mouse_dy(8'sd0), .mouse_buttons(2'd0), .mouse_ready()
    );

    // The AT reports a 1.44 MB drive with no media. Its reset and seek
    // interrupts are real IRQ6 requests. No DMA or image port is attached.
    localparam logic [5:0] DRIVES = PROTECTED_ENTRY ? 6'd4 : 6'd0;
    wire [7:0] fdc_data;
    if (PROTECTED_ENTRY) begin : floppy
        pc386_fdc controller (
            .clk(clk), .reset(reset), .access(access && select_fdc), .write(cycle_write),
            .address(port[2:0]), .wdata(cycle_wdata[7:0]), .rdata(fdc_data), .irq6(irq6),
            .drive_type(DRIVES), .present(2'd0), .write_protect(2'b11),
            .two_sided(2'd0), .cylinders(14'd0), .spt(12'd0),
            .drq(), .dack_valid(1'b0), .dack_tc(1'b0), .dack_wdata(8'd0), .dack_done(), .dack_rdata(),
            .aux_address(), .aux_burstcount(), .aux_read(), .aux_write(), .aux_writedata(),
            .aux_byteenable(), .aux_waitrequest(1'b0), .aux_readdatavalid(1'b0), .aux_readdata(64'd0),
            .frozen(frozen), .busy(), .fenced(), .written()
        );
    end else begin : no_floppy
        assign irq6 = 1'b0;
        assign fdc_data = 8'hff;
    end

    // Boot with empty CMOS, using the same geometry as the ATA device.
    wire disk_present = disk_sectors != 0;
    pc386_rtc rtc (
        .clk(clk), .reset(reset), .access(access && select_rtc), .write(cycle_write), .a0(port[0]),
        .wdata(cycle_wdata[7:0]), .rdata(rtc_data), .irq8(irq8), .nmi_mask(), .busy(),
        .base_kib(16'd640), .extended_kib(extended_kib), .above16m_64k(16'd0),
        .disk_present(disk_present), .disk_cylinders(disk_cylinders),
        .disk_heads({3'd0, disk_heads}), .disk_spt({2'd0, disk_spt}),
        .sb_base_high(8'd0), .sb_irq(8'd0), .sb_dma(8'd0), .ems_pages(8'd0),
        .floppy_type(DRIVES), .boot_device(2'd0), .x87_present(1'b0),
        .wall_valid(1'b0), .wall_year(16'd0), .wall_month(8'd0), .wall_day(8'd0),
        .wall_hour(8'd0), .wall_minute(8'd0), .wall_second(8'd0), .wall_weekday(8'd0),
        .record_write(), .record_index(), .record_byte(), .record_load(), .record_pair(),
        .record_word(16'd0), .record_clock_index(3'd0), .record_clock_pair()
    );

    wire [15:0] ata_data;
    pc386_ata ata (
        .clk(clk), .reset(reset), .access(access && select_ata), .write(cycle_write), .word(cycle_word),
        .command_block(select_ata_block), .register(port[2:0]), .wdata(cycle_wdata), .rdata(ata_data),
        .irq14(irq14), .present(disk_present), .sectors(disk_sectors),
        .cylinders(disk_cylinders), .heads(disk_heads), .spt(disk_spt),
        .disk_valid(disk_valid), .disk_write(disk_write), .disk_address(disk_address), .disk_wdata(disk_wdata),
        .disk_ready(disk_ready), .disk_rvalid(disk_rvalid), .disk_rdata(disk_rdata),
        .dirty_index(dirty_index), .dirty_word(dirty_word), .frozen(frozen),
        .dirty_clear(dirty_clear), .dirty_clearing(dirty_clearing),
        .writer_busy(writer_busy), .fenced(fenced), .written(written)
    );
    /* verilator lint_on PINCONNECTEMPTY */

    wire [7:0] byte_data = select_pic1 || select_pic2 ? pic_data :
                           select_pit ? pit_data : select_kbc ? kbc_data :
                           select_port_b || select_port_a || select_post ? sysctl_data :
                           select_rtc ? rtc_data : select_fdc ? fdc_data : 8'hff;
    assign cycle_rdata = cycle_inta ? {8'hff, pic_data} :
                         select_ata ? ata_data : {8'hff, byte_data};
endmodule
