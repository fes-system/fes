// Copies PVR pixels into the existing DE25 CPU HDMI capture slots.
// The source is the Dreamcast Bank B video reader. The destination is a
// granted HPS capture window. Addresses on both sides count 128-bit beats.
module fes_dreamcast_frame_export (
    input  logic clk, reset, hold,
    output logic window_idle,
    input  logic frame_start, fb_enable, scanout_239_enable, field_number,
    input  logic [1:0] fb_depth,
    input  logic [29:0] fb_size,
    input  logic [23:0] fb_address,
    output logic scanout_latch, capture_busy, capture_drop, capture_fault,
    output logic memory_read,
    output logic [22:4] memory_address,
    output logic [7:0] memory_beats_after_first,
    input  logic memory_ready, memory_fault,
    input  logic [127:0] memory_pixels,
    output logic avm_write,
    output logic [27:0] avm_address,
    output logic [7:0] avm_burstcount,
    output logic [127:0] avm_writedata,
    output logic [15:0] avm_byteenable,
    input  logic avm_waitrequest, write_response_valid, write_response_error
);
    localparam logic [27:0] CAPTURE_BASE = 28'h000a0000;
    localparam logic [27:0] COMMIT_BEAT = 28'h0001fffc;
    localparam logic [27:0] SIGNATURE_BEAT = 28'h0001fffd;

    typedef enum logic [2:0] {HELD, IDLE, PREPARE, READ, LOAD, WRITE, ACK, HALTED} state_t;
    typedef enum logic [2:0] {INITIALIZE, INVALIDATE, PIXELS, SIGNATURE, GEOMETRY, COMMIT} write_t;
    state_t state;
    write_t operation;

    logic [1:0] slot;
    logic [1:0] init_beat;
    logic [31:0] sequence_number;
    logic [31:0] format_magic;
    logic expand555;
    logic interlaced_sticky, saw_field, prev_field, stable_field, latched_interlaced, latched_field;
    logic [8:0] source_rows, output_rows, row;
    logic [7:0] row_beats, column;
    logic double_stride;
    logic [22:4] source_cursor;
    logic [16:0] destination_cursor;
    logic [3:0] burst_length;
    logic [2:0] beat;
    logic padding, source_expired;
    logic wait_for_write;
    // Two 40-bit block RAM ports cover the low 80 bits. Use three
    // MLABs for the rest. The two slices share addresses and enables.
    (* ramstyle = "M20K, no_rw_check" *) logic [79:0] burst_low[8];
    (* ramstyle = "MLAB, no_rw_check" *) logic [47:0] burst_high[8];
    logic [127:0] write_data;

    wire [9:0] last_source_row = fb_size[19:10];
    // 3rd Strike switches from 227 to 231 rows. Both use the interleaved
    // RGB565 stride and the existing zero padding to a 240-row slot.
    wire short_rgb565 = (last_source_row == 10'd226 || last_source_row == 10'd230) &&
                        fb_depth == 2'd1 && fb_size[29:20] == 10'd321;
    // PAL Virtua Tennis and Namco Museum use woven 640x254 RGB565.
    // Keep the 240-row slot centred, reading rows 7..246 of each field.
    wire pal254 = fb_depth == 2'd1 && fb_size == {10'd321, 10'd253, 10'd319};
    wire field_mode = pal254 || short_rgb565 || last_source_row == 10'd236 || last_source_row == 10'd237 ||
                      last_source_row == 10'd239 ||
                      (last_source_row == 10'd238 && scanout_239_enable);
    wire full_mode = last_source_row == 10'd479;
    // Gunbird 2 and KOF '99 Evolution use contiguous 320x240 rows.
    // The modulus is one word for both 16-bit and 24-bit pixels.
    wire linear_320 = fb_size[29:10] == {10'd1, 10'd239};
    wire narrow16 = !fb_depth[1] && linear_320 && fb_size[9:0] == 10'd159;
    // Ready 2 Rumble Boxing alternates 960-byte lines of a 320x478 image.
    wire woven_320 = fb_depth == 2'd2 && fb_size == {10'd241, 10'd238, 10'd239};
    wire narrow24 = woven_320 || (fb_depth == 2'd2 && linear_320 && fb_size[9:0] == 10'd239);
    wire packed16 = (!fb_depth[1] && fb_size[9:0] == 10'd319) || narrow16;
    wire bgr888 = (fb_depth == 2'd2 && fb_size[9:0] == 10'd479) || narrow24;
    wire bgrx8888 = fb_depth == 2'd3 && fb_size[9:0] == 10'd639;
    wire [9:0] woven_modulus = packed16 ? 10'd321 : bgr888 ? 10'd481 : 10'd641;
    wire woven = field_mode && (woven_320 || fb_size[29:20] == woven_modulus);
    wire [7:0] native_beats = narrow16 ? 8'd40 : narrow24 ? 8'd60 :
                              packed16 ? 8'd80 : bgr888 ? 8'd120 : 8'd160;
    // Conservative bound at 240 source rows even for short fields.
    wire [23:0] linear_limit = packed16 ? 24'h76a000 : bgr888 ? 24'h71f000 : 24'h6d4000;
    wire [23:0] field_limit = narrow16 ? 24'h7da800 : narrow24 ? 24'h7c7c00 :
                              packed16 ? 24'h7b5000 : bgr888 ? 24'h78f800 : 24'h76a000;
    // The full-width woven modes may start one line later. For narrow
    // BGR888 the last active byte is at base + 238 * 1920 + 960 - 1.
    // Bound the entire requested field, even the rows outside the crop.
    // 8 MiB minus 253 strides of 2560 bytes and the final 1280 bytes.
    wire [23:0] woven_limit = pal254 ? 24'h761900 : woven_320 ? 24'h790340 :
                              packed16 ? 24'h76a500 : bgr888 ? 24'h71f780 : 24'h6d4a00;
    wire supported = fb_enable && (packed16 || bgr888 || bgrx8888) &&
                     (field_mode || full_mode) && (fb_size[29:20] == 10'd1 || woven) &&
                     fb_address[3:0] == 0 &&
                     fb_address <= (woven ? woven_limit : field_mode ? field_limit : linear_limit);
    assign scanout_latch = !reset && !hold && state == IDLE && !wait_for_write && frame_start && supported;
    assign window_idle = state == HELD && !wait_for_write;
    assign capture_busy = state != IDLE || wait_for_write;
    assign capture_drop = !reset && frame_start && !scanout_latch;

    wire [27:0] slot_base = CAPTURE_BASE + {9'd0, slot, 17'd0};
    wire [7:0] row_remaining = row_beats - column;
    wire [3:0] source_space = 4'd8 - {1'b0, source_cursor[6:4]};
    // A group holds at most eight beats. Only the last eight positions
    // in the destination page can shorten it.
    wire [3:0] destination_space = &destination_cursor[7:3] ? 4'd8 - {1'b0, destination_cursor[2:0]} : 4'd8;
    wire [3:0] source_count = row_remaining < {4'd0, source_space} ? row_remaining[3:0] : source_space;
    wire [3:0] group_count = destination_space < source_count ? destination_space : source_count;
    // At a row boundary the last accepted group completes row_beats.
    // The source skips one more row for a woven field. The destination
    // pitch is fixed per format. The 40- and 60-beat rows still occupy
    // 100 beats in FV56 and 150 beats in FV24, respectively.
    wire narrow_row = row_beats < 8'd64;
    wire [6:0] row_padding = narrow_row ? (row_beats[2] ? 7'd90 : 7'd60) :
                             {1'b0, row_beats[7:2]};
    wire end_row = {4'd0, burst_length} == row_remaining;
    wire [7:0] source_step = (end_row && double_stride ? row_beats : 8'd0) + {4'd0, burst_length};
    wire [6:0] destination_step = (end_row ? row_padding : 7'd0) + {3'd0, burst_length};
    wire data_last = {1'b0, beat} + 4'd1 == burst_length;
    wire writing_pixels = operation == PIXELS;
    wire final_group = row + 9'd1 == output_rows && end_row;
    wire field_ended = frame_start && (state == READ || state == PREPARE ||
                      ((state == WRITE || state == ACK || state == LOAD) &&
                       (operation == INVALIDATE || (writing_pixels && !final_group))));
    wire source_stale = source_expired || field_ended;
    wire write_accepted = avm_write && !avm_waitrequest;
    wire write_last = write_accepted && (!writing_pixels || data_last);
    wire response_expected = state == ACK || write_last;

    // After the host accepts an entire pixel burst the buffer is free.
    // Read the next group in this row while awaiting its write response.
    // Only the confirmed response can release the next group to Avalon.
    wire prepare_early = write_last && writing_pixels && !write_response_valid &&
                         !source_stale && !hold && !padding &&
                         {4'd0, burst_length} < row_remaining;

    assign memory_read = !reset && !hold && state == READ;
    assign memory_address = source_cursor;
    assign memory_beats_after_first = {4'd0, burst_length} - 8'd1;
    assign avm_write = !reset && state == WRITE;
    assign avm_burstcount = writing_pixels ? {4'd0, burst_length} : 8'd1;
    assign avm_byteenable = operation == COMMIT ? 16'h000f : 16'hffff;

    // FV56 carries both 16-bit modes. Discard the unused high bit of
    // RGB555 and replicate green's MSB into the extra green bit.
    wire native_pixel = writing_pixels && !padding && !expand555;
    wire rgb555_pixel = writing_pixels && !padding && expand555;
    wire [127:0] capture_pixels;
    for (genvar lane = 0; lane < 8; lane++) begin : convert_pixel
        wire [15:0] pixel = write_data[lane*16+:16];
        assign capture_pixels[lane*16+:16] =
            ({16{native_pixel}} & pixel) | ({16{rgb555_pixel}} & {pixel[14:5], pixel[9], pixel[4:0]});
    end

    always_comb begin
        avm_address = slot_base + COMMIT_BEAT;
        avm_writedata = capture_pixels;
        case (operation)
            INITIALIZE: avm_address = slot_base + COMMIT_BEAT + {26'd0, init_beat};
            PIXELS: begin
                avm_address = slot_base + {11'd0, destination_cursor};
            end
            SIGNATURE: begin
                avm_address = slot_base + SIGNATURE_BEAT;
                avm_writedata[31:0] = format_magic;
            end
            GEOMETRY: avm_writedata[63:32] = {6'd0, 1'b0, output_rows, 4'd0,
                                              latched_interlaced && latched_field, latched_interlaced,
                                              narrow_row ? 10'd320 : 10'd640};
            COMMIT: avm_writedata[31:0] = sequence_number;
            default: begin end
        endcase
    end

    // The Bank B video reader returns a burst without backpressure. Buffer
    // one group and then hold the outbound beat until Avalon accepts it.
    wire buffer_read = state == LOAD || (writing_pixels && write_accepted && !data_last);
    wire [2:0] buffer_address = state == LOAD ? 3'd0 : beat + 3'd1;
    always_ff @(posedge clk) begin
        if (memory_read && memory_ready && !memory_fault) begin
            burst_low[beat] <= memory_pixels[79:0];
            burst_high[beat] <= memory_pixels[127:80];
        end
        if (buffer_read) begin
            write_data[79:0] <= burst_low[buffer_address];
            write_data[127:80] <= burst_high[buffer_address];
        end
    end

    always_ff @(posedge clk) begin
        if (reset) begin
            state <= HELD;
            operation <= INITIALIZE;
            wait_for_write <= 0;
            slot <= 0;
            init_beat <= 0;
            sequence_number <= 1;
            capture_fault <= 0;
            source_expired <= 0;
            interlaced_sticky <= 0;
            saw_field <= 0;
            prev_field <= 0;
            stable_field <= 0;
            latched_interlaced <= 0;
            latched_field <= 0;
        end else begin
            capture_fault <= 0;
            if (field_ended) source_expired <= 1;
            case (state)
                HELD: if (!hold && !wait_for_write) begin
                    operation <= INITIALIZE;
                    slot <= 0;
                    init_beat <= 0;
                    sequence_number <= 1;
                    state <= WRITE;
                end
                IDLE: if (scanout_latch) begin
                    source_expired <= 0;
                    expand555 <= fb_depth == 2'd0;
                    // Keep Dreamcast scanout line-doubling unchanged. CPU HDMI
                    // still receives each ~240-line field; stamp interlaced
                    // only after a woven stride or a field_number toggle so
                    // 240p stays progressive.
                    latched_field <= field_number;
                    // 240p can stay in field_mode with a linear stride. Clear
                    // sticky interlace after two progressive captures so a
                    // single dropped 480i field does not look like 240p.
                    latched_interlaced <= field_mode && (woven ||
                        (saw_field && field_number != prev_field) ||
                        (interlaced_sticky && !(saw_field && !woven &&
                                                field_number == prev_field && stable_field)));
                    if (!field_mode) begin
                        interlaced_sticky <= 0;
                        saw_field <= 0;
                        stable_field <= 0;
                    end else begin
                        if (woven || (saw_field && field_number != prev_field)) begin
                            interlaced_sticky <= 1;
                            stable_field <= 0;
                        end else if (saw_field && !woven && field_number == prev_field) begin
                            if (stable_field)
                                interlaced_sticky <= 0;
                            stable_field <= 1;
                        end
                        prev_field <= field_number;
                        saw_field <= 1;
                    end
                    format_magic <= packed16 ? 32'h36355646 : bgr888 ? 32'h34325646 : 32'h31435646;
                    source_rows <= last_source_row[8:0] + 9'd1;
                    output_rows <= field_mode ? 9'd240 : 9'd480;
                    row_beats <= native_beats;
                    double_stride <= woven;
                    // Seven woven strides of 160 beats preserve field parity.
                    source_cursor <= fb_address[22:4] + (pal254 ? 19'd1120 : 19'd0);
                    destination_cursor <= 0;
                    row <= 0;
                    column <= 0;
                    operation <= INVALIDATE;
                    state <= WRITE;
                end
                PREPARE: begin
                    burst_length <= group_count;
                    beat <= 0;
                    padding <= row >= source_rows;
                    operation <= PIXELS;
                    state <= source_stale ? IDLE : row >= source_rows ? WRITE : READ;
                end
                READ: if (memory_ready) begin
                    if (memory_fault) begin
                        state <= IDLE;
                        capture_fault <= 1;
                    end else if (data_last) begin
                        beat <= 0;
                        state <= source_stale ? IDLE : LOAD;
                    end else beat <= beat + 3'd1;
                end
                LOAD: if (!wait_for_write || write_response_valid)
                    state <= wait_for_write && source_stale ? IDLE : WRITE;
                WRITE: if (write_accepted) begin
                    if (write_last) state <= ACK;
                    else beat <= beat + 3'd1;
                end
                default: begin end
            endcase

            if (hold && state != WRITE && state != ACK)
                state <= HELD;

            if (prepare_early) begin
                column <= column + {4'd0, burst_length};
                source_cursor <= source_cursor + {11'd0, source_step};
                destination_cursor <= destination_cursor + {10'd0, destination_step};
                wait_for_write <= 1;
                state <= PREPARE;
            end
            if (wait_for_write && write_response_valid) begin
                wait_for_write <= 0;
                if (write_response_error) begin
                    capture_fault <= 1;
                    state <= hold || state == HELD ? HELD : IDLE;
                end
            end

            // The slot sequence is cleared before reuse and committed only
            // after every pixel and metadata burst has completed successfully.
            if (response_expected && write_response_valid) begin
                if (write_response_error) begin
                    capture_fault <= 1;
                    state <= hold ? HELD : operation == INITIALIZE ? HALTED : IDLE;
                end else if (hold) begin
                    state <= HELD;
                end else begin
                    case (operation)
                        INITIALIZE: begin
                            if (init_beat == 2'd3) begin
                                init_beat <= 0;
                                if (slot == 2'd2) begin
                                    slot <= 0;
                                    state <= IDLE;
                                end else begin
                                    slot <= slot + 2'd1;
                                    state <= WRITE;
                                end
                            end else begin
                                init_beat <= init_beat + 2'd1;
                                state <= WRITE;
                            end
                        end
                        INVALIDATE: state <= source_stale ? IDLE : PREPARE;
                        PIXELS: if (source_stale) begin
                            state <= IDLE;
                        end else begin
                            if (end_row) begin
                                if (row + 9'd1 == output_rows) begin
                                    operation <= SIGNATURE;
                                    state <= WRITE;
                                end else begin
                                    row <= row + 9'd1;
                                    column <= 0;
                                    source_cursor <= source_cursor + {11'd0, source_step};
                                    destination_cursor <= destination_cursor + {10'd0, destination_step};
                                    state <= PREPARE;
                                end
                            end else begin
                                column <= column + {4'd0, burst_length};
                                source_cursor <= source_cursor + {11'd0, source_step};
                                destination_cursor <= destination_cursor + {10'd0, destination_step};
                                state <= PREPARE;
                            end
                        end
                        SIGNATURE: begin
                            operation <= GEOMETRY;
                            state <= WRITE;
                        end
                        GEOMETRY: begin
                            operation <= COMMIT;
                            state <= WRITE;
                        end
                        COMMIT: begin
                            slot <= slot == 2'd2 ? 2'd0 : slot + 2'd1;
                            sequence_number <= (&sequence_number) ? 32'd1 : sequence_number + 32'd1;
                            state <= IDLE;
                        end
                        default: state <= HALTED;
                    endcase
                end
            end
        end
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        wait_for_write |-> operation == PIXELS && !avm_write && !window_idle &&
                          !scanout_latch && !(state inside {WRITE, ACK}));
    assert property (@(posedge clk) disable iff (reset)
        wait_for_write && !write_response_valid |=> wait_for_write);
    assert property (@(posedge clk) disable iff (reset)
        wait_for_write && write_response_valid && write_response_error
        |=> capture_fault && !wait_for_write && !avm_write);
`endif
endmodule
