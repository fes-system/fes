// SPDX-License-Identifier: GPL-2.0-or-later
// FES NMOS arithmetic. Decimal correction affects the stored byte and carry.
// Z follows the binary sum; ADC's N and V see the decimal half carry before
// high digit correction. SBC takes all flags from the binary difference.
module cpu6502_alu(
    input wire [7:0] a, b,
    input wire carry, subtract, decimal_mode,
    output wire [7:0] result,
    output wire n, v, z, c
);
    wire [7:0] rhs = subtract ? ~b : b;
    wire [8:0] binary_sum = {1'b0,a} + {1'b0,rhs} + {8'd0,carry};
    wire [4:0] low = {1'b0,a[3:0]} + {1'b0,rhs[3:0]} + {4'd0,carry};
    wire half = subtract ? low[4] : low >= 10;
    wire [4:0] high = {1'b0,a[7:4]} + {1'b0,rhs[7:4]} + {4'd0,half};
    wire full = subtract ? high[4] : high >= 10;
    wire [3:0] correction = subtract ? 4'ha : 4'h6;
    wire [3:0] units = low[3:0] + ((half ^ subtract) ? correction : 4'd0);
    wire [3:0] tens = high[3:0] + ((full ^ subtract) ? correction : 4'd0);
    assign result = decimal_mode ? {tens,units} : binary_sum[7:0];
    assign n = decimal_mode ? high[3] : binary_sum[7];
    assign v = (a[7] == rhs[7]) && (a[7] != n);
    assign z = binary_sum[7:0] == 0;
    assign c = decimal_mode ? full : binary_sum[8];
endmodule
