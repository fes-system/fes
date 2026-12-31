// Private diagnostic integration. No test hooks, no hierarchical taps.
module fes_dreamcast_aica_wave_service (
    input logic clk,sdram_clk,bridge_reset,sdram_reset,
    input logic audio_reset,
    input logic combine_enable,g2_valid,g2_pio,g2_write,g2_last,g2_abort,
    input logic [28:0] g2_address,
    input logic [3:0] g2_mask,
    input logic [31:0] g2_wdata,
    output logic group_route,group_ready,external_wave_invalidate,g2_retire_pending,g2_retired,
    output logic audio_muted,powered_reset_ack,
    input logic look_enable,store_enable,
    input logic valid,write,
    input logic [20:2] word_address,
    input logic [3:0] mask,
    input logic [31:0] wdata,
    output logic done,
    output logic [31:0] rdata,
    input logic loader_valid,loader_write,
    input logic [20:2] loader_word,
    input logic [3:0] loader_mask,
    input logic [31:0] loader_data,
    output logic loader_started,loader_done,
    output logic [31:0] loader_rdata,
    output logic idle,initialized,
    output logic local_voice_ready,
    output logic [31:0] local_voice_data,
    input logic voice_probe,
    input logic voice_demand,
    input logic [20:2] voice_word,
    input logic [5:0] voice_slot,
    input logic [63:0] voice_wanted,
    input logic [63:0] voice_playing,
    input logic voice_begin,
    input logic voice_save,
    input logic [15:0] voice_pos,
    input logic voice_held,
    input logic voice_cache_write,
    input logic voice_cache_invalidate,
    input logic voice_cfg,
    input logic [5:0] voice_cfg_slot,
    input logic voice_cfg_low,
    input logic [1:0] voice_cfg_mask,
    input logic [15:0] voice_cfg_data,
    input logic dsp_idle_hint,
    input logic dsp_active_hint,
    input logic dsp_cfg_hint,
    input logic [2:0] dsp_bank_hint,
    input logic [8:0] dsp_addr_hint,
    input logic [31:0] dsp_data_hint,
    input logic [19:0] dsp_base_hint,
    input logic [15:0] dsp_length_hint,
    input logic [15:0] dsp_dec_hint,
    input logic [1:0] wave_owner,
    input logic wave_voice_owned,
    input logic arm_store_pending,
    input logic [16:0] arm_store_line,
    input logic g2_store_pending,
    input logic [16:0] g2_store_line,
    input logic phy_initialized,
    output logic req_valid,req_write,
    output logic [22:0] req_addr,
    output logic [127:0] req_wdata,
    output logic [15:0] req_be,
    input logic req_ready,rd_valid,wr_ack,phy_busy,
    input logic [127:0] rd_data
);
    // Transport still commits writes through the demand bridge.
    localparam bit POST_DSP_STORES = 1'b0;
    wire store_quiescent,look_quiescent,group_busy,direct_owner_live;
    wire hard_reset=bridge_reset||sdram_reset;
    (* preserve,dont_merge *) logic [1:0] fab_rst=2'b11,sd_rst=2'b11;
    wire transport_fab=hard_reset||fab_rst[1];
    wire transport_sd=hard_reset||sd_rst[1];
    logic reset_pending;
    assign audio_muted=audio_reset||reset_pending;
    assign powered_reset_ack=audio_muted && store_quiescent && look_quiescent && !group_busy;
    always_ff @(posedge clk) begin
        if(transport_fab) reset_pending<=0;
        else if(audio_reset) reset_pending<=1;
        else if(powered_reset_ack) reset_pending<=0;
    end
    always_ff @(posedge clk or posedge hard_reset)
        if(hard_reset)fab_rst<=2'b11;else fab_rst<={fab_rst[0],1'b0};
    always_ff @(posedge sdram_clk or posedge hard_reset)
        if(hard_reset)sd_rst<=2'b11;else sd_rst<={sd_rst[0],1'b0};
    wire bridge_initialized,bridge_idle,started;
    assign initialized=!transport_fab&&bridge_initialized;
    assign idle=store_quiescent&&look_quiescent&&!group_busy&&!transport_fab;
    wire origin_ready,origin_valid,origin_write,origin_rd_valid,br_done;
    wire [22:0] origin_addr;
    wire [127:0] origin_wdata,origin_rd_data;
    wire [15:0] origin_be;
    wire [31:0] br_data,look_data;
    wire [127:0] accepted_fill_data;
    wire looked,look_wait,look_wait_raw;
    wire mixer_look,mixer_lookup_hit,bus_lookup_hit,queue_line_busy,local_line_busy;
    // Select the tag before loader, G2 and pending store checks. Only
    // global voice and valid DSP requests can consume a non-local lookup.
    // The full arbitration still gates want and local_voice_ready.
    wire bus_lookup=wave_voice_owned || (valid && wave_owner==2'd3);
    assign looked=bus_lookup && bus_lookup_hit;
    assign look_wait=bus_lookup && look_wait_raw;
    wire global_voice=valid && !write && wave_voice_owned && wave_owner==2'd2;
    // A local mixer read excludes either bus reader. Select the lane
    // with its tag, before resolving any pending G2 stores.
    wire [20:2] lookup_word=bus_lookup ? word_address : voice_word;
    wire [16:0] mixer_line=voice_word[20:4];
    assign local_line_busy=(valid && write && word_address[20:4]==mixer_line) ||
                           (arm_store_pending && arm_store_line==mixer_line) ||
                           (g2_store_pending && g2_store_line==mixer_line) || queue_line_busy;
    wire group_accept,group_retire;
    wire [16:0] group_accept_line,group_retire_line;
    wire group_probe_conflict,group_probe_hit,voice_group_conflict;
    wire [31:0] group_read_data;
    wire group_forward=group_probe_hit && valid && !write && !audio_muted && !direct_owner_live;
    logic loader_owner;
    assign mixer_look=look_enable && !loader_owner && !loader_valid && !audio_muted && !voice_group_conflict &&
                      !(valid&&wave_owner==2'd3) && !wave_voice_owned &&
                      voice_probe && !local_line_busy;
    assign local_voice_ready=voice_demand && mixer_lookup_hit;
    assign local_voice_data=look_data;
    wire [31:0] prefetch_issues,prefetch_hits,prefetch_snoops;
    wire store_valid,store_write,store_no_fill,look_allowed,look_fill,store_snoop;
    wire [20:2] store_word,store_snoop_word;
    wire [3:0] store_mask,store_occupancy,store_max;
    wire [31:0] store_wdata,store_posts,store_drains,store_forwards,store_barriers;
    wire arch_done,arch_write_done;
    wire [31:0] arch_rdata;
    wire loader_offer=loader_valid && store_quiescent && look_quiescent && !group_busy && audio_muted;
    always_ff @(posedge clk) begin
        if(transport_fab)loader_owner<=0;
        else if(br_done)loader_owner<=0;
        else if(started)loader_owner<=loader_offer;
    end
    // A loader offer already implies bridge valid. Qualify its grant
    // directly so the boot FSM need not wait for demand-hit arbitration.
    assign loader_started=loader_offer && initialized && bridge_idle;
    assign loader_done=br_done&&loader_owner;
    assign loader_rdata=br_data;
    assign done=!loader_owner && (group_forward || arch_done);
    assign rdata=group_forward?group_read_data:arch_rdata;
    fes_aica_wave_store_queue storeq(.clk,
      .voice_line(mixer_line),.voice_line_conflict(queue_line_busy),
      .reset(transport_fab),.soft_reset(audio_muted),.quiescent(store_quiescent),.direct_owner_live,.enable(POST_DSP_STORES && store_enable),
      .valid(valid&&!loader_owner&&(!group_busy || (!write&&!group_probe_conflict))),.write,.dsp_owner(wave_owner==2'd3),
      .word_address,.mask,.wdata,.done(arch_done),.write_done(arch_write_done),.rdata(arch_rdata),
      .look_hit(looked),.look_wait,.look_data,.look_allowed,.look_fill,
      .bridge_valid(store_valid),.bridge_write(store_write),.bridge_no_fill(store_no_fill),.bridge_word(store_word),
      .bridge_mask(store_mask),.bridge_wdata(store_wdata),
      .bridge_started(started&&!loader_offer),.bridge_done(br_done&&!loader_owner),
      .bridge_idle(bridge_idle&&!loader_owner),.bridge_rdata(br_data),.snoop(store_snoop),.snoop_word(store_snoop_word),
      .posts(store_posts),.drains(store_drains),.forwards(store_forwards),.barriers(store_barriers),
      .occupancy(store_occupancy),.max_occupancy(store_max)
    );
    fes_dreamcast_wave_service_bridge #(.INTEGRATED_SNOOPS(1)) bridge(
        .group_accept,.group_retire,.group_accept_line,.group_retire_line,
        .clk,.reset(transport_fab),.sdram_clk,.sdram_reset(transport_sd),
         .valid(loader_offer || store_valid),
        .write(loader_offer ? loader_write : store_write),.no_fill(!loader_offer&&store_no_fill),.word_address(loader_offer ? loader_word : store_word),
        .mask(loader_offer ? loader_mask : store_mask),.wdata(loader_offer ? loader_data : store_wdata),
        .demand_fill(look_fill&&bridge_idle&&!transport_fab&&!loader_offer&&!loader_owner),.demand_fill_word(word_address),.demand_fill_data(accepted_fill_data),
        .started,.done(br_done),.idle(bridge_idle),.initialized(bridge_initialized),.rdata(br_data),.phy_initialized(phy_initialized && !transport_sd),
        .req_valid(origin_valid),.req_write(origin_write),.req_addr(origin_addr),
        .req_wdata(origin_wdata),.req_be(origin_be),.req_ready(origin_ready),
        .rd_valid(origin_rd_valid),.wr_ack,.phy_busy,.rd_data(origin_rd_data)
    );
    wire legacy_phy_valid,legacy_phy_write,legacy_phy_ready;
    wire [22:0] legacy_phy_addr;
    wire [127:0] legacy_phy_data;
    wire [15:0] legacy_phy_be;
    logic bulk_active,bulk_seen_ack,bulk_offer,bulk_completion,legacy_blocked;
    fes_aica_wave_lookahead #(.INTEGRATED_SNOOPS(1), .DSP_RING_PREFETCH(1'b0)) look(
      .group_accept,.group_retire,.group_accept_line,.group_retire_line,
      .quiescent(look_quiescent),
      .clk,.sdram_clk,.audio_reset(audio_muted),.transport_reset(transport_fab),.transport_reset_sd(transport_sd),
      .sample_begin(voice_begin && look_enable),
      .wanted(voice_wanted),.playing(voice_playing),
      .cfg_write(voice_cfg),
      .cfg_slot(voice_cfg_slot),
      .cfg_sa_low(voice_cfg_low),
      .cfg_mask(voice_cfg_mask),.cfg_value(voice_cfg_data),
      .save(voice_save),
      .save_slot(voice_slot),
      .save_position(voice_pos),
      .save_held_key(voice_held),
      .local_want(mixer_look),.want(global_voice && look_allowed && look_enable),
      .dsp_want(wave_owner==2'd3 && look_allowed && look_enable),
      .dsp_idle(dsp_idle_hint),.dsp_program(dsp_active_hint),
      .dsp_cfg_we(dsp_cfg_hint),.dsp_cfg_bank(dsp_bank_hint),
      .dsp_cfg_addr(dsp_addr_hint),.dsp_cfg_data(dsp_data_hint),
      .dsp_pc(7'b0),.rbase(dsp_base_hint),
      .rlength(dsp_length_hint),.rdec(dsp_dec_hint),
      .demand_slot(voice_slot),
      .cached_write(voice_cache_write),
      .cached_invalidate(voice_cache_invalidate),
      .cached_word(voice_word),
      .demand_word(lookup_word),.committed_write(store_snoop),.committed_word(store_snoop_word),
      .local_hit(mixer_lookup_hit),.hit(bus_lookup_hit),.waiting(look_wait_raw),.data(look_data),.demand_fill_data(accepted_fill_data),
      .legacy_valid(origin_valid),.legacy_write(origin_write),.legacy_addr(origin_addr),
      .legacy_wdata(origin_wdata),.legacy_be(origin_be),.legacy_ready(origin_ready),
      .legacy_rd_valid(origin_rd_valid),.legacy_rd_data(origin_rd_data),
      .phy_valid(legacy_phy_valid),.phy_write(legacy_phy_write),.phy_addr(legacy_phy_addr),.phy_wdata(legacy_phy_data),
      .phy_be(legacy_phy_be),.phy_ready(legacy_phy_ready),.phy_rd_valid(rd_valid),.phy_rd_data(rd_data),
      .phy_wr_ack(wr_ack&&!bulk_active),.phy_busy,
      .issue_count(prefetch_issues),.hit_count(prefetch_hits),.snoop_count(prefetch_snoops)
    );

    // The aligned unit covering boot mailbox 0xf8 always stays word-ordered.
    wire eligible_start=!g2_pio&&g2_write&&!g2_last&&g2_mask==4'hf&&
                        g2_address[28:21]==8'h04&&g2_address[4:0]==0&&g2_address[20:5]!=16'h0007;
    assign group_route=combine_enable && !g2_pio && (group_busy||eligible_start);
    // The service owns both kinds of invalidation. Invalidate once at
    // architectural write acceptance, independently of a later drain.
    wire accepted_write=valid&&!loader_owner&&arch_write_done;
    assign external_wave_invalidate=group_accept||group_retire||accepted_write;
`ifdef VERILATOR
    always_ff @(posedge clk) begin
        assert(accepted_write==(!audio_muted&&valid&&write&&done));
        if(!audio_muted&&!transport_fab) begin
            assert(!(mixer_look&&bus_lookup));
            if(local_voice_ready) assert(lookup_word==voice_word);
            if(looked) assert(lookup_word==word_address);
        end
    end
`endif
    always_ff @(posedge clk) if(!transport_fab)assert(!(group_forward && arch_done));
    logic [15:0] group_footprint;
    always_ff @(posedge clk)if(group_accept&&!group_busy)group_footprint<=g2_address[20:5];
    assign voice_group_conflict=group_busy&&voice_word[20:5]==group_footprint;
    wire group_block_valid,group_block_taken,group_block_retired;
    wire [16:0] group_block_line;
    wire [15:0] group_block_mask;
    wire [127:0] group_block_data;
    assign g2_retire_pending=group_route&&group_ready&&g2_last;
    aica_g2_unit_combine #(.RETIRE_LAST(0)) group(
        .clk,.reset(transport_fab),.quiesce_req(audio_muted),.abort_unit(g2_abort),.quiesced(),.busy(group_busy),.unit_drained(g2_retired),
        .reserve_ok(store_quiescent&&!valid&&!loader_offer&&!loader_owner),
        .valid(g2_valid&&group_route),.pio(g2_pio),.write(g2_write),.last(g2_last),.address(g2_address),
        .mask(g2_mask),.data(g2_wdata),.ready(group_ready),.fallback(),.fallback_done(1'b0),
        .probe_word(word_address),.probe_mask(mask),.covered(),.forwarded(group_read_data),
        .probe_hit(group_probe_hit),.probe_conflict(group_probe_conflict),
        .block_valid(group_block_valid),.block_line(group_block_line),.block_mask(group_block_mask),
        .block_data(group_block_data),.block_taken(group_block_taken),.block_retired(group_block_retired),
        .acceptance_snoop(group_accept),.retirement_snoop(group_retire),
        .acceptance_line(group_accept_line),.retirement_line(group_retire_line),.accepted_words());
    wire fifo_full,fifo_empty;
    wire [160:0] bulk_packet;
    assign group_block_taken=group_block_valid&&!fifo_full;
    wire bulk_fire;
    fes_wave_dc_fifo #(.W(161),.AW(3)) bulk_writes(
        .wclk(clk),.rclk(sdram_clk),.wreset(transport_fab),.rreset(transport_sd),
        .push(group_block_taken),.wdata({group_block_line,group_block_mask,group_block_data}),
        .full(fifo_full),.pop(bulk_fire),.rdata(bulk_packet),.empty(fifo_empty));
    // Give legacy port traffic a burst of grants, then let an already
    // offered request and all in-flight PHY work finish before one bulk line.
    localparam logic [6:0] LEGACY_QUOTA = 7'd64;
    logic [6:0] legacy_grants;
    wire bulk_turn = !fifo_empty && !legacy_blocked && legacy_grants == LEGACY_QUOTA;
    wire use_bulk=bulk_offer||(!fifo_empty&&!legacy_blocked&&!phy_busy&&(!legacy_phy_valid||bulk_turn));
    assign req_valid=!transport_sd&&!bulk_active&&(use_bulk ? !fifo_empty : legacy_phy_valid&&!bulk_turn);
    assign req_write=use_bulk||legacy_phy_write;
    assign req_addr=use_bulk ? {6'b0,bulk_packet[160:144]} : legacy_phy_addr;
    assign req_wdata=use_bulk ? bulk_packet[127:0] : legacy_phy_data;
    assign req_be=use_bulk ? bulk_packet[143:128] : legacy_phy_be;
    assign legacy_phy_ready=!use_bulk&&!bulk_turn&&!bulk_active&&!transport_sd&&req_ready;
    assign bulk_fire=req_valid&&req_ready&&use_bulk;
    always_ff @(posedge sdram_clk) begin
        if(transport_sd)begin bulk_offer<=0;bulk_active<=0;bulk_seen_ack<=0;bulk_completion<=0;legacy_blocked<=0;legacy_grants<=0;end
        else begin
            if(req_valid)begin bulk_offer<=use_bulk&&!req_ready;legacy_blocked<=!use_bulk&&!req_ready;end
            if(fifo_empty || bulk_fire)legacy_grants<=0;
            else if(legacy_phy_ready&&legacy_phy_valid&&legacy_grants!=LEGACY_QUOTA)
                legacy_grants<=legacy_grants+1'b1;
            if(bulk_fire)begin bulk_active<=1;bulk_seen_ack<=0;end
            if(bulk_active&&wr_ack)bulk_seen_ack<=1;
            if(bulk_active&&bulk_seen_ack&&!phy_busy)begin bulk_active<=0;bulk_completion<=!bulk_completion;end
        end
    end
    (* preserve,dont_merge *) logic [2:0] bulk_completion_sync;
    always_ff @(posedge clk)
        if(transport_fab)bulk_completion_sync<=0;
        else bulk_completion_sync<={bulk_completion_sync[1:0],bulk_completion};
    assign group_block_retired=bulk_completion_sync[1]^bulk_completion_sync[2];
endmodule
