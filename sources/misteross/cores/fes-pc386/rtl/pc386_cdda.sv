// SPDX-License-Identifier: MIT
`include "fes_application.vh"
`include "fes_pc386_atapi_cd.vh"

// ATAPI CD-DA stereo 44.1 kHz player for pc386 (docs/design/pc386-removable-media.md).
//
// Reads 2352-byte Red Book PCM sectors from the circular HPS DDR CD-DA ring at
// 0x02400000..0x024FFFFF (445 slots of 294 64-bit words) into a single 512 x 64-bit
// M10K ring buffer (4 M10K blocks = 1024 stereo frames = ~23.2 ms) on DDR port 2,
// outputs signed 16-bit stereo samples gated by ATAPI Page 0Eh channel routing and
// 8-bit volume, and publishes generation-tagged position and idle/done status.
module pc386_cdda #(
    parameter integer CDDA_N = 441,
    parameter integer CDDA_D = 1000000,
    parameter integer POLL_DIV = 2048
) (
    input  wire        clk,
    input  wire        reset,
    input  wire        present,
    input  wire        hold,
    output wire        busy_out,
    // DDR port 2 master: read bursts <= 32 beats, single-beat control reads/writes
    output reg  [28:0] mem_address,
    output reg  [7:0]  mem_burstcount,
    output reg         mem_read,
    output reg         mem_write,
    output reg  [63:0] mem_writedata,
    output wire [7:0]  mem_byteenable,
    input  wire        mem_waitrequest,
    input  wire        mem_readdatavalid,
    input  wire [63:0] mem_readdata,
    // Stereo 44.1 kHz PCM output to pc386_audio/pc386_mixer
    output reg  signed [15:0] cdda_left,
    output reg  signed [15:0] cdda_right,
    output wire [31:0] underruns
);
    localparam [31:0] CTL_BASE  = `FES_APPLICATION_HPS_DDR_WINDOW_BASE + `FES_PC386_ATAPI_CD_CONTROL_OFFSET;
    localparam [31:0] CDDA_BASE = `FES_APPLICATION_HPS_DDR_WINDOW_BASE + `FES_PC386_ATAPI_CD_CDDA_OFFSET;

    localparam [28:0] CTL_WORD   = CTL_BASE[31:3]  + 29'(`FES_PC386_ATAPI_CD_CDDA_CTL_OFFSET      >> 3);
    localparam [28:0] RANGE_WORD = CTL_BASE[31:3]  + 29'(`FES_PC386_ATAPI_CD_CDDA_RANGE_OFFSET    >> 3);
    localparam [28:0] PROD_WORD  = CTL_BASE[31:3]  + 29'(`FES_PC386_ATAPI_CD_CDDA_PRODUCED_OFFSET >> 3);
    localparam [28:0] POS_WORD   = CTL_BASE[31:3]  + 29'(`FES_PC386_ATAPI_CD_CDDA_POSITION_OFFSET >> 3);
    localparam [28:0] STAT_WORD  = CTL_BASE[31:3]  + 29'(`FES_PC386_ATAPI_CD_CDDA_STATUS_OFFSET   >> 3);
    localparam [28:0] RING_START = CDDA_BASE[31:3];

    localparam [8:0] MAX_SLOT_IDX   = 9'(`FES_PC386_ATAPI_CD_CDDA_SLOTS - 1);
    localparam [8:0] WORDS_PER_SEC  = 9'(`FES_PC386_ATAPI_CD_CDDA_WORDS_PER_SECTOR);
    localparam [9:0] FRAMES_PER_SEC = 10'(`FES_PC386_ATAPI_CD_CDDA_FRAMES_PER_SECTOR);

    assign mem_byteenable = 8'hff;

    // 44.1 kHz frame rate generator
    wire cdda_tick;
    pc386_rate #(.N(CDDA_N), .D(CDDA_D)) sample_rate (
        .clk(clk), .reset(reset), .tick(cdda_tick)
    );

    // 512 x 64-bit M10K circular sample buffer (4 M10K blocks on Cyclone V)
    reg  [8:0]  buf_wptr, buf_rptr;
    reg  [9:0]  buf_words;
    reg         cur_word_valid;
    reg         prefetch_d1;
    reg  [63:0] cur_word;
    wire [63:0] pcm_rdata;

    wire in_ring_rx;
    wire do_buf_write = in_ring_rx && mem_readdatavalid;
    wire do_prefetch  = !cur_word_valid && !prefetch_d1 && (buf_words != 10'd0) && !reset;

    pc386_ram #(.WIDTH(64), .DEPTH(512)) pcm_buf (
        .clk(clk),
        .write(do_buf_write),
        .waddress(buf_wptr),
        .wdata(mem_readdata),
        .wbyteenable(1'b1),
        .read(do_prefetch),
        .raddress(buf_rptr),
        .rdata(pcm_rdata)
    );

    // Control & playback state
    reg         play_active, play_done, has_started, primed;
    reg         ctl_paused;
    reg  [7:0]  vol_l, vol_r;
    reg  [1:0]  out_sel_l, out_sel_r;
    reg  [15:0] active_gen, pending_gen;
    reg  [31:0] range_len;
    reg  [31:0] produced_sectors, fetched_sectors, consumed_sectors;
    reg  [9:0]  frame_in_sector;
    reg         frame_half;
    reg  [8:0]  slot_idx;
    reg  [17:0] slot_base_word;
    reg  [8:0]  fetch_word;
    reg  [31:0] underrun_count;
    assign underruns = underrun_count;

    // DDR FSM
    localparam [3:0]
        S_IDLE       = 4'd0,
        S_READ_REQ   = 4'd1,
        S_READ_WAIT  = 4'd2,
        S_WRITE_REQ  = 4'd3,
        S_RING_REQ   = 4'd4,
        S_RING_WAIT  = 4'd5;

    localparam [2:0]
        OP_CTL   = 3'd0,
        OP_RANGE = 3'd1,
        OP_PROD  = 3'd2,
        OP_POS   = 3'd3,
        OP_STAT  = 3'd4;

    reg [3:0]  state;
    reg [2:0]  ctl_op;
    reg [15:0] poll_timer;
    reg [7:0]  burst_rem;
    reg        start_req, stop_req, pending_start, prod_poll_due;
    reg        pos_dirty, status_dirty;
    reg        flush_buf;

    assign in_ring_rx = (state == S_RING_WAIT);
    assign busy_out   = (state != S_IDLE) || mem_read || mem_write;

    // Combinational next burst length (capped at 32 beats, stopping at sector end)
    wire [8:0] sec_words_left = WORDS_PER_SEC - fetch_word;
    wire [7:0] next_burst     = (sec_words_left >= 9'd32) ? 8'd32 : sec_words_left[7:0];

    // Channel select & registered 2-stage Page 0Eh scaling (bit 0 = L, bit 1 = R)
    function automatic signed [15:0] route_sample(
        input [1:0] sel,
        input signed [15:0] ch_l,
        input signed [15:0] ch_r
    );
        reg signed [16:0] sum;
        begin
            sum = $signed({ch_l[15], ch_l}) + $signed({ch_r[15], ch_r});
            case (sel)
                2'd0: route_sample = 16'sd0;
                2'd1: route_sample = ch_l;
                2'd2: route_sample = ch_r;
                2'd3: route_sample = 16'(sum >>> 1);
            endcase
        end
    endfunction

    wire signed [15:0] cur_l = frame_half ? $signed(cur_word[47:32]) : $signed(cur_word[15:0]);
    wire signed [15:0] cur_r = frame_half ? $signed(cur_word[63:48]) : $signed(cur_word[31:16]);

    reg               stage1_valid, stage1_zero;
    reg signed [15:0] stage1_l, stage1_r;
    reg [7:0]         stage1_vol_l, stage1_vol_r;

    wire signed [24:0] scaled_l_full = $signed({{9{stage1_l[15]}}, stage1_l}) * $signed({17'd0, stage1_vol_l});
    wire signed [24:0] scaled_r_full = $signed({{9{stage1_r[15]}}, stage1_r}) * $signed({17'd0, stage1_vol_r});

    always @(posedge clk) begin
        if (reset) begin
            state            <= S_IDLE;
            ctl_op           <= OP_CTL;
            mem_address      <= 29'd0;
            mem_burstcount   <= 8'd1;
            mem_read         <= 1'b0;
            mem_write        <= 1'b0;
            mem_writedata    <= 64'd0;
            poll_timer       <= 16'd0;
            burst_rem        <= 8'd0;

            play_active      <= 1'b0;
            play_done        <= 1'b0;
            has_started      <= 1'b0;
            primed           <= 1'b0;
            ctl_paused       <= 1'b0;
            vol_l            <= 8'hff;
            vol_r            <= 8'hff;
            out_sel_l        <= 2'd1;
            out_sel_r        <= 2'd2;
            active_gen       <= 16'd0;
            pending_gen      <= 16'd0;
            range_len        <= 32'd0;
            produced_sectors <= 32'd0;
            fetched_sectors  <= 32'd0;
            consumed_sectors <= 32'd0;
            frame_in_sector  <= 10'd0;
            frame_half       <= 1'b0;
            slot_idx         <= 9'd0;
            slot_base_word   <= 18'd0;
            fetch_word       <= 9'd0;
            underrun_count   <= 32'd0;

            start_req        <= 1'b0;
            stop_req         <= 1'b0;
            pending_start    <= 1'b0;
            prod_poll_due    <= 1'b0;
            pos_dirty        <= 1'b0;
            status_dirty     <= 1'b0;
            flush_buf        <= 1'b0;

            buf_wptr         <= 9'd0;
            buf_rptr         <= 9'd0;
            buf_words        <= 10'd0;
            cur_word_valid   <= 1'b0;
            prefetch_d1      <= 1'b0;
            cur_word         <= 64'd0;

            stage1_valid     <= 1'b0;
            stage1_zero      <= 1'b1;
            stage1_l         <= 16'sd0;
            stage1_r         <= 16'sd0;
            stage1_vol_l     <= 8'hff;
            stage1_vol_r     <= 8'hff;
            cdda_left        <= 16'sd0;
            cdda_right       <= 16'sd0;
        end else begin
            // Registered stage 2 multiplier output -> mixer
            if (stage1_valid) begin
                if (stage1_zero) begin
                    cdda_left  <= 16'sd0;
                    cdda_right <= 16'sd0;
                end else begin
                    cdda_left  <= (stage1_vol_l == 8'hff) ? stage1_l : 16'(scaled_l_full >>> 8);
                    cdda_right <= (stage1_vol_r == 8'hff) ? stage1_r : 16'(scaled_r_full >>> 8);
                end
            end
            stage1_valid <= 1'b0;

            // Update M10K buffer pointers/count and prefetch pipeline
            if (flush_buf) begin
                buf_wptr       <= 9'd0;
                buf_rptr       <= 9'd0;
                buf_words      <= 10'd0;
                cur_word_valid <= 1'b0;
                prefetch_d1    <= 1'b0;
                frame_half     <= 1'b0;
                primed         <= 1'b0;
                flush_buf      <= 1'b0;
            end else begin
                prefetch_d1 <= do_prefetch;
                if (do_prefetch) begin
                    buf_rptr <= buf_rptr + 9'd1;
                end
                if (prefetch_d1) begin
                    cur_word       <= pcm_rdata;
                    cur_word_valid <= 1'b1;
                    if (play_active) primed <= 1'b1;
                end
                if (do_buf_write) begin
                    buf_wptr <= buf_wptr + 9'd1;
                end
                buf_words <= buf_words + {9'd0, do_buf_write} - {9'd0, do_prefetch};
            end

            // Eject / tray removal resets host generation tracking when DDR is idle
            if (!present && state == S_IDLE) begin
                play_active      <= 1'b0;
                play_done        <= 1'b0;
                has_started      <= 1'b0;
                primed           <= 1'b0;
                ctl_paused       <= 1'b0;
                start_req        <= 1'b0;
                stop_req         <= 1'b0;
                pending_start    <= 1'b0;
                prod_poll_due    <= 1'b0;
                pos_dirty        <= 1'b0;
                status_dirty     <= 1'b0;
                flush_buf        <= 1'b1;
                produced_sectors <= 32'd0;
                fetched_sectors  <= 32'd0;
                consumed_sectors <= 32'd0;
                frame_in_sector  <= 10'd0;
                poll_timer       <= 16'd0;
            end else begin
                if (poll_timer != 16'd0) begin
                    poll_timer <= poll_timer - 16'd1;
                end

                case (state)
                    S_IDLE: begin
                        mem_read  <= 1'b0;
                        mem_write <= 1'b0;
                        if (present && !hold && !flush_buf) begin
                            if (stop_req) begin
                                play_active <= 1'b0;
                                ctl_op        <= OP_POS;
                                mem_address   <= POS_WORD;
                                mem_burstcount <= 8'd1;
                                mem_writedata <= {active_gen, 6'd0, frame_in_sector, consumed_sectors};
                                mem_write     <= 1'b1;
                                pos_dirty     <= 1'b0;
                                state         <= S_WRITE_REQ;
                            end else if (pos_dirty) begin
                                ctl_op         <= OP_POS;
                                mem_address    <= POS_WORD;
                                mem_burstcount <= 8'd1;
                                mem_writedata  <= {active_gen, 6'd0, frame_in_sector, consumed_sectors};
                                mem_write      <= 1'b1;
                                pos_dirty      <= 1'b0;
                                state          <= S_WRITE_REQ;
                            end else if (status_dirty) begin
                                ctl_op         <= OP_STAT;
                                mem_address    <= STAT_WORD;
                                mem_burstcount <= 8'd1;
                                mem_writedata  <= {14'd0,
                                                   play_done,
                                                   (!play_active || play_done),
                                                   active_gen,
                                                   underrun_count};
                                mem_write      <= 1'b1;
                                status_dirty   <= 1'b0;
                                state          <= S_WRITE_REQ;
                            end else if (start_req) begin
                                ctl_op         <= OP_RANGE;
                                mem_address    <= RANGE_WORD;
                                mem_burstcount <= 8'd1;
                                mem_read       <= 1'b1;
                                state          <= S_READ_REQ;
                            end else if (prod_poll_due) begin
                                prod_poll_due  <= 1'b0;
                                ctl_op         <= OP_PROD;
                                mem_address    <= PROD_WORD;
                                mem_burstcount <= 8'd1;
                                mem_read       <= 1'b1;
                                state          <= S_READ_REQ;
                            end else if (poll_timer == 16'd0) begin
                                poll_timer     <= 16'(POLL_DIV - 1);
                                ctl_op         <= OP_CTL;
                                mem_address    <= CTL_WORD;
                                mem_burstcount <= 8'd1;
                                mem_read       <= 1'b1;
                                state          <= S_READ_REQ;
                            end else if (play_active && !play_done &&
                                         (fetched_sectors < produced_sectors) &&
                                         (fetched_sectors < range_len) &&
                                         (buf_words <= 10'd480)) begin
                                mem_address    <= RING_START + {11'd0, slot_base_word} + {20'd0, fetch_word};
                                mem_burstcount <= next_burst;
                                burst_rem      <= next_burst;
                                mem_read       <= 1'b1;
                                state          <= S_RING_REQ;
                            end
                        end
                    end

                    S_READ_REQ: begin
                        if (!mem_waitrequest) begin
                            mem_read <= 1'b0;
                            state    <= S_READ_WAIT;
                        end
                    end

                    S_READ_WAIT: begin
                        if (mem_readdatavalid) begin
                            state <= S_IDLE;
                            case (ctl_op)
                                OP_CTL: begin
                                    ctl_paused <= (mem_readdata & 64'(`FES_PC386_ATAPI_CD_CDDA_CTL_PAUSE_BIT)) != 64'd0;
                                    vol_l      <= mem_readdata[15:8];
                                    vol_r      <= mem_readdata[23:16];
                                    out_sel_l  <= mem_readdata[25:24];
                                    out_sel_r  <= mem_readdata[29:28];
                                    if (play_active &&
                                        (((mem_readdata & 64'(`FES_PC386_ATAPI_CD_CDDA_CTL_PLAY_BIT)) == 64'd0) ||
                                         (mem_readdata[47:32] != active_gen))) begin
                                        stop_req      <= 1'b1;
                                        pending_start <= ((mem_readdata & 64'(`FES_PC386_ATAPI_CD_CDDA_CTL_PLAY_BIT)) != 64'd0) &&
                                                         (mem_readdata[47:32] != active_gen);
                                        pending_gen   <= mem_readdata[47:32];
                                    end else if (!play_active &&
                                                 ((mem_readdata & 64'(`FES_PC386_ATAPI_CD_CDDA_CTL_PLAY_BIT)) != 64'd0) &&
                                                 (!has_started || mem_readdata[47:32] != active_gen)) begin
                                        pending_gen <= mem_readdata[47:32];
                                        start_req   <= 1'b1;
                                    end else if (play_active && !play_done) begin
                                        prod_poll_due <= 1'b1;
                                    end
                                end
                                OP_RANGE: begin
                                    start_req        <= 1'b0;
                                    active_gen       <= pending_gen;
                                    has_started      <= 1'b1;
                                    primed           <= 1'b0;
                                    range_len        <= mem_readdata[63:32];
                                    produced_sectors <= 32'd0;
                                    fetched_sectors  <= 32'd0;
                                    consumed_sectors <= 32'd0;
                                    frame_in_sector  <= 10'd0;
                                    slot_idx         <= 9'd0;
                                    slot_base_word   <= 18'd0;
                                    fetch_word       <= 9'd0;
                                    underrun_count   <= 32'd0;
                                    flush_buf        <= 1'b1;
                                    pos_dirty        <= 1'b1;
                                    status_dirty     <= 1'b1;
                                    if (mem_readdata[63:32] == 32'd0) begin
                                        play_active   <= 1'b0;
                                        play_done     <= 1'b1;
                                        prod_poll_due <= 1'b0;
                                    end else begin
                                        play_active   <= 1'b1;
                                        play_done     <= 1'b0;
                                        prod_poll_due <= 1'b1;
                                    end
                                end
                                OP_PROD: begin
                                    if (mem_readdata[47:32] == active_gen) begin
                                        produced_sectors <= mem_readdata[31:0];
                                    end
                                end
                                default: ;
                            endcase
                        end
                    end

                    S_WRITE_REQ: begin
                        if (!mem_waitrequest) begin
                            mem_write <= 1'b0;
                            state     <= S_IDLE;
                            if (stop_req && ctl_op == OP_POS) begin
                                stop_req     <= 1'b0;
                                primed       <= 1'b0;
                                flush_buf    <= 1'b1;
                                status_dirty <= 1'b1;
                                if (pending_start) begin
                                    start_req     <= 1'b1;
                                    pending_start <= 1'b0;
                                end
                            end
                        end
                    end

                    S_RING_REQ: begin
                        if (!mem_waitrequest) begin
                            mem_read <= 1'b0;
                            state    <= S_RING_WAIT;
                        end
                    end

                    S_RING_WAIT: begin
                        if (mem_readdatavalid) begin
                            if (fetch_word + 9'd1 == WORDS_PER_SEC) begin
                                fetch_word      <= 9'd0;
                                fetched_sectors <= fetched_sectors + 32'd1;
                                if (slot_idx == MAX_SLOT_IDX) begin
                                    slot_idx       <= 9'd0;
                                    slot_base_word <= 18'd0;
                                end else begin
                                    slot_idx       <= slot_idx + 9'd1;
                                    slot_base_word <= slot_base_word + {9'd0, WORDS_PER_SEC};
                                end
                            end else begin
                                fetch_word <= fetch_word + 9'd1;
                            end

                            if (burst_rem == 8'd1) begin
                                burst_rem <= 8'd0;
                                state     <= S_IDLE;
                            end else begin
                                burst_rem <= burst_rem - 8'd1;
                            end
                        end
                    end

                    default: state <= S_IDLE;
                endcase
            end

            // Consume one stereo frame at 44.1 kHz after the DDR FSM so any
            // pos_dirty / status_dirty set on this clock wins over same-cycle clears.
            if (!present || hold) begin
                stage1_valid <= 1'b1;
                stage1_zero  <= 1'b1;
            end else if (cdda_tick) begin
                if (play_active && !ctl_paused && !play_done && !stop_req && !start_req) begin
                    if (!cur_word_valid) begin
                        stage1_valid <= 1'b1;
                        stage1_zero  <= 1'b1;
                        if (primed) begin
                            underrun_count <= underrun_count + 32'd1;
                            status_dirty   <= 1'b1;
                        end
                    end else begin
                        stage1_valid <= 1'b1;
                        stage1_zero  <= 1'b0;
                        stage1_l     <= route_sample(out_sel_l, cur_l, cur_r);
                        stage1_r     <= route_sample(out_sel_r, cur_l, cur_r);
                        stage1_vol_l <= vol_l;
                        stage1_vol_r <= vol_r;

                        if (frame_half) begin
                            cur_word_valid <= 1'b0;
                            frame_half     <= 1'b0;
                        end else begin
                            frame_half <= 1'b1;
                        end

                        if (frame_in_sector + 10'd1 == FRAMES_PER_SEC) begin
                            frame_in_sector  <= 10'd0;
                            consumed_sectors <= consumed_sectors + 32'd1;
                            pos_dirty        <= 1'b1;
                            if (consumed_sectors + 32'd1 >= range_len) begin
                                play_done    <= 1'b1;
                                status_dirty <= 1'b1;
                            end
                        end else begin
                            frame_in_sector <= frame_in_sector + 10'd1;
                            if (frame_in_sector[5:0] == 6'd63) begin
                                pos_dirty <= 1'b1;
                            end
                        end
                    end
                end else begin
                    stage1_valid <= 1'b1;
                    stage1_zero  <= 1'b1;
                end
            end
        end
    end
endmodule
