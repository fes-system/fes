// SPDX-License-Identifier: GPL-3.0-or-later
// Self-contained host regression. All PCM and DSP words are test fixtures.
module aica_wet_tb;
    wire wet_passed, dry_passed, passive_passed, observation_passed, enable_passed;
    aica_wet_test_channel wet(wet_passed);
    aica_wet_test_channel #(.WET(0)) dry(dry_passed);
    aica_wet_test_channel #(.PASSIVE_BOUNDARY(1)) passive(passive_passed);
    aica_wet_test_channel #(.PASSIVE_BOUNDARY(2)) observation(observation_passed);
    aica_wet_test_channel #(.PASSIVE_BOUNDARY(3)) enable_dsp(enable_passed);
    initial begin
        wait (wet_passed && dry_passed && passive_passed && observation_passed && enable_passed);
        $display("PASS synthetic wet boundary polls, coherent MIXS, and default-off dry PCM");
        $finish;
    end
    initial begin
        #1000000;
        $fatal(1,"AICA wet regression timed out");
    end
endmodule

/* verilator lint_off DECLFILENAME */
module aica_wet_test_channel #(parameter bit WET = 1, parameter int PASSIVE_BOUNDARY = 0) (output bit passed);
/* verilator lint_on DECLFILENAME */
    bit clk, reset=1;
    bit [31:0] cdda_sample;
    wire cdda_tick;
    always #5 clk=~clk;
    bit g2_valid, g2_write;
    logic [28:0] g2_address;
    logic [3:0] g2_mask;
    logic [31:0] g2_wdata, g2_rdata;
    wire g2_ready, wave_valid, wave_write, pcm_valid, pcm_overrun;
    wire [20:2] wave_word;
    wire [3:0] wave_mask;
    wire [31:0] wave_wdata;
    wire signed [15:0] pcm_left,pcm_right;
    wire wet_ready,wet_done,wet_fault,wet_overrun;
    wire [15:0] wet_ef0;
    wire read_launch, host_valid, finish_pulse, sample_ready, dsp_pending;
    wire passive_held, sample_begin, raw_pcm_valid;
    wire dormant_address_checked;
    bit synthetic_tick, passive_score, block_publish;
    int passive_frames, held_while_begin;
    if (WET) begin : opt_in
        fes_aica_boot_wet #(.MIX_AUDIO(1),.WET_DSP(1)) dut(
            .cdda_sample, .cdda_tick,
            .voice_probe(), .voice_demand(), .voice_word(), .voice_slot(), .voice_wanted(), .voice_playing(), .voice_begin(), .voice_save(), .voice_pos(), .voice_held(), .voice_cache_write(), .voice_cache_invalidate(), .voice_cfg(), .voice_cfg_slot(), .voice_cfg_low(), .voice_cfg_mask(), .voice_cfg_data(), .dsp_idle_hint(), .dsp_active_hint(), .dsp_cfg_hint(), .dsp_bank_hint(), .dsp_addr_hint(), .dsp_data_hint(), .dsp_base_hint(), .dsp_length_hint(), .dsp_dec_hint(), .wave_owner(), .wave_voice_owned(), .arm_store_pending(), .arm_store_line(), .g2_store_pending(), .g2_store_line(), .frame_start(), .frame_terminal(), .local_voice_ready(1'b0),.local_voice_data(32'b0),.g2_dma_allow(1'b1),.external_wave_invalidate(1'b0),
            .clk,.reset,.g2_valid,.g2_pio(1'b1),.g2_write,.g2_address,.g2_mask,.g2_wdata,.g2_selected(),.g2_ready,.g2_rdata,
            .wave_valid,.wave_write,.wave_word,.wave_mask,.wave_wdata,.wave_ready(wave_valid),.wave_rdata(32'h08000400),
            .main_irq(),.arm_reset(),.arm_fault(),.arm_pc(),.arm_fault_op(),.arm_mailbox(),
            .pcm_valid,.pcm_overrun,.pcm_left,.pcm_right,.wet_ready,.wet_done,.wet_fault,.wet_overrun,.wet_ef0);
        // A single active voice is slot 0. While the final idle voice is
        // picked, an actual G2 offer advances the bus FSM to REGISTERS and
        // the voice FSM to OUTPUT_PCM on the same rising edge.
        assign read_launch=dut.state==1 && dut.dry_audio.with_dsp_voice.mixer.state==1 &&
                           dut.dry_audio.with_dsp_voice.mixer.slot==63;
        assign host_valid=dut.wet_audio.effect.host_valid;
        assign dsp_pending=dut.wet_audio.pending;
        assign finish_pulse=dut.wet_finish;
        assign sample_ready=dut.wet_audio.dsp_sample_ready;
        assign passive_held=dut.wet_audio.finish_held && !dut.wet_audio.held_wet;
        assign sample_begin=dut.wet_begin;
        assign raw_pcm_valid=dut.dry_pcm_valid;
        if (PASSIVE_BOUNDARY == 0) begin : check_dormant_address
            bit complete;
            assign dormant_address_checked = complete;
            // A G2 write arrives on a genuine voice miss. The voice wins
            // without using or acknowledging the newly staged address. After the mixer
            // releases, the G2 write must use its own unmodified payload.
            initial begin
                wait(!reset);
                do @(negedge clk); while (!(dut.state == 1 && dut.mixer_request &&
                                           !dut.last_mixer && !g2_valid && !dut.arm_valid));
                force g2_valid = 1'b1;
                force g2_write = 1'b1;
                force g2_address = 29'h09abc34;
                force g2_mask = 4'b0011;
                force g2_wdata = 32'h12345678;
                @(negedge clk);
                assert(dut.wave_voice_owned && !g2_ready && !wave_write &&
                       wave_word==dut.mixer_word && dut.access_address==21'h1abc34)
                  else $fatal(1,"dormant G2 staging changed the winning voice transaction");
                do @(negedge clk); while (!wave_valid || !wave_write);
                assert(wave_word==19'h6af0d && wave_mask==4'b0011 && wave_wdata==32'h12345678)
                  else $fatal(1,"deferred G2 write changed address, mask or data");
                do @(negedge clk); while (!g2_ready);
                @(negedge clk);
                release g2_valid;
                release g2_write;
                release g2_address;
                release g2_mask;
                release g2_wdata;
                $display("PASS dormant G2 staging preserves voice arbitration and deferred write");
                complete = 1;
            end
        end else begin : no_dormant_address_check
            assign dormant_address_checked = 1'b1;
        end
        if(PASSIVE_BOUNDARY != 0) begin : compressed_tick
            // Compress only the gap between two real mixer transactions
            // to hit the same timing as a late SDRAM-bound passive frame.
            initial force dut.sample_tick = 1'b0;
            always @(synthetic_tick) begin
                if(synthetic_tick) force dut.sample_tick = 1'b1;
                else force dut.sample_tick = 1'b0;
            end
            if(PASSIVE_BOUNDARY == 2) begin : inject_stall
                // Real back-to-back MMIO leaves an idle handoff cycle.
                // Artificially remove that gap to test the fallback too.
                always @(block_publish) begin
                    if(block_publish) force dut.wet_audio.dsp_sample_ready = 1'b0;
                    else release dut.wet_audio.dsp_sample_ready;
                end
            end
        end
    end else begin : default_off
        // Omit WET_DSP entirely so a changed default fails the regression.
        fes_aica_boot_wet #(.MIX_AUDIO(1)) dut(
            .cdda_sample, .cdda_tick,
            .voice_probe(), .voice_demand(), .voice_word(), .voice_slot(), .voice_wanted(), .voice_playing(), .voice_begin(), .voice_save(), .voice_pos(), .voice_held(), .voice_cache_write(), .voice_cache_invalidate(), .voice_cfg(), .voice_cfg_slot(), .voice_cfg_low(), .voice_cfg_mask(), .voice_cfg_data(), .dsp_idle_hint(), .dsp_active_hint(), .dsp_cfg_hint(), .dsp_bank_hint(), .dsp_addr_hint(), .dsp_data_hint(), .dsp_base_hint(), .dsp_length_hint(), .dsp_dec_hint(), .wave_owner(), .wave_voice_owned(), .arm_store_pending(), .arm_store_line(), .g2_store_pending(), .g2_store_line(), .frame_start(), .frame_terminal(), .local_voice_ready(1'b0),.local_voice_data(32'b0),.g2_dma_allow(1'b1),.external_wave_invalidate(1'b0),
            .clk,.reset,.g2_valid,.g2_pio(1'b1),.g2_write,.g2_address,.g2_mask,.g2_wdata,.g2_selected(),.g2_ready,.g2_rdata,
            .wave_valid,.wave_write,.wave_word,.wave_mask,.wave_wdata,.wave_ready(wave_valid),.wave_rdata(32'h08000400),
            .main_irq(),.arm_reset(),.arm_fault(),.arm_pc(),.arm_fault_op(),.arm_mailbox(),
            .pcm_valid,.pcm_overrun,.pcm_left,.pcm_right,.wet_ready,.wet_done,.wet_fault,.wet_overrun,.wet_ef0);
        assign {read_launch,host_valid,finish_pulse,sample_ready,dsp_pending,passive_held,sample_begin,raw_pcm_valid}=8'b0;
        assign dormant_address_checked = 1'b1;
    end

    int frames, collisions, faults, samples;
    bit score;
    always @(posedge clk) if(!reset) begin
        if(wet_fault) faults++;
        if(passive_score) begin
            if(passive_held && sample_begin && !sample_ready) held_while_begin++;
            assert(!wet_done);
            if(raw_pcm_valid) begin
                assert(pcm_valid) else $fatal(1,"passive MIXS publish blocked dry PCM at frame %0d",passive_frames);
                assert(!pcm_overrun);
                assert(pcm_left==(passive_frames==0 ? 16'sd1024 : 16'sd2048) && pcm_right==pcm_left);
                passive_frames++;
            end
        end
        if(score) begin
            assert(!pcm_overrun && !wet_overrun && !wet_fault) else $fatal(1,"wet boundary overrun");
            if(finish_pulse && host_valid) begin
                assert(!sample_ready);
                collisions++;
            end
            if(pcm_valid) begin
                logic signed [15:0] direct_pcm, effect_pcm;
                direct_pcm=frames[0] ? 16'sd2048 : 16'sd1024;
                // With coefficient 4095 and these nonzero inputs, a
                // single signed floor step subtracts one from each sample.
                effect_pcm=direct_pcm-16'sd1;
                assert(pcm_left==(WET ? direct_pcm+effect_pcm : direct_pcm) && pcm_right==direct_pcm)
                  else $fatal(1,"WET=%d sample=%d left=%d right=%d",WET,frames,pcm_left,pcm_right);
                if(WET) begin
                    assert(wet_ef0==16'(effect_pcm));
                end else begin
                    assert(!wet_ready && !wet_done && wet_ef0==0);
                end
                frames++;
            end
            if(wet_done) samples++;
        end
    end

    task automatic access_now(input bit wr, input logic [28:0] address, input logic [15:0] data,
                              output logic [15:0] reply, input logic [1:0] bytes=3);
        g2_valid=1;g2_write=wr;g2_address=address;g2_mask={2'b0,bytes};g2_wdata={16'b0,data};
        do @(posedge clk); while(!g2_ready);
        reply=g2_rdata[15:0];
        @(negedge clk);g2_valid=0;
    endtask
    task automatic put(input logic [28:0] address,input logic [15:0] data);
        logic [15:0] unused;
        @(negedge clk);
        access_now(1,address,data,unused);
    endtask
    initial begin
        logic [15:0] reply;
        repeat(3) @(negedge clk);
        reset=0;
        repeat(8200) @(negedge clk);
        // Synthetic unity direct voice and unity MIXS0. MPRO computes
        // EFREG0 = MIXS0 * 4095 / 4096, with a hard-left unity effect route.
        put('h702800,16'h000f);   // Master
        put('h702000,16'h0f1f);   // Effect level/pan
        put('h703000,16'h7ff8);   // COEF0
        put('h704500,16'hffff);   // Low nibble only
        @(negedge clk);
        access_now(0,'h704500,0,reply);
        assert(reply==16'h000f && faults==0);
        put('h70457c,16'h80ef);   // Lane 15 upper word, negative sign
        @(negedge clk);
        access_now(0,'h70457c,0,reply);
        assert(reply==16'h80ef && faults==0);
        if(WET) begin
            access_now(1,'h70457c,16'habcd,reply,1);
            access_now(0,'h70457c,0,reply);
            assert(reply==16'h80cd);
            access_now(1,'h70457c,16'habcd,reply,2);
            access_now(0,'h70457c,0,reply);
            assert(reply==16'habcd);
            access_now(1,'h704578,16'hffff,reply,2); // reserved low-word high byte
            access_now(0,'h704578,0,reply);
            assert(reply==0);
            access_now(1,'h704578,16'h0009,reply,1);
            access_now(0,'h704578,0,reply);
            assert(reply==9);
            access_now(0,'h704500,0,reply);
            assert(reply==15); // no lane alias
        end
        put('h70000c,16'h0002);   // Loop end
        put('h700020,16'h00f0);   // ISEL0 / IMXL15
        put('h700024,16'h0f00);   // Direct unity both sides
        put('h700028,16'h0040);   // VOFF ignores the envelope
        put('h700000,16'hc200);   // PCM16, loop, key on + execute
        if(PASSIVE_BOUNDARY != 0) begin : drive_passive
            passive_score=1;
            synthetic_tick=1;
            @(negedge clk);synthetic_tick=0;
            do @(negedge clk); while(!read_launch);
            block_publish=PASSIVE_BOUNDARY==2;
            fork
                begin
                    if(PASSIVE_BOUNDARY==3)
                        access_now(1,'h703404,16'hb000,reply); // Enable while passive publish waits.
                    else
                        access_now(0,'h704504,0,reply); // Read belongs to the initial epoch.
                    assert(reply==0);
                end
                begin
                    do @(negedge clk); while(!finish_pulse);
                    @(negedge clk);
                    assert(passive_held && !sample_ready);
                    synthetic_tick=1; // Start frame 2 before frame 1 can publish.
                    @(negedge clk);synthetic_tick=0;
                end
            join
            if(PASSIVE_BOUNDARY==3) put('h703418,16'h1002);
            if(PASSIVE_BOUNDARY==2) begin
                // Keep issuing actual G2 reads during the forced stall.
                // No software transaction should observe either live writer.
                while(passive_frames<2) begin
                    access_now(0,'h704504,0,reply);
                    assert(reply==0);
                end
                assert(wet_overrun && !pcm_overrun);
                block_publish=0;
            end else begin
                repeat(3) @(negedge clk);
                access_now(0,'h704504,0,reply);
                assert(reply==1024);
                wait(passive_frames==2);
            end
            repeat(3) @(negedge clk);
            access_now(0,'h704504,0,reply);
            assert(reply==(PASSIVE_BOUNDARY==2 ? 1024 : 2048));
            assert(held_while_begin==1 && faults==0 && !pcm_overrun)
                else $fatal(1,"passive collision count %0d, faults %0d",held_while_begin,faults);
            passive_score=0;
            if(PASSIVE_BOUNDARY==3) begin
                @(negedge clk);synthetic_tick=1;
                @(negedge clk);synthetic_tick=0;
                do @(negedge clk); while(!pcm_valid);
                assert(pcm_left==2047 && pcm_right==1024 && wet_ef0==1023 && !pcm_overrun);
                $display("PASS enabling DSP during held passive publish takes effect on the next new sample");
            end else if(PASSIVE_BOUNDARY==2) begin
                $display("PASS persistent blocked MIXS drops only newest observation, not dry PCM");
            end else begin
                $display("PASS passive hold collision preserves both PCM frames and published MIXS epochs");
            end
        end else begin
        if(WET) begin
            // No DSP program yet, but native MIXS updates each sample.
            for(int i=0;i<2;i++) begin
                do @(negedge clk); while(!pcm_valid);
                assert(!wet_done && pcm_left==(i==0 ? 16'sd1024 : 16'sd2048));
                repeat(6) @(negedge clk);
                access_now(0,'h704504,0,reply);
                assert(reply==(i==0 ? 16'd1024 : 16'd2048));
                access_now(0,'h70457c,0,reply);
                assert(reply==0); // previous software lane 15 replaced
            end
        end
        put('h703404,16'hb000);   // PC0: MIXS0 times COEF0
        put('h703418,16'h1002);   // PC1: last result to EFREG0
        score=1;
        if(WET) begin
            for(int i=1;i<=16;i++) begin
                do @(negedge clk); while(!read_launch);
                // A coincident MMIO read sees the prior completed
                // epoch, including a software write to it, not in-flight sends.
                // Alternate reads and destructive writes to the old bank.
                access_now(!i[0],'h704504,16'hcafe,reply);
                assert(reply==(i==1 ? 16'd2048 : 16'hbace));
                do @(negedge clk); while(!dsp_pending);
                // Now a live read offered while DSP owns the new epoch must
                // wait for its release and return the new sample, not the old bank.
                access_now(0,'h704504,0,reply);
                assert(reply==(i[0] ? 16'd1024 : 16'd2048));
                wait(frames==i);
                @(negedge clk);
                access_now(0,'h704504,0,reply);
                assert(reply==(i[0] ? 16'd1024 : 16'd2048));
                access_now(1,'h704504,16'hbace,reply);
                access_now(0,'h704504,0,reply);
                assert(reply==16'hbace);

            end
        end else wait(frames==16);
        @(negedge clk);score=0;
        assert(frames==16 && collisions==(WET ? 16 : 0) && samples==(WET ? 16 : 0));

        // The loop is still playing. Route EXTS independently to the
        // direct bus and select each unscaled sample as DSP input.
        put('h702040,16'h0d1f);
        put('h702044,16'h0f0f);
        for(int i=0;i<2;i++) begin
            logic signed [15:0] voice_pcm, external_effect;
            voice_pcm=i==0 ? 16'sd1024 : 16'sd2048;
            external_effect=i==0 ? 16'sd4095 : -16'sd8190;
            if(WET) put('h703404,i==0 ? 16'hb800 : 16'hb880); // IRA 48, 49
            cdda_sample=32'he0001000;
            do @(posedge clk); while(!cdda_tick);
            @(negedge clk);
            cdda_sample=0; // the DSP must see the pair accepted at frame start
            access_now(0,'h7045c0,0,reply);
            assert(reply==16'h1000);
            access_now(0,'h7045c4,0,reply);
            assert(reply==16'he000);
            do @(negedge clk); while(!pcm_valid);
            assert(pcm_left==voice_pcm+16'sd2048+(WET ? external_effect : 16'sd0) &&
                   pcm_right==voice_pcm-16'sd8192 && !pcm_overrun && !wet_overrun && !wet_fault)
              else $fatal(1,"CD-DA WET=%d sample=%d left=%d right=%d",WET,i,pcm_left,pcm_right);
            if(WET) assert(wet_ef0==16'(external_effect));
        end
        end
        assert (dormant_address_checked)
          else $fatal(1,"dormant G2 staging scenario did not complete");
        passed=1;
    end
endmodule
