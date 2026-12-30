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
    logic mem_valid, mem_read, mem_ready, mem_idle, mem_rvalid, input_ready;
    logic [22:5] mem_addr;
    logic [255:0] mem_data;
    logic [31:0] mem_be;
    wire running = memory_ready && !reset && !mem_fault;
    assign host_ready = running && input_ready;
    fes_sst1 card (
        .clk, .reset, .vblank, .front_request, .front_grant, .host_valid(host_valid && running), .host_ready(input_ready),
        .host_addr, .host_data, .status, .fault, .fault_addr, .mem_valid, .mem_read,
        .mem_ready, .mem_idle, .mem_rvalid, .mem_rdata(rdata), .mem_addr, .mem_data, .mem_be
    );

    // Each accepted write consumes a credit until its B response, including
    // writes still waiting at AW or W. Replace a beat only when both halves
    // have transferred. Neither channel waits for the other to assert VALID.
    logic [3:0] writes;
    logic aw_pending, w_pending, ar_pending, response_pending;
    assign awlen = 0;
    assign arlen = 0;
    assign wlast = 1;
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
    wire space = writes < 8 && (!aw_pending || awready) && (!w_pending || wready);
    // A soft hold lowers memory_ready to block admission. Keep every accepted
    // AW/W/AR and its response live until the host can safely reset the card.
    assign drained = writes == 0 && !ar_pending && !response_pending;
    assign mem_idle = memory_ready && !mem_fault && drained;
    assign mem_ready = running && !read_busy && (mem_read ? writes == 0 : space);
    wire push = mem_valid && mem_ready && !mem_read;
    wire retire = bvalid && bready;
    wire response = rvalid && rready;
    assign mem_rvalid = response && rlast && rresp == 0 && !mem_fault;
    wire accept_read = mem_valid && mem_ready && mem_read;
    always_ff @(posedge clk) begin
        if (bus_reset) read_busy <= 0;
        else if (accept_read) read_busy <= 1;
        else if (response && rlast) read_busy <= 0;
    end
    // synthesis translate_off
    always_ff @(posedge clk) if (!bus_reset)
        assert (read_busy == (ar_pending || response_pending));
    // synthesis translate_on

    always_ff @(posedge clk) begin
        if (bus_reset) begin
            aw_pending <= 0;
            w_pending <= 0;
            writes <= 0;
            ar_pending <= 0;
            response_pending <= 0;
            mem_fault <= 0;
        end else begin
            if (push) begin
                awaddr <= {WINDOW,mem_addr,5'b0};
                wdata <= mem_data;
                wstrb <= mem_be;
                aw_pending <= 1;
                w_pending <= 1;
            end else begin
                if (awready) aw_pending <= 0;
                if (wready) w_pending <= 0;
            end
            if (push != retire) writes <= push ? writes + 1'b1 : writes - 1'b1;

            if (accept_read) begin
                araddr <= {WINDOW,mem_addr,5'b0};
                ar_pending <= 1;
            end else if (arvalid && arready) begin
                ar_pending <= 0;
                response_pending <= 1;
            end else if (response && rlast) response_pending <= 0;

            // Keep draining accepted transfers on fault. Never acknowledge
            // a failed read or release a swap past a failed write.
            if ((retire && bresp != 0) || (response && (!rlast || rresp != 0)))
                mem_fault <= 1;
        end
    end
endmodule
