// SPDX-License-Identifier: MIT
// The computer mailbox with its build ID in the memory, joined as the pc386
// tops join them: the ID word follows the request's index.
module build_id_mailbox (
    input logic clk,
    input logic [31:0] gpo,
    output logic [31:0] gpi
);
    wire [31:0] word;
    fes_build_id_rom rom (.clk(clk), .word(~gpo[18:17]), .data(word));
    /* verilator lint_off PINMISSING */
    fes_computer_mailbox endpoint (.clk(clk), .gpo(gpo), .build_id({4{word}}), .gpi(gpi));
    /* verilator lint_on PINMISSING */
endmodule
