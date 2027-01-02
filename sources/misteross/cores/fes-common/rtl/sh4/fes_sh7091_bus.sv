// One external transaction at a time. A stalled request and its eventual
// read response retain their owner, including across a CPU TAS sequence.
module fes_sh7091_bus #(
    parameter bit POST_TA_SQ = 0
) (
    input  logic        clk, reset, abort,
    input  logic        cpu_valid, cpu_lock, cpu_sq, cpu_read_line, cpu_line_store,
    input  logic [31:0] cpu_addr, cpu_wdata,
    input  logic [3:0]  cpu_rmask, cpu_wstrb,
    output logic        cpu_ready, cpu_dcache_ready, cpu_store_ready, cpu_rvalid, sq_posted,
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
    // The bridge reservation window depends only on the bus phase.
    // The CPU separately supplies an unlocked request for a line.
    input  logic        mem_allow_read, cpu_line_intent, cpu_nonlocal_valid,
    output logic        mem_early, mem_held_line,
    input  logic        mem_ready, mem_post_ready, mem_send_ready, mem_rvalid, mem_r_last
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
    // Word zero comes directly from the CPU on the arbitration edge.
    // Present its bank early so the registered tap reads lane one then.
    // The low three bits wrap to zero before a packet can retire. Clear
    // them on reset as well so the tap never needs a state decode.
    assign sq_tap_index = {posting ? line[5] : cpu_addr[5],
                           POST_TA_SQ ? written[2:0] : 3'b000};
    wire bus_reset = reset || (abort && !sq_posted);

    // A burst has priority regardless of CPU register selection.
    // Use this fact directly on the same-edge line reservation so
    // peripheral address decoding cannot reach the line mux.
    wire dma_eligible = dma_valid && !cpu_lock && !queue_active;
    (* keep = "true" *) wire burst_priority = dma_eligible && dma_burst;
    wire line_grant = !bus_reset && state==IDLE && burst_priority && dma_line;
    wire routed_dma = dma_owner || line_grant;
    assign select_dma = burst_priority || (dma_eligible && (!cpu_valid || !last_dma));
`ifdef VERILATOR
    always_ff @(posedge clk) if (!reset) begin
        assert(select_dma == (dma_valid && !cpu_lock && !queue_active &&
                              (!cpu_valid || dma_burst || !last_dma)));
        assert(line_grant == (!bus_reset && state==IDLE && select_dma && dma_line && dma_burst));
    end
`endif
`ifdef FES_DC_GAPC_DIAGNOSTIC
    assign trace_cpu_owner = mem_valid && !routed_dma;
`endif
    // Present uncontended CPU lines immediately. Writes keep their
    // ordinary SEND grant through the checked response. Early reads
    // reserve the captured payload through the final reply beat.
    // The CPU captures a line width before the grant. A packed SQ
    // write is a line, and only an unpacked SQ asserts cpu_sq.
    (* keep = "true" *) wire idle_line_slot = mem_allow_read && !bus_reset &&
        state == IDLE && !dma_owner && !dma_valid && !queue_active;
    assign mem_early = cpu_line_intent && idle_line_slot;
`ifdef VERILATOR
    always @(posedge clk) if (!bus_reset && mem_allow_read && cpu_line_intent)
        assert (cpu_valid && !cpu_lock && cpu_read_line);
`endif
    // POST produces one word on every edge until full. It never
    // consumes more than one, so a committed packet cannot go empty.
    assign mem_valid = !bus_reset && (mem_early || line_grant || state == SEND || sq_posted);
    assign mem_lock = cpu_lock && !routed_dma && !posting;
    assign mem_sq = posting || (cpu_sq && !routed_dma);
    // Capture the line tag with the grant. Keep the CPU payload selected
    // between grants, even after DMA, so the bridge can sample it on the
    // same edge and use the registered tag on the following SEND cycle.
`ifdef FES_DC_WRAM_WRITE_GATHER
    logic granted_line;
    always_ff @(posedge clk)
        if (state == IDLE)
            granted_line <= cpu_read_line;
    wire held_line = granted_line && !dma_owner && state == SEND;
    assign mem_read_line = mem_early || held_line;
    assign mem_held_line = !bus_reset && held_line;
`ifdef VERILATOR
    always @(posedge clk) if (!reset)
        assert (mem_held_line == (!mem_early && mem_valid && mem_read_line));
`endif
`else
    assign mem_held_line = 1'b0;
    assign mem_read_line = cpu_read_line && !routed_dma && !posting;
`endif
    assign mem_dma_line = line_grant || (dma_owner && state == SEND && dma_line);
    assign mem_addr = posting ? {3'b0, line, sent, 2'b00} : routed_dma ? dma_addr : cpu_addr;
    assign mem_rmask = posting ? 4'b0 : routed_dma ? dma_rmask : cpu_rmask;
    assign mem_wstrb = posting ? 4'hf : routed_dma ? dma_wstrb : cpu_wstrb;
    assign mem_wdata = posting ? words[sent] : routed_dma ? dma_wdata : cpu_wdata;
    // A grant can never acknowledge both a new CPU request and a
    // previously posted beat. POST acknowledges PREF on reservation.
    // The following seven taps and the outbound drain are autonomous.
    // The TA windows are outside the on-chip register page. Resolve
    // arbitration for this CPU offer without the peripheral decoders.
    wire packet_grant = !dma_valid || cpu_lock || queue_active || (last_dma && !dma_burst);
    // A packet can be offered during board reset. Isolate that
    // combinational decision from both the reset-qualified push and
    // the CPU acknowledgment. Abort still lets an older packet drain.
    (* keep = "true" *) wire packet_slot = state == IDLE && packet_grant && ta_sq;
    wire packet_selected = packet_slot && cpu_nonlocal_valid;
    wire commit_packet = packet_selected && !bus_reset;
`ifdef VERILATOR
    always @(posedge clk) begin
        if (!bus_reset && ta_sq) assert (cpu_nonlocal_valid == cpu_valid);
        assert (commit_packet == (state == IDLE && cpu_valid && !select_dma &&
                                  ta_sq && !bus_reset));
    end
`endif
    // Early reads bypass SEND. Use the held request to qualify the
    // grant here, without feeding an early request back through the
    // bridge and into the CPU. The bus FSM keeps the complete grant.
    // Resolve arbitration and reset in parallel with the processor offer.
    // The packet arm may acknowledge only an actual nonlocal request.
    (* keep = "true" *) wire packet_ready = packet_slot && !reset && !abort;
    assign cpu_ready = cpu_dcache_ready || (packet_ready && cpu_nonlocal_valid);
    // The D-cache cannot own a posted TA packet. Route the read
    // reservation and the SEND handshake to it without waiting for
    // arbitration of a new packet. The shared bus keeps the full grant.
    assign cpu_dcache_ready = !reset && !abort &&
        ((mem_early && !cpu_line_store) || (state == SEND && !dma_owner && mem_send_ready));
`ifdef VERILATOR
    always @(posedge clk) if (!bus_reset && state==SEND && !dma_owner)
        assert (mem_ready==mem_send_ready);
`endif
    // Only accepted writes use this grant, including posted queue words.
    assign cpu_store_ready = (packet_ready && cpu_nonlocal_valid) ||
        (!reset && !abort && state == SEND && !dma_owner && mem_post_ready);
`ifdef VERILATOR
    always @(posedge clk) begin
        assert (packet_grant == (!burst_priority && (!dma_eligible || last_dma)));
        if (!cpu_sq) assert (cpu_dcache_ready == cpu_ready);
        assert (cpu_ready == (!reset && !abort &&
            ((mem_early && !cpu_line_store) || commit_packet || (state == SEND && !dma_owner && mem_send_ready))));
        assert (cpu_store_ready == (!reset && !abort &&
            (commit_packet || (state == SEND && !dma_owner && mem_post_ready))));
    end
`endif
    assign dma_ready = mem_valid && mem_ready && routed_dma;
    assign cpu_rvalid = state == REPLY && mem_rvalid && !dma_owner;
    assign dma_rvalid = state == REPLY && mem_rvalid && dma_owner;

    // Only POST reads line. Sample on every idle edge so the grant
    // decision stays out of the enable path, then hold through the last beat.
    always_ff @(posedge clk)
        if (POST_TA_SQ && state == IDLE)
            line <= cpu_addr[28:5];

`ifdef VERILATOR
    assert property (@(posedge clk) commit_packet |-> !line_grant && !mem_early && !select_dma);
`endif
    wire push = commit_packet || (sq_posted && !written[3]);
    always_ff @(posedge clk)
        if (push)
            words[sq_tap_index[2:0]] <= sq_tap_data;

`ifdef VERILATOR
    assert property (@(posedge clk) !reset |-> sq_posted == (posting && written != 0));
    assert property (@(posedge clk) disable iff (bus_reset)
        cpu_valid && cpu_read_line |-> !cpu_sq && cpu_wstrb == {4{cpu_line_store}});
    assert property (@(posedge clk) mem_early |-> cpu_valid && cpu_addr[28:26] == 3'b011 &&
        !select_dma && mem_valid &&
        mem_ready==(cpu_wstrb==0) && cpu_ready==mem_ready &&
        mem_read_line && !mem_dma_line && mem_addr==cpu_addr);
    assert property (@(posedge clk) commit_packet |-> ta_sq && cpu_wstrb == 4'hf &&
        cpu_addr[31:29] == 0 && cpu_addr[4:0] == 0 &&
        sq_tap_index == {cpu_addr[5], 3'b0} && sq_tap_data == cpu_wdata);
    assert property (@(posedge clk) commit_packet |=>
        posting && sq_posted && written == 1 && sent == 0 && line == $past(cpu_addr[28:5]));
    assert property (@(posedge clk) !reset |-> posting == sq_posted);
    assert property (@(posedge clk) !reset && !posting |-> written[2:0] == 0);
    assert property (@(posedge clk) sq_posted |-> !cpu_ready && !cpu_valid);
    assert property (@(posedge clk) !reset && posting |-> !dma_owner);
    assert property (@(posedge clk) cpu_ready == (commit_packet || (mem_valid && mem_ready && !routed_dma && !posting)));
    assert property (@(posedge clk) line_grant |-> !mem_early && !cpu_ready && !mem_sq &&
        !mem_lock && !mem_read_line && mem_valid && mem_dma_line && mem_addr==dma_addr &&
        mem_addr[28:26]==3'b011 && mem_addr[4:0]==0 && !cpu_lock && mem_wstrb==0);
    assert property (@(posedge clk) disable iff(bus_reset)
        line_grant && !mem_ready |=> dma_owner && state==SEND && mem_dma_line &&
        mem_valid && $stable({mem_addr,mem_rmask,mem_wstrb}));
    assert property (@(posedge clk) disable iff(bus_reset)
        line_grant && mem_ready |=> dma_owner && state==REPLY && streaming && !cpu_ready);
    assert property (@(posedge clk) mem_valid && |mem_wstrb && !posting
                     |-> mem_ready == mem_post_ready);
    assert property (@(posedge clk) cpu_valid && |cpu_wstrb && !dma_owner
                     |-> cpu_ready == cpu_store_ready);
    assert property (@(posedge clk) posting && !reset |-> written <= 8 && written >= {1'b0, sent});
    assert property (@(posedge clk) !reset |-> sq_posted == (posting && written != {1'b0, sent}));
    assert property (@(posedge clk) push && mem_valid |-> written[2:0] != sent);
`endif

    always_ff @(posedge clk) begin
        if (bus_reset) begin
            state <= IDLE;
            dma_owner <= 0;
            last_dma <= 1;
            queue_active <= 0;
            sq_posted <= 0;
            written <= 0;
        end else case (state)
            IDLE: if (commit_packet) begin
                dma_owner <= 0;
                written <= 1;
                sq_posted <= 1;
                sent <= 0;
                state <= POST;
            end else if (cpu_valid || select_dma) begin
                dma_owner <= select_dma;
                if (line_grant && mem_ready) begin
                    streaming <= 1;
                    last_dma <= 1;
                    state <= REPLY;
                end else if (mem_early && !cpu_line_store) begin
                    streaming <= 1;
                    last_dma <= 0;
                    state <= REPLY;
                end else
                    state <= SEND;
            end
            POST: begin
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
