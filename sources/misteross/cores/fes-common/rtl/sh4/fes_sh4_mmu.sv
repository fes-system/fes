// Translates P0/P3 requests selected by the CPU. Direct regions and the P4
// control-register addresses are decoded by the CPU before this interface.
module fes_sh4_mmu (
    input  logic        clk,
    input  logic        reset, preserve_fault,
    input  logic        request,
    output logic        ready,
    input  logic        instruction,
    input  logic        array_access,
    input  logic        tag_probe,
    input  logic        write,
    input  logic        quiet,
    input  logic        supervisor,
    input  logic        address_exception,
    input  logic [31:0] fault_address,
    input  logic [31:0] virtual_addr,
    output logic        response,
    output logic [31:0] physical_addr,
    output logic        cacheable,
    output logic        write_through,
    output logic [3:0]  fault,
    output logic        fault_free,
    output logic        enabled,
    output logic [7:0]  active_asid,
    output logic        sqmd,
    input  logic [3:0]  reg_select,
    input  logic        reg_write,
    input  logic [31:0] reg_wdata,
    output logic [31:0] reg_rdata,
    output logic [31:0] array_rdata,
    input  logic        ldtlb
);
`ifdef FES_DC_MMU_OFF
    // Keep the CCN interface and address-exception state. Firmware can
    // clear the TLB arrays during startup, but this build holds AT clear.
    logic [31:0] pteh, ptel, ttb, tea, mmucr;
    logic [3:0] ptea;
    logic response_pending;
    logic [31:0] tea_candidate, tea_retained;
    logic tea_pending;

    // As in the full MMU, sample the candidate unconditionally. Only
    // the pending bit needs the late alignment decision. The new TEA
    // is visible immediately and survives a fault-preserving reset.
    assign tea = tea_pending ? tea_candidate : tea_retained;

    assign enabled = 1'b0;
    assign active_asid = pteh[7:0];
    assign sqmd = mmucr[9];
    assign ready = !response_pending;
    assign response = response_pending;
    assign physical_addr = '0;
    assign cacheable = 1'b0;
    assign write_through = 1'b0;
    assign fault = '0;
    assign fault_free = 1'b1;
    assign array_rdata = '0;

    always_comb begin
        case (reg_select)
            0: reg_rdata = pteh;
            1: reg_rdata = ptel;
            2: reg_rdata = ttb;
            3: reg_rdata = tea;
            4: reg_rdata = mmucr;
            13: reg_rdata = {28'b0, ptea};
            default: reg_rdata = '0;
        endcase
    end

    always_ff @(posedge clk) begin
        tea_candidate <= fault_address;
        tea_pending <= !reset && address_exception;
        if (tea_pending)
            tea_retained <= tea_candidate;
        if (reset) begin
            response_pending <= 1'b0;
            if (!preserve_fault) begin
                pteh <= '0;
                tea_retained <= '0;
            end
            ptel <= '0;
            ttb <= '0;
            mmucr <= '0;
            ptea <= '0;
        end else begin
            response_pending <= ready && request && array_access;
            if (ready && reg_write) begin
                case (reg_select)
                    0: pteh <= reg_wdata & 32'hffff_fcff;
                    1: ptel <= reg_wdata & 32'h1fff_fdff;
                    2: ttb <= reg_wdata;
                    3: begin
                        tea_pending <= 1'b0;
                        tea_retained <= reg_wdata;
                    end
                    4: mmucr <= reg_wdata & 32'hfcfc_ff00;
                    13: ptea <= reg_wdata[3:0];
                    default: ;
                endcase
            end
        end
    end

    wire unused_translation = &{1'b0, instruction, tag_probe, write, quiet,
                                supervisor, virtual_addr, ldtlb};
`else
    typedef struct packed {
        logic [31:10] vpn;
        logic [28:10] ppn;
        logic [7:0] asid;
        logic [1:0] size;
        logic [1:0] prot;
        logic shared_page, cached, dirty, wt;
        logic [3:0] attributes;
    } entry_t;
    typedef struct packed {
        logic [31:10] vpn;
        logic [7:0] asid;
        logic [1:0] size;
        logic shared_page;
    } utlb_key_t;
    typedef struct packed {
        logic [28:10] ppn;
        logic [1:0] prot;
        logic cached, wt;
    } utlb_data_t;
    typedef enum logic [2:0] {IDLE, MATCH, GROUP, SELECT, RESULT, ARRAY_RESULT, RESPOND} state_t;
    localparam logic [3:0] MISS = 4'd5, MULTIPLE = 4'd6, PROTECTION = 4'd7, INITIAL_WRITE = 4'd8;

    state_t state;
