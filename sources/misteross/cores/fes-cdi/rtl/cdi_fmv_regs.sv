// SPDX-License-Identifier: GPL-3.0-or-later
// The FMV board's registers: the MCD270's 16 KiB at hE04000-hE07FFF in the
// digital-video slot (the board decodes them and gives the offset), the
// level 4 interrupt's vector, the board's interrupt and its DMA request on
// channel 2. The video decoder (cdi_fmv_video) and the audio decoder sit
// behind: this gives them their strobes and data and reads their status.
//
// Every offset is a word of storage (block RAM), read back as written but
// for those below, so the microcode banks (h800 up) are storage too; after a
// reset it is cleared, a word a clock, and cycles wait for that. A byte
// write merges into the word, and a register a write acts on acts on the
// merged word. Each register below is its even offset alone: a byte at the
// odd address beside one is storage only (as in the model, which acts on the
// exact offset; no driver does it). A cycle is answered the clock after its storage is read, or
// later when it waits (see below); each side effect happens once, in the
// clock the cycle is answered, and a status bit set in that clock outlives
// a read that clears it.
//
// The video registers (from the drivers' use; see the core's README):
//   h52/h54   width, height          h56 aspect << 4 | rate
//   h58/h5A   time code: s << 6 | picture; drop << 11 | h << 6 | m
//   h5E       bit 13: the stream buffer has room
//   h60       VIER: the VISR bits that interrupt
//   h62       VISR, cleared by its read: bits 0-2 an I, P, B picture shown
//             (nothing before one is: the driver takes any of them as the
//             picture a step asked for), bit 3 a period with none, bit 8 the
//             VTIM timer, bit 11 the start of a display field. CHOICE: every
//             field, a film showing or not. The driver, releasing the board,
//             polls bit 11 until it has read it set twice, and never lets it
//             interrupt; what sets it in the chip is not known
//   h64       VTIM: the timer, from its write: it runs out every VTIM + 1
//             ticks of 5.625 kHz (90 kHz / 16); 0 stops it. The driver
//             counts its waits in the system's ticks of 10 ms, four of them
//             as 225 of these less one, and sets h37 for each tick
//   h8C       bit 14: a run of pictures; hA0 its newest's time on the
//             driver's clock; hA4 its length less one
//   h98       the driver's clock (x32 ticks of 22.5 kHz), for the last pack
//   hA8/hAA   the picture period in 90 kHz ticks
//   hC0       bit 15 DMA to the video, bits 12 and 8 flush the stream (and
//             stop the display), bit 4 stops the display, bit 3 starts it,
//             bit 6 steps it: one picture shown, and no more until asked;
//             bit 13 takes the picture shown off the plane at the next
//             field. CHOICE: the driver writes it at its start and when it
//             releases the board, where it then waits for two fields
//   h88       a write that sets bits 13 and 1 (one of them was clear) is a
//             step too; the driver writes them back as they were when it
//             ends a play, which is none. The driver steps a play of speed
//             h7FFFFFFF this way when the step was asked before the first
//             pictures were in, and by hC0 when they were there; it clears
//             bit 13 again at the next play
//   hC4       the video stream: hE0 | the low four bits
//   hDA       GCR: its first write lets the board's RAM answer (ram_on)
//   hDC       ICR: bits 10-3 the level 4 vector
//   hDE       a word of the system stream
//   h66-h6A, h74-h7E  the FMV window's (cdi_fmv_window), given out as
//             their storage words
// The audio's, as storage, a strobe with every write (a_write) and these:
//   h11E      a word of the audio stream     h200 bit 15: DMA to the audio
//   h210/h212 AVR, the audio's clock: reading h212 takes the whole of it,
//             h212 gives its low half and h210 the high half taken then
//   h208      the audio stream wanted (cdi_fmv_audio takes it from the
//             strobe); h20A reads the one playing (`a_current`)
//   h21A      AISR, cleared by its read (its bits set by a_set)
//   h21C      AIER: the AISR bits that interrupt
//
// The order of a cycle and the stream. A word of the stream given is taken
// in by the decoder some clocks later, and the board model behind these
// rules (and the drivers) has it taken at once. So a cycle that reads what
// the stream sets (h52-h5E, h62, h8C, hA0, hA4, hA8, hAA) or acts on the
// stream (h98, hC4, hC0 without a flush) waits until every byte before it
// is in the decoder's state (`v_drained`), and a write of h200 until every
// audio byte before it is in the audio's (`a_drained`). A run read then asks the
// decoder for the run and waits for it. A flush does not wait: the stream
// queued here is dropped with it. A stream word waits for room in its queue.
// CHOICE: a cycle waits at most WAIT_LIMIT clocks (well under a line, the
// MCD212's watchdog), then is answered as things stand, a stream word given
// up on dropped (`gave_up`, `overrun`): with the decoder's table full and the
// display off the stream would otherwise never be taken in, and the cycle
// waiting on it never answered. On the discs no cycle waits a tenth of it.
//
// DMA: channel 2 sends words while `dreq` is up, to the video while hC0
// bit 15 is set and to the audio while only h200 bit 15 is; each is taken
// with `dack` and `dtc` up. `dreq` drops while the queue has fewer than
// four places (a word being put in counted), as words already asked may
// still come.
//
// CHOICE, all of it: the MCD270's documents are not to hand; these are the
// board model's rules, made from the drivers.
module cdi_fmv_regs #(
    parameter int HZ = 30_000_000,          // this clock
    parameter int QUEUE_LOG2 = 4,           // each stream queue: 16 words
    parameter int WAIT_LIMIT = 1024         // the most clocks a cycle waits on the decoder (under the MCD212's watchdog)
) (
    input  logic        clk,
    input  logic        reset,
    // A processor cycle: `sel` (the board's decode of hE04000-hE07FFF) or
    // `iack` (the level 4 acknowledge), held until `ack`. A byte travels in
    // the low byte of wdata and rdata.
    input  logic        sel,
    input  logic        iack,
    input  logic        we,
    input  logic        word,
    input  logic [13:0] addr,               // the offset from hE04000
    input  logic [15:0] wdata,
    output logic        ack,
    output logic [15:0] rdata,
    // DMA channel 2.
    output logic        dreq,
    input  logic        dack,
    input  logic        dtc,
    input  logic [15:0] ddata,
    output logic        irq,
    output logic        ram_on,
    output logic        overrun,            // a stream word dropped: by DMA into a full queue (never, by dreq), or given up on
    output logic        gave_up,            // a cycle answered at WAIT_LIMIT, the decoder not ready (sticky)
    // The window's registers, each its storage word (h66, h68, h6A, h74-h7E).
    output logic [15:0] border_r,
    output logic [15:0] border_g,
    output logic [15:0] border_b,
    output logic [15:0] win_y,
    output logic [15:0] win_x,
    output logic [15:0] win_h,
    output logic [15:0] win_w,
    output logic [15:0] src_y,
    output logic [15:0] src_x,
    // The video decoder.
    output logic [7:0]  v_stream_id,
    output logic        v_flush,
    output logic        v_clear_shown,
    output logic        v_display_on,
    output logic        v_display_off,
    output logic        v_display_step,
    output logic        v_clock_given,
    output logic [14:0] v_clock_value,
    output logic        v_in_valid,
    input  logic        v_in_ready,
    output logic [7:0]  v_in_data,
    input  logic        v_drained,
    input  logic        v_show,
    input  logic [2:0]  v_show_type,
    input  logic        v_empty,
    input  logic        field_start,        // a display field starts (one clock)
    input  logic [11:0] v_width,
    input  logic [11:0] v_height,
    input  logic [3:0]  v_aspect,
    input  logic [3:0]  v_rate,
    input  logic [11:0] v_period90,
    input  logic [4:0]  v_tc_h,
    input  logic [5:0]  v_tc_m,
    input  logic [5:0]  v_tc_s,
    input  logic [5:0]  v_tc_p,
    input  logic        v_tc_drop,
    input  logic        v_room,
    output logic        v_run_req,
    input  logic        v_run_done,
    input  logic        v_run_any,
    input  logic [14:0] v_run_a0,
    input  logic [15:0] v_run_a4,
    // The audio decoder.
    output logic        a_in_valid,
    input  logic        a_in_ready,
    output logic [7:0]  a_in_data,
    output logic        a_write,            // one clock: a write, at a_off, of a_value (the merged word)
    output logic [13:0] a_off,
    output logic [15:0] a_value,
    input  logic [15:0] a_set,              // AISR bits to set
    input  logic [31:0] a_avr,
    input  logic [4:0]  a_current,          // the audio stream playing
    input  logic        a_drained           // the audio's bytes given are all in its state (cdi_fmv_audio)
);
    localparam logic [12:0] W_WIDTH = 13'h29, W_HEIGHT = 13'h2A, W_ASPECT = 13'h2B, W_TC0 = 13'h2C, W_TC1 = 13'h2D,
                            W_ROOM = 13'h2F, W_VIER = 13'h30, W_VISR = 13'h31, W_VTIM = 13'h32, W_RUN = 13'h46,
                            W_CLOCK = 13'h4C, W_NEWEST = 13'h50, W_AFTER = 13'h52, W_PERIOD = 13'h54, W_PERIOD2 = 13'h55,
                            W_VSTEP = 13'h44, W_VCMD = 13'h60, W_VSEL = 13'h62, W_GCR = 13'h6D, W_ICR = 13'h6E, W_VDATA = 13'h6F,
                            W_ADATA = 13'h8F, W_ACMD = 13'h100, W_ACURS = 13'h105, W_AVR_HI = 13'h108, W_AVR_LO = 13'h109,
                            W_AISR = 13'h10D, W_AIER = 13'h10E,
                            W_BORDER_R = 13'h33, W_BORDER_G = 13'h34, W_BORDER_B = 13'h35, W_WIN_Y = 13'h3A,
                            W_WIN_X = 13'h3B, W_WIN_H = 13'h3C, W_WIN_W = 13'h3D, W_SRC_Y = 13'h3E, W_SRC_X = 13'h3F;

    // ---- Storage.
    logic [15:0] store [8192];
    logic [15:0] q;                          // the cycle's word, read the clock after it starts
    logic        st_we;
    logic [15:0] merged;
    logic [12:0] c_w;
    logic        clearing;                   // after a reset: every word written zero, a word a clock
    logic [12:0] clear_at;
    always_ff @(posedge clk) begin
        if (clearing) store[clear_at] <= 16'h0000;
        else if (st_we) store[c_w] <= merged;
        q <= store[c_w];
    end
    always_ff @(posedge clk) begin
        if (clearing) begin clear_at <= clear_at + 13'd1; if (clear_at == 13'h1FFF) clearing <= 1'b0; end
        if (reset) begin clearing <= 1'b1; clear_at <= '0; end
    end

    // ---- The stream queues.
    logic        vq_push, aq_push, vq_clear;
    logic [15:0] vq_word, aq_word;
    logic [QUEUE_LOG2:0] vq_free, aq_free;
    cdi_fmv_wordq #(.LOG2(QUEUE_LOG2)) vq (
        .clk, .reset(reset || vq_clear), .push(vq_push), .word(vq_word), .free(vq_free),
        .out_valid(v_in_valid), .out_ready(v_in_ready), .out_data(v_in_data)
    );
    cdi_fmv_wordq #(.LOG2(QUEUE_LOG2)) aq (
        .clk, .reset, .push(aq_push), .word(aq_word), .free(aq_free),
        .out_valid(a_in_valid), .out_ready(a_in_ready), .out_data(a_in_data)
    );

    // ---- The cycle.
    typedef enum logic [2:0] {C_IDLE, C_READ, C_WAIT, C_RUN, C_RAN} cstate_t;
    cstate_t     cs;
    localparam int WAIT_BITS = $clog2(WAIT_LIMIT + 1);
    logic [WAIT_BITS - 1:0] waited;
    logic        c_we, c_word, c_odd;      // c_odd: a byte at the odd address
    logic [15:0] c_wdata;
    assign merged = c_word ? c_wdata : c_odd ? {q[15:8], c_wdata[7:0]} : {c_wdata[7:0], q[7:0]};

    // The registers kept apart from the storage.
    logic [15:0] visr, aisr, vier, aier;
    logic [7:0]  vector;                     // ICR bits 10-3
    logic        vdma, adma;
    logic [15:0] avr_high;                   // AVR's high half, taken with its low
    logic        run_any;
    logic [14:0] run_a0;
    logic [15:0] run_a4;

    // What a cycle waits for, from its offset.
    logic        waits_stream, is_run, is_flush;
    always_comb begin
        is_run = !c_odd && !c_we && (c_w == W_RUN || c_w == W_NEWEST || c_w == W_AFTER);
        is_flush = !c_odd && c_we && c_w == W_VCMD && (merged & 16'h1100) != 16'h0000;
        waits_stream = c_odd ? 1'b0 : !c_we ? (c_w == W_WIDTH || c_w == W_HEIGHT || c_w == W_ASPECT || c_w == W_TC0 || c_w == W_TC1 ||
                                c_w == W_ROOM || c_w == W_VISR || is_run || c_w == W_PERIOD || c_w == W_PERIOD2)
                             : (c_w == W_CLOCK || c_w == W_VSEL || (c_w == W_VCMD && !is_flush));
    end
    logic ready_to_answer;
    // (drained: nothing in this queue, none being put in it, and nothing in the decoder still to settle)
    assign ready_to_answer = (!waits_stream || (v_drained && !v_in_valid && !vq_push)) &&
                             !(c_we && !c_odd && c_w == W_VDATA && vq_free == '0) &&
                             !(c_we && !c_odd && c_w == W_ADATA && aq_free == '0) &&
                             !(c_we && !c_odd && c_w == W_ACMD && !(a_drained && !a_in_valid && !aq_push));

    // The value a read gives (the word; the byte is chosen from it).
    logic [15:0] value;
    always_comb begin
        unique case (c_odd ? 13'h1FFF : c_w)   // (a byte at the odd address is the storage's: the model acts on the offset alone)
            W_WIDTH:  value = {4'd0, v_width};
            W_HEIGHT: value = {4'd0, v_height};
            W_ASPECT: value = {8'd0, v_aspect, v_rate};
            W_TC0:    value = {4'd0, v_tc_s, v_tc_p};
            W_TC1:    value = {4'd0, v_tc_drop, v_tc_h, v_tc_m};
            W_ROOM:   value = v_room ? 16'h2000 : 16'h0000;
            W_VISR:   value = visr;
            W_RUN:    value = run_any ? 16'h4000 : 16'h0000;
            W_NEWEST: value = run_any ? {1'b0, run_a0} : 16'h0000;
            W_AFTER:  value = run_a4;
            W_PERIOD, W_PERIOD2: value = {4'd0, v_period90};
            W_AISR:   value = aisr;
            W_ACURS:  value = {11'd0, a_current};
            W_AVR_LO: value = a_avr[15:0];
            W_AVR_HI: value = avr_high;
            default:  value = q;
        endcase
    end

    // The VTIM timer: its period x HZ, counted down 5625 a clock (5.625 kHz).
    logic signed [47:0] vtim_rem, vtim_per;
    logic               vtim_on;

    always_ff @(posedge clk) begin
        logic        answer, vtim_tick;
        logic [15:0] visr_set, visr_was, aisr_was;
        answer = 1'b0;
        ack <= 1'b0; st_we <= 1'b0;
        v_flush <= 1'b0; v_clear_shown <= 1'b0; v_display_on <= 1'b0; v_display_off <= 1'b0; v_display_step <= 1'b0; v_clock_given <= 1'b0; v_run_req <= 1'b0;
        a_write <= 1'b0; vq_push <= 1'b0; aq_push <= 1'b0; vq_clear <= 1'b0;

        // The timer.
        vtim_tick = 1'b0;
        if (vtim_on) begin
            if (vtim_rem - 48'sd5625 <= 48'sd0) begin vtim_rem <= vtim_rem - 48'sd5625 + vtim_per; vtim_tick = 1'b1; end
            else vtim_rem <= vtim_rem - 48'sd5625;
        end
        // What sets the status this clock.
        visr_set = {4'd0, field_start, 2'd0, vtim_tick, 4'd0, v_empty, 3'd0};
        if (v_show && v_show_type >= 3'd1 && v_show_type <= 3'd3) visr_set = visr_set | (16'd1 << (v_show_type - 3'd1));
        visr_was = visr; aisr_was = aisr;

        // DMA words (the bus is the channel's in that clock, so no cycle of the processor's is in this one's).
        if (dack && dtc) begin
            if (vdma) begin if (vq_free != '0) begin vq_push <= 1'b1; vq_word <= ddata; end else overrun <= 1'b1; end
            else begin if (aq_free != '0) begin aq_push <= 1'b1; aq_word <= ddata; end else overrun <= 1'b1; end
        end

        unique case (cs)
            C_IDLE: if (!ack && !clearing) begin
                if (iack) begin
                    ack <= 1'b1; rdata <= {8'd0, vector};
                end else if (sel) begin
                    c_w <= addr[13:1]; c_odd <= addr[0]; c_we <= we; c_word <= word; c_wdata <= wdata;
                    cs <= C_READ;
                end
            end
            C_READ: begin cs <= C_WAIT; waited <= '0; end   // the storage's word is in q from here on
            C_WAIT: if (ready_to_answer) begin
                if (is_run) begin v_run_req <= 1'b1; cs <= C_RUN; end
                else answer = 1'b1;
            end else if (waited == WAIT_BITS'(WAIT_LIMIT)) begin
                // CHOICE: given up on, answered as things stand (a stream word dropped), not left to the watchdog.
                gave_up <= 1'b1; answer = 1'b1;
            end else waited <= waited + 1'b1;
            C_RUN: if (v_run_done) begin
                run_any <= v_run_any; run_a0 <= v_run_a0; run_a4 <= v_run_a4;
                cs <= C_RAN;
            end
            C_RAN: answer = 1'b1;            // (the run as it was asked)
            default: cs <= C_IDLE;
        endcase

        if (answer) begin
            ack <= 1'b1; cs <= C_IDLE;
            if (c_we) begin
                st_we <= 1'b1;
                a_write <= 1'b1; a_off <= {c_w, c_odd}; a_value <= merged;
                unique case (c_odd ? 13'h1FFF : c_w)
                    W_VIER: vier <= merged;
                    W_VTIM: begin vtim_on <= merged != 16'h0000;
                                  vtim_rem <= (48'(merged) + 48'd1) * 48'(HZ); vtim_per <= (48'(merged) + 48'd1) * 48'(HZ); end
                    W_CLOCK: begin v_clock_given <= 1'b1; v_clock_value <= merged[14:0]; end
                    W_VCMD: begin
                        vdma <= merged[15];
                        if (is_flush) begin v_flush <= 1'b1; vq_clear <= 1'b1; end
                        v_clear_shown <= merged[13];
                        v_display_off <= merged[4];  // (a flush stops the display in the decoder)
                        v_display_on <= merged[3];
                        v_display_step <= merged[6];
                    end
                    W_VSTEP: v_display_step <= (merged & 16'h2002) == 16'h2002 && (q & 16'h2002) != 16'h2002;
                    W_VSEL: v_stream_id <= {4'hE, merged[3:0]};
                    W_GCR: ram_on <= 1'b1;
                    W_ICR: vector <= merged[10:3];
                    W_VDATA: if (vq_free != '0) begin vq_push <= 1'b1; vq_word <= merged; end else overrun <= 1'b1;
                    W_ADATA: if (aq_free != '0) begin aq_push <= 1'b1; aq_word <= merged; end else overrun <= 1'b1;
                    W_ACMD: adma <= merged[15];
                    W_AIER: aier <= merged;
                    default: ;
                endcase
                // The window's: the storage word, whichever byte was written.
                unique case (c_w)
                    W_BORDER_R: border_r <= merged;
                    W_BORDER_G: border_g <= merged;
                    W_BORDER_B: border_b <= merged;
                    W_WIN_Y: win_y <= merged;
                    W_WIN_X: win_x <= merged;
                    W_WIN_H: win_h <= merged;
                    W_WIN_W: win_w <= merged;
                    W_SRC_Y: src_y <= merged;
                    W_SRC_X: src_x <= merged;
                    default: ;
                endcase
            end else begin
                rdata <= c_word ? value : {8'd0, c_odd ? value[7:0] : value[15:8]};
                if (!c_odd && c_w == W_VISR) visr_was = 16'h0000;
                if (!c_odd && c_w == W_AISR) aisr_was = 16'h0000;
                if (!c_odd && c_w == W_AVR_LO) avr_high <= a_avr[31:16];
            end
        end
        visr <= visr_was | visr_set;
        aisr <= aisr_was | a_set;

        if (reset) begin
            cs <= C_IDLE; ack <= 1'b0; st_we <= 1'b0;
            visr <= '0; aisr <= '0; vier <= '0; aier <= '0; vector <= '0; vtim_on <= 1'b0;
            vdma <= 1'b0; adma <= 1'b0; ram_on <= 1'b0; overrun <= 1'b0; gave_up <= 1'b0; v_stream_id <= 8'hE0;
            run_any <= 1'b0; run_a0 <= '0; run_a4 <= '0; avr_high <= '0;
            border_r <= '0; border_g <= '0; border_b <= '0; win_y <= '0; win_x <= '0; win_h <= '0; win_w <= '0;
            src_y <= '0; src_x <= '0;
            v_flush <= 1'b0; v_clear_shown <= 1'b0; v_display_on <= 1'b0; v_display_off <= 1'b0; v_display_step <= 1'b0; v_clock_given <= 1'b0; v_run_req <= 1'b0;
            a_write <= 1'b0; vq_push <= 1'b0; aq_push <= 1'b0; vq_clear <= 1'b0;
        end
    end

    // The request: a few places kept for words already asked (a word being put in counts as in).
    assign dreq = vdma ? vq_free >= (QUEUE_LOG2 + 1)'(4) + (QUEUE_LOG2 + 1)'(vq_push)
                       : adma && aq_free >= (QUEUE_LOG2 + 1)'(4) + (QUEUE_LOG2 + 1)'(aq_push);
    assign irq = (visr & vier) != 16'h0000 || (aisr & aier) != 16'h0000;
endmodule
