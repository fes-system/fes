// SPDX-License-Identifier: MIT
// A translation cache of 2 << SET_BITS pages in two ways, the entries in
// memory LABs instead of flip-flops. Both lookup ports read both ways of the
// set their page selects and compare the rest of the page number. Two pages
// one access spans are neighbours and never share a set.
//
// A fill names the way through `known`: the way that already holds the page,
// which the caller read on a lookup port when it asked for the walk. A walk
// that sets D so refills a read's entry and a page is never held twice.
// Otherwise the fill takes an empty way, else the ways of the set in turn.
//
// A memory LAB read without a clock does not give the word a fill has just
// written until the clock after, so `settling` hides the filled set for that
// one clock, and the caller admits no walk in it.
module pcp5_tlb import fes_i386_pkg::*; #(parameter int SET_BITS = 4, parameter int PP_BITS = 13) (
    input logic clk, flush,
    input logic [1:0][19:0] lookup,
    output logic [1:0] hit, way,
    output tlb_entry_t [1:0] q,
    output logic settling,
    input logic fill, known, known_way,
    input tlb_entry_t entry
);
    localparam int SETS = 1 << SET_BITS;
    localparam int TAG = 20 - SET_BITS;
    typedef struct packed {
        logic [TAG-1:0] tag;
        logic [PP_BITS-1:0] pp;
        logic hole;
        logic u, w, d;
    } stored_t;
    (* ramstyle = "MLAB, no_rw_check" *) logic [$bits(stored_t)-1:0] way0 [SETS];
    (* ramstyle = "MLAB, no_rw_check" *) logic [$bits(stored_t)-1:0] way1 [SETS];
    logic [SETS-1:0] valid0, valid1, turn;
    logic [SET_BITS-1:0] settling_set;

    for (genvar p=0; p<2; p++) begin : g_port
        wire [SET_BITS-1:0] set = lookup[p][SET_BITS-1:0];
        wire stored_t first = way0[set], second = way1[set];
        wire readable = !(settling && set == settling_set);
        wire in_first = readable && valid0[set] && first.tag == lookup[p][19:SET_BITS];
        wire in_second = readable && valid1[set] && second.tag == lookup[p][19:SET_BITS];
        wire stored_t found = in_first ? first : second;
        assign hit[p] = in_first || in_second;
        assign way[p] = !in_first;
        assign q[p] = hit[p] ? '{lp: lookup[p], pp: (PA-11)'(found.pp), at: found.hole ? ATTR_HOLE : ATTR_RAM,
                                 u: found.u, w: found.w, d: found.d} : '0;
`ifndef SYNTHESIS
        always_ff @(posedge clk) assert (flush || !(in_first && in_second));
`endif
    end

    wire [SET_BITS-1:0] fill_set = entry.lp[SET_BITS-1:0];
    wire fill_way = known ? known_way : !valid0[fill_set] ? 1'b0 : !valid1[fill_set] ? 1'b1 : turn[fill_set];
    wire stored_t fill_data = '{tag: entry.lp[19:SET_BITS], pp: entry.pp[PP_BITS-1:0], hole: (entry.at == ATTR_HOLE),
                                u: entry.u, w: entry.w, d: entry.d};
    always_ff @(posedge clk) begin
        if (fill && !flush && !fill_way) way0[fill_set] <= fill_data;
        if (fill && !flush && fill_way) way1[fill_set] <= fill_data;
`ifndef SYNTHESIS
        assert (flush || !fill || entry.at == ATTR_HOLE || (entry.at == ATTR_RAM && (entry.pp >> PP_BITS) == '0));
`endif
    end
    always_ff @(posedge clk) begin
        settling <= fill && !flush;
        settling_set <= fill_set;
        if (flush) begin
            valid0 <= '0;
            valid1 <= '0;
            turn <= '0;
        end else if (fill) begin
            if (fill_way) valid1[fill_set] <= 1;
            else valid0[fill_set] <= 1;
            if (!known && valid0[fill_set] && valid1[fill_set]) turn[fill_set] <= !turn[fill_set];
        end
    end
endmodule