`ifdef FES_DE25_MMU_CAM_M20K
    logic [31:0] wave_match;
    logic first_half, first_half_q, read_half, lookup_half, read_keys;
`else
    utlb_key_t utlb_key [0:63];
`endif
    (* ramstyle = "M20K" *) logic [29:0] utlb_key_address_ram [0:63];
    (* ramstyle = "M20K" *) logic [2:0] utlb_key_flags_ram [0:63];
    (* ramstyle = "M20K" *) utlb_data_t utlb_data [0:63];
    (* ramstyle = "M20K" *) logic [3:0] utlb_attributes [0:63];
    logic [63:0] utlb_dirty;
    entry_t itlb [0:3];
    logic [63:0] utlb_valid, umatch;
    logic [3:0] itlb_valid, imatch;
    logic [21:0] pteh_vpn;
    logic [7:0] asid;
    assign active_asid = asid;
    logic [28:0] ptel;
    logic [3:0] ptea;
    logic [31:0] ttb, tea, tea_candidate, tea_retained;
    logic tea_pending;
    logic [5:0] urc, urb, lrui;
    logic sv;

    logic [31:0] va, array_wdata;
    logic [31:10] comparison_vpn;
    logic array_active, associative, indexed, unified, data_array, data_array_two, array_valid;
    logic [5:0] uindex;
    logic [1:0] iindex;
    logic fetch, store, privileged, suppress_fault_state, probing;
    logic [7:0] group_hit, group_multi;
    logic [2:0] group_way [0:7];
    logic [5:0] uway;
    logic load_utlb, write_utlb_array, write_key_address;
    logic [5:0] queued_utlb_index;
    logic queued_address_write, queued_data_write, queued_attribute_write;
    logic [29:0] queued_key_address;
    logic [2:0] queued_key_flags;
    utlb_data_t queued_data;
    logic [3:0] queued_attributes;
    logic selected_utlb, selected_utlb_hit, selected_dirty;
    utlb_key_t selected_key;
    utlb_data_t selected_data;
    logic [3:0] selected_attributes;
    entry_t ientry, selected_i, selected_u, selected;
    logic [1:0] iway, victim, selected_way;
    logic ihit, found, multiple, use_utlb;
    logic [3:0] result_fault;
    logic permission_denied;

    function automatic logic page_matches(input logic [31:10] vpn, addr,
                                          input logic [1:0] page_size,
                                          input logic [7:0] entry_asid, current_asid,
                                          input logic ignore_asid);
        return addr[31:20] == vpn[31:20] &&
               (page_size == 3 || addr[19:16] == vpn[19:16]) &&
               (page_size >= 2 || addr[15:12] == vpn[15:12]) &&
               (page_size != 0 || addr[11:10] == vpn[11:10]) &&
               (ignore_asid || current_asid == entry_asid);
    endfunction

    function automatic logic [5:0] touch(input logic [5:0] old, input logic [1:0] way);
        case (way)
            0: return old & 6'b000111;
            1: return (old & 6'b011001) | 6'b100000;
            2: return (old & 6'b101010) | 6'b010100;
            3: return (old & 6'b110100) | 6'b001011;
        endcase
    endfunction

    always_comb begin
        casez (lrui)
            6'b111???: victim = 0;
            6'b0??11?: victim = 1;
            6'b?0?0?1: victim = 2;
            default: victim = 3;
        endcase
        ientry = '0;
        iway = '0;
        for (int i = 0; i < 4; i++) begin
            if (imatch[i]) begin
                ientry |= itlb[i];
                iway |= 2'(i);
            end
        end
        // If more than one entry matches, the multiple-hit check discards the payload.
        uway = '0;
        for (int i = 0; i < 8; i++)
            if (group_hit[i])
                uway |= {3'(i), group_way[i]};
    end

    always_comb begin
        case (reg_select)
            0: reg_rdata = {pteh_vpn, 2'b00, asid};
            1: reg_rdata = {3'b000, ptel};
            2: reg_rdata = ttb;
            3: reg_rdata = tea;
            4: reg_rdata = {lrui, 2'b0, urb, 2'b0, urc, sqmd, sv, 7'b0, enabled};
            13: reg_rdata = {28'b0, ptea};
            default: reg_rdata = 32'b0;
        endcase
    end

    assign ready = state == IDLE;
    assign indexed = array_active && !associative;
    assign unified = va[26];
    assign data_array = va[24];
    assign data_array_two = va[23];
    assign uindex = va[13:8];
    assign iindex = va[9:8];
    assign response = state == RESPOND;
    assign ihit = fetch && |imatch;
    assign permission_denied = (!privileged && !selected.prot[1]) || (store && !selected.prot[0]);
    assign result_fault = multiple ? MULTIPLE : !found ? MISS : probing ? 4'b0 :
                          permission_denied ? PROTECTION : store && !selected.dirty ? INITIAL_WRITE : 4'b0;

    // Only the match keys and dirty bits need parallel access. Reduce the
    // registered matches to an index for the payload RAMs on the SELECT
    // edge. RESULT still checks permissions on the original cycle.
    assign load_utlb = state == IDLE && !reg_write && ldtlb;
    assign write_utlb_array = state == ARRAY_RESULT && !associative && store && unified && data_array;
    assign write_key_address = state == ARRAY_RESULT && !associative && store && unified && !data_array;
    assign selected_u = selected_utlb_hit ? {
        selected_key.vpn, selected_data.ppn, selected_key.asid, selected_key.size,
        selected_data.prot, selected_key.shared_page, selected_data.cached,
        selected_dirty, selected_data.wt, selected_attributes
    } : '0;
    assign selected = selected_utlb ? selected_u : selected_i;

    // Publish the CPU fault address on the original edge without using the
    // late exception decision to enable a 32-bit register. A newer MMU or
    // register write still wins on the same edge.
    assign tea = tea_pending ? tea_candidate : tea_retained;
    always_ff @(posedge clk)
        tea_candidate <= fault_address;

    always_ff @(posedge clk) begin
        // After LDTLB, a new request must pass through IDLE before MATCH.
        // An indexed write has a RESPOND edge before another request. In
        // both cases the queued write reaches the arrays before any reader.
        // Finish a previously accepted write even if reset now invalidates
        // the entries, since indexed reads may still return invalid payloads.
        queued_address_write <= !reset && (load_utlb || write_key_address);
        queued_data_write <= !reset && (load_utlb || (write_utlb_array && !data_array_two));
        queued_attribute_write <= !reset && (load_utlb || (write_utlb_array && data_array_two));
        // The write masks alone carry the late CPU qualification. IDLE is
        // sufficient to choose the LDTLB data source for a live write.
        queued_utlb_index <= ready ? urc : uindex;
`ifdef FES_DE25_MMU_CAM_M20K
        // Indexed writes have already read the raw key in SELECT,
        // including for an invalid entry. Preserve the untouched fields so
        // the comparison copy can use one full-word write instead of bytes.
        queued_key_address <= ready ? {pteh_vpn, asid} :
                              data_array ? {selected_key.vpn, selected_key.asid} :
                                           {array_wdata[31:10], array_wdata[7:0]};
        queued_key_flags <= ready ? {ptel[7], ptel[4], ptel[1]} :
                            data_array ? {array_wdata[7], array_wdata[4], array_wdata[1]} :
                                         {selected_key.size, selected_key.shared_page};
