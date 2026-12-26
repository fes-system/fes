// Board-facing handoff for a Dreamcast CPU HDMI capture profile.
// Both sides of the granted window writer run in the Dreamcast fabric clock.
module fes_dreamcast_frame_capture_window (
    input  logic clk, reset_n, hold, grant_valid,
    input  logic [31:0] grant_base,
    input  logic fault_clear,
    output logic window_idle,
    output logic [2:0] fault_port,
    output logic fault_no_grant, fault_outside,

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
    logic avm_write;
    logic [27:0] avm_address;
    // The host grants one aligned 256 MiB window. The exporter generates only
    // fixed offsets within its three 2 MiB slots, starting at 10 MiB.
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

    // Hold drains an offered burst, including its response. The window
    // controller keeps the grant installed until window_idle acknowledges it.
    assign win_write = avm_write && grant_matches;
    assign win_read = 0;
    assign win_address = {base_page, 12'd0} + {avm_address, 4'd0};
    assign fault_port = fault_no_grant || fault_outside ? 3'b001 : 3'b000;

    fes_dreamcast_frame_export capture (
        .clk, .reset(!reset_n), .hold(stop_capture), .window_idle,
        .frame_start, .fb_enable, .scanout_239_enable,
        .fb_depth, .fb_size, .fb_address, .scanout_latch, .capture_busy, .capture_drop, .capture_fault,
        .memory_read, .memory_address, .memory_beats_after_first, .memory_ready, .memory_fault, .memory_pixels,
        .avm_write, .avm_address, .avm_burstcount(win_burstcount), .avm_writedata(win_writedata),
        .avm_byteenable(win_byteenable), .avm_waitrequest(win_waitrequest || !grant_matches),
        .write_response_valid(win_writeresponsevalid), .write_response_error(win_response != 2'b00)
    );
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
    output logic defer_capture, retry_capture, skip_repeat, expire_capture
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
    logic rendering, waiting, held_field, held_woven, held_offset;
    logic [2:0] held_page;
    logic [1:0] held_height;
    wire active_target = rendering && (saw_row ? last_row == page_id :
                                               rendered_odd == field_number);
    // Both 239-line RGB565 fields share one 640-pixel-wide framebuffer.
    // After the first row write, even the opposite parity can be incomplete.
    // Track physical pages independently of changes to the scanout registers.
    wire woven = fb_enable && fb_depth == 1 && fb_size == {10'd321,10'd238,10'd319} &&
                 !fb_address[23] && fb_address[19:0] inside {20'h0,20'h500};
    wire [7:0] row_write = writer && linear ? touched : 0;
    logic [7:0] drawing, reading;
    wire page_busy = woven && |(this_page & (drawing | row_write));
    always_ff @(posedge clk) begin
        // A dropped host copy cannot cancel Holly's pending writes.
        if (reset || frame_done)
            drawing <= 0;
        else
            drawing <= (start_render ? 8'd0 : drawing) | row_write;

        if (reset || interrupted)
            reading <= 0;
        else if (scanout_latch)
            reading <= woven ? this_page : 0;
        else if (field_start || expire_capture)
            reading <= 0;
    end
    // A real field boundary already expires an unfinished read. An earlier
    // collision must also drain the outstanding burst without committing it.
    assign expire_capture = !field_start && |(reading & row_write);
    assign defer_capture = page_busy || (!reset_history && active_target);
    // Keep at most one deferred request. For woven video the page number
    // alone cannot distinguish the two source addresses within the page.
    wire same_field = field_number == held_field && page_id == held_page &&
                      (held_woven ? woven && fb_address[10] == held_offset :
                                    !reset_history && fb_size[11:10] == held_height);
    wire still_busy = held_woven ? page_busy : rendering;
    assign retry_capture = !reset && !interrupted && waiting && !still_busy &&
                           !field_start && !vblank && same_field && !start_render;
    always_ff @(posedge clk) begin
        if (reset_history)
            rendering <= 0;
        else if (start_render || frame_done)
            rendering <= start_render;
        if (reset || interrupted || vblank || start_render)
            waiting <= 0;
        else if (field_start) begin
            waiting <= defer_capture;
            held_page <= page_id;
            held_height <= fb_size[11:10];
            held_field <= field_number;
            held_woven <= woven;
            held_offset <= fb_address[10];
        end else if (!still_busy || !same_field)
            waiting <= 0;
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
