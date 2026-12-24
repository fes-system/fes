// A slow GD-ROM producer, a contended DDT port and a stalling DMA consumer.
module fes_dreamcast_g1_tb;
    logic clk, reset = 1;
    initial begin
        clk = 0;
        forever #5 clk = !clk;
    end

    localparam logic [28:2] BASE = 27'h017dd00;
    localparam logic [31:0] DEST = 32'h0c00_0080;
    logic reg_valid = 0, reg_rvalid, ddt_valid, ddt_ready = 0;
    logic [28:2] reg_address = 0;
    logic [3:0] reg_wstrb = 0;
    logic [31:0] reg_wdata = 0, reg_rdata;
    logic complete, illegal_address, overrun, dma_active, dma_read;
    logic [63:0] ddt_command;
    logic dmarq = 0, rx_valid = 0, rx_ready, drive_abort = 0, dbreq_mask = 0;
    logic device_valid = 0, device_ready, device_done = 0;
    logic [31:0] rx_data = 0, device_rdata;
    logic unused_selected, unused_error, unused_tx_valid;
    logic [31:0] unused_tx_data, unused_config_data;
    logic [3:0] unused_config_write;
    logic [5:0] unused_config_word;

    fes_dreamcast_g1 dut (
        .clk, .reset, .reg_valid, .reg_address, .reg_wstrb, .reg_wdata,
        .rom_read_accepted(1'b0), .reg_selected(unused_selected), .reg_rvalid, .reg_rdata,
        .complete, .illegal_address, .overrun, .rom_access_error(unused_error),
        .ddt_valid, .ddt_ready, .ddt_command, .device_valid, .device_ready, .device_done,
        .device_data(32'b0), .device_write(1'b0), .device_rdata, .dma_active, .dma_read,
        .dmarq, .rx_valid, .rx_ready, .rx_data, .drive_abort, .dbreq_mask,
        .tx_ready(1'b0), .tx_valid(unused_tx_valid), .tx_data(unused_tx_data),
        .config_write(unused_config_write), .config_word(unused_config_word), .config_data(unused_config_data)
    );

    task automatic wr(input logic [5:0] word_index, input logic [31:0] value);
        reg_address = BASE + 27'(word_index);
        reg_wstrb = 15;
        reg_wdata = value;
        reg_valid = 1;
        @(negedge clk);
        reg_valid = 0;
    endtask

    task automatic check_reg(input logic [5:0] word_index, input logic [31:0] expected);
        reg_address = BASE + 27'(word_index);
        reg_wstrb = 0;
        reg_valid = 1;
        @(negedge clk);
        assert (reg_rvalid && reg_rdata == expected)
            else $fatal(1, "G1 register %d got %x expected %x", word_index, reg_rdata, expected);
        reg_valid = 0;
    endtask

    task automatic arm(input logic [31:0] address, bytes);
        wr(46, 32'h8843_4040);
        wr(1, address);
        wr(2, bytes);
        wr(3, 1);
        wr(5, 1);
        wr(6, 1);
        assert (dma_active && dma_read && !complete);
    endtask

    task automatic push(input logic [31:0] data);
        repeat (int'(data[1:0])) begin
            @(negedge clk);
            assert (!ddt_valid && !device_ready && dma_active);
        end
        dmarq = 1;
        rx_data = data;
        rx_valid = 1;
        @(posedge clk);
        assert (rx_ready && !ddt_valid && !device_ready && !complete);
        @(negedge clk);
        dmarq = 0;
        rx_valid = 0;
    endtask

    task automatic drain(input logic [31:0] address, first_word, input bit stop);
        // No second request or read ahead while the first unit waits.
        repeat (3) begin
            @(negedge clk);
            assert (ddt_valid && ddt_command == {32'h9301_0000, address} && !rx_ready && !device_ready);
        end
        ddt_ready = 1;
        @(negedge clk);
        ddt_ready = 0;
        for (int i = 0; i < 8; i++) begin
            if (i == 3 && stop)
                wr(5, 0);
            repeat (i % 3 + 1) begin
                assert (device_ready && device_rdata == first_word + i && !ddt_valid && !rx_ready);
                @(negedge clk);
            end
            device_valid = 1;
            @(negedge clk);
            device_valid = 0;
        end
        assert (!device_ready && !complete && !rx_ready && dma_active);
        check_reg(61, address);
        device_done = 1;
        @(negedge clk);
        device_done = 0;
    endtask

    initial begin
        repeat (2) @(negedge clk);
        reset = 0;
        arm(DEST + 31, 95); // Hardware drops the low five address and length bits.
        dmarq = 1;
        dbreq_mask = 1;
        rx_valid = 1;
        repeat (3) @(negedge clk);
        assert (!ddt_valid && !rx_ready);
        rx_valid = 0;
        dbreq_mask = 0;
        @(negedge clk);
        assert (rx_ready && !ddt_valid);
        for (int i = 0; i < 8; i++) push(100 + i);
        // Hold the first word of the following unit through backpressure.
        dmarq = 1;
        rx_valid = 1;
        rx_data = 108;
        check_reg(62, 0);
        drain(DEST, 100, 0);
        @(posedge clk);
        assert (rx_ready && !complete);
        @(negedge clk);
        rx_valid = 0;
        check_reg(62, 32);
        for (int i = 1; i < 8; i++) push(108 + i);
        drain(DEST + 32, 108, 0);
        assert (complete && !dma_active && !rx_ready);
        check_reg(62, 64);
        assert (!complete);
        check_reg(61, DEST + 64);

        // A task-file abort or a core reset discards each incomplete prefix.
        // Re-arm at the same address with different data after each case.
        for (int cut = 0; cut < 8; cut++) begin
            for (int hard = 0; hard < 2; hard++) begin
                arm(DEST, 32);
                for (int i = 0; i < cut; i++) push(200 + i);
                drive_abort = hard == 0;
                reset = hard == 1;
                dmarq = 1;
                rx_valid = 1;
                @(posedge clk);
                assert (!rx_ready && !ddt_valid);
                @(negedge clk);
                drive_abort = 0;
                reset = 0;
                dmarq = 0;
                rx_valid = 0;
                assert (!dma_active && !ddt_valid && !complete);
                check_reg(62, 0);
                arm(DEST, 32);
                for (int i = 0; i < 8; i++) push(300 + i);
                drain(DEST, 300, 0);
                assert (complete && !dma_active);
            end
        end

        // Cancel before the first word, or drain exactly the started unit,
        // even on quick re-enable, while stalled at DDT or during readout.
        for (int cut = 0; cut <= 9; cut++) begin
            arm(DEST, 64);
            for (int i = 0; i < cut && i < 8; i++) push(400 + i);
            if (cut < 9) begin
                wr(5, 0);
                wr(5, 1);
            end
            if (cut != 0) begin
                for (int i = cut; i < 8; i++) push(400 + i);
                drain(DEST, 400, cut == 9);
            end
            assert (!complete && !dma_active && !ddt_valid);
            check_reg(62, cut == 0 ? 0 : 32);
        end

        // The drive may report a reset before a full unit gets its
        // grant. Its eight accepted words still belong to this address.
        arm(DEST, 64);
        for (int i = 0; i < 8; i++) push(600 + i);
        drive_abort = 1;
        @(negedge clk);
        drive_abort = 0;
        drain(DEST, 600, 0);
        assert (!dma_active && !complete);
        check_reg(62, 32);

        arm(32'h0c0f_ffe0, 64);
        for (int i = 0; i < 8; i++) push(500 + i);
        drain(32'h0c0f_ffe0, 500, 0);
        dmarq = 1;
        rx_valid = 1;
        @(posedge clk);
        assert (!rx_ready && !ddt_valid);
        @(negedge clk);
        assert (overrun && !illegal_address && !dma_active && !complete);
        check_reg(62, 32);
        $display("G1 buffered DMA PASS");
        $finish;
    end
endmodule
