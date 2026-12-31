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
    logic [15:0] mirror_mpro2[128],mirror_mpro3[128],mirror_madrs[64];
    logic ring_scan,ring_present,ring_config_q;
    logic [6:0] ring_pc,ring_cq,ring_desc;
    logic [15:0] ring_word2,ring_word3,ring_madrs;
    logic [19:0] sampled_base;
    logic [15:0] sampled_len,sampled_dec;
    wire [16:0] ring_line;
    if (DSP_RING_PREFETCH) begin : ring_prefetch
        always_ff @(posedge clk) if (dsp_cfg_we && !audio_reset) begin
            if(dsp_cfg_bank==0 && dsp_cfg_addr[1:0]==2)mirror_mpro2[dsp_cfg_addr[8:2]]<=dsp_cfg_data[15:0];
            if(dsp_cfg_bank==0 && dsp_cfg_addr[1:0]==3)mirror_mpro3[dsp_cfg_addr[8:2]]<=dsp_cfg_data[15:0];
            if(dsp_cfg_bank==2 && dsp_cfg_addr<64)mirror_madrs[dsp_cfg_addr[5:0]]<=dsp_cfg_data[15:0];
        end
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
        assign ring_scan=1'b0;
        assign ring_present=1'b0;
        assign ring_config_q=1'b0;
        assign ring_pc=7'd0;
        assign ring_cq=7'd0;
        assign ring_desc=7'd0;
        assign ring_word2=16'd0;
        assign ring_word3=16'd0;
        assign ring_madrs=16'd0;
        assign sampled_base=20'd0;
        assign sampled_len=16'd0;
        assign sampled_dec=16'd0;
        assign ring_line=17'd0;
    end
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
    // Choose the first candidate from rr through the end, then wrap.
    wire [15:0] upper_free = free_mask & (16'hffff << rr);
    // The encoder looks at four groups of four, once above rr and once from zero.
    logic [3:0] upper_group,free_group;
    logic use_upper;
    logic [1:0] pick_group;
    logic [3:0] pick_bits;
    always_comb begin
        for(int i=0;i<4;i++)begin upper_group[i]=|upper_free[4*i+:4];free_group[i]=|free_mask[4*i+:4];end
        use_upper=|upper_group;
        pick_group=use_upper ? (upper_group[0]?2'd0:upper_group[1]?2'd1:upper_group[2]?2'd2:2'd3) :
                               (free_group[0]?2'd0:free_group[1]?2'd1:free_group[2]?2'd2:2'd3);
        pick_bits=free_mask[4*pick_group+:4];
        if(use_upper && pick_group==rr[3:2])pick_bits&=4'hf<<rr[1:0];
    end
    logic [15:0] demand_hits;
    always_comb begin
        voice_found=0;ring_found=0;lookup_hit=0;lookup_busy=0;
        lookup_index=0;have_free=0;
        for(int i=0;i<16;i++) begin
            if((valid[i]||busy[i])&&line_tag[i]==planned_line)voice_found=1;
            if(DSP_RING_PREFETCH&&(valid[i]||busy[i])&&line_tag[i]==ring_line)ring_found=1;
            demand_hits[i]=valid[i] && line_tag[i]==wanted_line;
            // Live tags are unique, so at most one slot adds its index.
            if(demand_hits[i])begin lookup_hit=1;lookup_index|=4'(i);end
            if(busy[i]&&!poison[i]&&line_tag[i]==wanted_line)lookup_busy=1;
        end
        have_free=|free_mask;
        free_index={pick_group,pick_bits[0]?2'd0:pick_bits[1]?2'd1:pick_bits[2]?2'd2:2'd3};
    end
    // Each invalidate clears one row instead of stalling cache updates for
    // a sweep at wrap. A row is cleared at least once before an epoch can
    // repeat. Clearing and filling are mutually exclusive on the write port.
    (* ramstyle = "M20K, no_rw_check" *) logic [25:0] cached_tags[64];
    logic [5:0] cached_epoch;
    logic [25:0] cached_entry_q;
    logic [18:0] cached_new_word;
    logic cached_valid_q, cached_forward;
    wire cached_clear = transport_reset || audio_reset || cached_invalidate;
    initial begin
        cached_epoch = 0;
        for (int i=0; i<64; i++) cached_tags[i] = '0;
    end
    always @(posedge clk) begin
        if (cached_clear) begin
            cached_tags[cached_epoch] <= '0;
            cached_epoch <= cached_epoch + 6'd1;
        end else if (cached_write)
            cached_tags[demand_slot] <= {1'b1,cached_epoch,cached_word};
    end
    wire slot_cached = cached_valid_q &&
        (cached_forward || cached_entry_q[25:19] == {1'b1,cached_epoch});
    wire [18:0] cached_value = cached_forward ? cached_new_word : cached_entry_q[18:0];
    wire first_in_mixer_cache=!second && ctl_q[8:7]==0 && (!address[1] || want_second) && slot_cached &&
                             cached_value==address[20:2];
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
    logic read_valid;
    logic [3:0] read_index;
    logic [127:0] read_q;
    // A speculative voice probe can prime the shared read port. Only the
    // bus owners can complete or stall a transaction on the store queue.
    wire safe_read=!audio_reset&&!transport_reset&&!write_conflict;
    wire bus_read=(want||dsp_want)&&safe_read;
    wire can_read=bus_read||(local_want&&safe_read);
    // Reuse the per-slot demand comparison. The read was made on the
    // previous clock. A slot that is still valid cannot have been issued
    // again since then, so its tag is still the tag that was read.
    wire deliver=read_valid&&demand_hits[read_index];
`ifndef SYNTHESIS
    logic [16:0] read_tag;
    always_ff @(posedge clk) begin
        if(can_read&&lookup_hit&&!deliver)read_tag<=wanted_line;
        if(!transport_reset&&!audio_reset)assert(!deliver||read_tag==wanted_line);
    end
`endif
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
                read_index<=lookup_index;
                read_q<=line_data[lookup_index];
            end
        end
    end
    // Decode each physical slot once before applying edge priorities.
    // Return frees a reservation. Issue owns the new slot. A write
    // invalidates both completed and in-flight copies, including one
    // returned on the current edge.
    wire [15:0] returning = {15'd0, !result_empty} << result_slot;
    wire [15:0] issuing = {15'd0, queued} << enqueue_slot;
    // A delivered slot is the only slot that holds the demanded line.
    wire [15:0] accessed = {16{hit || local_hit}} & demand_hits;
    wire [15:0] invalidated, past_descriptor;
    for (genvar n = 0; n < 16; n++) begin : reservation
        assign invalidated[n] = snoop_matches(line_tag[n]);
        assign past_descriptor[n] = save && (!DSP_RING_PREFETCH || entry_voice[n]) && !(entry_slot[n][5:3]>save_slot[5:3] ||
                                      (entry_slot[n][5:3]==save_slot[5:3] && entry_slot[n][2:0]>save_slot[2:0]));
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
                if(!poison[result_slot] && !audio_reset) begin
                    line_data[result_slot]<=result_packet[127:0];
                end
            end
            busy <= (busy & ~returning) | issuing;
            if(audio_reset) begin valid<=0;poison<=busy;scanning<=0;present<=0; end
            else begin
                valid <= (valid | (returning & ~poison)) & ~issuing & ~invalidated;
                poison <= (poison & ~issuing) | ({16{snoop_matches(enqueue_line)}} & issuing) |
                          (busy & invalidated);
                used <= (((sample_begin ? valid : used) | past_descriptor) & ~issuing) | accessed;
                // A fill wins a read collision, including a stalled descriptor.
                // Suppress an invalidated descriptor until a later fill or scan.
                if (cached_invalidate) cached_valid_q<=0;
                else if (cached_write && demand_slot==desc_slot) begin
                    cached_forward<=1;
                    cached_valid_q<=1;
                    cached_new_word<=cached_word;
                end
                if(sample_begin) begin
                    frame_keys<=wanted;frame_playing<=playing;
                    scanning<=1;scan<=0;present<=0;second<=0;
                end else if(present && (can_skip || submit) && want_second &&
                            desc_live && !ctl_q[10]) begin
                    second<=1;
                end else if(scanning && (!present || can_skip || submit)) begin
                    ctl_q<=cfg_control[scan];lo_q<=cfg_low[scan];posheld_q<=mirror_posheld[scan];
                    cached_entry_q<=cached_tags[scan];
                    cached_valid_q<=!cached_invalidate;
                    cached_forward<=cached_write && demand_slot==scan;
                    if (cached_write && demand_slot==scan) cached_new_word<=cached_word;
                    desc_key<=frame_keys[scan];desc_playing<=frame_playing[scan];
                    desc_slot<=scan;present<=1;second<=0;
                    scan<=scan+1'b1;
                    if(&scan)scanning<=0;
                end else if(!scanning && (can_skip || submit))present<=0;
                // Queued excludes both resets, so the issue decode alone
                // enables each slot's descriptor.
                for(int i=0;i<16;i++) if(issuing[i]) begin
                    entry_voice[i]<=!ring_submit;
                    entry_slot[i]<=desc_slot;
                    line_tag[i]<=enqueue_line;
                end
                if(queued)rr<=enqueue_slot+1'b1;
                if(hit||local_hit)hit_count<=hit_count+1;
                if(committed_write||group_accept||group_retire)snoop_count<=snoop_count+1;
            end
        end
    end

    wire spec_accept,legacy_accept,resp_pop;
    fes_wave_dc_fifo #(.W(21),.AW(3)) requests(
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
    fes_wave_dc_fifo #(.W(132),.AW(3)) results(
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
