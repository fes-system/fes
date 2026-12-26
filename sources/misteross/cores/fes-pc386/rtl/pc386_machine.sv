// SPDX-License-Identifier: MIT
// pc386 machine without the CPU (docs/pc386-machine-design.md, phase M2): the
// AT core, the VGA with its capture writer, the EMS board, the 720p presenter
// and the display plane. The CPU's I/O, INTA, DMA and MMIO ports and DDR ports 1 and
// 2 are the boundary; the shell adds the CPU, fes_hps_ddr (port 0 for guest
// RAM, all three ports in clk) and the mailbox.
//
//   port 1  VRAM: VGA planar writes and reads, scanout line prefetch
//   port 2  plane reads (pc386_plane_bridge), presenter reads, capture writes,
//           EMS board memory, the shell's reads and single beats (aux), the
//           floppy controller's sector reads and writes (pc386_fdc)
//
// port2_reset resets the port 2 arbiter alone, so the shell's aux master can
// use the port while the shell holds the rest of the machine in reset: the
// disk's CRC pass runs while execution is held.
// video is the plane's output in pixel_clk, ready for HDMI. The plane reports
// the picture rectangle (160, 0, 960, 720).
module pc386_machine #(
    parameter bit NATIVE_CAPTURE = 0,
    parameter bit VBE = 0,  // Bochs DISPI and the linear frame buffer (docs/pc386-machine-design.md, VBE)
    parameter integer ISA_N = 1, ISA_D = 12,
    parameter integer PIT_N = 21, PIT_D = 880,
    parameter integer RTC_N = 256, RTC_D = 781250,
    parameter integer US_N = 1, US_D = 100,
    parameter integer DMA_N = 1, DMA_D = 24,
    parameter integer DOT0_N = 1007, DOT0_D = 4000,
    parameter integer DOT1_N = 14161, DOT1_D = 50000,
    parameter integer DOT2_N = 2, DOT2_D = 5,
    parameter integer ATA_RESET_CLOCKS = 1000,
    parameter integer CD_RATE_N = 3, CD_RATE_D = 500,
    parameter integer CDDA_N = 441, CDDA_D = 1000000
) (
    input wire clk, reset, port2_reset,
    input wire [63:0] system_clocks,
    input wire pixel_clk, pixel_locked,
    // CPU I/O and interrupt acknowledge
    input wire io_valid, io_write,
    input wire [15:0] io_port,
    input wire [1:0] io_size,
    input wire [31:0] io_wdata,
    input wire inta_valid,
    output wire io_busy, io_done, inta_done,
    output wire [31:0] io_rdata,
    output wire [7:0] inta_vector,
    output wire intr, a20m,
    input wire cpu_shutdown,
    output wire flush_request,
    input wire flush_done,
    output wire cpu_reset,
    // CPU MMIO, by physical dword address: A0000h-BFFFFh the VGA,
    // E0000h-EFFFFh the EMS board's frame when it is fitted, and with VBE
    // 03E00000h-03FFFFFFh the VGA's linear frame buffer
    input wire mem_valid, mem_write,
    input wire [25:2] mem_address,
    input wire [3:0] mem_byteenable,
    input wire [31:0] mem_wdata,
    output wire mem_ready, mem_rvalid,
    output wire [31:0] mem_rdata,
    // CPU DMA port
    output wire dma_valid, dma_write,
    output wire [23:0] dma_address,
    output wire [7:0] dma_wdata,
    input wire dma_done,
    input wire [7:0] dma_rdata,
    input wire [3:1] dma_drq,
    output wire dma_ack_valid, dma_ack_write, dma_ack_tc,
    output wire [1:0] dma_ack_channel,
    output wire [7:0] dma_ack_wdata,
    input wire dma_ack_done,
    input wire [7:0] dma_ack_rdata,
    input wire dma_drq5,
    output wire dma_ack16_valid, dma_ack16_write, dma_ack16_tc,
    output wire [15:0] dma_ack16_wdata,
    input wire dma_ack16_done,
    input wire [15:0] dma_ack16_rdata,
    input wire [15:0] device_irq,
    output wire speaker, nmi_mask,
    // Sound-device port; the shell places pc386_audio beside this machine.
    output wire sound_access, sound_write, sound_adlib,
    output wire [3:0] sound_address,
    output wire [7:0] sound_wdata,
    input wire [7:0] sound_rdata,
    output wire post_valid,
    output wire [7:0] post_code,
    output wire debug_valid,
    output wire [15:0] debug_port,
    output wire [7:0] debug_byte,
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
    input wire [15:0] base_kib, extended_kib, above16m_64k,
    input wire [7:0] sb_base_high, sb_irq, sb_dma,
    input wire [7:0] ems_pages,             // EMS board size in 16 KiB pages, 0 when not fitted
    output wire cmos_busy,
    input wire wall_valid,
    input wire [15:0] wall_year,
    input wire [7:0] wall_month, wall_day, wall_hour, wall_minute, wall_second, wall_weekday,
    input wire x87_present,                 // the i386dx+387 identity: CMOS 14h bit 1
    output wire x87_f0,                     // a write to port F0h: clear the board's BUSY# latch
    output wire x87_f1,                     // a write to port F1h: reset the coprocessor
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
    input wire disk_frozen,
    input wire disk_dirty_clear,
    output wire disk_dirty_clearing,
    output wire disk_writer_busy,
    output wire disk_fenced,
    output wire disk_written,
    // Floppy drives (pc386_fdc): the disks' geometry, the store fence and
    // the controller's port 2 traffic still in flight
    input wire [1:0][2:0] floppy_type,
    input wire [1:0] boot_device,           // CMOS boot order: 0 hard disk, 1 A:, 2 CD
    input wire [1:0] floppy_present, floppy_write_protect, floppy_two_sided,
    input wire [1:0][6:0] floppy_cylinders,
    input wire [1:0][5:0] floppy_spt,
    input wire fdc_frozen,
    output wire fdc_busy, fdc_fenced,
    output wire [1:0] fdc_written,
    // fes.media.pc-floppy's CRC pass over a committed drive's image
    // (pc386_floppy_verify)
    input wire [1:0] floppy_verify,
    input wire [1:0][12:0] floppy_sectors,
    input wire [1:0][31:0] floppy_crc,
    output wire [1:0] floppy_verify_done,
    output wire floppy_verify_match,
    input wire cd_present,
    input wire cd_hold,
    output wire cd_busy,
    output wire signed [15:0] cdda_left, cdda_right,
    output wire [31:0] cdda_underruns,
    input wire audio_request,
    output wire midi_busy,
    output wire signed [15:0] midi_left, midi_right,
    output wire record_write,
    output wire [6:0] record_index,
    output wire [7:0] record_byte,
    output wire record_load,
    output wire [5:0] record_pair,
    input wire [15:0] record_word,
    input wire [2:0] record_clock_index,
    output wire [15:0] record_clock_pair,
    // DDR port 1
    output wire [28:0] p1_address,
    output wire [7:0] p1_burstcount,
    output wire p1_read, p1_write,
    output wire [63:0] p1_writedata,
    output wire [7:0] p1_byteenable,
    input wire p1_waitrequest,
    input wire [63:0] p1_readdata,
    input wire p1_readdatavalid,
    // DDR port 2
    output wire [28:0] p2_address,
    output wire [7:0] p2_burstcount,
    output wire p2_read, p2_write,
    output wire [63:0] p2_writedata,
    output wire [7:0] p2_byteenable,
    input wire p2_waitrequest,
    input wire [63:0] p2_readdata,
    input wire p2_readdatavalid,
    // The shell's reads and single-beat writes on port 2 (read data on p2_readdata)
    input wire [28:0] aux_address,
    input wire [7:0] aux_burstcount,
    input wire aux_read, aux_write,
    input wire [63:0] aux_writedata,
    input wire [7:0] aux_byteenable,
    output wire aux_waitrequest,
    output wire aux_readdatavalid,
    // Display plane control (fes.video.session-display) and output
    input wire display_request,
    input wire [6:0] display_opcode,
    input wire [7:0] display_index,
    input wire [15:0] display_argument,
    output wire display_response_valid, display_response_error,
    output wire [15:0] display_response_data,
    output wire display_quiesced,
    output wire [27:0] video,
    // Trace and counters
    output wire frame_start, frame_done, start_latched,
    output wire [15:0] frame_count,
    output wire [1:0] frame_buffer,
    output wire [9:0] frame_width, frame_height,
    output wire [31:0] scanout_underflows, capture_drops, present_underflows, plane_underflows, frames_shown,
    output wire [27:0] presenter_video
);
    wire vga_valid, vga_write, vga_done;
    wire [15:0] vga_port;
    wire vga_word;
    wire [15:0] vga_wdata, vga_rdata;
    wire ems_reg_write;
    wire [1:0] ems_reg_index;
    wire [7:0] ems_reg_wdata;
    // The 8237's memory cycles: into the EMS board's frame when it is fitted,
    // else to the CPU's DMA port.
    wire at_dma_valid, at_dma_write, at_dma_done, ems_dma_done;
    wire [23:0] at_dma_address;
    wire [7:0] at_dma_wdata, at_dma_rdata, ems_dma_rdata;
    wire dma_in_frame = ems_pages != 8'd0 && at_dma_address[23:16] == 8'h0e;
    assign dma_valid = at_dma_valid && !dma_in_frame;
    assign dma_write = at_dma_write;
    assign dma_address = at_dma_address;
    assign dma_wdata = at_dma_wdata;
    assign at_dma_done = dma_in_frame ? ems_dma_done : dma_done;
    assign at_dma_rdata = dma_in_frame ? ems_dma_rdata : dma_rdata;
    // The controller's image port, and port 2's floppy master behind the CRC
    // pass that shares it.
    wire [28:0] fdc_address, fv_address, atapi_address, cdda_address, mpu_address;
    wire [7:0] fdc_burstcount, fdc_byteenable, fv_burstcount, fv_byteenable, atapi_burstcount, atapi_byteenable, cdda_burstcount, cdda_byteenable, mpu_burstcount, mpu_byteenable;
    wire fdc_read, fdc_write, fdc_waitrequest, fdc_readdatavalid;
    wire fv_read, fv_write, fv_waitrequest, fv_readdatavalid;
    wire atapi_read, atapi_write, atapi_waitrequest, atapi_readdatavalid;
    wire cdda_read, cdda_write, cdda_waitrequest, cdda_readdatavalid;
    wire mpu_read, mpu_write, mpu_waitrequest, mpu_readdatavalid;
    wire mpu_tx_valid, mpu_tx_pop, mpu_rx_push, mpu_rx_full, mpu_uart_mode;
    wire [7:0] mpu_tx_data, mpu_rx_data;
    wire atapi_busy, cdda_busy;
    wire [63:0] fdc_writedata, fv_writedata, atapi_writedata, cdda_writedata, mpu_writedata;
    pc386_floppy_verify floppy_verify_pass (
        .clk(clk), .reset(port2_reset),
        .verify(floppy_verify), .sectors(floppy_sectors), .crc(floppy_crc),
        .done(floppy_verify_done), .match(floppy_verify_match),
        .fdc_address(fdc_address), .fdc_burstcount(fdc_burstcount), .fdc_read(fdc_read), .fdc_write(fdc_write),
        .fdc_writedata(fdc_writedata), .fdc_byteenable(fdc_byteenable), .fdc_waitrequest(fdc_waitrequest),
        .fdc_readdatavalid(fdc_readdatavalid),
        .port_address(fv_address), .port_burstcount(fv_burstcount), .port_read(fv_read), .port_write(fv_write),
        .port_writedata(fv_writedata), .port_byteenable(fv_byteenable), .port_waitrequest(fv_waitrequest),
        .port_readdatavalid(fv_readdatavalid), .readdata(p2_readdata)
    );
    pc386_at_core #(
        .ISA_N(ISA_N), .ISA_D(ISA_D), .PIT_N(PIT_N), .PIT_D(PIT_D), .RTC_N(RTC_N), .RTC_D(RTC_D),
        .US_N(US_N), .US_D(US_D), .DMA_N(DMA_N), .DMA_D(DMA_D), .ATA_RESET_CLOCKS(ATA_RESET_CLOCKS),
        .CD_RATE_N(CD_RATE_N), .CD_RATE_D(CD_RATE_D), .VBE(VBE)
    ) at (
        .clk(clk), .reset(reset),
        .io_valid(io_valid), .io_write(io_write), .io_port(io_port), .io_size(io_size), .io_wdata(io_wdata),
        .inta_valid(inta_valid), .io_busy(io_busy), .io_done(io_done), .inta_done(inta_done),
        .io_rdata(io_rdata), .inta_vector(inta_vector), .intr(intr), .a20m(a20m),
        .cpu_shutdown(cpu_shutdown), .flush_request(flush_request), .flush_done(flush_done), .cpu_reset(cpu_reset),
        .dma_valid(at_dma_valid), .dma_write(at_dma_write), .dma_address(at_dma_address),
        .dma_wdata(at_dma_wdata), .dma_done(at_dma_done), .dma_rdata(at_dma_rdata), .dma_drq(dma_drq),
        .dma_ack_valid(dma_ack_valid), .dma_ack_write(dma_ack_write), .dma_ack_tc(dma_ack_tc),
        .dma_ack_channel(dma_ack_channel), .dma_ack_wdata(dma_ack_wdata), .dma_ack_done(dma_ack_done),
        .dma_ack_rdata(dma_ack_rdata),
        .dma_drq5(dma_drq5),
        .dma_ack16_valid(dma_ack16_valid), .dma_ack16_write(dma_ack16_write), .dma_ack16_tc(dma_ack16_tc),
        .dma_ack16_wdata(dma_ack16_wdata), .dma_ack16_done(dma_ack16_done), .dma_ack16_rdata(dma_ack16_rdata),
        .vga_valid(vga_valid), .vga_write(vga_write), .vga_port(vga_port), .vga_word(vga_word),
        .vga_wdata(vga_wdata), .vga_done(vga_done), .vga_rdata(vga_rdata),
        .sound_access(sound_access), .sound_write(sound_write), .sound_adlib(sound_adlib),
        .sound_address(sound_address), .sound_wdata(sound_wdata), .sound_rdata(sound_rdata),
        .device_irq(device_irq), .speaker(speaker), .nmi_mask(nmi_mask),
        .post_valid(post_valid), .post_code(post_code),
        .debug_valid(debug_valid), .debug_port(debug_port), .debug_byte(debug_byte),
        .key_event_valid(key_event_valid), .key_event_code(key_event_code), .key_event_press(key_event_press),
        .key_event_accept(key_event_accept), .key_event_queued(key_event_queued),
        .key_event_status(key_event_status),
        .mouse_valid(mouse_valid), .mouse_dx(mouse_dx), .mouse_dy(mouse_dy), .mouse_buttons(mouse_buttons),
        .mouse_ready(mouse_ready),
        .controller_buttons(controller_buttons),
        .gameport_mode(gameport_mode),
        .base_kib(base_kib), .extended_kib(extended_kib), .above16m_64k(above16m_64k),
        .sb_base_high(sb_base_high), .sb_irq(sb_irq), .sb_dma(sb_dma), .ems_pages(ems_pages),
        .ems_reg_write(ems_reg_write), .ems_reg_index(ems_reg_index), .ems_reg_wdata(ems_reg_wdata),
        .cmos_busy(cmos_busy), .x87_present(x87_present), .x87_f0(x87_f0), .x87_f1(x87_f1),
        .wall_valid(wall_valid), .wall_year(wall_year), .wall_month(wall_month), .wall_day(wall_day),
        .wall_hour(wall_hour), .wall_minute(wall_minute), .wall_second(wall_second), .wall_weekday(wall_weekday),
        .disk_present(disk_present), .disk_sectors(disk_sectors), .disk_cylinders(disk_cylinders),
        .disk_heads(disk_heads), .disk_spt(disk_spt),
        .disk_valid(disk_valid), .disk_write(disk_write), .disk_address(disk_address), .disk_wdata(disk_wdata),
        .disk_ready(disk_ready), .disk_rvalid(disk_rvalid), .disk_rdata(disk_rdata),
        .dirty_index(dirty_index), .dirty_word(dirty_word),
        .disk_frozen(disk_frozen), .disk_dirty_clear(disk_dirty_clear), .disk_dirty_clearing(disk_dirty_clearing),
        .disk_writer_busy(disk_writer_busy), .disk_fenced(disk_fenced), .disk_written(disk_written),
        .floppy_type(floppy_type), .boot_device(boot_device),
        .floppy_present(floppy_present), .floppy_write_protect(floppy_write_protect),
        .floppy_two_sided(floppy_two_sided), .floppy_cylinders(floppy_cylinders), .floppy_spt(floppy_spt),
        .fdc_address(fdc_address), .fdc_burstcount(fdc_burstcount), .fdc_read(fdc_read), .fdc_write(fdc_write),
        .fdc_writedata(fdc_writedata), .fdc_byteenable(fdc_byteenable), .fdc_waitrequest(fdc_waitrequest),
        .fdc_readdatavalid(fdc_readdatavalid), .fdc_readdata(p2_readdata), .fdc_frozen(fdc_frozen),
        .fdc_busy(fdc_busy), .fdc_fenced(fdc_fenced), .fdc_written(fdc_written),
        .cd_present(cd_present), .cd_hold(cd_hold), .cd_busy(atapi_busy),
        .atapi_address(atapi_address), .atapi_burstcount(atapi_burstcount), .atapi_read(atapi_read),
        .atapi_write(atapi_write), .atapi_writedata(atapi_writedata), .atapi_byteenable(atapi_byteenable),
        .atapi_waitrequest(atapi_waitrequest), .atapi_readdatavalid(atapi_readdatavalid), .atapi_readdata(p2_readdata),
        .mpu_tx_valid(mpu_tx_valid), .mpu_tx_data(mpu_tx_data), .mpu_tx_pop(mpu_tx_pop),
        .mpu_rx_push(mpu_rx_push), .mpu_rx_data(mpu_rx_data), .mpu_rx_full(mpu_rx_full),
        .mpu_uart_mode(mpu_uart_mode),
        .record_write(record_write), .record_index(record_index), .record_byte(record_byte),
        .record_load(record_load), .record_pair(record_pair), .record_word(record_word),
        .record_clock_index(record_clock_index), .record_clock_pair(record_clock_pair)
    );

    pc386_cdda #(.CDDA_N(CDDA_N), .CDDA_D(CDDA_D)) cdda (
        .clk(clk), .reset(port2_reset),
        .present(cd_present), .hold(cd_hold), .busy_out(cdda_busy),
        .mem_address(cdda_address), .mem_burstcount(cdda_burstcount), .mem_read(cdda_read),
        .mem_write(cdda_write), .mem_writedata(cdda_writedata), .mem_byteenable(cdda_byteenable),
        .mem_waitrequest(cdda_waitrequest), .mem_readdatavalid(cdda_readdatavalid), .mem_readdata(p2_readdata),
        .cdda_left(cdda_left), .cdda_right(cdda_right), .underruns(cdda_underruns)
    );
    assign cd_busy = atapi_busy || cdda_busy;

    pc386_mpu401_bridge mpu401_bridge (
        .clk(clk), .reset(port2_reset),
        .hold(cd_hold), .system_clocks(system_clocks[55:0]), .audio_request(audio_request),
        .busy_out(midi_busy),
        .tx_valid(mpu_tx_valid), .tx_data(mpu_tx_data), .tx_pop(mpu_tx_pop),
        .rx_push(mpu_rx_push), .rx_data(mpu_rx_data), .rx_full(mpu_rx_full),
        .uart_mode(mpu_uart_mode),
        .mem_address(mpu_address), .mem_burstcount(mpu_burstcount), .mem_read(mpu_read),
        .mem_write(mpu_write), .mem_writedata(mpu_writedata), .mem_byteenable(mpu_byteenable),
        .mem_waitrequest(mpu_waitrequest), .mem_readdatavalid(mpu_readdatavalid), .mem_readdata(p2_readdata),
        .midi_left(midi_left), .midi_right(midi_right)
    );

    // MMIO: the frame goes to the board, everything else to the VGA. The CPU
    // waits for a read's answer before it sends another access, so at most
    // one of them answers in a clock. The CPU sends the linear frame buffer
    // as MMIO only with VBE (fes_i386_pkg::attr's lfb).
    wire lfb_select = mem_address[25:21] == 5'h1f;
    wire ems_select = !lfb_select && mem_address[19:16] == 4'he;
    wire vga_ready, vga_rvalid, ems_ready, ems_rvalid;
    wire [31:0] vga_rdata32, ems_rdata;
    assign mem_ready = ems_select ? ems_ready : vga_ready;
    assign mem_rvalid = vga_rvalid || ems_rvalid;
    assign mem_rdata = ems_rvalid ? ems_rdata : vga_rdata32;
    wire [28:0] ems_address;
    wire ems_read, ems_write, ems_waitrequest, ems_readdatavalid;
    wire [63:0] ems_writedata;
    wire [7:0] ems_byteenable;
    pc386_ems ems (
        .clk(clk), .reset(reset), .pages(ems_pages),
        .reg_write(ems_reg_write), .reg_index(ems_reg_index), .reg_wdata(ems_reg_wdata),
        .mem_valid(mem_valid && ems_select), .mem_write(mem_write), .mem_address(mem_address[15:2]),
        .mem_byteenable(mem_byteenable), .mem_wdata(mem_wdata), .mem_ready(ems_ready),
        .mem_rvalid(ems_rvalid), .mem_rdata(ems_rdata),
        .dma_valid(at_dma_valid && dma_in_frame), .dma_write(at_dma_write), .dma_address(at_dma_address[15:0]),
        .dma_wdata(at_dma_wdata), .dma_done(ems_dma_done), .dma_rdata(ems_dma_rdata),
        .p2_address(ems_address), .p2_read(ems_read), .p2_write(ems_write), .p2_writedata(ems_writedata),
        .p2_byteenable(ems_byteenable), .p2_waitrequest(ems_waitrequest), .p2_readdata(p2_readdata),
        .p2_readdatavalid(ems_readdatavalid)
    );

    wire [28:0] capture_address;
    wire [7:0] capture_burstcount;
    wire capture_write, capture_waitrequest;
    wire [63:0] capture_writedata;
    wire [1:0] present_buffer;
    wire [15:0] frame_sequence;
    pc386_vga #(.NATIVE_CAPTURE(NATIVE_CAPTURE), .VBE(VBE), .DOT0_N(DOT0_N), .DOT0_D(DOT0_D),
                .DOT1_N(DOT1_N), .DOT1_D(DOT1_D), .DOT2_N(DOT2_N), .DOT2_D(DOT2_D)) vga (
        .system_clocks(system_clocks),
        .clk(clk), .reset(reset),
        .io_valid(vga_valid), .io_write(vga_write), .io_word(vga_word), .io_port(vga_port), .io_wdata(vga_wdata),
        .io_done(vga_done), .io_rdata(vga_rdata),
        .mem_valid(mem_valid && !ems_select), .mem_write(mem_write), .mem_lfb(lfb_select),
        .mem_address(mem_address[20:2]),
        .mem_byteenable(mem_byteenable), .mem_wdata(mem_wdata), .mem_ready(vga_ready),
        .mem_rvalid(vga_rvalid), .mem_rdata(vga_rdata32),
        .p1_address(p1_address), .p1_burstcount(p1_burstcount), .p1_read(p1_read), .p1_write(p1_write),
        .p1_writedata(p1_writedata), .p1_byteenable(p1_byteenable), .p1_waitrequest(p1_waitrequest),
        .p1_readdata(p1_readdata), .p1_readdatavalid(p1_readdatavalid),
        .cap_address(capture_address), .cap_burstcount(capture_burstcount), .cap_write(capture_write),
        .cap_writedata(capture_writedata), .cap_waitrequest(capture_waitrequest),
        .frame_buffer(frame_buffer), .frame_width(frame_width), .frame_height(frame_height),
        .frame_sequence(frame_sequence), .present_buffer(present_buffer),
        .frame_start(frame_start), .frame_done(frame_done), .start_latched(start_latched),
        .frame_count(frame_count), .scanout_underflows(scanout_underflows), .capture_drops(capture_drops)
    );

    (* async_reg = "true" *) reg [1:0] pixel_reset_sync;
    always @(posedge pixel_clk) pixel_reset_sync <= {pixel_reset_sync[0], reset || !pixel_locked};
    wire pixel_reset = pixel_reset_sync[1];
    initial pixel_reset_sync = 2'b11;
    // The 720p timing follows the pixel PLL alone, not the machine.
    (* async_reg = "true" *) reg [1:0] timing_reset_sync;
    always @(posedge pixel_clk) timing_reset_sync <= {timing_reset_sync[0], !pixel_locked};
    wire timing_reset = timing_reset_sync[1];
    initial timing_reset_sync = 2'b11;

    wire [28:0] present_address;
    wire [7:0] present_burstcount;
    wire present_read, present_waitrequest, present_readdatavalid;
    pc386_presenter presenter (
        .clk(clk), .reset(reset),
        .frame_buffer(frame_buffer), .frame_width(frame_width), .frame_height(frame_height),
        .frame_sequence(frame_sequence), .present_buffer(present_buffer),
        .ddr_address(present_address), .ddr_burstcount(present_burstcount), .ddr_read(present_read),
        .ddr_waitrequest(present_waitrequest), .ddr_readdata(p2_readdata),
        .ddr_readdatavalid(present_readdatavalid),
        .pixel_clk(pixel_clk), .pixel_reset(pixel_reset), .timing_reset(timing_reset),
        .video(presenter_video), .underflows(present_underflows), .frames_shown(frames_shown)
    );

    wire plane_hold, plane_ddr_reset, plane_ddr_drained, plane_read, plane_waitrequest, plane_readdatavalid;
    wire [27:0] plane_address;
    wire [7:0] plane_burstcount;
    wire [127:0] plane_readdata;
    wire [28:0] bridge_address;
    wire [7:0] bridge_burstcount;
    wire bridge_read, bridge_waitrequest, bridge_readdatavalid;
    /* verilator lint_off PINCONNECTEMPTY */
    fes_display_plane #(
        .PICTURE_LEFT(16'd160), .PICTURE_TOP(16'd0), .PICTURE_WIDTH(16'd960), .PICTURE_HEIGHT(16'd720)
    ) display (
        .clk_sys(clk), .pixel_clk(pixel_clk), .reset_hold(!pixel_locked), .exec_reset(reset),
        .request(display_request), .opcode(display_opcode), .index(display_index), .argument(display_argument),
        .response_valid(display_response_valid), .response_error(display_response_error),
        .response_data(display_response_data), .quiesced_sys(display_quiesced),
        .machine(presenter_video), .video(video), .ui_active(), .locked(), .displayed_sequence(),
        .underflows(plane_underflows), .faulted(),
        .ddr_hold(plane_hold), .ddr_reset(plane_ddr_reset), .ddr_drained(plane_ddr_drained),
        .ddr_address(plane_address), .ddr_burstcount(plane_burstcount), .ddr_read(plane_read),
        .ddr_waitrequest(plane_waitrequest), .ddr_readdata(plane_readdata), .ddr_readdatavalid(plane_readdatavalid)
    );
    /* verilator lint_on PINCONNECTEMPTY */
    pc386_plane_bridge bridge (
        .clk(clk), .reset(reset), .pixel_clk(pixel_clk), .pixel_reset(pixel_reset),
        .ddr_hold(plane_hold), .ddr_reset(plane_ddr_reset), .ddr_drained(plane_ddr_drained),
        .plane_address(plane_address), .plane_burstcount(plane_burstcount), .plane_read(plane_read),
        .plane_waitrequest(plane_waitrequest), .plane_readdata(plane_readdata),
        .plane_readdatavalid(plane_readdatavalid),
        .port_address(bridge_address), .port_burstcount(bridge_burstcount), .port_read(bridge_read),
        .port_waitrequest(bridge_waitrequest), .port_readdata(p2_readdata), .port_readdatavalid(bridge_readdatavalid)
    );

    pc386_port2 port2 (
        .clk(clk), .reset(port2_reset),
        .plane_address(bridge_address), .plane_burstcount(bridge_burstcount), .plane_read(bridge_read),
        .plane_waitrequest(bridge_waitrequest), .plane_readdatavalid(bridge_readdatavalid),
        .present_address(present_address), .present_burstcount(present_burstcount), .present_read(present_read),
        .present_waitrequest(present_waitrequest), .present_readdatavalid(present_readdatavalid),
        .capture_address(capture_address), .capture_burstcount(capture_burstcount), .capture_write(capture_write),
        .capture_writedata(capture_writedata), .capture_waitrequest(capture_waitrequest),
        .ems_address(ems_address), .ems_read(ems_read), .ems_write(ems_write), .ems_writedata(ems_writedata),
        .ems_byteenable(ems_byteenable), .ems_waitrequest(ems_waitrequest), .ems_readdatavalid(ems_readdatavalid),
        .aux_address(aux_address), .aux_burstcount(aux_burstcount), .aux_read(aux_read), .aux_write(aux_write),
        .aux_writedata(aux_writedata),
        .aux_byteenable(aux_byteenable), .aux_waitrequest(aux_waitrequest), .aux_readdatavalid(aux_readdatavalid),
        .fdc_address(fv_address), .fdc_burstcount(fv_burstcount), .fdc_read(fv_read), .fdc_write(fv_write),
        .fdc_writedata(fv_writedata), .fdc_byteenable(fv_byteenable), .fdc_waitrequest(fv_waitrequest),
        .fdc_readdatavalid(fv_readdatavalid),
        .atapi_address(atapi_address), .atapi_burstcount(atapi_burstcount), .atapi_read(atapi_read),
        .atapi_write(atapi_write), .atapi_writedata(atapi_writedata), .atapi_byteenable(atapi_byteenable),
        .atapi_waitrequest(atapi_waitrequest), .atapi_readdatavalid(atapi_readdatavalid),
        .cdda_address(cdda_address), .cdda_burstcount(cdda_burstcount), .cdda_read(cdda_read),
        .cdda_write(cdda_write), .cdda_writedata(cdda_writedata), .cdda_byteenable(cdda_byteenable),
        .cdda_waitrequest(cdda_waitrequest), .cdda_readdatavalid(cdda_readdatavalid),
        .mpu_address(mpu_address), .mpu_burstcount(mpu_burstcount), .mpu_read(mpu_read),
        .mpu_write(mpu_write), .mpu_writedata(mpu_writedata), .mpu_byteenable(mpu_byteenable),
        .mpu_waitrequest(mpu_waitrequest), .mpu_readdatavalid(mpu_readdatavalid),
        .address(p2_address), .burstcount(p2_burstcount), .read(p2_read), .write(p2_write),
        .writedata(p2_writedata), .byteenable(p2_byteenable), .waitrequest(p2_waitrequest),
        .readdatavalid(p2_readdatavalid)
    );
endmodule
