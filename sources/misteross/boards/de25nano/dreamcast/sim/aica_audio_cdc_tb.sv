// SPDX-License-Identifier: GPL-2.0-or-later
module aica_audio_cdc_tb;
    bit clk, refclk, pll_reset = 1, pcm_reset = 1;
    bit pcm_valid;
    logic signed [15:0] pcm_left, pcm_right;
    wire monitor_tick;
    wire [31:0] monitor_pcm;
    wire mclk, bclk, lrclk, i2s, underflow, overflow;
    bit last_lrclk, have_left;
    bit allow_first = 1, allow_second, allow_third;
    bit serializer_frame_held, received_frame_held;
    int unsigned bit_in_slot, complete_pairs, sample_phase;
    logic [31:0] shift_pair, received;

    always #5000 clk = !clk;
    always #10000 refclk = !refclk;
    fes_dreamcast_audio dut (
        .CLOCK0_50(refclk), .ninit_done(pll_reset), .clk, .pcm_reset,
        .pcm_valid, .pcm_left, .pcm_right,
        .HDMI_MCLK(mclk), .HDMI_SCLK(bclk), .HDMI_LRCLK(lrclk), .HDMI_I2S(i2s),
        .monitor_tick, .monitor_pcm,
        .rate_underflow(underflow), .rate_overflow(overflow)
    );

    logic [31:0] tapped;
    always @(posedge clk) begin
        assert (monitor_tick == dut.source_take);
        if (monitor_tick) tapped <= {monitor_pcm[15:0], monitor_pcm[31:16]};
    end
    always @(negedge clk) assert (tapped == dut.held_sample);

    // Alternate exact 44.1 kHz intervals on the real transport input so the
    // request and acknowledge are live when either clock domain is reset.
    always @(negedge clk) begin
        pcm_valid = 0;
        if (pcm_reset || pll_reset) sample_phase = 0;
        else begin
            sample_phase += 44100;
            if (sample_phase >= 100000000) begin
                sample_phase -= 100000000;
                pcm_valid = 1;
            end
        end
    end

    always @(posedge mclk) begin
        if (dut.tick) serializer_frame_held = dut.hold_sync || !dut.pcm_current;
    end

    // Both receiver data pins change on the opposite edge to the source
    // serializer, giving TimeQuest a physical launch edge to constrain.
    always @(i2s or lrclk) if (dut.locked && dut.lock_sync) begin
        assert (!mclk) else $fatal(1, "I2S data changed outside falling MCLK");
    end

    always @(posedge bclk or negedge dut.locked) begin
        if (!dut.locked) begin
            have_left = 0;
            last_lrclk = 0;
            bit_in_slot = 0;
        end else begin
            if (lrclk != last_lrclk) begin
                bit_in_slot = 0;
                last_lrclk = lrclk;
                if (!lrclk) begin
                    have_left = 1;
                    received_frame_held = serializer_frame_held;
                end
            end else bit_in_slot++;
            if (have_left && bit_in_slot >= 1 && bit_in_slot <= 16) begin
                shift_pair[(lrclk ? 16 : 32) - bit_in_slot] = i2s;
                if (lrclk && bit_in_slot == 16) begin
                    received = shift_pair;
                    assert (!received_frame_held || received == 0)
                        else $fatal(1, "serializer retained PCM past the held frame boundary");
                    assert (received == 0 || (allow_first && received == FIRST) ||
                            (allow_second && received == SECOND) || (allow_third && received == THIRD))
                        else $fatal(1, "stale or torn stereo payload %08x", received);
                    complete_pairs++;
                end
            end
        end
    end

    task automatic await_pair(input logic [31:0] expected);
        int unsigned before_pair;
        before_pair = complete_pairs;
        wait (complete_pairs != before_pair && received == expected);
    endtask

    localparam logic [31:0] FIRST = {16'sd3173, -16'sd5771};
    localparam logic [31:0] SECOND = {-16'sd2579, 16'sd4133};
    localparam logic [31:0] THIRD = {16'sd1297, 16'sd773};
    initial begin
        {pcm_left, pcm_right} = FIRST;
        repeat (4) @(negedge refclk);
        pll_reset = 0;
        pcm_reset = 0;
        await_pair(FIRST);

        // Reset the source for one Holly period while a response is due.
        // Even a pulse narrower than MCLK must fence the following epoch.
        wait (dut.source_take);
        #1 pcm_reset = 1;
        @(posedge clk);
        #1 assert (dut.source_hold) else $fatal(1, "missed source reset");
        allow_second = 1;
        {pcm_left, pcm_right} = SECOND;
        @(negedge clk);
        #1 pcm_reset = 0;
        wait (dut.hold_sync);
        await_pair(0);
        allow_first = 0;
        await_pair(SECOND);

        // Lose the PLL with a request still awaiting a local response.
        // The stopped epoch must not restart with that pair or a torn word.
        @(posedge dut.request or negedge dut.request);
        #1 pll_reset = 1;
        wait (!dut.locked);
        #1 assert (!dut.lock_sync && dut.lock_source == 0 && !bclk && !lrclk && !i2s)
            else $fatal(1, "lock loss left an active I2S output");
        allow_second = 0;
        allow_third = 1;
        {pcm_left, pcm_right} = THIRD;
        repeat (5) @(negedge refclk);
        pll_reset = 0;
        @(posedge dut.locked);
        assert (!dut.lock_sync && dut.lock_source == 0);
        fork
            begin
                @(posedge mclk);
                #1 assert (dut.lock_meta && !dut.lock_sync);
                @(posedge mclk);
                #1 assert (dut.lock_sync);
            end
            begin
                @(posedge clk);
                #1 assert (dut.lock_source == 2'b01);
                @(posedge clk);
                #1 assert (dut.lock_source == 2'b11);
            end
        join
        await_pair(0);
        await_pair(THIRD);
        await_pair(THIRD);
        assert (!underflow && !overflow);
        $display("PASS I2S CDC reset while active, PLL lock loss and two local release stages (%0d pairs)", complete_pairs);
        $finish;
    end
    initial #1000000000 $fatal(1, "audio reset/relock test timed out");
endmodule
