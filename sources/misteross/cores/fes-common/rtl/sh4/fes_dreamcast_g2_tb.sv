module fes_dreamcast_g2_tb (input logic clk, output logic finished = 0);
    logic reset = 1, reg_valid = 0, ddt_ready = 0;
    logic [28:2] reg_address = 0;
    logic [3:0] reg_wstrb = 0;
    logic [31:0] reg_wdata = 0, reg_rdata;
    logic unused_selected, reg_rvalid, ddt_valid, device_ready, g2_valid, g2_write, unused_g2_last;
    logic device_valid = 0, device_done = 0, g2_ready = 0;
    logic [31:0] device_data = 0, unused_device_rdata, g2_wdata;
    logic [63:0] ddt_command;
    logic [3:0] complete, illegal_address, overrun;
    logic [3:0] hardware_trigger = 0;
    logic [4:0] timeout_event;
    logic [1:0] g2_channel;
    logic [28:0] g2_address;
    logic [31:0] unused_ds_timeout, unused_tr_timeout;
    logic [7:0] unused_modem_timeout, unused_modem_wait;

    fes_dreamcast_g2 dut (
        .clk, .reset, .reg_valid, .reg_address, .reg_wstrb, .reg_wdata,
        .reg_selected(unused_selected), .reg_rvalid, .reg_rdata,
        .hardware_trigger, .interrupt_trigger(1'b0),
        .complete, .illegal_address, .overrun, .timeout_event,
        .ddt_valid, .ddt_ready, .ddt_command, .device_valid, .device_write(1'b1), .device_done,
        .device_ready, .device_data, .device_rdata(unused_device_rdata),
        .g2_valid, .g2_write, .g2_last(unused_g2_last), .g2_channel, .g2_address, .g2_wdata, .g2_ready,
        .g2_retire_pending(1'b0),.g2_retired(1'b0),.g2_rdata(32'b0), .g2_timeout(5'b0), .ds_timeout(unused_ds_timeout),
        .tr_timeout(unused_tr_timeout), .modem_timeout(unused_modem_timeout), .modem_wait(unused_modem_wait)
    );

    task automatic wr(input logic [28:2] address, input logic [31:0] value);
        @(negedge clk);
        reg_address = address;
        reg_valid = 1;
        reg_wstrb = 4'hf;
        reg_wdata = value;
        @(negedge clk);
        reg_valid = 0;
    endtask

    task automatic verify_register(input logic [28:2] address, input logic [31:0] value);
        @(negedge clk);
        reg_address = address;
        reg_valid = 1;
        reg_wstrb = 0;
        @(negedge clk);
        assert (reg_rvalid && reg_rdata == value)
            else $fatal(1, "G2 register %h expected %h, got %h", address, value, reg_rdata);
        reg_valid = 0;
    endtask

    initial begin
        for (int accepted = 0; accepted < 2; accepted++) begin
            repeat (2) @(negedge clk);
            reset = 0;
            wr(27'h017de2f, 32'h4659_4040);
            wr(27'h017de00, 32'h0080_0000);
            wr(27'h017de01, 32'h0c00_0100);
            wr(27'h017de02, 64);
            wr(27'h017de05, 1);
            wr(27'h017de06, 1);
            wait (ddt_valid);
            @(negedge clk);
            assert (ddt_command == {3'd4, 1'b0, 2'b00, 2'b11, 8'd1, 16'b0, 32'h0c00_0100})
                else $fatal(1, "Unexpected G2 DDT command %h", ddt_command);
            reg_address = 27'h017de05;
            reg_valid = 1;
            reg_wstrb = 4'hf;
            reg_wdata = 0;
            @(negedge clk);
            reg_valid = 0;
            ddt_ready = accepted != 0;
            @(negedge clk);
            ddt_ready = 0;
            assert (!ddt_valid && (device_ready == (accepted != 0)))
                else $fatal(1, "G2 stop did not preserve DDT acceptance %d", accepted);

            if (accepted != 0) begin
                for (int word = 0; word < 8; word++) begin
                    device_valid = 1;
                    device_data = 32'h1234_0000 + 32'(word);
                    @(negedge clk);
                end
                device_valid = 0;
                device_done = 1;
                @(negedge clk);
                device_done = 0;
                for (int word = 0; word < 8; word++) begin
                    assert (g2_valid && g2_write && g2_channel == 0 &&
                            g2_address == 29'h0080_0000 + 29'(word*4) &&
                            g2_wdata == 32'h1234_0000 + 32'(word))
                        else $fatal(1, "Stopped G2 transfer lost accepted word %d", word);
                    g2_ready = 1;
                    @(negedge clk);
                end
                g2_ready = 0;
            end
            assert (!g2_valid && !ddt_valid && {complete, illegal_address, overrun, timeout_event} == 0)
                else $fatal(1, "G2 stop launched another transfer or raised an event");
            verify_register(27'h017de06, 0);
            verify_register(27'h017de32, 32'(accepted*32));
            reset = 1;
        end
        // The retail sound loader selects AICA request + suspend (TSEL=5).
        // Prove the request alone starts the captured 0x8fa0-byte transfer,
        // that the CPU start write cannot substitute for it and that ready
        // stalls preserve every accepted wave-memory word.
        repeat (2) @(negedge clk);
        reset = 0;
        wr(27'h017de2f, 32'h4659_007f);
        wr(27'h017de00, 32'h0080_0000);
        wr(27'h017de01, 32'h0c30_0020);
        wr(27'h017de02, 32'h8000_8fa0);
        wr(27'h017de04, 5);
        wr(27'h017de05, 1);
        wr(27'h017de06, 1);
        repeat (8) @(negedge clk);
        assert (!ddt_valid && !g2_valid && illegal_address == 0) else $fatal(1, "AICA DMA started without request");
        hardware_trigger[0] = 1;
        for (int unit = 0; unit < 'h8fa0/32; ++unit) begin
            while (!ddt_valid) @(negedge clk);
            assert (ddt_command[28:0] == 29'h0c30_0020 + 29'(unit*32)) else $fatal(1, "AICA DMA source");
            ddt_ready = 1;
            @(negedge clk);
            ddt_ready = 0;
            for (int word = 0; word < 8; ++word) begin
                device_valid = 1;
                device_data = 32'h52a1_0000 + 32'(unit*8+word);
                @(negedge clk);
            end
            device_valid = 0;
            device_done = 1;
            @(negedge clk);
            device_done = 0;
            for (int word = 0; word < 8; ++word) begin
                if (word == 0) @(negedge clk);
                assert (g2_valid && g2_write && g2_channel == 0 && unused_g2_last == (word == 7) &&
                        g2_address == 29'h0080_0000 + 29'(unit*32+word*4) &&
                        g2_wdata == 32'h52a1_0000 + 32'(unit*8+word))
                    else $fatal(1, "AICA DMA word %0d:%0d", unit, word);
                g2_ready = 1;
                @(negedge clk);
                g2_ready = 0;
            end
        end
        assert (complete == 1 && illegal_address == 0) else $fatal(1, "AICA DMA completion");
        verify_register(27'h017de05, 0);
        verify_register(27'h017de06, 0);
        verify_register(27'h017de32, 32'h8fa0);

        // Program idle channel 1 on the exact edge channel 0 retires.
        hardware_trigger = 0;
        reset = 1;
        repeat (2) @(negedge clk);
        reset = 0;
        wr(27'h017de2f, 32'h4659_007f);
        wr(27'h017de00, 32'h0080_1000);
        wr(27'h017de01, 32'h0c30_0400);
        wr(27'h017de02, 32'd32);
        wr(27'h017de05, 32'd1);
        wr(27'h017de06, 32'd1);
        while (!ddt_valid) @(negedge clk);
        ddt_ready = 1;
        @(negedge clk);
        ddt_ready = 0;
        for (int word = 0; word < 8; ++word) begin
            device_valid = 1;
            device_data = 32'h83ac_0000 + 32'(word);
            @(negedge clk);
        end
        device_valid = 0;
        device_done = 1;
        @(negedge clk);
        device_done = 0;
        for (int word = 0; word < 8; ++word) begin
            assert (g2_valid && g2_write && g2_channel == 0 &&
                    g2_address == 29'h0080_1000 + 29'(word*4) &&
                    g2_wdata == 32'h83ac_0000 + 32'(word))
                else $fatal(1, "G2 concurrent MMIO test lost transfer word %0d", word);
            if (word == 6) begin
                reg_valid = 1;
                reg_address = 27'h017de08;
                reg_wstrb = 4'hf;
                reg_wdata = 32'h1400_2460;
            end
            if (word == 7) begin
                reg_valid = 0;
                assert (dut.write_pending && dut.write_word == 6'd8 && unused_g2_last)
                    else $fatal(1, "G2 concurrent MMIO test missed the retirement edge");
            end
            g2_ready = 1;
            @(negedge clk);
        end
        g2_ready = 0;
        assert (complete == 4'b0001 && !ddt_valid &&
                {illegal_address, overrun, timeout_event} == 0)
            else $fatal(1, "G2 concurrent MMIO test wrong terminal event");
        verify_register(27'h017de00, 32'h0080_1020);
        verify_register(27'h017de01, 32'h0c30_0420);
        verify_register(27'h017de02, 32'd0);
        verify_register(27'h017de32, 32'd32);
        verify_register(27'h017de08, 32'h1400_2460);
        verify_register(27'h017de36, 32'd0);
        $display("PASS G2 channel-1 MMIO write on channel-0 retirement");
        finished = 1;
    end
endmodule
