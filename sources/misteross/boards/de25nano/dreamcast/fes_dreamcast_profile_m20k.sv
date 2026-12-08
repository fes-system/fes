// One 32-bit slice of an atomic host snapshot, hard mapped in the DE25
// Quartus lane. Read address is sampled at the host request edge. The
// consumer holds the result externally rather than depending on RAM output
// behavior during idle clocks or a future publication.
module fes_dreamcast_profile_m20k (
    input logic clk, write_enable,
    input logic [3:0] write_slot, read_slot,
    input logic [31:0] write_data,
    output logic [31:0] read_data
);
    // The unused write-port output and ECC status are intentionally open.
    /* verilator lint_off PINCONNECTEMPTY */
    altsyncram #(
        .intended_device_family("Agilex 5"), .ram_block_type("M20K"),
        .operation_mode("DUAL_PORT"), .lpm_type("altsyncram"),
        .width_a(32), .widthad_a(4), .numwords_a(16), .width_byteena_a(1),
        .width_b(32), .widthad_b(4), .numwords_b(16), .width_byteena_b(1),
        .address_reg_b("CLOCK0"), .rdcontrol_reg_b("CLOCK0"),
        .outdata_reg_a("UNREGISTERED"), .outdata_reg_b("UNREGISTERED"),
        .outdata_aclr_a("NONE"), .outdata_aclr_b("NONE"),
        .clock_enable_input_a("BYPASS"), .clock_enable_input_b("BYPASS"),
        .clock_enable_output_a("BYPASS"), .clock_enable_output_b("BYPASS"),
        .power_up_uninitialized("TRUE"), .read_during_write_mode_mixed_ports("DONT_CARE")
    ) ram (
        .clock0(clk), .clock1(1'b1),
        .address_a(write_slot), .data_a(write_data), .wren_a(write_enable), .rden_a(1'b1), .q_a(),
        .address_b(read_slot), .data_b(32'd0), .wren_b(1'b0), .rden_b(1'b1), .q_b(read_data),
        .aclr0(1'b0), .aclr1(1'b0), .addressstall_a(1'b0), .addressstall_b(1'b0),
        .byteena_a(1'b1), .byteena_b(1'b1),
        .clocken0(1'b1), .clocken1(1'b1), .clocken2(1'b1), .clocken3(1'b1), .eccstatus()
    );
    /* verilator lint_on PINCONNECTEMPTY */
endmodule
