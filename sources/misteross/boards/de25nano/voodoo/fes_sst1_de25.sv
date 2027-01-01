// Single-clock, single-ID AXI4 manager for FPGA LPDDR4 B. The shell
// supplies the fixed AXI sidebands (32-byte beats, INCR, ID zero) and
// asserts memory_ready after calibration. Reset with the memory interface.
module fes_sst1_de25 #(
    parameter bit SEPARATE_TMU = 0,
    parameter logic [6:0] WINDOW = 0  // 8 MiB region in the 1 GiB bank
) (
    output wire tmu_valid, tmu_write,
    output wire [16:0] tmu_addr,
    output wire [255:0] tmu_data,
    output wire [31:0] tmu_be,
    input wire tmu_ready, tmu_rvalid,
    input wire [255:0] tmu_rdata,
    input wire command_reset, setup_reset, raster_reset, sampler_reset,
    input  logic clk, reset, port_reset, memory_ready, vblank,
    input logic front_grant,
    output logic front_request,
    input  logic host_valid,
    output logic host_ready,
    input  logic [23:0] host_addr,
    input  logic [1:0] host_halves,
    input  logic [31:0] host_data,
    output logic [31:0] status,
    output wire [15:0] card_events,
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
    logic gather, mem_valid, mem_read, mem_ready, read_ready, write_ready, mem_idle, mem_rvalid, mem_rdepth, input_ready;
    logic [22:5] mem_addr;
    logic [255:0] mem_data;
    logic [31:0] mem_be;
    logic [255:0] response_data;
    wire texture_ready;
    wire running = memory_ready && !reset && !mem_fault;
    assign host_ready = running && input_ready;
    fes_sst1 card (
        .card_events, .running,
        .clk, .reset(command_reset), .setup_reset, .raster_reset, .sampler_reset, .vblank, .front_request, .front_grant, .host_valid(host_valid && running), .host_ready(input_ready),
        .host_addr, .host_data, .host_halves, .status, .fault, .fault_addr, .gather, .mem_valid, .mem_read,
        .texture_ready, .tmu_rvalid, .tmu_rdata, .read_ready, .write_ready, .mem_idle, .mem_rvalid, .mem_rdepth, .mem_rdata(response_data), .mem_addr, .mem_data, .mem_be
    );

    // One ingress beat and one W beat per clock. Partition one MLAB
    // by plane so alternating RGB/Z writes can build independent runs.
    (* ramstyle = "MLAB, no_rw_check" *) logic [287:0] payload [32];
    logic [1:0] space, queued, collecting;
    logic [3:0] tail [2], head [2];
    logic [20:0] descriptor [2];
    logic sending_z;
    logic [2:0] left;
    logic [3:0] writes;
    logic aw_pending, w_pending, ar_pending;
    logic [2:0] outstanding;
    wire response_pending = outstanding != 0;
    assign arlen = 0;
    assign wlast = left == 0;
    assign {wstrb,wdata} = payload[{sending_z,head[sending_z]}];
    // Port reset cancels the shared bus immediately. The managed
    // renderer reset is registered and can also follow a soft drain.
    wire bus_reset = port_reset || reset;
    assign awvalid = aw_pending && !bus_reset;
    assign wvalid = w_pending && !bus_reset;
    assign bready = writes != 0 && !bus_reset;
    assign arvalid = ar_pending && !bus_reset;
    assign rready = response_pending && !bus_reset;

    // Four credits cover distinct Z beats or one sampler and up to three Z beats.
    // Keep AR registered and track destinations in ID 0 issue order.
    // Only RLAST frees a credit, even when draining a malformed burst.
    logic [3:0] depth_owner;
    logic [1:0] read_put, read_get;
    wire read_busy = ar_pending || response_pending;
    wire depth = !mem_addr[22] && mem_addr[21:5] >= 17'd38400;
    wire buffered = |collecting || |queued;
    wire select_z = queued[1] && (!queued[0] || !sending_z);
    wire [20:0] next_run = descriptor[select_z];
    wire launch = |queued && writes < 8 &&
                  (!aw_pending || awready) && (!w_pending || (wready && wlast));
    // A soft hold lowers memory_ready to block admission. Keep every accepted
    // AW/W/AR and its response live until the host can safely reset the card.
    wire texture = SEPARATE_TMU && mem_addr[22];
    assign texture_ready = SEPARATE_TMU ? memory_ready && !mem_fault && tmu_ready : read_ready;
    assign tmu_valid = mem_valid && texture && mem_ready;
    assign tmu_write = !mem_read;
    assign tmu_addr = mem_addr[21:5];
    assign tmu_data = mem_data;
    assign tmu_be = mem_be;
    logic tmu_pending, tmu_reading;
    always_ff @(posedge clk) begin
        if (bus_reset || tmu_ready) begin
            tmu_pending <= !bus_reset && tmu_valid;
            tmu_reading <= !bus_reset && tmu_valid && mem_read;
        end
    end
    assign drained = !tmu_pending && !buffered && writes == 0 && !ar_pending && !response_pending;
    // The card suppresses mem_valid during reset. Do not route reset
    // through the independent write-credit path to every plane enable.
    // Give the rasterizer independent write credit. A read decision
    // must not feed back through mem_ready into every plane register.
    assign write_ready = memory_ready && !mem_fault && (texture ? tmu_ready : space[depth]);
    assign read_ready = memory_ready && !mem_fault && !ar_pending && outstanding < 4;
    assign mem_ready = mem_read ? (texture ? texture_ready : read_ready) : write_ready;
    wire push = !texture && mem_valid && mem_ready && !mem_read;
    always_ff @(posedge clk)
        if (push) payload[{depth,tail[depth]}] <= {mem_be,mem_data};

    for (genvar n = 0; n < 2; n++) begin : plane
        (* ramstyle = "MLAB, no_rw_check" *) logic [20:0] bursts [16];
        logic [4:0] put, get, publish, issue;
        logic [22:5] first, previous;
        logic [2:0] length;
        wire [4:0] used = put - get;
        assign tail[n] = put[3:0];
        assign head[n] = get[3:0];
        assign queued[n] = publish != issue;
        assign descriptor[n] = bursts[issue[3:0]];
        // Reserve a complete aligned run when starting a new group.
        assign space[n] = used <= 8 || (used < 16 && collecting[n] && previous[7:5] != 7);
        wire add = push && depth == n;
        wire contiguous = collecting[n] && mem_addr[7:5] != 0 && mem_addr == previous + 1'b1;
        // Hold partial bursts across pipeline gaps, never across a
        // fence, soft hold or error. Publish before offering AW or W.
        wire close_run = collecting[n] && (add ? !contiguous :
                         (!gather || previous[7:5] == 7 || !space[n] || !memory_ready || mem_fault));
        always_ff @(posedge clk) begin
            if (bus_reset) begin
                put <= 0;
                get <= 0;
                publish <= 0;
                issue <= 0;
                collecting[n] <= 0;
            end else begin
                if (add) begin
                    put <= put + 1'b1;
                    previous <= mem_addr;
                    if (!contiguous) first <= mem_addr;
                    length <= contiguous ? length + 1'b1 : 0;
                    collecting[n] <= 1;
                end else if (close_run) collecting[n] <= 0;
                if (close_run) begin
                    bursts[publish[3:0]] <= {first,length};
                    publish <= publish + 1'b1;
                end
                if (launch && select_z == n) issue <= issue + 1'b1;
                if (wvalid && wready && sending_z == n) get <= get + 1'b1;
            end
        end
        // synthesis translate_off
        always_ff @(posedge clk) if (!bus_reset) begin
            assert (used <= 16 && (publish - issue) <= 5'd16);
            assert (!w_pending || sending_z != n || get != put);
        end
        // synthesis translate_on
    end
    wire retire = bvalid && bready;
    wire response = rvalid && rready;
    // Terminate the reset-qualified AXI response at this boundary. The
    // renderer receives data and valid together on the next clock.
    // AXI credits and drained still follow the last bus handshake.
    // Rendering stays busy until the requesting unit consumes the beat.
    always_ff @(posedge clk) begin
        response_data <= rdata;
        mem_rdepth <= depth_owner[read_get];
        mem_rvalid <= !bus_reset && response && rlast && rresp == 0 && !mem_fault;
    end
    wire accept_read = !texture && mem_valid && mem_ready && mem_read;
    assign port_events = {read_busy || tmu_reading, mem_valid && mem_ready && mem_read,
                          mem_valid && mem_ready && !mem_read, mem_valid && !mem_ready,
                          buffered || writes != 0, mem_valid && mem_ready && mem_read && mem_addr[22]};
    wire issue_read = arvalid && arready;
    wire finish_read = response && rlast;
    always_ff @(posedge clk) begin
        if (bus_reset) begin
            outstanding <= 0;
            read_put <= 0;
            read_get <= 0;
        end else begin
            if (accept_read) begin
                depth_owner[read_put] <= depth;
                read_put <= read_put + 1'b1;
            end
            if (finish_read) read_get <= read_get + 1'b1;
            if (issue_read != finish_read)
                outstanding <= issue_read ? outstanding + 1'b1 : outstanding - 1'b1;
        end
    end
    // Publish idle from next-cycle credit counts. A simultaneous new
    // write keeps the port busy even when the last B response retires.
    // The host can drain a failed port, but the renderer cannot advance
    // past it. Sample errors on the same edge as the final response.
    wire bad_response = (retire && bresp != 0) || (response && (!rlast || rresp != 0));
    wire writes_done = !push && !buffered && (writes == 0 || (writes == 1 && retire));
    wire reads_done = !accept_read && !ar_pending && (outstanding == 0 || (outstanding == 1 && finish_read));
    logic idle_ok;
    always_ff @(posedge clk) begin
        if (bus_reset) idle_ok <= 1;
        else idle_ok <= (!tmu_pending || tmu_ready) && !tmu_valid && writes_done && reads_done && !mem_fault && !bad_response;
    end
    assign mem_idle = memory_ready && idle_ok;
    // synthesis translate_off
    always_ff @(posedge clk) if (!bus_reset) begin
        assert (writes <= 8);
        assert (outstanding <= 4 && !(ar_pending && outstanding == 4));
        if (accept_read && !depth) for (int i=0; i<4; i++)
            if (i < outstanding) assert (depth_owner[read_get + i[1:0]]);
        if (!ar_pending) assert ((read_put - read_get) == outstanding[1:0]);
        assert (idle_ok == (drained && !mem_fault));
    end
    always_ff @(posedge clk) if (reset) assert (!mem_valid);
    // synthesis translate_on

    always_ff @(posedge clk) begin
        if (bus_reset) begin
            aw_pending <= 0;
            w_pending <= 0;
            writes <= 0;
            sending_z <= 0;
            ar_pending <= 0;
            mem_fault <= 0;
        end else begin
            // AW and W may complete in either order. One B credit per
            // burst, even when WLAST transfers before its address.
            if (launch) begin
                sending_z <= select_z;
                awaddr <= {WINDOW,next_run[20:3],5'b0};
                awlen <= {5'b0,next_run[2:0]};
                left <= next_run[2:0];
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
            end else if (issue_read) ar_pending <= 0;

            // Keep draining accepted transfers on fault. Never acknowledge
            // a failed read or release a swap past a failed write.
            if (bad_response)
                mem_fault <= 1;
        end
    end
endmodule
