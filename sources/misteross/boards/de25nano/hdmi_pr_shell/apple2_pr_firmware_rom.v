// SPDX-License-Identifier: GPL-2.0-or-later
// 16 KiB Apple II+ firmware ROM ($C000-$FFFF) filled at persona launch via
// fes.fabric.firmware-upload, replacing the fixed Cyclone V M10K lane array.
// Even and odd byte lanes infer synchronous M20K blocks with the same
// two-clock read latency as apple2_rom.v.
module apple2_pr_firmware_rom (
    input  wire        clk,
    input  wire [13:0] address,
    output reg  [7:0]  data,
    input  wire [15:0] write_addr,
    input  wire [15:0] write_data,
    input  wire [1:0]  write_enable
);
    localparam integer LANE_DEPTH = 8192;

    (* ramstyle = "M20K" *) reg [7:0] even [0:LANE_DEPTH-1];
    (* ramstyle = "M20K" *) reg [7:0] odd  [0:LANE_DEPTH-1];
    reg [7:0] even_q = 8'h00;
    reg [7:0] odd_q  = 8'h00;
    reg       lane   = 1'b0;

    wire unused_write_hi = ^{write_addr[15:14], write_addr[0]};

    always @(posedge clk) begin
        if (write_enable[0]) even[write_addr[13:1]] <= write_data[7:0];
        if (write_enable[1]) odd[write_addr[13:1]]  <= write_data[15:8];
        even_q <= even[address[13:1]];
        odd_q  <= odd[address[13:1]];
        lane   <= address[0] & (unused_write_hi | 1'b1);
        data   <= lane ? odd_q : even_q;
    end
endmodule
