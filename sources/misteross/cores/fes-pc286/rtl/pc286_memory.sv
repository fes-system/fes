// SPDX-License-Identifier: MIT
// One aligned local-bus beat at a time. The machine holds address,
// lanes, data and direction until done, including across DDR stalls.
module pc286_memory #(
    parameter ROM_HEX = "build/firmware/pc286/pc286-rom.hex"
) (
    input wire clk, reset, valid, write,
    input wire [23:0] address,
    input wire [1:0] lanes,
    input wire [15:0] wdata,
    output wire done, idle,
    output wire [15:0] rdata,
    output wire [27:0] p0_address,
    output wire [7:0] p0_burstcount,
    output wire p0_read, p0_write,
    output wire [127:0] p0_writedata,
    output wire [15:0] p0_byteenable,
    input wire p0_waitrequest,
    input wire [127:0] p0_readdata,
    input wire p0_readdatavalid
);
    wire alias_rom = address[23:16] == 8'hff;
    wire [23:0] physical = alias_rom ? {8'h0f, address[15:0]} : address;
    wire rom = physical[23:15] == 9'h018 || physical[23:16] == 8'h0f;
    wire ram = physical < 24'h0a0000 || (physical >= 24'h100000 && physical < 24'h400000);
    wire unmapped = !ram && (!rom || write);
    wire [2:0] slot = physical[3:1];
    wire [15:0] mask = {14'd0, lanes} << {slot, 1'b0};
    wire waitrequest, returned, rom_idle;
    wire [127:0] data;
    reg pending;
    wire request = valid && !reset && !unmapped && !pending;
    wire accepted = request && !waitrequest;
    assign done = valid && !reset && (unmapped || (write ? accepted : returned));
    assign rdata = unmapped ? 16'hffff : data[16*slot +: 16];
    assign idle = !request && !pending && rom_idle;
    always @(posedge clk) begin
        if (reset || returned) pending <= 0;
        else if (accepted && !write) pending <= 1;
    end

    // DDR window + 64 MiB. The VGA aperture is handled upstream.
    pc386_rom #(.ROM_HEX(ROM_HEX)) roms (
        .clk(clk), .reset(reset), .address({8'h34, physical[23:4]}),
        .burstcount(8'd1), .read(request && !write), .write(request && write),
        .writedata({8{wdata}}), .byteenable(write ? mask : 16'hffff),
        .waitrequest(waitrequest), .readdata(data), .readdatavalid(returned), .idle(rom_idle),
        .m_address(p0_address), .m_burstcount(p0_burstcount), .m_read(p0_read), .m_write(p0_write),
        .m_writedata(p0_writedata), .m_byteenable(p0_byteenable), .m_waitrequest(p0_waitrequest),
        .m_readdata(p0_readdata), .m_readdatavalid(p0_readdatavalid)
    );
endmodule
