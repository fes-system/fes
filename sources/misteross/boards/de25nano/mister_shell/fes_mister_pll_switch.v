// SPDX-License-Identifier: GPL-3.0-or-later
// fes.mister-shell 1.2: the core PLL's settings, switched.
//
// The shell builds one Agilex 5 IOPLL for each fractional multiplier K the
// port lists (setting 0 is the one rtl/pll/pll_0002.v starts with). All of
// them run all the time; each of the core's clocks comes from a clock switch
// (Clock Control IP: a clock mux, then a clock gate) over the settings' same
// output. This module is the switch's control, in the reference clock's
// domain: the mux moves only while every gate holds its clock low.
//
// pll_cfg (sys/pll_cfg.v) hands over a request: the K written since the last
// start, if any. A K that is setting `select`'s, or that no setting has, or no
// K at all, changes nothing. Any other K moves `select` to its setting once
// that IOPLL is locked: `locked` falls, then `enable` (each gate stops its
// clock low, on that clock's own falling edge), the mux moves in the middle
// of HOLD reference clocks, `enable` rises, and `locked` rises again, as
// upstream's PLL drops lock while it retunes. The answer toggle goes back
// after that. HOLD/4 reference clocks are 1.28 us at the default: many
// periods of the slowest clock a core asks for.
module fes_mister_pll_switch #(
    parameter SETTINGS = 2,
    parameter [127:0] K_TABLE = 128'd0,  // setting i's K in bits 32*i+31 to 32*i
    parameter HOLD = 256
) (
    input  wire                clk,
    input  wire [63:0]         reconfig_to_pll,
    output wire [63:0]         reconfig_from_pll,
    input  wire [SETTINGS-1:0] pll_locked,
    output reg  [1:0]          select = 2'd0,
    output reg                 enable = 1'b1,
    output wire                locked
);
    (* altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED" *) reg [1:0] request_sync = 2'b00;
    reg answer = 1'b0;
    reg switching = 1'b0;
    reg [1:0] target = 2'd0;
    reg [15:0] count = 16'd0;
    // A request whose K matched no setting (for a bench; nothing reads it in a build).
    reg unmatched /*verilator public_flat_rd*/ = 1'b0;

    wire [31:0] k = reconfig_to_pll[31:0];
    wire k_written = reconfig_to_pll[33];
    reg found;
    reg [1:0] match;
    integer i;
    always @* begin
        found = 1'b0;
        match = 2'd0;
        for (i = 0; i < SETTINGS; i = i + 1)
            if (!found && K_TABLE[32 * i +: 32] == k) begin
                found = 1'b1;
                match = i[1:0];
            end
    end

    wire [3:0] locks;
    assign locks = pll_locked;  // zero-extended to the four settings select can name
    assign locked = locks[select] && !switching;
    assign reconfig_from_pll = {62'd0, locked, answer};

    always @(posedge clk) begin
        request_sync <= {request_sync[0], reconfig_to_pll[32]};
        if (switching) begin
            count <= count - 16'd1;
            if (count == HOLD * 3 / 4) enable <= 1'b0;
            if (count == HOLD / 2) select <= target;
            if (count == HOLD / 4) enable <= 1'b1;
            if (count == 16'd0) begin
                switching <= 1'b0;
                answer <= !answer;
            end
        end else if (request_sync[1] != answer) begin
            if (!k_written || (found && match == select)) begin
                answer <= !answer;
            end else if (!found) begin
                unmatched <= 1'b1;
                answer <= !answer;
            end else if (locks[match]) begin
                target <= match;
                count <= HOLD;
                switching <= 1'b1;
            end
        end
    end
endmodule
