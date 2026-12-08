// Private sequential AICA DSP subset. Configuration is accepted in IDLE
// only; software seeds all entries used by the program before sampling.
module banked_dsp (
    input  logic clk, reset,
    input  logic cfg_we,
    input  logic [2:0] cfg_bank,
    input  logic [8:0] cfg_addr,
    input  logic [31:0] cfg_data,
    output logic [31:0] cfg_rdata,
    input  logic sample_valid,
    output logic sample_ready, sample_done, unsupported,
    output logic mix_read,
    output logic [3:0] mix_lane,
    input logic signed [31:0] mix_value,
    input  logic [1:0][15:0] exts,
    output logic [15:0][15:0] efreg,
    output logic [16:0] mdec,
    output logic [6:0] observe_pc,
    output logic wave_valid, wave_write,
    output logic [20:1] wave_addr,
    output logic [15:0] wave_wdata,
    input  logic wave_ready,
    input  logic [15:0] wave_rdata
);
    typedef enum logic [2:0] {
        IDLE, FETCH, OPERANDS, MULTIPLY, COMMIT, WAVE_READ, WAVE_WRITE
    } phase_t;
    phase_t phase;
    logic [6:0] pc;
    logic [20:1] rbp_halfword;
    logic [15:0] rbl;
    (* ramstyle = "M20K" *) logic [15:0] prog0 [128], prog1 [128], prog2 [128], prog3 [128];
    (* ramstyle = "M20K" *) logic [15:0] coef [128];
    logic [15:0] madrs [64];
    logic signed [31:0] temp_ram [128], mems [32], memval [4];

    logic [1:0][15:0] sample_ext;
    logic [15:0] p0, p1, p2, p3, cword, madrs_word;
    logic signed [31:0] temp_value, inp, acc, frc, yreg, shifted_q, bias_q;
    (* multstyle = "dsp" *) logic signed [63:0] product_q;
    logic [6:0] dst_temp;
    logic [15:0] write_packed;
    logic [20:1] wave_address_q;

    assign sample_ready = phase == IDLE && !unsupported && !reset && !cfg_we;
    assign observe_pc = pc;
    assign wave_valid = !reset && (phase == WAVE_READ || phase == WAVE_WRITE);
    assign wave_write = phase == WAVE_WRITE;
    assign wave_addr = wave_address_q;
    assign wave_wdata = write_packed;

    wire [5:0] ira = p1[12:7];
    wire [6:0] temp_index = p0[15:9] + mdec[6:0];
    wire memory_op = p2[14] || p2[13];
    wire invalid = p0[0] || p1[0] || p2[7] ||
                   (memory_op && (!pc[0] || p2[15] || p3[15] || p3[8] || |p3[6:0]));
    wire [15:0] ring_index = (madrs_word + mdec[15:0] + {15'b0,p3[7]}) & rbl;
    wire signed [31:0] b = p2[1] ? 32'sd0 :
                           p2[2] ? -(p2[0] ? acc : temp_value) : (p2[0] ? acc : temp_value);
    wire mix_source = ira >= 32 && ira < 48;
    assign mix_read = phase == OPERANDS && !invalid && mix_source;
    assign mix_lane = ira[3:0];
    wire signed [31:0] selected_input = mix_source ? mix_value <<< 4 : inp;
    wire signed [31:0] x = p1[15] ? selected_input : temp_value;
    logic signed [31:0] y, shifted;
    wire signed [31:0] product_scaled = 32'(product_q >>> 12);
    always_comb begin
        case (p1[14:13])
            2'd0: y = frc;
            2'd1: y = 32'($signed(cword)) >>> 3;
            2'd2: y = yreg >>> 11;
            default: y = (yreg >>> 4) & 32'shfff;
        endcase
        shifted = (p2[5:4] == 1 || p2[5:4] == 2) ? acc <<< 1 : acc;
        if (!p2[5] && shifted < -32'sh800000) shifted = -32'sh800000;
        if (!p2[5] && shifted > 32'sh7fffff) shifted = 32'sh7fffff;
    end

    // Packed DSP delay RAM. Packed silence is 0x6000, not raw zero.
    function automatic logic [15:0] pack(input logic signed [31:0] value);
        logic [23:0] leading;
        logic [3:0] exponent;
        logic [10:0] mantissa;
        leading = 24'(value ^ (value <<< 1));
        exponent = 0;
        for (int i = 0; i < 12; i++)
            if (!leading[23]) begin
                leading = leading << 1;
                exponent = exponent + 4'd1;
            end
        mantissa = 11'((value <<< (exponent == 4'd12 ? 4'd11 : exponent)) >>> 11);
        return {value[23], exponent, mantissa};
    endfunction

    function automatic logic signed [31:0] unpack(input logic [15:0] value);
        logic [23:0] magnitude;
        logic [3:0] exponent;
        magnitude = {value[15], value[15], value[10:0], 11'b0};
        exponent = value[14:11];
        if (exponent < 12) magnitude[22] = !magnitude[22];
        else exponent = 11;
        return 32'($signed(magnitude)) >>> exponent;
    endfunction

    task automatic advance_pc;
        if (&pc) begin
            mdec <= mdec == 1 ? {1'b0,rbl} + 17'd1 : mdec - 17'd1;
            sample_done <= 1;
            phase <= IDLE;
        end else begin
            pc <= pc + 7'd1;
            phase <= FETCH;
        end
    endtask

    always_ff @(posedge clk) begin
        sample_done <= 0;
        if (reset) begin
            phase <= IDLE;
            unsupported <= 0;
            pc <= 0;
            rbp_halfword <= 0;
            rbl <= 0;
            mdec <= 1;
            efreg <= '0;
            cfg_rdata <= 0;
        end else begin
            case (phase)
                IDLE: begin
                    case (cfg_bank)
                        0: case (cfg_addr[1:0])
                            0: cfg_rdata <= {16'b0,prog0[cfg_addr[8:2]]};
                            1: cfg_rdata <= {16'b0,prog1[cfg_addr[8:2]]};
                            2: cfg_rdata <= {16'b0,prog2[cfg_addr[8:2]]};
                            3: cfg_rdata <= {16'b0,prog3[cfg_addr[8:2]]};
                        endcase
                        1: cfg_rdata <= {16'b0,coef[cfg_addr[6:0]]};
                        2: cfg_rdata <= {16'b0,madrs[cfg_addr[5:0]]};
                        3: cfg_rdata <= temp_ram[cfg_addr[6:0]];
                        4: cfg_rdata <= mems[cfg_addr[4:0]];
                        5: cfg_rdata <= memval[cfg_addr[1:0]];
                        6: cfg_rdata <= {16'b0,efreg[cfg_addr[3:0]]};
                        7: case (cfg_addr)
                            0: cfg_rdata <= {11'b0,rbp_halfword,1'b0};
                            1: cfg_rdata <= {16'b0,rbl};
                            2: cfg_rdata <= {15'b0,mdec};
                            default: cfg_rdata <= 0;
                        endcase
                    endcase
                    if (cfg_we) begin
                        case (cfg_bank)
                            0: begin
                                if (|cfg_data[31:16]) unsupported <= 1;
                                case (cfg_addr[1:0])
                                    0: prog0[cfg_addr[8:2]] <= cfg_data[15:0];
                                    1: prog1[cfg_addr[8:2]] <= cfg_data[15:0];
                                    2: prog2[cfg_addr[8:2]] <= cfg_data[15:0];
                                    3: prog3[cfg_addr[8:2]] <= cfg_data[15:0];
                                endcase
                            end
                            1: if (cfg_addr < 128) coef[cfg_addr[6:0]] <= cfg_data[15:0]; else unsupported <= 1;
                            2: if (cfg_addr < 64) madrs[cfg_addr[5:0]] <= cfg_data[15:0]; else unsupported <= 1;
                            3: if (cfg_addr < 128) temp_ram[cfg_addr[6:0]] <= cfg_data; else unsupported <= 1;
                            4: if (cfg_addr < 32) mems[cfg_addr[4:0]] <= cfg_data; else unsupported <= 1;
                            5: if (cfg_addr < 4) memval[cfg_addr[1:0]] <= cfg_data; else unsupported <= 1;
                            6: if (cfg_addr < 16) efreg[cfg_addr[3:0]] <= cfg_data[15:0]; else unsupported <= 1;
                            7: case (cfg_addr)
                                0: if (!(|cfg_data[31:21]) && !cfg_data[0])
                                        rbp_halfword <= cfg_data[20:1];
                                    else unsupported <= 1;
                                1: if (!(|cfg_data[31:16]) && (cfg_data & (cfg_data + 32'd1)) == 0)
                                        rbl <= cfg_data[15:0];
                                    else unsupported <= 1;
                                2: if (!(|cfg_data[31:17])) mdec <= cfg_data[16:0];
                                    else unsupported <= 1;
                                default: unsupported <= 1;
                            endcase
                        endcase
                    end else if (sample_valid && sample_ready) begin
                        if (mdec == 0 || mdec > {1'b0,rbl} + 17'd1) begin
                            unsupported <= 1;
                        end else begin
                            sample_ext <= exts;
                            pc <= 0;
                            acc <= 0;
                            frc <= 0;
                            yreg <= 0;
                            phase <= FETCH;
                        end
                    end
                end
                FETCH: begin
                    p0 <= prog0[pc];
                    p1 <= prog1[pc];
                    p2 <= prog2[pc];
                    p3 <= prog3[pc];
                    cword <= coef[pc];
                    phase <= OPERANDS;
                end
                OPERANDS: begin
                    if (invalid) begin
                        unsupported <= 1;
                        phase <= IDLE;
                    end else begin
                        temp_value <= temp_ram[temp_index];
                        madrs_word <= madrs[p3[14:9]];
                        if (ira < 32) inp <= mems[ira[4:0]];
                                        else if (ira < 50) inp <= 32'($signed(sample_ext[ira[0]])) <<< 8;
                        else inp <= 0;
                        phase <= MULTIPLY;
                    end
                end
                MULTIPLY: begin
                    product_q <= x*y;
                    bias_q <= b;
                    shifted_q <= shifted;
                    dst_temp <= p0[7:1]+mdec[6:0];
                    if (p1[6]) mems[p1[5:1]] <= memval[pc[1:0]];
                    if (p2[3]) yreg <= selected_input;
                    wave_address_q <= rbp_halfword + {4'b0,ring_index};
                    phase <= COMMIT;
                end
                COMMIT: begin
                    acc <= product_scaled + bias_q;
                    if (p0[8]) temp_ram[dst_temp] <= shifted_q;
                    if (p2[6]) frc <= p2[5:4]==3 ? shifted_q & 32'shfff : shifted_q >>> 11;
                    if (p2[12]) efreg[p2[11:8]] <= 16'(shifted_q >>> 8);
                    write_packed <= pack(shifted_q);
                    if (p2[13]) phase <= WAVE_READ;
                    else if (p2[14]) phase <= WAVE_WRITE;
                    else advance_pc();
                end
                WAVE_READ: if (wave_ready) begin
                    memval[pc[1:0] + 2'd2] <= unpack(wave_rdata);
                    if (p2[14]) phase <= WAVE_WRITE;
                    else advance_pc();
                end
                WAVE_WRITE: if (wave_ready) advance_pc();
                default: phase <= IDLE;
            endcase
        end
    end
endmodule
