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
    output wire [15:0] isa_port,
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
    /* verilator lint_off PINCONNECTEMPTY */
    pc286_machine machine (
        .stop_cpu(1'b0), .bus_held(), .ram_done(ram_valid), .disk_ready(disk_valid),
        .disk_sectors(32'd262080), .disk_cylinders(16'd260), .disk_heads(5'd16), .disk_spt(6'd63),
        .key_event_queued(), .key_event_status(),
        .dirty_index(7'd0), .dirty_word(), .frozen(1'b0), .dirty_clear(1'b0),
        .dirty_clearing(), .writer_busy(), .fenced(), .written(),
        .present_buffer(2'd3), .frame_sequence(), .*
    );
    /* verilator lint_on PINCONNECTEMPTY */
    assign vga_access = machine.video_done;

    // Passive probes at the actual ISA access edge, including the value
    // sampled from port B on reads.
    // BSY can clear before the ATA store engine finishes draining.
    assign disk_idle = !machine.at.ata.busy && !machine.at.ata.drq && !machine.at.ata.writer_busy && !disk_valid;
    assign cs = machine.bus.cpu.cpu.cs;
    assign ip = machine.bus.cpu.cpu.ip;
    assign flags = machine.bus.cpu.cpu.flags;
    assign port_access = machine.at.access;
    assign port_write = machine.at.cycle_write;
    assign isa_port = machine.at.port;
    assign port_data = machine.at.cycle_write ? machine.at.cycle_wdata[7:0] : machine.at.cycle_rdata[7:0];
endmodule
