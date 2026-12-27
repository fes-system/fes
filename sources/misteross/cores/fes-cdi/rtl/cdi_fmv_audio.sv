// SPDX-License-Identifier: GPL-3.0-or-later
// The FMV board's MPEG audio, beside its registers (cdi_fmv_regs): the
// audio's system stream in, a byte at a time; the register writes the
// registers pass on (a_write); out, the status bits it sets (AISR, a pulse
// a bit an event, as the registers OR them in each clock), its clock (AVR)
// and its sound. The payload goes into a buffer of 8 KiB (a byte that
// finds it full is dropped: `overflow`), from there to the Layer II decoder
// (cdi_fmv_mp2), and its samples into a queue of 256; they are played, one
// at each sample time of the stream's rate (counted in remainders of HZ),
// once playing starts (below), and held between (`pcm_ce` with each). A
// sample time with none decoded plays silence (`starved`, a pulse). Stopped
// and started again (h200 = 1) or put on another stream, the buffer, the decoder and the queue are
// emptied and the sound is silence until playing starts again.
//
// The rules (the board model's, made from the drivers; CHOICE, all of it,
// as the MCD270's documents are not to hand):
//   - The stream is the ISO 11172-1 system stream; the audio is stream hC0
//     plus h208 (ASELS, five bits), taken out by cdi_fmv_demux. Its
//     payload is the audio's: each byte of it is a byte in the buffer.
//   - Not running, h208 chooses at once (madriv writes it before it runs the
//     audio). Running, the choice holds from the next pack: if it is another
//     stream, what is buffered of the old one is dropped and the new one
//     starts as after h200 = 1, at its first time stamp, so no frame is made
//     of both (its bit rate is taken to be the old one's, once one is known:
//     it may be joined inside a frame, where a header cannot be told from
//     sound). AISR bit 1, once, with the first payload byte after that, for
//     every such write, another stream or not: madriv lets bit 1 interrupt
//     as it writes h208 and gives no stream number until it comes. The
//     stream playing is h20A's (ACURS, `a_current`). Chaos Control's score
//     screen plays one of two at random, chosen just after it plays.
//   - h200 (ADCR), the whole word as written: 2 runs the audio; 1 stops it
//     and starts it again from nothing (the buffer, the first time stamp,
//     the bit rate, the end, its playing; the demux keeps its place in the
//     stream, and AVR and the unit timer keep theirs).
//   - AVR counts 45 kHz (the stream's 90 kHz / 2), but for the time from the
//     audio's start until it is fed: fed once a byte comes in, with the audio
//     running, after any payload has come since reset. It counts with the
//     audio stopped too: fmvdrv takes its time from AVR in a film without
//     sound as well, and gives no pack more than 300 ticks of 22.5 kHz ahead
//     of it. Mad Dog McCree's practice targets are such films; with AVR still
//     they got three packs, less than their first picture.
//   - The bit rate is the first Layer II frame header's in the payload since
//     the start (bits 31-20 set, layer bits 2). A disc's films differ: Mad
//     Dog II's logo has 224 kbit/s and its next films 192, and a level
//     drained at 224 ran dry in them, which the title takes for their end.
//   - Playing starts at the first time stamp since the start. With a film
//     that is once the driver's clock reaches it: the clock is h98's last
//     write x32, counted on at 22.5 kHz, and the stamp is put on it as the
//     video does (cdi_fmv_ctrl's clock_of: the driver's clock given with a
//     pack, plus a quarter of the stamp's distance from that pack's SCR,
//     rounded toward zero); the two are compared in 20 bits. Only an h98
//     written since the audio was last set running counts: one from before
//     is an earlier film's.
//   - Without one (sound alone: madriv then keeps time by AVR and nothing
//     writes h98) it is the stamp's distance from the SCR of its own pack
//     after that pack came, counted as AVR counts. In a film h98 comes a few
//     milliseconds after the first sound data, long before that. Mad Dog
//     McCree's menus are sound alone; held for a film's clock they never
//     played, the title's sector buffers filled and the CD driver gave its
//     read error (244).
//   - The buffer's level, in bytes, drains at the bit rate once playing.
//   - AISR bit 11, a unit wanted, at most every ATIM (h204) ticks of
//     1406.25 Hz (90 kHz / 64; one tick for 0). madriv sends one pack for
//     each and sets 14 as it plays: a disc gives up to 75 packs a second, so
//     14 ticks are under 13.3 ms (at 14 ms the two tunes of Chaos Control's
//     score screen, 75 packs a second, fall behind). Its last sound given,
//     it sets 31 and stops the play after 45 of them: they must outlast what
//     is buffered, 0.74 s at 64 kbit/s, so 31 ticks are over 16.4 ms. Asked
//     while running with no more than 5888 bytes buffered (8192, the
//     buffer, less 2304: a unit), so with room for a whole unit. Asking
//     only below 1792 (a stream's own 4096-byte buffer, less a unit) held
//     units back while the first ones waited for their stamp, and those of
//     the other streams with them: Mad Dog McCree's main menu interleaves
//     five, has seven units due in that time and stops with the CD driver's
//     read error (244). Bit 15 once, running, when the end code
//     has come since the start and the level is 0.
//   - AISR bit 8, the decoder dry: once each time the level runs down to 0
//     and no payload comes for a frame's time after it (26 ms: 1152 samples
//     at 44.1 kHz), when the frame after the last would be wanted. madriv,
//     once it has given its last unit, waits for it to stop the play and,
//     if the title asked (its bit 3), to signal it; without it a countdown
//     stops the play and no signal comes. Mad Dog II goes on from a film
//     only when it has both that and the video's end. It must come apart
//     from bit 15, and after it: madriv makes one signal of the bits it
//     reads together, and The 7th Guest takes no signal with bit 3 in it
//     for the stream's end. ADSR (h202) is not driven: its bit 8, which
//     madriv also looks at, reads as written.
// The model takes a word of the stream at once; here a byte counts the
// clock after it leaves the demux, a few clocks after its register write.
// So an h200 write waits in the registers until every byte before it is
// counted (`drained`).
//
// Times: the level is kept in bytes x HZ, so a clock drains bitrate / 8 of
// it; the clocks are counted with remainders of HZ, so each is the model's
// floor(clocks x rate / HZ).
module cdi_fmv_audio #(
    parameter int HZ = 30_000_000            // this clock, a whole number of kHz
) (
    input  logic        clk,
    input  logic        reset,
    // The audio's stream, from the registers' queue.
    input  logic        in_valid,
    output logic        in_ready,
    input  logic [7:0]  in_data,
    // Every register write: its byte offset and the word as merged.
    input  logic        a_write,
    input  logic [13:0] a_off,
    input  logic [15:0] a_value,
    // The video's map of the driver's clock (cdi_fmv_ctrl).
    input  logic        mapped,
    input  logic [32:0] map_scr,
    input  logic [14:0] map_clock,
    // Out to the registers.
    output logic [15:0] a_set,
    output logic [31:0] a_avr,
    output logic [4:0]  a_current,               // the stream taken: hC0 plus this
    output logic        drained,
    // The sound.
    output logic        pcm_ce,
    output logic signed [15:0] pcm_left,
    output logic signed [15:0] pcm_right,
    output logic        overflow,                // a payload byte dropped, until reset
    output logic        starved                  // one clock: a sample time with no sample
);
    if (HZ <= 0 || HZ % 1000 != 0) begin : hz_given
        $error("cdi_fmv_audio: HZ must be the clock's rate, a whole number of kHz");
    end
    localparam longint HZL = longint'(HZ);
    localparam int LW = 48;                          // the level, bytes x HZ
    localparam logic [31:0] ATIM_TICK = 32'(HZL * 64 / 90000);   // clocks
    localparam logic [LW-1:0] UNIT_ROOM = LW'(longint'(8192 - 2304) * HZL);

    // ---- The stream.
    logic        dm_valid, dm_pts_valid, end_code;
    logic [7:0]  dm_data;
    logic [32:0] dm_pts;
    logic        pack;
    logic [32:0] scr;
    /* verilator lint_off PINCONNECTEMPTY */
    cdi_fmv_demux demux (
        .clk, .reset, .stream_id({3'b110, a_current}),
        .in_valid, .in_ready, .in_data,
        .out_valid(dm_valid), .out_ready(1'b1), .out_data(dm_data), .out_pts_valid(dm_pts_valid), .out_pts(dm_pts),
        .pack, .scr, .ended(), .end_code
    );
    /* verilator lint_on PINCONNECTEMPTY */
    assign drained = !dm_valid;

    // ---- The bit rate: bytes x HZ a clock drains, bitrate / 8, from the first Layer II header.
    function automatic logic [15:0] drain_of(input logic [3:0] index);
        unique case (index)          // kbit/s x 125
            4'd1: return 16'd4000;   4'd2: return 16'd6000;   4'd3: return 16'd7000;   4'd4: return 16'd8000;
            4'd5: return 16'd10000;  4'd6: return 16'd12000;  4'd7: return 16'd14000;  4'd8: return 16'd16000;
            4'd9: return 16'd20000;  4'd10: return 16'd24000; 4'd11: return 16'd28000; 4'd12: return 16'd32000;
            4'd13: return 16'd40000; 4'd14: return 16'd48000;
            default: return 16'd0;
        endcase
    endfunction
    logic [23:0] hdr;                        // the last three payload bytes
    logic [15:0] drain;

    // ---- The driver's clock (h98), on at 22.5 kHz, and the first stamp on it.
    logic [19:0] ca_now;
    logic [31:0] ca_rem;
    logic        ca_known;                   // h98 written since the audio was set running
    logic        first_known;
    logic [32:0] first_pts;
    logic [19:0] first_clock;
    /* verilator lint_off UNUSEDSIGNAL */
    always_comb begin
        logic [32:0] d;
        logic signed [33:0] sd, q;
        logic [31:0] c;
        d = first_pts - map_scr;
        sd = d[32] ? $signed({1'b1, d}) : $signed({1'b0, d});
        q = sd < 0 ? -((-sd) >>> 2) : sd >>> 2;
        c = 32'({map_clock, 5'd0}) + 32'(q);
        first_clock = c[19:0];
    end
    wire [19:0] to_start = ca_now - first_clock;   // (its sign: the stamp reached)
    // Without a film: the pack the stamp came in, and the time since, in 45 kHz.
    logic [32:0] own_scr;
    logic [31:0] own_time;
    wire [32:0] own_left = first_pts - own_scr - {own_time, 1'b0};
    wire own_reached = own_left == '0 || own_left[32];
    wire film_clock = mapped && ca_known;
    /* verilator lint_on UNUSEDSIGNAL */

    // ---- The state.
    logic        running, fed, any_payload, started, end_seen, end_done;
    logic [LW-1:0] level;
    logic [31:0] avr_rem;
    logic [15:0] atim;
    logic [31:0] unit_wait;                  // clocks until a unit may be asked again
    localparam int DRY = HZ / 1000 * 26;     // a frame's time
    logic [31:0] dry_wait;                   // clocks until the decoder is dry (0: not waiting)

    // The stream wanted, while running: written and no pack since; held and no payload since.
    logic [4:0]  wanted;
    logic        choosing, chosen;
    wire change = pack && choosing && wanted != a_current;

    wire take = in_valid && in_ready;
    wire is_acmd = a_write && a_off == 14'h200;
    always_ff @(posedge clk) begin
        logic [LW-1:0] lvl;
        a_set <= 16'h0000;
        // The register writes.
        if (a_write && a_off[13:1] == 13'h102) atim <= a_value;
        if (a_write && a_off == 14'h098) begin ca_now <= {a_value[14:0], 5'd0}; ca_rem <= '0; ca_known <= 1'b1; end
        else if (ca_rem + 32'd22500 >= 32'(HZ)) begin ca_rem <= ca_rem + 32'd22500 - 32'(HZ); ca_now <= ca_now + 20'd1; end
        else ca_rem <= ca_rem + 32'd22500;
        // AVR.
        if (!running || fed) begin
            if (avr_rem + 32'd45000 >= 32'(HZ)) begin avr_rem <= avr_rem + 32'd45000 - 32'(HZ); a_avr <= a_avr + 32'd1; own_time <= own_time + 32'd1; end
            else avr_rem <= avr_rem + 32'd45000;
        end
        // The level, drained once playing; then the status, on what is left.
        lvl = level;
        if (running && started) lvl = lvl > LW'(drain) ? lvl - LW'(drain) : '0;
        if (unit_wait != 32'd0) unit_wait <= unit_wait - 32'd1;
        if (running) begin
            if (!started && first_known && (film_clock ? !to_start[19] : own_reached)) started <= 1'b1;
            if (dry_wait != 32'd0) dry_wait <= dry_wait - 32'd1;
            if (dry_wait == 32'd1) a_set[8] <= 1'b1;
            if (level != '0 && lvl == '0) dry_wait <= 32'(DRY);
            if (end_seen && !end_done && lvl == '0) begin a_set[15] <= 1'b1; end_done <= 1'b1; end
            if (lvl <= UNIT_ROOM && unit_wait == 32'd0) begin
                a_set[11] <= 1'b1;
                unit_wait <= 32'(atim == 16'd0 ? 16'd1 : atim) * ATIM_TICK - 32'd1;
            end
        end
        // The stream's packs, until the first stamp is known; its payload.
        if (pack && !first_known) begin own_scr <= scr; own_time <= '0; end
        if (dm_valid) begin
            any_payload <= 1'b1; dry_wait <= '0;
            if (chosen) begin a_set[1] <= 1'b1; chosen <= 1'b0; end
            lvl = lvl + LW'(HZL);
            if (dm_pts_valid && !first_known) begin first_known <= 1'b1; first_pts <= dm_pts; end
            // (the header's 32 bits end with this byte: sync, layer II, then the bit rate's index)
            hdr <= {hdr[15:0], dm_data};
            if (drain == 16'd0 && hdr[23:12] == 12'hFFF && hdr[10:9] == 2'b10) drain <= drain_of(hdr[7:4]);
        end
        if (end_code) end_seen <= 1'b1;
        if (take && running && (any_payload || dm_valid)) fed <= 1'b1;
        level <= lvl;
        // The stream chosen: at a pack while running, at once if not.
        if (pack && choosing) begin choosing <= 1'b0; chosen <= 1'b1; a_current <= wanted; end
        if (change) begin
            level <= '0; started <= 1'b0; first_known <= 1'b0; dry_wait <= '0; hdr <= '0;
            own_scr <= scr; own_time <= '0;
        end
        if (a_write && a_off[13:1] == 13'h104) begin
            wanted <= a_value[4:0];
            if (running) choosing <= 1'b1; else a_current <= a_value[4:0];
        end
        // h200: run, or stop and start again.
        if (is_acmd && a_value == 16'h0002) begin
            running <= 1'b1;
            if (!running) ca_known <= 1'b0;
        end
        if (is_acmd && a_value == 16'h0001) begin
            running <= 1'b0; fed <= 1'b0; level <= '0; started <= 1'b0; first_known <= 1'b0;
            end_seen <= 1'b0; end_done <= 1'b0; dry_wait <= '0; hdr <= '0; drain <= '0;
            a_current <= wanted; choosing <= 1'b0; chosen <= 1'b0;
        end
        if (reset) begin
            a_set <= '0; a_avr <= '0; avr_rem <= '0; atim <= '0; ca_now <= '0; ca_rem <= '0; ca_known <= 1'b0;
            running <= 1'b0; fed <= 1'b0; any_payload <= 1'b0; started <= 1'b0; end_seen <= 1'b0; end_done <= 1'b0;
            level <= '0; unit_wait <= '0; dry_wait <= '0; first_known <= 1'b0; first_pts <= '0; own_scr <= '0; own_time <= '0; hdr <= '0; drain <= '0;
            wanted <= '0; a_current <= '0; choosing <= 1'b0; chosen <= 1'b0;
        end
    end

    // ---- The sound: the buffer, the decoder, the queue, played at the stream's rate.
    // (h200 = 1 or another stream, the clock after; a pack's first payload is some bytes behind it)
    logic restart;
    always_ff @(posedge clk) restart <= ((is_acmd && a_value == 16'h0001) || change) && !reset;
    wire flush = reset || restart;
    logic        es_ready, es_valid, es_take;
    logic [7:0]  es_data;
    cdi_fmv_fifo #(.DEPTH_LOG2(13)) buffer (
        .clk, .reset(flush), .in_valid(dm_valid), .in_ready(es_ready), .in_data(dm_data),
        .out_valid(es_valid), .out_ready(es_take), .out_data(es_data)
    );
    always_ff @(posedge clk) begin
        if (dm_valid && !es_ready) overflow <= 1'b1;
        if (reset) overflow <= 1'b0;
    end
    logic        d_valid, d_ready;
    logic signed [15:0] d_left, d_right;
    logic [1:0]  d_rate;
    /* verilator lint_off PINCONNECTEMPTY */
    cdi_fmv_mp2 decoder (
        .clk, .reset(flush), .in_valid(es_valid), .in_ready(es_take), .in_data(es_data),
        .out_valid(d_valid), .out_ready(d_ready), .out_left(d_left), .out_right(d_right), .out_rate(d_rate),
        .frame_start()
    );
    /* verilator lint_on PINCONNECTEMPTY */
    // The queue: 256 samples and each one's rate.
    logic [33:0] q_mem [256];
    logic [8:0]  q_wp, q_rp;
    wire [8:0] q_used = q_wp - q_rp;
    assign d_ready = q_used != 9'd256;
    always_ff @(posedge clk) if (d_valid && d_ready) q_mem[q_wp[7:0]] <= {d_rate, d_left, d_right};
    wire [33:0] q_head = q_mem[q_rp[7:0]];   // (read as addressed: a small memory, in logic)
    // Playing: a sample time each rate / HZ clocks, at the rate of the sample at the head.
    wire [1:0] head_rate = q_used != 9'd0 ? q_head[33:32] : 2'd0;
    wire [31:0] rate_hz = head_rate == 2'd1 ? 32'd48000 : head_rate == 2'd2 ? 32'd32000 : 32'd44100;
    logic [31:0] play_rem;
    always_ff @(posedge clk) begin
        pcm_ce <= 1'b0; starved <= 1'b0;
        if (d_valid && d_ready) q_wp <= q_wp + 9'd1;
        if (running && started) begin
            if (play_rem + rate_hz >= 32'(HZ)) begin
                play_rem <= play_rem + rate_hz - 32'(HZ);
                pcm_ce <= 1'b1;
                if (q_used != 9'd0) begin
                    pcm_left <= $signed(q_head[31:16]); pcm_right <= $signed(q_head[15:0]);
                    q_rp <= q_rp + 9'd1;
                end else begin pcm_left <= '0; pcm_right <= '0; starved <= 1'b1; end
            end else play_rem <= play_rem + rate_hz;
        end
        if (flush) begin
            q_wp <= '0; q_rp <= '0; play_rem <= '0;
            pcm_left <= '0; pcm_right <= '0; pcm_ce <= 1'b0;
        end
    end
endmodule
