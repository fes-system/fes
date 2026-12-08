// One sample in flight. Latch direct, the EFREG epoch
// at acceptance. All arithmetic floors, including negative values.
module aica_wet_pcm (
    input logic clk, reset, start,
    input logic signed [31:0] direct_l, direct_r,
    input logic [15:0][15:0] efreg,
    input logic [8:0] route, // current lane: packed EFSDL[3:0], EFPAN[4:0]
    output logic route_next,
    output logic [3:0] route_next_lane,
    input logic [3:0] mvol,
    input logic mono,dac18,
    output logic ready,valid,
    output logic signed [15:0] left,right
);
    typedef enum logic [2:0] {IDLE,GAIN,PAN,ADD,MASTER_L,MASTER_R,CLIP_R} state_t;
    state_t state;
    logic [15:0][15:0] effects;
    logic [3:0] lane, master_q;
    logic mono_q,dac_q;
    logic signed [31:0] sum_l,sum_r,near_q;
    logic signed [48:0] product_q;
    logic signed [31:0] mul_input;
    logic [3:0] mul_gain;
    function automatic logic signed [16:0] gain(input logic [3:0] value);
        case(value)
            0:return 0; 1:return 256; 2:return 362; 3:return 512;
            4:return 724; 5:return 1024; 6:return 1448; 7:return 2048;
            8:return 2896; 9:return 4096; 10:return 5792; 11:return 8192;
            12:return 11585; 13:return 16384; 14:return 23170; 15:return 32768;
            default:return 0;
        endcase
    endfunction
    function automatic logic signed [15:0] clip(input logic signed [48:0] x);
        if(x>49'sd32767) return 16'sh7fff;
        if(x<-49'sd32768) return 16'sh8000;
        return 16'(x);
    endfunction
    wire signed [32:0] mono_sum=33'(sum_l)+33'(sum_r);
    wire signed [31:0] mono_mix=32'(mono_sum>>>1);
    wire signed [31:0] q15=32'(product_q>>>15);
    wire signed [48:0] mastered=product_q >>> (dac_q ? 17 : 15);
    assign ready=!reset && state==IDLE;
    assign route_next=!reset && state==ADD && !(&lane);
    assign route_next_lane=lane+4'd1;
    always_comb begin
        mul_input=0;mul_gain=0;
        case(state)
            GAIN: begin mul_input=32'($signed(effects[lane]));mul_gain=route[8:5];end
            PAN: begin mul_input=q15;mul_gain=4'd15-route[3:0];end
            MASTER_L: begin mul_input=mono_q ? mono_mix : sum_l;mul_gain=master_q;end
            MASTER_R: begin mul_input=mono_q ? mono_mix : sum_r;mul_gain=master_q;end
            default: ;
        endcase
    end
    (* multstyle = "dsp" *) wire signed [48:0] product=mul_input*gain(mul_gain);
    always_ff @(posedge clk) begin
        valid<=0;
        if(reset) begin state<=IDLE;left<=0;right<=0;end
        else case(state)
            IDLE: if(start) begin
                sum_l<=direct_l;sum_r<=direct_r;effects<=efreg;
                master_q<=mvol;mono_q<=mono;dac_q<=dac18;lane<=0;
                state<=GAIN;
            end
            GAIN: begin product_q<=product;state<=PAN;end
            PAN: begin near_q<=q15;product_q<=product;state<=ADD;end
            ADD: begin
                sum_l<=sum_l+(route[4] ? near_q : q15);
                sum_r<=sum_r+(route[4] ? q15 : near_q);
                if(&lane) state<=MASTER_L;
                else begin lane<=lane+1'b1;state<=GAIN;end
            end
            MASTER_L: begin product_q<=product;state<=MASTER_R;end
            MASTER_R: begin left<=clip(mastered);product_q<=product;state<=CLIP_R;end
            CLIP_R: begin right<=clip(mastered);valid<=1;state<=IDLE;end
            default:state<=IDLE;
        endcase
    end
endmodule

// Exactly four concurrent route epochs. Zero is virtual and all five writable
// versions for one lane are protected by that lane's pre-edge epoch pointers.
/* verilator lint_off DECLFILENAME */
module aica_wet_route_versions (
    input logic clk, reset, write_route,
    input logic [3:0] write_lane,
    input logic [1:0] write_bytes,
    input logic [8:0] write_route_data,
    input logic frame_capture, finish_capture, join_now, next_route,
    input logic [3:0] next_lane,
    output logic [8:0] route
);
    /* verilator lint_on DECLFILENAME */
    logic [15:0][2:0] live_version, frame_version, accepted_version, pcm_version;
    logic [15:0][8:0] live_data;
    logic [2:0] free_version, read_version;
    logic [8:0] new_data, read_q;
    logic zero_q;
    wire write_enable=!reset && write_route && (|write_bytes);
    wire read_issue=!reset && (join_now || next_route);
    wire [3:0] read_lane=join_now ? 4'd0 : next_lane;
    assign read_version=join_now ? accepted_version[0] : pcm_version[next_lane];

    always_comb begin
        free_version=0;
        for (int version=5; version>=1; version--)
            if (3'(version)!=live_version[write_lane] &&
                3'(version)!=frame_version[write_lane] &&
                3'(version)!=accepted_version[write_lane] &&
                3'(version)!=pcm_version[write_lane])
                free_version=3'(version);
        new_data=live_data[write_lane];
        if (write_bytes[0]) new_data[4:0]=write_route_data[4:0];
        if (write_bytes[1]) new_data[8:5]=write_route_data[8:5];
    end

    // Independent full-word write and synchronous read with hold. No reset,
    // power-up contents or same-address mixed-port semantics are required.
    (* ramstyle = "M20K, no_rw_check" *) logic [8:0] route_mem [0:127];
    wire [6:0] write_addr={write_lane,free_version};
    wire [6:0] read_addr={read_lane,read_version};
    wire read_enable=read_issue && (read_version!=0);
    always_ff @(posedge clk) begin
        if (write_enable)
            route_mem[write_addr]<=new_data;
        if (read_enable)
            read_q<=route_mem[read_addr];
    end
    assign route=zero_q ? 9'd0 : read_q;

    always_ff @(posedge clk) begin
        if (reset) begin
            live_version<='0;
            frame_version<='0;
            accepted_version<='0;
            pcm_version<='0;
            live_data<='0;
            zero_q<=1;
        end else begin
            if (write_enable) begin
                live_version[write_lane]<=free_version;
                live_data[write_lane]<=new_data;
            end
            if (frame_capture) frame_version<=live_version;
            if (finish_capture) accepted_version<=frame_version;
            if (join_now) pcm_version<=accepted_version;
            if (read_issue) zero_q<=read_version==0;
        end
    end
`ifdef VERILATOR
    always_ff @(posedge clk) begin
        assert (!write_enable || free_version!=0);
        assert (!(write_enable && read_enable && write_addr==read_addr));
        assert (!(join_now && next_route));
    end
`endif
endmodule
