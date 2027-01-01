// Time-multiplexed AICA dry voice engine. All ports use the Holly bus clock.
// A second read port on the AICA register file supplies the current voice's
// controls. Wave requests keep their address until the shared port replies.
module wet_voice_mixer #(parameter bit WAVE_SERVICE=0) (
    output logic voice_probe,
    output logic [5:0] voice_slot,
    output logic [63:0] voice_wanted,
    output logic [63:0] voice_playing,
    output logic voice_save,
    output logic [15:0] voice_pos,
    output logic voice_held,
    output logic voice_cache_write,

    input  logic clk, reset, sample_tick,
    input  logic cd_valid,
    input  logic signed [16:0] cd_left, cd_right,
    input  logic [15:0] master,
    input  logic key_write, key_on, key_execute,
    input  logic [5:0] key_slot,
    output logic key_read,
    input  logic [5:0] monitor_slot,
    input  logic monitor_status_read,
    output logic [15:0] monitor_status, monitor_position,
    output logic cfg_read,
    output logic [10:0] cfg_word,
    input  logic [15:0] cfg_data,
    output logic wave_valid,
    output logic [20:2] wave_word,
    input  logic wave_ready,
    input  logic [31:0] wave_data,
    input  logic wave_write_done,
    input  logic [20:2] wave_write_word,
    output logic pcm_valid, overrun,
    output logic begin_frame, prefetch, accumulate, finish_frame,
    output logic [3:0] send_lane,
    output logic signed [19:0] send,
    output logic signed [22:0] pre_master_l,pre_master_r,
    output logic [15:0] frame_master,
    output logic signed [15:0] pcm_left, pcm_right
);
    typedef enum logic [3:0] {IDLE, PICK, CONFIG, PREPARE, LOOKUP, FETCH, DECODE,
                              INTERPOLATE, GAIN, STEP, SAVE, OUTPUT_PCM} state_t;
    typedef struct packed {
        logic [15:0] position;
        logic [9:0] phase;
        logic signed [15:0] previous, loop_previous;
        logic [14:0] quant, loop_quant;
        logic loop_seen;
        logic [25:0] aeg;
        logic [1:0] aeg_state;
        logic aeg_held_key;
    } voice_t;

    state_t state;
    (* ramstyle = "M20K, no_rw_check" *) voice_t saved [64];
    (* ramstyle = "M20K, no_rw_check" *) logic [15:0] positions [64];
    voice_t voice, saved_voice;
    logic [63:0] key_bits, wanted, frame_keys, playing;
    logic [63:0] loop_event;
    logic [15:0] positions_q, pos_fwd_data;
    logic pos_fwd;
    wire [15:0] monitored_position = pos_fwd ? pos_fwd_data : positions_q;
    logic [5:0] slot;
    logic [3:0] config_count;
    logic [15:0] master_sample, control, sa_low, lsa, pitch, pan, level;
    logic [16:0] end_sample;
    logic loop_past_end, loop_at_end;
    logic peek_next, advancing, voice_running;
    logic [8:0] steps;
    logic [9:0] new_phase;
    logic signed [15:0] first_sample, second_sample;
    logic [14:0] first_quant;
    // Headroom for 64 voices plus two full-scale external inputs.
    logic signed [22:0] left_total, right_total;
    (* multstyle = "dsp" *) logic signed [27:0] frac0, frac1;
    // Sample working set is separate from the ARM/DMA line cache. A flat
    // low-bit index made streams with aligned bases evict one another.
    // Fold all address bits, and snoop accepted wave writes on the bus.
    (* ramstyle = "M20K, no_rw_check" *) logic [50:0] wave_cache [64];
    logic [63:0] wave_cached;
    logic [50:0] cache_q;
    logic [15:0] latched_half;
    logic [1:0] latched_lane;

    // Memory byte lanes and nibble select use the same wrap as the 2 MiB
    // wave aperture. PCMS=3 uses a four-sample-aligned streaming loop end.
    wire adpcm = control[8];
    wire streaming = control[8:7] == 2'b11;
    wire [16:0] incremented = {1'b0, voice.position} + 17'd1;
    // The loop start and end are fixed for a voice. Their order is found in
    // CONFIG on the comparator that later tests each step against the end.
    wire [16:0] end_probe = state == CONFIG ? {1'b0, lsa} : incremented;
    wire reached_end = end_probe >= end_sample;
    always_ff @(posedge clk) if (state == CONFIG) begin
        loop_at_end <= end_probe == end_sample;
        loop_past_end <= reached_end && end_probe != end_sample;
    end
    wire stop_voice = reached_end && (loop_past_end ? incremented >= {1'b0, lsa} :
                                                     !control[9] || end_sample == 0);
    // PREPARE, DECODE and STEP each select a sample before LOOKUP.
    // Compute its address on that edge. Keep it through every FETCH
    // stall, including a write snoop or a delayed wave RAM response.
    // Only STEP returns to a loop start that lies exactly at the end.
    wire take_loop = reached_end && !loop_past_end && (state == STEP || !loop_at_end);
    wire [15:0] probe_position = state == PREPARE ? voice.position :
                                 take_loop ? lsa : incremented[15:0];
    wire [20:0] base = {control[4:0], sa_low};
    wire [20:0] byte_offset = adpcm ? {6'b0, probe_position[15:1]} :
                               control[7] ? {5'b0, probe_position} : {4'b0, probe_position, 1'b0};
    logic [20:0] read_byte;
    logic sample_lsb, sample_loop;
    always_ff @(posedge clk) begin
        if (state == PREPARE || state == STEP || state == DECODE) begin
            read_byte <= base + byte_offset;
            sample_lsb <= probe_position[0];
            sample_loop <= probe_position == lsa;
        end
    end
    function automatic logic [5:0] wave_index(input logic [20:2] word_address);
        return word_address[7:2] ^ word_address[13:8] ^ {word_address[18:14], word_address[19]} ^
               {2'b0, word_address[20], 3'b0};
    endfunction
    wire [5:0] cache_index = WAVE_SERVICE ? slot : wave_index(read_byte[20:2]);
    wire [5:0] write_index = wave_index(wave_write_word);
    wire wave_cached_hit = WAVE_SERVICE ? wave_cached[0] : wave_cached[cache_index];
    wire cache_hit = wave_cached_hit && cache_q[50:32] == read_byte[20:2] &&
                     !(wave_write_done && (WAVE_SERVICE || write_index == cache_index));
    assign voice_probe = !reset && (state == LOOKUP || state == FETCH);
    assign voice_slot = slot;
    assign voice_wanted = wanted;
    assign voice_playing = playing;
    assign voice_save = !reset && state == SAVE;
    assign voice_pos = voice.position;
    assign voice_held = voice.aeg_held_key;
    assign voice_cache_write = wave_valid && wave_ready;
    assign wave_word = read_byte[20:2];
    assign wave_valid = !reset && state == FETCH && !cache_hit;
    assign cfg_read = state == CONFIG && config_count < 11;
    assign cfg_word = {slot, 1'b0, config_count};

    // Select the restored decoder state before decoding the first nibble of
    // a normal ADPCM loop. A look-ahead read must never consume that state.
    wire restore_loop = adpcm && !streaming && sample_loop && voice.loop_seen;
    wire signed [15:0] previous = restore_loop ? voice.loop_previous :
                                    peek_next ? first_sample : voice.previous;
    wire [14:0] quant = restore_loop ? voice.loop_quant : peek_next ? first_quant : voice.quant;
    wire [7:0] encoded_byte = latched_lane[1] ? latched_half[15:8] : latched_half[7:0];
    wire [3:0] nibble = latched_lane[0] ? encoded_byte[7:4] : encoded_byte[3:0];
    wire [3:0] adpcm_scale = {nibble[2:0], 1'b1};
    logic [9:0] quant_scale;
    always_comb case (nibble[2:0])
        4: quant_scale = 307;
        5: quant_scale = 409;
        6: quant_scale = 512;
        7: quant_scale = 614;
        default: quant_scale = 230;
    endcase
    (* multstyle = "dsp" *) wire [18:0] scaled_delta = quant * adpcm_scale;
    (* multstyle = "dsp" *) wire [24:0] scaled_quant = quant * quant_scale;
    wire unused = &{1'b0, master_sample[14:9], master_sample[7:4], control[15:11], control[6:5],
                     pitch[15], pitch[10], pan[15:12], pan[7:5], level[7], level[5:0],
                     scaled_delta[2:0], scaled_quant[7:0]};
    wire signed [16:0] delta = scaled_delta[18] ? 17'sd32767 : $signed({2'b0, scaled_delta[17:3]});
    wire signed [16:0] predictor = 17'(previous) + (delta ^ {17{nibble[3]}}) + 17'(nibble[3]);
    wire [16:0] wide_quant = scaled_quant[24:8];
    // Limit to 127 and 24576. Either limit is also its own result.
    wire [14:0] next_quant = wide_quant[16:7] == 0 ? 15'd127 :
                             wide_quant[16:15] != 0 || (&wide_quant[14:13]) ? 15'd24576 : wide_quant[14:0];

    // A value fits when every bit above the result repeats its sign.
    function automatic logic signed [15:0] clamp16(input logic signed [24:0] value);
        return value[24:15] == {10{value[24]}} ? value[15:0] : {value[24], {15{!value[24]}}};
    endfunction
    wire signed [15:0] decoded = adpcm ? clamp16(25'(predictor)) : control[7] ?
                               $signed({encoded_byte, 8'b0}) : $signed(latched_half);

    // Positive Q15 coefficients. Attenuation increases by one half-octave
    // every eight steps. Keep the four-bit mantissa lookup separate from
    // the integer shift to avoid a wide replicated combinational ROM.
    function automatic logic signed [16:0] gain_q15(input logic [9:0] attenuation);
        logic [15:0] mantissa;
        case (attenuation[3:0])
            4'd0: mantissa = 32768;  4'd1: mantissa = 31378;
            4'd2: mantissa = 30048;  4'd3: mantissa = 28774;
            4'd4: mantissa = 27554;  4'd5: mantissa = 26386;
            4'd6: mantissa = 25267;  4'd7: mantissa = 24196;
            4'd8: mantissa = 23170;  4'd9: mantissa = 22188;
            4'd10: mantissa = 21247; 4'd11: mantissa = 20346;
            4'd12: mantissa = 19483; 4'd13: mantissa = 18657;
            4'd14: mantissa = 17866; default: mantissa = 17109;
        endcase
        return attenuation >= 255 ? 17'sd0 : $signed({1'b0, mantissa >> attenuation[7:4]});
    endfunction

    function automatic logic [25:0] decay_step(input logic [5:0] rate);
        case (rate)
            6'd0: return 26'd0;
            6'd1: return 26'd0;
            6'd2: return 26'd13;
            6'd3: return 26'd15;
            6'd4: return 26'd17;
            6'd5: return 26'd21;
            6'd6: return 26'd26;
            6'd7: return 26'd30;
            6'd8: return 26'd34;
            6'd9: return 26'd43;
            6'd10: return 26'd51;
            6'd11: return 26'd60;
            6'd12: return 26'd69;
            6'd13: return 26'd86;
            6'd14: return 26'd103;
            6'd15: return 26'd120;
            6'd16: return 26'd137;
            6'd17: return 26'd171;
            6'd18: return 26'd206;
            6'd19: return 26'd242;
            6'd20: return 26'd277;
            6'd21: return 26'd346;
            6'd22: return 26'd411;
            6'd23: return 26'd476;
            6'd24: return 26'd543;
            6'd25: return 26'd692;
            6'd26: return 26'd845;
            6'd27: return 26'd951;
            6'd28: return 26'd1087;
            6'd29: return 26'd1383;
            6'd30: return 26'd1654;
            6'd31: return 26'd1926;
            6'd32: return 26'd2205;
            6'd33: return 26'd2767;
            6'd34: return 26'd3308;
            6'd35: return 26'd3902;
            6'd36: return 26'd4476;
            6'd37: return 26'd5636;
            6'd38: return 26'd6616;
            6'd39: return 26'd7609;
            6'd40: return 26'd8951;
            6'd41: return 26'd10870;
            6'd42: return 26'd13834;
            6'd43: return 26'd15528;
            6'd44: return 26'd17903;
            6'd45: return 26'd22379;
            6'd46: return 26'd26697;
            6'd47: return 26'd31056;
            6'd48: return 26'd35389;
            6'd49: return 26'd44757;
            6'd50: return 26'd54348;
            6'd51: return 26'd60870;
            6'd52: return 26'd69170;
            6'd53: return 26'd84541;
            6'd54: return 26'd108696;
            6'd55: return 26'd126812;
            6'd56: return 26'd138340;
            6'd57: return 26'd179029;
            6'd58: return 26'd214330;
            6'd59: return 26'd249466;
            6'd60: return 26'd281804;
            6'd61: return 26'd353894;
            6'd62: return 26'd422706;
            6'd63: return 26'd490885;
            default: return 0;
        endcase
    endfunction

    logic [14:0] aeg_rates, aeg_config;
    logic [2:0] gain_phase;
    logic [31:0] voice_table_word;
    function automatic logic [5:0] aeg_effective(input logic [4:0] envelope);
        logic signed [5:0] bias;
        logic [5:0] adjusted;
        bias = $signed({2'b0, aeg_config[13:10]}) + 6'($signed(pitch[14:11]));
        adjusted = {1'b0, envelope} + (aeg_config[13:10] != 4'd15 && bias > 0 ? 6'(bias) : 6'd0);
        return adjusted[5] ? 6'd63 : {adjusted[4:0], aeg_config[13:10] != 4'd15 && pitch[9]};
    endfunction

    // The decay rate is read once, after the attack has started and before
    // GAIN tests for an attack. One adjustment serves both.
    wire [4:0] envelope_rate = gain_phase != 3 ? aeg_rates[4:0] :
                               voice.aeg_state == 1 ? aeg_rates[9:5] :
                               voice.aeg_state == 2 ? aeg_rates[14:10] : aeg_config[4:0];
    wire [5:0] effective_rate = aeg_effective(envelope_rate);
    wire attack_done, attack_busy;
    wire [25:0] attack_div;
    logic needs_attack_q;
    wire prepare_needs_attack = voice.aeg_state == 0 && effective_rate > 1 && frame_keys[0];
    fes_aica_attack_divide attack_unit (
        .clk, .reset,
        .start(state == PREPARE && prepare_needs_attack && !control[10]),
        .aeg(voice.aeg), .rate(effective_rate),
        .load_denominator(state == CONFIG && config_count == 9),
        .load_factor(state == CONFIG && config_count == 10),
        .table_word(voice_table_word),
        .busy(attack_busy), .done(attack_done), .quotient(attack_div)
    );
    // The attack subtracts quotient + 1. Its one's complement therefore
    // feeds the same adder as the nonnegative decay and release steps. The
    // decay step is the last word read for a voice, so the table holds it.
    wire [26:0] delta_aeg = voice.aeg_state == 0 ? ~{1'b0, attack_div} :
                                                 {1'b0, voice_table_word[25:0]};
    wire [26:0] updated_aeg = {1'b0, voice.aeg} + delta_aeg;
    wire aeg_silent = updated_aeg[26] || (&updated_aeg[25:16]);
    wire decay2_key_end = state == GAIN && voice.aeg_state == 2 && aeg_silent;
    wire release_ends = state == GAIN && voice.aeg_state == 3 && aeg_silent;
    wire signed [16:0] gain_left = $signed({1'b0,gain_left_value});
    wire signed [16:0] gain_right = $signed({1'b0,gain_right_value});
    // The two products truncate before addition, including negative values.
    wire signed [16:0] interpolated = 17'(frac0 >>> 10) + 17'(frac1 >>> 10);
    (* multstyle = "dsp" *) wire signed [33:0] left_product = interpolated * gain_left;
    (* multstyle = "dsp" *) wire signed [33:0] right_product = interpolated * gain_right;
    logic [7:0] dsp_route;
    // The left, right and DSP sends read their gains on successive clocks,
    // and the master gain while idle, so they share one attenuation sum. The
    // DSP send is independent of direct pan and level.
    wire master_read = state == IDLE;
    wire dsp_read = gain_phase == 2;
    wire pan_side = pan[4] == (gain_phase == 1);
    wire [3:0] send_level = master_read ? master[3:0] : dsp_read ? dsp_route[7:4] : pan[11:8];
    wire [3:0] pan_level = master_read || dsp_read || !pan_side ? 4'd0 : pan[3:0];
    wire [8:0] envelope_att = master_read || level[6] ? 9'd0 : {1'b0,level[15:8]} + {1'b0,voice.aeg[25:18]};
    wire [9:0] attenuation = {1'b0,envelope_att} + {2'b0, {1'b0,~send_level} + {1'b0,pan_level}, 3'b0};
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
    // One initialized read-only table for direct L/R, wet send, master
    // gain, decay, and the two attack-divider constants. Read each value
    // in otherwise unused setup cycles; the mixer states do not change.
    (* ramstyle = "M20K" *) logic [31:0] voice_lookup_rom [512];
    initial begin
        for (int i = 0; i < 256; i++)
            voice_lookup_rom[i] = 32'($unsigned(gain_q15(10'(i))));
        for (int i = 0; i < 64; i++) begin
            voice_lookup_rom[256 + i] = 32'(decay_step(6'(i)));
            voice_lookup_rom[320 + i] = attack_den(6'(i));
            voice_lookup_rom[384 + i] = 32'(reciprocal(6'(i)));
            voice_lookup_rom[448 + i] = 0;
        end
    end
    wire [7:0] gain_address = send_level == 0 || (&pan_level) || attenuation[9:8] != 0 ? 8'hff : attenuation[7:0];
    logic [8:0] voice_table_address;
    logic [15:0] gain_left_value, gain_right_value, gain_dsp_value, master_gain_value;
    logic master_lookup_pending;
    wire start_master_lookup = state == IDLE && sample_tick;
    wire attack_table_read = state == CONFIG && (config_count == 8 || config_count == 9);
    always_comb begin
        voice_table_address = {1'b0, gain_address};
        // A noise voice in slot 63 can still be counting in IDLE.
        if (gain_phase == 3 && !master_read)
            voice_table_address = {3'b100,effective_rate};
        if (attack_table_read)
            voice_table_address = {config_count == 8 ? 3'b101 : 3'b110,effective_rate};
    end
    always_ff @(posedge clk) begin
        if (start_master_lookup || attack_table_read || state == PREPARE ||
            (gain_phase >= 1 && gain_phase <= 3))
            voice_table_word <= voice_lookup_rom[voice_table_address];
        master_lookup_pending <= !reset && start_master_lookup;
        if (master_lookup_pending) master_gain_value <= voice_table_word[15:0];
        if (reset) gain_phase <= 0;
        else if (state == PREPARE) gain_phase <= 1;
        else if (gain_phase == 4) gain_phase <= 0;
        else if (gain_phase != 0) gain_phase <= gain_phase + 1'b1;
        case (gain_phase)
            1: gain_left_value <= voice_table_word[15:0];
            2: gain_right_value <= voice_table_word[15:0];
            3: gain_dsp_value <= voice_table_word[15:0];
            default: ;
        endcase
    end
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        state == GAIN |-> gain_phase == 0 && !attack_table_read && !master_lookup_pending);
`endif
    wire signed [16:0] dsp_gain = $signed({1'b0,gain_dsp_value});
    (* multstyle = "dsp" *) wire signed [33:0] dsp_product = interpolated * dsp_gain;
    wire signed [19:0] dsp_send = 20'(dsp_product >>> 11);
    `ifndef SYNTHESIS
    assert property (@(posedge clk) disable iff (reset)
        cd_valid |-> state == PICK || state == CONFIG);
    `endif
    assign begin_frame = !reset && state == IDLE && sample_tick;
    assign prefetch = !reset && state == INTERPOLATE;
    assign accumulate = !reset && state == GAIN && (!needs_attack_q || (attack_done && !attack_busy));
    assign finish_frame = !reset && state == OUTPUT_PCM;
    assign send_lane=dsp_route[3:0];
    assign send=dsp_send;
    assign pre_master_l=left_total;
    assign pre_master_r=right_total;
    assign frame_master=master_sample;
    wire signed [16:0] master_gain = $signed({1'b0,master_gain_value});
    wire signed [23:0] mono = 24'(left_total) + 24'(right_total);
    wire signed [22:0] left_out = master_sample[15] ? 23'(mono >>> 1) : left_total;
    wire signed [22:0] right_out = master_sample[15] ? 23'(mono >>> 1) : right_total;
    (* multstyle = "dsp" *) wire signed [39:0] left_master = left_out * master_gain;
    (* multstyle = "dsp" *) wire signed [39:0] right_master = right_out * master_gain;

    wire [3:0] octave = pitch[14:11];
    // Right shift by the four-bit complement of the biased octave.
    wire [17:0] rate = {1'b1, pitch[9:0], 7'b0} >> (4'd7 - octave);
    wire [18:0] next_phase = {1'b0, rate} + {9'b0, voice.phase};
    wire terminating = (state == STEP && steps != 0 && stop_voice) || release_ends;
    assign key_read = key_bits[key_slot];
    assign monitor_status = {loop_event[monitor_slot], playing[monitor_slot] ? 15'h4000 : 15'h7fff};
    assign monitor_position = playing[monitor_slot] ? monitored_position : 16'd0;
    // Per-slot write enables share the current voice decode. A key write
    // owns the selected bit, even on a simultaneous envelope release.
    wire loop_hit = state == STEP && steps != 0 &&
                    (terminating || (reached_end && !loop_past_end));
    wire [63:0] slot_mask = 64'd1 << slot;
    wire [7:0] read_row = {7'b0, monitor_status_read} << monitor_slot[5:3];
    wire [7:0] read_col = 8'd1 << monitor_slot[2:0];
    // A key write is selected by row and column in each voice's own logic.
    wire [7:0] key_row = {7'b0, key_write} << key_slot[5:3];
    wire [7:0] key_col = 8'd1 << key_slot[2:0];
    wire execute = key_write && key_execute;
    wire key_end = terminating || decay2_key_end;
    for (genvar n = 0; n < 64; n++) begin : voice_flags
        wire clear_loop = read_row[n/8] && read_col[n%8];
        wire clear_key = key_end && slot_mask[n];
        wire wr_key = key_row[n/8] && key_col[n%8];
        always_ff @(posedge clk) begin
            if (reset) begin
                key_bits[n] <= 0;
                wanted[n] <= 0;
                loop_event[n] <= 0;
                playing[n] <= 0;
            end else begin
                key_bits[n] <= wr_key ? key_on : (key_bits[n] && !clear_key);
                // Execute snapshots the prior bank and the current write.
                // Only a decay2 release cancels the just-executed key.
                wanted[n] <= execute ? (wr_key ? key_on :
                               (key_bits[n] && !(decay2_key_end && slot_mask[n]))) :
                               (wanted[n] && !clear_key);
                loop_event[n] <= (loop_hit && slot_mask[n]) || (!clear_loop && loop_event[n]);
                if (state == SAVE && slot_mask[n]) playing[n] <= voice_running;
            end
        end
    end

    // Each PICK that skips a voice and each SAVE advance the scan by one
    // slot. The service validity vector rotates with it and returns to
    // slot zero after 64 steps. Non-service lookups are address hashed.
    wire advance_slot = (state == PICK && !(frame_keys[0] || playing[slot])) || state == SAVE;
    always_ff @(posedge clk) begin
        if (state == LOOKUP) cache_q <= wave_cache[cache_index];
        if (!reset && wave_valid && wave_ready)
            wave_cache[cache_index] <= {wave_word, wave_data};
        if (WAVE_SERVICE) begin
            if (reset || wave_write_done) wave_cached <= 0;
            else if (wave_valid && wave_ready) wave_cached[0] <= 1'b1;
            else if (advance_slot) wave_cached <= {wave_cached[0], wave_cached[63:1]};
        end else begin
            if (reset) wave_cached <= 0;
            else begin
                if (wave_valid && wave_ready) wave_cached[cache_index] <= 1;
                if (wave_write_done) wave_cached[write_index] <= 0;
            end
        end
    end

    always_ff @(posedge clk) begin
        if (state == PICK) saved_voice <= saved[slot];
        if (state == SAVE) begin
            saved[slot] <= voice;
            positions[slot] <= voice.position;
        end
        // The narrow monitor mirror avoids adding a second read port to
        // the wider, single-reader voice-context RAM.
        positions_q <= positions[monitor_slot];
        pos_fwd <= state == SAVE && monitor_slot == slot;
        pos_fwd_data <= voice.position;
    end

    always_ff @(posedge clk) begin
        pcm_valid <= 1'b0;
        if (reset) begin
            state <= IDLE;
            pcm_left <= 0;
            pcm_right <= 0;
            overrun <= 0;
            slot <= 0;
        end else begin
            if (sample_tick && state != IDLE) overrun <= 1'b1;
            // Both external routes finish before the first slot can add.
            if (cd_valid) begin
                left_total <= 23'(cd_left);
                right_total <= 23'(cd_right);
            end
            case (state)
                IDLE: if (sample_tick) begin
                    slot <= 0;
                    frame_keys <= wanted;
                    master_sample <= master;
                    left_total <= 0;
                    right_total <= 0;
                    state <= PICK;
                end
                PICK: if (frame_keys[0] || playing[slot]) begin
                    config_count <= 0;
                    state <= CONFIG;
                end else begin
                    frame_keys <= {1'b0, frame_keys[63:1]};
                    slot <= slot + 6'd1;
                    state <= (&slot) ? OUTPUT_PCM : PICK;
                end
                CONFIG: begin
                    config_count <= config_count + 4'd1;
                    case (config_count)
                        1: control <= cfg_data;
                        2: sa_low <= cfg_data;
                        3: lsa <= cfg_data;
                        4: end_sample <= streaming ? {{1'b0, cfg_data[15:2]} + 15'(|cfg_data[1:0]), 2'b0} :
                                                     {1'b0, cfg_data};
                        5: aeg_rates <= {cfg_data[15:6], cfg_data[4:0]};
                        6: aeg_config <= cfg_data[14:0];
                        7: pitch <= cfg_data;
                        9: dsp_route <= cfg_data[7:0];
                        10: pan <= cfg_data;
                        11: begin
                            level <= cfg_data;
                            voice <= playing[slot] && !(frame_keys[0] && !saved_voice.aeg_held_key) ? saved_voice :
                                '{position:0, phase:0, previous:0, loop_previous:0, quant:127, loop_quant:127, loop_seen:0, aeg:26'd41943040, aeg_state:0, aeg_held_key:0};
                            state <= PREPARE;
                        end
                        default: ;
                    endcase
                end
                PREPARE: begin
                    // Noise is a separate AICA source, not a wave-RAM format.
                    // Do not play unrelated wave RAM for a noise slot.
                    voice_running <= !control[10];
                    needs_attack_q <= prepare_needs_attack;
                    voice.aeg_held_key <= frame_keys[0];
                    if (!frame_keys[0]) voice.aeg_state <= 3;
                    new_phase <= next_phase[9:0];
                    steps <= next_phase[18:10];
                    peek_next <= 0;
                    advancing <= 0;
                    state <= control[10] ? SAVE : LOOKUP;
                end
                LOOKUP: state <= FETCH;
                FETCH: if (cache_hit || wave_ready) begin
                    latched_half <= cache_hit ? cache_q[16*read_byte[1] +: 16] : wave_data[16*read_byte[1] +: 16];
                    latched_lane <= {read_byte[0], sample_lsb};
                    state <= DECODE;
                end
                DECODE: if (peek_next) begin
                    second_sample <= decoded;
                    state <= INTERPOLATE;
                end else begin
                    first_sample <= decoded;
                    first_quant <= next_quant;
                    if (adpcm && sample_loop && !voice.loop_seen) begin
                        voice.loop_previous <= voice.previous;
                        voice.loop_quant <= voice.quant;
                        voice.loop_seen <= 1;
                    end
                    if (advancing) state <= STEP;
                    else begin
                        peek_next <= 1;
                        state <= LOOKUP;
                    end
                end
                INTERPOLATE: begin
                    frac0 <= first_sample * $signed(12'd1024 - {2'b0, voice.phase});
                    frac1 <= second_sample * $signed({2'b0, voice.phase});
                    state <= GAIN;
                end
                GAIN: if (!needs_attack_q || (attack_done && !attack_busy)) begin
                    left_total <= left_total + 23'(left_product >>> 15);
                    right_total <= right_total + 23'(right_product >>> 15);
                    // Same old-state sample enters the mix before the update.
                    case (voice.aeg_state)
                        0: if (needs_attack_q) begin
                            if (updated_aeg[26] || updated_aeg[25:16] == 0) begin
                                voice.aeg <= 0;
                                if (!aeg_config[14]) voice.aeg_state <= 1;
                            end else voice.aeg <= 26'(updated_aeg);
                        end
                        1: begin
                            if (updated_aeg[26] || updated_aeg[25:21] >= aeg_config[9:5])
                                voice.aeg_state <= 2;
                            voice.aeg <= 26'(updated_aeg);
                        end
                        2: begin
                            if (decay2_key_end) begin
                                voice.aeg <= {10'h3ff,16'b0};
                                voice.aeg_state <= 3;
                            end else voice.aeg <= 26'(updated_aeg);
                        end
                        3: begin
                            if (release_ends) begin
                                voice.aeg <= {10'h3ff,16'b0};
                                voice_running <= 0;
                            end else voice.aeg <= 26'(updated_aeg);
                        end
                        default: ;
                    endcase
                    state <= release_ends ? SAVE : STEP;
                end
                STEP: if (steps == 0 || stop_voice) begin
                    if (steps != 0) voice_running <= 0;
                    voice.phase <= new_phase;
                    state <= SAVE;
                end else begin
                    if (aeg_config[14] && voice.aeg_state == 0 && incremented >= {1'b0, lsa})
                        voice.aeg_state <= 1;
                    // For PCM the intermediate positions need no fetch.
                    // ADPCM must consume every packed nibble traversed.
                    voice.position <= probe_position;
                    if (adpcm) begin
                        voice.previous <= first_sample;
                        voice.quant <= first_quant;
                    end
                    steps <= steps - 9'd1;
                    if (steps > 1 && adpcm) begin
                        peek_next <= 0;
                        advancing <= 1;
                        state <= LOOKUP;
                    end
                end
                SAVE: begin
                    frame_keys <= {1'b0, frame_keys[63:1]};
                    slot <= slot + 6'd1;
                    state <= (&slot) ? OUTPUT_PCM : PICK;
                end
                OUTPUT_PCM: begin
                    pcm_left <= clamp16(master_sample[8] ? 25'(left_master >>> 17) : 25'(left_master >>> 15));
                    pcm_right <= clamp16(master_sample[8] ? 25'(right_master >>> 17) : 25'(right_master >>> 15));
                    pcm_valid <= 1'b1;
                    state <= IDLE;
                end
                default: state <= IDLE;
            endcase
        end
    end
endmodule
