// SPDX-License-Identifier: GPL-3.0-or-later
// An SDRAM controller that reads through the shell's capture
// (sys/fes_sdram_capture.v) at 112.5 MHz and CAS latency 3, and scans the
// whole chip with it for ever.
//
// It is written the way a port's fork changes an upstream controller: it
// drives SDRAM_DQ itself ('Z when not writing), forwards its clock through
// upstream's altddio_out form, and where upstream would register SDRAM_DQ it
// instantiates fes_sdram_capture and reads that module's word instead.
//
// After reset: 100 us of NOP, precharge all, eight refreshes, the mode
// register (CAS latency 3, bursts of four on reads, single writes) and the
// extended one (full drive, as the DE25 RAM tester sets it). Then scans. A
// scan writes every word and then reads every word back, four at a time:
// ACTIVE, four WRITEs to consecutive columns (the last with auto-precharge),
// or ACTIVE and one READ with auto-precharge whose four words follow on
// consecutive clocks, so each word on the pins has a different word before or
// after it and a sample outside its window reads a neighbour. The words are
// a 32-bit xorshift sequence folded to 16 bits; each odd scan writes the
// complement of the scan before it, so every cell holds both values, and each
// pair of scans has its own sequence. A refresh goes between groups at least
// every REFRESH_CLOCKS clocks: 7.1 us, where the chips need one every 7.8 us.
//
// The capture's hand-off register loads on the rising edge five clocks after
// the edge that puts READ on the pins (the fixture's fes/sdram.toml:
// read_clock = 5), so the controller reads word k of a burst at the edge
// 6 + k clocks after it.
//
// result: 0 until two scans have matched, then 1; 2 from the first mismatch
// on, for good. scans counts finished scans and stops at 255.
//
// The command timing is enough up to 126 MHz for the board's IS42VM16320G-6
// (parts.toml): tRCD and tRP 18 ns (3 clocks), tRAS 42 ns (6), tRC 60 ns (8),
// tWR 15 ns (2), tRFC 80 ns (11), tMRD 2 clocks.
module scan #(
	// Groups of four words: 23 bits is the whole 64 MB chip. A bench with
	// 8 bits or fewer spreads its few groups over banks, rows and columns.
	parameter integer GROUP_BITS = 23,
	parameter integer INIT_CLOCKS = 12600,
	parameter integer REFRESH_CLOCKS = 800
)
(
	input  wire        clk,
	input  wire        clk_capture,
	input  wire        reset,
	output wire  [1:0] result,
	output wire  [7:0] scans,
	output wire        SDRAM_CLK,
	output wire        SDRAM_CKE,
	output reg  [12:0] SDRAM_A = 13'd0,
	output reg   [1:0] SDRAM_BA = 2'd0,
	inout  wire [15:0] SDRAM_DQ,
	output reg         SDRAM_DQML = 1'b1,
	output reg         SDRAM_DQMH = 1'b1,
	output reg         SDRAM_nCS = 1'b1,
	output reg         SDRAM_nCAS = 1'b1,
	output reg         SDRAM_nRAS = 1'b1,
	output reg         SDRAM_nWE = 1'b1
);
	localparam [2:0] NOP = 3'b111, ACTIVE = 3'b011, READ = 3'b101, WRITE = 3'b100,
	                 PRECHARGE = 3'b010, REFRESH = 3'b001, LOAD_MODE = 3'b000;
	localparam [12:0] MODE = 13'b000_1_00_011_0_010;
	localparam [15:0] T_RP = 16'd3, T_RFC = 16'd11, T_MRD = 16'd2;

	assign SDRAM_CKE = 1'b1;

	reg [1:0] status /*verilator public_flat_rd*/ = 2'd0;
	reg [7:0] scan_count /*verilator public_flat_rd*/ = 8'd0;
	assign result = status;
	assign scans = scan_count;
	// The first mismatch, for a bench or a signal tap.
	reg [24:0] failed_word /*verilator public_flat_rd*/ = 25'd0;
	reg [15:0] failed_want /*verilator public_flat_rd*/ = 16'd0;
	reg [15:0] failed_got /*verilator public_flat_rd*/ = 16'd0;

	reg [15:0] dq_out = 16'd0;
	reg dq_oe = 1'b0;
	assign SDRAM_DQ = dq_oe ? dq_out : 16'bZ;

	// FES: where an upstream controller registers SDRAM_DQ itself.
	wire [15:0] dq_word;
	fes_sdram_capture capture
	(
		.capture_clock(clk_capture),
		.clock(clk),
		.SDRAM_DQ(SDRAM_DQ),
		.data(dq_word)
	);

	function automatic [31:0] advance(input [31:0] x);
		reg [31:0] a, b;
		begin
			a = x ^ (x << 13);
			b = a ^ (a >> 17);
			advance = b ^ (b << 5);
		end
	endfunction

	localparam [31:0] FIRST_SEED = 32'ha5c31357;
	reg [31:0] seed = FIRST_SEED;
	reg [31:0] sequence_q = FIRST_SEED;
	reg inverted = 1'b0;
	wire [15:0] word = sequence_q[15:0] ^ sequence_q[31:16] ^ {16{inverted}};

	reg [GROUP_BITS-1:0] group = '0;
	wire [1:0] bank;
	wire [12:0] row;
	wire [7:0] column;
	generate
		if (GROUP_BITS == 23) begin : whole
			assign {bank, row, column} = group;
		end else if (GROUP_BITS <= 8) begin : spread
			wire [7:0] index = 8'(group);
			assign bank = index[1:0];
			assign row = {5'b10101, index};
			assign column = index ^ 8'ha5;
		end else begin : bad_group_bits
			scan_group_bits_is_23_or_at_most_8 mismatch ();
		end
	endgenerate

	localparam [3:0] S_WAIT = 0, S_PRECHARGE = 1, S_REFRESH = 2, S_MODE = 3, S_EXTENDED = 4, S_IDLE = 5,
	                 S_WRITE = 6, S_READ = 7;
	reg [3:0] state = S_WAIT;
	reg [15:0] delay = 16'd0;
	reg [3:0] step = 4'd0;
	reg [2:0] refreshes = 3'd0;
	reg reading = 1'b0;
	reg [15:0] refresh_timer = 16'd0;
	reg refresh_due = 1'b0;
	reg [15:0] got = 16'd0, want = 16'd0;
	reg [24:0] got_word = 25'd0;
	reg check = 1'b0;

	task automatic command(input [2:0] code);
		{SDRAM_nRAS, SDRAM_nCAS, SDRAM_nWE} <= code;
		SDRAM_nCS <= code == NOP;
	endtask

	always @(posedge clk) begin
		command(NOP);
		dq_oe <= 1'b0;
		check <= 1'b0;
		if (refresh_timer == 0) begin
			refresh_timer <= 16'(REFRESH_CLOCKS - 1);
			refresh_due <= 1'b1;
		end else refresh_timer <= refresh_timer - 1'd1;
		if (check && got != want && status != 2'd2) begin
			status <= 2'd2;
			failed_word <= got_word;
			failed_want <= want;
			failed_got <= got;
		end
		if (reset) begin
			state <= S_WAIT;
			delay <= 16'(INIT_CLOCKS);
			status <= 2'd0;
			scan_count <= 8'd0;
			{SDRAM_DQMH, SDRAM_DQML} <= 2'b11;
		end else if (delay != 0) delay <= delay - 1'd1;
		else case (state)
			S_WAIT: state <= S_PRECHARGE;
			S_PRECHARGE: begin
				command(PRECHARGE);
				SDRAM_A <= 13'h400;
				refreshes <= 3'd0;
				state <= S_REFRESH;
				delay <= T_RP;
			end
			S_REFRESH: begin
				command(REFRESH);
				refreshes <= refreshes + 1'd1;
				if (refreshes == 3'd7) state <= S_MODE;
				delay <= T_RFC;
			end
			S_MODE: begin
				command(LOAD_MODE);
				SDRAM_A <= MODE;
				SDRAM_BA <= 2'b00;
				state <= S_EXTENDED;
				delay <= T_MRD;
			end
			S_EXTENDED: begin
				command(LOAD_MODE);
				SDRAM_A <= 13'd0;
				SDRAM_BA <= 2'b10;
				{SDRAM_DQMH, SDRAM_DQML} <= 2'b00;
				group <= '0;
				reading <= 1'b0;
				inverted <= 1'b0;
				seed <= FIRST_SEED;
				sequence_q <= FIRST_SEED;
				state <= S_IDLE;
				delay <= T_MRD;
			end
			// Every bank is precharged here: a refresh, or the next group.
			S_IDLE: begin
				step <= 4'd0;
				if (refresh_due) begin
					command(REFRESH);
					refresh_due <= 1'b0;
					delay <= T_RFC;
				end else state <= reading ? S_READ : S_WRITE;
			end
			// ACTIVE at step 0, WRITE at steps 3 to 6 (tRCD), then tWR and
			// tRP after the last word.
			S_WRITE: begin
				step <= step + 1'd1;
				case (step)
					4'd0: begin
						command(ACTIVE);
						SDRAM_BA <= bank;
						SDRAM_A <= row;
					end
					4'd3, 4'd4, 4'd5, 4'd6: begin
						command(WRITE);
						SDRAM_A <= {2'b00, step == 4'd6, column, 2'(step - 4'd3)};
						dq_oe <= 1'b1;
						dq_out <= word;
						sequence_q <= advance(sequence_q);
					end
					4'd12: begin
						state <= S_IDLE;
						group <= group + 1'd1;
						if (&group) begin
							reading <= 1'b1;
							sequence_q <= seed;
						end
					end
					default: ;
				endcase
			end
			// ACTIVE at step 0, READ at step 3. The capture hands word k on
			// at the edge 5 + k clocks after READ's, so it is read here at
			// steps 9 to 12 and compared a clock later. The chips precharge
			// from four clocks after READ: seven after ACTIVE (tRAS).
			S_READ: begin
				step <= step + 1'd1;
				case (step)
					4'd0: begin
						command(ACTIVE);
						SDRAM_BA <= bank;
						SDRAM_A <= row;
					end
					4'd3: begin
						command(READ);
						SDRAM_A <= {2'b00, 1'b1, column, 2'b00};
					end
					4'd9, 4'd10, 4'd11, 4'd12: begin
						got <= dq_word;
						want <= word;
						got_word <= {bank, row, column, 2'(step - 4'd9)};
						check <= 1'b1;
						sequence_q <= advance(sequence_q);
					end
					4'd14: begin
						state <= S_IDLE;
						group <= group + 1'd1;
						if (&group) begin
							reading <= 1'b0;
							inverted <= !inverted;
							if (inverted) begin
								seed <= advance(seed);
								sequence_q <= advance(seed);
							end else sequence_q <= seed;
							if (scan_count != 8'hff) scan_count <= scan_count + 1'd1;
							if (scan_count == 8'd1 && status == 2'd0) status <= 2'd1;
						end
					end
					default: ;
				endcase
			end
			default: ;
		endcase
	end

	altddio_out
	#(
		.extend_oe_disable("OFF"),
		.intended_device_family("Cyclone V"),
		.invert_output("OFF"),
		.lpm_hint("UNUSED"),
		.lpm_type("altddio_out"),
		.oe_reg("UNREGISTERED"),
		.power_up_high("OFF"),
		.width(1)
	)
	sdramclk_ddr
	(
		.datain_h(1'b0),
		.datain_l(1'b1),
		.outclock(clk),
		.dataout(SDRAM_CLK),
		.aclr(1'b0),
		.aset(1'b0),
		.oe(1'b1),
		.outclocken(1'b1),
		.sclr(1'b0),
		.sset(1'b0)
	);
endmodule
