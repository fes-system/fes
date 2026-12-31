// Single-clock, single-ID AXI4 manager for FPGA LPDDR4 B. The shell
// supplies the fixed AXI sidebands (32-byte beats, INCR, ID zero) and
// asserts memory_ready after calibration. Reset with the memory interface.
module fes_sst1_de25 #(
    parameter logic [6:0] WINDOW = 0  // 8 MiB region in the 1 GiB bank
) (
    input  logic clk, reset, port_reset, memory_ready, vblank,
    input logic front_grant,
    output logic front_request,
    input  logic host_valid,
    output logic host_ready,
    input  logic [23:0] host_addr,
    input  logic [31:0] host_data,
    output logic [31:0] status,
    output wire [14:0] card_events,
    output wire [5:0] port_events,
    output logic fault, mem_fault, drained,
    output logic [23:0] fault_addr,
    output logic [29:0] awaddr, araddr,
    output logic [7:0] awlen, arlen,
    output logic awvalid, wvalid, wlast, arvalid, rready, bready,
    output logic [255:0] wdata,
    output logic [31:0] wstrb,
    input  logic awready, wready, arready, rvalid, rlast, bvalid,
    input  logic [1:0] bresp, rresp,
    input  logic [255:0] rdata
);
    logic mem_valid, mem_read, mem_ready, read_ready, write_ready, mem_idle, mem_rvalid, input_ready;
    logic [22:5] mem_addr;
    logic [255:0] mem_data;
    logic [31:0] mem_be;
    logic [255:0] response_data;
    wire running = memory_ready && !reset && !mem_fault;
    assign host_ready = running && input_ready;
    fes_sst1 card (
        .card_events,
        .clk, .reset, .vblank, .front_request, .front_grant, .host_valid(host_valid && running), .host_ready(input_ready),
        .host_addr, .host_data, .status, .fault, .fault_addr, .mem_valid, .mem_read,
        .read_ready, .write_ready, .mem_idle, .mem_rvalid, .mem_rdata(response_data), .mem_addr, .mem_data, .mem_be
    );

    // Collect consecutive beats in a 16-entry ring. Close on an input
    // gap, discontinuity or aligned 256-byte boundary. A run is complete
    // before AW or W is offered, so soft hold never needs another pixel.
    (* ramstyle = "MLAB, no_rw_check" *) logic [287:0] payload [16];
    (* ramstyle = "MLAB, no_rw_check" *) logic [20:0] bursts [16];
    logic [4:0] put, get, publish, issue;
    logic collecting;
    logic [22:5] first, previous;
    logic [2:0] length, left;
    logic [3:0] writes;
    logic aw_pending, w_pending, ar_pending, response_pending;
    assign arlen = 0;
    assign wlast = left == 0;
    assign {wstrb,wdata} = payload[get[3:0]];
    // Port reset cancels the shared bus immediately. The managed
    // renderer reset is registered and can also follow a soft drain.
    wire bus_reset = port_reset || reset;
    assign awvalid = aw_pending && !bus_reset;
    assign wvalid = w_pending && !bus_reset;
    assign bready = writes != 0 && !bus_reset;
    assign arvalid = ar_pending && !bus_reset;
    assign rready = response_pending && !bus_reset;

    // Reserve the read slot at admission, independently of the AXI
    // address/response phase. Keep RREADY and the drain check off the
    // raster advance path. A malformed burst still owns the slot to RLAST.
    logic read_busy;
    // Reserve room for a full aligned group before starting the next
    // one. Otherwise every W stall in a full ring fragments the stream.
    wire [4:0] used = put - get;
    wire space = used <= 8 || (used < 16 && collecting && previous[7:5] != 7);
    wire buffered = collecting || publish != issue;
    wire launch = publish != issue && writes < 8 &&
                  (!aw_pending || awready) && (!w_pending || (wready && wlast));
    // A soft hold lowers memory_ready to block admission. Keep every accepted
    // AW/W/AR and its response live until the host can safely reset the card.
    assign drained = !buffered && writes == 0 && !ar_pending && !response_pending;
    // The card suppresses mem_valid during reset. Do not route reset
    // through the independent write-credit path to every plane enable.
    // Give the rasterizer independent write credit. A read decision
    // must not feed back through mem_ready into every plane register.
    assign write_ready = memory_ready && !mem_fault && !read_busy && space;
    assign read_ready = memory_ready && !mem_fault && !read_busy && !buffered && writes == 0;
    assign mem_ready = mem_read ? read_ready : write_ready;
    wire push = mem_valid && mem_ready && !mem_read;
    wire extend_run = push && collecting && mem_addr[7:5] != 0 &&
                      mem_addr == previous + 1'b1;
    wire retire = bvalid && bready;
    wire response = rvalid && rready;
    // Terminate the reset-qualified AXI response at this boundary. The
    // renderer receives data and valid together on the next clock.
    // AXI credits and drained still follow the last bus handshake.
    // Rendering stays busy until the requesting unit consumes the beat.
    always_ff @(posedge clk) begin
        response_data <= rdata;
        mem_rvalid <= !bus_reset && response && rlast && rresp == 0 && !mem_fault;
    end
    wire accept_read = mem_valid && mem_ready && mem_read;
    assign port_events = {read_busy, accept_read, push, mem_valid && !mem_ready,
                          buffered || writes != 0, accept_read && mem_addr[22]};
    always_ff @(posedge clk) begin
        if (bus_reset) read_busy <= 0;
        else if (accept_read) read_busy <= 1;
        else if (response && rlast) read_busy <= 0;
    end
    // Publish idle from next-cycle credit counts. A simultaneous new
    // write keeps the port busy even when the last B response retires.
    // The host can drain a failed port, but the renderer cannot advance
    // past it. Sample errors on the same edge as the final response.
    wire bad_response = (retire && bresp != 0) || (response && (!rlast || rresp != 0));
    wire writes_done = !push && !buffered && (writes == 0 || (writes == 1 && retire));
    wire reads_done = !accept_read && (!read_busy || (response && rlast));
    logic idle_ok;
    always_ff @(posedge clk) begin
        if (bus_reset) idle_ok <= 1;
        else idle_ok <= writes_done && reads_done && !mem_fault && !bad_response;
    end
    assign mem_idle = memory_ready && idle_ok;
    // synthesis translate_off
    always_ff @(posedge clk) if (!bus_reset) begin
        assert (writes <= 8 && (publish - issue) <= 5'd16);
        assert (!w_pending || get != put);
        assert (read_busy == (ar_pending || response_pending));
        assert (idle_ok == (drained && !mem_fault));
    end
    always_ff @(posedge clk) if (reset) assert (!mem_valid);
    // synthesis translate_on

    always_ff @(posedge clk) begin
        if (bus_reset) begin
            aw_pending <= 0;
            w_pending <= 0;
            writes <= 0;
            put <= 0;
            get <= 0;
            publish <= 0;
            issue <= 0;
            collecting <= 0;
            ar_pending <= 0;
            response_pending <= 0;
            mem_fault <= 0;
        end else begin
            // The ring cannot fill with an unterminated run. A full
            // queue suppresses push, which publishes the final run.
            collecting <= push;
            if (push) begin
                payload[put[3:0]] <= {mem_be,mem_data};
                put <= put + 1'b1;
                previous <= mem_addr;
                if (!extend_run) first <= mem_addr;
                length <= extend_run ? length + 1'b1 : 0;
            end
            if (collecting && !extend_run) begin
                bursts[publish[3:0]] <= {first,length};
                publish <= publish + 1'b1;
            end

            // AW and W may complete in either order. One B credit per
            // burst, even when WLAST transfers before its address.
            if (w_pending && wready) get <= get + 1'b1;
            if (launch) begin
                issue <= issue + 1'b1;
                awaddr <= {WINDOW,bursts[issue[3:0]][20:3],5'b0};
                awlen <= {5'b0,bursts[issue[3:0]][2:0]};
                left <= bursts[issue[3:0]][2:0];
                aw_pending <= 1;
                w_pending <= 1;
            end else begin
                if (awready) aw_pending <= 0;
                if (w_pending && wready) begin
                    if (wlast) w_pending <= 0;
                    else left <= left - 1'b1;
                end
            end
            if (launch != retire) writes <= launch ? writes + 1'b1 : writes - 1'b1;

            if (accept_read) begin
                araddr <= {WINDOW,mem_addr,5'b0};
                ar_pending <= 1;
            end else if (arvalid && arready) begin
                ar_pending <= 0;
                response_pending <= 1;
            end else if (response && rlast) response_pending <= 0;

            // Keep draining accepted transfers on fault. Never acknowledge
            // a failed read or release a swap past a failed write.
            if (bad_response)
                mem_fault <= 1;
        end
    end
endmodule
