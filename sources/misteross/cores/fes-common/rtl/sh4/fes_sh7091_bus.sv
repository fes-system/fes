// One external transaction at a time. A stalled request and its eventual
// read response retain their owner, including across a CPU TAS sequence.
module fes_sh7091_bus #(
    parameter bit POST_TA_SQ = 0
) (
    input  logic        clk, reset, abort,
    input  logic        cpu_valid, cpu_lock, cpu_sq, cpu_read_line,
    input  logic [31:0] cpu_addr, cpu_wdata,
    input  logic [3:0]  cpu_rmask, cpu_wstrb,
    output logic        cpu_ready, cpu_rvalid, sq_posted,
    input  logic        dma_valid, dma_burst,
    input  logic [31:0] dma_addr, dma_wdata,
    input  logic [3:0]  dma_rmask, dma_wstrb,
    output logic        dma_ready, dma_rvalid,
    output logic        mem_valid, mem_lock, mem_sq, mem_read_line,
    output logic [31:0] mem_addr, mem_wdata,
    output logic [3:0]  mem_rmask, mem_wstrb,
`ifdef FES_DC_GAPC_DIAGNOSTIC
    output logic        trace_cpu_owner,
`endif
    input  logic        mem_ready, mem_rvalid, mem_r_last
);
    typedef enum logic [1:0] {IDLE, SEND, REPLY, POST} state_t;
    state_t state;
    logic dma_owner, last_dma, select_dma, queue_active, streaming;

    // One SQ line owns the bus from the initial CPU grant to the last
    // downstream acknowledgement. Start sending as soon as word zero is
    // buffered. A stalled beat never shares its slot with the producer.
    (* ramstyle = "MLAB, no_rw_check" *) logic [31:0] words [0:7];
    logic [28:5] line;
    logic [3:0] written;
    logic [2:0] sent;
    wire posting = POST_TA_SQ && state == POST;
    wire ta_sq = POST_TA_SQ && cpu_sq &&
                 (cpu_addr[28:23] == 6'h20 || cpu_addr[28:23] == 6'h24);
    assign sq_posted = posting && written[3];
    // The eighth CPU handshake commits the packet. A CPU-only reset
    // discards partial input, but must let a committed packet drain.
    wire bus_reset = reset || (abort && !sq_posted);

    assign select_dma = dma_valid && !cpu_lock && !queue_active && (!cpu_valid || dma_burst || !last_dma);
`ifdef FES_DC_GAPC_DIAGNOSTIC
    assign trace_cpu_owner = mem_valid && !dma_owner;
`endif
    assign mem_valid = !bus_reset && (state == SEND || (posting && written != {1'b0, sent}));
    assign mem_lock = cpu_lock && !dma_owner && !posting;
    assign mem_sq = posting || (cpu_sq && !dma_owner);
    assign mem_read_line = cpu_read_line && !dma_owner && !posting;
    assign mem_addr = posting ? {3'b0, line, sent, 2'b00} : dma_owner ? dma_addr : cpu_addr;
    assign mem_rmask = posting ? 4'b0 : dma_owner ? dma_rmask : cpu_rmask;
    assign mem_wstrb = posting ? 4'hf : dma_owner ? dma_wstrb : cpu_wstrb;
    assign mem_wdata = posting ? words[sent] : dma_owner ? dma_wdata : cpu_wdata;
    assign cpu_ready = posting ? !bus_reset && !written[3] :
                       mem_valid && mem_ready && !dma_owner;
    assign dma_ready = mem_valid && mem_ready && dma_owner;
    assign cpu_rvalid = state == REPLY && mem_rvalid && !dma_owner;
    assign dma_rvalid = state == REPLY && mem_rvalid && dma_owner;

    // Only POST reads line. Sample on every idle edge so the grant
    // decision stays out of the enable path, then hold through the last beat.
    always_ff @(posedge clk)
        if (POST_TA_SQ && state == IDLE)
            line <= cpu_addr[28:5];

    wire push = posting && cpu_valid && cpu_ready;
    always_ff @(posedge clk)
        if (push)
            words[written[2:0]] <= cpu_wdata;

`ifdef VERILATOR
    assert property (@(posedge clk) push |-> ta_sq && cpu_wstrb == 4'hf &&
        cpu_addr == {3'b0, line, written[2:0], 2'b00});
    assert property (@(posedge clk) push && mem_valid |-> written[2:0] != sent);
`endif

    always_ff @(posedge clk) begin
        if (bus_reset) begin
            state <= IDLE;
            dma_owner <= 0;
            last_dma <= 1;
            queue_active <= 0;
        end else case (state)
            IDLE: if (cpu_valid || select_dma) begin
                dma_owner <= select_dma;
                if (!select_dma && ta_sq) begin
                    written <= 0;
                    sent <= 0;
                    state <= POST;
                end else
                    state <= SEND;
            end
            POST: begin
                if (push)
                    written <= written + 1'b1;
                if (mem_valid && mem_ready) begin
                    sent <= sent + 1'b1;
                    if (&sent) begin
                        last_dma <= 0;
                        state <= IDLE;
                    end
                end
            end
            SEND: if (mem_ready) begin
                last_dma <= dma_owner;
                streaming <= mem_read_line;
                if (mem_sq)
                    queue_active <= mem_addr[4:2] != 3'd7;
                state <= mem_wstrb == 0 ? REPLY : IDLE;
            end
            REPLY: if (mem_rvalid && (!streaming || mem_r_last))
                state <= IDLE;
            default: state <= IDLE;
        endcase
    end
endmodule
