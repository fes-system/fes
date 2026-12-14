// Time-multiplexed AICA dry voice engine. All ports use the Holly bus clock.
// A second read port on the AICA register file supplies the current voice's
// controls. Wave requests keep their address until the shared port replies.
module fes_aica_mixer (
    input  logic clk, reset, sample_tick,
    input  logic cd_valid,
    input  logic signed [16:0] cd_left, cd_right,
    output logic begin_frame,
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
    // Headroom for 64 voices plus two full-scale external inputs.
    logic signed [22:0] left_total, right_total;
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
    `ifndef SYNTHESIS
    assert property (@(posedge clk) disable iff (reset)
        cd_valid |-> state == PICK || state == CONFIG);
    `endif
    assign begin_frame = !reset && state == IDLE && sample_tick;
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

    function automatic logic signed [15:0] clamp16(input logic signed [39:0] value);
        if (value > 40'sd32767) return 16'sh7fff;
        if (value < -40'sd32768) return 16'sh8000;
        return 16'(value);
    endfunction
    wire signed [15:0] decoded = adpcm ? clamp16(40'(predictor)) : control[7] ?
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

    wire [9:0] attenuation = (level[6] ? 10'd0 : {2'b0, level[15:8]}) +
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
    wire signed [16:0] master_gain = master_sample[3:0] == 0 ? 0 :
                                      gain_q15({3'b0, (4'd15 - master_sample[3:0]), 3'b0});
    wire signed [23:0] mono = 24'(left_total) + 24'(right_total);
    wire signed [22:0] left_out = master_sample[15] ? 23'(mono >>> 1) : left_total;
    wire signed [22:0] right_out = master_sample[15] ? 23'(mono >>> 1) : right_total;
    (* multstyle = "dsp" *) wire signed [39:0] left_master = left_out * master_gain;
    (* multstyle = "dsp" *) wire signed [39:0] right_master = right_out * master_gain;

    wire [3:0] octave = pitch[14:11];
    wire [17:0] fns = {7'b0, 1'b1, pitch[9:0]};
    wire [17:0] rate = octave[3] ? fns >> (5'd16 - {1'b0, octave}) : fns << octave[2:0];
    wire [18:0] next_phase = {1'b0, rate} + {9'b0, voice.phase};
    wire terminating = state == STEP && steps != 0 && stop_voice;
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
            if (terminating) begin
                key_bits[slot] <= 0;
                wanted[slot] <= 0;
            end
            if (key_write) key_bits[key_slot] <= key_on;
            if (key_write && key_execute) wanted <= updated_keys;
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
                PICK: if (frame_keys[slot]) begin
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
                        7: pitch <= cfg_data;
                        10: pan <= cfg_data;
                        11: begin
                            level <= cfg_data;
                            voice <= playing[slot] ? saved_voice :
                                '{position:0, phase:0, previous:0, loop_previous:0, quant:127, loop_quant:127, loop_seen:0};
                            state <= PREPARE;
                        end
                        default: ;
                    endcase
                end
                PREPARE: begin
                    // Noise is a separate AICA source, not a wave-RAM format.
                    // Do not play unrelated wave RAM for a noise slot.
                    voice_running <= !control[10];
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
                GAIN: begin
                    left_total <= left_total + 23'(left_product >>> 15);
                    right_total <= right_total + 23'(right_product >>> 15);
                    state <= STEP;
                end
                STEP: if (steps == 0 || stop_voice) begin
                    if (steps != 0) voice_running <= 0;
                    voice.phase <= new_phase;
                    state <= SAVE;
                end else begin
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
