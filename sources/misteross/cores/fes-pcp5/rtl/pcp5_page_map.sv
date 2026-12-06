// SPDX-License-Identifier: MIT
// Two page lookups per memory stream, for operands and fetch windows that
// straddle pages. The memory arbiter submits one demanded miss at a time;
// a missing lookahead must not be reported as a guest fault before use.
module pcp5_page_map import fes_i386_pkg::*; (
    input logic clk, reset, flush,
    input logic enabled, write_protect, page_size_extensions,
    input logic [19:0] directory,
    input logic [1:0][31:0] fetch_linear, data_linear,
    input logic fetch_user, data_user, data_write,
    output logic [1:0] fetch_hit, data_hit, fetch_denied, data_denied,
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
    assign walk_ready = walker_ready && enabled && !flush;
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

    logic [1:0] fetch_cached, data_cached;
    tlb_entry_t fill;
    tlb_entry_t [1:0] fetch_q, data_q;
    // Fold the ROM alias as the AT decoder does. Other pages beyond the
    // board's 16 MiB address space remain open bus in the shared TLB.
    wire reset_rom = &translated[31:16];
    wire high_unmapped = |translated[31:24] && !reset_rom;
    wire [PA:12] board_page = reset_rom ? (PA-11)'({16'h000f,translated[15:12]}) : translated[PA:12];
    assign fill = '{lp: fault_linear[31:12], pp: board_page,
                    at: high_unmapped ? ATTR_HOLE : ATTR_RAM,
                    u: allow_user, w: allow_write, d: dirty};

    fes_i386_tlb #(.N(8),.P(2)) itlb (
        .clk,.flush(reset || flush || !enabled),
        .lk_lp({fetch_linear[1][31:12],fetch_linear[0][31:12]}),
        .hit(fetch_cached),.match(),.q(fetch_q),.pages(),
        .fill(walk_response && !walk_fault && accepted_fetch),.fill_ent(fill)
    );
    fes_i386_tlb #(.N(16),.P(2)) dtlb (
        .clk,.flush(reset || flush || !enabled),
        .lk_lp({data_linear[1][31:12],data_linear[0][31:12]}),
        .hit(data_cached),.match(),.q(data_q),.pages(),
        .fill(walk_response && !walk_fault && !accepted_fetch),.fill_ent(fill)
    );

    function automatic logic [31:0] board_address(input tlb_entry_t entry, input logic [11:0] offset);
        return entry.at == ATTR_HOLE ? {20'h01000,offset} : {{(31-PA){1'b0}},entry.pp,offset};
    endfunction

    for (genvar n=0; n<2; n++) begin : g_lookup
        wire tlb_entry_t fetch_entry = fetch_q[n], data_entry = data_q[n];
        assign fetch_denied[n] = enabled && !flush && fetch_cached[n] && fetch_user && !fetch_entry.u;
        assign data_denied[n] = enabled && !flush && data_cached[n] &&
            ((data_user && !data_entry.u) || (data_write && (data_user || write_protect) && !data_entry.w));
        assign fetch_hit[n] = !enabled || (!flush && fetch_cached[n]);
        assign data_hit[n] = !enabled || (!flush && data_cached[n] &&
                             (!data_write || data_entry.d || data_denied[n]));
        assign fetch_physical[n] = enabled ? board_address(fetch_entry,fetch_linear[n][11:0]) : fetch_linear[n];
        assign data_physical[n] = enabled ? board_address(data_entry,data_linear[n][11:0]) : data_linear[n];
    end
endmodule
