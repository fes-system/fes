// AICA endpoint. Wave RAM is supplied by the board. The guest, ARM and
// optional dry voice engine observe the same ordered RAM and registers.
module fes_aica_boot_wet #(parameter bit MIX_AUDIO = 0, WET_DSP = 0, WAVE_SERVICE = 0) (
    input  logic [31:0] cdda_sample,
    output logic cdda_tick,
    output logic voice_probe,
    output logic voice_demand,
    output logic [20:2] voice_word,
    output logic [5:0] voice_slot,
    output logic [63:0] voice_wanted,
    output logic [63:0] voice_playing,
    output logic voice_begin,
    output logic voice_save,
    output logic [15:0] voice_pos,
    output logic voice_held,
    output logic voice_cache_write,
    output logic voice_cache_invalidate,
    output logic voice_cfg,
    output logic [5:0] voice_cfg_slot,
    output logic voice_cfg_low,
    output logic [1:0] voice_cfg_mask,
    output logic [15:0] voice_cfg_data,
    output logic dsp_idle_hint,
    output logic dsp_active_hint,
    output logic dsp_cfg_hint,
    output logic [2:0] dsp_bank_hint,
    output logic [8:0] dsp_addr_hint,
    output logic [31:0] dsp_data_hint,
    output logic [19:0] dsp_base_hint,
    output logic [15:0] dsp_length_hint,
    output logic [15:0] dsp_dec_hint,
    output logic [1:0] wave_owner,
    output logic wave_voice_owned,
    output logic arm_store_pending,
    output logic [16:0] arm_store_line,
    output logic g2_store_pending,
    output logic [16:0] g2_store_line,
    output logic frame_start,
    output logic frame_terminal,
    input logic local_voice_ready,
    input logic [31:0] local_voice_data,
    input logic g2_dma_allow,external_wave_invalidate,
    input  logic        clk, reset,
    input  logic        g2_valid, g2_pio, g2_write,
    input  logic [28:0] g2_address,
    input  logic [3:0]  g2_mask,
    input  logic [31:0] g2_wdata,
    output logic        g2_selected, g2_ready,
    output logic [31:0] g2_rdata,
    output logic        wave_valid, wave_write,
    output logic [20:2] wave_word,
    output logic [3:0]  wave_mask,
    output logic [31:0] wave_wdata,
    input  logic        wave_ready,
    input  logic [31:0] wave_rdata,
    output logic        main_irq, arm_reset, arm_fault,
    output logic [31:0] arm_pc, arm_fault_op, arm_mailbox,
    output logic        pcm_valid, pcm_overrun,
`ifdef FES_WET_OBSERVE
    output logic        wet_ready, wet_done, wet_fault, wet_overrun,
    output logic [15:0] wet_ef0,
`endif
    output logic signed [15:0] pcm_left, pcm_right
);
    typedef enum logic [2:0] {CLEAR, IDLE, REGISTERS, WAVE, REPLY, MIX_WAVE, DSP_REG} state_t;
    state_t state;
