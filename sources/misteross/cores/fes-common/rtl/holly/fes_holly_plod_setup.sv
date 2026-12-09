module fes_holly_plod_setup (
    input logic clk,reset,clear,start,half_texture,
    input logic [27:0] area,
    input logic signed [2:0][27:0] dx,dy,
    input logic signed [2:0][17:0] u,v,
    input logic [2:0][17:0] q,
    output logic busy,valid,
    output logic signed [3:0] exponent,
    output logic [71:0] coeff,
    input logic [3:0] affine,
    output logic crossing_possible
);
    typedef enum logic [3:0] {IDLE, UV, DOT, D_NORM, RCP, SCALE_READ, SCALE_USE, PUB_READ, PUB_USE, BOUNDS} state_t;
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
    logic [17:0] qmin,qmax;
    logic signed [11:0] umin,umax,vmin,vmax;
    logic [2:0] endpoint;
    logic signed [26:0] ends_a;
    logic [1:0][23:0] low_peak;
    logic [1:0][25:0] high_combo;
    logic [23:0] first_lo,first_hi;
    wire [23:0] final_lo=(ends_a[26]!=other_end[26]||elow<=24'd4096)?0:elow-24'd4096;
    wire [23:0] final_hi=eup+24'd4096;
    wire signed [11:0] ca=endpoint[2]? $signed(coeff[35:24]) : $signed(coeff[71:60]);
    wire signed [11:0] cb=endpoint[2]? $signed(coeff[23:12]) : $signed(coeff[59:48]);
    wire signed [11:0] gc=endpoint[2]? $signed(coeff[11:0]) : $signed(coeff[47:36]);
    wire signed [26:0] other_end=(27'(endpoint[1]?cb:ca)<<<10)-27'(product);
    wire [23:0] ea=24'($unsigned(ends_a<0?-ends_a:ends_a));
    wire [23:0] eb=24'($unsigned(other_end<0?-other_end:other_end));
    wire [23:0] eup=ea>=eb?ea:eb, elow=ea>=eb?eb:ea;
    function automatic logic [35:0] align_q(input logic [18:0] z,input logic signed [3:0] exponent0);
        if(exponent0<=0)return (36'(z)<<4'(-exponent0))<<10;
        return (36'(z)>>4'(exponent0))<<10;
    endfunction
    logic [36:0] qlo_fit,qhi_fit;
    logic [35:0] qlo_native,qhi_native;
    logic above_lo, below_hi;
    always_comb begin
        qlo_native=align_q(19'(qmin)-19'd16,exponent);
        qhi_native=align_q(19'(qmax)+19'd16,exponent)+36'd1024;
        qlo_fit=37'(qlo_native)<<half_texture;
        qhi_fit=37'(qhi_native)<<half_texture;
        above_lo=affine==0;below_hi=1;
        for(int i=0;i<2;i++)begin
            below_hi &= (46'(high_combo[i])<<(4'd14-affine)) < 46'(qlo_fit)*46'd181;
            if(affine!=0)above_lo|=(46'(low_peak[i])<<(5'd16-5'(affine)))>=46'(qhi_fit)*46'd182;
        end
        crossing_possible=!(above_lo&&below_hi);
    end

    function automatic logic [5:0] top(input logic [37:0] q0);
        logic [5:0] result;
        result=0;
        for(int i=1;i<38;i++) if(q0[i])result=6'(i);
        return result;
    endfunction
    function automatic logic [27:0] abs28(input logic signed [27:0] d);
        return $unsigned(d<0?-d:d);
    endfunction
    function automatic logic signed [17:0] round_edge(input logic signed [27:0] d,input logic [4:0] shift);
        logic signed [28:0] value0;
        value0=29'(d)+(shift!=0?(29'sd1<<(shift-1)):29'sd0);
        return 18'(value0>>>shift);
    endfunction
    function automatic logic signed [11:0] coeff12(input logic signed [35:0] p,input logic [5:0] shift);
        logic signed [36:0] r;
        r=(37'(p)+(shift!=0?(37'sd1<<(shift-1)):37'sd0))>>>shift;
        if(r>2047)return 12'sd2047;
        if(r< -2048)return -12'sd2048;
        return 12'(r);
    endfunction
    logic [27:0] emax;
    logic [17:0] hi,lo;
    logic [4:0] e0,q0,a0;
    logic [5:0] etop,qtop,atop;
    logic allow;
    logic signed [2:0][11:0] iu,iv;
    always_comb begin
        emax=0;hi=q[0];lo=q[0];allow=1;
        for(int i=0;i<3;i++) begin
            if(abs28($signed(dx[i]))>emax)emax=abs28($signed(dx[i]));
            if(abs28($signed(dy[i]))>emax)emax=abs28($signed(dy[i]));
            if(q[i]>hi)hi=q[i];
            if(q[i]<lo)lo=q[i];
            iu[i]=12'((19'($signed(u[i]))+19'sd8)>>>4);
            iv[i]=12'((19'($signed(v[i]))+19'sd8)>>>4);
            allow &= $signed(u[i]) < 18'sd32752 && $signed(u[i]) >= -18'sd32768 &&
                     $signed(v[i]) < 18'sd32752 && $signed(v[i]) >= -18'sd32768;
        end
        etop=top({10'b0,emax});
        qtop=top({20'b0,hi});
        atop=top({10'b0,area});
        e0=etop>16?5'(etop-16):0;
        q0=qtop>13?5'(qtop-13):0;
        a0=atop>16?5'(atop-16):0;
        allow &= lo>=18'd4096 && (area>=28'd65536);
    end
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
                ml=18'(($signed(dot_read)+(sd!=0?(38'sd1<<(sd-1)):38'sd0))>>>sd);
                mr=$signed(recip);
            end
            BOUNDS:begin
                ml=18'(gc);
                if(endpoint[1])mr=18'($signed(endpoint[0]?vmax:vmin));
                else mr=18'($signed(endpoint[0]?umax:umin));
            end
            default:;
        endcase
    end
    always_ff @(posedge clk) begin
        if(reset||clear) begin state<=IDLE;valid<=0;end
        else case(state)
            IDLE:if(start) begin
                valid<=0;
                if(allow)begin
                    se<=e0;sq<=q0;sa<=a0;mant_area<=17'(area>>a0);
                    qmin<=lo;qmax<=hi;
                    umin<=iu[0];umax<=iu[0];vmin<=iv[0];vmax<=iv[0];
                    for(int i=0;i<3;i++)begin
                        zq[i]<=15'((19'(q[i])+(q0!=0?(19'd1<<(q0-1)):19'd0))>>q0);
                        ax[i]<=round_edge($signed(dx[i]),e0);ay[i]<=round_edge($signed(dy[i]),e0);
                        uq[i]<=iu[i];vq[i]<=iv[i];
                    end
                    if($signed(iu[1])<$signed(iu[0])||$signed(iu[2])<$signed(iu[0]))
                        umin<=$signed(iu[1])<$signed(iu[2])?iu[1]:iu[2];
                    if($signed(iu[1])>$signed(iu[0])||$signed(iu[2])>$signed(iu[0]))
                        umax<=$signed(iu[1])>$signed(iu[2])?iu[1]:iu[2];
                    if($signed(iv[1])<$signed(iv[0])||$signed(iv[2])<$signed(iv[0]))
                        vmin<=$signed(iv[1])<$signed(iv[2])?iv[1]:iv[2];
                    if($signed(iv[1])>$signed(iv[0])||$signed(iv[2])>$signed(iv[0]))
                        vmax<=$signed(iv[1])>$signed(iv[2])?iv[1]:iv[2];
                    vertex<=0;component<=0;dmax<=0;state<=UV;
                end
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
            SCALE_READ:state<=SCALE_USE;
            SCALE_USE:begin
                if(abs_prod>pmax)pmax<=abs_prod;
                if(component==5)begin state<=PUB_READ;component<=0;end
                else begin component<=component+1'b1;state<=SCALE_READ;end
            end
            PUB_READ:state<=PUB_USE;
            PUB_USE:begin
                coeff[(5-int'(component))*12+:12]<=coeff12(36'(dot_read),sp);
                if(component==5)begin
                    exponent<=4'(exponent_calc);
                    endpoint<=0;
                    state<=exponent_calc>=-8 && exponent_calc<=7?BOUNDS:IDLE;
                end else begin component<=component+1'b1;state<=PUB_READ;end
            end
            BOUNDS:begin
                if(!endpoint[0])ends_a<=other_end;
                else begin
                    if(!endpoint[1])begin first_lo<=final_lo;first_hi<=final_hi;end
                    else begin
                        low_peak[endpoint[2]]<=first_lo>=final_lo?first_lo:final_lo;
                        high_combo[endpoint[2]]<=(26'(first_hi)+26'(final_hi))+
                            (first_hi>=final_hi?26'(first_hi):26'(final_hi));
                    end
                end
                if(endpoint==7) begin valid<=1;state<=IDLE;end
                else endpoint<=endpoint+1'b1;
            end
            default:state<=IDLE;
        endcase
    end
endmodule
