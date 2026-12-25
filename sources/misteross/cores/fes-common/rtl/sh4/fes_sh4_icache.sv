// 8 KiB direct-mapped instruction cache. The tag and word reads are synchronous,
// and a replacement only becomes visible once all eight words have arrived.
module fes_sh4_icache #(parameter bit STREAM_WRAM_REFILL = 0) (
    input  logic        clk,
    input  logic        reset,
    input  logic        flush,
    input  logic        refill_flush,
    input  logic        invalidate_all,
    input  logic        invalidate,
    input  logic [7:0]  invalidate_index,
    input  logic        lookup,
    input  logic [31:0] lookup_pc,
    input  logic [7:0]  lookup_index,
    input  logic        array_request,
    input  logic        array_data,
    input  logic        array_assoc,
    input  logic        array_write,
    input  logic [12:2] array_address,
    input  logic [31:0] array_wdata,
    output logic        array_ready,
    output logic        array_complete,
    output logic [31:0] array_rdata,
    input  logic        cacheable,
    output logic        instruction_valid,
    output logic [15:0] instruction,
    output logic [3:0]  a_register,
    output logic        a_from_gbr,
    input  logic        consume, sequential_pc,
    input  logic        branch_lookup, branch_redirect,
    input  logic [12:1] branch_target,
    output logic        read_valid, read_line,
    output logic [31:0] read_addr,
    input  logic        read_ready,
    input  logic        response_valid, response_last,
    input  logic [31:0] response_data
);
    typedef enum logic [2:0] {
        LOOKUP, CHECK, REQUEST, REPLY, PRESENT, DISCARD, ARRAY_ACCESS, ARRAY_DONE
    } state_t;

    state_t state;
    (* ramstyle = "M20K" *) logic [31:0] words [0:2047];
    (* ramstyle = "M20K" *) logic [18:0] tags [0:255];
`ifndef FES_DE25_ICACHE_VALIDITY_TDP
    logic [255:0] valid_lines;
`endif
    logic [31:1] pc;
    logic [7:0] index;
    logic [10:0] ram_read_addr, ram_write_addr;
    logic [7:0] tag_read_addr, tag_write_addr;
    logic start_array, array_update, array_word_write, array_tag_write;
    logic [31:0] word_q;
    logic [18:0] tag_q;
`ifndef FES_DE25_ICACHE_VALIDITY_TDP
    logic [15:0] valid_bank_bits;
    logic [3:0] valid_bank_select;
`endif
    logic line_valid_q, use_cache;
    logic valid_write, valid_value;
