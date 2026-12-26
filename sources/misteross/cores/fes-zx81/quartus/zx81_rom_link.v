// SPDX-License-Identifier: GPL-2.0-or-later
// Quartus build of the ZX81 machine ROM lanes (scripts/build_fes_zx81_quartus.py).
// The Quartus producer compiles this file in place of rtl/zx81_rom_link.v and
// keeps that file's interface, lane shape and read pipeline: 1024x10 lanes,
// address [13:10] selects the lane and [9:0] the word. Lanes 0-7 hold the
// ZX81/Timex ROM and lanes 8-11 the ZX80's.
//
// Each lane is an altsyncram ROM whose init file is zx81_rom_lane<N>.mif. The
// producer writes those files all zero, so the sealed RBF holds blank lanes,
// and places each lane on the BEL rtl/zx81_rom_link.v gives nextpnr (rows
// 73-80, then 52-55, of column X5). The kit then splices the user's ROM into the same CRAM bits, the
// m10k-1024x10-v1 encoding of scripts/rom_map.py.
//
// The read is the same two stages as rtl/zx81_rom_link.v: the lane registers
// its address on clk and the bank selector is registered on that edge, the
// lane mux is combinational, and the output register is the second stage.
// No ROM bytes are in this file or in the RBF.

module zx81_rom_lane_quartus #(
    parameter INIT_FILE = ""
) (
    input  wire       clk,
    input  wire [9:0] address,
    output wire [9:0] q
);
    altsyncram #(
        .operation_mode("ROM"),
        .width_a(10),
        .widthad_a(10),
        .numwords_a(1024),
        .outdata_reg_a("UNREGISTERED"),
        .address_aclr_a("NONE"),
        .outdata_aclr_a("NONE"),
        .ram_block_type("M10K"),
        .init_file(INIT_FILE),
        .intended_device_family("Cyclone V"),
        .lpm_type("altsyncram")
    ) rom (
        .clock0(clk),
        .address_a(address),
        .q_a(q)
    );
endmodule

module zx81_rom_link (
    input  wire        clk,
    input  wire [13:0] address,
    output reg  [7:0]  data
);
    wire [9:0] lane_addr = address[9:0];
    wire [9:0] q0, q1, q2, q3, q4, q5, q6, q7, q8, q9, q10, q11;
    reg [9:0] q;
    reg [3:0] bank_d;
    always @(posedge clk) bank_d <= address[13:10];
    always @* begin
        case (bank_d)
            4'd0: q = q0;
            4'd1: q = q1;
            4'd2: q = q2;
            4'd3: q = q3;
            4'd4: q = q4;
            4'd5: q = q5;
            4'd6: q = q6;
            4'd7: q = q7;
            4'd8: q = q8;
            4'd9: q = q9;
            4'd10: q = q10;
            default: q = q11;
        endcase
    end
    zx81_rom_lane_quartus #(.INIT_FILE("zx81_rom_lane0.mif")) lane0 (.clk(clk), .address(lane_addr), .q(q0));
    zx81_rom_lane_quartus #(.INIT_FILE("zx81_rom_lane1.mif")) lane1 (.clk(clk), .address(lane_addr), .q(q1));
    zx81_rom_lane_quartus #(.INIT_FILE("zx81_rom_lane2.mif")) lane2 (.clk(clk), .address(lane_addr), .q(q2));
    zx81_rom_lane_quartus #(.INIT_FILE("zx81_rom_lane3.mif")) lane3 (.clk(clk), .address(lane_addr), .q(q3));
    zx81_rom_lane_quartus #(.INIT_FILE("zx81_rom_lane4.mif")) lane4 (.clk(clk), .address(lane_addr), .q(q4));
    zx81_rom_lane_quartus #(.INIT_FILE("zx81_rom_lane5.mif")) lane5 (.clk(clk), .address(lane_addr), .q(q5));
    zx81_rom_lane_quartus #(.INIT_FILE("zx81_rom_lane6.mif")) lane6 (.clk(clk), .address(lane_addr), .q(q6));
    zx81_rom_lane_quartus #(.INIT_FILE("zx81_rom_lane7.mif")) lane7 (.clk(clk), .address(lane_addr), .q(q7));
    zx81_rom_lane_quartus #(.INIT_FILE("zx81_rom_lane8.mif")) lane8 (.clk(clk), .address(lane_addr), .q(q8));
    zx81_rom_lane_quartus #(.INIT_FILE("zx81_rom_lane9.mif")) lane9 (.clk(clk), .address(lane_addr), .q(q9));
    zx81_rom_lane_quartus #(.INIT_FILE("zx81_rom_lane10.mif")) lane10 (.clk(clk), .address(lane_addr), .q(q10));
    zx81_rom_lane_quartus #(.INIT_FILE("zx81_rom_lane11.mif")) lane11 (.clk(clk), .address(lane_addr), .q(q11));
    always @(posedge clk)
        data <= q[7:0];
endmodule
