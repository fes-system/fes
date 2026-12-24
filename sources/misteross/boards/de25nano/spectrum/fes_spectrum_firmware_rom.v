// SPDX-License-Identifier: GPL-2.0-or-later
// ZX Spectrum ROMs filled at launch (fes.fabric.firmware-upload), in the page
// order of spectrum_rom: KIB is 160 for every model's or 16 for the 48K's
// alone. Uploaded byte pairs always start at an even address, so the image is
// two byte lanes with one write port each. A read has the two registered
// stages of spectrum_rom: data follows its address by two clocks. The contents
// power up undefined and the firmware front end keeps the machine held until
// an image is committed. No Sinclair or Amstrad ROM bytes are in this
// repository or the package.
module fes_spectrum_firmware_rom #(
    parameter integer KIB = 160
) (
    input  wire        clk,
    input  wire [17:0] address,
    output reg  [7:0]  data,
    input  wire [17:0] write_addr,
    input  wire [15:0] write_data,
    input  wire [1:0]  write_enable
);
    localparam integer AW = $clog2(KIB) + 10;
    (* ramstyle = "M20K" *) reg [7:0] even [0:KIB * 512 - 1];
    (* ramstyle = "M20K" *) reg [7:0] odd [0:KIB * 512 - 1];
    reg [7:0] even_q, odd_q;
    reg lane;
    always @(posedge clk) begin
        if (write_enable[0]) even[write_addr[AW-1:1]] <= write_data[7:0];
        if (write_enable[1]) odd[write_addr[AW-1:1]] <= write_data[15:8];
        even_q <= even[address[AW-1:1]];
        odd_q <= odd[address[AW-1:1]];
        lane <= address[0];
        data <= lane ? odd_q : even_q;
    end
endmodule
