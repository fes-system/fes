// Shared triangle footprint for mipmapped sprites and polygons. Texture
// coordinates remain perspective-correct in the sampler. Only the mip
// selector uses affine UV gradients, so visible spans can reuse one level.
module fes_holly_mip_affine (
    input logic clk, reset, valid,
    input logic [46:0] area,
    output logic mip_mul, mip_y,
    output logic signed [18:0] mip_left, mip_right,
    input logic signed [46:0] mip_difference,
    input logic [1:0] uv_half,
    input logic signed [2:0][17:0] u, v,
    input logic [2:0] base_size, tag,
    input logic [3:0] bias,
    output logic ready, out_valid,
    output logic [2:0] out_tag,
    output logic [3:0] reduction
);
    typedef logic signed [46:0] sum_t;
    typedef enum logic [2:0] {IDLE, DOT, SQUARES, WEIGHT, COMPARE} state_t;
    state_t state;
    assign ready = state == IDLE && !reset;
    // For oriented edges e0+e1+e2=0, so e.u equals
    // e0*(u0-u2) - e1*(u2-u1). Both differences fit signed 19 bits.
    // The parent holds the draw context through ready. Issue Ux, Uy,
    // Vx, Vy in DOT clocks 1..4 and write the magnitudes in 3..6.
    logic [2:0] phase;
    wire [2:0][17:0] coord = phase[1] ? v : u;
    assign mip_mul = state==DOT && phase>=1 && phase<=4;
    assign mip_y = !phase[0];
    sum_t gradient;
    wire [1:0] slot = phase[1:0]+2'd1;
    wire [46:0] magnitude = $unsigned(gradient[46] ? -gradient : gradient) << uv_half[slot[1]];
    (* ramstyle="MLAB, no_rw_check" *) logic [46:0] mags [4];
    logic [46:0] merged, next_mag, area_q;
    logic [2:0] issue, sq_index;
    logic sq_valid;
    (* multstyle = "dsp" *) logic [31:0] square;
    logic [31:0] area2, firstx, firsty;
    logic [32:0] column, row;
    logic [38:0] grad;
    logic [7:0] bias_squared;
    logic signed [6:0] base_power, scale_power;
    logic [3:0] max_drop;
    logic [2:0] tag_q;

    function automatic logic [5:0] top(input logic [47:0] n);
        logic [2:0] group;
        logic [7:0] b;
        logic [2:0] bit_i;
        group = 0;
        for (int i=1;i<6;i++) if (|n[i*8+:8]) group = 3'(i);
        b = n[{group,3'b0}+:8];
        bit_i = 0;
        for (int i=1;i<8;i++) if (b[i]) bit_i = 3'(i);
        return {group,bit_i};
    endfunction

    // Scale even small operands up to bit 14. These extra left
    // shifts are exact. Larger operands retain their original rounding.
    // The greater normalized square on each side lies in [2^28,2^30].
    function automatic logic [15:0] resize(input logic [46:0] m, input logic [5:0] peak);
        logic [16:0] window;
        window = 17'({m,15'b0} >> peak);
        return window[16:1] + 16'(window[0]);
    endfunction
    wire [5:0] area_top = top({1'b0,area_q});
    wire [5:0] uv_top = top({1'b0,merged});
    logic [5:0] mag_top;
    always_ff @(posedge clk) mag_top <= uv_top;
    wire [15:0] scaled = resize(issue==0 ? area_q : next_mag, issue==0 ? area_top : mag_top);

    // q fixes the leading digit of twice the weighted gradient in
    // base four. Normalizing by 4^q puts it in [2^28,2^30), so one
    // unsigned comparison against the squared area resolves the level.
    // Truncation below bit zero cannot affect a strict lower bound.
    logic [2:0] q;
    always_comb begin
        q = 0;
        for (int i=1;i<=5;i++)
            if (|grad[27+2*i+:2]) q=3'(i);
    end
    wire [29:0] candidate = 30'({grad,1'b0} >> {q,1'b0});
    wire less = {2'b0,candidate} < area2;
    wire signed [6:0] level = base_power + scale_power + $signed({4'b0,q}) - $signed({6'b0,less});
    wire [32:0] max_grad = column >= row ? column : row;


    always_ff @(posedge clk) begin
        out_valid <= !reset && state == COMPARE;
        if (state == DOT && phase>=3) mags[slot] <= magnitude;
        if (state == SQUARES) next_mag <= mags[issue[1:0]];
        sq_valid <= !reset && state == SQUARES && issue < 5;
        if (reset) begin
            state <= IDLE;
            phase <= 0;
            issue <= 0;
        end else case (state)
            IDLE: if (valid) begin
                state <= DOT;
                phase <= 0;
                area_q <= area;
                merged <= 0;
                max_drop <= 4'd3 + {1'b0,base_size};
                // Select the nearest mip level. Adding one to the squared
                // footprint exponent puts each transition at sqrt(2) * 2^n.
                // Match Flycast's approximate D=1 texture LOD bias.
                base_power <= $signed({4'b0,base_size}) -
                              (bias == 4'd1 ? 7'sd15 : 7'sd13);
                // Flycast uses one finer mip for D=3 than for neutral D=4.
                // Halving the footprint multiplies its square by 1/4.
                bias_squared <= bias == 4'd3 ? 8'd4 : bias*bias;
                tag_q <= tag;
            end
            DOT: begin
                phase <= phase+1'b1;
                mip_left <= 19'($signed(coord[0])) - 19'($signed(coord[2]));
                mip_right <= 19'($signed(coord[2])) - 19'($signed(coord[1]));
                gradient <= mip_difference;
                if (phase>=3) merged <= merged | magnitude;
                if (phase==6) begin
                    state <= SQUARES;
                    issue <= 0;
                end
            end
            SQUARES: begin
                if (issue < 5) begin
                    square <= scaled*scaled;
                    sq_index <= issue;
                    issue <= issue+1'b1;
                    scale_power <= $signed({1'b0,uv_top}) - $signed({1'b0,area_top});
                end
                if (sq_valid) case(sq_index)
                    0: area2 <= square;
                    1: firstx <= square;
                    2: firsty <= square;
                    3: column <= {1'b0,firstx}+{1'b0,square};
                    4: begin row <= {1'b0,firsty}+{1'b0,square}; state <= WEIGHT; end
                    default: ;
                endcase
            end
            WEIGHT: begin grad <= max_grad*bias_squared; state <= COMPARE; end
            COMPARE: begin
                if (grad == 0 || area2 == 0 || level < 0) reduction <= 0;
                else if (level > $signed({3'b0,max_drop})) reduction <= max_drop;
                else reduction <= level[3:0];
                out_tag <= tag_q;
                state <= IDLE;
            end
            default: state <= IDLE;
        endcase
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        state==SQUARES && issue>=1 && issue<=4 |-> mag_top==uv_top);
    assert property (@(posedge clk) disable iff (reset) valid |-> ready);
`endif
endmodule
