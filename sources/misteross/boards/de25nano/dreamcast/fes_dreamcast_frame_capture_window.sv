// Board-facing handoff for a Dreamcast CPU HDMI capture profile.
// Both sides of the granted window writer run in the Dreamcast fabric clock.
module fes_dreamcast_frame_capture_window (
    input  logic clk, reset_n, hold, grant_valid,
    input  logic [31:0] grant_base,
    input  logic fault_clear,
    output logic window_idle,
    output logic [2:0] fault_port,
    output logic fault_no_grant, fault_outside,

    input  logic monitor_tick,
    input  logic [31:0] monitor_pcm,
    input  logic frame_start, fb_enable, scanout_239_enable,
    input  logic [1:0] fb_depth,
    input  logic [29:0] fb_size,
    input  logic [23:0] fb_address,
    output logic scanout_latch, capture_busy, capture_drop, capture_fault,
    output logic memory_read,
    output logic [22:4] memory_address,
    output logic [7:0] memory_beats_after_first,
    input  logic memory_ready, memory_fault,
    input  logic [127:0] memory_pixels,

    output logic win_write, win_read,
    output logic [31:0] win_address,
    output logic [7:0] win_burstcount,
    output logic [127:0] win_writedata,
    output logic [15:0] win_byteenable,
    input  logic win_waitrequest, win_writeresponsevalid,
    input  logic [1:0] win_response
);
    // The video slots at 10..16 MiB and the PCM2 ring at 0x01005000
    // both use fixed offsets within the same 256 MiB grant.
    logic [19:0] base_page;
    wire grant_in_range = grant_base[11:0] == 0 && grant_base <= 32'hf0000000;
    wire grant_matches = grant_valid && grant_in_range && grant_base[31:12] == base_page;
    wire stop_capture = hold || !grant_valid || !grant_in_range ||
                        (!window_idle && !grant_matches);

    always_ff @(posedge clk) begin
        if (!reset_n) begin
            base_page <= 0;
            fault_no_grant <= 0;
            fault_outside <= 0;
        end else begin
            if (window_idle && !stop_capture)
                base_page <= grant_base[31:12];
            if (fault_clear) begin
                fault_no_grant <= 0;
                fault_outside <= 0;
            end
            if ((!hold || !window_idle) && !grant_valid)
                fault_no_grant <= 1;
            if (grant_valid && ((!hold && !grant_in_range) ||
                (!window_idle && !grant_matches)))
                fault_outside <= 1;
        end
    end

    // The video exporter holds its burst through the last beat and may
    // prefetch the next row while the response is outstanding. Leave it
    // connected until that response, then lend idle cycles to one PCM beat.
    logic video_idle, video_write, video_pending, video_fault;
    logic [27:0] video_address, audio_address;
    logic [7:0] video_count;
    logic [127:0] video_data, audio_data;
    logic [15:0] video_enable;
    logic audio_request, audio_owner, audio_sent, audio_stopping;
    wire audio_done = audio_owner && win_writeresponsevalid;
    wire video_done = !audio_owner && win_writeresponsevalid;
    wire write_error = win_response != 2'b00;
    wire wait_bus = win_waitrequest || !grant_matches;

    always_ff @(posedge clk) begin
        if (!reset_n) begin
            video_pending <= 0;
            audio_owner <= 0;
            audio_sent <= 0;
            audio_stopping <= 0;
        end else begin
            // A short hold can end before the outstanding response.
            audio_stopping <= audio_owner && !audio_done && (stop_capture || audio_stopping);
            if (video_done) video_pending <= 0;
            else if (!audio_owner && video_write) video_pending <= 1;
            if (audio_owner) begin
                if (audio_done) begin
                    audio_owner <= 0;
                    audio_sent <= 0;
                end else if (!wait_bus) audio_sent <= 1;
            end else if (!video_idle && !video_write && !video_pending &&
                         audio_request && !stop_capture)
                audio_owner <= 1;
        end
    end

    // Hold drains an offered burst, including its response. The window
    // controller keeps the grant installed until window_idle acknowledges it.
    assign window_idle = video_idle && !audio_owner;
    assign win_write = reset_n && grant_matches && (audio_owner ? !audio_sent : video_write);
    assign win_read = 0;
    wire [27:0] offset = audio_owner ? audio_address : video_address;
    assign win_address = {base_page, 12'd0} + {offset, 4'd0};
    assign win_burstcount = audio_owner ? 8'd1 : video_count;
    assign win_writedata = audio_owner ? audio_data : video_data;
    assign win_byteenable = audio_owner ? 16'hffff : video_enable;
    assign fault_port = fault_no_grant || fault_outside ? 3'b001 : 3'b000;
    assign capture_fault = video_fault || (audio_done && write_error);

    fes_dreamcast_frame_export capture (
        .clk, .reset(!reset_n), .hold(stop_capture), .window_idle(video_idle),
        .frame_start, .fb_enable, .scanout_239_enable,
        .fb_depth, .fb_size, .fb_address, .scanout_latch, .capture_busy, .capture_drop, .capture_fault(video_fault),
        .memory_read, .memory_address, .memory_beats_after_first, .memory_ready, .memory_fault, .memory_pixels,
        .avm_write(video_write), .avm_address(video_address), .avm_burstcount(video_count),
        .avm_writedata(video_data), .avm_byteenable(video_enable), .avm_waitrequest(wait_bus || audio_owner),
        .write_response_valid(video_done), .write_response_error(write_error)
    );

    fes_dreamcast_pcm_export audio (
        .clk, .reset(!reset_n || ((stop_capture || audio_stopping) && (!audio_owner || audio_done))),
        .monitor_tick, .monitor_pcm, .request(audio_request), .address(audio_address),
        .data(audio_data), .done(audio_done), .write_error
    );
