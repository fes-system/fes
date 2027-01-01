// Track memory requests for the next two direct bilinear samples.
// Sampling order is also the order of the separately held attributes.
module holly_footprints (
    input logic clk, reset, flush, snoop,
    input logic [24:2] write_word, input logic [2:0] write_span,
    input logic identical,
    input logic [3:0] ordinary_store,
    input logic [3:0][15:0] ordinary_pixels,
    output logic [3:0][15:0] ordinary_last,
    input logic push, output logic space,
    input logic [3:0][21:0] address,
    output logic offer, input logic grant, probe_grant,
    output logic [21:0] request,
    input logic reply, probe_hit, output logic [3:0][3:0] chosen,
    input logic [3:0][15:0] picked, input logic [3:0][7:0] companion,
    output logic complete, input logic pop,
    output logic [3:0][7:0] partners, output logic [3:0][15:0] pixels
);
    logic rd, wr;
    logic [1:0] count;
    logic [3:0][21:0] addr[2];
    logic [3:0][15:0] taps;
    // Twiddled YUV pairs share a line. Keep the companion chroma
    // byte under exactly the same validity and snoop as its tap.
    logic [3:0][7:0] chroma;
    logic [1:0] reuse_last;
    logic [3:0][7:0] last_chroma;
    logic retired_valid;
    assign partners=reuse_last[rd] ? last_chroma : chroma;
    logic [3:0] have[2], tried[2], killed[2], matched[2];
    logic [3:0] probe_take[2];
    logic [17:0] primary;
`ifdef VERILATOR
    logic [17:0] probe;
    logic probe_expected;
    always_ff @(posedge clk) begin
        probe_expected <= !reset && probe_grant;
        if(!reset && probe_hit) assert(probe_expected);
    end
`endif
    logic outstanding;
    wire [17:0] origin = write_word[24] ? write_word[21:4] : write_word[22:5];
    // A write touches at most five consecutive lines, including wrap.
    // Each low membership bit depends on only six inputs. Fold the
    // wrap and the span limit into its constant truth table.
    function automatic logic [63:0] membership(input int lane);
        for (int first=0; first<8; first++)
            for (int len=0; len<8; len++)
                membership[first*8+len] = ((lane-first) & 7) <= (len>4 ? 4 : len);
    endfunction
    (* keep *) wire [7:0] members;
    for (genvar b=0; b<8; b++) begin : snoop_member
        localparam logic [63:0] mask = membership(b);
        assign members[b] = mask[{origin[2:0],write_span}];
    end
`ifdef VERILATOR
    wire [2:0] span = write_span>4 ? 3'd4 : write_span;
    wire [17:0] returned = probe_hit ? probe : primary;
    wire response = reply || probe_hit;
`endif
    assign space = count<2 || pop;
    assign complete = count!=0 && (reuse_last[rd] || &have[rd]) && !(|killed[rd]);
    assign pixels = reuse_last[rd] ? ordinary_last : taps;
    // A repeat may refer to a still-incomplete predecessor. By FIFO
    // order that predecessor will have retired when the repeat is read.
    // Once empty, retain that result only across clean idle cycles.
    always_ff @(posedge clk) begin
        if(reset || flush || snoop || |ordinary_store) retired_valid<=0;
        else if(pop) retired_valid<=1;
        // A repeat puts the retained result back unchanged.
        if(pop) last_chroma<=partners;
        for(int j=0;j<4;j++) begin
            if(ordinary_store[j]) ordinary_last[j]<=ordinary_pixels[j];
            else if(pop) ordinary_last[j]<=pixels[j];
        end
    end
