module fes_sh4_fp_arithmetic_tb(input logic clk, output logic finished);
    logic reset = 1, start = 0;
    logic wide, multiply = 0, divide = 0, square_root = 0, subtract, toward_zero, flush_denormals;
    logic [2:0] transfer = 0;
    logic reciprocal_root = 0;
    logic [31:0] addend = 0;
    logic [63:0] lhs, rhs, value;
    logic [5:0] causes;
    logic done, unused_normal_operands;

    fes_sh4_fp_arithmetic dut (.normal_operands(unused_normal_operands), .*);

    task automatic check(
        input logic [3:0] mode,
        input logic [63:0] a, b, expected,
        input logic [5:0] expected_causes,
        input int max_latency = 160
    );
        int elapsed;
        @(negedge clk);
        {wide, subtract, toward_zero, flush_denormals} = mode;
        lhs = a;
        rhs = b;
        start = 1;
        @(negedge clk);
        start = 0;
        elapsed = 1;
        while (!done && elapsed < max_latency) begin
            @(negedge clk);
            elapsed++;
        end
        assert (done) else $fatal(1, "FP arithmetic %h %h exceeded %0d clocks", a, b, max_latency);
        assert (causes == expected_causes && (expected_causes[5] || value == expected))
            else $fatal(1, "FP arithmetic mode %h %h %h: got %h/%h expected %h/%h",
                        mode, a, b, value, causes, expected, expected_causes);
        wait (!done);
    endtask

    task automatic reset_sweep(
        input logic [3:0] mode,
        input logic [63:0] a, b, expected,
        input logic [5:0] expected_causes,
        input int max_latency = 160
    );
        logic [6:0] operation;
        logic [63:0] before_value;
        logic [5:0] before_causes;
        logic before_normal;
        int latency, elapsed;
        operation = {multiply, divide, square_root, reciprocal_root, transfer};
        @(negedge clk);
        {wide, subtract, toward_zero, flush_denormals} = mode;
        lhs = a;
        rhs = b;
        start = 1;
        @(negedge clk);
        start = 0;
        latency = 1;
        while (!done && latency < max_latency) begin
            @(negedge clk);
            latency++;
        end
        assert (done && causes == expected_causes && (expected_causes[5] || value == expected))
            else $fatal(1, "FP reset sweep baseline transfer=%0d result %h/%h expected %h/%h",
                        transfer, value, causes, expected, expected_causes);
        @(negedge clk);

        // Reset on every edge from launch through DONE. Prime a distinct
        // result before each cancellation so an escaped data write is visible.
        for (int cut = 0; cut <= latency; ++cut) begin
            {multiply, divide, square_root, reciprocal_root, transfer} = '0;
            check(0, 64'h3f80_0000, 64'h4000_0000, 64'h4040_0000, 0);
            @(negedge clk);
            {multiply, divide, square_root, reciprocal_root, transfer} = operation;
            {wide, subtract, toward_zero, flush_denormals} = mode;
            lhs = a;
            rhs = b;
            start = 1;
            if (cut != 0) begin
                @(negedge clk);
                start = 0;
                repeat (cut - 1) @(negedge clk);
            end
            assert (done == (cut == latency))
                else $fatal(1, "FP completion shifted before reset at edge %0d/%0d", cut, latency);
            if (cut != latency || expected_causes[5])
                assert (value == 64'h4040_0000)
                    else $fatal(1, "FP value escaped before a successful completion");
            before_value = value;
            before_causes = causes;
            before_normal = unused_normal_operands;
            reset = 1;
            @(negedge clk);
            assert (!done && value == before_value && causes == before_causes &&
                    unused_normal_operands == before_normal)
                else $fatal(1, "FP reset changed the published state at edge %0d/%0d", cut, latency);
            start = 0;
            reset = 0;
            repeat (2) begin
                @(negedge clk);
                assert (!done && value == before_value)
                    else $fatal(1, "Canceled FP operation completed after reset release");
            end
            // Retry the same operation at regular offsets and either side
            // of completion. A short independent add checks the other cuts.
            if (cut % 8 == 0 || cut >= latency - 1) begin
                start = 1;
                @(negedge clk);
                start = 0;
                elapsed = 1;
                while (!done && elapsed <= latency) begin
                    @(negedge clk);
                    elapsed++;
                end
                assert (done && elapsed == latency && causes == expected_causes &&
                        value == (expected_causes[5] ? before_value : expected))
                    else $fatal(1, "FP result or completion edge changed after reset at edge %0d/%0d", cut, latency);
                @(negedge clk);
            end else begin
                {multiply, divide, square_root, reciprocal_root, transfer} = '0;
                check(0, 64'h3f80_0000, 64'h4040_0000, 64'h4080_0000, 0);
            end
        end
        $display("PASS FP reset edges=%0d transfer=%0d mul/div/sqrt/rsqrt=%b",
                 latency + 1, transfer, operation[6:3]);
    endtask

    initial begin
        finished = 0;
        @(negedge clk);
        reset = 0;
        check(0, 64'h3f80_0000, 64'h3f80_0000, 64'h4000_0000, 0, 7);
        check(0, 64'h3f80_0000, 64'h3f00_0000, 64'h3fc0_0000, 0, 7);
        check(4, 64'h3f80_0000, 64'hbfc0_0000, 64'h4020_0000, 0);
        check(4, 64'h3f80_0001, 64'h3f80_0000, 64'h3400_0000, 0);
        check(4, 64'h3f80_0000, 64'h3f80_0001, 64'hb400_0000, 0);
        check(0, 64'h3f80_0000, 64'h3380_0000, 64'h3f80_0000, 1);
        check(0, 64'h3f80_0001, 64'h3380_0000, 64'h3f80_0002, 1, 13);
        check(2, 64'h3f80_0001, 64'h3380_0000, 64'h3f80_0001, 1);
        check(0, 64'h3fff_ffff, 64'h3380_0000, 64'h4000_0000, 1);
        check(4, 64'h3f80_0000, 64'h0080_0000, 64'h3f80_0000, 1);
        check(6, 64'h3f80_0000, 64'h0080_0000, 64'h3f7f_ffff, 1);
        check(0, 64'h8000_0000, 64'h8000_0000, 64'h8000_0000, 0);
        check(4, 64'h8000_0000, 64'h8000_0000, 64'h0000_0000, 0);
        check(4, 64'h0080_0001, 64'h0080_0000, 64'h0000_0001, 0);
        check(4, 64'h0180_0001, 64'h0180_0000, 64'h0000_0004, 0);
        check(5, 64'h8080_0001, 64'h8080_0000, 64'h8000_0000, 3);
        check(0, 64'h0000_0001, 64'h3f80_0000, 0, 32);
        check(1, 64'h0000_0001, 64'h3f80_0000, 64'h3f80_0000, 0);
        check(0, 64'h7f7f_ffff, 64'h7f7f_ffff, 64'h7f80_0000, 5);
        check(2, 64'hff7f_ffff, 64'hff7f_ffff, 64'hff7f_ffff, 5);
        check(0, 64'h7f80_0000, 64'hff80_0000, 64'h7fbf_ffff, 16);
        check(0, 64'h7fc0_0000, 64'h3f80_0000, 64'h7fbf_ffff, 16);
        check(0, 64'h7f80_0001, 64'h0000_0001, 64'h7fbf_ffff, 0);
        check(8, 64'h3ff8_0000_0000_0000, 64'h4002_0000_0000_0000, 64'h400e_0000_0000_0000, 0);
        check(12, 64'h3ff0_0000_0000_0001, 64'h3ff0_0000_0000_0000, 64'h3cb0_0000_0000_0000, 0);
        check(12, 64'h3ff0_0000_0000_0000, 64'h3ff0_0000_0000_0001, 64'hbcb0_0000_0000_0000, 0);
        check(8, 64'h3ff0_0000_0000_0001, 64'h3ca0_0000_0000_0000, 64'h3ff0_0000_0000_0002, 1);
        check(10, 64'h3ff0_0000_0000_0001, 64'h3ca0_0000_0000_0000, 64'h3ff0_0000_0000_0001, 1);
        check(12, 64'h0010_0000_0000_0001, 64'h0010_0000_0000_0000, 64'h0000_0000_0000_0001, 0);
        check(8, 64'h7fef_ffff_ffff_ffff, 64'h7fef_ffff_ffff_ffff, 64'h7ff0_0000_0000_0000, 5);
        check(8, 64'h7ff8_0000_0000_0000, 64'h3ff0_0000_0000_0000, 64'h7ff7_ffff_ffff_ffff, 16);
        multiply = 1;
        check(0, 64'h3fc0_0000, 64'h4000_0000, 64'h4040_0000, 0);
        check(0, 64'hbfc0_0000, 64'h4020_0000, 64'hc070_0000, 0);
        check(0, 64'h3f80_0001, 64'h3f80_0001, 64'h3f80_0002, 1);
        check(0, 64'h0080_0000, 64'h3f00_0000, 64'h0040_0000, 0, 10);
        check(1, 64'h8080_0000, 64'h3f00_0000, 64'h8000_0000, 3);
        check(0, 64'h0080_0000, 64'h0080_0000, 0, 3);
        check(0, 64'h0080_0000, 64'h3f7f_ffff, 64'h0080_0000, 1);
        check(2, 64'h0080_0000, 64'h3f7f_ffff, 64'h007f_ffff, 3);
        check(0, 64'h7f7f_ffff, 64'h4000_0000, 64'h7f80_0000, 5);
        check(2, 64'h7f7f_ffff, 64'h4000_0000, 64'h7f7f_ffff, 5);
        check(0, 64'h8000_0000, 64'h3f80_0000, 64'h8000_0000, 0);
        check(0, 64'h8000_0000, 64'h7f80_0000, 64'h7fbf_ffff, 16);
        check(0, 64'hff80_0000, 64'hbf80_0000, 64'h7f80_0000, 0);
        check(0, 64'h0000_0001, 64'hff80_0000, 0, 32);
        check(1, 64'h0000_0001, 64'hff80_0000, 64'h7fbf_ffff, 16);
        check(8, 64'h3ff8_0000_0000_0000, 64'h4002_0000_0000_0000, 64'h400b_0000_0000_0000, 0);
        // A wide product leaves a nonzero low column. The next exact
        // single must not inherit that sticky bit or its carry.
        check(8, 64'h3fff_ffff_ffff_ffff, 64'h3fff_ffff_ffff_ffff, 64'h400f_ffff_ffff_fffe, 1, 12);
        check(0, 64'h3fc0_0000, 64'h3fc0_0000, 64'h4010_0000, 0, 9);
        check(0, 64'h3fff_ffff, 64'h3fff_ffff, 64'h407f_fffe, 1, 9);
        check(8, 64'h0010_0000_0000_0000, 64'h3fe0_0000_0000_0000, 64'h0008_0000_0000_0000, 0);
        check(9, 64'h8010_0000_0000_0000, 64'h3fe0_0000_0000_0000, 64'h8000_0000_0000_0000, 3);
        check(8, 64'h7fef_ffff_ffff_ffff, 64'h4000_0000_0000_0000, 64'h7ff0_0000_0000_0000, 5);
        multiply = 0;
        divide = 1;
        check(0, 64'h3f80_0000, 64'h4040_0000, 64'h3eaa_aaab, 1, 20);
        check(2, 64'h3f80_0000, 64'h4040_0000, 64'h3eaa_aaaa, 1, 20);
        check(0, 64'hbf80_0000, 64'h0000_0000, 64'hff80_0000, 8);
        check(0, 64'h8000_0000, 64'h0000_0000, 64'h7fbf_ffff, 16);
        check(0, 64'h7f80_0000, 64'hff80_0000, 64'h7fbf_ffff, 16);
        check(0, 64'h3f80_0000, 64'hff80_0000, 64'h8000_0000, 0);
        check(0, 64'h7f80_0000, 64'h8000_0000, 64'hff80_0000, 0);
        check(0, 64'h0080_0000, 64'h4000_0000, 64'h0040_0000, 0);
        check(1, 64'h0080_0000, 64'h4000_0000, 0, 3);
        check(0, 64'h7f7f_ffff, 64'h3f00_0000, 64'h7f80_0000, 5);
        check(8, 64'h3ff0_0000_0000_0000, 64'h4008_0000_0000_0000, 64'h3fd5_5555_5555_5555, 1);
        check(8, 64'h400c_0000_0000_0000, 64'h3ff0_0000_0000_0000, 64'h400c_0000_0000_0000, 0);

        divide = 0;
        square_root = 1;
        check(0, 64'h4000_0000, 0, 64'h3fb5_04f3, 1);
        check(0, 64'h3f00_0000, 0, 64'h3f35_04f3, 1);
        check(0, 64'h4080_0000, 0, 64'h4000_0000, 0);
        check(0, 64'hbf80_0000, 0, 64'h7fbf_ffff, 16);
        check(0, 64'h8000_0000, 0, 64'h8000_0000, 0);
        check(0, 64'hff80_0000, 0, 64'h7fbf_ffff, 16);
        check(0, 64'h7f80_0000, 0, 64'h7f80_0000, 0);
        check(0, 64'h0000_0001, 0, 0, 32);
        check(0, 64'h8000_0001, 0, 64'h7fbf_ffff, 16);
        check(1, 64'h8000_0001, 0, 64'h8000_0000, 0);
        check(8, 64'h4000_0000_0000_0000, 0, 64'h3ff6_a09e_667f_3bcd, 1);
        check(10, 64'h4000_0000_0000_0000, 0, 64'h3ff6_a09e_667f_3bcc, 1);
        check(8, 64'h4010_0000_0000_0000, 0, 64'h4000_0000_0000_0000, 0);
        square_root = 0;
        transfer = 1; // FCMP/EQ
        check(1, 64'h807f_ffff, 64'h0000_0001, 1, 0, 1);
        check(8, 64'hbff0_0000_0000_0001, 64'hbff0_0000_0000_0001, 1, 0, 1);
        check(0, 64'h8000_0000, 0, 1, 0);
        check(0, 64'h7fbf_ffff, 64'h3f80_0000, 0, 0);
        check(0, 64'h3f80_0000, 64'h7fc0_0000, 0, 16);
        check(0, 64'h0000_0001, 0, 0, 0);
        check(1, 64'h0000_0001, 0, 1, 0);
        check(8, 64'h3ff0_0000_0000_0001, 64'h3ff0_0000_0000_0000, 0, 0);

        transfer = 2; // FCMP/GT
        check(1, 64'h007f_ffff, 64'h8000_0001, 0, 0, 1);
        check(0, 64'h007f_ffff, 64'h8000_0001, 1, 0, 1);
        check(8, 64'hbff0_0000_0000_0000, 64'hbff0_0000_0000_0001, 1, 0, 1);
        check(8, 64'hbff0_0000_0000_0001, 64'hbff0_0000_0000_0000, 0, 0, 1);
        check(0, 64'h7fbf_ffff, 64'h3f80_0000, 0, 16);
        check(0, 64'hbf80_0000, 64'hc000_0000, 1, 0);
        check(0, 64'h8000_0000, 0, 0, 0);
        check(8, 64'h3ff0_0000_0000_0001, 64'h3ff0_0000_0000_0000, 1, 0);

        transfer = 3; // FLOAT
        check(0, 0, 0, 0, 0, 2);
        check(0, 64'h0100_0001, 0, 64'h4b80_0000, 1);
        check(0, 64'h0100_0003, 0, 64'h4b80_0002, 1);
        check(2, 64'h0100_0003, 0, 64'h4b80_0001, 1);
        check(0, 64'h8000_0000, 0, 64'hcf00_0000, 0);
        check(8, 64'h8000_0000, 0, 64'hc1e0_0000_0000_0000, 0);

        transfer = 4; // FTRC
        check(0, 64'hbfff_ffff, 0, 64'hffff_ffff, 0);
        check(0, 64'h7f80_0000, 0, 64'h7fff_ffff, 16, 3);
        check(0, 64'hff80_0000, 0, 64'h8000_0000, 16);
        check(0, 64'h7fbf_ffff, 0, 64'h8000_0000, 16);
        check(0, 64'h0000_0001, 0, 0, 0);
        check(8, 64'h41d0_0000_0070_0000, 0, 64'h4000_0001, 0); // 2^30 + 1.75
        check(8, 64'hc160_000f_7800_0000, 0, 64'hff7f_ff85, 0); // -(2^23 + 123.75)
        check(8, 64'hc1e0_0000_0000_0001, 0, 64'h8000_0000, 0);
        check(8, 64'hc1e0_0000_0020_0000, 0, 64'h8000_0000, 16);
        check(8, 64'h41e0_0000_0000_0000, 0, 64'h7fff_ffff, 16);

        transfer = 5; // FCNVSD
        check(8, 64'h3fc0_0000, 0, 64'h3ff8_0000_0000_0000, 0, 3);
        check(8, 64'h8000_0000, 0, 64'h8000_0000_0000_0000, 0);
        check(8, 64'h7fc0_0000, 0, 64'h7ff7_ffff_ffff_ffff, 16);
        check(8, 64'h8000_0001, 0, 0, 32);
        check(9, 64'h8000_0001, 0, 64'h8000_0000_0000_0000, 0);

        transfer = 6; // FCNVDS
        check(8, 64'h3ff0_0000_1000_0000, 0, 64'h3f80_0000, 1);
        check(8, 64'h3ff0_0000_3000_0000, 0, 64'h3f80_0002, 1);
        check(10, 64'h3ff0_0000_3000_0000, 0, 64'h3f80_0001, 1);
        check(8, 64'h36a0_0000_0000_0000, 0, 64'h0000_0001, 0);
        check(9, 64'hb6a0_0000_0000_0000, 0, 64'h8000_0000, 3);
        check(8, 64'h7fef_ffff_ffff_ffff, 0, 64'h7f80_0000, 5);
        check(8, 64'h7ff7_ffff_ffff_ffff, 0, 64'h7fbf_ffff, 0);
        transfer = 7; // FMAC
        // A zero product plus a zero addend combines all three signs.
        // Classification must finish before the product columns run.
        addend = 0;
        check(0, 64'hbf80_0000, 0, 64'h8000_0000, 0, 4);
        addend = 32'h8000_0000;
        check(0, 0, 64'hbf80_0000, 0, 0, 4);
        addend = 32'h3f80_0000;
        check(0, 64'h3fc0_0000, 64'h3fc0_0000, 64'h4050_0000, 0, 15);
        addend = 32'hbf80_0000;
        check(0, 64'h3f80_0001, 64'h3f7f_fffe, 64'ha880_0000, 0);
        check(0, 64'h3f80_0001, 64'h3f80_0000, 64'h3400_0000, 0);
        addend = 32'hbf80_0001;
        check(0, 64'h3f80_0000, 64'h3f80_0000, 64'hb400_0000, 0);
        addend = 32'hbf80_0fff;
        check(0, 64'h3f80_1000, 64'h3f80_0000, 64'h3400_0000, 0);
        addend = 32'hbf80_1000;
        check(0, 64'h3f80_0fff, 64'h3f80_0000, 64'hb400_0000, 0);
        addend = 32'hc00f_ffff;
        check(0, 64'h3fc0_0000, 64'h3fc0_0000, 64'h3480_0000, 0);
        addend = 32'hc010_0000;
        check(0, 64'h3fc0_0000, 64'h3fc0_0000, 0, 0);
        addend = 32'hc010_0001;
        check(0, 64'h3fc0_0000, 64'h3fc0_0000, 64'hb480_0000, 0);
        addend = 32'hff7f_ffff;
        check(0, 64'h7f00_0000, 64'h4000_0000, 64'h7380_0000, 0);
        addend = 0;
        check(0, 64'h0080_0000, 64'h3f00_0000, 64'h0040_0000, 0);
        check(1, 64'h8080_0000, 64'h3f00_0000, 64'h8000_0000, 3);
        check(0, 64'h7f80_0000, 0, 64'h7fbf_ffff, 16);
        addend = 32'hff80_0000;
        check(0, 64'h7f80_0000, 64'h3f80_0000, 64'h7fbf_ffff, 16);
        addend = 32'h3f80_0000;
        check(2, 64'hbf80_0000, 64'h0080_0000, 64'h3f7f_ffff, 1);
        check(0, 64'hbf80_0000, 64'h0080_0000, 64'h3f80_0000, 1);
        addend = 32'h0000_0001;
        check(0, 64'h3f80_0000, 64'h3f80_0000, 0, 32);
        transfer = 0;
        reciprocal_root = 1;
        check(0, 64'h4080_0000, 0, 64'h3f00_0000, 1);
        check(0, 64'h8000_0000, 0, 64'hff80_0000, 8);
        check(0, 64'h7f80_0000, 0, 0, 0);
        check(0, 64'hbf80_0000, 0, 64'h7fbf_ffff, 16);
        check(0, 64'h0000_0001, 0, 0, 32);
        check(1, 64'h0000_0001, 0, 64'h7f80_0000, 8);
        // Check the final root and quotient pairs on both sides of
        // exact scaling, both exponent parities and both rounding modes.
        check(0, 64'h0080_0000, 0, 64'h5f00_0000, 1, 36);
        check(0, 64'h3f7f_ffff, 0, 64'h3f80_0000, 1, 36);
        check(0, 64'h3f80_0001, 0, 64'h3f7f_ffff, 1, 36);
        check(0, 64'h3fc0_0000, 0, 64'h3f51_05ec, 1, 36);
        check(2, 64'h3fc0_0000, 0, 64'h3f51_05eb, 1, 36);
        check(0, 64'h4000_0000, 0, 64'h3f35_04f3, 1, 36);
        check(0, 64'h7f7f_ffff, 0, 64'h1f80_0000, 1, 36);
        reset_sweep(0, 64'h4080_0000, 0, 64'h3f00_0000, 1, 36);
        reciprocal_root = 0;
        square_root = 1;
        reset_sweep(0, 64'h4000_0000, 0, 64'h3fb5_04f3, 1, 20);
        reset_sweep(8, 64'h4000_0000_0000_0000, 0, 64'h3ff6_a09e_667f_3bcd, 1);
        square_root = 0;
        divide = 1;
        reset_sweep(0, 64'h3f80_0000, 64'h4040_0000, 64'h3eaa_aaab, 1, 20);
        divide = 0;
        multiply = 1;
        reset_sweep(8, 64'h3ff8_0000_0000_0000, 64'h4002_0000_0000_0000, 64'h400b_0000_0000_0000, 0);
        reset_sweep(0, 64'h3fff_ffff, 64'h3fff_ffff, 64'h407f_fffe, 1, 9);
        multiply = 0;
        transfer = 7;
        addend = 32'hbf80_0000;
        reset_sweep(0, 64'h3f80_0001, 64'h3f80_0000, 64'h3400_0000, 0);
        transfer = 2;
        reset_sweep(8, 64'hbff0_0000_0000_0000, 64'hbff0_0000_0000_0001, 1, 0, 3);
        transfer = 3;
        reset_sweep(0, 64'h0100_0003, 0, 64'h4b80_0002, 1);
        transfer = 4;
        reset_sweep(8, 64'h41d0_0000_0070_0000, 0, 64'h4000_0001, 0);
        transfer = 0;
        reset_sweep(0, 64'h0000_0001, 64'h3f80_0000, 0, 32);
        reset_sweep(0, 64'h3f80_0000, 64'h3f80_0000, 64'h4000_0000, 0);
        finished = 1;
    end
endmodule