`ifndef FES_DE25_ICACHE_VALIDITY_TDP
    logic [15:0] valid_write_bank, valid_write_line;
    logic [15:0] invalidate_bank, invalidate_line;
`endif
    logic [2:0] fill_word;
    logic start_lookup, start_ram_read, fill, last_fill;
    logic [4:0] checked_operand_a [0:1], refill_operand_a [0:1];
    logic operand_a_from_refill;
    // One word of lookahead within a live line. A new line, array read,
    // redirected delay slot or MMU fetch always goes through LOOKUP.
    // REPLY may write this word, so wait one read edge after a fill.
    logic ahead_valid;
    wire [4:1] following = pc[4:1] + 4'd1;
    wire [4:2] after_next = pc[4:2] + 3'd1;
    // Probe the next tag and validity bit while the penultimate
    // word is presented. Stay inside the current 1 KiB tag span and
    // translation. A snoop, restart, skipped probe or redirect always
    // forces the ordinary lookup. No line can be fetched on speculation.
    wire line_end = &pc[4:1];
    wire [7:0] next_index = {index[7:5], index[4:0]+5'd1};
    // A same-page branch can ask for its tag before T is available.
    // On fallthrough keep the sequential word, discarding the tag
    // without modifying the cache or issuing a memory request.
    wire target_tag = state == PRESENT && branch_lookup && !valid_write;
    wire target_probe = target_tag && !sequential_pc;
    // The CPU qualifies this redirect independently of the general
    // issue path. Keep both the speculative tag read and the actual
    // acceptance check on the same edges.
    wire target_candidate = target_tag && branch_redirect;
    wire target_issue = target_candidate && !invalidate && !invalidate_all;
    // Form the sequential read before the branch wins priority.
    // Only the winning request may capture a probe.
    wire probe_window = STREAM_WRAM_REFILL && state == PRESENT && pc[4:2] == 3'd6 &&
                        !valid_write && !(&index[4:0]) && use_cache;
    wire probe = !target_tag && probe_window;
`ifdef VERILATOR
    logic check_turn;
    always @(posedge clk) begin
        check_turn <= !reset && !flush && target_issue;
        if (!reset)
            assert (target_candidate == (target_probe && consume && cacheable));
        if (!reset && !flush && target_tag)
            assert (cacheable && !probe);
        if (!reset && check_turn) begin
            assert (state == CHECK && pc == lookup_pc[31:1] && index == lookup_index);
            assert (fill_word == 0 && use_cache && !array_request);
            assert (word_q == words[{index,pc[4:2]}] && tag_q == tags[index]);
        end
    end
`endif
    logic probe_q, next_hit;
    always_ff @(posedge clk) begin
        probe_q <= probe && !reset && !flush && !invalidate && !invalidate_all;
        if (reset || flush || invalidate || invalidate_all || target_probe || state != PRESENT)
            next_hit <= 0;
        else if (probe_q)
            next_hit <= line_valid_q && tag_q == pc[28:10];
        else if (pc[4:2] != 3'd7)
            next_hit <= 0;
    end
    wire advance_candidate = state == PRESENT && consume && sequential_pc && ahead_valid &&
                             cacheable && (!line_end || next_hit);
    // Form the next halfword independently of the cache-consume
    // decision. An accepted target cannot be sequential. A fresh
    // lookup and a presented word occupy different states.
    (* keep *) wire advance_ok = state == PRESENT && sequential_pc && ahead_valid &&
                                 cacheable && (!line_end || next_hit) && !invalidate && !invalidate_all;
    wire advance = advance_ok && consume;
    wire [4:1] low_word = start_lookup ? lookup_pc[4:1] :
                          sequential_pc ? following : branch_target[4:1];
    wire load_word = start_lookup || target_issue || advance;
`ifdef VERILATOR
    always @(posedge clk) if (!reset) begin
        assert (advance == (advance_candidate && !invalidate && !invalidate_all));
        assert (!(target_issue && sequential_pc));
        if (load_word)
            assert (low_word == (advance ? following :
                                 target_issue ? branch_target[4:1] : lookup_pc[4:1]));
    end
`endif
    // Consumption always vacates this slot. Only advance can publish
    // the speculative word immediately. A redirect or a failed lookahead
    // leaves PRESENT and CHECK or REPLY replaces the word before use.
    wire take_present = state == PRESENT && consume;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        (target_candidate || (advance_candidate && line_end)) && (invalidate || invalidate_all)
        |=> state == LOOKUP && !valid_write && !read_valid && !instruction_valid);
`endif
    // Once the current low halfword has its partner available, read the
    // following word independently of the late acceptance decision.
    // Keep the partner across any stall. A canceled redirect must first
    // reacquire the current word, exactly as with the ordinary probe.
    wire read_next = pc[1] || (state == PRESENT && ahead_valid);
    wire [10:0] ahead_addr = read_next ?
                            {pc[4:2] == 3'd7 ? next_index : index, after_next} :
                            {index, pc[4:2]};
    logic held_upper;
    logic [15:0] saved_upper;
    wire [15:0] upper_word = held_upper ? saved_upper : word_q[31:16];
    always_ff @(posedge clk) begin
        if (!held_upper)
            saved_upper <= word_q[31:16];
        held_upper <= !reset && !flush && state == PRESENT && !pc[1] &&
                      ahead_valid && !target_probe && !consume;
    end
`ifdef VERILATOR
    always @(posedge clk) if (!reset && !flush) begin
        if (held_upper) assert (state == PRESENT && !pc[1]);
        if (advance && !pc[1])
            assert (upper_word == words[{index,pc[4:2]}][31:16]);
    end
`endif
    always_ff @(posedge clk)
        ahead_valid <= !reset && !flush && !invalidate && !invalidate_all && !target_probe && use_cache &&
                       (state == CHECK || state == PRESENT ||
                        (state == REPLY && following[4:2] != 3'd7));

`ifdef VERILATOR
    always @(posedge clk) if (!reset && !flush && advance && line_end) begin
        assert (sequential_pc && cacheable && !invalidate && !invalidate_all);
        assert (index[4:0]==pc[9:5] && !(&pc[9:5]) && next_hit);
        assert (tags[next_index] == pc[28:10] && word_q == words[{next_index,3'b000}]);
    end
`endif

    // Static operand selection can run on both halfwords before choosing
    // the instruction lane. The CPU still resolves the live register bank.
    function automatic logic [4:0] operand_a(input logic [15:0] opcode);
        casez (opcode)
            16'hf??6, 16'hf??8, 16'hf??9, 16'h6??0, 16'h6??1, 16'h6??2,
            16'h6??4, 16'h6??5, 16'h6??6, 16'h0??c, 16'h0??d, 16'h0??e,
            16'h5???, 16'h80??, 16'h81??, 16'h84??, 16'h85??:
                return {1'b0, opcode[7:4]};
            16'h88??, 16'hc8??, 16'hc9??, 16'hca??, 16'hcb??:
                return 5'b0;
            16'hcc??, 16'hcd??, 16'hce??, 16'hcf??, 16'hc0??, 16'hc1??,
            16'hc2??, 16'hc4??, 16'hc5??, 16'hc6??:
                return {1'b1, opcode[11:8]};
            default: return {1'b0, opcode[11:8]};
        endcase
    endfunction

    assign start_lookup = state == LOOKUP && !array_request && lookup && !lookup_pc[0];
    assign array_ready = state == LOOKUP && !flush;
    assign array_complete = state == ARRAY_DONE;
    assign start_array = array_request && array_ready;
    assign array_update = state == ARRAY_ACCESS && array_write;
    assign array_word_write = array_update && array_data;
    assign array_tag_write = array_update && !array_data && !array_assoc;
    // The RAM reads are local. A flush discards their results by keeping
    // the state machine out of CHECK and ARRAY_ACCESS on that edge.
    assign start_ram_read = state == LOOKUP && (array_request || (lookup && !lookup_pc[0] && cacheable));
    assign ram_read_addr = array_request ? array_address : {lookup_index, lookup_pc[4:2]};
    assign ram_write_addr = array_word_write ? array_address : {index, fill_word};
    assign tag_read_addr = target_tag ? branch_target[12:5] :
                           probe_window ? next_index : ram_read_addr[10:3];
    wire read_tag = start_ram_read || probe_window || target_tag;
    assign tag_write_addr = array_tag_write ? array_address[12:5] : index;
`ifdef FES_DE25_ICACHE_VALIDITY_TDP
    // The primitive Q is consumed only after a registered lookup. Keep the
    // old validity at ARRAY_DONE even if an idle-port write perturbs Q.
    logic array_valid_q;
    always_ff @(posedge clk)
        if (state == ARRAY_ACCESS) array_valid_q <= line_valid_q;
    assign array_rdata = array_data ? word_q :
                         {3'b0, tag_q, 9'b0, state == ARRAY_DONE ? array_valid_q : line_valid_q};
`else
    assign line_valid_q = valid_bank_bits[valid_bank_select];
    assign array_rdata = array_data ? word_q : {3'b0, tag_q, 9'b0, line_valid_q};
`endif
    // The parent proves that both flush signals agree whenever a fetch
    // response is valid. Other state transitions use the full flush.
    assign fill = state == REPLY && response_valid && use_cache && !refill_flush;
`ifdef VERILATOR
    always @(posedge clk) assert (!response_valid || refill_flush == flush);
`endif
    assign last_fill = fill && fill_word == 3'd7;
    assign read_valid = state == REQUEST && !flush;
    // Only the aligned first word of a cacheable physical WRAM fill can
    // request the whole line. An early last leaves scalar requests for the tail.
    assign read_line = STREAM_WRAM_REFILL && read_valid && use_cache &&
                       pc[28:26] == 3'b011 && fill_word == 0;
    assign read_addr = use_cache ? {pc[31:5], fill_word, 2'b00} : {pc[31:2], 2'b00};
    assign instruction_valid = state == PRESENT;
    // The following CPU capture edge already consumes the selector. Keep
    // both lane decodes and both sources independent of this output mux.
    assign {a_from_gbr, a_register} = operand_a_from_refill ? refill_operand_a[pc[1]] : checked_operand_a[pc[1]];
`ifndef FES_DE25_ICACHE_VALIDITY_TDP
    assign invalidate_bank = invalidate ? 16'b1 << invalidate_index[7:4] : 16'b0;
    assign invalidate_line = 16'b1 << invalidate_index[3:0];
`endif

    always_ff @(posedge clk) begin
        if (state == PRESENT || state == CHECK || state == REPLY || start_ram_read)
            word_q <= words[target_probe ? branch_target[12:2] :
                            state == LOOKUP ? ram_read_addr : ahead_addr];
        if (read_tag) begin
            tag_q <= tags[tag_read_addr];
`ifndef FES_DE25_ICACHE_VALIDITY_TDP
            valid_bank_select <= tag_read_addr[7:4];
`endif
        end
        if (fill || array_word_write)
            words[ram_write_addr] <= array_word_write ? array_wdata : response_data;
        if (last_fill || array_tag_write)
            tags[tag_write_addr] <= array_tag_write ? array_wdata[28:10] : pc[28:10];

        // A flush may discard these lookup inputs without using them.
        if (state == PRESENT && (invalidate || invalidate_all))
            use_cache <= 1'b0;
        // Only a published lookup uses the high address and line index.
        // On a simultaneous snoop a consumed candidate returns to LOOKUP,
        // which replaces both before another check or request. Keep the
        // live halfword, validity, RAM writes and state fully qualified.
        // A redirect and a sequential advance cannot both consume this
        // instruction. The sequential path never changes the upper page.
        if (start_lookup || target_candidate)
            pc[31:13] <= lookup_pc[31:13];
        if (advance_candidate && line_end) begin
            pc[9:5] <= next_index[4:0];
            index <= next_index;
        end else if (target_candidate) begin
            pc[12:5] <= branch_target[12:5];
            index <= branch_target[12:5];
        end else if (start_lookup) begin
            pc[12:5] <= lookup_pc[12:5];
            index <= lookup_index;
        end
        if (load_word)
            pc[4:1] <= low_word;
        if (target_issue)
            use_cache <= 1'b1;
        else if (start_lookup)
            use_cache <= cacheable;
        // A held result must survive arbitrary lookahead data on word_q.
        if (state == CHECK || take_present) begin
            checked_operand_a[0] <= operand_a(word_q[15:0]);
            checked_operand_a[1] <= operand_a(upper_word);
        end
        operand_a_from_refill <= state == REPLY || (state == PRESENT && !consume && operand_a_from_refill);

        // The request PC is fixed during CHECK and REPLY. Select the opcode
        // lane on the existing capture edge so the next CPU decode does
        // not see a word-to-opcode mux. Only PRESENT publishes this value.
        // The upper lane includes a retained copy when its RAM has advanced.
        // The late sequential decision affects only publication.
        if (take_present || state == CHECK ||
            (state == REPLY && response_valid && (!use_cache || fill_word == pc[4:2]))) begin
            if (state == REPLY)
                instruction <= pc[1] ? response_data[31:16] : response_data[15:0];
            else
                instruction <= (state == PRESENT ? following[1] : pc[1]) ? upper_word : word_q[15:0];
        end
        if (state == REPLY && response_valid && (!use_cache || fill_word == pc[4:2])) begin
            refill_operand_a[0] <= operand_a(response_data[15:0]);
            refill_operand_a[1] <= operand_a(response_data[31:16]);
        end
    end

`ifdef FES_DE25_ICACHE_VALIDITY_TDP
    logic [7:0] valid_write_index;
    fes_icache_validity_banks validity(
        .clk,.reset,.invalidate_all,.snoop(invalidate),.snoop_index(invalidate_index),
        .update(valid_write),.update_value(valid_value),.update_index(valid_write_index),
        .lookup(read_tag),.lookup_index(tag_read_addr),.lookup_value(line_valid_q)
    );
`ifdef VERILATOR
    always @(posedge clk) assert (!(read_tag && valid_write));
`endif
`else
    // Read one bit from each bank alongside the M20K lookup. Select the
    // bank in the tag-check or array-access cycle, without another fetch cycle.
    for (genvar bank = 0; bank < 16; ++bank) begin : valid_banks
        wire [15:0] bank_lines = valid_lines[16*bank+:16];
        always_ff @(posedge clk) begin
            if (read_tag)
                valid_bank_bits[bank] <= bank_lines[tag_read_addr[3:0]];
        end
    end

    // Apply the local validity write on the following edge, before the next
    // lookup. Both halves of its address are already decoded. An external
    // invalidation still wins over an overlapping pending write.
    for (genvar bank = 0; bank < 16; ++bank) begin : valid_writes
        for (genvar line = 0; line < 16; ++line) begin : line_bits
            always_ff @(posedge clk) begin
                if (reset || invalidate_all || (invalidate_bank[bank] && invalidate_line[line]))
                    valid_lines[16*bank+line] <= 1'b0;
                else if (valid_write && valid_write_bank[bank] && valid_write_line[line])
                    valid_lines[16*bank+line] <= valid_value;
            end
        end
    end
`endif

    always_ff @(posedge clk) begin
        // Only the pending bit carries the late flush/match qualification.
        // A pending update always uses the candidate from that same edge.
        valid_write <= 1'b0;
        valid_value <= state == REPLY || (state == ARRAY_ACCESS && array_wdata[0]);
`ifdef FES_DE25_ICACHE_VALIDITY_TDP
        valid_write_index <= state == ARRAY_ACCESS ? array_address[12:5] : index;
`else
        valid_write_bank <= 16'b1 << (state == ARRAY_ACCESS ? array_address[12:9] : index[7:4]);
        valid_write_line <= 16'b1 << (state == ARRAY_ACCESS ? array_address[8:5] : index[3:0]);
`endif
        if (reset) begin
            state <= LOOKUP;
        end else begin
            if (flush) begin
                // Once the arbiter has accepted a read it must complete it.
                // Drain its response without changing the cache or issuing it.
                if ((state == REPLY || state == DISCARD) && !(response_valid && response_last))
                    state <= DISCARD;
                else
                    state <= LOOKUP;
            end else begin
                case (state)
                    LOOKUP: if (start_array)
                        state <= ARRAY_ACCESS;
                    else if (start_lookup) begin
                        fill_word <= 3'd0;
                        state <= cacheable ? CHECK : REQUEST;
                    end
                    CHECK: begin
                        if (line_valid_q && tag_q == pc[28:10]) begin
                            state <= PRESENT;
                        end else begin
                            valid_write <= 1'b1;
                            state <= REQUEST;
                        end
                    end
                    REQUEST: if (read_ready)
                        state <= REPLY;
                    REPLY: if (response_valid) begin
                        if (!use_cache || last_fill) begin
                            if (last_fill)
                                valid_write <= 1'b1;
                            state <= PRESENT;
                        end else begin
                            fill_word <= fill_word + 3'd1;
                            if (response_last) state <= REQUEST;
                        end
                    end
                    ARRAY_ACCESS: begin
                        if (array_update && !array_data &&
                            (!array_assoc || (line_valid_q && tag_q == array_wdata[28:10])))
                            valid_write <= 1'b1;
                        state <= ARRAY_DONE;
                    end
                    ARRAY_DONE: state <= LOOKUP;
                    PRESENT: if (target_issue) begin
                        state <= CHECK;
                        fill_word <= 3'd0;
                    end else if (consume && !advance)
                        state <= LOOKUP;
                    DISCARD: if (response_valid && response_last)
                        state <= LOOKUP;
                    default: state <= LOOKUP;
                endcase
            end
        end
    end
endmodule
`ifdef FES_DE25_ICACHE_VALIDITY_TDP

/* verilator lint_off DECLFILENAME */
module fes_icache_validity_banks (
    input logic clk, reset, invalidate_all,
    input logic snoop,
    input logic [7:0] snoop_index,
    input logic update, update_value,
    input logic [7:0] update_index,
    input logic lookup,
    input logic [7:0] lookup_index,
    output logic lookup_value
);
    logic [15:0] group_live;
    logic clear_pending;
    logic [7:0] clear_index;
    logic zero_q;
    logic [3:0] read_bank_q;
    wire [15:0] bank_q;

    // A same-edge snoop wins logically via the registered clear_pending
    // lookup mask, even if port A writes the same line on this edge.
    // The subsequent clear commits that invalidation. An intervening local
    // update of the pending line replaces the old invalidation normally.
    // A reset or invalidate-all retires every row via group_live.
    // Let an in-flight update finish at port A even on that edge.
    // A row cannot go live again until all 16 lanes are overwritten.
    wire initialize_row=update_value && !group_live[update_index[7:4]];
    wire initialize=update && initialize_row;
    // Only the lane selected by clear_index can write port B. Compare
    // the two global indices once rather than qualifying all 16 banks
    // with separate update-lane tests.
    wire clear_update_row=update && clear_index[7:4]==update_index[7:4];
    wire clear_update_lane=initialize_row || clear_index[3:0]==update_index[3:0];
    // Port A wins a physical collision with the preceding pending clear.
    // A newly accepted snoop is masked and queued independently below.
    // Finish the prior snoop even on reset or global invalidation.
    // These retire all rows and cancel new snoops. Reviving a row
    // overwrites all its lanes, so the clear cannot become visible.
    (* keep *) wire clear_without_snoop=clear_pending &&
                                      (!clear_update_row || !clear_update_lane);
    (* keep *) wire [15:0] clear_lane=16'b1 << clear_index[3:0];
    wire pending_row=clear_pending && clear_index[7:4]==lookup_index[7:4];
    wire pending_hit=pending_row && clear_index[3:0]==lookup_index[3:0];
    wire read_zero=!group_live[lookup_index[7:4]] || pending_hit;
    always_ff @(posedge clk) begin
        if (reset || invalidate_all) group_live<='0;
        else if (initialize) group_live[update_index[7:4]]<=1;
        clear_pending<=snoop && !reset && !invalidate_all;
        if (snoop) clear_index<=snoop_index;
        if (lookup) begin
            zero_q<=read_zero;
            read_bank_q<=lookup_index[3:0];
        end
    end
    assign lookup_value=!zero_q && bank_q[read_bank_q];
    // The parent never issues a lookup and local validity update on
    // the same edge. Select the shared port A row by operation, without
    // the late reset and snoop qualification of the write strobe.
    wire [3:0] addr_a=lookup ? lookup_index[7:4] : update_index[7:4];
`ifdef VERILATOR
    always @(posedge clk) assert (!(lookup && update));
`endif
    for (genvar n=0;n<16;n++) begin : bank
        localparam logic [3:0] LANE=4'(n);
        wire update_lane=initialize_row || LANE==update_index[3:0];
        wire local_write=update && update_lane;
        // An inactive row always returns zero through zero_q. Its
        // physical read can proceed without waiting on the row bitmap.
        // The bank is fixed here. Suppress a pending clear using its
        // decoded lane and row so neither waits on the full index match.
        wire local_read=lookup && LANE==lookup_index[3:0] && !(pending_row && clear_lane[n]);
        wire clear_write=clear_lane[n] && clear_without_snoop;
        wire q;
        /* verilator lint_off PINCONNECTEMPTY */
        altsyncram #(
            .intended_device_family("Agilex 5"), .ram_block_type("M20K"),
            .operation_mode("BIDIR_DUAL_PORT"), .lpm_type("altsyncram"),
            .width_a(1), .widthad_a(4), .numwords_a(16), .width_byteena_a(1),
            .width_b(1), .widthad_b(4), .numwords_b(16), .width_byteena_b(1),
            .address_reg_b("CLOCK0"), .indata_reg_b("CLOCK0"),
            .wrcontrol_wraddress_reg_b("CLOCK0"), .rdcontrol_reg_b("CLOCK0"),
            .outdata_reg_a("UNREGISTERED"), .outdata_reg_b("UNREGISTERED"),
            .outdata_aclr_a("NONE"), .outdata_aclr_b("NONE"),
            .clock_enable_input_a("BYPASS"), .clock_enable_input_b("BYPASS"),
            .clock_enable_output_a("BYPASS"), .clock_enable_output_b("BYPASS"),
            .power_up_uninitialized("TRUE"), .read_during_write_mode_mixed_ports("DONT_CARE")
        ) ram (
            .clock0(clk), .clock1(1'b1),
            .address_a(addr_a), .data_a(update_value && LANE==update_index[3:0]),
            .wren_a(local_write), .rden_a(local_read), .q_a(q),
            .address_b(clear_index[7:4]), .data_b(1'b0),
            .wren_b(clear_write), .rden_b(1'b0), .q_b(),
            .aclr0(1'b0), .aclr1(1'b0), .addressstall_a(1'b0), .addressstall_b(1'b0),
            .byteena_a(1'b1), .byteena_b(1'b1),
            .clocken0(1'b1), .clocken1(1'b1), .clocken2(1'b1), .clocken3(1'b1), .eccstatus()
        );
        /* verilator lint_on PINCONNECTEMPTY */
        assign bank_q[n]=q;
`ifdef VERILATOR
        always @(posedge clk) begin
            assert (local_read == (lookup && LANE==lookup_index[3:0] &&
                                   !(clear_pending && clear_index==lookup_index)));
            assert (!(local_write && local_read));
            if (lookup && LANE==lookup_index[3:0] && !read_zero)
                assert (local_read);
            if (local_read && read_zero)
                assert (!group_live[lookup_index[7:4]] && !pending_hit);
            assert (!(clear_write && (local_write || local_read) && addr_a==clear_index[7:4]));
        end
`endif
    end
endmodule
/* verilator lint_on DECLFILENAME */
`endif
