module fes_aica_attack_divide (
    input logic clk, reset, start,
    input logic [25:0] aeg,
    input logic [5:0] rate,
    output logic busy, done,
    output logic [25:0] quotient
);
    function automatic logic [31:0] attack_den(input logic [5:0] table_rate);
        case (table_rate)
            6'd0: return 32'd0;
            6'd1: return 32'd0;
            6'd2: return 32'd3623066098;
            6'd3: return 32'd3086320419;
            6'd4: return 32'd2683761160;
            6'd5: return 32'd2147015482;
            6'd6: return 32'd1789185030;
            6'd7: return 32'd1520812190;
            6'd8: return 32'd1341896964;
            6'd9: return 32'd1073524125;
            6'd10: return 32'd894608899;
            6'd11: return 32'd760422480;
            6'd12: return 32'd670964867;
            6'd13: return 32'd536778447;
            6'd14: return 32'd447320834;
            6'd15: return 32'd384700505;
            6'd16: return 32'd339971699;
            6'd17: return 32'd268405609;
            6'd18: return 32'd223676802;
            6'd19: return 32'd192366638;
            6'd20: return 32'd170002235;
            6'd21: return 32'd134219190;
            6'd22: return 32'd111854788;
            6'd23: return 32'd98436146;
            6'd24: return 32'd85017505;
            6'd25: return 32'd67125983;
            6'd26: return 32'd58180223;
            6'd27: return 32'd49234462;
            6'd28: return 32'd42525143;
            6'd29: return 32'd34026671;
            6'd30: return 32'd28211929;
            6'd31: return 32'd24633626;
            6'd32: return 32'd21055324;
            6'd33: return 32'd17029736;
            6'd34: return 32'd13898724;
            6'd35: return 32'd12109575;
            6'd36: return 32'd10767715;
            6'd37: return 32'd8531283;
            6'd38: return 32'd6742142;
            6'd39: return 32'd5847574;
            6'd40: return 32'd5400291;
            6'd41: return 32'd4237361;
            6'd42: return 32'd3566445;
            6'd43: return 32'd3074445;
            6'd44: return 32'd2716630;
            6'd45: return 32'd2135192;
            6'd46: return 32'd1732673;
            6'd47: return 32'd1553783;
            6'd48: return 32'd1374899;
            6'd49: return 32'd1106593;
            6'd50: return 32'd927744;
            6'd51: return 32'd838331;
            6'd52: return 32'd748929;
            6'd53: return 32'd614858;
            6'd54: return 32'd525512;
            6'd55: return 32'd449606;
            6'd56: return 32'd413904;
            6'd57: return 32'd324735;
            6'd58: return 32'd271339;
            6'd59: return 32'd231390;
            6'd60: return 32'd213679;
            6'd61: return 32'd191598;
            6'd62: return 32'd65536;
            6'd63: return 32'd65536;
            default: return 0;
        endcase
    endfunction
    function automatic logic [25:0] reciprocal(input logic [5:0] table_rate);
        case (table_rate)
            6'd2: return 26'd1213;
            6'd3: return 26'd1425;
            6'd4: return 26'd1638;
            6'd5: return 26'd2048;
            6'd6: return 26'd2458;
            6'd7: return 26'd2891;
            6'd8: return 26'd3277;
            6'd9: return 26'd4096;
            6'd10: return 26'd4916;
            6'd11: return 26'd5783;
            6'd12: return 26'd6554;
            6'd13: return 26'd8193;
            6'd14: return 26'd9831;
            6'd15: return 26'd11432;
            6'd16: return 26'd12936;
            6'd17: return 26'd16385;
            6'd18: return 26'd19662;
            6'd19: return 26'd22862;
            6'd20: return 26'd25870;
            6'd21: return 26'd32767;
            6'd22: return 26'd39319;
            6'd23: return 26'd44679;
            6'd24: return 26'd51731;
            6'd25: return 26'd65519;
            6'd26: return 26'd75593;
            6'd27: return 26'd89328;
            6'd28: return 26'd103422;
            6'd29: return 26'd129252;
            6'd30: return 26'd155893;
            6'd31: return 26'd178538;
            6'd32: return 26'd208880;
            6'd33: return 26'd258256;
            6'd34: return 26'd316435;
            6'd35: return 26'd363187;
            6'd36: return 26'd408447;
            6'd37: return 26'd515519;
            6'd38: return 26'd652321;
            6'd39: return 26'd752114;
            6'd40: return 26'd814409;
            6'd41: return 26'd1037921;
            6'd42: return 26'd1233173;
            6'd43: return 26'd1430517;
            6'd44: return 26'd1618934;
            6'd45: return 26'd2059789;
            6'd46: return 26'd2538301;
            6'd47: return 26'd2830541;
            6'd48: return 26'd3198814;
            6'd49: return 26'd3974402;
            6'd50: return 26'd4740582;
            6'd51: return 26'd5246193;
            6'd52: return 26'd5872447;
            6'd53: return 26'd7152946;
            6'd54: return 26'd8369069;
            6'd55: return 26'd9782001;
            6'd56: return 26'd10625764;
            6'd57: return 26'd13543493;
            6'd58: return 26'd16208678;
            6'd59: return 26'd19007072;
            6'd60: return 26'd20582492;
            6'd61: return 26'd22954553;
            default: return 0;
        endcase
    endfunction
    typedef enum logic [2:0] {IDLE, ESTIMATE, LOW, HIGH, CORRECT} state_t;
    state_t state;
    logic [25:0] value, factor, upper;
    logic [31:0] denominator;
    logic [51:0] product;
    logic [41:0] low_product;
    logic [25:0] lhs, rhs;
    (* multstyle = "dsp" *) wire [51:0] multiplied = lhs * rhs;
    wire [25:0] candidate = product[51:26]+26'd1;
    wire [42:0] correction = {product[26:0],16'b0}+{1'b0,low_product};
    always_comb begin
        lhs = 0;
        rhs = 0;
        case (state)
            ESTIMATE: begin lhs = value; rhs = factor; end
            LOW: begin lhs = candidate; rhs = {10'd0,denominator[15:0]}; end
            HIGH: begin lhs = upper; rhs = {10'd0,denominator[31:16]}; end
            default: ;
        endcase
    end
    assign busy = state != IDLE;
    always_ff @(posedge clk) begin
        if (reset) begin
            state <= IDLE;
            done <= 0;
            quotient <= 0;
        end else begin
            case (state)
                IDLE: if (start) begin
                    case (rate)
                        0,1: begin quotient <= 0; done <= 1; end
                        62,63: begin quotient <= aeg; done <= 1; end
                        default: begin
                            value <= aeg;
                            factor <= reciprocal(rate);
                            denominator <= attack_den(rate);
                            state <= ESTIMATE;
                            done <= 0;
                        end
                    endcase
                end
                ESTIMATE: begin
                    product <= multiplied;
                    state <= LOW;
                end
                LOW: begin
                    upper <= candidate;
                    product <= multiplied;
                    state <= HIGH;
                end
                HIGH: begin
                    low_product <= product[41:0];
                    product <= multiplied;
                    state <= CORRECT;
                end
                CORRECT: begin
                    quotient <= correction <= {1'b0,value,16'b0} ? upper : upper - 26'd1;
                    done <= 1;
                    state <= IDLE;
                end
                default: state <= IDLE;
            endcase
        end
    end
endmodule
