// SPDX-License-Identifier: MIT
// A package's 128-bit build ID in one block RAM, so the ID is not part of the
// logic Quartus places. The fit reads a fixed placeholder from
// fes-build-id.mif; the producer then writes the real ID into that file and
// replaces only the RAM's contents (scripts/build_id_rom.py). Two builds of the
// same design differ in these 128 bits and have the same placement and timing.
//
// Word n is build ID bits [32n+31:32n]. data is the word addressed at the last
// clock edge, so a reader that puts the word's number on its bus one clock
// before it samples needs no registers of its own.
module fes_build_id_rom #(
    parameter DEVICE_FAMILY = "Cyclone V"
) (
    input wire clk,
    input wire [1:0] word,
    output wire [31:0] data
);
    generate
        if (DEVICE_FAMILY == "Agilex 5") begin : agilex
            altera_syncram #(
                .operation_mode("ROM"), .ram_block_type("M20K"), .intended_device_family(DEVICE_FAMILY),
                .init_file("fes-build-id.mif"), .numwords_a(4), .widthad_a(2), .width_a(32),
                .width_byteena_a(1), .outdata_reg_a("UNREGISTERED"), .lpm_type("altera_syncram")
            ) rom (.clock0(clk), .address_a(word), .q_a(data));
        end else begin : cyclone
            altsyncram #(
                .operation_mode("ROM"), .ram_block_type("M10K"), .intended_device_family(DEVICE_FAMILY),
                .init_file("fes-build-id.mif"), .numwords_a(4), .widthad_a(2), .width_a(32),
                .width_byteena_a(1), .outdata_reg_a("UNREGISTERED"), .lpm_type("altsyncram")
            ) rom (.clock0(clk), .address_a(word), .q_a(data));
        end
    endgenerate
endmodule