`else
        queued_key_address <= ready ? {pteh_vpn, asid} : {array_wdata[31:10], array_wdata[7:0]};
        queued_key_flags <= ready ? {ptel[7], ptel[4], ptel[1]} : {array_wdata[7], array_wdata[4], array_wdata[1]};
`endif
        queued_data <= ready ? {ptel[28:10], ptel[6:5], ptel[3], ptel[0]} :
                               {array_wdata[28:10], array_wdata[6:5], array_wdata[3], array_wdata[0]};
        queued_attributes <= ready ? ptea : array_wdata[3:0];

        if (queued_address_write) begin
`ifndef FES_DE25_MMU_CAM_M20K
            {utlb_key[queued_utlb_index].vpn, utlb_key[queued_utlb_index].asid} <= queued_key_address;
`endif
            utlb_key_address_ram[queued_utlb_index] <= queued_key_address;
        end
        if (queued_data_write) begin
`ifndef FES_DE25_MMU_CAM_M20K
            {utlb_key[queued_utlb_index].size, utlb_key[queued_utlb_index].shared_page} <= queued_key_flags;
`endif
            utlb_key_flags_ram[queued_utlb_index] <= queued_key_flags;
            utlb_data[queued_utlb_index] <= queued_data;
        end
        if (queued_attribute_write)
            utlb_attributes[queued_utlb_index] <= queued_attributes;
        if (state == SELECT) begin
            selected_data <= utlb_data[uway];
            selected_attributes <= utlb_attributes[uway];
            selected_key <= {utlb_key_address_ram[uway], utlb_key_flags_ram[uway]};
            selected_dirty <= utlb_dirty[uway];
        end
    end
