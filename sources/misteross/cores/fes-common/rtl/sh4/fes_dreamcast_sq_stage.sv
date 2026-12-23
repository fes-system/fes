module fes_dreamcast_sq_stage (
    input logic clk, reset, abort_partial, ta_reset,
    input logic in_valid, ordered_access,
    input logic existing_owned, sort_offer,
    input logic [1:0] existing_owner,
    output logic [1:0] selected_source,
    input logic [28:5] in_line,
    input logic [31:0] in_data,
    output logic in_ready, order_block,
    output logic out_valid, out_last,
    output logic [28:0] out_address,
    output logic [31:0] out_data,
`ifdef FES_DC_LEAN_TELEMETRY
    output logic trace_full,
`endif
    input logic out_ready
);
    // Count only committed packets. The uncommitted tail, if any, owns
    // write_slot until word seven or a CPU watchdog abort.
    logic read_slot, write_slot;
    logic [1:0] committed;
    logic [2:0] write_lane, read_lane;
    logic [28:5] line_address [0:1];
    (* ramstyle = "M20K" *) logic [31:0] words [0:15];
    wire partial = write_lane != 0;
    wire pending = committed != 0 || partial;
    assign order_block = pending && ordered_access;
    localparam logic [1:0] C2 = 2'd0, SORT = 2'd1, SQ = 2'd2;
    assign selected_source = existing_owned ? existing_owner : pending ? SQ :
                             sort_offer ? SORT : in_valid ? SQ : C2;
    // A waiting Sort source would win the next empty claim in depth one.
    // Do not jump it at the boundary. A tail already admitted owns its slot.
    wire defer_new_tail = !partial && committed != 0 && sort_offer;
    assign in_ready = !reset && !abort_partial && !ta_reset && committed != 2 &&
                      selected_source == SQ && !defer_new_tail;
`ifdef FES_DC_LEAN_TELEMETRY
    assign trace_full = committed == 2;
`endif
    assign out_valid = !reset && !ta_reset && committed != 0;
    assign out_last = &read_lane;
    assign out_address = {line_address[read_slot], read_lane, 2'b00};
    assign out_data = words[{read_slot, read_lane}];

    wire push = in_valid && in_ready;
    wire pop = out_valid && out_ready;
    wire commit_packet = push && (&write_lane);
    wire release_packet = pop && out_last;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset) committed <= 2);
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
                2'b10: committed <= committed + 2'd1;
                2'b01: committed <= committed - 2'd1;
                default: ;
            endcase
            if (abort_partial) begin
                write_lane <= 0;
            end else if (push) begin
                if (!partial)
                    line_address[write_slot] <= in_line;
                words[{write_slot, write_lane}] <= in_data;
                write_lane <= write_lane + 3'd1;
                if (commit_packet)
                    write_slot <= !write_slot;
            end
            if (pop) begin
                read_lane <= read_lane + 3'd1;
                if (release_packet)
                    read_slot <= !read_slot;
            end
        end
    end
endmodule
