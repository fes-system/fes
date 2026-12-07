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
    input logic out_ready
);
    typedef enum logic [1:0] {EMPTY, FILL, DRAIN} state_t;
    state_t state;
    logic [2:0] lane;
    logic [28:5] line_address;
    logic [31:0] words [0:7];

    wire pending = state != EMPTY;
    assign order_block = pending && ordered_access;
    localparam logic [1:0] C2 = 2'd0, SORT = 2'd1, SQ = 2'd2;
    assign selected_source = existing_owned ? existing_owner : pending ? SQ :
                             sort_offer ? SORT : in_valid ? SQ : C2;
    assign in_ready = !reset && !abort_partial && !ta_reset && state != DRAIN && selected_source == SQ;
    assign out_valid = !reset && !ta_reset && state == DRAIN;
    assign out_last = &lane;
    assign out_address = {line_address, lane, 2'b00};
    assign out_data = words[lane];

    always_ff @(posedge clk) begin
        if (reset || (abort_partial && state == FILL)) begin
            state <= EMPTY;
            lane <= 0;
        end else if (in_valid && in_ready) begin
            if (state == EMPTY)
                line_address <= in_line;
            words[lane] <= in_data;
            lane <= lane + 3'd1;
            state <= (&lane) ? DRAIN : FILL;
        end else if (out_valid && out_ready) begin
            lane <= lane + 3'd1;
            if (&lane) state <= EMPTY;
        end
    end
endmodule
