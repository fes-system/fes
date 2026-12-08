// Time-multiplexed AICA dry voice engine. All ports use the Holly bus clock.
// A second read port on the AICA register file supplies the current voice's
// controls. Wave requests keep their address until the shared port replies.
module wet_voice_mixer (
    input  logic clk, reset, sample_tick,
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
    output logic signed [21:0] pre_master_l,pre_master_r,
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
    (* ramstyle = "MLAB, no_rw_check" *) logic [15:0] positions [64];
    voice_t voice, saved_voice;
    logic [63:0] key_bits, wanted, frame_keys, playing;
    logic [63:0] loop_event;
    logic [15:0] monitored_position;
    logic [5:0] slot;
    logic [3:0] config_count;
    logic [15:0] master_sample, control, sa_low, lsa, lea, pitch, pan, level;
    logic peek_next, advancing, voice_running;
    logic [8:0] steps;
    logic [9:0] new_phase;
    logic signed [15:0] first_sample, second_sample;
    logic [14:0] first_quant;
    logic signed [21:0] left_total, right_total;
    (* multstyle = "dsp" *) logic signed [27:0] frac0, frac1;
    // Sample working set is separate from the ARM/DMA line cache. A flat
    // low-bit index made streams with aligned bases evict one another.
    // Fold all address bits, and snoop accepted wave writes on the bus.
    (* ramstyle = "M20K, no_rw_check" *) logic [50:0] wave_cache [64];
    logic [63:0] wave_cached;
    logic [50:0] cache_q;
    logic [31:0] latched_data;
    logic [2:0] latched_lane;

    // Memory byte lanes and nibble select use the same wrap as the 2 MiB
    // wave aperture. PCMS=3 uses a four-sample-aligned streaming loop end.
    wire adpcm = control[8];
    wire streaming = control[8:7] == 2'b11;
    wire [16:0] end_sample = streaming ? (({1'b0, lea} + 17'd3) & 17'h1fffc) : {1'b0, lea};
    wire [16:0] incremented = {1'b0, voice.position} + 17'd1;
    wire [15:0] next_position = (incremented >= end_sample && end_sample > {1'b0, lsa}) ?
                                  lsa : incremented[15:0];
    wire reached_end = incremented >= end_sample;
    wire stop_voice = reached_end && ({1'b0, lsa} > end_sample ?
                                      incremented >= {1'b0, lsa} : !control[9] || end_sample == 0);
    wire [15:0] fetch_position = peek_next ? next_position : voice.position;
    wire [20:0] base = {control[4:0], sa_low};
    wire [20:0] byte_offset = adpcm ? {6'b0, fetch_position[15:1]} :
                               control[7] ? {5'b0, fetch_position} : {4'b0, fetch_position, 1'b0};
    wire [20:0] read_byte = base + byte_offset;
    function automatic logic [5:0] wave_index(input logic [20:2] word_address);
        return word_address[7:2] ^ word_address[13:8] ^ {word_address[18:14], word_address[19]} ^
               {2'b0, word_address[20], 3'b0};
    endfunction
    wire [5:0] cache_index = wave_index(read_byte[20:2]);
    wire [5:0] write_index = wave_index(wave_write_word);
    wire cache_hit = wave_cached[cache_index] && cache_q[50:32] == read_byte[20:2] &&
                     !(wave_write_done && write_index == cache_index);
    assign wave_word = read_byte[20:2];
    assign wave_valid = !reset && state == FETCH && !cache_hit;
    assign cfg_read = state == CONFIG && config_count < 11;
    assign cfg_word = {slot, 1'b0, config_count};

    wire sample_loop = fetch_position == lsa;
    // Select the restored decoder state before decoding the first nibble of
    // a normal ADPCM loop. A look-ahead read must never consume that state.
    wire restore_loop = adpcm && !streaming && sample_loop && voice.loop_seen;
    wire signed [15:0] previous = restore_loop ? voice.loop_previous :
                                    peek_next ? first_sample : voice.previous;
    wire [14:0] quant = restore_loop ? voice.loop_quant : peek_next ? first_quant : voice.quant;
    wire [7:0] encoded_byte = latched_data[8*latched_lane[2:1] +: 8];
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
    wire signed [16:0] predictor = 17'(previous) + (nibble[3] ? -delta : delta);
    wire [16:0] wide_quant = scaled_quant[24:8];
    wire [14:0] next_quant = wide_quant < 127 ? 15'd127 : wide_quant > 24576 ? 15'd24576 : wide_quant[14:0];

    function automatic logic signed [15:0] clamp16(input logic signed [38:0] value);
        if (value > 39'sd32767) return 16'sh7fff;
        if (value < -39'sd32768) return 16'sh8000;
        return 16'(value);
    endfunction
    wire signed [15:0] decoded = adpcm ? clamp16(39'(predictor)) : control[7] ?
                               $signed({encoded_byte, 8'b0}) : $signed(latched_data[16*latched_lane[2] +: 16]);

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
    function automatic logic [5:0] aeg_effective(input logic [4:0] rate);
        logic signed [6:0] bias;
        logic [6:0] adjusted;
        bias = $signed({3'b0, aeg_config[13:10]}) +
               $signed({3'b0, (pitch[14:11] ^ 4'd8)}) - 7'sd8;
        adjusted = {1'b0, rate, 1'b0};
        if (aeg_config[13:10] != 4'd15)
            adjusted = adjusted + {6'b0,pitch[9]} + (bias > 0 ? (7'(bias) << 1) : 7'd0);
        return adjusted >= 63 ? 6'd63 : adjusted[5:0];
    endfunction

    wire [5:0] effective_attack_rate = aeg_effective(aeg_rates[4:0]);
    wire attack_done, attack_busy;
    wire [25:0] attack_div;
    wire needs_attack = voice.aeg_state == 0 && effective_attack_rate > 1;
    fes_aica_attack_divide attack_unit (
        .clk, .reset,
        .start(state == PREPARE && needs_attack && frame_keys[slot] && !control[10]),
        .aeg(voice.aeg), .rate(effective_attack_rate),
        .busy(attack_busy), .done(attack_done), .quotient(attack_div)
    );
    wire [26:0] attack_drop = {1'b0, attack_div} + 27'd1;
    wire signed [26:0] attack_after = $signed({1'b0,voice.aeg}) - $signed(attack_drop);
    wire [4:0] decay_rate = voice.aeg_state==1 ? aeg_rates[9:5] :
                            voice.aeg_state==2 ? aeg_rates[14:10] : aeg_config[4:0];
    wire [26:0] decay_after = {1'b0,voice.aeg} + {1'b0,decay_step(aeg_effective(decay_rate))};
    wire decay2_key_end = state == GAIN && voice.aeg_state == 2 && decay_after[26:16] >= 1023;
    wire release_ends = state == GAIN && voice.aeg_state == 3 && decay_after[26:16] >= 1023;
    wire [9:0] attenuation =
        (level[6] ? 10'd0 : {2'b0,level[15:8]} + {2'b0,voice.aeg[25:18]}) +
                                   {3'b0, (4'd15 - pan[11:8]), 3'b0};
    wire [9:0] atten_other = attenuation + {3'b0, pan[3:0], 3'b0};
    wire [9:0] atten_left = pan[4] ? attenuation : atten_other;
    wire [9:0] atten_right = pan[4] ? atten_other : attenuation;
    wire signed [16:0] gain_left = (pan[11:8] == 0 || (!pan[4] && (&pan[3:0]))) ? 0 : gain_q15(atten_left);
    wire signed [16:0] gain_right = (pan[11:8] == 0 || (pan[4] && (&pan[3:0]))) ? 0 : gain_q15(atten_right);
    // The two products truncate before addition, including negative values.
    wire signed [16:0] interpolated = 17'(frac0 >>> 10) + 17'(frac1 >>> 10);
    (* multstyle = "dsp" *) wire signed [33:0] left_product = interpolated * gain_left;
    (* multstyle = "dsp" *) wire signed [33:0] right_product = interpolated * gain_right;
    logic [7:0] dsp_route;
    // Native slot send is independent of direct pan/level. The extra four
    // bits belong before the signed shift, not after truncating the dry sample.
    wire [9:0] dsp_att = (level[6] ? 10'd0 :
        {2'b0,level[15:8]} + {2'b0,voice.aeg[25:18]}) +
        {3'b0, (4'd15 - dsp_route[7:4]), 3'b0};
    wire signed [16:0] dsp_gain = dsp_route[7:4] == 0 ? 0 : gain_q15(dsp_att);
    (* multstyle = "dsp" *) wire signed [33:0] dsp_product = interpolated * dsp_gain;
    wire signed [19:0] dsp_send = 20'(dsp_product >>> 11);
    assign begin_frame = !reset && state == IDLE && sample_tick;
    assign prefetch = !reset && state == INTERPOLATE;
    assign accumulate = !reset && state == GAIN && (!needs_attack || (attack_done && !attack_busy));
    assign finish_frame = !reset && state == OUTPUT_PCM;
    assign send_lane=dsp_route[3:0];
    assign send=dsp_send;
    assign pre_master_l=left_total;
    assign pre_master_r=right_total;
    assign frame_master=master_sample;
    wire signed [16:0] master_gain = master_sample[3:0] == 0 ? 0 :
                                      gain_q15({3'b0, (4'd15 - master_sample[3:0]), 3'b0});
    wire signed [22:0] mono = 23'(left_total) + 23'(right_total);
    wire signed [21:0] left_out = master_sample[15] ? 22'(mono >>> 1) : left_total;
    wire signed [21:0] right_out = master_sample[15] ? 22'(mono >>> 1) : right_total;
    (* multstyle = "dsp" *) wire signed [38:0] left_master = left_out * master_gain;
    (* multstyle = "dsp" *) wire signed [38:0] right_master = right_out * master_gain;

    wire [3:0] octave = pitch[14:11];
    wire [17:0] fns = {7'b0, 1'b1, pitch[9:0]};
    wire [17:0] rate = octave[3] ? fns >> (5'd16 - {1'b0, octave}) : fns << octave[2:0];
    wire [18:0] next_phase = {1'b0, rate} + {9'b0, voice.phase};
    wire terminating = (state == STEP && steps != 0 && stop_voice) || release_ends;
    assign key_read = key_bits[key_slot];
    assign monitor_status = {loop_event[monitor_slot], playing[monitor_slot] ? 15'h4000 : 15'h7fff};
    assign monitor_position = playing[monitor_slot] ? monitored_position : 16'd0;
    wire [63:0] updated_keys = key_write ? ((key_bits & ~(64'd1 << key_slot)) |
                                             ({63'b0, key_on} << key_slot)) : key_bits;
    always_ff @(posedge clk) begin
        if (reset) begin
            key_bits <= 0;
            wanted <= 0;
        end else begin
            if (terminating || decay2_key_end) begin
                key_bits[slot] <= 0;
                wanted[slot] <= 0;
            end
            if (key_write) key_bits[key_slot] <= key_on;
            if (key_write && key_execute) begin
                wanted <= updated_keys;
                // The envelope first clears the old key. An accepted write
                // to that slot owns the new key; an unrelated execute must
                // not revive the stale bit from updated_keys.
                if (decay2_key_end && key_slot != slot) wanted[slot] <= 0;
            end
        end
    end

    always_ff @(posedge clk) begin
        if (state == LOOKUP) cache_q <= wave_cache[cache_index];
        if (reset) wave_cached <= 0;
        else begin
            if (wave_valid && wave_ready) begin
                wave_cache[cache_index] <= {wave_word, wave_data};
                wave_cached[cache_index] <= 1;
            end
            if (wave_write_done) wave_cached[write_index] <= 0;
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
        monitored_position <= state == SAVE && monitor_slot == slot ? voice.position : positions[monitor_slot];
        if (reset) loop_event <= 0;
        else begin
            if (monitor_status_read) loop_event[monitor_slot] <= 0;
            if (state == STEP && steps != 0 && (terminating ||
                    (reached_end && {1'b0, lsa} <= end_sample))) loop_event[slot] <= 1;
        end
    end

    always_ff @(posedge clk) begin
        pcm_valid <= 1'b0;
        if (reset) begin
            state <= IDLE;
            pcm_left <= 0;
            pcm_right <= 0;
            overrun <= 0;
            slot <= 0;
            playing <= 0;
        end else begin
            if (sample_tick && state != IDLE) overrun <= 1'b1;
            case (state)
                IDLE: if (sample_tick) begin
                    slot <= 0;
                    frame_keys <= wanted;
                    master_sample <= master;
                    left_total <= 0;
                    right_total <= 0;
                    state <= PICK;
                end
                PICK: if (frame_keys[slot] || playing[slot]) begin
                    config_count <= 0;
                    state <= CONFIG;
                end else begin
                    playing[slot] <= 0;
                    slot <= slot + 6'd1;
                    state <= (&slot) ? OUTPUT_PCM : PICK;
                end
                CONFIG: begin
                    config_count <= config_count + 4'd1;
                    case (config_count)
                        1: control <= cfg_data;
                        2: sa_low <= cfg_data;
                        3: lsa <= cfg_data;
                        4: lea <= cfg_data;
                        5: aeg_rates <= {cfg_data[15:6], cfg_data[4:0]};
                        6: aeg_config <= cfg_data[14:0];
                        7: pitch <= cfg_data;
                        9: dsp_route <= cfg_data[7:0];
                        10: pan <= cfg_data;
                        11: begin
                            level <= cfg_data;
                            voice <= playing[slot] && !(frame_keys[slot] && !saved_voice.aeg_held_key) ? saved_voice :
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
                    voice.aeg_held_key <= frame_keys[slot];
                    if (!frame_keys[slot]) voice.aeg_state <= 3;
                    new_phase <= next_phase[9:0];
                    steps <= next_phase[18:10];
                    peek_next <= 0;
                    advancing <= 0;
                    state <= control[10] ? SAVE : LOOKUP;
                end
                LOOKUP: state <= FETCH;
                FETCH: if (cache_hit || wave_ready) begin
                    latched_data <= cache_hit ? cache_q[31:0] : wave_data;
                    latched_lane <= {read_byte[1:0], fetch_position[0]};
                    state <= DECODE;
                end
                DECODE: if (peek_next) begin
                    second_sample <= decoded;
                    state <= INTERPOLATE;
                end else begin
                    first_sample <= decoded;
                    first_quant <= next_quant;
                    if (adpcm && voice.position == lsa && !voice.loop_seen) begin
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
                GAIN: if (!needs_attack || (attack_done && !attack_busy)) begin
                    left_total <= left_total + 22'(left_product >>> 15);
                    right_total <= right_total + 22'(right_product >>> 15);
                    // Same old-state sample enters the mix before the update.
                    case (voice.aeg_state)
                        0: if (needs_attack) begin
                            if (attack_after < 27'sd65536) begin
                                voice.aeg <= 0;
                                if (!aeg_config[14]) voice.aeg_state <= 1;
                            end else voice.aeg <= 26'(attack_after);
                        end
                        1: begin
                            if (decay_after[26:16] >= {1'b0,aeg_config[9:5],5'b0})
                                voice.aeg_state <= 2;
                            voice.aeg <= 26'(decay_after);
                        end
                        2: begin
                            if (decay2_key_end) begin
                                voice.aeg <= {10'h3ff,16'b0};
                                voice.aeg_state <= 3;
                            end else voice.aeg <= 26'(decay_after);
                        end
                        3: begin
                            if (release_ends) begin
                                voice.aeg <= {10'h3ff,16'b0};
                                voice_running <= 0;
                            end else voice.aeg <= 26'(decay_after);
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
                    voice.position <= reached_end && {1'b0, lsa} <= end_sample ? lsa : incremented[15:0];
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
                    playing[slot] <= voice_running;
                    slot <= slot + 6'd1;
                    state <= (&slot) ? OUTPUT_PCM : PICK;
                end
                OUTPUT_PCM: begin
                    pcm_left <= clamp16(left_master >>> (master_sample[8] ? 17 : 15));
                    pcm_right <= clamp16(right_master >>> (master_sample[8] ? 17 : 15));
                    pcm_valid <= 1'b1;
                    state <= IDLE;
                end
                default: state <= IDLE;
            endcase
        end
    end
endmodule
