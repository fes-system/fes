/* verilator lint_off DECLFILENAME */
// One aligned 256-bit LPDDR4 beat per line. Tags and data share a synchronous RAM.
module fes_holly_texture_cache (
    input  logic clk, reset, invalidate_all, write_valid,
    input  logic [24:2] write_word,
    input  logic [2:0] write_span,
    input logic dual_enable, second_ready,
    output logic second_valid,
    output logic [28:0] second_address,
    input logic probe_enable,
    output logic probe_grant, probe_hit,
    input logic [3:0][3:0] stream_offsets,
    output logic [3:0][7:0] stream_chroma,
    input  logic request_valid,
    output logic request_ready,
    input  logic [22:1] request_address,
    input  logic request_quad,
    input  logic [3:1][3:0] request_adjacent,
    output logic response_valid,
    output logic [15:0] response_data,
    output logic [3:1][15:0] response_adjacent,
    output logic read_valid,
    input  logic read_ready,
    output logic [28:0] read_address,
    input logic texture_offer,
    input logic [17:0] offer_tag,
    input  logic [255:0] read_data
);
    localparam int INDEX_BITS = 9;
    localparam int GROUP_BITS = INDEX_BITS - 3;
    localparam int MEMBER_BITS = INDEX_BITS - GROUP_BITS;
    localparam int GROUP_SIZE = 1 << MEMBER_BITS;
    localparam int TAG_BITS = 18 - INDEX_BITS;
    typedef enum logic [1:0] {IDLE, LOOKUP, MISS, REFILL} state_t;
    state_t state;
    logic [GROUP_SIZE-1:0] lookup_mask;
    logic conflict;
    logic [TAG_BITS+255:0] cache_line;
    logic [22:1] active_address;
    logic [INDEX_BITS-1:0] index, request_index;
    wire unused_request_quad = &{1'b0, request_quad};
    logic [3:1][3:0] active_adjacent;
    logic miss_invalidated, invalidated, fill, request, lookup_complete;

    // The linear aperture alternates banks every word in physical VRAM.
    wire [22:5] written_line = write_word[24] ? write_word[21:4] : write_word[22:5];
    wire unused_word_offset = &{1'b0, write_word[23], write_word[3:2]};
    // Fold line-address bits across rows so strided texture taps can coexist.
    // For a given high tag, this XOR is a one-to-one mapping of the low bits.
    function automatic logic [INDEX_BITS-1:0] line_index(input logic [22:5] line_addr);
        return {GROUP_BITS'((line_addr >> 3) ^ (line_addr >> 8)), line_addr[7:5]};
    endfunction
    assign request_index = line_index(request_address[22:5]);
    assign index = line_index(active_address[22:5]);
    wire [MEMBER_BITS-1:0] member = index[MEMBER_BITS-1:0];

    // The XOR fold preserves the high index bits within an aligned block.
    // A framebuffer write covers up to five consecutive lines, so only the
    // first block and its successor can be touched, even at the VRAM wrap.
    localparam int BLOCK_BITS = 18 - MEMBER_BITS;
    wire [BLOCK_BITS-1:0] first_block = written_line[22:5+MEMBER_BITS];
    // Only the bits that select a row are needed of the next block.
    wire [GROUP_BITS+4:0] next_block = first_block[GROUP_BITS+4:0] + 1'b1;
    wire [MEMBER_BITS-1:0] start_offset = written_line[5+:MEMBER_BITS];
    wire [MEMBER_BITS-1:0] span = write_span > 4 ? 3'd4 : write_span;
    wire [MEMBER_BITS-1:0] active_offset = active_address[5+:MEMBER_BITS] - start_offset;
    // The active block is the first one or, after a wrap, its successor.
    // With at most five lines a wrapped member has bit 2 clear where the
    // start has it set. Above, a carry leaves each bit where the written
    // line has a one and the active line a zero.
    wire block_match = (active_address[22:8] ^ written_line[22:8]) ==
                       (written_line[21:7] & ~active_address[21:7]);
    assign invalidated = invalidate_all || (write_valid && block_match && active_offset <= span);

    wire [255:0] fill_data = read_data;
    wire response_arrived = read_valid && read_ready;
    (* keep *) wire can_fill = read_valid && !invalidated && !miss_invalidated;

    // Eight banks store a complete line across one row. The valid bit
    // for line i lives in bank i[2:0]. This lets a snoop of up to five
    // consecutive addresses clear their bits on a single edge.
    logic [GROUP_BITS-1:0] clear_group;

    logic clearing, pending_snoop;
    wire sweep = clearing && state!=REFILL;
    logic [GROUP_BITS-1:0] saved_first, saved_next;
    logic [MEMBER_BITS-1:0] saved_offset, saved_span;
    wire [GROUP_BITS-1:0] group_a = GROUP_BITS'(first_block ^ (first_block >> 5));
    wire [GROUP_BITS-1:0] group_b = GROUP_BITS'(next_block ^ (next_block >> 5));
    wire [GROUP_BITS-1:0] first_group = pending_snoop ? saved_first : group_a;
    wire [GROUP_BITS-1:0] next_group = pending_snoop ? saved_next : group_b;
    wire [MEMBER_BITS-1:0] off = pending_snoop ? saved_offset : start_offset;
    wire [MEMBER_BITS-1:0] len = pending_snoop ? saved_span : span;
    wire [GROUP_BITS-1:0] read_group = request_index[INDEX_BITS-1:MEMBER_BITS];
    wire [INDEX_BITS-1:0] offer_index=line_index(offer_tag);
    wire [INDEX_BITS-1:0] line_read_index = state == REFILL ? index : request_index;
    wire push_extra = texture_offer && !reset && !write_valid && !invalidate_all &&
                      !fill && offer_index!=line_read_index && !clearing && !pending_snoop;
    wire [INDEX_BITS-1:0] store_index = texture_offer ? offer_index : index;
    wire [TAG_BITS+255:0] write_line =
        {texture_offer ? offer_tag[17:INDEX_BITS] : active_address[22:INDEX_BITS+5],fill_data};
    wire store_line = fill || push_extra;
    // A demand can return alongside an unrelated write. Hold its
    // invalidations for REFILL, when no lookup can launch. A second
    // write in that slot restarts the validity scrub, with hits disabled
    // until the sweep finishes. Demands can still make progress.
    always_ff @(posedge clk) begin
        saved_offset <= start_offset;
        saved_span <= span;
        saved_first <= group_a;
        saved_next <= group_b;
        pending_snoop <= !reset && !clearing && fill && write_valid;
        if (reset || invalidate_all || (pending_snoop && write_valid)) begin
            clearing <= 1'b1;
            clear_group <= '0;
        end else if (sweep && !(read_ready && can_fill)) begin
            clearing <= !(&clear_group);
            clear_group <= clear_group + 1'b1;
        end
    end

    wire [GROUP_BITS-1:0] store_group = store_index[INDEX_BITS-1:MEMBER_BITS];
    wire [GROUP_BITS-1:0] front = store_line ? store_group : clearing ? clear_group : first_group;
    wire [GROUP_BITS-1:0] rear = store_line ? store_group : clearing ? clear_group : next_group;
    wire alias_front = first_group == index[INDEX_BITS-1:MEMBER_BITS];
    wire alias_rear = next_group == index[INDEX_BITS-1:MEMBER_BITS];
    wire [GROUP_SIZE-1:0] kills, latters;
    for (genvar n = 0; n < GROUP_SIZE; n++) begin : live_bank
        localparam int FIRST = 33*n;
        localparam int WIDTH = (n==GROUP_SIZE-1) ? 256+TAG_BITS-FIRST : 33;
        (* ramstyle = "M20K, no_rw_check" *) logic [WIDTH:0] live [1<<INDEX_BITS];
        logic [WIDTH:0] raw;
        wire [MEMBER_BITS:0] distance = (MEMBER_BITS+1)'(n) - {1'b0,off};
        wire kill = (write_valid || pending_snoop) && distance[MEMBER_BITS-1:0] <= len;
        wire latter = distance[MEMBER_BITS];
        wire same_refill = (latter ? alias_rear : alias_front) && member==MEMBER_BITS'(n);
        wire [INDEX_BITS-1:0] update_index = {latter ? rear : front,
            store_line ? store_index[MEMBER_BITS-1:0] : MEMBER_BITS'(n)};
        // A disjoint write hashing to the just installed row cannot
        // invalidate the returning line. An exact write already blocks
        // lookup_complete, kills the entry and retries the transaction.
        wire drop = clearing ? state!=REFILL :
            kill && !(lookup_complete && same_refill);
        always_ff @(posedge clk) begin
            if (store_line || drop)
                live[update_index] <=
                    {store_line && !clearing,write_line[FIRST+:WIDTH]};
            if (request || lookup_complete || probe_grant)
                raw <= live[line_read_index];
        end
        assign lookup_mask[n] = raw[WIDTH];
        assign kills[n] = kill;
        assign latters[n] = latter;
        assign cache_line[FIRST+:WIDTH] = raw[WIDTH-1:0];
    end

    // Demand and probe lookups never overlap: a probe is granted and
    // checked only in MISS. One register holds the line either is after,
    // and one check serves both. It is read only in the clock after a
    // request or grant, so it follows the request address every clock.
    // RAM outputs reach line_hit in two LUT levels, five six-input
    // functions into one. All else that qualifies a hit joins after it.
    logic [17:0] lookup_tag;
    wire [MEMBER_BITS-1:0] lookup_member = lookup_tag[MEMBER_BITS-1:0];
    wire [TAG_BITS-1:0] line_tag = cache_line[TAG_BITS+255:256];
    (* keep *) wire [1:0] half_live;
    (* keep *) wire [2:0] same_tag;
    (* keep *) wire line_hit = (lookup_member[2] ? half_live[1] : half_live[0]) && (&same_tag);
    for (genvar h = 0; h < 2; h++) begin : live_half
        assign half_live[h] = lookup_mask[{1'(h),lookup_member[1:0]}];
    end
    for (genvar b = 0; b < 3; b++) begin : tag_part
        assign same_tag[b] = line_tag[3*b+:3] == lookup_tag[INDEX_BITS+3*b+:3];
    end
    // Only a write in the clock of the request can spoil the row it reads.
    // A probe is never granted beside a write, a held snoop or a sweep.
    wire [MEMBER_BITS-1:0] read_member = request_index[MEMBER_BITS-1:0];
    always_ff @(posedge clk) begin
        lookup_tag <= request_address[22:5];
        conflict <= clearing || (kills[read_member] &&
            (latters[read_member] ? next_group == read_group : first_group == read_group));
    end
    (* keep *) wire demand_open = state == LOOKUP && !clearing && !conflict && !invalidated;
    wire returning_hit = line_hit && demand_open;
    assign request_ready = !reset && (state == IDLE || returning_hit);
    assign request = request_valid && request_ready;
    assign lookup_complete = state == REFILL && !invalidated;
    always_ff @(posedge clk) begin
        if (reset || state != MISS || response_arrived)
            miss_invalidated <= 0;
        else if (invalidated)
            miss_invalidated <= 1;
    end

    // The lookup port is free while the memory transaction is waiting.
    // The returned lane and its validity share the same sampled index.
    logic probing;
    wire probe_clean=!reset && !invalidate_all && !write_valid && !clearing;
    assign probe_grant=probe_enable && request_valid && state==MISS && !response_arrived && probe_clean;
    wire probe_live = probing && probe_clean;
    assign probe_hit = line_hit && probe_live;

    always_ff @(posedge clk) probing<=probe_grant;

    // A failed probe is a lookahead hint, never a data owner. The
    // external adapter may decline it. Demand refills stay ordered and
    // still take the normal invalidation and tag checks.
    // A probe leaves the state in MISS, so probing implies it.
    wire hint_open = dual_enable && probe_live && lookup_tag[17:3]!=active_address[22:8];
    assign second_valid = hint_open && !line_hit;
    assign second_address = {6'h08,lookup_tag,5'b0};
    assign read_valid = !reset && state==MISS;
    assign read_address = {6'h08,active_address[22:5],5'b0};
    // read_ready is the last input to arrive.
    assign fill = read_ready && can_fill;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff(reset)
        read_valid && !read_ready |=> read_valid && $stable(read_address));
    int hints, accepted_hints;
    always @(posedge clk) if(second_valid) begin
        hints <= hints + 1;
        if(second_ready) accepted_hints <= accepted_hints + 1;
    end
    final $display("HINTS offered=%0d taken=%0d",hints,accepted_hints);
`endif
`ifdef VERILATOR
    int extras, dropped;
    always @(posedge clk) if (!reset && texture_offer) begin
        if (push_extra) extras <= extras + 1;
        else dropped <= dropped + 1;
        assert(!fill && !read_ready);
    end
    final $display("EXTRAS pushed=%d dropped=%d",extras,dropped);
`endif
    // A hit returns from the registered line immediately. A refill uses
    // the same selectors after its usual final invalidation check.
    logic refill_valid;
    assign response_valid = !reset && (returning_hit || refill_valid);
    // Streaming and ordinary lookups are exclusive. Both return from
    // the same line register, including the one-cycle probe path.
    wire [3:0][3:0] offsets = probe_enable ? stream_offsets :
                               {active_adjacent,active_address[4:1]};
    wire [3:0][15:0] picked;
    for(genvar t=0;t<4;t++) begin: select_tap
        // The two low bytes are an adjacent U/V pair after twiddling.
        // Chroma is consumed only in streaming mode on this same offset.
        // Offset bits 0 and 2 pick within four groups, bits 1 and 3 among
        // them, so both low bytes share the first step.
        wire [3:0][15:0] near;
        for (genvar g=0;g<4;g++) begin: group
            localparam logic [3:0] BASE = {1'(g>>1),1'b0,1'(g),1'b0};
            wire [3:0] at = BASE | (offsets[t] & 4'b0101);
            assign near[g] = cache_line[{1'b0,at,4'b0}+:16];
        end
        assign picked[t] = near[{offsets[t][3],offsets[t][1]}];
        assign stream_chroma[t] = near[{offsets[t][3],!offsets[t][1]}][7:0];
`ifdef VERILATOR
        always_ff @(posedge clk) if (!reset && (probe_hit || response_valid)) begin
            assert (picked[t] == cache_line[{1'b0,offsets[t],4'b0}+:16]);
            if (probe_enable)
                assert (stream_chroma[t] == cache_line[{1'b0,(stream_offsets[t]^4'd2),4'b0}+:8]);
        end
`endif
    end
    assign {response_adjacent,response_data}=picked;
    always_ff @(posedge clk) begin
        if (request)
            active_adjacent <= request_adjacent;
        refill_valid <= !reset && lookup_complete;
    end
    always_ff @(posedge clk) begin
        if (reset) begin
            state <= IDLE;
        end else if (request) begin
            active_address <= request_address;
            state <= LOOKUP;
        end else begin
            case (state)
                LOOKUP: state <= returning_hit ? IDLE : MISS;
                MISS: if (fill) state <= REFILL;
                REFILL: state <= invalidated ? MISS : IDLE;
                default: ;
            endcase
        end
    end
endmodule
