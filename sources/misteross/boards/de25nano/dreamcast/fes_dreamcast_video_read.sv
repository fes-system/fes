// Read-only scanout client for the shared Bank B AXI read channel.
// A 32-byte physical beat interleaves four words from each linear VRAM bank.
module fes_dreamcast_video_read (
    input  logic clk, reset,
    input  logic [24:0] guest_address,
    input  logic guest_valid, guest_response_ready,
    output logic guest_ready, guest_response_valid,
    input  logic video_read,
    input  logic [22:4] video_address,
    input  logic [7:0] video_beats_after_first,
    output logic video_ready, video_fault,
    output logic [127:0] video_pixels,
    output logic [24:0] memory_address,
    output logic [7:0] memory_length,
    output logic memory_valid, memory_response_ready,
    input  logic memory_ready, memory_response_valid, memory_last,
    input  logic [1:0] memory_response,
    input  logic [255:0] memory_data
);
    typedef enum logic [1:0] {SELECT, ADDRESS, RESPONSE} state_t;
    state_t state;
    logic video_owner, video_bank, draining;
    logic [2:0] video_length, response_left;
    logic [24:0] address;
    wire select_video = video_read && (!guest_valid || !video_owner);

    // Cap each turn at eight beats and end before the next 256-byte
    // boundary. A burst therefore cannot straddle a 4 KiB AXI boundary.
    wire [2:0] block_end = ~video_address[6:4];
    wire [2:0] video_burst = video_beats_after_first < {5'b0, block_end} ?
                              video_beats_after_first[2:0] : block_end;

    assign memory_address = address;
    assign memory_length = {5'b0, video_length};
    assign memory_valid = !reset && state == ADDRESS;
    assign memory_response_ready = !reset && state == RESPONSE && (video_owner || guest_response_ready);
    assign guest_ready = memory_valid && memory_ready && !video_owner;
    assign guest_response_valid = !reset && state == RESPONSE && !video_owner && memory_response_valid;
    assign video_ready = !reset && state == RESPONSE && video_owner && video_read &&
                         memory_response_valid && !draining;
    assign video_fault = video_ready && (memory_response != 0 || memory_last != (response_left == 0));

    for (genvar word_index = 0; word_index < 4; ++word_index) begin : pixel_words
        assign video_pixels[word_index * 32+:32] = video_fault ? 32'b0 :
            video_bank ? memory_data[(word_index * 2 + 1) * 32+:32] :
                         memory_data[word_index * 64+:32];
    end

    always_ff @(posedge clk) begin
        if (reset) begin
            state <= SELECT;
            video_owner <= 0;
            video_bank <= 0;
            video_length <= 0;
            response_left <= 0;
            draining <= 0;
            address <= 0;
        end else begin
            // A withdrawn video request can leave an offered address or an
            // accepted burst in flight. Drain that turn before exposing pixels
            // to a later request, even if video_read has risen again.
            if (state != SELECT && video_owner && !video_read)
                draining <= 1;
            case (state)
                SELECT: if (video_read || guest_valid) begin
                    video_owner <= select_video;
                    video_bank <= video_address[22];
                    video_length <= select_video ? video_burst : 3'b0;
                    response_left <= select_video ? video_burst : 3'b0;
                    draining <= 0;
                    address <= select_video ? {2'b0, video_address[21:4], 5'b0} : guest_address;
                    state <= ADDRESS;
                end
                ADDRESS: if (memory_ready) state <= RESPONSE;
                RESPONSE: if (memory_response_valid && memory_response_ready) begin
                    if (memory_last) state <= SELECT;
                    else if (response_left != 0) response_left <= response_left - 1'b1;
                    else draining <= 1;
                end
                default: state <= SELECT;
            endcase
        end
    end
endmodule
