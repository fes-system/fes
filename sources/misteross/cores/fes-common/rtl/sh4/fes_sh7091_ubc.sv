`ifdef FES_DC_NO_USER_BREAK
// Holds the user break registers for a build that never breaks. The widths,
// write lanes and reset values are those of the comparing controller.
module fes_sh7091_ubc (
    input  logic        clk, reset, power_reset,
    input  logic        request,
    input  logic        register_page, asid_page,
    input  logic [3:0]  register_offset,
    input  logic [3:0]  rmask, wstrb,
    input  logic [31:0] wdata,
    output logic        selected, rvalid,
    output logic [31:0] rdata
);
    localparam logic [3:0] BBRA = 2, BBRB = 5, BRCR = 8, BASRA = 9, BASRB = 10;
    // BARA, BAMRA, BARB, BAMRB, BDRB, BDMRB, BASRA and BASRB have no reset
    // value. Narrow registers are stored zero-extended.
    // A read needs wstrb == 0 and a write wstrb == lanes, so one access never
    // does both. Without no_rw_check Quartus assumes old-data read-during-write,
    // which an MLAB cannot give, and builds the array from 512 registers.
    (* ramstyle = "MLAB, no_rw_check" *) logic [31:0] comparand [0:15];
    logic [6:0] break_bus [0:1];
    logic [1:0] matched;
    logic pc_after_a, pc_after_b, data_enable, sequence_enable, debug_vector;
    logic reg_bank, asid_bank, byte_access, word_access, wide_access, write;
    logic [3:0] index, lanes;

    assign index = asid_bank ? (register_offset[0] ? BASRA : BASRB) : register_offset;
    assign reg_bank = register_page && register_offset <= 4'd8;
    assign asid_bank = asid_page && register_offset inside {4'd5, 4'd6};
    assign selected = reg_bank || asid_bank;
    assign byte_access = asid_bank || (reg_bank && register_offset inside {4'd1, 4'd4});
    assign word_access = reg_bank && register_offset inside {4'd2, 4'd5, 4'd8};
    assign wide_access = reg_bank && !byte_access && !word_access;
    assign lanes = { {2{wide_access}}, wide_access || word_access, 1'b1};
    assign write = !reset && request && selected && wstrb == lanes;

    always_ff @(posedge clk) begin
        if (write && !word_access)
            comparand[index] <= wide_access ? wdata : asid_bank ? {24'b0, wdata[7:0]} : {28'b0, wdata[3:0]};
    end

    always_ff @(posedge clk) begin
        if (reset) begin
            rvalid <= 0;
            pc_after_a <= 0;
            pc_after_b <= 0;
            data_enable <= 0;
            sequence_enable <= 0;
            if (power_reset) begin
                break_bus[0] <= 0;
                break_bus[1] <= 0;
                matched <= 0;
                debug_vector <= 0;
            end
        end else begin
            rvalid <= request && selected && wstrb == 0;
            if (request && selected && wstrb == 0) begin
                rdata <= 0;
                if (rmask == lanes) case (index)
                    BBRA: rdata[6:0] <= break_bus[0];
                    BBRB: rdata[6:0] <= break_bus[1];
                    BRCR: rdata[15:0] <= {matched[0], matched[1], 3'b0, pc_after_a, 2'b0, data_enable,
                                           pc_after_b, 2'b0, sequence_enable, 2'b0, debug_vector};
                    default: rdata <= comparand[index];
                endcase
            end
            if (write) case (index)
                BBRA: break_bus[0] <= wdata[6:0];
                BBRB: break_bus[1] <= wdata[6:0];
                BRCR: begin
                    matched <= {wdata[14], wdata[15]};
                    pc_after_a <= wdata[10];
                    pc_after_b <= wdata[6];
                    data_enable <= wdata[7];
                    sequence_enable <= wdata[3];
                    debug_vector <= wdata[0];
                end
                default: ;
            endcase
        end
    end
endmodule
`else
// Compares architectural fetch and operand events at the user break registers.
module fes_sh7091_ubc (
    input  logic        clk, reset, power_reset,
    input  logic        request,
    input  logic        register_page, asid_page,
    input  logic [3:0]  register_offset,
    input  logic [3:0]  rmask, wstrb,
    input  logic [31:0] wdata,
    output logic        selected, rvalid,
    output logic [31:0] rdata,
    input  logic        observed, allow_pre, allow_post, operand, written, data_present,
    input  logic [2:0]  operand_size,
    input  logic [7:0]  observed_asid,
    input  logic [31:0] observed_address,
    input  logic [63:0] observed_data,
    input  logic [1:0]  retired_matches,
    output logic [1:0]  post_matches,
    output logic        enabled, pre_break, post_break, debug_vector
);
    localparam logic [3:0] BASRA = 9, BASRB = 10;
    logic [31:0] break_address [0:1];
    logic [7:0] break_asid [0:1];
    logic [3:0] break_mask [0:1];
    logic [6:0] break_bus [0:1];
    logic [1:0] channel_enabled;
    logic [31:0] break_data, data_mask;
    logic [1:0] matched;
    logic pc_after_a, pc_after_b, data_enable, sequence_enable, sequence_armed;
    logic [1:0] compare_address, bus_match, match_channel, before_matches, reported, set_flag;
    logic reg_bank, asid_bank, byte_access, word_access, wide_access;
    logic [3:0] index, lanes;
    logic [31:0] align_bits;
    logic [31:0] data_care_mask, data_low;
    logic compare_data, write_control, write_channel_enabled;

    function automatic logic [31:0] unmasked_address(input logic [2:0] mode);
        case (mode)
            0: return 32'hffff_ffff;
            1: return 32'hffff_fc00;
            2: return 32'hffff_f000;
            3: return 32'h0000_0000;
            4: return 32'hffff_0000;
            5: return 32'hfff0_0000;
            default: return 32'hffff_ffff;
        endcase
    endfunction

    assign index = asid_bank ? {3'b100, register_offset[0]} : register_offset;
    assign reg_bank = register_page && register_offset <= 4'd8;
    assign asid_bank = asid_page && register_offset inside {4'd5, 4'd6};
    assign selected = reg_bank || asid_bank;
    assign byte_access = asid_bank || (reg_bank && register_offset inside {4'd1, 4'd4});
    assign word_access = reg_bank && register_offset inside {4'd2, 4'd5, 4'd8};
    assign wide_access = reg_bank && !byte_access && !word_access;
    assign lanes = { {2{wide_access}}, wide_access || word_access, 1'b1};
    assign write_control = request && reg_bank && register_offset == 8 && wstrb == 4'h3;
    assign write_channel_enabled = (|wdata[5:4]) && (|wdata[3:2]);

    always_comb begin
        case (operand_size)
            2: align_bits = 32'hffff_fffe;
            3: align_bits = 32'hffff_fffc;
            4: align_bits = 32'hffff_fff8;
            default: align_bits = 32'hffff_ffff;
        endcase
        case (operand_size)
            1: begin
                data_low = {16'b0, observed_data[7:0], observed_data[7:0]};
                data_care_mask = ~data_mask & 32'h0000_ffff;
            end
            2: begin
                data_low = {16'b0, observed_data[15:0]};
                data_care_mask = ~data_mask & 32'h0000_ffff;
            end
            default: begin
                data_low = observed_data[31:0];
                data_care_mask = ~data_mask;
            end
        endcase
    end
    assign compare_data = data_present &&
                          (((data_low ^ break_data) & data_care_mask) == 0 ||
                           (operand_size == 4 && ((observed_data[63:32] ^ break_data) & data_care_mask) == 0));

    for (genvar channel = 0; channel < 2; channel++) begin : break_channel
        logic [31:0] address_bits;
        logic [2:0] size;
        assign size = {break_bus[channel][6], break_bus[channel][1:0]};
        assign address_bits = unmasked_address({break_mask[channel][3], break_mask[channel][1:0]}) &
                              (operand ? align_bits : 32'hffff_ffff);
        assign compare_address[channel] = ((observed_address ^ break_address[channel]) & address_bits) == 0;
        assign bus_match[channel] = compare_address[channel] &&
              (break_mask[channel][2] || observed_asid == break_asid[channel]) &&
              (operand ? break_bus[channel][5] : break_bus[channel][4] && !break_address[channel][0]) &&
              (written ? break_bus[channel][3] : break_bus[channel][2]) &&
              (size == 0 || size == operand_size);
        assign match_channel[channel] = bus_match[channel] &&
              (channel == 0 || !operand || !data_enable || compare_data);
    end

    // A post-execution match is a candidate until the CPU commits the
    // instruction. An exception or abandoned operation can discard it.
    // A pre-execution observation is an instruction address, never an
    // operand watchpoint. Its flags and sequence state need no data compare.
    assign before_matches = observed && allow_pre && !operand ? bus_match & ~{pc_after_b, pc_after_a} : 2'b00;
    assign post_matches = observed && allow_post ? match_channel & {operand || pc_after_b, operand || pc_after_a} : 2'b00;
    assign reported = before_matches | retired_matches;
    assign set_flag = {reported[1] && (!sequence_enable || sequence_armed),
                       reported[0] && !sequence_enable};
    assign pre_break = (before_matches[0] && !sequence_enable) ||
                       (before_matches[1] && (!sequence_enable || sequence_armed));
    assign post_break = (retired_matches[0] && !sequence_enable) ||
                        (retired_matches[1] && (!sequence_enable || sequence_armed));

    always_ff @(posedge clk) begin
        if (reset) begin
            rvalid <= 0;
            pc_after_a <= 0;
            pc_after_b <= 0;
            data_enable <= 0;
            sequence_enable <= 0;
            sequence_armed <= 0;
            if (power_reset) begin
                break_bus[0] <= 0;
                break_bus[1] <= 0;
                channel_enabled <= 0;
                enabled <= 1'b0;
                matched <= 0;
                debug_vector <= 0;
            end
        end else begin
            rvalid <= request && selected && wstrb == 0;
            if (request && selected && wstrb == 0) begin
                rdata <= 0;
                if (rmask == lanes) case (index)
                    0: rdata <= break_address[0];
                    1: rdata[3:0] <= break_mask[0];
                    2: rdata[6:0] <= break_bus[0];
                    3: rdata <= break_address[1];
                    4: rdata[3:0] <= break_mask[1];
                    5: rdata[6:0] <= break_bus[1];
                    6: rdata <= break_data;
                    7: rdata <= data_mask;
                    8: rdata[15:0] <= {matched[0], matched[1], 3'b0, pc_after_a, 2'b0, data_enable,
                                        pc_after_b, 2'b0, sequence_enable, 2'b0, debug_vector};
                    BASRA: rdata[7:0] <= break_asid[0];
                    BASRB: rdata[7:0] <= break_asid[1];
                    default: ;
                endcase
            end

            // Each 32-bit comparator register requires all four lanes.
            // Decode it locally, keeping the ASID page priority at offset 6.
            if (request && register_page && &wstrb) case (register_offset)
                0: break_address[0] <= wdata;
                3: break_address[1] <= wdata;
                6: if (!asid_page) break_data <= wdata;
                7: data_mask <= wdata;
                default: ;
            endcase
            if (request && selected && wstrb == lanes) case (index)
                1: break_mask[0] <= wdata[3:0];
                // Publish the aggregate on the BBR write edge. Fetch and
                // interrupt arbitration do not have to combine channels.
                2: begin
                    break_bus[0] <= wdata[6:0];
                    channel_enabled[0] <= write_channel_enabled;
                    enabled <= write_channel_enabled || channel_enabled[1];
                end
                4: break_mask[1] <= wdata[3:0];
                5: begin
                    break_bus[1] <= wdata[6:0];
                    channel_enabled[1] <= write_channel_enabled;
                    enabled <= write_channel_enabled || channel_enabled[0];
                end
                BASRA: break_asid[0] <= wdata[7:0];
                BASRB: break_asid[1] <= wdata[7:0];
                default: ;
            endcase

            if (write_control) begin
                matched <= {wdata[14], wdata[15]};
                pc_after_a <= wdata[10];
                pc_after_b <= wdata[6];
                data_enable <= wdata[7];
                sequence_enable <= wdata[3];
                debug_vector <= wdata[0];
            end
            if (|reported)
                matched <= (write_control ? {wdata[14], wdata[15]} : matched) | set_flag;
            // While disarmed, A establishes the sequence. Once armed, B
            // clears it even when A also matches on the same observation.
            sequence_armed <= sequence_enable && (!write_control || wdata[3]) &&
                              (sequence_armed ? !reported[1] : reported[0]);
        end
    end
endmodule
`endif
