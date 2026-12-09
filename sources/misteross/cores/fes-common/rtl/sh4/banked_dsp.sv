// Private sequential AICA DSP subset. Configuration is accepted in IDLE
// only; software seeds all entries used by the program before sampling.
module banked_dsp (
    output logic dsp_idle_hint,
    output logic dsp_cfg_hint,
    output logic [2:0] dsp_bank_hint,
    output logic [8:0] dsp_addr_hint,
    output logic [31:0] dsp_data_hint,
    output logic [19:0] dsp_base_hint,
    output logic [15:0] dsp_length_hint,
    output logic [15:0] dsp_dec_hint,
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
        IDLE, FETCH, OPERANDS, MULTIPLY, COMMIT, WAVE_READ, WAVE_WRITE, WAVE_READ_DRAIN
    } phase_t;
    phase_t phase;
    logic [6:0] pc;
    logic [20:1] rbp_halfword;
    logic [15:0] rbl;
    (* ramstyle = "M20K" *) logic [15:0] prog0 [128], prog1 [128], prog2 [128], prog3 [128];
    (* ramstyle = "M20K" *) logic [15:0] coef [128];
    logic [15:0] madrs [64];
    (* ramstyle = "M20K" *) logic signed [31:0] temp_ram [128], mems [32];
    logic signed [31:0] memval [4];

    logic [1:0][15:0] sample_ext;
    logic [15:0] p0, p1, p2, p3, cword, madrs_word;
    logic signed [31:0] temp_value, mems_value, memval_value, inp, acc, frc, yreg, shifted_q, bias_q;
    logic [2:0] cfg_ram_selected;
    logic [1:0] cfg_program_selected;
    logic [31:0] cfg_other_rdata;
    logic use_mems;
    (* multstyle = "dsp" *) logic signed [63:0] product_q;
    logic [6:0] dst_temp;
    logic [15:0] write_packed;
    logic [20:1] wave_address_q;
    logic wave_read_pending = 1'b0;
    logic [15:0] wave_read_packed_q;
    logic [1:0] wave_read_slot_q;

    assign dsp_idle_hint = !reset && phase == IDLE && !unsupported;
    assign dsp_cfg_hint = !reset && phase == IDLE && cfg_we &&
                         ((cfg_bank == 0 && !(|cfg_data[31:16])) ||
                          (cfg_bank == 2 && cfg_addr < 64));
    assign dsp_bank_hint = cfg_bank;
    assign dsp_addr_hint = cfg_addr;
    assign dsp_data_hint = cfg_data;
    assign dsp_base_hint = rbp_halfword;
    assign dsp_length_hint = rbl;
    assign dsp_dec_hint = mdec[15:0];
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
    wire signed [31:0] selected_input = mix_source ? mix_value <<< 4 : use_mems ? mems_value : inp;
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

    // CFG in IDLE and all instruction phases, including ring read writeback,
    // are mutually exclusive. Select their operands before the only memory
    // access statements. Reset clears through the existing CFG scrub, not
    // through clear loops in these memory processes.
    wire cfg_mpro = phase == IDLE && cfg_bank == 0;
    wire cfg_coef = phase == IDLE && cfg_bank == 1;
    wire cfg_madrs = phase == IDLE && cfg_bank == 2;
    wire fetch_program = phase == FETCH;
    wire [6:0] mpro_rd_addr = cfg_mpro ? cfg_addr[8:2] : pc;
    wire [6:0] coef_rd_addr = cfg_coef ? cfg_addr[6:0] : pc;
    wire [5:0] madrs_rd_addr = cfg_madrs ? cfg_addr[5:0] : p3[14:9];
    wire cfg_temp = phase == IDLE && cfg_bank == 3;
    wire cfg_mems = phase == IDLE && cfg_bank == 4;
    wire cfg_memval = phase == IDLE && cfg_bank == 5;
    wire operands_read = phase == OPERANDS && !invalid;
    wire dsp_temp_wr = phase == COMMIT && p0[8];
    wire dsp_mems_wr = phase == MULTIPLY && p1[6];
    wire capture_wave_read = !reset && phase == WAVE_READ && wave_ready;
    wire [6:0] temp_rd_addr = cfg_temp ? cfg_addr[6:0] : temp_index;
    wire [4:0] mems_rd_addr = cfg_mems ? cfg_addr[4:0] : ira[4:0];
    wire [1:0] memval_rd_addr = cfg_memval ? cfg_addr[1:0] : pc[1:0];
    wire [6:0] temp_wr_addr = dsp_temp_wr ? dst_temp : cfg_addr[6:0];
    wire [4:0] mems_wr_addr = dsp_mems_wr ? p1[5:1] : cfg_addr[4:0];
    wire [1:0] memval_wr_addr = wave_read_pending ? wave_read_slot_q : cfg_addr[1:0];
    always_ff @(posedge clk) begin
        if (!reset && (fetch_program || (cfg_mpro && cfg_addr[1:0] == 0))) p0 <= prog0[mpro_rd_addr];
        if (!reset && (fetch_program || (cfg_mpro && cfg_addr[1:0] == 1))) p1 <= prog1[mpro_rd_addr];
        if (!reset && (fetch_program || (cfg_mpro && cfg_addr[1:0] == 2))) p2 <= prog2[mpro_rd_addr];
        if (!reset && (fetch_program || (cfg_mpro && cfg_addr[1:0] == 3))) p3 <= prog3[mpro_rd_addr];
        if (!reset && (fetch_program || cfg_coef)) cword <= coef[coef_rd_addr];
        if (!reset && (operands_read || cfg_madrs)) madrs_word <= madrs[madrs_rd_addr];
        if (!reset && (cfg_temp || operands_read))
            temp_value <= temp_ram[temp_rd_addr];
        if (!reset && (cfg_mems || (operands_read && ira < 32)))
            mems_value <= mems[mems_rd_addr];
        if (!reset && (cfg_memval || (operands_read && p1[6])))
            memval_value <= memval[memval_rd_addr];
        if (!reset && (dsp_temp_wr || (cfg_temp && cfg_we && cfg_addr < 128)))
            temp_ram[temp_wr_addr] <= dsp_temp_wr ? shifted_q : cfg_data;
        if (!reset && (dsp_mems_wr || (cfg_mems && cfg_we && cfg_addr < 32)))
            mems[mems_wr_addr] <= dsp_mems_wr ? memval_value : cfg_data;
        // Register the accepted halfword before unpacking it. Shared wave
        // arbitration and store forwarding no longer feed the MEMVAL RAM D.
        wave_read_pending <= capture_wave_read;
        if (capture_wave_read) begin
            wave_read_packed_q <= wave_rdata;
            wave_read_slot_q <= pc[1:0] + 2'd2;
        end
        // DSP reset preserves MEMVAL, including a read accepted before reset.
        if (wave_read_pending || (!reset && cfg_memval && cfg_we && cfg_addr < 4))
            memval[memval_wr_addr] <= wave_read_pending ? unpack(wave_read_packed_q) : cfg_data;
    end
    always_comb begin
        case (cfg_ram_selected)
            0: case (cfg_program_selected)
                0: cfg_rdata = {16'b0,p0};
                1: cfg_rdata = {16'b0,p1};
                2: cfg_rdata = {16'b0,p2};
                3: cfg_rdata = {16'b0,p3};
            endcase
            1: cfg_rdata = {16'b0,cword};
            2: cfg_rdata = {16'b0,madrs_word};
            3: cfg_rdata = temp_value;
            4: cfg_rdata = mems_value;
            5: cfg_rdata = memval_value;
            default: cfg_rdata = cfg_other_rdata;
        endcase
    end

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
            cfg_other_rdata <= 0;
            cfg_ram_selected <= 7;
        end else begin
            case (phase)
                IDLE: begin
                    cfg_ram_selected <= cfg_bank;
                    cfg_program_selected <= cfg_addr[1:0];
                    case (cfg_bank)
                        0, 1, 2, 3, 4, 5: ;
                        6: cfg_other_rdata <= {16'b0,efreg[cfg_addr[3:0]]};
                        7: case (cfg_addr)
                            0: cfg_other_rdata <= {11'b0,rbp_halfword,1'b0};
                            1: cfg_other_rdata <= {16'b0,rbl};
                            2: cfg_other_rdata <= {15'b0,mdec};
                            default: cfg_other_rdata <= 0;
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
                            3: if (cfg_addr >= 128) unsupported <= 1;
                            4: if (cfg_addr >= 32) unsupported <= 1;
                            5: if (cfg_addr >= 4) unsupported <= 1;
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
                    // Preserve CFG data after the first instruction begins
                    // using RAM. At this edge its shared Q is still intact.
                    if (cfg_ram_selected <= 5) begin
                        cfg_other_rdata <= cfg_rdata;
                        cfg_ram_selected <= 7;
                    end
                    phase <= OPERANDS;
                end
                OPERANDS: begin
                    if (invalid) begin
                        unsupported <= 1;
                        phase <= IDLE;
                    end else begin
                        use_mems <= ira < 32;
                        if (ira >= 32 && ira < 50) inp <= 32'($signed(sample_ext[ira[0]])) <<< 8;
                        else inp <= 0;
                        phase <= MULTIPLY;
                    end
                end
                MULTIPLY: begin
                    product_q <= x*y;
                    bias_q <= b;
                    shifted_q <= shifted;
                    dst_temp <= p0[7:1]+mdec[6:0];
                    if (p2[3]) yreg <= selected_input;
                    wave_address_q <= rbp_halfword + {4'b0,ring_index};
                    phase <= COMMIT;
                end
                COMMIT: begin
                    acc <= product_scaled + bias_q;
                    if (p2[6]) frc <= p2[5:4]==3 ? shifted_q & 32'shfff : shifted_q >>> 11;
                    if (p2[12]) efreg[p2[11:8]] <= 16'(shifted_q >>> 8);
                    write_packed <= pack(shifted_q);
                    if (p2[13]) phase <= WAVE_READ;
                    else if (p2[14]) phase <= WAVE_WRITE;
                    else advance_pc();
                end
                WAVE_READ: if (wave_ready) begin
                    // Writeback overlaps the next FETCH or the paired write.
                    // A final unpaired read must drain before exposing IDLE.
                    if (p2[14]) phase <= WAVE_WRITE;
                    else if (&pc) phase <= WAVE_READ_DRAIN;
                    else advance_pc();
                end
                WAVE_READ_DRAIN: advance_pc();
                WAVE_WRITE: if (wave_ready) advance_pc();
                default: phase <= IDLE;
            endcase
        end
    end
endmodule