endmodule

// PCM2 as consumed by AudioTap. The playable core uses every M20K. Stage
// four stereo pairs in registers and write a single beat between video
// bursts. No ready signal leads back to the rate converter or I2S output.
module fes_dreamcast_pcm_export (
    input logic clk, reset, monitor_tick,
    input logic [31:0] monitor_pcm,
    output logic request,
    output logic [27:0] address,
    output logic [127:0] data,
    input logic done, write_error
);
    localparam logic [27:0] BASE = 28'h0100500; // 16-byte beats
    localparam logic [27:0] HEAD = BASE + 28'd4096;
    localparam logic [31:0] PCM2 = 32'h324d4350;
    typedef enum logic [2:0] {CLEAR, COLLECT, INVALIDATE, PAYLOAD, DESCRIBE, COMMIT, PUBLISH, FAULT} phase_t;
    phase_t phase;
    logic [63:0] ticks, first_tick;
    logic [31:0] seq, drops, crc;
    logic [127:0] pairs;
    logic [6:0] frame;
    logic [5:0] crc_bits;
    logic missed;
    wire [5:0] slot = seq[5:0] - 6'd1;
    wire [27:0] base_word = BASE + {16'd0, slot, 6'd0};
    wire [31:0] next_seq = &seq ? 32'd1 : seq + 32'd1;

    // Fold one little-endian word into the IEEE CRC between ticks. At the
    // nominal 48 kHz rate there are over 2,000 fabric clocks per pair.
    always_ff @(posedge clk) begin
        if (reset) begin
            ticks <= 0;
            crc_bits <= 0;
        end else begin
            ticks <= ticks + 64'd1;
            if (phase == COLLECT && monitor_tick) begin
                if (frame == 0) first_tick <= ticks;
                pairs <= {monitor_pcm, pairs[127:32]};
                crc <= (frame == 0 ? 32'hffffffff : crc) ^ monitor_pcm;
                crc_bits <= 32;
            end else if (crc_bits != 0) begin
                crc <= (crc >> 1) ^ (crc[0] ? 32'hedb88320 : 32'd0);
                crc_bits <= crc_bits - 1'b1;
            end
        end
    end

    always_comb begin
        request = 1;
        address = base_word;
        data = {first_tick, PCM2, 32'd0};
        case (phase)
            CLEAR: begin address = HEAD; data = 0; end
            INVALIDATE: ;
            PAYLOAD: begin
                address = base_word + 28'd4 + {23'd0, frame[6:2]};
                data = pairs;
            end
            DESCRIBE: begin
                request = crc_bits == 0;
                address = base_word + 28'd1;
                data = {32'd2, ~crc, 32'd48000, drops};
            end
            COMMIT: data = {first_tick, PCM2, seq};
            PUBLISH: begin address = HEAD; data = {64'd0, PCM2, seq}; end
            default: request = 0;
        endcase
    end

    always_ff @(posedge clk) begin
        if (reset) begin
            phase <= CLEAR;
            frame <= 0;
            seq <= 1;
            drops <= 0;
            missed <= 0;
        end else if (phase == CLEAR) begin
            if (done) phase <= write_error ? FAULT : COLLECT;
        end else if (phase == COLLECT) begin
            if (monitor_tick) begin
                if (frame == 0) phase <= INVALIDATE;
                if (&frame[1:0]) phase <= PAYLOAD;
                else frame <= frame + 1'b1;
            end
        end else if (done) begin
            missed <= 0;
            // Keep the offered beat stable even when DDR stalls across a
            // tick. Skip the broken block, leaving a gap in the sequence.
            // After a successful commit the slot is visible to a reader
            // catching up. Finish publishing it and skip the next sequence.
            if (phase == COMMIT && !write_error) begin
                phase <= PUBLISH;
                missed <= missed || monitor_tick;
            end else if (write_error || missed || monitor_tick) begin
                phase <= COLLECT;
                frame <= 0;
                seq <= phase == PUBLISH ?
                       (&next_seq ? 32'd1 : next_seq + 32'd1) : next_seq;
                drops <= drops + 1'b1;
            end else case (phase)
                INVALIDATE: phase <= COLLECT;
                PAYLOAD: begin
                    frame <= frame + 1'b1;
                    phase <= &frame ? DESCRIBE : COLLECT;
                end
                DESCRIBE: phase <= COMMIT;
                PUBLISH: begin
                    seq <= next_seq;
                    phase <= COLLECT;
                end
                default: ;
            endcase
        end else if (monitor_tick) missed <= 1;
    end
endmodule

// Type B writes one field per render. Hold the latest complete picture
// when the alternating field still selects its unchanged, older partner.
// Leave SPG timing, guest read registers and VRAM untouched.
module fes_dreamcast_field_history (
    input logic clk, reset, interrupted,
    input logic [23:0] fb_address,
    input logic [29:0] fb_size,
    input logic [1:0] fb_depth,
    input logic fb_enable, field_number, scanout_latch,
    input logic [18:0] scaler,
    input logic start_render, frame_done,
    input logic writing, writer, linear,
    input logic [22:2] address,
    input logic field_start, vblank,
    output logic defer_capture, retry_capture, skip_repeat
);
    // One page contains this entire tightly packed image, including a
    // potential last row. Other layouts keep the normal field cadence.
    wire field_mode = scaler[17:0] == 18'h20800;
    wire packed_field = fb_enable && fb_depth == 2 && fb_size[29:20] == 1 &&
                        fb_size[9:0] == 479 && fb_size[19:10] inside {237,238,239} &&
                        !fb_address[23] && fb_address[19:0] == 0;
    wire [2:0] page_id = fb_address[22:20];
    wire [7:0] this_page = 8'd1 << page_id;
    // The interleaved aperture alternates banks at word granularity.
    // Mark both banks dirty for a raw write, even on a partial strobe.
    // A linear row spans at most 64 bytes. Mark a possible second page.
    wire [7:0] first = 8'd1 << address[22:20];
    wire [7:0] adjacent = &address[19:6] ? {first[6:0],first[7]} : 0;
    wire [7:0] touched = !writing ? 0 : linear ? first | adjacent :
                            8'h11 << address[22:21];
    logic [7:0] clean;
    logic [2:0] previous_page, last_commit, last_row;
    logic [1:0] previous_height;
    logic have_start, rendered_odd, saw_row, complete, sampled;
    wire [7:0] mark = scanout_latch ? this_page : 0;
    wire [7:0] still_clean = clean & ~touched;
    wire reset_history = reset || interrupted || !packed_field || !field_mode;
    // Never open a host slot on the field that is being produced.
    // FRAME_DONE is asserted after the last framebuffer write response.
    // Save one request until then. A new field always expires this one.
    logic rendering, waiting, held_field;
    logic [2:0] held_page;
    logic [1:0] held_height;
    wire same_field = field_number == held_field && page_id == held_page &&
                      fb_size[11:10] == held_height;
    wire active_target = rendering && (saw_row ? last_row == page_id :
                                               rendered_odd == field_number);
    assign defer_capture = !reset_history && active_target;
    assign retry_capture = !reset_history && waiting && !rendering &&
                           !field_start && !vblank && same_field && !start_render;
    always_ff @(posedge clk) begin
        if (reset_history) begin
            rendering <= 0;
            waiting <= 0;
        end else begin
            if (start_render || frame_done)
                rendering <= start_render;
            if (field_start) begin
                waiting <= active_target && !start_render;
                held_page <= page_id;
                held_height <= fb_size[11:10];
                held_field <= field_number;
            end else if (!rendering || start_render || !same_field || vblank)
                waiting <= 0;
        end
    end

    // Only the same pair seen in alternation qualifies. A switched
    // display page, a different layout or any write to the earlier
    // picture forces its normal acquisition.
    logic [2:0] recent, partner;
    logic [1:0] observed;
    wire repeat_field = &observed && page_id == partner && recent == previous_page;
    always_ff @(posedge clk) begin
        if (reset_history || (sampled && previous_height != fb_size[11:10]))
            observed <= 0;
        else if (field_start) begin
            observed <= {observed[0],1'b1};
            partner <= recent;
            recent <= page_id;
        end
    end

    assign skip_repeat = !reset_history && have_start && repeat_field && complete && sampled &&
                         rendered_odd != field_number && previous_height == fb_size[11:10] &&
                         last_commit == previous_page && previous_page != page_id &&
                         |(still_clean & this_page);
    always_ff @(posedge clk) begin
        if (reset_history) begin
            clean <= 0;
            have_start <= 0;
            complete <= 0;
            sampled <= 0;
            saw_row <= 0;
        end else begin
            if (sampled && previous_height != fb_size[11:10])
                clean <= mark & ~touched;
            else clean <= (clean | mark) & ~touched;
            if (scanout_latch) begin
                previous_page <= page_id;
                previous_height <= fb_size[11:10];
                sampled <= 1;
            end
            if (writing && writer && linear) begin
                last_row <= address[22:20];
                saw_row <= 1;
            end
            if (frame_done) begin
                complete <= saw_row;
                last_commit <= last_row;
                saw_row <= 0;
            end
            if (start_render) begin
                have_start <= 1;
                rendered_odd <= scaler[18];
            end
        end
    end
    wire unused = &{1'b0,address[5:2]};
endmodule
