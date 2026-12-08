// Private protocol/physical proof prototype. It is not in the generated board.
module aica_g2_unit_combine #(parameter bit RETIRE_LAST=1) (
    input logic clk, reset, quiesce_req, abort_unit,
    output logic quiesced, busy, unit_drained,
    input logic reserve_ok, // older DSP/direct stores retired; two line slots available here
    input logic valid,pio,write,last,
    input logic [28:0] address,
    input logic [3:0] mask,
    input logic [31:0] data,
    output logic ready, fallback,
    input logic fallback_done,
    input logic [20:2] probe_word,
    input logic [3:0] probe_mask,
    output logic [3:0] covered,
    output logic [31:0] forwarded,
    output logic probe_hit, probe_conflict,
    output logic block_valid,
    output logic [16:0] block_line,
    output logic [15:0] block_mask,
    output logic [127:0] block_data,
    input logic block_taken, block_retired,
    output logic acceptance_snoop, retirement_snoop,
    output logic [16:0] acceptance_line, retirement_line,
    output logic [3:0] accepted_words
);
    logic active,sealed,last_buffered;
    logic [15:0] unit_tag;
    logic [1:0][127:0] contents;
    logic [1:0][15:0] bytes;
    logic [1:0] issued,retired;
    wire eligible=!pio&&write&&!last&&mask==15&&address[28:21]==8'h04&&address[4:0]==0;
    wire start_ok=reserve_ok&&!quiesce_req&&!active&&eligible;
    wire beat_matches=active&&!sealed&&!pio&&write&&mask==15&&address[28:21]==8'h04&&
                 address[20:5]==unit_tag&&address[4:2]==accepted_words[2:0]&&
                 last==(accepted_words==7);
    wire capture_last = !reset && !abort_unit && RETIRE_LAST && valid && beat_matches && last && !quiesce_req;
    wire final_ready = !abort_unit && RETIRE_LAST && last_buffered && whole_drained && !quiesce_req &&
                       valid && !pio && write && last && mask==15 && address[28:21]==8'h04 &&
                       address[20:5]==unit_tag && address[4:2]==7;
    assign ready=!reset&&!abort_unit&&valid&&(start_ok||(beat_matches&&!quiesce_req&&(!RETIRE_LAST||!last))||final_ready);
    wire malformed=active&&!sealed&&valid&&!beat_matches&&!pio;
    // The unacknowledged malformed beat waits while the prior posted prefix
    // drains. A fresh unsupported/alignment segment remains a direct caller.
    assign fallback=!reset&&!quiesce_req&&!abort_unit&&!active&&!eligible&&valid;
    assign acceptance_snoop=(ready&&!final_ready) || capture_last;
    assign acceptance_line=address[20:4];
    assign retirement_snoop=block_retired;
    assign retirement_line={unit_tag,retired[0]};
    wire first_pending=active&&issued==0&&(sealed||accepted_words>=4);
    wire second_pending=active&&issued==1&&sealed;
    assign block_valid=!reset&&(first_pending||second_pending)&&|bytes[issued[0]];
    assign block_line={unit_tag,issued[0]};
    assign block_data=contents[issued[0]];
    assign block_mask=bytes[issued[0]];
    wire whole_drained=sealed&&issued==2&&issued==retired;
    assign busy=active;
    assign unit_drained=active&&whole_drained&&accepted_words==8;
    assign quiesced=quiesce_req&&!active;
    always_comb begin
        covered=0;forwarded=0;
        if(active&&probe_word[20:5]==unit_tag) begin
            covered=bytes[probe_word[4]][4*probe_word[3:2]+:4];
            forwarded=contents[probe_word[4]][32*probe_word[3:2]+:32];
            // Conservative last-ready mode withholds pre-ACK final data;
            // the line conflict still blocks live physical/cache reads.
            if(RETIRE_LAST && last_buffered && probe_word[4:2]==7 && !final_ready)
                covered=0;
        end
    end
    assign probe_hit=probe_mask!=0 && (covered&probe_mask)==probe_mask;
    // Reserve both lines before the first ACK. A read of an as-yet
    // unaccepted word cannot start DIRECT and later race forwarding.
    assign probe_conflict=active&&probe_word[20:5]==unit_tag;
    always_ff @(posedge clk) begin
        if(reset) begin
            active<=0;sealed<=0;last_buffered<=0;unit_tag<=0;accepted_words<=0;bytes<=0;
            issued<=0;retired<=0;
        end else begin
            if((ready&&!final_ready) || capture_last) begin
                if(!active)begin
                    assert(start_ok);
                    active<=1;sealed<=0;unit_tag<=address[20:5];
                    accepted_words<=1;bytes<='{16'h0,16'h000f};
                    contents[0][31:0]<=data;issued<=0;retired<=0;
                end else begin
                    assert(beat_matches);
                    bytes[address[4]][4*address[3:2]+:4]<=mask;
                    contents[address[4]][32*address[3:2]+:32]<=data;
                    accepted_words<=accepted_words+1'b1;
                    if(last)begin sealed<=1;last_buffered<=RETIRE_LAST;end
                end
            end
            if(active && (quiesce_req || abort_unit || malformed || (valid&&pio)))sealed<=1;
            if(active && abort_unit)last_buffered<=0;
            if(block_taken) begin assert(block_valid);issued<=issued+1'b1; end
            if((first_pending||second_pending)&&!(|bytes[issued[0]])&&issued==retired) begin
                // Empty half of aborted/malformed unit, no pin operation.
                issued<=issued+1'b1;retired<=retired+1'b1;
            end
            if(block_retired)begin assert(retired<issued);retired<=retired+1'b1;end
            if(whole_drained && (!last_buffered||final_ready||quiesce_req))begin
                active<=0;sealed<=0;last_buffered<=0;bytes<=0;
            end
            assert(issued<=2 && retired<=issued);
            assert(!(fallback_done&&active));
        end
    end
endmodule
