// SPDX-License-Identifier: GPL-3.0-or-later
// fes.mister-shell GP words between the board transport clock and the
// core's I/O clock (the clk_sys its hps_io returns on HPS_BUS[36]), which has
// no phase relation to it.
//
// Upstream sys_top samples the HPS GP word bit by bit and relies on Main's
// writes being far apart. Here every word crosses whole: the launch side
// holds the word, flips a toggle, and the toggle alone crosses a two-stage
// synchronizer; the receiver copies the held word one clock after it sees the
// toggle move. GPO cannot move again until its toggle has come back: the
// transport reports GPO_BUSY while one is in flight and refuses a write then. GPI is
// resampled whenever the last word has been taken, so the host always reads
// a word the core presented in one clock: io_dout never tears from io_ack.
module fes_mister_gp_crossing (
    input  wire        transport_clk,
    input  wire        core_clk,
    // Transport side.
    input  wire        gpo_write,
    input  wire [31:0] gpo_data,
    output wire        gpo_busy,
    output reg  [31:0] gpi = 32'd0,
    // Core side.
    output reg  [31:0] core_gpo = 32'd0,
    input  wire [31:0] core_gpi
);
    // ------------------------------------------------------ transport -> core
    (* preserve, dont_merge *) reg [31:0] request_payload = 32'd0;
    // The timing guard requires one launch register for each crossing.
    (* preserve, dont_merge, dont_replicate *) reg request_toggle = 1'b0;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] request_sync = 2'b00;
    (* preserve, dont_merge *) reg request_seen = 1'b0;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] request_echo = 2'b00;
    assign gpo_busy = request_toggle != request_echo[1];
    always @(posedge transport_clk) begin
        request_echo <= {request_echo[0], request_seen};
        if (gpo_write && !gpo_busy) begin
            request_payload <= gpo_data;
            request_toggle <= ~request_toggle;
        end
    end
    always @(posedge core_clk) begin
        request_sync <= {request_sync[0], request_toggle};
        if (request_sync[1] != request_seen) begin
            core_gpo <= request_payload;
            request_seen <= request_sync[1];
        end
    end

    // ------------------------------------------------------ core -> transport
    (* preserve, dont_merge, dont_replicate *) reg [31:0] reply_payload = 32'd0;
    (* preserve, dont_merge, dont_replicate *) reg reply_toggle = 1'b0;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] reply_sync = 2'b00;
    (* preserve, dont_merge *) reg reply_seen = 1'b0;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] reply_echo = 2'b00;
    always @(posedge core_clk) begin
        reply_echo <= {reply_echo[0], reply_seen};
        if (reply_toggle == reply_echo[1] && core_gpi != reply_payload) begin
            reply_payload <= core_gpi;
            reply_toggle <= ~reply_toggle;
        end
    end
    always @(posedge transport_clk) begin
        reply_sync <= {reply_sync[0], reply_toggle};
        if (reply_sync[1] != reply_seen) begin
            gpi <= reply_payload;
            reply_seen <= reply_sync[1];
        end
    end
endmodule
