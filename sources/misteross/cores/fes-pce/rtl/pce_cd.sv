// SPDX-License-Identifier: GPL-2.0-or-later
// PC Engine CD interface and logical drive. See CD.md for media framing,
// command coverage and timing assumptions. All interfaces share clk.
module pce_cd #(
    parameter bit SUPER_CD = 1
) (
    input  logic clk, reset, ce, usa,
    input  logic sel, we,
    input  logic [9:0] addr,
    input  logic [7:0] wdata,
    output logic [7:0] rdata,
    output logic irq, bram_enable,

    input  logic toc_we,
    input  logic [6:0] toc_track,
    input  logic [20:0] toc_lba,
    input  logic toc_data,
    output logic [20:0] lba,
    output logic request, audio_sector,
    input  logic [7:0] sector_data,
    input  logic sector_valid,
    output logic sector_ready,
    output logic signed [15:0] audio_l, audio_r
);
    typedef enum logic [3:0] {
        FREE, COMMAND, FIND_TRACK, FORMAT_TIME, FILL, WAIT_FRAME,
        DATA_IN, REPLY, STATUS, MESSAGE
    } phase_t;
    phase_t phase;

    wire wr = sel && we;
    wire rd = sel && !we;
    wire select_drive = wr && addr == 0;
    wire mask_write = wr && addr == 2;
    logic [7:0] mask, reset_reg, host_byte;
    logic [2:0] select_bits;
    logic [6:0] bram_reg;
    logic meter_channel;
    logic [15:0] meter;
    wire cancel = reset || toc_we || reset_reg[1] || (wr && addr == 4 && wdata[1]);

    // The host supplies ordered binary track numbers, starting with a
    // special track 0 write carrying the exclusive end of the last track.
    logic [21:0] tracks [0:127];
    logic [20:0] leadout;
    logic [6:0] last_track;
    always_ff @(posedge clk) begin
        if (reset) begin
            leadout <= 0;
            last_track <= 0;
        end else if (toc_we) begin
            if (toc_track == 0) begin
                leadout <= toc_lba;
                last_track <= 0;
            end else if (toc_track == last_track + 1'b1 && toc_track <= 99 &&
                         toc_lba < leadout) begin
                tracks[toc_track] <= {toc_data, toc_lba};
                last_track <= toc_track;
            end
        end
    end

    // BCD is confined to the command and response bytes.
    function automatic logic [7:0] binary(input logic [7:0] packed_bcd);
        binary = packed_bcd[7:4] * 8'd10 + {4'd0, packed_bcd[3:0]};
    endfunction
    function automatic logic [7:0] bcd(input logic [6:0] value);
        bcd = {4'(value / 7'd10), 4'(value % 7'd10)};
    endfunction
    function automatic logic [7:0] bcd_inc(input logic [7:0] value);
        bcd_inc = value + (value[3:0] == 9 ? 8'd7 : 8'd1);
    endfunction
    function automatic logic valid_bcd(input logic [7:0] value);
        valid_bcd = value[7:4] <= 9 && value[3:0] <= 9;
    endfunction

    logic [3:0] cmd_index;
    logic [7:0] opcode, arg1, arg2, arg3, arg4, arg5;
    logic [1:0] position_mode;
    wire [3:0] last_cmd_index = opcode[7:5] == 0 ? 4'd5 :
                                opcode[7:5] == 5 ? 4'd11 : 4'd9;
    wire [20:0] read_start = {arg1[4:0], arg2, arg3};
    wire [8:0] read_count = {arg4 == 0, arg4};
    logic [8:0] sectors_left;
    logic [18:0] frame_delay;
    logic [7:0] sense_key, sense_code;
    logic failed, ack_held, transfer_done;
    logic [143:0] reply;
    logic [4:0] reply_count;
    logic [7:0] scsi_data;
    wire data_phase = phase == DATA_IN || phase == REPLY;
    wire request_bit = !mask[7] && (phase == COMMAND || data_phase ||
                                   phase == STATUS || phase == MESSAGE);
    wire accept = mask_write && wdata[7] && request_bit;
    wire advance = mask_write && !wdata[7] && ack_held;
    wire burst_read = rd && addr == 8 && request_bit && data_phase;

    // Data reads fill a whole sector before exposing REQ. Once REQ appears
    // the CPU can execute a block transfer without media wait states.
    logic [7:0] buffer [0:2047];
    logic [10:0] offset;
    logic [7:0] buffered;
    logic [7:0] dma, adpcm_data;
    logic dma_ready, adpcm_half, adpcm_end;
    logic signed [15:0] adpcm;
    wire dma_push = ce && phase == DATA_IN && request_bit && |dma[1:0] &&
                    dma_ready && !cancel && !mask_write && !burst_read &&
                    !select_drive && !(wr && addr == 11);
    wire consume = advance || burst_read || dma_push;
    wire [10:0] next_offset = phase == DATA_IN ? offset + {10'd0, consume} : 11'd0;
    always_ff @(posedge clk) begin
        if (phase == FILL && sector_ready && sector_valid)
            buffer[offset] <= sector_data;
        buffered <= buffer[next_offset];
    end

    pce_adpcm decoder (
        .clk, .reset, .ce, .sel(sel && addr[9:4] == 0), .we, .addr(addr[3:0]),
        .wdata, .rdata(adpcm_data), .dma_push, .dma_data(buffered), .dma_ready,
        .half_irq(adpcm_half), .end_irq(adpcm_end), .audio(adpcm)
    );

    // One TOC read port serves track commands and the descending search
    // for the index-1 entry containing a subchannel Q snapshot.
    logic [6:0] probe;
    wire [7:0] track_number = arg2 == 0 ? 8'd1 : binary(arg2);
    wire [6:0] lookup = phase == FIND_TRACK ? probe - 1'b1 :
                        opcode == 8'hdd ? last_track : track_number[6:0];
    logic [21:0] entry;
    always_ff @(posedge clk)
        entry <= tracks[lookup];
    wire track_valid = valid_bcd(arg2) && track_number <= {1'b0, last_track};
    wire [20:0] msf_frame = 21'(binary(arg2)) * 21'd4500 +
                            21'(binary(arg3)) * 21'd75 + 21'(binary(arg4));
    logic [20:0] target;
    logic target_valid;
    always_comb begin
        case (position_mode)
            2'b00: begin
                target = {arg3[4:0], arg4, arg5};
                target_valid = arg3[7:5] == 0;
            end
            2'b01: begin
                target = msf_frame - 21'd150;
                target_valid = valid_bcd(arg2) && valid_bcd(arg3) && valid_bcd(arg4) &&
                               arg3 < 8'h60 && arg4 < 8'h75 && msf_frame >= 150;
            end
            2'b10: begin
                target = arg2 == 8'haa ? leadout : entry[20:0];
                target_valid = track_valid || arg2 == 8'haa;
            end
            default: begin
                target = 0;
                target_valid = 0;
            end
        endcase
    end
    logic [20:0] snapshot, remaining;
    logic [7:0] minutes, seconds, q_state;
    logic relative_time, directory_data;
    wire [23:0] msf = {minutes, seconds, bcd(remaining[6:0])};

    // Check the type of the current track before asking the host for
    // bytes. A scan runs in parallel with the bus, including while a
    // sub-Q reply is in flight. Two clocks per track still leave over
    // half a stereo sample interval for a 99-track disc.
    logic [6:0] scan_track, candidate_track;
    logic data_track;
    logic [21:0] candidate;
    always_ff @(posedge clk) begin
        candidate <= tracks[scan_track];
        candidate_track <= scan_track;
    end

    // CD-DA and Mode 1 reads share the disc position. A stereo frame
    // stages four little-endian bytes and waits for its 44.1 kHz deadline.
    logic playing, paused, end_mark;
    logic [20:0] play_start, play_end;
    logic [1:0] play_mode, byte_index;
    logic [9:0] sample_index;
    logic [24:0] fraction;
    logic [31:0] stereo;
    logic sample_ready;
    logic signed [15:0] pcm_l, pcm_r;
    localparam logic [24:0] MASTER = 25'd21477270;
    wire pcm_tick = ce && fraction >= MASTER - 25'd44100;
    assign request = !cancel && scan_track == 0 &&
                     ((phase == FILL && data_track) ||
                      (playing && !data_track && !(sample_ready && sample_index == 587)));
    assign audio_sector = playing && request;
    assign sector_ready = request && (!playing || !sample_ready);

    wire [7:0] irq_status = {1'b0, data_phase, transfer_done || end_mark,
                             playing || paused || phase == FILL || phase == DATA_IN,
                             adpcm_end, adpcm_half, meter_channel, 1'b1};
    assign irq = |(irq_status & mask & 8'h6c);
    always_comb begin
        case (phase)
            DATA_IN: scsi_data = buffered;
            REPLY: scsi_data = reply[143:136];
            STATUS: scsi_data = failed ? 8'h02 : 8'h00;
            MESSAGE: scsi_data = 0;
            default: scsi_data = host_byte;
        endcase
        case (addr)
            10'h000: rdata = {phase != FREE, request_bit, phase == MESSAGE,
                              phase == COMMAND || phase == STATUS || phase == MESSAGE,
                              phase != FREE && phase != COMMAND, select_bits};
            10'h001, 10'h008: rdata = scsi_data;
            10'h002: rdata = mask;
            10'h003: rdata = irq_status;
            10'h004: rdata = reset_reg;
            10'h005: rdata = meter[7:0];
            10'h006: rdata = meter[15:8];
            10'h007: rdata = {bram_enable, bram_reg};
            10'h00a, 10'h00c, 10'h00d: rdata = adpcm_data;
            10'h00b: rdata = dma;
            10'h0c1: rdata = SUPER_CD ? 8'haa : 8'hff;
            10'h0c2: rdata = SUPER_CD ? 8'h55 : 8'hff;
            10'h0c3: rdata = SUPER_CD ? 8'h00 : 8'hff;
            10'h0c5: rdata = SUPER_CD ? (usa ? 8'haa : 8'h55) : 8'hff;
            10'h0c6: rdata = SUPER_CD ? (usa ? 8'h55 : 8'haa) : 8'hff;
            10'h0c7: rdata = SUPER_CD ? 8'h03 : 8'hff;
            default: rdata = 8'hff;
        endcase
    end
    always_ff @(posedge clk) begin
        if (reset) begin
            host_byte <= 0;
            mask <= 0;
            bram_enable <= 0;
            bram_reg <= 0;
            select_bits <= 0;
            meter_channel <= 0;
            meter <= 0;
            reset_reg <= 0;
        end else begin
            if (wr) begin
                case (addr)
                    10'h000: select_bits <= wdata[2:0];
                    10'h001: host_byte <= wdata;
                    10'h002: mask <= wdata;
                    10'h004: reset_reg <= wdata;
                    10'h005: meter <= meter_channel ? pcm_r : pcm_l;
                    10'h007: begin
                        if (wdata[7]) bram_enable <= 1;
                        bram_reg <= wdata[6:0];
                    end
                    default: ;
                endcase
            end
            if (rd && addr == 3) begin
                bram_enable <= 0;
                meter_channel <= !meter_channel;
            end
        end
    end

    // A check condition retains the reason until REQUEST SENSE.
    task automatic check_condition(input logic [7:0] key, input logic [7:0] code);
        begin
            phase <= STATUS;
            failed <= 1;
            dma[1:0] <= 0;
            sense_key <= key;
            sense_code <= code;
        end
    endtask
    task automatic rewind_audio;
        begin
            sample_index <= 0;
            byte_index <= 0;
            sample_ready <= 0;
            fraction <= 0;
            pcm_l <= 0;
            pcm_r <= 0;
        end
    endtask
    task automatic format_msf(input logic [20:0] frames);
        begin
            remaining <= frames;
            minutes <= 0;
            seconds <= 0;
            phase <= FORMAT_TIME;
        end
    endtask

    always_ff @(posedge clk) begin
        if (cancel) begin
            phase <= FREE;
            ack_held <= 0;
            cmd_index <= 0;
            opcode <= 0;
            arg1 <= 0;
            arg2 <= 0;
            arg3 <= 0;
            arg4 <= 0;
            arg5 <= 0;
            position_mode <= 0;
            sense_key <= 0;
            sense_code <= 0;
            failed <= 0;
            transfer_done <= 0;
            reply <= 0;
            reply_count <= 0;
            offset <= 0;
            sectors_left <= 0;
            frame_delay <= 0;
            dma <= 0;
            probe <= 0;
            snapshot <= 0;
            remaining <= 0;
            minutes <= 0;
            seconds <= 0;
            relative_time <= 0;
            directory_data <= 0;
            q_state <= 0;
            lba <= 0;
            playing <= 0;
            paused <= 0;
            scan_track <= 0;
            data_track <= 0;
            play_start <= 0;
            play_end <= 0;
            play_mode <= 0;
            end_mark <= 0;
            stereo <= 0;
            rewind_audio();
        end else begin
            if (scan_track != 0 && candidate_track == scan_track) begin
                if (candidate[20:0] <= lba || scan_track == 1) begin
                    scan_track <= 0;
                    data_track <= candidate[21];
                end else scan_track <= scan_track - 1'b1;
            end

            // Hold the final sample through its full playback interval.
            if (ce && (playing || pcm_l != 0 || pcm_r != 0))
                fraction <= fraction + 25'd44100 - (pcm_tick ? MASTER : 25'd0);
            if (playing) begin
                if (sector_ready && sector_valid) begin
                    stereo[8*byte_index +: 8] <= sector_data;
                    byte_index <= byte_index + 1'b1;
                    if (byte_index == 3) sample_ready <= 1;
                end
                if (pcm_tick && scan_track == 0 && (sample_ready || data_track)) begin
                    pcm_l <= data_track ? 16'd0 : stereo[15:0];
                    pcm_r <= data_track ? 16'd0 : stereo[31:16];
                    sample_ready <= 0;
                    if (sample_index == 587) begin
                        sample_index <= 0;
                        scan_track <= last_track;
                        if (lba + 1'b1 < play_end)
                            lba <= lba + 1'b1;
                        else if (play_mode == 1)
                            lba <= play_start;
                        else begin
                            playing <= 0;
                            end_mark <= play_mode == 2;
                        end
                    end else sample_index <= sample_index + 1'b1;
                end
            end else if (pcm_tick) begin
                pcm_l <= 0;
                pcm_r <= 0;
            end

            if (ce && frame_delay != 0) frame_delay <= frame_delay - 1'b1;
            if (wr && addr == 11) dma <= wdata;
            if (select_drive) begin
                transfer_done <= 0;
                end_mark <= 0;
                dma <= 0;
            end
            if (accept) ack_held <= 1;
            if (advance) ack_held <= 0;
            case (phase)
                FREE: if (select_drive) begin
                    phase <= COMMAND;
                    failed <= 0;
                    cmd_index <= 0;
                end
                COMMAND: begin
                    // Sample the initiator's byte on ACK assertion. Drop
                    // REQ until ACK release, then advance exactly once.
                    if (accept) begin
                        case (cmd_index)
                            0: opcode <= host_byte;
                            1: arg1 <= host_byte;
                            2: arg2 <= host_byte;
                            3: arg3 <= host_byte;
                            4: arg4 <= host_byte;
                            5: arg5 <= host_byte;
                            9: position_mode <= host_byte[7:6];
                            default: ;
                        endcase
                    end
                    if (advance && cmd_index != last_cmd_index)
                        cmd_index <= cmd_index + 1'b1;
                    if (advance && cmd_index == last_cmd_index) begin
                        phase <= STATUS;
                        if (opcode == 8'h03) begin // REQUEST SENSE
                            reply <= {8'h70, 8'h00, sense_key, 32'd0, 8'd10,
                                      32'd0, sense_code, 40'd0};
                            reply_count <= arg4 > 18 ? 5'd18 : arg4[4:0];
                            if (arg4 != 0) phase <= REPLY;
                            sense_key <= 0;
                            sense_code <= 0;
                        end else if (last_track == 0) begin
                            check_condition(8'h02, 8'h3a); // no medium
                        end else case (opcode)
                            8'h00: ; // TEST UNIT READY
                            8'h08: begin // READ(6)
                                if ({1'b0, read_start} + 22'(read_count) > {1'b0, leadout})
                                    check_condition(8'h05, 8'h21);
                                else begin
                                    rewind_audio();
                                    playing <= 0;
                                    paused <= 0;
                                    lba <= read_start;
                                    scan_track <= last_track;
                                    sectors_left <= read_count;
                                    offset <= 0;
                                    frame_delay <= 0;
                                    phase <= FILL;
                                end
                            end
                            8'hd8: begin // audio start
                                if (!target_valid || target >= leadout)
                                    check_condition(8'h05, 8'h24);
                                else begin
                                    rewind_audio();
                                    play_start <= target;
                                    play_end <= leadout;
                                    lba <= target;
                                    scan_track <= last_track;
                                    play_mode <= arg1[1] ? 2'd2 : 2'd3;
                                    playing <= |arg1[1:0];
                                    paused <= !(|arg1[1:0]);
                                end
                            end
                            8'hd9: begin // audio end
                                if (arg1[1:0] == 0) begin
                                    rewind_audio();
                                    playing <= 0;
                                    paused <= 0;
                                end else if (!playing && !paused)
                                    check_condition(8'h05, 8'h2c);
                                else if (!target_valid || target > leadout || target <= lba)
                                    check_condition(8'h05, 8'h24);
                                else begin
                                    play_end <= target;
                                    play_mode <= arg1[1:0];
                                    paused <= 0;
                                    playing <= 1;
                                end
                            end
                            8'hda: begin // pause, resume at this sector
                                if (!playing && !paused)
                                    check_condition(8'h05, 8'h2c);
                                else begin
                                    rewind_audio();
                                    paused <= 1;
                                    playing <= 0;
                                end
                            end
                            8'hdd: begin // READ SUBCHANNEL Q
                                snapshot <= lba;
                                probe <= last_track;
                                q_state <= playing ? 8'd0 : paused ? 8'd2 : 8'd3;
                                phase <= FIND_TRACK;
                            end
                            8'hde: case (arg1) // GET DIRECTORY
                                0: begin
                                    reply <= {8'h01, bcd(last_track), 128'd0};
                                    reply_count <= 2;
                                    phase <= REPLY;
                                end
                                1: begin
                                    format_msf(leadout + 21'd150);
                                    reply_count <= 3;
                                end
                                2: begin
                                    if (!track_valid && arg2 != 8'haa)
                                        check_condition(8'h05, 8'h24);
                                    else begin
                                        format_msf((arg2 == 8'haa ? leadout : entry[20:0]) + 21'd150);
                                        directory_data <= arg2 == 8'haa || entry[21];
                                        reply_count <= 4;
                                    end
                                end
                                default: check_condition(8'h05, 8'h24);
                            endcase
                            default: check_condition(8'h05, 8'h20);
                        endcase
                    end
                end
                FIND_TRACK: begin
                    if (probe > 1 && entry[20:0] > snapshot)
                        probe <= probe - 1'b1;
                    else begin
                        reply <= {q_state, entry[21] ? 8'h41 : 8'h01, bcd(probe), 8'h01, 112'd0};
                        relative_time <= 1;
                        format_msf(snapshot >= entry[20:0] ? snapshot - entry[20:0] : 21'd0);
                    end
                end
                FORMAT_TIME: begin
                    // Share a sequential converter between TOC and sub-Q.
                    if (remaining >= 4500) begin
                        remaining <= remaining - 21'd4500;
                        minutes <= bcd_inc(minutes);
                    end else if (remaining >= 75) begin
                        remaining <= remaining - 21'd75;
                        seconds <= bcd_inc(seconds);
                    end else if (opcode == 8'hdd && relative_time) begin
                        reply[111:88] <= msf;
                        relative_time <= 0;
                        format_msf(snapshot + 21'd150);
                    end else begin
                        if (opcode == 8'hdd) begin
                            reply[87:64] <= msf;
                            reply_count <= 10;
                        end else reply <= {msf, directory_data ? 8'd4 : 8'd0, 112'd0};
                        phase <= REPLY;
                    end
                end
                FILL: begin
                    if (scan_track == 0 && !data_track)
                        check_condition(8'h05, 8'h64); // illegal mode for track
                    else if (sector_ready && sector_valid) begin
                        offset <= offset + 1'b1;
                        if (&offset) phase <= WAIT_FRAME;
                    end
                end
                WAIT_FRAME: if (frame_delay == 0) begin
                    phase <= DATA_IN;
                    frame_delay <= 19'd286363;
                end
                DATA_IN: if (consume) begin
                    offset <= next_offset;
                    if (&offset) begin
                        sectors_left <= sectors_left - 1'b1;
                        if (sectors_left == 1) begin
                            phase <= STATUS;
                            transfer_done <= 1;
                            dma[1:0] <= 0;
                        end else begin
                            lba <= lba + 1'b1;
                            scan_track <= last_track;
                            phase <= FILL;
                        end
                    end
                end
                REPLY: if (consume) begin
                    reply <= {reply[135:0], 8'h00};
                    reply_count <= reply_count - 1'b1;
                    if (reply_count == 1) begin
                        phase <= STATUS;
                        transfer_done <= 1;
                    end
                end
                STATUS: if (advance) phase <= MESSAGE;
                MESSAGE: if (advance) begin
                    phase <= FREE;
                    transfer_done <= 0;
                end
                default: phase <= FREE;
            endcase
        end
    end

    // A single linear fader can attenuate either source. Use a nine-bit
    // gain so unity is exact and the accumulator reaches digital silence.
    logic [3:1] fade;
    logic [8:0] gain;
    logic [19:0] divider;
    always_ff @(posedge clk) begin
        if (reset || (wr && addr == 15 && !wdata[3])) begin
            fade <= 0;
            gain <= 9'd256;
            divider <= 0;
        end else if (wr && addr == 15)
            fade <= wdata[3:1];
        else if (ce && fade[3] && gain != 0) begin
            if (divider >= (fade[2] ? 20'd167790 : 20'd671164)) begin
                gain <= gain - 1'b1;
                divider <= 0;
            end else divider <= divider + 1'b1;
        end
    end
    function automatic logic signed [15:0] mix(
        input logic signed [15:0] pcm,
        input logic signed [15:0] voice
    );
        logic signed [25:0] scaled;
        logic signed [17:0] sum;
        begin
            scaled = (fade[1] ? 26'(voice) : 26'(pcm)) * $signed({1'b0, gain});
            sum = 18'(scaled >>> 8) + (fade[1] ? 18'(pcm) : 18'(voice));
            if (sum > 32767) mix = 16'sh7fff;
            else if (sum < -32768) mix = 16'sh8000;
            else mix = sum[15:0];
        end
    endfunction
    assign audio_l = mix(pcm_l, adpcm);
    assign audio_r = mix(pcm_r, adpcm);
endmodule
