module fes_dreamcast_wave_sdram_tb;
    bit clk, sdram_clk, reset = 1, sdram_reset = 1;
    always #5000 clk <= !clk;
    always #10000 sdram_clk <= !sdram_clk;
    bit valid, write;
    logic [20:2] word_address;
    logic [3:0] mask;
    logic [31:0] wdata, rdata;
    wire started, done, idle, initialized;
    wire phy_initialized, req_valid, req_ready, req_write, rd_valid, wr_ack, phy_busy;
    wire [22:0] req_addr;
    wire [127:0] req_wdata, rd_data;
    wire [15:0] req_be;
    wire [31:0] violations, refreshes;
    int reads, writes;

    fes_dreamcast_wave_sdram dut (.*);
    fes_sdram_bench #(
        .CLK_PS(20000), .CAS(2), .BURST(8), .CS_COUNT(2), .DE25_PHY(1),
        .T_RCD_PS(22500), .T_RP_PS(22500), .T_RAS_PS(45000),
        .T_RC_PS(67500), .T_RRD_PS(15000), .T_INIT_PS(100000000),
        .M_T_RCD_PS(22500), .M_T_RP_PS(22500), .M_T_RAS_PS(45000),
        .M_T_RC_PS(67500), .M_T_RRD_PS(15000), .M_T_INIT_PS(100000000), .M_INIT_ORDER(2)
    ) board (
        // The clock toggles twice per SDRAM period, matching the
        // bench's default two-step grid and the board's falling-edge capture.
        .clk(sdram_clk), .cap_clk(~sdram_clk), .step_clk(sdram_clk),
        .reset(sdram_reset), .ready(phy_initialized),
        .req_valid, .req_ready, .req_write, .req_addr({9'b0, req_addr}), .req_wdata, .req_be,
        .rd_valid, .rd_data, .wr_ack, .stop(1'b0), .busy(phy_busy),
        .fault('0), .fault_chip('0), .violations, .refreshes,
        .activates(), .columns(), .pin_cs_n(), .pin_ras_n(), .pin_cas_n(),
        .pin_we_n(), .pin_dq_oe(), .pin_dqm()
    );
    always @(posedge sdram_clk) if (!sdram_reset) begin
        // The Dreamcast board wiring holds these unused row pins low.
        assert (board.p_a[12:11] == 0);
        if (req_valid && req_ready) begin
            assert (req_addr < 23'h20000);
            if (req_write) writes <= writes + 1;
            else reads <= reads + 1;
        end
    end

    task automatic access(input bit wr, input logic [20:2] addr,
                          input logic [31:0] data, input logic [3:0] bytes);
        wait (idle);
        @(negedge clk);
        valid = 1;
        write = wr;
        word_address = addr;
        wdata = data;
        mask = bytes;
        @(posedge clk); assert (started);
        @(negedge clk); valid = 0;
        // The arbiter and controller must use the latched request, not
        // require the client to keep its bus active across CDC and stalls.
        word_address = 0;
        wdata = '1;
        mask = 0;
        do @(posedge clk); while (!done);
        @(negedge clk);
    endtask

    task automatic read_word(input logic [20:2] address, input logic [31:0] expected,
                             input int misses);
        int before_reads;
        before_reads = reads;
        access(0, address, '0, 4'hf);
        assert (rdata == expected)
            else $fatal(1, "Wave word %x got %x, expected %x", address, rdata, expected);
        assert (reads == before_reads + 2 * misses)
            else $fatal(1, "Wave word %x issued the wrong number of SDRAM reads", address);
    endtask

    initial begin
        repeat (4) @(negedge sdram_clk);
        @(negedge clk);
        reset = 0;
        sdram_reset = 0;
        wait (initialized);
        for (int i=0; i<8; i++) access(1, 19'h7fff8 + 19'(i), 32'h12345670 + 32'(i), 4'hf);
        access(1, 19'h7fff0, 32'hcafebabe, 4'hf);
        access(1, 19'h7ff7f, 32'h87654321, 4'hf);
        for (int i=0; i<8; i++)
            read_word(19'h7fff8 + 19'(i), 32'h12345670 + 32'(i), i == 0 ? 1 : 0);
        read_word(19'h7fff0, 32'hcafebabe, 1);
        read_word(19'h7ffff, 32'h12345677, 0);
        access(1, 19'h7ffff, 32'h11223344, 4'b0101);
        read_word(19'h7ffff, 32'h12225644, 1);
        read_word(19'h7fff0, 32'hcafebabe, 0);
        read_word(19'h7ff7f, 32'h87654321, 1); // Same cache index, different tag.
        read_word(19'h7ffff, 32'h12225644, 1);
        wait (refreshes >= 4);
        read_word(19'h7fff8, 32'h12345670, 0);
        assert (violations == 0 && writes == 11);
        $display("PASS AICA SDRAM 2 MiB aperture, BL8 pin timing, byte masks, cache hits, eviction, and refresh");
        $finish;
    end
    initial #400000000 $fatal(1, "AICA SDRAM forward progress timed out");
endmodule
