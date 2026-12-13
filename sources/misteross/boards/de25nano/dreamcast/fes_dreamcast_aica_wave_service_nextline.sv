// Wave service without the speculative lookahead. Sim-only prototype: no
// build profile stages this file. Every read is a demand read through the
// store queue and the bridge's 128-line cache. The one predictor left is a
// next-line prefetch: when the mixer reads the second half of a 16-byte
// line, the following line is fetched into the bridge cache while the
// bridge is otherwise idle. One pending line per voice slot, no CAM.
module fes_dreamcast_aica_wave_service_nextline (
    input logic clk,sdram_clk,bridge_reset,sdram_reset,
    input logic audio_reset,
    input logic combine_enable,g2_valid,g2_pio,g2_write,g2_last,g2_abort,
    input logic [28:0] g2_address,
    input logic [3:0] g2_mask,
    input logic [31:0] g2_wdata,
    output logic group_route,group_ready,external_wave_invalidate,g2_retire_pending,g2_retired,
    output logic audio_muted,powered_reset_ack,
    input logic store_enable,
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
    input logic voice_begin,
    input logic [5:0] voice_slot,
    input logic [1:0] wave_owner,
    input logic wave_voice_owned,
    input logic phy_initialized,
    output logic req_valid,req_write,
    output logic [22:0] req_addr,
    output logic [127:0] req_wdata,
    output logic [15:0] req_be,
    input logic req_ready,rd_valid,wr_ack,phy_busy,
    input logic [127:0] rd_data
);
    wire store_quiescent,group_busy,direct_owner_live;
    wire hard_reset=bridge_reset||sdram_reset;
    (* preserve,dont_merge *) logic [1:0] fab_rst=2'b11,sd_rst=2'b11;
    wire transport_fab=hard_reset||fab_rst[1];
    wire transport_sd=hard_reset||sd_rst[1];
    logic reset_pending;
    assign audio_muted=audio_reset||reset_pending;
    assign powered_reset_ack=audio_muted && store_quiescent && !group_busy;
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
    assign idle=store_quiescent&&!group_busy&&!transport_fab;
    wire br_done;
    wire [31:0] br_data;
    wire group_accept,group_retire;
    wire [16:0] group_accept_line,group_retire_line;
    wire group_probe_conflict,group_probe_hit;
    wire [31:0] group_read_data;
    wire group_forward=group_probe_hit && valid && !write && !audio_muted && !direct_owner_live;
    logic loader_owner;
    // Next-line prefetch. A request owns the bridge like the loader does,
    // so the store queue never sees its start, completion or busy time.
    // It yields to every architectural request, to queued stores on its
    // line, and to G2 groups, which are written past the bridge.
    logic [63:0] pending;
    (* ramstyle = "MLAB,no_rw_check" *) logic [16:0] next_line[64];
    logic [5:0] scan,pick_slot;
    logic [16:0] pick_line;
    logic pick_valid,prefetch_owner;
    wire pick_queued;
    wire voice_read=!loader_owner && valid && !write && wave_voice_owned && wave_owner==2'd2 && done;
    wire arm=voice_read && word_address[3] && !audio_muted;
    wire store_valid;
    // A miss holds the serial bridge for about 47 clocks, longer than the
    // gap between two voices, so prefetch only after the mixer's last slot.
    logic mixing,last_slot;
    always_ff @(posedge clk) begin
        if(transport_fab || audio_muted)begin mixing<=0;last_slot<=0;end
        else if(voice_begin)begin mixing<=1;last_slot<=0;end
        else if(&voice_slot)last_slot<=1;
        else if(last_slot)mixing<=0;
    end
    wire prefetch_offer=pick_valid && !mixing && !store_valid && !loader_valid && !loader_owner && !audio_muted &&
                        !group_busy && !g2_valid && !pick_queued && bridge_idle && !transport_fab;
    always_ff @(posedge clk) begin
        if(arm)next_line[voice_slot]<=word_address[20:4]+17'd1;
        if(transport_fab || audio_muted)begin pending<=0;pick_valid<=0;scan<=0;end
        else begin
            if(arm)pending[voice_slot]<=1;
            if(pick_valid)begin
                // A newer read on this slot replaces the planned line.
                if((started && prefetch_offer) || (arm && voice_slot==pick_slot))pick_valid<=0;
            end else begin
                scan<=scan+1'b1;
                if(pending[scan] && !(arm && voice_slot==scan))begin
                    pick_valid<=1;pick_slot<=scan;pick_line<=next_line[scan];pending[scan]<=0;
                end
            end
        end
        if(transport_fab)prefetch_owner<=0;
        else if(br_done)prefetch_owner<=0;
        else if(started)prefetch_owner<=prefetch_offer;
    end
    wire bridge_free=bridge_idle && !loader_owner && !prefetch_owner;
    wire store_write,store_no_fill,store_snoop;
    wire [20:2] store_word,store_snoop_word;
    wire [3:0] store_mask,store_occupancy,store_max;
    wire [31:0] store_wdata,store_posts,store_drains,store_forwards,store_barriers;
    wire arch_done;
    wire [31:0] arch_rdata;
    wire loader_offer=loader_valid && store_quiescent && !group_busy && audio_muted;
    always_ff @(posedge clk) begin
        if(transport_fab)loader_owner<=0;
        else if(br_done)loader_owner<=0;
        else if(started)loader_owner<=loader_offer;
    end
    assign loader_started=started&&loader_offer;
    assign loader_done=br_done&&loader_owner;
    assign loader_rdata=br_data;
    assign done=!loader_owner && (group_forward || arch_done);
    assign rdata=group_forward?group_read_data:arch_rdata;
    fes_aica_wave_store_queue storeq(.clk,
      .voice_line(pick_line),.voice_line_conflict(pick_queued),
      .reset(transport_fab),.soft_reset(audio_muted),.quiescent(store_quiescent),.direct_owner_live,.enable(store_enable),
      .valid(valid&&!loader_owner&&(!group_busy || (!write&&!group_probe_conflict&&!group_forward))),.write,.dsp_owner(wave_owner==2'd3),
      .word_address,.mask,.wdata,.done(arch_done),.rdata(arch_rdata),
      .look_hit(1'b0),.look_wait(1'b0),.look_data(32'b0),.look_allowed(),
      .bridge_valid(store_valid),.bridge_write(store_write),.bridge_no_fill(store_no_fill),.bridge_word(store_word),
      .bridge_mask(store_mask),.bridge_wdata(store_wdata),
      .bridge_started(started&&!loader_offer&&!prefetch_offer),.bridge_done(br_done&&!loader_owner&&!prefetch_owner),
      .bridge_idle(bridge_free),.bridge_rdata(br_data),.snoop(store_snoop),.snoop_word(store_snoop_word),
      .posts(store_posts),.drains(store_drains),.forwards(store_forwards),.barriers(store_barriers),
      .occupancy(store_occupancy),.max_occupancy(store_max)
    );
    fes_dreamcast_wave_service_bridge bridge(
        .group_accept,.group_retire,.group_accept_line,.group_retire_line,
        .clk,.reset(transport_fab),.sdram_clk,.sdram_reset(transport_sd),
        .valid(loader_offer || store_valid || prefetch_offer),
        .write(loader_offer ? loader_write : store_write && !prefetch_offer),.no_fill(!loader_offer&&!prefetch_offer&&store_no_fill),
        .word_address(loader_offer ? loader_word : prefetch_offer ? {pick_line,2'b0} : store_word),
        .mask(loader_offer ? loader_mask : prefetch_offer ? 4'hf : store_mask),.wdata(loader_offer ? loader_data : store_wdata),
        .demand_fill(1'b0),.demand_fill_word(19'b0),.demand_fill_data(128'b0),
        .started,.done(br_done),.idle(bridge_idle),.initialized(bridge_initialized),.rdata(br_data),.phy_initialized(phy_initialized && !transport_sd),
        .req_valid(legacy_phy_valid),.req_write(legacy_phy_write),.req_addr(legacy_phy_addr),
        .req_wdata(legacy_phy_data),.req_be(legacy_phy_be),.req_ready(legacy_phy_ready),
        .rd_valid,.wr_ack,.phy_busy,.rd_data
    );
    wire legacy_phy_valid,legacy_phy_write,legacy_phy_ready;
    wire [22:0] legacy_phy_addr;
    wire [127:0] legacy_phy_data;
    wire [15:0] legacy_phy_be;
    logic bulk_active,bulk_seen_ack,bulk_offer,bulk_completion,legacy_blocked;
    // The aligned unit covering boot mailbox 0xf8 always stays word-ordered.
    wire eligible_start=!g2_pio&&g2_write&&!g2_last&&g2_mask==4'hf&&
                        g2_address[28:21]==8'h04&&g2_address[4:0]==0&&g2_address[20:5]!=16'h0007;
    assign group_route=combine_enable && !g2_pio && (group_busy||eligible_start);
    assign external_wave_invalidate=group_accept||group_retire;
    always_ff @(posedge clk) if(!transport_fab)assert(!(group_forward && arch_done));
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
