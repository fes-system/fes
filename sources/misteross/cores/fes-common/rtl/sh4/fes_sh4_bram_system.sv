// Standalone diagnostic with a 2 KiB unified memory. While reset is asserted,
// the loader can write any word. The CPU owns the port after reset.
module fes_sh4_bram_system #(
    parameter bit STOP_ON_RESET_EXCEPTION = 0,
    parameter bit EXTERNAL_MEMORY = 0,
    parameter bit INTERNAL_HOLLY = 0,
    parameter bit DOUBLE_CPU_CLOCK = 0,
    parameter bit STREAM_WRAM_REFILL = 0,
    parameter bit ONE_HOT_STAGE = 0,
    parameter bit COMBINE_ISP_WRITES = 0,
    parameter logic [31:0] AICA_RTC_POWER_ON_SECONDS = 0
) (
    input  logic        clk, cpu_clk,
    input  logic        reset, rtc_tick,
    input  logic        bus_tick, watchdog_tick, peripheral_tick,
`ifdef FES_DC_GAPC_DIAGNOSTIC
    output logic [6:0] trace_gapk_cpu_roles,
    output logic [1:0] trace_gapk_irq_sources,trace_gapk_w1c,
    output logic trace_gapk_irq_take,trace_gapk_sleep_exit,trace_gapk_bus_phase,
    output logic        trace_ext_cpu_owner, trace_gapk_offer, trace_gapk_push, trace_gapk_ack, trace_gapk_abort,
`endif
    output logic        ext_mem_valid, ext_mem_read_line, ext_mem_narrow, ext_mem_read_aligned,
    output logic        ext_mem_held,
    output logic [23:0] ext_mem_held_addr,
    input  logic        ext_mem_ready, ext_mem_line_done, ext_mem_rvalid, ext_mem_r_last, ext_mem_pair,
    input  logic [31:0] ext_mem_first, ext_mem_partner,
    input  logic ext_mem_full,
    input  logic [63:0] ext_mem_payload,
    output logic [3:0]  ext_mem_rmask, ext_mem_wstrb,
    output logic [31:0] ext_mem_addr, ext_mem_wdata,
    output logic [3:0] ext_mem_map,
    output logic [14:0] ext_mem_preview,
    output logic [223:0] ext_mem_victim,
    output logic ext_mem_bundle,
    input  logic [31:0] ext_mem_rdata,
    input  logic        sci_rxd, sci_sck, scif_rxd, scif_cts_n, scif_tick,
    output logic        sci_txd, sci_txd_enable, sci_sck_out, sci_sck_enable,
    output logic        scif_txd, scif_txd_enable, scif_rts_n,
    input  logic [19:0] gpio_in,
    output logic [19:0] gpio_out, gpio_oe, gpio_pullup,
    input  logic        ddt_valid,
    input  logic [1:0]  ddt_kind,
    input  logic [63:0] ddt_command,
    output logic        ddt_ready,
    output logic        device_valid, device_write, device_last,
    output logic [1:0]  device_channel,
    output logic [3:0]  device_mask,
    output logic [31:0] device_wdata,
    input  logic        device_ready,
    input  logic [31:0] device_rdata,
    output logic        pvr_valid, pvr_last, pvr_lmmode,
    input  logic        pvr_ready,
    output logic [28:0] pvr_address,
    output logic [31:0] pvr_data,
    output logic        pvr_accept,
    output logic        holly_frame_valid, holly_frame_accept, holly_frame_done, holly_scene_fault,
    input  logic        holly_frame_ready,
    output logic [9:0]  holly_frame_x,
    output logic [19:0] holly_primitive_count,
    output logic [8:0]  holly_frame_y,
    output logic [15:0] holly_frame_color,
    output logic        pvr_mem_valid, pvr_mem_write, pvr_mem_pio, pvr_mem_last,
    output logic [28:0] pvr_mem_address,
    output logic [3:0]  pvr_mem_mask,
    output logic [31:0] pvr_mem_wdata,
    input  logic [1:0] pvr_mem_pack_next,
    input  logic [1:0] pvr_mem_pack_prefetch,
    output logic [127:0] pvr_mem_pack_data,
    output logic [15:0] pvr_mem_pack_mask,
    output logic        pvr_hint_valid,
    output logic [28:0] pvr_hint_address,
    input  logic        pvr_hint_taken,
    output logic        pvr_bin_select, pvr_texture_select,
    input  logic        pvr_bin_pending, pvr_bin_done, pvr_bin_unretired,
    input  logic        pvr_row_inflight, pvr_row_retire,
    input  logic        pvr_mem_ready,
    input  logic [31:0] pvr_mem_rdata,
    input  logic [255:0] texture_line,
    input logic pvr_region_offer, pvr_texture_offer,
    input logic [22:4] pvr_region_line_tag,
    input  logic pvr_region_line_available, pvr_region_snoop,
    input  logic [17:0] pvr_region_snoop_line,
    output logic [31:0] pvr_sdram_config, pvr_sdram_refresh, pvr_sdram_arb_config,
    input  logic        pvr_ta_progress,
    input  logic [31:0] pvr_ta_next_opb, pvr_ta_itp_current,
    output logic        pvr_render_update,
    output logic [6:0]  pvr_render_word,
    output logic [31:0] pvr_render_data,
    input  logic        pvr_reference_tick,
    output logic [2:0]  pvr_soft_reset,
    output logic        pvr_pixel_tick, pvr_hblank, pvr_vblank, pvr_hsync, pvr_vsync, pvr_field_number,
    output logic [9:0]  pvr_raster_x, pvr_raster_y, pvr_video_start_x, pvr_video_start_y,
    output logic [31:0] pvr_fb_read_control, pvr_fb_read_size, pvr_video_control, pvr_scaler_control,
    output logic [3:0]  trace_video_events,
    output logic [23:0] pvr_fb_read_address, pvr_border_color,
    input  logic [21:0] holly_normal_event,
    input  logic [3:0]  holly_external_level,
    input  logic [31:0] holly_error_event,
    output logic        dbreq_mask, root_bus_split,
    output logic [4:0]  bavl_wait,
    output logic [3:0]  c2_priority,
    output logic [1:0]  c2_max_burst,
    output logic        pvr_dma_trigger, g2_dma_trigger,
    output logic        maple_tx_valid, maple_tx_last, maple_cancel,
    input  logic        maple_tx_ready,
    output logic [1:0]  maple_port,
    output logic [2:0]  maple_tx_operation,
    output logic [31:0] maple_tx_data, maple_system_control,
    input  logic        maple_rx_valid, maple_rx_last,
    output logic        maple_rx_ready,
    input  logic [31:0] maple_rx_data,
    output logic        gd_dma_active, gd_dma_read,
    input  logic        gd_dmarq, gd_rx_valid, gd_tx_ready, gd_task_ready,
    output logic        gd_rx_ready, gd_tx_valid,
    input  logic [31:0] gd_rx_data,
    output logic [31:0] gd_tx_data,
    output logic [3:0]  g1_config_write,
    output logic [5:0]  g1_config_word,
    output logic [31:0] g1_config_data,
    input  logic [3:0]  g2_hardware_trigger,
    output logic        g2_valid, g2_write, g2_pio, g2_last,
    output logic [1:0]  g2_channel,
    output logic [28:0] g2_address,
    output logic [3:0]  g2_mask,
    output logic [31:0] g2_wdata,
    input  logic        g2_ready,
    input  logic [31:0] g2_rdata,
    input  logic [4:0]  g2_timeout,
    input  logic        g2_retire_pending=1'b0, g2_retired=1'b0,
    output logic [31:0] g2_ds_timeout, g2_tr_timeout,
    output logic [7:0]  g2_modem_timeout, g2_modem_wait,
    input  logic [3:0]  irq_level,
    input  logic [11:0] irq_event,
    input  logic        nmi,
    input  logic        nmi_while_blocked,
    output logic        irq_ack,
    input  logic        load_we,
    input  logic [8:0]  load_word_addr,
    input  logic [31:0] load_data,
    output logic [11:0] frequency_control,
    output logic        frequency_change,
    output logic [1:0]  processor_status,
    output logic        standby, deep_sleep, peripheral_high_z, peripheral_pullup,
    output logic        retired,
    output logic [31:0] retired_pc,
    output logic [3:0]  fault,
    output logic [31:0] fault_pc,
    output logic        framebuffer_write,
    input  logic        framebuffer_read,
    input  logic [1:0]  framebuffer_read_beat,
    output logic [127:0] framebuffer_row_beat,
    output logic [4:0] framebuffer_last_lane,
    output logic [5:0] trace_render,
    output logic [12:0] trace_ta,
    output logic [32:0] trace_fb_register,
    output logic [95:0] trace_c2dma
);
    // The private RAM has no competing master or read side effects.
    logic valid, ready, rvalid, unused_mem_lock, cpu_mem_sq, mem_sq, sq_posted;
    logic cpu_mem_valid, cpu_mem_ready, cpu_ack_ready, cpu_mem_rvalid, routed_rvalid;
    logic cpu_mem_read_line, cpu_line_store, cpu_dma_line, cpu_mem_r_last, cpu_mem_pair;
    logic [31:0] cpu_mem_first;
    logic cpu_mem_full, cpu_wide_slot;
    logic cpu_mem_allow_read, cpu_mem_early, unused_held_line, line_capture;
    logic [63:0] cpu_mem_payload;
    logic [3:0] unused_mem_rmask;
    logic [3:0] cpu_mem_rmask, cpu_mem_wstrb;
    logic [1:0] unused_refresh_irq, unused_sdram_command, unused_dreq_ack, unused_watchdog_reset;
    logic unused_sdram_mode_set, unused_tclk_enable, unused_tclk_output, unused_capture_dma;
    logic [11:0] unused_sdram_mode_address;
    logic [31:0] addr, wdata, rdata, memory_rdata;
    logic unfenced_request, captured_line_offer, cpu_write_ready, cpu_send_ready;
    logic [31:0] cpu_mem_addr, cpu_mem_wdata, cpu_mem_rdata;
    logic [31:0] cpu_line_address, cpu_line_data;
    logic [3:0] wstrb;
    logic c2_selected, c2_rvalid, c2_ddt_valid, c2_busy, c2_device_ready, c2_may_stage;
    logic sys_ddt_ready, sys_device_valid, sys_device_write, sys_device_last, sys_device_unit_done, c2_device;
    logic [1:0] sys_device_channel;
    logic c2_look_valid, c2_look_last;
    logic [31:0] c2_look_data;
    logic [3:0] holly_irq_level;
    logic [11:0] holly_irq_event;
    logic [31:0] c2_rdata;
    logic [31:0] trace_channel2, c2_last_reply;
    logic c2_start_seen, c2_stop_seen, c2_poll_seen, c2_poll_busy, c2_ddt_seen, c2_unit_seen;
    logic c2_start_address, c2_poll;
    logic use_holly_irq;
    logic [28:2] holly_reg_address;
    logic root_selected, root_rvalid, c2_complete, grant_sort, grant_c2, grant_maple;
    logic maple_selected, maple_rvalid, maple_complete, maple_address_error, maple_overrun, maple_command_error;
    logic maple_ddt_valid, maple_device_ready, maple_device, channel0_done;
    logic [63:0] maple_ddt_command, g1_ddt_command, g2_ddt_command, pvr_ddt_command, internal_ddt_command;
    logic pvr_dma_selected, pvr_dma_rvalid, grant_pvr, pvr_ddt_valid, pvr_device, pvr_device_ready;
    logic pvr_pio_selected, pvr_pio_ready, pvr_pio_rvalid, pvr_config_selected, pvr_config_rvalid;
    logic pvr_dma_mem_valid, pvr_dma_mem_write, pvr_dma_mem_last, pvr_dma_mem_ready, peripheral_selected;
    logic [28:0] pvr_dma_mem_address;
    logic pvr_port_valid, pvr_port_write, pvr_port_pio, pvr_port_last, pvr_port_ready;
    logic [28:0] pvr_port_address;
    logic [3:0] pvr_port_mask;
    logic [31:0] pvr_port_wdata;
    logic [31:0] pvr_pio_rdata, pvr_config_rdata, pvr_dma_mem_wdata, pvr_display_rdata;
    logic pvr_display_selected, pvr_display_rvalid, pvr_irq_vblank_in, pvr_irq_vblank_out, pvr_irq_hblank;
    logic [1:0] pvr_fb_read_write;
    assign trace_video_events = {pvr_irq_vblank_out, pvr_irq_vblank_in, pvr_fb_read_write};
    logic [1:0] unused_pvr_channel;
    logic [4:0] unused_pvr_pio_timeout, unused_pvr_dma_timeout;
    logic pvr_complete, pvr_illegal, pvr_overrun, internal_device, routed_device_ready;
    logic [31:0] pvr_register_data, pvr_device_rdata, routed_device_rdata;
    logic g2_selected, g2_rvalid, grant_g2, g2_ddt_valid, g2_device, g2_device_ready;
    logic [31:0] g2_register_data, g2_device_rdata;
    logic [3:0] g2_complete, g2_illegal, g2_overrun;
    logic [4:0] g2_timeout_event, g2_pio_timeout, g2_dma_timeout, g2_fifo_status;
    logic g2_bus_valid, rtc_selected;
    logic [31:0] rtc_rdata, g2_bus_rdata;
    logic g2_pio_write_pending, g2_dma_write_pending;
    logic [3:0] g2_dma_fifo_status;
    logic g2_dma_valid, g2_dma_write, g2_dma_last, g2_dma_ready;
    logic [1:0] g2_dma_channel;
    logic [28:0] g2_dma_address;
    logic [31:0] g2_dma_wdata, g2_pio_rdata;
    logic g2_pio_selected, g2_pio_ready, g2_pio_rvalid;
    logic g1_selected, g1_rvalid, g1_complete, g1_address_error, g1_overrun, g1_rom_error;
    logic grant_g1, g1_ddt_valid, g1_device, g1_device_ready;
    logic [31:0] g1_rdata, g1_device_rdata;
    logic yuv_selected, yuv_rvalid, yuv_complete;
    logic [31:0] yuv_rdata;
    logic [21:0] internal_normal_event;
    logic [21:0] render_events;
    logic pvr_target_ready, ta_progress;
    logic [31:0] ta_next_opb, ta_itp_current;
    logic [31:0] internal_error_event;
    logic holly_ddt_valid;
    logic [31:0] maple_rdata, maple_device_rdata;
    typedef enum logic [2:0] {EXTERNAL_DEVICE, SORT_DEVICE, MAPLE_DEVICE, GD_DEVICE, G2_DEVICE, PVR_DEVICE} channel0_owner_t;
    channel0_owner_t channel0_owner;
    logic [31:0] root_rdata;
    logic sort_selected, sort_rvalid, sort_ddt_valid, unused_sort_busy, sort_device_ready;
    logic sort_device, sort_complete, sort_parameter_error, holly_selected;
    logic [31:0] sort_rdata, sort_pvr_data, c2_pvr_data;
    logic [63:0] sort_ddt_command;
    logic sort_pvr_valid, sort_pvr_last, c2_pvr_valid, c2_pvr_last, c2_pvr_lmmode;
    logic [28:0] c2_pvr_address;
    typedef enum logic [1:0] {PVR_C2, PVR_SORT, PVR_SQ} pvr_source_t;
    pvr_source_t pvr_owner, pvr_source;
    logic pvr_owned, sq_ta_selected, sq_ta_valid;
    logic sq_ingress_ready, sq_sink_valid, sq_sink_last, sq_more, sq_order_block;
    logic [28:0] sq_sink_address;
    logic [31:0] sq_sink_data;
    logic [31:0] sq_read_data, sq_held_data;
    logic sq_read_next;

    // Area 0 mirrors Holly's registers in its upper 32 MiB.
    assign holly_reg_address = {addr[28:26], 1'b0, addr[24:2]};

    always_comb begin
        internal_normal_event = '0;
        internal_normal_event[5:3] = {pvr_irq_hblank, pvr_irq_vblank_out, pvr_irq_vblank_in};
        internal_normal_event[6] = yuv_complete;
        internal_normal_event[11] = pvr_complete;
        internal_normal_event[12] = maple_complete;
        internal_normal_event[14] = g1_complete;
        internal_normal_event[18:15] = g2_complete;
        internal_normal_event[19] = c2_complete;
        internal_normal_event[20] = sort_complete;
        internal_error_event = '0;
        internal_error_event[6] = pvr_illegal;
        internal_error_event[7] = pvr_overrun;
        internal_error_event[8] = maple_address_error;
        internal_error_event[9] = maple_overrun;
        internal_error_event[11] = maple_command_error;
        internal_error_event[12] = g1_address_error;
        internal_error_event[13] = g1_overrun;
        internal_error_event[14] = g1_rom_error;
        for (int i = 0; i < 4; i++) begin
            internal_error_event[15 + 2*i] = g2_illegal[i];
            internal_error_event[16 + 2*i] = g2_overrun[i];
        end
        internal_error_event[27:23] = g2_timeout_event | g2_pio_timeout;
        internal_error_event[28] = sort_parameter_error;
    end

`ifdef FES_DC_GAPC_DIAGNOSTIC
    logic trace_gapk_vblank,trace_gapk_other;
    logic [6:0] trace_gapk_cpu_base;
    logic trace_cpu_pio_send_wait;
    // Use the latched bridge SEND transaction and its endpoint handshake.
    // Upstream valid can already belong to the following CPU request.
    gapc_pio_roles gapc_pio (
        .bridge_send(EXTERNAL_MEMORY && valid), .cpu_owner(trace_cpu_owner), .bridge_sq(mem_sq),
        .g2_selected(g2_pio_selected), .g2_ready(g2_pio_ready),
        .pvr_selected(pvr_pio_selected), .pvr_ready(pvr_pio_ready), .send_wait(trace_cpu_pio_send_wait)
    );
    assign trace_gapk_cpu_roles={trace_gapk_cpu_base[6:2],
        trace_cpu_pio_send_wait || trace_gapk_cpu_base[1],trace_gapk_cpu_base[0]};
`endif
    fes_dreamcast_root_bus root_bus (
`ifdef FES_DC_GAPC_DIAGNOSTIC
        .trace_gapk_vblank,.trace_gapk_other,.trace_gapk_w1c,
`endif
        .clk, .reset, .reg_valid(valid), .reg_address(holly_reg_address), .reg_wstrb(wstrb), .reg_wdata(wdata),
        .reg_selected(root_selected), .reg_rvalid(root_rvalid), .reg_rdata(root_rdata),
        .g2_fifo_status, .normal_event(holly_normal_event | internal_normal_event | render_events),
        .external_level(holly_external_level), .error_event(holly_error_event | internal_error_event),
        .irq_level(holly_irq_level), .irq_event(holly_irq_event),
        .dbreq_mask, .bavl_wait, .c2_priority, .c2_max_burst, .root_bus_split, .pvr_dma_trigger, .g2_dma_trigger
    );

    fes_dreamcast_sort_dma sort_dma (
        .clk, .reset, .reg_valid(valid), .reg_address(holly_reg_address), .reg_wstrb(wstrb), .reg_wdata(wdata),
        .reg_selected(sort_selected), .reg_rvalid(sort_rvalid), .reg_rdata(sort_rdata),
        .busy(unused_sort_busy), .complete(sort_complete), .parameter_error(sort_parameter_error),
        .ddt_valid(sort_ddt_valid), .ddt_ready(sys_ddt_ready && grant_sort),
        .ddt_command(sort_ddt_command), .device_valid(sys_device_valid && sys_device_write && sort_device),
        .device_last(sys_device_last), .device_ready(sort_device_ready), .device_data(device_wdata),
        .pvr_valid(sort_pvr_valid), .pvr_last(sort_pvr_last), .pvr_ready(pvr_source == PVR_SORT && pvr_target_ready),
        .pvr_data(sort_pvr_data)
    );

    fes_dreamcast_maple maple (
        .clk, .reset, .peripheral_tick(EXTERNAL_MEMORY ? peripheral_tick : 1'b1), .vblank(holly_normal_event[4] || pvr_irq_vblank_out),
        .reg_valid(valid), .reg_address(holly_reg_address), .reg_wstrb(wstrb), .reg_wdata(wdata),
        .reg_selected(maple_selected), .reg_rvalid(maple_rvalid), .reg_rdata(maple_rdata),
        .complete(maple_complete), .address_error(maple_address_error), .overrun(maple_overrun),
        .command_error(maple_command_error), .ddt_valid(maple_ddt_valid),
        .ddt_ready(sys_ddt_ready && grant_maple), .ddt_command(maple_ddt_command),
        .device_valid(sys_device_valid && maple_device), .device_write(sys_device_write),
        .device_done(channel0_done && maple_device), .device_ready(maple_device_ready),
        .device_data(device_wdata), .device_rdata(maple_device_rdata),
        .tx_valid(maple_tx_valid), .tx_ready(maple_tx_ready), .tx_last(maple_tx_last),
        .cancel(maple_cancel), .port_number(maple_port), .tx_operation(maple_tx_operation),
        .tx_data(maple_tx_data), .system_control(maple_system_control),
        .rx_valid(maple_rx_valid), .rx_last(maple_rx_last), .rx_ready(maple_rx_ready), .rx_data(maple_rx_data)
    );

    // Only completed task-file writes can interrupt a GD-ROM data
    // phase. The mailbox fences incoming words throughout a PIO access.
    // The early line port can only carry whole WRAM reads or
    // writes. Decode a byte command from the retained scalar payload,
    // keeping the incoming line address out of the DDT grant path.
    wire gd_byte_command = wstrb == 4'b0001 &&
                           ((addr[28:0] == 29'h005f7018 && wdata[2]) ||
                            (addr[28:0] == 29'h005f709c && wdata[7:0] inside {8'h00, 8'h08}));
    // The mailbox is the only external responder to a task-file
    // write. Use its actual response here, ahead of the unrelated
    // WRAM preview and line selection in the shared ready mux.
    // Only the held, external scalar command can own this page.
    // Qualify bit 3 once here so an early WRAM offer cannot feed the
    // drive's DMA request and all four channels' descriptor inputs.
    wire scalar_external = EXTERNAL_MEMORY && unfenced_request &&
                           !holly_selected && !peripheral_selected;
    wire gd_pio_request = scalar_external && addr[28:8] == 21'h005f70;
    wire gd_drive_abort = gd_pio_request && gd_task_ready && gd_byte_command;
`ifdef VERILATOR
    wire checked_abort = ext_mem_valid && ext_mem_ready && ext_mem_wstrb == 4'b0001 &&
                          ((ext_mem_addr[28:0] == 29'h005f7018 && ext_mem_wdata[2]) ||
                           (ext_mem_addr[28:0] == 29'h005f709c && ext_mem_wdata[7:0] inside {8'h00, 8'h08}));
    always_ff @(posedge clk) if (!reset) begin
        if (ext_mem_valid && !line_capture && addr[28:8] == 21'h005f70)
            assert (gd_task_ready == ext_mem_ready);
        assert (gd_pio_request == (ext_mem_valid && ext_mem_addr[28:8] == 21'h005f70));
        assert (gd_pio_request == ext_mem_map[3]);
        assert (gd_drive_abort == checked_abort);
        if (gd_drive_abort) assert (EXTERNAL_MEMORY && !line_capture && unfenced_request);
    end
`endif

    fes_dreamcast_g1 #(.EXTERNAL_ROM(EXTERNAL_MEMORY)) g1 (
        .rom_read_accepted(valid && ready && holly_reg_address[28:21] == 0 && !gd_dma_active && wstrb == 0),
        // The G1 register bank and both ROM windows are disjoint from
        // every ordered SQ destination. Keep the PVR fence off GDEN.
        .clk, .reset, .reg_valid(unfenced_request), .reg_address(holly_reg_address),
        .reg_wstrb(wstrb), .reg_wdata(wdata), .reg_selected(g1_selected), .reg_rvalid(g1_rvalid), .reg_rdata(g1_rdata),
        .complete(g1_complete), .illegal_address(g1_address_error), .overrun(g1_overrun),
        .rom_access_error(g1_rom_error), .ddt_valid(g1_ddt_valid), .ddt_ready(sys_ddt_ready && grant_g1),
        .ddt_command(g1_ddt_command), .device_valid(sys_device_valid && g1_device), .device_write(sys_device_write),
        .device_done(channel0_done && g1_device), .device_ready(g1_device_ready), .device_data(device_wdata),
        .device_rdata(g1_device_rdata), .dma_active(gd_dma_active), .dma_read(gd_dma_read),
        .drive_abort(gd_drive_abort), .dbreq_mask,
        .dmarq(gd_dmarq), .rx_valid(gd_rx_valid), .rx_ready(gd_rx_ready), .rx_data(gd_rx_data),
        .tx_valid(gd_tx_valid), .tx_ready(gd_tx_ready), .tx_data(gd_tx_data),
        .config_write(g1_config_write), .config_word(g1_config_word), .config_data(g1_config_data)
    );

    fes_dreamcast_g2 g2 (
        .clk, .reset, .reg_valid(valid), .reg_address(holly_reg_address), .reg_wstrb(wstrb), .reg_wdata(wdata),
        .reg_selected(g2_selected), .reg_rvalid(g2_rvalid), .reg_rdata(g2_register_data),
        .hardware_trigger(g2_hardware_trigger), .interrupt_trigger(g2_dma_trigger),
        .complete(g2_complete), .illegal_address(g2_illegal), .overrun(g2_overrun), .timeout_event(g2_timeout_event),
        .ddt_valid(g2_ddt_valid), .ddt_ready(sys_ddt_ready && grant_g2), .ddt_command(g2_ddt_command),
        .device_valid(sys_device_valid && g2_device), .device_write(sys_device_write),
        .device_done(channel0_done && g2_device), .device_ready(g2_device_ready), .device_data(device_wdata),
        .device_rdata(g2_device_rdata), .g2_valid(g2_dma_valid), .g2_write(g2_dma_write), .g2_last(g2_dma_last),
        .g2_channel(g2_dma_channel), .g2_address(g2_dma_address), .g2_wdata(g2_dma_wdata),
        .g2_ready(g2_dma_ready), .g2_retire_pending, .g2_retired, .g2_rdata(g2_bus_rdata), .g2_timeout(g2_dma_timeout), .ds_timeout(g2_ds_timeout), .tr_timeout(g2_tr_timeout),
        .modem_timeout(g2_modem_timeout), .modem_wait(g2_modem_wait)
    );

    function automatic logic aica_address(input logic [24:2] address);
        return address[24:15] == 10'h0e0 ||  // AICA registers
               address inside {[23'h1c4000:23'h1c4002]} ||     // AICA RTC
               address[24:23] == 2'b01;     // 2 MiB wave RAM mirrored across 8 MiB
    endfunction

    assign g2_pio_selected = holly_reg_address[28:26] == 0 &&
                             (holly_reg_address[24:11] == 14'h0c00 ||
                              aica_address(holly_reg_address[24:2]) ||
                              holly_reg_address[24]); // Modem or expansion

    // Programmed writes complete at the endpoint. A DMA unit also counts
    // as pending while it holds buffered writes and awaits a G2 grant.
    assign g2_pio_write_pending = g2_pio && g2_bus_valid && g2_write;
    assign g2_dma_write_pending = g2_dma_valid && g2_dma_write;
    assign g2_dma_fifo_status = g2_dma_write_pending ? 4'b0001 << g2_dma_channel : 4'b0;
    assign g2_fifo_status = {g2_pio_write_pending || g2_dma_write_pending,
                             g2_dma_fifo_status | {3'b0, g2_pio_write_pending && aica_address(g2_address[24:2])}};
    fes_aica_rtc #(.POWER_ON_SECONDS(AICA_RTC_POWER_ON_SECONDS)) aica_rtc (
        .clk, .reset, .rtc_tick, .valid(g2_bus_valid), .write(g2_write),
        .address(g2_address[28:2]), .mask(g2_mask), .wdata(g2_wdata),
        .selected(rtc_selected), .rdata(rtc_rdata)
    );
    logic [28:0] g2_bus_address;
    assign g2_address = g2_bus_address[28:23] == 6'd1 ?
                        {8'h04, g2_bus_address[20:0]} : g2_bus_address;
    assign g2_valid = g2_bus_valid && !rtc_selected;
    assign g2_bus_rdata = rtc_selected ? rtc_rdata : g2_rdata;
    fes_dreamcast_peripheral_bus g2_bus (
        .clk, .reset, .mem_valid(valid), .mem_selected(g2_pio_selected), .mem_address(holly_reg_address),
        .mem_rmask(unused_mem_rmask), .mem_wstrb(wstrb), .mem_wdata(wdata), .mem_ready(g2_pio_ready),
        .mem_rvalid(g2_pio_rvalid), .mem_rdata(g2_pio_rdata), .pio_timeout(g2_pio_timeout),
        .dma_valid(g2_dma_valid), .dma_write(g2_dma_write), .dma_last(g2_dma_last),
        .dma_channel(g2_dma_channel), .dma_address(g2_dma_address), .dma_wdata(g2_dma_wdata),
        .dma_ready(g2_dma_ready), .dma_timeout(g2_dma_timeout), .port_valid(g2_bus_valid), .port_write(g2_write),
        .port_pio(g2_pio), .port_last(g2_last), .port_channel(g2_channel), .port_address(g2_bus_address),
        .port_mask(g2_mask), .port_wdata(g2_wdata), .port_ready(rtc_selected || g2_ready), .port_rdata(g2_bus_rdata),
        .port_retire_pending(!rtc_selected && g2_retire_pending), .port_retired(g2_retired),
        .port_timeout(rtc_selected ? 5'd0 : g2_timeout)
    );

    assign pvr_pio_selected = holly_reg_address[28:26] == 1 ||
                              holly_reg_address[28:12] == 17'h005f9 ||
                              holly_reg_address[28:9] == 20'h02fc1;
    fes_dreamcast_peripheral_bus pvr_bus (
        .clk, .reset, .mem_valid(valid), .mem_selected(pvr_pio_selected),
        .mem_address(holly_reg_address[28:26] == 1 ? addr[28:2] : holly_reg_address),
        .mem_rmask(unused_mem_rmask), .mem_wstrb(wstrb), .mem_wdata(wdata), .mem_ready(pvr_pio_ready),
        .mem_rvalid(pvr_pio_rvalid), .mem_rdata(pvr_pio_rdata), .pio_timeout(unused_pvr_pio_timeout),
        .dma_valid(pvr_dma_mem_valid), .dma_write(pvr_dma_mem_write), .dma_last(pvr_dma_mem_last),
        .dma_channel(2'b0), .dma_address(pvr_dma_mem_address), .dma_wdata(pvr_dma_mem_wdata),
        .dma_ready(pvr_dma_mem_ready), .dma_timeout(unused_pvr_dma_timeout), .port_valid(pvr_port_valid),
        .port_write(pvr_port_write), .port_pio(pvr_port_pio), .port_last(pvr_port_last), .port_channel(unused_pvr_channel),
        .port_address(pvr_port_address), .port_mask(pvr_port_mask), .port_wdata(pvr_port_wdata), .port_ready(pvr_port_ready),
        .port_rdata(pvr_mem_rdata), .port_retire_pending(1'b0),.port_retired(1'b0), .port_timeout(5'b0)
    );

    fes_dreamcast_pvr_config pvr_config (
        .clk, .reset, .reg_valid(valid), .reg_address(holly_reg_address), .reg_wstrb(wstrb), .reg_wdata(wdata),
        .reg_selected(pvr_config_selected), .reg_rvalid(pvr_config_rvalid), .reg_rdata(pvr_config_rdata),
        .sdram_config(pvr_sdram_config), .sdram_refresh(pvr_sdram_refresh), .sdram_arb_config(pvr_sdram_arb_config),
        .ta_progress, .ta_next_opb_in(ta_next_opb), .ta_itp_current_in(ta_itp_current),
        .render_update(pvr_render_update), .render_word(pvr_render_word), .render_data(pvr_render_data)
    );

    fes_dreamcast_pvr_display pvr_display (
        .clk, .reset, .reference_tick(pvr_reference_tick), .reg_valid(valid), .reg_address(holly_reg_address),
        .reg_wstrb(wstrb), .reg_wdata(wdata), .reg_selected(pvr_display_selected), .reg_rvalid(pvr_display_rvalid),
        .reg_rdata(pvr_display_rdata), .soft_reset(pvr_soft_reset), .pixel_tick(pvr_pixel_tick),
        .hblank(pvr_hblank), .vblank(pvr_vblank), .hsync(pvr_hsync), .vsync(pvr_vsync), .field_number(pvr_field_number),
        .raster_x(pvr_raster_x), .raster_y(pvr_raster_y), .irq_vblank_in(pvr_irq_vblank_in),
        .irq_vblank_out(pvr_irq_vblank_out), .irq_hblank(pvr_irq_hblank),
        .fb_read_write(pvr_fb_read_write),
        .fb_read_control(pvr_fb_read_control), .fb_read_size(pvr_fb_read_size), .video_control(pvr_video_control),
        .scaler_control(pvr_scaler_control), .fb_read_address(pvr_fb_read_address), .border_color(pvr_border_color),
        .video_start_x(pvr_video_start_x), .video_start_y(pvr_video_start_y)
    );

    fes_dreamcast_pvr_dma pvr_dma (
        .clk, .reset, .reg_valid(valid), .reg_address(holly_reg_address), .reg_wstrb(wstrb), .reg_wdata(wdata),
        .reg_selected(pvr_dma_selected), .reg_rvalid(pvr_dma_rvalid), .reg_rdata(pvr_register_data),
        .interrupt_trigger(pvr_dma_trigger), .complete(pvr_complete), .illegal_address(pvr_illegal), .overrun(pvr_overrun),
        .ddt_valid(pvr_ddt_valid), .ddt_ready(sys_ddt_ready && grant_pvr), .ddt_command(pvr_ddt_command),
        .device_valid(sys_device_valid && pvr_device), .device_write(sys_device_write),
        .device_done(channel0_done && pvr_device), .device_ready(pvr_device_ready), .device_data(device_wdata),
        .device_rdata(pvr_device_rdata), .pvr_mem_valid(pvr_dma_mem_valid), .pvr_mem_write(pvr_dma_mem_write),
        .pvr_mem_last(pvr_dma_mem_last), .pvr_mem_address(pvr_dma_mem_address), .pvr_mem_wdata(pvr_dma_mem_wdata),
        .pvr_mem_ready(pvr_dma_mem_ready), .pvr_mem_rdata
    );

`ifdef FES_DC_LEAN_TELEMETRY
    wire c2_ta_launch, c2_ta_final_offer;
`endif
    // Every C2 register is ordered. Test the queue fence directly so a
    // stop on this beat need not wait for unrelated device decodes.
    logic sq_pending;
    wire c2_reg_valid = unfenced_request && !sq_pending;
`ifdef VERILATOR
    always @(posedge clk) if (!reset && c2_selected)
        assert (c2_reg_valid == valid);
`endif
    fes_dreamcast_c2dma c2dma (
        .clk, .reset,
        .reg_valid(c2_reg_valid), .reg_address(holly_reg_address), .reg_wstrb(wstrb), .reg_wdata(wdata), .reg_selected(c2_selected), .reg_rvalid(c2_rvalid), .reg_rdata(c2_rdata),
        .ddt_valid(c2_ddt_valid), .ddt_ready(sys_ddt_ready && grant_c2),
        .device_valid(sys_device_valid && sys_device_write && c2_device),
        .device_last(sys_device_last), .device_ready(c2_device_ready), .device_wdata,
        .busy(c2_busy), .may_stage(c2_may_stage), .pvr_valid(c2_pvr_valid), .pvr_last(c2_pvr_last), .pvr_lmmode(c2_pvr_lmmode),
        .pvr_ready(pvr_source == PVR_C2 && pvr_target_ready), .pvr_address(c2_pvr_address), .pvr_data(c2_pvr_data),
        .complete(c2_complete)
`ifdef FES_DC_LEAN_TELEMETRY
        , .trace_ta_launch(c2_ta_launch), .trace_ta_final_offer(c2_ta_final_offer)
`endif
    );

    assign c2_device = c2_busy && sys_device_channel == 2;
    assign sort_device = channel0_owner == SORT_DEVICE && sys_device_channel == 0;
    assign maple_device = channel0_owner == MAPLE_DEVICE && sys_device_channel == 0;
    assign g1_device = channel0_owner == GD_DEVICE && sys_device_channel == 0;
    assign g2_device = channel0_owner == G2_DEVICE && sys_device_channel == 0;
    assign pvr_device = channel0_owner == PVR_DEVICE && sys_device_channel == 0;
    assign channel0_done = sys_device_unit_done && sys_device_channel == 0;
    // The same channel services the internal devices. Keep the selected
    // endpoint until its read or write has retired, including during a stop.
    always_ff @(posedge clk)
        if (reset || channel0_done)
            channel0_owner <= EXTERNAL_DEVICE;
        else if (sys_ddt_ready && holly_ddt_valid)
            channel0_owner <= grant_sort ? SORT_DEVICE : grant_maple ? MAPLE_DEVICE : grant_g1 ? GD_DEVICE : grant_g2 ? G2_DEVICE : PVR_DEVICE;

    assign grant_sort = !dbreq_mask && sort_ddt_valid;
    assign grant_maple = !dbreq_mask && maple_ddt_valid && !sort_ddt_valid;
    assign grant_g1 = !dbreq_mask && g1_ddt_valid && !sort_ddt_valid && !maple_ddt_valid;
    assign grant_g2 = !dbreq_mask && g2_ddt_valid && !(sort_ddt_valid || maple_ddt_valid || g1_ddt_valid);
    assign grant_pvr = !dbreq_mask && pvr_ddt_valid && !(sort_ddt_valid || maple_ddt_valid || g1_ddt_valid || g2_ddt_valid);
    // Channel zero wins if any unmasked source is requesting. Its
    // priority encoder selects the command independently of channel two.
    assign holly_ddt_valid = !dbreq_mask &&
                             (sort_ddt_valid || maple_ddt_valid || g1_ddt_valid || g2_ddt_valid || pvr_ddt_valid);
    assign grant_c2 = !dbreq_mask && c2_ddt_valid && !holly_ddt_valid;
    assign ddt_ready = sys_ddt_ready && !(grant_c2 || holly_ddt_valid);
    assign internal_ddt_command = ({64{grant_sort}} & sort_ddt_command) |
                                  ({64{grant_maple}} & maple_ddt_command) |
                                  ({64{grant_g1}} & g1_ddt_command) | ({64{grant_g2}} & g2_ddt_command) |
                                  ({64{grant_pvr}} & pvr_ddt_command);
    assign internal_device = c2_device || sort_device || maple_device || g1_device || g2_device || pvr_device;
    assign device_valid = sys_device_valid && !internal_device;
    assign routed_device_ready = (sort_device && sort_device_ready) || (c2_device && c2_device_ready) ||
                                 (maple_device && maple_device_ready) || (g1_device && g1_device_ready) ||
                                 (g2_device && g2_device_ready) || (pvr_device && pvr_device_ready) ||
                                 (!internal_device && device_ready);
    assign routed_device_rdata = ({32{maple_device}} & maple_device_rdata) | ({32{g1_device}} & g1_device_rdata) |
                                 ({32{g2_device}} & g2_device_rdata) | ({32{pvr_device}} & pvr_device_rdata) |
                                 ({32{!internal_device}} & device_rdata);
    assign holly_selected = root_selected || c2_selected || sort_selected || maple_selected ||
                            g1_selected || g2_selected || pvr_dma_selected || pvr_config_selected || pvr_display_selected || yuv_selected;

    // Hold the selected source through stalls and to the end of its TA unit.
    assign sq_ta_selected = mem_sq && addr[28:23] inside {6'h20, 6'h24};
    // A grant to the posted path commits all eight words. Watchdog reset
    // preserves its remaining beats and the partially staged destination.
    wire abort_sq = (|unused_watchdog_reset) && !sq_posted;
`ifdef FES_DC_LEAN_TELEMETRY
    wire sq_full;
`endif
    if (EXTERNAL_MEMORY && INTERNAL_HOLLY) begin : staged_sq
        // Prevent a subsequent CPU command (including SOFTRESET, STARTRENDER,
        // TA list init, DMA kick or VRAM PIO) from passing an accepted packet.
        wire ordered_access = yuv_selected || pvr_config_selected || pvr_display_selected || pvr_pio_selected ||
                              c2_selected || sort_selected || pvr_dma_selected || root_selected;
        // Expose the fence for both the committed queue and a partial tail.
        assign sq_order_block = sq_pending && ordered_access;
        wire [1:0] source;
        assign pvr_source = pvr_source_t'(source);
        assign sq_sink_data = sq_read_next ? sq_held_data : sq_read_data;
        fes_dreamcast_sq_stage slot (
            .clk, .reset, .abort_partial(abort_sq), .ta_reset(pvr_soft_reset[0]),
            .in_valid(sq_ta_valid), .in_ready(sq_ingress_ready), .in_line(cpu_mem_addr[28:5]), .in_data(cpu_mem_wdata),
            .existing_owned(pvr_owned), .existing_owner(pvr_owner), .sort_offer(sort_pvr_valid), .selected_source(source),
            .ordered_access(1'b1), .order_block(sq_pending),
`ifdef FES_DC_LEAN_TELEMETRY
            .trace_full(sq_full),
`endif
            .out_valid(sq_sink_valid), .out_last(sq_sink_last), .out_more(sq_more), .out_address(sq_sink_address),
            .read_next(sq_read_next), .read_data(sq_read_data), .out_ready(pvr_source == PVR_SQ && pvr_target_ready)
        );
    end else begin : legacy_sq
        wire unused_sq_prefetch = &{1'b0, sq_read_data, sq_held_data, sq_read_next};
        assign pvr_source = pvr_owned ? pvr_owner : sort_pvr_valid ? PVR_SORT :
                            sq_ta_valid ? PVR_SQ : PVR_C2;
        assign sq_pending = 0;
        assign sq_order_block = 0;
`ifdef FES_DC_LEAN_TELEMETRY
        assign sq_full = 1'b0;
`endif
        assign sq_sink_valid = sq_ta_valid;
        assign sq_more = 1'b0;
        assign sq_sink_last = &addr[4:2];
        assign sq_sink_address = addr[28:0];
        assign sq_sink_data = wdata;
        assign sq_read_data = 0;
        assign sq_ingress_ready = pvr_source == PVR_SQ && pvr_target_ready;
    end
    always_comb begin
        case (pvr_source)
            PVR_SQ: begin
                pvr_valid = sq_sink_valid;
                pvr_last = sq_sink_last;
                pvr_data = sq_sink_data;
                pvr_address = sq_sink_address;
            end
            PVR_SORT: begin
                pvr_valid = sort_pvr_valid;
                pvr_last = sort_pvr_last;
                pvr_data = sort_pvr_data;
                pvr_address = 29'h1000_0000;
            end
            default: begin
                pvr_valid = c2_pvr_valid;
                pvr_last = c2_pvr_last;
                pvr_data = c2_pvr_data;
                pvr_address = c2_pvr_address;
            end
        endcase
    end
    assign pvr_lmmode = pvr_source == PVR_C2 && c2_pvr_lmmode;
    assign pvr_accept = pvr_valid && pvr_target_ready;

`ifdef FES_DC_LEAN_TELEMETRY
    wire [4:0] pt_trace;
    wire [2:0] sq_block_reason;
    wire [12:0] overlap_trace;
    wire [1:0] region_port_trace;
    logic c2_final_seen;
    always_ff @(posedge clk) begin
        if (reset || c2_ta_launch)
            c2_final_seen <= 0;
        else if (c2_ta_final_offer)
            c2_final_seen <= 1;
    end
`endif
    if (INTERNAL_HOLLY) begin : renderer
        logic ta_selected, direct_selected, renderer_ready, renderer_progress;
        logic frame_begin, frame_end, pixel_ready;
        logic writer_valid, writer_ready, select_writer, select_texture;
        logic select_port, select_direct, direct_ready;
        logic texture_valid, texture_ready, texture_half_offset;
        logic [28:0] texture_address;
        logic texture_write, texture_invalidate;
        logic [24:2] texture_write_word;
        logic [28:0] writer_address;
        logic [1:0] discard_parity;
        logic [1:0] writer_trim;
        logic [23:0] frame_rgb;
        logic [4:0] completed_lists;
        logic [19:0] submitted_primitives;
        logic scene_valid, scene_write, scene_granted;
        // The adapter captures the write only after AW and the final W.
        // Release the grant, but not the strip or list, at that point.
        wire select_scene = scene_granted && !pvr_bin_done;
        assign pvr_bin_select = select_scene && scene_valid;
        assign pvr_texture_select = select_texture;
        logic [22:0] scene_address;
        logic [31:0] scene_wdata;
        logic [15:0] scene_pack_mask;
        logic [23:0] next_opb, itp;
        logic [3:0] render_context;
        // SQ and sort both submit TA packets. Only channel 2 supplies a
        // direct texture upload, including its aperture, address and data.
        assign ta_selected = pvr_source != PVR_C2 || c2_pvr_address[28:23] inside {6'h20, 6'h24};
        assign direct_selected = pvr_source == PVR_C2 && c2_pvr_address[28:23] inside {6'h22, 6'h23, 6'h26, 6'h27};
        // Capture the TA request before its wide packet decoder. The bus
        // owner holds its beat until the decoder actually accepts it.
        // Both mirrors of the YUV FIFO lack bit 24, like the TA FIFO.
        // Share direct writes so conversion uses the normal snoop and VRAM arbitration.
        wire yuv_fifo = pvr_source == PVR_C2 && c2_pvr_address[28:23] inside {6'h21,6'h25};
        logic yuv_ready, yuv_write;
        logic [22:2] yuv_address;
        logic [31:0] yuv_data;
        fes_dreamcast_yuv converter (
            .clk, .reset, .reg_valid(valid), .reg_address(holly_reg_address),
            .reg_wstrb(wstrb), .reg_wdata(wdata), .reg_selected(yuv_selected),
            .reg_rvalid(yuv_rvalid), .reg_rdata(yuv_rdata),
            .in_valid(c2_pvr_valid && yuv_fifo), .in_data(c2_pvr_data), .in_ready(yuv_ready),
            .out_valid(yuv_write), .out_address(yuv_address), .out_data(yuv_data),
            .out_ready(direct_ready && yuv_write), .complete(yuv_complete)
        );
        logic ta_pending, ta_last_word;
        logic [31:0] ta_word;
        // With a fully committed SQ packet, the current word already
        // lives in ta_word. Prefetch within that same slot. Never skip
        // the initial owner selection, a stalled word or the final grant.
        assign sq_read_next = EXTERNAL_MEMORY && ta_pending && pvr_owned &&
                              pvr_owner == PVR_SQ && !sq_sink_last;
        assign sq_held_data = ta_word;
        wire replace_sq = sq_read_next && renderer_ready && sq_sink_valid;
        // Only a previously captured, granted C2 TA beat may replace
        // itself, and only on its actual acceptance by the renderer.
        // Leave the first beat and the inter-unit boundary unchanged.
        wire ahead_c2 = EXTERNAL_MEMORY && ta_pending && pvr_owned &&
                        pvr_owner == PVR_C2 && c2_look_valid;
        wire replace_c2 = ahead_c2 && c2_pvr_valid && renderer_ready;
        wire capture_ta = (!ta_pending && pvr_valid && ta_selected) || replace_sq || replace_c2;
`ifdef VERILATOR
        assert property (@(posedge clk) disable iff(reset || pvr_soft_reset[0])
            replace_c2 |-> ta_selected && pvr_valid && pvr_accept && pvr_source == PVR_C2 &&
            c2_device && routed_device_ready && !pvr_last && !ta_last_word);
        assert property (@(posedge clk) disable iff(reset || pvr_soft_reset[0])
            replace_c2 |=> ta_pending && pvr_owned && pvr_source == PVR_C2 &&
            c2_pvr_valid && {ta_word,ta_last_word} == {c2_pvr_data,c2_pvr_last});
        assert property (@(posedge clk) disable iff(reset || pvr_soft_reset[0])
            replace_sq |-> pvr_valid && pvr_accept && pvr_source == PVR_SQ && !pvr_last && !ta_last_word);
        assert property (@(posedge clk) disable iff(reset || pvr_soft_reset[0])
            ta_pending && !renderer_ready |=> ta_pending && $stable({ta_word,ta_last_word}));
        assert property (@(posedge clk) disable iff(reset || pvr_soft_reset[0])
            ta_pending && ta_selected && pvr_valid |-> {ta_word,ta_last_word} == {pvr_data,pvr_last});
`endif
`ifdef FES_DC_LEAN_TELEMETRY
        wire pt_eol_accept;
        wire [2:0] profile_raster;
        wire profile_region_port;
        assign region_port_trace = {select_scene && profile_region_port, profile_region_port};
        wire [2:0] profile_bin;
        // Subdivide the previous full-slot binner bucket. Code six
        // includes all remaining causes of offered SQ backpressure.
        assign sq_block_reason = EXTERNAL_MEMORY && !reset && !abort_sq && !pvr_soft_reset[0] &&
                                 pvr_source != PVR_C2 && pvr_source != PVR_SORT &&
                                 sq_full && ta_pending ? profile_bin : 3'd6;
        assign overlap_trace = {profile_raster, completed_lists,
                                c2_ta_launch, c2_ta_final_offer && !c2_final_seen,
                                trace_bin[2], (trace_bin[3] || trace_bin[4]), ta_pending && renderer_ready};
        // The capture pulse timestamps the pending beat before decoder
        // backpressure. The decoder later classifies that same beat.
        assign pt_trace = {pvr_source, trace_bin[1], pt_eol_accept, capture_ta};
`endif
        always_ff @(posedge clk) begin
            if (reset || pvr_soft_reset[0] || (ta_pending && renderer_ready && !replace_sq && !replace_c2)) begin
                ta_pending <= 0;
            end else if (capture_ta) begin
                ta_pending <= 1;
            end
            // Only a pending beat is visible. The data holds until acceptance.
            if (capture_ta) begin
                ta_last_word <= ahead_c2 ? c2_look_last : sq_read_next ? sq_sink_address[4:2] == 3'd6 : pvr_last;
                ta_word <= ahead_c2 ? c2_look_data : EXTERNAL_MEMORY && pvr_source == PVR_SQ ? sq_read_data : pvr_data;
            end
        end
        assign pvr_target_ready = ta_selected ? (ta_pending && renderer_ready) :
                                  direct_selected ? direct_ready : yuv_fifo ? yuv_ready : pvr_ready;
        assign render_events = {completed_lists[4], 10'b0, completed_lists[3:0], 4'b0,
                                {3{holly_frame_done}}};
        // Publish the TA allocation cursors on parameter or OPB allocation.
        assign ta_progress = pvr_ta_progress || renderer_progress;
        assign ta_next_opb = pvr_ta_progress ? pvr_ta_next_opb : {8'd0,next_opb};
        assign ta_itp_current = pvr_ta_progress ? pvr_ta_itp_current : {8'd0,itp};
        assign holly_frame_accept = holly_frame_valid && pixel_ready && holly_frame_ready;

        // Register the winner before driving the shared port. Each client
        // holds its payload through the ready edge. A waiting CPU request
        // cannot change another client's address or completion enable.
        wire port_granted = select_port || select_direct || select_writer || select_texture || select_scene;
        // A PIO palette store updates a separate aperture. It may take an
        // empty port ahead of a fresh row, never ahead of an issued write.
        // PIO releases on completion, so a held row owns the next grant.
        wire palette_store = pvr_port_pio && pvr_port_write && pvr_port_address[28:12] == 17'h005f9;
        wire grant_port = !pvr_bin_pending && !port_granted && pvr_port_valid &&
                          (!writer_valid || palette_store);
        wire direct_request = (c2_pvr_valid && direct_selected) || yuv_write;
        wire [28:0] direct_address = yuv_write ? {6'h08,yuv_address,2'b0} :
                                     {5'h04 + 5'(c2_pvr_lmmode),c2_pvr_address[23:0]};
        wire [31:0] direct_data = yuv_write ? yuv_data : c2_pvr_data;
        wire grant_scene = !pvr_bin_done && !port_granted && !texture_valid && scene_valid &&
                           (pvr_bin_pending || (!writer_valid && !pvr_port_valid && !direct_request));
        wire port_valid = (select_port && pvr_port_valid) || (select_direct && direct_request) ||
                          (select_writer && writer_valid) || (select_texture && texture_valid) ||
                          (select_scene && scene_valid);
        logic port_open;
        logic [4:0] port_bank;
        logic port_fog;
        wire port_done = port_open && pvr_mem_ready;
        // The bank affects memory-slave selection, snoop launch and
        // completion. Capture it on the existing grant edge so those cones
        // do not fan out from the DMA's running address.
        always_ff @(posedge clk) if (!reset && grant_port) begin
            port_bank <= pvr_port_address[28:24];
            port_fog <= pvr_port_address[28:9] == 20'h02fc1;
        end
        always_ff @(posedge clk) begin
            if (reset)
                {select_port,select_direct,select_writer,select_texture,scene_granted} <= 0;
            else if (!port_granted) begin
                if (pvr_bin_pending) begin
                    scene_granted <= grant_scene;
                    select_texture <= texture_valid;
                end else if (grant_port) select_port <= 1;
                else if (writer_valid) select_writer <= 1;
                else if (direct_request) select_direct <= 1;
                else if (texture_valid) select_texture <= 1;
                else if (grant_scene) scene_granted <= 1;
            end else if (!port_valid || port_done || (select_writer && pvr_row_inflight))
                {select_port,select_direct,select_writer,select_texture,scene_granted} <= 0;
        end
        assign pvr_mem_write = (select_scene && scene_write) || select_writer || select_direct ||
                               (select_port && pvr_port_write);
        assign pvr_mem_pio = select_port && pvr_port_pio;
        assign pvr_mem_last = select_scene || select_writer || select_texture ||
                              (select_direct && (yuv_write || c2_pvr_last)) || (select_port && pvr_port_last);
        assign pvr_mem_address = ({29{select_scene}} & {6'h0a,scene_address}) |
                                 ({29{select_writer}} & writer_address) |
                                 ({29{select_texture}} & texture_address) |
                                 ({29{select_direct}} & direct_address) |
                                 ({29{select_port}} & {port_bank,pvr_port_address[23:0]});
        assign pvr_mem_mask = {4{select_scene || select_texture || select_direct}} |
                              ({4{select_port}} & pvr_port_mask) |
                              {2'b0, {2{select_writer}} & writer_trim};
        // A texture read never uses the scalar write payload. While a
        // packed scene write is waiting, advertise its last byte address
        // there with the nonzero pack mask. Only packed data goes to W.
        // The scene port retains the request up to pvr_bin_done.
        wire packed_behind_read = select_texture && !texture_write &&
            scene_valid && scene_write && !pvr_bin_done && (|scene_pack_mask);
        assign pvr_mem_wdata = ({32{select_scene}} & scene_wdata) |
                               ({32{packed_behind_read}} & {9'b0,scene_address}) |
                               ({32{select_direct}} & direct_data) | ({32{select_port}} & pvr_port_wdata);
        assign pvr_mem_pack_mask = scene_pack_mask & {16{(select_scene && scene_write) || packed_behind_read}};
        assign framebuffer_write = select_writer && writer_valid;
        assign writer_ready = pvr_row_retire;
        logic second_valid;
        logic [28:0] second_address;
        // The writer is still the sole granted client. During its
        // occupation, only an independent tag hit can release a texture
        // demand. No secondary hint is consumed in that mode.
        // When the texture port is idle, a waiting scene read may
        // claim the same disjoint row lookup. Map it to the physical
        // 64-bit aperture and mark it as a word request.
        wire send_scene = !texture_valid && scene_valid && !scene_write &&
                          !pvr_bin_pending && !pvr_bin_done && scene_address[1:0]==0;
        wire [28:0] peer_word = {6'h0a,scene_address[21:2],scene_address[22],2'd0};
        // Row demands retain their original tag check and grant. The
        // sampler's other port offers speculative lines only. Admit at
        // most one per tick and let the adapter take or drop it next
        // tick. A dropped hint never acknowledges a texture demand.
        logic hint_pending;
        logic [22:5] hint_line;
        wire queue_hint = !reset && !pvr_soft_reset[1] && !framebuffer_write && !texture_write;
        always_ff @(posedge clk) begin
            hint_pending <= queue_hint && second_valid && !texture_invalidate;
            if (second_valid) hint_line <= second_address[22:5];
        end
        assign pvr_hint_valid = framebuffer_write ?
            ((texture_valid && !texture_write) || send_scene) :
            (hint_pending && !reset && !pvr_soft_reset[1] && !texture_write);
        assign pvr_hint_address = framebuffer_write ?
            (send_scene ? peer_word : texture_address) : {6'h08,hint_line,5'b0};
`ifdef VERILATOR
        assert property (@(posedge clk) disable iff (reset)
            queue_hint && second_valid |-> second_address[28:23]==6'h08 && second_address[4:0]==0);
        assert property (@(posedge clk) disable iff (reset)
            !framebuffer_write && pvr_hint_valid |-> $past(queue_hint && second_valid &&
                !texture_invalidate) && pvr_hint_address==$past(second_address));
`endif
        wire resident_scene = framebuffer_write && send_scene && pvr_hint_taken;
        wire resident_texture = framebuffer_write && !send_scene && pvr_hint_taken;
        assign texture_ready = (select_texture && port_done) || resident_texture;
`ifdef VERILATOR
        assert property (@(posedge clk) disable iff(reset)
            resident_scene |-> select_writer && writer_valid && !port_done &&
              !texture_valid && !select_scene && scene_valid && !scene_write &&
              !pvr_bin_done && !pvr_bin_pending && scene_address[1:0]==0 &&
              scene_address[21:7]!=writer_address[21:7] &&
              scene_address[21:7]!=(writer_address[21:7]+15'd1));
        assert property (@(posedge clk) disable iff(reset)
            resident_texture |-> select_writer && writer_valid && !port_done &&
              !select_texture && texture_valid && texture_address[28:23]==6'h08 &&
              (!pvr_texture_offer || (pvr_region_line_tag[21:4]==texture_address[22:5])) && !texture_write && texture_address[22:8]!=writer_address[21:7] &&
              texture_address[22:8]!=(writer_address[21:7]+15'd1));
`endif
`ifdef VERILATOR
        assert property (@(posedge clk) disable iff (reset)
            pvr_bin_pending |-> !select_direct && !select_port && (!select_writer || pvr_row_inflight));
        assert property (@(posedge clk) disable iff(reset)
            pvr_row_inflight |-> writer_valid && !framebuffer_read &&
               !(select_writer && pvr_mem_ready));
        assert property (@(posedge clk) disable iff(reset)
            pvr_row_retire |-> pvr_row_inflight && writer_valid);
        assert property (@(posedge clk) disable iff(reset)
            select_writer && writer_valid |-> !port_done);
        assert property (@(posedge clk) disable iff (reset)
            pvr_bin_done |-> scene_valid && scene_write && !select_scene && pvr_bin_pending);
`endif
        assign direct_ready = select_direct && port_done;
        assign pvr_port_ready = select_port && port_done;

        // Stage a cache snoop before issuing a write to either VRAM aperture.
        // With the port held for the write, an invalidated line cannot refill
        // until that write retires. Unrelated hits and all reads keep their
        // original timing, and no cache decoder is driven by the live bus.
        wire snooped_write = pvr_mem_write && (pvr_mem_address[28:24] inside {5'h04, 5'h05});
        logic snoop_armed;
        assign port_open = !snooped_write || snoop_armed;
        assign pvr_mem_valid = port_valid && port_open;
        // Eight pixels in the linear aperture occupy one physical
        // 256-bit line. An unaligned 32-pixel row can span five such lines.
        wire [4:0] writer_first_lane = writer_address[5:1];
        wire writer_split = framebuffer_last_lane < writer_first_lane;
        wire [2:0] writer_span = select_writer ?
            {writer_split, framebuffer_last_lane[4:3]} - {1'b0, writer_first_lane[4:3]} : 3'd0;
        logic [2:0] texture_write_span;
        wire [1:0] scene_first = |scene_pack_mask[3:0] ? 0 :
                                 |scene_pack_mask[7:4] ? 1 :
                                 |scene_pack_mask[11:8] ? 2 : scene_address[5:4];
        logic opb_row_crosses_page;
        // The row writer may become ready during a different grant.
        // Match the source tag to the same edge as the snoop address.
        logic single_word_grant;
        always_ff @(posedge clk) single_word_grant <= select_port || select_direct;
        always_ff @(posedge clk) begin
            texture_write <= 0;
            if (reset)
                snoop_armed <= 0;
            else if (grant_scene && scene_write) begin
                // The scene payload is already registered. Launch its snoop
                // with the grant so the memory port can issue on the next edge.
                snoop_armed <= 1;
                texture_write <= 1;
                // Invalidate every physical line between first and last.
                texture_write_word <= {2'b10,scene_address[22:6],scene_first,scene_address[3:2]};
                texture_write_span <= {1'b0,scene_address[5:4]} - {1'b0,scene_first};
                opb_row_crosses_page <= 0;
            end else if (!port_valid || port_done)
                snoop_armed <= 0;
            else if (!snoop_armed && snooped_write) begin
                snoop_armed <= 1;
                texture_write <= 1;
                texture_write_word <= pvr_mem_address[24:2];
                texture_write_span <= writer_span;
                opb_row_crosses_page <= select_writer && writer_split && (&writer_address[19:6]);
            end
        end
        // The binner uses 1 MiB pages in the linear (0x05) aperture. In
        // the interleaved (0x04) aperture, address bit 2 selects the 4 MiB bank.
        // The grant stays put until after this pre-write snoop. Scene writes
        // are the binner's own, while both halves of a split framebuffer row
        // can overwrite software's object lists.
        wire [2:0] opb_page = texture_write_word[24] ? texture_write_word[22:20] :
                              {texture_write_word[2], texture_write_word[22:21]};
`ifdef VERILATOR
        assert property (@(posedge clk) disable iff (reset)
            texture_write |-> single_word_grant == (select_port || select_direct));
        assert property (@(posedge clk) disable iff (reset)
            texture_write && single_word_grant |-> !select_writer && !select_scene &&
              texture_write_span == 0 && !opb_row_crosses_page);
        assert property (@(posedge clk) disable iff (reset)
            texture_write && (select_writer || select_scene) |-> !single_word_grant);
`endif
        wire [7:0] opb_first_page = 8'b1 << opb_page;
        wire [7:0] opb_row_next_page = opb_row_crosses_page ? {opb_first_page[6:0], opb_first_page[7]} : 8'b0;
        wire raw_write_request = pvr_source == PVR_C2 && c2_pvr_valid &&
                                     !ta_selected && !direct_selected && !yuv_fifo;
`ifdef VERILATOR
            assert property (@(posedge clk) disable iff (reset)
                raw_write_request == (pvr_valid && !ta_selected && !direct_selected && !yuv_fifo));
`endif
        wire [7:0] opb_external_write_pages = {8{raw_write_request}} |
            ({8{texture_write && !select_scene}} & (opb_first_page | opb_row_next_page));
`ifdef VERILATOR
        wire [4:0] row_pixel_delta = framebuffer_last_lane - writer_first_lane;
        wire [2:0] row_last_page = 3'((writer_address[22:0] + {17'b0, row_pixel_delta, 1'b0}) >> 20);
        assert property (@(posedge clk) disable iff (reset)
            texture_write && select_writer |-> opb_external_write_pages[writer_address[22:20]] &&
                                                opb_external_write_pages[row_last_page]);
        assert property (@(posedge clk) disable iff (reset)
            texture_write && select_scene && !raw_write_request |-> opb_external_write_pages == 0);
        assert property (@(posedge clk) disable iff (reset)
            select_port && port_valid |-> port_bank == pvr_port_address[28:24] &&
                port_fog == (pvr_port_address[28:9] == 20'h02fc1));
        assert property (@(posedge clk) disable iff (reset)
            grant_scene && scene_write |=> select_scene && pvr_mem_valid && texture_write);
        assert property (@(posedge clk) disable iff (reset)
            $rose(pvr_mem_valid && snooped_write) |-> texture_write);
        assert property (@(posedge clk) disable iff (reset)
            texture_write && port_valid |-> (pvr_mem_valid && snooped_write &&
                (select_scene ?
                 (texture_write_word == {pvr_mem_address[24:6],scene_first,pvr_mem_address[3:2]} &&
                  {1'b0,scene_first} + texture_write_span == {1'b0,pvr_mem_address[5:4]}) :
                 (texture_write_word == pvr_mem_address[24:2] && texture_write_span == writer_span))));
`endif
        // An internal C2 upload has already snooped its addressed line
        // before issue, including VRAM mirrors. Retain the conservative
        // global flush, but don't feed shared-port READY into the sampler's
        // combinational hit handshake. External raw writes have their own
        // completion signal and no connection to that shared port.
        logic direct_flush;
        always_ff @(posedge clk)
            direct_flush <= !reset && direct_request && direct_ready;
        assign texture_invalidate = direct_flush || (raw_write_request && pvr_ready);

        always_ff @(posedge clk) begin
            if (reset) texture_half_offset <= 1;
            else if (pvr_render_update && pvr_render_word == 7'h20)
                texture_half_offset <= pvr_render_data[2];
        end

        always_ff @(posedge clk) begin
            if (reset) begin
                render_context <= 0;
                holly_primitive_count <= 0;
            end else begin
                if (frame_begin)
                    holly_primitive_count <= submitted_primitives;
                if (pvr_render_update) begin
                    if (pvr_render_word == 7'h08)
                        render_context <= pvr_render_data[23:20];
                end
            end
        end

        // Mirror accepted root-bus writes (including DMA) without contending
        // with guest readback. Preserve partial writes on both RAMs.
        logic [3:0] palette_wstrb;
        logic [9:0] palette_word;
        logic [31:0] palette_data;
        logic [1:0] fog_wstrb;
        logic [6:0] fog_word;
        logic [15:0] fog_data;
        always_ff @(posedge clk) begin
            palette_wstrb <= !reset && select_port && port_done && pvr_port_write &&
                             pvr_mem_address[28:12] == 17'h005f9 ? pvr_port_mask : '0;
            palette_word <= pvr_mem_address[11:2];
            palette_data <= pvr_mem_wdata;
            fog_wstrb <= !reset && select_port && port_done && pvr_port_write && port_fog ?
                         pvr_port_mask[1:0] : 2'b0;
            fog_word <= pvr_mem_address[8:2];
            fog_data <= pvr_mem_wdata[15:0];
        end
        logic dividing;
        logic [4:0] trace_bin;
        logic [12:0] ta_events;
        // The profiler does not drive TA or raster control. Stage the event
        // pulses as a group before they fan into the board trace counters.
        always_ff @(posedge clk) begin
            ta_events <= reset ? '0 : {completed_lists, c2_complete &&
                          (c2_pvr_address[28:23] inside {6'h20, 6'h24}),
                          pvr_soft_reset[0], ta_pending && renderer_ready && ta_last_word,
                          trace_bin};
        end
        assign trace_ta = ta_events;
        // Same Holly-clock register transaction that the framebuffer consumes.
        assign trace_fb_register = {pvr_render_update, pvr_render_word, pvr_render_data[24:0]};
        assign trace_render = {frame_end, dividing, texture_valid && !texture_ready,
                               writer_valid && !writer_ready, holly_frame_done, frame_begin};
        fes_holly_frame #(.MODIFIER_VOLUMES(1'b1), .CAPTION_ENABLE(1'b1),
                          .CAPTION_VQ_ENABLE(1'b1), .DIRECT_PROJECTED_MIP(1'b1),
                          .PROJECTED_VQ64_MIP(1'b1), .COMBINE_ISP_WRITES(COMBINE_ISP_WRITES)) frame (
            .perspective_dividing(dividing),
            .clk, .reset, .ta_reset(pvr_soft_reset[0]), .isp_reset(pvr_soft_reset[1]),
            .discard_parity, .single_word_grant, .row_pending(writer_valid), .bin_unretired(pvr_bin_unretired),
            .list_init(pvr_render_update && pvr_render_word == 7'h51),
            .render_context,
            .start(pvr_render_update && pvr_render_word == 7'h05),
            .ta_valid(ta_pending), .ta_last(ta_last_word),
            .ta_may_stage(EXTERNAL_MEMORY && ta_pending && pvr_owned &&
                          ((pvr_owner == PVR_C2 && (ta_last_word || c2_look_valid) &&
                            c2_pvr_valid && c2_may_stage) ||
                           // A further committed SQ packet keeps MMIO and
                           // reset commands behind this staged TA body.
                           (pvr_owner == PVR_SQ && sq_sink_valid && (!ta_last_word || sq_more))) &&
                          ta_selected && !holly_scene_fault && !pvr_soft_reset[0]),
            .ta_ready(renderer_ready), .ta_data(ta_word), .list_done(completed_lists),
`ifdef FES_DC_LEAN_TELEMETRY
            .pt_eol_accept, .profile_raster, .profile_bin, .profile_region_port,
`endif
            .parameter_progress(renderer_progress), .next_opb, .itp,
            .reg_valid(pvr_render_update), .reg_word(pvr_render_word), .reg_data(pvr_render_data),
            .palette_wstrb, .palette_word, .palette_data,
            .fog_table_wstrb(fog_wstrb), .fog_table_word(fog_word), .fog_table_data(fog_data),
            .scene_valid, .scene_write, .scene_address, .scene_wdata, .opb_external_write_pages,
            .scene_pack_next(pvr_mem_pack_next), .scene_pack_prefetch(pvr_mem_pack_prefetch),
            .scene_pack_data(pvr_mem_pack_data), .scene_pack_mask,
            .scene_ready(pvr_bin_done || (select_scene && port_done)), .scene_read_hit(resident_scene),
            .scene_rdata(pvr_mem_rdata),
            .region_line_available(pvr_region_line_available), .region_snoop(pvr_region_snoop), .region_offer(pvr_region_offer), .texture_offer(pvr_texture_offer && !resident_texture), .region_line_tag(pvr_region_line_tag),
            .region_snoop_line(pvr_region_snoop_line),
            .primitive_count(submitted_primitives), .fault(holly_scene_fault), .trace_bin,
            .frame_begin, .frame_valid(holly_frame_valid), .frame_done(frame_end),
            .texture_half_offset, .texture_invalidate, .texture_write, .texture_write_word, .texture_write_span,
            .dual_enable(1'b1), .second_ready(queue_hint),
            .second_valid, .second_address,
            .texture_valid, .texture_ready, .texture_address, .texture_data(texture_line),
            .frame_ready(pixel_ready && holly_frame_ready), .frame_x(holly_frame_x),
            .frame_y(holly_frame_y), .frame_color(holly_frame_color), .frame_rgb
        );

        fes_holly_framebuffer framebuffer (
            .clk, .reset, .isp_reset(pvr_soft_reset[1]),
            .reg_valid(pvr_render_update), .reg_word(pvr_render_word), .reg_data(pvr_render_data[25:0]),
            .discard_parity, .scaler_control(pvr_scaler_control[18:0]),
            .frame_begin, .frame_end, .frame_done(holly_frame_done),
            .pixel_valid(holly_frame_valid && holly_frame_ready), .pixel_ready,
            .pixel_x(holly_frame_x), .pixel_y(holly_frame_y), .pixel_color(holly_frame_color), .pixel_rgb(frame_rgb), .write_trim(writer_trim),
            .write_valid(writer_valid), .write_ready(writer_ready), .write_address(writer_address),
            .write_last_lane(framebuffer_last_lane), .write_read(framebuffer_read),
            .write_read_beat(framebuffer_read_beat), .write_beat(framebuffer_row_beat)
        );
    end else begin : external_renderer
        assign {yuv_selected,yuv_rvalid,yuv_rdata,yuv_complete} = '0;
        wire unused_texture_line = &{1'b0, COMBINE_ISP_WRITES, texture_line, pvr_region_line_available,
                                     sq_more, pvr_mem_pack_next, pvr_mem_pack_prefetch, c2_may_stage, c2_look_valid, c2_look_last, c2_look_data,
                                     pvr_region_snoop, pvr_region_snoop_line,
                                     pvr_row_inflight, pvr_row_retire, pvr_region_offer, pvr_texture_offer, pvr_region_line_tag,
                                     framebuffer_read, framebuffer_read_beat};
        assign {framebuffer_write, framebuffer_last_lane, framebuffer_row_beat} = 0;
        assign trace_render = 0;
`ifdef FES_DC_LEAN_TELEMETRY
        assign overlap_trace = 0;
        assign region_port_trace = '0;
`endif
        assign trace_ta = 0;
        assign trace_fb_register = 0;
        logic unused_frame_ready;
        assign unused_frame_ready = holly_frame_ready;
        assign pvr_target_ready = pvr_ready;
        assign render_events = 0;
        assign ta_progress = pvr_ta_progress;
        assign ta_next_opb = pvr_ta_next_opb;
        assign ta_itp_current = pvr_ta_itp_current;
        assign {pvr_mem_valid, pvr_mem_write, pvr_mem_pio, pvr_mem_last,
                pvr_mem_address, pvr_mem_mask, pvr_mem_wdata} =
               {pvr_port_valid, pvr_port_write, pvr_port_pio, pvr_port_last,
                pvr_port_address, pvr_port_mask, pvr_port_wdata};
        assign pvr_port_ready = pvr_mem_ready;
        assign {pvr_bin_select, pvr_texture_select, pvr_hint_valid, pvr_hint_address} = '0;
        assign sq_read_next = 0;
        assign sq_held_data = 0;
        assign {pvr_mem_pack_data, pvr_mem_pack_mask} = '0;
        assign {holly_frame_valid, holly_frame_accept, holly_frame_done, holly_scene_fault, holly_frame_x,
                holly_primitive_count, holly_frame_y, holly_frame_color} = '0;
    end

    always_ff @(posedge clk)
        if (reset) begin
            pvr_owned <= 0;
            pvr_owner <= PVR_C2;
        end else if (pvr_valid) begin
            pvr_owned <= !(pvr_target_ready && pvr_last);
            pvr_owner <= pvr_source;
        end
    assign device_channel = sys_device_channel;
    assign device_write = sys_device_write;
    assign device_last = sys_device_last;
    assign use_holly_irq = holly_irq_level > irq_level;

`ifdef FES_DC_GAPC_DIAGNOSTIC
    logic trace_cpu_owner, trace_gap_cpu_abort;
    assign trace_ext_cpu_owner = ext_mem_valid && trace_cpu_owner;
`endif
`ifdef FES_DC_LEAN_TELEMETRY
`ifdef FES_DC_PLAYABLE
    wire [14:0] retire_sample;
    wire [15:0] retire_fields = {retired, retire_sample};
`else
    wire [15:0] retire_fields = 16'b0;
`endif
    wire [31:0] mvc_pc;
    wire [1:0] mvc_gate;
    wire [7:0] soul_cpu_samples;
    wire [1:0] soul_posted_samples;
    wire [5:0] soul_cpu_details;
`endif
    fes_sh7091 #(
        .RESET_PC(EXTERNAL_MEMORY ? 32'ha000_0000 : 32'b0),
        .RESET_CCR(EXTERNAL_MEMORY ? 16'b0 : 16'h0103),
        .DOUBLE_CPU_CLOCK(DOUBLE_CPU_CLOCK), .STOP_ON_RESET_EXCEPTION(STOP_ON_RESET_EXCEPTION),
        .ONE_HOT_STAGE(ONE_HOT_STAGE), .STREAM_WRAM_REFILL(EXTERNAL_MEMORY && STREAM_WRAM_REFILL),
        .POST_TA_SQ(EXTERNAL_MEMORY && INTERNAL_HOLLY)
    ) system_cpu (
`ifdef FES_DC_GAPC_DIAGNOSTIC
        .trace_gapk_cpu_base,.trace_gapk_irq_take,.trace_gapk_sleep_exit,.trace_gapk_bus_phase,
        .trace_gapk_holly_irq_sources(use_holly_irq ? {trace_gapk_vblank,trace_gapk_other} : 2'b0),
        .trace_gapk_cpu_irq_sources(trace_gapk_irq_sources),
`endif
        .clk, .cpu_clk, .reset, .bus_tick(EXTERNAL_MEMORY ? bus_tick : 1'b1),
        .watchdog_tick(EXTERNAL_MEMORY ? watchdog_tick : 1'b1), .watchdog_reset(unused_watchdog_reset),
        .peripheral_tick(EXTERNAL_MEMORY ? peripheral_tick : 1'b1), .rtc_tick, .tclk(1'b0),
        .sci_rxd, .sci_sck, .sci_txd, .sci_txd_enable, .sci_sck_out, .sci_sck_enable,
        .scif_rxd, .scif_cts_n, .scif_tick, .scif_txd, .scif_txd_enable, .scif_rts_n,
        .frequency_control, .frequency_change, .processor_status,
        .standby, .deep_sleep, .peripheral_high_z, .peripheral_pullup,
        .gpio_in, .gpio_out, .gpio_oe, .gpio_pullup,
        .capture_ack(1'b0), .dreq_n(2'b11), .dreq_ack(unused_dreq_ack), .tclk_output_enable(unused_tclk_enable), .tclk_output(unused_tclk_output), .capture_dma(unused_capture_dma),
        .irq_level(use_holly_irq ? holly_irq_level : irq_level), .irq_event(use_holly_irq ? holly_irq_event : irq_event), .nmi, .nmi_while_blocked, .irq_ack,
        .ddt_valid(holly_ddt_valid || grant_c2 || ddt_valid),
        .ddt_kind(holly_ddt_valid ? 2'd0 : grant_c2 ? 2'd2 : ddt_kind),
        .ddt_command(holly_ddt_valid ? internal_ddt_command : ddt_command),
        .ddt_ready(sys_ddt_ready), .device_valid(sys_device_valid), .device_write(sys_device_write),
        .device_last(sys_device_last), .device_unit_done(sys_device_unit_done), .device_channel(sys_device_channel), .device_mask,
        .device_wdata, .device_ready(routed_device_ready), .device_rdata(routed_device_rdata),
        .c2_look_valid, .c2_look_last, .c2_look_data,
`ifdef FES_DC_GAPC_DIAGNOSTIC
        .trace_cpu_owner, .trace_gap_cpu_abort,
`endif
        .mem_valid(cpu_mem_valid), .mem_lock(unused_mem_lock), .mem_sq(cpu_mem_sq), .sq_posted,
        .mem_read_line(cpu_mem_read_line), .mem_line_store(cpu_line_store), .mem_dma_line(cpu_dma_line), .mem_r_last(cpu_mem_r_last),
        .mem_allow_read(cpu_mem_allow_read), .mem_early(cpu_mem_early), .mem_held_line(unused_held_line),
        .cpu_line_address, .cpu_line_data,
        .mem_rmask(cpu_mem_rmask), .mem_ready(cpu_ack_ready), .mem_post_ready(cpu_write_ready), .mem_send_ready(cpu_send_ready),
        .mem_addr(cpu_mem_addr), .mem_wstrb(cpu_mem_wstrb), .mem_wdata(cpu_mem_wdata), .mem_victim(ext_mem_victim), .mem_preview(ext_mem_preview),
        .mem_rvalid(cpu_mem_rvalid), .mem_rdata(cpu_mem_rdata), .mem_pair(cpu_mem_pair), .mem_first(cpu_mem_first),
        .mem_full(cpu_mem_full), .mem_payload(cpu_mem_payload), .cpu_wide_slot,
        .refresh_irq(unused_refresh_irq), .sdram_command(unused_sdram_command),
        .sdram_mode_set(unused_sdram_mode_set), .sdram_mode_address(unused_sdram_mode_address),
`ifdef FES_DC_LEAN_TELEMETRY
`ifdef FES_DC_PLAYABLE
        .retire_sample,
`endif
        .mvc_pc, .mvc_gate, .soul_cpu_samples, .soul_posted_samples, .soul_cpu_details,
`endif
        .retired, .retired_pc, .fault, .fault_pc, .trace_channel2
    );

    assign peripheral_selected = g2_pio_selected || pvr_pio_selected || sq_ta_selected;
`ifdef FES_DC_GAPC_DIAGNOSTIC
    // External memory board path only. No observation feeds ingress/READY.
    assign trace_gapk_offer = EXTERNAL_MEMORY && INTERNAL_HOLLY && sq_ta_valid;
    assign trace_gapk_push = trace_gapk_offer && sq_ingress_ready;
    assign trace_gapk_ack = EXTERNAL_MEMORY && INTERNAL_HOLLY && cpu_mem_ready &&
                           cpu_mem_valid && trace_cpu_owner && sq_posted;
    assign trace_gapk_abort = trace_gap_cpu_abort || (|pvr_soft_reset);
`endif
    // Every ordered SQ destination is already selected by Holly or a
    // peripheral. Keep the queue fence on internal accesses only.
    // A held line and a scalar grant are both known before the last
    // CPU half-cycle. Keep that decision off the new line's path.
    (* keep = "true" *) wire prior_offer = captured_line_offer ||
        (unfenced_request && !holly_selected && !peripheral_selected);
    assign ext_mem_valid = EXTERNAL_MEMORY && (cpu_mem_early || prior_offer);
    // Present the selected payload throughout CAPTURE. A miss or
    // stall samples the same bytes into the held SEND request.
    // CAPTURE offers only aligned CPU lines in the WRAM aperture.
    // The full address held for SEND still covers scalars and DMA.
`ifdef FES_DC_WRAM_WRITE_GATHER
    // The CPU has already registered the direction separately. A captured
    // refill starts at word zero and a packed victim uses word seven.
    // Scalars and DMA keep the full registered offset through SEND.
    wire [4:0] capture_offset = {{3{cpu_line_store}},2'b00};
`else
    wire [4:0] capture_offset = {cpu_line_address[4:2],2'b00};
`endif
    wire [31:0] capture_addr = {cpu_line_address[31:29],3'b011,cpu_line_address[25:5],capture_offset};
    assign ext_mem_addr = EXTERNAL_MEMORY ? (line_capture ? capture_addr : addr) : 0;
    // The early grant is confined to the WRAM aperture. Flash commands
    // and reads alongside a background burst use the SEND address only.
    assign ext_mem_held = !line_capture;
    assign ext_mem_held_addr = EXTERNAL_MEMORY ? addr[23:0] : 24'b0;
`ifdef VERILATOR
    always @(posedge clk) if (!reset && ext_mem_valid) begin
        if (ext_mem_held) begin
            assert (ext_mem_held_addr==ext_mem_addr[23:0]);
        end
        else assert (ext_mem_read_line && ext_mem_map==4'b0001);
    end
`endif
    // The early line port can address work RAM only. Decode devices
    // from the captured scalar address before choosing the owner.
    wire [2:0] scalar_map = {addr[28:17] == 12'h010,
                             addr[28:21] == 0, addr[28:26] == 3'b011};
    assign ext_mem_map = {gd_pio_request, !EXTERNAL_MEMORY ? 3'b010 :
                                         line_capture ? 3'b001 : scalar_map};
`ifdef VERILATOR
    always @(posedge clk) if (!reset && ext_mem_valid) begin
        assert (ext_mem_map == {ext_mem_addr[28:8] == 21'h005f70,
                                ext_mem_addr[28:17] == 12'h010,
                                ext_mem_addr[28:21] == 0,
                                ext_mem_addr[28:26] == 3'b011});
    end
`endif
    assign ext_mem_rmask = EXTERNAL_MEMORY ? (line_capture ? cpu_mem_rmask : unused_mem_rmask) : 0;
    // The only requests offered in CAPTURE are tagged CPU lines.
    // Scalars and DMA enter SEND with their checked masks registered.
    assign ext_mem_wstrb = EXTERNAL_MEMORY ? (line_capture ? {4{cpu_line_store}} : wstrb) : 0;
    // Check word or line alignment before selecting live or held requests.
    // In CAPTURE the gathered victim has all strobes high and the refill
    // starts at zero. SEND can still carry any CPU, SQ or DMA address.
    (* keep = "true" *) wire held_read_aligned = wstrb == 0 &&
        addr[1:0] == 0 && (!ext_mem_read_line || addr[4:2] == 0);
`ifdef FES_DC_WRAM_WRITE_GATHER
    wire capture_read_aligned = !cpu_line_store;
`else
    wire capture_read_aligned = !cpu_line_store &&
        (!ext_mem_read_line || capture_offset == 0);
`endif
    assign ext_mem_read_aligned = !EXTERNAL_MEMORY ||
        (line_capture ? capture_read_aligned : held_read_aligned);
`ifdef VERILATOR
    always @(posedge clk) if (!reset)
        assert (ext_mem_read_aligned == (ext_mem_wstrb == 0 &&
                ext_mem_addr[1:0] == 0 && (!ext_mem_read_line || ext_mem_addr[4:2] == 0)));
`endif
`ifdef VERILATOR
    assert property (@(posedge clk) disable iff (reset)
        ext_mem_valid && line_capture |-> cpu_line_address[4:0]==capture_offset);
`ifdef FES_DC_WRAM_WRITE_GATHER
    assert property (@(posedge clk) disable iff (reset)
        ext_mem_valid && line_capture |-> capture_offset=={{3{cpu_line_address[4]}},2'b00});
    assert property (@(posedge clk) disable iff (reset)
        ext_mem_valid && line_capture |-> cpu_line_address[4:2] == {3{cpu_line_address[4]}});
`endif
    assert property (@(posedge clk) disable iff (reset)
        ext_mem_valid && line_capture |-> cpu_mem_read_line && !cpu_dma_line &&
            cpu_mem_wstrb == ext_mem_wstrb && cpu_mem_addr == ext_mem_addr &&
            cpu_line_address == cpu_mem_addr && cpu_mem_wdata == ext_mem_wdata);
`endif
    assign ext_mem_wdata = EXTERNAL_MEMORY ? (line_capture ? cpu_line_data : wdata) : 0;
    // A streaming internal SH-4 collects every Area 3 SQ packet on
    // the same port as a dirty line. No serial prefix reaches WRAM.
    localparam bit PACKED_SQ =
`ifdef FES_DC_WRAM_WRITE_GATHER
`ifdef FES_DC_WRAM_SQ_GATHER
        EXTERNAL_MEMORY && INTERNAL_HOLLY && STREAM_WRAM_REFILL;
`else
        0;
`endif
`else
        0;
`endif
    assign ext_mem_bundle = ext_mem_read_line && (PACKED_SQ || !(line_capture ? cpu_mem_sq : mem_sq)) && ext_mem_wstrb == 4'hf;
`ifdef VERILATOR
    always @(posedge clk) if (!reset && PACKED_SQ) begin
        if (cpu_mem_valid && cpu_mem_sq) assert (cpu_mem_addr[28:26] != 3'b011);
        if (cpu_mem_valid && cpu_dma_line) assert (cpu_mem_wstrb == 0 && !cpu_mem_sq);
        if (valid && ext_mem_bundle)
            assert (!mem_sq && !ext_mem_narrow && addr[4:0] == 5'h1c);
    end
`endif
    assign ready = (!sq_order_block || sq_ta_valid) &&
                   ((sq_ta_valid && sq_ingress_ready) ||
                    (g2_pio_selected && g2_pio_ready) || (pvr_pio_selected && pvr_pio_ready) ||
                    (!peripheral_selected && (holly_selected || !EXTERNAL_MEMORY || ext_mem_ready)));
    assign routed_rvalid = rvalid || c2_rvalid || sort_rvalid || root_rvalid || maple_rvalid ||
                           g1_rvalid || g2_rvalid || pvr_dma_rvalid || g2_pio_rvalid ||
                           pvr_pio_rvalid || pvr_config_rvalid || pvr_display_rvalid || yuv_rvalid;
    assign rdata = ({32{root_rvalid}} & root_rdata) | ({32{sort_rvalid}} & sort_rdata) |
                   ({32{c2_rvalid}} & c2_rdata) | ({32{maple_rvalid}} & maple_rdata) |
                   ({32{g1_rvalid}} & g1_rdata) | ({32{g2_rvalid}} & g2_register_data) |
                   ({32{pvr_dma_rvalid}} & pvr_register_data) | ({32{g2_pio_rvalid}} & g2_pio_rdata) |
                   ({32{pvr_pio_rvalid}} & pvr_pio_rdata) | ({32{pvr_config_rvalid}} & pvr_config_rdata) |
                   ({32{pvr_display_rvalid}} & pvr_display_rdata) | ({32{yuv_rvalid}} & yuv_rdata) |
                   ({32{rvalid}} & memory_rdata);

    // SB_C2DST is internal to Holly and does not appear on the external trace.
    // After the read is accepted, keep the same OR-combined reply the CPU sees.
    assign c2_start_address = holly_reg_address == 27'h017da02;
`ifdef FES_DC_LEAN_TELEMETRY
    wire mvc_clear = valid && wstrb == 4'hf && holly_reg_address == 27'h017da40;
    wire [1:0] mvc_code = !mvc_clear ? 0 :
        wdata == 32'h7 ? 2'd1 : wdata == 32'h200000 ? 2'd2 : wdata == 32'h8 ? 2'd3 : 2'd0;
    wire soul_c2_ready = pvr_source == PVR_C2 && pvr_target_ready;
    wire [3:0] soul_dma_sample = {
        c2_pvr_valid && soul_c2_ready,
        c2_pvr_valid && !soul_c2_ready,
        c2_busy && !c2_ddt_valid && !c2_pvr_valid,
        c2_ddt_valid && !(sys_ddt_ready && grant_c2)
    };
    assign trace_c2dma = {retire_fields,region_port_trace,soul_cpu_details,soul_posted_samples,(INTERNAL_HOLLY ? sq_block_reason : 3'd6),
                         soul_dma_sample,sq_ta_valid && !sq_ingress_ready,soul_cpu_samples,
                         overlap_trace,(INTERNAL_HOLLY ? pt_trace : 5'b0),mvc_code,mvc_gate,mvc_pc};
`else
    assign trace_c2dma = {c2_last_reply, trace_channel2, 5'b0, pvr_mem_ready, pvr_mem_valid,
                         pvr_valid, pvr_target_ready, pvr_source, pvr_owner, pvr_owned,
                         c2_pvr_valid, c2_device_ready, routed_device_ready, sys_device_last,
                         sys_device_write, sys_device_valid, c2_device, dbreq_mask,
                         sys_ddt_ready, grant_c2, c2_ddt_valid, c2_busy, c2_unit_seen,
                         c2_ddt_seen, c2_poll_busy, c2_poll_seen, c2_stop_seen, c2_start_seen};
`endif
    always_ff @(posedge clk) begin
        if (reset) begin
            {c2_start_seen, c2_stop_seen, c2_poll_seen, c2_poll_busy, c2_ddt_seen, c2_unit_seen} <= '0;
            c2_poll <= 0;
            c2_last_reply <= 0;
        end else begin
            c2_poll <= valid && c2_start_address && wstrb == 0;
            if (valid && c2_start_address && wstrb == 4'hf) begin
                if (wdata[0])
                    c2_start_seen <= 1;
                else
                    c2_stop_seen <= 1;
            end
            if (c2_poll && c2_rvalid) begin
                c2_poll_seen <= 1;
                c2_poll_busy <= c2_rdata[0];
                c2_last_reply <= rdata;
            end
            if (grant_c2 && sys_ddt_ready)
                c2_ddt_seen <= 1;
            if (c2_device && sys_device_unit_done)
                c2_unit_seen <= 1;
        end
    end

    if (EXTERNAL_MEMORY) begin : external_memory
        typedef enum logic [1:0] {CAPTURE, SEND, ACKNOWLEDGE} request_state_t;
        request_state_t request_state;
        logic [41:0] unused_loader;
        assign unused_loader = {load_we, load_word_addr, load_data};
        assign rvalid = ext_mem_rvalid;
        assign memory_rdata = ext_mem_rdata;
        // Decode the store queue at capture rather than feeding the SEND
        // strobe and the physical address back through PVR arbitration.
        logic sq_request, line_inflight, sq_fence_waited;
        // Nonstreaming masters may still offer an SQ as eight words.
        wire gather_sq =
`ifdef FES_DC_WRAM_WRITE_GATHER
`ifdef FES_DC_WRAM_SQ_GATHER
            (!PACKED_SQ && cpu_mem_sq && cpu_mem_addr[28:26] == 3'b011 &&
             cpu_mem_wstrb == 4'hf && cpu_mem_addr[1:0] == 0) ||
`endif
`endif
            1'b0;
        wire bridge_watchdog = INTERNAL_HOLLY && abort_sq;
        // An external request can outlive a one-cycle watchdog reset.
        // Finish it, but never acknowledge the next owner on its behalf.
        logic abandoned;
        always_ff @(posedge clk)
            if (reset || request_state != SEND)
                abandoned <= 0;
            else if (bridge_watchdog)
                abandoned <= 1;
        // A blocked request can still be canceled on the first clock
        // after the SQ drains. Once valid is visible, the peripheral may
        // already own a buffered read. Drain it before accepting a new
        // owner, just like an external request stalled in SEND.
        wire watchdog_cancel = bridge_watchdog && (sq_request || (request_state == SEND && sq_fence_waited));
        wire watchdog_abandon = watchdog_cancel || (bridge_watchdog && request_state == SEND && sq_order_block);
        // The TA packet already has a stable owner and a registered source
        // in bus_mux. Transfer it directly into the two-packet staging FIFO.
        // Keep external writes and reads on the capture/send/ack path.
        wire posted_path = INTERNAL_HOLLY && sq_posted;
        // A posted packet always has a word available. The first grant
        // captures lane zero and each bus edge fills one more lane until
        // all eight are buffered. Keep the CPU's next address decode out
        // of the request to the TA staging queue.
        wire posted_offer = posted_path && !reset && request_state == CAPTURE &&
                             !line_inflight;
`ifdef VERILATOR
        assert property (@(posedge clk) posted_path && !reset |-> cpu_mem_valid);
`endif
        assign sq_ta_valid = !reset && (INTERNAL_HOLLY ? posted_offer : sq_request);
`ifdef VERILATOR
        assert property (@(posedge clk) disable iff (reset)
            posted_path && cpu_mem_valid |-> cpu_mem_sq && cpu_mem_wstrb == 4'hf &&
            (cpu_mem_addr[28:23] inside {6'h20,6'h24}) && !cpu_mem_read_line && !valid);
        assert property (@(posedge clk) disable iff (reset)
            posted_offer && !sq_ingress_ready |=> posted_offer && $stable({cpu_mem_addr,cpu_mem_wdata}));
        assert property (@(posedge clk) disable iff (reset)
            posted_path |-> request_state == CAPTURE && !sq_request);
`endif
        // Preview the idle CPU payload without granting a transfer. In the
        // next cycle, only a granted CPU line request may consume that sample.
        // DMA, posted SQ and watchdog recovery always take a fresh capture.
        // Require an existing line grant. The first request after a scalar
        // or DMA transaction still waits for the regular capture; a new
        // owner cannot inherit a preview. The line flag is already high.
        wire may_capture = !line_inflight && !bridge_watchdog;
        assign cpu_mem_allow_read = !reset && STREAM_WRAM_REFILL && request_state == CAPTURE &&
            may_capture && !posted_path && ext_mem_read_line && !ext_mem_narrow;
`ifdef FES_DC_WRAM_WRITE_GATHER
        logic preview;
        always_ff @(posedge clk)
            preview <= !reset && request_state == CAPTURE && may_capture &&
                       ext_mem_read_line && !ext_mem_narrow && !cpu_mem_valid;
        wire send_line = preview && unused_held_line;
`ifdef VERILATOR
        always @(posedge clk) if (!reset)
            assert (send_line == (!cpu_mem_early && preview && cpu_mem_valid && cpu_mem_read_line));
`endif
        wire take_sample = cpu_mem_valid || ext_mem_read_line;
`else
        wire send_line = 1'b0;
        wire take_sample = cpu_mem_valid;
`endif
        // A previewed line is always an aligned Area 3 transfer. It
        // cannot select a Holly register or PIO device. Keep its grant
        // out of the system register write and DDT command paths.
        assign captured_line_offer = send_line && !reset && !watchdog_cancel;
        assign unfenced_request = request_state == SEND && !reset && !watchdog_cancel;
`ifdef VERILATOR
        assert property (@(posedge clk) disable iff (reset)
            captured_line_offer |-> !holly_selected && !peripheral_selected &&
                !sq_order_block && holly_reg_address[28:26]==3 &&
                ready==ext_mem_ready && ext_mem_valid);
`endif
        assign valid = unfenced_request && !sq_order_block;
`ifdef VERILATOR
        always @(posedge clk) if (!reset && (g1_selected || holly_reg_address[28:8] == 21'h005f74))
            assert (valid == unfenced_request);
`endif
        // The CPU and DMA acknowledge a captured request only. An
        // accepted TA word drains an already committed packet. Keep
        // that path local to POST and out of the CPU clock domain.
        // The bridge may reserve an aligned CPU read immediately. Its
        // payload is captured below and the granted owner stays in REPLY
        // until the final checked word. All writes still wait for B.
        assign line_capture = request_state == CAPTURE;
        logic read_slot;
        wire reserve_cpu = !reset && STREAM_WRAM_REFILL && request_state == CAPTURE &&
            may_capture && !posted_path && cpu_mem_valid && cpu_mem_read_line &&
            !cpu_line_store;
        always_ff @(posedge clk)
            if (reset || (line_inflight && routed_rvalid && (!ext_mem_rvalid || ext_mem_r_last)))
                read_slot <= 0;
            else if (reserve_cpu)
                read_slot <= 1;
        // An accepted bundled victim has no read payload. Its verified
        // response terminates the already-granted transfer directly.
        logic victim_slot;
        always_ff @(posedge clk)
            if (reset || bridge_watchdog)
                victim_slot <= 0;
            else if (line_capture)
                victim_slot <= may_capture && !posted_path && cpu_mem_valid && cpu_mem_read_line &&
                    !cpu_mem_sq && cpu_line_store && cpu_mem_addr[28:26] == 3'b011;
        // Four CPU snoops cover the first seven words at the held
        // index. Count bus edges after capture. A fast successful B
        // remains held until every preceding word has been snooped.
        localparam integer MIN_HOLD = DOUBLE_CPU_CLOCK ? 1 : 3;
        logic [MIN_HOLD-1:0] held;
        always_ff @(posedge clk)
            if (reset || bridge_watchdog || line_capture)
                held <= '0;
            else
                held <= (held << 1) | MIN_HOLD'(1);
        wire release_write = !victim_slot || held[MIN_HOLD-1];
        wire committed_write = request_state == SEND && victim_slot &&
            held[MIN_HOLD-1] && !bridge_watchdog && ext_mem_line_done;
`ifdef VERILATOR
        assert property (@(posedge clk) disable iff (reset)
            request_state == SEND && victim_slot && !bridge_watchdog
            |-> ext_mem_line_done == ext_mem_ready);
        assert property (@(posedge clk) disable iff (reset)
            committed_write |-> !abandoned && ext_mem_valid && ext_mem_bundle &&
                !sq_request && !sq_order_block && !cpu_mem_sq && !cpu_dma_line && ready);
`endif
        // A read reservation may satisfy an early load. It can never
        // acknowledge a posted word or a packed store-queue line.
        wire response_ready = (request_state == ACKNOWLEDGE && release_write) || committed_write;
        // Reserve only an aligned, granted C2 line. The one occupied
        // bridge slot stays held through the last checked reply.
        wire reserve_unit = !reset && STREAM_WRAM_REFILL && request_state == CAPTURE &&
            may_capture && !posted_path && cpu_mem_valid && cpu_dma_line;
        wire reserve_read = reserve_cpu || reserve_unit;
        assign cpu_ack_ready = !reset && (response_ready || reserve_read);
        assign cpu_write_ready = !reset && (response_ready || (posted_offer && sq_ingress_ready));
        assign cpu_mem_ready = cpu_write_ready || reserve_read;
`ifdef FES_DC_WRAM_WRITE_GATHER
        // Only a held CPU line can claim a read slot during CPU SEND.
        // Leave the early grant, posted grant and DMA ownership intact.
        wire held_read = !reset && STREAM_WRAM_REFILL && request_state == CAPTURE &&
            may_capture && !posted_path && unused_held_line && !cpu_line_store;
        assign cpu_send_ready = !reset && (response_ready || held_read);
`ifdef VERILATOR
        always @(posedge clk) if (!reset) begin
            assert (held_read == (reserve_cpu && !cpu_mem_early));
            if (held_read)
                assert (!cpu_dma_line && cpu_mem_wstrb=='0 && !cpu_write_ready);
        end
`endif
`else
        assign cpu_send_ready = cpu_ack_ready;
`endif
`ifdef VERILATOR
        assert property (@(posedge clk) !reset && (sq_posted || (cpu_mem_valid && |cpu_mem_wstrb))
                         |-> cpu_write_ready == cpu_mem_ready);
`endif
`ifdef VERILATOR
        assert property (@(posedge clk) cpu_mem_valid && !sq_posted |->
                         cpu_ack_ready == cpu_mem_ready);
`endif

`ifdef VERILATOR
        assert property (@(posedge clk) disable iff (reset)
            send_line |-> request_state == CAPTURE && may_capture && !cpu_mem_sq &&
                ext_mem_read_line && !sq_request && !sq_ta_valid && cpu_mem_addr[28:26] == 3'b011 &&
                {addr,wdata,wstrb,unused_mem_rmask} ==
                {cpu_mem_addr,cpu_mem_wdata,cpu_mem_wstrb,cpu_mem_rmask});
`endif
        // The registered ahead-table word is already stable for both
        // CPU phases. A checked DMA unit uses the same pins on bus edges
        // after its separate ACK. Terminal scalar errors stay registered.
        logic scalar_valid, scalar_last;
        logic [31:0] scalar_data;
        // The adapter and bridge sample the format at the same line grant.
        // A miss can hold this slot for many cycles.  A terminal scalar
        // response (including a failed burst) always uses the narrow path.
`ifdef FES_DC_WRAM_AHEAD
        logic four_words;
        always_ff @(posedge clk) begin
            if (reset) four_words <= 0;
            else if (ext_mem_valid && ext_mem_ready)
                four_words <= ext_mem_read_line && !ext_mem_narrow && ext_mem_preview[14];
        end
        assign cpu_wide_slot = read_slot && four_words && !scalar_valid;
`else
        assign cpu_wide_slot = read_slot && cpu_mem_full;
`endif
        // A narrow DMA owner is eligible for complete quartets only.
        wire unit_slot = line_inflight && ext_mem_narrow;
`ifdef VERILATOR
        wire direct_unit = unit_slot && ext_mem_full;
`endif
        (* keep = "true" *) wire full_owner = !reset && (read_slot || unit_slot);
        wire direct_pair = full_owner && ext_mem_pair;
`ifdef VERILATOR
        always @(posedge clk) if (!reset && ext_mem_pair) begin
            assert (ext_mem_rvalid);
            assert (ext_mem_partner == ext_mem_rdata);
        end
`endif
        assign cpu_mem_pair = direct_pair;
        assign cpu_mem_full = full_owner && ext_mem_full && ext_mem_pair;
`ifdef VERILATOR
        always @(posedge clk) if (!reset)
            assert (cpu_mem_full == (direct_pair && ext_mem_full));
`endif
        assign cpu_mem_payload = ext_mem_payload;
        assign cpu_mem_first = ext_mem_first;
        // A pending scalar reply excludes a live line beat (checked below).
        // Keep the tag result on valid rather than on every payload bit.
        assign cpu_mem_rdata = scalar_valid ? scalar_data : ext_mem_partner;
        assign cpu_mem_rvalid = scalar_valid || direct_pair;
        assign cpu_mem_r_last = scalar_valid ? scalar_last : ext_mem_r_last;
`ifdef VERILATOR
        always @(posedge clk) if (!reset) begin
            if (cpu_mem_early)
                assert (!send_line && !unfenced_request && !valid && ext_mem_valid && !line_inflight &&
                        ((reserve_read && ext_mem_wstrb==0 && !ext_mem_bundle) ||
                         (!reserve_read && ext_mem_wstrb==4'hf && ext_mem_bundle)));
            if (reserve_unit)
                assert (!reserve_cpu && !read_slot && !cpu_mem_sq && !cpu_mem_early &&
                    !cpu_mem_read_line && cpu_mem_addr[28:26]==3'b011 && cpu_mem_addr[4:0]==0 &&
                    !cpu_write_ready && cpu_mem_wstrb==0 && cpu_mem_ready);
            if (reserve_cpu)
                assert (!read_slot && !cpu_mem_sq && !cpu_dma_line &&
                        cpu_mem_addr[28:26]==3'b011 && cpu_mem_addr[4:0]==0);
            if (read_slot)
                assert (request_state == SEND || line_inflight);
            assert (direct_pair == ((read_slot || direct_unit) && ext_mem_pair));
            if (cpu_mem_rvalid) begin
                assert (cpu_mem_r_last == (direct_pair ? ext_mem_r_last : scalar_last));
                assert (cpu_wide_slot == (read_slot && cpu_mem_full));
            end
            if (direct_pair)
                assert (line_inflight && !scalar_valid && !reserve_read &&
                        ext_mem_read_line && (read_slot != ext_mem_narrow) && wstrb == 0);
            if (direct_unit && ext_mem_rvalid)
                assert (direct_pair && request_state == CAPTURE && !posted_path && !cpu_mem_valid);
            if (ext_mem_rvalid && ext_mem_pair)
                assert (direct_pair);
        end
`endif
`ifdef VERILATOR
        assert property (@(posedge clk) disable iff (reset)
            valid && pvr_pio_selected && !ready |=> valid && !watchdog_abandon);
`endif
        always_ff @(posedge clk) begin
            sq_fence_waited <= !reset && !watchdog_abandon &&
                               request_state == SEND && sq_order_block;
            scalar_valid <= !reset && routed_rvalid && !direct_pair;
            if (routed_rvalid) begin
                scalar_data <= rdata;
                scalar_last <= !ext_mem_rvalid || ext_mem_r_last;
            end
            if (reset) begin
                request_state <= CAPTURE;
                ext_mem_read_line <= 0;
                ext_mem_narrow <= 0;
                line_inflight <= 0;
                sq_request <= 0;
            end else if (watchdog_abandon) begin
                request_state <= CAPTURE;
                sq_request <= 0;
            end else begin
                if (line_inflight && routed_rvalid && (!ext_mem_rvalid || ext_mem_r_last))
                    line_inflight <= 0;
                case (request_state)
                    // A watchdog reset can abort the upstream owner before
                    // the memory adapter drains the line. In that case do
                    // not acknowledge a replacement external transaction.
                    CAPTURE: if (take_sample && may_capture && !posted_path) begin
                        addr <= cpu_mem_addr;
                        mem_sq <= cpu_mem_valid && cpu_mem_sq;
                        wdata <= cpu_mem_wdata;
                        wstrb <= cpu_mem_wstrb;
                        unused_mem_rmask <= cpu_mem_rmask;
                        if (cpu_mem_valid) begin
                            ext_mem_read_line <= cpu_mem_read_line || gather_sq || cpu_dma_line;
                            ext_mem_narrow <= cpu_dma_line;
                            sq_request <= !INTERNAL_HOLLY && cpu_mem_sq && cpu_mem_addr[28:23] inside {6'h20, 6'h24};
                            if ((cpu_mem_early && ext_mem_ready) || (send_line && ready)) begin
                                line_inflight <= ext_mem_wstrb == 0;
                                request_state <= reserve_read ? CAPTURE : ACKNOWLEDGE;
                            end else
                                request_state <= SEND;
                        end
                    end
                    SEND: if (ready) begin
                        sq_request <= 0;
                        // Drain the final response of scalar reads too.
                        line_inflight <= wstrb == 0;
                        request_state <= (read_slot || ext_mem_narrow || committed_write || abandoned || bridge_watchdog) ? CAPTURE : ACKNOWLEDGE;
                    end
                    ACKNOWLEDGE: if (release_write) request_state <= CAPTURE;
                    default: request_state <= CAPTURE;
                endcase
            end
        end
    end else begin : diagnostic_memory
        logic [102:0] unused_ext_response;
        assign ext_mem_read_line = 0;
        assign ext_mem_narrow = 0;
        assign cpu_mem_allow_read = 0;
        assign line_capture = 0;
        assign cpu_mem_r_last = 1;
        assign cpu_mem_pair = 0;
        assign cpu_mem_first = 0;
        assign cpu_mem_full = 0;
        assign cpu_wide_slot = 0;
        assign cpu_mem_payload = '0;
        wire unused_full = ^{ext_mem_full, ext_mem_payload};
        logic [31:0] ram_wdata, ram_rdata;
        logic [3:0] ram_wstrb;
        logic [8:0] ram_addr;
        logic ram_read, in_range, read_in_range;

        assign sq_ta_valid = cpu_mem_valid && sq_ta_selected;
        assign captured_line_offer = 0;
        assign unfenced_request = cpu_mem_valid;
        assign valid = cpu_mem_valid;
        assign addr = cpu_mem_addr;
        assign mem_sq = cpu_mem_sq;
        assign wdata = cpu_mem_wdata;
        assign wstrb = cpu_mem_wstrb;
        assign unused_mem_rmask = cpu_mem_rmask;
        assign cpu_mem_ready = ready;
        assign cpu_ack_ready = cpu_mem_ready;
        assign cpu_write_ready = cpu_mem_ready;
        assign cpu_send_ready = cpu_mem_ready;
        assign cpu_mem_rvalid = routed_rvalid;
        assign cpu_mem_rdata = rdata;
        assign unused_ext_response = {ext_mem_rvalid, ext_mem_rdata, ext_mem_r_last, cpu_mem_read_line, abort_sq,
                                      ext_mem_pair, ext_mem_first, ext_mem_partner, cpu_dma_line, ext_mem_line_done};
        assign memory_rdata = read_in_range ? ram_rdata : 32'b0;
        // The small diagnostic RAM also stands in for the first 2 KiB of
        // Dreamcast main RAM when a protected Holly DMA accesses that area.
        assign in_range = (addr[31:11] == 0 || addr[28:11] == 18'h18000) && addr[1:0] == 0;
        assign ram_addr = reset ? load_word_addr : addr[10:2];
        assign ram_wdata = reset ? load_data : wdata;
        assign ram_wstrb = reset ? {4{load_we}} : valid && in_range ? wstrb : 4'b0;
        assign ram_read = valid && wstrb == 0 && !holly_selected && !peripheral_selected;

        always_ff @(posedge clk) begin
            rvalid <= ram_read;
            if (ram_read)
                read_in_range <= in_range;
        end

        for (genvar lane = 0; lane < 4; lane++) begin : bytes
            (* ramstyle = "M20K" *) logic [7:0] bank [0:511];

            always_ff @(posedge clk) begin
                if (ram_wstrb[lane])
                    bank[ram_addr] <= ram_wdata[8*lane +: 8];
                if (ram_read)
                    ram_rdata[8*lane +: 8] <= bank[ram_addr];
            end
        end
    end
endmodule

/* verilator lint_off DECLFILENAME */
// Holly's channel-2 YUV420 input. One macroblock is two 8x8 chroma
// planes followed by four 8x8 luma quadrants, all in raster order.
module fes_dreamcast_yuv (
/* verilator lint_on DECLFILENAME */
    input  logic clk, reset,
    input  logic reg_valid,
    input  logic [28:2] reg_address,
    input  logic [3:0] reg_wstrb,
    input  logic [31:0] reg_wdata,
    output logic reg_selected, reg_rvalid,
    output logic [31:0] reg_rdata,
    input  logic in_valid,
    input  logic [31:0] in_data,
    output logic in_ready,
    output logic out_valid,
    output logic [22:2] out_address,
    output logic [31:0] out_data,
    input  logic out_ready,
    output logic complete
);
    localparam logic [28:2] BASE = 27'h17e052, CTRL = 27'h17e053, COUNT = 27'h17e054;
    logic [22:2] base, row_start;
    logic [5:0] width_m1, height_m1, block_x, block_y;
    logic [12:0] count;
    logic form, tiled, restart;
    logic [6:0] index;
    typedef enum logic [2:0] {LOAD, READ_U, READ_V, READ_Y, PACK, STORE} state_t;
    state_t state;

    wire unused_bits = &{1'b0,reg_wdata[31:25],reg_wdata[23]};
    assign reg_selected = reg_address inside {BASE, CTRL, COUNT};
    wire configure = reg_valid && reg_wstrb == 4'hf && state == LOAD;
    wire set_base = configure && reg_address == BASE;
    always_ff @(posedge clk) begin
        reg_rvalid <= !reset && reg_valid && reg_selected && reg_wstrb == 0;
        case (reg_address)
            BASE: reg_rdata <= {9'b0,base,2'b0};
            CTRL: reg_rdata <= {7'b0,form,7'b0,tiled,2'b0,height_m1,2'b0,width_m1};
            default: reg_rdata <= {19'b0,count};
        endcase
        if (reset) begin
            base <= 0;
            {form,tiled,height_m1,width_m1} <= 0;
        end else if (set_base)
            base <= reg_wdata[22:2];
        else if (configure && reg_address == CTRL)
            {form,tiled,height_m1,width_m1} <= {reg_wdata[24],reg_wdata[16],reg_wdata[13:8],reg_wdata[5:0]};
    end

    // Time-share a single synchronous store. During output index counts
    // pixel pairs. One chroma sample covers the same pair on two rows.
    (* ramstyle = "M20K, no_rw_check" *) logic [31:0] block [96];
    logic [31:0] word;
    logic [7:0] u, v;
    wire [15:0] luma = index[0] ? word[31:16] : word[15:0];
    wire [7:0] chroma = word[{index[1:0],3'b0} +: 8];
    wire [6:0] read_index = state == READ_Y ?
        {2'b01,5'b0} + {1'b0,index[6],index[2],index[5:3],index[1]} :
        {2'b0,state == READ_V,index[6:4],index[2]};
    wire last_pair = &index;
    wire last_column = block_x == width_m1;
    wire last_block = last_column && block_y == height_m1;
    wire [6:0] width_blocks = {1'b0,width_m1} + 7'd1;
    wire [22:2] stride = {11'b0,width_blocks,3'b0};
    assign out_valid = state == STORE;

    // Hold the final input beat until its VRAM writes retire. Thus C2
    // completion cannot race the next BASE write or texture fetch.
    assign in_ready = state == LOAD ? !form && !tiled && index != 95 :
                      out_valid && out_ready && last_pair;
    always_ff @(posedge clk) begin
        if (state == LOAD && in_valid && !form && !tiled)
            block[index] <= in_data;
        word <= block[read_index];
    end
    always_ff @(posedge clk) begin
        complete <= 0;
        if (reset || set_base) begin
            state <= LOAD;
            count <= 0;
            restart <= 0;
            index <= 0;
            {block_x,block_y} <= 0;
            row_start <= reset ? '0 : reg_wdata[22:2];
        end else case (state)
            LOAD: if (in_valid && !form && !tiled) begin
                if (restart) begin
                    count <= 0;
                    restart <= 0;
                    row_start <= base;
                end
                if (index == 95) begin
                    state <= READ_U;
                    index <= 0;
                    out_address <= row_start;
                end else index <= index + 1'b1;
            end
            READ_U: state <= READ_V;
            READ_V: begin u <= chroma; state <= READ_Y; end
            READ_Y: begin v <= chroma; state <= PACK; end
            PACK: begin
                out_data <= {luma[15:8],v,luma[7:0],u};
                state <= STORE;
            end
            STORE: if (out_ready) begin
                index <= index + 1'b1;
                if (last_pair) begin
                    state <= LOAD;
                    complete <= last_block;
                    restart <= last_block;
                    count <= count + 1'b1;
                    block_x <= last_column ? 0 : block_x + 1'b1;
                    if (last_column)
                        block_y <= last_block ? 0 : block_y + 1'b1;
                    // At the right edge the next block starts immediately
                    // after this word. Otherwise advance 16 pixels across.
                    row_start <= last_column ? out_address + 1'b1 : row_start + 21'd8;
                end else begin
                    state <= READ_U;
                    out_address <= out_address + ((&index[2:0]) ? stride - 21'd7 : 21'd1);
                end
            end
            default: state <= LOAD;
        endcase
    end
endmodule
