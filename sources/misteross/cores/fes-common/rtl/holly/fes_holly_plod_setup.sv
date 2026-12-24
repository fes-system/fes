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
    logic [4:0] se,sq,sd;
    logic signed [5:0] sa;
    logic [16:0] mant_area;
    logic [17:0] recip;
    logic [17:0] remainder;
    logic [3:0] recip_iteration;
    logic [18:0] thrice_area;
    logic [2:0] component;
    logic [1:0] vertex;
    (* ramstyle = "MLAB, no_rw_check" *) logic signed [37:0] dots[8];
    logic signed [37:0] dot_read,acc;
    // Both setup phases share one explicit memory write port.
    always_ff @(posedge clk) begin
        if(state==SCALE_READ||state==PUB_READ) dot_read<=dots[component];
        if(!(reset||clear) && ((state==DOT && vertex==2)||state==SCALE_USE))
            dots[component]<=state==DOT ? next_sum : 38'(product);
    end
    // Normalization needs only the highest set bit of each unsigned
    // maximum. OR preserves that bit, including across zero inputs.
    // The Q range check below also tests only a power-of-two boundary.
    logic [37:0] late_bits;
    function automatic logic [5:0] top(input logic [37:0] q0);
        logic [5:0] result;
        result=0;
        for(int i=1;i<38;i++) if(q0[i])result=6'(i);
        return result;
    endfunction
    function automatic logic [27:0] abs28(input logic signed [27:0] d);
        return $unsigned(d<0?-d:d);
    endfunction
    logic [27:0] edge_bits;
    logic [31:0] q_bits;
    logic scan_y, allow, extended_area;
    wire signed [27:0] scan_edge = scan_y ? $signed(dy[vertex]) : $signed(dx[vertex]);
    wire [27:0] scan_abs = abs28(scan_edge);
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
    wire scan_uv_ok=scan_uv<18'sd32752 && scan_uv>=-18'sd32768;
    wire [31:0] scan_q = q[vertex];
    wire [5:0] etop=top({10'b0,edge_bits[27:17],17'b0}), qtop=top({6'b0,q_bits[31:14],14'b0});
    function automatic logic [5:0] area_top(input logic [46:0] value);
        logic [5:0] result;
        result=0;
        for(int i=1;i<47;i++) if(value[i]) result=6'(i);
        return result;
    endfunction
    wire [5:0] atop=area_top({area[46:9],9'b100000000});
    wire [4:0] e0=etop>16?5'(etop-16):0;
    wire [4:0] q0=qtop>13?5'(qtop-13):0;
    // The leading bit is always placed at 16 for the existing RCP state.
    // Wide XY uses Q20.6 instead of Q12.14, so area and edges both
    // change units by 256. The area launch threshold uses those units.
    wire signed [5:0] a0=$signed(atop)-6'sd16;
    wire [16:0] area_head=17'({area,16'b0} >> atop);
    // Spend one additional edge on each use of the shared shifter.
    // 39 bits keep negative sign and the original positive half rounding.
    // DOT max is three signed 18x18 products, below 2^36.
    // EDGE_STORE consumes yesterday's rounded edge. Use that free round
    // beat for unsigned Q on the X scan, then save it on the next EDGE.
    wire round_q = state==EDGE_STORE && !scan_y;
    wire signed [37:0] round_in = state==EDGE ? 38'(scan_edge) :
                                    round_q ? $signed({6'd0,scan_q}) : $signed(dot_read);
    wire [5:0] round_shift = state==EDGE ? 6'(se) : round_q ? 6'(sq) :
                             state==SCALE_ROUND ? 6'(sd) : sp;
    // Append a guard bit before arithmetic shift. Adding that guard bit
    // after the shift is identical to adding a positive half before it.
    // Every consumer uses at most the low 18 bits. For publication
    // the common component exponent leaves a magnitude at most 2048,
    // including the final round, before clamping to 12 bits.
    wire signed [18:0] round_guard = 19'($signed({round_in,1'b0})>>>round_shift);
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
    wire [5:0] late_top=top({late_bits[37:11],11'b0});
    wire [5:0] sp=late_top>10?late_top-6'd10:0;
    wire signed [8:0] exponent_calc=9'(sp)-9'sd32-9'(sa)+
         $signed({4'b0,sd})+$signed({4'b0,se})+$signed({4'b0,sq});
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
    wire signed [15:0] uv_result=16'((product+36'sd512)>>>10);
    always_comb begin
        rd_en=0;left_raddr='0;right_raddr='0;
        left_wr_en=0;right_wr_en=0;
        left_waddr='0;right_waddr='0;left_wdata='0;right_wdata='0;
        if(!reset&&!clear) begin
            if (state==EDGE_STORE) begin
                left_wr_en=1;left_waddr={scan_y ? L_Y : L_X,vertex};left_wdata=18'(rounded);
                if(scan_y&&vertex==2) begin
                    rd_en=1;left_raddr={L_Q,2'd0};right_raddr={R_U,2'd0};
                end
            end else if(q_pending) begin
                left_wr_en=1;left_waddr={L_Q,q_vertex};left_wdata=$signed({3'd0,15'(rounded)});
            end
            if (state==SCAN) begin
                right_wr_en=1;right_waddr={scan_y ? R_V : R_U,vertex};right_wdata=18'(scan_uv_q10);
            end else if (q_pending) begin
                right_wr_en=1;right_waddr={R_Q,q_vertex};right_wdata=$signed({3'd0,15'(rounded)});
            end
            if (state==UV) begin
                right_wr_en=1;right_waddr={component==0 ? R_ZU : R_ZV,vertex};right_wdata=18'(uv_result);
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
    wire signed [37:0] next_sum=acc+38'(product);
    wire signed [37:0] late_value = state==DOT ? next_sum : 38'(product);
    wire [37:0] late_abs = $unsigned(late_value<0 ? -late_value : late_value);
    // D_NORM consumes the DOT mask before SCALE reuses the register.
    // Keep magnitude formation unsigned, including the most negative input.
    always_ff @(posedge clk) begin
        if (!reset && !clear) begin
            if ((state==EDGE_STORE && scan_y && vertex==2) ||
                (state==RCP && recip_iteration==8)) late_bits <= '0;
            else if ((state==DOT && vertex==2) || state==SCALE_USE)
                late_bits <= late_bits | late_abs;
        end
    end
    // The odd last step consumes just the first of each quotient
    // pair. Its final remainder is dead until the next division.
    wire [19:0] rtrial_pair={remainder,2'b00};
    wire pair_hi=rtrial_pair >= {2'b0,mant_area,1'b0};
    wire pair_lo=pair_hi ? rtrial_pair>=20'(thrice_area) : rtrial_pair>=20'(mant_area);
    wire [19:0] pair_subtract=pair_hi ? (pair_lo ? 20'(thrice_area) : {2'b0,mant_area,1'b0}) :
                               (pair_lo ? 20'(mant_area) : 20'd0);
    always_comb begin
        ml=0;mr=0;
        case(state)
            UV,DOT:begin ml=left_read;mr=right_read;end
            SCALE_USE:begin
                ml=18'(rounded);
                mr=$signed(recip);
            end
            default:;
        endcase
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
    always_ff @(posedge clk) begin
        if(reset||clear) begin state<=IDLE;valid<=0;end
        else case(state)
            IDLE:if(start) begin
                valid<=0;
                extended_area<=wide_domain || wide_xy || (|area[46:28]);
                if(!area[46] && area >= (wide_xy ? 47'd256 : 47'd65536)) begin
                    edge_bits<=0; q_bits<=0; allow<=1;
                    vertex<=0; scan_y<=0; state<=SCAN;
                end
            end
            SCAN:begin
                edge_bits<=edge_bits | scan_abs;
                if(!scan_y) begin
                    q_bits<=q_bits | scan_q;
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
                se<=e0;sq<=q0;sa<=a0;mant_area<=area_head;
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
                    if(component==1)begin component<=0;acc<=0;state<=DOT;end
                    else component<=1;
                end else vertex<=vertex+1'b1;
            end
            DOT:begin
                if(vertex==2)begin
                    acc<=0;vertex<=0;
                    if(component==5)state<=D_NORM;
                    else component<=component+1'b1;
                end else begin acc<=next_sum;vertex<=vertex+1'b1;end
            end
            D_NORM:begin
                sd<=late_top>16?5'(late_top-16):0;
                remainder<=18'd32768;recip<=0;recip_iteration<=0;state<=RCP;
                thrice_area<=19'(mant_area)+{1'b0,mant_area,1'b0};
            end
            RCP:begin
                if(recip_iteration==8)begin
                    recip<={recip[16:0],pair_hi};
                    component<=0;state<=SCALE_READ;
                end else begin
                    remainder<=18'(rtrial_pair-pair_subtract);
                    recip<={recip[15:0],pair_hi,pair_lo};
                    recip_iteration<=recip_iteration+1'b1;
                end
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
                    if(!extended_area && !(|q_bits[31:18]))
                        valid<=exponent_calc>=-8 && exponent_calc<=7;
                    else valid<=exponent_calc>=-32 && exponent_calc<=31;
                    state<=IDLE;
                end else begin component<=component+1'b1;state<=PUB_READ;end
            end
            default:state<=IDLE;
        endcase
    end
endmodule
