// Simulation only. Observe the card dequeue point, including faults.
// The second instance exercises just the card FIFO on *complete* traces
// which contain operations outside the current drawing subset.
module fes_sst1_tb (
    input logic clk, reset, memory_ready, vblank, fifo_only, sink_ready,
    input logic host_valid,
    output logic host_ready,
    input logic [23:0] host_addr,
    input logic [1:0] host_halves,
    input logic [31:0] host_data,
    input logic [13:0] rom_length,
    output logic rom_done, rom_valid,
    output logic [23:0] rom_addr,
    output logic [31:0] rom_data,
    output logic issued, parameters_free,
    output logic [23:0] issued_addr,
    output logic [1:0] issued_halves,
    output logic [31:0] issued_data,
    output logic [6:0] occupancy,
    output logic [31:0] status,
    output logic fault, mem_fault, drained,
    output logic [23:0] fault_addr,
    output logic [29:0] awaddr, araddr,
    output logic [7:0] awlen, arlen,
    output logic awvalid, wvalid, wlast, arvalid, rready, bready,
    output logic [255:0] wdata,
    output logic [31:0] wstrb,
    input  logic awready, wready, arready, rvalid, rlast, bvalid,
    input  logic [1:0] bresp, rresp,
    input  logic [255:0] rdata,
    output logic mem_valid, mem_read, z_ahead, z_early,
    output logic mem_ready, mem_idle,
    output logic [22:5] mem_addr,
    output logic [255:0] mem_data,
    output logic [31:0] mem_be,
    output logic [31:0] overlap_reads, fast_pairs, pair_count, reuse_count, empty_count
);
    logic card_ready, in_ready, out_valid;
    logic [23:0] addr;
    logic [31:0] data;
    logic [6:0] used;
    wire play = rom_length != 0;
    fes_sst1_player #(.ROM_FILE("")) player (
        .clk, .reset, .length(rom_length), .host_valid(rom_valid), .host_ready(card_ready),
        .host_addr(rom_addr), .host_data(rom_data),
        .busy(status[9]), .failed(fault || mem_fault), .done(rom_done)
    );

    wire unused_front_request;
    wire [15:0] unused_card_events;
    wire [5:0] unused_port_events;
    wire unused_tmu_valid, unused_tmu_write;
    wire [16:0] unused_tmu_addr;
    wire [255:0] unused_tmu_data;
    wire [31:0] unused_tmu_be;
    fes_sst1_de25 board (
        .tmu_valid(unused_tmu_valid), .tmu_write(unused_tmu_write), .tmu_addr(unused_tmu_addr),
        .tmu_data(unused_tmu_data), .tmu_be(unused_tmu_be),
        .tmu_ready(1'b1), .tmu_rvalid(1'b0), .tmu_rdata(256'b0),
        .command_reset(reset), .setup_reset(reset), .raster_reset(reset), .sampler_reset(reset),
        .clk, .reset, .memory_ready, .vblank, .port_reset(reset),
        .front_grant(1'b1), .front_request(unused_front_request), .host_valid(play ? rom_valid : host_valid && !fifo_only),
        .host_ready(card_ready), .host_addr(play ? rom_addr : host_addr), .host_data(play ? rom_data : host_data),
        .host_halves(play ? 2'b11 : host_halves),
        .card_events(unused_card_events), .port_events(unused_port_events),
        .status, .fault, .mem_fault, .drained, .fault_addr,
        .awaddr, .araddr, .awlen, .arlen, .awvalid, .wvalid, .wlast, .arvalid,
        .rready, .bready, .wdata, .wstrb, .awready, .wready, .arready,
        .rvalid, .rlast, .bvalid, .bresp, .rresp, .rdata
    );
    wire [1:0] fifo_halves;
    fes_sst1_fifo transport (
        .in_halves(host_halves), .out_halves(fifo_halves),
        .clk, .reset, .in_valid(host_valid && fifo_only),
        .in_ready, .in_addr(host_addr), .in_data(host_data),
        .out_valid, .out_ready(sink_ready), .out_addr(addr), .out_data(data), .used
    );
    // Independent centre test for every issued sample. The framebuffer
    // oracle also detects missing spans and incorrect gradient origins.
    for (genvar n=0; n<3; n++) begin : g_check_span
        localparam int M = (n+1)%3;
        wire signed [16:0] h = $signed(board.card.vx[M]) - $signed(board.card.vx[n]);
        wire signed [16:0] v = $signed(board.card.vy[M]) - $signed(board.card.vy[n]);
        wire signed [16:0] dx = board.card.negative ? v : -v;
        wire signed [16:0] dy = board.card.negative ? -h : h;
        wire signed [16:0] ox = $signed({3'b0,board.card.raster.x,4'd8}) - $signed(board.card.vx[n]);
        wire signed [16:0] oy = $signed({3'b0,board.card.raster.y,4'd8}) - $signed(board.card.vy[n]);
        wire signed [34:0] distance = ox * dx + oy * dy;
        always @(posedge clk) if (!reset && board.card.raster.scan)
            assert (distance > 0 || (distance == 0 && (dx > 0 || (dx == 0 && dy > 0))));
    end
    // The accumulator now belongs to the retiring pixel, which can
    // precede the current scan position by multiple spans.
    logic [15:0] previous_beat;
    always @(posedge clk) if (!reset && board.card.raster.retire && board.card.raster.advance) begin
        if (|board.card.raster.enables || |board.card.raster.z_enables)
            assert (previous_beat == board.card.raster.out_pixel.beat);
        previous_beat <= board.card.raster.out_pixel.beat;
    end

    assign host_ready = fifo_only ? in_ready : card_ready;
    assign issued = fifo_only ? (out_valid && sink_ready) : board.card.take;
    assign issued_addr = fifo_only ? addr : board.card.addr;
    assign issued_halves = fifo_only ? fifo_halves : board.card.halves;
    assign issued_data = fifo_only ? data : board.card.data;
    assign parameters_free = board.card.raster.parameters_free;
    assign occupancy = fifo_only ? used : board.card.used;
    assign z_ahead = board.card.raster.z_read && board.card.raster.put != board.card.raster.cursor;
    assign z_early = board.card.raster.leave_z && board.card.raster.filled[board.card.raster.cursor + 5'd1];
    always_ff @(posedge clk) begin
        if (reset) begin
            pair_count <= 0;
            reuse_count <= 0;
            empty_count <= 0;
        end else if (board.card.raster.sampler.paired_start) begin
            pair_count <= pair_count + 1'd1;
            if (board.card.raster.sampler.reuse_taps) begin
                reuse_count <= reuse_count + 1'd1;
                if (!(|{board.card.raster.sampler.tap_alpha[0],
                        board.card.raster.sampler.tap_alpha[1],
                        board.card.raster.sampler.tap_alpha[2],
                        board.card.raster.sampler.tap_alpha[3]}))
                    empty_count <= empty_count + 1'd1;
            end
        end
    end
    always_ff @(posedge clk) begin
        if (reset) overlap_reads <= 0;
        else if (board.card.raster.dst_read && board.card.raster.dequeue &&
                 board.card.raster.delayed.beat != board.card.raster.arriving.pixel.beat)
            overlap_reads <= overlap_reads + 1'd1;
        if (reset) fast_pairs <= 0;
        else if (board.card.raster.pipeline.push && board.card.raster.pipeline.sample &&
                 board.card.raster.pipeline.wide)
            fast_pairs <= fast_pairs + 1'd1;
    end
    assign mem_valid = board.mem_valid;
    assign mem_read = board.mem_read;
    assign mem_ready = board.mem_ready;
    assign mem_idle = board.mem_idle;
    assign mem_addr = board.mem_addr;
    assign mem_data = board.mem_data;
    assign mem_be = board.mem_be;
endmodule
