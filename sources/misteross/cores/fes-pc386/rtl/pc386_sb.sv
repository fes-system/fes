// SPDX-License-Identifier: MIT
// pc386 Sound Blaster 16 DSP (4.05) + CT1745 mixer (docs/pc386-machine-design.md):
// an original model from Creative's SB16 Hardware Programming Guide, with
// DOSBox-X's sblaster.cpp as the reference for corner behavior. Preserves
// full SB 2.01 backwards compatibility (ADPCM4/3/2, direct DAC, 8-bit DMA,
// high-speed, E2h identification) alongside SB16 DSP 4.x and CT1745 features:
//
// Registers relative to base (base+0-1 and base+8-9 are OPL2 in pc386_audio):
//   4  write: CT1745 mixer register index; read returns index
//   5  read/write: CT1745 mixer register data (00h reset, 04/22/26 SBPro map,
//      30-35h master/voice/FM L/R, 3Bh speaker, 80h IRQ, 81h DMA, 82h status)
//   6  write: bit 0 = 1 holds DSP in reset; release queues AAh after RESET_US
//   A  read data (returns E3h copyright bytes, FIFO reply, or out_last)
//   C  write command/data; read write status (AAh busy, 2Ah ready, FFh reset)
//   E  read status (bit 7 = data available) and acknowledge 8-bit IRQ
//   F  read FFh and acknowledge 16-bit IRQ
//
// Commands added for DSP 4.05 (lengths as length - 1):
//   41, 42 [hi lo]  set output / input sampling rate in Hz (5000..48000)
//   Bx [m lo hi]    16-bit DMA transfer on channel 5 (playback/record, stereo,
//                   signed/unsigned, single-cycle/auto-init)
//   Cx [m lo hi]    8-bit DMA transfer on channel 1 (same modes)
//   D5, D6, D9      pause, continue, and exit auto-init for 16-bit DMA
//   E1              returns 04h, 05h (DSP version 4.05)
//   E3              queues 45-byte Creative copyright string
//   F3              raise 16-bit IRQ 10 us later
module pc386_sb #(
    parameter integer RESET_US = 20
) (
    input wire clk, reset,
    input wire us_tick,               // 1 MHz enable
    input wire access, write,         // access: one clock per guest byte
    input wire [3:0] address,
    input wire [7:0] wdata,
    output reg [7:0] rdata,
    output wire irq,
    // Configured IRQ and 8-bit DMA channel (reflected in CT1745 80h/81h)
    input wire [7:0] sb_irq, sb_dma,
    // DMA channel 1 (8-bit)
    output reg drq,
    input wire dack_valid, dack_write,
    input wire [7:0] dack_wdata,
    output reg dack_done,
    output reg [7:0] dack_rdata,
    // DMA channel 5 (16-bit)
    output reg drq5,
    input wire dack16_valid, dack16_write,
    input wire [15:0] dack16_wdata,
    output reg dack16_done,
    output reg [15:0] dack16_rdata,
    // Audio & CT1745 mixer gains
    output wire [7:0] dac,            // unsigned 8-bit legacy/test tap, 80h silence
    output wire signed [15:0] dac_left, dac_right,
    output reg [4:0] mix_master_l, mix_master_r,
    output reg [4:0] mix_voice_l, mix_voice_r,
    output reg [4:0] mix_fm_l, mix_fm_r,
    output reg [4:0] mix_cd_l, mix_cd_r,
    output reg [1:0] mix_spk_vol
);
    localparam [1:0] RUNNING = 2'd0, IN_RESET = 2'd1, RESET_WAIT = 2'd2;
    localparam [2:0] NONE = 3'd0, PLAY = 3'd1, RECORD = 3'd2, SILENCE = 3'd3, IDENTIFY = 3'd4;
    localparam [1:0] PCM = 2'd0, ADPCM4 = 2'd1, ADPCM3 = 2'd2, ADPCM2 = 2'd3;

    reg [1:0] state;
    reg [7:0] reset_us;
    reg [7:0] command, argument0, argument1;
    reg [1:0] needed, received;
    reg command_pending, execute;
    reg [7:0] out_fifo [0:3];
    reg [2:0] out_head, out_tail;
    reg [7:0] out_last;
    reg copy_active;
    reg [5:0] copy_idx;
    reg [1:0] busy_us;
    reg [7:0] time_constant, test_register, dac_value;
    reg rate_mode;
    reg [15:0] rate_hz;
    reg [19:0] rate_acc;
    reg [15:0] block_length, remaining;
    reg [2:0] mode;
    reg autoinit, high_speed, halted, speaker;
    reg sb16_active, sb16_16bit, sb16_stereo, sb16_signed, last_was_sb16;
    reg stereo_phase, stereo_second_pending;
    reg signed [15:0] dac_l_reg, dac_r_reg;
    reg [8:0] period_us;
    reg [7:0] e2_add, e2_xor;
    reg [3:0] irq_us;
    reg irq_us_16;
    reg irq8_pending, irq16_pending;
    reg [15:0] last_length;
    reg [1:0] encoding;
    reg adpcm_ref;
    reg [1:0] codes_left;
    reg [1:0] codes_encoding;
    reg [7:0] adpcm_bits;
    reg [7:0] adpcm_reference, adpcm_step;
    reg [7:0] mix_addr;

    assign irq = irq8_pending || irq16_pending;

    // 45-byte SB16 E3h copyright string ("COPYRIGHT (C) CREATIVE TECHNOLOGY LTD, 1992.\0").
    function automatic [7:0] copy_char(input [5:0] idx);
        case (idx)
            6'd0:  copy_char = "C"; 6'd1:  copy_char = "O"; 6'd2:  copy_char = "P";
            6'd3:  copy_char = "Y"; 6'd4:  copy_char = "R"; 6'd5:  copy_char = "I";
            6'd6:  copy_char = "G"; 6'd7:  copy_char = "H"; 6'd8:  copy_char = "T";
            6'd9:  copy_char = " "; 6'd10: copy_char = "("; 6'd11: copy_char = "C";
            6'd12: copy_char = ")"; 6'd13: copy_char = " "; 6'd14: copy_char = "C";
            6'd15: copy_char = "R"; 6'd16: copy_char = "E"; 6'd17: copy_char = "A";
            6'd18: copy_char = "T"; 6'd19: copy_char = "I"; 6'd20: copy_char = "V";
            6'd21: copy_char = "E"; 6'd22: copy_char = " "; 6'd23: copy_char = "T";
            6'd24: copy_char = "E"; 6'd25: copy_char = "C"; 6'd26: copy_char = "H";
            6'd27: copy_char = "N"; 6'd28: copy_char = "O"; 6'd29: copy_char = "L";
            6'd30: copy_char = "O"; 6'd31: copy_char = "G"; 6'd32: copy_char = "Y";
            6'd33: copy_char = " "; 6'd34: copy_char = "L"; 6'd35: copy_char = "T";
            6'd36: copy_char = "D"; 6'd37: copy_char = ","; 6'd38: copy_char = " ";
            6'd39: copy_char = "1"; 6'd40: copy_char = "9"; 6'd41: copy_char = "9";
            6'd42: copy_char = "2"; 6'd43: copy_char = "."; default: copy_char = 8'h00;
        endcase
    endfunction

    wire [2:0] out_count = out_tail - out_head;
    wire out_available = out_count != 0 || copy_active;
    wire [7:0] out_head_byte = out_count != 0 ? out_fifo[out_head[1:0]] :
                               copy_active ? copy_char(copy_idx) : out_last;

    // Legacy 8-bit DAC (muted when speaker is off) vs SB16 Bx/Cx signed DAC.
    wire [7:0] legacy_dac = speaker ? dac_value : 8'h80;
    wire signed [15:0] legacy_pcm = {~legacy_dac[7], legacy_dac[6:0], 8'h00};
    assign dac_left = last_was_sb16 ? dac_l_reg : legacy_pcm;
    assign dac_right = last_was_sb16 ? dac_r_reg : legacy_pcm;
    assign dac = last_was_sb16 ? {~dac_l_reg[15], dac_l_reg[14:8]} : legacy_dac;

    // CT1745 mixer register view.
    wire [7:0] mix_irq_reg = sb_irq == 8'd2 ? 8'h01 :
                             sb_irq == 8'd5 ? 8'h02 :
                             sb_irq == 8'd7 ? 8'h04 :
                             sb_irq == 8'd10 ? 8'h08 : 8'h00;
    wire [7:0] mix_dma_reg = (sb_dma == 8'd0 ? 8'h01 :
                              sb_dma == 8'd1 ? 8'h02 :
                              sb_dma == 8'd3 ? 8'h08 : 8'h00) | 8'h20;
    wire [7:0] mix_irq_status = {3'b001, 3'b000, irq16_pending, irq8_pending};
    reg [7:0] mix_rdata;
    always @* begin
        case (mix_addr)
            8'h04: mix_rdata = {mix_voice_l[4:1], mix_voice_r[4:1]};
            8'h22: mix_rdata = {mix_master_l[4:1], mix_master_r[4:1]};
            8'h26: mix_rdata = {mix_fm_l[4:1], mix_fm_r[4:1]};
            8'h28: mix_rdata = {mix_cd_l[4:1], mix_cd_r[4:1]};
            8'h30: mix_rdata = {mix_master_l, 3'b000};
            8'h31: mix_rdata = {mix_master_r, 3'b000};
            8'h32: mix_rdata = {mix_voice_l, 3'b000};
            8'h33: mix_rdata = {mix_voice_r, 3'b000};
            8'h34: mix_rdata = {mix_fm_l, 3'b000};
            8'h35: mix_rdata = {mix_fm_r, 3'b000};
            8'h36: mix_rdata = {mix_cd_l, 3'b000};
            8'h37: mix_rdata = {mix_cd_r, 3'b000};
            8'h3b: mix_rdata = {mix_spk_vol, 6'b000000};
            8'h44, 8'h45, 8'h46, 8'h47: mix_rdata = 8'h80;
            8'h80: mix_rdata = mix_irq_reg;
            8'h81: mix_rdata = mix_dma_reg;
            8'h82: mix_rdata = mix_irq_status;
            default: mix_rdata = 8'h00;
        endcase
    end

    wire [2:0] pair = address[3:1];
    wire write_busy = busy_us != 0 || high_speed;
    always @* begin
        rdata = 8'hff;
        case (address)
            4'h4: rdata = mix_addr;
            4'h5: rdata = mix_rdata;
            4'ha, 4'hb: rdata = out_head_byte;
            4'hc, 4'hd: rdata = state != RUNNING ? 8'hff : write_busy ? 8'haa : 8'h2a;
            4'he: rdata = out_available ? 8'haa : 8'h2a;
            4'hf: rdata = 8'hff;
            default: ;
        endcase
    end

    // Argument bytes each command takes (DOSBox-X DSP_cmd_len_sb).
    function automatic [1:0] arguments(input [7:0] c);
        if (c[7:4] == 4'hb || c[7:4] == 4'hc) arguments = 2'd3;
        else case (c)
            8'h10, 8'h38, 8'h40, 8'he0, 8'he2, 8'he4: arguments = 2'd1;
            8'h14, 8'h15, 8'h16, 8'h17, 8'h24, 8'h41, 8'h42, 8'h48,
            8'h74, 8'h75, 8'h76, 8'h77, 8'h80: arguments = 2'd2;
            default: arguments = 2'd0;
        endcase
    endfunction

    function automatic [15:0] clamp_rate(input [15:0] raw);
        if (raw == 16'd0) clamp_rate = 16'd22050;
        else if (raw < 16'd5000) clamp_rate = 16'd5000;
        else if (raw > 16'd48000) clamp_rate = 16'd48000;
        else clamp_rate = raw;
    endfunction

    wire mixer_write = access && write && address == 4'h5;
    wire command_write = access && write && pair == 3'd6 && state == RUNNING && !write_busy;
    wire data_read = access && !write && pair == 3'd5;
    wire irq8_ack = access && !write && address == 4'he;
    wire irq16_ack = access && !write && address == 4'hf;

    wire [19:0] rate_sum = rate_acc + {4'd0, rate_hz};
    wire hz_sample_hit = rate_sum >= 20'd1000000;
    wire sample_event = us_tick && (rate_mode ? hz_sample_hit : period_us == 9'd1);
    wire dack = dack_valid && !dack_done;
    wire dack16 = dack16_valid && !dack16_done;
    wire [15:0] argument_length = {wdata, needed == 2'd3 ? argument1 : argument0};

    // One ADPCM code (the high bits of `code`): {next step, next reference}.
    function automatic [15:0] adpcm_decode(input [1:0] kind, input [3:0] code,
                                           input [7:0] reference, input [7:0] step);
        reg [8:0] index;
        reg [2:0] row, magnitude;
        reg negative;
        reg [7:0] delta, adjust;
        reg [9:0] sum;
        begin
            case (kind)
                ADPCM4: begin
                    index = {5'd0, code} + {1'b0, step};
                    if (index > 9'd63) index = 9'd63;
                    row = {1'b0, index[5:4]}; magnitude = index[2:0]; negative = index[3];
                    adjust = magnitude >= 3'd5 && row != 3'd3 ? 8'd16 : magnitude == 0 && row != 0 ? 8'hf0 : 8'd0;
                end
                ADPCM3: begin
                    index = {6'd0, code[3:1]} + {1'b0, step};
                    if (index > 9'd39) index = 9'd39;
                    row = index[5:3]; magnitude = {1'b0, index[1:0]}; negative = index[2];
                    adjust = magnitude == 3'd3 && row != 3'd4 ? 8'd8 : magnitude == 0 && row != 0 ? 8'hf8 : 8'd0;
                end
                default: begin
                    index = {7'd0, code[3:2]} + {1'b0, step};
                    if (index > 9'd23) index = 9'd23;
                    row = index[4:2]; magnitude = {2'd0, index[0]}; negative = index[1];
                    adjust = magnitude == 3'd1 && row != 3'd5 ? 8'd4 : magnitude == 0 && row != 0 ? 8'hfc : 8'd0;
                end
            endcase
            if (row == 0) delta = {5'd0, magnitude};
            else if (kind == ADPCM3 && row == 3'd4) delta = {4'd0, magnitude, 1'b1} * 8'd5;
            else delta = {4'd0, magnitude, 1'b1} << (row - 1'b1);
            sum = negative ? {2'd0, reference} - {2'd0, delta} : {2'd0, reference} + {2'd0, delta};
            adpcm_decode = {step + adjust, sum[9] ? 8'h00 : sum[8] ? 8'hff : sum[7:0]};
        end
    endfunction

    wire [7:0] adpcm_in = codes_left != 0 ? adpcm_bits : dack_wdata;
    wire [1:0] adpcm_kind = codes_left != 0 ? codes_encoding : encoding;
    wire [15:0] adpcm_next = adpcm_decode(adpcm_kind, adpcm_in[7:4], adpcm_reference, adpcm_step);
    wire [1:0] adpcm_more = encoding == ADPCM4 ? 2'd1 : encoding == ADPCM3 ? 2'd2 : 2'd3;
    wire [7:0] adpcm_shifted = adpcm_kind == ADPCM4 ? {adpcm_in[3:0], 4'd0}
                             : adpcm_kind == ADPCM3 ? {adpcm_in[4:0], 3'd0} : {adpcm_in[5:0], 2'd0};
    task automatic adpcm_play;
        adpcm_step <= adpcm_next[15:8];
        adpcm_reference <= adpcm_next[7:0];
        dac_value <= adpcm_next[7:0];
        adpcm_bits <= adpcm_shifted;
    endtask

    task automatic push(input [7:0] value);
        copy_active <= 0;
        out_fifo[out_tail[1:0]] <= value;
        out_tail <= out_tail + 1'b1;
    endtask

    task automatic reply(input [7:0] first, input [7:0] second, input two);
        copy_active <= 0;
        out_head <= out_tail;
        out_fifo[out_tail[1:0]] <= first;
        out_fifo[2'(out_tail[1:0] + 2'd1)] <= second;
        out_tail <= out_tail + (two ? 3'd2 : 3'd1);
    endtask

    task automatic block_done;
        remaining <= remaining - 1'b1;
        if (remaining == 0) begin
            if (sb16_active && sb16_16bit) irq16_pending <= 1;
            else irq8_pending <= 1;
            if (autoinit) begin
                remaining <= block_length;
            end else begin
                mode <= NONE;
                high_speed <= 0;
                stereo_second_pending <= 0;
            end
        end
    endtask

    task automatic start_legacy(input [2:0] kind, input [15:0] length, input auto, input fast,
                                input [1:0] code, input with_ref);
        mode <= kind;
        encoding <= code;
        adpcm_ref <= with_ref;
        remaining <= length;
        autoinit <= auto;
        high_speed <= fast;
        halted <= 0;
        sb16_active <= 0;
        sb16_16bit <= 0;
        sb16_stereo <= 0;
        sb16_signed <= 0;
        last_was_sb16 <= 0;
        stereo_phase <= 0;
        stereo_second_pending <= 0;
        drq <= 0; drq5 <= 0;
        period_us <= 9'd256 - {1'b0, time_constant};
        rate_acc <= 0;
    endtask

    task automatic start_sb16(input is16, input is_rec, input auto, input is_stereo,
                              input is_signed, input [15:0] length);
        mode <= is_rec ? RECORD : PLAY;
        encoding <= PCM;
        adpcm_ref <= 0;
        block_length <= length;
        remaining <= length;
        autoinit <= auto;
        high_speed <= 0;
        halted <= 0;
        sb16_active <= 1;
        sb16_16bit <= is16;
        sb16_stereo <= is_stereo;
        sb16_signed <= is_signed;
        last_was_sb16 <= 1;
        stereo_phase <= 0;
        stereo_second_pending <= 0;
        drq <= 0; drq5 <= 0;
        period_us <= 9'd256 - {1'b0, time_constant};
        rate_acc <= 0;
    endtask

    wire signed [15:0] sb16_sample8 = sb16_signed ? $signed({dack_wdata, 8'h00}) : $signed({~dack_wdata[7], dack_wdata[6:0], 8'h00});
    wire signed [15:0] sb16_sample16 = sb16_signed ? $signed(dack16_wdata) : $signed({~dack16_wdata[15], dack16_wdata[14:0]});

    always @(posedge clk) begin
        dack_done <= 0;
        dack16_done <= 0;
        if (reset) begin
            mix_addr <= 0;
            mix_master_l <= 5'd31; mix_master_r <= 5'd31;
            mix_voice_l <= 5'd31;  mix_voice_r <= 5'd31;
            mix_fm_l <= 5'd31;     mix_fm_r <= 5'd31;
            mix_cd_l <= 5'd31;     mix_cd_r <= 5'd31;
            mix_spk_vol <= 2'd3;
        end else begin
            if (access && write && address == 4'h4) mix_addr <= wdata;
            if (mixer_write) case (mix_addr)
                8'h00: begin
                    mix_master_l <= 5'd31; mix_master_r <= 5'd31;
                    mix_voice_l <= 5'd31;  mix_voice_r <= 5'd31;
                    mix_fm_l <= 5'd31;     mix_fm_r <= 5'd31;
                    mix_cd_l <= 5'd31;     mix_cd_r <= 5'd31;
                    mix_spk_vol <= 2'd3;
                end
                8'h04: begin
                    mix_voice_l <= {wdata[7:4], wdata[7]};
                    mix_voice_r <= {wdata[3:0], wdata[3]};
                end
                8'h22: begin
                    mix_master_l <= {wdata[7:4], wdata[7]};
                    mix_master_r <= {wdata[3:0], wdata[3]};
                end
                8'h26: begin
                    mix_fm_l <= {wdata[7:4], wdata[7]};
                    mix_fm_r <= {wdata[3:0], wdata[3]};
                end
                8'h28: begin
                    mix_cd_l <= {wdata[7:4], wdata[7]};
                    mix_cd_r <= {wdata[3:0], wdata[3]};
                end
                8'h30: mix_master_l <= wdata[7:3];
                8'h31: mix_master_r <= wdata[7:3];
                8'h32: mix_voice_l <= wdata[7:3];
                8'h33: mix_voice_r <= wdata[7:3];
                8'h34: mix_fm_l <= wdata[7:3];
                8'h35: mix_fm_r <= wdata[7:3];
                8'h36: mix_cd_l <= wdata[7:3];
                8'h37: mix_cd_r <= wdata[7:3];
                8'h3b: mix_spk_vol <= wdata[7:6];
                default: ;
            endcase
        end

        if (reset || (access && write && pair == 3'd3 && wdata[0])) begin
            state <= reset ? RUNNING : IN_RESET;
            reset_us <= 0;
            command_pending <= 0; execute <= 0; needed <= 0; received <= 0;
            command <= 0; argument0 <= 0; argument1 <= 0;
            out_head <= reset ? 3'd0 : out_tail;
            if (reset) out_tail <= 0;
            out_last <= 8'haa;
            copy_active <= 0; copy_idx <= 0;
            busy_us <= 0;
            time_constant <= 8'hd3; test_register <= 0; dac_value <= 8'h80;
            rate_mode <= 0; rate_hz <= 16'd22050; rate_acc <= 0;
            block_length <= 16'h07ff; remaining <= 0;
            mode <= NONE; autoinit <= 0; high_speed <= 0;
            halted <= 0; speaker <= 0;
            sb16_active <= 0; sb16_16bit <= 0; sb16_stereo <= 0; sb16_signed <= 0;
            last_was_sb16 <= 0; stereo_phase <= 0; stereo_second_pending <= 0;
            dac_l_reg <= 16'sd0; dac_r_reg <= 16'sd0;
            period_us <= 9'd45;
            e2_add <= 8'haa; e2_xor <= 8'h96;
            encoding <= PCM; adpcm_ref <= 0; codes_left <= 0; codes_encoding <= PCM;
            adpcm_bits <= 0; adpcm_reference <= 8'h80; adpcm_step <= 0;
            irq8_pending <= 0; irq16_pending <= 0; irq_us <= 0; irq_us_16 <= 0;
            drq <= 0; drq5 <= 0;
            if (reset) begin
                dack_rdata <= 8'h80;
                dack16_rdata <= 16'h0000;
            end
        end else begin
            if (access && write && pair == 3'd3 && state == IN_RESET) begin
                state <= RESET_WAIT;
                reset_us <= 0;
            end
            if (state == RESET_WAIT && us_tick) begin
                reset_us <= reset_us + 1'b1;
                if (reset_us == 8'(RESET_US - 1)) begin
                    state <= RUNNING;
                    push(8'haa);
                end
            end

            if (data_read) begin
                if (out_count != 0) begin
                    out_last <= out_fifo[out_head[1:0]];
                    out_head <= out_head + 1'b1;
                end else if (copy_active) begin
                    out_last <= copy_char(copy_idx);
                    if (copy_idx == 6'd44) copy_active <= 0;
                    else copy_idx <= copy_idx + 1'b1;
                end
            end
            if (irq8_ack) irq8_pending <= 0;
            if (irq16_ack) irq16_pending <= 0;
            if (us_tick && busy_us != 0) busy_us <= busy_us - 1'b1;
            if (us_tick && irq_us != 0) begin
                irq_us <= irq_us - 1'b1;
                if (irq_us == 1) begin
                    if (irq_us_16) irq16_pending <= 1;
                    else irq8_pending <= 1;
                end
            end

            // ---- Command bytes ------------------------------------------------
            execute <= 0;
            if (command_write) begin
                busy_us <= 2'd2;
                if (!command_pending) begin
                    command <= wdata;
                    needed <= arguments(wdata);
                    received <= 0;
                    command_pending <= arguments(wdata) != 0;
                    execute <= arguments(wdata) == 0;
                end else begin
                    if (received == 2'd0) argument0 <= wdata;
                    else if (received == 2'd1) argument1 <= wdata;
                    received <= received + 1'b1;
                    if (received + 1'b1 == needed) begin
                        command_pending <= 0;
                        execute <= 1;
                    end
                end
            end

            if (execute) begin
                if (command[7:4] == 4'hb) begin
                    start_sb16(1'b1, command[3], command[2], argument0[5], argument0[4], last_length);
                end else if (command[7:4] == 4'hc) begin
                    start_sb16(1'b0, command[3], command[2], argument0[5], argument0[4], last_length);
                end else case (command)
                    8'h10: begin dac_value <= argument0; last_was_sb16 <= 0; end
                    8'h14, 8'h15: start_legacy(PLAY, last_length, 0, 0, PCM, 0);
                    8'h1c: start_legacy(PLAY, block_length, 1, 0, PCM, 0);
                    8'h91: start_legacy(PLAY, block_length, 0, 1, PCM, 0);
                    8'h90: start_legacy(PLAY, block_length, 1, 1, PCM, 0);
                    8'h74, 8'h75: start_legacy(PLAY, last_length, 0, 0, ADPCM4, command[0]);
                    8'h76, 8'h77: start_legacy(PLAY, last_length, 0, 0, ADPCM3, command[0]);
                    8'h16, 8'h17: start_legacy(PLAY, last_length, 0, 0, ADPCM2, command[0]);
                    8'h7d: start_legacy(PLAY, block_length, 1, 0, ADPCM4, 1);
                    8'h7f: start_legacy(PLAY, block_length, 1, 0, ADPCM3, 1);
                    8'h1f: start_legacy(PLAY, block_length, 1, 0, ADPCM2, 1);
                    8'h24: start_legacy(RECORD, last_length, 0, 0, PCM, 0);
                    8'h2c: start_legacy(RECORD, block_length, 1, 0, PCM, 0);
                    8'h99: start_legacy(RECORD, block_length, 0, 1, PCM, 0);
                    8'h98: start_legacy(RECORD, block_length, 1, 1, PCM, 0);
                    8'h80: start_legacy(SILENCE, last_length, 0, 0, PCM, 0);
                    8'h20: push(8'h80);
                    8'h40: begin
                        time_constant <= argument0;
                        rate_mode <= 0;
                    end
                    8'h41, 8'h42: begin
                        // 41h/42h arguments are big-endian [rate_hi, rate_lo];
                        // last_length holds {second_byte, first_byte}.
                        rate_hz <= clamp_rate({last_length[7:0], last_length[15:8]});
                        rate_mode <= 1;
                        rate_acc <= 0;
                    end
                    8'h48: block_length <= last_length;
                    8'hd0: if (!(sb16_active && sb16_16bit)) begin
                        halted <= 1;
                        drq <= 0;
                    end
                    8'hd4: if (!(sb16_active && sb16_16bit)) halted <= 0;
                    8'hda: if (!(sb16_active && sb16_16bit)) autoinit <= 0;
                    8'hd5: if (sb16_active && sb16_16bit) begin
                        halted <= 1;
                        drq5 <= 0;
                    end
                    8'hd6: if (sb16_active && sb16_16bit) halted <= 0;
                    8'hd9: if (sb16_active && sb16_16bit) autoinit <= 0;
                    8'hd1: speaker <= 1;
                    8'hd3: speaker <= 0;
                    8'hd8: reply(speaker ? 8'hff : 8'h00, 8'h00, 0);
                    8'he0: reply(~argument0, 8'h00, 0);
                    8'he1: reply(8'h04, 8'h05, 1);
                    8'he2: begin
                        e2_add <= e2_add + (argument0 ^ e2_xor);
                        e2_xor <= {e2_xor[1:0], e2_xor[7:2]};
                        mode <= IDENTIFY;
                        sb16_active <= 0;
                        drq <= 1;
                    end
                    8'he3: begin
                        out_head <= out_tail;
                        copy_active <= 1;
                        copy_idx <= 0;
                    end
                    8'he4: test_register <= argument0;
                    8'he8: push(test_register);
                    8'hf2: begin irq_us <= 4'd10; irq_us_16 <= 0; end
                    8'hf3: begin irq_us <= 4'd10; irq_us_16 <= 1; end
                    default: ;
                endcase
            end

            // ---- Transfers ------------------------------------------------------
            // Second half of a stereo frame at 41h/42h Hz rate: re-arm DRQ
            // cleanly one clock after the Left sample completes.
            if (stereo_second_pending && !drq && !drq5) begin
                stereo_second_pending <= 0;
                if (mode != NONE && !halted) begin
                    if (sb16_16bit) drq5 <= 1;
                    else drq <= 1;
                end
            end

            if ((mode != NONE && mode != IDENTIFY || codes_left != 0) && !halted && us_tick) begin
                if (rate_mode) rate_acc <= hz_sample_hit ? rate_sum - 20'd1000000 : rate_sum;
                else period_us <= period_us == 9'd1 ? 9'd256 - {1'b0, time_constant} : period_us - 1'b1;

                if (sample_event) begin
                    if (codes_left != 0) begin
                        codes_left <= codes_left - 1'b1;
                        adpcm_play();
                    end else if (mode == SILENCE) begin
                        block_done();
                    end else if (mode != NONE && mode != IDENTIFY) begin
                        if (sb16_active && sb16_16bit) drq5 <= 1;
                        else drq <= 1;
                    end
                end
            end

            // 8-bit DMA acknowledge (channel 1)
            if (dack && drq) begin
                dack_done <= 1;
                drq <= 0;
                if (mode == IDENTIFY) begin
                    dack_rdata <= e2_add;
                    mode <= NONE;
                end else begin
                    dack_rdata <= (sb16_active && sb16_signed) ? 8'h00 : 8'h80;
                    if (mode == PLAY && dack_write) begin
                        if (sb16_active) begin
                            if (!sb16_stereo) begin
                                dac_l_reg <= sb16_sample8;
                                dac_r_reg <= sb16_sample8;
                            end else if (!stereo_phase) begin
                                dac_l_reg <= sb16_sample8;
                            end else begin
                                dac_r_reg <= sb16_sample8;
                            end
                        end else if (encoding == PCM) begin
                            dac_value <= dack_wdata;
                        end else begin
                            codes_left <= adpcm_more;
                            codes_encoding <= encoding;
                            if (adpcm_ref) begin
                                adpcm_ref <= 0;
                                adpcm_reference <= dack_wdata;
                                adpcm_step <= 0;
                                adpcm_bits <= 0;
                                dac_value <= dack_wdata;
                            end else adpcm_play();
                        end
                    end
                    if (sb16_active && sb16_stereo) begin
                        stereo_phase <= !stereo_phase;
                        if (rate_mode && !stereo_phase && remaining != 0) stereo_second_pending <= 1;
                    end
                    block_done();
                end
            end else if (dack) dack_done <= 1;

            // 16-bit DMA acknowledge (channel 5)
            if (dack16 && drq5) begin
                dack16_done <= 1;
                drq5 <= 0;
                dack16_rdata <= sb16_signed ? 16'h0000 : 16'h8000;
                if (mode == PLAY && dack16_write) begin
                    if (!sb16_stereo) begin
                        dac_l_reg <= sb16_sample16;
                        dac_r_reg <= sb16_sample16;
                    end else if (!stereo_phase) begin
                        dac_l_reg <= sb16_sample16;
                    end else begin
                        dac_r_reg <= sb16_sample16;
                    end
                end
                if (sb16_stereo) begin
                    stereo_phase <= !stereo_phase;
                    if (rate_mode && !stereo_phase && remaining != 0) stereo_second_pending <= 1;
                end
                block_done();
            end else if (dack16) dack16_done <= 1;
        end
    end

    always @(posedge clk) if (command_write && command_pending && received == needed - 1'b1) last_length <= argument_length;
endmodule
