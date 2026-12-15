// SPDX-License-Identifier: GPL-3.0-or-later
// A minimal MiSTer-style SDRAM controller for the shell's SDRAM bench. It
// drives SDRAM_DQ itself, as upstream controllers do ('Z when not writing),
// and forwards its clock through upstream's altddio_out form.
//
// After reset: 100 us with CKE low, precharge all, two refreshes, mode CAS latency 2, burst 1,
// single writes. Then it writes WORDS words across banks, rows and columns,
// rewrites word 0 with its upper byte masked, and reads every word back.
// The chips sample on the clock's falling edge (the pin is the clock
// inverted), and a read word is valid from tAC after the falling edge
// CAS_LATENCY - 1 clocks after the READ's until tOH after the next. The
// probe captures it on that next falling edge, CAS_LATENCY + 1/2 clocks
// after the READ, where the default analysis of DRAM_CLK to clk times it:
// the board's ~10 ns of clock-out and data-in delay put the word's window
// past the rising edge between. It compares the word a half clock later.
// result: 0 running, 1 every word matched, 2 a mismatch (failed_index).
module probe #(parameter integer WORDS = 16, parameter integer CAS_LATENCY = 2)
(
	input  wire        clk,
	input  wire        reset,
	output wire  [1:0] result,
	output wire        SDRAM_CLK,
	output reg         SDRAM_CKE = 1'b0,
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
	localparam [12:0] MODE = {3'b000, 1'b1, 2'b00, 3'(CAS_LATENCY), 1'b0, 3'b000};

	reg [1:0] status /*verilator public_flat_rd*/ = 2'd0;
	assign result = status;
	reg [7:0] failed_index /*verilator public_flat_rd*/ = 8'd0;

	reg [15:0] dq_out = 16'd0;
	reg dq_oe = 1'b0;
	assign SDRAM_DQ = dq_oe ? dq_out : 16'bZ;

	function automatic [15:0] pattern(input [7:0] index);
		pattern = 16'ha5c3 ^ {index, ~index} ^ (16'h1357 * index);
	endfunction
	// Word index i: bank i[1:0], row {i, 3'b101}, column {i, 2'b11}.
	function automatic [1:0] bank(input [7:0] index); bank = index[1:0]; endfunction
	function automatic [12:0] row(input [7:0] index); row = {2'b00, index, 3'b101}; endfunction
	function automatic [9:0] column(input [7:0] index); column = {index, 2'b11}; endfunction

	localparam [3:0] S_WAIT = 0, S_PRECHARGE = 1, S_REFRESH = 2, S_MODE = 3, S_WRITE = 4, S_MASK = 5,
	                 S_READ = 6, S_DONE = 7;
	reg [3:0] state = S_WAIT;
	reg [7:0] index = 8'd0;
	reg [15:0] delay = 16'd0;
	reg [3:0] step = 4'd0;
	reg [CAS_LATENCY:0] capture = '0;
	reg [7:0] read_index = 8'd0;
	reg refreshed = 1'b0;

	task automatic command(input [2:0] code);
		{SDRAM_nRAS, SDRAM_nCAS, SDRAM_nWE} <= code;
		SDRAM_nCS <= code == NOP;
	endtask

	reg [15:0] dq_in = 16'd0;
	always @(negedge clk) dq_in <= SDRAM_DQ;

	always @(posedge clk) begin
		command(NOP);
		dq_oe <= 1'b0;
		capture <= {capture[CAS_LATENCY-1:0], 1'b0};
		if (capture[CAS_LATENCY]) begin
			// The word the READ CAS_LATENCY + 1 clocks ago returned, captured a half clock ago.
			if (dq_in !== (read_index == 0 ? {pattern(0)[15:8], 8'hff} : pattern(read_index)) && status == 0) begin
				status <= 2'd2;
				failed_index <= read_index;
			end else if (read_index == WORDS - 1 && status == 0) status <= 2'd1;
		end
		if (delay != 0) delay <= delay - 1'd1;
		else if (reset) begin
			state <= S_WAIT;
			delay <= 16'd6000;  // the chip's 100 us power-up wait, at up to 60 MHz
			SDRAM_CKE <= 1'b0;
			status <= 2'd0;
		end else case (state)
			S_WAIT: begin
				SDRAM_CKE <= 1'b1;
				state <= S_PRECHARGE;
				delay <= 16'd4;
			end
			S_PRECHARGE: begin
				command(PRECHARGE);
				SDRAM_A <= 13'h400;
				state <= S_REFRESH;
				delay <= 16'd3;
			end
			S_REFRESH: begin
				command(REFRESH);
				refreshed <= 1'b1;
				if (refreshed) state <= S_MODE;
				delay <= 16'd7;
			end
			S_MODE: begin
				command(LOAD_MODE);
				SDRAM_A <= MODE;
				SDRAM_BA <= 2'd0;
				state <= S_WRITE;
				index <= 8'd0;
				step <= 4'd0;
				delay <= 16'd3;
			end
			// ACTIVE, one NOP (tRCD), WRITE with auto-precharge, three NOPs.
			S_WRITE, S_MASK: begin
				step <= step + 1'd1;
				case (step)
					4'd0: begin
						command(ACTIVE);
						SDRAM_BA <= bank(index);
						SDRAM_A <= row(index);
					end
					4'd2: begin
						command(WRITE);
						SDRAM_A <= {3'b001, column(index)};
						dq_oe <= 1'b1;
						dq_out <= state == S_MASK ? 16'hffff : pattern(index);
						{SDRAM_DQMH, SDRAM_DQML} <= state == S_MASK ? 2'b10 : 2'b00;
					end
					4'd6: begin
						step <= 4'd0;
						{SDRAM_DQMH, SDRAM_DQML} <= 2'b11;
						if (state == S_MASK) begin
							state <= S_READ;
							index <= 8'd0;
						end else if (index == WORDS - 1) begin
							state <= S_MASK;
							index <= 8'd0;
						end else index <= index + 1'd1;
					end
					default: ;
				endcase
			end
			// ACTIVE, one NOP, READ with auto-precharge, then wait out CAS
			// latency and the precharge.
			S_READ: begin
				step <= step + 1'd1;
				case (step)
					4'd0: begin
						command(ACTIVE);
						SDRAM_BA <= bank(index);
						SDRAM_A <= row(index);
					end
					4'd2: begin
						command(READ);
						SDRAM_A <= {3'b001, column(index)};
						{SDRAM_DQMH, SDRAM_DQML} <= 2'b00;
						capture[0] <= 1'b1;
						read_index <= index;
					end
					4'd7: begin
						step <= 4'd0;
						{SDRAM_DQMH, SDRAM_DQML} <= 2'b11;
						if (index == WORDS - 1) state <= S_DONE;
						else index <= index + 1'd1;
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
