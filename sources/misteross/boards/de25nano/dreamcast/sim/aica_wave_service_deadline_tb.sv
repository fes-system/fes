module aica_wave_service_deadline_tb;
    timeunit 1ps; timeprecision 1ps;
    bit clk, sdram_clk, reset = 1, bridge_reset = 1, sdram_reset = 1;
    always #5000 clk = ~clk;
    initial begin #2000; forever #10000 sdram_clk = ~sdram_clk; end
    wire audio_muted, initialized, frame_start;
    wire wet_fault, wet_overrun, pcm_valid, pcm_overrun;
    wire signed [15:0] pcm_left, pcm_right;
    wire valid, write, done;
    wire [20:2] word_address;
    wire [3:0] mask;
    wire [31:0] wdata, rdata;
    wire phy_initialized, req_valid, req_ready, req_write, rd_valid, wr_ack, phy_busy;
    wire [22:0] req_addr;
    wire [127:0] req_wdata, rd_data;
    wire [15:0] req_be;
    wire [31:0] violations;
    wire voice_probe;
    wire voice_demand;
    wire [20:2] voice_word;
    wire [5:0] voice_slot;
    wire [63:0] voice_wanted;
    wire [63:0] voice_playing;
    wire voice_begin;
    wire voice_save;
    wire [15:0] voice_pos;
    wire voice_held;
    wire voice_cache_write;
    wire voice_cache_invalidate;
    wire voice_cfg;
    wire [5:0] voice_cfg_slot;
    wire voice_cfg_low;
    wire [1:0] voice_cfg_mask;
    wire [15:0] voice_cfg_data;
    wire dsp_idle_hint;
    wire dsp_active_hint;
    wire dsp_cfg_hint;
    wire [2:0] dsp_bank_hint;
    wire [8:0] dsp_addr_hint;
    wire [31:0] dsp_data_hint;
    wire [19:0] dsp_base_hint;
    wire [15:0] dsp_length_hint;
    wire [15:0] dsp_dec_hint;
    wire [1:0] wave_owner;
    wire wave_voice_owned;
    wire arm_store_pending;
    wire [16:0] arm_store_line;
    wire g2_store_pending;
    wire [16:0] g2_store_line;
    wire local_voice_ready,external_wave_invalidate;
    wire [31:0] look_data;
    bit ring_traffic,bulk_pressure,g2_valid,g2_last;
    // Runtime knobs. With none given the bench is the sealed deadline check.
    // +look_enable=0 ties the service's speculative lookahead off.
    // +voices=N overrides the active voice count.
    // +measure records capacity instead of failing on the first late sample:
    //   +stagger     voice i starts i%8 samples into its 16-byte line, so
    //                line boundaries are crossed on different samples
    //   +spread      voice i's lines use bridge cache sets 2i+k instead of
    //                all 64 voices sharing set k
    //   +dsp_stores  the 16-step DSP program is 16 delay-line stores
    //                (+ring_traffic alone is 12 reads and 4 stores)
    //   +ticks=N     sample ticks to observe (default 256)
    bit look_on=1,measure,stagger,spread,dsp_stores;
    int voices_arg,ticks_arg;
    logic [28:0] g2_address;
    logic [31:0] g2_wdata;
    wire g2_ready,g2_route,g2_retired;
    fes_aica_boot_wet #(.MIX_AUDIO(1),.WET_DSP(1),.WAVE_SERVICE(1)) audio(
        .voice_probe, .voice_demand, .voice_word, .voice_slot, .voice_wanted, .voice_playing, .voice_begin, .voice_save, .voice_pos, .voice_held, .voice_cache_write, .voice_cache_invalidate, .voice_cfg, .voice_cfg_slot, .voice_cfg_low, .voice_cfg_mask, .voice_cfg_data, .dsp_idle_hint, .dsp_active_hint, .dsp_cfg_hint, .dsp_bank_hint, .dsp_addr_hint, .dsp_data_hint, .dsp_base_hint, .dsp_length_hint, .dsp_dec_hint, .wave_owner, .wave_voice_owned, .arm_store_pending, .arm_store_line, .g2_store_pending, .g2_store_line, .frame_start, .frame_terminal(), .g2_dma_allow(1'b1),
        .clk,.reset(audio_muted),.g2_valid(1'b0),.external_wave_invalidate,.g2_pio(1'b0),.g2_write(1'b0),.g2_address('0),
        .g2_mask('0),.g2_wdata('0),.g2_rdata(),.g2_ready(),.g2_selected(),
        .wave_valid(valid),.wave_write(write),.wave_word(word_address),.wave_mask(mask),.wave_wdata(wdata),.wave_ready(done),.wave_rdata(rdata),
        .local_voice_ready,.local_voice_data(look_data),
        .main_irq(),.arm_reset(),.arm_fault(),.arm_pc(),.arm_fault_op(),.arm_mailbox(),
        .wet_ready(),.wet_done(),.wet_fault,.wet_overrun,.wet_ef0(),.pcm_valid,.pcm_overrun,.pcm_left,.pcm_right);
