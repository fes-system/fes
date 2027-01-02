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
    logic signed [31:0] sum_l,sum_r;
    // Direct capture of product >>> 15 lets Quartus pack into 1 DSP block.
    logic signed [31:0] product_q;
    function automatic logic signed [16:0] gain(input logic [3:0] value);
        case(value)
            0:return 0; 1:return 256; 2:return 362; 3:return 512;
            4:return 724; 5:return 1024; 6:return 1448; 7:return 2048;
            8:return 2896; 9:return 4096; 10:return 5792; 11:return 8192;
            12:return 11585; 13:return 16384; 14:return 23170; 15:return 32768;
            default:return 0;
        endcase
    endfunction
    wire [2:0] sub = lane[2:0];
    wire signed [15:0] q15 = product_q[15:0];
    wire clip_ovf = dac_q ? (product_q[31:17] != {15{product_q[31]}})
                          : (product_q[31:15] != {17{product_q[31]}});
    wire signed [15:0] clipped = clip_ovf ? (product_q[31] ? 16'sh8000 : 16'sh7fff)
                                          : $signed(dac_q ? product_q[17:2] : product_q[15:0]);
    // While computing the panned value, add the direct value to its
    // destination. The next cycle adds the panned result to the other.
    wire update_left = controls[sub][4] == (state==PAN);
    wire combine=state==MASTER_L || state==MASTER_R;
    wire signed [31:0] operand_a=combine || update_left ? sum_l : sum_r;
    wire signed [31:0] operand_b=combine ? sum_r : 32'(q15);
    wire signed [32:0] total=33'(operand_a)+33'(operand_b);
    wire signed [31:0] updated=total[31:0];
    wire signed [31:0] mono_mix=total[32:1];
    assign ready=!reset && state==IDLE;
    wire signed [15:0] lo_src = (state == GAIN) ? $signed(effects[sub]) : q15;
    wire signed [31:0] hi_src = mono_q ? mono_mix : (state == MASTER_R ? sum_r : sum_l);
    wire signed [31:0] mul_input = combine ? hi_src : 32'(lo_src);
    wire [3:0] mul_gain = combine ? master_q : (state == GAIN ? controls[sub][8:5] : ~controls[sub][3:0]);
    /* verilator lint_off UNUSEDSIGNAL */
    (* multstyle = "dsp" *) wire signed [48:0] product=mul_input*gain(mul_gain);
    /* verilator lint_on UNUSEDSIGNAL */
    // 2x8 half-shift with 1-bit sload=(state==IDLE) select.
    wire load_en = !reset && (state == IDLE) && start;
    wire shift_en = (state == ADD) && (&sub);
    wire lo_en = load_en || shift_en;
    wire acc_en = !reset && (state == PAN || state == ADD);
    wire sum_l_en = load_en || (acc_en && update_left);
    wire sum_r_en = load_en || (acc_en && !update_left);
    always_ff @(posedge clk) begin
        if (sum_l_en) sum_l <= (state == IDLE) ? direct_l : updated;
        if (sum_r_en) sum_r <= (state == IDLE) ? direct_r : updated;
        if (load_en) begin
            effects[15:8]  <= efreg[15:8];
            controls[15:8] <= routes[15:8];
        end
        if (lo_en) begin
            effects[7:0]  <= (state == IDLE) ? efreg[7:0]  : effects[15:8];
            controls[7:0] <= (state == IDLE) ? routes[7:0] : controls[15:8];
        end
    end
    always_ff @(posedge clk) begin
        valid<=0;
        if(reset) begin state<=IDLE;left<=0;right<=0;end
        else case(state)
            IDLE: if(start) begin
                master_q<=mvol;mono_q<=mono;dac_q<=dac18;lane<=0;
                state<=GAIN;
            end
            GAIN: begin product_q<=product[46:15];state<=PAN;end
            PAN: begin product_q<=product[46:15];state<=ADD;end
            ADD: begin
                if(&lane) state<=MASTER_L;
                else begin lane<=lane+1'b1;state<=GAIN;end
            end
            MASTER_L: begin product_q<=product[46:15];state<=MASTER_R;end
            MASTER_R: begin left<=clipped;product_q<=product[46:15];state<=CLIP_R;end
            CLIP_R: begin right<=clipped;valid<=1;state<=IDLE;end
            default:state<=IDLE;
        endcase
    end
endmodule