`ifdef VERILATOR
    logic [3:0][21:0] last_address;
    always_ff @(posedge clk) if (push) last_address<=address;
`endif

    // Compare each resident tag once on issue. Save both match vectors
    // through refill stalls. A slot allocated on or after the grant
    // needs the incoming tag compared with the correct pending line.
    logic [3:0] pending[2], probing[2];
    wire [3:0] incoming_pending, incoming_probe;
    for(genvar j=0;j<4;j++) begin
        // Only the next edge can consume a probe result. A new lane
        // installed at the grant takes the current, never a past, tag.
        assign incoming_probe[j]=address[j][21:4]==request[21:4];
        assign incoming_pending[j]=grant ? incoming_probe[j] : address[j][21:4]==primary;
    end
    // One selector per tap across both residents. Broadcast to
    // equal offsets on the returned line. A conflict stays missing.
    logic [3:0][23:0] selected;
    wire [3:0] probe_mask[2];

    // The grant names the oldest eligible descriptor. It lacks the tap it
    // asked for, so it stays resident until the reply. Remember only its
    // slot, separately for a pending miss and a one-cycle probe.
    logic source_slot, miss_slot, probe_slot;
    wire [3:0] same_offset;
    always_ff @(posedge clk) begin
        if(grant) miss_slot<=source_slot;
        if(probe_grant) probe_slot<=source_slot;
    end
    for(genvar j=0;j<4;j++) begin: return_lane
        assign chosen[j]=(probe_hit ? probe_slot : miss_slot) ? addr[1][j][3:0] : addr[0][j][3:0];
        assign same_offset[j]=addr[0][j][3:0]==addr[1][j][3:0];
        assign selected[j]={companion[j],picked[j]};
    end
    for(genvar i=0;i<2;i++) begin: slot
        always_ff @(posedge clk) begin
            if(reset) reuse_last[i]<=0;
            else if(push && wr==1'(i))
                reuse_last[i]<=identical && (count!=0 || retired_valid) && !flush && !snoop;
            else if(|killed[i]) reuse_last[i]<=0;
        end
`ifdef VERILATOR
        localparam int prev = 1-i;
`endif
        for(genvar j=0;j<4;j++) begin: lane
            wire [17:0] tag=addr[i][j][21:4];
            // The tag's block must be the origin's, or the next one after a
            // wrap. With at most five lines, a member below the origin has
            // bit 2 clear where the origin has it set. Beyond that, a carry
            // leaves each bit where the origin has a one and the tag a zero.
            // One such term per bit replaces the adder and second compare.
            wire in_block = (tag[17:3]^origin[17:3])==(origin[16:2] & ~tag[16:2]);
            assign killed[i][j]=flush || (snoop && in_block && members[tag[2:0]]);
`ifdef VERILATOR
            always @(posedge clk) if(!reset)
                assert(killed[i][j]==(flush || (snoop && (tag-origin)<={15'b0,span})));
`endif
            wire issued_here=tag==request[21:4];
            always_ff @(posedge clk) begin
                if(push && wr==1'(i)) begin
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
                if(push && wr==1'(i)) assert(!identical || (address==last_address && address==addr[prev]));
            end
`endif
            (* keep *) wire probe_match = probing[i][j] && (probe_slot==1'(i) || same_offset[j]);
            (* keep *) wire miss_match = pending[i][j] && (miss_slot==1'(i) || same_offset[j]);
            assign probe_mask[i][j] = probe_match && !killed[i][j];
            assign probe_take[i][j] = probe_hit && probe_mask[i][j];
            assign matched[i][j] = probe_take[i][j] ||
                (!probe_hit && reply && miss_match && !killed[i][j]);
            always_ff @(posedge clk) begin
                if(push && wr==1'(i)) begin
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
    // Two resident quads. Each lane needs at most one other live result
    // when a response arrives. Capture both matching slots from that return.
    for(genvar j=0;j<4;j++) begin: data_lane
        logic [23:0] data[2];
        for(genvar i=0;i<2;i++) begin: owner
            always_ff @(posedge clk)
                if(matched[i][j]) data[i]<=selected[j];
        end
        assign {chroma[j],taps[j]}=data[rd];
    end
    // Oldest missing line gets the ordinary port. During a miss inspect
    // other lines once. Unsuccessful probes remain eligible after refill.
    // Rank taps within each physical slot before applying FIFO age.
    // Only the two eligible bits cross the rotating priority network.
    // While the cache decides whether the probe hit, select a pending
    // request for each outcome. Only the chosen request advances.
    wire [1:0] pick_offer, pick_slot;
    wire [1:0] slot_index[2][2];
    wire [21:0] slot_request[2];
    for (genvar h=0;h<2;h++) begin : outcome
        wire [1:0] eligible;
        wire [1:0] first_index[2];
        for (genvar i=0;i<2;i++) begin : slot_pick
            wire [3:0] need = ~have[i] & ~tried[i] &
                ~({4{outstanding}} & pending[i]) & ~(h==1 ? probe_mask[i] : 4'd0);
            assign eligible[i] = !reuse_last[i] && |need;
            assign first_index[i] = need[0] ? 2'd0 : need[1] ? 2'd1 : need[2] ? 2'd2 : 2'd3;
`ifdef VERILATOR
            always_ff @(posedge clk) if (!reset && probe_hit==1'(h))
                assert(need == (~have[i] & ~tried[i] & ~({4{outstanding}} & pending[i]) & ~matched[i]));
`endif
        end
        wire first = count!=0 && eligible[rd];
        wire second = count>1 && eligible[!rd];
        assign pick_offer[h] = first || second;
        assign pick_slot[h] = first ? rd : second && !rd;
        assign slot_index[h] = first_index;
    end
    assign offer = pick_offer[probe_hit];
    assign source_slot = pick_slot[probe_hit];
    for (genvar i=0;i<2;i++) begin : slot_address
        assign slot_request[i] = addr[i][slot_index[probe_hit][i]];
    end
    assign request = offer ? slot_request[source_slot] : '0;
    always_ff @(posedge clk) begin
        if(reset) begin
            rd<=0; wr<=0; count<=0; outstanding<=0;
        end else begin
            if(push) wr<=wr+1'b1;
            if(pop) rd<=rd+1'b1;
            case({push,pop})
                2'b10: count<=count+1'b1;
                2'b01: count<=count-1'b1;
                default: ;
            endcase
            if(grant) primary<=request[21:4];
            if(grant || reply) outstanding<=grant;
`ifdef VERILATOR
            if(probe_grant) probe<=request[21:4];
`endif
        end
    end
`ifdef VERILATOR
    int repeats;
    always @(posedge clk) if(!reset && pop && reuse_last[rd]) repeats++;
    final $display("REPEATS %0d",repeats);
    int issued,probes,hits,accepted,retired,blocked,coalesced,peak;
    always @(posedge clk) if(!reset) begin
        if (|ordinary_store) assert(count==0 && !push && !response && !outstanding);
        assert(count<=2 && (!push || space) && (!pop || complete));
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
        if(response) for(int i=0;i<2;i++)
            if(i<int'(count) && |(matched[rd+1'(i)] & ~have[rd+1'(i)])) coalesced++;
    end
    final $display("FOOTPRINT accepted=%0d retired=%0d issued=%0d probes=%0d hits=%0d served=%0d blocked=%0d peak=%0d",accepted,retired,issued,probes,hits,coalesced,blocked,peak);
`endif
endmodule
