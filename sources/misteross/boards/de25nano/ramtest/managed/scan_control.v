// SPDX-License-Identifier: GPL-2.0-or-later
// One bounded, destructive board-SDRAM diagnostic per execution release.
// The parent holds execution until the operator launches the package. A hold
// request stops issuing work; drained is false until the scan has retired all
// accepted traffic, including when the target stops responding.
//
// The diagnostic is SCANS whole scans, one after another. It shows RUNNING
// until the last one passes; the first error or fault ends it as FAIL. The
// scan being run (1 to SCANS) goes to the screen with the detail.
module fes_de25_managed_ram_scan #(
    parameter [31:0] TEST_BYTES = 32'h08000000,
    parameter integer SCANS = 4,
    parameter integer MAX_BURST = 16,
    parameter integer TIMEOUT = 1000000,
    parameter integer LATENCY_SAMPLES = 1024
) (
    input wire clk, reset_n, run_permitted, hold_requested, calibrated,
    output wire drained,
    // 0 waiting, 1 running, 2 pass, 3 fail, 4 stopped. LPDDR is not tested.
    output wire [2:0] result,
    (* preserve, dont_merge *) output reg [4:0] result_flags = 5'b00001,
    // A snapshot of the scan's progress for the text screen (status_video.v):
    // loaded and toggled only when the last toggle has returned on detail_ack,
    // and held until it returns again.
    (* preserve, dont_merge *) output reg [182:0] detail_payload = 183'd0,
    (* preserve, dont_merge *) output reg detail_toggle = 1'b0,
    input wire detail_ack,
    output wire [31:0] address,
    output wire [4:0] burstcount,
    output wire read, write,
    output wire [15:0] writedata,
    output wire [1:0] byteenable,
    input wire waitrequest, readdatavalid, writeresponsevalid,
    input wire [15:0] readdata,
    input wire [1:0] response
);
    reg started = 0;
    reg observed_busy = 0;
    reg start = 0;
    reg [3:0] scans = 4'd0;           // whole scans passed before the current one
    wire busy, done, stopped;
    wire [31:0] faults, errors;
    wire [2:0] pattern;
    wire [31:0] cursor, first_addr, first_min, first_max;
    wire [15:0] first_expected, first_actual, bad_bits;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *) reg [1:0] detail_ack_sync = 2'b00;
    wire stopping = hold_requested || !run_permitted;
    assign drained = !busy && !start;
    wire last = scans == SCANS - 1;
    assign result = (faults != 0 || errors != 0) ? 3'd3 :
                    !started ? 3'd0 : !observed_busy ? 3'd1 :
                    stopped ? 3'd4 : done && last ? 3'd2 : 3'd1;
    // Registered one-hot observations cross individually into the video clock.
    always @(posedge clk) begin
        case (result)
            3'd1: result_flags <= 5'b00010;
            3'd2: result_flags <= 5'b00100;
            3'd3: result_flags <= 5'b01000;
            3'd4: result_flags <= 5'b10000;
            default: result_flags <= 5'b00001;
        endcase
        start <= 1'b0;
        detail_ack_sync <= {detail_ack_sync[0], detail_ack};
        if (detail_ack_sync[1] == detail_toggle) begin
            detail_payload <= {scans + 4'd1, pattern, cursor, errors, first_addr, first_expected, first_actual, bad_bits,
                               first_min[31:16] != 0 ? 16'hffff : first_min[15:0],
                               first_max[31:16] != 0 ? 16'hffff : first_max[15:0]};
            detail_toggle <= !detail_toggle;
        end
        if (!run_permitted && drained) begin
            started <= 1'b0;
            observed_busy <= 1'b0;
        end else if (busy) observed_busy <= 1'b1;
        if (reset_n && !started && run_permitted && !hold_requested && calibrated) begin
            started <= 1'b1;
            start <= 1'b1;
            scans <= 4'd0;
        end
        // A clean scan that is not the last starts the next one.
        if (reset_n && started && observed_busy && !busy && !start && done && !last &&
                faults == 0 && errors == 0 && !stopping) begin
            scans <= scans + 1'b1;
            observed_busy <= 1'b0;
            start <= 1'b1;
        end
    end
    fes_de25_ram_scan #(.DATA_W(16), .MAX_BURST(MAX_BURST), .TIMEOUT(TIMEOUT),
        .LATENCY_SAMPLES(LATENCY_SAMPLES), .CHECK_ADDRESS_HIGH(1)) scan (
        .clk(clk), .reset_n(reset_n), .start(start), .stop(stopping), .clear(1'b0),
        .calibrated(calibrated), .base(32'd0), .length(TEST_BYTES),
        .busy(busy), .done(done), .stopped(stopped), .faults(faults),
        .errors(errors), .pattern(pattern), .cursor(cursor), .first_addr(first_addr),
        .first_expected(first_expected), .first_actual(first_actual), .bad_bits(bad_bits),
        .written_bytes(), .read_bytes(), .write_cycles(), .read_cycles(), .samples(),
        .first_min(first_min), .first_max(first_max),
        .last_min(), .last_max(), .first_sum(), .last_sum(),
        .address(address), .burstcount(burstcount), .read(read), .write(write),
        .writedata(writedata), .byteenable(byteenable), .waitrequest(waitrequest),
        .readdatavalid(readdatavalid), .writeresponsevalid(writeresponsevalid),
        .readdata(readdata), .response(response)
    );
endmodule
