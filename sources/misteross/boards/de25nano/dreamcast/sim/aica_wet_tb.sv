// SPDX-License-Identifier: GPL-3.0-or-later
// Self-contained host regression. All PCM and DSP words are test fixtures.
module aica_wet_tb;
    wire wet_passed, dry_passed;
    aica_wet_test_channel wet(wet_passed);
    aica_wet_test_channel #(.WET(0)) dry(dry_passed);
    initial begin
        wait (wet_passed && dry_passed);
        $display("PASS synthetic wet boundary polls, unsupported MIXS rejection, and default-off dry PCM");
        $finish;
    end
    initial begin
        #1000000;
        $fatal(1,"AICA wet regression timed out");
    end
endmodule

/* verilator lint_off DECLFILENAME */
module aica_wet_test_channel #(parameter bit WET = 1) (output bit passed);
/* verilator lint_on DECLFILENAME */
    bit clk, reset=1;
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
    wire read_launch, host_valid, finish_pulse, sample_ready;
    if (WET) begin : opt_in
        fes_aica_boot_wet #(.MIX_AUDIO(1),.WET_DSP(1)) dut(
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
        assign finish_pulse=dut.wet_finish;
        assign sample_ready=dut.wet_audio.dsp_sample_ready;
    end else begin : default_off
        // Omit WET_DSP entirely so a changed default fails the regression.
        fes_aica_boot_wet #(.MIX_AUDIO(1)) dut(
            .clk,.reset,.g2_valid,.g2_pio(1'b1),.g2_write,.g2_address,.g2_mask,.g2_wdata,.g2_selected(),.g2_ready,.g2_rdata,
            .wave_valid,.wave_write,.wave_word,.wave_mask,.wave_wdata,.wave_ready(wave_valid),.wave_rdata(32'h08000400),
            .main_irq(),.arm_reset(),.arm_fault(),.arm_pc(),.arm_fault_op(),.arm_mailbox(),
            .pcm_valid,.pcm_overrun,.pcm_left,.pcm_right,.wet_ready,.wet_done,.wet_fault,.wet_overrun,.wet_ef0);
        assign {read_launch,host_valid,finish_pulse,sample_ready}=4'b0;
    end

    int frames, collisions, faults, samples;
    bit score;
    always @(posedge clk) if(!reset) begin
        if(wet_fault) faults++;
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
                              output logic [15:0] reply);
        g2_valid=1;g2_write=wr;g2_address=address;g2_mask=3;g2_wdata={16'b0,data};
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
        put('h703404,16'hb000);   // PC0: MIXS0 times COEF0
        put('h703418,16'h1002);   // PC1: last result to EFREG0
        put('h704500,16'hffff);   // MIXS low piece
        @(negedge clk);
        access_now(0,'h704500,0,reply);
        if(WET) begin
            assert(reply==0 && faults==2);
        end else begin
            assert(reply==16'h000f && faults==0);
        end
        put('h70457c,16'hffff);   // Final MIXS high piece
        @(negedge clk);
        access_now(0,'h70457c,0,reply);
        if(WET) begin
            assert(reply==0 && faults==4);
        end else begin
            assert(reply==16'hffff && faults==0);
        end
        put('h70000c,16'h0002);   // Loop end
        put('h700020,16'h00f0);   // ISEL0 / IMXL15
        put('h700024,16'h0f00);   // Direct unity both sides
        put('h700028,16'h0040);   // VOFF ignores the envelope
        put('h700000,16'hc200);   // PCM16, loop, key on + execute
        score=1;
        if(WET) begin
            for(int i=1;i<=16;i++) begin
                do @(negedge clk); while(!read_launch);
                access_now(0,'h703000,0,reply);
                assert(reply==16'h7ff8);
                wait(frames==i);
            end
        end else wait(frames==16);
        @(negedge clk);score=0;
        assert(frames==16 && collisions==(WET ? 16 : 0) && samples==(WET ? 16 : 0));
        passed=1;
    end
endmodule
