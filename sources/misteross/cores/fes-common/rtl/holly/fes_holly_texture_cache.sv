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
    (* ramstyle = "M20K, no_rw_check" *)
    logic [TAG_BITS+255:0] lines [1<<INDEX_BITS];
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
    wire [BLOCK_BITS-1:0] next_block = first_block + 1'b1;
    wire [BLOCK_BITS-1:0] active_block = active_address[22:5+MEMBER_BITS];
    wire [MEMBER_BITS-1:0] start_offset = written_line[5+:MEMBER_BITS];
    wire [MEMBER_BITS:0] span = (MEMBER_BITS+1)'(write_span > 4 ? 3'd4 : write_span);
    wire [MEMBER_BITS:0] active_offset = {1'b0, active_address[5+:MEMBER_BITS]} - {1'b0, start_offset};
    wire block_match = active_offset[MEMBER_BITS] ? active_block == next_block : active_block == first_block;
    assign invalidated = invalidate_all ||
                         (write_valid && block_match && {1'b0, active_offset[MEMBER_BITS-1:0]} <= span);

    // Eight independently writable validity lanes accept consecutive
    // bus beats. A snoop invalidates at most one entry per lane, across
    // either one or two groups. Never install over an invalidation.
    logic [GROUP_BITS-1:0] clear_group;
    logic clearing;
    always_ff @(posedge clk) begin
        if (reset || invalidate_all) begin
            clearing <= 1'b1;
            clear_group <= '0;
        end else if (clearing) begin
            clearing <= !(&clear_group);
            clear_group <= clear_group + 1'b1;
        end
    end
    wire [GROUP_BITS-1:0] first_group = GROUP_BITS'(first_block ^ (first_block >> 5));
    wire [GROUP_BITS-1:0] next_group = GROUP_BITS'(next_block ^ (next_block >> 5));
    wire [GROUP_BITS-1:0] read_group = request_index[INDEX_BITS-1:MEMBER_BITS];
    wire [INDEX_BITS-1:0] offer_index=line_index(offer_tag);
    wire [INDEX_BITS-1:0] line_read_index = state == REFILL ? index : request_index;
    wire push_extra = texture_offer && !reset && !write_valid && !invalidate_all &&
                      !fill && offer_index!=line_read_index;
    wire [INDEX_BITS-1:0] store_index = texture_offer ? offer_index : index;
    for (genvar n = 0; n < GROUP_SIZE; n++) begin : live_bank
        (* ramstyle = "MLAB, no_rw_check" *) logic live [1<<GROUP_BITS];
        logic raw, conflict;
        wire [MEMBER_BITS:0] distance = (MEMBER_BITS+1)'(n) - {1'b0,start_offset};
        wire kill = write_valid && {1'b0,distance[MEMBER_BITS-1:0]} <= span;
        wire [GROUP_BITS-1:0] kill_index = distance[MEMBER_BITS] ? next_group : first_group;
        wire install = (fill || push_extra) && store_index[MEMBER_BITS-1:0] == MEMBER_BITS'(n);
        wire [GROUP_BITS-1:0] update_group = clearing ? clear_group : kill ? kill_index :
                                             store_index[INDEX_BITS-1:MEMBER_BITS];
        always_ff @(posedge clk) begin
            if (clearing || kill || install)
                live[update_group] <= !(clearing || kill);
            if (request || probe_grant) begin
                raw <= live[read_group];
                conflict <= clearing || (kill && kill_index == read_group);
            end
        end
        assign lookup_mask[n] = raw && !conflict;
    end

    wire returning_hit = state == LOOKUP && !clearing && lookup_mask[member] &&
                         !invalidated &&
                         cache_line[TAG_BITS+255:256] == active_address[22:INDEX_BITS+5];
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
    logic [17:0] probe_tag;
    wire [MEMBER_BITS-1:0] probe_index=MEMBER_BITS'(line_index(probe_tag));
    wire probe_clean=!reset && !invalidate_all && !write_valid && !clearing;
    assign probe_grant=probe_enable && request_valid && state==MISS && !response_arrived && probe_clean;
    assign probe_hit=probing && probe_clean &&
        lookup_mask[probe_index] &&
        cache_line[TAG_BITS+255:256]==probe_tag[17:INDEX_BITS];

    always_ff @(posedge clk) begin
        probing<=probe_grant;
        if(probe_grant) probe_tag<=request_address[22:5];
    end

    // A failed probe is a lookahead hint, never a data owner. The
    // external adapter may decline it. Demand refills stay ordered and
    // still take the normal invalidation and tag checks.
    assign second_valid = dual_enable && !reset && state==MISS && probing &&
        probe_clean && !probe_hit && probe_tag[17:3]!=active_address[22:8];
    assign second_address = {6'h08,probe_tag,5'b0};
    assign read_valid = !reset && state==MISS;
    assign read_address = {6'h08,active_address[22:5],5'b0};
    wire [255:0] fill_data = read_data;
    wire response_arrived = read_valid && read_ready;
    assign fill = response_arrived && !invalidated && !miss_invalidated;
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
    always_ff @(posedge clk) begin
        if (request || lookup_complete || probe_grant)
            cache_line <= lines[line_read_index];
        if (fill || push_extra)
            lines[texture_offer ? offer_index : index] <=
                {texture_offer ? offer_tag[17:INDEX_BITS] : active_address[22:INDEX_BITS+5], fill_data};
    end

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
        wire [3:0] even_addr = offsets[t] & 4'b1101;
        wire [3:0] odd_addr = offsets[t] | 4'b0010;
        wire [7:0] even_chroma = cache_line[{1'b0,even_addr,4'b0}+:8];
        wire [7:0] odd_chroma = cache_line[{1'b0,odd_addr,4'b0}+:8];
        assign picked[t][15:8] = cache_line[{1'b0,offsets[t],4'b1000}+:8];
        assign picked[t][7:0] = offsets[t][1] ? odd_chroma : even_chroma;
        assign stream_chroma[t] = offsets[t][1] ? even_chroma : odd_chroma;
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
