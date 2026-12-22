// SPDX-License-Identifier: GPL-3.0-or-later
// TRIAL ONLY, never merged or published: takes the core's place on the shell's
// DDRAM port and picture. Eight request patterns, one row of hexadecimal
// counters each: test; first word minimum, average (x16), maximum; average
// time of the whole pattern (x16); reads over 64 clocks; reads over 128.
// Times are in clk periods, from the clock after the request is raised.
// Controls in logic: one state bit must not both clear one register and enable another (LNT-30010).
(* altera_attribute = "-name AUTO_CLOCK_ENABLE_RECOGNITION OFF; -name ALLOW_SYNCH_CTRL_USAGE OFF" *)
module fes_ddr_probe (
	input  wire        clk, reset,
	input  wire        DDRAM_BUSY, DDRAM_DOUT_READY,
	output wire        DDRAM_RD, DDRAM_WE,
	output wire [7:0]  DDRAM_BURSTCNT, DDRAM_BE,
	output wire [28:0] DDRAM_ADDR,
	output wire [63:0] DDRAM_DIN,
	output wire        CE_PIXEL, VGA_HS, VGA_VS, VGA_DE,
	output wire [7:0]  VGA_R, VGA_G, VGA_B
);
// ---------------------------------------------------------------- patterns
reg [1:0] rst_sync = 2'b11;
always @(posedge clk) rst_sync <= {rst_sync[0], reset};
wire rst = rst_sync[1];

localparam LOG_N = 13;            // sequences per test and pass
reg  [2:0] test = 0;
reg  [7:0] writes, burst;         // the pattern: single writes, then one read
always @(posedge clk) case (test)
	3'd0: begin writes <= 8'd0;   burst <= 8'd1;   end
	3'd1: begin writes <= 8'd0;   burst <= 8'd1;   end   // sequential
	3'd2: begin writes <= 8'd0;   burst <= 8'd4;   end
	3'd3: begin writes <= 8'd0;   burst <= 8'd80;  end
	3'd4: begin writes <= 8'd1;   burst <= 8'd1;   end
	3'd5: begin writes <= 8'd8;   burst <= 8'd1;   end
	3'd6: begin writes <= 8'd64;  burst <= 8'd1;   end
	3'd7: begin writes <= 8'd200; burst <= 8'd80;  end
endcase

reg [31:0] lfsr = 32'h1;
reg [19:0] linear = 0;
always @(posedge clk) lfsr <= {lfsr[30:0], lfsr[31] ^ lfsr[21] ^ lfsr[1] ^ lfsr[0]};

localparam S_SETUP = 0, S_START = 1, S_WRITE = 2, S_READ = 3, S_DATA = 4, S_NOTE = 5, S_GAP = 6, S_STORE = 7;
reg [2:0]  state = S_SETUP;
reg [LOG_N:0] n = 0;
reg [7:0]  left = 0;
reg [5:0]  gap = 0;
reg [15:0] t_first = 0, t_all = 0, first = 0;
reg        got_first = 0;
reg [15:0] mn = 0, mx = 0, c512 = 0, c1024 = 0;
reg [28:0] sum = 0, sum_all = 0;
reg        rd = 0, we = 0;
reg [28:0] addr = 0;
reg [7:0]  bc = 0;
reg [107:0] result [0:7];
reg [15:0] passes = 0;

assign DDRAM_RD = rd;
assign DDRAM_WE = we;
assign DDRAM_ADDR = addr;
assign DDRAM_BURSTCNT = bc;
assign DDRAM_DIN = {2{lfsr}};
assign DDRAM_BE = 8'hFF;

