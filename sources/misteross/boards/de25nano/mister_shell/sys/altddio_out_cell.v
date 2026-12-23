// SPDX-License-Identifier: GPL-3.0-or-later
// fes.mister-shell: upstream's SDRAM clock forwarding cell for a port that
// reads through the shell's capture (sys/fes_sdram_capture.v). build.py stages
// this file as sys/altddio_out.v for such a port, in place of the shell's
// usual stand-in.
//
// It is the same one form the port check admits, datain_h 0 and datain_l 1,
// so the pin is still the controller clock inverted. Here the pin's own DDIO
// output cell makes it, as the DE25 RAM tester's 126 MHz build does
// (fes_sdram_de25_sweep.v): the clock is launched at the pad rather than
// through a fabric cell and its routing, which is the arrangement the
// capture's sample point was measured with (docs/de25-sdram.md).
//
// The reference register runs on outclock and drives nothing. It is how the
// shell's constraints find the controller clock behind SDRAM_CLK, whatever
// the core calls it; exactly one may exist.
module altddio_out #(
    parameter extend_oe_disable = "OFF",
    parameter intended_device_family = "Cyclone V",
    parameter invert_output = "OFF",
    parameter lpm_hint = "UNUSED",
    parameter lpm_type = "altddio_out",
    parameter oe_reg = "UNREGISTERED",
    parameter power_up_high = "OFF",
    parameter width = 1
) (
    input wire [width-1:0] datain_h,
    input wire [width-1:0] datain_l,
    input wire outclock,
    output wire [width-1:0] dataout,
    input wire aclr, aset, oe, outclocken, sclr, sset,
    output wire [width-1:0] oe_out
);
    (* noprune, preserve *) reg fes_sdram_clock_reference = 1'b0;
    always @(posedge outclock) fes_sdram_clock_reference <= !fes_sdram_clock_reference;
`ifdef QUARTUS
    tennm_ph2_ddio_out #(.mode("MODE_DDR"), .asclr_ena("ASCLR_ENA_NONE"), .sclr_ena("SCLR_ENA_NONE"))
        fes_sdram_clock_cell (.ena(1'b1), .areset(1'b0), .sreset(1'b0),
                              .datainhi(datain_h[0]), .datainlo(datain_l[0]), .dataout(dataout[0]),
                              .clk(outclock));
`else
    assign dataout = outclock ? datain_h : datain_l;
`endif
    assign oe_out = {width{1'b1}};
endmodule
