// SPDX-License-Identifier: GPL-2.0-or-later
`include "fes_application.vh"
// MenuAudio requests for fes.audio.pcm-s16-stereo-48k on idle fes.menu.
// Runs in the 74.25 MHz pixel_clk domain (8 / 12375 * 74.25 MHz = 48,000 Hz exact).
module fes_menu_audio (
    input  wire        clk,
    input  wire        request,
    input  wire        reset_hold,
    input  wire        enable,
    input  wire [7:0]  index,
    input  wire [15:0] argument,
    output reg         response_valid = 1'b0,
    output reg         response_error = 1'b0,
    output reg  [15:0] response_data = 16'd0,
    output wire [15:0] left_sample,
    output wire [15:0] right_sample,
    output wire        audio_hold
);
    reg [15:0] staged_left = 16'd0;
    reg        fifo_clear = 1'b0;
    reg        fifo_push = 1'b0;
    reg [31:0] fifo_push_data = 32'd0;
    reg        draining = 1'b0;
    reg [15:0] phase_acc = 16'd0;
    wire       fifo_active;
    wire       fifo_reset = reset_hold || !enable;
    // Exact 48,000.000 Hz from 74.25 MHz: 8 / 12375.
    localparam [15:0] SAMPLE_INC = 16'd8;
    localparam [15:0] SAMPLE_MOD = 16'd12375;
    localparam [15:0] SAMPLE_THRESH = SAMPLE_MOD - SAMPLE_INC;
    wire       sample_tick = draining && (phase_acc >= SAMPLE_THRESH);

    /* verilator lint_off PINCONNECTEMPTY */
    fes_menu_audio_fifo #(
        .DEPTH(`FES_APPLICATION_MENU_AUDIO_DEPTH),
        .USE_EXT_POP(1'b1)
    ) fifo (
        .clk(clk),
        .rst(fifo_reset),
        .clear(fifo_clear),
        .ext_pop(sample_tick),
        .push_valid(fifo_push),
        .push_data(fifo_push_data),
        .left_sample(left_sample),
        .right_sample(right_sample),
        .level(),
        .full(),
        .empty(),
        .active(fifo_active)
    );
    /* verilator lint_on PINCONNECTEMPTY */

    assign audio_hold = fifo_reset || !draining || !fifo_active;

    task reject;
        input [15:0] code;
        begin
            response_valid <= 1'b1;
            response_error <= 1'b1;
            response_data  <= code;
        end
    endtask

    always @(posedge clk) begin
        fifo_clear <= 1'b0;
        fifo_push  <= 1'b0;
        if (fifo_reset) begin
            staged_left <= 16'd0;
            draining    <= 1'b0;
            phase_acc   <= 16'd0;
        end else if (fifo_clear) begin
            draining  <= 1'b0;
            phase_acc <= 16'd0;
        end else if (draining) begin
            if (!fifo_active && !fifo_push) begin
                draining  <= 1'b0;
                phase_acc <= 16'd0;
            end else if (sample_tick) begin
                phase_acc <= phase_acc + SAMPLE_INC - SAMPLE_MOD;
            end else begin
                phase_acc <= phase_acc + SAMPLE_INC;
            end
        end
        if (response_valid) begin
            if (!request) response_valid <= 1'b0;
        end else if (request) begin
            response_valid <= 1'b1;
            response_error <= 1'b0;
            response_data  <= 16'd0;
            if (index > 8'(`FES_APPLICATION_MENU_AUDIO_COMMIT_INDEX))
                reject(16'(`FES_APPLICATION_ERROR_INVALID_INDEX));
            else if (index == 8'(`FES_APPLICATION_MENU_AUDIO_INFO_INDEX)) begin
                if (argument != 16'd0)
                    reject(16'(`FES_APPLICATION_ERROR_INVALID_ARGUMENT));
                else
                    response_data <= 16'(`FES_APPLICATION_MENU_AUDIO_MAGIC);
            end else if (index == 8'(`FES_APPLICATION_MENU_AUDIO_CLEAR_INDEX)) begin
                if (argument != 16'd0)
                    reject(16'(`FES_APPLICATION_ERROR_INVALID_ARGUMENT));
                else if (fifo_reset)
                    reject(16'(`FES_APPLICATION_ERROR_INVALID_STATE));
                else begin
                    fifo_clear  <= 1'b1;
                    staged_left <= 16'd0;
                    draining    <= 1'b0;
                    phase_acc   <= 16'd0;
                end
            end else if (index == 8'(`FES_APPLICATION_MENU_AUDIO_COMMIT_INDEX)) begin
                if (argument != 16'd0)
                    reject(16'(`FES_APPLICATION_ERROR_INVALID_ARGUMENT));
                else if (fifo_reset)
                    reject(16'(`FES_APPLICATION_ERROR_INVALID_STATE));
                else begin
                    draining  <= 1'b1;
                    phase_acc <= SAMPLE_THRESH;
                end
            end else if (fifo_reset) begin
                reject(16'(`FES_APPLICATION_ERROR_INVALID_STATE));
            end else if (index == 8'(`FES_APPLICATION_MENU_AUDIO_PUSH_MONO_INDEX)) begin
                fifo_push      <= 1'b1;
                fifo_push_data <= {argument, argument};
            end else if (index == 8'(`FES_APPLICATION_MENU_AUDIO_LEFT_INDEX)) begin
                staged_left <= argument;
            end else begin
                fifo_push      <= 1'b1;
                fifo_push_data <= {staged_left, argument};
            end
        end
    end
endmodule
