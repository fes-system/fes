// SPDX-License-Identifier: GPL-3.0-or-later
// The DDRAM probe's work (fes.mister-shell 1.4): a write and read-back over
// upstream's DDRAM_* in upstream's 0x30000000 map, as a MiSTer core drives it.
//
// Regions, in 64-bit words: 1 MiB at 0x30000000 (where PSX keeps VRAM),
// 256 KiB at 0x3E000000 (PSX's savestates), the last 64 KiB below 0x3FA00000
// (the end of what the shell offers) and 64 KiB across 0x30A00000 (where the
// shell moves the capture slots' span of DDRAM to the window's top).
// Each is filled by consecutive write bursts whose lengths (1 to 255) come
// from one LFSR, so bursts start on odd words and cross 4 KiB, with every
// word set to pat(address); then read back by bursts of other lengths, with
// up to four reads outstanding, and each word compared. Then the first 4096
// words of the first region are written again with ~pat under a byte mask
// that changes with the address and read back, and finally 1024 single-word
// writes each followed at once by a read of the same word, which must see
// the new value (the shell orders a read behind an earlier write). The
// single reads also give the read latency, in probe clocks from the cycle a
// read is taken to its word, and the first region's read-back gives the read
// throughput (clocks for 131072 words).
//
// result: 0 running, 1 every word matched, 2 a mismatch (first_bad holds
// the word address).
module probe
(
	input  wire        clk,
	input  wire        reset,
	output reg  [1:0]  result = 2'd0,
	output reg  [28:0] first_bad = 29'd0,
	output reg  [15:0] latency_min = 16'hffff,
	output reg  [15:0] latency_max = 16'd0,
	output reg  [31:0] read_clocks = 32'd0,

	input  wire        DDRAM_BUSY,
	output reg  [7:0]  DDRAM_BURSTCNT = 8'd0,
	output reg  [28:0] DDRAM_ADDR = 29'd0,
	input  wire [63:0] DDRAM_DOUT,
	input  wire        DDRAM_DOUT_READY,
	output reg         DDRAM_RD = 1'b0,
	output reg  [63:0] DDRAM_DIN = 64'd0,
	output reg  [7:0]  DDRAM_BE = 8'd0,
	output reg         DDRAM_WE = 1'b0
);
`ifdef VERILATOR
localparam [28:0] SIZE_A = 29'h1000, SIZE_B = 29'h400, SIZE_C = 29'h200, SIZE_D = 29'h200;
`else
localparam [28:0] SIZE_A = 29'h20000, SIZE_B = 29'h8000, SIZE_C = 29'h2000, SIZE_D = 29'h2000;
`endif
localparam [28:0] BASE_A = 29'h6000000;          // 0x30000000
localparam [28:0] BASE_B = 29'h7C00000;          // 0x3E000000
localparam [28:0] BASE_C = 29'h7F40000 - SIZE_C; // up to 0x3FA00000
localparam [28:0] BASE_D = 29'h6140000 - SIZE_D / 2; // across 0x30A00000
localparam [28:0] MASKED = 29'd4096;
localparam [10:0] SINGLES = 11'd1024;

function automatic [63:0] pat(input [28:0] a);
	pat = {a ^ 29'h1F0F0F0F, 6'b101101, a};
endfunction
function automatic [7:0] mask_of(input [28:0] a);
	mask_of = {a[3:0], ~a[7:4]} | {7'd0, a[8]};
endfunction
function automatic [63:0] merged(input [28:0] a);
	integer i;
	reg [63:0] p;
	reg [7:0] m;
	begin
		p = pat(a);
		m = mask_of(a);
		for (i = 0; i < 8; i = i + 1) merged[8*i +: 8] = m[i] ? ~p[8*i +: 8] : p[8*i +: 8];
	end
endfunction

localparam [3:0] S_IDLE = 4'd0, S_FILL = 4'd1, S_CHECK = 4'd2, S_MASK = 4'd3, S_MASKCHECK = 4'd4,
                 S_SINGLE_W = 4'd5, S_SINGLE_R = 4'd6, S_SINGLE_WAIT = 4'd7, S_NEXT = 4'd8, S_DONE = 4'd9;
reg  [3:0]  state = S_IDLE;
reg  [2:0]  region = 3'd0;
reg  [15:0] lfsr = 16'hACE1;
wire [7:0]  len_raw = lfsr[7:0] == 8'd0 ? 8'd1 : lfsr[7:0];
reg  [28:0] base = 29'd0, size = 29'd0;
reg  [28:0] issue = 29'd0;     // next word to write or ask for
reg  [28:0] seen = 29'd0;      // next word expected back
reg  [7:0]  left = 8'd0;       // beats left in the write burst on the bus
reg  [2:0]  outstanding = 3'd0;
reg  [10:0] singles = 11'd0;
reg  [63:0] single_value = 64'd0;
reg  [15:0] latency = 16'd0;
reg         check_masked = 1'b0;
reg  [31:0] clocks = 32'd0;

wire [28:0] end_word = base + size;
wire [28:0] room = end_word - issue;
wire [7:0]  burst_len = room < {21'd0, len_raw} ? room[7:0] : len_raw;
wire        taken = !DDRAM_BUSY && (DDRAM_RD || DDRAM_WE);
wire        burst_ends = taken && DDRAM_WE && left == 8'd1;
// A read finishes when its last word has come back; the bench counts words.
reg  [7:0]  read_words [0:7];
reg  [2:0]  rd_head = 3'd0, rd_tail = 3'd0;
reg  [7:0]  rd_seen = 8'd0;

always @(posedge clk) begin
	if (reset) begin
		state <= S_IDLE;
		result <= 2'd0;
		DDRAM_RD <= 1'b0;
		DDRAM_WE <= 1'b0;
		outstanding <= 3'd0;
		rd_head <= 3'd0;
		rd_tail <= 3'd0;
		rd_seen <= 8'd0;
		latency_min <= 16'hffff;
		latency_max <= 16'd0;
	end else begin
		lfsr <= taken && (DDRAM_RD || left == 8'd1 || left == 8'd0) ?
			{lfsr[14:0], lfsr[15] ^ lfsr[13] ^ lfsr[12] ^ lfsr[10]} : lfsr;
		clocks <= clocks + 32'd1;

		// Returned words, in order.
		if (DDRAM_DOUT_READY && state != S_IDLE) begin
			if (DDRAM_DOUT != (state == S_SINGLE_WAIT ? single_value :
			                   check_masked ? merged(seen) : pat(seen)) && result == 2'd0) begin
				result <= 2'd2;
				first_bad <= seen;
			end
			seen <= seen + 29'd1;
			if (rd_seen == read_words[rd_head] - 8'd1) begin
				rd_seen <= 8'd0;
				rd_head <= rd_head + 3'd1;
				outstanding <= outstanding - 3'd1 + (taken && DDRAM_RD);
			end else begin
				rd_seen <= rd_seen + 8'd1;
				outstanding <= outstanding + (taken && DDRAM_RD);
			end
		end else if (taken && DDRAM_RD) begin
			outstanding <= outstanding + 3'd1;
		end
		if (taken && DDRAM_RD) begin
			read_words[rd_tail] <= DDRAM_BURSTCNT;
			rd_tail <= rd_tail + 3'd1;
		end

		case (state)
		S_IDLE: begin
			region <= 3'd0;
			base <= BASE_A;
			size <= SIZE_A;
			issue <= BASE_A;
			check_masked <= 1'b0;
			state <= S_FILL;
		end
		S_FILL: begin
			// Present one write beat; hold it while BUSY.
			if (taken) begin
				issue <= issue + 29'd1;
				left <= left == 8'd0 ? DDRAM_BURSTCNT - 8'd1 : left - 8'd1;
				if (left == 8'd1 || (left == 8'd0 && DDRAM_BURSTCNT == 8'd1)) begin
					DDRAM_WE <= 1'b0;
					if (issue + 29'd1 == end_word) begin
						issue <= base;
						seen <= base;
						clocks <= 32'd0;
						state <= S_CHECK;
					end
				end else begin
					DDRAM_DIN <= pat(issue + 29'd1);
				end
			end else if (!DDRAM_WE) begin
				DDRAM_WE <= 1'b1;
				DDRAM_ADDR <= issue;
				DDRAM_BURSTCNT <= burst_len;
				DDRAM_DIN <= pat(issue);
				DDRAM_BE <= 8'hff;
				left <= 8'd0;
			end
		end
		S_CHECK, S_MASKCHECK: begin
			if (taken) begin
				DDRAM_RD <= 1'b0;
				issue <= issue + {21'd0, DDRAM_BURSTCNT};
			end else if (!DDRAM_RD && issue != end_word && outstanding < 3'd4 && !(taken && DDRAM_RD)) begin
				DDRAM_RD <= 1'b1;
				DDRAM_ADDR <= issue;
				DDRAM_BURSTCNT <= burst_len;
			end
			if (seen == end_word && outstanding == 3'd0 && !DDRAM_RD) begin
				state <= S_NEXT;
				if (region == 3'd0 && state == S_CHECK) read_clocks <= clocks;
			end
		end
		S_NEXT: begin
			// The next region, then the masked pass, then single words.
			issue <= 29'd0;
			if (state == S_NEXT && check_masked) begin
				check_masked <= 1'b0;
				singles <= 11'd0;
				state <= S_SINGLE_W;
			end else if (region == 3'd0) begin
				region <= 3'd1; base <= BASE_B; size <= SIZE_B; issue <= BASE_B; state <= S_FILL;
			end else if (region == 3'd1) begin
				region <= 3'd2; base <= BASE_C; size <= SIZE_C; issue <= BASE_C; state <= S_FILL;
			end else if (region == 3'd2) begin
				region <= 3'd3; base <= BASE_D; size <= SIZE_D; issue <= BASE_D; state <= S_FILL;
			end else begin
				region <= 3'd4; base <= BASE_A; size <= MASKED; issue <= BASE_A; state <= S_MASK;
			end
		end
		S_MASK: begin
			if (taken) begin
				issue <= issue + 29'd1;
				left <= left == 8'd0 ? DDRAM_BURSTCNT - 8'd1 : left - 8'd1;
				if (left == 8'd1 || (left == 8'd0 && DDRAM_BURSTCNT == 8'd1)) begin
					DDRAM_WE <= 1'b0;
					if (issue + 29'd1 == end_word) begin
						issue <= base;
						seen <= base;
						check_masked <= 1'b1;
						state <= S_MASKCHECK;
					end
				end else begin
					DDRAM_DIN <= ~pat(issue + 29'd1);
					DDRAM_BE <= mask_of(issue + 29'd1);
				end
			end else if (!DDRAM_WE) begin
				DDRAM_WE <= 1'b1;
				DDRAM_ADDR <= issue;
				DDRAM_BURSTCNT <= burst_len;
				DDRAM_DIN <= ~pat(issue);
				DDRAM_BE <= mask_of(issue);
				left <= 8'd0;
			end
		end
		S_SINGLE_W: begin
			if (taken) begin
				DDRAM_WE <= 1'b0;
				state <= S_SINGLE_R;
			end else if (!DDRAM_WE) begin
				DDRAM_WE <= 1'b1;
				DDRAM_ADDR <= BASE_A + {13'd0, lfsr};
				DDRAM_BURSTCNT <= 8'd1;
				single_value <= {clocks, 5'd0, singles, lfsr};
				DDRAM_DIN <= {clocks, 5'd0, singles, lfsr};
				DDRAM_BE <= 8'hff;
			end
		end
		S_SINGLE_R: begin
			if (taken) begin
				DDRAM_RD <= 1'b0;
				latency <= 16'd0;
				state <= S_SINGLE_WAIT;
			end else if (!DDRAM_RD) begin
				DDRAM_RD <= 1'b1;
				DDRAM_BURSTCNT <= 8'd1;
				seen <= DDRAM_ADDR;
			end
		end
		S_SINGLE_WAIT: begin
			latency <= latency + 16'd1;
			if (DDRAM_DOUT_READY) begin
				if (latency < latency_min) latency_min <= latency;
				if (latency > latency_max) latency_max <= latency;
				singles <= singles + 11'd1;
				state <= singles + 11'd1 == SINGLES ? S_DONE : S_SINGLE_W;
			end
		end
		S_DONE: if (result == 2'd0) result <= 2'd1;
		default: state <= S_IDLE;
		endcase
	end
end
endmodule
