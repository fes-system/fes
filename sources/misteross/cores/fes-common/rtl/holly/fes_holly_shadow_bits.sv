// Tile-local state for ordinary intensity modifier volumes. The region walk
// supplies the matching geometry/depth and global group boundaries.
module fes_holly_shadow_bits #(parameter bit QUAD_CLEAR = 0) (
    input  logic clk, reset,
    input  logic in_valid,
    output logic in_ready,
    input  logic [2:0] in_op,
    input  logic [9:0] in_address,
    input  logic in_hit,
    output logic out_valid,
    input  logic out_ready,
    output logic [9:0] out_address,
    output logic out_shade
);
    localparam logic [2:0] INITIALIZE = 0, RECEIVER = 1, PARITY = 2,
                           UNION = 3, INCLUSION = 4, EXCLUSION = 5, APPLY = 6;
    // Bits [2:0] are the current receiver, temporary parity/coverage and
    // committed area. Initialization rides the host tile clear, not a reset
    // pin on the array. Only APPLY produces a handshake result.
    logic [2:0] pending_op;
    logic [9:0] pending_address;
    logic pending, pending_hit;
    logic [2:0] old_state, next_state;
    logic advance, take, store;

    assign out_valid = !reset && pending && pending_op == APPLY;
    assign out_address = pending_address;
    assign out_shade = pending_hit && old_state[2] && old_state[0];
    assign advance = !out_valid || out_ready;
    assign in_ready = !reset && advance;
    assign take = in_ready && in_valid;

    always_comb begin
        store = !reset && pending && advance;
        next_state = old_state;
        case (pending_op)
            INITIALIZE: next_state = '0;
            RECEIVER: next_state[2] = pending_hit;
            PARITY: if (pending_hit) next_state[1] = !old_state[1]; else store = 0;
            UNION: if (pending_hit) next_state[1] = 1; else store = 0;
            INCLUSION: if (pending_hit) next_state[1:0] = {1'b0, old_state[0] | old_state[1]}; else store = 0;
            EXCLUSION: if (pending_hit) next_state[1:0] = {1'b0, old_state[0] & !old_state[1]}; else store = 0;
            APPLY: if (pending_hit) next_state[1:0] = 0; else store = 0;
            default: store = 0;
        endcase
    end

    // INITIALIZE broadcasts only for aligned four-pixel tile clears.
    localparam int LG = QUAD_CLEAR ? 2 : 0;
    // A tile operation writes only its own previously read group.
    // Forward the complete updated group to the next request, even
    // when it selects a different pixel. Broadcast clears use all lanes.
    typedef logic [(1<<LG)-1:0][2:0] group_t;
    localparam int WIDTH = 3 << LG;
    (* ramstyle = "M20K, no_rw_check" *) logic [WIDTH-1:0] states [1024>>LG];
    logic [WIDTH-1:0] bank_data;
    group_t read_data, write_data, forwarded;
    logic use_forward;
    wire same_group = store && in_address[9:LG] == pending_address[9:LG];
    assign read_data = use_forward ? forwarded : group_t'(bank_data);
    if (QUAD_CLEAR) begin : read_quad
        assign old_state = read_data[pending_address[1:0]];
    end else begin : read_single
        assign old_state = read_data[0];
    end
    for (genvar n=0; n<(1<<LG); n++) begin : update
        assign write_data[n] = (!QUAD_CLEAR || pending_op == INITIALIZE ||
            pending_address[1:0] == 2'(n)) ? next_state : read_data[n];
    end
    always_ff @(posedge clk) begin
        if (store) states[pending_address[9:LG]] <= write_data;
        // The memory output register has a single source. Suppress the
        // physical read on a collision and bypass the whole merged word.
        if (take && !same_group) bank_data <= states[in_address[9:LG]];
        if (take) begin
            use_forward <= same_group;
            forwarded <= write_data;
        end
    end
    always_ff @(posedge clk) begin
        if (take) begin
            pending_address <= in_address;
            pending_op <= in_op;
            pending_hit <= in_hit;
        end
        if (reset) pending <= 0;
        else if (advance) pending <= take;
    end

`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset) take |-> in_op <= APPLY);
    assert property (@(posedge clk) disable iff (reset)
        out_valid && !out_ready |=> out_valid && $stable({out_address,out_shade}));
`endif
endmodule
