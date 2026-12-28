module fes_aica_wave_lookahead #(
    parameter bit INTEGRATED_SNOOPS=0,
    parameter bit DSP_RING_PREFETCH=1
)(
    input logic clk,sdram_clk,audio_reset,transport_reset,transport_reset_sd,sample_begin,
    input logic [63:0] wanted,playing,
    input logic cfg_write,
    input logic [5:0] cfg_slot,
    input logic cfg_sa_low,
    input logic [1:0] cfg_mask,
    input logic [15:0] cfg_value,
    input logic save,
    input logic [5:0] save_slot,
    input logic [15:0] save_position,
    input logic save_held_key,
    input logic local_want,want,dsp_want,dsp_idle,dsp_program,
    input logic dsp_cfg_we,
    input logic [2:0] dsp_cfg_bank,
    input logic [8:0] dsp_cfg_addr,
    input logic [31:0] dsp_cfg_data,
    input logic [6:0] dsp_pc,
    input logic [19:0] rbase,
    input logic [15:0] rlength,rdec,
    input logic [5:0] demand_slot,
    input logic cached_write,cached_invalidate,
    input logic [20:2] cached_word,
    input logic [20:2] demand_word,
    input logic group_accept,group_retire,
    input logic [16:0] group_accept_line,group_retire_line,
    input logic committed_write,
    input logic [20:2] committed_word,
    output logic local_hit,hit,waiting,
    output logic [31:0] data,
    output logic [127:0] demand_fill_data,
    input logic legacy_valid,legacy_write,
    input logic [22:0] legacy_addr,
    input logic [127:0] legacy_wdata,
    input logic [15:0] legacy_be,
    output logic legacy_ready,legacy_rd_valid,
    output logic [127:0] legacy_rd_data,
    output logic phy_valid,phy_write,
    output logic [22:0] phy_addr,
    output logic [127:0] phy_wdata,
    output logic [15:0] phy_be,
    input logic phy_ready,phy_rd_valid,
    input logic [127:0] phy_rd_data,
    input logic phy_wr_ack,phy_busy,
    output logic quiescent,
    output logic [31:0] issue_count,hit_count,snoop_count
);
    // Separate real single-write/single-scan mirrors. Only the address
    // deciding fields are duplicated. Main live demand retains its own RAMs.
    logic [15:0] cfg_control[64],cfg_low[64];
    logic [16:0] mirror_posheld[64];
    always_ff @(posedge clk) begin
        if(cfg_write && !audio_reset) begin
            if(cfg_sa_low) begin
                if(cfg_mask[0])cfg_low[cfg_slot][7:0]<=cfg_value[7:0];
                if(cfg_mask[1])cfg_low[cfg_slot][15:8]<=cfg_value[15:8];
            end else begin
                if(cfg_mask[0])cfg_control[cfg_slot][7:0]<=cfg_value[7:0];
                if(cfg_mask[1])cfg_control[cfg_slot][15:8]<=cfg_value[15:8];
            end
        end
        if(save && !audio_reset)mirror_posheld[save_slot]<={save_held_key,save_position};
    end

    logic [63:0] frame_keys,frame_playing;
    wire [63:0] frame_live=frame_keys|frame_playing;
    logic [15:0] valid,busy,poison;
    logic [16:0] line_tag[16];
    (* ramstyle = "M20K,no_rw_check" *) logic [127:0] line_data[16];
    logic [5:0] scan,desc_slot;
    // Hold the frame snapshot with this descriptor through backpressure
    // and a second-line request. Cache tags and snoops stay live.
    logic desc_key,desc_playing;
    wire desc_live=desc_key||desc_playing;
    logic scanning,present,second;
    logic [15:0] ctl_q,lo_q;
    logic [16:0] posheld_q;
    wire [15:0] position=desc_playing &&
                         !(desc_key && !posheld_q[16]) ? posheld_q[15:0] : 16'b0;
    wire [20:0] offset=ctl_q[8] ? {6'b0,position[15:1]} :
                       ctl_q[7] ? {5'b0,position} : {4'b0,position,1'b0};
    // A second PCM16 probe starts at byte 14 or 15 of the first line.
    // The offset is even, so its bit-zero carry is clear. Inject the
    // extra two bytes at bit one and let the 21-bit sum wrap normally.
    wire carry1=second || (lo_q[0] && offset[0]);
    wire [20:1] address_hi={ctl_q[4:0],lo_q[15:1]}+offset[20:1]+20'(carry1);
    wire [20:0] address={address_hi,lo_q[0]^offset[0]};
    wire [16:0] planned_line=address[20:4];
    // Speculate next PCM16 sample across a line boundary. A loop/runaway
    // invalidates only utility; exact actual address decides consumption.
    wire want_second=!second && ctl_q[8:7]==0 && address[3:0]>=14;
    logic ring_present;
    logic [16:0] ring_line;
    wire [16:0] wanted_line=demand_word[20:4];
    wire [16:0] changed_line=committed_word[20:4];
    // Integrated service serializes storeq writes against the active G2 unit.
    // G2 may accept and retire different halves of that same aligned unit.
    wire [15:0] snoop_upper = committed_write ? changed_line[16:1] :
                             group_accept ? group_accept_line[16:1] : group_retire_line[16:1];
    wire [1:0] snoop_halves =
        ({2{committed_write}} & (2'b01 << changed_line[0])) |
        ({2{group_accept}} & (2'b01 << group_accept_line[0])) |
        ({2{group_retire}} & (2'b01 << group_retire_line[0]));
    function automatic snoop_matches(input [16:0] line);
        if (INTEGRATED_SNOOPS)
            snoop_matches=(line[16:1]==snoop_upper) && snoop_halves[line[0]];
        else
            snoop_matches=(committed_write && changed_line==line) ||
                          (group_accept && group_accept_line==line) ||
                          (group_retire && group_retire_line==line);
    endfunction
    // Compare the demanded line before selecting any snoop address.
    // Keep the shared compact matcher for cache entries and enqueue poison.
    wire write_conflict=(committed_write && changed_line==wanted_line) ||
                        (group_accept && group_accept_line==wanted_line) ||
                        (group_retire && group_retire_line==wanted_line);
`ifndef SYNTHESIS
    if (INTEGRATED_SNOOPS) begin : snoop_contract
        always_ff @(posedge clk) if (!transport_reset) begin
            assert (!(committed_write && (group_accept || group_retire)));
            assert (!(group_accept && group_retire) || group_accept_line[16:1]==group_retire_line[16:1]);
            assert (write_conflict == snoop_matches(wanted_line));
        end
    end
`endif
    wire submit_full,submit_empty,result_full,result_empty;
    wire [20:0] req_packet;
    wire [131:0] result_packet;
    wire [3:0] result_slot=result_packet[131:128];
    logic voice_found,ring_found,lookup_hit,lookup_busy,have_free;
    logic [3:0] lookup_index,free_index,rr;
    logic [15:0] used,entry_voice;
    logic [5:0] entry_slot[16];
    wire [15:0] vacant_mask=~busy & ~valid;
    wire [15:0] recyclable_mask=~busy & used;
    wire [15:0] free_mask=(|vacant_mask) ? vacant_mask : recyclable_mask;
    wire [15:0] rotated=16'({free_mask,free_mask} >> rr);
    logic [3:0] free_offset;
    always_comb begin
        free_offset=0;
        for(int distance=15;distance>=0;distance--)
            if(rotated[distance])free_offset=4'(distance);
    end
    always_comb begin
        voice_found=0;ring_found=0;lookup_hit=0;lookup_busy=0;
        lookup_index=0;have_free=0;free_index=0;
        for(int i=0;i<16;i++) begin
            if((valid[i]||busy[i])&&line_tag[i]==planned_line)voice_found=1;
            if((valid[i]||busy[i])&&line_tag[i]==ring_line)ring_found=1;
            if(valid[i]&&line_tag[i]==wanted_line)begin lookup_hit=1;lookup_index=4'(i);end
            if(busy[i]&&!poison[i]&&line_tag[i]==wanted_line)lookup_busy=1;
        end
        have_free=|free_mask;
        free_index=have_free ? rr+free_offset : 4'd0;
    end
    logic [20:2] cached_tags[64];
    logic [63:0] cached_valid;
    logic cached_set;
    logic [5:0] cached_set_slot;

    // Keep the tag write on the mixer handshake. Decode its valid bit
    // one cycle later and forward the new slot to the scan immediately.
    // Invalidation cancels both the pending set and the current fill.
    always_ff @(posedge clk) begin
        cached_set_slot<=demand_slot;
        if(transport_reset||audio_reset||cached_invalidate)begin
            cached_valid<=0;
            cached_set<=0;
        end else begin
            if(cached_set)cached_valid[cached_set_slot]<=1;
            cached_set<=cached_write;
            if(cached_write)cached_tags[demand_slot]<=cached_word;
        end
    end
    wire slot_cached=cached_valid[desc_slot] || (cached_set && cached_set_slot==desc_slot);
    wire first_in_mixer_cache=!second && ctl_q[8:7]==0 && (!address[1] || want_second) && slot_cached &&
                             cached_tags[desc_slot]==address[20:2];
    wire can_skip=!desc_live || ctl_q[10] || voice_found || first_in_mixer_cache;
    logic [3:0] outstanding;
    assign quiescent=outstanding==0;
    wire room=outstanding<8 && have_free && !sample_begin && !submit_full && !audio_reset && !transport_reset;
    wire submit=present && room && !can_skip;
    wire ring_skip=ring_found;
    wire ring_submit=DSP_RING_PREFETCH&&ring_present&&room&&!scanning&&!present&&!ring_skip;
    wire queued=submit||ring_submit;
    wire [3:0] enqueue_slot=free_index;
    wire [16:0] enqueue_line=ring_submit?ring_line:planned_line;
    if (DSP_RING_PREFETCH) begin : ring_prefetch
        logic [15:0] mirror_mpro2[128],mirror_mpro3[128],mirror_madrs[64];
        always_ff @(posedge clk) if (dsp_cfg_we && !audio_reset) begin
            if(dsp_cfg_bank==0 && dsp_cfg_addr[1:0]==2)mirror_mpro2[dsp_cfg_addr[8:2]]<=dsp_cfg_data[15:0];
            if(dsp_cfg_bank==0 && dsp_cfg_addr[1:0]==3)mirror_mpro3[dsp_cfg_addr[8:2]]<=dsp_cfg_data[15:0];
            if(dsp_cfg_bank==2 && dsp_cfg_addr<64)mirror_madrs[dsp_cfg_addr[5:0]]<=dsp_cfg_data[15:0];
        end
        logic ring_scan,ring_config_q;
        logic [6:0] ring_pc,ring_cq,ring_desc;
        logic [15:0] ring_word2,ring_word3,ring_madrs;
        logic [19:0] sampled_base;
        logic [15:0] sampled_len,sampled_dec;
        wire ring_active=ring_cq[0] && ring_word2[13] && !ring_word2[15] &&
                         !ring_word3[15] && !ring_word3[8] && !(|ring_word3[6:0]);
        wire [15:0] ring_offset=(ring_madrs+sampled_dec+16'(ring_word3[7]))&sampled_len;
        wire [19:0] ring_half=sampled_base+20'(ring_offset);
        assign ring_line=ring_half[19:3];
        always_ff @(posedge clk) begin
            if(transport_reset || audio_reset)begin ring_scan<=0;ring_present<=0;ring_config_q<=0;end
            else if(sample_begin) begin
                ring_scan<=dsp_idle&&dsp_program;ring_present<=0;ring_config_q<=0;
                ring_pc<=0;sampled_base<=rbase;sampled_len<=rlength;sampled_dec<=rdec;
            end else if(!ring_present||ring_skip||ring_submit) begin
                ring_present<=ring_config_q&&ring_active;
                if(ring_config_q&&ring_active)begin
                    ring_desc<=ring_cq;
                    ring_madrs<=mirror_madrs[ring_word3[14:9]];
                    ring_config_q<=0;
                    // Keep descriptor word3 until MADRS result is submitted.
                end else if(ring_scan)begin
                    ring_word2<=mirror_mpro2[ring_pc];ring_word3<=mirror_mpro3[ring_pc];
                    ring_cq<=ring_pc;ring_config_q<=1;
                    ring_pc<=ring_pc+1'b1;
                    if(&ring_pc)ring_scan<=0;
                end else ring_config_q<=0;
            end
        end
    end else begin : no_ring_prefetch
        assign ring_present = 1'b0;
        assign ring_line = 17'd0;
    end
    logic read_valid;
    logic [3:0] read_index;
    logic [16:0] read_tag;
    logic [127:0] read_q;
    // A speculative voice probe can prime the shared read port. Only the
    // bus owners can complete or stall a transaction on the store queue.
    wire safe_read=!audio_reset&&!transport_reset&&!write_conflict;
    wire bus_read=(want||dsp_want)&&safe_read;
    wire can_read=bus_read||(local_want&&safe_read);
    wire deliver=read_valid&&valid[read_index]&&line_tag[read_index]==read_tag&&read_tag==wanted_line;
    assign local_hit=local_want&&safe_read&&deliver;
    assign hit=bus_read&&deliver;
    assign waiting=bus_read&&(lookup_hit||lookup_busy);
    assign data=read_q[32*demand_word[3:2]+:32];
    assign demand_fill_data=read_q;
    always_ff @(posedge clk) begin
        if(transport_reset || audio_reset)read_valid<=0;
        else begin
            read_valid<=can_read&&lookup_hit&&!deliver;
            if(can_read&&lookup_hit&&!deliver)begin
                read_index<=lookup_index;read_tag<=wanted_line;
                read_q<=line_data[lookup_index];
            end
        end
    end
    // Old audio-reset results remain accounted for and are discarded. Do
    // not re-use an outstanding slot until its old response drains.
    always_ff @(posedge clk) begin
        if(transport_reset) begin
            busy<=0;valid<=0;poison<=0;outstanding<=0;used<=0;entry_voice<=0;rr<=0;scanning<=0;present<=0;second<=0;
            hit_count<=0;snoop_count<=0;
        end else begin
            case({queued,!result_empty})
              2'b10: outstanding<=outstanding+1'b1;
              2'b01: outstanding<=outstanding-1'b1;
              default: ;
            endcase
            if(!result_empty) begin
                assert(busy[result_slot]);
                busy[result_slot]<=0;
                if(!poison[result_slot] && !audio_reset) begin
                    valid[result_slot]<=1;
                    line_data[result_slot]<=result_packet[127:0];
                end
            end
            if(audio_reset) begin valid<=0;poison<=busy;scanning<=0;present<=0; end
            else begin
                if(sample_begin) begin
                    used<=valid;
                    frame_keys<=wanted;frame_playing<=playing;
                    scanning<=1;scan<=0;present<=0;second<=0;
                end else if(present && (can_skip || submit) && want_second &&
                            desc_live && !ctl_q[10]) begin
                    second<=1;
                end else if(scanning && (!present || can_skip || submit)) begin
                    ctl_q<=cfg_control[scan];lo_q<=cfg_low[scan];posheld_q<=mirror_posheld[scan];
                    desc_key<=frame_keys[scan];desc_playing<=frame_playing[scan];
                    desc_slot<=scan;present<=1;second<=0;
                    scan<=scan+1'b1;
                    if(&scan)scanning<=0;
                end else if(!scanning && (can_skip || submit))present<=0;
                if(save)
                    for(int i=0;i<16;i++)
                        if(entry_voice[i] && entry_slot[i]<=save_slot)used[i]<=1;
                if(queued) begin
                    entry_voice[enqueue_slot]<=!ring_submit;
                    entry_slot[enqueue_slot]<=desc_slot;
                    line_tag[enqueue_slot]<=enqueue_line;
                    used[enqueue_slot]<=0;rr<=enqueue_slot+1'b1;
                    busy[enqueue_slot]<=1;valid[enqueue_slot]<=0;
                    poison[enqueue_slot]<=snoop_matches(enqueue_line);
                end
                if(hit||local_hit)begin hit_count<=hit_count+1;used[read_index]<=1;end
                if(committed_write||group_accept||group_retire) begin
                    snoop_count<=snoop_count+1;
                    // Invalidate in-flight as well as completed entries.
                    // Same-edge response/commit cannot resurrect the line.
                    for(int i=0;i<16;i++)
                        if(snoop_matches(line_tag[i])) begin
                            valid[i]<=0;
                            if(busy[i])poison[i]<=1;
                        end
                end
            end
        end
    end

    wire spec_accept,legacy_accept,resp_pop;
    fes_wave_dc_fifo #(.W(21),.AW(3),.USE_MLAB(1'b1)) requests(
        .wclk(clk),.rclk(sdram_clk),.wreset(transport_reset),.rreset(transport_reset_sd),.push(queued),
        .wdata({enqueue_slot,enqueue_line}),.full(submit_full),.pop(spec_accept),
        .rdata(req_packet),.empty(submit_empty)
    );
    logic [4:0] order_q[8];
    logic [2:0] order_rd,order_wr;
    logic [3:0] credits;
    wire [4:0] head=order_q[order_rd];
    logic lock_offer,lock_spec,wr_fence,wr_saw_ack;
    wire spec_eligible=!submit_empty && credits<8 && !result_full && !wr_fence;
    // Once offered to a stalled PHY, preserve source and address until ack.
    wire choose_spec=lock_offer ? lock_spec : !legacy_valid && spec_eligible;
    assign phy_valid=!transport_reset_sd && (lock_offer || (choose_spec ? spec_eligible :
                      legacy_valid && (legacy_write || credits<8)));
    assign phy_write=!choose_spec && legacy_write;
    assign phy_addr=choose_spec ? {6'b0,req_packet[16:0]} : legacy_addr;
    assign phy_wdata=choose_spec ? 128'b0 : legacy_wdata;
    assign phy_be=choose_spec ? 16'hffff : legacy_be;
    assign spec_accept=phy_valid&&phy_ready&&choose_spec;
    assign legacy_accept=phy_valid&&phy_ready&&!choose_spec;
    assign legacy_ready=legacy_accept;
    assign resp_pop=phy_rd_valid && credits!=0;
    assign legacy_rd_valid=!transport_reset_sd&&resp_pop && !head[4];
    assign legacy_rd_data=phy_rd_data;
    // Source outstanding limits request + physical + return pipeline to the
    // eight reserved speculative response slots.
    fes_wave_dc_fifo #(.W(132),.AW(3),.USE_MLAB(1'b1)) results(
        .wclk(sdram_clk),.rclk(clk),.wreset(transport_reset_sd),.rreset(transport_reset),.push(resp_pop&&head[4]),
        .wdata({head[3:0],phy_rd_data}),.full(result_full),.pop(!result_empty),
        .rdata(result_packet),.empty(result_empty)
    );
    wire new_read=spec_accept || (legacy_accept && !legacy_write);
    always_ff @(posedge sdram_clk) begin
        if(transport_reset_sd) begin
            credits<=0;order_rd<=0;order_wr<=0;lock_offer<=0;lock_spec<=0;
            wr_fence<=0;wr_saw_ack<=0;issue_count<=0;
        end else begin
            if(phy_valid&&!phy_ready)begin lock_offer<=1;lock_spec<=choose_spec;end
            else if(phy_valid&&phy_ready)lock_offer<=0;
            if(new_read)begin order_q[order_wr]<={choose_spec,req_packet[20:17]};order_wr<=order_wr+1'b1;end
            if(resp_pop)begin
                assert(!(head[4]&&result_full));
                order_rd<=order_rd+1'b1;
            end
            assert(!phy_rd_valid || credits!=0);
            case({new_read,resp_pop})
              2'b10: credits<=credits+1'b1;
              2'b01: credits<=credits-1'b1;
              default: ;
            endcase
            if(spec_accept)issue_count<=issue_count+1;
            if(legacy_accept&&legacy_write)begin wr_fence<=1;wr_saw_ack<=0;end
            if(phy_wr_ack)wr_saw_ack<=1;
            if(wr_fence&&wr_saw_ack&&!phy_busy)wr_fence<=0;
        end
    end
endmodule
