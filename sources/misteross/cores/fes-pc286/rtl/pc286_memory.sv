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
    output wire done, idle, ready,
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
    // This machine has no pc386 settings record. Initialise its own DDR
    // ranges before releasing either CPU or VGA, including on relaunch.
    // The disk, presenter and UI occupy separate parts of the window.
    reg [18:0] clear_beat;
    assign ready = clear_beat == 19'h60000;
    wire clearing = !reset && !ready;
    wire [27:0] clear_address = clear_beat[18] ?
        {11'h184, clear_beat[16:0]} : {10'h0d0, clear_beat[17:0]};
    always @(posedge clk) begin
        if (reset) clear_beat <= 0;
        else if (clearing && !waitrequest) clear_beat <= clear_beat + 1'd1;
    end
    // HPS DDR often takes longer than the eight fabric clocks available
    // in Tc. Keep 1024 of its 16-byte RAM beats locally. This is behind
    // the AT wait-state generator. A hit never shortens a 286 bus cycle.
    // Port 0 is the only writer to guest RAM. VGA, disk and ROM bypass it.
    (* ramstyle = "M10K" *) reg [136:0] lines [0:1023];
    wire [9:0] index = clearing ? clear_beat[9:0] : physical[13:4];
    wire [8:0] tag = {1'b1, physical[21:14]};
    reg [136:0] line;
    reg checked;
    wire access_ram = valid && !reset && ready && ram;
    wire hit = checked && line[136:128] == tag;
    wire local_read = access_ram && !write && hit;
    wire request = valid && !reset && ready && !unmapped && !pending &&
                   (!ram || (checked && (write || !hit)));
    wire accepted = request && !waitrequest;
    assign done = valid && !reset && ready && (unmapped || local_read || (write ? accepted : returned));
    wire [127:0] result = local_read ? line[127:0] : data;
    assign rdata = unmapped ? 16'hffff : result[16*slot +: 16];
    assign idle = !clearing && !access_ram && !request && !pending && rom_idle;

    // A write always goes to DDR, including a partial store to a resident
    // line. Merge only accepted bytes. A write miss cannot allocate a line
    // because the untouched bytes have not been read.
    wire [127:0] merged;
    for (genvar n = 0; n < 16; n++) begin : merge
        assign merged[8*n +: 8] = mask[n] ? wdata[8*(n%2) +: 8] : line[8*n +: 8];
    end
    wire fill = access_ram && !write && returned;
    wire update = access_ram && write && accepted && hit;
    wire invalidate = clearing && clear_beat[18:10] == 0;
    always @(posedge clk) begin
        if (access_ram && !checked) line <= lines[index];
        checked <= access_ram && !done;
        if (invalidate || fill || update)
            lines[index] <= invalidate ? 137'd0 : {tag, fill ? data : merged};
    end
    always @(posedge clk) begin
        if (reset || returned) pending <= 0;
        else if (accepted && !write) pending <= 1;
    end

    // DDR window + 64 MiB. The VGA aperture is handled upstream.
    pc386_rom #(.ROM_HEX(ROM_HEX)) roms (
        .clk(clk), .reset(reset), .address(clearing ? clear_address : {8'h34, physical[23:4]}),
        .burstcount(8'd1), .read(request && !write), .write(clearing || (request && write)),
        .writedata(clearing ? 128'd0 : {8{wdata}}), .byteenable(!clearing && write ? mask : 16'hffff),
        .waitrequest(waitrequest), .readdata(data), .readdatavalid(returned), .idle(rom_idle),
        .m_address(p0_address), .m_burstcount(p0_burstcount), .m_read(p0_read), .m_write(p0_write),
        .m_writedata(p0_writedata), .m_byteenable(p0_byteenable), .m_waitrequest(p0_waitrequest),
        .m_readdata(p0_readdata), .m_readdatavalid(p0_readdatavalid)
    );
endmodule
