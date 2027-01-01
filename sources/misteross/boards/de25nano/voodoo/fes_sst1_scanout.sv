// The last swap publishes a read-only surface. The display fetches one row
// ahead. Each row is five 256-byte AXI bursts, so none can cross a 4 KiB
// boundary. The same 128-bit halves go to the line store and FV56 writer.
module fes_sst1_scanout #(
    parameter logic [6:0] WINDOW = 0
) (
    input  logic clk, reset, enable, front, failed,
    input  logic pixel_clk, pixel_reset_n, pixel_hs, pixel_vs,
    output logic vblank, de,
    output logic [23:0] rgb,
    output logic underflow, idle, fault,
    output logic arvalid,
    output logic [29:0] araddr,
    input  logic arready, rvalid, rlast,
    input  logic [1:0] rresp,
    output logic rready,
    input  logic [255:0] rdata,
    output logic line_we,
    output logic [8:0] line_y,
    output logic [6:0] line_beat,
    output logic [127:0] line_data,
    output logic frame_done
);
    // Exactly one of first_row and request toggles per fill. Neither
    // changes again until the acknowledgement returns to the pixel clock.
    // This lets the reader identify row zero even after an underrun.
    // Do not clear the toggles on a one-sided reset.
    (* preserve, dont_merge *) logic first_row = 0, request = 0, ack = 0;
    (* preserve, dont_merge *) logic ready_source = 0, error_source = 0, vs_source = 0;
    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    logic [1:0] first_sync = 0, request_sync = 0, ack_sync = 0, ready_sync = 0, error_sync = 0, vs_sync = 0;
    wire token = first_sync[1] ^ request_sync[1];
    always_ff @(posedge clk) begin
        vs_sync <= {vs_sync[0],vs_source};
        first_sync <= {first_sync[0],first_row};
        request_sync <= {request_sync[0],request};
        ready_source <= enable && !reset && !fault;
        error_source <= !reset && (failed || fault);
    end
    assign vblank = vs_sync[1];
    always_ff @(posedge pixel_clk) begin
        vs_source <= pixel_reset_n && pixel_vs;
        ack_sync <= {ack_sync[0],ack};
        ready_sync <= {ready_sync[0],ready_source};
        error_sync <= {error_sync[0],error_source};
    end

    typedef enum logic [2:0] {IDLE, ADDRESS, REQUEST, LOWER, UPPER, DRAIN} state_t;
    state_t state;
    logic [127:0] high;
    wire last_beat = line_beat[3:1] == 7;
    wire bad_read = rresp != 0 || rlast != last_beat;
    assign idle = state == IDLE;
    assign arvalid = state == REQUEST && !reset;
    assign rready = (state == LOWER || state == DRAIN) && !reset;
    assign line_data = state == UPPER ? high : rdata[127:0];
    assign line_we = !reset && enable && !fault &&
                     (state == UPPER || (state == LOWER && rvalid && !bad_read));
    assign frame_done = line_we && line_y == 479 && line_beat == 79;

    // Count each request once on admission. A hold can drain a burst and
    // return to IDLE with the same unacknowledged row still pending.
    logic seen_first, seen_request;
    always_ff @(posedge clk) begin
        if (reset || state == IDLE) begin
            seen_first <= first_sync[1];
            seen_request <= request_sync[1];
        end
        if (reset) line_y <= 0;
        else if (state == IDLE) begin
            if (first_sync[1] != seen_first) line_y <= 0;
            else if (request_sync[1] != seen_request) line_y <= line_y + 1'b1;
        end
    end

    // Only the shared port reset can abandon a transfer. Execution hold
    // drains the offered burst through RLAST before releasing ownership.
    always_ff @(posedge clk) begin
        if (reset) begin
            state <= IDLE;
            ack <= token;
            fault <= 0;
            araddr <= 0;
            line_beat <= 0;
        end else case (state)
            IDLE: begin
                if (!enable || fault) ack <= token;
                else if (token != ack) begin
                    line_beat <= 0;
                    state <= ADDRESS;
                end
            end
            ADDRESS: begin
                araddr <= {WINDOW,23'd0} + (front ? 30'd614400 : 30'd0) +
                          {11'd0,line_y,10'd0} + {13'd0,line_y,8'd0};
                state <= enable ? REQUEST : IDLE;
            end
            REQUEST: if (arready) state <= LOWER;
            LOWER: if (rvalid) begin
                if (bad_read) begin
                    fault <= 1;
                    state <= rlast ? IDLE : DRAIN;
                end else begin
                    high <= rdata[255:128];
                    line_beat <= line_beat + 1'b1;
                    state <= UPPER;
                end
            end
            UPPER: begin
                line_beat <= line_beat + 1'b1;
                if (line_beat == 79) begin
                    ack <= token;
                    state <= IDLE;
                end else if (last_beat) begin
                    araddr <= araddr + 30'd256;
                    state <= enable ? REQUEST : IDLE;
                end else state <= LOWER;
            end
            DRAIN: if (rvalid && rlast) state <= IDLE;
            default: state <= IDLE;
        endcase
    end

    // The FES display plane owns the raster. VS falls at (0,730). Its DE
    // qualifies overlay pixels only. Generate the machine DE independently.
    // Both 720p modes have 220 pixels from falling HS to the next active line.
    // Present all 640x480 samples in a centred 960x720 playfield. A 2,1
    // repetition pattern implements nearest-neighbour scaling on both axes.
    logic [10:0] h;
    logic [9:0] v, x;
    logic [8:0] y;
    logic [1:0] x_phase, y_phase;
    logic showing, prev_hs;
    assign de = h < 1280 && v < 720;
    wire returned = ack_sync[1] == (first_row ^ request);
    wire first_pixel = h == 0 && v < 720 && y_phase != 1;
    wire prefetch = h >= 159 && h < 1119 && v < 720;

    // synthesis translate_off
    // Compare every fill, including retries, to the pixel raster.
    logic [8:0] expected_y = 0;
    always_ff @(posedge pixel_clk) begin
        if (pixel_reset_n && ready_sync[1] && returned) begin
            if (vs_source && !pixel_vs) expected_y <= 0;
            else if (first_pixel && showing && y != 479) expected_y <= y + 1'b1;
        end
    end
    always_ff @(posedge clk) begin
        if (!reset && state == ADDRESS) begin
            assert (line_y == expected_y && line_y < 480);
            assert (token != ack);
        end
    end
    // synthesis translate_on

    always_ff @(posedge pixel_clk) begin
        prev_hs <= pixel_hs;
        if (!pixel_reset_n || (vs_source && !pixel_vs)) begin
            h <= 1;
            v <= 730;
            x <= 0;
            y <= 0;
            x_phase <= 0;
            y_phase <= 0;
            underflow <= 0;
            showing <= pixel_reset_n && ready_sync[1] && returned;
            if (pixel_reset_n && ready_sync[1] && returned) first_row <= !first_row;
        end else begin
            if (!ready_sync[1]) showing <= 0;
            if (first_pixel && showing && ready_sync[1]) begin
                if (!returned) begin
                    // Never read a partially filled row. Retry at the next
                    // frame boundary after the outstanding request drains.
                    underflow <= 1;
                    showing <= 0;
                end else if (y != 479) request <= !request;
            end
            if (h == 1649) begin
                h <= 0;
                if (v == 749) v <= 0;
                else v <= v + 1'b1;
                x <= 0;
                x_phase <= 0;
                if (v >= 719) begin
                    y <= 0;
                    y_phase <= 0;
                end else begin
                    if (y_phase != 0) y <= y + 1'b1;
                    if (y_phase == 2) y_phase <= 0;
                    else y_phase <= y_phase + 1'b1;
                end
            end else begin
                // Pause in blanking for the variable front porch.
                if (prev_hs && !pixel_hs) h <= 1431;
                else if (h != 1280) h <= h + 1'b1;
                if (prefetch) begin
                    if (x_phase != 0) x <= x + 1'b1;
                    if (x_phase == 2) x_phase <= 0;
                    else x_phase <= x_phase + 1'b1;
                end
            end
        end
    end

    (* ramstyle = "M20K, no_rw_check" *) logic [127:0] lines [256];
    logic [127:0] pixels;
    logic [2:0] lane;
    logic active;
    always_ff @(posedge clk)
        if (line_we) lines[{line_y[0],line_beat}] <= line_data;
    always_ff @(posedge pixel_clk) begin
        active <= pixel_reset_n && prefetch;
        if (prefetch && showing) pixels <= lines[{y[0],x[9:3]}];
        lane <= x[2:0];
    end
    wire [15:0] colour = pixels[16*lane +: 16];
    wire [23:0] expanded = {colour[15:11],colour[15:13],colour[10:5],colour[10:9],
                            colour[4:0],colour[4:2]};
    assign rgb = !active ? 24'h0 : error_sync[1] ? 24'h900000 :
                 underflow ? 24'h904000 : showing ? expanded : 24'h0;
endmodule
