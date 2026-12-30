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
    // One count covers the fixed sequence: four gradients in 0..6, five
    // squares in 7..13 and the level in 14. It wraps from idle to zero.
    localparam logic [3:0] IDLE = 15, COMPARE = 14;
    logic [3:0] step;
    assign ready = step == IDLE && !reset;
    // For oriented edges e0+e1+e2=0, so e.u equals
    // e0*(u0-u2) - e1*(u2-u1). Both differences fit signed 19 bits.
    // The parent holds the draw context through ready. Issue Ux, Uy,
    // Vx, Vy in clocks 1..4 and write the magnitudes in 3..6. The
    // operands and axis matter only while mip_mul is set.
    wire [2:0][17:0] coord = step[1] ? v : u;
    assign mip_mul = step>=1 && step<=4;
    assign mip_y = !step[0];
    // The area passes through the same register first, in clock 0.
    logic [46:0] gradient;
    wire is_gradient = step[2] || step[1];
    wire half = is_gradient && uv_half[step[2] && (step[1] || step[0])];
    wire negate = is_gradient && gradient[46];
    wire [46:0] doubled = half ? {gradient[45:0],1'b0} : gradient;
    wire [46:0] magnitude = (doubled ^ {47{negate}}) + 47'(negate);
    // Slots 3,0,1,2 hold Ux,Uy,Vx,Vy and slot 4 holds the area. Both
    // squares of one axis are read together, and the area last.
    (* ramstyle="MLAB, no_rw_check" *) logic [46:0] mags [5];
    wire area_write = step == 0;
    wire area_turn = step[3] && step[2];
    wire [2:0] write_slot = {area_write,step[1:0]};
    wire [2:0] read_slot = {area_turn,step[1],!area_turn && step[1]==step[0]};
    (* multstyle = "dsp" *) logic [30:0] square;
    logic [30:0] previous;
    logic [31:0] greatest;
    logic [38:0] grad;
    logic [7:0] bias_squared;
    logic signed [4:0] base_power;
    logic signed [6:0] power;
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
    function automatic logic [16:0] select_window(input logic [46:0] m, input logic [5:0] peak);
        logic [16:0] window;
        logic [61:0] padded;
        logic [31:0] low;
        logic [23:0] limb;
        logic [7:0] factor;
        (* multstyle = "dsp" *) logic [31:0] product;
        // No bit of m lies above peak, so the upper choices are already
        // zero in the two lowest groups. Only the lower ones need a gate.
        padded = {m,15'b0};
        low = peak[5] ? 32'd0 : padded[31:0];
        case (peak[4:3])
            0: limb = low[23:0] | padded[55:32];
            1: limb = low[31:8] | {2'b0,padded[61:40]};
            2: limb = padded[39:16];
            default: limb = padded[47:24];
        endcase
        factor = 8'h80 >> peak[2:0];
        product = limb * factor;
        window = 17'(product >> 7);
        return window;
    endfunction
    // The greatest of the four leading positions scales all gradients.
    // Each position is registered before it is compared. The last one
    // holds after clock 6, so uv_top is final from clock 7 on.
    logic [5:0] area_top, mag_top, last_top;
    wire [5:0] uv_top = last_top > mag_top ? last_top : mag_top;
    logic [16:0] normalized;
    wire [15:0] scaled = normalized[16:1] + 16'(normalized[0]);
    wire [31:0] axis_sum = {1'b0,previous}+{1'b0,square};

    // The squared bias is held times 4^(3-s), in 64..225, with s taken
    // out of the base power. A nonzero gradient then has its leading
    // base-four digit in one of three places. Normalizing it to
    // [2^28,2^30) lets one unsigned comparison against the squared area
    // resolve the level. Truncation below bit zero cannot affect a strict
    // lower bound. Either operand is zero exactly when its top digit is.
    function automatic logic [7:0] scaled_bias(input logic [3:0] d);
        logic [3:0] root;
        (* multstyle = "logic" *) logic [7:0] product;
        // Flycast uses one finer mip for D=3 than for neutral D=4.
        // Halving the footprint multiplies its square by 1/4.
        root = d[3] ? d : d[2] ? {d[2:0],1'b0} : {|d,3'b0};
        product = root*root;
        return product;
    endfunction
    wire [1:0] q = |grad[38:37] ? 2'd2 : {1'b0,|grad[36:35]};
    wire [29:0] candidate = q[1] ? grad[38:9] : q[0] ? grad[36:7] : grad[34:5];
    wire less = {1'b0,candidate} < square;
    wire signed [6:0] level = power + 7'($signed({1'b0,q} - 3'(less)));

    always_ff @(posedge clk) begin
        out_valid <= !reset && step == COMPARE;
        if (reset) step <= IDLE;
        else if (step != IDLE || valid) step <= step+1'b1;
        if (step == IDLE) begin
            max_drop <= 4'd3 + {1'b0,base_size};
            // Select the nearest mip level. Adding one to the squared
            // footprint exponent puts each transition at sqrt(2) * 2^n.
            // Match Flycast's approximate D=1 texture LOD bias. The other
            // offsets are -13+s. One more completes ~area_top below.
            base_power <= $signed({2'b0,base_size}) -
                          (bias[3] ? 5'sd9 : bias[2] ? 5'sd10 : bias[1] ? 5'sd11 : 5'sd14);
            bias_squared <= scaled_bias(bias);
            tag_q <= tag;
        end
        gradient <= step == IDLE ? area : mip_difference;
        mip_left <= 19'($signed(coord[0])) - 19'($signed(coord[2]));
        mip_right <= 19'($signed(coord[2])) - 19'($signed(coord[1]));
        if (!step[3]) mags[write_slot] <= magnitude;
        if (step < 7) last_top <= top({1'b0,magnitude});
        if (step == 1) area_top <= last_top;
        mag_top <= step == 4 ? last_top : uv_top;
        normalized <= select_window(mags[read_slot], area_turn ? area_top : uv_top);
        square <= scaled*scaled;
        previous <= square;
        // The first axis loads, and the second replaces it only if greater.
        if (step == 10 || (step == 12 && axis_sum > greatest)) greatest <= axis_sum;
        grad <= greatest*bias_squared;
        power <= 7'(base_power) + $signed({1'b0,mag_top}) + $signed({1'b1,~area_top});
        if (!reset && step == COMPARE) begin
            if (candidate[29:28] == 0 || square[30:28] == 0 || level < 0) reduction <= 0;
            else if (level > $signed({3'b0,max_drop})) reduction <= max_drop;
            else reduction <= level[3:0];
            out_tag <= tag_q;
        end
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset) valid |-> ready);
    assert property (@(posedge clk) disable iff (reset)
        step >= 8 && step != IDLE |-> mag_top == uv_top);
    assert property (@(posedge clk) disable iff (reset)
        step == COMPARE |-> square <= 31'h4000_0000 && greatest <= 32'h8000_0000 &&
            (grad == 0) == (candidate[29:28] == 0) &&
            (square == 0) == (square[30:28] == 0));
`endif
endmodule