`ifdef FES_DE25_MMU_CAM_M20K
    // Start the first key read on the request acceptance edge. A
    // pending LDTLB or array write can retire on this edge. Read the other
    // half first, then read the written half on MATCH. No comparison RAM
    // sees a read and write of the same word. Comparisons occupy MATCH
    // and GROUP, leaving SELECT to read the separate indexed key and data.
    assign first_half = (queued_address_write || queued_data_write) && !queued_utlb_index[5];
    assign read_half = state == MATCH ? !first_half_q : first_half;
    assign lookup_half = state == MATCH ? first_half_q : !first_half_q;
    assign read_keys = state == IDLE || state == MATCH;
    always_ff @(posedge clk)
        if (state == IDLE)
            first_half_q <= first_half;
    for (genvar lane = 0; lane < 32; lane++) begin : cam_lane
        utlb_key_t key;
        wire lane_write = (queued_address_write || queued_data_write) &&
                          queued_utlb_index[4:0] == 5'(lane);
        fes_sh4_mmu_cam_m20k keys (
            .clk, .write_enable(lane_write), .write_half(queued_utlb_index[5]),
            .write_word({queued_key_address, queued_key_flags}),
            .read_enable(read_keys), .read_half, .read_word(key)
        );
        assign wave_match[lane] = indexed ?
            unified && uindex == {lookup_half,5'(lane)} :
            utlb_valid[{lookup_half,5'(lane)}] &&
                page_matches(key.vpn, comparison_vpn, key.size, key.asid, asid,
                             key.shared_page || (sv && privileged));
    end

`endif

`ifdef FES_DE25_MMU_CAM_M20K
    for (genvar bank = 0; bank < 4; bank++) begin : banks
        wire [7:0] mask = wave_match[bank * 8 +: 8];
        logic [2:0] way;
        // A multiple match is two hits in either half, or one in each.
        wire [3:0] lo = mask[3:0], hi = mask[7:4];
        wire many = |(lo & (lo - 4'd1)) || |(hi & (hi - 4'd1)) || ((|lo) && (|hi));
`else
    for (genvar bank = 0; bank < 8; bank++) begin : banks
        logic [7:0] mask;
        logic [2:0] way;
        assign mask = umatch[bank * 8 +: 8];
