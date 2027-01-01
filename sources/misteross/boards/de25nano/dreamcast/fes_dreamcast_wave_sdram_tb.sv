module fes_dreamcast_wave_sdram_tb #(parameter bit MIX_AUDIO = 0, I2S_AUDIO = 0);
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
    if (MIX_AUDIO) begin : playback
        bit g2_valid, g2_write;
        logic [28:0] g2_address;
        logic [31:0] g2_wdata;
        wire g2_ready, pcm_valid, pcm_overrun;
        wire signed [15:0] pcm_left, pcm_right;
        bit check_pcm;
        localparam logic [31:0] FIRST = I2S_AUDIO ? {16'sd3560, -16'sd2048} : {16'sd6408, 16'sd6408};
        // On restart the nine voices contribute (-2560, 2848). Include
        // unequal signed external samples through to the decoded I2S pins.
        localparam logic [31:0] CD_PAIR = {16'sd191, -16'sd701};
        localparam logic [31:0] SECOND = {-16'sd3261, 16'sd3039};
        bit second = 0;
        int samples, dma_writes, min_period, max_period;
        int cycles, previous;

        if (I2S_AUDIO) begin : stereo
            wire mclk, bclk, lrclk, i2s, underflow, overflow;
            bit expect_quiet, check_serial, check_restart, have_left, last_lrclk;
            bit frame_quiet, frame_check, frame_restart;
            int slot_bit, serial_first, serial_second, serial_quiet;
            logic [31:0] received;
            fes_dreamcast_audio transport (
                .CLOCK0_50(sdram_clk), .ninit_done(sdram_reset), .clk,
                .pcm_reset(reset), .pcm_valid, .pcm_left, .pcm_right,
                .HDMI_MCLK(mclk), .HDMI_SCLK(bclk), .HDMI_LRCLK(lrclk), .HDMI_I2S(i2s),
                .monitor_tick(), .monitor_pcm(),
                .rate_underflow(underflow), .rate_overflow(overflow)
            );

            // Decode from the pins. I2S switches word select one BCLK before
            // the MSB, so bit zero in each new slot is not payload data.
            always @(posedge bclk) begin
                if (lrclk != last_lrclk) begin
                    slot_bit = 0;
                    last_lrclk = lrclk;
                    if (!lrclk) begin
                        have_left = 1;
                        frame_quiet = expect_quiet;
                        frame_check = check_serial;
                        frame_restart = check_restart;
                    end
                end else slot_bit++;
                if (have_left && slot_bit >= 1 && slot_bit <= 16) begin
                    received[(lrclk ? 16 : 32) - slot_bit] = i2s;
                    if (lrclk && slot_bit == 16) begin
                        if (frame_quiet) begin
                            assert (received == 0) else $fatal(1, "old I2S frame after hold: %x", received);
                            serial_quiet++;
                        end
                        // A fresh epoch can interpolate from silence into
                        // SECOND. Neither channel may retain the old polarity.
                        if (frame_restart)
                            assert ($signed(received[31:16]) <= 0 && $signed(received[15:0]) >= 0)
                                else $fatal(1, "stale left or right I2S word after release: %x", received);
                        if (frame_check) begin
                            assert (received == (second ? SECOND : FIRST))
                                else $fatal(1, "bad I2S frame: %x", received);
                            if (second) serial_second++;
                            else serial_first++;
                        end
                    end
                end
            end
            always @(posedge clk) if (!reset) assert (!underflow && !overflow);
            // Expose the test PLL clock only to catch a wiring break in the
            // physically forwarded reference path as well as the bit clocks.
            initial begin
                wait (!sdram_reset);
                repeat (16) @(posedge mclk);
                assert (!sdram_reset);
            end
        end

        fes_aica_boot #(.MIX_AUDIO(1)) audio (
            .cdda_sample(second ? CD_PAIR : 32'd0), .cdda_tick(),
            .clk, .reset, .g2_valid, .g2_pio(1'b1), .g2_write, .g2_address,
            .g2_mask(4'hf), .g2_wdata, .g2_selected(), .g2_ready, .g2_rdata(),
            .wave_valid(valid), .wave_write(write), .wave_word(word_address),
            .wave_mask(mask), .wave_wdata(wdata), .wave_ready(done), .wave_rdata(rdata),
            .main_irq(), .arm_reset(), .arm_fault(), .arm_pc(), .arm_fault_op(), .arm_mailbox(),
            .pcm_valid, .pcm_overrun, .pcm_left, .pcm_right
        );

        task automatic put(input logic [28:0] address, input logic [31:0] data);
            @(negedge clk);
            g2_valid = 1;
            g2_write = 1;
            g2_address = address;
            g2_wdata = data;
            do @(posedge clk); while (!g2_ready);
            @(negedge clk);
            g2_valid = 0;
        endtask

        task automatic configure_voices(input bit alternate);
            // All nine wave windows deliberately alias in the bridge cache.
            for (int i = 0; i < 9; i++) begin
                logic [31:0] wave;
                wave = I2S_AUDIO && ((i >= 5) != alternate) ? 32'hfe00fe00 : 32'h02c802c8;
                put(29'h0800000 + 29'(i*65536), wave);
                put(29'h0800004 + 29'(i*65536), wave);
                put(29'h0700000 + 29'(i*128), 32'h4200 | 32'(i));
                put(29'h070000c + 29'(i*128), 32'd4);
                put(29'h0700018 + 29'(i*128), 32'h7a00);
                put(29'h0700024 + 29'(i*128), !I2S_AUDIO ? 32'h0f00 : i < 5 ? 32'h0f1f : 32'h0f0f);
            end
            if (alternate) begin
                put(29'h0702040, 32'h0f1f);
                put(29'h0702044, 32'h0f0f);
            end
            put(29'h0702800, 32'h000f);
            put(29'h0700000, 32'hc200);
        endtask

        always @(posedge clk) begin
            cycles <= cycles + 1;
            if (check_pcm && pcm_valid) begin
                assert ({pcm_left, pcm_right} == (second ? SECOND : FIRST))
                    else $fatal(1, "AICA SDRAM sample %0d was %0d, %0d", samples, pcm_left, pcm_right);
                if (samples != 0) begin
                    if (samples == 1 || cycles - previous < min_period)
                        min_period <= cycles - previous;
                    if (cycles - previous > max_period) max_period <= cycles - previous;
                end
                previous <= cycles;
                samples <= samples + 1;
            end
            if (!reset) assert (!pcm_overrun);
        end

        initial begin
            repeat (4) @(negedge sdram_clk);
            @(negedge clk);
            reset = 0;
            sdram_reset = 0;
            wait (initialized);
            configure_voices(0);
            // Discard any result already in flight from before KEYONEX.
            wait (pcm_valid && {pcm_left, pcm_right} == FIRST);
            @(negedge clk);
            check_pcm = 1;
            while (samples < 128) begin
                put(29'h09f0000, 32'(dma_writes));
                dma_writes++;
            end
            assert (dma_writes > 100 && reads >= 18 && reads < 128*9 && violations == 0 && refreshes > 100);
            $display("PASS %0d nine-voice PCM frames with %0d concurrent G2 writes, %0d SDRAM read bursts, %0d..%0d cycles between valid frames",
                     samples, dma_writes, reads, min_period, max_period);
        end
        if (I2S_AUDIO) begin : check_i2s
            initial begin
                wait (stereo.received == FIRST);
                @(negedge clk);
                stereo.check_serial = 1;
                wait (samples >= 128 && g2_valid == 0 && idle && !phy_busy);
                assert (stereo.serial_first >= 100);
                // Assert hold midway through an already latched frame.
                // Only the next full left/right pair should be silent.
                @(posedge stereo.lrclk);
                @(negedge clk);
                stereo.check_serial = 0;
                check_pcm = 0;
                reset = 1;
                wait (stereo.transport.hold_sync);
                stereo.expect_quiet = 1;
                wait (stereo.serial_quiet == 3);
                @(negedge clk);
                stereo.expect_quiet = 0;
                stereo.check_restart = 1;
                second = 1;
                reset = 0;
                configure_voices(1);
                wait (pcm_valid && {pcm_left, pcm_right} == SECOND);
                @(negedge clk);
                check_pcm = 1;
                wait (stereo.received == SECOND);
                @(negedge clk);
                stereo.check_serial = 1;
                while (stereo.serial_second < 16) begin
                    put(29'h09f0000, 32'(dma_writes));
                    dma_writes++;
                end
                assert (violations == 0);
                $display("PASS board I2S with CD-DA: %0d initial, %0d silent and %0d restarted stereo frames, %0d G2 writes",
                         stereo.serial_first, stereo.serial_quiet, stereo.serial_second, dma_writes);
                $finish;
            end
        end else begin : finish_pcm
            initial begin
                wait (samples >= 128 && g2_valid == 0);
                @(negedge clk);
                $finish;
            end
        end
    end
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
        // No refresh window: refresh is always allowed.
        .refresh_allow(1'b1), .refresh_outside(),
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

    if (!MIX_AUDIO) begin : memory_only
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
        assert (reads == before_reads + misses)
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
        access(1, 19'h7fdff, 32'h87654321, 4'hf);
        for (int i=0; i<8; i++)
            read_word(19'h7fff8 + 19'(i), 32'h12345670 + 32'(i), (i == 0 || i == 4) ? 1 : 0);
        read_word(19'h7fff0, 32'hcafebabe, 1);
        read_word(19'h7ffff, 32'h12345677, 0);
        access(1, 19'h7ffff, 32'h11223344, 4'b0101);
        read_word(19'h7ffff, 32'h12225644, 1);
        read_word(19'h7fff0, 32'hcafebabe, 0);
        read_word(19'h7fdff, 32'h87654321, 1); // Same cache index, different tag.
        read_word(19'h7ffff, 32'h12225644, 1);
        // A write to the aliased tag must reach SDRAM without evicting the
        // current line. Both masked data and the other resident line survive.
        access(1, 19'h7fdff, 32'h01020304, 4'b1010);
        read_word(19'h7ffff, 32'h12225644, 0);
        read_word(19'h7fdff, 32'h01650321, 1);
        wait (refreshes >= 4);
        read_word(19'h7fff8, 32'h12345670, 0);
        assert (violations == 0 && writes == 12);
        $display("PASS AICA SDRAM 2 MiB aperture, BL8 pin timing, byte masks, cache hits, eviction, and refresh");
        $finish;
    end
    end
    initial #(MIX_AUDIO ? 5000000000 : 400000000) $fatal(1, "AICA SDRAM forward progress timed out");
endmodule
