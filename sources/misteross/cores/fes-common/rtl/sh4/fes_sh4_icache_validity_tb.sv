// Model the 256 x 9 M20K used by the DE25 instruction cache.
/* verilator lint_off DECLFILENAME */
/* verilator lint_off UNUSEDSIGNAL */
/* verilator lint_off UNUSEDPARAM */
module altsyncram #(
    parameter intended_device_family = "",
    parameter ram_block_type = "",
    parameter operation_mode = "",
    parameter lpm_type = "",
    parameter int width_a = 9, widthad_a = 8, numwords_a = 256, width_byteena_a = 1,
    parameter int width_b = 9, widthad_b = 8, numwords_b = 256, width_byteena_b = 1,
    parameter address_reg_b = "", indata_reg_b = "", wrcontrol_wraddress_reg_b = "", rdcontrol_reg_b = "",
    parameter outdata_reg_a = "", outdata_reg_b = "", outdata_aclr_a = "", outdata_aclr_b = "",
    parameter clock_enable_input_a = "", clock_enable_input_b = "",
    parameter clock_enable_output_a = "", clock_enable_output_b = "",
    parameter power_up_uninitialized = "", read_during_write_mode_mixed_ports = ""
) (
    input  logic clock0, clock1,
    input  logic [widthad_a-1:0] address_a,
    input  logic [width_a-1:0] data_a,
    input  logic wren_a, rden_a,
    output logic [width_a-1:0] q_a,
    input  logic [widthad_b-1:0] address_b,
    input  logic [width_b-1:0] data_b,
    input  logic wren_b, rden_b,
    output logic [width_b-1:0] q_b,
    input  logic aclr0, aclr1, addressstall_a, addressstall_b,
    input  logic [width_byteena_a-1:0] byteena_a,
    input  logic [width_byteena_b-1:0] byteena_b,
    input  logic clocken0, clocken1, clocken2, clocken3,
    output logic [2:0] eccstatus
);
    logic [width_a-1:0] mem [0:numwords_a-1];
    initial begin
        assert (intended_device_family == "Agilex 5" && ram_block_type == "M20K");
        assert (operation_mode == "BIDIR_DUAL_PORT" && lpm_type == "altsyncram");
        assert (width_a == 9 && widthad_a == 8 && numwords_a == 256);
        assert (width_b == 9 && widthad_b == 8 && numwords_b == 256);
        assert (read_during_write_mode_mixed_ports == "DONT_CARE");
        assert (power_up_uninitialized == "FALSE");
        for (int i = 0; i < numwords_a; i++) mem[i] = '0;
    end
    always_ff @(posedge clock0) begin
        assert (!(wren_a && rden_a));
        assert (!(wren_b && wren_a && address_a == address_b));
        if (wren_a) mem[address_a] <= data_a;
        else if (rden_a) begin
            // A simultaneous clear on port B makes this value unspecified.
            // Alternate between a spurious valid line and a miss.
            if (wren_b && address_a == address_b) q_a <= {address_b[0], data_a[7:0]};
            else q_a <= mem[address_a];
        end
        if (wren_b) mem[address_b] <= data_b;
        else if (rden_b) q_b <= mem[address_b];
    end
    assign eccstatus = 3'b0;
endmodule
/* verilator lint_on DECLFILENAME */
/* verilator lint_on UNUSEDPARAM */
/* verilator lint_on UNUSEDSIGNAL */

module fes_sh4_icache_validity_tb;
    logic clk = 0, reset = 1, invalidate_all = 0;
    logic snoop = 0, update = 0, update_value = 0, lookup = 0;
    logic [7:0] snoop_index = 0, update_index = 0, lookup_index = 0;
    logic lookup_value;

    fes_icache_validity_banks dut (.*);

    task automatic tick();
        #5 clk = 1;
        #5 clk = 0;
    endtask

    task automatic expect_valid(input logic [7:0] idx, input logic expected, input string label);
        lookup = 1;
        lookup_index = idx;
        tick();
        lookup = 0;
        if (lookup_value !== expected)
            $fatal(1, "FAIL %s idx=%0h got=%0b expected=%0b", label, idx, lookup_value, expected);
    endtask

    initial begin
        tick();
        tick();
        reset = 0;
        expect_valid(8'h00, 0, "after_reset_0");
        expect_valid(8'h5a, 0, "after_reset_5a");

        update = 1; update_value = 1; update_index = 8'h5a; tick(); update = 0;
        expect_valid(8'h5a, 1, "set_5a");
        expect_valid(8'h5b, 0, "unset_5b");

        update = 1; update_value = 0; update_index = 8'h5a; tick(); update = 0;
        expect_valid(8'h5a, 0, "cleared_5a");

        update = 1; update_value = 1; update_index = 8'h23; tick(); update = 0;
        update = 1; update_value = 1; update_index = 8'h24; tick(); update = 0;
        snoop = 1; snoop_index = 8'h23; tick(); snoop = 0;
        expect_valid(8'h23, 0, "snoop_masked_23");
        expect_valid(8'h23, 0, "snoop_committed_23");
        expect_valid(8'h24, 1, "snoop_other_24");

        // Snoop + lookup different index on following edge (no port collision)
        update = 1; update_value = 1; update_index = 8'h77; tick(); update = 0;
        snoop = 1; snoop_index = 8'h24; tick(); snoop = 0;
        expect_valid(8'h77, 1, "snoop_24_lookup_77");
        expect_valid(8'h24, 0, "snoop_24_done");

        // Same-edge snoop + update on same index: snoop wins
        snoop = 1; snoop_index = 8'h33;
        update = 1; update_value = 1; update_index = 8'h33;
        tick();
        snoop = 0; update = 0;
        expect_valid(8'h33, 0, "same_edge_snoop_wins");

        // Newer update on cycle after snoop wins over pending clear
        snoop = 1; snoop_index = 8'h44; tick(); snoop = 0;
        update = 1; update_value = 1; update_index = 8'h44; tick(); update = 0;
        expect_valid(8'h44, 1, "newer_update_wins");

        // The current read sees the pre-edge bit. The snoop suppresses the next read.
        snoop = 1; snoop_index = 8'h44;
        expect_valid(8'h44, 1, "same_edge_lookup");
        snoop = 0;
        expect_valid(8'h44, 0, "pending_clear_seen");
        update = 1; update_value = 1; update_index = 8'h44; tick(); update = 0;

        invalidate_all = 1; tick(); invalidate_all = 0;
        expect_valid(8'h44, 0, "inv_all_44");
        expect_valid(8'h77, 0, "inv_all_77");

        // A line tagged with the old generation must not reappear after wrap.
        // Leave the entire array valid, including the row cleared on the last tick.
        for (int pass = 0; pass < 3; pass++) begin
            for (int i = 0; i < 256; i++) begin
                update = 1; update_value = 1; update_index = i[7:0]; tick();
            end
            update = 0;
            for (int i = 0; i < 256; i++) expect_valid(i[7:0], 1, "filled");
            for (int i = 0; i < 256; i++) begin
                // Read the same row port B clears. The first read must be
                // forwarded even if the RAM model supplies a miss.
                invalidate_all = pass != 1;
                reset = pass == 1;
                expect_valid(dut.epoch, i == 0, "sweep_pre_edge");
            end
            reset = 0; invalidate_all = 0;
            for (int i = 0; i < 256; i++) expect_valid(i[7:0], 0, "after_wrap");
            // Start the next sweep on a different row.
            invalidate_all = 1; tick(); invalidate_all = 0;
        end
        $display("PASS fes_sh4_icache_validity_tb");
        $finish;
    end
endmodule
