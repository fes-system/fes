module fes_holly_plod_setup (
    input logic clk,reset,clear,start,
    input logic [27:0] area,
    input logic signed [2:0][27:0] dx,dy,
    input logic signed [2:0][17:0] u,v,
    input logic [2:0][17:0] q,
    output logic busy,valid,
    output logic signed [3:0] exponent,
    output logic [71:0] coeff
);
    typedef enum logic [3:0] {IDLE, SCAN, NORMALIZE, EDGE, UV, DOT, D_NORM, RCP, SCALE_READ, SCALE_USE, PUB_READ, PUB_USE, EDGE_STORE, SCALE_ROUND, PUB_ROUND} state_t;
    state_t state;
    assign busy=state!=IDLE;
    logic [2:0][17:0] ax,ay;
    logic [2:0][14:0] zq;
    logic signed [2:0][11:0] uq,vq;
    logic signed [2:0][15:0] zu,zv;
    logic [4:0] se,sq,sa,sd;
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
    logic [37:0] dmax;
    logic [35:0] pmax;
    function automatic logic [5:0] top(input logic [37:0] q0);
        logic [5:0] result;
        result=0;
        for(int i=1;i<38;i++) if(q0[i])result=6'(i);
        return result;
    endfunction
    function automatic logic [27:0] abs28(input logic signed [27:0] d);
        return $unsigned(d<0?-d:d);
    endfunction
    logic [27:0] emax;
    logic [17:0] hi;
    logic scan_y, allow;
    wire signed [27:0] scan_edge = scan_y ? $signed(dy[vertex]) : $signed(dx[vertex]);
    wire [27:0] scan_abs = abs28(scan_edge);
    wire signed [17:0] scan_u = $signed(u[vertex]), scan_v = $signed(v[vertex]);
    wire [17:0] scan_q = q[vertex];
    wire [5:0] etop=top({10'b0,emax}), qtop=top({20'b0,hi}), atop=top({10'b0,area});
    wire [4:0] e0=etop>16?5'(etop-16):0;
    wire [4:0] q0=qtop>13?5'(qtop-13):0;
    wire [4:0] a0=atop>16?5'(atop-16):0;
    // Spend one additional edge on each use of the shared shifter.
    // 39 bits keep negative sign and the original positive half rounding.
    // DOT max is three signed 18x18 products, below 2^36.
    wire signed [37:0] round_in = state==EDGE ? 38'(scan_edge) : $signed(dot_read);
    wire [5:0] round_shift = state==EDGE ? 6'(se) : state==SCALE_ROUND ? 6'(sd) : sp;
    wire signed [38:0] round_plus = 39'(round_in)+(round_shift!=0?(39'sd1<<(round_shift-1)):39'sd0);
    logic signed [37:0] rounded;
    always_ff @(posedge clk) if(state==EDGE || state==SCALE_ROUND || state==PUB_ROUND)
        rounded<=38'(round_plus>>>round_shift);
    wire signed [11:0] coefficient = rounded>2047 ? 12'sd2047 : rounded< -2048 ? -12'sd2048 : 12'(rounded);
    wire [5:0] dtop=top(dmax),ptop=top({2'b0,pmax});
    wire [5:0] sp=ptop>10?ptop-6'd10:0;
    wire signed [8:0] exponent_calc=9'(sp)-9'sd32-$signed({4'b0,sa})+
         $signed({4'b0,sd})+$signed({4'b0,se})+$signed({4'b0,sq});
    logic signed [17:0] ml,mr;
    (* multstyle = "dsp" *) logic signed [35:0] product;
    assign product=ml*mr;
    wire signed [37:0] next_sum=acc+38'(product);
    wire [37:0] abs_sum=$unsigned(next_sum<0?-next_sum:next_sum);
    wire [35:0] abs_prod=$unsigned(product<0?-product:product);
    wire [18:0] rtrial={remainder,1'b0};
    wire qbit=rtrial>=19'(mant_area);
    // The first eight steps consume two exact restoring quotient bits;
    // the ninth uses the original one-bit expression for the odd tail.
    wire [19:0] rtrial_pair={remainder,2'b00};
    wire pair_hi=rtrial_pair >= {2'b0,mant_area,1'b0};
    wire pair_lo=pair_hi ? rtrial_pair>=20'(thrice_area) : rtrial_pair>=20'(mant_area);
    wire [19:0] pair_subtract=pair_hi ? (pair_lo ? 20'(thrice_area) : {2'b0,mant_area,1'b0}) :
                               (pair_lo ? 20'(mant_area) : 20'd0);
    always_comb begin
        ml=0;mr=0;
        case(state)
            UV:begin ml=$signed({3'd0,zq[vertex]});mr=18'($signed(component==0?uq[vertex]:vq[vertex]));end
            DOT:begin
                ml=component<3?$signed(ax[vertex]):$signed(ay[vertex]);
                case(component)
                    0,3:mr=18'($signed(zu[vertex]));
                    1,4:mr=18'($signed(zv[vertex]));
                    default:mr=$signed({3'd0,zq[vertex]});
                endcase
            end
            SCALE_USE:begin
                ml=18'(rounded);
                mr=$signed(recip);
            end
            default:;
        endcase
    end
`ifdef VERILATOR
    logic [27:0] setup_area;
    logic signed [2:0][27:0] setup_dx,setup_dy;
    logic signed [2:0][17:0] setup_u,setup_v;
    logic [2:0][17:0] setup_q;
    always_ff @(posedge clk) begin
        if(start && !busy) begin
            setup_area<=area;setup_dx<=dx;setup_dy<=dy;setup_u<=u;setup_v<=v;setup_q<=q;
        end
        if(!reset && !clear && (state==SCAN || state==NORMALIZE || state==EDGE || state==EDGE_STORE))
            assert({area,dx,dy,u,v,q}=={setup_area,setup_dx,setup_dy,setup_u,setup_v,setup_q})
            else $fatal(1,"mate setup input ownership changed during normalization");
    end
`endif
    always_ff @(posedge clk) begin
        if(reset||clear) begin state<=IDLE;valid<=0;end
        else case(state)
            IDLE:if(start) begin
                valid<=0;
                if(area>=28'd65536) begin
                    emax<=0; hi<=0; allow<=1;
                    vertex<=0; scan_y<=0; state<=SCAN;
                end
            end
            SCAN:begin
                if(scan_abs>emax) emax<=scan_abs;
                if(!scan_y) begin
                    if(scan_q>hi) hi<=scan_q;
                    allow<=allow && scan_q>=18'd4096 &&
                        scan_u<18'sd32752 && scan_u>=-18'sd32768 &&
                        scan_v<18'sd32752 && scan_v>=-18'sd32768;
                    uq[vertex]<=12'((19'(scan_u)+19'sd8)>>>4);
                    vq[vertex]<=12'((19'(scan_v)+19'sd8)>>>4);
                end
                if(vertex==2) begin
                    vertex<=0;
                    if(scan_y) begin scan_y<=0;state<=NORMALIZE;end
                    else scan_y<=1;
                end else vertex<=vertex+1'b1;
            end
            NORMALIZE:begin
                se<=e0;sq<=q0;sa<=a0;mant_area<=17'(area>>a0);
                state<=allow ? EDGE : IDLE;
            end
            EDGE:state<=EDGE_STORE;
            EDGE_STORE:begin
                state<=EDGE;
                if(scan_y) ay[vertex]<=18'(rounded);
                else begin
                    ax[vertex]<=18'(rounded);
                    zq[vertex]<=15'((19'(scan_q)+(sq!=0?(19'd1<<(sq-1)):19'd0))>>sq);
                end
                if(vertex==2) begin
                    vertex<=0;
                    if(scan_y) begin
                        state<=UV; component<=0;dmax<=0;
                    end else scan_y<=1;
                end else vertex<=vertex+1'b1;
            end
            UV:begin
                if(component==0)zu[vertex]<=16'((product+36'sd512)>>>10);
                else zv[vertex]<=16'((product+36'sd512)>>>10);
                if(vertex==2)begin
                    vertex<=0;
                    if(component==1)begin component<=0;acc<=0;state<=DOT;end
                    else component<=1;
                end else vertex<=vertex+1'b1;
            end
            DOT:begin
                if(vertex==2)begin
                    acc<=0;vertex<=0;
                    if(abs_sum>dmax)dmax<=abs_sum;
                    if(component==5)state<=D_NORM;
                    else component<=component+1'b1;
                end else begin acc<=next_sum;vertex<=vertex+1'b1;end
            end
            D_NORM:begin
                sd<=dtop>16?5'(dtop-16):0;
                remainder<=18'd32768;recip<=0;recip_iteration<=0;state<=RCP;
                thrice_area<=19'(mant_area)+{1'b0,mant_area,1'b0};
            end
            RCP:begin
                if(recip_iteration==8)begin
                    remainder<=18'(qbit?rtrial-19'(mant_area):rtrial);
                    recip<={recip[16:0],qbit};
                    component<=0;pmax<=0;state<=SCALE_READ;
                end else begin
                    remainder<=18'(rtrial_pair-pair_subtract);
                    recip<={recip[15:0],pair_hi,pair_lo};
                    recip_iteration<=recip_iteration+1'b1;
                end
            end
            SCALE_READ:state<=SCALE_ROUND;
            SCALE_ROUND:state<=SCALE_USE;
            SCALE_USE:begin
                if(abs_prod>pmax)pmax<=abs_prod;
                if(component==5)begin state<=PUB_READ;component<=0;end
                else begin component<=component+1'b1;state<=SCALE_READ;end
            end
            PUB_READ:state<=PUB_ROUND;
            PUB_ROUND:state<=PUB_USE;
            PUB_USE:begin
                coeff<={coeff[59:0],coefficient};
                if(component==5)begin
                    exponent<=4'(exponent_calc);
                    valid<=exponent_calc>=-8 && exponent_calc<=7;
                    state<=IDLE;
                end else begin component<=component+1'b1;state<=PUB_READ;end
            end
            default:state<=IDLE;
        endcase
    end
endmodule
