// SPDX-License-Identifier: GPL-3.0-or-later
// fes.mister-shell: the SDRAM read capture for a controller too fast to take
// SDRAM_DQ in its own registers.
//
// A MiSTer controller registers SDRAM_DQ on an edge of its own clock. On the
// DE25 that closes timing only while the chips' data window (a clock period
// plus tOH less tAC) is wider than the spread of the FPGA's own clock-out and
// data-in delays over process, voltage and temperature, about 5.3 ns through
// fabric registers, and the 1.5 ns the check counts for the board: to roughly
// 90 MHz at CAS latency 3 (docs/de25-sdram.md).
//
// This module takes the word in the DQ pins' own input registers instead,
// where that spread is smallest (to roughly 117 MHz), on a clock whose phase
// the port chooses: an
// output of the core's PLL at the controller's rate (capture_clock in the
// port's fes/sdram.toml). It then hands the word to a register on the
// controller's clock, rising edge or falling (FALLING), which is the only
// thing the controller reads. The port's fork instantiates it in its
// controller in place of the controller's own read of SDRAM_DQ, each change
// marked FES:, and names the PLL output in its table; build.py derives every
// constraint on both steps from that table and writes no exception.
//
// The hand-off register takes the capture register's word from the capture
// edge at least half a clock and less than a clock and a half before its own
// edge. The table's read_clock is that hand-off edge, counted in controller
// clocks from the edge that puts READ on the pins; data holds the word from
// then until the next clock's word replaces it.
//
// The register names are the shell's: its constraints find fes_sdram_dq_capture
// and fes_sdram_dq_rise or fes_sdram_dq_fall under emu, whatever the core
// calls the instance, and exactly one instance may exist.
module fes_sdram_capture #(
    // 0: data changes on clock's rising edge. 1: on its falling edge.
    parameter integer FALLING = 0
) (
    // The PLL output the port's table names as capture_clock.
    input  wire        capture_clock,
    // The controller's clock (the table's controller_clock).
    input  wire        clock,
    input  wire [15:0] SDRAM_DQ,
    output wire [15:0] data
);
    // In the pins' input cells (FAST_INPUT_REGISTER), and kept as written.
    (* preserve, altera_attribute = "-name FAST_INPUT_REGISTER ON" *)
    reg [15:0] fes_sdram_dq_capture = 16'd0;
    always @(posedge capture_clock) fes_sdram_dq_capture <= SDRAM_DQ;

`ifdef QUARTUS
    wire [15:0] captured = fes_sdram_dq_capture;
`else
    // A simulation without delays would hand on the capture edge just before
    // the hand-off edge, however close. The build's constraints make the
    // hand-off take the edge at least half a clock before it instead, so the
    // model shows the captured word half a capture clock late.
    reg [15:0] captured = 16'd0;
    always @(negedge capture_clock) captured <= fes_sdram_dq_capture;
`endif

    generate
        if (FALLING == 0) begin : rise
            (* preserve *) reg [15:0] fes_sdram_dq_rise = 16'd0;
            always @(posedge clock) fes_sdram_dq_rise <= captured;
            assign data = fes_sdram_dq_rise;
        end else if (FALLING == 1) begin : fall
            (* preserve *) reg [15:0] fes_sdram_dq_fall = 16'd0;
            always @(negedge clock) fes_sdram_dq_fall <= captured;
            assign data = fes_sdram_dq_fall;
        end else begin : bad_falling
            fes_sdram_capture_falling_is_0_or_1 mismatch ();
        end
    endgenerate
endmodule
