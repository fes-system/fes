// One sample in flight. Latch direct, all effect controls and EFREG epochs
// at acceptance. All arithmetic floors, including negative values.
module aica_wet_pcm (
    input logic clk, reset, start,
    input logic signed [31:0] direct_l, direct_r,
    input logic [15:0][15:0] efreg,
    input logic [15:0][8:0] routes, // packed EFSDL[3:0], EFPAN[4:0]
    input logic [3:0] mvol,
    input logic mono,dac18,
    output logic ready,valid,
    output logic signed [15:0] left,right
);
    typedef enum logic [2:0] {IDLE,GAIN,PAN,ADD,MASTER_L,MASTER_R,CLIP_R} state_t;
    state_t state;
    logic [15:0][15:0] effects;
    logic [15:0][8:0] controls;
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
    always_comb begin
        mul_input=0;mul_gain=0;
        case(state)
            GAIN: begin mul_input=32'($signed(effects[lane]));mul_gain=controls[lane][8:5];end
            PAN: begin mul_input=q15;mul_gain=4'd15-controls[lane][3:0];end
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
                sum_l<=direct_l;sum_r<=direct_r;effects<=efreg;controls<=routes;
                master_q<=mvol;mono_q<=mono;dac_q<=dac18;lane<=0;
                state<=GAIN;
            end
            GAIN: begin product_q<=product;state<=PAN;end
            PAN: begin near_q<=q15;product_q<=product;state<=ADD;end
            ADD: begin
                sum_l<=sum_l+(controls[lane][4] ? near_q : q15);
                sum_r<=sum_r+(controls[lane][4] ? q15 : near_q);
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
