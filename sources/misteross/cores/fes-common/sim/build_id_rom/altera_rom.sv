// SPDX-License-Identifier: MIT
// The ROM fes_build_id_rom.v asks of both Quartus editions: registered
// address, registered output. The bench writes the memory file's words as
// plain hexadecimal, which $readmemh reads, under the same name.
module altera_rom_model #(
    parameter operation_mode = "", ram_block_type = "", intended_device_family = "", init_file = "",
    parameter outdata_reg_a = "", lpm_type = "",
    parameter integer numwords_a = 0, widthad_a = 1, width_a = 1, width_byteena_a = 1
) (
    input logic clock0,
    input logic [widthad_a-1:0] address_a,
    output logic [width_a-1:0] q_a
);
    logic [width_a-1:0] memory[numwords_a];
    logic [widthad_a-1:0] address;
    initial begin
        if (operation_mode != "ROM" || outdata_reg_a != "CLOCK0" || width_byteena_a != 1) $fatal(1, "ROM parameters");
        $readmemh(init_file, memory);
    end
    always_ff @(posedge clock0) begin
        address <= address_a;
        q_a <= memory[address];
    end
endmodule
`define ROM(name) \
module name #( \
    parameter operation_mode = "", ram_block_type = "", intended_device_family = "", init_file = "", \
    parameter outdata_reg_a = "", lpm_type = "", \
    parameter integer numwords_a = 0, widthad_a = 1, width_a = 1, width_byteena_a = 1 \
) (input logic clock0, input logic [widthad_a-1:0] address_a, output logic [width_a-1:0] q_a); \
    altera_rom_model #(.operation_mode(operation_mode), .ram_block_type(ram_block_type), \
        .intended_device_family(intended_device_family), .init_file(init_file), .outdata_reg_a(outdata_reg_a), \
        .lpm_type(lpm_type), .numwords_a(numwords_a), .widthad_a(widthad_a), .width_a(width_a), \
        .width_byteena_a(width_byteena_a)) model (.*); \
endmodule
`ROM(altsyncram)
`ROM(altera_syncram)
