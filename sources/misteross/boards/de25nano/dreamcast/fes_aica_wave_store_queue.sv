module fes_aica_wave_store_queue (
    input logic clk, reset, soft_reset, enable,
    output logic quiescent,direct_owner_live,
    input logic [16:0] voice_line,
    output logic voice_line_conflict,
    input logic valid,write,dsp_owner,
    input logic [20:2] word_address,
    input logic [3:0] mask,
    input logic [31:0] wdata,
    output logic done,
    output logic [31:0] rdata,
    input logic look_hit,look_wait,
    input logic [31:0] look_data,
    output logic look_allowed,
    output logic bridge_valid,bridge_write,bridge_no_fill,
    output logic [20:2] bridge_word,
    output logic [3:0] bridge_mask,
    output logic [31:0] bridge_wdata,
    input logic bridge_started,bridge_done,bridge_idle,
    input logic [31:0] bridge_rdata,
    output logic snoop,
    output logic [20:2] snoop_word,
    output logic [31:0] posts,drains,forwards,barriers,
    output logic [3:0] occupancy,max_occupancy
);
    localparam N=8;
    typedef enum logic [1:0] {NONE,DIRECT,DRAIN} owner_t;
    owner_t owner;
    logic [2:0] head,tail;
    logic [20:2] address[N];
    logic [3:0] byte_en[N];
    logic [31:0] payload[N];
    logic favour_drain,drop_direct,direct_write;
    logic [20:2] direct_word;
    logic [31:0] direct_response_lanes;
    assign direct_owner_live=owner==DIRECT;
    assign quiescent=occupancy==0 && owner==NONE && bridge_idle;
    wire commit_direct=bridge_done && owner==DIRECT;
    wire commit_drain=bridge_done && owner==DRAIN;
    wire dsp_post=enable && valid && write && dsp_owner;
    wire accept_post=dsp_post && occupancy<N && !commit_drain && owner!=DIRECT && !reset && !soft_reset;
    logic line_conflict;
    logic [3:0] forward_mask;
    logic [31:0] forward_data;
    // Scan modulo FIFO in architectural order: each newer byte overwrites
    // older bytes. Exact-word, fully covered reads can be satisfied even
    // while SDRAM retains the old contents. Other same-line reads wait.
    always_comb begin
        voice_line_conflict=0;
        for(int i=0;i<N;i++)
            if(i<occupancy && address[head+3'(i)][20:4]==voice_line)voice_line_conflict=1;
        line_conflict=0;forward_mask=0;forward_data=0;
        for(int i=0;i<N;i++)begin
            if(i<occupancy && address[head+3'(i)][20:4]==word_address[20:4]) begin
                line_conflict=1;
                if(address[head+3'(i)]==word_address)begin
                    forward_mask|=byte_en[head+3'(i)];
                    for(int j=0;j<4;j++)
                        if(byte_en[head+3'(i)][j])
                            forward_data[8*j+:8]=payload[head+3'(i)][8*j+:8];
                end
            end
        end
    end
    wire forward=valid && !write && mask!=0 && (forward_mask&mask)==mask &&
                 owner!=DIRECT && !reset;
    assign look_allowed=valid && !write && !line_conflict && owner!=DIRECT &&
                        bridge_idle && !reset && !soft_reset;
    wire accept_look=look_allowed&&look_hit;
    // The full line stays poisoned for speculation. Only a direct consumer
    // whose architecturally requested bytes are all disjoint may bypass.
    // Disjoint bytes may come from the physical word while older posted
    // stores still own other lanes. Partial overlap still drains first.
    wire direct_read_safe = !line_conflict || (mask!=0 && (forward_mask&mask)==0);
    wire direct_valid=!soft_reset && valid && !dsp_post && !forward &&
                      (write ? occupancy==0 : direct_read_safe && !look_hit && !look_wait);
    wire choose_drain=occupancy!=0 && (!direct_valid || favour_drain);
    assign bridge_valid=!reset && owner==NONE && bridge_idle && (choose_drain || direct_valid);
    assign bridge_write=choose_drain || write;
    assign bridge_no_fill=!choose_drain && !write && line_conflict;
    assign bridge_word=choose_drain ? address[head] : word_address;
    assign bridge_mask=choose_drain ? byte_en[head] : mask;
    assign bridge_wdata=choose_drain ? payload[head] : wdata;
    assign done=!reset&&!soft_reset&&(accept_post||forward||accept_look||(commit_direct&&!drop_direct));
    assign rdata=forward?forward_data:accept_look?look_data:bridge_rdata & direct_response_lanes;
    // Independent speculation is poisoned both at architectural acceptance
    // and after pin commit. The latter handles speculative reads racing the
    // interval during which SRAM still held old data. No two distinct
    // commits share this one snoop port in one clock.
    assign snoop=!reset&&(accept_post||commit_drain||(commit_direct&&direct_write));
    assign snoop_word=commit_drain?address[head]:commit_direct?direct_word:word_address;
    always_ff @(posedge clk) begin
        if(reset)begin
            owner<=NONE;head<=0;tail<=0;occupancy<=0;
            favour_drain<=0;direct_response_lanes<=0;drop_direct<=0;direct_write<=0;posts<=0;drains<=0;forwards<=0;barriers<=0;max_occupancy<=0;
        end else begin
            assert(occupancy<=N);
            assert(!(commit_drain&&accept_post));
            assert(!commit_drain || occupancy!=0);
            if(bridge_started)begin
                assert(owner==NONE&&bridge_valid);
                owner<=choose_drain?DRAIN:DIRECT;
                favour_drain<=!choose_drain;
                if(!choose_drain)begin
                    direct_write<=bridge_write;direct_word<=bridge_word;drop_direct<=0;
                    for(int j=0;j<4;j++)direct_response_lanes[8*j+:8]<={8{!bridge_no_fill || mask[j]}};
                end
            end
            if(owner==DIRECT && soft_reset)drop_direct<=1;
            if(bridge_done)begin
                assert(owner!=NONE);
                owner<=NONE;
            end
            if(accept_post)begin
                address[tail]<=word_address;byte_en[tail]<=mask;payload[tail]<=wdata;
                tail<=tail+1'b1;posts<=posts+1;
            end
            if(commit_drain)begin head<=head+1'b1;drains<=drains+1;end
            case({accept_post,commit_drain})
                2'b10: occupancy<=occupancy+1'b1;
                2'b01: occupancy<=occupancy-1'b1;
                default: ;
            endcase
            if(occupancy>max_occupancy)max_occupancy<=occupancy;
            if(forward)forwards<=forwards+1;
            if(valid && write && !dsp_post && occupancy!=0)barriers<=barriers+1;
        end
    end
endmodule
