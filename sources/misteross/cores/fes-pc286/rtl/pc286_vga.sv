// SPDX-License-Identifier: MIT

// Native 286 VGA window and the byte-port cycles already decoded by pc286_at.
// The CPU holds the address and lanes until mem_done. A0 is carried by the
// lanes, while A1 selects the low or high half of a VGA dword.
module pc286_vga (
    input wire clk, reset,
    input wire mem_valid, mem_write,
    input wire [23:0] mem_address,
    input wire [1:0] mem_lanes,
    input wire [15:0] mem_wdata,
    output wire mem_select, mem_done,
    output wire [15:0] mem_rdata,
    input wire vga_valid, vga_write,
    input wire [15:0] vga_port, vga_wdata,
    output wire vga_done,
    output wire [15:0] vga_rdata,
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
    output wire frame_start, frame_done, start_latched,
    output wire [15:0] frame_count,
    input wire [1:0] present_buffer,
    output wire [15:0] frame_sequence,
    output wire [1:0] frame_buffer,
    output wire [9:0] frame_width, frame_height,
    output wire [31:0] scanout_underflows, capture_drops
);
    assign mem_select = mem_address[23:17] == 7'h05;  // A0000h-BFFFFh
    wire upper = mem_address[1];
    wire [3:0] enables = upper ? {mem_lanes, 2'b00} : {2'b00, mem_lanes};
    wire [31:0] wdata = upper ? {mem_wdata, 16'd0} : {16'd0, mem_wdata};
    wire [31:0] rdata;
    assign mem_rdata = upper ? rdata[31:16] : rdata[15:0];

    // Writes retire when the VGA accepts them into its FIFO. After read
    // acceptance, drop the request even on the edge that returns the data.
    logic read_pending;
    wire ready, rvalid;
    wire active = !reset && mem_valid && mem_select;
    wire request = active && !read_pending;
    assign mem_done = active && (read_pending ? rvalid : mem_write && ready);
    always_ff @(posedge clk) begin
        if (reset || rvalid) read_pending <= 0;
        else if (request && ready && !mem_write) read_pending <= 1;
    end

    pc386_vga #(.VBE(0)) vga (
        .clk(clk), .reset(reset), .system_clocks(64'd0),
        .io_valid(vga_valid), .io_write(vga_write), .io_word(1'b0), .io_port(vga_port),
        .io_wdata(vga_wdata), .io_done(vga_done), .io_rdata(vga_rdata),
        .mem_valid(request), .mem_write(mem_write), .mem_lfb(1'b0),
        .mem_address({4'd0, mem_address[16:2]}), .mem_byteenable(enables),
        .mem_wdata(wdata), .mem_ready(ready), .mem_rvalid(rvalid), .mem_rdata(rdata),
        .p1_address(p1_address), .p1_burstcount(p1_burstcount), .p1_read(p1_read), .p1_write(p1_write),
        .p1_writedata(p1_writedata), .p1_byteenable(p1_byteenable), .p1_waitrequest(p1_waitrequest),
        .p1_readdata(p1_readdata), .p1_readdatavalid(p1_readdatavalid),
        .cap_address(p2_address), .cap_burstcount(p2_burstcount), .cap_write(p2_write),
        .cap_writedata(p2_writedata), .cap_waitrequest(p2_waitrequest),
        .frame_buffer(frame_buffer), .frame_width(frame_width), .frame_height(frame_height),
        .frame_sequence(frame_sequence), .present_buffer(present_buffer),
        .frame_start(frame_start), .frame_done(frame_done), .start_latched(start_latched),
        .frame_count(frame_count), .scanout_underflows(scanout_underflows), .capture_drops(capture_drops)
    );
    wire unused = mem_address[0];
endmodule
