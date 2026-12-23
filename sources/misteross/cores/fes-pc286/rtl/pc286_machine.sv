// SPDX-License-Identifier: MIT

// All device arbitration is synchronous to the 100 MHz fabric. The
// backing store can stall any beat. A response completes it exactly once.
module pc286_machine #(
    parameter bit PROTECTED_ENTRY = 0
) (
    input wire clk, reset,
    output wire cpu_tick, halted, unsupported,
    input wire stop_cpu, ram_done,
    output wire bus_held,
    output wire ram_valid, mem_write,
    output wire [23:0] mem_address,
    output wire [1:0] mem_lanes,
    output wire [15:0] mem_wdata,
    input wire [15:0] ram_rdata,
    output wire key_event_queued,
    output wire [11:0] key_event_status,
    input wire [6:0] dirty_index,
    output wire [15:0] dirty_word,
    input wire frozen, dirty_clear,
    output wire dirty_clearing, writer_busy, fenced, written,
    input wire [31:0] disk_sectors,
    input wire [15:0] disk_cylinders,
    input wire [4:0] disk_heads,
    input wire [5:0] disk_spt,
    input wire disk_ready,
    output wire disk_valid, disk_write,
    output wire [63:0] disk_wdata,
    output wire [23:0] disk_address,
    input wire disk_rvalid,
    input wire [63:0] disk_rdata,
    input wire key_event_valid, key_event_press,
    input wire [7:0] key_event_code,
    output wire key_event_accept,
    output wire debug_valid, speaker,
    output wire [7:0] debug_byte,
    input wire [1:0] present_buffer,
    output wire [15:0] frame_sequence,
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
    wire hold, hlda, ram_wait;
    wire [1:0] rom_waits;
    assign bus_held = hlda;
    pc286_at_bus #(.PROTECTED_ENTRY(PROTECTED_ENTRY)) bus (
        .hold(hold || stop_cpu), .hlda(hlda), .ram_wait(ram_wait), .rom_waits(rom_waits),
        .clk(clk), .reset(reset), .intr(intr), .a20m(a20m),
        .cpu_tick(cpu_tick), .halted(halted), .unsupported(unsupported),
        .mem_valid(mem_valid), .mem_write(mem_write), .mem_address(mem_address),
        .mem_lanes(mem_lanes), .mem_wdata(mem_wdata), .mem_done(ram_done || video_done),
        .mem_rdata(video_select ? video_rdata : ram_rdata),
        .io_valid(io_valid), .io_write(io_write), .io_port(io_port),
        .io_size(io_size), .io_wdata(io_wdata), .io_done(io_done), .io_rdata(io_rdata),
        .inta_valid(inta_valid), .inta_done(inta_done), .inta_vector(inta_vector)
    );

    /* verilator lint_off PINCONNECTEMPTY */
    pc286_at #(.PROTECTED_ENTRY(PROTECTED_ENTRY)) at (
        .cpu_tick(cpu_tick), .hold(hold), .hlda(hlda), .ram_wait(ram_wait), .rom_waits(rom_waits),
        .clk(clk), .reset(reset), .a20m(a20m), .intr(intr), .speaker(speaker),
        .io_valid(io_valid), .io_write(io_write), .io_port(io_port),
        .io_size(io_size), .io_wdata(io_wdata), .io_done(io_done), .io_rdata(io_rdata),
        .inta_valid(inta_valid), .inta_done(inta_done), .inta_vector(inta_vector),
        .vga_valid(vga_valid), .vga_write(vga_write), .vga_port(vga_port), .vga_wdata(vga_wdata),
        .vga_done(vga_done), .vga_rdata(vga_rdata), .debug_valid(debug_valid), .debug_byte(debug_byte),
        .key_event_valid(key_event_valid), .key_event_code(key_event_code), .key_event_press(key_event_press),
        .key_event_accept(key_event_accept), .extended_kib(16'd3072),
        .key_event_queued(key_event_queued), .key_event_status(key_event_status),
        .dirty_index(dirty_index), .dirty_word(dirty_word), .frozen(frozen), .dirty_clear(dirty_clear),
        .dirty_clearing(dirty_clearing), .writer_busy(writer_busy), .fenced(fenced), .written(written),
        .disk_sectors(disk_sectors), .disk_cylinders(disk_cylinders), .disk_heads(disk_heads), .disk_spt(disk_spt),
        .disk_valid(disk_valid), .disk_write(disk_write), .disk_address(disk_address), .disk_wdata(disk_wdata),
        .disk_ready(disk_ready), .disk_rvalid(disk_rvalid), .disk_rdata(disk_rdata)
    );

    pc286_vga display (
        .mem_select(video_select), .mem_done(video_done), .mem_rdata(video_rdata),
        .frame_start(), .frame_count(), .start_latched(), .*
    );
    /* verilator lint_on PINCONNECTEMPTY */
endmodule
