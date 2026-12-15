// Tile-local state for ordinary intensity modifier volumes. The region walk
// supplies the matching geometry/depth and global group boundaries.
module fes_holly_shadow_bits (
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
    (* ramstyle = "M20K, no_rw_check" *) logic [2:0] states [1024];
    logic [2:0] ram_q, bypass_q, pending_op;
    logic [9:0] pending_address;
    logic pending, use_bypass, pending_hit;
    logic [2:0] old_state, next_state;
    logic advance, take, store;

    assign out_valid = !reset && pending && pending_op == APPLY;
    assign out_address = pending_address;
    assign old_state = use_bypass ? bypass_q : ram_q;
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

    always_ff @(posedge clk) begin
        if (store) states[pending_address] <= next_state;
        if (take) ram_q <= states[in_address];
        if (take) begin
            pending_address <= in_address;
            pending_op <= in_op;
            pending_hit <= in_hit;
            use_bypass <= store && in_address == pending_address;
            if (store && in_address == pending_address) bypass_q <= next_state;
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
