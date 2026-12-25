// Opaque modifier metadata only. Typed data lives in the existing ISP
// stream. Publish only validated no-cull/no-user-clip inclusion/exclusion
// scopes. The frame owner supplies actual scene write provenance and a
// conservative dependency-page mask including ISP, OPB and region words.
module fes_holly_modifier_roster (
    input logic clk, reset, producer_reset,
    input logic [2:0] producer_context,
    input logic producer_fresh, producer_continue, producer_fault,
    input logic [7:0] producer_dep_pages, external_write_pages,
    input logic external_single_word,
    input logic [22:2] external_word,
    input logic bin_write_valid, bin_write_parameter,
    input logic [2:0] bin_write_context,
    input logic [22:0] bin_write_address,
    input logic modifier_header_valid, modifier_list_end,
    input logic [31:0] modifier_header_isp,
    input logic [1:0] modifier_header_clip,
    input logic modifier_record_valid,
    input logic [22:0] modifier_record_address,
    input logic render_start, render_stop,
    input logic [2:0] render_context,
    input logic [7:0] render_dep_pages,
    input logic tail_seen,
    input logic lookup_en,
    input logic [4:0] lookup_index,
    output logic render_valid,
    output logic [5:0] render_scope_count,
    output logic lookup_valid,
    output logic [22:0] lookup_start, lookup_end,
    output logic lookup_exclude
);
    logic [7:0] context_present, context_sealed, context_frozen;
    logic [5:0] build_scope_count;
    // Only a sealed generation can render. Publish its count without
    // feeding the per-context RAM back through the active incrementer.
    (* ramstyle = "MLAB, no_rw_check" *) logic [5:0] sealed_scope_count [8];
    // Transpose dependencies into the set of contexts using each VRAM
    // page. The writer selects its one page once for every context.
    logic [7:0] page_users [8];
    logic build_active;
    logic [2:0] build_context;
    logic in_header, header_has_record, in_scope;
    logic [2:0] header_mode;
    logic [17:0] scope_start, last_record, last_parameter_word;
    logic have_last_record, have_parameter_write;
    logic [3:0] consecutive_parameter_words;
    wire unused_header_low = &{1'b0, modifier_header_isp[26:0]};
    logic [17:0] first_parameter_word;
    wire new_parameter_word = bin_write_address[1:0] == 0 &&
                              (!have_parameter_write ||
                               bin_write_address[19:2] > last_parameter_word);
    wire [2:0] write_page = bin_write_address[22:20];
    wire [7:0] writer_users = page_users[write_page];
    wire [7:0] producer_bit = 8'b1 << producer_context;
    wire [7:0] build_bit = 8'b1 << build_context;
    wire [7:0] render_bit = 8'b1 << render_context;
    wire restart = producer_fresh || producer_continue;
    wire accept_render = render_start && !producer_reset;
    wire render_claim = accept_render && context_present[render_context] && context_sealed[render_context];
    wire own_write = bin_write_context == build_context && build_active && !context_frozen[build_context] &&
                     !(accept_render && render_context == build_context);
    // A producer can place the descending OPB above its ascending ISP
    // stream in one page. Require strictly disjoint 1 KiB blocks on
    // every write in either order. Other contexts still lose the page.
    logic [10:0] opb_floor;
    wire [10:0] write_block = {1'b0,bin_write_address[19:10]};
    wire opb_above_isp = bin_write_address[1:0] == 0 &&
                         (!have_parameter_write || write_block[9:0] > last_parameter_word[17:8]);
    wire bad_owned_write = !writer_users[build_context] ||
        (write_page == build_context ?
         (producer_context != build_context || restart ||
          (bin_write_parameter ? (!new_parameter_word || write_block >= opb_floor) : !opb_above_isp)) :
         bin_write_parameter);
    wire [7:0] foreign_mask = own_write ? ~build_bit : '1;
    wire [7:0] own_mask = own_write && bad_owned_write ? build_bit : '0;
    wire [7:0] bin_kill = bin_write_valid ? ((writer_users & foreign_mask) | own_mask) : '0;
    logic [7:0] external_kill;
    always_comb begin
        external_kill = 0;
        for (int p=0; p<8; p++) if (external_write_pages[p]) external_kill |= page_users[p];
    end
    wire has_event = modifier_header_valid || modifier_list_end || modifier_record_valid;
    wire [7:0] physical_kill = external_kill | bin_kill;
    wire [7:0] producer_kill = (producer_fault ? producer_bit : '0) |
        (has_event ? (context_frozen & producer_bit) : '0);
    wire [7:0] poisoned = context_present & (physical_kill | producer_kill);
    logic [7:0] provisional;
    logic render_live;
    logic [2:0] render_owner;
    wire [7:0] owner_bit = 8'b1 << render_owner;
    // A checked terminator can only release the previously unowned
    // second page. Claim, reset and restart take precedence.
    wire trim_tail = tail_seen && render_live && !producer_reset &&
                     !accept_render && !restart && !render_stop;
    for (genvar p=0; p<8; p++) begin : page_owners
        // A producer start is last in the old dependency update order.
        // It overrides only that context's bit, not another simultaneous
        // render claim or a different context's physical page dependency.
        wire [7:0] add_mask = render_claim && render_dep_pages[p] ? render_bit : '0;
        wire [7:0] clear_mask = restart && !producer_dep_pages[p] ? producer_bit :
                                 trim_tail && provisional[p] ? owner_bit : '0;
        wire [7:0] set_mask = restart && producer_dep_pages[p] ? producer_bit : '0;
        always_ff @(posedge clk) if (!reset && !producer_reset)
            page_users[p] <= ((page_users[p] | add_mask) & ~clear_mask) | set_mask;
    end
    wire build_ready = build_active && producer_context == build_context &&
                       context_present[build_context] && !poisoned[build_context] &&
                       !context_frozen[build_context] &&
                       !(accept_render && render_context == build_context) &&
                       !producer_fresh && !producer_continue && !producer_reset && !reset;
    wire header_supported = modifier_header_isp[31:29] <= 3'd2 &&
                            modifier_header_isp[28:27] == 0 && modifier_header_clip == 0;
    wire [17:0] record_word = modifier_record_address[19:2];
    wire record_owned = modifier_record_address[22:20] == build_context &&
                        modifier_record_address[1:0] == 0 &&
                        // Leave nine further words for the committed record.
                        record_word <= 18'h3fff6 &&
                        (have_parameter_write && consecutive_parameter_words == 4'd10 &&
                         last_parameter_word == record_word + 18'd9) &&
                        (!have_last_record ||
                         (in_scope ? ({1'b0,last_record} + 19'd10) == {1'b0,record_word} :
                                     ({1'b0,last_record} + 19'd10) <= {1'b0,record_word}));
    wire boundary = modifier_header_valid || modifier_list_end;
    // A terminal header can own multiple complete triangles. Finalize
    // only upon the next accepted header/EOL. Empty terminal headers do
    // nothing, matching the native group loop's zero-count case.
    wire closes_scope = boundary && in_header && header_has_record &&
                        (header_mode == 1 || header_mode == 2);
    wire broken_event = (modifier_header_valid && modifier_list_end) ||
                        (modifier_header_valid && !header_supported) ||
                        (modifier_record_valid && (boundary || !in_header || !record_owned)) ||
                        (modifier_list_end && (!in_header || (in_scope && !closes_scope))) ||
                        (closes_scope && build_scope_count == 32);
    wire [5:0] next_scope_count = build_scope_count + 6'(closes_scope);
    wire fresh_ok = producer_fresh && !producer_continue && !producer_fault && !bin_write_valid &&
                    !(|(external_write_pages & producer_dep_pages)) && producer_dep_pages[producer_context];

    (* ramstyle = "M20K, no_rw_check" *) logic [36:0] scopes[256];
    logic [36:0] lookup_payload;
    logic read_pending, render_detached;
    logic [5:0] render_count;
    logic [7:0] render_pages;
    // A CPU can append background data to the completed scene. Ignore a
    // single linear write for this one sealed build only if it cannot
    // alias any of its ISP words or descending object pointer blocks.
    // Every other page user and every live render sees the full snoop.
    wire in_free_space = {1'b0,external_word[19:10]} < opb_floor &&
        (external_word[19:2] < first_parameter_word || external_word[19:2] > last_parameter_word);
    wire spare_write = external_single_word && external_write_pages == build_bit &&
        external_word[22:20] == build_context && in_free_space &&
        build_active && have_parameter_write && context_sealed[build_context] &&
        !context_frozen[build_context] && !(render_live && render_owner == build_context) &&
        !restart && !has_event && !producer_fault && !accept_render && !bin_write_valid;
    wire start_extra_collision = |(render_dep_pages & external_write_pages) ||
                                 (bin_write_valid && render_dep_pages[write_page]);
    // A live render owns its original pages until retirement. The claim
    // adds render_dep_pages at the same edge as the snapshot. Reusing the
    // same producer retires it, and a producer reset preserves its pages.
    wire render_page_kill = |(render_pages & external_write_pages) ||
                            (bin_write_valid && render_pages[write_page]);
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        render_live |-> render_page_kill == physical_kill[render_owner]);
`endif
    // TA reset clears producer metadata, not an already accepted raster snapshot.
    // A detached reader retains the producer page-owner bit until that context
    // is reused. Real VRAM writes and explicit same-context reuse still kill it.
    // Select the live owner's event permissions before the TA boundary
    // arrives. A header can also invalidate the current build directly.
    wire same_producer = producer_context == render_owner;
    wire owner_present = same_producer && context_present[render_owner];
    wire owner_frozen = owner_present && context_frozen[render_owner];
    wire header_hits_owner = owner_frozen || build_context == render_owner;
    wire selected_lost = render_page_kill ||
        (!render_detached && (!context_present[render_owner] || !context_sealed[render_owner])) ||
        (!producer_reset && ((owner_present && producer_fault) ||
         (same_producer && (producer_fresh || producer_continue)) ||
         (owner_frozen && (modifier_list_end || modifier_record_valid)) ||
         (header_hits_owner && modifier_header_valid)));
    assign render_valid = render_live && !selected_lost && !render_stop && !accept_render && !reset;
    assign render_scope_count = render_valid ? render_count : 6'd0;
    assign lookup_valid = read_pending && render_valid;
    assign lookup_start = lookup_valid ? {render_owner,lookup_payload[36:19],2'b00} : 23'd0;
    assign lookup_end = lookup_valid ? {render_owner,lookup_payload[18:1],2'b00} : 23'd0;
    assign lookup_exclude = lookup_valid && lookup_payload[0];
    wire lookup_fire = lookup_en && render_valid && {1'b0,lookup_index} < render_count;

    always_ff @(posedge clk) begin
        if (build_ready && closes_scope && !broken_event)
            scopes[{build_context,build_scope_count[4:0]}] <=
                {scope_start,last_record,header_mode == 2};
        if (build_ready && modifier_list_end && !broken_event)
            sealed_scope_count[build_context] <= next_scope_count;
        if (lookup_fire)
            lookup_payload <= scopes[{render_owner,lookup_index}];
    end

    always_ff @(posedge clk) begin
        if (reset || producer_reset) begin
            context_present<=0;
            context_sealed<=0;
            context_frozen<=0;
            have_last_record<=0;
            have_parameter_write<=0;
            consecutive_parameter_words<=0;
            build_active<=0;
            build_context<=0;
            in_header<=0;
            header_has_record<=0;
            in_scope<=0;
        end else begin
            for (int n=0; n<8; n++) if (poisoned[n] && !(spare_write && build_bit[n])) begin
                context_present[n]<=0;
                context_sealed[n]<=0;
            end
            if (render_claim) begin
                context_frozen[render_context]<=1;
                if (start_extra_collision) begin
                    context_present[render_context]<=0;
                    context_sealed[render_context]<=0;
                end
            end
            if (restart) begin
                build_context<=producer_context;
                build_active<=fresh_ok;
                context_present[producer_context]<=fresh_ok;
                context_sealed[producer_context]<=0;
                context_frozen[producer_context]<=0;
                build_scope_count<=0;
                have_last_record<=0;
                have_parameter_write<=0;
                consecutive_parameter_words<=0;
                in_header<=0;
                header_has_record<=0;
                in_scope<=0;
                opb_floor<=11'd1024;
            end else if (build_ready) begin
                if (bin_write_valid && !bin_write_parameter && bin_write_context == build_context &&
                    write_page == build_context && write_block < opb_floor)
                    opb_floor<=write_block;
                if (bin_write_valid && bin_write_parameter && bin_write_context == build_context) begin
                    if (!have_parameter_write) first_parameter_word<=bin_write_address[19:2];
                    last_parameter_word<=bin_write_address[19:2];
                    have_parameter_write<=1;
                    if (!have_parameter_write ||
                        ({1'b0,last_parameter_word} + 19'd1) != {1'b0,bin_write_address[19:2]})
                        consecutive_parameter_words<=1;
                    else if (consecutive_parameter_words != 4'd10)
                        consecutive_parameter_words<=consecutive_parameter_words+1'b1;
                end
                if (broken_event) begin
                    build_active<=0;
                    context_present[build_context]<=0;
                    context_sealed[build_context]<=0;
                end else begin
                    if (closes_scope) begin
                        build_scope_count<=next_scope_count;
                        in_scope<=0;
                    end
                    if (modifier_header_valid) begin
                        context_sealed[build_context]<=0;
                        in_header<=1;
                        header_has_record<=0;
                        header_mode<=modifier_header_isp[31:29];
                    end
                    if (modifier_record_valid) begin
                        if (!in_scope) scope_start<=record_word;
                        in_scope<=1;
                        last_record<=record_word;
                        have_last_record<=1;
                        header_has_record<=1;
                        consecutive_parameter_words<=0;
                    end
                    if (modifier_list_end) begin
                        context_sealed[build_context]<=1;
                        in_header<=0;
                        header_has_record<=0;
                        in_scope<=0; // only an empty open tail can reach this branch
                    end
                end
            end
        end
    end
    always_ff @(posedge clk) begin
        if (reset || render_stop) begin
            render_live<=0;
            render_detached<=0;
            render_owner<=0;
            read_pending<=0;
        end else if (accept_render) begin
            render_owner<=render_context;
            render_detached<=0;
            // Same-address seal and render-start cannot expose this read.
            // That producer boundary prevents the render from becoming live.
            render_count<=sealed_scope_count[render_context];
            for (int p=0; p<8; p++) begin
                render_pages[p] <= page_users[p][render_context] || render_dep_pages[p];
                provisional[p] <= p!=0 && render_dep_pages[p] && render_dep_pages[(p+7)%8] &&
                                  !page_users[p][render_context];
            end
            render_live<=context_present[render_context] && context_sealed[render_context] &&
                         !poisoned[render_context] && !start_extra_collision &&
                         !((producer_fresh || producer_continue) && producer_context == render_context) &&
                         !(boundary && build_context == render_context);
            read_pending<=0;
        end else begin
            if (trim_tail) render_pages <= render_pages & ~provisional;
            if (render_live && selected_lost) begin
                render_live<=0;
                render_detached<=0;
            end else if (producer_reset && render_live)
                render_detached<=1;
            read_pending<=lookup_fire;
        end
    end
endmodule
