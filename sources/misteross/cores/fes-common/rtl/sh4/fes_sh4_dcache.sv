// 16 KiB direct-mapped operand cache with serialized refills and write-backs.
module fes_sh4_dcache #(parameter bit STREAM_WRAM_REFILL = 0) (
    input  logic        clk,
    input  logic        reset,
    input  logic        invalidate_all,
    input  logic        prepare,
    input  logic [13:2] step_index,
    input  logic        allow_early_load,
    output logic        early_load,
    input  logic        allow_early_store,
    output logic        early_store,
    output logic        prepared_match,
    output logic [31:0] prepared_word,
    input  logic        request,
    output logic        ready,
    input  logic [31:2] address,
    input  logic [13:2] index,
    input  logic        array_access,
    input  logic        array_data,
    input  logic        array_assoc,
    input  logic        address_cacheable,
    input  logic        address_copyback,
    input  logic        purge_before_read,
    input  logic [1:0]  maintenance,
    input  logic        allocate_without_read,
    input  logic [3:0]  wstrb,
    input  logic [31:0] wdata,
    output logic        complete, critical_word,
    output logic [31:0] rdata,
    output logic        bus_request,
    output logic        bus_writeback, bus_read_line,
    input  logic        bus_ready,
    output logic [31:0] bus_address,
    output logic [3:0]  bus_wstrb,
    output logic [31:0] bus_wdata,
    output logic [14:0] bus_preview,
    output logic [223:0] bus_victim,
    input  logic        sq_collect,
    input  logic [31:0] sq_payload,
    input  logic        bus_response, bus_r_last, bus_double,
    input  logic [31:0] bus_second,
    input  logic [31:0] bus_rdata
);
    typedef enum logic [3:0] {IDLE, CHECK, WB_READ, WB_SEND, REQUEST, REPLY, UPDATE, ALLOCATE, ARRAY_WRITE, DONE} state_t;

    state_t state;
    (* ramstyle = "M20K" *) logic [21:0] tags [0:511];
    // Only the coarse mask is reset. A first update of an unseen group
    // starts from a zero word, so stale RAM cannot revive other lines.
    (* ramstyle = "MLAB, no_rw_check" *) logic [15:0] metadata_groups [0:31];
    logic [31:0] metadata_group_live;
    logic metadata_group_live_q, metadata_saved_written;
    logic [15:0] metadata_group_q, metadata_group_next;
    logic metadata_write, finish_store;
    logic forward_dirty, forward_word;
    assign metadata_write = !reset && !invalidate_all && !finish_store && (write_valid || write_dirty);
    // Capture the lane with the lookup. The live group and the
    // valid RAM still decide whether the selected line can be reused.
    // Encode lane zero with a cleared register just like saved_index.
    (* preserve *) logic [15:0] saved_lane_bits;
    wire [15:0] saved_lane = saved_lane_bits ^ 16'h0001;
    assign metadata_group_next = (metadata_group_live_q ? metadata_group_q : '0) |
                                 saved_lane;
    assign metadata_present_q = metadata_group_live_q && |(metadata_group_q & saved_lane);
    (* ramstyle = "M20K, no_rw_check" *) logic valid_lines [0:511];
    (* ramstyle = "M20K, no_rw_check" *) logic dirty_lines [0:511];
    logic metadata_present_q, line_valid_raw, line_dirty_raw;
    logic write_valid, write_dirty, valid_value, dirty_value;
    logic [31:2] saved_addr;
    logic [13:2] saved_index;
    logic saved_array, saved_data_array, saved_assoc, array_tag_write;
    logic [3:0] saved_wstrb;
    logic [31:0] saved_wdata, word_q;
    logic [21:0] tag_q;
    logic [2:0] line_word;
    logic [7:0] allocation_payload_word;
    logic lookup, prepared, line_valid_q, line_dirty_q, use_cache, copyback, purge, hit, alias_hit, store_hit;
    logic write_access, fills_line, discard_line, write_back;
    logic [1:0] line_maintenance;
    logic allocate, maintenance_hit, allocate_word, last_allocate;
    logic refill, last_refill, store_complete, line_streaming;
    logic [11:0] ram_read_addr, ram_write_addr;
    logic [31:0] ram_write_data;
    logic [3:0] ram_write_mask;

    assign line_valid_q = metadata_present_q && line_valid_raw;
    assign line_dirty_q = metadata_present_q && (forward_dirty || line_dirty_raw);
    assign ready = state == IDLE;
    assign complete = state == DONE;
    // A prepared request consumes the previous lookup. A confirmed
    // resident hit leaves the RAM read port free for an independent
    // successor. On a miss keep the old victim, tag and metadata until
    // completion. The first request without a preparation owns the port.
    wire use_prep = prepare && (!request || prepared);
    // A preparation outside an active request uses the normal index.
    // Only a prepared request can select the stepped successor.
    wire [13:2] prep_index = request ? step_index : index;
    (* keep *) wire step_lookup = request && prepare && prepared;
    wire [13:2] lookup_index = step_lookup ? step_index : index;
    // Check permission for the next preparation in parallel with
    // the tag. A miss must retain the saved index of the older request.
    (* keep *) wire lookup_without_hit = ready &&
        ((request && !prepared) || (use_prep && !request));
    (* keep *) wire lookup_if_hit = ready && use_prep && request &&
        address_cacheable && !array_access && maintenance == 0 &&
        (wstrb == 0 ? allow_early_load : (allow_early_store && address_copyback));
    // Compare the physical tag in two independent halves. Qualify
    // the two consumers in parallel so the lookup enable need not
    // pass through the CPU's hit output. A miss still holds its index.
    (* keep *) wire tag_upper = tag_q[21:11] == address[31:21];
    (* keep *) wire tag_lower = tag_q[10:0] == address[20:10];
    (* keep *) wire may_reuse = prepared && line_valid_q;
    (* keep *) wire may_continue = lookup_if_hit && may_reuse;
    assign lookup = lookup_without_hit || (may_continue && tag_upper && tag_lower);
    assign prepared_match = may_reuse && tag_upper && tag_lower;
`ifdef VERILATOR
    always @(posedge clk) if (!reset) begin
        assert (saved_lane == (16'b1 << saved_index[8:5]));
        assert (metadata_present_q == (metadata_group_live_q && metadata_group_q[saved_index[8:5]]));
        assert (prepared_match == (prepared && line_valid_q && tag_q == address[31:10]));
        assert (lookup == (lookup_without_hit || (lookup_if_hit && prepared_match)));
    end
`endif
    wire prepared_hit = prepared_match && address_cacheable && !array_access && maintenance == 0;
    // A prepared clean miss already has the victim metadata. Only
    // normal line fills can bypass CHECK. Cold metadata and tags are
    // updated through the same strobes as the ordinary check.
    wire clean_fill = STREAM_WRAM_REFILL && prepared && address_cacheable &&
                      !array_access && maintenance == 0 && !allocate_without_read &&
                      !purge_before_read && (wstrb == 0 || address_copyback) &&
                      !(line_valid_q && line_dirty_q);
    assign early_load = request && ready && allow_early_load && prepared_hit && wstrb == 0;
    // A prepared resident copy-back store needs no external request.
    // During retirement the next instruction can read the other RAM
    // port. A hit never changes the tag, valid or presence bit. Suppress
    // the redundant presence write and bypass both possible collisions
    // explicitly, independent of the RAM's read-during-write behaviour.
    // The first word of a pair still goes through UPDATE / DONE.
    assign early_store = request && ready && allow_early_store && prepared_hit &&
                         address_copyback && |wstrb;
    // A store retires from its confirmed hit. Keep its write address
    // alongside the data and mask, independent of the next preparation.
    // RAW at distance one needs that pending store. Distance two sees
    // a mixed-port collision, so retain the merged word through that
    // read too. Newer data always takes precedence for the same index.
    logic [13:2] store_index;
    logic [31:0] retired_data;
    logic retired_dirty;
    logic [3:0] retired_match;
    logic retired_store, held_dirty, held_forward;
    // A prepared store hit consumes saved_index. If prepare is set,
    // the same edge also installs prep_index. Otherwise the saved
    // address holds. Compare the two addresses on that edge so the
    // following load can select the merged bytes immediately.
    logic store_same_line, store_same_word;
    always_ff @(posedge clk) begin
        store_same_line <= !prepare || prep_index[13:5] == saved_index[13:5];
        store_same_word <= !prepare || prep_index == saved_index;
    end
    wire pending_line = finish_store && store_same_line;
    wire pending_word = finish_store && store_same_word;
`ifdef VERILATOR
    always @(posedge clk) if (!reset && !invalidate_all) begin
        if (early_store)
            assert (lookup == prepare && (!lookup || lookup_index == prep_index));
        assert (pending_line == (finish_store && store_index[13:5] == saved_index[13:5]));
        assert (pending_word == (finish_store && store_index == saved_index));
    end
`endif
    wire [13:2] update_index = finish_store ? store_index : saved_index;
    always_ff @(posedge clk) begin
        finish_store <= !reset && !invalidate_all && early_store;
        if (early_store)
            store_index <= saved_index;
        // Capture each three-bit equality at the RAM read. Combine the
        // four groups when using the data, the upper three for dirty.
        // On a stall keep the previous read and add any newer conflict.
        if (lookup) begin
            retired_store <= finish_store;
            retired_match[3] <= store_index[13:11] == lookup_index[13:11];
            retired_match[2] <= store_index[10:8] == lookup_index[10:8];
            retired_match[1] <= store_index[7:5] == lookup_index[7:5];
            retired_match[0] <= store_index[4:2] == lookup_index[4:2];
        end
        held_dirty <= !lookup && (pending_line || held_dirty);
        held_forward <= !lookup && (pending_word || held_forward);
    end
    assign retired_dirty = held_dirty || (retired_store && &retired_match[3:1]);
    assign forward_word = held_forward || (retired_store && &retired_match);
    assign forward_dirty = pending_line || retired_dirty;
`ifdef VERILATOR
    logic check_dirty, check_forward, check_valid;
    always @(posedge clk) begin
        if (check_valid) begin
            assert (forward_word == check_forward);
            assert (retired_dirty == check_dirty);
        end
        check_dirty <= lookup ? finish_store && store_index[13:5] == lookup_index[13:5] :
                                pending_line || check_dirty;
        check_forward <= lookup ? finish_store && store_index == lookup_index :
                                  pending_word || check_forward;
        check_valid <= !reset && !invalidate_all && (lookup || check_valid);
    end
`endif

    // A prepared hit can open the port for the next lookup late in
    // this cycle. Sample the data unconditionally and let only one
    // enable bit wait for that decision. On a pause, keep the last
    // selected word through CHECK, even across a different store.
    logic [31:0] recent_data, held_data;
    logic retain_word;
    always_ff @(posedge clk) begin
        recent_data <= rdata;
        retain_word <= lookup || pending_word;
        if (retain_word)
            held_data <= recent_data;
    end
    assign retired_data = retain_word ? recent_data : held_data;
`ifdef VERILATOR
    logic [31:0] expected_retired;
    always @(posedge clk) begin
        if (lookup || pending_word)
            expected_retired <= rdata;
        if (!reset && !invalidate_all && forward_word)
            assert (retired_data == expected_retired);
    end

    always @(posedge clk) if (!reset && !invalidate_all) begin
        if (finish_store)
            assert (state == IDLE && write_dirty && dirty_value &&
                    !write_valid && !metadata_write && |saved_wstrb);
        if (early_store)
            assert (metadata_present_q && line_valid_raw && prepared_match &&
                    address_copyback && !early_load);
        if (request && ready && prepared && !early_load && !early_store)
            assert (!lookup);
    end
`endif
    assign hit = line_valid_q && tag_q == saved_addr[31:10];
    // Direct P1/P2 aliases and translated physical addresses can name the same
    // external memory. P4 device addresses retain their full tags.
    assign alias_hit = hit || (line_valid_q && tag_q[21:19] != 3'b111 &&
                               saved_addr[31:29] != 3'b111 && tag_q[18:0] == saved_addr[28:10]);
    assign write_access = saved_wstrb != 0;
    assign fills_line = use_cache && (!write_access || copyback);
    assign discard_line = !hit && fills_line ||
                          (!use_cache && (write_access || (alias_hit && purge))) ||
                          (use_cache && !hit && alias_hit);
    assign write_back = line_valid_q && line_dirty_q &&
                        ((!use_cache && alias_hit) || discard_line);

    assign maintenance_hit = use_cache && alias_hit;
    assign allocate_word = state == ALLOCATE;
    assign last_allocate = allocate_word && line_word == 3'd6;

    // The target already has a whole 32-byte physical WRAM beat. Opt in
    // only for a cacheable external work-RAM refill at its aligned start.
    wire refill_request = STREAM_WRAM_REFILL && state == REQUEST && fills_line &&
                          saved_addr[28:26] == 3'b011 && line_word == 0;
`ifdef FES_DC_WRAM_WRITE_GATHER
    // Qualify the original victim tag. Maintenance, aliases, array writes and
    // TAS still publish individual ordered stores.
    logic capacity_victim;
    wire line_victim = STREAM_WRAM_REFILL && capacity_victim;
    // The aligned target has the same five low line bits as the
    // evicted line. Reads never speculate on aliases or maintenance.
    always_ff @(posedge clk) if (sq_collect)
        bus_preview <= 0;
    else if (state == WB_READ)
        bus_preview <= {line_victim && !allocate && saved_addr[28:26] == 3'b011 &&
                         saved_addr[23:10] != tag_q[13:0], saved_addr[23:10]};
    wire gather_line = !saved_array && line_maintenance == 0 && !purge &&
                       fills_line && !alias_hit && tag_q[21:19] != 3'b111 &&
                       tag_q[18:16] == 3'b011;
    always_ff @(posedge clk)
        if (state == CHECK)
            capacity_victim <= gather_line;
    assign bus_read_line = refill_request || (STREAM_WRAM_REFILL && bus_writeback && capacity_victim);
`else
    assign bus_preview = '0;
    wire line_victim = 0, gather_line = 0;
    assign bus_read_line = refill_request;
`endif
    // WB_READ fixes the victim beat and its destination before WB_SEND.
    // Hold that decision through stalls. The final grant still owns the
    // counter, tag updates and transition into MOVCA allocation.
    logic wb_allocate, wb_invalidate;
    always_ff @(posedge clk)
        if (state == WB_READ) begin
            wb_allocate <= (line_victim || line_word == 3'd7) && !saved_array &&
                           line_maintenance == 0 && allocate;
            wb_invalidate <= (line_victim || line_word == 3'd7) &&
                             (line_maintenance == 0 || line_maintenance[0]);
        end

    assign bus_writeback = state == WB_SEND;
    assign bus_request = state == REQUEST || bus_writeback;
    assign bus_address = bus_writeback ? {tag_q, saved_addr[9:5], line_word, 2'b00} :
                         fills_line ? {saved_addr[31:5], line_word, 2'b00} : {saved_addr, 2'b00};
    assign bus_wstrb = bus_writeback ? 4'b1111 : fills_line ? 4'b0 : saved_wstrb;
    assign bus_wdata = bus_writeback ? word_q : saved_wdata;

    assign refill = state == REPLY && bus_response && fills_line;
    // A verified response from the WRAM reader may supply two words
    // per CPU clock. Keep scalar, short, fault and alias paths ordered.
    wire install_pair = STREAM_WRAM_REFILL && line_streaming && bus_double && refill;
    wire match_word = line_word == saved_addr[4:2] ||
                      (install_pair && line_word[2:1] == saved_addr[4:3]);
`ifdef VERILATOR
    always @(posedge clk) if (!reset && !invalidate_all && install_pair) begin
        assert (!line_word[0] && (bus_r_last == (&line_word[2:1])) &&
                saved_addr[28:26] == 3'b011 && !lookup && !read_victim && !bus_writeback && !sq_collect);
    end
`endif
    // A nonterminal beat in a WRAM stream comes only from a fully
    // validated line. A fault instead terminates the first response
    // and falls back to scalar bus requests. The ordinary DONE and
    // tag publication remain on the final beat.
    always_ff @(posedge clk)
        critical_word <= !reset && !invalidate_all && refill && line_streaming &&
                         !write_access && !bus_r_last && match_word;
`ifdef VERILATOR
    always @(posedge clk) if (!reset && !invalidate_all) begin
        if (state == CHECK) begin
            assert (line_word == 0);
            if (STREAM_WRAM_REFILL && gather_line)
                assert (!saved_array && line_maintenance == 0 && !hit &&
                        (write_back == (line_valid_q && line_dirty_q)));
        end
        if (state == REQUEST && fills_line) assert (!write_access || copyback);
        if (bus_writeback && line_victim)
            assert (line_word == 7 && (bus_wstrb == 4'hf) && !saved_array && !alias_hit);
    end
`endif
    assign last_refill = refill && (&line_word[2:1]) && (install_pair || line_word[0]);
    assign store_complete = state == REQUEST && bus_ready && write_access && !fills_line;
    // Mirror an accepted write-through hit during DONE. No lookup can
    // use the data port until IDLE, and saved_index, saved_wstrb and
    // saved_wdata stay fixed through completion. Keep bus_ready off M20K WE.
    logic mirror_store;
    always_ff @(posedge clk)
        mirror_store <= store_complete && store_hit;

    assign array_tag_write = state == ARRAY_WRITE && !saved_data_array && !saved_assoc;
    // During CHECK the previous lookup output is consumed and the
    // idle read port can collect the first victim group. Only a
    // qualified full-line writeback advances past that group.
    wire read_victim = state == WB_READ || state == CHECK;
    (* keep *) wire read_normal = !read_victim && !step_lookup;
    wire [13:2] alternate_addr = read_victim ? {saved_index[13:5], line_word} : step_index;
    assign ram_read_addr = read_normal ? index : alternate_addr;
`ifdef VERILATOR
    always @(posedge clk) if (!reset) begin
        assert (lookup_index == (use_prep ? prep_index : index));
        assert (ram_read_addr == (read_victim ? {saved_index[13:5], line_word} : lookup_index));
    end
`endif
`ifdef VERILATOR
    logic [13:2] prepared_index;
    always @(posedge clk) begin
        if (!reset)
            assert (lookup == (ready && ((request && !prepared) ||
                    (use_prep && (!request || early_load || early_store)))));
        if (lookup)
            prepared_index <= ram_read_addr;
        if (!reset && request && ready && prepared)
            assert (prepared_index == index && saved_index[13:5] == index[13:5]);
    end
`endif
    assign ram_write_addr = refill || allocate_word ? {saved_index[13:5], line_word} : update_index;
    // Initialize undefined words on MOVCA allocation so a dirty line never
    // writes words left over from an unrelated physical address.
    assign ram_write_data = refill ? bus_rdata : saved_wdata;
    assign ram_write_mask = refill || allocate_word ? 4'b1111 :
                            (finish_store || state == UPDATE || (state == DONE && mirror_store) ||
                             (state == ARRAY_WRITE && saved_data_array)) ? saved_wstrb : 4'b0000;

    // Both allocation entries start at word zero. Keep the requested word
    // as a local shift token instead of comparing the counter at the RAM.
    always_ff @(posedge clk) begin
        if (state == CHECK || state == WB_SEND)
            allocation_payload_word <= 8'b1 << saved_addr[4:2];
        else if (allocate_word)
            allocation_payload_word <= {2'b0, allocation_payload_word[7:2]};
    end

    // This value is consumed only by a write-through store in REQUEST.
    // A cached hit on that path never needs a victim writeback. Other
    // CHECK paths can capture a candidate without enabling a RAM write.
    always_ff @(posedge clk)
        if (state == CHECK)
            store_hit <= use_cache && hit;

    // One bank group per CPU clock. Keep all seven prefix lanes stable
    // through the real acceptance of lane seven, including a watchdog.
    logic [63:0] group_q;
    logic bank_q;
    always_ff @(posedge clk)
        if (lookup || read_victim)
            bank_q <= state == WB_READ && line_victim ? '1 : ram_read_addr[0];
    assign word_q = group_q[32*bank_q +: 32];
    assign prepared_word = pending_word ? rdata : forward_word ? retired_data : word_q;
`ifdef VERILATOR
    // Check address and data independently from the retiring RAM port.
    logic previous_store, older_store;
    logic [13:2] previous_word, older_word;
    logic [31:0] previous_data, older_data;
    always @(posedge clk) begin
        previous_store <= !reset && !invalidate_all && early_store;
        older_store <= !reset && !invalidate_all && previous_store;
        previous_word <= index;
        older_word <= previous_word;
        for (int lane = 0; lane < 4; lane++)
            previous_data[8*lane+:8] <= wstrb[lane] ? wdata[8*lane+:8] : prepared_word[8*lane+:8];
        older_data <= previous_data;
        if (!reset && !invalidate_all && previous_store)
            assert (finish_store && previous_word == update_index && previous_data == rdata);
        if (!reset && !invalidate_all && request && ready && prepared) begin
            if ((previous_store && previous_word[13:5] == index[13:5]) ||
                (older_store && older_word[13:5] == index[13:5]))
                assert (line_dirty_q);
            if (previous_store && previous_word == index) begin
                assert (prepared_word == previous_data);
            end else if (older_store && older_word == index) begin
                assert (prepared_word == older_data);
            end else begin
                assert (prepared_word == word_q);
            end
        end
    end
`endif
    for (genvar bank=0;bank<2;bank++) begin : data_bank
        (* ramstyle = "M20K" *) logic [31:0] words [0:2047];
        wire [31:0] incoming = allocate_word ? ({32{allocation_payload_word[bank]}} & saved_wdata) :
             bank == 1 && install_pair ? bus_second : ram_write_data;
        wire enable = install_pair || allocate_word || ram_write_addr[0] == 1'(bank);
        always_ff @(posedge clk) begin
            if (lookup || read_victim)
                group_q[32*bank +:32] <= words[ram_read_addr[11:1]];
            for (int lane=0;lane<4;lane++)
                if (enable && ram_write_mask[lane])
                    words[ram_write_addr[11:1]][8*lane+:8] <= incoming[8*lane+:8];
        end
    end
    // Two inputs shared across all seven lanes. During SQ collection
    // the core owns the payload exclusively until the external response.
    // Collection only starts with the cache idle. There is one word
    // per CPU clock before any bus request. Keep the CPU counter out
    // of the data mux and preselect the next destination on each beat.
    wire [63:0] victim_pair = ready ? {2{sq_payload}} : group_q;
    logic [6:0] sq_lane_enable;
    always_ff @(posedge clk)
        if (reset || !sq_collect)
            sq_lane_enable <= 7'b1;
        else
            sq_lane_enable <= {sq_lane_enable[5:0],1'b0};
`ifdef VERILATOR
    always @(posedge clk) if (!reset && sq_collect)
        assert (ready && !request && $onehot(sq_lane_enable));
`endif
    for (genvar lane=0; lane<7; ++lane) begin : victim_registers
        wire save_cache = line_victim && (lane == 6 ? state == WB_SEND :
                            state == WB_READ && line_word == 3'(2 + (lane & 6)));
        always_ff @(posedge clk)
            if (save_cache || (sq_collect && sq_lane_enable[lane]))
                bus_victim[32*lane+:32] <= victim_pair[32*(lane%2)+:32];
    end

    always_ff @(posedge clk) begin
        prepared <= !reset && !invalidate_all && lookup && use_prep;
        if (lookup) begin
            saved_index <= lookup_index;
            saved_lane_bits <= (16'b1 << lookup_index[8:5]) ^ 16'h0001;
            tag_q <= tags[lookup_index[13:5]];
            metadata_group_q <= metadata_groups[lookup_index[13:9]];
            metadata_group_live_q <= metadata_group_live[lookup_index[13:9]];
            line_valid_raw <= valid_lines[lookup_index[13:5]];
            line_dirty_raw <= dirty_lines[lookup_index[13:5]];
        end

        if (last_refill || last_allocate || array_tag_write)
            tags[saved_index[13:5]] <= array_tag_write ? {3'b0, saved_wdata[28:10]} : saved_addr[31:10];
    end

    // A first update after reset initializes the other bit to zero. This
    // preserves indexed reads of dirty even when valid is clear.
    always_ff @(posedge clk) begin
        if (!reset && !invalidate_all) begin
            if (!finish_store && (write_valid || (write_dirty && !(metadata_present_q || metadata_saved_written))))
                valid_lines[saved_index[13:5]] <= write_valid && valid_value;
            if (write_dirty || (write_valid && !(metadata_present_q || metadata_saved_written)))
                dirty_lines[update_index[13:5]] <= write_dirty && dirty_value;
        end
        if (metadata_write)
            metadata_groups[saved_index[13:9]] <= metadata_group_next;
        if (reset || invalidate_all)
            metadata_group_live <= '0;
        else if (metadata_write)
            metadata_group_live[saved_index[13:9]] <= 1'b1;

        // Only one line is active until DONE. The original bitmap read
        // changes after the first write, but the lookup snapshot does not.
        if (lookup)
            metadata_saved_written <= 1'b0;
        else if (metadata_write)
            metadata_saved_written <= 1'b1;
    end

    always_ff @(posedge clk) begin
        // A metadata write in any other state invalidates the line.
        // Prepare the bit independently of the tag match and write enable.
        valid_value <= state == REPLY || state == ALLOCATE ||
                       (state == ARRAY_WRITE && saved_wdata[0]);
        write_valid <= 1'b0;
        write_dirty <= 1'b0;
        if (reset || invalidate_all) begin
            state <= IDLE;
        end else begin
            case (state)
                IDLE: if (request) begin
                    saved_addr <= address;
                    saved_array <= array_access;
                    saved_data_array <= array_data;
                    saved_assoc <= array_assoc;
                    saved_wstrb <= wstrb;
                    saved_wdata <= wdata;
                    use_cache <= address_cacheable;
                    copyback <= address_copyback;
                    purge <= purge_before_read;
                    line_maintenance <= maintenance;
                    allocate <= allocate_without_read && address_cacheable && address_copyback;
                    line_word <= 3'd0;
                    // Capture the candidate independently of the tag compare.
                    // All other reads replace it before signalling DONE.
                    // Merge tentative store bytes independently of tag checking.
                    // Only a confirmed early_store sets finish_store and can
                    // forward that candidate. Reads have no strobed lanes.
                    for (int lane = 0; lane < 4; lane++)
                        rdata[8*lane +: 8] <= wstrb[lane] ?
                            wdata[8*lane +: 8] : prepared_word[8*lane +: 8];
                    if (prepared_hit && wstrb == 0)
                        state <= early_load ? IDLE : DONE;
                    else if (early_store)
                        {write_dirty, dirty_value} <= {1'b1, 1'b1};
                    else if (prepared_hit && address_copyback)
                        state <= UPDATE;
                    else if (clean_fill) begin
                        write_valid <= 1'b1;
                        {write_dirty, dirty_value} <= {1'b1, 1'b0};
                        state <= REQUEST;
                    end else
                        state <= CHECK;
                end
                CHECK: begin
                    // CHECK enters at word zero. A gathered victim is
                    // necessarily a non-aliasing cache miss, so only its
                    // valid and dirty bits remain to qualify the first pair.
                    line_word <= STREAM_WRAM_REFILL && gather_line && line_valid_q && line_dirty_q ?
                                 3'd2 : 3'd0;
                    if (saved_array) begin
                        if (!write_access) begin
                            rdata <= saved_data_array ? prepared_word : {3'b0, tag_q[18:0], 8'b0,
                                                                 line_dirty_q, line_valid_q};
                            state <= DONE;
                        end else if (saved_data_array)
                            state <= ARRAY_WRITE;
                        else if (saved_assoc && (!line_valid_q || tag_q[18:0] != saved_wdata[28:10]))
                            state <= DONE;
                        else if (line_valid_q && line_dirty_q && (!saved_assoc || saved_wdata[1:0] != 2'b11))
                            state <= WB_READ;
                        else
                            state <= ARRAY_WRITE;
                    end else if (line_maintenance != 0) begin
                        if (maintenance_hit && line_maintenance[1] && line_dirty_q)
                            state <= WB_READ;
                        else begin
                            if (maintenance_hit && line_maintenance[0]) begin
                                write_valid <= 1'b1;
                                {write_dirty, dirty_value} <= {1'b1, 1'b0};
                            end
                            state <= DONE;
                        end
                    end else if (use_cache && hit && !write_access) begin
                        rdata <= prepared_word;
                        state <= DONE;
                    end else if (use_cache && hit && copyback) begin
                        state <= UPDATE;
                    end else if (write_back) begin
                        state <= WB_READ;
                    end else begin
                        if (discard_line) begin
                            write_valid <= 1'b1;
                            {write_dirty, dirty_value} <= {1'b1, 1'b0};
                        end
                        state <= allocate ? ALLOCATE : REQUEST;
                    end
                end
                WB_READ: if (line_victim && line_word != 3'd6)
                    line_word <= line_word + 3'd2;
                else begin
                    if (line_victim) line_word <= 3'd7;
                    state <= WB_SEND;
                end
                WB_SEND: if (bus_ready) begin
                    line_word <= line_word + 3'd1;
                    if (line_word == 3'd7)
                        {write_dirty, dirty_value} <= {1'b1, 1'b0};
                    if (wb_invalidate)
                        write_valid <= 1'b1;
                    if (wb_allocate)
                        state <= ALLOCATE;
                    else if (line_word != 3'd7)
                        state <= WB_READ;
                    else if (saved_array)
                        state <= ARRAY_WRITE;
                    else if (line_maintenance != 0)
                        state <= DONE;
                    else
                        state <= REQUEST;
                end
                REQUEST: if (bus_ready) begin
                    line_streaming <= bus_read_line;
                    state <= bus_wstrb == 0 ? REPLY : DONE;
                end
                REPLY: if (bus_response) begin
                    if (!fills_line || match_word)
                        rdata <= install_pair && saved_addr[2] ? bus_second : bus_rdata;
                    if (!fills_line || last_refill) begin
                        if (last_refill)
                            write_valid <= 1'b1;
                        state <= write_access ? UPDATE : DONE;
                    end else begin
                        line_word <= line_word + (install_pair ? 3'd2 : 3'd1);
                        // An early terminal reply declines streaming, e.g.
                        // after a failed first AXI word. Retry the remaining
                        // words through the original scalar request path.
                        if (!line_streaming || bus_r_last) state <= REQUEST;
                    end
                end
                UPDATE: begin
                    {write_dirty, dirty_value} <= {1'b1, 1'b1};
                    state <= DONE;
                end
                ALLOCATE: begin
                    line_word <= line_word + 3'd2;
                    if (last_allocate) begin
                        write_valid <= 1'b1;
                        {write_dirty, dirty_value} <= {1'b1, 1'b1};
                        state <= DONE;
                    end
                end
                ARRAY_WRITE: begin
                    if (!saved_data_array) begin
                        write_valid <= 1'b1;
                        {write_dirty, dirty_value} <= {1'b1, saved_wdata[1]};
                    end
                    state <= DONE;
                end
                DONE: state <= IDLE;
                default: state <= IDLE;
            endcase
        end
    end
endmodule
