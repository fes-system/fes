// SPDX-License-Identifier: GPL-2.0-or-later
// Agilex 5 M20K dual-port RAM drop-in matching cores/fes-common/rtl/coleco_video_dpram.v
// (whose Cyclone V QUARTUS branch instantiates altsyncram with M10K). Used inside the
// Stage B2 PC/XT PR persona for pcxt_video_dynamic's 3x64 KiB framebuffer banks.
// Zero inline register initializers so PR partition synthesis stays clean.
module coleco_video_dpram #(
    parameter DATAWIDTH = 8,
    parameter ADDRWIDTH = 16,
    parameter NUMWORDS  = 1 << ADDRWIDTH
) (
    input  wire                  clock_a,
    input  wire [ADDRWIDTH-1:0]  address_a,
    input  wire [DATAWIDTH-1:0]  data_a,
    input  wire                  wren_a,
    output wire [DATAWIDTH-1:0]  q_a,
    input  wire                  clock_b,
    input  wire [ADDRWIDTH-1:0]  address_b,
    input  wire [DATAWIDTH-1:0]  data_b,
    input  wire                  wren_b,
    output wire [DATAWIDTH-1:0]  q_b
);
    (* ramstyle = "M20K, no_rw_check" *) reg [DATAWIDTH-1:0] ram [0:NUMWORDS-1];
    reg [DATAWIDTH-1:0] q_b_r;

    always @(posedge clock_a) begin
        if (wren_a) ram[address_a] <= data_a;
    end

    always @(posedge clock_b) begin
        q_b_r <= ram[address_b];
    end

    wire unused_b = ^{data_b, wren_b};
    assign q_a = {DATAWIDTH{1'b0}} | {DATAWIDTH{unused_b & 1'b0}};
    assign q_b = q_b_r;
endmodule