always @(posedge clk) begin
	if (!(&t_first)) t_first <= t_first + 1'd1;
	if (!(&t_all)) t_all <= t_all + 1'd1;
	case (state)
	S_SETUP: begin
		n <= 0; mn <= 16'hFFFF; mx <= 0; c512 <= 0; c1024 <= 0; sum <= 0; sum_all <= 0; gap <= 0;
		state <= S_GAP;
	end
	S_GAP: begin                                // let the last pattern drain
		gap <= gap + 1'd1;
		if (&gap) state <= S_START;
	end
	S_START: begin
		t_all <= 0; t_first <= 0; got_first <= 0; left <= writes;
		linear <= linear + 1'd1;
		// 8 MiB at the start of the window, as the N64's RDRAM
		addr <= {9'b0011_00000, (test == 1) ? linear : lfsr[19:0]};
		if (writes != 0) begin we <= 1; bc <= 1; state <= S_WRITE; end
		else begin rd <= 1; bc <= burst; state <= S_READ; end
	end
	S_WRITE: if (!DDRAM_BUSY) begin
		left <= left - 1'd1;
		addr[19:0] <= (left[1:0] == 1) ? lfsr[19:0] : addr[19:0] + 1'd1; // runs of four words
		if (left == 1) begin we <= 0; rd <= 1; bc <= burst; t_first <= 0; state <= S_READ; end
	end
	S_READ: if (!DDRAM_BUSY) begin rd <= 0; left <= bc; state <= S_DATA; end
	S_DATA: if (DDRAM_DOUT_READY) begin
		if (!got_first) first <= t_first;
		got_first <= 1;
		left <= left - 1'd1;
		if (left == 1) state <= S_NOTE;
	end
	S_NOTE: begin
		if (first < mn) mn <= first;
		if (first > mx) mx <= first;
		if (first > 16'd64) c512 <= c512 + 1'd1;
		if (first > 16'd128) c1024 <= c1024 + 1'd1;
		sum <= sum + first; sum_all <= sum_all + t_all;
		n <= n + 1'd1;
		gap <= 6'd0;
		state <= (n == (1 << LOG_N) - 1) ? S_STORE : S_GAP;
	end
	S_STORE: begin
		result[test] <= {mn, sum[LOG_N+11:LOG_N-4], mx, 4'd0, sum_all[LOG_N+11:LOG_N-4], c512, c1024, 4'd0, 1'b0, test};
		test <= test + 1'd1;
		if (&test) passes <= passes + 1'd1;
		state <= S_SETUP;
	end
	endcase
	if (rst) begin state <= S_SETUP; rd <= 0; we <= 0; test <= 0; passes <= 0; end
end

// ---------------------------------------------------------------- 640x480, one pixel every second clock
reg [9:0] h = 0, v = 0;
reg pixel = 0;
always @(posedge clk) pixel <= !pixel;
assign CE_PIXEL = pixel;
always @(posedge clk) if (pixel) begin
	h <= (h == 799) ? 10'd0 : h + 1'd1;
	if (h == 799) v <= (v == 524) ? 10'd0 : v + 1'd1;
end
// A cell is 16x32: a 3x5 glyph at 4x4 pixels a dot. 32 cells from x = 64.
wire [9:0] hx = h - 10'd64;
wire [4:0] col = hx[8:4];
wire [9:0] vy = v - 10'd48;
wire [3:0] row = vy[8:5];
// Digits by column: t mmmm aaaa xxxx wwwww 5555 1111
reg [107:0] line;
reg [4:0] nib;
reg blank;
always @(posedge clk) if (pixel) begin
	line <= row[3] ? {92'd0, passes} : result[row[2:0]];
	blank <= hx[9] || vy[9] || row > 8;
	case (col)
		5'd0: nib <= 5'd0;
		5'd2, 5'd3, 5'd4, 5'd5:     nib <= 5'd26 - (col - 5'd2);   // minimum
		5'd7, 5'd8, 5'd9, 5'd10:    nib <= 5'd22 - (col - 5'd7);   // average x16
		5'd12, 5'd13, 5'd14, 5'd15: nib <= 5'd18 - (col - 5'd12);  // maximum
		5'd17, 5'd18, 5'd19, 5'd20, 5'd21: nib <= 5'd14 - (col - 5'd17); // whole pattern x16
		5'd23, 5'd24, 5'd25, 5'd26: nib <= 5'd9 - (col - 5'd23);   // over 512 ns
		5'd28, 5'd29, 5'd30, 5'd31: nib <= 5'd5 - (col - 5'd28);   // over 1 us
		default: nib <= 5'd31;
	endcase
end
reg [3:0] digit; reg on1; reg [1:0] gx1, gx2, gx3; reg [2:0] gy1, gy2, gy3;
reg on2; reg de1, de2, de3, de4, hs1, hs2, hs3, hs4, vs1, vs2, vs3, vs4;
reg [14:0] font; reg on3, px;
always @(posedge clk) if (pixel) begin
	gx1 <= hx[3:2]; gy1 <= vy[4:2];
	gx2 <= gx1; gy2 <= gy1; gx3 <= gx2; gy3 <= gy2;
	digit <= line[{nib, 2'b00} +: 4]; on2 <= !blank && nib != 5'd31;
	case (digit)
		4'h0: font <= 15'b111_101_101_101_111; 4'h1: font <= 15'b010_110_010_010_111;
		4'h2: font <= 15'b111_001_111_100_111; 4'h3: font <= 15'b111_001_111_001_111;
		4'h4: font <= 15'b101_101_111_001_001; 4'h5: font <= 15'b111_100_111_001_111;
		4'h6: font <= 15'b111_100_111_101_111; 4'h7: font <= 15'b111_001_001_010_010;
		4'h8: font <= 15'b111_101_111_101_111; 4'h9: font <= 15'b111_101_111_001_111;
		4'hA: font <= 15'b010_101_111_101_101; 4'hB: font <= 15'b110_101_110_101_110;
		4'hC: font <= 15'b111_100_100_100_111; 4'hD: font <= 15'b110_101_101_101_110;
		4'hE: font <= 15'b111_100_111_100_111; 4'hF: font <= 15'b111_100_111_100_100;
	endcase
	on3 <= on2;
	px <= on3 && gx3 != 2'd3 && gy3 < 3'd5 && font[5'd14 - (gy3 * 5'd3) - gx3];
	{de4, de3, de2, de1} <= {de3, de2, de1, h < 640 && v < 480};
	{hs4, hs3, hs2, hs1} <= {hs3, hs2, hs1, h >= 656 && h < 752};
	{vs4, vs3, vs2, vs1} <= {vs3, vs2, vs1, v >= 490 && v < 492};
end
assign VGA_R = {8{px}};
assign VGA_G = {8{px}};
assign VGA_B = {8{px}};
assign VGA_DE = de4;
assign VGA_HS = hs4;
assign VGA_VS = vs4;
endmodule
