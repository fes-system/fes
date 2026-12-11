// SPDX-License-Identifier: MIT

// Test top. All arbitration from the CPU to the AT and VGA devices stays
// in the 100 MHz clock domain. The bench provides RAM, ROM, ATA and DDR.
module native_board (
    input wire clk, reset,
    output wire cpu_tick, halted, unsupported,
    output wire [15:0] cs, ip, flags,
    output wire ram_valid, mem_write,
    output wire [23:0] mem_address,
    output wire [1:0] mem_lanes,
    output wire [15:0] mem_wdata,
    input wire [15:0] ram_rdata,
    output wire disk_valid, disk_write, disk_idle,
    output wire [63:0] disk_wdata,
    output wire [23:0] disk_address,
    input wire disk_rvalid,
    input wire [63:0] disk_rdata,
    input wire key_event_valid, key_event_press,
    input wire [7:0] key_event_code,
    output wire key_event_accept,
    output wire debug_valid, speaker,
    output wire [7:0] debug_byte,
    output wire port_access, port_write, vga_access,
    output wire [15:0] port,
    output wire [7:0] port_data,
    output wire [28:0] p1_address,
    output wire [7:0] p1_burstcount,
    output wire p1_read, p1_write,
    output wire [63:0] p1_writedata,
    output wire [7:0] p1_byteenable,
    input wire p1_waitrequest,
    input wire [63:0] p1_readdata,
    input wire p1_readdatavalid,
    output wire [28:0] p2_address,
    output wire [7:0] p2_burstcount,
    output wire p2_write,
    output wire [63:0] p2_writedata,
    input wire p2_waitrequest,
    output wire frame_done,
    output wire [1:0] frame_buffer,
    output wire [9:0] frame_width, frame_height,
    output wire [31:0] scanout_underflows, capture_drops
);
    wire intr, a20m, mem_valid, io_valid, io_write, io_done, inta_valid, inta_done;
    wire [15:0] io_port;
    wire [1:0] io_size;
    wire [31:0] io_wdata, io_rdata;
    wire [7:0] inta_vector;
    wire vga_valid, vga_write, vga_done, video_select, video_done;
    wire [15:0] vga_port, vga_wdata, vga_rdata, video_rdata;

    assign ram_valid = mem_valid && !video_select;
    assign vga_access = video_done;
    pc286_at_bus bus (
        .clk(clk), .reset(reset), .intr(intr), .a20m(a20m),
        .cpu_tick(cpu_tick), .halted(halted), .unsupported(unsupported),
        .mem_valid(mem_valid), .mem_write(mem_write), .mem_address(mem_address),
        .mem_lanes(mem_lanes), .mem_wdata(mem_wdata), .mem_done(ram_valid || video_done),
        .mem_rdata(video_select ? video_rdata : ram_rdata),
        .io_valid(io_valid), .io_write(io_write), .io_port(io_port),
        .io_size(io_size), .io_wdata(io_wdata), .io_done(io_done), .io_rdata(io_rdata),
        .inta_valid(inta_valid), .inta_done(inta_done), .inta_vector(inta_vector)
    );

    /* verilator lint_off PINCONNECTEMPTY */
    pc286_at at (
        .clk(clk), .reset(reset), .a20m(a20m), .intr(intr), .speaker(speaker),
        .io_valid(io_valid), .io_write(io_write), .io_port(io_port),
        .io_size(io_size), .io_wdata(io_wdata), .io_done(io_done), .io_rdata(io_rdata),
        .inta_valid(inta_valid), .inta_done(inta_done), .inta_vector(inta_vector),
        .vga_valid(vga_valid), .vga_write(vga_write), .vga_port(vga_port), .vga_wdata(vga_wdata),
        .vga_done(vga_done), .vga_rdata(vga_rdata), .debug_valid(debug_valid), .debug_byte(debug_byte),
        .key_event_valid(key_event_valid), .key_event_code(key_event_code), .key_event_press(key_event_press),
        .key_event_accept(key_event_accept), .extended_kib(16'd3072),
        .disk_sectors(32'd262080), .disk_cylinders(16'd260), .disk_heads(5'd16), .disk_spt(6'd63),
        .disk_valid(disk_valid), .disk_write(disk_write), .disk_address(disk_address), .disk_wdata(disk_wdata),
        .disk_ready(disk_valid), .disk_rvalid(disk_rvalid), .disk_rdata(disk_rdata)
    );

    pc286_vga display (
        .mem_select(video_select), .mem_done(video_done), .mem_rdata(video_rdata),
        .frame_start(), .frame_count(), .start_latched(), .*
    );
    /* verilator lint_on PINCONNECTEMPTY */

    // Passive probes at the actual ISA access edge, including the value
    // sampled from port B on reads.
    // BSY can clear before the ATA store engine finishes draining.
    assign disk_idle = !at.ata.busy && !at.ata.drq && !at.ata.writer_busy && !disk_valid;
    assign cs = bus.cpu.cpu.cs;
    assign ip = bus.cpu.cpu.ip;
    assign flags = bus.cpu.cpu.flags;
    assign port_access = at.access;
    assign port_write = at.cycle_write;
    assign port = at.port;
    assign port_data = at.cycle_write ? at.cycle_wdata[7:0] : at.cycle_rdata[7:0];
endmodule
