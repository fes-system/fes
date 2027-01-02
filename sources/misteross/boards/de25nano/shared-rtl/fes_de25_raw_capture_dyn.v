// SPDX-License-Identifier: GPL-2.0-or-later
// DE25 dynamic-geometry FVI1 (INDEX8 + palette) and FV56 (RGB565) capture.
// Latches per-frame geometry and mode/palette metadata on SOF so cores
// with runtime resolution switching (e.g. PC/XT CGA 640x200 vs MDA 720x350 vs
// Hercules 720x348) emit exact-dimension FVI1 frames and matching palettes across
// 3 x 2 MiB capture slots matching sources/libmister-runtime/src/linux/cpu_hdmi.cpp.
// Trailer word 1 is {6'd0, height, 4'd0, field, interlaced, width}. Older
// software that ignored bits 10 and 11 still reads progressive frames, whose
// writers leave those bits zero.
module fes_de25_raw_capture_dyn #(
    parameter [27:0] CAPTURE_BASE = 28'h000A0000,
    parameter [27:0] SLOT_WORDS = 28'h00020000,
    parameter [15:0] STRIDE_WORDS = 16'd50,
    parameter [6:0]  PALETTE_WORDS = 7'd4,
    parameter integer LINE_BEAT_BITS = 6,
    parameter integer META_BITS = 4,
    parameter [31:0] FORMAT_MAGIC = 32'h31495646
) (
    input  wire                  clk,
    input  wire                  reset,
    input  wire                  line_we,
    input  wire [9:0]            line_y,
    input  wire [LINE_BEAT_BITS-1:0] line_beat,
    input  wire [127:0]          line_data,
    input  wire                  frame_done,
    input  wire [9:0]            frame_width,
    input  wire [9:0]            frame_height,
    input  wire [LINE_BEAT_BITS-1:0] frame_beats,
    input  wire [META_BITS-1:0]  frame_meta,
    input  wire                  frame_interlaced,
    input  wire                  frame_field,
    output reg  [META_BITS-1:0]  active_meta = {META_BITS{1'b0}},
    output reg  [5:0]            pal_beat = 6'd0,
    input  wire [127:0]          pal_data,
    input  wire                  beacon_valid,
    input  wire [31:0]           beacon_word,
    input  wire [63:0]           clocks,
    output reg  [27:0]           avm_address = 28'd0,
    output reg  [7:0]            avm_burstcount = 8'd0,
    output reg                   avm_write = 1'b0,
    output reg  [127:0]          avm_writedata = 128'd0,
    output reg  [15:0]           avm_byteenable = 16'd0,
    input  wire                  avm_waitrequest
);
    localparam integer MAX_BEATS = 1 << LINE_BEAT_BITS;
    localparam integer BUF_DEPTH = 2 * MAX_BEATS;
    localparam [LINE_BEAT_BITS-1:0] BEAT_ZERO = {LINE_BEAT_BITS{1'b0}};
    localparam [LINE_BEAT_BITS-1:0] BEAT_ONE = {{(LINE_BEAT_BITS-1){1'b0}}, 1'b1};
    localparam [LINE_BEAT_BITS-1:0] BEAT_TWO = {{(LINE_BEAT_BITS-2){1'b0}}, 2'd2};
    localparam [31:0] RAST_MAGIC = 32'h52415354;

    (* ramstyle = "M20K, no_rw_check" *) reg [127:0] line_buf [0:BUF_DEPTH-1];
    reg [127:0] line_buf_q = 128'd0;

    // 2-entry pending line queue (one entry per ping-pong bank).
    reg       line_q_valid [0:1];
    reg [9:0] line_q_y [0:1];
    reg       line_q_buf [0:1];
    reg       q_wr = 1'b0;
    reg       q_rd = 1'b0;

    reg [1:0]  slot = 2'd0;
    reg [31:0] seq = 32'd1;
    reg        frame_open = 1'b0;
    reg        frame_valid = 1'b0;
    reg        eof_valid = 1'b0;
    reg        slot_dirty = 1'b0;
    reg        sof_pending = 1'b0;
    reg        eof_pending = 1'b0;
    reg        beacon_pending = 1'b0;
    reg [31:0] beacon_latched = 32'd0;
    reg [63:0] frame_stamp = 64'd0;

    reg [9:0]  active_width = 10'd0;
    reg [9:0]  active_height = 10'd0;
    reg        active_interlaced = 1'b0;
    reg        active_field = 1'b0;
    reg [LINE_BEAT_BITS-1:0] active_beats = BEAT_ZERO;

    localparam [3:0]
        ST_INIT_SETUP = 4'd0,
        ST_INIT_WRITE = 4'd1,
        ST_IDLE       = 4'd2,
        ST_SOF_WRITE  = 4'd3,
        ST_PAL_SETUP  = 4'd4,
        ST_PAL_BURST  = 4'd5,
        ST_LINE_PREP  = 4'd6,
        ST_LINE_READ  = 4'd7,
        ST_LINE_BURST = 4'd8,
        ST_WRITE_ONE  = 4'd9;

    reg [3:0]  state = ST_INIT_SETUP;
    reg [1:0]  init_slot = 2'd0;
    reg [1:0]  init_word = 2'd0;
    reg [1:0]  sof_step = 2'd0;
    reg [1:0]  write_kind = 2'd0;  // 0=progress, 1=eof_sig, 2=eof_commit, 3=beacon
    reg [6:0]  pal_rem = 7'd0;
    reg [9:0]  active_y = 10'd0;
    reg        active_buf = 1'b0;
    reg [27:0] cur_addr = 28'd0;
    reg [LINE_BEAT_BITS-1:0] cur_beat = BEAT_ZERO;
    reg [LINE_BEAT_BITS-1:0] line_rem = BEAT_ZERO;
    reg [LINE_BEAT_BITS-1:0] burst_rem = BEAT_ZERO;

    function automatic [27:0] slot_offset(input [1:0] s);
        slot_offset = (s == 2'd0) ? CAPTURE_BASE :
                      (s == 2'd1) ? (CAPTURE_BASE + SLOT_WORDS) :
                                    (CAPTURE_BASE + {SLOT_WORDS[26:0], 1'b0});
    endfunction

    wire [27:0] active_base = slot_offset(slot);
    wire [27:0] init_base = slot_offset(init_slot);
    wire [9:0]  progress_line = active_y + 10'd1;

    wire [8:0]  page_space = 9'd256 - {1'b0, cur_addr[7:0]};
    wire [LINE_BEAT_BITS-1:0] next_burst_len = ({{(9-LINE_BEAT_BITS){1'b0}}, line_rem} <= page_space) ? line_rem : page_space[LINE_BEAT_BITS-1:0];
    wire        valid_geom = (frame_width != 10'd0) && (frame_height != 10'd0) &&
                             (frame_beats != BEAT_ZERO) && ({{(32-LINE_BEAT_BITS){1'b0}}, frame_beats} <= MAX_BEATS) &&
                             ({{(16-LINE_BEAT_BITS){1'b0}}, frame_beats} <= STRIDE_WORDS);
    wire        frame_start = line_we && (line_y == 10'd0) && (line_beat == BEAT_ZERO);
    wire [9:0]  eff_height = frame_start ? frame_height : active_height;
    wire [LINE_BEAT_BITS-1:0] eff_beats = frame_start ? frame_beats : active_beats;
    wire [LINE_BEAT_BITS-1:0] last_beat_idx = eff_beats - BEAT_ONE;
    wire        last_line_beat = line_we && (eff_height != 10'd0) && (eff_beats != BEAT_ZERO) &&
                                 (line_y < eff_height) &&
                                 (line_beat == last_beat_idx);
    wire        bank_in_use = (line_q_valid[0] && (line_q_buf[0] == line_y[0])) ||
                              (line_q_valid[1] && (line_q_buf[1] == line_y[0])) ||
                              ((state == ST_LINE_PREP || state == ST_LINE_READ || state == ST_LINE_BURST) &&
                               (active_buf == line_y[0]));

    // Keep ownership through the EOF signature write. The commit word
    // still needs this frame's geometry and timestamp until then.
    wire        accept_start = !bank_in_use && !eof_pending && valid_geom &&
                               !(frame_done && frame_open);

    // Separate pure synchronous dual-port M20K access (no reset on line_buf_q;
    // ping-pong bank_in_use keeps writes strictly disjoint from reads).
    wire        line_wr_en = !reset && line_we && (frame_start
        ? accept_start
        : (line_y < active_height && line_beat < active_beats && !bank_in_use && frame_valid));
    wire        queue_line = last_line_beat && line_wr_en && !line_q_valid[q_wr];
    wire [LINE_BEAT_BITS:0] line_wr_addr = {line_y[0], line_beat};
    wire [LINE_BEAT_BITS-1:0] line_rd_beat =
        (state == ST_LINE_PREP) ? cur_beat :
        (state == ST_LINE_READ) ? (cur_beat + BEAT_ONE) :
                                  (cur_beat + BEAT_TWO);
    wire [LINE_BEAT_BITS:0] line_rd_addr = {active_buf, line_rd_beat};
    wire        line_rd_en = (state == ST_LINE_PREP) ||
                             (state == ST_LINE_READ && (line_rem > BEAT_ONE)) ||
                             (state == ST_LINE_BURST && !avm_waitrequest && (burst_rem != BEAT_ONE) && (line_rem > BEAT_TWO));

    always @(posedge clk) begin
        if (line_wr_en)
            line_buf[line_wr_addr] <= line_data;
        if (line_rd_en)
            line_buf_q <= line_buf[line_rd_addr];
    end

    always @(posedge clk) begin
        if (reset) begin
            line_q_valid[0] <= 1'b0;
            line_q_valid[1] <= 1'b0;
            q_wr <= 1'b0;
            q_rd <= 1'b0;
            slot <= 2'd0;
            seq <= 32'd1;
            frame_open <= 1'b0;
            frame_valid <= 1'b0;
            eof_valid <= 1'b0;
            slot_dirty <= 1'b0;
            sof_pending <= 1'b0;
            eof_pending <= 1'b0;
            beacon_pending <= 1'b0;
            beacon_latched <= 32'd0;
            frame_stamp <= 64'd0;
            active_width <= 10'd0;
            active_height <= 10'd0;
            active_interlaced <= 1'b0;
            active_field <= 1'b0;
            active_beats <= BEAT_ZERO;
            active_meta <= {META_BITS{1'b0}};
            state <= ST_INIT_SETUP;
            init_slot <= 2'd0;
            init_word <= 2'd0;
            sof_step <= 2'd0;
            write_kind <= 2'd0;
            pal_beat <= 6'd0;
            pal_rem <= 7'd0;
            active_y <= 10'd0;
            active_buf <= 1'b0;
            cur_addr <= 28'd0;
            cur_beat <= BEAT_ZERO;
            line_rem <= BEAT_ZERO;
            burst_rem <= BEAT_ZERO;
            avm_address <= 28'd0;
            avm_burstcount <= 8'd0;
            avm_write <= 1'b0;
            avm_writedata <= 128'd0;
            avm_byteenable <= 16'd0;
        end else begin
            if (beacon_valid) begin
                beacon_pending <= 1'b1;
                beacon_latched <= beacon_word;
            end

            // Latch frame geometry + metadata atomically at pixel (0, 0). Drop the
            // frame cleanly on a bank overwrite hazard or if the previous EOF is
            // still pending.
            if (line_we) begin
                if (frame_start) begin
                    frame_open <= !eof_pending;
                    if (accept_start) begin
                        active_width <= frame_width;
                        active_height <= frame_height;
                        active_beats <= frame_beats;
                        active_meta <= frame_meta;
                        active_interlaced <= frame_interlaced;
                        active_field <= frame_interlaced && frame_field;
                        frame_valid <= 1'b1;
                        sof_pending <= 1'b1;
                        frame_stamp <= clocks;
                    end else begin
                        frame_valid <= 1'b0;
                        sof_pending <= 1'b0;
                    end
                end else if (line_y < active_height && line_beat < active_beats) begin
                    if (bank_in_use) begin
                        frame_valid <= 1'b0;
                        sof_pending <= 1'b0;
                    end
                end
            end

            if (last_line_beat) begin
                if (queue_line) begin
                    line_q_valid[q_wr] <= 1'b1;
                    line_q_y[q_wr] <= line_y;
                    line_q_buf[q_wr] <= line_y[0];
                    q_wr <= ~q_wr;
                end else begin
                    frame_valid <= 1'b0;
                    sof_pending <= 1'b0;
                end
            end

            // EOF can coincide with the final beat. Reject an overrun
            // on this edge too. If SOF coincides with the previous EOF,
            // finish the open frame and discard the incoming frame.
            if (frame_done && (frame_open || (frame_start && accept_start))) begin
                frame_open <= 1'b0;
                eof_pending <= 1'b1;
                eof_valid <= line_we && !(frame_start && frame_open) ? queue_line : frame_valid;
            end

            case (state)
                ST_INIT_SETUP: begin
                    avm_write <= 1'b1;
                    avm_burstcount <= 8'd1;
                    avm_writedata <= 128'd0;
                    avm_address <= init_base + ((init_word == 2'd0) ? 28'h0001FFFC :
                                                (init_word == 2'd1) ? 28'h0001FFFD : 28'h0001FFFE);
                    avm_byteenable <= (init_word == 2'd2) ? ((init_slot == 2'd0) ? 16'hFFFF : 16'hFF00) : 16'hFFFF;
                    state <= ST_INIT_WRITE;
                end

                ST_INIT_WRITE: begin
                    if (!avm_waitrequest) begin
                        avm_write <= 1'b0;
                        if (init_word == 2'd2) begin
                            init_word <= 2'd0;
                            if (init_slot == 2'd2) begin
                                state <= ST_IDLE;
                            end else begin
                                init_slot <= init_slot + 2'd1;
                                state <= ST_INIT_SETUP;
                            end
                        end else begin
                            init_word <= init_word + 2'd1;
                            state <= ST_INIT_SETUP;
                        end
                    end
                end

                ST_IDLE: begin
                    avm_write <= 1'b0;
                    if (eof_pending && !line_q_valid[q_rd]) begin
                        if (eof_valid && slot_dirty) begin
                            write_kind <= 2'd1;
                            avm_write <= 1'b1;
                            avm_burstcount <= 8'd1;
                            avm_address <= active_base + 28'h0001FFFD;
                            avm_byteenable <= 16'hFFFF;
                            avm_writedata <= {1'b1, 1'b1, active_height, active_width, active_height, seq, 32'd0, FORMAT_MAGIC};
                            state <= ST_WRITE_ONE;
                        end else if (slot_dirty) begin
                            // Aborted frame already touched active_base: clear published
                            // progress/format headers and retire slot + seq cleanly.
                            write_kind <= 2'd1;
                            avm_write <= 1'b1;
                            avm_burstcount <= 8'd1;
                            avm_address <= active_base + 28'h0001FFFD;
                            avm_byteenable <= 16'hFFFF;
                            avm_writedata <= 128'd0;
                            state <= ST_WRITE_ONE;
                        end else begin
                            eof_pending <= 1'b0;
                            seq <= (seq == 32'hFFFFFFFF) ? 32'd1 : (seq + 32'd1);
                        end
                    end else if (sof_pending) begin
                        sof_pending <= 1'b0;
                        if (frame_valid) begin
                            slot_dirty <= 1'b1;
                            sof_step <= 2'd0;
                            avm_write <= 1'b1;
                            avm_burstcount <= 8'd1;
                            avm_address <= active_base + 28'h0001FFFC;
                            avm_byteenable <= 16'hFFFF;
                            avm_writedata <= 128'd0;
                            state <= ST_SOF_WRITE;
                        end
                    end else if (beacon_pending) begin
                        beacon_pending <= 1'b0;
                        write_kind <= 2'd3;
                        avm_write <= 1'b1;
                        avm_burstcount <= 8'd1;
                        avm_address <= CAPTURE_BASE + 28'h0001FFFE;
                        avm_byteenable <= 16'h00FF;
                        avm_writedata <= {64'd0, RAST_MAGIC, beacon_latched};
                        state <= ST_WRITE_ONE;
                    end else if (line_q_valid[q_rd] && !slot_dirty) begin
                        // A stalled beacon can delay SOF past a bank
                        // overrun. Discard its rows without overwriting
                        // pixels still covered by the old slot commit.
                        line_q_valid[q_rd] <= 1'b0;
                        q_rd <= ~q_rd;
                    end else if (line_q_valid[q_rd]) begin
                        active_y <= line_q_y[q_rd];
                        active_buf <= line_q_buf[q_rd];
                        cur_addr <= active_base + ({{18{1'b0}}, line_q_y[q_rd]} * {12'd0, STRIDE_WORDS});
                        cur_beat <= BEAT_ZERO;
                        line_rem <= active_beats;
                        state <= ST_LINE_PREP;
                    end
                end

                ST_SOF_WRITE: begin
                    if (!avm_waitrequest) begin
                        if (sof_step == 2'd0) begin
                            sof_step <= 2'd1;
                            avm_write <= 1'b1;
                            avm_burstcount <= 8'd1;
                            avm_address <= active_base + 28'h0001FFFD;
                            avm_byteenable <= 16'hFF00;
                            avm_writedata <= 128'd0;
                        end else if (sof_step == 2'd1) begin
                            if (PALETTE_WORDS == 7'd0) begin
                                sof_step <= 2'd2;
                                avm_write <= 1'b1;
                                avm_burstcount <= 8'd1;
                                avm_address <= active_base + 28'h0001FFFE;
                                avm_byteenable <= 16'hFF00;
                                avm_writedata <= {FORMAT_MAGIC, seq, 64'd0};
                            end else begin
                                avm_write <= 1'b0;
                                pal_beat <= 6'd0;
                                pal_rem <= PALETTE_WORDS;
                                state <= ST_PAL_SETUP;
                            end
                        end else if (sof_step == 2'd2) begin
                            sof_step <= 2'd3;
                            avm_write <= 1'b1;
                            avm_burstcount <= 8'd1;
                            avm_address <= active_base + 28'h0001FFFD;
                            avm_byteenable <= 16'hFF00;
                            avm_writedata <= {1'b1, 1'b1, active_height, active_width, 10'd0, seq, 64'd0};
                        end else begin
                            avm_write <= 1'b0;
                            state <= ST_IDLE;
                        end
                    end
                end

                ST_PAL_SETUP: begin
                    avm_write <= 1'b1;
                    avm_burstcount <= {1'b0, PALETTE_WORDS};
                    avm_address <= active_base + 28'h0001FF80;
                    avm_byteenable <= 16'hFFFF;
                    avm_writedata <= pal_data;
                    pal_beat <= pal_beat + 6'd1;
                    state <= ST_PAL_BURST;
                end

                ST_PAL_BURST: begin
                    if (!avm_waitrequest) begin
                        if (pal_rem == 7'd1) begin
                            sof_step <= 2'd2;
                            avm_write <= 1'b1;
                            avm_burstcount <= 8'd1;
                            avm_address <= active_base + 28'h0001FFFE;
                            avm_byteenable <= 16'hFF00;
                            avm_writedata <= {FORMAT_MAGIC, seq, 64'd0};
                            state <= ST_SOF_WRITE;
                        end else begin
                            pal_rem <= pal_rem - 7'd1;
                            pal_beat <= pal_beat + 6'd1;
                            avm_writedata <= pal_data;
                        end
                    end
                end

                ST_LINE_PREP: begin
                    burst_rem <= next_burst_len;
                    avm_address <= cur_addr;
                    avm_burstcount <= {{(8-LINE_BEAT_BITS){1'b0}}, next_burst_len};
                    avm_byteenable <= 16'hFFFF;
                    state <= ST_LINE_READ;
                end

                ST_LINE_READ: begin
                    avm_write <= 1'b1;
                    avm_writedata <= line_buf_q;
                    state <= ST_LINE_BURST;
                end

                ST_LINE_BURST: begin
                    if (!avm_waitrequest) begin
                        if (line_rem == BEAT_ONE) begin
                            avm_write <= 1'b0;
                            line_q_valid[q_rd] <= 1'b0;
                            q_rd <= ~q_rd;
                            if (frame_valid && (active_y[3:0] == 4'hF || active_y == (active_height - 10'd1))) begin
                                write_kind <= 2'd0;
                                avm_write <= 1'b1;
                                avm_burstcount <= 8'd1;
                                avm_address <= active_base + 28'h0001FFFD;
                                avm_byteenable <= 16'hFF00;
                                avm_writedata <= {1'b1, 1'b1, active_height, active_width, progress_line, seq, 64'd0};
                                state <= ST_WRITE_ONE;
                            end else begin
                                state <= ST_IDLE;
                            end
                        end else if (burst_rem == BEAT_ONE) begin
                            avm_write <= 1'b0;
                            cur_addr <= cur_addr + 28'd1;
                            cur_beat <= cur_beat + BEAT_ONE;
                            line_rem <= line_rem - BEAT_ONE;
                            state <= ST_LINE_PREP;
                        end else begin
                            cur_addr <= cur_addr + 28'd1;
                            cur_beat <= cur_beat + BEAT_ONE;
                            line_rem <= line_rem - BEAT_ONE;
                            burst_rem <= burst_rem - BEAT_ONE;
                            avm_writedata <= line_buf_q;
                        end
                    end
                end

                ST_WRITE_ONE: begin
                    if (!avm_waitrequest) begin
                        if (write_kind == 2'd1) begin
                            eof_pending <= 1'b0;
                            write_kind <= 2'd2;
                            avm_write <= 1'b1;
                            avm_burstcount <= 8'd1;
                            if (eof_valid) begin
                                avm_address <= active_base + 28'h0001FFFC;
                                avm_byteenable <= 16'hFFFF;
                                avm_writedata <= {frame_stamp, 6'd0, active_height, 4'd0, active_field, active_interlaced, active_width, seq};
                            end else begin
                                avm_address <= active_base + 28'h0001FFFE;
                                avm_byteenable <= 16'hFF00;
                                avm_writedata <= 128'd0;
                            end
                        end else begin
                            avm_write <= 1'b0;
                            if (write_kind == 2'd2) begin
                                slot_dirty <= 1'b0;
                                slot <= (slot == 2'd2) ? 2'd0 : (slot + 2'd1);
                                seq <= (seq == 32'hFFFFFFFF) ? 32'd1 : (seq + 32'd1);
                            end
                            state <= ST_IDLE;
                        end
                    end
                end

                default: state <= ST_INIT_SETUP;
            endcase
        end
    end
endmodule
