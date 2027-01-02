// Boot from ROM, then let the live producer render to the back surface
// while the display reads the front. Hold drains both before restarting.
module fes_sst1_managed #(
    parameter logic [6:0] WINDOW = 0
) (
    input wire dma_granted, dma_idle, dma_fault, dma_valid,
    input wire [63:0] dma_word,
    output wire dma_ready, dma_enable, dma_start,
    input wire app_idle, app_valid,
    input wire [56:0] app_word,
    output wire app_run, app_ready, app_delivered, app_delivered_swap,
    input  wire [4:0] feed_address,
    input  wire feed_read, feed_write,
    input  wire [3:0] feed_byteenable,
    input  wire [31:0] feed_writedata,
    output wire [31:0] feed_readdata,
    output wire feed_readdatavalid, feed_writeresponsevalid, feed_waitrequest,
    output wire [1:0] feed_response,
    output wire tmu_valid, tmu_write,
    output wire [16:0] tmu_addr,
    output wire [255:0] tmu_data,
    output wire [31:0] tmu_be,
    input wire tmu_ready, tmu_rvalid,
    input wire [255:0] tmu_rdata,
    input  logic clk, reset, hold, calibrated, controller_ready,
    input  logic [1:0] media_state, write_enable,
    input  logic [15:0] write_addr, write_data,
    input  logic pixel_clk, pixel_reset_n, pixel_hs, pixel_vs,
    output logic de,
    output logic [23:0] rgb,
    output logic underflow, done, failed,
    output logic [31:0] status,
    output logic [23:0] fault_addr,
    output logic line_we,
    output logic [8:0] line_y,
    output logic [6:0] line_beat,
    output logic [127:0] line_data,
    output logic frame_done,
    output logic [29:0] awaddr, araddr,
    output logic [7:0] awlen, arlen,
    output logic awvalid, wvalid, wlast, arvalid, rready, bready,
    output logic [255:0] wdata,
    output logic [31:0] wstrb,
    input  logic awready, wready, arready, rvalid, rlast, bvalid,
    input  logic [1:0] bresp, rresp,
    input  logic [255:0] rdata
);
    logic stopping, ready, port_lost;
    logic drained, scan_idle, fault, mem_fault, scan_fault, invalid;
    wire halted = hold || stopping;
    // Keep the high-fanout renderer controls local to machine_clk.
    // Hold closes the host FIFO immediately. A beat accepted on that
    // edge is counted before stopping can qualify the drain. Keep the
    // AXI port on the board reset, independent of this registered reset.
    // Separate physical launch registers for the AXI adapter, command
    // decoder, setup register file, rasterizer and samplers. All observe the same drain edge.
    (* preserve, dont_merge *) logic card_reset = 1, command_reset = 1, setup_reset = 1;
    (* preserve, dont_merge *) logic raster_reset = 1, sampler_reset = 1;
    logic card_ready = 0;
    wire reset_next = reset || (stopping && drained && scan_idle);
    always_ff @(posedge clk) begin
        card_reset <= reset_next;
        command_reset <= reset_next;
        setup_reset <= reset_next;
        raster_reset <= reset_next;
        sampler_reset <= reset_next;
        card_ready <= !reset && !hold && !stopping && calibrated &&
                      controller_ready && !port_lost;
    end
    always_ff @(posedge clk) begin
        if (reset) begin
            stopping <= 1;
            ready <= 0;
            port_lost <= 0;
        end else begin
            if (hold) stopping <= 1;
            else if (drained && scan_idle && dma_idle) stopping <= 0;
            ready <= calibrated && controller_ready;
            if (ready && (!calibrated || !controller_ready)) port_lost <= 1;
        end
    end

    logic fetch, host_valid, host_ready, complete, vblank;
    logic [12:0] index;
    logic [13:0] length;
    logic [23:0] host_addr;
    logic [31:0] host_data;
    assign failed = port_lost || scan_fault || mem_fault || fault || (!halted && invalid);
    logic published;
    always_ff @(posedge clk) begin
        if (reset || halted) published <= 0;
        else if (complete) published <= 1;
    end
    assign done = !halted && published;
    wire live_valid;
    wire [23:0] live_addr;
    wire [31:0] live_data;
    wire [15:0] card_events;
    wire [5:0] port_events;
    wire scan_conflict;
    fes_sst1_stream stream (
        .app_idle, .app_valid, .app_word, .app_run, .app_ready,
        .dma_granted, .dma_idle, .dma_fault, .dma_valid, .dma_word, .dma_ready, .dma_enable, .dma_start,
        .card_events, .port_events, .scan_conflict,
        .clk, .reset, .hold(halted), .published, .failed, .status,
        .address(feed_address), .read(feed_read), .write(feed_write),
        .byteenable(feed_byteenable), .writedata(feed_writedata),
        .readdata(feed_readdata), .readdatavalid(feed_readdatavalid),
        .writeresponsevalid(feed_writeresponsevalid), .waitrequest(feed_waitrequest),
        .response(feed_response), .valid(live_valid), .ready(host_ready),
        .addr(live_addr), .data(live_data)
    );
    // Count only guest writes accepted at the card, after the DDR
    // ring, snapshots and stream FIFO. Setup is over before app_run.
    assign app_delivered = app_run && published && !halted && live_valid && host_ready;
    assign app_delivered_swap = app_delivered && live_addr[23:22] == 0 &&
        (live_addr[13:10] == 0 || live_addr[10]) && live_addr[9:0] == 10'h128;
    fes_sst1_cartridge cartridge (
        .clk, .reset, .media_state, .write_enable, .write_addr, .write_data, .fetch, .index,
        .length, .invalid, .addr(host_addr), .data(host_data)
    );
    fes_sst1_sequencer player (
        .clk, .reset(reset || card_reset || halted), .length, .busy(status[9] || !drained), .failed,
        .fetch, .index, .host_valid, .host_ready, .done(complete)
    );

    logic card_arvalid, card_rready, scan_arvalid, scan_rready;
    logic [29:0] card_araddr, scan_araddr;
    logic [7:0] card_arlen;
    // Priority applies at AR only. Preserve an offered card address
    // across stalls. At most four card reads and one display burst can
    // be in flight, with responses in AR order on the shared AXI ID.
    logic card_stalled;
    logic [7:0] display_owner;
    logic [2:0] put, get;
    wire reading = scan_arvalid && !card_stalled;
    wire returning_scan = display_owner[get];
    always_ff @(posedge clk) begin
        if (reset) begin
            card_stalled <= 0;
            put <= 0;
            get <= 0;
        end else begin
            card_stalled <= !reading && card_arvalid && !arready;
            if (arvalid && arready) begin
                display_owner[put] <= reading;
                put <= put + 1'b1;
            end
            if (rready && rvalid && rlast) get <= get + 1'b1;
        end
    end
    // synthesis translate_off
    always_ff @(posedge clk) if (!reset) begin
        assert (put - get <= 3'd5);
        if (arvalid && arready) assert (put - get < 3'd5);
        if (rready) assert (put != get);
    end
    // synthesis translate_on
    assign scan_conflict = reading && card_arvalid;
    assign arvalid = reading ? scan_arvalid : card_arvalid;
    assign araddr = reading ? scan_araddr : card_araddr;
    assign arlen = reading ? 8'd7 : card_arlen;
    assign rready = put != get && (returning_scan ? scan_rready : card_rready);

    // VS rising is after the last visible row. Skip complete frames for
    // front writes. VS falling launches the next scanout only if released.
    logic paused, prev_vs;
    wire front_request;
    always_ff @(posedge clk) begin
        prev_vs <= vblank;
        if (reset || halted || !published) paused <= 0;
        else if (vblank && !prev_vs) paused <= front_request;
    end
    fes_sst1_de25 #(.WINDOW(WINDOW), .SEPARATE_TMU(1)) card (
        .tmu_valid, .tmu_write, .tmu_addr, .tmu_data, .tmu_be, .tmu_ready, .tmu_rvalid, .tmu_rdata,
        .card_events, .port_events,
        .command_reset, .setup_reset, .raster_reset, .sampler_reset,
        .clk, .reset(card_reset), .port_reset(reset), .front_request,
        .front_grant(!published || (paused && scan_idle)), .memory_ready(card_ready), .vblank,
        .host_valid(!halted && (published ? live_valid : host_valid)), .host_ready,
        .host_halves(2'b11), .host_addr(published ? live_addr : host_addr), .host_data(published ? live_data : host_data),
        .status, .fault, .mem_fault, .drained, .fault_addr,
        .awaddr, .awlen, .awvalid, .wvalid, .wlast, .bready, .wdata, .wstrb,
        .awready, .wready, .bvalid, .bresp,
        .araddr(card_araddr), .arlen(card_arlen), .arvalid(card_arvalid), .rready(card_rready),
        .arready(!reading && arready), .rvalid(put != get && !returning_scan && rvalid), .rlast, .rresp, .rdata
    );
    fes_sst1_scanout #(.WINDOW(WINDOW)) display (
        .clk, .reset, .enable(done && !paused), .front(status[10]), .failed,
        .pixel_clk, .pixel_reset_n, .pixel_hs, .pixel_vs, .vblank, .de, .rgb, .underflow,
        .idle(scan_idle), .fault(scan_fault),
        .arvalid(scan_arvalid), .araddr(scan_araddr), .arready(reading && arready),
        .rvalid(put != get && returning_scan && rvalid), .rlast, .rresp, .rready(scan_rready), .rdata,
        .line_we, .line_y, .line_beat, .line_data, .frame_done
    );
endmodule
