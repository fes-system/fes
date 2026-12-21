// SPDX-License-Identifier: MIT
// DIV/IDIV: a double-width dividend, single-width quotient and remainder.
// One quotient bit per cycle. Accept start in IDLE; done qualifies all outputs.
module pcp5_divide (
    input logic clk, reset, start, signed_op,
    input logic [1:0] width, // 0: byte, 1: word, 2: dword
    input logic [63:0] dividend,
    input logic [31:0] divisor,
    output logic busy, done, fault,
    output logic [31:0] quotient, remainder
);
    typedef enum logic [2:0] {IDLE, MAG_LO, MAG_HI, MAG_DEN, SEED, DIVIDE, FIN_Q, FIN_R} phase_t;
    phase_t phase;
    logic [1:0] size_q;
    logic signed_q, negative_dividend, negative_quotient, mag_borrow;
    logic [63:0] acc;
    logic [31:0] denominator;
    logic [5:0] left;
    assign busy = phase != IDLE;

    logic [63:0] extended_numerator;
    logic [31:0] extended_denominator, high_half, aligned_low, mask;
    always_comb begin
        case (width)
            0: begin
                extended_numerator = {{48{signed_op && dividend[15]}},dividend[15:0]};
                extended_denominator = {{24{signed_op && divisor[7]}},divisor[7:0]};
            end
            1: begin
                extended_numerator = {{32{signed_op && dividend[31]}},dividend[31:0]};
                extended_denominator = {{16{signed_op && divisor[15]}},divisor[15:0]};
            end
            default: begin extended_numerator=dividend; extended_denominator=divisor; end
        endcase
        case (size_q)
            0: begin high_half={24'd0,acc[15:8]}; aligned_low={acc[7:0],24'd0}; mask=32'hff; end
            1: begin high_half={16'd0,acc[31:16]}; aligned_low={acc[15:0],16'd0}; mask=32'hffff; end
            default: begin high_half=acc[63:32]; aligned_low=acc[31:0]; mask=32'hffff_ffff; end
        endcase
    end

    assign quotient = acc[31:0] & mask;
    assign remainder = acc[63:32] & mask;

    // One 33-bit subtractor serves magnitude negation, overflow seeding,
    // each restore-divide step, and sign restoration.
    logic [32:0] sub_a, sub_b;
    always_comb begin
        case (phase)
            DIVIDE: begin
                sub_a = {acc[63:32],acc[31]};
                sub_b = {1'b0,denominator};
            end
            SEED: begin
                sub_a = {1'b0,high_half};
                sub_b = {1'b0,denominator};
            end
            MAG_LO: begin
                sub_a = 33'd0;
                sub_b = {1'b0,acc[31:0]};
            end
            MAG_HI: begin
                sub_a = mag_borrow ? 33'h1_ffff_ffff : 33'd0;
                sub_b = {1'b0,acc[63:32]};
            end
            MAG_DEN: begin
                sub_a = 33'd0;
                sub_b = {1'b0,denominator};
            end
            FIN_Q: begin
                sub_a = 33'd0;
                sub_b = {1'b0,negative_quotient ? acc[31:0] : acc[63:32]};
            end
            default: begin // FIN_R
                sub_a = 33'd0;
                sub_b = {1'b0,acc[63:32]};
            end
        endcase
    end
    wire [33:0] diff = {1'b0,sub_a} - {1'b0,sub_b};
    wire take_bit = !diff[33];
    wire q_sign = (size_q == 0) ? acc[7] : (size_q == 1) ? acc[15] : acc[31];
    wire q_low_nz = (size_q == 0) ? |acc[6:0] : (size_q == 1) ? |acc[14:0] : |acc[30:0];
    wire signed_overflow = signed_q && q_sign && (!negative_quotient || q_low_nz);

    always_ff @(posedge clk) begin
        done <= 0;
        if (reset) begin
            phase <= IDLE;
            fault <= 0;
        end else case (phase)
            IDLE: if (start) begin
                acc <= extended_numerator;
                denominator <= extended_denominator;
                negative_dividend <= signed_op && extended_numerator[63];
                negative_quotient <= signed_op && (extended_numerator[63] ^ extended_denominator[31]);
                signed_q <= signed_op;
                size_q <= width;
                fault <= 0;
                phase <= (signed_op && extended_numerator[63]) ? MAG_LO :
                         (signed_op && extended_denominator[31]) ? MAG_DEN : SEED;
            end
            MAG_LO: begin
                acc[31:0] <= diff[31:0];
                mag_borrow <= (acc[31:0] != 0);
                phase <= (size_q == 2) ? MAG_HI :
                         (signed_q && denominator[31]) ? MAG_DEN : SEED;
            end
            MAG_HI: begin
                acc[63:32] <= diff[31:0];
                phase <= (signed_q && denominator[31]) ? MAG_DEN : SEED;
            end
            MAG_DEN: begin
                denominator <= diff[31:0];
                phase <= SEED;
            end
            SEED: if (!diff[33]) begin
                // Includes a zero denominator and any quotient wider than N bits.
                fault <= 1;
                done <= 1;
                phase <= IDLE;
            end else begin
                acc <= {high_half,aligned_low};
                left <= size_q==0 ? 6'd8 : size_q==1 ? 6'd16 : 6'd32;
                phase <= DIVIDE;
            end
            DIVIDE: begin
                acc <= {take_bit ? diff[31:0] : sub_a[31:0],acc[30:0],take_bit};
                left <= left-1'b1;
                if (left==1) phase <= FIN_Q;
            end
            FIN_Q: begin
                if (signed_overflow) begin
                    fault <= 1;
                    done <= 1;
                    phase <= IDLE;
                end else if (negative_quotient) begin
                    acc[31:0] <= diff[31:0];
                    if (negative_dividend) phase <= FIN_R;
                    else begin done <= 1; phase <= IDLE; end
                end else if (negative_dividend) begin
                    acc[63:32] <= diff[31:0];
                    done <= 1;
                    phase <= IDLE;
                end else begin
                    done <= 1;
                    phase <= IDLE;
                end
            end
            FIN_R: begin
                acc[63:32] <= diff[31:0];
                done <= 1;
                phase <= IDLE;
            end
            default: phase <= IDLE;
        endcase
    end
endmodule
