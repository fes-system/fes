// One visit from 15 accepted raw Region words to an exact pinned row pair.
// The draw owner must accept the report before it can request coordinates.
module holly_caption_visit #(parameter bit ENABLE_EXACT_VQ=0) (
    input logic clk, reset, cancel_visit, invalidate_all,
    input logic begin_valid, begin_eligible, begin_anchor_second,
    output logic begin_ready,
    input logic word_valid,
    input logic [31:0] word_data,
    output logic word_ready,
    input logic [2:0] size_u, size_v,
    input logic [4:0] tile_x, tile_y,
    input logic [7:0] ctx_policy,
    output logic report_valid, report_ok,
    input logic report_ready,
    input logic visit_done,
    output logic visit_idle,
    input logic lookup_valid,
    input logic [4:0] lookup_x, lookup_y,
    input logic lookup_out_ready,
    output logic lookup_ready, lookup_out_valid,
    output logic [9:0] lookup_u, lookup_v,
    // Always-enabled binary32 add/multiply. The modeled or hard arithmetic
    // returns both pipelines with the original two-edge adapter latency.
    output wire [31:0] add_a, add_b, mul_a, mul_b,
    input logic [31:0] add_result, mul_result
);
    typedef enum logic [2:0] {IDLE, GEOMETRY, DECLINED, CACHED, SERVE} state_t;
    state_t state;
    wire active = !(reset || cancel_visit);
    logic invalidate_pending, done_pending;
    logic [5:0] context_size;
    logic [7:0] context_policy;
    logic [4:0] context_tile_x, context_tile_y;

    logic geometry_ready, geometry_word_ready;
    logic geometry_report, geometry_eligible, geometry_report_ready, source_valid;
    logic [1:0] context_anchor;
    logic [31:0] source;
    logic cache_context_ready, owner_begin_ready, cache_key_ready;
    logic replay_ready, replay_start, replay_active, replay_word_ready;
    logic cache_report, cache_report_ok, cache_report_ready, cache_shape_hit;
    logic cache_lookup_ready, cache_lookup_out_valid, close_ready;
    logic fill_request_valid, fill_request_ready, fill_axis, fill_anchor;
    logic fill_word_valid, fill_word_ready, fill_finish_valid, fill_finish_ready, fill_finish_ok;
    logic fill_cancel, fill_cancel_ack;
    logic [4:0] fill_tile;
    logic [2:0] fill_size;
    logic [9:0] fill_word;

    // Invalidation while a visit is open must preserve accepted lookups.
    // The Region owner separately cancels a stale snapshot before commit.
    wire cache_invalidate = !reset && state==IDLE && (invalidate_all || invalidate_pending);
    wire close_valid = active && state==SERVE && (visit_done || done_pending);
    wire fire_close = close_valid && close_ready;
    assign visit_idle = active && state==IDLE && !cache_invalidate &&
                        geometry_ready && cache_context_ready;
    assign begin_ready = visit_idle;
    wire start = begin_valid && begin_ready;
    assign word_ready = active && state==GEOMETRY && geometry_word_ready;
    assign geometry_report_ready = active && state==GEOMETRY &&
                                   (!geometry_eligible || (cache_context_ready && owner_begin_ready));
    wire admit = geometry_report && geometry_eligible && geometry_report_ready;
    wire key_ready = active && state==CACHED && !replay_active && cache_key_ready;
    wire key_fire = source_valid && key_ready;
    wire source_ready = replay_active ? replay_word_ready : key_ready;

    assign report_valid = active && (state==DECLINED || (state==CACHED && cache_report));
    assign report_ok = report_valid && state==CACHED && cache_report_ok;
    assign cache_report_ready = active && state==CACHED && report_ready;
    wire cache_decline = cache_report && cache_report_ready && !cache_report_ok;
    assign lookup_ready = active && state==SERVE && cache_lookup_ready;
    assign lookup_out_valid = active && state==SERVE && cache_lookup_out_valid;

    always_ff @(posedge clk) begin
        if (reset || cache_invalidate) invalidate_pending<=0;
        else if (invalidate_all) invalidate_pending<=1;
        if(!active) begin state<=IDLE; done_pending<=0; end
        else case(state)
            IDLE: if(start) begin
                context_size<={size_u,size_v};
                context_policy<=ctx_policy;
                context_tile_x<=tile_x;
                context_tile_y<=tile_y;
                state<=GEOMETRY;
            end
            GEOMETRY: if(geometry_report && geometry_report_ready)
                state <= geometry_eligible ? CACHED : DECLINED;
            DECLINED: if(report_ready) state<=IDLE;
            CACHED: if(cache_report && cache_report_ready)
                state <= cache_report_ok ? SERVE : IDLE;
            SERVE: if(fire_close) begin state<=IDLE; done_pending<=0; end
                   else if(visit_done) done_pending<=1;
            default: begin state<=IDLE; done_pending<=0; end
        endcase
    end

    holly_point_scratch_geometry geometry (
        .clk,.reset,.cancel(cancel_visit),.release_ctx(fire_close || cache_decline),
        .replay(replay_start),.replay_ready,.begin_valid(start),.begin_eligible,.begin_anchor_second,
        .begin_exact_vq(ENABLE_EXACT_VQ && ctx_policy[7:1]==7'h01),
        .begin_ready(geometry_ready),.word_valid(word_valid && state==GEOMETRY),
        .word_ready(geometry_word_ready),.word_data,
        .report_valid(geometry_report),.report_eligible(geometry_eligible),
        .report_ready(geometry_report_ready),.anchor_hi(context_anchor),.source_valid,.source_ready,.source
    );
    holly_caption_row_cache #(.DEFERRED_INVALIDATION(1'b1)) cache (
        .clk,.reset,.invalidate_all(cache_invalidate),.cancel_visit,
        .context_valid(admit),.context_ready(cache_context_ready),.context_size,.context_policy,
        .context_anchor,.context_tile_x,.context_tile_y,
        .key_valid(key_fire),.key_ready(cache_key_ready),.key_word(source),
        .fill_request_valid,.fill_request_ready,.fill_axis,.fill_anchor,.fill_tile,.fill_size,
        .fill_word_valid,.fill_word_ready,.fill_word,.fill_finish_valid,.fill_finish_ok,.fill_finish_ready,
        .fill_cancel,.fill_cancel_ack,
        .report_valid(cache_report),.report_ok(cache_report_ok),.report_shape_hit(cache_shape_hit),
        .report_ready(cache_report_ready),
        .lookup_valid(lookup_valid && state==SERVE),.lookup_ready(cache_lookup_ready),.lookup_x,.lookup_y,
        .lookup_out_valid(cache_lookup_out_valid),.lookup_out_ready(lookup_out_ready && state==SERVE),
        .texel_u(lookup_u),.texel_v(lookup_v),.close_valid,.close_ready
    );

    logic arithmetic_cancel, request_valid, request_ready;
    logic [2:0] request_op;
    logic [31:0] request_lhs, request_rhs, bin_value, rec_value;
    logic bin_ready, bin_done, bin_bad, rec_ready, rec_done, rec_bad, rec_owner, result_ready;
    wire pick_recip = request_op==3'd4;
    wire issue = request_valid && request_ready;
    wire returned = rec_owner ? rec_done : bin_done;
    wire result_bad = rec_owner ? rec_bad : bin_bad;
    wire [31:0] result_value=rec_owner ? rec_value : bin_value;
    assign request_ready=pick_recip ? rec_ready : bin_ready;
    always_ff @(posedge clk) begin
        if(reset || arithmetic_cancel) rec_owner<=0;
        else if(issue) rec_owner<=pick_recip;
    end
    wire close_owner=fire_close || cache_decline || cache_invalidate || cancel_visit;
    holly_caption_fill_owner #(.ENABLE_EXACT_VQ(ENABLE_EXACT_VQ)) owner (
        .clk,.reset,.close_visit(close_owner),.begin_valid(admit),.begin_ready(owner_begin_ready),
        .anchor_hi(context_anchor),.exact_vq(ENABLE_EXACT_VQ && context_policy[7:1]==7'h01),
        .repeat_vq_u(ENABLE_EXACT_VQ && context_policy==8'h02),.replay_ready,.replay_valid(source_valid),.replay_start,.replay_active,
        .replay_word_ready,.replay_word(source),
        .fill_cancel,.fill_cancel_ack,.fill_request_valid,.fill_request_ready,.fill_axis,.fill_anchor,.fill_tile,.fill_size,
        .fill_word_valid,.fill_word_ready,.fill_word,.fill_finish_valid,.fill_finish_ok,.fill_finish_ready,
        .arithmetic_cancel,.request_valid,.request_ready,.request_op,.request_lhs,.request_rhs,
        .result_valid(returned),.result_ready,.result_declined(result_bad),.result_value
    );
    holly_a5_fp32_binary_adapter binary (
        .clk,.reset,.cancel(arithmetic_cancel),.start(issue && !pick_recip),.op(request_op),.lhs(request_lhs),.rhs(request_rhs),
        .ready(bin_ready),.done(bin_done),.unsupported(bin_bad),.result(bin_value),.add_a,.add_b,.mul_a,.mul_b,.add_result,.mul_result
    );
    holly_point_recip_normal rec (
        .clk,.reset,.cancel(arithmetic_cancel),.in_valid(issue && pick_recip),.in_ready(rec_ready),.operand(request_lhs),
        .out_valid(rec_done),.out_ready(rec_owner && result_ready),.declined(rec_bad),.value(rec_value)
    );

    wire unused = &{1'b0,cache_shape_hit};
`ifdef VERILATOR
    assert property (@(posedge clk) state==SERVE |-> !cache_invalidate);
    assert property (@(posedge clk) disable iff(!active) visit_idle |-> owner_begin_ready);
    assert property (@(posedge clk) disable iff(reset || arithmetic_cancel) returned |-> result_ready);
    assert property (@(posedge clk) disable iff(!active)
        report_valid && !report_ready |=> report_valid && $stable(report_ok));
    assert property (@(posedge clk) disable iff(!active)
        lookup_out_valid && !lookup_out_ready |=> lookup_out_valid && $stable({lookup_u,lookup_v}));
    assert property (@(posedge clk) disable iff(!active)
        ((lookup_valid && lookup_ready) || lookup_out_valid) |-> state==SERVE);
`endif
endmodule
