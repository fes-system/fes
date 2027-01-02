// SPDX-License-Identifier: MIT
// A package's 128-bit build ID from a small block RAM, so the ID is not part
// of the logic Quartus places. The fit reads a fixed placeholder from
// fes-build-id.mif; the producer then writes the real ID into that file and
// replaces only the RAM's contents (scripts/build_id_rom.py). Two builds of the
// same design differ in these 128 bits and have the same placement and timing.
//
// Eight 16-bit words are read in turn for ever, without a reset: build_id is
// whole within twelve clocks of configuration and never changes after that.
module fes_build_id_rom #(
    parameter DEVICE_FAMILY = "Cyclone V"
) (
    input wire clk,
    output wire [127:0] build_id
);
    reg [2:0] address = 3'd0, read_address = 3'd0, word = 3'd0;
    wire [15:0] data;
    // The RAM registers its address and its output, so data is the word
    // addressed two clocks ago.
    always @(posedge clk) begin
        address <= address + 3'd1;
        read_address <= address;
        word <= read_address;
    end

    // Word 0 holds the ID's first four hexadecimal digits.
    genvar n;
    generate
        for (n = 0; n < 8; n = n + 1) begin : words
            localparam [2:0] INDEX = n;
            reg [15:0] value = 16'd0;
            always @(posedge clk) if (word == INDEX) value <= data;
            assign build_id[127 - 16*n -: 16] = value;
        end
        if (DEVICE_FAMILY == "Agilex 5") begin : agilex
            altera_syncram #(
                .operation_mode("ROM"), .ram_block_type("M20K"), .intended_device_family(DEVICE_FAMILY),
                .init_file("fes-build-id.mif"), .numwords_a(8), .widthad_a(3), .width_a(16),
                .width_byteena_a(1), .outdata_reg_a("CLOCK0"), .lpm_type("altera_syncram")
            ) rom (.clock0(clk), .address_a(address), .q_a(data));
        end else begin : cyclone
            altsyncram #(
                .operation_mode("ROM"), .ram_block_type("M10K"), .intended_device_family(DEVICE_FAMILY),
                .init_file("fes-build-id.mif"), .numwords_a(8), .widthad_a(3), .width_a(16),
                .width_byteena_a(1), .outdata_reg_a("CLOCK0"), .lpm_type("altsyncram")
            ) rom (.clock0(clk), .address_a(address), .q_a(data));
        end
    endgenerate
endmodule
