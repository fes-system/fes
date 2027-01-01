module fes_holly_plod_setup (
    input logic clk,reset,clear,start,
    input logic [46:0] area,
    input logic wide_xy, wide_domain,
    input logic signed [2:0][27:0] dx,dy,
    input logic signed [2:0][17:0] u,v,
    input logic [2:0][31:0] q,
    input logic [1:0] uv_shift,uv_shift_v,
    input logic signed [17:0] u_center,v_center,
    output logic busy,valid,
    output logic signed [5:0] exponent,
    output logic [71:0] coeff
);
    typedef enum logic [3:0] {IDLE, SCAN, NORMALIZE, EDGE, UV, DOT, D_NORM, RCP, SCALE_READ, SCALE_USE, PUB_READ, PUB_USE, EDGE_STORE, SCALE_ROUND, PUB_ROUND} state_t;
    state_t state;
    assign busy=state!=IDLE;
    // sx is the edge shift, then the dot shift, then the coefficient shift.
    logic [4:0] sx,sq;
    // Area position, negated when the edge shift is added, then every shift.
    logic signed [8:0] exponent_sum;
    logic [16:0] mant_area;
    logic [17:0] recip;
    logic [17:0] remainder;
    // A marker starts at bit 0 and reaches bit 16 before the last pair.
    wire last_pair = recip[16];
    logic [2:0] component;
    logic [1:0] vertex;
    (* ramstyle = "M20K, no_rw_check" *) logic signed [37:0] dots[8];
    logic signed [37:0] dot_read,acc;
    // Both setup phases share one explicit memory write port.
    always_ff @(posedge clk) begin
        if(state==SCALE_READ||state==PUB_READ) dot_read<=dots[component];
        if(!(reset||clear) && ((state==DOT && vertex==2)||state==SCALE_USE))
            dots[component]<=next_sum;
    end
    // Normalization needs only the highest set bit of each unsigned
    // maximum. OR preserves that bit, including across zero inputs.
    // The Q range check below also tests only a power-of-two boundary.
    // One mask and one encoder serve the area, edge, Q, dot and scaled
    // coefficient ranges in turn. Position 0 means an empty mask.
    logic [37:0] late_bits;
    function automatic logic [5:0] top(input logic [37:0] x);
        logic [5:0] result;
        result=0;
        for(int i=0;i<38;i++) if(x[i])result=6'(i+1);
        return result;
    endfunction
    logic scan_y, allow, extended_area;
    wire signed [27:0] scan_edge = scan_y ? $signed(dy[vertex]) : $signed(dx[vertex]);
    // SCAN visits the three X edges then the three Y edges. Use the same
    // vertex/axis to visit the three U values then the three V values.
    wire signed [17:0] scan_raw_uv = scan_y ? $signed(v[vertex]) : $signed(u[vertex]);
    wire signed [17:0] scan_center = scan_y ? v_center : u_center;
    wire signed [18:0] scan_relative = 19'(scan_raw_uv)-19'(scan_center);
    // Only the active axis needs the subtract and barrel shift. Legacy
    // callers tie both shift ports, while half-UV Direct uses p-h per axis.
    wire [1:0] scan_shift = scan_y ? uv_shift_v : uv_shift;
    wire signed [17:0] scan_uv = 18'(scan_relative>>>scan_shift);
    wire signed [11:0] scan_uv_q10 = 12'((19'(scan_uv)+19'sd8)>>>4);
    // In [-32768,32752): the top bits agree and it does not round up to 2048.
    wire scan_uv_ok=(&scan_uv[17:15]) || (!(|scan_uv[17:15]) && !(&scan_uv[14:4]));
    wire [31:0] scan_q = q[vertex];
    // The area is encoded whole. Edges, Q and dots shift their leading
    // bit down to 16, 13 and 16; Q is stored three places up to match.
    // Coefficients shift down to 10. Smaller values do not shift.
    wire [4:0] norm_base = state==SCAN ? 5'd0 : state==PUB_READ ? 5'd11 : 5'd17;
    wire [6:0] norm_diff = {1'b0,top(late_bits)}-{2'd0,norm_base};
    wire [5:0] norm = norm_diff[6] ? 6'd0 : norm_diff[5:0];
    wire first_scan = state==SCAN && !scan_y && vertex==0;
    // The leading bit is always placed at 16 for the existing RCP state.
    // Wide XY uses Q20.6 instead of Q12.14, so area and edges both
    // change units by 256. The area launch threshold uses those units.
    // Spend one additional edge on each use of the shared shifter.
    // 39 bits keep negative sign and the original positive half rounding.
    // DOT max is three signed 18x18 products, below 2^36.
    // EDGE_STORE consumes yesterday's rounded edge. Use that free round
    // beat for unsigned Q on the X scan, then save it on the next EDGE.
    wire round_q = state==EDGE_STORE && !scan_y;
    wire signed [37:0] round_in = state==EDGE ? 38'(scan_edge) :
                                    round_q ? $signed({6'd0,scan_q}) : $signed(dot_read);
    wire [5:0] round_shift = round_q ? 6'(sq) : 6'(sx);
    // Append a guard bit before arithmetic shift. Adding that guard bit
    // after the shift is identical to adding a positive half before it.
    // Every consumer uses at most the low 18 bits. For publication
    // the common component exponent leaves a magnitude at most 2048,
    // including the final round, before clamping to 12 bits.
    // NORMALIZE owns the shifter before any rounded coefficient.
    // The leading area bit lies in [8,46], so eight appended zeros
    // and a displacement of its position above bit 8 preserve exactly the low 17 bits.
    wire signed [54:0] shift_input = state==NORMALIZE ?
        $signed({area,8'b0}) : 55'($signed({round_in,1'b0}));
    wire [5:0] shift_amount = state==NORMALIZE ? exponent_sum[5:0] : round_shift;
    // Coarse select a 26-bit signed window, then move its 19 live
    // bits with one unsigned scale. Multiplication drops only the
    // seven unselected low and high bits of the original window.
    // No displacement passes 38, so there are only five coarse steps.
    wire [25:0] window = shift_amount[5] ? 26'(shift_input>>>32) :
                         26'(shift_input>>>{shift_amount[4:3],3'b0});
    wire [7:0] window_scale = 8'h80 >> shift_amount[2:0];
    (* multstyle = "dsp" *) wire [25:0] product_window = window * window_scale;
    wire unused_window = &{1'b0,product_window[6:0]};
    wire signed [18:0] round_guard = $signed(product_window[25:7]);
`ifdef VERILATOR
    always_ff @(posedge clk) if (!reset && !clear)
        assert(round_guard == 19'(shift_input>>>shift_amount));
`endif
    wire [16:0] area_head = round_guard[16:0];
    logic signed [17:0] rounded;
    always_ff @(posedge clk) if(state==EDGE || round_q || state==SCALE_ROUND || state==PUB_ROUND) begin
        rounded<=$signed(round_guard[18:1])+$signed({17'd0,round_guard[0]});
`ifdef VERILATOR
        if(!reset&&!clear) assert(round_shift<=25);
`endif
    end
    logic q_pending;
    logic [1:0] q_vertex;
    always_ff @(posedge clk) begin
        if (reset || clear) q_pending<=0;
        else begin
            q_pending<=round_q;
            if (round_q) q_vertex<=vertex;
        end
    end
`ifdef VERILATOR
    logic [14:0] expected_q;
    always_ff @(posedge clk) if (round_q)
        expected_q<=15'((33'(scan_q)+(sq!=0?(33'd1<<(sq-1)):33'd0))>>sq);
    assert property (@(posedge clk) disable iff (reset || clear)
        q_pending |-> state==EDGE && 15'(rounded)==expected_q);
`endif
    wire signed [11:0] coefficient = rounded>2047 ? 12'sd2047 : rounded< -2048 ? -12'sd2048 : 12'(rounded);
    wire signed [8:0] exponent_calc=exponent_sum-9'sd24;
    wire add_shift = first_scan || state==NORMALIZE || state==D_NORM ||
                     (state==EDGE && !scan_y && vertex==0) || (state==PUB_READ && component==0);
    always_ff @(posedge clk) begin
        if(state==IDLE) exponent_sum<=0;
        else if(add_shift) exponent_sum<=9'(norm)+(exponent_sum^{9{state==NORMALIZE}})+9'(state==NORMALIZE);
        if(state==NORMALIZE||state==D_NORM||state==PUB_READ) sx<=norm[4:0];
        if(state==EDGE) sq<=norm[4:0];
    end
    logic signed [17:0] ml,mr;
    (* multstyle = "dsp" *) logic signed [35:0] product;
    assign product=ml*mr;
    // The setup engine uses one multiplier. Store its operand vectors as
    // left and right banks and request the next operands one edge ahead.
    // The full 18-bit words preserve sign extension for U/V and DX/DY.
    localparam logic [1:0] L_X=0,L_Y=1,L_Q=2;
    localparam logic [2:0] R_U=0,R_V=1,R_ZU=2,R_ZV=3,R_Q=4;
    (* ramstyle="M20K, no_rw_check" *) logic signed [17:0] left_operands[16];
    (* ramstyle="M20K, no_rw_check" *) logic signed [17:0] right_operands[32];
    logic signed [17:0] left_read,right_read,left_wdata,right_wdata;
    logic [3:0] left_raddr,left_waddr;
    logic [4:0] right_raddr,right_waddr;
    logic rd_en,left_wr_en,right_wr_en;
    wire [1:0] following_vertex=vertex==2 ? 2'd0 : vertex+1'b1;
    wire [2:0] following_component=component+3'(vertex==2);
    wire [2:0] following_dot_right=(following_component==0||following_component==3) ? R_ZU :
        (following_component==1||following_component==4) ? R_ZV : R_Q;
    // The accumulator holds one half during UV, so the sum is rounded.
    wire signed [15:0] uv_result=next_sum[25:10];
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset || clear) state==UV |-> acc==512);
`endif
    always_comb begin
        rd_en=0;left_raddr='0;right_raddr='0;
        left_wr_en=0;right_wr_en=0;
        left_waddr='0;right_waddr='0;
        left_wdata={rounded[17:15] & {3{state==EDGE_STORE}},rounded[14:0]};
        right_wdata=state==SCAN ? 18'(scan_uv_q10) : state==UV ? 18'(uv_result) : $signed({3'd0,rounded[14:0]});
        if(!reset&&!clear) begin
            if (state==EDGE_STORE) begin
                left_wr_en=1;left_waddr={scan_y ? L_Y : L_X,vertex};
                if(scan_y&&vertex==2) begin
                    rd_en=1;left_raddr={L_Q,2'd0};right_raddr={R_U,2'd0};
                end
            end else if(q_pending) begin
                left_wr_en=1;left_waddr={L_Q,q_vertex};
            end
            if (state==SCAN) begin
                right_wr_en=1;right_waddr={scan_y ? R_V : R_U,vertex};
            end else if (q_pending) begin
                right_wr_en=1;right_waddr={R_Q,q_vertex};
            end
            if (state==UV) begin
                right_wr_en=1;right_waddr={component==0 ? R_ZU : R_ZV,vertex};
                rd_en=1;
                if(component==1&&vertex==2) begin
                    left_raddr={L_X,2'd0};right_raddr={R_ZU,2'd0};
                end else begin
                    left_raddr={L_Q,following_vertex};
                    right_raddr={following_component==0 ? R_U : R_V,following_vertex};
                end
            end else if (state==DOT && !(component==5&&vertex==2)) begin
                rd_en=1;left_raddr={following_component<3 ? L_X : L_Y,following_vertex};
                right_raddr={following_dot_right,following_vertex};
            end
        end
    end
    always_ff @(posedge clk) begin
        if(left_wr_en) left_operands[left_waddr]<=left_wdata;
        if(right_wr_en) right_operands[right_waddr]<=right_wdata;
        if(rd_en) begin
            left_read<=left_operands[left_raddr];
            right_read<=right_operands[right_raddr];
        end
    end
`ifdef VERILATOR
    assert property (@(posedge clk) rd_en && left_wr_en |-> left_raddr!=left_waddr);
    assert property (@(posedge clk) rd_en && right_wr_en |-> right_raddr!=right_waddr);
`endif
    // The accumulator is zero in SCAN, so the edges use the same magnitude path.
    wire signed [37:0] next_sum=acc+(state==SCAN ? 38'(scan_edge) : 38'(product));
    // The accumulator is zero in SCALE_USE, so the sum is the product.
    wire signed [37:0] late_value = next_sum;
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset || clear) state==SCALE_USE |-> acc==0);
`endif
    wire [37:0] late_abs = $unsigned(late_value<0 ? -late_value : late_value);
    // Start loads the area, SCAN collects the edges, and NORMALIZE swaps in
    // the Q mask. D_NORM consumes the DOT mask before SCALE reuses the register.
    // Keep magnitude formation unsigned, including the most negative input.
    always_ff @(posedge clk) begin
        if (!reset && !clear) begin
            if (state==IDLE) late_bits <= area[46:9];
            else if (state==SCAN) late_bits <= (first_scan ? 38'd0 : late_bits) | late_abs;
            else if (state==NORMALIZE) late_bits <= {3'd0,recip,17'd0};
            else if ((state==EDGE_STORE && scan_y && vertex==2) ||
                (state==RCP && last_pair)) late_bits <= '0;
            else if ((state==DOT && vertex==2) || state==SCALE_USE)
                late_bits <= late_bits | late_abs;
        end
    end
    // Nine equal pairs give the 17 quotient bits after one leading zero.
    // The remainder keeps its signed trial difference: a negative one adds
    // the divisor back in the next step, so no restoring mux is needed.
    // Every difference lies in [-mant_area,mant_area), so bit 17 is its
    // sign. The doubled value is even, so its low bit carries the +1.
    wire subtract_hi = !remainder[17];
    wire [17:0] first_diff = {remainder[16:0],subtract_hi} + ({1'b0,mant_area} ^ {18{subtract_hi}});
    wire pair_hi = !first_diff[17];
    wire [17:0] second_diff = {first_diff[16:0],pair_hi} + ({1'b0,mant_area} ^ {18{pair_hi}});
    wire pair_lo = !second_diff[17];
`ifdef VERILATOR
    always_ff @(posedge clk) if (!reset && !clear && state==RCP) begin
        assert(mant_area[16] && $signed(remainder)<$signed({1'b0,mant_area}) &&
               $signed(remainder)>=-$signed({1'b0,mant_area}));
    end
`endif
    always_comb begin
        // The product is used only in UV, DOT and SCALE_USE.
        ml=state==SCALE_USE ? rounded : left_read;
        mr=state==SCALE_USE ? $signed(recip) : right_read;
    end
`ifdef VERILATOR
    logic [46:0] setup_area;
    logic setup_wide;
    logic signed [2:0][27:0] setup_dx,setup_dy;
    logic signed [2:0][17:0] setup_u,setup_v;
    logic [2:0][31:0] setup_q;
    logic [1:0] setup_uv_shift,setup_uv_shift_v;
    logic signed [17:0] setup_u_center,setup_v_center;
    always_ff @(posedge clk) begin
        if(start && !busy) begin
            setup_area<=area;setup_wide<=wide_xy;setup_dx<=dx;setup_dy<=dy;setup_u<=u;setup_v<=v;setup_q<=q;
            setup_uv_shift<=uv_shift;setup_uv_shift_v<=uv_shift_v;setup_u_center<=u_center;setup_v_center<=v_center;
        end
        if(!reset && !clear && (state==SCAN || state==NORMALIZE || state==EDGE || state==EDGE_STORE))
            assert({area,wide_xy,dx,dy,u,v,q,uv_shift,uv_shift_v,u_center,v_center}==
                   {setup_area,setup_wide,setup_dx,setup_dy,setup_u,setup_v,setup_q,
                    setup_uv_shift,setup_uv_shift_v,setup_u_center,setup_v_center})
            else $fatal(1,"mate setup input ownership changed during normalization");
    end
`endif
    // UV products start from one half, to round.
    wire uv_next = state==EDGE_STORE || (state==UV && !(component==1&&vertex==2));
    // Only a dot product accumulates. Every other state leaves its start value.
    always_ff @(posedge clk) acc<=state==DOT && vertex!=2 ? next_sum : 38'(uv_next)<<9;
    always_ff @(posedge clk) begin
        if(reset||clear) begin state<=IDLE;valid<=0;end
        else case(state)
            IDLE:begin
                recip<=0;
                if(start) begin
                    valid<=0;
                    extended_area<=wide_domain || wide_xy || (|area[46:28]);
                    if(!area[46] && area >= (wide_xy ? 47'd256 : 47'd65536)) begin
                        allow<=1;
                        vertex<=0; scan_y<=0; state<=SCAN;
                    end
                end
            end
            SCAN:begin
                if(!scan_y) begin
                    // The reciprocal is idle here, so it collects the Q mask.
                    recip<=recip | scan_q[31:14];
                    allow<=allow && scan_q>=32'd4096 && scan_uv_ok;
                end else begin
                    allow<=allow && scan_uv_ok;
                end
                if(vertex==2) begin
                    vertex<=0;
                    if(scan_y) begin scan_y<=0;state<=NORMALIZE;end
                    else scan_y<=1;
                end else vertex<=vertex+1'b1;
            end
            NORMALIZE:begin
                mant_area<=area_head;
                state<=allow ? EDGE : IDLE;
            end
            EDGE:state<=EDGE_STORE;
            EDGE_STORE:begin
                state<=EDGE;
                if(vertex==2) begin
                    vertex<=0;
                    if(scan_y) begin
                        state<=UV; component<=0;
                    end else scan_y<=1;
                end else vertex<=vertex+1'b1;
            end
            UV:begin
                if(vertex==2)begin
                    vertex<=0;
                    if(component==1)begin component<=0;state<=DOT;end
                    else component<=1;
                end else vertex<=vertex+1'b1;
            end
            DOT:begin
                if(vertex==2)begin
                    vertex<=0;
                    if(component==5)state<=D_NORM;
                    else component<=component+1'b1;
                end else vertex<=vertex+1'b1;
            end
            D_NORM:begin
                remainder<=18'd16384;recip<=18'd1;state<=RCP;
            end
            RCP:begin
                remainder<=second_diff;
                recip<={recip[15:0],pair_hi,pair_lo};
                if(last_pair)begin component<=0;state<=SCALE_READ;end
            end
            SCALE_READ:state<=SCALE_ROUND;
            SCALE_ROUND:state<=SCALE_USE;
            SCALE_USE:begin
                if(component==5)begin state<=PUB_READ;component<=0;end
                else begin component<=component+1'b1;state<=SCALE_READ;end
            end
            PUB_READ:state<=PUB_ROUND;
            PUB_ROUND:state<=PUB_USE;
            PUB_USE:begin
                coeff<={coeff[59:0],coefficient};
                if(component==5)begin
                    exponent<=6'(exponent_calc);
                    // Preserve old acceptance exactly when there is no
                    // extended input. Wide policy still needs independent
                    // coefficient/threshold correctness evidence.
                    if(!extended_area && sq<5)
                        valid<=exponent_calc>=-8 && exponent_calc<=7;
                    else valid<=exponent_calc>=-32 && exponent_calc<=31;
                    state<=IDLE;
                end else begin component<=component+1'b1;state<=PUB_READ;end
            end
            default:state<=IDLE;
        endcase
    end
endmodule
