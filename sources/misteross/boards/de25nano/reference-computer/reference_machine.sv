// SPDX-License-Identifier: GPL-2.0-or-later
// The machine of the DE25 reference computer: the shared NMOS Z80 at 12.5 MHz,
// a 1 KiB monitor ROM, 1 KiB of video and work RAM, 1 KiB of base RAM that the
// slot's 16 KiB expansion replaces, the USB HID key rows and one medium.
//
//   0000-03ff ROM           4000-7fff RAM (base RAM repeats every 1 KiB)
//   8000-83ff video/work RAM; the first 240 bytes are the 20x12 text screen
//   in  00-10  HID rows, usages 0-127 then the modifiers, 8 per port
//   in  20     bit 0: medium ready       out 20  bit 0: medium in use
//   in  21/22  medium size               out 21/22  medium read address
//   in  23     next medium byte
`include "reference_bus.vh"
module reference_machine #(
    parameter FIRMWARE = "reference_monitor.hex"
) (
    input wire clk,
    input wire reset,
    input wire [143:0] keyboard_rows,
    input wire medium_ready,
    input wire [14:0] medium_size,
    input wire [7:0] medium_data,
    output reg [13:0] medium_address = 14'd0,
    output reg medium_busy = 1'b0,
    output reg [`REFERENCE_REQUEST_BITS-1:0] bus_request = 0,
    input wire [`REFERENCE_RESPONSE_BITS-1:0] bus_response,
    input wire pixel_clk,
    input wire [7:0] text_address,
    output reg [7:0] text_data
);
    reg [2:0] divider = 3'd0;
    always @(posedge clk) divider <= divider + 3'd1;
    wire ce_p = divider == 3'd0, ce_n = divider == 3'd4;

    wire [15:0] address;
    wire [7:0] data_out;
    wire mreq_n, iorq_n, rd_n, wr_n, m1_n, rfsh_n;
    reg [7:0] data_in;
    wire retired;
    wire [15:0] retire_pc;
    fes_z80_nmos cpu (
        .clk(clk), .reset(reset), .ce_p(ce_p), .ce_n(ce_n), .wait_n(1'b1), .int_n(1'b1),
        .nmi_n(1'b1), .busrq_n(1'b1), .din(data_in), .m1_n(m1_n), .mreq_n(mreq_n),
        .iorq_n(iorq_n), .rd_n(rd_n), .wr_n(wr_n), .rfsh_n(rfsh_n), .halt_n(), .busak_n(),
        .a(address), .dout(data_out), .illegal(), .retired(retired), .retire_pc(retire_pc),
        .debug_pc(), .debug_sp(), .debug_af(), .debug_bc(), .debug_de(), .debug_hl(),
        .debug_ix(), .debug_iy(), .debug_ir(), .debug_iff(), .cycle_present(), .cycle_kind(),
        .cycle_t());

    // One clock per CPU write, and one at the end of each I/O read.
    reg write_q = 1'b0, io_read_q = 1'b0;
    wire writing = !wr_n && (!mreq_n || !iorq_n);
    wire io_reading = !iorq_n && !rd_n;
    wire write_pulse = writing && !write_q && !reset;
    wire memory_write = write_pulse && !mreq_n;
    wire io_write = write_pulse && !iorq_n;
    always @(posedge clk) begin
        write_q <= writing;
        io_read_q <= io_reading && address[7:0] == 8'h23;
    end

    wire rom_selected = address[15:10] == 6'd0;
    wire ram_selected = address[15:14] == 2'b01;
    wire text_selected = address[15:10] == 6'b100000;

    reg [7:0] rom [0:1023];
    initial $readmemh(FIRMWARE, rom);
    (* ramstyle = "M20K" *) reg [7:0] base_ram [0:1023];
    (* ramstyle = "M20K" *) reg [7:0] text_ram [0:1023];
    reg [7:0] rom_q, base_q, text_q;
    always @(posedge clk) begin
        rom_q <= rom[address[9:0]];
        base_q <= base_ram[address[9:0]];
        text_q <= text_ram[address[9:0]];
        if (memory_write && ram_selected) base_ram[address[9:0]] <= data_out;
        if (memory_write && text_selected) text_ram[address[9:0]] <= data_out;
    end
    always @(posedge pixel_clk) text_data <= text_ram[{2'b00, text_address}];

    // The slot sees no write, and an idle word, while the machine is held.
    // The response is registered once on this side of the boundary too.
    (* preserve, dont_merge *) reg [`REFERENCE_RESPONSE_BITS-1:0] response_q = 0;
    always @(posedge clk) begin
        response_q <= bus_response;
        bus_request <= reset ? `REFERENCE_REQUEST_BITS'd0 :
            {1'b1, memory_write && ram_selected, address[13:0], data_out};
    end

    wire [7:0] key_row = keyboard_rows[{address[4:0], 3'b000} +: 8];
    always @* begin
        data_in = 8'hff;
        if (!iorq_n) case (address[7:0])
            8'h20: data_in = {7'd0, medium_ready};
            8'h21: data_in = medium_size[7:0];
            8'h22: data_in = {1'b0, medium_size[14:8]};
            8'h23: data_in = medium_data;
            default: if (address[7:0] <= 8'h10) data_in = key_row;
        endcase else if (rom_selected) data_in = rom_q;
        else if (text_selected) data_in = text_q;
        else if (ram_selected)
            data_in = response_q[`REFERENCE_RESPONSE_PRESENT] ? response_q[`REFERENCE_RESPONSE_DATA] : base_q;
    end

    always @(posedge clk) begin
        if (reset) begin
            medium_busy <= 1'b0;
            medium_address <= 14'd0;
        end else if (io_write) case (address[7:0])
            8'h20: medium_busy <= data_out[0];
            8'h21: medium_address[7:0] <= data_out;
            8'h22: medium_address[13:8] <= data_out[5:0];
            default: begin end
        endcase else if (io_read_q && !io_reading) medium_address <= medium_address + 14'd1;
    end
endmodule