// Two page lookups per memory stream, for operands and fetch windows that
// straddle pages. The memory arbiter submits one demanded miss at a time;
// a missing lookahead must not be reported as a guest fault before use.
module pcp5_page_map import fes_i386_pkg::*; #(parameter integer RAM_MIB = 32) (
    input logic clk, reset, flush,
    input logic enabled, write_protect, page_size_extensions,
    input logic [19:0] directory,
    input logic [1:0][31:0] fetch_linear, data_linear,
    input logic fetch_user, data_user, data_write,
    output logic [1:0] fetch_hit, data_hit, fetch_denied, data_denied,
    // A write of the page would need no walk and be permitted, whatever
    // data_write says of the access now looked up.
    output logic [1:0] data_writable,
    // A read of the page would need no walk and be permitted, likewise.
    output logic [1:0] data_readable,
    output logic [1:0][31:0] fetch_physical, data_physical,
    input logic walk_request, walk_fetch,
    input logic [31:0] walk_linear,
    output logic walk_ready, walk_pending, walk_response, walk_fault,
    output logic [31:0] fault_linear,
    output logic [3:0] fault_code,
    output logic mem_valid, mem_write,
    output logic [31:0] mem_addr, mem_wdata,
    input logic mem_ready,
    input logic [31:0] mem_rdata
);
    logic accepted_fetch, walker_ready, walker_response, discard;
    logic [31:0] translated;
    logic allow_user, allow_write, dirty;
    logic fetch_settling, data_settling;
    assign walk_ready = walker_ready && enabled && !flush && !fetch_settling && !data_settling;
    assign walk_response = walker_response && enabled && !flush && !discard;
    always_ff @(posedge clk) begin
        if (reset) discard <= 0;
        else if (walk_request && walk_ready) begin
            accepted_fetch <= walk_fetch;
            discard <= 0;
        end else if (!walker_ready && (flush || !enabled)) discard <= 1;
    end
    pcp5_page_walk walk (
        .clk,.reset,.request(walk_request && walk_ready),.request_ready(walker_ready),.busy(walk_pending),
        .linear(walk_linear),.directory,
        .user_access(walk_fetch ? fetch_user : data_user),.write_access(!walk_fetch && data_write),
        .write_protect,.page_size_extensions,.response(walker_response),.page_fault(walk_fault),
        .fault_code,.resolved_linear(fault_linear),.physical(translated),
        .allow_user,.allow_write,.dirty,.mem_valid,.mem_write,.mem_addr,.mem_wdata,
        .mem_ready,.mem_rdata
    );

    logic [1:0] fetch_cached, data_cached, fetch_way, data_way;
    tlb_entry_t fill;
    tlb_entry_t [1:0] fetch_q, data_q;
    localparam int RAM_ADDR_BITS = $clog2(RAM_MIB) + 20;
    localparam int PP_BITS = RAM_ADDR_BITS - 12;
    // Fold the ROM alias as the AT decoder does. Other pages beyond the
    // board's RAM_MIB address space remain open bus in the shared TLB.
    wire reset_rom = &translated[31:16];
    wire high_unmapped = |translated[31:RAM_ADDR_BITS] && !reset_rom;
    wire [PA:12] board_page = reset_rom ? (PA-11)'({16'h000f,translated[15:12]}) : translated[PA:12];
    assign fill = '{lp: fault_linear[31:12], pp: board_page,
                    at: high_unmapped ? ATTR_HOLE : ATTR_RAM,
                    u: allow_user, w: allow_write, d: dirty};

    // Whether the page a walk is asked for is cached already, and in which
    // way: a write to a clean page. The walk is asked for one of the two
    // pages on the lookup ports, and no other fill comes before its own.
    logic known, known_way;
    wire walk_second = walk_linear[31:12] != (walk_fetch ? fetch_linear[0][31:12] : data_linear[0][31:12]);
    always_ff @(posedge clk) begin
        if (walk_request && walk_ready) begin
            known <= walk_fetch ? fetch_cached[walk_second] : data_cached[walk_second];
            known_way <= walk_fetch ? fetch_way[walk_second] : data_way[walk_second];
        end
    end

    pcp5_tlb #(.PP_BITS(PP_BITS)) itlb (
        .clk,.flush(reset || flush || !enabled),
        .lookup({fetch_linear[1][31:12],fetch_linear[0][31:12]}),
        .hit(fetch_cached),.way(fetch_way),.q(fetch_q),.settling(fetch_settling),
        .fill(walk_response && !walk_fault && accepted_fetch),.known,.known_way,.entry(fill)
    );
    // Quake walks for data a hundred times as often as for fetches. The 32
    // sets fill the depth of a memory LAB.
    pcp5_tlb #(.SET_BITS(5),.PP_BITS(PP_BITS)) dtlb (
        .clk,.flush(reset || flush || !enabled),
        .lookup({data_linear[1][31:12],data_linear[0][31:12]}),
        .hit(data_cached),.way(data_way),.q(data_q),.settling(data_settling),
        .fill(walk_response && !walk_fault && !accepted_fetch),.known,.known_way,.entry(fill)
    );

    function automatic logic [31:0] board_address(input tlb_entry_t entry, input logic [11:0] offset);
        return entry.at == ATTR_HOLE ? {20'(1 << PP_BITS),offset} : {{(31-PA){1'b0}},entry.pp,offset};
    endfunction

    for (genvar n=0; n<2; n++) begin : g_lookup
        wire tlb_entry_t fetch_entry = fetch_q[n], data_entry = data_q[n];
        assign fetch_denied[n] = enabled && !flush && fetch_cached[n] && fetch_user && !fetch_entry.u;
        assign data_denied[n] = enabled && !flush && data_cached[n] &&
            ((data_user && !data_entry.u) || (data_write && (data_user || write_protect) && !data_entry.w));
        assign data_writable[n] = !flush && (!enabled || (data_cached[n] && data_entry.d &&
            !(data_user && !data_entry.u) && !((data_user || write_protect) && !data_entry.w)));
        // Whether a read would be answered, whatever access the lookup's own
        // request asks for.
        assign data_readable[n] = !flush && (!enabled || (data_cached[n] && !(data_user && !data_entry.u)));
        assign fetch_hit[n] = !enabled || (!flush && fetch_cached[n]);
        assign data_hit[n] = !enabled || (!flush && data_cached[n] &&
                             (!data_write || data_entry.d || data_denied[n]));
        assign fetch_physical[n] = enabled ? board_address(fetch_entry,fetch_linear[n][11:0]) : fetch_linear[n];
        assign data_physical[n] = enabled ? board_address(data_entry,data_linear[n][11:0]) : data_linear[n];
    end
endmodule