`ifndef FES_WET_OBSERVE
    logic wet_ready, wet_done, wet_fault, wet_overrun;
    logic [15:0] wet_ef0;
`endif
    logic arm_fiq, arm_valid, arm_write, arm_ready;
    logic [23:0] arm_address;
    logic [1:0] arm_size;
    logic [31:0] arm_wdata;
    logic arm_owner, last_arm;
    logic write_access;
    logic [20:0] access_address;
    logic [1:0] arm_access_size;
    logic [3:0] lanes;
    logic [31:0] data;
    logic [31:0] response;
    logic io_selected;
    logic [15:0] io_rdata;
    logic [12:0] clear_word;
    localparam int SCRATCH_BITS = WET ? 12 : 13;
    (* ramstyle = "M20K, no_rw_check" *) logic [7:0] regs_lo [0:(1<<SCRATCH_BITS)-1], regs_hi [0:(1<<SCRATCH_BITS)-1];
    logic [15:0] scratch_read;
    logic scratch_key_sel, scratch_key_val;
    logic scratch_reply;
    logic reply_wave;
    logic sample_tick, mixer_request;
    logic [1:0][15:0] exts;
    logic [15:0] audio_control;
    logic [20:2] mixer_word;
    logic last_mixer;
    logic mixer_reg_selected, key_read;
    logic [15:0] mixer_reg_data;
    // Bits 22:21 are AICA wave/RAM mirror bits on the ARM bus.
    wire unused_arm_mirror = |arm_address[22:21];
    wire g2_wave = g2_address[28:21] == 8'h04;
    assign g2_selected = g2_wave || (g2_pio && g2_address[28:15] == 14'h00e0);
    wire g2_request = g2_valid && g2_selected && (!WAVE_SERVICE || g2_pio || g2_dma_allow);
    wire select_arm = arm_valid && (!g2_request || !last_arm);
    wire accept_local_voice = WAVE_SERVICE && local_voice_ready && voice_demand;
    wire select_mixer = mixer_request && !accept_local_voice && (!(arm_valid || g2_request) || !last_mixer);

    // Wave word accesses align down and rotate ARM loads. Halfwords in
    // wave RAM align down, while AICA I/O observes the selected byte lanes.
    wire arm_word_io = arm_address[23] && arm_size == 2;
    wire [1:0] arm_lane = arm_size == 2 ? 2'b0 :
                          arm_size == 1 && !arm_address[23] ? {arm_address[1], 1'b0} : arm_address[1:0];
    wire [3:0] arm_lanes = (arm_size == 0 ? 4'b0001 : arm_size == 1 || arm_word_io ? 4'b0011 : 4'b1111) << arm_lane;
    wire [31:0] arm_data = arm_wdata << {arm_lane, 3'b000};
    wire [1:0] read_lane = arm_access_size == 1 && reply_wave ?
                               {access_address[1], 1'b0} : access_address[1:0];
    wire [15:0] scratch_out = {scratch_read[15], scratch_key_sel ? scratch_key_val : scratch_read[14], scratch_read[13:0]};
    wire [31:0] reply_data = scratch_reply ? {16'b0, scratch_out} : response;
    wire [31:0] rotated = 32'({reply_wave ? reply_data : 32'b0, reply_data} >> {read_lane, 3'b0});
    wire [31:0] arm_rdata = arm_access_size == 0 ? {24'b0, rotated[7:0]} :
                            arm_access_size == 1 || !reply_wave ? {16'b0, rotated[15:0]} : rotated;
    assign arm_ready = !reset && state == REPLY && arm_owner;
    assign g2_ready = !reset && state == REPLY && !arm_owner;
    assign g2_rdata = reply_data;

    fes_aica_arm_boot cpu (
        .clk, .reset(reset || arm_reset), .fiq(arm_fiq), .valid(arm_valid), .write(arm_write),
        .address(arm_address), .size(arm_size), .wdata(arm_wdata), .ready(arm_ready),
        .rdata(arm_rdata), .pc(arm_pc), .fault_op(arm_fault_op), .fault(arm_fault)
    );

    fes_aica_boot_io control (
        .clk, .reset, .valid(state == REGISTERS), .arm(arm_owner), .write(write_access),
        .offset({access_address[14:2], 2'b0}), .byte_enable(lanes[1:0]), .wdata(data[15:0]),
        .selected(io_selected), .rdata(io_rdata), .arm_reset, .arm_fiq, .main_irq, .sample_tick, .audio_control
    );

    localparam bit WET = WET_DSP && MIX_AUDIO;
    assign voice_word = mixer_word;
    assign voice_demand = mixer_request;
    assign wave_voice_owned = state == MIX_WAVE;
    assign arm_store_pending = arm_valid && arm_write && !arm_address[23];
    assign arm_store_line = arm_address[20:4];
    assign g2_store_pending = g2_valid && g2_write && g2_wave;
    assign g2_store_line = g2_address[20:4];
    // With the external service, its store queue reports the committed
    // write together with invalidations from the G2 combiner. A local
    // cache lookup never contributes to this decision.
    assign voice_cache_invalidate = WAVE_SERVICE ? external_wave_invalidate : committed_snoop;
`ifdef VERILATOR
    always_ff @(posedge clk)
        if (WET && WAVE_SERVICE && !reset && committed_snoop) assert(external_wave_invalidate);
`endif

    wire audio_wave_valid = !reset && (state == WAVE || state == MIX_WAVE);
    wire audio_wave_write = state != MIX_WAVE && write_access;
    wire [20:2] audio_wave_word = state == MIX_WAVE ? mixer_word : access_address[20:2];
    wire [3:0] audio_wave_mask = state == MIX_WAVE ? 4'hf : lanes;
    logic audio_wave_ready, committed_snoop;
    logic [20:2] snoop_word;
    logic dsp_req_ready, dsp_reg_reply;
    logic [15:0] dsp_reg_data;
    logic wet_begin, wet_prefetch, wet_accumulate, wet_finish;
    logic [3:0] wet_lane;
    logic signed [19:0] wet_send;
    logic dry_pcm_valid, dry_overrun;
    logic signed [15:0] dry_pcm_l,dry_pcm_r;
    logic signed [22:0] dry_pre_l,dry_pre_r;
    logic [15:0] dry_master;
    wire [14:0] dsp_offset = {access_address[14:2],2'b0};
    wire dsp_selected = WET && (dsp_offset == 15'h2804 ||
        dsp_offset >= 15'h3000 && dsp_offset < 15'h3300 ||
        dsp_offset >= 15'h3400 && dsp_offset < 15'h3c00 ||
        // All DSP state windows, including split MIXS, share the adapter.
        dsp_offset >= 15'h4000 && dsp_offset < 15'h45c0);
    if(WET) begin : wet_audio
        logic dsp_wave_valid, dsp_wave_write;
        logic [20:1] dsp_wave_addr;
        logic [15:0] dsp_wave_data;
        logic busy, owner_dsp, next_prefer_dsp;
        wire take_dsp = busy ? owner_dsp :
                 dsp_wave_valid && (!audio_wave_valid || next_prefer_dsp);
        assign wave_owner = take_dsp ? 2'd3 : state == MIX_WAVE ? 2'd2 : arm_owner ? 2'd0 : 2'd1;
        assign dsp_active_hint = prog_enabled;
        // Diagnostic scheduler/debug only: terminal includes fault retirement.
        assign frame_start = wet_begin;
        assign frame_terminal = pcm_valid || unsupported || pcm_overrun;
        wire dsp_wave_ack = wave_ready && take_dsp;
        assign audio_wave_ready = wave_ready && !take_dsp;
        assign wave_valid = take_dsp ? dsp_wave_valid : audio_wave_valid;
        assign wave_write = take_dsp ? dsp_wave_write : audio_wave_write;
        assign wave_word = take_dsp ? dsp_wave_addr[20:2] : audio_wave_word;
        assign wave_mask = take_dsp ? dsp_wave_addr[1] ? 4'b1100 : 4'b0011 : audio_wave_mask;
        assign wave_wdata = take_dsp ? {2{dsp_wave_data}} : data;
        assign committed_snoop = !reset && wave_valid && wave_ready && wave_write;
        assign snoop_word = wave_word;
        always_ff @(posedge clk) begin
            if(reset) begin busy<=0; owner_dsp<=0; next_prefer_dsp<=0; end
            else if(wave_valid) begin
                busy<=!wave_ready;
                owner_dsp<=take_dsp;
                if(wave_ready) next_prefer_dsp<=!take_dsp;
            end
        end
        logic [2:0] init_bank;
        logic [8:0] init_addr;
        logic [31:0] init_data;
        logic init_we, reg_fault, unsupported, prog_enabled;
        logic bank_overrun,dsp_sample_ready,join_overrun,observe_overrun;
        logic frame_wet,frame_drop,pcm_drop,finish_held,held_wet,pending,deferred_begin;
        logic mix_ready,mix_valid;
        logic signed [15:0] wet_l,wet_r;
        logic signed [22:0] direct_q_l,direct_q_r;
        logic [3:0] master_mvol_q;
        logic master_mono_q,master_dac18_q;
        logic [1:0][15:0] held_exts;
        logic [15:0][8:0] wet_routes,frame_routes;
        // Seal the completed writer epoch and its PCM metadata. A software
        // access owns the shared DSP config port until it replies (including
        // reads). Only pulse MIXS publish on a real acceptance cycle.
        wire admit_frame = !finish_held && !pending && mix_ready;
        // A passive epoch can be held by the last MMIO transaction when
        // the next sample starts. Open its successor once the bank rotates,
        // before the mixer produces its first lane operation.
        wire defer_frame = finish_held && !held_wet && !pending && mix_ready;
        wire writer_needed = wet_prefetch || wet_accumulate || wet_finish;
        wire open_deferred = deferred_begin && admit_frame && !writer_needed;
        wire publish = finish_held && dsp_sample_ready && (!held_wet || prog_enabled) && !unsupported;
        wire join_now=wet_done && pending && mix_ready && !unsupported;
        assign wet_overrun=bank_overrun || join_overrun || observe_overrun || unsupported;
        assign pcm_overrun=dry_overrun || bank_overrun || join_overrun || unsupported;
        wire dry_only= dry_pcm_valid && !frame_wet && !pcm_drop;
        assign pcm_valid=mix_valid || dry_only;
        assign pcm_left=mix_valid ? wet_l : dry_pcm_l;
        assign pcm_right=mix_valid ? wet_r : dry_pcm_r;
        aica_wet_pcm output_mix(
            .clk,.reset,.start(join_now),.direct_l(32'(direct_q_l)),.direct_r(32'(direct_q_r)),
            .efreg,.routes(frame_routes),.mvol(master_mvol_q),.mono(master_mono_q),.dac18(master_dac18_q),
            .ready(mix_ready),.valid(mix_valid),.left(wet_l),.right(wet_r));
        always_ff @(posedge clk) begin
            if(reset) begin
                wet_routes<='0;frame_routes<='0;held_exts<='0;
                frame_wet<=0;frame_drop<=0;pcm_drop<=0;finish_held<=0;held_wet<=0;
                pending<=0;deferred_begin<=0;join_overrun<=0;observe_overrun<=0;
                direct_q_l<=0;direct_q_r<=0;master_mvol_q<=0;master_mono_q<=0;master_dac18_q<=0;
            end else begin
                if(state==REGISTERS && write_access && dsp_offset>=15'h2000 && dsp_offset<15'h2040) begin
                    if(lanes[0]) wet_routes[dsp_offset[5:2]][4:0]<=data[4:0];
                    if(lanes[1]) wet_routes[dsp_offset[5:2]][8:5]<=data[11:8];
                end
                if(wet_begin) begin
                    frame_wet<=prog_enabled;
                    if(admit_frame || defer_frame) frame_routes<=wet_routes;
                    deferred_begin<=defer_frame;
                    frame_drop<=!admit_frame && !defer_frame;
                    pcm_drop<=!admit_frame && !defer_frame;
                    if(!admit_frame && !defer_frame) join_overrun<=1;
                end
                if(open_deferred) deferred_begin<=0;
                if(deferred_begin && writer_needed) begin
                    deferred_begin<=0;
                    frame_drop<=1;
                    if(frame_wet) join_overrun<=1;
                    else observe_overrun<=1;
                end
                if(wet_finish && !frame_drop && !deferred_begin) begin
                    if((!frame_wet || prog_enabled) && !unsupported) begin
                        finish_held<=1;
                        held_wet<=frame_wet;
                        direct_q_l<=dry_pre_l;direct_q_r<=dry_pre_r;
                        master_mvol_q<=dry_master[3:0];master_mono_q<=dry_master[15];master_dac18_q<=dry_master[8];
                        held_exts<=exts;
                    end else join_overrun<=1;
                end
                if(publish) begin
                    finish_held<=0;
                    pending<=held_wet;
                end else if(finish_held && ((held_wet && !prog_enabled) || unsupported)) begin
                    finish_held<=0;
                    join_overrun<=1;
                end
                if(pending && (wet_done || unsupported)) begin
                    pending<=0;
                    if(!join_now) join_overrun<=1;
                end
            end
        end
        logic [31:0] unused_init_read;
        logic [15:0][15:0] efreg;
        always_comb begin
            init_we = state == CLEAR && clear_word < 13'd887;
            init_bank = 3'd0;
            init_addr = clear_word[8:0];
            init_data = 32'd0;
            if (!clear_word[9]) begin
                init_bank = 3'd0;
                init_addr = clear_word[8:0];
            end else if (clear_word[8:7] == 2'b00) begin
                init_bank = 3'd1;
                init_addr = {2'b0, clear_word[6:0]};
            end else if (clear_word[8:6] == 3'b010) begin
                init_bank = 3'd2;
                init_addr = {3'b0, clear_word[5:0]};
            end else if (clear_word[8:6] == 3'b011 || clear_word[8:6] == 3'b100) begin
                init_bank = 3'd3;
                init_addr = {2'b0, ~clear_word[6], clear_word[5:0]};
            end else if (clear_word[8:5] == 4'b1010) begin
                init_bank = 3'd4;
                init_addr = {4'b0, clear_word[4:0]};
            end else if (clear_word[8:2] == 7'b1011000) begin
                init_bank = 3'd5;
                init_addr = {7'b0, clear_word[1:0]};
            end else if (clear_word[8:2] >= 7'b1011001 && clear_word[8:2] <= 7'b1011100) begin
                init_bank = 3'd6;
                init_addr = {5'b0, clear_word[3:2] - 2'd1, clear_word[1:0]};
            end else begin
                init_bank = 3'd7;
                init_addr = {7'b0, clear_word[1:0]};
                if (clear_word[1:0] == 2'd1) init_data = 32'h7fff;
                else if (clear_word[1:0] == 2'd2) init_data = 32'd1;
            end
        end
        assign wet_ef0=efreg[0];
        assign wet_ready=state!=CLEAR;
        assign wet_fault=unsupported || (dsp_reg_reply && reg_fault);
        observed_aica_dsp effect(
            .clk,.reset,.host_valid(state==REGISTERS && dsp_selected && !reset),
            .host_write(write_access),.host_address(dsp_offset),.host_mask(lanes[1:0]),
            .host_data(data[15:0]),.req_ready(dsp_req_ready),.reply(dsp_reg_reply),.fault(reg_fault),
            .host_rdata(dsp_reg_data),.program_enabled(prog_enabled),
            .dsp_idle_hint,.dsp_cfg_hint,.dsp_bank_hint,.dsp_addr_hint,.dsp_data_hint,.dsp_base_hint,.dsp_length_hint,.dsp_dec_hint,
            .cfg_we(init_we),.cfg_bank(init_bank),.cfg_addr(init_addr),.cfg_data(init_data),.cfg_rdata(unused_init_read),
            .sample_valid(publish),.sample_run_dsp(held_wet),.sample_ready(dsp_sample_ready),.sample_done(wet_done),.unsupported,
            .begin_frame((wet_begin && admit_frame) || open_deferred),
            .prefetch(wet_prefetch && !frame_drop && !deferred_begin),
            .accumulate(wet_accumulate && !frame_drop && !deferred_begin),
            .send_lane(wet_lane),.send(wet_send),.wet_overrun(bank_overrun),.exts(held_exts),.efreg,.mdec(),.observe_pc(),
            .wave_valid(dsp_wave_valid),.wave_write(dsp_wave_write),.wave_addr(dsp_wave_addr),
            .wave_wdata(dsp_wave_data),.wave_ready(dsp_wave_ack),
            .wave_rdata(dsp_wave_addr[1] ? wave_rdata[31:16] : wave_rdata[15:0]));
    end else begin : no_wet
        assign dsp_active_hint='0;
        assign frame_start='0;
        assign frame_terminal='0;
        assign dsp_idle_hint='0;
        assign dsp_cfg_hint='0;
        assign dsp_bank_hint='0;
        assign dsp_addr_hint='0;
        assign dsp_data_hint='0;
        assign dsp_base_hint='0;
        assign dsp_length_hint='0;
        assign dsp_dec_hint='0;
        assign wave_owner = state == MIX_WAVE ? 2'd2 : arm_owner ? 2'd0 : 2'd1;
        assign wave_valid=audio_wave_valid;assign wave_write=audio_wave_write;
        assign wave_word=audio_wave_word;assign wave_mask=audio_wave_mask;assign wave_wdata=data;
        assign audio_wave_ready=wave_ready;
        assign committed_snoop=state==WAVE && write_access && wave_ready;
        assign snoop_word=access_address[20:2];
        assign dsp_req_ready=0;assign dsp_reg_reply=0;assign dsp_reg_data=0;
        assign wet_ready=0;assign wet_done=0;assign wet_fault=0;assign wet_overrun=0;assign wet_ef0=0;
    end

    function automatic logic [15:0] scratch_mask(input logic [14:2] word);
        logic [14:0] offset;
        offset = {word, 2'b00};
        if (offset < 15'h2000) begin
            case (offset[6:2])
                0: return 16'h47ff;
                1, 2, 3, 7: return 16'hffff;
                4: return 16'hffdf;
                5: return 16'h7fff;
                6: return 16'h7bff;
                8: return 16'h00ff;
                9: return 16'h0f1f;
                10: return 16'hff7f;
                11, 12, 13, 14, 15: return 16'h1fff;
                16, 17: return 16'h1f1f;
                default: return 0;
            endcase
        end
        if (offset < 15'h2048) return 16'h0f1f;
        if (!WET) begin
            if (offset >= 15'h3000 && offset < 15'h3200) return 16'hfff8;
            if ((offset >= 15'h3200 && offset < 15'h3300) ||
                (offset >= 15'h3400 && offset < 15'h3c00)) return 16'hffff;
            if (offset >= 15'h4000 && offset < 15'h45c0) begin
                if (offset >= 15'h4580 || offset[2]) return 16'hffff;
                return offset >= 15'h4500 ? 16'h000f : 16'h00ff;
            end
        end
        return 0;
    endfunction

    wire [12:0] reg_word = access_address[14:2];
    wire [15:0] store_data = data[15:0] & scratch_mask(reg_word);
    if (MIX_AUDIO) begin : dry_audio
        logic cd_valid;
        logic signed [16:0] cd_left, cd_right;
        fes_aica_cdda external_audio (
            .clk, .reset, .start(cdda_tick), .samples(cdda_sample), .exts,
            .write(state == REGISTERS && write_access && reg_word[12:1] == 12'h408),
            .channel(reg_word[0]), .lanes(lanes[1:0]), .level(data[11:8]), .pan(data[4:0]),
            .valid(cd_valid), .left(cd_left), .right(cd_right)
        );
        logic cfg_read;
        logic [10:0] cfg_word;
        logic [5:0] monitor_slot;
        logic monitor_afsel;
        logic [15:0] monitor_status, monitor_position;
        always_comb begin
            mixer_reg_selected = 1;
            case (reg_word)
                13'h0a03: mixer_reg_data = {1'b0, monitor_afsel, monitor_slot, 8'b0};
                13'h0a04: mixer_reg_data = monitor_status;
                13'h0a05: mixer_reg_data = monitor_position;
                13'h1170, 13'h1171: mixer_reg_data = exts[reg_word[0]];
                default: begin mixer_reg_selected = 0; mixer_reg_data = 0; end
            endcase
        end
        always_ff @(posedge clk) begin
            if (reset) {monitor_afsel, monitor_slot} <= 0;
            else if (state == REGISTERS && write_access && reg_word == 13'h0a03 && lanes[1])
                {monitor_afsel, monitor_slot} <= data[14:8];
        end
        wire scratch_write = state == REGISTERS && !io_selected && !mixer_reg_selected && write_access;
        // The mixer reads words 0..10 from each 32-word slot. Mirror those
        // words without adding a read port to the full ARM/G2 register RAM.
        wire cfg_clear = !reset && state == CLEAR;
        wire [12:0] cfg_write_word = cfg_clear ? clear_word : reg_word;
        wire cfg_write = (cfg_clear || (scratch_write && !reset)) &&
                         cfg_write_word[12:11] == 0 && !cfg_write_word[4] && cfg_write_word[3:0] < 4'd11;
        wire [9:0] cfg_write_addr = {cfg_write_word[10:5], cfg_write_word[3:0]};
        wire [9:0] cfg_read_addr = {cfg_word[10:5], cfg_word[3:0]};
        wire [1:0] cfg_lanes = cfg_clear ? 2'b11 : lanes[1:0];
        wire [15:0] cfg_write_data = cfg_clear ? 16'b0 : store_data;
        logic [15:0] cfg_from_ram, cfg_forward_data;
        logic [1:0] cfg_forward_lane;
        wire [15:0] cfg_data;
        // A masked write cannot corrupt a read of the other byte, since
        // each lane has its own RAM. Explicit forwarding owns the colliding byte.
        for (genvar lane = 0; lane < 2; lane++) begin : cfg_byte
            (* ramstyle = "M20K, no_rw_check" *) logic [7:0] storage [0:1023];
            always_ff @(posedge clk) begin
                if (cfg_write && cfg_lanes[lane])
                    storage[cfg_write_addr] <= cfg_write_data[8*lane+:8];
                if (cfg_read)
                    cfg_from_ram[8*lane+:8] <= storage[cfg_read_addr];
            end
            assign cfg_data[8*lane+:8] = cfg_forward_lane[lane] ?
                        cfg_forward_data[8*lane+:8] : cfg_from_ram[8*lane+:8];
        end
        always_ff @(posedge clk) if (cfg_read) begin
            cfg_forward_lane <= scratch_write && !cfg_clear && reg_word == {2'b0, cfg_word} ? lanes[1:0] : 2'b0;
            cfg_forward_data <= store_data;
        end
        if(WET) begin : with_dsp_voice
        assign cdda_tick = wet_begin;
        assign voice_begin=wet_begin;
        assign voice_cfg=cfg_write && cfg_write_word[4:1]==0;
        assign voice_cfg_slot=cfg_write_word[10:5];
        assign voice_cfg_low=cfg_write_word[0];
        assign voice_cfg_mask=cfg_lanes;
        assign voice_cfg_data=cfg_write_data;
        wet_voice_mixer #(.WAVE_SERVICE(WAVE_SERVICE)) mixer (
            .cd_valid, .cd_left, .cd_right,
            .voice_probe, .voice_slot, .voice_wanted, .voice_playing, .voice_save, .voice_pos, .voice_held, .voice_cache_write,
            .clk, .reset, .sample_tick(sample_tick && state != CLEAR), .master(audio_control),
            .key_write(scratch_write && reg_word[12:11] == 0 && reg_word[4:0] == 0 && lanes[1]),
            .key_on(data[14]), .key_execute(data[15]), .key_slot(reg_word[10:5]),
            .key_read, .monitor_slot, .monitor_status, .monitor_position,
            .monitor_status_read(state == REGISTERS && !write_access && reg_word == 13'h0a04 && lanes[1]),
            .cfg_read, .cfg_word, .cfg_data,
            .wave_valid(mixer_request), .wave_word(mixer_word),
            .wave_ready(accept_local_voice || (state == MIX_WAVE && audio_wave_ready)),
            .wave_data(accept_local_voice ? local_voice_data : wave_rdata),
            .wave_write_done(voice_cache_invalidate), .wave_write_word(snoop_word),
            .begin_frame(wet_begin),.prefetch(wet_prefetch),.accumulate(wet_accumulate),
            .finish_frame(wet_finish),.send_lane(wet_lane),.send(wet_send),
            .pre_master_l(dry_pre_l),.pre_master_r(dry_pre_r),.frame_master(dry_master),
            .pcm_valid(dry_pcm_valid), .overrun(dry_overrun), .pcm_left(dry_pcm_l), .pcm_right(dry_pcm_r)
        );
        end else begin : stock_voice
        assign voice_begin='0;
        assign voice_cfg='0;
        assign voice_cfg_slot='0;
        assign voice_cfg_low='0;
        assign voice_cfg_mask='0;
        assign voice_cfg_data='0;
        assign voice_probe='0;
        assign voice_slot='0;
        assign voice_wanted='0;
        assign voice_playing='0;
        assign voice_save='0;
        assign voice_pos='0;
        assign voice_held='0;
        assign voice_cache_write='0;
        fes_aica_mixer mixer (
            .begin_frame(cdda_tick), .cd_valid, .cd_left, .cd_right,
            .clk, .reset, .sample_tick(sample_tick && state != CLEAR), .master(audio_control),
            .key_write(scratch_write && reg_word[12:11] == 0 && reg_word[4:0] == 0 && lanes[1]),
            .key_on(data[14]), .key_execute(data[15]), .key_slot(reg_word[10:5]),
            .key_read, .monitor_slot, .monitor_status, .monitor_position,
            .monitor_status_read(state == REGISTERS && !write_access && reg_word == 13'h0a04 && lanes[1]),
            .cfg_read, .cfg_word, .cfg_data,
            .wave_valid(mixer_request), .wave_word(mixer_word),
            .wave_ready(state == MIX_WAVE && wave_ready), .wave_data(wave_rdata),
            .wave_write_done(state == WAVE && write_access && wave_ready), .wave_write_word(access_address[20:2]),
            .pcm_valid, .overrun(pcm_overrun), .pcm_left, .pcm_right
        );
        end
    end else begin : headless_audio
        assign cdda_tick = 0;
        assign exts = 0;
        assign voice_begin='0;
        assign voice_cfg='0;
        assign voice_cfg_slot='0;
        assign voice_cfg_low='0;
        assign voice_cfg_mask='0;
        assign voice_cfg_data='0;
        assign voice_probe='0;
        assign voice_slot='0;
        assign voice_wanted='0;
        assign voice_playing='0;
        assign voice_save='0;
        assign voice_pos='0;
        assign voice_held='0;
        assign voice_cache_write='0;
        assign mixer_request = 1'b0;
        assign mixer_word = 0;
        assign pcm_valid = 1'b0;
        assign pcm_overrun = 1'b0;
        assign pcm_left = 0;
        assign pcm_right = 0;
        assign mixer_reg_selected = 1'b0;
        assign mixer_reg_data = 0;
        assign key_read = 0;
        wire unused = &{1'b0, sample_tick, audio_control, cdda_sample, exts};
    end

    always_ff @(posedge clk) begin
        if (!reset && state == CLEAR && (!WET || !clear_word[12])) begin
            regs_lo[clear_word[SCRATCH_BITS-1:0]] <= 0;
            regs_hi[clear_word[SCRATCH_BITS-1:0]] <= 0;
        end else if (!reset && state == REGISTERS && !dsp_selected && !io_selected && !mixer_reg_selected && write_access && (!WET || !reg_word[12])) begin
            if (lanes[0]) regs_lo[reg_word[SCRATCH_BITS-1:0]] <= store_data[7:0];
            if (lanes[1]) regs_hi[reg_word[SCRATCH_BITS-1:0]] <= store_data[15:8];
        end
        if (state == REGISTERS) begin
            scratch_read[7:0] <= regs_lo[reg_word[SCRATCH_BITS-1:0]];
            scratch_read[15:8] <= regs_hi[reg_word[SCRATCH_BITS-1:0]];
            scratch_key_sel <= MIX_AUDIO && reg_word[12:11] == 0 && reg_word[4:0] == 0;
            scratch_key_val <= key_read;
        end
    end

    // Stage only the offered CPU address in IDLE. If the mixer wins, its
    // own address drives MIX_WAVE and the CPU offer is not acknowledged.
    // The next actual CPU grant captures its then-current address again.
    // Keep ownership, masks and write data under the original arbitration.
    always_ff @(posedge clk) begin
        if (!reset && state == IDLE && (arm_valid || g2_request)) begin
            if (select_arm) access_address <= arm_address[20:0];
            else access_address <= g2_address[20:0];
        end
    end

    always_ff @(posedge clk) begin
        if (reset) begin
            state <= CLEAR;
            last_arm <= 0;
            last_mixer <= 0;
            clear_word <= 0;
            arm_mailbox <= 0;
        end else begin
            case (state)
                CLEAR: begin
                    clear_word <= clear_word + 13'd1;
                    if (&clear_word) state <= IDLE;
                end
                IDLE: if (select_mixer) begin
                    last_mixer <= 1;
                    state <= MIX_WAVE;
                end else if (arm_valid || g2_request) begin
                    last_mixer <= 0;
                    arm_owner <= select_arm;
                    last_arm <= select_arm;
                    if (select_arm) begin
                        arm_access_size <= arm_size;
                        write_access <= arm_write;
                        lanes <= arm_lanes;
                        data <= arm_data;
                        state <= arm_address[23] ? REGISTERS : WAVE;
                    end else begin
                        write_access <= g2_write;
                        lanes <= g2_mask;
                        data <= g2_wdata;
                        state <= g2_wave ? WAVE : REGISTERS;
                    end
                end
                REGISTERS: if(dsp_selected) begin
                    if(dsp_req_ready) state<=DSP_REG;
                end else begin
                    response <= {16'b0, mixer_reg_selected ? mixer_reg_data : io_rdata};
                    scratch_reply <= !io_selected && !mixer_reg_selected && !(WET && reg_word[12]);
                    reply_wave <= 0;
                    state <= REPLY;
                end
                DSP_REG: if(dsp_reg_reply) begin
                    response<={16'b0,dsp_reg_data};scratch_reply<=0;reply_wave<=0;state<=REPLY;
                end
                WAVE: if (audio_wave_ready) begin
                    if (write_access && wave_word == 19'h3e)
                        for (int mailbox_byte = 0; mailbox_byte < 4; mailbox_byte++)
                            if (lanes[mailbox_byte]) arm_mailbox[mailbox_byte*8+:8] <= data[mailbox_byte*8+:8];
                    response <= wave_rdata;
                    scratch_reply <= 0;
                    reply_wave <= 1;
                    state <= REPLY;
                end
                MIX_WAVE: if (audio_wave_ready) state <= IDLE;
                REPLY: state <= IDLE;
                default: state <= CLEAR;
            endcase
        end
    end
endmodule
