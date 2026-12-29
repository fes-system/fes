`timescale 1ns/1ps
/* verilator lint_off DECLFILENAME */
/* verilator lint_off UNUSEDSIGNAL */
/* verilator lint_off UNUSEDPARAM */
module altsyncram #(
    parameter intended_device_family = "",
    parameter ram_block_type = "",
    parameter operation_mode = "",
    parameter lpm_type = "",
    parameter int width_a = 20, widthad_a = 8, numwords_a = 256, width_byteena_a = 1,
    parameter int width_b = 20, widthad_b = 8, numwords_b = 256, width_byteena_b = 1,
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
        assert (width_a == 20 && widthad_a == 8 && numwords_a == 256);
        for (int i = 0; i < numwords_a; i++) mem[i] = '0;
    end
    always_ff @(posedge clock0) begin
        assert (!(wren_a && rden_a));
        assert (!(wren_b && (wren_a || rden_a) && address_a == address_b));
        if (wren_a) mem[address_a] <= data_a;
        else if (rden_a) q_a <= mem[address_a];
        if (wren_b) mem[address_b] <= data_b;
        else if (rden_b) q_b <= mem[address_b];
    end
    assign eccstatus = 3'b0;
endmodule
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
        // Reset clears all validity
        tick();
        tick();
        reset = 0;
        expect_valid(8'h00, 0, "after_reset_0");
        expect_valid(8'h5a, 0, "after_reset_5a");

        // Update valid and read back
        update = 1; update_value = 1; update_index = 8'h5a; tick(); update = 0;
        expect_valid(8'h5a, 1, "set_5a");
        expect_valid(8'h5b, 0, "unset_5b");

        // Clear via update=0
        update = 1; update_value = 0; update_index = 8'h5a; tick(); update = 0;
        expect_valid(8'h5a, 0, "cleared_5a");

        // Snoop then immediate lookup on same index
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

        // Global invalidation in 1 cycle
        invalidate_all = 1; tick(); invalidate_all = 0;
        expect_valid(8'h44, 0, "inv_all_44");
        expect_valid(8'h77, 0, "inv_all_77");

        // Soft reset invalidates cached lines
        update = 1; update_value = 1; update_index = 8'h88; tick(); update = 0;
        expect_valid(8'h88, 1, "pre_soft_reset");
        reset = 1; tick(); reset = 0;
        expect_valid(8'h88, 0, "post_soft_reset");

        // Exercise real 20-bit epoch wrap-around sweep through invalidate_all.
        // Set line 0x99 valid at epoch 1 (after a fresh reset), then wrap to 1 again.
        reset = 1; tick(); reset = 0;
        // Advance through full 20-bit cycle back to epoch 1 via wrap sweep.
        for (int i = 0; i < (1 << 20); i++) begin
            invalidate_all = 1; tick(); invalidate_all = 0;
            if (dut.epoch == 20'd1) break;
        end
        // Finish the wrap sweep that brought us to epoch 1.
        for (int i = 0; i < 260; i++) tick();
        if (dut.epoch !== 20'd1)
            $fatal(1, "FAIL wrap_did_not_reach_epoch_1 got=%0h", dut.epoch);
        update = 1; update_value = 1; update_index = 8'h99; tick(); update = 0;
        expect_valid(8'h99, 1, "pre_wrap_99");
        // Advance until epoch wraps back to 1 (2^20 - 1 pulses for 1..0xfffff).
        for (int i = 0; i < ((1 << 20) - 1); i++) begin
            invalidate_all = 1; tick(); invalidate_all = 0;
        end
        if (dut.epoch !== 20'd1 || !dut.wrap_clearing)
            $fatal(1, "FAIL wrap_not_started epoch=%0h clearing=%0b", dut.epoch, dut.wrap_clearing);
        // During sweep lookups report invalid
        expect_valid(8'h99, 0, "during_wrap_99");
        for (int i = 0; i < 260; i++) tick();
        expect_valid(8'h99, 0, "post_wrap_99");
        update = 1; update_value = 1; update_index = 8'haa; tick(); update = 0;
        expect_valid(8'haa, 1, "post_wrap_set_aa");

        $display("PASS fes_sh4_icache_validity_tb");
        $finish;
    end
endmodule
/* verilator lint_on DECLFILENAME */
