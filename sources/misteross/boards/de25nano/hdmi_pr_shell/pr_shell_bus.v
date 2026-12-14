// SPDX-License-Identifier: GPL-2.0-or-later
// Static registered freeze-bridge boundary between the minimal DE25 HDMI/HPS
// shell and the large dynamic PR partition (slot_inst). Models ~300 frozen
// boundary wires (PR control/ID probe + 128-bit memory/MMIO request/response)
// on the preserved 100 MHz system clock.
module fes_hdmi_pr_shell_bus (
    input  wire         clk,
    input  wire         pr_reset,
    input  wire         pr_frozen,
    input  wire         pr_running,
    input  wire         pr_req,
    input  wire [7:0]   pr_address,
    input  wire [31:0]  pr_static_count,
    output reg          pr_rsp_valid = 1'b0,
    output reg  [31:0]  pr_rsp_data = 32'd0,
    output reg          slot_req = 1'b0,
    output reg  [7:0]   slot_address = 8'd0,
    output reg  [127:0] slot_core_req = 128'd0,
    input  wire         slot_rsp_valid,
    input  wire [31:0]  slot_rsp_data,
    input  wire [127:0] slot_core_rsp,
    output reg  [127:0] latched_core_rsp = 128'd0
);
    (* preserve, dont_merge, noprune *) reg         req_q = 1'b0;
    (* preserve, dont_merge, noprune *) reg [7:0]   addr_q = 8'd0;
    (* preserve, dont_merge, noprune *) reg [127:0] core_req_q = 128'd0;
    (* preserve, dont_merge, noprune *) reg         slot_rsp_valid_q = 1'b0;
    (* preserve, dont_merge, noprune *) reg [31:0]  slot_rsp_data_q = 32'd0;
    (* preserve, dont_merge, noprune *) reg [127:0] slot_core_rsp_q = 128'd0;

    // Keep slot request path open during PROBE and DRAIN (when pr_running == 0);
    // isolate strictly on pr_reset or pr_frozen.
    wire _unused_ok = &{1'b0, pr_running};
    wire gate = !pr_reset && !pr_frozen;

    always @(posedge clk) begin
        req_q            <= gate ? pr_req : 1'b0;
        addr_q           <= gate ? pr_address : 8'd0;
        core_req_q       <= gate ? {4{pr_static_count}} ^ {pr_address, 120'h5a5a_c3c3_0f0f_9696_1234_5678_9abc_de} : 128'd0;
        slot_req         <= req_q;
        slot_address     <= addr_q;
        slot_core_req    <= core_req_q;

        slot_rsp_valid_q <= slot_rsp_valid;
        slot_rsp_data_q  <= slot_rsp_data;
        slot_core_rsp_q  <= slot_core_rsp;

        if (!pr_reset && !pr_frozen) begin
            pr_rsp_valid     <= slot_rsp_valid_q;
            pr_rsp_data      <= slot_rsp_data_q;
            latched_core_rsp <= slot_core_rsp_q;
        end else begin
            pr_rsp_valid     <= 1'b0;
            pr_rsp_data      <= 32'd0;
            latched_core_rsp <= 128'd0;
        end
    end
endmodule
