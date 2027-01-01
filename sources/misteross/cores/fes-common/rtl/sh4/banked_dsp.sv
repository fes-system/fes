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
    (* ramstyle = "M20K" *) logic signed [31:0] temp_ram [128];
    // Rows 32 to 47 repeat EFREG for configuration reads.
    (* ramstyle = "M20K" *) logic signed [31:0] mems [48];
    logic signed [31:0] memval [4];

    logic [1:0][15:0] sample_ext;
    logic [15:0] p0, p1, p2, p3, cword, madrs_word;
    logic signed [31:0] temp_value, mems_value, memval_value, acc;
    logic signed [20:0] frc;
    logic [27:0] yreg_hi;
    typedef enum logic [1:0] {READ_PROGRAM, READ_RAM, READ_MEMVAL, READ_HELD} read_group_t;
    read_group_t read_group;
    logic [1:0] read_member;
    logic [15:0] ef_known;
    logic [31:0] cfg_other_rdata;
    logic signed [31:0] product_scaled;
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
    // Share one 7-bit adder between OPERANDS read index and COMMIT write index.
    wire [6:0] temp_offset = (phase == COMMIT ? p0[7:1] : p0[15:9]) + mdec[6:0];
    wire memory_op = p2[14] || p2[13];
    wire invalid = p0[0] || p1[0] || p2[7] ||
                   (memory_op && (!pc[0] || p2[15] || p3[15] || p3[8] || |p3[6:0]));
    wire [15:0] ring_index = 16'(({madrs_word, 1'b1} + {mdec[15:0], p3[7]}) >> 1) & rbl;
    // ACC, TEMP and the instruction hold from MULTIPLY through COMMIT. The
    // bias is therefore selected in COMMIT, and its negation shares the
    // carry of the accumulator addition.
    wire bias_negative = p2[2] && !p2[1];
    wire signed [31:0] bias = p2[1] ? 32'sd0 : (p2[0] ? acc : temp_value) ^ {32{p2[2]}};
    wire mix_source = ira[5:4] == 2'b10;
    assign mix_read = phase == OPERANDS && !invalid && mix_source;
    assign mix_lane = ira[3:0];
    wire signed [15:0] ext_sample = ira[0] ? $signed(sample_ext[1]) : $signed(sample_ext[0]);
    wire signed [31:0] ext_value = (ira[5:1] == 5'b11000) ?
        {{8{ext_sample[15]}}, ext_sample, 8'b0} : 32'sd0;
    wire signed [31:0] selected_input = !ira[5] ? mems_value :
                                        !ira[4] ? (mix_value <<< 4) : ext_value;
    wire signed [31:0] x = p1[15] ? selected_input : temp_value;
    logic signed [20:0] y;
    logic signed [31:0] shifted;
    always_comb begin
        case (p1[14:13])
            2'd0: y = frc;
            2'd1: y = {{8{cword[15]}}, cword[15:3]};
            2'd2: y = $signed(yreg_hi[27:7]);
            default: y = {9'b0, yreg_hi[11:0]};
        endcase
        shifted = (p2[5] ^ p2[4]) ? acc <<< 1 : acc;
        // A value fits in 24 bits when bits 31:23 all repeat the sign.
        if (!p2[5] && shifted[31:23] != {9{shifted[31]}})
            shifted = {{9{shifted[31]}}, {23{!shifted[31]}}};
    end
    /* verilator lint_off UNUSEDSIGNAL */
    (* multstyle = "dsp" *) wire signed [52:0] product_full = x * y;
    /* verilator lint_on UNUSEDSIGNAL */

    // Packed DSP delay RAM. Packed silence is 0x6000, not raw zero.
    // 3-nibble priority encoder + 2-stage (3:1 then 4:1) barrel shift.
    function automatic logic [15:0] pack(input logic [23:0] value);
        logic [11:0] diff;
        logic [3:0] exponent, sh;
        logic [13:0] m4;
        logic [10:0] mantissa;
        logic hi_nz, mid_nz;
        logic [1:0] hi_off, mid_off, lo_off;
        diff = value[23:12] ^ value[22:11];
        hi_nz  = |diff[11:8];
        mid_nz = |diff[7:4];
        hi_off  = diff[11] ? 2'd0 : diff[10] ? 2'd1 : diff[9] ? 2'd2 : 2'd3;
        mid_off = diff[7]  ? 2'd0 : diff[6]  ? 2'd1 : diff[5] ? 2'd2 : 2'd3;
        lo_off  = diff[3]  ? 2'd0 : diff[2]  ? 2'd1 : diff[1] ? 2'd2 : 2'd3;
        if (hi_nz)           exponent = {2'b00, hi_off};
        else if (mid_nz)     exponent = {2'b01, mid_off};
        else if (|diff[3:0]) exponent = {2'b10, lo_off};
        else                 exponent = 4'd12;
        sh = (exponent == 4'd12) ? 4'd11 : exponent;
        case (sh[3:2])
            2'b00:   m4 = value[21:8];
            2'b01:   m4 = value[17:4];
            default: m4 = value[13:0];
        endcase
        case (sh[1:0])
            2'b00:   mantissa = m4[13:3];
            2'b01:   mantissa = m4[12:2];
            2'b10:   mantissa = m4[11:1];
            default: mantissa = m4[10:0];
        endcase
        return {value[23], exponent, mantissa};
    endfunction

    function automatic logic signed [31:0] unpack(input logic [15:0] value);
        logic s, lt12;
        logic [3:0] exponent;
        logic [23:0] magnitude, res24;
        s = value[15];
        lt12 = ~&value[14:13];
        exponent = lt12 ? value[14:11] : 4'd11;
        magnitude = {s, lt12 ? ~s : s, value[10:0], 11'b0};
        res24 = 24'($signed(magnitude) >>> exponent);
        return {{8{res24[23]}}, res24};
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
    wire cfg_ef = phase == IDLE && cfg_bank == 6;
    wire cfg_memval = phase == IDLE && cfg_bank == 5;
    wire operands_read = phase == OPERANDS && !invalid;
    wire dsp_temp_wr = phase == COMMIT && p0[8];
    wire dsp_mems_wr = phase == MULTIPLY && p1[6];
    wire capture_wave_read = !reset && phase == WAVE_READ && wave_ready;

    // Configuration and instruction writes use the same result port.
    // The configuration read still observes the old value on this edge.
    wire cfg_ef_write = cfg_ef && cfg_we && cfg_addr < 16;
    wire dsp_ef_write = phase == COMMIT && p2[12];
    wire ef_write = cfg_ef_write || dsp_ef_write;
    wire [3:0] ef_lane = phase == COMMIT ? p2[11:8] : cfg_addr[3:0];
    wire [15:0] ef_data = phase == COMMIT ? shifted[23:8] : cfg_data[15:0];
    wire [31:0] mems_wdata = {
        ef_write ? 16'b0 : (dsp_mems_wr ? memval_value[31:16] : cfg_data[31:16]),
        dsp_ef_write ? shifted[23:8] : (dsp_mems_wr ? memval_value[15:0] : cfg_data[15:0])
    };

    wire [6:0] temp_rd_addr = cfg_temp ? cfg_addr[6:0] : temp_offset;
    wire [5:0] mems_rd_addr = cfg_ef ? {2'b10, cfg_addr[3:0]} : cfg_mems ? {1'b0, cfg_addr[4:0]} : {1'b0, ira[4:0]};
    wire [1:0] memval_rd_addr = cfg_memval ? cfg_addr[1:0] : pc[1:0];
    wire [6:0] temp_wr_addr = dsp_temp_wr ? temp_offset : cfg_addr[6:0];
    // EFREG is written in COMMIT or by CFG, never with a MEMS write.
    wire [5:0] mems_wr_addr = ef_write ? {2'b10, ef_lane} : dsp_mems_wr ? {1'b0, p1[5:1]} : {1'b0, cfg_addr[4:0]};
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
        if (!reset && (cfg_mems || cfg_ef || (operands_read && ira < 32)))
            mems_value <= mems[mems_rd_addr];
        if (!reset && (cfg_memval || (operands_read && p1[6])))
            memval_value <= memval[memval_rd_addr];
        if (!reset && (dsp_temp_wr || (cfg_temp && cfg_we && cfg_addr < 128)))
            temp_ram[temp_wr_addr] <= dsp_temp_wr ? shifted : cfg_data;
        if (!reset && (ef_write || dsp_mems_wr || (cfg_mems && cfg_we && cfg_addr < 32)))
            mems[mems_wr_addr] <= mems_wdata;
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
        case (read_group)
            READ_PROGRAM: case (read_member)
                2'd0: cfg_rdata[15:0] = p0;
                2'd1: cfg_rdata[15:0] = p1;
                2'd2: cfg_rdata[15:0] = p2;
                2'd3: cfg_rdata[15:0] = p3;
            endcase
            READ_RAM: case (read_member)
                2'd0: cfg_rdata[15:0] = cword;
                2'd1: cfg_rdata[15:0] = madrs_word;
                2'd2: cfg_rdata[15:0] = temp_value[15:0];
                2'd3: cfg_rdata[15:0] = mems_value[15:0];
            endcase
            READ_MEMVAL: cfg_rdata[15:0] = memval_value[15:0];
            READ_HELD:   cfg_rdata[15:0] = cfg_other_rdata[15:0];
        endcase
        case (read_group)
            READ_RAM:    cfg_rdata[31:16] = read_member[1] ? (read_member[0] ? mems_value[31:16] : temp_value[31:16]) : 16'b0;
            READ_MEMVAL: cfg_rdata[31:16] = memval_value[31:16];
            READ_HELD:   cfg_rdata[31:16] = cfg_other_rdata[31:16];
            default:     cfg_rdata[31:16] = 16'b0;
        endcase
    end

    always_ff @(posedge clk) begin
        // Reset clears EFREG but not its RAM copy. A lane reads as zero
        // until its first write after reset.
        if (reset) begin
            efreg <= '0;
            ef_known <= '0;
        end else if (ef_write) begin
            for (int i = 0; i < 16; i++)
                if (ef_lane == i[3:0]) begin
                    efreg[i] <= ef_data;
                    ef_known[i] <= 1'b1;
                end
        end
    end

    // RBL is always 2**k - 1. RBL + 1 then has only the bit above its top
    // one, and MDEC is in 1..RBL+1 when MDEC - 1 has no bit outside RBL.
    // MDEC of zero wraps to all ones here, which is also outside.
    wire [16:0] mdec_less = mdec - 17'd1;
    wire [16:0] ring_length = {rbl, 1'b1} & ~{1'b0, rbl};
    wire mdec_outside = |(mdec_less & ~{1'b0, rbl});
    task automatic advance_pc;
        if (&pc) begin
            mdec <= mdec == 1 ? ring_length : mdec_less;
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
            cfg_other_rdata <= 0;
            read_group <= READ_HELD;
        end else begin
            case (phase)
                IDLE: begin
                    read_member <= cfg_bank == 0 ? cfg_addr[1:0] : cfg_bank[2] ? 2'd3 : 2'(cfg_bank[1:0] - 2'd1);
                    case (cfg_bank)
                        0: read_group <= READ_PROGRAM;
                        1, 2, 3, 4: read_group <= READ_RAM;
                        5: read_group <= READ_MEMVAL;
                        6: read_group <= ef_known[cfg_addr[3:0]] ? READ_RAM : READ_HELD;
                        7: read_group <= READ_HELD;
                    endcase
                    // Only banks 6 and 7 can select READ_HELD.
                    if (cfg_bank[2:1] == 2'b11) begin
                        cfg_other_rdata <= 0;
                        if (cfg_bank[0] && cfg_addr[8:2] == 7'b0) case (cfg_addr[1:0])
                            2'd0: cfg_other_rdata <= {11'b0, rbp_halfword, 1'b0};
                            2'd1: cfg_other_rdata <= {16'b0, rbl};
                            2'd2: cfg_other_rdata <= {15'b0, mdec};
                            default: ;
                        endcase
                    end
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
                            6: if (cfg_addr >= 16) unsupported <= 1;
                            7: case (cfg_addr)
                                0: if (!(|cfg_data[31:21]) && !cfg_data[0])
                                        rbp_halfword <= cfg_data[20:1];
                                    else unsupported <= 1;
                                1: if (!(|cfg_data[31:16]) && !(|(cfg_data[15:1] & ~cfg_data[14:0])))
                                        rbl <= cfg_data[15:0];
                                    else unsupported <= 1;
                                2: if (!(|cfg_data[31:17])) mdec <= cfg_data[16:0];
                                    else unsupported <= 1;
                                default: unsupported <= 1;
                            endcase
                        endcase
                    end else if (sample_valid && sample_ready) begin
                        if (mdec_outside) begin
                            unsupported <= 1;
                        end else begin
                            sample_ext <= exts;
                            pc <= 0;
                            acc <= 0;
                            frc <= 0;
                            yreg_hi <= 0;
                            phase <= FETCH;
                        end
                    end
                end
                FETCH: begin
                    // Preserve CFG data after the first instruction begins
                    // using RAM. At this edge its shared Q is still intact.
                    if (read_group != READ_HELD) cfg_other_rdata <= cfg_rdata;
                    read_group <= READ_HELD;
                    phase <= OPERANDS;
                end
                OPERANDS: begin
                    if (invalid) begin
                        unsupported <= 1;
                        phase <= IDLE;
                    end else begin
                        phase <= MULTIPLY;
                    end
                end
                MULTIPLY: begin
                    product_scaled <= $signed(product_full[43:12]);
                    if (p2[3]) yreg_hi <= selected_input[31:4];
                    wave_address_q <= rbp_halfword + {4'b0,ring_index};
                    phase <= COMMIT;
                end
                COMMIT: begin
                    acc <= 32'(({product_scaled, 1'b1} + {bias, bias_negative}) >> 1);
                    if (p2[6]) frc <= p2[5:4] == 2'd3 ? {9'b0, shifted[11:0]} : $signed(shifted[31:11]);
                    write_packed <= pack(shifted[23:0]);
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