`endif
        always_comb begin
            way = '0;
            for (int i = 0; i < 8; i++)
                if (mask[i])
                    way |= 3'(i);
        end
`ifdef FES_DE25_MMU_CAM_M20K
        always_ff @(posedge clk) begin
            if ((state == MATCH || state == GROUP) && !lookup_half) begin
                group_way[bank] <= way;
                group_hit[bank] <= |mask;
                group_multi[bank] <= many;
            end
            if ((state == MATCH || state == GROUP) && lookup_half) begin
                group_way[bank+4] <= way;
                group_hit[bank+4] <= |mask;
                group_multi[bank+4] <= many;
            end
        end
`else
        always_ff @(posedge clk) if (state == GROUP) begin
            group_way[bank] <= way;
            group_hit[bank] <= |mask;
            group_multi[bank] <= |(mask & (mask - 8'd1));
        end
`endif
    end

    always_ff @(posedge clk) begin
        // IDLE is the only edge that can enter MATCH. Capture the request
        // payload there without distributing reset or the CPU's request
        // qualification to these registers. The state transition below
        // remains the authority, and all later states retain the payload.
        if (state == IDLE) begin
            va <= virtual_addr;
            comparison_vpn <= array_access ? reg_wdata[31:10] : virtual_addr[31:10];
            array_wdata <= reg_wdata;
            array_active <= array_access;
            associative <= array_access && write && virtual_addr[26] &&
                           !virtual_addr[24] && virtual_addr[7];
            fetch <= instruction;
            probing <= tag_probe;
            store <= write;
            suppress_fault_state <= quiet;
            privileged <= supervisor;
        end
        tea_pending <= !reset && address_exception;
        if (tea_pending)
            tea_retained <= tea_candidate;
        if (reset) begin
            state <= IDLE;
            utlb_valid <= '0;
            itlb_valid <= '0;
            if (!preserve_fault) begin
                pteh_vpn <= '0;
                asid <= '0;
                tea_retained <= '0;
            end
            ptel <= '0;
            ptea <= '0;
            ttb <= '0;
            urc <= '0;
            urb <= '0;
            lrui <= '0;
            sv <= 1'b0;
            sqmd <= 1'b0;
            enabled <= 1'b0;
        end else begin
            case (state)
                IDLE: begin
                    if (reg_write) begin
                        case (reg_select)
                            0: {pteh_vpn, asid} <= {reg_wdata[31:10], reg_wdata[7:0]};
                            1: ptel <= {reg_wdata[28:10], 1'b0, reg_wdata[8:0]};
                            2: ttb <= reg_wdata;
                            3: begin
                                tea_pending <= 1'b0;
                                tea_retained <= reg_wdata;
                            end
                            4: begin
                                {lrui, urb, urc} <= {reg_wdata[31:26], reg_wdata[23:18], reg_wdata[15:10]};
                                {sqmd, sv, enabled} <= {reg_wdata[9:8], reg_wdata[0]};
                                if (reg_wdata[2]) begin
                                    utlb_valid <= '0;
                                    itlb_valid <= '0;
                                end
                            end
                            13: ptea <= reg_wdata[3:0];
                            default: ;
                        endcase
                    end else if (ldtlb) begin
                        utlb_dirty[urc] <= ptel[2];
                        utlb_valid[urc] <= ptel[8];
                    end else if (request) begin
                        state <= MATCH;
                    end
                end
                MATCH: begin
                    // The array cannot change between acceptance and MATCH.
                    // Use the registered address instead of fanning out the
                    // incoming address into a second indexed lookup.
                    if (array_active)
                        array_valid <= unified ? utlb_valid[uindex] : itlb_valid[iindex];
`ifndef FES_DE25_MMU_CAM_M20K
                    for (int i = 0; i < 64; i++)
                        umatch[i] <= indexed ? unified && uindex == 6'(i) :
                                     utlb_valid[i] && page_matches(utlb_key[i].vpn, comparison_vpn, utlb_key[i].size,
                                                 utlb_key[i].asid, asid, utlb_key[i].shared_page || (sv && privileged));
`endif
                    for (int i = 0; i < 4; i++)
                        imatch[i] <= indexed ? !unified && iindex == 2'(i) :
                                     itlb_valid[i] && page_matches(itlb[i].vpn, comparison_vpn, itlb[i].size,
                                                 itlb[i].asid, asid, itlb[i].shared_page || (sv && privileged));
`ifdef FES_DE25_MMU_CAM_M20K
                    if (lookup_half) umatch[63:32] <= wave_match;
                    else umatch[31:0] <= wave_match;
`endif
                    state <= GROUP;
                end
`ifdef FES_DE25_MMU_CAM_M20K
                GROUP: begin
                    if (lookup_half) umatch[63:32] <= wave_match;
                    else umatch[31:0] <= wave_match;
                    state <= SELECT;
                end
`else
                GROUP: state <= SELECT;
`endif
                SELECT: begin
                    use_utlb <= !ihit && !(probing && fetch);
                    selected_utlb <= !ihit && !(indexed && !unified);
                    selected_utlb_hit <= |group_hit;
                    selected_i <= ientry;
                    selected_way <= ihit ? iway : victim;
                    found <= ihit || (!(probing && fetch) && |group_hit);
                    multiple <= (ihit || (probing && fetch)) ? |(imatch & (imatch - 4'd1)) :
                                |group_multi || |(group_hit & (group_hit - 8'd1));
                    state <= array_active ? ARRAY_RESULT : RESULT;
                end
                RESULT: begin
                    physical_addr <= {3'b0, selected.ppn[28:20],
                                      selected.size < 3 ? selected.ppn[19:16] : va[19:16],
                                      selected.size < 2 ? selected.ppn[15:12] : va[15:12],
                                      selected.size == 0 ? selected.ppn[11:10] : va[11:10], va[9:0]};
                    cacheable <= selected.cached;
                    write_through <= selected.wt;
                    fault <= result_fault;
                    // Sample the response predicate with its fault payload
                    // so stage and write enables need no code reduction.
                    fault_free <= !multiple && found && (probing || (!permission_denied && (!store || selected.dirty)));
                    if (use_utlb)
                        urc <= urb != 0 && urc + 6'd1 == urb ? 6'd0 : urc + 6'd1;
                    if (result_fault != 0 && (!suppress_fault_state || (probing && multiple))) begin
                        tea_pending <= 1'b0;
                        tea_retained <= va;
                        pteh_vpn <= va[31:10];
                    end
                    if (fetch && found && !multiple && !probing) begin
                        lrui <= touch(lrui, selected_way);
                        if (use_utlb) begin
                            itlb[selected_way] <= selected;
                            itlb_valid[selected_way] <= 1'b1;
                        end
                    end
                    state <= RESPOND;
                end
                ARRAY_RESULT: begin
                    fault <= 4'b0;
                    fault_free <= !associative || !multiple;
                    if (associative) begin
                        if (multiple) begin
                            fault <= MULTIPLE;
                            tea_pending <= 1'b0;
                            tea_retained <= va;
                            pteh_vpn <= comparison_vpn;
                        end else begin
                            for (int i = 0; i < 64; i++) begin
                                if (umatch[i]) begin
                                    utlb_dirty[i] <= array_wdata[9];
                                    utlb_valid[i] <= array_wdata[8];
                                end
                            end
                            for (int i = 0; i < 4; i++) begin
                                if (imatch[i]) begin
                                    itlb_valid[i] <= array_wdata[8];
                                    if (found)
                                        itlb[i] <= selected;
                                end
                            end
                        end
                    end else if (store) begin
                        if (!data_array) begin
                            if (unified) begin
                                {utlb_dirty[uindex], utlb_valid[uindex]} <= array_wdata[9:8];
                            end else begin
                                {itlb[iindex].vpn, itlb[iindex].asid} <= {array_wdata[31:10], array_wdata[7:0]};
                                itlb_valid[iindex] <= array_wdata[8];
                            end
                        end else if (data_array_two) begin
                            if (!unified)
                                itlb[iindex].attributes <= array_wdata[3:0];
                        end else if (unified) begin
                            {utlb_valid[uindex], utlb_dirty[uindex]} <= {array_wdata[8], array_wdata[2]};
                        end else begin
                            {itlb[iindex].ppn, itlb_valid[iindex], itlb[iindex].size,
                             itlb[iindex].prot[1], itlb[iindex].cached, itlb[iindex].shared_page} <=
                                {array_wdata[28:10], array_wdata[8:7], array_wdata[4],
                                 array_wdata[6], array_wdata[3], array_wdata[1]};
                        end
                    end else begin
                        if (!data_array)
                            array_rdata <= {selected.vpn, unified && selected.dirty, array_valid, selected.asid};
                        else if (data_array_two)
                            array_rdata <= {28'b0, selected.attributes};
                        else
                            array_rdata <= {3'b0, selected.ppn, 1'b0, array_valid,
                                            selected.size[1], selected.prot[1], unified && selected.prot[0],
                                            selected.size[0], selected.cached, unified && selected.dirty,
                                            selected.shared_page, unified && selected.wt};
                    end
                    state <= RESPOND;
                end
                RESPOND: state <= IDLE;
                default: state <= IDLE;
            endcase
        end
    end
`endif
endmodule

`ifdef FES_DE25_MMU_CAM_M20K
// One 33-bit logical key per half in the Agilex 5 diagnostic path.
/* verilator lint_off DECLFILENAME */
module fes_sh4_mmu_cam_m20k (
    input logic clk, write_enable, write_half,
    input logic [32:0] write_word,
    input logic read_enable, read_half,
    output logic [32:0] read_word
);
    /* verilator lint_on DECLFILENAME */
    /* verilator lint_off PINCONNECTEMPTY */
    altsyncram #(
        .intended_device_family("Agilex 5"), .ram_block_type("M20K"),
        .operation_mode("DUAL_PORT"), .lpm_type("altsyncram"),
        .width_a(33), .widthad_a(1), .numwords_a(2), .width_byteena_a(1),
        .width_b(33), .widthad_b(1), .numwords_b(2), .width_byteena_b(1),
        .address_reg_b("CLOCK0"), .rdcontrol_reg_b("CLOCK0"),
        .outdata_reg_a("UNREGISTERED"), .outdata_reg_b("UNREGISTERED"),
        .outdata_aclr_a("NONE"), .outdata_aclr_b("NONE"),
        .clock_enable_input_a("BYPASS"), .clock_enable_input_b("BYPASS"),
        .clock_enable_output_a("BYPASS"), .clock_enable_output_b("BYPASS"),
        .power_up_uninitialized("TRUE"), .read_during_write_mode_mixed_ports("DONT_CARE")
    ) ram (
        .clock0(clk), .clock1(1'b1),
        .address_a(write_half), .data_a(write_word), .wren_a(write_enable), .rden_a(1'b0), .q_a(),
        .address_b(read_half), .data_b(33'd0), .wren_b(1'b0), .rden_b(read_enable), .q_b(read_word),
        .aclr0(1'b0), .aclr1(1'b0), .addressstall_a(1'b0), .addressstall_b(1'b0),
        .byteena_a(1'b1), .byteena_b(1'b1),
        .clocken0(1'b1), .clocken1(1'b1), .clocken2(1'b1), .clocken3(1'b1), .eccstatus()
    );
    /* verilator lint_on PINCONNECTEMPTY */
`ifdef VERILATOR
    always_ff @(posedge clk)
        assert (!(write_enable && read_enable && write_half == read_half))
            else $fatal(1, "CAM hard-RAM mixed-port address collision");
`endif
endmodule
`endif
