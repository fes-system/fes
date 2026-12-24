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
    output logic [3:0]  sq_tap_index,
    input  logic [31:0] sq_tap_data,
    input  logic        dma_valid, dma_burst, dma_line,
    output logic        mem_dma_line,
    input  logic [31:0] dma_addr, dma_wdata,
    input  logic [3:0]  dma_rmask, dma_wstrb,
    output logic        dma_ready, dma_rvalid,
    output logic        mem_valid, mem_lock, mem_sq, mem_read_line,
    output logic [31:0] mem_addr, mem_wdata,
    output logic [3:0]  mem_rmask, mem_wstrb,
`ifdef FES_DC_GAPC_DIAGNOSTIC
    output logic        trace_cpu_owner,
`endif
    input  logic        mem_ready, mem_post_ready, mem_rvalid, mem_r_last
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
    // The first shared edge reserves all eight words and commits PREF.
    // The source is frozen until retirement, including on watchdog reset.
    // Publish the lifetime of the packet at its two handshakes. The
    // CPU can interlock its next store without crossing the write counter.
    assign sq_tap_index = {line[5], written[2:0]};
    wire bus_reset = reset || (abort && !sq_posted);

    assign select_dma = dma_valid && !cpu_lock && !queue_active && (!cpu_valid || dma_burst || !last_dma);
`ifdef FES_DC_GAPC_DIAGNOSTIC
    assign trace_cpu_owner = mem_valid && !dma_owner;
`endif
    assign mem_valid = !bus_reset && (state == SEND || (posting && written != {1'b0, sent}));
    assign mem_lock = cpu_lock && !dma_owner && !posting;
    assign mem_sq = posting || (cpu_sq && !dma_owner);
    // Capture the line tag with the grant. Keep the CPU payload selected
    // between grants, even after DMA, so the bridge can sample it on the
    // same edge and use the registered tag on the following SEND cycle.
`ifdef FES_DC_WRAM_WRITE_GATHER
    logic granted_line;
    always_ff @(posedge clk)
        if (state == IDLE)
            granted_line <= cpu_read_line;
    assign mem_read_line = granted_line && !dma_owner && state == SEND;
`else
    assign mem_read_line = cpu_read_line && !dma_owner && !posting;
`endif
    assign mem_dma_line = dma_owner && state == SEND && dma_line;
    assign mem_addr = posting ? {3'b0, line, sent, 2'b00} : dma_owner ? dma_addr : cpu_addr;
    assign mem_rmask = posting ? 4'b0 : dma_owner ? dma_rmask : cpu_rmask;
    assign mem_wstrb = posting ? 4'hf : dma_owner ? dma_wstrb : cpu_wstrb;
    assign mem_wdata = posting ? words[sent] : dma_owner ? dma_wdata : cpu_wdata;
    // A grant can never acknowledge both a new CPU request and a
    // previously posted beat. POST acknowledges PREF on reservation.
    // The following seven taps and the outbound drain are autonomous.
    assign cpu_ready = !reset && !abort &&
                       ((posting && !sq_posted) || (state == SEND && !dma_owner && mem_ready));
    assign dma_ready = mem_valid && mem_ready && dma_owner;
    assign cpu_rvalid = state == REPLY && mem_rvalid && !dma_owner;
    assign dma_rvalid = state == REPLY && mem_rvalid && dma_owner;

    // Only POST reads line. Sample on every idle edge so the grant
    // decision stays out of the enable path, then hold through the last beat.
    always_ff @(posedge clk)
        if (POST_TA_SQ && state == IDLE)
            line <= cpu_addr[28:5];

    wire commit_packet = posting && cpu_valid && cpu_ready;
    wire push = commit_packet || (sq_posted && !written[3]);
    always_ff @(posedge clk)
        if (push)
            words[written[2:0]] <= sq_tap_data;

`ifdef VERILATOR
    assert property (@(posedge clk) !reset |-> sq_posted == (posting && written != 0));
    assert property (@(posedge clk) commit_packet |-> ta_sq && cpu_wstrb == 4'hf &&
        cpu_addr == {3'b0, line, 5'b0} && sq_tap_data == cpu_wdata);
    assert property (@(posedge clk) sq_posted |-> !cpu_ready && !cpu_valid);
    assert property (@(posedge clk) !reset && posting |-> !dma_owner);
    assert property (@(posedge clk) cpu_ready == (posting ? !bus_reset && !sq_posted :
                     mem_valid && mem_post_ready && !dma_owner));
    assert property (@(posedge clk) posting && !reset |-> written <= 8 && written >= {1'b0, sent});
    assert property (@(posedge clk) push && mem_valid |-> written[2:0] != sent);
`endif

    always_ff @(posedge clk) begin
        if (bus_reset) begin
            state <= IDLE;
            dma_owner <= 0;
            last_dma <= 1;
            queue_active <= 0;
            sq_posted <= 0;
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
                if (commit_packet)
                    sq_posted <= 1;
                if (push)
                    written <= written + 1'b1;
                if (mem_valid && mem_post_ready) begin
                    sent <= sent + 1'b1;
                    if (&sent) begin
                        sq_posted <= 0;
                        last_dma <= 0;
                        state <= IDLE;
                    end
                end
            end
            SEND: if (mem_ready) begin
                last_dma <= dma_owner;
`ifdef FES_DC_WRAM_WRITE_GATHER
                if (mem_wstrb != 0)
                    dma_owner <= 0;
`endif
                streaming <= mem_read_line || mem_dma_line;
                if (mem_sq)
                    queue_active <= mem_addr[4:2] != 3'd7;
                state <= mem_wstrb == 0 ? REPLY : IDLE;
            end
            REPLY: if (mem_rvalid && (!streaming || mem_r_last)) begin
`ifdef FES_DC_WRAM_WRITE_GATHER
                dma_owner <= 0;
`endif
                state <= IDLE;
            end
            default: state <= IDLE;
        endcase
    end
endmodule
