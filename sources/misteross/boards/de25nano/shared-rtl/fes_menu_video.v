// SPDX-License-Identifier: GPL-2.0-or-later
// Fixed timing never waits for memory. Fetch a complete frame's ordered stream
// with initial prefetch in vertical blank; late pixels are discarded by index.
module fes_menu_video #(
    parameter [31:0] WINDOW_BASE = 32'd0,
    parameter [0:0] TEST_PATTERN = 1'b0,
    // Session planes share the machine's raster and acknowledge only a fully
    // scanned frame. Defaults preserve the standalone idle-menu contract.
    parameter [0:0] EXTERNAL_RASTER = 1'b0,
    parameter [0:0] COMPLETE_FRAME_ACK = 1'b0,
    parameter [0:0] CHECK_PRESENTATION = 1'b0,
    parameter [0:0] DYNAMIC_BASE = 1'b0,
    parameter [7:0] MAX_BURST_BEATS = 8'd128,
    parameter [8:0] MAX_OUTSTANDING_BEATS = 9'd256,
    parameter [0:0] CHECK_RESPONSE = 1'b0,
    parameter [0:0] READ_AHEAD = 1'b0,
    parameter integer FIFO_ADDR_BITS = 8,
    parameter [0:0] RESET_ABORTS_TRAFFIC = 1'b0,
    // Board shells may need stable HDMI sync while resetting scanout ownership.
    // Keep the fixed raster free-running while the reader/video state resets.
    parameter [0:0] PRESERVE_RASTER_ON_RESET = 1'b0,
    parameter [31:0] DMA_GUARD_BASE = 32'd0
) (
    input wire clk, rst, enable, quiesce,
    input wire presentation_ready,
    input wire [31:0] window_base,
    input wire window_base_valid,
    input wire [10:0] raster_h,
    input wire [9:0] raster_v,
    input wire submit_valid, submit_slot, crop_960,
    input wire [31:0] submit_sequence,
    output wire submit_ready,
    output reg [31:0] displayed_sequence = 32'd0,
    output reg frame_presented = 1'b0,
    output reg [31:0] current_sequence = 32'd0,
    output reg current_slot = 1'b0,
    output wire [1:0] memory_errors,
    output wire dma_fault,
    output wire [8:0] outstanding_beats,
    output wire quiesced,
    output reg [31:0] underflows = 32'd0,
    // First-underflow record, sticky until rst. The allocated-buffer endpoint
    // asserts rst only for a legal drained CLEAR or the configuration reset.
    output reg [31:0] first_fault_state = 32'd0,
    output reg [31:0] first_fault_occupancy = 32'd0,
    output reg [31:0] first_fault_gaps = 32'd0,
    output wire [23:0] rgb,
    // The DDR word's top byte. Session planes treat it as premultiplied alpha.
    output wire [7:0] alpha,
    output wire de, hs, vs,
    output wire [27:0] address,
    output wire [7:0] burstcount,
    output wire read,
    input wire waitrequest,
    input wire [127:0] readdata,
    input wire readdatavalid,
    input wire [1:0] response
);
    localparam [1:0] DRAIN = 2'd0, START = 2'd1, FETCH = 2'd2, DISPLAY = 2'd3;
    reg [1:0] state = DRAIN;
    reg [10:0] internal_h = 11'd0;
    reg [9:0] internal_v = 10'd720;
    wire [10:0] h = EXTERNAL_RASTER ? raster_h : internal_h;
    wire [9:0] v = EXTERNAL_RASTER ? raster_v : internal_v;
    reg frame_complete = 1'b0;
    reg [19:0] raster_index = 20'd0;
    reg pending = 1'b0;
    reg armed = 1'b0;
    reg pending_slot = 1'b0;
    reg pending_crop = 1'b0;
    reg [31:0] pending_sequence = 32'd0;
    reg fetch_slot = 1'b0;
    reg fetch_crop = 1'b0;
    reg current_crop = 1'b0;
    reg [31:0] fetch_sequence = 32'd0;
    wire presentable = !CHECK_PRESENTATION || presentation_ready;
    wire running = enable && !quiesce && !rst && memory_errors == 2'b00;
    wire frame_end = h == 11'd1649 && v == 10'd749;
    wire blank_start = h == 11'd1279 && v == 10'd719;
    wire reader_idle;
    wire pixel_valid;
    wire [31:0] pixel_bgrx;
    wire [19:0] pixel_index;
    wire active_de = de && (!current_crop || (h >= 11'd160 && h < 11'd1120));
    wire pillarbox_de = de && current_crop && (h < 11'd160 || h >= 11'd1120);
    wire reader_enable = running && state != DRAIN;
    wire pixel_matches = state == DISPLAY && pixel_valid && pixel_index == raster_index;
    // Blank and pillarbox intervals discard only missed pixels; future-row pixels stay queued.
    wire pixel_ready = state == DISPLAY &&
        (active_de ? pixel_index <= raster_index : pixel_index < raster_index);
    assign de = h < 11'd1280 && v < 10'd720;
    assign hs = h >= 11'd1390 && h < 11'd1430;
    assign vs = v >= 10'd725 && v < 10'd730;
    assign rgb = active_de && running && pixel_matches ? pixel_bgrx[23:0] : 24'd0;
    assign alpha = pillarbox_de && running ? 8'hff :
        (active_de && running && pixel_matches ? pixel_bgrx[31:24] : 8'd0);
    assign quiesced = (!enable || quiesce) && reader_idle && state == DRAIN;
    assign submit_ready = running && !pending && (state == DISPLAY || state == DRAIN);

    wire [27:0] reader_address;
    wire [7:0] reader_burstcount;
    wire reader_read, reader_waitrequest, reader_readdatavalid;
    wire [127:0] reader_readdata;
    wire [1:0] reader_response;
    generate if (TEST_PATTERN) begin : pattern_source
        fes_menu_pattern_memory memory (
            .clk(clk), .address(reader_address), .burstcount(reader_burstcount),
            .read(reader_read), .waitrequest(reader_waitrequest),
            .readdata(reader_readdata), .readdatavalid(reader_readdatavalid)
        );
        assign address = 28'd0;
        assign burstcount = 8'd0;
        assign read = 1'b0;
        assign reader_response = 2'b00;
    end else begin : ddr_source
        assign address = reader_address;
        assign burstcount = reader_burstcount;
        assign read = reader_read;
        assign reader_waitrequest = waitrequest;
        assign reader_readdata = readdata;
        assign reader_readdatavalid = readdatavalid;
        assign reader_response = response;
    end endgenerate

    wire [FIFO_ADDR_BITS:0] diagnostic_fifo_count;
    wire [8:0] diagnostic_accepted_outstanding;
    wire [1:0] diagnostic_lane;
    wire [15:0] diagnostic_max_response_gap, diagnostic_max_held_command_age;
    wire [1:0] diagnostic_index_relation = pixel_index < raster_index ? 2'd0 :
        (pixel_index == raster_index ? 2'd1 : 2'd2);
    // The compact record carries twelve occupancy bits; all current readers
    // have at most 2048 beats. Explicit extension also supports smaller FIFOs.
    wire [FIFO_ADDR_BITS+12:0] diagnostic_extended_count = {12'd0, diagnostic_fifo_count};
    // Exactly the existing underflow predicate, evaluated before cancellation.
    always @(posedge clk) begin
        if (rst) begin
            first_fault_state <= 32'd0;
            first_fault_occupancy <= 32'd0;
            first_fault_gaps <= 32'd0;
        end else if (!first_fault_state[31] && active_de && armed && running && !pixel_matches) begin
            first_fault_state <= {1'b1, h, v, state, pixel_valid,
                diagnostic_index_relation, reader_read, reader_waitrequest,
                reader_readdatavalid, reader_response};
            first_fault_occupancy <= {9'd0, diagnostic_lane, diagnostic_accepted_outstanding,
                diagnostic_extended_count[11:0]};
            first_fault_gaps <= {diagnostic_max_held_command_age, diagnostic_max_response_gap};
        end
    end

    fes_menu_reader #(.WINDOW_BASE(TEST_PATTERN ? 32'h00001000 : WINDOW_BASE),
        .DYNAMIC_BASE(DYNAMIC_BASE), .MAX_BURST_BEATS(MAX_BURST_BEATS),
        .MAX_OUTSTANDING_BEATS(MAX_OUTSTANDING_BEATS),
        .CHECK_RESPONSE(CHECK_RESPONSE), .READ_AHEAD(READ_AHEAD),
        .FIFO_ADDR_BITS(FIFO_ADDR_BITS),
        .RESET_ABORTS_TRAFFIC(RESET_ABORTS_TRAFFIC), .DMA_GUARD_BASE(DMA_GUARD_BASE)) reader (
        .clk(clk), .rst(rst), .enable(reader_enable), .slot(fetch_slot), .crop_960(fetch_crop),
        .window_base(TEST_PATTERN ? 32'h00001000 : window_base),
        .window_base_valid(TEST_PATTERN ? 1'b1 : window_base_valid),
        .start(state == START && running), .pixel_ready(pixel_ready),
        .pixel_valid(pixel_valid), .pixel_bgrx(pixel_bgrx),
        .pixel_index(pixel_index), .done(), .idle(reader_idle),
        .address(reader_address), .burstcount(reader_burstcount), .read(reader_read),
        .waitrequest(reader_waitrequest), .readdata(reader_readdata),
        .readdatavalid(reader_readdatavalid), .response(reader_response),
        .memory_errors(memory_errors), .dma_fault(dma_fault), .outstanding_beats(outstanding_beats),
        .diagnostic_fifo_count(diagnostic_fifo_count),
        .diagnostic_accepted_outstanding(diagnostic_accepted_outstanding),
        .diagnostic_lane(diagnostic_lane),
        .diagnostic_max_response_gap(diagnostic_max_response_gap),
        .diagnostic_max_held_command_age(diagnostic_max_held_command_age)
    );
    always @(posedge clk) begin
        frame_presented <= 1'b0;
        if (!EXTERNAL_RASTER) begin
            if (internal_h == 11'd1649) begin
                internal_h <= 11'd0;
                internal_v <= internal_v == 10'd749 ? 10'd0 : internal_v + 10'd1;
            end else internal_h <= internal_h + 11'd1;
        end
        if (frame_end) raster_index <= 20'd0;
        else if (active_de) raster_index <= raster_index + 20'd1;

        if (submit_valid && submit_ready) begin
            pending <= 1'b1;
            pending_slot <= submit_slot;
            pending_crop <= crop_960;
            pending_sequence <= submit_sequence;
        end
        if (running) begin
            case (state)
                DRAIN: if (h < 11'd1280 && v == 10'd720 && reader_idle) begin
                    // Start only in the first blank row, with 29 rows to prefetch.
                    armed <= 1'b1;
                    fetch_slot <= pending ? pending_slot :
                        (submit_valid && submit_ready ? submit_slot : current_slot);
                    fetch_crop <= pending ? pending_crop :
                        (submit_valid && submit_ready ? crop_960 : current_crop);
                    fetch_sequence <= pending ? pending_sequence :
                        (submit_valid && submit_ready ? submit_sequence : displayed_sequence);
                    state <= START;
                end
                START: state <= FETCH;
                FETCH: if (frame_end) begin
                    if (pixel_valid && pixel_index == 20'd0) begin
                        state <= DISPLAY;
                        current_slot <= fetch_slot;
                        current_crop <= fetch_crop;
                        current_sequence <= fetch_sequence;
                        frame_complete <= presentable;
                        if (!COMPLETE_FRAME_ACK && presentable) begin
                            displayed_sequence <= fetch_sequence;
                            frame_presented <= 1'b1;
                            pending <= 1'b0;
                        end
                    end else state <= DRAIN;
                end
                DISPLAY: begin
                    if (active_de && (!pixel_matches || !presentable)) frame_complete <= 1'b0;
                    if (blank_start) begin
                        state <= DRAIN;
                        // Include the final pixel in the completion decision (or active-box end when cropped).
                        if (COMPLETE_FRAME_ACK && frame_complete && (current_crop || pixel_matches) && presentable) begin
                            displayed_sequence <= fetch_sequence;
                            frame_presented <= 1'b1;
                            // A new submission received during this frame
                            // belongs to the next fetch, not this completion.
                            if (pending && pending_sequence == fetch_sequence) pending <= 1'b0;
                        end
                    end
                end
                default: state <= DRAIN;
            endcase
        end else begin
            state <= DRAIN;
            pending <= 1'b0;
            pending_crop <= 1'b0;
            current_crop <= 1'b0;
            armed <= 1'b0;
        end
        if (active_de && armed && running && !pixel_matches && underflows != 32'hffffffff)
            underflows <= underflows + 32'd1;
        if (rst && !PRESERVE_RASTER_ON_RESET) begin
            internal_h <= 11'd0;
            internal_v <= 10'd720;
        end
        if (rst) begin
            frame_presented <= 1'b0;
            frame_complete <= 1'b0;
            raster_index <= 20'd0;
            displayed_sequence <= 32'd0;
            underflows <= 32'd0;
            armed <= 1'b0;
            current_slot <= 1'b0;
            current_crop <= 1'b0;
            fetch_crop <= 1'b0;
            pending_crop <= 1'b0;
            current_sequence <= 32'd0;
        end
    end
endmodule
