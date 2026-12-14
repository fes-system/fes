// SPDX-License-Identifier: GPL-3.0-or-later
// fes.mister-shell 1.2: upstream's PLL reconfiguration port on the DE25.
//
// A MiSTer core retunes its Cyclone V fractional PLL through sys/pll_cfg
// (Altera PLL Reconfig): it writes the mode register (0) with 0, the
// fractional multiplier K (7), then start (2). Agilex 5 IOPLLs have no
// fractional mode, so the shell finds integer counters for each K the port
// lists in fes/pll.toml, all with one N and charge-pump band, and rewrites one
// IOPLL's M and C counters in place (fes_mister_pll_retune.v, inside the
// shell's generated module pll).
//
// This module keeps upstream's ports and register protocol. At start it hands
// the K written since the last start to the retune controller, and holds waitrequest
// until it has answered, as upstream holds it until the PLL relocks.
// It offers waitrequest mode only: a write of any other register, or of a
// nonzero mode, makes the next start do nothing. A K the port did not list
// leaves the clocks as they are.
//
// reconfig_to_pll:   [31:0] K, [32] request toggle, [33] K written.
// reconfig_from_pll: [0] answer toggle, [1] the PLL's locked.
// The request word is held from its toggle until the answer: the controller reads
// it only after seeing the toggle through two registers.
module pll_cfg #(
    parameter ENABLE_BYTEENABLE   = 0,
    parameter BYTEENABLE_WIDTH    = 4,
    parameter RECONFIG_ADDR_WIDTH = 6,
    parameter RECONFIG_DATA_WIDTH = 32,
    parameter reconf_width        = 64,
    parameter WAIT_FOR_LOCK       = 1
) (
    input  wire        mgmt_clk,
    input  wire        mgmt_reset,
    output wire        mgmt_waitrequest,
    input  wire        mgmt_read,
    input  wire        mgmt_write,
    output wire [31:0] mgmt_readdata,
    input  wire [5:0]  mgmt_address,
    input  wire [31:0] mgmt_writedata,
    output wire [63:0] reconfig_to_pll,
    input  wire [63:0] reconfig_from_pll
);
    reg [31:0] k = 32'd0;
    reg        k_written = 1'b0;
    reg        refused = 1'b0;
    reg [31:0] request_k = 32'd0;
    reg        request_written = 1'b0;
    reg        request = 1'b0;
    // Synchronisers only when mgmt_clk is not the controller's clock: upstream
    // cores clock pll_cfg from CLK_50M, the IOPLL's reference, as the controller is.
    (* altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] answer_sync = 2'b00;
    (* altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] locked_sync = 2'b00;

    wire busy = request != answer_sync[1];
    assign mgmt_waitrequest = busy || (WAIT_FOR_LOCK != 0 && !locked_sync[1]);
    assign mgmt_readdata = mgmt_address == 6'd1 ? {31'd0, !busy} : 32'd0;
    assign reconfig_to_pll = {30'd0, request_written, request, request_k};

    always @(posedge mgmt_clk) begin
        answer_sync <= {answer_sync[0], reconfig_from_pll[0]};
        locked_sync <= {locked_sync[0], reconfig_from_pll[1]};
        if (mgmt_reset) begin
            k_written <= 1'b0;
            refused <= 1'b0;
        end else if (mgmt_write && !mgmt_waitrequest) begin
            case (mgmt_address)
                6'd0: if (mgmt_writedata != 32'd0) refused <= 1'b1;
                6'd2: begin
                    if (!refused) begin
                        request_k <= k;
                        request_written <= k_written;
                        request <= !request;
                    end
                    k_written <= 1'b0;
                    refused <= 1'b0;
                end
                6'd7: begin
                    k <= mgmt_writedata;
                    k_written <= 1'b1;
                end
                default: refused <= 1'b1;
            endcase
        end
    end
endmodule
