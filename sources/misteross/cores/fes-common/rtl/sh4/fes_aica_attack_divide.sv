module fes_aica_attack_divide (
    input logic clk, reset, start,
    input logic [25:0] aeg,
    input logic [5:0] rate,
    input logic load_denominator, load_factor,
    input logic [31:0] table_word,
    output logic busy, done,
    output logic [25:0] quotient
);
    typedef enum logic [2:0] {IDLE, ESTIMATE, LOW, HIGH, CORRECT} state_t;
    state_t state;
    logic [25:0] value, factor, upper;
    logic [31:0] denominator;
    logic [51:0] product;
    logic [41:0] low_product;
    logic [25:0] lhs, rhs;
    (* multstyle = "dsp" *) wire [51:0] multiplied = lhs * rhs;
    wire [25:0] candidate = product[51:26]+26'd1;
    wire [42:0] correction = {product[26:0],16'b0}+{1'b0,low_product};
    always_comb begin
        lhs = 0;
        rhs = 0;
        case (state)
            ESTIMATE: begin lhs = value; rhs = factor; end
            LOW: begin lhs = candidate; rhs = {10'd0,denominator[15:0]}; end
            HIGH: begin lhs = upper; rhs = {10'd0,denominator[31:16]}; end
            default: ;
        endcase
    end
    assign busy = state != IDLE;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        (load_denominator || load_factor) |-> !busy && !start);
`endif
    always_ff @(posedge clk) begin
        if (reset) begin
            state <= IDLE;
            done <= 0;
            quotient <= 0;
        end else begin
            // The caller has these two words ready while still loading
            // voice configuration, before the next start can be asserted.
            if (load_denominator) denominator <= table_word;
            if (load_factor) factor <= table_word[25:0];
            case (state)
                IDLE: if (start) begin
                    case (rate)
                        0,1: begin quotient <= 0; done <= 1; end
                        62,63: begin quotient <= aeg; done <= 1; end
                        default: begin
                            value <= aeg;
                            state <= ESTIMATE;
                            done <= 0;
                        end
                    endcase
                end
                ESTIMATE: begin
                    product <= multiplied;
                    state <= LOW;
                end
                LOW: begin
                    upper <= candidate;
                    product <= multiplied;
                    state <= HIGH;
                end
                HIGH: begin
                    low_product <= product[41:0];
                    product <= multiplied;
                    state <= CORRECT;
                end
                CORRECT: begin
                    quotient <= correction <= {1'b0,value,16'b0} ? upper : upper - 26'd1;
                    done <= 1;
                    state <= IDLE;
                end
                default: state <= IDLE;
            endcase
        end
    end
endmodule
