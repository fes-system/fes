// SPDX-License-Identifier: GPL-2.0-or-later
// Convert native 44.1 kHz PCM for the fixed DE25 audio PLL. Share one
// interpolation DSP and quotient stage between independent stereo channels.
module fes_dreamcast_audio_rate #(
    parameter int DEN = 453125, STEP = 416304
)(
    input logic clk, reset, in_valid, source_take,
    input logic signed [15:0] in_l, in_r,
    output logic signed [15:0] out_l, out_r,
    output logic ready, underflow, overflow
);
    localparam int P = $clog2(DEN);
    logic [2:0] head, tail;
    logic [3:0] stored;
    logic [P-1:0] phase;
    logic armed, pair_valid;
    logic [15:0] pair_l, pair_r, pending_l;
    typedef enum logic [1:0] {IDLE, LOAD, MULTIPLY, DIVIDE} state_t;
    state_t state;
    logic right;
    logic [15:0] sample_x, magnitude;
    logic negative;
    logic [P-1:0] remainder;
    logic [15:0] dividend, quotient;
    logic [3:0] digit;

    wire [P:0] sum = {1'b0,phase} + (P+1)'(STEP);
    wire step_sample = sum >= (P+1)'(DEN);
    wire consume = source_take && ready && step_sample;
    wire starved = source_take && armed && !ready;
    wire full_drop = in_valid && stored == 8 && !consume;
    // The pair is fetched on the existing IDLE-to-LOAD edge. Adjacent
    // slots are on opposite banks, even across ring index 7 to 0.
    wire start_pair = !pair_valid && (stored >= 4 || (armed && stored >= 2));
    wire load_pair = !reset && !starved && !full_drop && state == IDLE && start_pair;
    wire push = !reset && !starved && !full_drop && in_valid;
    logic read_parity;
    logic [31:0] sample_bank0, sample_bank1;
    wire [1:0] bank0_addr = head[2:1] + 2'(head[0]);
    wire [1:0] bank1_addr = head[2:1];
    (* ramstyle = "MLAB, no_rw_check" *) logic [31:0] reservoir_even [0:3];
    (* ramstyle = "MLAB, no_rw_check" *) logic [31:0] reservoir_odd [0:3];
    always_ff @(posedge clk) begin
        if (load_pair) begin
            read_parity <= head[0];
            sample_bank0 <= reservoir_even[bank0_addr];
            sample_bank1 <= reservoir_odd[bank1_addr];
        end
        if (push && !tail[0])
            reservoir_even[tail[2:1]] <= {in_l, in_r};
        if (push && tail[0])
            reservoir_odd[tail[2:1]] <= {in_l, in_r};
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        load_pair && push |-> tail != head && tail != 3'(head+1'b1));
`endif
    wire [31:0] a = read_parity ? sample_bank1 : sample_bank0;
    wire [31:0] b = read_parity ? sample_bank0 : sample_bank1;
    wire [15:0] x = right ? a[15:0] : a[31:16];
    wire [15:0] y = right ? b[15:0] : b[31:16];
    wire signed [16:0] delta = 17'($signed(y)) - 17'($signed(x));
    (* multstyle = "dsp" *) wire [P+15:0] product = magnitude * phase;

    // abs(delta) < 2^16 and phase < DEN imply that the upper product
    // bits already form a valid remainder. Only 16 quotient digits remain.
    wire [P:0] trial = {remainder, dividend[15]};
    wire carry = trial >= (P+1)'(DEN);
    wire [P:0] reduced = carry ? trial - (P+1)'(DEN) : trial;
    wire [15:0] next_q = {quotient[14:0],carry};
    wire [15:0] interpolated = negative ? sample_x-next_q : sample_x+next_q;

    assign ready = !reset && pair_valid;
    assign out_l = ready ? $signed(pair_l) : 16'sd0;
    assign out_r = ready ? $signed(pair_r) : 16'sd0;

    always_ff @(posedge clk) begin
        if (reset) begin
            head <= 0; tail <= 0; stored <= 0; phase <= 0; armed <= 0;
            pair_valid <= 0; state <= IDLE; right <= 0;
            underflow <= 0; overflow <= 0;
        end else if (starved || full_drop) begin
            // A discontinuity cancels both the live pair and any partial
            // computation. Never reuse samples across an epoch change.
            head <= 0; tail <= 0; stored <= 0; phase <= 0; armed <= 0;
            pair_valid <= 0; state <= IDLE; right <= 0;
            underflow <= underflow || starved;
            overflow <= overflow || full_drop;
        end else begin
            if (in_valid) begin
                tail <= tail+1'b1;
            end
            if (source_take && ready) begin
                phase <= step_sample ? P'(sum - (P+1)'(DEN)) : P'(sum);
                pair_valid <= 0;
            end
            if (consume) head <= head+1'b1;
            case ({in_valid,consume})
                2'b10: stored <= stored + 1'b1;
                2'b01: stored <= stored - 1'b1;
                default: ;
            endcase

            case (state)
                IDLE: if (start_pair) begin
                    right <= 0;
                    state <= LOAD;
                end
                LOAD: begin
                    sample_x <= x;
                    negative <= delta[16];
                    magnitude <= delta[16] ? -delta[15:0] : delta[15:0];
                    state <= MULTIPLY;
                end
                MULTIPLY: begin
                    remainder <= product[P+15:16];
                    dividend <= product[15:0];
                    quotient <= 0;
                    digit <= 0;
                    state <= DIVIDE;
                end
                DIVIDE: begin
                    remainder <= P'(reduced);
                    dividend <= {dividend[14:0],1'b0};
                    quotient <= next_q;
                    digit <= digit+1'b1;
                    if (&digit) begin
                        if (!right) begin
                            pending_l <= interpolated;
                            right <= 1;
                            state <= LOAD;
                        end else begin
                            pair_l <= pending_l;
                            pair_r <= interpolated;
                            pair_valid <= 1;
                            armed <= 1;
                            state <= IDLE;
                        end
                    end
                end
                default: state <= IDLE;
            endcase
        end
    end
endmodule
