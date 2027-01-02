// SPDX-License-Identifier: MIT
// pc386 AT core (docs/pc386-machine-design.md, "Memory, I/O and DDR maps"):
// the on-board devices behind the CPU's I/O, INTA, A20, reset and DMA ports.
//
//   000-00F DMA 1     020-021 PIC 1    040-043 PIT (8254)   060, 064 8042
//   061 port B        070-071 RTC      080 POST             081-08F DMA pages
//   092 port A        0A0-0A1 PIC 2    0C0-0DF DMA 2        1F0-1F7, 3F6 ATA
//   3F2, 3F4, 3F5, 3F7 floppy controller (pc386_fdc: IRQ 6, DMA channel 2)
//   3F8-3FF COM1 UART (pc386_uart: NS16550A, IRQ 4)
//   330-331 MPU-401 MIDI (pc386_mpu401: UART mode, IRQ 2/9)
//   220-22F or 240-24F, 388-38B sound port                  3B0-3DF VGA port
//   400-403, 500, E9 debug sink                             anything else FFh
//
// Every guest time base is a rational enable of the system clock; the
// defaults are for 100 MHz. A20M is asserted to the CPU when both the 8042
// output port bit 1 and port 92h bit 1 are clear. A CPU reset (8042 pulse,
// port 92h bit 0 edge, or SHUTDOWN) first asks the CPU to FLUSH its L2, then
// pulses cpu_reset; RAM, CMOS, A20 and every device keep their state.
module pc386_at_core #(
    parameter integer ISA_N = 1, ISA_D = 12,           // 8.33 MHz ISA clock
    parameter integer PIT_N = 21, PIT_D = 880,         // twice 1,193,181.8 Hz: the PIT clock's edges
    parameter integer RTC_N = 256, RTC_D = 781250,     // 32,768 Hz
    parameter integer US_N = 1, US_D = 100,            // 1 MHz: PS/2 pacing
    parameter integer DMA_N = 1, DMA_D = 24,           // 4.17 MHz DMA clock
    parameter integer ATA_RESET_CLOCKS = 1000,
    parameter integer CD_RATE_N = 3, CD_RATE_D = 500,  // 600 KB/s (4x CD-ROM)
    parameter bit VBE = 0                              // DISPI ports 1CEh-1CFh go to the VGA
) (
    input wire clk, reset,
    // CPU I/O and interrupt acknowledge
    input wire io_valid, io_write,
    input wire [15:0] io_port,
    input wire [1:0] io_size,
    input wire [31:0] io_wdata,
    input wire inta_valid,
    output wire io_busy, io_done, inta_done,
    output wire [31:0] io_rdata,
    output wire [7:0] inta_vector,
    output wire intr,
    output wire a20m,
    input wire cpu_shutdown,
    output reg flush_request,
    input wire flush_done,
    output reg cpu_reset,
    // CPU DMA port, for the 8-bit channels' memory cycles
    output reg dma_valid, dma_write,
    output reg [23:0] dma_address,
    output reg [7:0] dma_wdata,
    input wire dma_done,
    input wire [7:0] dma_rdata,
    // On-board DMA devices on channels 1, 3 (channel 2 is the floppy's) and
    // channel 5 (16-bit controller 2, used by SB16).
    input wire [3:1] dma_drq,
    output reg dma_ack_valid, dma_ack_write, dma_ack_tc,
    output reg [1:0] dma_ack_channel,
    output reg [7:0] dma_ack_wdata,
    input wire dma_ack_done,
    input wire [7:0] dma_ack_rdata,
    input wire dma_drq5,
    output reg dma_ack16_valid, dma_ack16_write, dma_ack16_tc,
    output reg [15:0] dma_ack16_wdata,
    input wire dma_ack16_done,
    input wire [15:0] dma_ack16_rdata,
    // VGA ports
    output wire vga_valid, vga_write,
    output wire [15:0] vga_port,
    output wire vga_word,                   // a DISPI word cycle
    output wire [15:0] vga_wdata,
    input wire vga_done,
    input wire [15:0] vga_rdata,
    // Sound port: the Sound Blaster base range and 388h-38Bh, isa8 cycles
    output wire sound_access, sound_write, sound_adlib,
    output wire [3:0] sound_address,
    output wire [7:0] sound_wdata,
    input wire [7:0] sound_rdata,
    // Interrupts from other devices (Sound Blaster), ORed in
    input wire [15:0] device_irq,
    output wire speaker,
    output wire nmi_mask,
    // Trace
    output wire post_valid,
    output wire [7:0] post_code,
    output reg debug_valid,
    output reg [15:0] debug_port,
    output reg [7:0] debug_byte,
    // Keyboard and mouse
    input wire key_event_valid,
    input wire [7:0] key_event_code,
    input wire key_event_press,
    output wire key_event_accept, key_event_queued,
    output wire [11:0] key_event_status,
    input wire mouse_valid,
    input wire signed [7:0] mouse_dx, mouse_dy,
    input wire [1:0] mouse_buttons,
    output wire mouse_ready,
    input wire [15:0] controller_buttons,
    input wire [1:0] gameport_mode,
    // Configuration, written into CMOS after reset
    input wire [15:0] base_kib, extended_kib, above16m_64k,
    input wire [7:0] sb_base_high, sb_irq, sb_dma,
    // EMS board: its size for CMOS, and its page register writes (260h-263h)
    input wire [7:0] ems_pages,
    output wire ems_reg_write,
    output wire [1:0] ems_reg_index,
    output wire [7:0] ems_reg_wdata,
    output wire cmos_busy,
    input wire wall_valid,
    input wire [15:0] wall_year,
    input wire [7:0] wall_month, wall_day, wall_hour, wall_minute, wall_second, wall_weekday,
    input wire x87_present,                 // the i386dx+387 identity (pc386_rtc)
    // The AT board's coprocessor controls (IBM PC AT Technical Reference,
    // "NMI and Coprocessor Controls"): a write to F0h clears the latched
    // BUSY#, one to F1h resets the coprocessor. Both are write-only, so
    // neither claims the cycle and a read of either floats FFh.
    output wire x87_f0,
    output wire x87_f1,
    // Disk
    input wire disk_present,
    input wire [31:0] disk_sectors,
    input wire [15:0] disk_cylinders,
    input wire [4:0] disk_heads,
    input wire [5:0] disk_spt,
    output wire disk_valid, disk_write,
    output wire [23:0] disk_address,
    output wire [63:0] disk_wdata,
    input wire disk_ready, disk_rvalid,
    input wire [63:0] disk_rdata,
    input wire [6:0] dirty_index,
    output wire [15:0] dirty_word,
    // Floppy drives A: and B: (pc386_fdc), and the controller's image port
    input wire [1:0][2:0] floppy_type,
    // The device the launch boots from (CMOS 2Dh, 38h and 3Dh): 0 hard disk,
    // 1 A:, 2 CD (docs/design/pc386-removable-media.md).
    input wire [1:0] boot_device,
    input wire [1:0] floppy_present, floppy_write_protect, floppy_two_sided,
    input wire [1:0][6:0] floppy_cylinders,
    input wire [1:0][5:0] floppy_spt,
    output wire [28:0] fdc_address,
    output wire [7:0] fdc_burstcount,
    output wire fdc_read, fdc_write,
    output wire [63:0] fdc_writedata,
    output wire [7:0] fdc_byteenable,
    input wire fdc_waitrequest, fdc_readdatavalid,
    input wire [63:0] fdc_readdata,
    input wire fdc_frozen,
    output wire fdc_busy, fdc_fenced,
    output wire [1:0] fdc_written,
    // ATAPI CD-ROM on the secondary IDE channel (pc386_atapi, 170h-177h, 376h, IRQ 15)
    input wire cd_present,
    input wire cd_hold,
    output wire cd_busy,
    output wire [28:0] atapi_address,
    output wire [7:0] atapi_burstcount,
    output wire atapi_read, atapi_write,
    output wire [63:0] atapi_writedata,
    output wire [7:0] atapi_byteenable,
    input wire atapi_waitrequest, atapi_readdatavalid,
    input wire [63:0] atapi_readdata,
    // MPU-401 MIDI (330h-331h, IRQ 2/9) bridge side
    output wire mpu_tx_valid,
    output wire [7:0] mpu_tx_data,
    input wire mpu_tx_pop,
    input wire mpu_rx_push,
    input wire [7:0] mpu_rx_data,
    output wire mpu_rx_full,
    output wire mpu_uart_mode,
    // fes.media.ata-disk's fence, map clear and writer (pc386_ata)
    input wire disk_frozen,
    input wire disk_dirty_clear,
    output wire disk_dirty_clearing,
    output wire disk_writer_busy,
    output wire disk_fenced,
    output wire disk_written,
    // The fes.pc386.machine record's CMOS words (pc386_rtc)
    output wire record_write,
    output wire [6:0] record_index,
    output wire [7:0] record_byte,
    output wire record_load,
    output wire [5:0] record_pair,
    input wire [15:0] record_word,
    input wire [2:0] record_clock_index,
    output wire [15:0] record_clock_pair
);
    // ---- I/O decoder ----------------------------------------------------
    wire [15:0] port;
    wire cycle_write, cycle_word, cycle_inta, cycle_cs, cycle_strobe, cycle_access;
    wire [15:0] cycle_wdata;
    reg [15:0] cycle_rdata;
    pc386_io #(.ISA_N(ISA_N), .ISA_D(ISA_D), .VBE(VBE)) decoder (
        .clk(clk), .reset(reset),
        .io_valid(io_valid), .io_write(io_write), .io_port(io_port), .io_size(io_size), .io_wdata(io_wdata),
        .inta_valid(inta_valid), .busy(io_busy), .io_done(io_done), .inta_done(inta_done),
        .io_rdata(io_rdata), .inta_vector(inta_vector),
        .cycle_port(port), .cycle_write(cycle_write), .cycle_word(cycle_word), .cycle_inta(cycle_inta),
        .cycle_wdata(cycle_wdata), .cycle_cs(cycle_cs), .cycle_strobe(cycle_strobe), .cycle_access(cycle_access),
        .cycle_rdata(cycle_rdata),
        .vga_valid(vga_valid), .vga_done(vga_done), .vga_rdata(vga_rdata)
    );
    assign vga_write = cycle_write;
    assign vga_port = port;
    assign vga_word = cycle_word;
    assign vga_wdata = cycle_wdata;

    wire io_cycle = !cycle_inta;
    wire select_dma1 = io_cycle && port[15:4] == 12'h000;
    wire select_pic1 = io_cycle && port[15:1] == 15'h0010;
    wire select_pit = io_cycle && port[15:2] == 14'h0010;
    wire select_kbc = io_cycle && (port == 16'h0060 || port == 16'h0064);
    wire select_port_b = io_cycle && port == 16'h0061;
    wire select_rtc = io_cycle && port[15:1] == 15'h0038;
    wire select_post = io_cycle && port == 16'h0080;
    wire select_page = io_cycle && port[15:4] == 12'h008 && port[3:0] != 0;
    wire select_port_a = io_cycle && port == 16'h0092;
    wire select_pic2 = io_cycle && port[15:1] == 15'h0050;
    wire select_dma2 = io_cycle && port[15:5] == 11'h006;
    wire select_ata_block = io_cycle && port[15:3] == 13'h003e;
    wire select_ata_control = io_cycle && port == 16'h03f6;
    wire select_atapi_block = io_cycle && port[15:3] == 13'h002e;
    wire select_atapi_control = io_cycle && port == 16'h0376;
    wire select_gameport = io_cycle && port[15:3] == 13'h0040;
    wire select_fdc = io_cycle && port[15:3] == 13'h007e && (port[2:0] == 3'd2 || port[2] && port[1:0] != 2'd2);
    wire select_uart = io_cycle && port[15:3] == 13'h007f;
    wire select_mpu401 = io_cycle && port[15:1] == 15'h0198;
    wire select_sound = io_cycle && (port[15:4] == {4'h0, sb_base_high} || port[15:2] == 14'h00e2);
    wire select_debug = io_cycle && ((port >= 16'h0400 && port <= 16'h0403) || port == 16'h0500 || port == 16'h00e9);
    wire access = cycle_access && io_cycle;
    wire read_strobe = cycle_strobe && !cycle_write && io_cycle;
    wire write_strobe = cycle_strobe && cycle_write;
    wire inta_strobe = cycle_strobe && cycle_inta;

    // The EMS board's registers are write-only: reads float FFh, as for an
    // unclaimed port. Not fitted, the board takes nothing.
    assign ems_reg_write = access && cycle_write && port[15:2] == 14'h0098 && ems_pages != 8'd0;
    assign ems_reg_index = port[1:0];
    assign ems_reg_wdata = cycle_wdata[7:0];

    assign x87_f0 = write_strobe && port == 16'h00f0;
    assign x87_f1 = write_strobe && port == 16'h00f1;

    assign sound_access = access && select_sound;
    assign sound_write = cycle_write;
    assign sound_adlib = port[15:4] != {4'h0, sb_base_high};
    assign sound_address = port[3:0];
    assign sound_wdata = cycle_wdata[7:0];

    // ---- Interrupts -------------------------------------------------------
    wire pit_out0, pit_out1, pit_out2, irq1, irq4, irq6, irq9, irq12, irq8, irq14, irq15;
    wire [7:0] pic_data;
    pc386_pic pic (
        .clk(clk), .reset(reset),
        .master_cs(cycle_cs && select_pic1), .slave_cs(cycle_cs && select_pic2),
        .read_strobe(read_strobe), .write_strobe(write_strobe), .inta_strobe(inta_strobe),
        .a0(port[0]), .wdata(cycle_wdata[7:0]), .rdata(pic_data),
        .irq(device_irq | {irq15, irq14, 1'b0, irq12, 2'b00, irq9, irq8, 1'b0, irq6, 1'b0, irq4, 2'b00, irq1, pit_out0}),
        .intr(intr)
    );

    // ---- PIT: an 8254 -----------------------------------------------------
    wire pit_tick;
    reg pit_clock;
    wire pit_gate2;
    wire [7:0] pit_data;
    pc386_rate #(.N(PIT_N), .D(PIT_D)) pit_rate (.clk(clk), .reset(reset), .tick(pit_tick));
    always @(posedge clk) begin
        if (reset) pit_clock <= 0;
        else if (pit_tick) pit_clock <= !pit_clock;
    end
    KF8253 #(.READ_BACK(1)) pit (
        .clock(clk), .reset(reset),
        .chip_select_n(!(cycle_cs && select_pit)),
        .read_enable_n(!read_strobe), .write_enable_n(!write_strobe), .address(port[1:0]),
        .data_bus_in(cycle_wdata[7:0]), .data_bus_out(pit_data),
        .counter_0_clock(pit_clock), .counter_0_gate(1'b1), .counter_0_out(pit_out0),
        .counter_1_clock(pit_clock), .counter_1_gate(1'b1), .counter_1_out(pit_out1),
        .counter_2_clock(pit_clock), .counter_2_gate(pit_gate2), .counter_2_out(pit_out2)
    );

    // ---- Ports 61h, 92h and 80h -------------------------------------------
    wire [7:0] sysctl_data;
    wire speaker_enable, port_a_a20, fast_reset;
    pc386_sysctl sysctl (
        .clk(clk), .reset(reset), .access(access), .write(cycle_write),
        .select_b(select_port_b), .select_a(select_port_a), .select_post(select_post),
        .wdata(cycle_wdata[7:0]), .rdata(sysctl_data),
        .pit_out1(pit_out1), .pit_out2(pit_out2), .pit_gate2(pit_gate2), .speaker_enable(speaker_enable),
        .port_a_a20(port_a_a20), .fast_reset(fast_reset),
        .post_valid(post_valid), .post_code(post_code)
    );
    assign speaker = pit_out2 && speaker_enable;

    // ---- DMA: 8-bit controller 1 (ch 0-3) and 16-bit controller 2 (ch 4-7) -
    // AT page registers 81h-8Fh are all readable: 87h, 83h, 81h and 82h page
    // controller 1 channels 0-3; 8Fh, 8Bh, 89h and 8Ah page controller 2
    // channels 4-7 (word-addressed, {page[7:1], addr[15:0], 1'b0}).
    reg [7:0] pages [1:15];
    reg [1:0] page_channel;
    reg page_first, page_second;
    always @* begin
        page_first = 0; page_second = 0; page_channel = 0;
        case (port[3:0])
            4'h7: begin page_first = 1; page_channel = 0; end
            4'h3: begin page_first = 1; page_channel = 1; end
            4'h1: begin page_first = 1; page_channel = 2; end
            4'h2: begin page_first = 1; page_channel = 3; end
            4'hf: begin page_second = 1; page_channel = 0; end
            4'hb: begin page_second = 1; page_channel = 1; end
            4'h9: begin page_second = 1; page_channel = 2; end
            4'ha: begin page_second = 1; page_channel = 3; end
            default: begin end
        endcase
    end
    always @(posedge clk) if (access && cycle_write && select_page) pages[port[3:0]] <= cycle_wdata[7:0];
    wire page_write = access && cycle_write && select_page;

    reg fdc_dack_valid, fdc_dack_tc;
    reg [7:0] fdc_dack_wdata;
    wire fdc_drq, fdc_dack_done;
    wire [7:0] fdc_dack_rdata;
    wire dma_tick;
    pc386_rate #(.N(DMA_N), .D(DMA_D)) dma_rate (.clk(clk), .reset(reset), .tick(dma_tick));
    wire [7:0] dma1_data, dma2_data;
    wire dma1_valid, dma1_write, dma1_tc, dma1_hold;
    wire [23:0] dma1_address;
    wire [7:0] dma1_wdata;
    wire [1:0] dma1_kind, dma1_channel;
    reg dma1_ready, dma1_done;
    reg [7:0] dma1_rdata;
    wire dma2_valid, dma2_write, dma2_tc, dma2_hold;
    wire [23:0] dma2_address;
    wire [1:0] dma2_kind, dma2_channel;
    reg dma2_ready, dma2_done;
    reg [7:0] dma2_rdata;
    /* verilator lint_off PINCONNECTEMPTY */
    fes_dma8237 #(.ADDRESS_BITS(24), .AT_PAGES(1), .REFRESH(0)) dma1 (
        .clk(clk), .reset(reset), .guest_ce(dma_tick),
        .reg_read(access && !cycle_write && select_dma1), .reg_write(access && cycle_write && select_dma1),
        .page_write(page_write && page_first),
        .reg_address(select_page ? {2'b00, page_channel} : port[3:0]), .reg_wdata(cycle_wdata[7:0]),
        .reg_rdata(dma1_data),
        .drq({dma_drq[3], dma_drq[2] || fdc_drq, dma_drq[1]}), .refresh_clock(1'b0), .hold_request(dma1_hold),
        .granted(dma1_hold),
        .cpu_waiting(1'b0), .cpu_done(1'b0),
        .cycle_valid(dma1_valid), .cycle_ready(dma1_ready), .cycle_done(dma1_done),
        .cycle_address(dma1_address), .cycle_wdata(dma1_wdata), .cycle_kind(dma1_kind),
        .cycle_channel(dma1_channel), .cycle_write(dma1_write), .cycle_tc(dma1_tc),
        .cycle_rdata(dma1_rdata), .cycle_fault(2'b00), .fault(), .refresh_done()
    );
    fes_dma8237 #(.ADDRESS_BITS(24), .AT_PAGES(1), .REFRESH(0), .WORD_ADDRESS(1)) dma2 (
        .clk(clk), .reset(reset), .guest_ce(dma_tick),
        .reg_read(access && !cycle_write && select_dma2), .reg_write(access && cycle_write && select_dma2),
        .page_write(page_write && page_second),
        .reg_address(select_page ? {2'b00, page_channel} : port[4:1]), .reg_wdata(cycle_wdata[7:0]),
        .reg_rdata(dma2_data),
        .drq({1'b0, 1'b0, dma_drq5}), .refresh_clock(1'b0), .hold_request(dma2_hold),
        .granted(dma2_hold),
        .cpu_waiting(1'b0), .cpu_done(1'b0),
        .cycle_valid(dma2_valid), .cycle_ready(dma2_ready), .cycle_done(dma2_done),
        .cycle_address(dma2_address), .cycle_wdata(), .cycle_kind(dma2_kind),
        .cycle_channel(dma2_channel), .cycle_write(dma2_write), .cycle_tc(dma2_tc),
        .cycle_rdata(dma2_rdata), .cycle_fault(2'b00), .fault(), .refresh_done()
    );
    /* verilator lint_on PINCONNECTEMPTY */

    // Both DMA controllers share the 8-bit CPU/EMS memory port. Controller 2
    // runs 16-bit word transfers (channel 5 -> dma_ack16_*), splitting each
    // memory beat into even/odd bytes held in dma2_word.
    localparam [2:0]
        DMA_IDLE = 3'd0, DMA_CTL1 = 3'd1,
        DMA_CTL2_MEM_LO = 3'd2, DMA_CTL2_MEM_GAP = 3'd3, DMA_CTL2_MEM_HI = 3'd4,
        DMA_CTL2_DEV = 3'd5;
    reg [2:0] dma_arb_state;
    reg dma_last_ctl;
    reg [15:0] dma2_word;
    wire dma1_req = dma1_valid && !dma1_ready;
    wire dma2_req = dma2_valid && !dma2_ready;
    wire take_dma2 = dma2_req && (!dma1_req || !dma_last_ctl);
    always @(posedge clk) begin
        dma1_ready <= 0;
        dma1_done <= 0;
        dma2_ready <= 0;
        dma2_done <= 0;
        if (reset) begin
            dma_arb_state <= DMA_IDLE; dma_last_ctl <= 0; dma2_word <= 0;
            dma1_rdata <= 8'hff; dma2_rdata <= 8'hff;
            dma_valid <= 0; dma_write <= 0; dma_address <= 0; dma_wdata <= 0;
            dma_ack_valid <= 0; dma_ack_write <= 0; dma_ack_tc <= 0; dma_ack_channel <= 0; dma_ack_wdata <= 0;
            dma_ack16_valid <= 0; dma_ack16_write <= 0; dma_ack16_tc <= 0; dma_ack16_wdata <= 0;
            fdc_dack_valid <= 0; fdc_dack_tc <= 0; fdc_dack_wdata <= 0;
        end else case (dma_arb_state)
            DMA_IDLE: begin
                if (take_dma2) begin
                    dma2_ready <= 1;
                    dma_last_ctl <= 1;
                    if (dma2_kind == 2'd0) begin
                        dma_arb_state <= DMA_CTL2_MEM_LO;
                        dma_valid <= 1; dma_write <= dma2_write;
                        dma_address <= dma2_address; dma_wdata <= dma2_word[7:0];
                    end else if (dma2_channel == 2'd1) begin
                        dma_arb_state <= DMA_CTL2_DEV;
                        dma_ack16_valid <= 1; dma_ack16_write <= dma2_write;
                        dma_ack16_tc <= dma2_tc; dma_ack16_wdata <= dma2_word;
                    end else begin
                        dma2_word <= 16'hffff;
                        dma2_rdata <= 8'hff;
                        dma2_done <= 1;
                    end
                end else if (dma1_req) begin
                    dma1_ready <= 1;
                    dma_last_ctl <= 0;
                    dma_arb_state <= DMA_CTL1;
                    if (dma1_kind == 2'd0) begin
                        dma_valid <= 1; dma_write <= dma1_write;
                        dma_address <= dma1_address; dma_wdata <= dma1_wdata;
                    end else if (dma1_channel == 2'd2) begin
                        fdc_dack_valid <= 1; fdc_dack_tc <= dma1_tc; fdc_dack_wdata <= dma1_wdata;
                    end else begin
                        dma_ack_valid <= 1; dma_ack_write <= dma1_write; dma_ack_tc <= dma1_tc;
                        dma_ack_channel <= dma1_channel; dma_ack_wdata <= dma1_wdata;
                    end
                end
            end
            DMA_CTL1: begin
                if ((dma_valid && dma_done) || (dma_ack_valid && dma_ack_done) || (fdc_dack_valid && fdc_dack_done)) begin
                    dma1_rdata <= dma_valid ? dma_rdata : fdc_dack_valid ? fdc_dack_rdata : dma_ack_rdata;
                    dma_valid <= 0;
                    dma_ack_valid <= 0;
                    fdc_dack_valid <= 0;
                    dma1_done <= 1;
                    dma_arb_state <= DMA_IDLE;
                end
            end
            DMA_CTL2_MEM_LO: begin
                if (dma_valid && dma_done) begin
                    if (!dma2_write) dma2_word[7:0] <= dma_rdata;
                    dma_valid <= 0;
                    dma_arb_state <= DMA_CTL2_MEM_GAP;
                end
            end
            DMA_CTL2_MEM_GAP: begin
                dma_valid <= 1; dma_write <= dma2_write;
                dma_address <= dma2_address | 24'd1; dma_wdata <= dma2_word[15:8];
                dma_arb_state <= DMA_CTL2_MEM_HI;
            end
            DMA_CTL2_MEM_HI: begin
                if (dma_valid && dma_done) begin
                    if (!dma2_write) dma2_word[15:8] <= dma_rdata;
                    dma2_rdata <= !dma2_write ? dma2_word[7:0] : 8'h00;
                    dma_valid <= 0;
                    dma2_done <= 1;
                    dma_arb_state <= DMA_IDLE;
                end
            end
            DMA_CTL2_DEV: begin
                if (dma_ack16_valid && dma_ack16_done) begin
                    dma_ack16_valid <= 0;
                    if (!dma2_write) begin
                        dma2_word <= dma_ack16_rdata;
                        dma2_rdata <= dma_ack16_rdata[7:0];
                    end else begin
                        dma2_rdata <= 8'h00;
                    end
                    dma2_done <= 1;
                    dma_arb_state <= DMA_IDLE;
                end
            end
            default: dma_arb_state <= DMA_IDLE;
        endcase
    end

    // ---- 8042 ---------------------------------------------------------------
    wire [7:0] kbc_data;
    wire kbc_a20, kbc_reset;
    pc386_kbc #(.US_N(US_N), .US_D(US_D)) kbc (
        .clk(clk), .reset(reset), .access(access && select_kbc), .write(cycle_write), .a2(port[2]),
        .wdata(cycle_wdata[7:0]), .rdata(kbc_data), .irq1(irq1), .irq12(irq12),
        .a20(kbc_a20), .cpu_reset(kbc_reset),
        .key_event_valid(key_event_valid), .key_event_code(key_event_code), .key_event_press(key_event_press),
        .key_event_accept(key_event_accept), .key_event_queued(key_event_queued),
        .key_event_status(key_event_status),
        .mouse_valid(mouse_valid), .mouse_dx(mouse_dx), .mouse_dy(mouse_dy), .mouse_buttons(mouse_buttons),
        .mouse_ready(mouse_ready)
    );
    assign a20m = !kbc_a20 && !port_a_a20;

    // ---- RTC and CMOS -------------------------------------------------------
    wire [7:0] rtc_data;
    pc386_rtc #(.RTC_N(RTC_N), .RTC_D(RTC_D)) rtc (
        .clk(clk), .reset(reset), .access(access && select_rtc), .write(cycle_write), .a0(port[0]),
        .wdata(cycle_wdata[7:0]), .rdata(rtc_data), .irq8(irq8), .nmi_mask(nmi_mask), .busy(cmos_busy),
        .base_kib(base_kib), .extended_kib(extended_kib), .above16m_64k(above16m_64k),
        .disk_present(disk_present), .disk_cylinders(disk_cylinders),
        .disk_heads({3'b000, disk_heads}), .disk_spt({2'b00, disk_spt}),
        .sb_base_high(sb_base_high), .sb_irq(sb_irq), .sb_dma(sb_dma), .ems_pages(ems_pages),
        .floppy_type(floppy_type), .boot_device(boot_device),
        .x87_present(x87_present),
        .wall_valid(wall_valid), .wall_year(wall_year), .wall_month(wall_month), .wall_day(wall_day),
        .wall_hour(wall_hour), .wall_minute(wall_minute), .wall_second(wall_second), .wall_weekday(wall_weekday),
        .record_write(record_write), .record_index(record_index), .record_byte(record_byte),
        .record_load(record_load), .record_pair(record_pair), .record_word(record_word),
        .record_clock_index(record_clock_index), .record_clock_pair(record_clock_pair)
    );

    // ---- ATA ----------------------------------------------------------------
    wire [15:0] ata_data;
    pc386_ata #(.RESET_CLOCKS(ATA_RESET_CLOCKS)) ata (
        .clk(clk), .reset(reset),
        .access(access && (select_ata_block || select_ata_control)), .write(cycle_write), .word(cycle_word),
        .command_block(select_ata_block), .register(port[2:0]), .wdata(cycle_wdata), .rdata(ata_data),
        .irq14(irq14),
        .present(disk_present), .sectors(disk_sectors), .cylinders(disk_cylinders), .heads(disk_heads), .spt(disk_spt),
        .disk_valid(disk_valid), .disk_write(disk_write), .disk_address(disk_address), .disk_wdata(disk_wdata),
        .disk_ready(disk_ready), .disk_rvalid(disk_rvalid), .disk_rdata(disk_rdata),
        .dirty_index(dirty_index), .dirty_word(dirty_word),
        .frozen(disk_frozen), .dirty_clear(disk_dirty_clear), .dirty_clearing(disk_dirty_clearing),
        .writer_busy(disk_writer_busy), .fenced(disk_fenced), .written(disk_written)
    );

    // ---- Floppy controller ----------------------------------------------------
    wire [7:0] fdc_data;
    pc386_fdc #(.US_N(US_N), .US_D(US_D)) fdc (
        .clk(clk), .reset(reset),
        .access(access && select_fdc), .write(cycle_write), .address(port[2:0]), .wdata(cycle_wdata[7:0]),
        .rdata(fdc_data), .irq6(irq6),
        .drq(fdc_drq), .dack_valid(fdc_dack_valid), .dack_tc(fdc_dack_tc), .dack_wdata(fdc_dack_wdata),
        .dack_done(fdc_dack_done), .dack_rdata(fdc_dack_rdata),
        .drive_type(floppy_type), .present(floppy_present), .write_protect(floppy_write_protect),
        .two_sided(floppy_two_sided), .cylinders(floppy_cylinders), .spt(floppy_spt),
        .aux_address(fdc_address), .aux_burstcount(fdc_burstcount), .aux_read(fdc_read), .aux_write(fdc_write),
        .aux_writedata(fdc_writedata), .aux_byteenable(fdc_byteenable), .aux_waitrequest(fdc_waitrequest),
        .aux_readdatavalid(fdc_readdatavalid), .aux_readdata(fdc_readdata),
        .frozen(fdc_frozen), .busy(fdc_busy), .fenced(fdc_fenced), .written(fdc_written)
    );

    // ---- ATAPI CD-ROM (170h-177h, 376h, IRQ 15) ------------------------------
    wire [15:0] atapi_data;
    pc386_atapi #(.RESET_CLOCKS(ATA_RESET_CLOCKS), .RATE_N(CD_RATE_N), .RATE_D(CD_RATE_D)) atapi (
        .clk(clk), .reset(reset),
        .access(access && (select_atapi_block || select_atapi_control)), .write(cycle_write), .word(cycle_word),
        .command_block(select_atapi_block), .reg_addr(port[2:0]), .wdata(cycle_wdata), .rdata(atapi_data),
        .irq15(irq15),
        .present(cd_present), .hold(cd_hold), .busy_out(cd_busy),
        .mem_address(atapi_address), .mem_burstcount(atapi_burstcount), .mem_read(atapi_read),
        .mem_write(atapi_write), .mem_writedata(atapi_writedata), .mem_byteenable(atapi_byteenable),
        .mem_waitrequest(atapi_waitrequest), .mem_readdatavalid(atapi_readdatavalid), .mem_readdata(atapi_readdata)
    );

    // ---- Gameport (200h-207h) -----------------------------------------------
    wire [7:0] gameport_data;
    pc386_gameport #(.US_N(US_N), .US_D(US_D)) gameport (
        .clk(clk), .reset(reset), .access(access && select_gameport), .write(cycle_write),
        .mode(gameport_mode), .controller_buttons(controller_buttons), .rdata(gameport_data)
    );

    // ---- COM1 UART (3F8h-3FFh, IRQ 4) ---------------------------------------
    wire [7:0] uart_data;
    /* verilator lint_off PINCONNECTEMPTY */
    pc386_uart #(.US_N(US_N), .US_D(US_D)) uart (
        .clk(clk), .reset(reset),
        .access(access && select_uart), .write(cycle_write), .address(port[2:0]),
        .wdata(cycle_wdata[7:0]), .rdata(uart_data), .irq(irq4),
        .rx_valid(1'b0), .rx_byte(8'h00),
        .cts_in(1'b0), .dsr_in(1'b0), .ri_in(1'b0), .dcd_in(1'b0),
        .tx_valid(), .tx_byte(), .dtr_out(), .rts_out()
    );
    /* verilator lint_on PINCONNECTEMPTY */

    // ---- MPU-401 MIDI (330h-331h, IRQ 2/9) ----------------------------------
    wire [7:0] mpu401_data;
    pc386_mpu401 mpu401 (
        .clk(clk), .reset(reset),
        .access(access && select_mpu401), .write(cycle_write), .address(port[0]),
        .wdata(cycle_wdata[7:0]), .rdata(mpu401_data), .irq(irq9),
        .tx_valid(mpu_tx_valid), .tx_data(mpu_tx_data), .tx_pop(mpu_tx_pop),
        .rx_push(mpu_rx_push), .rx_data(mpu_rx_data), .rx_full(mpu_rx_full),
        .uart_mode_out(mpu_uart_mode)
    );

    // ---- Read data ----------------------------------------------------------
    always @* begin
        cycle_rdata = 16'hffff;
        if (cycle_inta) cycle_rdata = {8'hff, pic_data};
        else if (select_dma1) cycle_rdata = {8'hff, dma1_data};
        else if (select_pic1 || select_pic2) cycle_rdata = {8'hff, pic_data};
        else if (select_pit) cycle_rdata = {8'hff, pit_data};
        else if (select_kbc) cycle_rdata = {8'hff, kbc_data};
        else if (select_port_b || select_port_a || select_post) cycle_rdata = {8'hff, sysctl_data};
        else if (select_rtc) cycle_rdata = {8'hff, rtc_data};
        else if (select_page) cycle_rdata = {8'hff, pages[port[3:0]]};
        else if (select_dma2) cycle_rdata = {8'hff, dma2_data};
        else if (select_ata_block || select_ata_control) cycle_rdata = ata_data;
        else if (select_atapi_block || select_atapi_control) cycle_rdata = atapi_data;
        else if (select_gameport) cycle_rdata = {8'hff, gameport_data};
        else if (select_uart) cycle_rdata = {8'hff, uart_data};
        else if (select_mpu401) cycle_rdata = {8'hff, mpu401_data};
        else if (select_fdc) cycle_rdata = {8'hff, fdc_data};
        else if (select_sound) cycle_rdata = {8'hff, sound_rdata};
    end

    // ---- Debug sink, CPU reset and FLUSH -----------------------------------
    reg shutdown_previous;
    always @(posedge clk) begin
        debug_valid <= 0;
        cpu_reset <= 0;
        if (reset) begin
            debug_port <= 0; debug_byte <= 0;
            flush_request <= 0; shutdown_previous <= 0;
        end else begin
            if (access && cycle_write && select_debug) begin
                debug_valid <= 1;
                debug_port <= port;
                debug_byte <= cycle_wdata[7:0];
            end
            shutdown_previous <= cpu_shutdown;
            if (kbc_reset || fast_reset || (cpu_shutdown && !shutdown_previous)) flush_request <= 1;
            else if (flush_request && flush_done) begin
                flush_request <= 0;
                cpu_reset <= 1;
            end
        end
    end
    wire unused = ^{dma1_hold, cycle_word};
endmodule
