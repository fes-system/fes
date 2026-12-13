`ifdef FES_DC_NO_USER_BREAK
// The register-only controller: widths, write lanes, read-back and resets.
module fes_sh7091_ubc_tb (input logic clk, output logic finished);
    logic reset = 1, power_reset = 1, request = 0;
    logic [31:2] address;
    logic [3:0] rmask, wstrb;
    logic [31:0] wdata, rdata;
    logic selected, rvalid;

    fes_sh7091_ubc dut (
        .register_page(address[31:6] == 26'h3fc8000), .asid_page(address[31:6] == 26'h3fc0000),
        .register_offset(address[5:2]), .*
    );

    task automatic write_reg(input logic [31:0] addr, value, input logic [3:0] lanes);
        @(negedge clk);
        assert (addr[1:0] == 0);
        address = addr[31:2];
        wstrb = lanes;
        wdata = value;
        request = 1;
        @(negedge clk);
        assert (selected && !rvalid);
        request = 0;
    endtask

    task automatic read_reg(input logic [31:0] addr, expected, input logic [3:0] lanes);
        @(negedge clk);
        assert (addr[1:0] == 0);
        address = addr[31:2];
        wstrb = 0;
        rmask = lanes;
        request = 1;
        @(negedge clk);
        assert (selected && rvalid && rdata == expected)
            else $fatal(1, "UBC register %h returned %h, expected %h", addr, rdata, expected);
        request = 0;
    endtask

    task automatic reject_reg_alias(input logic [31:2] addr);
        @(negedge clk);
        address = addr;
        wstrb = 4'hf;
        wdata = 32'hdead_beef;
        request = 1;
        @(negedge clk);
        assert (!selected && !rvalid) else $fatal(1, "UBC accepted a different register page");
        request = 0;
    endtask

    task automatic pulse_reset(input logic power);
        @(negedge clk);
        reset = 1;
        power_reset = power;
        @(negedge clk);
        reset = 0;
        power_reset = 0;
    endtask

    localparam logic [31:0] ADDRESS [11] = '{'hff20_0000, 'hff20_0004, 'hff20_0008, 'hff20_000c, 'hff20_0010,
        'hff20_0014, 'hff20_0018, 'hff20_001c, 'hff20_0020, 'hff00_0014, 'hff00_0018};
    localparam logic [3:0] LANES [11] = '{4'hf, 4'h1, 4'h3, 4'hf, 4'h1, 4'h3, 4'hf, 4'hf, 4'h3, 4'h1, 4'h1};
    localparam logic [31:0] WRITABLE [11] = '{'hffff_ffff, 'hf, 'h7f, 'hffff_ffff, 'hf, 'h7f,
        'hffff_ffff, 'hffff_ffff, 'hc4c9, 'hff, 'hff};

    initial begin
        logic [31:0] pattern;
        finished = 0;
        repeat (2) @(negedge clk);
        reset = 0;
        power_reset = 0;
        read_reg('hff20_0008, 0, 4'h3);
        read_reg('hff20_0014, 0, 4'h3);
        read_reg('hff20_0020, 0, 4'h3);
        reject_reg_alias(30'h3fc8_0040); // FF20_0100, not BARA.
        reject_reg_alias(30'h3fc0_0045); // FF00_0114, not BASRA.
        reject_reg_alias(30'h3fc8_0009); // FF20_0024, past BRCR.
        reject_reg_alias(30'h3fc0_0004); // FF00_0010, MMUCR.
        // Each register holds its own value under both polarities.
        for (int pass = 0; pass < 2; pass++) begin
            for (int index = 0; index < 11; index++) begin
                pattern = (32'h1357_9bdf * 32'(index + 1)) ^ {32{pass[0]}};
                write_reg(ADDRESS[index], pattern, LANES[index]);
            end
            for (int index = 0; index < 11; index++) begin
                pattern = (32'h1357_9bdf * 32'(index + 1)) ^ {32{pass[0]}};
                read_reg(ADDRESS[index], pattern & WRITABLE[index], LANES[index]);
            end
        end
        // Another width neither writes nor reads a register.
        for (int index = 0; index < 11; index++) begin
            pattern = (32'h1357_9bdf * 32'(index + 1)) ^ 32'hffff_ffff;
            write_reg(ADDRESS[index], ~pattern, LANES[index] == 4'h3 ? 4'h1 : 4'h3);
            read_reg(ADDRESS[index], 0, LANES[index] == 4'h3 ? 4'h1 : 4'h3);
            read_reg(ADDRESS[index], pattern & WRITABLE[index], LANES[index]);
        end
        // Armed fetch and operand conditions with both match flags written
        // by the guest stay as written: nothing sets or clears a flag.
        write_reg('hff20_0008, 'h7f, 4'h3);
        write_reg('hff20_0014, 'h7f, 4'h3);
        write_reg('hff20_0020, 'hc4c9, 4'h3);
        repeat (8) @(negedge clk);
        read_reg('hff20_0020, 'hc4c9, 4'h3);
        write_reg('hff20_0020, 'h0489, 4'h3);
        repeat (8) @(negedge clk);
        read_reg('hff20_0020, 'h0489, 4'h3);
        write_reg('hff20_0020, 'hc4c9, 4'h3);
        // A manual reset clears PCBA, DBEB, PCBB and SEQ. The match flags,
        // UBDE, BBRA, BBRB and the comparands keep their values.
        write_reg('hff20_0000, 'h1234_5670, 4'hf);
        write_reg('hff00_0018, 'h91, 4'h1);
        pulse_reset(0);
        read_reg('hff20_0020, 'hc001, 4'h3);
        read_reg('hff20_0008, 'h7f, 4'h3);
        read_reg('hff20_0014, 'h7f, 4'h3);
        read_reg('hff20_0000, 'h1234_5670, 4'hf);
        read_reg('hff00_0018, 'h91, 4'h1);
        // A power-on reset also clears the flags, UBDE, BBRA and BBRB.
        pulse_reset(1);
        read_reg('hff20_0020, 0, 4'h3);
        read_reg('hff20_0008, 0, 4'h3);
        read_reg('hff20_0014, 0, 4'h3);
        finished = 1;
    end
endmodule
`else
module fes_sh7091_ubc_tb (input logic clk, output logic finished);
    logic reset = 1, power_reset = 1, request = 0, observed = 0;
    logic [31:2] address;
    logic [3:0] rmask, wstrb;
    logic [31:0] wdata, rdata, observed_address;
    logic selected, rvalid, operand, written, data_present;
    logic [2:0] operand_size;
    logic [7:0] observed_asid;
    logic [63:0] observed_data;
    logic enabled, pre_break, post_break, debug_vector;
    logic [1:0] post_matches, retired_matches = 0;

    fes_sh7091_ubc dut (
        .allow_pre(1'b1), .allow_post(1'b1),
        .register_page(address[31:6] == 26'h3fc8000), .asid_page(address[31:6] == 26'h3fc0000),
        .register_offset(address[5:2]), .*
    );

    task automatic write_reg(input logic [31:0] addr, value, input logic [3:0] lanes);
        @(negedge clk);
        assert (addr[1:0] == 0);
        address = addr[31:2];
        wstrb = lanes;
        wdata = value;
        request = 1;
        @(negedge clk);
        assert (selected && !rvalid);
        request = 0;
    endtask

    task automatic read_reg(input logic [31:0] addr, expected, input logic [3:0] lanes);
        @(negedge clk);
        assert (addr[1:0] == 0);
        address = addr[31:2];
        wstrb = 0;
        rmask = lanes;
        request = 1;
        @(negedge clk);
        assert (selected && rvalid && rdata == expected)
            else $fatal(1, "UBC register %h returned %h, expected %h", addr, rdata, expected);
        request = 0;
    endtask

    task automatic reject_reg_alias(input logic [31:2] addr);
        @(negedge clk);
        address = addr;
        wstrb = 4'hf;
        wdata = 32'hdead_beef;
        request = 1;
        @(negedge clk);
        assert (!selected && !rvalid) else $fatal(1, "UBC accepted a different register page");
        request = 0;
    endtask

    task automatic observe(input logic [31:0] addr, input logic [7:0] asid,
                           input logic data_cycle, store, data_valid, input logic [2:0] size,
                           input logic [63:0] value, input logic want_pre, want_post, commit_hit = 1'b1);
        @(negedge clk);
        observed = 1;
        observed_address = addr;
        observed_asid = asid;
        operand = data_cycle;
        written = store;
        data_present = data_valid;
        operand_size = size;
        observed_data = value;
        #1;
        assert (pre_break == want_pre && !post_break)
            else $fatal(1, "Incorrect pre-execution break at %h", addr);
        @(negedge clk);
        retired_matches = commit_hit ? post_matches : 2'b0;
        observed = 0;
        #1;
        assert (post_break == want_post)
            else $fatal(1, "Incorrect retirement break at %h", addr);
        @(negedge clk);
        retired_matches = 0;
    endtask

    initial begin
        finished = 0;
        repeat (2) @(negedge clk);
        reset = 0;
        power_reset = 0;
        assert (!enabled && !debug_vector);
        write_reg('hff20_0000, 'h1234_5670, 4'hf);
        write_reg('hff20_0004, 0, 4'h1);
        write_reg('hff00_0014, 'h17, 4'h1);
        write_reg('hff20_0008, 'h16, 4'h1); // Incorrect lane width.
        assert (!enabled);
        write_reg('hff20_0008, 'h16, 4'h3); // Fetch, read, word.
        reject_reg_alias(30'h3fc8_0040); // FF20_0100, not BARA.
        reject_reg_alias(30'h3fc0_0045); // FF00_0114, not BASRA.
        read_reg('hff20_0000, 'h1234_5670, 4'hf);
        read_reg('hff00_0014, 'h17, 4'h1);
        assert (enabled);
        observe('h1234_5670, 'h18, 0, 0, 1, 2, 0, 0, 0);
        observe('h1234_5670, 'h17, 0, 0, 1, 2, 0, 1, 0);
        read_reg('hff20_0020, 'h8000, 4'h3);
        write_reg('hff20_0020, 'h0401, 4'h3); // Post-execution and DBR.
        assert (debug_vector);
        observe('h1234_5670, 'h17, 0, 0, 1, 2, 0, 0, 0, 0);
        read_reg('hff20_0020, 'h0401, 4'h3); // Cancelled operation did not set CMFA.
        observe('h1234_5670, 'h17, 0, 0, 1, 2, 0, 0, 1);
        read_reg('hff20_0020, 'h8401, 4'h3);

        write_reg('hff20_0020, 'h0088, 4'h3); // A arms B, B includes data.
        write_reg('hff20_0004, 'h05, 4'h1); // Ignore ASID and low 10 bits.
        write_reg('hff20_000c, 'h0c00_0180, 4'hf);
        write_reg('hff20_0010, 'h04, 4'h1);
        write_reg('hff20_0014, 'h68, 4'h3); // Operand, write, quadword.
        write_reg('hff20_0018, 'h1122_3344, 4'hf);
        write_reg('hff20_001c, 'h0000_00ff, 4'hf);
        observe('h0c00_0184, 0, 1, 1, 1, 4, 'h1122_3300_5566_7788, 0, 0);
        observe('h1234_5550, 0, 0, 0, 0, 2, 0, 0, 0);
        observe('h0c00_0184, 0, 1, 1, 0, 4, 'h1122_3300_5566_7788, 0, 0);
        observe('h0c00_0184, 0, 1, 1, 1, 4, 'h1122_3300_5566_7788, 0, 1);
        observe('h0c00_0184, 0, 1, 1, 1, 4, 'h1122_3300_5566_7788, 0, 0);
        read_reg('hff20_0020, 'h4088, 4'h3);
        write_reg('hff20_0008, 0, 4'h1); // Incorrect width must not disable A.
        read_reg('hff20_0008, 'h16, 4'h3);
        @(negedge clk);
        reset = 1; // Mode bits and channel-enable probes survive a soft reset.
        @(negedge clk);
        reset = 0;
        assert (enabled);
        write_reg('hff20_0008, 0, 4'h3);
        assert (enabled); // B still enables a probe.
        write_reg('hff20_0014, 0, 4'h3);
        assert (!enabled);
        finished = 1;
    end
endmodule
`endif
