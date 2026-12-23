// SPDX-License-Identifier: GPL-3.0-or-later
// Reads the controller's calibration status over its AXI4-Lite port, again and
// again until bit 0 of it says the memory is calibrated, then holds that. It only
// reads, and the address is the board module's constant: no register here
// stays at one value for good. reset_n is clk's own (synchronously released).
module fes_mister_lpddr_calibration (
    input  wire        clk,
    input  wire        reset_n,
    output reg         calibrated,
    output reg         arvalid,
    input  wire        arready,
    input  wire        rdata_calibrated,  // bit 0 of the status word
    input  wire        rvalid,
    output reg         rready
);
    localparam [1:0] PAUSE = 2'd0, ADDRESS = 2'd1, DATA = 2'd2, DONE = 2'd3;
    reg [1:0] state;
    reg [2:0] pause;
    always @(posedge clk or negedge reset_n) begin
        if (!reset_n) begin
            state <= PAUSE;
            pause <= 3'd0;
            arvalid <= 1'b0;
            rready <= 1'b0;
            calibrated <= 1'b0;
        end else begin
            case (state)
                PAUSE: begin
                    pause <= pause + 3'd1;
                    if (&pause) begin
                        arvalid <= 1'b1;
                        state <= ADDRESS;
                    end
                end
                ADDRESS: if (arready) begin
                    arvalid <= 1'b0;
                    rready <= 1'b1;
                    state <= DATA;
                end
                DATA: if (rvalid) begin
                    rready <= 1'b0;
                    calibrated <= rdata_calibrated;
                    state <= rdata_calibrated ? DONE : PAUSE;
                end
                default: ;
            endcase
        end
    end
endmodule
