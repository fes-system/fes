// Private exact-phase experiment. Assumes the c0dbe24e6 related 2:1 PLL
// contract and its SH7091 bus_edge marker. These are timed related paths,
// not asynchronous synchronizer or multibit-bundle crossings.
module fes_dreamcast_gap_bridge (
    input  logic holly_clk, holly_reset, holly_abort, clear_status,
    input  logic [31:0] holly_tick,
    input  logic accepted_start, raster_begin, raster_end, writer_done,
    input  logic cpu_clk, cpu_reset, cpu_bus_edge,
    input  logic [2:0] raw_bucket,
    output logic gap_begin, gap_end, gap_cancel, gap_writer_rejected,
    output logic [2:0] bucket,
    // These are in the Holly domain, never a CPU bundle.
    // Marker pairing is not a guarantee of CPU record publication.
    output logic pair_valid,
    output logic [31:0] pair_done_request, pair_next_request, pair_ticks,
    output logic [3:0] reject_status
);
    // Each accepted kick updates pending as in c0dbe24e6 ta_pending_request.
    // The raster takes the previous pending value on its begin edge, even
    // when a new kick arrives on that edge. The writer retires the previous
    // END token even when a new raster ends on the same writer-DONE edge.
    logic [31:0] latest, active_request, retired_request;
    logic pending, active, retired;
    logic open;
    logic [31:0] open_tick, open_request;
    logic begin_q, end_q, cancel_q, writer_rejected_q;
    wire wrong_tag = (raster_begin && (!pending || (active && !raster_end))) ||
                     (raster_end && (!active || (retired && !writer_done))) ||
                     (writer_done && !retired);
    wire younger = writer_done && (accepted_start || pending || active ||
                                    retired_request!=latest);
    wire overlap = writer_done && open;
    wire invalid_marker = holly_abort || wrong_tag || overlap || younger;
    always_ff @(posedge holly_clk) begin
        {begin_q,end_q,cancel_q,pair_valid} <= '0;
        // A rejected DONE is distinct from canceling an already-open gap.
        // On overlap the two can describe different writer candidates.
        writer_rejected_q <= writer_done && invalid_marker;
        if (clear_status) reject_status <= '0;
        if (accepted_start) latest <= latest+1'b1;
        if (holly_abort || wrong_tag) begin
            {pending,active,retired,open} <= '0;
            cancel_q <= 1;
            if (wrong_tag) reject_status[1] <= 1;
            if (holly_abort) reject_status[3] <= 1;
        end else begin
            if (accepted_start || raster_begin) pending <= accepted_start;
            if (raster_begin) active_request <= latest;
            if (raster_begin || raster_end) active <= raster_begin;
            if (raster_end) retired_request <= active_request;
            if (raster_end || writer_done) retired <= raster_end;

            if (overlap || younger) begin
                open <= 0;
                cancel_q <= 1;
                if (younger) reject_status[0] <= 1;
                if (overlap) reject_status[2] <= 1;
            end else if (writer_done) begin
                open <= 1;
                open_tick <= holly_tick;
                open_request <= retired_request;
                begin_q <= 1;
            end else if (accepted_start && open) begin
                // No other START was accepted while this gap was open.
                open <= 0;
                end_q <= 1;
                pair_valid <= 1;
                pair_ticks <= holly_tick-open_tick;
                pair_done_request <= open_request;
                pair_next_request <= latest+1'b1;
            end
        end
        if (holly_reset) begin
            {pending,active,retired,open} <= '0;
            {latest,active_request,retired_request,open_tick,open_request} <= '0;
            {begin_q,end_q,cancel_q,pair_valid,writer_rejected_q} <= '0;
            {pair_done_request,pair_next_request,pair_ticks,reject_status} <= '0;
        end
    end

    // A Holly event registered on shared edge H is consumed by the histogram
    // at H+1. Its classification at H must therefore have two CPU stages.
    logic [2:0] previous_bucket;
    always_ff @(posedge cpu_clk) begin
        previous_bucket <= cpu_reset ? '0 : raw_bucket;
        bucket <= cpu_reset ? '0 : previous_bucket;
    end
    assign gap_begin = cpu_bus_edge && begin_q;
    assign gap_end = cpu_bus_edge && end_q;
    assign gap_cancel = cpu_bus_edge && cancel_q;
    assign gap_writer_rejected = cpu_bus_edge && writer_rejected_q;
`ifdef VERILATOR
    assert property (@(posedge cpu_clk) disable iff (cpu_reset)
        $onehot0({gap_begin,gap_end,gap_cancel}));
    assert property (@(posedge cpu_clk) disable iff (cpu_reset)
        gap_writer_rejected |-> gap_cancel);
    assert property (@(posedge holly_clk) disable iff (holly_reset)
        pair_valid |-> pair_next_request==pair_done_request+1'b1 && pair_ticks!=0);
`endif
endmodule
