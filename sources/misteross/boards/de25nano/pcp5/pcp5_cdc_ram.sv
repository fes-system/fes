// SPDX-License-Identifier: MIT
// Native Quartus hard RAM. The board frontend sees only its checked port
// declaration. Both used ports keep their own clocks through Quartus mapping.
module pcp5_cdc_ram #(
    parameter integer W = 64
) (
    input wire wr_clk, wr, wr_addr,
    input wire [W-1:0] wr_data,
    input wire rd_clk, rd, rd_addr,
    output wire [W-1:0] rd_data
);
    altera_syncram #(
        .operation_mode("DUAL_PORT"), .ram_block_type("M20K"),
        .address_reg_b("CLOCK1"), .outdata_reg_b("UNREGISTERED"),
        .clock_enable_input_a("BYPASS"), .clock_enable_input_b("BYPASS"),
        .clock_enable_output_b("BYPASS"), .power_up_uninitialized("TRUE"),
        .read_during_write_mode_mixed_ports("DONT_CARE"),
        .numwords_a(2), .numwords_b(2), .widthad_a(1), .widthad_b(1),
        .width_a(W), .width_b(W), .width_byteena_a(1)
    ) data_store (
        .clock0(wr_clk), .wren_a(wr), .address_a(wr_addr), .data_a(wr_data),
        .clock1(rd_clk), .address_b(rd_addr), .q_b(rd_data),
        .aclr0(1'b0), .aclr1(1'b0), .sclr(1'b0),
        .address2_a(1'b1), .address2_b(1'b1),
        .addressstall_a(1'b0), .addressstall_b(1'b0),
        .byteena_a(1'b1), .byteena_b(1'b1),
        .clocken0(1'b1), .clocken1(1'b1), .clocken2(1'b1), .clocken3(1'b1),
        .data_b({W{1'b0}}), .rden_a(1'b1), .rden_b(rd), .wren_b(1'b0),
        .q_a(), .eccstatus(), .eccencbypass(1'b0), .eccencparity(8'd0)
    );
endmodule
