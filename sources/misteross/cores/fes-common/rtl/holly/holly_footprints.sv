// One entry per accepted direct bilinear descriptor. All four addresses
// travel with the fractions and shade metadata until the head retires.
module holly_footprints (
    input logic clk, reset, flush, snoop,
    input logic [24:2] write_word, input logic [2:0] write_span,
    input logic identical,
    input logic [3:0] ordinary_store,
    input logic [3:0][15:0] ordinary_pixels,
    output logic [3:0][15:0] ordinary_last,
    input logic push, output logic space,
    input logic [3:0][21:0] address, input logic [81:0] metadata,
    output logic offer, input logic grant, probe_grant,
    output logic [21:0] request,
    input logic reply, probe_hit, output logic [3:0][3:0] chosen,
    input logic [3:0][15:0] picked, input logic [3:0][7:0] companion,
    output logic complete, input logic pop,
    output logic [3:0][7:0] partners, output logic [3:0][15:0] pixels, output logic [81:0] head
);
    logic [1:0] rd, wr;
    logic [3:0] count;
    logic [3:0][21:0] addr[4];
    (* ramstyle = "M20K" *) logic [81:0] meta[4];
    logic [3:0][15:0] taps;
    // Twiddled YUV pairs share a line. Keep the companion chroma
    // byte under exactly the same validity and snoop as its tap.
    logic [3:0][7:0] chroma;
    logic [3:0] reuse_last;
    logic [3:0][7:0] last_chroma;
    logic retired_valid;
    assign partners=reuse_last[rd] ? last_chroma : chroma;
    logic [3:0] have[4], tried[4], killed[4], matched[4];
    logic [17:0] primary, probe;
    logic outstanding;
    wire [17:0] origin = write_word[24] ? write_word[21:4] : write_word[22:5];
    // A write touches at most five consecutive lines, including wrap.
    // Share the two possible high blocks and the eight low membership bits.
    wire [2:0] span = write_span>4 ? 3'd4 : write_span;
    wire [14:0] next_block = origin[17:3]+15'd1;
    wire [7:0] members;
    for(genvar b=0;b<8;b++)
        assign members[b]=(3'(b)-origin[2:0])<=span;
`ifdef VERILATOR
    wire [17:0] returned = probe_hit ? probe : primary;
    wire response = reply || probe_hit;
`endif
    assign space = count<4;
    assign complete = count!=0 && (reuse_last[rd] || &have[rd]) && !(|killed[rd]);
    assign pixels = reuse_last[rd] ? ordinary_last : taps;
    assign head = meta[rd];
    // A repeat may refer to a still-incomplete predecessor. By FIFO
    // order that predecessor will have retired when the repeat is read.
    // Once empty, retain that result only across clean idle cycles.
    always_ff @(posedge clk) begin
        if(reset || flush || snoop || |ordinary_store) retired_valid<=0;
        else if(pop) retired_valid<=1;
        if(pop && !reuse_last[rd]) last_chroma<=chroma;
        for(int j=0;j<4;j++) begin
            if(ordinary_store[j]) ordinary_last[j]<=ordinary_pixels[j];
            else if(pop && !reuse_last[rd]) ordinary_last[j]<=taps[j];
        end
    end
`ifdef VERILATOR
    logic [3:0][21:0] last_address;
    always_ff @(posedge clk) if (push) last_address<=address;
`endif

    // Compare each resident tag once on issue. Save both match vectors
    // through refill stalls. A slot allocated on or after the grant
    // needs the incoming tag compared with the correct pending line.
    logic [3:0] pending[4], probing[4];
    wire [3:0] incoming_pending, incoming_probe;
    for(genvar j=0;j<4;j++) begin
        assign incoming_pending[j]=address[j][21:4]==(grant ? request[21:4] : primary);
        assign incoming_probe[j]=address[j][21:4]==(probe_grant ? request[21:4] : probe);
    end
    // One selector per tap across the four residents. Broadcast to
    // equal offsets on the returned line. A conflict stays missing.
    logic [3:0][23:0] selected;

    // The grant names the oldest eligible descriptor. Its offsets
    // are captured separately for a pending miss and a one-cycle probe.
    logic [1:0] source_slot;
    logic [3:0][3:0] miss_offsets, probe_offsets;
    assign chosen=probe_hit ? probe_offsets : miss_offsets;
    for(genvar j=0;j<4;j++) begin: return_lane
        always_ff @(posedge clk) begin
            if(grant) miss_offsets[j]<=addr[source_slot][j][3:0];
            if(probe_grant) probe_offsets[j]<=addr[source_slot][j][3:0];
        end
        assign selected[j]={companion[j],picked[j]};
    end
    for(genvar i=0;i<4;i++) begin: slot
        always_ff @(posedge clk) begin
            if(reset) reuse_last[i]<=0;
            else if(push && wr==2'(i))
                reuse_last[i]<=identical && (count!=0 || retired_valid) && !flush && !snoop;
            else if(|killed[i]) reuse_last[i]<=0;
        end
`ifdef VERILATOR
        localparam int prev = (i+3)%4;
`endif
        for(genvar j=0;j<4;j++) begin: lane
            wire [17:0] tag=addr[i][j][21:4];
            wire in_block = tag[2:0]<origin[2:0] ? tag[17:3]==next_block :
                                                       tag[17:3]==origin[17:3];
            assign killed[i][j]=flush || (snoop && in_block && members[tag[2:0]]);
`ifdef VERILATOR
            always @(posedge clk) if(!reset)
                assert(killed[i][j]==(flush || (snoop && (tag-origin)<={15'b0,span})));
`endif
            wire issued_here=tag==request[21:4];
            always_ff @(posedge clk) begin
                if(push && wr==2'(i)) begin
                    pending[i][j]<=incoming_pending[j];
                    probing[i][j]<=incoming_probe[j];
                end else begin
                    if(grant) pending[i][j]<=issued_here;
                    if(probe_grant) probing[i][j]<=issued_here;
                end
            end
`ifdef VERILATOR
            wire returned_here=probe_hit ? probing[i][j] : pending[i][j];
            always_ff @(posedge clk) if(!reset) begin
                if(outstanding) assert(pending[i][j]==(tag==primary));
                if(response) assert(returned_here==(tag==returned));
                if(push && wr==2'(i)) assert(!identical || (address==last_address && address==addr[prev]));
            end
`endif
            (* keep *) wire probe_match = probing[i][j] && addr[i][j][3:0]==probe_offsets[j];
            (* keep *) wire miss_match = pending[i][j] && addr[i][j][3:0]==miss_offsets[j];
            assign matched[i][j] = !killed[i][j] && (probe_hit ? probe_match : (reply && miss_match));
            always_ff @(posedge clk) begin
                if(push && wr==2'(i)) begin
                    addr[i][j]<=address[j];
                    have[i][j]<=0;
                    tried[i][j]<=0;
                end else begin
                    if(killed[i][j]) have[i][j]<=0;
                    else if(matched[i][j]) begin
                        have[i][j]<=1;
                    end
                    if(reply || !outstanding || killed[i][j]) tried[i][j]<=0;
                    else if(probe_grant && issued_here) tried[i][j]<=1;
                end
            end
        end
    end
    // Each return supplies one value per lane, possibly for several
    // descriptors. Store it once and broadcast its index to all matches.
    // Only the FIFO head reads data. Tags remain visible to every snoop.
    for(genvar j=0;j<4;j++) begin: data_lane
        (* ramstyle = "MLAB" *) logic [23:0] data[4];
        logic [1:0] ref_index[4];
        wire [3:0] update;
        wire [3:0] used;
        for(genvar i=0;i<4;i++) begin: owner
            assign update[i]=matched[i][j] && !(push && wr==2'(i));
        end
        // At least one reference is replaced on a write. At most three
        // distinct indices can still be needed by the other descriptors.
        for(genvar k=0;k<4;k++) begin: occupancy
            wire [3:0] owners;
            for(genvar i=0;i<4;i++)
                assign owners[i]=have[i][j] && !update[i] && ref_index[i]==2'(k);
            assign used[k]=|owners;
        end
        wire [1:0] dst=!used[0] ? 2'd0 : !used[1] ? 2'd1 : !used[2] ? 2'd2 : 2'd3;
        always_ff @(posedge clk) begin
            if(|update) data[dst]<=selected[j];
            for(int i=0;i<4;i++)
                if(update[i]) ref_index[i]<=dst;
        end
        // Present the index for the next FIFO head on the pop edge.
        // A simultaneous return may also replace that head's index.
        wire [1:0] next_head=rd+{1'b0,pop};
        logic [1:0] read_index;
        always_ff @(posedge clk)
            read_index<=update[next_head] ? dst : ref_index[next_head];
        assign {chroma[j],taps[j]}=data[read_index];
`ifdef VERILATOR
        logic [23:0] check_value[4];
        always @(posedge clk) if(!reset) begin
            if(|update) assert(!used[dst]);
            for(int i=0;i<4;i++) begin
                if(update[i]) check_value[i]<=selected[j];
                if(have[i][j] && count!=0 && rd==2'(i)) begin
                    assert(read_index==ref_index[i]);
                    assert({chroma[j],taps[j]}==check_value[i]);
                end
            end
        end
`endif
    end
    // Oldest missing line gets the ordinary port. During a miss inspect
    // other lines once. Unsuccessful probes remain eligible after refill.
    // Rank taps within each physical slot before applying FIFO age.
    // Only the four eligible bits cross the rotating priority network.
    wire [3:0] eligible;
    logic [21:0] first_addr[4];
    for(genvar i=0;i<4;i++) begin: slot_pick
        wire [3:0] need;
        for(genvar j=0;j<4;j++) begin: want
            assign need[j]=!have[i][j] && !tried[i][j] &&
                !(outstanding && pending[i][j]) && !matched[i][j];
        end
        assign eligible[i]=!reuse_last[i] && |need;
        assign first_addr[i]=need[0] ? addr[i][0] : need[1] ? addr[i][1] :
                             need[2] ? addr[i][2] : addr[i][3];
    end
    always_comb begin
        offer=0;
        source_slot=0;
        for(int k=3;k>=0;k--) begin
            logic [1:0] idx;
            idx=rd+2'(k);
            if(k<int'(count) && eligible[idx]) begin
                offer=1;
                source_slot=idx;
            end
        end
    end
    assign request=offer ? first_addr[source_slot] : '0;
    always_ff @(posedge clk) begin
        if(reset) begin
            rd<=0; wr<=0; count<=0; outstanding<=0;
        end else begin
            if(push) begin meta[wr]<=metadata; wr<=wr+1'b1; end
            if(pop) rd<=rd+1'b1;
            case({push,pop})
                2'b10: count<=count+1'b1;
                2'b01: count<=count-1'b1;
                default: ;
            endcase
            if(grant) primary<=request[21:4];
            if(grant || reply) outstanding<=grant;
            if(probe_grant) probe<=request[21:4];
        end
    end
`ifdef VERILATOR
    int repeats;
    always @(posedge clk) if(!reset && pop && reuse_last[rd]) repeats++;
    final $display("REPEATS %0d",repeats);
    int issued,probes,hits,accepted,retired,blocked,coalesced,peak;
    always @(posedge clk) if(!reset) begin
        if (|ordinary_store) assert(count==0 && !push && !response && !outstanding);
        assert(count<=4 && (!push || space) && (!pop || complete));
        assert(!reply || outstanding);
        assert(!(reply && probe_hit));
        assert(!(grant && outstanding && !reply));
        if(grant) issued++;
        if(probe_grant) probes++;
        if(probe_hit) hits++;
        if(push) accepted++;
        if(pop) retired++;
        if(count>0 && !complete) blocked++;
        if(int'(count)>peak) peak=int'(count);
        if(response) for(int i=0;i<4;i++)
            if(i<int'(count) && |(matched[rd+2'(i)] & ~have[rd+2'(i)])) coalesced++;
    end
    final $display("FOOTPRINT accepted=%0d retired=%0d issued=%0d probes=%0d hits=%0d served=%0d blocked=%0d peak=%0d",accepted,retired,issued,probes,hits,coalesced,blocked,peak);
`endif
endmodule
