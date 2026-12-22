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
    input  logic        consume,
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
    assign tag_read_addr = ram_read_addr[10:3];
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
        if (start_ram_read) begin
            word_q <= words[ram_read_addr];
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
        if (start_lookup) begin
            pc <= lookup_pc[31:1];
            index <= lookup_index;
            use_cache <= cacheable;
        end
        // A hit keeps word_q stable from CHECK through PRESENT. These
        // candidates need no CHECK enable, including during a discarded
        // lookup. Only PRESENT exposes the selected result.
        checked_operand_a[0] <= operand_a(word_q[15:0]);
        checked_operand_a[1] <= operand_a(word_q[31:16]);
        operand_a_from_refill <= state == REPLY || (state == PRESENT && operand_a_from_refill);

        // The request PC is fixed during CHECK and REPLY. Select the opcode
        // lane on the existing capture edge so the next CPU decode does
        // not see a word-to-opcode mux. Only PRESENT publishes this value.
        if (state == CHECK) begin
            instruction <= pc[1] ? word_q[31:16] : word_q[15:0];
        end else if (state == REPLY && response_valid && (!use_cache || fill_word == pc[4:2])) begin
            instruction <= pc[1] ? response_data[31:16] : response_data[15:0];
            refill_operand_a[0] <= operand_a(response_data[15:0]);
            refill_operand_a[1] <= operand_a(response_data[31:16]);
        end
    end

`ifdef FES_DE25_ICACHE_VALIDITY_TDP
    logic [7:0] valid_write_index;
    fes_icache_validity_banks validity(
        .clk,.reset,.invalidate_all,.snoop(invalidate),.snoop_index(invalidate_index),
        .update(valid_write),.update_value(valid_value),.update_index(valid_write_index),
        .lookup(start_ram_read),.lookup_index(tag_read_addr),.lookup_value(line_valid_q)
    );
`ifdef VERILATOR
    always @(posedge clk) assert (!(start_ram_read && valid_write));
`endif
`else
    // Read one bit from each bank alongside the M20K lookup. Select the
    // bank in the tag-check or array-access cycle, without another fetch cycle.
    for (genvar bank = 0; bank < 16; ++bank) begin : valid_banks
        wire [15:0] bank_lines = valid_lines[16*bank+:16];
        always_ff @(posedge clk) begin
            if (start_ram_read)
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
                    PRESENT: if (consume)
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
    wire write_local=update && !reset && !invalidate_all;
    wire initialize_row=update_value && !group_live[update_index[7:4]];
    wire initialize=write_local && initialize_row;
    // Only the lane selected by clear_index can write port B. Compare
    // the two global indices once rather than qualifying all 16 banks
    // with separate update-lane tests.
    wire clear_update_row=update && clear_index[7:4]==update_index[7:4];
    wire clear_update_lane=initialize_row || clear_index[3:0]==update_index[3:0];
    // Port A wins a physical collision with the preceding pending clear.
    // A newly accepted snoop is masked and queued independently below.
    wire clear_live=clear_pending && !reset && !invalidate_all;
    (* keep *) wire clear_without_snoop=clear_live &&
                                      (!clear_update_row || !clear_update_lane);
    (* keep *) wire [15:0] clear_lane=16'b1 << clear_index[3:0];
    wire read_zero=!group_live[lookup_index[7:4]] ||
                   (clear_pending && clear_index==lookup_index);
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
        wire local_write=write_local && update_lane;
        wire local_read=lookup && !read_zero && LANE==lookup_index[3:0];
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
            assert (!(local_write && local_read));
            assert (!(clear_write && (local_write || local_read) && addr_a==clear_index[7:4]));
        end
`endif
    end
endmodule
/* verilator lint_on DECLFILENAME */
`endif
