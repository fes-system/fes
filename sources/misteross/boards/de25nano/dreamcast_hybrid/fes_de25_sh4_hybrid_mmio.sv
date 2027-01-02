// SPDX-License-Identifier: GPL-3.0-or-later
//
// fes_de25_sh4_hybrid_mmio: DE25 Format-6 AppCore MMIO endpoint (64 KiB @ 0x2002_0000)
// for fes.dreamcast-hybrid Milestone 4 (real Holly PVR/TA + 8 MiB HPS LPDDR4 VRAM).
//
// Wires:
//   - avs      : 64 KiB byte-addressed Avalon-MM slave (readLatency=1)
//   - coh      : 64-byte ACE5-Lite streaming command conduit -> fes_de25_coherent_arena
//   - window   : 64-byte control slave -> fes_de25_hps_window_control (0x10400)
//   - win      : 128-bit Avalon-MM HPS-window master -> f2sdram (8 MiB Dreamcast VRAM)
//   - hold_in  : synchronized ext_hold -> core_hold (gated by exec_reset)
//   - irq      : tied low (doorbells travel coherently over ACE5-Lite)
//
// Internally integrates:
//   - fes_sh4_sq_dma          (autonomous Tier-B coherent-L3 SQ ring drain & IRQ doorbell)
//   - fes_sh4_bram_system     (staged hybrid: fes_sh4_bridge + fes_sh7091 + real Holly PVR/TA)
//   - fes_holly_vram_window   (Holly 32b/256b/row <-> 128b Avalon-MM HPS window + 1-line cache)
//   - fes_de25_hps_window_control
module fes_de25_sh4_hybrid_mmio (
    input  wire         clk,
    input  wire         rst_n,

    // 64 KiB core-private MMIO slave (LWH2F @ 0x2002_0000).
    input  wire [15:0]  avs_address,
    input  wire         avs_read,
    input  wire         avs_write,
    input  wire [31:0]  avs_writedata,
    output wire [31:0]  avs_readdata,
    output wire         avs_waitrequest,

    // fes.fabric.de25-hps-window 1.0 control slave (LWH2F @ 0x10400).
    input  wire [5:0]   window_address,
    input  wire         window_read,
    input  wire         window_write,
    input  wire [3:0]   window_byteenable,
    input  wire [31:0]  window_writedata,
    output wire [31:0]  window_readdata,
    output wire         window_readdatavalid,
    output wire         window_writeresponsevalid,
    output wire [1:0]   window_response,
    output wire         window_waitrequest,

    // 128-bit Avalon-MM HPS-window master -> fes_win_cdc -> f2sdram (8 MiB VRAM).
    output wire [31:0]  win_address,
    output wire [7:0]   win_burstcount,
    output wire         win_read,
    output wire         win_write,
    output wire [15:0]  win_byteenable,
    output wire [127:0] win_writedata,
    input  wire         win_waitrequest,
    input  wire [127:0] win_readdata,
    input  wire         win_readdatavalid,
    input  wire         win_writeresponsevalid,
    input  wire [1:0]   win_response,

    input  wire         ext_hold,
    output wire         core_hold,

    output wire         coh_req_valid,
    output wire         coh_req_write,
    output wire         coh_req_doorbell,
    output wire [31:0]  coh_req_offset,
    input  wire         coh_req_ready,
    input  wire         coh_rsp_valid,
    input  wire         coh_rsp_fault,
    input  wire [3:0]   coh_buf_addr,
    output wire [31:0]  coh_buf_rdata,
    input  wire         coh_buf_we,
    input  wire [31:0]  coh_buf_wdata,
    input  wire         coh_aw_handshake_pulse,

    output wire [15:0]  audio_sample,
    output wire         audio_toggle,

    output wire         irq_out
);
    wire reset = ~rst_n;

    assign avs_waitrequest = 1'b0;
    assign irq_out         = 1'b0;

    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] ext_hold_sync;
    always @(posedge clk or negedge rst_n) begin
        if (!rst_n) ext_hold_sync <= 2'b11;
        else        ext_hold_sync <= {ext_hold_sync[0], ext_hold};
    end
    assign core_hold = ext_hold_sync[1];

    // HPS-window control block (same 100 MHz clk domain as fes_holly_vram_window).
    wire        win_grant_valid;
    wire [31:0] win_grant_base;
    wire        win_fault_clear;
    wire        vram_drained;

    fes_de25_hps_window_control u_win_ctrl (
        .clk_sys            (clk),
        .reset_n            (rst_n),
        .address            (window_address),
        .read               (window_read),
        .write              (window_write),
        .byteenable         (window_byteenable),
        .writedata          (window_writedata),
        .readdata           (window_readdata),
        .readdatavalid      (window_readdatavalid),
        .writeresponsevalid (window_writeresponsevalid),
        .response           (window_response),
        .waitrequest        (window_waitrequest),
        .machine_clk        (clk),
        .machine_reset_n    (rst_n),
        .grant_valid        (win_grant_valid),
        .grant_base         (win_grant_base),
        .fault_clear        (win_fault_clear),
        .machine_drained    (vram_drained),
        .machine_held       (core_hold),
        .fault_port         (3'd0),
        .fault_no_grant     (1'b0),
        .fault_outside      (1'b0)
    );

    // Host MMIO decode:
    //   0x00..0x5F (word 0x00..0x17) -> fes_sh4_sq_dma
    //   0x60..0x6C (word 0x18..0x1B) -> Holly/VRAM telemetry (RO)
    //   0x70       (word 0x1C)       -> REG_AUDIO_PUSH (WO, signed 16-bit PCM @ 48 kHz)
    //   0x74       (word 0x1D)       -> REG_AUDIO_STATUS (RO, FIFO fill level [9:0])
    //   0x78..0x84 (word 0x1E..0x21) -> Holly display registers (RO, VBlank-latched)
    //   0x88       (word 0x22)       -> REG_HOLLY_EVENT (WO, 1-cycle holly_normal_event[21:0] pulse)
    //   0x8C       (word 0x23)       -> REG_HOLLY_EXT_LEVEL (RW, 4-bit holly_external_level)
    //   0x90       (word 0x24)       -> DISP_VBLANK_SEQ (RO, monotonic VBlank counter)
    //   0x94       (word 0x25)       -> DISP_FB_SOF2 (RO, VBlank-latched odd-field base)
    wire mmio_sel       = (avs_address[15:8] == 8'd0) && (avs_address[7:2] <= 6'h17);
    wire telem_sel      = (avs_address[15:8] == 8'd0) && (avs_address[7:2] >= 6'h18) && (avs_address[7:2] <= 6'h1B);
    wire audio_push_sel = (avs_address[15:8] == 8'd0) && (avs_address[7:2] == 6'h1C);
    wire audio_stat_sel = (avs_address[15:8] == 8'd0) && (avs_address[7:2] == 6'h1D);
    wire disp_sel       = (avs_address[15:8] == 8'd0) &&
                          ((avs_address[7:2] >= 6'h1E && avs_address[7:2] <= 6'h21) ||
                           avs_address[7:2] == 6'h23 || avs_address[7:2] == 6'h24 || avs_address[7:2] == 6'h25);
    wire event_sel      = (avs_address[15:8] == 8'd0) && (avs_address[7:2] == 6'h22);
    wire ext_lvl_sel    = (avs_address[15:8] == 8'd0) && (avs_address[7:2] == 6'h23);
    wire mmio_write     = avs_write && mmio_sel;
    wire mmio_read      = avs_read  && mmio_sel;

    // 512-entry 16-bit signed PCM FIFO (100 MHz clk -> 48 kHz held-sample toggle CDC).
    localparam integer AUDIO_DIV_LIMIT = 2083; // 100_000_000 / 48_000 ~= 2083.33
    reg signed [15:0] audio_fifo [0:511];
    reg [9:0]         audio_wr_ptr;
    reg [9:0]         audio_rd_ptr;
    wire [9:0]        audio_level = audio_wr_ptr - audio_rd_ptr;
    reg [11:0]        audio_div;
    (* preserve, dont_merge *) reg [15:0] audio_hold_sample;
    (* preserve, dont_merge *) reg        audio_hold_toggle;
    assign audio_sample = audio_hold_sample;
    assign audio_toggle = audio_hold_toggle;

    wire [31:0] mmio_rdata;
    wire        mmio_rvalid;
    reg         telem_rvalid;
    reg  [31:0] telem_rdata;
    reg         mmio_oob_rvalid;

    wire [31:0] vram_rd_count;
    wire [31:0] vram_wr_count;
    wire [31:0] vram_row_count;
    wire [31:0] vram_cache_hits;
    wire        holly_frame_done;
    wire        holly_scene_fault;
    reg  [29:0] frame_done_count;
    wire [23:0] pvr_fb_read_address;
    wire [31:0] pvr_fb_read_control;
    wire [31:0] pvr_fb_read_size;
    wire [23:0] pvr_border_color;
    wire        pvr_field_number;
    reg  [21:0] appcore_holly_event;
    reg  [3:0]  appcore_holly_ext_level;
    reg  [31:0] vblank_seq;
    reg  [23:0] latch_fb_sof1;
    reg  [23:0] latch_fb_sof2;
    reg  [31:0] latch_fb_ctrl;
    reg  [31:0] latch_fb_size;
    reg  [23:0] latch_border_color;
    reg         latch_field_number;

    always @(posedge clk) begin
        if (reset) begin
            telem_rvalid            <= 1'b0;
            telem_rdata             <= 32'd0;
            mmio_oob_rvalid         <= 1'b0;
            frame_done_count        <= 30'd0;
            appcore_holly_event     <= 22'd0;
            appcore_holly_ext_level <= 4'd0;
            audio_wr_ptr            <= 10'd0;
            audio_rd_ptr            <= 10'd0;
            audio_div               <= 12'd0;
            audio_hold_sample       <= 16'd0;
            audio_hold_toggle       <= 1'b0;
        end else begin
            telem_rvalid        <= avs_read && (telem_sel || audio_stat_sel || disp_sel);
            mmio_oob_rvalid     <= avs_read && !mmio_sel && !telem_sel && !audio_stat_sel && !disp_sel;
            appcore_holly_event <= (avs_write && event_sel) ? avs_writedata[21:0] : 22'd0;
            if (avs_write && ext_lvl_sel)
                appcore_holly_ext_level <= avs_writedata[3:0];
            if (holly_frame_done)
                frame_done_count <= frame_done_count + 30'd1;

            if (avs_write && audio_push_sel && audio_level < 10'd511) begin
                audio_fifo[audio_wr_ptr[8:0]] <= avs_writedata[15:0];
                audio_wr_ptr <= audio_wr_ptr + 10'd1;
            end
            if (audio_div == 12'(AUDIO_DIV_LIMIT - 1)) begin
                audio_div <= 12'd0;
                if (audio_level != 10'd0) begin
                    audio_hold_sample <= audio_fifo[audio_rd_ptr[8:0]];
                    audio_rd_ptr <= audio_rd_ptr + 10'd1;
                end else begin
                    audio_hold_sample <= 16'd0;
                end
                audio_hold_toggle <= ~audio_hold_toggle;
            end else begin
                audio_div <= audio_div + 12'd1;
            end

            if (avs_read && audio_stat_sel) begin
                telem_rdata <= {22'd0, audio_level};
            end else if (avs_read && disp_sel) begin
                case (avs_address[7:2])
                    6'h1E: telem_rdata <= {8'd0, (vblank_seq != 32'd0) ? latch_fb_sof1 : pvr_fb_read_address};
                    6'h1F: telem_rdata <= (vblank_seq != 32'd0) ? latch_fb_ctrl : pvr_fb_read_control;
                    6'h20: telem_rdata <= (vblank_seq != 32'd0) ? latch_fb_size : pvr_fb_read_size;
                    6'h21: telem_rdata <= {7'd0, (vblank_seq != 32'd0) ? latch_field_number : pvr_field_number,
                                                  (vblank_seq != 32'd0) ? latch_border_color : pvr_border_color};
                    6'h23: telem_rdata <= {28'd0, appcore_holly_ext_level};
                    6'h24: telem_rdata <= vblank_seq;
                    default: telem_rdata <= {8'd0, (vblank_seq != 32'd0) ? latch_fb_sof2 : pvr_fb_read_address};
                endcase
            end else if (avs_read && telem_sel) begin
                case (avs_address[7:2])
                    6'h18: telem_rdata <= vram_row_count;
                    6'h19: telem_rdata <= vram_cache_hits;
                    6'h1A: telem_rdata <= vram_rd_count;
                    default: telem_rdata <= {holly_scene_fault, win_grant_valid, frame_done_count};
                endcase
            end
        end
    end

    assign avs_readdata = telem_rvalid ? telem_rdata :
                          (mmio_rvalid && !mmio_oob_rvalid) ? mmio_rdata : 32'd0;

    // Downstream fes_sh4_sq_dma <-> fes_sh4_bridge wires.
    wire        bridge_write;
    wire        bridge_read;
    wire [5:0]  bridge_addr;
    wire [31:0] bridge_wdata;
    wire [31:0] bridge_rdata;
    wire        bridge_rvalid;
    wire [31:0] bridge_status;

    // Holly <-> fes_holly_vram_window wires.
    wire         pvr_mem_valid;
    wire         pvr_mem_write;
    wire         framebuffer_write;
    wire         framebuffer_read;
    wire [1:0]   framebuffer_read_beat;
    wire [127:0] framebuffer_row_beat;
    wire [4:0]   framebuffer_last_lane;
    wire [28:0]  pvr_mem_address;
    wire [3:0]   pvr_mem_mask;
    wire [31:0]  pvr_mem_wdata;
    wire         pvr_mem_ready;
    wire [31:0]  pvr_mem_rdata;
    wire [255:0] texture_line;
    wire         pvr_row_inflight;
    wire         pvr_row_retire;
    wire [6:0]   vram_win_burstcount;
    assign win_burstcount = {1'b0, vram_win_burstcount};

    // External RAM stub (appcore runs SH-4 CPU on Cortex-A76; FPGA handles Holly/VRAM/TMU/INTC).
    wire        ext_mem_valid;
    wire [3:0]  ext_mem_wstrb;
    reg         ext_mem_rvalid;
    reg  [6:0]  pvr_div;
    reg         pvr_ref_tick;
    reg  [20:0] rtc_div;
    reg         rtc_tick;
    reg         periph_tick;
    wire        pvr_vblank;
    reg         prev_pvr_vblank;
    wire [19:0] gpio_out;
    wire [19:0] gpio_oe;
    wire        va0_gpio_pair_low = |(gpio_oe[1:0] & ~gpio_out[1:0]);
    wire [19:0] va0_gpio_in = {18'h3ffff, {2{!va0_gpio_pair_low}}};

    wire vblank_rise = pvr_vblank && !prev_pvr_vblank;
    wire vblank_fall = !pvr_vblank && prev_pvr_vblank;

    always @(posedge clk) begin
        if (reset) begin
            ext_mem_rvalid     <= 1'b0;
            pvr_div            <= 7'd0;
            pvr_ref_tick       <= 1'b0;
            rtc_div            <= 21'd0;
            rtc_tick           <= 1'b0;
            periph_tick        <= 1'b0;
            prev_pvr_vblank    <= 1'b0;
            vblank_seq         <= 32'd0;
            latch_fb_sof1      <= 24'd0;
            latch_fb_sof2      <= 24'd0;
            latch_fb_ctrl      <= 32'd0;
            latch_fb_size      <= 32'd0;
            latch_border_color <= 24'd0;
            latch_field_number <= 1'b0;
        end else begin
            ext_mem_rvalid  <= ext_mem_valid && (ext_mem_wstrb == 4'h0);
            periph_tick     <= ~periph_tick;
            prev_pvr_vblank <= pvr_vblank;

            // Exact 100 MHz -> 27 MHz PVR display reference tick.
            if (pvr_div + 7'd27 >= 7'd100) begin
                pvr_div      <= pvr_div + 7'd27 - 7'd100;
                pvr_ref_tick <= 1'b1;
            end else begin
                pvr_div      <= pvr_div + 7'd27;
                pvr_ref_tick <= 1'b0;
            end

            // Exact 100 MHz -> 32.768 kHz RTC tick (512 / 1_562_500).
            if (rtc_div + 21'd512 >= 21'd1562500) begin
                rtc_div  <= rtc_div + 21'd512 - 21'd1562500;
                rtc_tick <= 1'b1;
            end else begin
                rtc_div  <= rtc_div + 21'd512;
                rtc_tick <= 1'b0;
            end

            // Latch Holly display registers on VBlank edges so perf1 stays VSync-locked.
            if (vblank_rise) begin
                vblank_seq <= vblank_seq + 32'd1;
            end
            if (vblank_rise || vblank_fall) begin
                latch_fb_ctrl      <= pvr_fb_read_control;
                latch_fb_size      <= pvr_fb_read_size;
                latch_border_color <= pvr_border_color;
                latch_field_number <= pvr_field_number;
                if (!pvr_field_number) begin
                    latch_fb_sof1 <= pvr_fb_read_address;
                    if (pvr_fb_read_size[29:20] <= 10'd1)
                        latch_fb_sof2 <= pvr_fb_read_address;
                end else begin
                    latch_fb_sof2 <= pvr_fb_read_address;
                end
            end
        end
    end

    wire unused_ok = &{1'b0, avs_address[1:0], coh_aw_handshake_pulse,
                       win_fault_clear, win_response,
                       vram_wr_count, gpio_out[19:2], gpio_oe[19:2]};

    fes_sh4_sq_dma u_sq_dma (
        .clk              (clk),
        .reset            (reset),
        .mmio_write       (mmio_write),
        .mmio_read        (mmio_read),
        .mmio_addr        (avs_address[7:2]),
        .mmio_wdata       (avs_writedata),
        .mmio_rdata       (mmio_rdata),
        .mmio_rvalid      (mmio_rvalid),
        .bridge_write     (bridge_write),
        .bridge_read      (bridge_read),
        .bridge_addr      (bridge_addr),
        .bridge_wdata     (bridge_wdata),
        .bridge_rdata     (bridge_rdata),
        .bridge_rvalid    (bridge_rvalid),
        .bridge_status    (bridge_status),
        .vblank_pulse     (vblank_rise),
        .ta_done_pulse    (holly_frame_done),
        .coh_req_valid    (coh_req_valid),
        .coh_req_write    (coh_req_write),
        .coh_req_doorbell (coh_req_doorbell),
        .coh_req_offset   (coh_req_offset),
        .coh_req_ready    (coh_req_ready),
        .coh_rsp_valid    (coh_rsp_valid),
        .coh_rsp_fault    (coh_rsp_fault),
        .coh_buf_addr     (coh_buf_addr),
        .coh_buf_rdata    (coh_buf_rdata),
        .coh_buf_we       (coh_buf_we),
        .coh_buf_wdata    (coh_buf_wdata)
    );

    fes_holly_vram_window #(
        .VRAM_OFFSET(32'h0200_0000)
    ) u_vram_win (
        .clk                   (clk),
        .reset                 (reset),
        .grant_valid           (win_grant_valid),
        .grant_base            (win_grant_base),
        .core_hold             (core_hold),
        .drained               (vram_drained),
        .pvr_mem_valid         (pvr_mem_valid),
        .pvr_mem_write         (pvr_mem_write),
        .framebuffer_write     (framebuffer_write),
        .pvr_mem_address       (pvr_mem_address),
        .pvr_mem_mask          (pvr_mem_mask),
        .pvr_mem_wdata         (pvr_mem_wdata),
        .pvr_mem_ready         (pvr_mem_ready),
        .pvr_mem_rdata         (pvr_mem_rdata),
        .texture_line          (texture_line),
        .framebuffer_read      (framebuffer_read),
        .framebuffer_read_beat (framebuffer_read_beat),
        .framebuffer_row_beat  (framebuffer_row_beat),
        .framebuffer_last_lane (framebuffer_last_lane),
        .pvr_row_inflight      (pvr_row_inflight),
        .pvr_row_retire        (pvr_row_retire),
        .win_address           (win_address),
        .win_read              (win_read),
        .win_write             (win_write),
        .win_burstcount        (vram_win_burstcount),
        .win_byteenable        (win_byteenable),
        .win_writedata         (win_writedata),
        .win_waitrequest       (win_waitrequest),
        .win_readdata          (win_readdata),
        .win_readdatavalid     (win_readdatavalid),
        .win_writeresponsevalid(win_writeresponsevalid),
        .rd_count              (vram_rd_count),
        .wr_count              (vram_wr_count),
        .row_count             (vram_row_count),
        .cache_hits            (vram_cache_hits)
    );

    /* verilator lint_off PINCONNECTEMPTY */
    fes_sh4_bram_system #(
        .EXTERNAL_MEMORY(1'b1),
        .INTERNAL_HOLLY(1'b1)
    ) u_sys (
        .clk                       (clk),
        .cpu_clk                   (clk),
        .reset                     (reset),
        .rtc_tick                  (rtc_tick),
        .bus_tick                  (1'b1),
        .watchdog_tick             (periph_tick),
        .peripheral_tick           (periph_tick),
        .ext_mem_valid             (ext_mem_valid),
        .ext_mem_read_line         (),
        .ext_mem_narrow            (),
        .ext_mem_read_aligned      (),
        .ext_mem_held              (),
        .ext_mem_held_addr         (),
        .ext_mem_ready             (1'b1),
        .ext_mem_line_done         (1'b0),
        .ext_mem_rvalid            (ext_mem_rvalid),
        .ext_mem_r_last            (1'b1),
        .ext_mem_pair              (1'b0),
        .ext_mem_first             (32'd0),
        .ext_mem_partner           (32'd0),
        .ext_mem_full              (1'b0),
        .ext_mem_payload           (64'd0),
        .ext_mem_rmask             (),
        .ext_mem_wstrb             (ext_mem_wstrb),
        .ext_mem_addr              (),
        .ext_mem_wdata             (),
        .ext_mem_map               (),
        .ext_mem_preview           (),
        .ext_mem_victim            (),
        .ext_mem_bundle            (),
        .ext_mem_rdata             (32'd0),
        .sci_rxd                   (1'b1),
        .sci_sck                   (1'b1),
        .scif_rxd                  (1'b1),
        .scif_cts_n                (1'b1),
        .scif_tick                 (1'b0),
        .sci_txd                   (),
        .sci_txd_enable            (),
        .sci_sck_out               (),
        .sci_sck_enable            (),
        .scif_txd                  (),
        .scif_txd_enable           (),
        .scif_rts_n                (),
        .gpio_in                   (va0_gpio_in),
        .gpio_out                  (gpio_out),
        .gpio_oe                   (gpio_oe),
        .gpio_pullup               (),
        .ddt_valid                 (1'b0),
        .ddt_kind                  (2'd0),
        .ddt_command               (64'd0),
        .ddt_ready                 (),
        .device_valid              (),
        .device_write              (),
        .device_last               (),
        .device_channel            (),
        .device_mask               (),
        .device_wdata              (),
        .device_ready              (1'b1),
        .device_rdata              (32'd0),
        .pvr_valid                 (),
        .pvr_last                  (),
        .pvr_lmmode                (),
        .pvr_ready                 (1'b1),
        .pvr_address               (),
        .pvr_data                  (),
        .pvr_accept                (),
        .holly_frame_valid         (),
        .holly_frame_accept        (),
        .holly_frame_done          (holly_frame_done),
        .holly_scene_fault         (holly_scene_fault),
        .holly_frame_ready         (1'b1),
        .holly_frame_x             (),
        .holly_primitive_count     (),
        .holly_frame_y             (),
        .holly_frame_color         (),
        .pvr_mem_valid             (pvr_mem_valid),
        .pvr_mem_write             (pvr_mem_write),
        .pvr_mem_pio               (),
        .pvr_mem_last              (),
        .pvr_mem_address           (pvr_mem_address),
        .pvr_mem_mask              (pvr_mem_mask),
        .pvr_mem_wdata             (pvr_mem_wdata),
        .pvr_mem_pack_next         (2'd0),
        .pvr_mem_pack_prefetch     (2'd0),
        .pvr_mem_pack_data         (),
        .pvr_mem_pack_mask         (),
        .pvr_hint_valid            (),
        .pvr_hint_address          (),
        .pvr_hint_taken            (1'b0),
        .pvr_bin_select            (),
        .pvr_texture_select        (),
        .pvr_bin_pending           (1'b0),
        .pvr_bin_done              (1'b0),
        .pvr_bin_unretired         (1'b0),
        .pvr_row_inflight          (pvr_row_inflight),
        .pvr_row_retire            (pvr_row_retire),
        .pvr_mem_ready             (pvr_mem_ready),
        .pvr_mem_rdata             (pvr_mem_rdata),
        .texture_line              (texture_line),
        .pvr_region_offer          (1'b0),
        .pvr_texture_offer         (1'b0),
        .pvr_region_line_tag       (19'd0),
        .pvr_region_line_available (1'b0),
        .pvr_region_snoop          (1'b0),
        .pvr_region_snoop_line     (18'd0),
        .pvr_sdram_config          (),
        .pvr_sdram_refresh         (),
        .pvr_sdram_arb_config      (),
        .pvr_ta_progress           (1'b0),
        .pvr_ta_next_opb           (32'd0),
        .pvr_ta_itp_current        (32'd0),
        .pvr_render_update         (),
        .pvr_render_word           (),
        .pvr_render_data           (),
        .pvr_reference_tick        (pvr_ref_tick),
        .pvr_soft_reset            (),
        .pvr_pixel_tick            (),
        .pvr_hblank                (),
        .pvr_vblank                (pvr_vblank),
        .pvr_hsync                 (),
        .pvr_vsync                 (),
        .pvr_field_number          (pvr_field_number),
        .pvr_raster_x              (),
        .pvr_raster_y              (),
        .pvr_video_start_x         (),
        .pvr_video_start_y         (),
        .pvr_fb_read_control       (pvr_fb_read_control),
        .pvr_fb_read_size          (pvr_fb_read_size),
        .pvr_video_control         (),
        .pvr_scaler_control        (),
        .trace_video_events        (),
        .pvr_fb_read_address       (pvr_fb_read_address),
        .pvr_border_color          (pvr_border_color),
        .holly_normal_event        (appcore_holly_event),
        .holly_external_level      (appcore_holly_ext_level),
        .holly_error_event         (32'd0),
        .dbreq_mask                (),
        .root_bus_split            (),
        .bavl_wait                 (),
        .c2_priority               (),
        .c2_max_burst              (),
        .pvr_dma_trigger           (),
        .g2_dma_trigger            (),
        .maple_tx_valid            (),
        .maple_tx_last             (),
        .maple_cancel              (),
        .maple_tx_ready            (1'b1),
        .maple_port                (),
        .maple_tx_operation        (),
        .maple_tx_data             (),
        .maple_system_control      (),
        .maple_rx_valid            (1'b0),
        .maple_rx_last             (1'b0),
        .maple_rx_ready            (),
        .maple_rx_data             (32'd0),
        .gd_dma_active             (),
        .gd_dma_read               (),
        .gd_dmarq                  (1'b0),
        .gd_rx_valid               (1'b0),
        .gd_tx_ready               (1'b1),
        .gd_task_ready             (1'b1),
        .gd_rx_ready               (),
        .gd_tx_valid               (),
        .gd_rx_data                (32'd0),
        .gd_tx_data                (),
        .g1_config_write           (),
        .g1_config_word            (),
        .g1_config_data            (),
        .g2_hardware_trigger       (4'd0),
        .g2_valid                  (),
        .g2_write                  (),
        .g2_pio                    (),
        .g2_last                   (),
        .g2_channel                (),
        .g2_address                (),
        .g2_mask                   (),
        .g2_wdata                  (),
        .g2_ready                  (1'b1),
        .g2_rdata                  (32'd0),
        .g2_timeout                (5'd0),
        .g2_retire_pending         (1'b0),
        .g2_retired                (1'b0),
        .g2_ds_timeout             (),
        .g2_tr_timeout             (),
        .g2_modem_timeout          (),
        .g2_modem_wait             (),
        .irq_level                 (4'd0),
        .irq_event                 (12'd0),
        .nmi                       (1'b0),
        .nmi_while_blocked         (1'b0),
        .irq_ack                   (),
        .load_we                   (1'b0),
        .load_word_addr            (9'd0),
        .load_data                 (32'd0),
        .frequency_control         (),
        .frequency_change          (),
        .processor_status          (),
        .standby                   (),
        .deep_sleep                (),
        .peripheral_high_z         (),
        .peripheral_pullup         (),
        .retired                   (),
        .retired_pc                (),
        .fault                     (),
        .fault_pc                  (),
        .framebuffer_write         (framebuffer_write),
        .framebuffer_read          (framebuffer_read),
        .framebuffer_read_beat     (framebuffer_read_beat),
        .framebuffer_row_beat      (framebuffer_row_beat),
        .framebuffer_last_lane     (framebuffer_last_lane),
        .trace_render              (),
        .trace_ta                  (),
        .trace_fb_register         (),
        .bridge_write              (bridge_write),
        .bridge_read               (bridge_read),
        .bridge_addr               (bridge_addr),
        .bridge_wdata              (bridge_wdata),
        .bridge_rdata              (bridge_rdata),
        .bridge_rvalid             (bridge_rvalid),
        .bridge_status             (bridge_status),
        .trace_c2dma               ()
    );
    /* verilator lint_on PINCONNECTEMPTY */
endmodule
