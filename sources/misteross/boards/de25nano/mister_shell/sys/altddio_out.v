// SPDX-License-Identifier: GPL-3.0-or-later
// fes.mister-shell: upstream's SDRAM clock forwarding cell on the DE25.
//
// A MiSTer core forwards SDRAM_CLK through a Cyclone V altddio_out with
// datain_h 0 and datain_l 1: the pin is high while the controller clock is
// low, so the chip samples on the controller's falling edge. Agilex 5 has no
// such cell. As the DE25's own SDRAM machines do, the pin here is the
// controller clock itself selecting between the two inputs; the port check
// (build.py) admits only that one form, so the pin is the inverted clock and
// mister-shell-clocks.sdc declares it so.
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
    assign dataout = outclock ? datain_h : datain_l;
    assign oe_out = {width{1'b1}};
endmodule
