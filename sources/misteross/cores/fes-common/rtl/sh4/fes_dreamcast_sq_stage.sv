module fes_dreamcast_sq_stage (
    input logic clk, reset, abort_partial, ta_reset,
    input logic in_valid, ordered_access,
    input logic existing_owned, sort_offer,
    input logic [1:0] existing_owner,
    output logic [1:0] selected_source,
    input logic [28:5] in_line,
    input logic [31:0] in_data,
    output logic in_ready, order_block,
    output logic out_valid, out_last, out_more,
    output logic [28:0] out_address,
    input logic read_next,
    output logic [31:0] read_data,
`ifdef FES_DC_LEAN_TELEMETRY
    output logic trace_full,
`endif
    input logic out_ready
);
    // Count only committed packets. The uncommitted tail, if any, owns
    // write_slot until word seven or a CPU watchdog abort.
    // Keep room for a run of TA packets during a tile-list or
    // framebuffer stall. Both copies of words fit in one block each.
    localparam int SLOT_BITS = 6;
    localparam logic [SLOT_BITS:0] CAPACITY = 1 << SLOT_BITS;
    logic [SLOT_BITS-1:0] read_slot, write_slot;
    logic [SLOT_BITS:0] committed;
    logic [2:0] write_lane, read_lane;
    (* ramstyle = "MLAB" *) logic [28:5] line_address [0:CAPACITY-1];
    (* ramstyle = "M20K, no_rw_check" *) logic [31:0] words [0:8*CAPACITY-1];
    wire partial = write_lane != 0;
    wire pending = committed != 0 || partial;
    assign order_block = pending && ordered_access;
    localparam logic [1:0] C2 = 2'd0, SORT = 2'd1, SQ = 2'd2;
    assign selected_source = existing_owned ? existing_owner : pending ? SQ :
                             sort_offer ? SORT : in_valid ? SQ : C2;
    // A waiting Sort source would win the next empty claim in depth one.
    // Do not jump it at the boundary. A tail already admitted owns its slot.
    wire defer_new_tail = !partial && committed != 0 && sort_offer;
    assign in_ready = !reset && !abort_partial && !ta_reset && committed != CAPACITY &&
                      selected_source == SQ && !defer_new_tail;
`ifdef FES_DC_LEAN_TELEMETRY
    assign trace_full = committed == CAPACITY;
`endif
    assign out_valid = !reset && !ta_reset && committed != 0;
    assign out_last = &read_lane;
    // Keep an entire committed successor in the ordered path. Neither
    // an incoming packet nor a partial tail can supply this guarantee.
    assign out_more = |committed[SLOT_BITS:1];
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset || ta_reset)
        out_valid && out_ready && out_last && out_more |=> out_valid &&
        read_lane == 0 && selected_source == SQ);
    assert property (@(posedge clk) disable iff (reset || ta_reset)
        out_more |-> committed >= 2 && (!ordered_access || order_block));
`endif
    assign out_address = {line_address[read_slot], read_lane, 2'b00};
    logic [31:0] head_data, following_data;
    assign read_data = read_next ? following_data : head_data;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset || ta_reset)
        read_next |-> out_valid && !out_last && existing_owned && existing_owner == SQ);
`endif

    wire push = in_valid && in_ready;
    wire pop = out_valid && out_ready;
    // Both synchronous read ports track the next committed position.
    // The second wraps within that slot and is never used at lane seven.
    // A slot about to become visible is written at lane seven, distinct
    // from the two words (zero and one) being sampled on its commit.
    wire [SLOT_BITS+2:0] head_pos = {read_slot, read_lane} + {{(SLOT_BITS+2){1'b0}},pop};
    wire [SLOT_BITS+2:0] following_pos = {head_pos[SLOT_BITS+2:3], head_pos[2:0]+3'd1};
    always_ff @(posedge clk) begin
        head_data <= words[head_pos];
        following_data <= words[following_pos];
        if (push) words[{write_slot, write_lane}] <= in_data;
    end
    wire commit_packet = push && (&write_lane);
    wire release_packet = pop && out_last;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset) committed <= CAPACITY);
    assert property (@(posedge clk) disable iff (reset)
        committed != 0 |-> head_data == words[{read_slot,read_lane}] &&
                           following_data == words[{read_slot,read_lane+3'd1}]);
    assert property (@(posedge clk) disable iff (reset)
        push && (commit_packet || committed > {{SLOT_BITS{1'b0}},release_packet}) |->
        head_pos != {write_slot,write_lane} && following_pos != {write_slot,write_lane});
    // A reader and a writer never need a vendor-specific collision mode.
    assert property (@(posedge clk) disable iff (reset)
        out_valid && push |-> read_slot != write_slot);
`endif
    always_ff @(posedge clk) begin
        if (reset) begin
            read_slot <= 0;
            write_slot <= 0;
            committed <= 0;
            write_lane <= 0;
            read_lane <= 0;
        end else begin
            case ({commit_packet, release_packet})
                2'b10: committed <= committed + 1'b1;
                2'b01: committed <= committed - 1'b1;
                default: ;
            endcase
            if (abort_partial) begin
                write_lane <= 0;
            end else if (push) begin
                if (!partial)
                    line_address[write_slot] <= in_line;
                write_lane <= write_lane + 3'd1;
                if (commit_packet)
                    write_slot <= write_slot + 1'b1;
            end
            if (pop) begin
                read_lane <= read_lane + 3'd1;
                if (release_packet)
                    read_slot <= read_slot + 1'b1;
            end
        end
    end
endmodule