`ifdef FES_WAVE_NEXT_LINE
    // Prototype service with the lookahead deleted and a next-line prefetch
    // through the bridge cache. Capacity measurement only.
    assign local_voice_ready=1'b0;
    assign look_data=32'b0;
    fes_dreamcast_aica_wave_service_nextline service(
        .clk,.sdram_clk,.bridge_reset,.sdram_reset,
        .audio_reset(reset),.audio_muted,.powered_reset_ack(),
        .combine_enable(1'b1),.g2_valid,.g2_pio(1'b0),.g2_write(1'b1),.g2_last,
        .g2_abort(1'b0),.g2_address,.g2_mask(4'hf),.g2_wdata,
        .group_route(g2_route),.group_ready(g2_ready),.external_wave_invalidate,.g2_retire_pending(),.g2_retired,
        .store_enable(1'b1),
        .valid,.write,.word_address,.mask,.wdata,.done,.rdata,
        .loader_valid(1'b0),.loader_write(1'b0),.loader_word('0),
        .loader_mask('0),.loader_data('0),.loader_started(),.loader_done(),.loader_rdata(),
        .idle(),.initialized,.voice_begin,.voice_slot,.wave_owner,.wave_voice_owned,
        .phy_initialized,.req_valid,.req_write,.req_addr,.req_wdata,.req_be,.req_ready,.rd_valid,.wr_ack,.phy_busy,.rd_data
    );
    initial #1 assert($test$plusargs("measure")) else $fatal(1,"the next-line prototype is measured, not sealed");
`else
    fes_dreamcast_aica_wave_service service(
        .clk,.sdram_clk,.bridge_reset,.sdram_reset,
        .audio_reset(reset),.audio_muted,.powered_reset_ack(),
        .combine_enable(1'b1),.g2_valid,.g2_pio(1'b0),.g2_write(1'b1),.g2_last,
        .g2_abort(1'b0),.g2_address,.g2_mask(4'hf),.g2_wdata,
        .group_route(g2_route),.group_ready(g2_ready),.external_wave_invalidate,.g2_retire_pending(),.g2_retired,
        .look_enable(look_on),.store_enable(1'b1),
        .valid,.write,.word_address,.mask,.wdata,.done,.rdata,
        .loader_valid(1'b0),.loader_write(1'b0),.loader_word('0),
        .loader_mask('0),.loader_data('0),.loader_started(),.loader_done(),.loader_rdata(),
        .idle(),.initialized,.local_voice_ready,.local_voice_data(look_data),
        .voice_probe, .voice_demand, .voice_word, .voice_slot, .voice_wanted, .voice_playing, .voice_begin, .voice_save, .voice_pos, .voice_held, .voice_cache_write, .voice_cache_invalidate, .voice_cfg, .voice_cfg_slot, .voice_cfg_low, .voice_cfg_mask, .voice_cfg_data, .dsp_idle_hint, .dsp_active_hint, .dsp_cfg_hint, .dsp_bank_hint, .dsp_addr_hint, .dsp_data_hint, .dsp_base_hint, .dsp_length_hint, .dsp_dec_hint, .wave_owner, .wave_voice_owned, .arm_store_pending, .arm_store_line, .g2_store_pending, .g2_store_line,
        .phy_initialized,.req_valid,.req_write,.req_addr,.req_wdata,.req_be,.req_ready,.rd_valid,.wr_ack,.phy_busy,.rd_data
    );
`endif
    fes_sdram_bench #(
        .CLK_PS(20000), .CAS(2), .BURST(8), .CS_COUNT(2), .DE25_PHY(1),
        .T_RCD_PS(22500), .T_RP_PS(22500), .T_RAS_PS(45000),
        .T_RC_PS(67500), .T_RRD_PS(15000), .T_INIT_PS(100000000),
        .M_T_RCD_PS(22500), .M_T_RP_PS(22500), .M_T_RAS_PS(45000),
        .M_T_RC_PS(67500), .M_T_RRD_PS(15000), .M_T_INIT_PS(100000000), .M_INIT_ORDER(2)
    ) board (
        .clk(sdram_clk), .cap_clk(~sdram_clk), .step_clk(sdram_clk),
        .reset(service.transport_sd), .ready(phy_initialized),
        .req_valid,.req_ready,.req_write,.req_addr({9'b0,req_addr}),.req_wdata,.req_be,
        .rd_valid,.rd_data,.wr_ack,.stop(1'b0),.busy(phy_busy),.fault('0),.fault_chip('0),.violations,.refreshes(),
        .activates(),.columns(),.pin_cs_n(),.pin_ras_n(),.pin_cas_n(),.pin_we_n(),.pin_dq_oe(),.pin_dqm()
    );
    // Explicit synthetic geometry. Widely spaced voices provoke SDRAM row
    // switches, and all 64 cross a BL8 boundary in the same frame.
    function automatic int sample_value(int slot, int position);
        return (slot & 1 ? -1 : 1) * (200 + slot + 3*position);
    endfunction
    function automatic int chip_index(int halfword);
        return ((halfword>>10)&3)<<23 | ((halfword>>12)<<10) | (halfword&1023);
    endfunction

    `define MIX audio.dry_audio.with_dsp_voice.mixer
    `define DSP audio.wet_audio.effect.dsp
    wire dsp_accept = audio.wet_audio.effect.dsp_accept &&
                      audio.wet_audio.held_wet && audio.wet_audio.effect.core_ready;
    localparam int FRAMES=32, DEADLINE=2267, VOICES=24, OPERATIONS=16;
    localparam int START_DEC=33, RING_BASE='h10000;
    localparam int BULK_BASE='h30000;
    int cycle, start_cycle, frames, worst, boundary_hits, requests, reads, writes;
    int ring_prefetches, ring_hits;
    int bulk_groups, overlapping_snoops, bulk_overlaps;
    int active_voices;
    function automatic logic [15:0] ring_seed(input int offset);
        return 16'h6000 | 16'(((offset * 13) ^ (offset >> 3)) & 'h7ff);
    endfunction
    function automatic int ring_offset(input int frame,input int op);
        return ((op * 136) + START_DEC - frame) & 'h1fff;
    endfunction
    function automatic bit ring_write(input int op);
        return dsp_stores || op % 4 == 3;
    endfunction
    function automatic logic [31:0] bulk_data(input int frame,input int beat);
        return 32'hbada_4000 | (32'(frame) << 4) | 32'(beat);
    endfunction
    bit checking, frame_open, frame_dsp_accepted, alias_sets;
    initial begin
        alias_sets=$test$plusargs("alias_sets");
        ring_traffic=$test$plusargs("ring_traffic");
        bulk_pressure=$test$plusargs("bulk_pressure");
        assert(!bulk_pressure || ring_traffic) else $fatal(1,"bulk pressure requires ring traffic");
        measure=$test$plusargs("measure");
        stagger=$test$plusargs("stagger");
        spread=$test$plusargs("spread");
        dsp_stores=$test$plusargs("dsp_stores");
        if(dsp_stores) ring_traffic=1;
        void'($value$plusargs("look_enable=%d",look_on));
        if(!$value$plusargs("ticks=%d",ticks_arg)) ticks_arg=256;
        assert(measure || !(stagger || spread || dsp_stores))
            else $fatal(1,"+stagger, +spread and +dsp_stores need +measure");
        active_voices=ring_traffic ? VOICES : 64;
        if($value$plusargs("voices=%d",voices_arg)) active_voices=voices_arg;
        assert(active_voices>=1 && active_voices<=64) else $fatal(1,"voices out of range");
        repeat (8) @(negedge clk);
        bridge_reset=0; sdram_reset=0;
        wait(initialized);
        @(negedge clk); reset=0;
        wait(audio.state==3'd1);
        @(negedge clk);
        // Seed configuration at an idle frame boundary. All data-side,
        // mixer/PCM timing and planner events subsequently come from RTL.
        audio.control.phase=32'd99955900;
        audio.control.master=16'h000f;
        `DSP.rbl=16'h1fff;
        if(ring_traffic) begin
            // Read/write only. Zero bias and coefficient keep effect output silent.
            audio.wet_audio.effect.regs.program_words=10'(2*OPERATIONS-1);
            `DSP.rbp_halfword=20'(RING_BASE);
            `DSP.mdec=17'(START_DEC);
            for(int i=0;i<OPERATIONS;i++) begin
                int pc;
                logic [15:0] p2,p3,offset;
                pc=2*i+1;
                p2=(ring_write(i) ? 16'h4000 : 16'h2000) | 16'h0002;
                p3=16'(i<<9);
                offset=16'(i*136);
                `DSP.prog2[pc]=p2; `DSP.prog3[pc]=p3; `DSP.madrs[i]=offset;
`ifndef FES_WAVE_NEXT_LINE
                service.look.mirror_mpro2[pc]=p2; service.look.mirror_mpro3[pc]=p3;
                service.look.mirror_madrs[i]=offset;
`endif
            end
            for(int i=0;i<8192;i++)
                board.chip[0].model.mem[chip_index(RING_BASE+i)]=ring_seed(i);
        end else begin
            audio.wet_audio.effect.regs.program_words=1;
            `DSP.prog0[0]=16'h0200;
        end
        for(int i=0;i<active_voices;i++) begin
            int addr;
            logic [15:0] control, low_word;
            addr='h40000+4096*i;
            // Keep each voice in its original SDRAM row, but choose the
            // low three line bits so this XOR-folded set index is zero:
            // line[2:0] ^ line[10:8] ^ line[13:11] ^ line[16:14].
            if(alias_sets) addr|=16*((addr>>12 ^ addr>>15 ^ addr>>18)&7);
            if(spread) addr+=32*i;
            if(stagger) addr+=2*(i%8);
            control=16'h4200 | 16'(addr>>16);
            low_word=16'(addr);
            audio.dry_audio.cfg_byte[0].storage[16*i]=control[7:0];
            audio.dry_audio.cfg_byte[1].storage[16*i]=control[15:8];
            audio.dry_audio.cfg_byte[0].storage[16*i+1]=low_word[7:0];
            audio.dry_audio.cfg_byte[1].storage[16*i+1]=low_word[15:8];
            audio.dry_audio.cfg_byte[0].storage[16*i+3]=8'h80;
            // The default loop end is sample 128. A capacity run is longer.
            if(measure) audio.dry_audio.cfg_byte[1].storage[16*i+3]=8'h07;
            audio.dry_audio.cfg_byte[1].storage[16*i+9]=8'h0f;
`ifndef FES_WAVE_NEXT_LINE
            service.look.cfg_control[i]=control;
            service.look.cfg_low[i]=low_word;
            service.look.mirror_posheld[i]=17'h10000;
`endif
            `MIX.saved[i]='{position:0,phase:512,previous:0,loop_previous:0,
                           quant:127,loop_quant:127,loop_seen:0,
                           aeg:0,aeg_state:2,aeg_held_key:1};
            for(int j=0;j<=(measure ? ticks_arg+16 : 32);j++)
                board.chip[0].model.mem[chip_index((addr>>1)+j)]=16'(sample_value(i,j));
        end
        `MIX.key_bits=active_voices==64 ? '1 : (64'd1<<active_voices)-1;
        `MIX.playing=`MIX.key_bits; `MIX.wanted=`MIX.key_bits;
        checking=1;
    end
    initial begin
        wait(checking);
        if(bulk_pressure) for (int f=0;f<FRAMES;f++) begin
            do @(posedge clk); while (!frame_start);
            repeat(122) @(negedge clk);
            for(int w=0;w<8;w++) begin
                g2_valid=1; g2_last=w==7;
                g2_address=(29'd4 << 21) | 29'(2*(BULK_BASE+16*f+2*w));
                g2_wdata=bulk_data(f,w);
                do @(posedge clk); while (!g2_ready);
                assert(g2_route) else $fatal(1,"G2 pressure bypassed the grouped path");
                @(negedge clk);
                g2_valid=0;
                // Legal host issue schedule: offer the first word of the
                // second half at the next observable first-half retirement.
                // Observe the natural pulse without forcing DUT handshakes.
                if(w==3) do @(negedge clk); while(!service.group_retire);
            end
            do @(posedge clk); while (!g2_retired);
            bulk_groups++;
        end
    end
`ifndef FES_WAVE_NEXT_LINE
    always @(posedge clk) if(checking && !measure) begin
        cycle++;
        assert(!pcm_overrun && !wet_overrun && !wet_fault && violations==0 &&
               (!frame_open || cycle-start_cycle<=DEADLINE))
            else $fatal(1,"PCM16 frame %0d missed service deadline at %0d cycles",frames+1,cycle-start_cycle);
        if(frame_start) begin
            assert(!frame_open) else $fatal(1,"PCM16 frame %0d overlaps the previous sample",frames+2);
            start_cycle=cycle;
            frame_open=1;
            frame_dsp_accepted=0;
            requests=0;
        end
        if(dsp_accept) begin
            assert(frame_open && !frame_dsp_accepted)
                else $fatal(1,"unexpected or repeated DSP accept for PCM16 frame %0d",frames+1);
            frame_dsp_accepted=1;
        end
        if(service.look.ring_submit) ring_prefetches++;
        if(service.look.dsp_want && service.look.hit) ring_hits++;
        if(service.group_accept && service.group_retire) begin
            logic [15:0] expected_unit;
            expected_unit=16'((BULK_BASE>>4)+frames);
            assert(bulk_pressure && service.group_accept_line=={expected_unit,1'b1} &&
                   service.group_retire_line=={expected_unit,1'b0})
                else $fatal(1,"wrong overlapping G2 snoop lines frame=%0d accept=%h retire=%h",
                            frames+1,service.group_accept_line,service.group_retire_line);
            overlapping_snoops++;
        end
        if(service.look.dsp_want && service.group_busy) bulk_overlaps++;
        if(!ring_traffic)
            assert(!audio.wet_audio.dsp_wave_valid) else $fatal(1,"unexpected DSP wave request");
        if(ring_traffic && `DSP.wave_valid && `DSP.wave_ready) begin
            int offset, expected_half;
            offset=ring_offset(frames,requests);
            expected_half=RING_BASE+offset;
            assert(frame_open && frame_dsp_accepted && requests<OPERATIONS &&
                   `DSP.pc==7'(2*requests+1) && `DSP.wave_addr==20'(expected_half) &&
                   `DSP.wave_write==ring_write(requests))
                else $fatal(1,"DSP request order/address mismatch frame=%0d op=%0d addr=%h expected=%h",frames+1,requests,`DSP.wave_addr,expected_half);
            if(`DSP.wave_write) begin
                assert(`DSP.wave_wdata==16'h6000) else $fatal(1,"wrong packed silence write");
                writes++;
            end else begin
                assert(`DSP.wave_rdata==ring_seed(offset))
                    else $fatal(1,"DSP read returned wrong data frame=%0d op=%0d got=%h expected=%h",frames+1,requests,`DSP.wave_rdata,ring_seed(offset));
                reads++;
            end
            requests++;
        end
        if(service.look.present && !service.look.second && service.look.want_second &&
           !service.look.voice_found && !service.look.ctl_q[10] &&
           service.look.frame_live[service.look.desc_slot] && service.look.can_skip)
            boundary_hits++;
        if(pcm_valid) begin
            int expected;
            assert(frame_open && frame_dsp_accepted && audio.wet_audio.mix_valid)
                else $fatal(1,"PCM16 frame %0d did not complete through the wet mix",frames+1);
            frame_open=0;
            expected=0;
            assert(!ring_traffic || requests==OPERATIONS)
                else $fatal(1,"PCM published before all DSP requests retired");
            for(int i=0;i<active_voices;i++)
                expected+=(sample_value(i,frames)>>>1)+(sample_value(i,frames+1)>>>1);
            assert(pcm_left==16'(expected) && pcm_right==16'(expected))
                else $fatal(1,"PCM16 frame %0d stereo mismatch (%0d,%0d) != %0d",frames+1,pcm_left,pcm_right,expected);
            if(cycle-start_cycle>worst) worst=cycle-start_cycle;
            frames++;
            if(frames==FRAMES) begin
                if(!ring_traffic) begin
                    assert(boundary_hits>0 && worst<=DEADLINE);
                    $display("PASS wet PCM16 boundary/deadline alias_sets=%0d frames=%0d boundary=%0d worst=%0d",alias_sets,frames,boundary_hits,worst);
                end else begin
                    assert(worst<=DEADLINE && reads==FRAMES*12 && writes==FRAMES*4 && ring_prefetches>0 && ring_hits>0);
                    for(int f=0;f<FRAMES;f++) for(int op=0;op<OPERATIONS;op++) if(ring_write(op)) begin
                        assert(board.chip[0].model.mem[chip_index(RING_BASE+ring_offset(f,op))]==16'h6000)
                            else $fatal(1,"DSP write did not reach pins frame=%0d op=%0d",f+1,op);
                    end
                    if(bulk_pressure) begin
                        assert(bulk_groups==FRAMES && overlapping_snoops==FRAMES && bulk_overlaps>0)
                            else $fatal(1,"missing G2 coverage groups=%0d simultaneous=%0d dsp=%0d",
                                        bulk_groups,overlapping_snoops,bulk_overlaps);
                        for(int f=0;f<FRAMES;f++) for(int w=0;w<8;w++) begin
                            int addr;
                            addr=BULK_BASE+16*f+2*w;
                            assert({board.chip[0].model.mem[chip_index(addr+1)],board.chip[0].model.mem[chip_index(addr)]}
                                   ==bulk_data(f,w)) else $fatal(1,"wrong G2 pin data frame=%0d beat=%0d",f+1,w);
                        end
                    end
                    $display("PASS joint PCM16 ring deadline alias_sets=%0d bulk=%0d frames=%0d DSP read=%0d write=%0d ring prefetch=%0d hit=%0d worst=%0d bulk retired=%0d simultaneous exact-half snoops=%0d DSP/group overlap=%0d",
                             alias_sets,bulk_pressure,frames,reads,writes,ring_prefetches,ring_hits,worst,
                             bulk_groups,overlapping_snoops,bulk_overlaps);
                end
                $finish;
            end
        end
    end
`endif
    // Capacity measurement. Nothing here stops the run early. A sample
    // period that publishes no PCM is counted as dropped, with its cause:
    // the mixer was still busy at the tick, or the mixer ran but the wet
    // join refused the frame because the previous one had not published.
    // The first WARM periods (cold caches) are reported separately.
    localparam int WARM=4;
    function automatic int expected_pcm(input int frame);
        int total;
        total=0;
        for(int i=0;i<active_voices;i++)
            total+=(sample_value(i,frame)>>>1)+(sample_value(i,frame+1)>>>1);
        return total;
    endfunction
    int m_cycle,ticks,mix_frames,mix_start,mix_worst,mix_cold;
    int published,published_cold,mixer_busy,join_refused,deferred;
    int stall,stall_worst,stall_run,stall_run_worst,admit_start,publish_worst,publish_cold;
    int pcm_matched,pcm_wrong,bridge_hits,bridge_reads,bridge_writes,dsp_reads,dsp_writes;
    int local_hits,next_line_fetches;
`ifdef FES_WAVE_NEXT_LINE
    wire [31:0] look_issues=0,look_hits=0;
    wire next_line_issue=service.started && service.prefetch_offer;
    localparam bit NEXT_LINE=1;
`else
    wire [31:0] look_issues=service.prefetch_issues,look_hits=service.prefetch_hits;
    wire next_line_issue=0;
    localparam bit NEXT_LINE=0;
`endif
    bit mix_scored,admit_scored;
    wire mix_idle=`MIX.state==0;
    wire scored=ticks>WARM;
    always @(posedge clk) if(checking && measure) begin
        m_cycle++;
        if(service.bridge.host_state==3'd1) begin
            if(service.bridge.saved_write) bridge_writes++;
            else if(service.bridge.hit) bridge_hits++;
            else bridge_reads++;
        end
        if(local_voice_ready && voice_demand) local_hits++;
        if(next_line_issue) next_line_fetches++;
        if(`DSP.wave_valid && `DSP.wave_ready) begin
            if(`DSP.wave_write) dsp_writes++; else dsp_reads++;
        end
        if(`MIX.wave_valid && !`MIX.wave_ready) begin
            stall++; stall_run++;
            if(scored && stall_run>stall_run_worst) stall_run_worst=stall_run;
        end else stall_run=0;
        if(`MIX.sample_tick) begin
            ticks++;
            if(ticks==WARM+ticks_arg+1) begin
                $display("MEASURE next_line=%0d next_line_fetches=%0d look=%0d voices=%0d stagger=%0d spread=%0d alias_sets=%0d dsp=%0s period=%0d ticks=%0d published=%0d dropped=%0d mixer_busy=%0d join_refused=%0d deferred=%0d mix_worst=%0d publish_worst=%0d stall_worst=%0d stall_run_worst=%0d cold_dropped=%0d mix_cold=%0d publish_cold=%0d pcm_ok=%0d pcm_wrong=%0d sticky_pcm=%0d sticky_dry=%0d sticky_bank=%0d sticky_join=%0d sticky_wet=%0d fault=%0d violations=%0d bridge_reads=%0d bridge_hits=%0d bridge_writes=%0d look_issues=%0d look_hits=%0d local_hits=%0d dsp_reads=%0d dsp_writes=%0d",
                    NEXT_LINE,next_line_fetches,look_on && !NEXT_LINE,active_voices,stagger,spread,alias_sets,
                    dsp_stores ? "stores16" : ring_traffic ? "read12store4" : "none",
                    DEADLINE,ticks_arg,published,ticks_arg-published,mixer_busy,join_refused,deferred,
                    mix_worst,publish_worst,stall_worst,stall_run_worst,
                    WARM-published_cold,mix_cold,publish_cold,pcm_matched,pcm_wrong,
                    pcm_overrun,audio.dry_overrun,audio.wet_audio.bank_overrun,audio.wet_audio.join_overrun,
                    wet_overrun,wet_fault,violations,bridge_reads,bridge_hits,bridge_writes,
                    look_issues,look_hits,local_hits,dsp_reads,dsp_writes);
                $finish;
            end
            if(mix_idle) begin
                mix_start=m_cycle; stall=0; mix_frames++; mix_scored=ticks>WARM;
                if(audio.wet_audio.admit_frame) begin admit_start=m_cycle; admit_scored=ticks>WARM; end
                else if(audio.wet_audio.defer_frame) deferred++;
                else if(ticks>WARM) join_refused++;
            end else if(ticks>WARM) mixer_busy++;
        end
        if(`MIX.pcm_valid) begin
            int length;
            length=m_cycle-mix_start;
            if(!mix_scored) begin if(length>mix_cold) mix_cold=length; end
            else begin
                if(length>mix_worst) mix_worst=length;
                if(stall>stall_worst) stall_worst=stall;
            end
        end
        if(pcm_valid) begin
            bit found;
            int length;
            length=m_cycle-admit_start;
            if(scored) published++; else published_cold++;
            if(!admit_scored) begin if(length>publish_cold) publish_cold=length; end
            else if(length>publish_worst) publish_worst=length;
            // A dropped tick skips no wave data, so every published sample
            // must still be one of the mixed frames, in order.
            found=0;
            for(int k=pcm_matched+pcm_wrong;k<mix_frames && !found;k++)
                if(pcm_left==16'(expected_pcm(k)) && pcm_right==16'(expected_pcm(k))) found=1;
            if(found) pcm_matched++; else pcm_wrong++;
        end
    end
    initial begin
        #2000000000;
        if(!measure) $fatal(1,"PCM16 boundary watchdog");
        #(64'd30000000*64'(ticks_arg));
        $fatal(1,"capacity measurement watchdog");
    end
    `undef MIX
    `undef DSP
endmodule
