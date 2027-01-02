// SPDX-License-Identifier: GPL-2.0-or-later
//
// fes_holly_vram_window: Adapter between Holly's 32-bit VRAM/framebuffer/texture
// interface (fes_sh4_bram_system) and DE25's 128-bit HPS-window Avalon-MM master
// (fes.fabric.de25-hps-window, 8 MiB Dreamcast VRAM at grant_base + VRAM_OFFSET).
//
// Supports all three Holly VRAM client classes:
//   1. Scalar 32-bit R/W with a 1-line (128-bit) direct-mapped read cache.
//   2. 256-bit texture-line reads (pvr_mem_address[28:23] == 6'h08).
//   3. Framebuffer tile-row writes (framebuffer_write == 1): captures up to 4 x
//      128-bit beats via framebuffer_read/framebuffer_read_beat, asserts
//      pvr_row_inflight (never pvr_mem_ready), drains masked 128-bit Avalon-MM
//      beats with 8 MiB wrap and rgb24 edge trimming, and retires via a 1-cycle
//      pvr_row_retire pulse matching fes_sh4_bram_system's assertions.
module fes_holly_vram_window #(
    parameter logic [31:0] VRAM_OFFSET = 32'h0000_0000
) (
    input  logic         clk,
    input  logic         reset,
    input  logic         grant_valid,
    input  logic [31:0]  grant_base,
    input  logic         core_hold,
    output logic         drained,

    // Holly 32-bit VRAM / texture / framebuffer-row interface.
    input  logic         pvr_mem_valid,
    input  logic         pvr_mem_write,
    input  logic         framebuffer_write,
    input  logic [28:0]  pvr_mem_address,
    input  logic [3:0]   pvr_mem_mask,
    input  logic [31:0]  pvr_mem_wdata,
    output logic         pvr_mem_ready,
    output logic [31:0]  pvr_mem_rdata,
    output logic [255:0] texture_line,

    output logic         framebuffer_read,
    output logic [1:0]   framebuffer_read_beat,
    input  logic [127:0] framebuffer_row_beat,
    input  logic [4:0]   framebuffer_last_lane,
    output logic         pvr_row_inflight,
    output logic         pvr_row_retire,

    // 128-bit Avalon-MM HPS-window master.
    output logic [31:0]  win_address,
    output logic         win_read,
    output logic         win_write,
    output logic [6:0]   win_burstcount,
    output logic [15:0]  win_byteenable,
    output logic [127:0] win_writedata,
    input  logic         win_waitrequest,
    input  logic [127:0] win_readdata,
    input  logic         win_readdatavalid,
    input  logic         win_writeresponsevalid,

    // Telemetry counters.
    output logic [31:0]  rd_count,
    output logic [31:0]  wr_count,
    output logic [31:0]  row_count,
    output logic [31:0]  cache_hits
);
    typedef enum logic [3:0] {
        ST_IDLE,
        ST_RD_SEND,
        ST_RD_WAIT,
        ST_WR_SEND,
        ST_TEX_LO_SEND,
        ST_TEX_LO_WAIT,
        ST_TEX_HI_SEND,
        ST_TEX_HI_WAIT,
        ST_ROW_CAP,
        ST_ROW_PREP,
        ST_ROW_WR,
        ST_ROW_DRAIN,
        ST_ROW_RETIRE,
        ST_PAL_RD,
        ST_RESP
    } state_t;

    state_t state;

    // 1-line (128-bit) read cache (indexed by linear 8 MiB VRAM line).
    logic         rd_buf_valid;
    logic [18:0]  rd_buf_line;
    logic [127:0] rd_buf_data;

    // On-chip Holly Palette RAM (0x005F9000..0x005F9FFF, 4 KiB -> M20K) and
    // Fog Table (0x005F8200..0x005F83FF, 128 x 16-bit -> MLAB).
    (* ramstyle = "M20K, no_rw_check" *) logic [7:0] palette_b0 [0:1023];
    (* ramstyle = "M20K, no_rw_check" *) logic [7:0] palette_b1 [0:1023];
    (* ramstyle = "M20K, no_rw_check" *) logic [7:0] palette_b2 [0:1023];
    (* ramstyle = "M20K, no_rw_check" *) logic [7:0] palette_b3 [0:1023];
    (* ramstyle = "MLAB, no_rw_check" *) logic [15:0] fog_ram   [0:127];
    wire is_palette = !framebuffer_write && (pvr_mem_address[28:12] == 17'h005f9);
    wire is_fog     = !framebuffer_write && (pvr_mem_address[28:9]  == 20'h02fc1);
    logic [31:0] pal_q;
    wire         pal_access = !reset && (state == ST_IDLE) && !core_hold && pvr_mem_valid && is_palette;
    wire  [9:0]  pal_addr   = pvr_mem_address[11:2];

    always_ff @(posedge clk) begin
        if (pal_access && pvr_mem_write) begin
            if (pvr_mem_mask[0]) palette_b0[pal_addr] <= pvr_mem_wdata[7:0];
            if (pvr_mem_mask[1]) palette_b1[pal_addr] <= pvr_mem_wdata[15:8];
            if (pvr_mem_mask[2]) palette_b2[pal_addr] <= pvr_mem_wdata[23:16];
            if (pvr_mem_mask[3]) palette_b3[pal_addr] <= pvr_mem_wdata[31:24];
        end
        pal_q <= {palette_b3[pal_addr], palette_b2[pal_addr], palette_b1[pal_addr], palette_b0[pal_addr]};
    end

    // Outstanding Avalon-MM write response counter (P1 drained/retire safety).
    logic [7:0]   wr_pending;
    wire          wr_fire     = win_write && !win_waitrequest;
    wire [7:0]    wr_pending_next = wr_pending + (wr_fire ? 8'd1 : 8'd0) - (win_writeresponsevalid ? 8'd1 : 8'd0);

    // Active scalar / texture request registers.
    logic [22:4]  req_line;
    logic [1:0]   req_lane;
    logic [2:0]   req_tex_word;
    logic [127:0] tex_bank0_data;

    // Framebuffer row capture & beat-walker registers.
    logic [2:0]   cap_idx;
    logic [127:0] row_buf [0:3];
    logic [22:0]  cur_off;
    logic [4:0]   row_last_lane;
    logic [1:0]   row_trim;
    logic         any_hw_done;
    logic [15:0]  beat_be;
    logic         last_beat;

    wire [31:0] vram_base = grant_base + VRAM_OFFSET;

    // Translate Dreamcast 64-bit interleaved aperture (0x04xxxxxx, bit 24 = 0)
    // into linear 8 MiB backing order (0x05xxxxxx, bit 24 = 1).
    // Matches PvrMemory::access in bios_probe.cpp inverted:
    //   0x04000008 <-> 0x05000004 (bank 0), 0x04000004 <-> 0x05400000 (bank 1).
    wire [22:0] scalar_linear_off = pvr_mem_address[24]
        ? pvr_mem_address[22:0]
        : {pvr_mem_address[2], pvr_mem_address[22:3], pvr_mem_address[1:0]};

    wire unused_ok = &{1'b0, pvr_mem_address[0], scalar_linear_off[1:0]};

    assign drained = (state == ST_IDLE) && (wr_pending == 8'd0);

    // Current halfword byte enables for ST_ROW_PREP.
    wire [4:0]  cur_lane   = cur_off[5:1];
    wire        hw_is_last = (cur_lane == row_last_lane);
    wire [1:0]  hw_be      = {!(hw_is_last && row_trim[1]), !(!any_hw_done && row_trim[0])};
    wire [15:0] next_be    = beat_be | ({14'd0, hw_be} << {cur_off[3:1], 1'b0});

    always_ff @(posedge clk) begin
        if (reset) begin
            state                 <= ST_IDLE;
            rd_buf_valid          <= 1'b0;
            rd_buf_line           <= 19'd0;
            rd_buf_data           <= 128'd0;
            req_line              <= 19'd0;
            req_lane              <= 2'd0;
            req_tex_word          <= 3'd0;
            tex_bank0_data        <= 128'd0;
            wr_pending            <= 8'd0;
            pvr_mem_ready         <= 1'b0;
            pvr_mem_rdata         <= 32'd0;
            texture_line          <= 256'd0;
            framebuffer_read      <= 1'b0;
            framebuffer_read_beat <= 2'd0;
            pvr_row_inflight      <= 1'b0;
            pvr_row_retire        <= 1'b0;
            cap_idx               <= 3'd0;
            cur_off               <= 23'd0;
            row_last_lane         <= 5'd0;
            row_trim              <= 2'd0;
            any_hw_done           <= 1'b0;
            beat_be               <= 16'd0;
            last_beat             <= 1'b0;
            win_address           <= 32'd0;
            win_read              <= 1'b0;
            win_write             <= 1'b0;
            win_burstcount        <= 7'd1;
            win_byteenable        <= 16'hFFFF;
            win_writedata         <= 128'd0;
            rd_count              <= 32'd0;
            wr_count              <= 32'd0;
            row_count             <= 32'd0;
            cache_hits            <= 32'd0;
        end else begin
            wr_pending     <= wr_pending_next;
            pvr_mem_ready  <= 1'b0;
            pvr_row_retire <= 1'b0;

            if (!grant_valid && state == ST_IDLE) begin
                rd_buf_valid <= 1'b0;
            end

            case (state)
                ST_IDLE: begin
                    win_read         <= 1'b0;
                    win_write        <= 1'b0;
                    framebuffer_read <= 1'b0;
                    pvr_row_inflight <= 1'b0;
                    if (!core_hold && pvr_mem_valid && is_palette) begin
                        if (pvr_mem_write) begin
                            pvr_mem_ready <= 1'b1;
                            state         <= ST_RESP;
                        end else begin
                            state         <= ST_PAL_RD;
                        end
                    end else if (!core_hold && pvr_mem_valid && is_fog) begin
                        if (pvr_mem_write) begin
                            if (pvr_mem_mask[0]) fog_ram[pvr_mem_address[8:2]][7:0]  <= pvr_mem_wdata[7:0];
                            if (pvr_mem_mask[1]) fog_ram[pvr_mem_address[8:2]][15:8] <= pvr_mem_wdata[15:8];
                        end
                        pvr_mem_rdata <= {16'd0, fog_ram[pvr_mem_address[8:2]]};
                        pvr_mem_ready <= 1'b1;
                        state         <= ST_RESP;
                    end else if (grant_valid && !core_hold && pvr_mem_valid) begin
                        if (framebuffer_write) begin
                            // Capture 4 x 128-bit registered beats from fes_holly_framebuffer.
                            // Never assert pvr_mem_ready for framebuffer_write.
                            cur_off               <= {pvr_mem_address[22:1], 1'b0};
                            row_last_lane         <= framebuffer_last_lane;
                            row_trim              <= pvr_mem_mask[1:0];
                            any_hw_done           <= 1'b0;
                            beat_be               <= 16'd0;
                            last_beat             <= 1'b0;
                            cap_idx               <= 3'd0;
                            framebuffer_read      <= 1'b1;
                            framebuffer_read_beat <= 2'd0;
                            state                 <= ST_ROW_CAP;
                        end else if (pvr_mem_write) begin
                            if (rd_buf_valid && (rd_buf_line == scalar_linear_off[22:4])) begin
                                rd_buf_valid <= 1'b0;
                            end
                            win_address    <= vram_base + {9'd0, scalar_linear_off[22:4], 4'd0};
                            win_write      <= 1'b1;
                            win_burstcount <= 7'd1;
                            win_byteenable <= {12'd0, pvr_mem_mask} << {scalar_linear_off[3:2], 2'b00};
                            win_writedata  <= {4{pvr_mem_wdata}};
                            state          <= ST_WR_SEND;
                        end else if (pvr_mem_address[28:23] == 6'h08) begin
                            // Interleaved 0x04xxxxxx 256-bit line: 4 bank-0 words + 4 bank-1 words.
                            req_line       <= pvr_mem_address[22:4];
                            req_tex_word   <= pvr_mem_address[4:2];
                            win_address    <= vram_base + {9'd0, 1'b0, pvr_mem_address[22:5], 4'd0};
                            win_read       <= 1'b1;
                            win_burstcount <= 7'd1;
                            win_byteenable <= 16'hFFFF;
                            state          <= ST_TEX_LO_SEND;
                        end else if (rd_buf_valid && (rd_buf_line == scalar_linear_off[22:4])) begin
                            pvr_mem_rdata <= rd_buf_data[{scalar_linear_off[3:2], 5'b00000} +: 32];
                            pvr_mem_ready <= 1'b1;
                            cache_hits    <= cache_hits + 32'd1;
                            state         <= ST_RESP;
                        end else begin
                            req_line       <= scalar_linear_off[22:4];
                            req_lane       <= scalar_linear_off[3:2];
                            win_address    <= vram_base + {9'd0, scalar_linear_off[22:4], 4'd0};
                            win_read       <= 1'b1;
                            win_burstcount <= 7'd1;
                            win_byteenable <= 16'hFFFF;
                            state          <= ST_RD_SEND;
                        end
                    end
                end

                ST_RD_SEND: begin
                    if (!win_waitrequest) begin
                        win_read <= 1'b0;
                        state    <= ST_RD_WAIT;
                    end
                end

                ST_RD_WAIT: begin
                    if (win_readdatavalid) begin
                        rd_buf_valid  <= 1'b1;
                        rd_buf_line   <= req_line;
                        rd_buf_data   <= win_readdata;
                        pvr_mem_rdata <= win_readdata[{req_lane, 5'b00000} +: 32];
                        pvr_mem_ready <= 1'b1;
                        rd_count      <= rd_count + 32'd1;
                        state         <= ST_RESP;
                    end
                end

                ST_WR_SEND: begin
                    if (!win_waitrequest) begin
                        win_write     <= 1'b0;
                        pvr_mem_ready <= 1'b1;
                        wr_count      <= wr_count + 32'd1;
                        state         <= ST_RESP;
                    end
                end

                ST_TEX_LO_SEND: begin
                    if (!win_waitrequest) begin
                        win_read <= 1'b0;
                        state    <= ST_TEX_LO_WAIT;
                    end
                end

                ST_TEX_LO_WAIT: begin
                    if (win_readdatavalid) begin
                        tex_bank0_data <= win_readdata;
                        win_address    <= vram_base + {9'd0, 1'b1, req_line[22:5], 4'd0};
                        win_read       <= 1'b1;
                        win_burstcount <= 7'd1;
                        win_byteenable <= 16'hFFFF;
                        state          <= ST_TEX_HI_SEND;
                    end
                end

                ST_TEX_HI_SEND: begin
                    if (!win_waitrequest) begin
                        win_read <= 1'b0;
                        state    <= ST_TEX_HI_WAIT;
                    end
                end

                ST_TEX_HI_WAIT: begin
                    if (win_readdatavalid) begin
                        // Re-interleave bank 0 (even words) and bank 1 (odd words).
                        texture_line <= {
                            win_readdata[127:96],   tex_bank0_data[127:96],
                            win_readdata[95:64],    tex_bank0_data[95:64],
                            win_readdata[63:32],    tex_bank0_data[63:32],
                            win_readdata[31:0],     tex_bank0_data[31:0]
                        };
                        pvr_mem_rdata <= req_tex_word[0]
                            ? win_readdata[{req_tex_word[2:1], 5'b00000} +: 32]
                            : tex_bank0_data[{req_tex_word[2:1], 5'b00000} +: 32];
                        pvr_mem_ready <= 1'b1;
                        rd_count      <= rd_count + 32'd2;
                        state         <= ST_RESP;
                    end
                end

                ST_ROW_CAP: begin
                    case (cap_idx)
                        3'd0: begin
                            framebuffer_read_beat <= 2'd1;
                            cap_idx               <= 3'd1;
                        end
                        3'd1: begin
                            row_buf[0]            <= framebuffer_row_beat;
                            framebuffer_read_beat <= 2'd2;
                            cap_idx               <= 3'd2;
                        end
                        3'd2: begin
                            row_buf[1]            <= framebuffer_row_beat;
                            framebuffer_read_beat <= 2'd3;
                            cap_idx               <= 3'd3;
                        end
                        3'd3: begin
                            row_buf[2]       <= framebuffer_row_beat;
                            framebuffer_read <= 1'b0;
                            cap_idx          <= 3'd4;
                        end
                        default: begin
                            row_buf[3]       <= framebuffer_row_beat;
                            pvr_row_inflight <= 1'b1;
                            state            <= ST_ROW_PREP;
                        end
                    endcase
                end

                ST_ROW_PREP: begin
                    beat_be     <= next_be;
                    any_hw_done <= 1'b1;
                    last_beat   <= hw_is_last;
                    cur_off     <= (cur_off + 23'd2) & 23'h7F_FFFE;
                    if (hw_is_last || (cur_off[3:1] == 3'd7)) begin
                        if (rd_buf_valid && (rd_buf_line == cur_off[22:4])) begin
                            rd_buf_valid <= 1'b0;
                        end
                        win_address    <= vram_base + {9'd0, cur_off[22:4], 4'd0};
                        win_write      <= 1'b1;
                        win_burstcount <= 7'd1;
                        win_byteenable <= next_be;
                        win_writedata  <= row_buf[cur_off[5:4]];
                        state          <= ST_ROW_WR;
                    end
                end

                ST_ROW_WR: begin
                    if (!win_waitrequest) begin
                        win_write <= 1'b0;
                        beat_be   <= 16'd0;
                        wr_count  <= wr_count + 32'd1;
                        if (last_beat) begin
                            if (wr_pending_next == 8'd0) begin
                                pvr_row_retire <= 1'b1;
                                row_count      <= row_count + 32'd1;
                                state          <= ST_ROW_RETIRE;
                            end else begin
                                state <= ST_ROW_DRAIN;
                            end
                        end else begin
                            state <= ST_ROW_PREP;
                        end
                    end
                end

                ST_ROW_DRAIN: begin
                    if (wr_pending_next == 8'd0) begin
                        pvr_row_retire <= 1'b1;
                        row_count      <= row_count + 32'd1;
                        state          <= ST_ROW_RETIRE;
                    end
                end

                ST_ROW_RETIRE: begin
                    pvr_row_retire   <= 1'b0;
                    pvr_row_inflight <= 1'b0;
                    state            <= ST_IDLE;
                end

                ST_PAL_RD: begin
                    pvr_mem_rdata <= pal_q;
                    pvr_mem_ready <= 1'b1;
                    state         <= ST_RESP;
                end

                ST_RESP: begin
                    // Allow Holly to observe the 1-cycle pvr_mem_ready pulse and drop pvr_mem_valid.
                    state <= ST_IDLE;
                end

                default: state <= ST_IDLE;
            endcase
        end
    end
endmodule
