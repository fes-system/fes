// SPDX-License-Identifier: GPL-2.0-or-later
// Simulation only: the read path between an SDRAM chip model and the FPGA's
// DQ pads, for benches that run on whole half-clocks.
//
// fes_sdram_chip changes its read word on its own clock edge and holds it for
// a whole clock. On a board the word reaches the FPGA's input register later,
// by the chip's access time and the round trip of SDRAM_CLK out and DQ back,
// so a capture edge that suits the ideal model can sample before the word
// arrives. This model delays the chip's word and drive by HALF_CLOCKS halves
// of clk, which the bench sets from a board read return in ps
// (floor(2 * return / period)), so the valid window falls where the hardware
// has it, to the nearest half clock below.
//
// When neither the FPGA nor the chip drives, the bus keeps its last driven
// value, as the addon's undriven DQ lines did on Kit A: a capture before the
// chip's word reads back the last word written, not a float. A chip word that
// would arrive while the FPGA drives is bus contention and stops the run.
module sdram_board_return #(
    parameter integer HALF_CLOCKS = 0
) (
    input  wire        clk,
    input  wire [15:0] chip_dq,
    input  wire        chip_drive,
    input  wire        fpga_drive,
    input  wire [15:0] bus,
    output wire [15:0] dq,
    output wire        drive
);
    wire [16:0] delayed;
    generate
        if (HALF_CLOCKS == 0) begin : direct
            assign delayed = {chip_drive, chip_dq};
        end else begin : line
            // One stage per half clock; each edge samples the value from
            // before it, so stage n is n halves behind the chip.
            reg [16:0] stage [0:HALF_CLOCKS-1];
            integer index;
            initial for (index = 0; index < HALF_CLOCKS; index = index + 1) stage[index] = 17'd0;
            always @(posedge clk or negedge clk) begin
                stage[0] <= {chip_drive, chip_dq};
                for (index = 1; index < HALF_CLOCKS; index = index + 1)
                    stage[index] <= stage[index - 1];
            end
            assign delayed = stage[HALF_CLOCKS - 1];
        end
    endgenerate
    reg [15:0] keep;
    initial keep = 16'd0;
    always @(posedge clk or negedge clk) begin
        if (fpga_drive || delayed[16]) keep <= bus;
        if (fpga_drive && delayed[16]) $fatal(1, "SDRAM_BOARD_CONTENTION: chip read word meets an FPGA write");
    end
    assign drive = !fpga_drive;
    assign dq = delayed[16] ? delayed[15:0] : keep;
endmodule
