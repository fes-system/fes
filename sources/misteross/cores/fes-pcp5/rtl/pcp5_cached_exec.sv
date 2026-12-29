// SPDX-License-Identifier: MIT
// Integrated flat-RAM execution path with a 128-bit Avalon memory port.
// The lookahead holds consecutive lines; a store or DMA snoop invalidates
// both the resident instruction line and any pending cache refill.
module pcp5_cached_exec (
    input logic clk, reset, pair_enable,
    input logic snoop,
    input logic [27:0] snoop_line,
    output logic [27:0] av_address,
    output logic av_read, av_write,
    output logic [15:0] av_be,
    output logic [7:0] av_burst,            // beats of this read; one for a write
    output logic [127:0] av_wdata,
    input logic av_wait, av_rvalid,
    input logic [127:0] av_rdata,
    output logic [31:0] pc,
    output logic stopped,
    output logic [1:0] stop_reason, retire_count,
    output logic [31:0] retire_pc0, retire_pc1,
    output logic fp_busy
);
    logic [127:0] if_data, window_bytes;
    logic [4:0] window_count;
    logic [27:0] requested_line, lookup_line, store_line;
    logic if_ready, if_valid, store_pulse;
    logic data_valid, data_write, data_ready;
    logic [31:0] data_addr, data_wdata, data_rdata;
    logic [3:0] data_be;
    logic fp_owner, window_locked;
    // A completing store may have changed the bytes now offered to decode.
    // Withhold them on that clock; the invalidated lines are fetched again.
    // A locked window is the frozen group of the x87 head that owns the
    // data port, which decodes its own store from those bytes as it is
    // acknowledged. Every store waits a clock first, so it is locked by then.
    wire [4:0] issue_count = store_pulse && !window_locked ? 5'd0 : window_count;
    wire [27:0] ahead_line = pc[31:4]+28'd1;
    pcp5_fetch_window fetch (
        .clk,.reset,.pc,.head(pc[31:4]),.ahead(ahead_line),.head_valid(1'b1),.ahead_valid(1'b1),
        .page_choice({ahead_line[27:8],pc[31:12]}),.head_first(1'b1),.ahead_first(1'b0),
        .snoop,.snoop_line,.store_pulse,.store_line,.data_valid(data_valid && fp_owner),.data_ready,
        .target_valid(1'b0),.target(8'd0),
        .if_valid,.requested_line,.lookup_line,.if_ready,.if_data,.if_early_data(if_data),.if_early_exact(1'b1),
`ifdef PCP5_HIGH_CLOCK
        .scalar_fetch_low(5'd0),.scalar_meta_bytes(),
`endif
        .insn_bytes(window_bytes),.insn_count(window_count),.insn_head_line(),.insn_ahead_line(),.insn_extent(),
        .insn_any(),.insn_head_match(),.insn_ahead_match(),.insn_full(),.insn_locked(window_locked),.insn_held_count(),
        .arriving_head(),.arriving_ahead(),.arriving_line(),.ahead_held(),.held_lines()
    );
    pcp5_exec exec (
        .bounded_x87(1'b0),.string_admit(1'b0),.string_busy(),.string_partial(),.fp_cr0(3'd0),.fp_cs(16'd0),.fp_ds(16'd0),.fp_ss(16'd0),
        .fp_unavailable(),.fp_error_pending(),.fp_error_wait(),.bounded_offset(),.bounded_size(),.fp_mem_ss(),.fp_mem_valid(),.mem_discard(),
        .clk,.reset,.pair_enable,.integer_busy(),.fp_owner,.scalar_active(1'b0),.scalar_read_a(3'd0),.scalar_read_b(3'd0),
        .scalar_a(),.scalar_b(),.scalar_gpr_we(1'b0),.scalar_flags_we(1'b0),
        .scalar_gpr_addr(3'd0),.scalar_gpr_data(32'd0),.scalar_flags_data(32'd0),.redirect_valid(1'b0),.redirect_pc(32'd0),
        .scalar_x87_active(1'b0),.scalar_x87('0),.scalar_x87_span(),.scalar_x87_tword(),
        .insn_bytes(window_bytes),.insn_count(issue_count),.fp_decode_count(issue_count),.packet_admit(1'b1),
        .registered_fp_geometry('0),.registered_u_length(4'd0),
        .packet_start(),.packet_finish(),.packet_pair(),.packet_fp(),.packet_fp_length(),.fetch_required(),.fetch_target_valid(),.fetch_target(),
        .pc,.commit_pc(),.mem_valid(data_valid),.mem_write(data_write),.mem_write_intent(),.mem_addr(data_addr),.mem_wdata(data_wdata),
        .mem_be(data_be),.mem_span(),.mem_announce(),.mem_announce_void(),.mem_announce_write(),.mem_announce_write_intent(),.mem_announce_addr(),.mem_announce_be(),
        .mem_announce_pair(),.mem_announce_second(),.mem_second_wdata(),.mem_pair_done(1'b0),.mem_second_rdata(32'd0),
        .mem_commit(),.mem_store_busy(1'b0),.mem_store_room(1'b0),.mem_early_write(),.mem_early_intent(),.mem_early(),.mem_early_dual(),.mem_early_addr(),
        .mem_early_be(),.mem_early_second(),.mem_early_hit(1'b0),.mem_early_pair(1'b0),.mem_early_void(1'b0),
        .mem_ready(data_ready),.mem_fault(1'b0),.announce_base(32'd0),.mem_rdata(data_rdata),.mem_late_ready(data_ready),.mem_late_rdata(data_rdata),.fp_limit_fault(1'b0),
        .stopped,.stop_reason,.retire_count,.retire_pc0,.retire_pc1,.eflags(),.debug_reg(3'd0),.debug_data(),
        .fp_busy,.wide_operand_active(),.fp_st0_valid(),.fp_st0(),.fp_status(),.fp_control()
    );

    pcp5_ram ram (
        .clk,.reset,.flush(1'b0),.idle(),.if_valid,.if_line(requested_line),.if_lookup_line(lookup_line),.if_ready,.if_data,
        .if_beat_data(),.if_beat_exact(),
        .d_valid(data_valid),.d_write(data_write),.d_addr(data_addr),.d_prefetch_line(data_addr[31:4]),.d_wdata(data_wdata),
        .d_be(data_be),.d_ready(data_ready),.d_read_done(),.d_store_taken(),.store_pending(),.store_room(),.acked_pending(),.acked_line(),.d_detach(1'b0),.d_rdata(data_rdata),
        .d_early_read(1'b0),.d_early_line(28'd0),.d_early_offset(4'd0),.d_early_fast(1'b0),.d_early_done(),.d_early_rdata(),
        .d_early_second(4'd0),.d_early_second_rdata(),.d_store_pair(1'b0),.d_store_second(4'd0),.d_second_wdata(32'd0),
        .snoop,.snoop_line,.store_pulse,.store_line,
        .av_address,.av_read,.av_write,.av_be,.av_burst,.av_wdata,.av_wait,.av_rvalid,.av_rdata
    );
endmodule

// Tag both lookahead lines by physical address. The selected execution
// owner supplies the translated address for each side of a line boundary.
module pcp5_fetch_window #(
    parameter bit LOCK_BYTES = 1
) (
    input logic clk, reset,
    input logic [31:0] pc,
    input logic [27:0] head, ahead,
    input logic head_valid, ahead_valid,
    // The pages head and ahead can be in, known before which of them each
    // is: the first if head_first or ahead_first, otherwise the second.
    input logic [1:0][19:0] page_choice,
    input logic head_first, ahead_first,
    input logic snoop, store_pulse, data_valid, data_ready,
    input logic [27:0] snoop_line, store_line,
    // Decode will leave pc for this line of its page. With the head held,
    // the lookup reads that line instead of the next sequential one, so it
    // is answered on the clock pc arrives there.
    input logic target_valid,
    input logic [7:0] target,
    output logic if_valid,
    output logic [27:0] requested_line,
    // The line the instruction cache reads on this clock. It is the
    // requested line until that has been read, and otherwise the line that
    // will be requested next, whose answer is then ready as it is asked for.
    output logic [27:0] lookup_line,
    input logic if_ready,
    input logic [127:0] if_data,
    // if_data as its source knows it before it knows which line is
    // requested, and whether that is if_data. Only then is an arriving line
    // offered on its own edge; the window takes it either way.
    input logic [127:0] if_early_data,
    input logic if_early_exact,
`ifdef PCP5_HIGH_CLOCK
    input logic [4:0] scalar_fetch_low,
    output logic [71:0] scalar_meta_bytes,
`endif
    output logic [127:0] insn_bytes,
    output logic [4:0] insn_count,
    // The bytes at pc as the lines stand now, held operand or not, and
    // how many of them are fetched.
    output logic [127:0] insn_head_line,
    output logic [127:0] insn_ahead_line,
    output logic [5:0] insn_extent,
    output logic insn_any, insn_full, insn_locked,
    // The held lines have the head's and the ahead line's index and either of
    // the two pages. This is known before which page each line is in or whether
    // it may be fetched, and chooses bytes only: with a page refused, no byte of
    // its line is counted and none arrives.
    output logic insn_head_match, insn_ahead_match,
    output logic [4:0] insn_held_count,
    // The line the window takes on this edge: the one holding pc, or the one
    // after it. The packet register can take it from here on the same edge.
    output logic arriving_head, arriving_ahead,
    output logic [127:0] arriving_line,
    // The line after pc's is held as well as pc's own.
    output logic ahead_held,
    output logic [1:0][27:0] held_lines     // physical tags of both banks, valid or not
);
    logic [127:0] line_buf [2];
    logic [27:0] line_tag [2];
    logic [1:0] line_valid;
    assign held_lines = {line_tag[1],line_tag[0]};
    wire bank = pc[4];
    wire ahead_bank = !bank;
    // Which page a line is in is known late, and it is one of two registered
    // ones. Compare the held tags with both and choose the answer.
    logic [1:0][1:0] tag_in_page;
    always_comb for (int n = 0; n < 2; n++) for (int p = 0; p < 2; p++)
        tag_in_page[n][p] = line_tag[n][27:8] == page_choice[p];
    assign insn_head_match = line_valid[bank] && line_tag[bank][7:0] == head[7:0] && |tag_in_page[bank];
    assign insn_ahead_match = line_valid[!bank] && line_tag[!bank][7:0] == ahead[7:0] && |tag_in_page[!bank];
    wire have_head = head_valid && insn_head_match && (head_first ? tag_in_page[bank][0] : tag_in_page[bank][1]) &&
                     !(snoop && snoop_line == head);
    wire have_ahead = ahead_valid && insn_ahead_match && (ahead_first ? tag_in_page[!bank][0] : tag_in_page[!bank][1]) &&
                      !(snoop && snoop_line == ahead);
    wire fetch_bank = have_head ? ahead_bank : bank;
    assign requested_line = have_head ? ahead : head;
    assign if_valid = have_head ? ahead_valid && !have_ahead : head_valid;
    // With both lines held, the next request is for the line after the ahead
    // one, as pc enters that. With neither, the ahead line follows the head.
    // A guess that is wrong, as at the end of a page, costs only the lookup.
    logic [27:0] looked_line;
    wire [27:0] after_ahead = {line_tag[!bank][27:8],line_tag[!bank][7:0] + 8'd1};
    assign lookup_line = !have_head ? (looked_line == head ? ahead : head) :
                         target_valid ? {head[27:8],target} :
                         !have_ahead ? ahead : after_ahead;
    always_ff @(posedge clk) looked_line <= lookup_line;
    wire [255:0] stream = {line_buf[!bank],line_buf[bank]};
    wire [127:0] window = 128'(stream >> {pc[3:0],3'b000});
    wire [5:0] window_extent = !have_head ? 6'd0 :
                               (have_ahead ? 6'd32 : 6'd16) - {2'b0,pc[3:0]};
    wire [4:0] window_count = window_extent >= 6'd16 ? 5'd16 : window_extent[4:0];
    wire window_full = have_head && (have_ahead || pc[3:0] == 0);
    logic locked;
    logic [4:0] locked_count;
`ifdef PCP5_HIGH_CLOCK
    // The physical banks form a circular 32-byte sequence. A nine-byte
    // metadata tap starting in bank 1 may wrap into the low bytes of bank 0.
    wire [319:0] scalar_ring = {line_buf[0][63:0],line_buf[1],line_buf[0]};
    wire [71:0] scalar_meta_window = 72'(scalar_ring >> {scalar_fetch_low,3'b000});
`endif
    if (LOCK_BYTES) begin : hold_bytes
        logic [127:0] locked_bytes;
        assign insn_bytes = locked ? locked_bytes : window;
`ifdef PCP5_HIGH_CLOCK
        assign scalar_meta_bytes = locked ? locked_bytes[71:0] : scalar_meta_window;
`endif
        always_ff @(posedge clk) begin
            if (!reset && !locked && data_valid && !data_ready)
                locked_bytes <= window;
        end
    end else begin : no_hold_bytes
        assign insn_bytes = window;
`ifdef PCP5_HIGH_CLOCK
        assign scalar_meta_bytes = scalar_meta_window;
`endif
    end
    assign insn_count = locked ? locked_count : window_count;
    // Live window predicates. A held packet uses the exact saved count
    // instead, even if the currently addressed lines are different.
    assign insn_any = have_head;
    assign insn_full = window_full;
    assign insn_locked = locked;
    assign insn_held_count = locked_count;
    assign insn_head_line = line_buf[bank];
    assign insn_ahead_line = line_buf[!bank];
    assign insn_extent = window_extent;
    // A store or snoop of the requested line drops it as it arrives, so it
    // is offered to no one.
    wire arriving_dropped = (snoop && requested_line == snoop_line) ||
                            (store_pulse && requested_line == store_line);
    // Nor is one offered over a held line of the other page at its index, or
    // over a snooped one: the choice of bytes has taken the held line. The
    // window takes it on this edge all the same.
    wire arriving_hidden = have_head ? insn_ahead_match : insn_head_match;
    wire arriving = if_valid && if_ready && !arriving_dropped && !arriving_hidden && if_early_exact;
    assign arriving_head = arriving && !have_head;
    assign arriving_ahead = arriving && have_head;
    assign arriving_line = if_early_data;
    assign ahead_held = have_ahead;
    always_ff @(posedge clk) begin
        if (reset) begin
            line_valid <= 0;
            locked <= 0;
        end else begin
            if (if_valid && if_ready) begin
                line_valid[fetch_bank] <= 1;
                line_tag[fetch_bank] <= requested_line;
                line_buf[fetch_bank] <= if_data;
            end
            for (int n=0; n<2; n++) begin
                if ((snoop && line_tag[n] == snoop_line) || (store_pulse && line_tag[n] == store_line) ||
                    (fetch_bank == 1'(n) && arriving_dropped))
                    line_valid[n] <= 0;
            end
            // Freeze the decoded instruction group across waits, even if
            // the lookahead completes or the store modifies its own code.
            if (!locked && data_valid && !data_ready) begin
                locked_count <= window_count;
                locked <= 1;
            end else if (data_ready) locked <= 0;
        end
`ifndef SYNTHESIS
        assert (reset || !arriving || if_early_data == if_data);
        assert (reset || !head_valid || head[27:8] == page_choice[head_first ? 0 : 1]);
        assert (reset || !ahead_valid || ahead[27:8] == page_choice[ahead_first ? 0 : 1]);
`endif
    end

endmodule
