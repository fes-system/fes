// SPDX-License-Identifier: MIT
// Passive probes only. The simulated host reaches the machine via
// the actual GP mailbox, all three DDR ports and the pixel clock.
module pc286_system_tb #(
    parameter bit PROTECTED_ENTRY = 0
) (
    output wire [1:0] buffer_index,
    output wire [9:0] width, height,
    output wire pm, cpu_tick, shutting_down,
    output wire [15:0] isa_port,
    output wire isa_write, isa_access,
    output wire debug_valid, unsupported,
    output wire [7:0] debug_byte,
    output wire [15:0] cs, ip,
    output wire [31:0] frames,
    input wire clk, pixel_clk, pixel_locked,
    // The HPS's GP mailbox
    input wire [31:0] gpo,
    input wire [127:0] build_id,
    output wire [31:0] gpi,
    // Held execution (the audio's silence), fes_hps_ddr's hold and its resets
    output wire exec_reset,
    output wire ddr_hold,
    input wire p0_reset, p1_reset, p2_reset,
    // The plane's output, in pixel_clk
    output wire [27:0] video,
    // Mixer output at 48 kHz
    output wire signed [15:0] sample,
    // DDR port 0
    output wire [27:0] p0_address,
    output wire [7:0] p0_burstcount,
    output wire p0_read, p0_write,
    output wire [127:0] p0_writedata,
    output wire [15:0] p0_byteenable,
    input wire p0_waitrequest,
    input wire [127:0] p0_readdata,
    input wire p0_readdatavalid,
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
    input wire p2_readdatavalid
);
    pc286_system #(.PROTECTED_ENTRY(PROTECTED_ENTRY)) system (.*);
    assign buffer_index = system.frame_buffer;
    assign width = system.frame_width;
    assign height = system.frame_height;
`ifdef PC286_PIPELINE
    assign pm = 1'b0;
`else
    assign pm = system.machine.bus.cpu.cpu.protected_mode;
`endif
    assign cpu_tick = system.machine.cpu_tick;
    assign shutting_down = system.machine.bus.cpu.phase == 1 &&
                           system.machine.bus.cpu.status == 4 && !system.machine.bus.cpu.address[1];
    assign isa_port = system.machine.at.port;
    assign isa_access = system.machine.at.access;
    assign isa_write = system.machine.at.cycle_write;
    assign debug_valid = system.machine.debug_valid;
    assign debug_byte = system.machine.debug_byte;
    assign unsupported = system.machine.unsupported;
    assign cs = system.machine.bus.cpu.cpu.cs;
    assign ip = system.machine.bus.cpu.cpu.ip;
    assign frames = system.presenter.frames_shown;
endmodule
