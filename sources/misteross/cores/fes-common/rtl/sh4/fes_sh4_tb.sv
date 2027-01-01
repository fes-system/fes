module fes_sh4_tb #(parameter bit ONE_HOT_STAGE = 0);
    logic [9:0] unused_count_high;
    logic unused_ddt_ready, unused_device_valid, unused_device_write, unused_device_last;
    logic [1:0] unused_device_channel;
    logic [3:0] unused_device_mask, unused_ext_mem_rmask, unused_ext_mem_wstrb;
    logic [31:0] unused_device_wdata, unused_ext_mem_addr, unused_ext_mem_wdata;
    logic unused_ext_mem_valid, unused_dbreq_mask, unused_root_bus_split;
    logic unused_pvr_dma_trigger, unused_g2_dma_trigger;
    logic [3:0] holly_external_level = 0;
    logic holly_irq_guest = 0;
    logic [21:0] holly_normal_event = 0;
    logic g2_valid, g2_write, g2_pio, g2_last, g2_ready = 0;
    logic [3:0] g2_mask;
    logic [1:0] g2_channel;
    logic [28:0] g2_address;
    logic [31:0] g2_wdata, g2_rdata = 0;
    logic [3:0] g2_hardware_trigger = 0;
    logic [4:0] g2_timeout = 0;
    logic [31:0] unused_g2_ds_timeout, unused_g2_tr_timeout;
    logic [7:0] unused_g2_modem_timeout, unused_g2_modem_wait;
    logic gd_dma_active, gd_dma_read, gd_rx_ready, gd_tx_valid;
    logic gd_dmarq = 0, gd_rx_valid = 0, gd_tx_ready = 0;
    logic [31:0] gd_rx_data = 0, gd_tx_data;
    logic [3:0] unused_g1_config_write;
    logic [5:0] unused_g1_config_word;
    logic [31:0] unused_g1_config_data;
    logic maple_tx_valid, maple_tx_last, maple_cancel, maple_tx_ready = 0;
    logic maple_rx_valid = 0, maple_rx_last = 0, maple_rx_ready;
    logic [1:0] maple_port;
    logic [2:0] maple_tx_operation;
    logic [31:0] maple_tx_data, unused_maple_system_control, maple_rx_data = 0;
    logic [4:0] unused_bavl_wait;
    logic [3:0] unused_c2_priority;
    logic [1:0] unused_c2_max_burst;
    logic pvr_valid, pvr_last, pvr_lmmode, pvr_ready = 0;
    logic pvr_mem_valid, pvr_mem_write, pvr_mem_pio, pvr_mem_last, pvr_mem_ready = 0;
    logic [3:0] pvr_mem_mask;
    logic [15:0] unused_pvr_mem_pack_mask;
    logic [127:0] unused_pvr_mem_pack_data;
    logic unused_hint_valid, unused_bin_select, unused_texture_select;
    logic [28:0] unused_hint_address;
    logic [31:0] pvr_sdram_config, pvr_sdram_refresh, pvr_sdram_arb_config;
    logic pvr_render_update;
    logic pvr_ta_progress = 0;
    logic [31:0] pvr_ta_next_opb = 0, pvr_ta_itp_current = 0;
    logic [6:0] pvr_render_word;
    logic [31:0] pvr_render_data;
    logic pvr_reference_tick = 0;
    logic [2:0] pvr_soft_reset;
    logic pvr_pixel_tick, pvr_hblank, pvr_vblank, unused_pvr_hsync, unused_pvr_vsync, pvr_field_number;
    logic [9:0] pvr_raster_x, pvr_raster_y, unused_pvr_video_start_x, unused_pvr_video_start_y;
    logic [31:0] unused_pvr_fb_read_control, unused_pvr_fb_read_size, unused_pvr_video_control, unused_pvr_scaler_control;
    logic [23:0] pvr_fb_read_address, unused_pvr_border_color;
    logic [28:0] pvr_mem_address;
    logic [31:0] pvr_mem_wdata, pvr_mem_rdata = 0;
    logic [28:0] pvr_address;
    logic [31:0] pvr_data;
    logic clk = 0;
    always #5 clk <= ~clk;

    logic reset = 1, bram_reset = 1, load_we = 0, bram_nmi = 0, bram_rtc_tick = 0;
    logic [8:0] load_word_addr;
    logic [31:0] load_data;
    logic valid, ready, rvalid, retired, bram_retired, bram_irq_ack;
    logic [3:0] irq_level = 0;
    logic [15:0] irq_above_mask;
    logic [11:0] irq_event = 0;
    for (genvar level = 0; level < 15; ++level) begin : irq_thresholds
        assign irq_above_mask[level] = irq_level > 4'(level);
    end
    assign irq_above_mask[15] = 1'b0;
    logic bram_sci_txd, unused_sci_txd_enable, unused_sci_sck_out, unused_sci_sck_enable;
    logic [19:0] bram_gpio_in = '1, bram_gpio_out, bram_gpio_oe, bram_gpio_pullup;
    logic unused_sleeping, unused_standby_wake;
    logic [11:0] bram_frequency_control;
    logic [1:0] bram_processor_status;
    logic bram_freq_change, bram_standby, bram_deep_sleep, bram_high_z, bram_peripheral_pullup;
    logic unused_scif_txd, unused_scif_txd_enable, unused_scif_rts_n;
    logic nmi = 0, nmi_while_blocked = 0, irq_ack, nmi_ack;
    logic [31:0] addr, wdata, rdata, retired_pc, fault_pc, bram_retired_pc, bram_fault_pc;
    logic [3:0] fault, bram_fault;
    logic locked, queue_write;
    logic [3:0] wstrb, rmask;
    logic [31:0] image [0:8191];
    logic [31:0] ext_mem [0:8191];
    int cycle, latency;
    logic slow_prefetch = 0;
    logic held;
    logic [73:0] held_request;
    int retire_count, read_count, previous_retire_cycle;
    int retried_word_writes, locked_reads, locked_writes, mapped_operand_reads;
    logic lock_open;
    logic [31:0] lock_addr;
    logic [3:0] lock_lane;
    logic [2:0] queue_beat;
    logic [31:5] queue_line;
    int resident_reads, resident_writes, conflict_reads, cold_store_line_reads, alias_reads;
    logic check_data_cache = 0, check_operand_ram = 0, check_index_modes = 0;
    logic check_qacr_area = 0;
    logic issued_slot;
    always_ff @(posedge clk)
        issued_slot <= dut.pipe_issue && dut.in_slot;
    int qacr_area_writes, queue_zero_writes, mapped_queue_writes, direct_queue_writes;
    logic cache_cancel_done, mmu_done, fp_arith_finished, bsc_finished, tmu_finished;
    logic dma_finished, rtc_finished, scif_finished, sci_finished, gpio_finished, cpg_finished;
    logic ubc_finished, c2_finished, root_finished, restart_waited_for_dma;
    fes_dreamcast_root_bus_tb root_test (.clk, .finished(root_finished));
    fes_dreamcast_c2dma_tb c2_test (.clk, .finished(c2_finished));
    logic g2_finished;
    fes_dreamcast_g2_tb g2_test (.clk, .finished(g2_finished));
    logic g2_bus_finished;
    fes_dreamcast_peripheral_bus_tb g2_bus_test (.clk, .finished(g2_bus_finished));
    always_ff @(posedge clk)
        if (bram_reset)
            restart_waited_for_dma <= 0;
        else if (bram.system_cpu.peripheral_restart_pending && !bram.system_cpu.dma_idle) begin
            restart_waited_for_dma <= 1;
            assert (!bram.system_cpu.peripheral_restart)
                else $fatal(1, "Multiple-hit reset interrupted a DMA unit");
        end

    fes_sh7091_ubc_tb ubc_test (.clk, .finished(ubc_finished));
`ifdef FES_DC_NO_USER_BREAK
    logic user_break_handler_ran;
    always_ff @(posedge clk)
        if (bram_reset)
            user_break_handler_ran <= 0;
        else if (bram_retired && bram_retired_pc inside {['h100:'h17f]})
            user_break_handler_ran <= 1;
`endif
    fes_sh7091_cpg_tb cpg_test (.clk, .finished(cpg_finished));
    fes_sh7091_gpio_tb gpio_test (.clk, .finished(gpio_finished));
    fes_sh7091_sci_tb sci_test (.clk, .finished(sci_finished));
    fes_sh7091_scif_tb scif_test (.clk, .finished(scif_finished));
    fes_sh7091_rtc_tb rtc_test (.clk, .finished(rtc_finished));
    fes_sh7091_dmac_tb dma_test (.clk, .finished(dma_finished));
    fes_sh7091_tmu_tb tmu_test (.clk, .finished(tmu_finished));
    fes_sh7091_bsc_tb bsc_test (.clk, .finished(bsc_finished));
    fes_sh4_fp_arithmetic_tb fp_arith_test (.clk, .finished(fp_arith_finished));

    fes_sh4_mmu_tb mmu_test (.clk, .done(mmu_done));
    fes_sh4_icache_tb cache_cancel (.clk, .done(cache_cancel_done));
    logic check_warm_loop = 0, check_alias_load = 1;

    logic unused_restart_pending, unused_restart, unused_core_read_line, unused_ext_read_line;
    logic mem_io_page;
    assert property (@(posedge clk) valid |-> mem_io_page == (&addr[31:24] && ~|addr[17:12]));
    logic [31:0] unused_tap_data;
    logic [223:0] unused_core_victim;
    logic [14:0] unused_core_preview;
    fes_sh4 #(.RESET_PC(0), .RESET_CCR(16'h0103), .STOP_ON_RESET_EXCEPTION(1),
              .ONE_HOT_STAGE(ONE_HOT_STAGE)) dut (
        .sq_draining(1'b0), .sq_bus_edge(1'b1), .sq_tap_index('0), .sq_tap_data(unused_tap_data),
        .mem_double(1'b0), .mem_second('0),
        .mem_preview(unused_core_preview), .mem_victim(unused_core_victim),
        .clk, .reset, .peripheral_restart_ready(1'b1),
        .peripheral_restart_pending(unused_restart_pending), .peripheral_restart(unused_restart), .standby(1'b0), .standby_ready(1'b0),
        .sleeping(unused_sleeping), .standby_wake(unused_standby_wake), .manual_reset(1'b0),
        .irq_above_mask, .irq_event, .nmi, .nmi_while_blocked, .irq_ack, .nmi_ack,
        .mem_valid(valid), .mem_lock(locked), .mem_sq(queue_write), .mem_rmask(rmask), .mem_ready(ready),
        .mem_dcache_ready(ready),
        .mem_sq_ready(ready), .mem_addr(addr), .mem_io_page, .mem_wstrb(wstrb), .mem_wdata(wdata),
        .mem_rvalid(rvalid), .mem_rdata(rdata), .mem_r_last(1'b1), .mem_read_line(unused_core_read_line),
        .retired, .retired_pc, .fault, .fault_pc
    );

    logic [49:0] unused_holly_outputs;
    logic unused_fb_write;
    logic [127:0] unused_fb_row_beat;
    logic [4:0] unused_fb_last;
    logic [5:0] unused_trace_render;
    logic [12:0] unused_trace_ta;
    logic [32:0] unused_trace_fb_register;
    logic [3:0] unused_trace_video_events;
    logic [95:0] unused_trace_c2dma;
    logic unused_held;
    logic [23:0] unused_held_addr;
    logic unused_read_aligned, unused_narrow, unused_bundle;
    logic [3:0] unused_map;
    logic [223:0] unused_victim;
    logic [14:0] unused_preview;
    fes_sh4_bram_system #(.ONE_HOT_STAGE(ONE_HOT_STAGE)) bram (
        .ext_mem_held(unused_held), .ext_mem_held_addr(unused_held_addr),
        .ext_mem_read_aligned(unused_read_aligned),
        .ext_mem_map(unused_map), .ext_mem_narrow(unused_narrow), .ext_mem_pair(1'b0), .ext_mem_first('0), .ext_mem_partner('0),
        .ext_mem_full(1'b0), .ext_mem_payload('0),
        .ext_mem_preview(unused_preview), .ext_mem_victim(unused_victim), .ext_mem_bundle(unused_bundle),
        .pvr_row_inflight(1'b0), .pvr_row_retire(1'b0), .pvr_region_offer(1'b0),
        .pvr_texture_offer(1'b0), .pvr_region_line_tag('0),
        .ext_mem_read_line(unused_ext_read_line), .ext_mem_r_last(1'b1),
        .ddt_valid(1'b0), .ddt_kind(2'b0), .ddt_command(64'b0), .ddt_ready(unused_ddt_ready),
        .device_valid(unused_device_valid), .device_write(unused_device_write), .device_last(unused_device_last),
        .device_channel(unused_device_channel), .device_mask(unused_device_mask),
        .device_wdata(unused_device_wdata), .device_ready(1'b0), .device_rdata(32'b0),
        .pvr_valid, .pvr_last, .pvr_lmmode, .pvr_ready, .pvr_address, .pvr_data,
        .pvr_accept(unused_holly_outputs[48]), .holly_frame_valid(unused_holly_outputs[47]),
        .holly_frame_accept(unused_holly_outputs[49]),
        .holly_frame_done(unused_holly_outputs[46]), .holly_scene_fault(unused_holly_outputs[45]),
        .holly_frame_ready(1'b0), .holly_frame_x(unused_holly_outputs[44:35]),
        .holly_primitive_count({unused_count_high,unused_holly_outputs[34:25]}), .holly_frame_y(unused_holly_outputs[24:16]),
        .holly_frame_color(unused_holly_outputs[15:0]),
        .pvr_mem_valid, .pvr_mem_write, .pvr_mem_pio, .pvr_mem_last, .pvr_mem_address, .pvr_mem_mask,
        .pvr_hint_valid(unused_hint_valid), .pvr_hint_address(unused_hint_address), .pvr_hint_taken(1'b0),
        .pvr_bin_select(unused_bin_select), .pvr_texture_select(unused_texture_select),
        .pvr_bin_pending(1'b0), .pvr_bin_done(1'b0), .pvr_bin_unretired(1'b0),
        .pvr_mem_pack_next(2'd0), .pvr_mem_pack_prefetch(2'd0), .pvr_mem_pack_data(unused_pvr_mem_pack_data), .pvr_mem_pack_mask(unused_pvr_mem_pack_mask),
        .pvr_mem_wdata, .pvr_mem_ready, .pvr_mem_rdata, .texture_line('0), .pvr_region_line_available(1'b0), .pvr_region_snoop(1'b0), .pvr_region_snoop_line('0), .pvr_sdram_config, .pvr_sdram_refresh, .pvr_sdram_arb_config,
        .pvr_render_update, .pvr_render_word, .pvr_render_data, .pvr_ta_progress, .pvr_ta_next_opb, .pvr_ta_itp_current,
        .pvr_reference_tick, .pvr_soft_reset, .pvr_pixel_tick, .pvr_hblank, .pvr_vblank, .pvr_hsync(unused_pvr_hsync),
        .pvr_vsync(unused_pvr_vsync), .pvr_field_number, .pvr_raster_x, .pvr_raster_y,
        .pvr_video_start_x(unused_pvr_video_start_x), .pvr_video_start_y(unused_pvr_video_start_y),
        .pvr_fb_read_control(unused_pvr_fb_read_control), .pvr_fb_read_size(unused_pvr_fb_read_size),
        .trace_video_events(unused_trace_video_events),
        .pvr_video_control(unused_pvr_video_control), .pvr_scaler_control(unused_pvr_scaler_control),
        .pvr_fb_read_address, .pvr_border_color(unused_pvr_border_color),
        .holly_normal_event, .holly_external_level, .holly_error_event('0),
        .dbreq_mask(unused_dbreq_mask), .root_bus_split(unused_root_bus_split),
        .bavl_wait(unused_bavl_wait), .c2_priority(unused_c2_priority), .c2_max_burst(unused_c2_max_burst),
        .pvr_dma_trigger(unused_pvr_dma_trigger), .g2_dma_trigger(unused_g2_dma_trigger),
        .maple_tx_valid, .maple_tx_last, .maple_cancel, .maple_tx_ready, .maple_port, .maple_tx_operation,
        .maple_tx_data, .maple_system_control(unused_maple_system_control),
        .maple_rx_valid, .maple_rx_last, .maple_rx_ready, .maple_rx_data,
        .gd_dma_active, .gd_dma_read, .gd_dmarq, .gd_rx_valid, .gd_task_ready(1'b0), .gd_tx_ready, .gd_rx_ready, .gd_tx_valid, .gd_rx_data, .gd_tx_data,
        .g1_config_write(unused_g1_config_write), .g1_config_word(unused_g1_config_word), .g1_config_data(unused_g1_config_data),
        .g2_hardware_trigger, .g2_valid, .g2_write, .g2_pio, .g2_last, .g2_mask,
        .g2_channel, .g2_address, .g2_wdata,
        .g2_ready, .g2_rdata, .g2_timeout, .g2_ds_timeout(unused_g2_ds_timeout), .g2_tr_timeout(unused_g2_tr_timeout),
        .g2_modem_timeout(unused_g2_modem_timeout), .g2_modem_wait(unused_g2_modem_wait),
        .bus_tick(1'b0), .watchdog_tick(1'b0), .peripheral_tick(1'b0),
        .ext_mem_valid(unused_ext_mem_valid), .ext_mem_ready(1'b0), .ext_mem_line_done(1'b0), .ext_mem_rvalid(1'b0),
        .ext_mem_rmask(unused_ext_mem_rmask), .ext_mem_wstrb(unused_ext_mem_wstrb),
        .ext_mem_addr(unused_ext_mem_addr), .ext_mem_wdata(unused_ext_mem_wdata), .ext_mem_rdata(32'b0),
        .clk, .cpu_clk(clk), .reset(bram_reset), .rtc_tick(bram_rtc_tick), .irq_level(4'b0), .irq_event(12'b0),
        .sci_rxd(bram_sci_txd), .sci_sck(1'b1), .sci_txd(bram_sci_txd), .sci_txd_enable(unused_sci_txd_enable),
        .sci_sck_out(unused_sci_sck_out), .sci_sck_enable(unused_sci_sck_enable),
        .frequency_control(bram_frequency_control), .frequency_change(bram_freq_change),
        .processor_status(bram_processor_status), .standby(bram_standby), .deep_sleep(bram_deep_sleep),
        .peripheral_high_z(bram_high_z), .peripheral_pullup(bram_peripheral_pullup),
        .gpio_in(bram_gpio_in), .gpio_out(bram_gpio_out), .gpio_oe(bram_gpio_oe), .gpio_pullup(bram_gpio_pullup),
        .scif_rxd(1'b1), .scif_cts_n(1'b0), .scif_tick(1'b0),
        .scif_txd(unused_scif_txd), .scif_txd_enable(unused_scif_txd_enable), .scif_rts_n(unused_scif_rts_n),
        .nmi(bram_nmi), .nmi_while_blocked(1'b0), .irq_ack(bram_irq_ack), .load_we, .load_word_addr, .load_data,
        .retired(bram_retired), .retired_pc(bram_retired_pc),
        .fault(bram_fault), .fault_pc(bram_fault_pc), .framebuffer_write(unused_fb_write), .framebuffer_last_lane(unused_fb_last),
        .framebuffer_read(1'b0), .framebuffer_read_beat(2'b00), .framebuffer_row_beat(unused_fb_row_beat),
        .trace_render(unused_trace_render), .trace_ta(unused_trace_ta), .trace_fb_register(unused_trace_fb_register),
        .trace_c2dma(unused_trace_c2dma)
    );

    // A held or faulting EXECUTE must leave both scalar units idle.
    always @(posedge clk)
        if (!dut.core_reset && (dut.fp_arithmetic.start || dut.fp_trig.start))
            assert (!dut.execute_fault && !dut.ubc_wait && !dut.ubc_trap)
                else $fatal(1, "Rejected FP instruction launched at %h", dut.pc);

    assign ready = cycle % 5 == 4;
    always @(posedge clk)
        if (!bram_reset)
            assert (!bram_irq_ack || holly_irq_guest) else $fatal(1, "Unexpected diagnostic interrupt acknowledge");

    always @(posedge clk) begin
        rvalid <= 0;
        if (reset) begin
            cycle <= 0;
            latency <= 0;
            held <= 0;
            retire_count <= 0;
            read_count <= 0;
            retried_word_writes <= 0;
            qacr_area_writes <= 0;
            queue_zero_writes <= 0;
            direct_queue_writes <= 0;
            mapped_queue_writes <= 0;
            locked_reads <= 0;
            mapped_operand_reads <= 0;
            locked_writes <= 0;
            lock_open <= 0;
            queue_beat <= 0;
            resident_reads <= 0;
            resident_writes <= 0;
            conflict_reads <= 0;
            cold_store_line_reads <= 0;
            alias_reads <= 0;
            previous_retire_cycle <= 0;
        end else begin
            cycle <= cycle + 1;
            if (dut.dcache.request && dut.dcache.ready && dut.dcache.prepared)
                assert (dut.dcache.index == dut.dcache.prepared_index &&
                        dut.dcache.index[13:5] == dut.dcache.saved_index[13:5])
                    else $fatal(1, "Operand index changed between lookup and request");
            if (dut.sq_writeback)
                direct_queue_writes <= direct_queue_writes + 1;
            if (dut.fetch_consume && !dut.data_ready && dut.pipe_issue) begin
                assert (dut.data_complete && dut.pipe_done && !dut.data_bus_request &&
                        !dut.dcache.refill && !dut.dcache.request && !dut.data_pair_pending)
                    else $fatal(1, "Operand successor started before terminal completion");
            end else if (dut.fetch_consume && !dut.data_ready)
                assert ($past(dut.prefetch_ftrv) && (dut.fetch_instruction & 16'hf3ff) == 16'hf1fd)
                    else $fatal(1, "An unrelated instruction passed a pending operand refill");
            if (retired) begin
                if ($past(dut.pipe_commit)) begin
                    assert (!$past(dut.redirect));
                    if ($past(dut.start_slot)) begin
                        assert ($past(dut.next_pc) == retired_pc + 2 &&
                                $past(dut.fetch_pc) == $past(dut.delay_target))
                            else $fatal(1, "Branch did not hand off to its own slot");
                    end else if ($past(issued_slot)) begin
                        assert ($past(dut.next_pc) == $past(dut.delay_target) &&
                                $past(dut.fetch_pc) == $past(dut.next_pc) + 2)
                            else $fatal(1, "Slot did not hand off to its target");
                    end else begin
                        assert ($past(dut.next_pc) == retired_pc + 2 && $past(dut.fetch_pc) == retired_pc + 4)
                            else $fatal(1, "Sequential writeback did not advance exactly once");
                    end
                end else begin
                    assert ($past(dut.redirect) == ($past(dut.fetch_pc) != $past(dut.next_pc)))
                        else $fatal(1, "Fetch redirect changed at retirement");
                end
                assert (retired_pc[0] == 0) else $fatal(1, "Retired an odd PC");
                if (check_alias_load && retired_pc == 32'h14)
                    assert (dut.gpr[6] == 32'hffff_ff80) else $fatal(1, "Aliased load adjusted its base");
                if (check_warm_loop && (retired_pc == 32'h6 || retired_pc == 32'h8))
                    assert (cycle - previous_retire_cycle == 1)
                        else $fatal(1, "Warm sequential instruction took %0d clocks at %h", cycle - previous_retire_cycle, retired_pc);
                previous_retire_cycle <= cycle;
                retire_count <= retire_count + 1;
            end
            if (held)
                assert (valid && {addr, wdata, wstrb, locked, queue_write, rmask} == held_request)
                    else $fatal(1, "Request changed while backpressured");
            held <= valid && !ready;
            held_request <= {addr, wdata, wstrb, locked, queue_write, rmask};

            if (latency != 0) begin
                latency <= latency - 1;
                rvalid <= latency == 1;
            end
            if (lock_open)
                assert (locked) else $fatal(1, "Lock dropped before the TAS.B write was accepted");
            if (valid && ready && locked) begin
                if (!lock_open) begin
                    assert (wstrb == 0 && $onehot(rmask))
                        else $fatal(1, "TAS.B did not start with a single-byte read");
                    lock_open <= 1;
                    lock_addr <= addr;
                    lock_lane <= rmask;
                    locked_reads <= locked_reads + 1;
                end else begin
                    assert (addr == lock_addr && wstrb == lock_lane)
                        else $fatal(1, "An unrelated bus request interrupted TAS.B");
                    lock_open <= 0;
                    locked_writes <= locked_writes + 1;
                end
            end
            if (valid && ready) begin
                if (check_operand_ram)
                    assert (addr[31:26] != 6'b011111)
                        else $fatal(1, "Internal operand RAM accessed the external bus");
                if (queue_beat != 0)
                    assert (queue_write && queue_line == addr[31:5])
                        else $fatal(1, "A foreign request interrupted a store queue transfer");
                if (queue_write) begin
                    assert (wstrb == 4'hf && addr[4:2] == queue_beat)
                        else $fatal(1, "Invalid store queue write beat");
                    queue_line <= addr[31:5];
                    queue_beat <= queue_beat + 3'd1;
                end
                assert (latency == 0 && addr[1:0] == 0 &&
                        (addr[25:15] == 0 || (check_index_modes &&
                         (addr[31:5] inside {27'h0100010, 27'h0100080}) && wstrb == 0)) &&
                        (addr[28:26] == 0 || (check_qacr_area && addr[31:5] == 27'h0600011 && wstrb == 4'hf)))
                    else $fatal(1, "Unexpected memory request at %h", addr);
                if (wstrb == 0) begin
                    rdata <= ext_mem[addr[14:2]];
                    read_count <= read_count + 1;
                    case (addr & 32'hffff_ffe0)
                        32'h0000_0200: resident_reads <= resident_reads + 1;
                        32'h0000_4200: conflict_reads <= conflict_reads + 1;
                        32'h0000_0600: cold_store_line_reads <= cold_store_line_reads + 1;
                        32'h0000_0800: mapped_operand_reads <= mapped_operand_reads + 1;
                        32'ha000_0200: alias_reads <= alias_reads + 1;
                        default: ;
                    endcase
                    latency <= slow_prefetch && addr == 32'h8000_4200 ? 145 : 1 + cycle % 3;
                end else begin
                    if (check_data_cache && addr == 32'h604)
                        assert (cold_store_line_reads == 0)
                            else $fatal(1, "A store miss fetched a line before writing through");
                    if (queue_write && addr[31:5] == 27'h0600011)
                        qacr_area_writes <= qacr_area_writes + 1;
                    if (queue_write && addr[31:5] == 27'h10)
                        queue_zero_writes <= queue_zero_writes + 1;
                    if (queue_write && addr[31:5] == 27'h80)
                        mapped_queue_writes <= mapped_queue_writes + 1;
                    if (addr[31:5] == 27'h10)
                        resident_writes <= resident_writes + 1;
                    if (addr == 32'h1010)
                        retried_word_writes <= retried_word_writes + 1;
                    for (int lane = 0; lane < 4; lane++)
                        if (wstrb[lane])
                            ext_mem[addr[14:2]][8*lane +: 8] <= wdata[8*lane +: 8];
                end
            end
        end
    end

    task automatic emit(input int address, input logic [15:0] opcode);
        image[address >> 2][16*address[1] +: 16] = opcode;
    endtask

    task automatic literal(input int address, input logic [3:0] destination, input int pool);
        emit(address, {4'hd, destination, 8'((pool - ((address + 4) & ~3)) >> 2)});
    endtask

    task automatic start_bus;
        @(negedge clk);
        reset = 1;
        @(negedge clk);
        ext_mem = image;
        reset = 0;
    endtask

    task automatic expect_stop(input logic [3:0] cause, input logic [31:0] pc);
        wait (fault != 0);
        @(negedge clk);
        assert (fault == cause && fault_pc == pc)
            else $fatal(1, "Expected fault %d at %h, got %d at %h", cause, pc, fault, fault_pc);
        repeat (4) begin
            @(negedge clk);
            assert (!retired && fault == cause && fault_pc == pc)
                else $fatal(1, "Fault must stop the core until reset");
        end
    endtask

    initial begin
        image = '{default:32'hfffd_fffd};
        emit('h00, 'hd61d); // MOV.L @(0x74,PC),R6 (literal 0x78)
        emit('h02, 'he180); // MOV #-128,R1
        emit('h04, 'h2610); // MOV.B R1,@R6
        emit('h06, 'h7601); // ADD #1,R6
        emit('h08, 'h2610); // MOV.B R1,@R6
        emit('h0a, 'h6264); // MOV.B @R6+,R2
        emit('h0c, 'h2611); // MOV.W R1,@R6
        emit('h0e, 'h6361); // MOV.W @R6,R3
        emit('h10, 'h6465); // MOV.W @R6+,R4
        emit('h12, 'h2616); // MOV.L R1,@-R6
        emit('h14, 'h6666); // MOV.L @R6+,R6 (suppress postincrement)
        emit('h16, 'hd617); // MOV.L @(0x5c,PC),R6 (literal 0x74)
        emit('h18, 'h1611); // MOV.L R1,@(4,R6)
        emit('h1a, 'h5561); // MOV.L @(4,R6),R5
        emit('h1c, 'he07f); // MOV #127,R0
        emit('h1e, 'h8062); // MOV.B R0,@(2,R6)
        emit('h20, 'h8462); // MOV.B @(2,R6),R0
        emit('h22, 'h8163); // MOV.W R0,@(6,R6)
        emit('h24, 'h8563); // MOV.W @(6,R6),R0
        emit('h26, 'h887f); // CMP/EQ #127,R0
        emit('h28, 'h8d02); // BT/S 0x30
        emit('h2a, 'h0008); // CLRT in taken delay slot
        emit('h30, 'h8d06); // BT/S 0x40, untaken
        emit('h32, 'h1602); // MOV.L R0,@(8,R6), in the untaken delay slot
        emit('h34, 'hb014); // BSR 0x60
        emit('h36, 'he807); // MOV #7,R8
        emit('h38, 'h8800); // CMP/EQ #0,R0
        emit('h3a, 'h8b01); // BF 0x40, skip 0x3c without delay slot
        emit('h40, 'hd90b); // MOV.L @(0x2c,PC),R9 (literal 0x70)
        emit('h42, 'h9a14); // MOV.W @(0x28,PC),R10 (literal 0x6e)
        emit('h44, 'hc70a); // MOVA @(0x28,PC),R0
        emit('h46, 'h0009); // NOP
        emit('h48, 'he7ff); // MOV #-1,R7
        emit('h4a, 'he001); // MOV #1,R0
        emit('h4c, 'h370e); // ADDC R0,R7
        emit('h4e, 'ha003); // BRA 0x58
        emit('h50, 'h0129); // MOVT R1
        emit('h58, 'h370a); // SUBC R0,R7
        emit('h60, 'h7803); // ADD #3,R8
        emit('h62, 'h000b); // RTS
        emit('h64, 'h7802); // ADD #2,R8 in return slot
        emit('h6e, 'h8001);
        image['h70 >> 2] = 32'h1234_5678;
        image['h74 >> 2] = 32'h0000_0100;
        image['h78 >> 2] = 32'h0000_0200;
        image['h200 >> 2] = 32'b0;

        start_bus();
        for (int i = 0; i < 129; i++) begin
            @(negedge clk);
            load_we = 1;
            load_word_addr = 9'(i);
            // Let the BRAM core sleep after the same integer sequence.
            load_data = i == ('h58 >> 2) ? {16'h001b, image[i][15:0]} : image[i];
        end
        @(negedge clk);
        load_we = 0;
        bram_reset = 0;

        expect_stop(1, 'h5a);
        assert (retire_count == 41) else $fatal(1, "Unexpected retirement count %d", retire_count);
        assert (dut.gpr[1] == 1 && dut.gpr[2] == 32'hffff_ff80 &&
                dut.gpr[3] == 32'hffff_ff80 && dut.gpr[4] == 32'hffff_ff80 &&
                dut.gpr[5] == 32'hffff_ff80 && dut.gpr[6] == 'h100 &&
                dut.gpr[7] == 32'hffff_fffe && dut.gpr[8] == 12 &&
                dut.gpr[9] == 32'h1234_5678 && dut.gpr[10] == 32'hffff_8001 && dut.t)
            else $fatal(1, "Unexpected integer results R1=%h R6=%h R7=%h R8=%h R9=%h R10=%h",
                        dut.gpr[1], dut.gpr[6], dut.gpr[7], dut.gpr[8], dut.gpr[9], dut.gpr[10]);
        assert (ext_mem['h200 >> 2] == 32'hffff_ff80 && ext_mem['h100 >> 2][23:16] == 8'h7f &&
                ext_mem['h104 >> 2] == 32'h007f_ff80 && ext_mem['h108 >> 2] == 127)
            else $fatal(1, "Unexpected byte lanes or delayed store");
        wait (bram.system_cpu.sleeping);
        @(negedge clk);
        assert (bram_fault == 0 && bram_retired_pc == 'h5a &&
                bram.system_cpu.cpu.gpr[5] == 32'hffff_ff80 && bram.system_cpu.cpu.gpr[7] == dut.gpr[7] &&
                bram.system_cpu.cpu.gpr[9] == dut.gpr[9])
            else $fatal(1, "Synchronous BRAM execution diverged from stalled bus");

        check_alias_load = 0;
        emit('h00, 'h0008);
        emit('h02, 'h8d01); // untaken delayed branch
        emit('h04, 'hc700); // PC-relative instruction is prohibited in either delay slot
        start_bus();
        expect_stop(2, 4);
        assert (retire_count == 2) else $fatal(1, "Faulting slot retired");

        emit('h00, 'he101);
        emit('h02, 'h2115); // MOV.W R1,@-R1, unaligned
        start_bus();
        expect_stop(4, 2);
        assert (dut.gpr[1] == 1 && retire_count == 1) else $fatal(1, "Fault wrote its base");

        emit('h00, 'he103);
        emit('h02, 'h412b); // JMP @R1, odd target
        emit('h04, 'h7102);
        start_bus();
        expect_stop(3, 3);
        assert (dut.gpr[1] == 5 && retire_count == 3) else $fatal(1, "Jump slot did not retire");

        // SH7091 also accepts a zero word as a NOP, including in a JMP slot.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'he30c); // MOV #0x0c,R3
        emit('h02, 'h0018); // SETT
        emit('h04, 'h0000);
        emit('h06, 'h432b); // JMP @R3
        emit('h08, 'h0000);
        emit('h0c, 'h7301); // ADD #1,R3
        emit('h0e, 'h0001); // Reserved
        start_bus();
        expect_stop(1, 'h0e);
        assert (retire_count == 6 && dut.gpr[3] == 13 && dut.t)
            else $fatal(1, "Zero word changed state or interrupted the jump");

        // A forwarded condition must be sampled before the slot changes T.
        // On the untaken path both the slot and the next op stay sequential.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'he000);
        emit('h02, 'h8800); // CMP/EQ #0,R0
        emit('h04, 'h8f06); // BF/S, untaken
        emit('h06, 'h7001);
        emit('h08, 'h8d02); // BT/S, taken
        emit('h0a, 'h0008); // CLRT
        emit('h10, 'h8f02); // BF/S, taken
        emit('h12, 'h7002);
        emit('h18, 'ha000); // BRA 0x1c
        emit('h1a, 'h7004);
        emit('h1c, 'h7008);
        start_bus();
        do @(negedge clk); while (!(retired && retired_pc == 'h04));
        for (int k = 1; k <= 3; k++) begin
            @(negedge clk);
            assert (retired && retired_pc == 4 + 2*k)
                else $fatal(1, "Warm slot or untaken target did not overlap at step %0d", k);
        end
        expect_stop(1, 'h1e);
        assert (dut.gpr[0] == 15 && retire_count == 11)
            else $fatal(1, "Branch condition, target or slot replayed");

        // A taken local conditional can discard the presented successor
        // in execute. A branch to its own successor keeps that instruction.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'he101);
        emit('h02, 'h4110);
        emit('h04, 'h8902); // BT 0x0c
        emit('h06, 'h7101);
        emit('h0c, 'h4110);
        emit('h0e, 'h8bff); // BF 0x10
        emit('h10, 'h7105);
        start_bus();
        do @(negedge clk); while (!(retired && retired_pc == 'h04));
        assert (dut.pc == 'h0c && dut.fetch_pc == 'h0c);
        do @(negedge clk); while (!(retired && retired_pc == 'h0c));
        assert (cycle - previous_retire_cycle == 3)
            else $fatal(1, "Local conditional target took %0d cycles, expected 3", cycle - previous_retire_cycle);
        expect_stop(1, 'h12);
        assert (dut.gpr[1] == 4 && retire_count == 6)
            else $fatal(1, "Conditional redirect consumed the wrong successor");

        // The call and return both have a non-sequential, warm successor.
        // Check the interval from retirement of each slot to its target.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'he110); // MOV #0x10,R1
        emit('h02, 'h410b); // JSR @R1
        emit('h04, 'he001); // MOV #1,R0
        emit('h06, 'h7008); // ADD #8,R0
        emit('h10, 'h7002); // ADD #2,R0
        emit('h12, 'h000b); // RTS
        emit('h14, 'h7004); // ADD #4,R0
        start_bus();
        do @(negedge clk); while (!(retired && retired_pc == 'h10));
        assert (cycle - previous_retire_cycle == 3 && dut.gpr[0] == 3)
            else $fatal(1, "Call target did not overlap its delay slot");
        do @(negedge clk); while (!(retired && retired_pc == 'h06));
        assert (cycle - previous_retire_cycle == 3 && dut.gpr[0] == 15)
            else $fatal(1, "Return target did not overlap its delay slot");
        expect_stop(1, 'h08);
        assert (read_count == 8 && retire_count == 7) else $fatal(1, "Call or return replayed");

        // A store in the slot must cancel the speculative target and
        // invalidate its line before the target instruction is consumed.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'he30a); // MOV #0x0a,R3
        emit('h02, 'hd103); // MOV.L @(0x0c,PC),R1
        emit('h04, 'h432b); // JMP @R3
        emit('h06, 'h2311); // MOV.W R1,@R3
        emit('h0a, 'he20b);
        emit('h10, 'he223); // MOV #0x23,R2
        start_bus();
        expect_stop(1, 'h0c);
        assert (dut.gpr[2] == 'h23 && read_count == 24)
            else $fatal(1, "Delay-slot store left a stale target instruction");

        // One cold line fill, followed by hits through forward execution and
        // a taken backward branch. Consecutive ALU ops overlap fetch.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'he000); // MOV #0,R0
        emit('h02, 'h0009); // NOP
        emit('h04, 'h7001); // ADD #1,R0
        emit('h06, 'h8803); // CMP/EQ #3,R0
        emit('h08, 'h8bfc); // BF 0x04
        check_warm_loop = 1;
        start_bus();
        expect_stop(1, 'ha);
        assert (read_count == 8 && retire_count == 11 && dut.gpr[0] == 3)
            else $fatal(1, "Warm loop failed or reread its line (%0d reads)", read_count);
        check_warm_loop = 0;

        // Chase pointers backwards through one line. Each warm MOV.L
        // needs the preceding result as its address, including after fill.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'he140); // MOV #0x40,R1
        image['h40 >> 2] = 'h5c;
        for (int ptr = 'h44; ptr <= 'h5c; ptr += 4)
            image[ptr >> 2] = ptr - 4;
        for (int i = 1; i <= 8; i++)
            emit(2*i, 'h6112); // MOV.L @R1,R1
        start_bus();
        for (int i = 2; i <= 8; i++) begin
            do @(negedge clk); while (!(retired && retired_pc == 2*i));
            assert (cycle - previous_retire_cycle == 2 && dut.gpr[1] == 'h60 - 4*i)
                else $fatal(1, "Warm MOV.L at %h took %0d clocks, R1=%h",
                            retired_pc, cycle - previous_retire_cycle, dut.gpr[1]);
        end
        expect_stop(1, 'h12);
        assert (read_count == 16) else $fatal(1, "Warm pointer loads reread the line");

        // Both results of MOV.W @Rm+,Rn are live in the next ADD.
        // Reverse the source ordering and then chain two MOV.L loads.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'he140);
        emit('h02, 'h6215);
        emit('h04, 'h312c);
        emit('h06, 'h6015);
        emit('h08, 'h301c);
        emit('h0a, 'h6416);
        emit('h0c, 'h6516);
        image['h40 >> 2] = 'h1234_0004;
        image['h44 >> 2] = 'hfffc_5678;
        image['h48 >> 2] = 'hfedc_ba98;
        image['h4c >> 2] = 'h9876_5432;
        start_bus();
        for (int i = 2; i <= 4; i += 2) begin
            do @(negedge clk); while (!(retired && retired_pc == 2*i));
            assert (cycle - previous_retire_cycle == 1)
                else $fatal(1, "Double write stalled ALU at %h", retired_pc);
        end
        expect_stop(1, 'h0e);
        assert (read_count == 16 && dut.gpr[0] == 'h44 && dut.gpr[1] == 'h50 &&
                dut.gpr[2] == 4 && dut.gpr[4] == 'hfedc_ba98 && dut.gpr[5] == 'h9876_5432)
            else $fatal(1, "Postincrement lost a destination or address carry");

        // At a warm direct hit, T can prepare a same-line successor.
        // Confirm both address forms and stop speculation before the next
        // cache line. The miss must refill and restart the chain normally.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'he140);
        for (int i = 0; i < 10; i++) begin
            emit(2 + 2*i, 16'hf019 | (16'(i) << 8));
            image[16+i] = 'h4000_0000 + i;
        end
        emit('h16, 'he240);
        emit('h18, 'h5321);
        emit('h1a, 'h5422);
        emit('h1c, 'h5523);
        start_bus();
        for (int i = 1; i <= 10; i++) begin
            do @(negedge clk); while (!(retired && retired_pc == 2*i));
            if (i == 1 || i == 9)
                assert (cycle - previous_retire_cycle > 8)
                    else $fatal(1, "Missing cold FMOV refill at %h", retired_pc);
            else
                assert (cycle - previous_retire_cycle == (i == 2 || i == 10 ? 2 : 1))
                    else $fatal(1, "Sequential FMOV at %h took %0d clocks", retired_pc,
                                cycle - previous_retire_cycle);
        end
        for (int i = 13; i <= 14; i++) begin
            do @(negedge clk); while (!(retired && retired_pc == 2*i));
            assert (cycle - previous_retire_cycle == 1)
                else $fatal(1, "Sequential MOV.L did not consume the prepared word");
        end
        expect_stop(1, 'h1e);
        assert (read_count == 24 && dut.gpr[1] == 'h68 &&
                dut.gpr[3] == 'h4000_0001 && dut.gpr[4] == 'h4000_0002 && dut.gpr[5] == 'h4000_0003)
            else $fatal(1, "Sequential word selection changed an address or missed a line boundary");
        for (int i = 0; i < 5; i++)
            assert (dut.fpu_regs.fr_even[i] == 'h4000_0000 + 2*i &&
                    dut.fpu_regs.fr_odd[i] == 'h4000_0001 + 2*i)
                else $fatal(1, "Sequential FMOV word mismatch at pair %0d", i);

        // The second word of a paired FMOV gets its own prepared lookup.
        // Check the first hit after a cold fill and consecutive warm pairs.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'he140); // MOV #0x40,R1
        emit('h02, 'hf019); // FMOV.S @R1+,FR0
        emit('h04, 'hf119); // FMOV.S @R1+,FR1
        emit('h06, 'hf3fd); // FSCHG
        emit('h08, 'hf419); // FMOV @R1+,DR4
        emit('h0a, 'hf619); // FMOV @R1+,DR6
        for (int i = 0; i < 6; i++)
            image[16+i] = 'h1234_5670 + i;
        start_bus();
        for (int i = 2; i <= 5; i++) begin
            do @(negedge clk); while (!(retired && retired_pc == 2*i));
            if (i != 3)
                assert (cycle - previous_retire_cycle == (i == 2 ? 2 : i == 4 ? 6 : 5))
                    else $fatal(1, "Warm FMOV at %h took %0d clocks", retired_pc, cycle - previous_retire_cycle);
        end
        expect_stop(1, 'h0c);
        assert (read_count == 16 && dut.gpr[1] == 'h58 &&
                dut.fpu_regs.fr_even[0] == 'h1234_5670 && dut.fpu_regs.fr_odd[0] == 'h1234_5671 &&
                dut.fpu_regs.fr_even[2] == 'h1234_5672 && dut.fpu_regs.fr_odd[2] == 'h1234_5673 &&
                dut.fpu_regs.fr_even[3] == 'h1234_5674 && dut.fpu_regs.fr_odd[3] == 'h1234_5675)
            else $fatal(1, "Warm FMOV lost register order, postincrement or cache residency");

        // A prepared copy-back store skips the tag check stage but still
        // writes the selected byte and dirties the line before retirement.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        literal('h02, 2, 'h84);
        emit('h04, 'h2122); // CCR=ICE|OCE
        emit('h06, 'he140);
        emit('h08, 'he55a);
        emit('h0a, 'h6312); // fill 0x40
        emit('h0c, 'h2150); // MOV.B R5,@R1
        emit('h0e, 'h6412); // MOV.L @R1,R4
        literal('h10, 7, 'h88);
        emit('h12, 'h6672); // evict the dirty line
        image['h80 >> 2] = 'hff00_001c;
        image['h84 >> 2] = 'h101;
        image['h88 >> 2] = 'h4040;
        image['h40 >> 2] = 'h1122_3344;
        image['h4040 >> 2] = 'h5566_7788;
        start_bus();
        do @(negedge clk); while (!(retired && retired_pc == 'h0c));
        assert (cycle - previous_retire_cycle == 2 && ext_mem['h40 >> 2] == 'h1122_3344)
            else $fatal(1, "Warm copy-back store took %0d clocks or wrote through", cycle - previous_retire_cycle);
        expect_stop(1, 'h14);
        assert (dut.gpr[3] == 'h1122_3344 && dut.gpr[4] == 'h1122_335a &&
                dut.gpr[6] == 'h5566_7788 && ext_mem['h40 >> 2] == 'h1122_335a)
            else $fatal(1, "Dirty byte or tag lost on a prepared store hit");

        // Two partial stores must forward the merged word through both
        // RAM collisions. A following same-index miss must see dirty and
        // write back that line, including an independently updated word.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        literal('h02, 2, 'h84);
        emit('h04, 'h2122); // CCR=ICE|OCE
        emit('h06, 'he140);
        emit('h08, 'he241);
        emit('h0a, 'he344);
        emit('h0c, 'he55a);
        literal('h0e, 7, 'h88);
        emit('h10, 'h6812); // fill 0x40
        emit('h12, 'h2150); // MOV.B R5,@R1
        emit('h14, 'h2250); // MOV.B R5,@R2
        emit('h16, 'h6412); // MOV.L @R1,R4
        emit('h18, 'h2351); // MOV.W R5,@R3
        emit('h1a, 'h6672); // conflict on index, different tag
        image['h80 >> 2] = 'hff00_001c;
        image['h84 >> 2] = 'h101;
        image['h88 >> 2] = 'h4044;
        image['h40 >> 2] = 'h1122_3344;
        image['h44 >> 2] = 'haabb_ccdd;
        image['h4044 >> 2] = 'h5566_7788;
        start_bus();
        for (int i = 'ha; i <= 'hc; i++) begin
            do @(negedge clk); while (!(retired && retired_pc == 2*i));
            assert (cycle - previous_retire_cycle == 2)
                else $fatal(1, "Store chain at %h took %0d clocks", retired_pc, cycle - previous_retire_cycle);
        end
        expect_stop(1, 'h1c);
        assert (dut.gpr[8] == 'h1122_3344 && dut.gpr[4] == 'h1122_5a5a &&
                dut.gpr[6] == 'h5566_7788 && ext_mem['h40 >> 2] == 'h1122_5a5a &&
                ext_mem['h44 >> 2] == 'haabb_005a)
            else $fatal(1, "Store forwarding lost bytes or dirty metadata");

        // These taken branches and a register jump all target the existing
        // fetch address. The prefetched instruction remains valid.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'h0018); // SETT
        emit('h02, 'h89ff); // BT 0x04
        emit('h04, 'h0008); // CLRT
        emit('h06, 'h8bff); // BF 0x08
        emit('h08, 'he10e); // MOV #0x0e,R1
        emit('h0a, 'h412b); // JMP @R1
        emit('h0c, 'he201); // delay slot
        emit('h0e, 'h7202); // increment the slot result
        start_bus();
        expect_stop(1, 'h10);
        assert (retire_count == 8 && read_count == 8 && dut.gpr[2] == 3)
            else $fatal(1, "Branch to the prefetched successor lost its instruction");

        // Write the next instruction after it was fetched from the same line.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'he306); // MOV #6,R3
        emit('h02, 'hd103); // MOV.L @(0x0c,PC),R1 (literal at 0x10)
        emit('h04, 'h2311); // MOV.W R1,@R3
        emit('h06, 'he20b); // Replaced by MOV #0x23,R2
        emit('h10, 'he223);
        start_bus();
        expect_stop(1, 'h8);
        assert (dut.gpr[2] == 'h23 && read_count == 24)
            else $fatal(1, "Self-modifying store gave opcode result %h with %0d reads", dut.gpr[2], read_count);

        // The call target shares a cache index with the caller. The return
        // must miss and use the caller tag and instruction bytes again.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'hd303); // MOV.L @(0x0c,PC),R3 (literal at 0x10)
        emit('h02, 'h430b); // JSR @R3
        emit('h04, 'he001); // MOV #1,R0 (call slot)
        emit('h06, 'h7008); // ADD #8,R0 (return address)
        image['h10 >> 2] = 'h2000;
        emit('h2000, 'h7002);
        emit('h2002, 'h000b); // RTS
        emit('h2004, 'h7004); // ADD #4,R0 (return slot)
        start_bus();
        expect_stop(1, 'h8);
        assert (dut.gpr[0] == 15 && read_count == 32)
            else $fatal(1, "Conflicting instruction tags or redirect were mishandled");

        // Fetches to the P2 alias bypass the cache and read a single word.
        image['h10 >> 2] = 'ha000_2000;
        start_bus();
        expect_stop(1, 'h8);
        assert (dut.gpr[0] == 15 && read_count == 19)
            else $fatal(1, "Uncached P2 instruction fetch unexpectedly refilled");

        // Cache one operand line, write two partial words through it, and
        // confirm the modified bytes are served from M20K on subsequent hits.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'hd311); // MOV.L @(0x44,PC),R3 (literal at 0x48)
        emit('h02, 'h6132); // MOV.L @R3,R1 (cold)
        emit('h04, 'h6232); // MOV.L @R3,R2 (warm)
        emit('h06, 'he0af); // MOV #-81,R0
        emit('h08, 'h8032); // MOV.B R0,@(2,R3)
        emit('h0a, 'h6c32); // MOV.L @R3,R12
        emit('h0c, 'he07f); // MOV #127,R0
        emit('h0e, 'h8130); // MOV.W R0,@(0,R3)
        emit('h10, 'h6532); // MOV.L @R3,R5
        emit('h12, 'hd60e); // MOV.L literal into R6 (0x4c)
        emit('h14, 'h6d62); // MOV.L @R6,R13, conflicting data index
        emit('h16, 'h6832); // MOV.L @R3,R8, refill original line
        emit('h18, 'hd70d); // MOV.L literal into R7 (0x50)
        emit('h1a, 'h6972); // MOV.L @R7,R9, uncached alias
        emit('h1c, 'he02b); // MOV #43,R0
        emit('h1e, 'h2702); // MOV.L R0,@R7, invalidate cached copy
        emit('h20, 'h6a32); // MOV.L @R3,R10, reload after alias write
        emit('h22, 'hd40c); // MOV.L literal into R4 (0x54)
        emit('h24, 'h2402); // MOV.L R0,@R4, cold write without allocation
        emit('h26, 'h6b42); // MOV.L @R4,R11, first fill of that line
        image['h48 >> 2] = 'h204;
        image['h4c >> 2] = 'h4204;
        image['h50 >> 2] = 'ha000_0204;
        image['h54 >> 2] = 'h604;
        image['h204 >> 2] = 'h1234_5678;
        image['h4204 >> 2] = 'h8765_4321;
        check_data_cache = 1;
        start_bus();
        expect_stop(1, 'h28);
        assert (dut.gpr[1] == 'h1234_5678 && dut.gpr[2] == 'h1234_5678 &&
                dut.gpr[12] == 'h12af_5678 && dut.gpr[5] == 'h12af_007f &&
                dut.gpr[13] == 'h8765_4321 && dut.gpr[8] == 'h12af_007f &&
                dut.gpr[9] == 'h12af_007f && dut.gpr[10] == 'h2b && dut.gpr[11] == 'h2b)
            else $fatal(1, "Operand cache lane update, conflict, or alias result was incorrect");
        assert (resident_reads == 24 && conflict_reads == 8 &&
                cold_store_line_reads == 8 && alias_reads == 1 &&
                ext_mem['h204 >> 2] == 'h2b && ext_mem['h604 >> 2] == 'h2b)
            else $fatal(1, "Unexpected external traffic: resident=%0d conflict=%0d cold=%0d alias=%0d",
                        resident_reads, conflict_reads, cold_store_line_reads, alias_reads);

        // Install entries through the CPU's P4 registers and LDTLB. Enable
        // translation, access a remapped operand, and jump into the mapped page.
        check_data_cache = 0;
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80); // PTEH address
        literal('h02, 2, 'h84); // Virtual page zero, ASID 7
        emit('h04, 'h2122); // MOV.L R2,@R1
        literal('h06, 3, 'h88); // Physical page zero
        emit('h08, 'h1131); // MOV.L R3,@(4,R1) (PTEL)
        emit('h0a, 'h0038); // LDTLB
        literal('h0c, 4, 'h8c); // URC=1
        emit('h0e, 'h1144); // MOV.L R4,@(16,R1) (MMUCR)
        literal('h10, 2, 'h90); // Virtual page one
        emit('h12, 'h2122);
        literal('h14, 3, 'h94); // Physical page two
        emit('h16, 'h1131);
        emit('h18, 'h0038);
        emit('h1a, 'he401); // MOV #1,R4 (AT)
        emit('h1c, 'h1144);
        literal('h1e, 5, 'h98); // Operand VA
        emit('h20, 'h6652); // MOV.L @R5,R6
        emit('h22, 'he033);
        emit('h24, 'h8052); // MOV.B R0,@(2,R5)
        emit('h26, 'h6852);
        literal('h28, 9, 'h9c); // Target VA
        emit('h2a, 'h492b);
        emit('h2c, 'h0009);
        image['h80 >> 2] = 'hff00_0000;
        image['h84 >> 2] = 7;
        image['h88 >> 2] = 'h0000_016d;
        image['h8c >> 2] = 'h0000_0400;
        image['h90 >> 2] = 'h0000_0407;
        image['h94 >> 2] = 'h0000_096d;
        image['h98 >> 2] = 'h410;
        image['h9c >> 2] = 'h400;
        image['h810 >> 2] = 'h1234_5678;
        emit('h800, 'he92a); // Only reachable by translated instruction fetch.
        start_bus();
        expect_stop(1, 'h402);
        assert (dut.gpr[6] == 'h1234_5678 && dut.gpr[8] == 'h1233_5678 &&
                dut.gpr[9] == 'h2a && ext_mem['h810 >> 2] == 'h1233_5678)
            else $fatal(1, "CPU translation or cache use produced incorrect results");

        // A translated page's WT bit overrides the CCR's direct-area mode.
        image['h94 >> 2] = 'h0000_096c;
        emit('h20, 'he05a);
        emit('h22, 'h2500); // MOV.B R0,@R5
        emit('h24, 'h6852); // Read the updated cache word.
        emit('h26, 'hfffd);
        start_bus();
        expect_stop(1, 'h26);
        assert (dut.gpr[8] == 'h1234_565a && ext_mem['h810 >> 2] == 'h1234_5678 &&
                mapped_operand_reads == 8)
            else $fatal(1, "TLB WT=0 did not select copy-back over CCR.WT");
        emit('h20, 'h6652);
        emit('h22, 'he033);
        emit('h24, 'h8052);
        emit('h26, 'h6852);

        // A TAS.B lookup is a store permission check. It must never issue
        // even the read on a read-only or clean page.
        emit('h20, 'h451b); // TAS.B @R5 (VA 0x410)
        image['h810 >> 2] = 'h1122_3300;
        image['h94 >> 2] = 'h0000_0969; // Writable, D=0
        start_bus();
        expect_stop(8, 'h20);
        assert (dut.expevt == 'h080 && dut.mmu.tea == 'h410 && dut.sr[0] == 0 &&
                mapped_operand_reads == 0 && locked_reads == 0 && ext_mem['h810 >> 2] == 'h1122_3300)
            else $fatal(1, "Initial-write exception issued a TAS.B access or changed T");

        image['h94 >> 2] = 'h0000_094d; // Read-only, D=1
        start_bus();
        expect_stop(7, 'h20);
        assert (dut.expevt == 'h0c0 && dut.mmu.tea == 'h410 && dut.sr[0] == 0 &&
                mapped_operand_reads == 0 && locked_reads == 0 && ext_mem['h810 >> 2] == 'h1122_3300)
            else $fatal(1, "Protected TAS.B issued a memory access or changed T");

        // OCBI uses write permission even on a cache miss. OCBP and
        // OCBWB use read permission and issue no fills on a cache miss.
        emit('h20, 'h0593); // OCBI @R5
        start_bus();
        expect_stop(7, 'h20);
        assert (dut.expevt == 'h0c0 && dut.mmu.tea == 'h410 && mapped_operand_reads == 0)
            else $fatal(1, "OCBI did not check store permission on a cache miss");
        emit('h20, 'h05a3); // OCBP @R5
        emit('h22, 'h05b3); // OCBWB @R5
        emit('h24, 'hfffd);
        start_bus();
        expect_stop(1, 'h24);
        assert (mapped_operand_reads == 0 && ext_mem['h810 >> 2] == 'h1122_3300)
            else $fatal(1, "OCBP or OCBWB rejected a read-only page or performed a refill");

        // Read-only byte test still succeeds through that same mapping.
        emit('h20, 'h451e); // LDC R5,GBR
        emit('h22, 'he000);
        emit('h24, 'hcc80); // TST.B #0x80,@(R0,GBR)
        emit('h26, 'h0829); // MOVT R8
        emit('h28, 'hfffd);
        start_bus();
        expect_stop(1, 'h28);
        assert (dut.gpr[8] == 1 && mapped_operand_reads == 8 && locked_reads == 0 &&
                ext_mem['h810 >> 2] == 'h1122_3300)
            else $fatal(1, "TST.B did not behave as a read");
        emit('h24, 'hcf80); // OR.B #0x80,@(R0,GBR)
        start_bus();
        expect_stop(7, 'h24);
        assert (dut.expevt == 'h0c0 && dut.mmu.tea == 'h410 && mapped_operand_reads == 0 &&
                ext_mem['h810 >> 2] == 'h1122_3300)
            else $fatal(1, "Protected OR.B issued a memory access");

        image['h94 >> 2] = 'h0000_096d;
        emit('h20, 'h6652);
        emit('h22, 'he033);
        emit('h24, 'h8052);
        emit('h26, 'h6852);
        literal('h28, 9, 'h9c);

        image['h98 >> 2] = 'hc10; // Leave this virtual page unmapped.
        start_bus();
        expect_stop(5, 'h20);
        assert (dut.mmu.tea == 'hc10) else $fatal(1, "Data miss did not retain its virtual address");

        image['h98 >> 2] = 'h410;
        image['h9c >> 2] = 'hc00;
        start_bus();
        expect_stop(5, 'hc00);
        assert (dut.mmu.tea == 'hc00) else $fatal(1, "Fetch miss did not retain its virtual address");

        // Keep the first page mapping from the MMU boot fixture. The handler
        // runs from a direct P2 alias and installs a mapping using exception PTEH.
        literal('h1e, 10, 'ha0);
        emit('h20, 'h4a2e); // LDC R10,VBR
        emit('h22, 'h0b22); // STC VBR,R11
        emit('h24, 'hef7c); // MOV #0x7c,R15, for SGR verification
        emit('h26, 'he001); // User SR with T set
        emit('h28, 'h400e); // LDC R0,SR (enable exceptions, select bank zero)
        literal('h2a, 5, 'h98);
        emit('h2c, 'he015); // Distinct user R0
        emit('h2e, 'h6652); // MOV.L @R5,R6, initially faults
        emit('h30, 'h0729); // MOVT R7
        emit('h32, 'hc317); // TRAPA #0x17, general vector
        image['h98 >> 2] = 'hc10;
        image['ha0 >> 2] = 'ha000_1000;
        image['h1010 >> 2] = 'h1357_2468;

        emit('h1400, 'h0842); // STC SPC,R8
        emit('h1402, 'h0932); // STC SSR,R9
        emit('h1404, 'h0a3a); // STC SGR,R10
        literal('h1406, 1, 'h1440);
        emit('h1408, 'h5c19); // MOV.L @(0x24,R1),R12 (EXPEVT)
        emit('h140a, 'h5d13); // MOV.L @(0x0c,R1),R13 (TEA)
        literal('h140c, 2, 'h1444);
        emit('h140e, 'h1121); // MOV.L R2,@(4,R1) (PTEL)
        emit('h1410, 'h0038); // LDTLB
        emit('h1412, 'h493e); // LDC R9,SSR
        emit('h1414, 'h484e); // LDC R8,SPC
        emit('h1416, 'he0ff); // Handler R0 is in bank one
        emit('h1418, 'h002b); // RTE
        emit('h141a, 'h7001); // ADD #1,R0 using the restored bank
        image['h1440 >> 2] = 'hff00_0000;
        image['h1444 >> 2] = 'h0000_116d;
        literal('h1100, 1, 'h1110);
        emit('h1102, 'h5e18); // MOV.L @(0x20,R1),R14 (TRA)
        image['h1110 >> 2] = 'hff00_0000;

        start_bus();
        expect_stop(1, 'ha000_1104);
        assert (dut.gpr_storage[0] == 'h16 && dut.gpr_storage[16] == 'hffff_ffff &&
                dut.gpr_storage[6] == 'h1357_2468 && dut.gpr_storage[7] == 1 &&
                dut.gpr[8] == 'h2e && dut.gpr[9] == 1 && dut.gpr[10] == 'h7c &&
                dut.gpr[11] == 'ha000_1000 && dut.gpr[12] == 'h40 && dut.gpr[13] == 'hc10 &&
                dut.gpr[14] == 'h5c && dut.spc == 'h34 && dut.ssr == 1)
            else $fatal(1, "Read miss, RTE slot, banked registers or TRAPA did not resume correctly");

        emit('h2e, 'h452b); // JMP @R5, missing instruction page
        emit('h30, 'h0009);
        emit('h1010, 'he64d); // First opcode at the translated target
        emit('h1012, 'hc317);
        start_bus();
        expect_stop(1, 'ha000_1104);
        assert (dut.gpr_storage[6] == 'h4d && dut.gpr[8] == 'hc10 && dut.gpr[12] == 'h40 &&
                dut.gpr[13] == 'hc10 && dut.spc == 'hc14)
            else $fatal(1, "Instruction miss did not restart the remapped fetch");

        emit('h2e, 'hb007); // BSR 0x40
        emit('h30, 'h2502); // MOV.L R0,@R5 in the delay slot (store miss)
        emit('h40, 'hc317);
        start_bus();
        expect_stop(1, 'ha000_1104);
        assert (dut.gpr[8] == 'h2e && dut.gpr[12] == 'h60 && dut.gpr[13] == 'hc10 &&
                dut.pr == 'h32 && dut.spc == 'h42 && retried_word_writes == 1 &&
                ext_mem['h1010 >> 2] == 'h16)
            else $fatal(1, "Store miss did not replay the branch and store exactly once");

        // The first MAC.L read hits an existing mapping. The second misses.
        // Inspect the register state from the handler before retrying via RTE.
        emit('h2c, 'he660); // First operand at VA 0x60
        emit('h2e, 'h0028); // CLRMAC
        emit('h30, 'h065f); // MAC.L @R5+,@R6+
        emit('h32, 'hc317);
        image['h60 >> 2] = 32'hffff_fffd;
        image['h1010 >> 2] = 7;
        emit('h1416, 'h021a); // STS MACL,R2 while handling the miss
        start_bus();
        wait (retired && retired_pc == 'ha000_1416);
        assert (dut.gpr_storage[5] == 'hc10 && dut.gpr_storage[6] == 'h60 &&
                dut.gpr[2] == 0 && dut.mach == 0)
            else $fatal(1, "MAC.L changed state before the second read");
        expect_stop(1, 'ha000_1104);
        assert (dut.gpr[8] == 'h30 && dut.gpr[12] == 'h40 && dut.gpr[13] == 'hc10 &&
                dut.gpr_storage[5] == 'hc14 &&
                dut.gpr_storage[6] == 'h64 && {dut.mach, dut.macl} == -64'd21)
            else $fatal(1, "MAC.L failed to retry the second operand fault");

        // User GBR stack access retries its translated read and increments
        // the source only after the handler installs the mapping.
        emit('h2e, 'h4517); // LDC.L @R5+,GBR
        emit('h30, 'h0612); // STC GBR,R6
        start_bus();
        expect_stop(1, 'ha000_1104);
        assert (dut.gpr[8] == 'h2e && dut.gpr[12] == 'h40 && dut.gpr[13] == 'hc10 &&
                dut.gpr_storage[5] == 'hc14 && dut.gpr_storage[6] == 7)
            else $fatal(1, "LDC.L did not retry through a TLB miss");

        emit('h2e, 'h451b); // TAS.B @R5, initially unmapped
        emit('h30, 'h0629); // MOVT R6
        image['h1010 >> 2] = 'h1122_3300;
        start_bus();
        expect_stop(1, 'ha000_1104);
        assert (dut.gpr[8] == 'h2e && dut.gpr[12] == 'h60 && dut.gpr[13] == 'hc10 &&
                dut.gpr_storage[6] == 1 && locked_reads == 1 && locked_writes == 1 &&
                retried_word_writes == 1 && ext_mem['h1010 >> 2] == 'h1122_3380)
            else $fatal(1, "TAS.B write-class miss did not retry exactly once");

        emit('h2e, 'hf3fd); // FSCHG
        emit('h30, 'hf059); // FMOV @R5+,DR0, initially unmapped
        image['h1010 >> 2] = 'h89ab_cdef;
        image['h1014 >> 2] = 'h1234_5678;
        start_bus();
        expect_stop(1, 'ha000_1104);
        assert (dut.gpr[8] == 'h30 && dut.gpr[12] == 'h40 && dut.gpr[13] == 'hc10 &&
                dut.gpr_storage[5] == 'hc18 && dut.fpu_regs.fr_even[0] == 'h89ab_cdef &&
                dut.fpu_regs.fr_odd[0] == 'h1234_5678)
            else $fatal(1, "Paired FMOV did not restart through a TLB miss");

        // Supervisor can read SR and clear MD. A user execution of LDTLB
        // must fault before changing the TLB state.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'h0102); // STC SR,R1
        emit('h02, 'he000); // MOV #0,R0
        emit('h04, 'h400e); // LDC R0,SR
        emit('h06, 'h0038); // LDTLB
        start_bus();
        expect_stop(1, 'h100);
        assert (dut.gpr_storage[17] == 'h7000_00f0 && dut.spc == 6 &&
                dut.ssr == 0 && dut.mmu.utlb_valid == 0)
            else $fatal(1, "Supervisor-only MMU control was not enforced");
        emit('h06, 'h001b); // SLEEP is also privileged.
        start_bus();
        expect_stop(1, 'h100);
        assert (dut.spc == 6 && dut.ssr == 0)
            else $fatal(1, "User SLEEP did not take an illegal instruction exception");

        // Signed overflow, subtract-with-borrow, rotate through T, and the
        // negative multiple-of-32 register-controlled shift special case.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        emit('h02, 'he201); // MOV #1,R2
        emit('h04, 'h312f); // ADDV R2,R1
        emit('h06, 'h0829); // MOVT R8
        emit('h08, 'h312b); // SUBV R2,R1
        emit('h0a, 'h0929); // MOVT R9
        emit('h0c, 'h632a); // NEGC R2,R3
        emit('h0e, 'h4324); // ROTCL R3
        emit('h10, 'he4e0); // MOV #-32,R4
        emit('h12, 'h6533); // MOV R3,R5
        emit('h14, 'h454c); // SHAD R4,R5
        emit('h16, 'h6633); // MOV R3,R6
        emit('h18, 'h464d); // SHLD R4,R6
        emit('h1a, 'h673c); // EXTU.B R3,R7
        emit('h1c, 'h6a3f); // EXTS.W R3,R10
        emit('h1e, 'he000); // MOV #0,R0
        emit('h20, 'hcb80); // OR #0x80,R0
        emit('h22, 'hca01); // XOR #1,R0
        emit('h24, 'hc981); // AND #0x81,R0
        emit('h26, 'hc802); // TST #2,R0
        emit('h28, 'h0b29); // MOVT R11
        emit('h2a, 'h4005); // ROTR R0
        emit('h2c, 'h6c08); // SWAP.B R0,R12
        emit('h2e, 'h6d09); // SWAP.W R0,R13
        emit('h30, 'h2dcd); // XTRCT R12,R13
        emit('h32, 'he000); // MOV #0,R0
        emit('h34, 'h4010); // DT R0 (wrap)
        emit('h36, 'h4015); // CMP/PL R0
        emit('h38, 'h0e29); // MOVT R14
        image['h80 >> 2] = 'h7fff_ffff;
        start_bus();
        expect_stop(1, 'h3a);
        assert (dut.gpr[1] == 'h7fff_ffff && dut.gpr[8] == 1 && dut.gpr[9] == 1 &&
                dut.gpr[3] == 'hffff_fffd && dut.gpr[5] == 'hffff_ffff && dut.gpr[6] == 0 &&
                dut.gpr[7] == 253 && dut.gpr[10] == 'hffff_fffd && dut.gpr[11] == 1 &&
                dut.gpr[12] == 'h8000_4000 && dut.gpr[13] == 'h4000_0040 &&
                dut.gpr[0] == 'hffff_ffff && dut.gpr[14] == 0)
            else $fatal(1, "Extended integer flags, shifts or register destinations were incorrect");

        // DT must forward the decremented result and T together. Move
        // through a chain of fixed shifts, signs and T-dependent rotates.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'he101); // MOV #1,R1
        emit('h02, 'h4110); // DT R1
        emit('h04, 'h4124); // ROTCL R1
        emit('h06, 'h4128); // SHLL16 R1
        emit('h08, 'h4119); // SHLR8 R1
        emit('h0a, 'h4115); // CMP/PL R1
        emit('h0c, 'h4125); // ROTCR R1
        emit('h0e, 'h4111); // CMP/PZ R1
        emit('h10, 'h0229); // MOVT R2
        start_bus();
        do @(negedge clk); while (!(retired && retired_pc == 'h00));
        for (int k = 1; k <= 8; k++) begin
            @(negedge clk);
            assert (retired && retired_pc == 2*k)
                else $fatal(1, "Fixed integer chain stalled at step %0d", k);
        end
        expect_stop(1, 'h12);
        assert (dut.gpr[1] == 32'h8000_0080 && dut.gpr[2] == 0)
            else $fatal(1, "Direct integer results or T forwarding incorrect");

        // The software division sequences use Q/M/T across 32 DIV1 steps.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'he007); // Divisor 7 in R0
        emit('h02, 'he100); // High dividend in R1
        emit('h04, 'he264); // Low dividend 100
        emit('h06, 'h0019); // DIV0U
        for (int step = 0; step < 32; step++) begin
            emit('h08 + 4*step, 'h4224); // ROTCL R2
            emit('h0a + 4*step, 'h3104); // DIV1 R0,R1
        end
        emit('h88, 'h4224);
        emit('h8a, 'he300); // Zero for signed-quotient correction
        emit('h8c, 'h323e); // ADDC R3,R2
        start_bus();
        expect_stop(1, 'h8e);
        assert (dut.gpr[2] == 14) else $fatal(1, "Unsigned DIV1 quotient is %h", dut.gpr[2]);

        emit('h02, 'he1ff); // Sign extension for a negative dividend
        emit('h04, 'he29b); // One's complement representation of -100
        emit('h06, 'h2107); // DIV0S R0,R1
        start_bus();
        expect_stop(1, 'h8e);
        assert (dut.gpr[2] == 'hffff_fff2) else $fatal(1, "Signed DIV1 quotient is %h", dut.gpr[2]);

        // Exercise DSP partial products with opposite signed/unsigned high
        // words, and verify short multiplies leave MACH intact.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        emit('h02, 'he2ff);
        emit('h04, 'h312d); // DMULS.L R2,R1
        emit('h06, 'h080a); // STS MACH,R8
        emit('h08, 'h091a); // STS MACL,R9
        emit('h0a, 'h3125); // DMULU.L R2,R1
        emit('h0c, 'h0a0a);
        emit('h0e, 'h0b1a);
        literal('h10, 1, 'h84);
        emit('h12, 'h212f); // MULS.W R2,R1
        emit('h14, 'h0c1a);
        emit('h16, 'h212e); // MULU.W R2,R1
        emit('h18, 'h0d1a);
        emit('h1a, 'h0127); // MUL.L R2,R1
        emit('h1c, 'h0e1a);
        emit('h1e, 'h0f0a);
        image['h80 >> 2] = 'h8000_0000;
        image['h84 >> 2] = 'h0000_8000;
        start_bus();
        expect_stop(1, 'h20);
        assert (dut.gpr[8] == 0 && dut.gpr[9] == 'h8000_0000 &&
                dut.gpr[10] == 'h7fff_ffff && dut.gpr[11] == 'h8000_0000 &&
                dut.gpr[12] == 'h0000_8000 && dut.gpr[13] == 'h7fff_8000 &&
                dut.gpr[14] == 'hffff_8000 && dut.gpr[15] == 'h7fff_ffff)
            else $fatal(1, "Multiply signedness, width, or MACH preservation was incorrect");

        // Same-register operands consume two consecutive addresses. The
        // second MAC.W uses separate bases and carries across MACL.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'he140);
        emit('h02, 'he244);
        emit('h04, 'h0028);
        emit('h06, 'h411f); // MAC.W @R1+,@R1+
        emit('h08, 'h080a); // STS MACH,R8
        emit('h0a, 'h091a); // STS MACL,R9
        emit('h0c, 'h412f); // MAC.W @R2+,@R1+
        emit('h0e, 'h0a0a);
        emit('h10, 'h0b1a);
        image['h40 >> 2] = 32'h0003_fffe; // -2 * 3
        image['h44 >> 2] = 32'h0002_0005; // 5 * 5
        start_bus();
        expect_stop(1, 'h12);
        assert (dut.gpr[1] == 'h46 && dut.gpr[2] == 'h46 &&
                dut.gpr[8] == 'hffff_ffff && dut.gpr[9] == 'hffff_fffa &&
                dut.gpr[10] == 0 && dut.gpr[11] == 19)
            else $fatal(1, "MAC.W sign, carry or shared-base postincrement was incorrect");

        emit('h02, 'he245); // Misalign the second MAC.W's other operand
        start_bus();
        expect_stop(4, 'hc);
        assert (dut.mmu.tea == 'h45 && dut.gpr[1] == 'h44 && dut.gpr[2] == 'h45 &&
                {dut.mach, dut.macl} == -64'd6)
            else $fatal(1, "Misaligned second MAC.W operand changed architectural state");

        // Saturation at both limits. The MACH upper half survives MAC.L
        // saturation and the MACH low bit records MAC.W overflow.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'h0058); // SETS
        literal('h02, 3, 'h80);
        emit('h04, 'h430a); // LDS R3,MACH
        literal('h06, 3, 'h84);
        emit('h08, 'h431a); // LDS R3,MACL
        emit('h0a, 'he150);
        emit('h0c, 'h011f); // MAC.L @R1+,@R1+
        emit('h0e, 'h080a);
        emit('h10, 'h091a);
        literal('h12, 3, 'h88);
        emit('h14, 'h430a);
        emit('h16, 'he300);
        emit('h18, 'h431a);
        emit('h1a, 'h011f); // MAC.L @R1+,@R1+
        emit('h1c, 'h0a0a);
        emit('h1e, 'h0b1a);
        literal('h20, 3, 'h8c);
        emit('h22, 'h431a);
        emit('h24, 'h411f); // MAC.W @R1+,@R1+
        emit('h26, 'h0c0a);
        emit('h28, 'h0d1a);
        literal('h2a, 3, 'h90);
        emit('h2c, 'h431a);
        emit('h2e, 'h411f);
        emit('h30, 'h0e1a);
        image['h50 >> 2] = 1;
        image['h54 >> 2] = 2;
        image['h58 >> 2] = 32'hffff_ffff;
        image['h5c >> 2] = 1;
        image['h60 >> 2] = 32'h0002_0001;
        image['h64 >> 2] = 32'h0001_ffff;
        image['h80 >> 2] = 32'hcafe_7fff;
        image['h84 >> 2] = 32'hffff_fffe;
        image['h88 >> 2] = 32'hbeef_8000;
        image['h8c >> 2] = 32'h7fff_ffff;
        image['h90 >> 2] = 32'h8000_0000;
        start_bus();
        expect_stop(1, 'h32);
        assert (dut.gpr[8] == 'hcafe_7fff && dut.gpr[9] == 'hffff_ffff &&
                dut.gpr[10] == 'hbeef_8000 && dut.gpr[11] == 0 &&
                dut.gpr[12] == 'hbeef_8001 && dut.gpr[13] == 'h7fff_ffff &&
                dut.gpr[14] == 'h8000_0000 && dut.gpr[1] == 'h68)
            else $fatal(1, "MAC saturation limits, MACH bits or long postincrement were incorrect");

        // A nested call preserves PR via its normal stack instructions.
        // Its callee uses both indexed and GBR-relative data addressing.
        image = '{default:32'hfffd_fffd};
        literal('h0, 15, 'h70);
        emit('h02, 'he308); // Offset from PC+4 to outer callee
        emit('h04, 'h0303); // BSRF R3
        emit('h06, 'h0009);
        emit('h08, 'ha01a); // BRA 0x40
        emit('h0a, 'h0009);
        emit('h10, 'h4f22); // STS.L PR,@-R15
        emit('h12, 'hb009); // BSR 0x28
        emit('h14, 'h0009);
        emit('h16, 'h4f26); // LDS.L @R15+,PR
        emit('h18, 'h000b); // RTS
        emit('h1a, 'h0009);
        literal('h28, 3, 'h74);
        emit('h2a, 'h431e); // LDC R3,GBR
        emit('h2c, 'h0412); // STC GBR,R4
        emit('h2e, 'he03d);
        emit('h30, 'hc201); // MOV.L R0,@(4,GBR)
        emit('h32, 'he004);
        emit('h34, 'h073e); // MOV.L @(R0,R3),R7
        emit('h36, 'he659);
        emit('h38, 'h0366); // MOV.L R6,@(R0,R3)
        emit('h3a, 'hc601); // MOV.L @(4,GBR),R0
        emit('h3c, 'h000b);
        emit('h3e, 'h0009);
        emit('h40, 'he2e0); // MOV #-32,R2
        emit('h42, 'h0223); // BRAF R2 to 0x26
        emit('h44, 'he95a); // delay slot
        image['h70 >> 2] = 'h300;
        image['h74 >> 2] = 'h200;
        start_bus();
        expect_stop(1, 'h26);
        assert (dut.gpr[4] == 'h200 && dut.gpr[7] == 'h3d && dut.gpr[0] == 'h59 &&
                dut.gpr[9] == 'h5a && dut.gpr[15] == 'h300 && ext_mem['h2fc >> 2] == 8)
            else $fatal(1, "Relative branch, call linkage or indexed and GBR-relative memory was incorrect");

        // LDS.L can take its value directly from an MMU register. Exercise
        // each integer system destination with a different TTB value, then
        // exercise the register form after the last memory transfer.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        literal('h02, 2, 'h84);
        emit('h04, 'h2122); // MOV.L R2,@R1 (TTB)
        emit('h06, 'h4126); // LDS.L @R1+,PR
        emit('h08, 'h082a); // STS PR,R8
        literal('h0a, 3, 'h80);
        literal('h0c, 2, 'h88);
        emit('h0e, 'h2322); // MOV.L R2,@R3 (TTB)
        emit('h10, 'h4316); // LDS.L @R3+,MACL
        emit('h12, 'h091a); // STS MACL,R9
        literal('h14, 4, 'h80);
        literal('h16, 2, 'h8c);
        emit('h18, 'h2422); // MOV.L R2,@R4 (TTB)
        emit('h1a, 'h4406); // LDS.L @R4+,MACH
        emit('h1c, 'h0a0a); // STS MACH,R10
        emit('h1e, 'h482a); // LDS R8,PR
        emit('h20, 'h0b2a); // STS PR,R11
        image['h80 >> 2] = 32'hff00_0008;
        image['h84 >> 2] = 32'h1234_5678;
        image['h88 >> 2] = 32'h89ab_cdef;
        image['h8c >> 2] = 32'hfedc_ba98;
        start_bus();
        expect_stop(1, 'h22);
        assert (dut.gpr[8] == 32'h1234_5678 && dut.gpr[9] == 32'h89ab_cdef &&
                dut.gpr[10] == 32'hfedc_ba98 && dut.gpr[11] == 32'h1234_5678 &&
                dut.gpr[1] == 32'hff00_000c && dut.gpr[3] == 32'hff00_000c &&
                dut.gpr[4] == 32'hff00_000c)
            else $fatal(1, "TTB system-register writeback or its postincrement was incorrect");

        // TAS.B bypasses a warm operand cache and locks only its addressed
        // byte. The immediate GBR forms use the same byte lane and preserve
        // the other bytes in the word.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        literal('h02, 3, 'h84);
        emit('h04, 'h431e); // LDC R3,GBR
        emit('h06, 'he003);
        emit('h08, 'h6410); // Warm D-cache with MOV.B @R1,R4
        emit('h0a, 'h411b); // TAS.B @R1, test zero
        emit('h0c, 'h0829);
        emit('h0e, 'h411b); // TAS.B @R1, test nonzero
        emit('h10, 'h0929);
        emit('h12, 'hcc01); // TST.B #1,@(R0,GBR)
        emit('h14, 'h0a29);
        emit('h16, 'hcf05); // OR.B #5,@(R0,GBR)
        emit('h18, 'hce0f); // XOR.B #15,@(R0,GBR)
        emit('h1a, 'hcd0f); // AND.B #15,@(R0,GBR)
        emit('h1c, 'h0b29); // Capture T, preserved by OR/XOR/AND
        emit('h1e, 'hcc08); // TST.B #8,@(R0,GBR)
        emit('h20, 'h0c29);
        emit('h22, 'h6d10);
        image['h80 >> 2] = 'h203;
        image['h84 >> 2] = 'h200;
        image['h200 >> 2] = 'h0012_3456;
        start_bus();
        expect_stop(1, 'h24);
        assert (dut.gpr[4] == 0 && dut.gpr[8] == 1 && dut.gpr[9] == 0 &&
                dut.gpr[10] == 1 && dut.gpr[11] == 1 && dut.gpr[12] == 0 &&
                dut.gpr[13] == 'h0a && ext_mem['h200 >> 2] == 'h0a12_3456 &&
                locked_reads == 2 && locked_writes == 2 && resident_reads == 18)
            else $fatal(1, "TAS.B or GBR byte logic violated memory or flag semantics");

        // A byte store allocates in copy-back mode and leaves memory
        // untouched until it is evicted. TAS.B first writes back a dirty alias.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80); // CCR
        literal('h02, 2, 'h84);
        emit('h04, 'h2122); // CCR=ICE|OCE, direct-area copy-back
        emit('h06, 'h6812); // Read back CCR
        literal('h08, 3, 'h88); // 0x201
        literal('h0a, 4, 'h8c); // 0x4200, same cache index
        emit('h0c, 'he66a);
        emit('h0e, 'h2360); // Copy-back byte store
        emit('h10, 'h6942); // Force a dirty eviction
        emit('h12, 'h7301);
        emit('h14, 'h2360); // Dirty the first line again
        literal('h16, 5, 'h90); // P2 alias of 0x202
        emit('h18, 'h451b); // TAS.B must purge before locking
        emit('h1a, 'h0a29);
        emit('h1c, 'he637);
        emit('h1e, 'h2360); // Dirties the line without touching external memory
        literal('h20, 2, 'h94);
        emit('h22, 'h2122); // OCI discards this dirty line
        emit('h24, 'h6b12);
        emit('h26, 'h6c30);
        image['h80 >> 2] = 'hff00_001c;
        image['h84 >> 2] = 'h101;
        image['h88 >> 2] = 'h201;
        image['h8c >> 2] = 'h4200;
        image['h90 >> 2] = 'ha000_0202;
        image['h94 >> 2] = 'h109;
        image['h200 >> 2] = 'h4433_2211;
        image['h204 >> 2] = 'h5566_7788;
        image['h4200 >> 2] = 'h0bad_cafe;
        start_bus();
        wait (retired && retired_pc == 'h0e);
        assert (ext_mem['h200 >> 2] == 'h4433_2211 && resident_reads == 8)
            else $fatal(1, "Copy-back store did not allocate without writing through");
        wait (retired && retired_pc == 'h10);
        assert (ext_mem['h200 >> 2] == 'h4433_6a11 && ext_mem['h204 >> 2] == 'h5566_7788)
            else $fatal(1, "Dirty eviction wrote incorrect bytes or an incorrect victim address");
        expect_stop(1, 'h28);
        assert (dut.gpr[8] == 'h101 && dut.gpr[9] == 'h0bad_cafe && dut.gpr[10] == 0 &&
                dut.gpr[11] == 'h101 && dut.gpr[12] == 'hffff_ffea &&
                ext_mem['h200 >> 2] == 'h44ea_6a11 && locked_reads == 1 && locked_writes == 1)
            else $fatal(1, "Dirty TAS.B purge, OCI or operand cache mode was incorrect");

        // Evict a dirty P1 line and stall the replacement's first read long
        // enough for a buffered FTRV to finish. R3 and R4 alias one index.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        literal('h02, 2, 'h84);
        emit('h04, 'h2122); // CCR = ICE | OCE | WT | CB
        literal('h06, 0, 'h90);
        emit('h08, 'h406a); // LDS R0,FPSCR
        literal('h0a, 3, 'h88);
        literal('h0c, 4, 'h8c);
        emit('h0e, 'he635);
        emit('h10, 'h2362); // MOV.L R6,@R3
        emit('h12, 'h0483); // PREF @R4
        emit('h14, 'hf1fd); // FTRV XMTRX,FV0
        emit('h16, 'h6242); // MOV.L @R4,R2
        emit('h18, 'h0483); // PREF hit
        emit('h1a, 'h6742); // MOV.L @R4,R7
        emit('h600, 'h6942); // NMI handler reads the same word
        image['h80 >> 2] = 'hff00_001c;
        image['h84 >> 2] = 'h107;
        image['h88 >> 2] = 'h8000_0200;
        image['h8c >> 2] = 'h8000_4200;
        image['h90 >> 2] = 0;
        image['h200 >> 2] = 'h77;
        image['h4200 >> 2] = 'h5a5a_a5a5;
        slow_prefetch = 1;
        start_bus();
        wait (retired && retired_pc == 'h12);
        assert (!dut.data_ready && ext_mem['h200 >> 2] == 'h35)
            else $fatal(1, "PREF did not overlap the refill after dirty writeback");
        wait (retired && retired_pc == 'h14);
        assert (!dut.data_ready) else $fatal(1, "FTRV waited for the pending PREF");
        wait (retired && retired_pc == 'h18);
        assert (dut.data_ready && dut.gpr[2] == 'h5a5a_a5a5)
            else $fatal(1, "Dependent load or PREF hit lost the refill");
        expect_stop(1, 'h1c);
        assert (dut.gpr[7] == 'h5a5a_a5a5 && read_count == 32)
            else $fatal(1, "Repeated line read after PREF (%0d reads)", read_count);

        // An NMI at PREF retirement must leave FTRV unissued. The handler
        // cannot use the operand port until the interrupted fill is done.
        start_bus();
        wait (dut.prefetch_ftrv);
        @(negedge clk);
        nmi_while_blocked = 1;
        nmi = 1;
        wait (nmi_ack);
        @(negedge clk);
        nmi = 0;
        nmi_while_blocked = 0;
        @(negedge clk); // Exception entry saves SPC after acknowledgement.
        assert (!dut.data_ready && retired_pc == 'h12 && dut.spc == 'h14)
            else $fatal(1, "NMI lost PREF retirement or consumed FTRV");
        wait (retired && retired_pc == 'h600);
        assert (dut.data_ready && dut.gpr[9] == 'h5a5a_a5a5)
            else $fatal(1, "NMI handler missed PREF result");

        for (int delay = 0; delay < 140; delay += 43) begin
            start_bus();
            wait (retired && retired_pc == 'h12);
            @(negedge clk);
            repeat (delay) @(negedge clk);
            assert (!dut.data_ready) else $fatal(1, "Missing pending PREF at reset");
            reset = 1;
            @(negedge clk);
            assert (dut.data_ready && !valid) else $fatal(1, "Reset kept a pending PREF");
        end

        // A trapping vector or an ordinary load cannot take the shortcut.
        image['h90 >> 2] = 'h800; // FPSCR.EN.V
        start_bus();
        wait (retired && retired_pc == 'h12);
        assert (dut.data_ready) else $fatal(1, "Trapping FTRV overlapped PREF");
        expect_stop(13, 'h14);
        image['h90 >> 2] = 0;
        emit('h14, 'h6542); // MOV.L @R4,R5
        start_bus();
        wait (retired && retired_pc == 'h12);
        assert (dut.data_ready) else $fatal(1, "PREF retired early before a load");
        expect_stop(1, 'h1c);
        assert (dut.gpr[5] == 'h5a5a_a5a5) else $fatal(1, "Load missed PREF result");
        slow_prefetch = 0;

        // The P1 copy-back bit is independent of the write-through mode
        // for direct P0. Disabling the caches also bypasses line allocation.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80); // CCR
        literal('h02, 2, 'h84);
        emit('h04, 'h2122); // ICE|OCE|WT|CB
        literal('h06, 3, 'h88); // P1 data address
        literal('h08, 4, 'h8c); // Direct P0 address at a different index
        emit('h0a, 'he625);
        emit('h0c, 'h2362); // Copy-back longword store in P1
        emit('h0e, 'h2462); // Write-through longword store in P0
        emit('h10, 'he200);
        emit('h12, 'h2122); // Disable both caches
        emit('h14, 'h6812); // Read CCR
        emit('h16, 'h6932); // Uncached read of the dirty P1 alias
        emit('h18, 'h6a42);
        image['h80 >> 2] = 'hff00_001c;
        image['h84 >> 2] = 'h107;
        image['h88 >> 2] = 'h8000_0200;
        image['h8c >> 2] = 'h600;
        image['h200 >> 2] = 'h77;
        image['h600 >> 2] = 'h11;
        start_bus();
        wait (retired && retired_pc == 'h0e);
        assert (ext_mem['h200 >> 2] == 'h77 && ext_mem['h600 >> 2] == 'h25)
            else $fatal(1, "CCR did not select independent P1 and P0 write modes");
        expect_stop(1, 'h1a);
        assert (dut.gpr[8] == 0 && dut.gpr[9] == 'h25 && dut.gpr[10] == 'h25 &&
                ext_mem['h200 >> 2] == 'h25 && cold_store_line_reads == 1)
            else $fatal(1, "Cache enable bits or dirty-data preservation was incorrect");

        // Line operations accept byte addresses, ignore misses, and
        // distinguish clean write-back from invalidation and purge.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        literal('h02, 2, 'h84);
        emit('h04, 'h2122);
        literal('h06, 3, 'h88);
        literal('h08, 4, 'h8c);
        literal('h0a, 5, 'h90);
        emit('h0c, 'he660);
        emit('h0e, 'h2360); // Dirty the 0x200 line
        emit('h10, 'h04a3); // OCBP @R4 misses on a different tag at the same index
        emit('h12, 'h0593); // OCBI @R5 is uncached and must leave the line alone
        emit('h14, 'h03b3); // OCBWB @R3
        emit('h16, 'h6830); // Remains a hit after write-back
        emit('h18, 'h03b3); // No writes for an already clean line
        emit('h1a, 'he627);
        emit('h1c, 'h2360);
        emit('h1e, 'h0393); // OCBI @R3 discards the dirty data
        emit('h20, 'h6930); // Refill should see the old data
        emit('h22, 'he643);
        emit('h24, 'h2360);
        emit('h26, 'h03a3); // OCBP @R3 writes back and invalidates
        emit('h28, 'h6a30);
        image['h80 >> 2] = 'hff00_001c;
        image['h84 >> 2] = 'h101;
        image['h88 >> 2] = 'h203;
        image['h8c >> 2] = 'h4203;
        image['h90 >> 2] = 'ha000_0203;
        image['h200 >> 2] = 'h1122_3344;
        start_bus();
        wait (retired && retired_pc == 'h12);
        assert (ext_mem['h200 >> 2] == 'h1122_3344 && resident_reads == 8)
            else $fatal(1, "Missed or uncached maintenance touched the resident dirty line");
        wait (retired && retired_pc == 'h16);
        assert (ext_mem['h200 >> 2] == 'h6022_3344 && resident_reads == 8)
            else $fatal(1, "OCBWB did not clean the line and keep it resident");
        expect_stop(1, 'h2a);
        assert (dut.gpr[8] == 'h60 && dut.gpr[9] == 'h60 && dut.gpr[10] == 'h43 &&
                ext_mem['h200 >> 2] == 'h4322_3344 && resident_reads == 24 && resident_writes == 16)
            else $fatal(1, "OCBI and OCBP did not discard or purge correctly");

        // MOVCA.L allocates a copy-back line with no fill traffic, even
        // when it must evict a dirty victim. In write-through mode it stores
        // directly to memory without allocating.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        literal('h02, 2, 'h84);
        emit('h04, 'h2122);
        literal('h06, 3, 'h88);
        literal('h08, 4, 'h8c);
        literal('h0a, 5, 'h90);
        emit('h0c, 'he017);
        emit('h0e, 'h2302); // Dirty the victim
        emit('h10, 'he02e);
        emit('h12, 'h04c3); // MOVCA.L R0,@R4
        emit('h14, 'h6842);
        emit('h16, 'h04b3); // Write back the allocated line
        literal('h18, 2, 'h94);
        emit('h1a, 'h2122); // Enable WT for direct P0
        emit('h1c, 'h05c3); // Ordinary write-through store behavior
        image['h80 >> 2] = 'hff00_001c;
        image['h84 >> 2] = 'h101;
        image['h88 >> 2] = 'h200;
        image['h8c >> 2] = 'h4204;
        image['h90 >> 2] = 'h600;
        image['h94 >> 2] = 'h103;
        image['h200 >> 2] = 'h1234_5678;
        image['h4204 >> 2] = 'h3b;
        start_bus();
        wait (retired && retired_pc == 'h12);
        assert (ext_mem['h200 >> 2] == 'h17 && ext_mem['h4204 >> 2] == 'h3b &&
                conflict_reads == 0)
            else $fatal(1, "MOVCA.L failed to evict or performed an unwanted refill");
        expect_stop(1, 'h1e);
        assert (dut.gpr[8] == 'h2e && ext_mem['h4204 >> 2] == 'h2e &&
                ext_mem['h4208 >> 2] == 0 && ext_mem['h600 >> 2] == 'h2e &&
                conflict_reads == 0 && cold_store_line_reads == 0)
            else $fatal(1, "MOVCA.L write-back data or write-through fallback was incorrect");

        // Both queues buffer writes without touching the bus. QACR1
        // supplies the external area bits independently from QACR0.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80); // QACR0
        literal('h02, 3, 'h84);
        literal('h04, 4, 'h88);
        emit('h06, 'he20c);
        emit('h08, 'h1121); // Write QACR1 (area 3)
        emit('h0a, 'h5811); // Read QACR1
        emit('h0c, 'he010);
        emit('h0e, 'he630);
        for (int word_index = 0; word_index < 8; word_index++) begin
            emit('h10 + 8*word_index, 16'h1300 | 16'(word_index)); // R0 to SQ0
            emit('h12 + 8*word_index, 16'h1460 | 16'(word_index)); // R6 to SQ1
            emit('h14 + 8*word_index, 'h7001);
            emit('h16 + 8*word_index, 'h7601);
        end
        emit('h50, 'h0483); // PREF @R4 drains SQ1
        emit('h52, 'h0383); // PREF @R3 drains SQ0
        literal('h54, 5, 'h8c);
        emit('h56, 'h0583); // Ordinary prefetch of the 0x600 line
        emit('h58, 'h6950);
        image['h80 >> 2] = 'hff00_0038;
        image['h84 >> 2] = 'he000_0200;
        image['h88 >> 2] = 'he000_0220;
        image['h8c >> 2] = 'h603;
        image['h600 >> 2] = 'h2700_0000;
        check_qacr_area = 1;
        start_bus();
        wait (retired && retired_pc == 'h4e);
        assert (direct_queue_writes == 16) else $fatal(1, "Expected sixteen aligned direct queue writes");
        assert (qacr_area_writes == 0 && queue_zero_writes == 0)
            else $fatal(1, "Store queue writes reached external memory before PREF");
        expect_stop(1, 'h5a);
        assert (dut.gpr[8] == 'hc && dut.gpr[9] == 'h27 &&
                qacr_area_writes == 8 && queue_zero_writes == 8 && cold_store_line_reads == 8)
            else $fatal(1, "QACR selection, store queue publish, or ordinary PREF was incorrect");
        for (int word_index = 0; word_index < 8; word_index++) begin
            assert (ext_mem[('h200 >> 2) + word_index] == 32'h10 + 32'(word_index) &&
                    ext_mem[('h220 >> 2) + word_index] == 32'h30 + 32'(word_index))
                else $fatal(1, "Store queue order or data differed at word %0d", word_index);
        end
        check_qacr_area = 0;

        // Install executable VA zero and a queue mapping. Unlike an ordinary
        // prefetch, a queue PREF can raise a read-class TLB exception.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'ha0);
        emit('h02, 'he207);
        emit('h04, 'h2122); // PTEH VA zero, ASID 7
        literal('h06, 3, 'ha4);
        emit('h08, 'h1131);
        emit('h0a, 'h0038); // LDTLB
        literal('h0c, 4, 'ha8);
        emit('h0e, 'h1144); // URC=1
        literal('h10, 2, 'hac);
        emit('h12, 'h2122);
        literal('h14, 3, 'hb0);
        emit('h16, 'h1131);
        emit('h18, 'h0038);
        literal('h1a, 6, 'hb4);
        emit('h1c, 'h1163); // Seed TEA
        emit('h1e, 'he401);
        emit('h20, 'h1144); // AT=1
        literal('h22, 3, 'hb8);
        emit('h24, 'h0383); // Ignored ordinary prefetch to an unmapped page
        literal('h26, 3, 'hbc); // SQ0 VA
        emit('h28, 'he025);
        for (int word_index = 0; word_index < 8; word_index++)
            emit('h2a + 2*word_index, 16'h1300 | 16'(word_index));
        literal('h3a, 5, 'hc0);
        emit('h3c, 'h0583); // Translated publish
        image['ha0 >> 2] = 'hff00_0000;
        image['ha4 >> 2] = 'h0000_016d;
        image['ha8 >> 2] = 'h0000_0400;
        image['hac >> 2] = 'he000_0407;
        image['hb0 >> 2] = 'h0000_1164;
        image['hb4 >> 2] = 'hbeef_0000;
        image['hb8 >> 2] = 'h800;
        image['hbc >> 2] = 'he000_0400;
        image['hc0 >> 2] = 'he000_0400;
        start_bus();
        expect_stop(1, 'h3e);
        assert (mapped_queue_writes == 8 && dut.mmu.tea == 'hbeef_0000 &&
                dut.mmu.pteh_vpn == 22'h380001)
            else $fatal(1, "Translated queue PREF failed or ordinary PREF changed exception registers");
        for (int word_index = 0; word_index < 8; word_index++)
            assert (ext_mem[('h1000 >> 2) + word_index] == 'h25)
                else $fatal(1, "Translated queue wrote incorrect word %0d", word_index);

        image['hc0 >> 2] = 'he000_0800; // PREF targets an unmapped queue page
        start_bus();
        expect_stop(5, 'h3c);
        assert (mapped_queue_writes == 0 && dut.mmu.tea == 'he000_0800 && dut.expevt == 'h040)
            else $fatal(1, "Queue PREF did not report a read-class TLB miss");
        image['hb0 >> 2] = 'h0000_1160; // Queue mapping D=0
        start_bus();
        expect_stop(8, 'h2a);
        assert (mapped_queue_writes == 0 && dut.mmu.tea == 'he000_0400 && dut.expevt == 'h080)
            else $fatal(1, "Queue store did not report an initial-write exception");

        // MMUCR.SQMD restricts writes to the P4 queue window even with
        // the MMU off. User attempts must not reach shared memory.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        literal('h02, 2, 'h84);
        literal('h04, 8, 'h88);
        emit('h06, 'h2122);
        emit('h08, 'he000);
        emit('h0a, 'h400e); // SR=0, user mode
        emit('h0c, 'h2802); // MOV.L R0,@R8 into the queue window
        literal('h100, 1, 'h120);
        emit('h102, 'h6912);
        image['h80 >> 2] = 'hff00_0010;
        image['h84 >> 2] = 'h200;
        image['h88 >> 2] = 'he000_0200;
        image['h120 >> 2] = 'hff00_0024;
        start_bus();
        expect_stop(1, 'h104);
        assert (dut.spc == 'h0c && dut.mmu.tea == 'he000_0200 && dut.gpr[9] == 'h100 &&
                queue_zero_writes == 0)
            else $fatal(1, "SQMD did not protect the user-mode queue window");

        // Program a bootstrap and operand mapping through the guest's P4
        // arrays. Neither array access may leak onto the shared memory bus.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        literal('h02, 2, 'h84);
        emit('h04, 'h2122); // UTLB address array for bootstrap page
        literal('h06, 1, 'h88);
        literal('h08, 2, 'h8c);
        emit('h0a, 'h2122); // UTLB data1 for bootstrap page
        literal('h0c, 1, 'h90);
        literal('h0e, 2, 'h94);
        emit('h10, 'h2122); // UTLB address array for operand page
        emit('h12, 'h6812);
        literal('h14, 1, 'h98);
        literal('h16, 2, 'h9c);
        emit('h18, 'h2122); // UTLB data1 for operand page
        emit('h1a, 'h6912);
        literal('h1c, 1, 'ha0);
        emit('h1e, 'he20f);
        emit('h20, 'h2122); // UTLB data2 for operand page
        emit('h22, 'h6a12);
        literal('h24, 1, 'ha4);
        emit('h26, 'he201);
        emit('h28, 'h2122); // MMUCR.AT
        literal('h2a, 7, 'ha8);
        emit('h2c, 'h6c72);
        literal('h2e, 1, 'hac);
        emit('h30, 'h6d12); // Read the OC tag at the virtual cache index.
        literal('h32, 2, 'hb0);
        emit('h34, 'h1122); // Associative clear using virtual VA 0x400
        emit('h36, 'h6e12);
        image['h80 >> 2] = 'hf600_0000;
        image['h84 >> 2] = 'h100;
        image['h88 >> 2] = 'hf700_0000;
        image['h8c >> 2] = 'h16d;
        image['h90 >> 2] = 'hf600_0100;
        image['h94 >> 2] = 'h500;
        image['h98 >> 2] = 'hf700_0100;
        image['h9c >> 2] = 'h116d;
        image['ha0 >> 2] = 'hf780_0100;
        image['ha4 >> 2] = 'hff00_0010;
        image['ha8 >> 2] = 'h410;
        image['hac >> 2] = 'hf400_0400;
        image['hb0 >> 2] = 'h400;
        image['h1010 >> 2] = 'hca5e_0010;
        start_bus();
        expect_stop(1, 'h38);
        assert (dut.gpr[8] == 'h500 && dut.gpr[9] == 'h116d && dut.gpr[10] == 'hf &&
                dut.gpr[12] == 'hca5e_0010 && dut.gpr[13] == 'h1001 && dut.gpr[14] == 'h1000)
            else $fatal(1, "Guest TLB array values did not configure instruction and data translation");

        // The index modes substitute virtual address bit 25 for the
        // high index bit while the cache array ports keep their raw indexes.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        literal('h02, 2, 'h84);
        emit('h04, 'h2122); // IIX | OIX | ICE | WT | OCE
        literal('h06, 3, 'h88);
        literal('h08, 4, 'h8c);
        emit('h0a, 'h6a32);
        emit('h0c, 'h6b42);
        literal('h0e, 5, 'h90);
        literal('h10, 6, 'h94);
        emit('h12, 'h450b); // Call VA with bit 12 set and bit 25 clear.
        emit('h14, 'h0009);
        emit('h16, 'h6893);
        emit('h18, 'h460b); // Call VA with bit 12 clear and bit 25 set.
        emit('h1a, 'h0009);
        literal('h1c, 7, 'h98);
        emit('h1e, 'h6c72); // Read tag from OC array entry 128.
        literal('h20, 7, 'h9c);
        emit('h22, 'h6d72);
        image['h80 >> 2] = 'hff00_001c;
        image['h84 >> 2] = 'h0000_8183;
        image['h88 >> 2] = 'h0000_3000;
        image['h8c >> 2] = 'h0200_1000;
        image['h90 >> 2] = 'h0000_1200;
        image['h94 >> 2] = 'h0200_0200;
        image['h98 >> 2] = 'hf400_1000;
        image['h9c >> 2] = 'hf400_3000;
        image['h3000 >> 2] = 'h1234_5678;
        image['h1000 >> 2] = 'h0123_4567;
        image['h1200 >> 2] = 'h000b_e920;
        emit('h1204, 'h0009);
        image['h200 >> 2] = 'h000b_e941;
        emit('h204, 'h0009);
        check_index_modes = 1;
        start_bus();
        expect_stop(1, 'h24);
        check_index_modes = 0;
        assert (dut.gpr[8] == 'h20 && dut.gpr[9] == 'h41 &&
                dut.gpr[10] == 'h1234_5678 && dut.gpr[11] == 'h0123_4567 &&
                dut.gpr[12] == 'h3001 && dut.gpr[13] == 'h0200_1001 &&
                dut.icache.valid_lines[16] && dut.icache.valid_lines[144])
            else $fatal(1, "IC or OC index mode did not select the expected virtual index");

        // RAM banks alias differently in the two index modes. Normal cache
        // fills must leave RAM intact, even if their address has bit 12 set.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        literal('h02, 2, 'h84);
        emit('h04, 'h2122); // ICE | ORA | OCE
        literal('h06, 3, 'h88);
        literal('h08, 4, 'h8c);
        literal('h0a, 5, 'h90);
        literal('h0c, 6, 'h94);
        emit('h0e, 'h2362);
        emit('h10, 'he05a);
        emit('h12, 'h2400); // Byte write through a RAM bank 0 alias.
        emit('h14, 'he047);
        emit('h16, 'h2502);
        emit('h18, 'h1361);
        literal('h1a, 7, 'ha0);
        emit('h1c, 'h6b72); // Ordinary cache fill at a RAM-reserved raw index.
        emit('h1e, 'hf3fd);
        emit('h20, 'hf238); // Paired load from operand RAM.
        emit('h22, 'h6832);
        emit('h24, 'h6952);
        literal('h26, 2, 'h98);
        emit('h28, 'h2122); // Turn on OIX. Bit 25 selects the RAM bank.
        literal('h2a, 7, 'h9c);
        emit('h2c, 'h6a72);
        literal('h2e, 0, 'ha4);
        emit('h30, 'h402b);
        emit('h32, 'h0009);
        literal('h60, 0, 'ha8); // P2 code can run with AT set and no entries.
        emit('h62, 'he201);
        emit('h64, 'h2022);
        emit('h66, 'h6c32); // Operand RAM bypasses translation.
        emit('h68, 'h6d12);
        image['h80 >> 2] = 'hff00_001c;
        image['h84 >> 2] = 'h0000_0121;
        image['h88 >> 2] = 'h7c00_0000;
        image['h8c >> 2] = 'h7c00_1001;
        image['h90 >> 2] = 'h7c00_2000;
        image['h94 >> 2] = 'h1122_3344;
        image['h98 >> 2] = 'h0000_01a1;
        image['h9c >> 2] = 'h7e00_0000;
        image['ha0 >> 2] = 'h1000;
        image['ha4 >> 2] = 'ha000_0060;
        image['ha8 >> 2] = 'hff00_0010;
        image['h1000 >> 2] = 'h1234_5678;
        check_operand_ram = 1;
        start_bus();
        expect_stop(1, 'ha000_006a);
        check_operand_ram = 0;
        assert (dut.gpr[8] == 'h1122_5a44 && dut.gpr[9] == 'h47 &&
                dut.gpr[10] == 'h47 && dut.gpr[11] == 'h1234_5678 &&
                dut.gpr[12] == 'h1122_5a44 && dut.gpr[13] == 'h01a1 &&
                dut.fpu_regs.fr_even[1] == 'h1122_5a44 &&
                dut.fpu_regs.fr_odd[1] == 'h1122_3344)
            else $fatal(1, "Operand RAM bank selection, byte mask, paired data or MMU bypass failed");

        // The processor version register is read-only in the P4 window.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        emit('h02, 'h6812); // MOV.L @R1,R8.
        emit('h04, 'he2ff);
        emit('h06, 'h2122); // A write must leave the version unchanged.
        emit('h08, 'h6912);
        image['h80 >> 2] = 'hff00_0030;
        start_bus();
        expect_stop(1, 'h0a);
        assert (dut.gpr[8] == 'h0402_05c1 && dut.gpr[9] == 'h0402_05c1)
            else $fatal(1, "SH7091 PVR readback changed after a store");

        // Area 7 register aliases use the UTLB's permissions and preserve
        // the original virtual address on an invalid access.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h40);
        emit('h02, 'h412b);
        emit('h04, 'h0009);
        image['h40 >> 2] = 'ha000_0200;
        literal('h200, 1, 'h300);
        literal('h202, 2, 'h304);
        emit('h204, 'h2122); // PTEH selects VA 0x1000.
        literal('h206, 3, 'h308);
        emit('h208, 'h1131); // PTEL maps physical 0x1f000000, uncached.
        emit('h20a, 'h0038);
        literal('h20c, 2, 'h30c);
        emit('h20e, 'h1124); // MMUCR.URC=1 for the second entry.
        emit('h210, 'he200);
        emit('h212, 'h2122);
        literal('h214, 3, 'h310);
        emit('h216, 'h1131); // Executable P0 page with user access.
        emit('h218, 'h0038);
        emit('h21a, 'he201);
        emit('h21c, 'h1124); // Enable translation.
        literal('h21e, 8, 'h314);
        literal('h220, 9, 'h318);
        literal('h222, 10, 'h31c);
        literal('h224, 11, 'h320);
        literal('h226, 12, 'h324);
        emit('h228, 'h4c2b);
        emit('h22a, 'h0009);
        emit('h80, 'h6d82);
        literal('h82, 14, 'hc0);
        emit('h84, 'h28e2); // Write CCR through the alias.
        emit('h86, 'h6eb2); // Read CCR directly.
        emit('h88, 'he510);
        emit('h8a, 'h2952); // Write QACR0 through the alias.
        emit('h8c, 'h6fa2); // Read QACR0 directly.
        literal('h8e, 12, 'hc4);
        emit('h90, 'h4c0e); // Enter user mode with synchronous faults blocked.
        emit('h92, 'h6582);
        emit('h94, 'h6692);
        literal('h96, 0, 'hc8);
        literal('h98, 1, 'hcc);
        emit('h9a, 'h2012); // Access TTB from user mode via its mapping.
        emit('h9c, 'h6202);
        emit('h9e, 'h7028); // Select the processor version register through U0.
        emit('ha0, 'h6302);
        emit('ha2, 'h6780); // Byte access to CCR must report an address error.
        image['hc0 >> 2] = 'h0000_0183;
        image['hc4 >> 2] = 'h1000_0000;
        image['hc8 >> 2] = 'h1008;
        image['hcc >> 2] = 'h1234_0000;
        image['h300 >> 2] = 'hff00_0000;
        image['h304 >> 2] = 'h1000;
        image['h308 >> 2] = 'h1f00_0174;
        image['h30c >> 2] = 'h400;
        image['h310 >> 2] = 'h0000_017c;
        image['h314 >> 2] = 'h101c;
        image['h318 >> 2] = 'h1038;
        image['h31c >> 2] = 'hff00_0038;
        image['h320 >> 2] = 'hff00_001c;
        image['h324 >> 2] = 'h80;
        start_bus();
        expect_stop(9, 'ha2);
        assert (dut.gpr[13] == 'h0103 && dut.gpr[14] == 'h0183 && dut.gpr[15] == 'h10 &&
                dut.gpr[5] == 'h0183 && dut.gpr[6] == 'h10 && dut.gpr[2] == 'h1234_0000 &&
                dut.gpr[3] == 'h0402_05c1 && dut.mmu.tea == 'h101c)
            else $fatal(1, "Area 7 aliases, U0 privilege or virtual TEA failed");

        // Write executable data to the instruction cache. The first
        // call hits the injected line, and the second reads external RAM
        // after an associative invalidation.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        literal('h02, 2, 'h84);
        emit('h04, 'h2122); // IC data word 0
        emit('h06, 'h6812); // Read injected data back
        emit('h08, 'he209);
        emit('h0a, 'h1121); // IC data word 1 supplies the RTS delay slot
        literal('h0c, 1, 'h88);
        emit('h0e, 'he201);
        emit('h10, 'h2122); // IC tag valid, PA in the first 1 KiB
        literal('h12, 2, 'h8c);
        emit('h14, 'h1122); // Associative miss must preserve validity
        emit('h16, 'h6a12);
        literal('h18, 6, 'h90);
        emit('h1a, 'h460b); // JSR @R6
        emit('h1c, 'h0009);
        emit('h1e, 'h6b93);
        emit('h20, 'he200);
        emit('h22, 'h1122); // Associative invalidate of the correct IC tag
        emit('h24, 'h6d12);
        emit('h26, 'h460b);
        emit('h28, 'h0009);
        image['h80 >> 2] = 'hf100_0200;
        image['h84 >> 2] = 'h000b_e94d;
        image['h88 >> 2] = 'hf000_0200;
        image['h8c >> 2] = 'h400;
        image['h90 >> 2] = 'h200;
        image['h200 >> 2] = 'h000b_e92b;
        emit('h204, 'h0009);
        start_bus();
        expect_stop(1, 'h2a);
        assert (dut.gpr[8] == 'h000b_e94d && dut.gpr[10] == 1 && dut.gpr[11] == 'h4d &&
                dut.gpr[13] == 0 && dut.gpr[9] == 'h2b && resident_reads == 8)
            else $fatal(1, "IC array write, associative invalidate, or execution was incorrect");

        // A tag write must write back a valid dirty OC victim before
        // retagging it. An associative miss must leave both data and U/V alone.
        image = '{default:32'hfffd_fffd};
        literal('h00, 5, 'h80);
        emit('h02, 'h6852); // Fill the line, so every victim word is initialized
        literal('h04, 1, 'h84);
        literal('h06, 2, 'h88);
        emit('h08, 'h2122); // Replace OC data word 1
        emit('h0a, 'h6912);
        literal('h0c, 4, 'h8c);
        emit('h0e, 'he203);
        emit('h10, 'h2422); // Set V and U in address array
        emit('h12, 'h6a42);
        literal('h14, 2, 'h90);
        emit('h16, 'h1422); // Associative miss
        emit('h18, 'he201);
        emit('h1a, 'h1422); // Clean and preserve the tag using association
        emit('h1c, 'h6b42);
        emit('h1e, 'he203);
        emit('h20, 'h2422); // Mark resident line dirty again
        literal('h22, 2, 'h94);
        emit('h24, 'h2122);
        literal('h26, 2, 'h90);
        emit('h28, 'h2422); // Indexed retag, writing back old line
        emit('h2a, 'h6c42);
        image['h80 >> 2] = 'h204;
        image['h84 >> 2] = 'hf500_0204;
        image['h88 >> 2] = 'h6789_abcd;
        image['h8c >> 2] = 'hf400_0200;
        image['h90 >> 2] = 'h400;
        image['h94 >> 2] = 'h89ab_cdef;
        image['h204 >> 2] = 'h1234_5678;
        start_bus();
        wait (retired && retired_pc == 'h16);
        assert (resident_writes == 0 && ext_mem['h204 >> 2] == 'h1234_5678)
            else $fatal(1, "OC associative mismatch wrote memory");
        wait (retired && retired_pc == 'h1c);
        assert (resident_writes == 8 && ext_mem['h204 >> 2] == 'h6789_abcd)
            else $fatal(1, "OC associative clean did not preserve the dirty data");
        expect_stop(1, 'h2c);
        assert (dut.gpr[8] == 'h1234_5678 && dut.gpr[9] == 'h6789_abcd &&
                dut.gpr[10] == 3 && dut.gpr[11] == 1 && dut.gpr[12] == 'h400 &&
                resident_writes == 16 && ext_mem['h204 >> 2] == 'h89ab_cdef)
            else $fatal(1, "OC array data or dirty victim retagging was incorrect");

        // Exercise both floating register banks, single moves, paired
        // register and memory moves, and FPUL/FPSCR stack round trips.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'h086a); // STS FPSCR,R8
        emit('h02, 'he000);
        emit('h04, 'h406a); // LDS R0,FPSCR
        emit('h06, 'hf09d); // FLDI1 FR0
        emit('h08, 'hf04d); // FNEG FR0
        emit('h0a, 'hf10c); // FMOV FR0,FR1
        emit('h0c, 'hf15d); // FABS FR1
        emit('h0e, 'hf11d); // FLDS FR1,FPUL
        emit('h10, 'h095a); // STS FPUL,R9
        literal('h12, 0, 'h80);
        emit('h14, 'h405a); // LDS R0,FPUL
        emit('h16, 'hf20d); // FSTS FPUL,FR2
        literal('h18, 5, 'h84);
        emit('h1a, 'hf359); // FMOV.S @R5+,FR3
        emit('h1c, 'hf3fd); // FSCHG (paired moves)
        emit('h1e, 'hf42c); // FMOV DR2,DR4
        emit('h20, 'hf54c); // FMOV DR4,XD4
        emit('h22, 'hfbfd); // FRCHG
        literal('h24, 7, 'h88);
        emit('h26, 'hf74b); // FMOV DR4,@-R7
        emit('h28, 'hf679); // FMOV @R7+,DR6
        emit('h2a, 'he008);
        emit('h2c, 'hf767); // FMOV DR6,@(R0,R7)
        emit('h2e, 'hf976); // FMOV @(R0,R7),XD8
        emit('h30, 'hf79a); // FMOV XD8,@R7
        emit('h32, 'h0a6a); // STS FPSCR,R10
        literal('h34, 15, 'h8c);
        emit('h36, 'h4f62); // STS.L FPSCR,@-R15
        emit('h38, 'h4f52); // STS.L FPUL,@-R15
        emit('h3a, 'he000);
        emit('h3c, 'h405a);
        emit('h3e, 'h406a);
        emit('h40, 'h4f56); // LDS.L @R15+,FPUL
        emit('h42, 'h4f66); // LDS.L @R15+,FPSCR
        emit('h44, 'h0b6a);
        emit('h46, 'h0c5a);
        image['h80 >> 2] = 'h1234_5678;
        image['h84 >> 2] = 'h380;
        image['h88 >> 2] = 'h300;
        image['h8c >> 2] = 'h400;
        image['h380 >> 2] = 'h89ab_cdef;
        start_bus();
        expect_stop(1, 'h48);
        assert (dut.gpr[8] == 'h0004_0001 && dut.gpr[9] == 'h3f80_0000 &&
                dut.gpr[10] == 'h0030_0000 && dut.gpr[11] == 'h0030_0000 &&
                dut.gpr[12] == 'h1234_5678 && dut.gpr[5] == 'h384 &&
                dut.gpr[7] == 'h300 && dut.gpr[15] == 'h400 &&
                dut.fpu_regs.fr_even[0] == 'hbf80_0000)
            else $fatal(1, "Floating-point register, FPSCR, FPUL, or address update was incorrect");
        assert (ext_mem['h2f8 >> 2] == 'h1234_5678 && ext_mem['h2fc >> 2] == 'h89ab_cdef &&
                ext_mem['h300 >> 2] == 'h1234_5678 && ext_mem['h304 >> 2] == 'h89ab_cdef &&
                ext_mem['h308 >> 2] == 'h1234_5678 && ext_mem['h30c >> 2] == 'h89ab_cdef)
            else $fatal(1, "Paired floating-point memory moves did not preserve bank or endian order");

        // The FD exception handler clears FD in SSR and returns to the faulting
        // FPU instruction or the branch which owns the faulting delay slot.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        emit('h02, 'h410e);
        emit('h04, 'hf08d); // FLDI0 FR0 with FD set
        image['h80 >> 2] = 'h4000_8000;
        literal('h100, 2, 'h140);
        emit('h102, 'h6822);
        emit('h104, 'h0932);
        literal('h106, 10, 'h144);
        emit('h108, 'h29a9); // AND R10,R9
        emit('h10a, 'h493e); // LDC R9,SSR
        emit('h10c, 'h002b);
        emit('h10e, 'h0009);
        image['h140 >> 2] = 'hff00_0024;
        image['h144 >> 2] = 'hffff_7fff;
        start_bus();
        wait (retired && retired_pc == 'h04);
        assert (dut.gpr[8] == 'h800 && dut.spc == 'h04 && dut.sr[15] == 0 &&
                dut.fpu_regs.fr_even[0] == 0)
            else $fatal(1, "FD exception failed to resume FLDI0 through RTE");

        // Exercise the arithmetic launch itself in a disabled slot.
        emit('h00, 'hf09d); // FLDI1 FR0
        literal('h02, 1, 'h80);
        emit('h04, 'h410e); // LDC R1,SR
        emit('h06, 'ha001);
        emit('h08, 'hf000); // FADD FR0,FR0
        start_bus();
        wait (retired && retired_pc == 'h08);
        assert (dut.gpr[8] == 'h820 && dut.spc == 'h06 && !dut.sr[15] &&
                dut.fpu_regs.fr_even[0] == 'h4000_0000)
            else $fatal(1, "Disabled slot must retry FADD exactly once");

        // A misaligned paired load must change neither the FPR pair nor the
        // postincrement register.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'hf09d);
        emit('h02, 'hf18d);
        emit('h04, 'hf3fd);
        literal('h06, 7, 'h80);
        emit('h08, 'hf079); // FMOV @R7+,DR0
        image['h80 >> 2] = 'h304;
        start_bus();
        expect_stop(4, 'h08);
        assert (dut.gpr[7] == 'h304 && dut.fpu_regs.fr_even[0] == 'h3f80_0000 &&
                dut.fpu_regs.fr_odd[0] == 0)
            else $fatal(1, "Misaligned FMOV changed its source pointer or destination");

        // Guest single and double arithmetic share the register file and
        // write back to the original destination in each precision.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'he000);
        emit('h02, 'h406a); // FPSCR=0, round to nearest
        emit('h04, 'hf09d);
        emit('h06, 'hf19d);
        emit('h08, 'hf010); // FADD FR1,FR0
        emit('h0a, 'hf01d); // FLDS FR0,FPUL
        emit('h0c, 'h085a);
        emit('h0e, 'hf011); // FSUB FR1,FR0
        emit('h10, 'hf01d);
        emit('h12, 'h095a);
        literal('h14, 0, 'h80);
        emit('h16, 'h406a); // PR=1, SZ=1
        literal('h18, 1, 'h84);
        literal('h1a, 7, 'h88);
        emit('h1c, 'hf019); // FMOV @R1+,DR0
        emit('h1e, 'hf219); // FMOV @R1+,DR2
        emit('h20, 'hf020); // FADD DR2,DR0
        emit('h22, 'hf70a); // FMOV DR0,@R7
        emit('h24, 'h7708);
        emit('h26, 'hf021); // FSUB DR2,DR0
        emit('h28, 'hf70a);
        emit('h2a, 'h7708);
        emit('h2c, 'hf022); // FMUL DR2,DR0
        emit('h2e, 'hf70a);
        emit('h30, 'h7708);
        emit('h32, 'hf023); // FDIV DR2,DR0
        emit('h34, 'hf70a);
        emit('h36, 'h7708);
        emit('h38, 'hf019); // Load 4.0 into DR0
        emit('h3a, 'hf06d); // FSQRT DR0
        emit('h3c, 'hf70a);
        emit('h3e, 'he000);
        emit('h40, 'h406a); // PR=0, SZ=0
        emit('h42, 'hf09d); // 1.0
        emit('h44, 'hf19d);
        emit('h46, 'hf110); // FR1 = 2.0
        emit('h48, 'hf012); // FMUL FR1,FR0
        emit('h4a, 'hf01d);
        emit('h4c, 'h0a5a);
        emit('h4e, 'hf013); // FDIV FR1,FR0
        emit('h50, 'hf01d);
        emit('h52, 'h0b5a);
        emit('h54, 'hf112); // FMUL FR1,FR1, producing 4.0
        emit('h56, 'hf16d); // FSQRT FR1
        emit('h58, 'hf11d);
        emit('h5a, 'h0c5a);
        image['h80 >> 2] = 'h0018_0000;
        image['h84 >> 2] = 'h200;
        image['h88 >> 2] = 'h300;
        image['h200 >> 2] = 'h3ff8_0000;
        image['h204 >> 2] = 0;
        image['h208 >> 2] = 'h4002_0000;
        image['h20c >> 2] = 0;
        image['h210 >> 2] = 'h4010_0000;
        image['h214 >> 2] = 0;
        start_bus();
        expect_stop(1, 'h5c);
        assert (dut.gpr[8] == 'h4000_0000 && dut.gpr[9] == 'h3f80_0000 && dut.gpr[10] == 'h4000_0000 &&
                dut.gpr[11] == 'h3f80_0000 && dut.gpr[12] == 'h4000_0000 &&
                ext_mem['h300 >> 2] == 'h400e_0000 && ext_mem['h304 >> 2] == 0 &&
                ext_mem['h308 >> 2] == 'h3ff8_0000 && ext_mem['h30c >> 2] == 0 &&
                ext_mem['h310 >> 2] == 'h400b_0000 && ext_mem['h314 >> 2] == 0 &&
                ext_mem['h318 >> 2] == 'h3ff8_0000 && ext_mem['h31c >> 2] == 0 &&
                ext_mem['h320 >> 2] == 'h4000_0000 && ext_mem['h324 >> 2] == 0)
            else $fatal(1, "Floating-point arithmetic was not committed to the guest destination");

        // An enabled invalid exception in a branch delay slot must leave
        // the FR unchanged while setting FPSCR status and saving the branch PC.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        emit('h02, 'h410e); // SR.BL=0
        literal('h04, 0, 'h84);
        emit('h06, 'h406a); // FPSCR.EN.V
        emit('h08, 'hf09d);
        literal('h0a, 1, 'h88);
        emit('h0c, 'hf118); // FMOV @R1,FR1 (SH-4 signaling NaN)
        emit('h0e, 'ha002); // BRA 0x16
        emit('h10, 'hf012); // FMUL FR1,FR0 in the delay slot
        literal('h100, 2, 'h140);
        emit('h102, 'h6822); // EXPEVT
        emit('h104, 'h096a); // FPSCR
        emit('h106, 'hf01d); // Observe the unchanged FR0
        emit('h108, 'h0a5a);
        emit('h10a, 'h0b42); // SPC
        emit('h10c, 'he000);
        emit('h10e, 'h406a); // Disable the trap
        emit('h110, 'h002b);
        emit('h112, 'h0009);
        image['h80 >> 2] = 'h4000_0000;
        image['h84 >> 2] = 'h800;
        image['h88 >> 2] = 'h200;
        image['h140 >> 2] = 'hff00_0024;
        image['h200 >> 2] = 'h7fc0_0000;
        start_bus();
        wait (retired && retired_pc == 'h10);
        assert (dut.gpr[8] == 'h120 && dut.gpr[9] == 'h10840 && dut.gpr[10] == 'h3f80_0000 &&
                dut.gpr[11] == 'he && dut.fpu_regs.fr_even[0] == 'h7fbf_ffff)
            else $fatal(1, "Arithmetic exception did not preserve the destination or retry the branch");

        // The SH-4 requests software completion for normal-operand addition
        // with the O/U/I trap enables, even if the sum would be exact.
        image = '{default:32'hfffd_fffd};
        literal('h00, 0, 'h80);
        emit('h02, 'h406a);
        emit('h04, 'hf09d);
        emit('h06, 'hf19d);
        emit('h08, 'hf010);
        image['h80 >> 2] = 'h80; // FPSCR.EN.I
        start_bus();
        expect_stop(13, 'h08);
        assert (dut.expevt == 'h120 && dut.fpscr == 'h80 && dut.fpu_regs.fr_even[0] == 'h3f80_0000)
            else $fatal(1, "Enabled FADD exact-result software trap was not precise");

        // A masked divide by zero publishes cause and sticky bits together.
        // The next exact operation clears the cause but leaves Z sticky.
        // With EN.Z set the divider must trap before writeback.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'hf09d);
        emit('h02, 'hf18d);
        emit('h04, 'hf013); // FDIV FR1,FR0
        emit('h06, 'h086a); // STS FPSCR,R8
        emit('h08, 'hf09d);
        emit('h0a, 'hf000); // FADD FR0,FR0
        emit('h0c, 'h096a);
        literal('h0e, 0, 'h80);
        emit('h10, 'h406a);
        emit('h12, 'hf09d);
        emit('h14, 'hf013);
        image['h80 >> 2] = 'h400; // FPSCR.EN.Z
        start_bus();
        expect_stop(13, 'h14);
        assert (dut.gpr[8] == 'h48021 && dut.gpr[9] == 'h40021)
            else $fatal(1, "Masked FDIV lost cause or sticky status");
        assert (dut.expevt == 'h120 && dut.fpscr == 'h8420 && dut.fpu_regs.fr_even[0] == 'h3f80_0000)
            else $fatal(1, "FDIV did not trap before updating FR0");

        // FSQRT software completion is controlled by EN.I alone.
        image = '{default:32'hfffd_fffd};
        literal('h00, 0, 'h80);
        emit('h02, 'h406a);
        emit('h04, 'hf09d);
        emit('h06, 'hf06d);
        literal('h08, 0, 'h84);
        emit('h0a, 'h406a);
        emit('h0c, 'hf06d);
        image['h80 >> 2] = 'h200; // EN.O must let the exact square root retire.
        image['h84 >> 2] = 'h80; // EN.I traps even for an exact result.
        start_bus();
        expect_stop(13, 'h0c);
        assert (dut.expevt == 'h120 && dut.fpscr == 'h80 && dut.fpu_regs.fr_even[0] == 'h3f80_0000)
            else $fatal(1, "FSQRT exact-result software trap was not precise");

        // Comparisons retire T, while conversions target the selected FR pair or FPUL.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'he000);
        emit('h02, 'h406a); // FPSCR.PR=0
        emit('h04, 'he0fd);
        emit('h06, 'h405a);
        emit('h08, 'hf02d); // FLOAT FPUL,FR0
        emit('h0a, 'hf19d); // FLDI1 FR1
        emit('h0c, 'hf105); // FCMP/GT FR0,FR1
        emit('h0e, 'h0829); // MOVT R8
        emit('h10, 'hf014); // FCMP/EQ FR1,FR0
        emit('h12, 'h0929);
        emit('h14, 'hf03d); // FTRC FR0,FPUL
        emit('h16, 'h0a5a);
        literal('h18, 0, 'h80);
        emit('h1a, 'h406a); // FPSCR.PR=1
        literal('h1c, 0, 'h84);
        emit('h1e, 'h405a);
        emit('h20, 'hf2ad); // FCNVSD FPUL,DR2
        emit('h22, 'he000);
        emit('h24, 'h405a);
        emit('h26, 'hf2bd); // FCNVDS DR2,FPUL
        emit('h28, 'h0b5a);
        emit('h2a, 'hf23d); // FTRC DR2,FPUL
        emit('h2c, 'h0c5a);
        image['h80 >> 2] = 'h0008_0000;
        image['h84 >> 2] = 'h3fc0_0000;
        start_bus();
        wait (retired && retired_pc == 'h2c);
        assert (dut.gpr[8] == 1 && dut.gpr[9] == 0 && dut.gpr[10] == 'hffff_fffd &&
                dut.gpr[11] == 'h3fc0_0000 && dut.gpr[12] == 1)
            else $fatal(1, "Floating-point comparison or conversion did not retire");

        // A signaling NaN with enabled invalid leaves SR.T at its previous value.
        image = '{default:32'hfffd_fffd};
        literal('h00, 0, 'h80);
        emit('h02, 'h406a);
        literal('h04, 0, 'h84);
        emit('h06, 'h405a);
        emit('h08, 'hf00d); // FSTS FPUL,FR0
        emit('h0a, 'hf19d);
        emit('h0c, 'h0018); // SETT
        emit('h0e, 'hf014);
        image['h80 >> 2] = 'h800;
        image['h84 >> 2] = 'h7fc0_0000;
        start_bus();
        expect_stop(13, 'h0e);
        assert (dut.expevt == 'h120 && dut.fpscr == 'h10840 && dut.sr[0])
            else $fatal(1, "FCMP/EQ invalid exception changed SR.T");

        // FMAC consumes FR0, FRm, and the old FRn with one final rounding.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'he000);
        emit('h02, 'h406a);
        literal('h04, 5, 'h80);
        emit('h06, 'hf059);
        emit('h08, 'hf159);
        emit('h0a, 'hf259);
        emit('h0c, 'hf21e); // FMAC FR0,FR1,FR2
        emit('h0e, 'hf21d);
        emit('h10, 'h085a);
        emit('h12, 'h096a); // Save the FMAC status before provoking cause E.
        emit('h14, 'hf359); // Smallest positive denormal
        emit('h16, 'hf230); // FADD FR3,FR2 must trap even with enables clear.
        image['h80 >> 2] = 'h200;
        image['h200 >> 2] = 'h3f80_0001;
        image['h204 >> 2] = 'h3f7f_fffe;
        image['h208 >> 2] = 'hbf80_0000;
        image['h20c >> 2] = 1;
        start_bus();
        expect_stop(13, 'h16);
        assert (dut.gpr[8] == 'ha880_0000 && dut.gpr[9] == 0)
            else $fatal(1, "FMAC did not read all three operands or rounded the product early");
        assert (dut.expevt == 'h120 && dut.fpscr == 'h20000 && retired_pc == 'h14 &&
                dut.fpu_regs.fr_even[1] == 'ha880_0000)
            else $fatal(1, "Masked unimplemented operation committed or lost cause E");

        // Back-to-back dependencies, including FMAC with FRn == FRm
        // and then FRn == FR0. Only count clocks after fetch acceptance.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'hf09d); // FLDI1 FR0
        emit('h02, 'hf000); // FADD FR0,FR0 -> 2
        emit('h04, 'hf30c); // FMOV FR0,FR3
        emit('h06, 'hf33e); // FMAC FR0,FR3,FR3 -> 6
        emit('h08, 'hf03e); // FMAC FR0,FR3,FR0 -> 14
        emit('h0a, 'hf04d); // FNEG FR0 -> -14
        literal('h0c, 1, 'h80);
        emit('h0e, 'h416a); // LDS R1,FPSCR
        emit('h10, 'hf30e); // FMAC FR0,FR0,FR3 must trap before writeback
        image['h80 >> 2] = 'h80; // FPSCR.EN.I
        start_bus();
        for (int fp_pc = 2; fp_pc <= 6; fp_pc += 2) begin
            // A register move can consume its successor on its own write edge.
            while (!(dut.fetch_consume && dut.fetch_pc == fp_pc) && fault == 0 && cycle < 500)
                @(negedge clk);
            repeat (fp_pc == 4 ? 3 : 2) @(negedge clk);
            assert (dut.pc == fp_pc && (fp_pc == 4 ? dut.fp_write_register : dut.fp_arithmetic.start))
                else $fatal(1, "Expected scalar FP launch or move at %h, got PC %h stage %h", fp_pc, dut.pc, dut.stage);
        end
        // EXECUTE accepts both factors. CLASSIFY reads the old destination.
        repeat (2) @(negedge clk);
        assert (dut.fp_addend == 'h4000_0000 && dut.fpu_regs.fr_odd[1] == 'h4000_0000)
            else $fatal(1, "FMAC lost the old destination during classification");
        while (!dut.fp_arith_done && cycle < 500)
            @(negedge clk);
        @(negedge clk);
        assert (dut.pc == 6 && dut.fp_write_register && dut.fp_update_exceptions &&
                dut.fpu_regs.fr_odd[1] == 'h4000_0000)
            else $fatal(1, "Masked FMAC did not reach commit immediately after completion");
        reset = 1;
        @(negedge clk);
        assert (!retired && !dut.fp_arith_done && !dut.fp_write_register &&
                dut.fpu_regs.fr_odd[1] == 'h4000_0000 && dut.fpscr == 'h40001)
            else $fatal(1, "Reset did not cancel the direct FMAC commit");
        start_bus();
        expect_stop(13, 'h10);
        assert (dut.expevt == 'h120 && dut.fpscr == 'h80 && retired_pc == 'h0e &&
                dut.fpu_regs.fr_even[0] == 'hc160_0000 && dut.fpu_regs.fr_odd[1] == 'h40c0_0000)
            else $fatal(1, "Aliased FMAC read stale data or a fault changed the destination");

        // Only the addend is a signaling NaN. Classification must see the
        // just-written FR3 rather than the previous FMAC's normal addend.
        image['h80 >> 2] = 'h800; // FPSCR.EN.V
        image['h84 >> 2] = 'h7fc0_0000;
        literal('h10, 5, 'h84);
        emit('h12, 'h455a); // LDS R5,FPUL
        emit('h14, 'hf30d); // FSTS FPUL,FR3
        emit('h16, 'hf30e); // FMAC FR0,FR0,FR3
        start_bus();
        expect_stop(13, 'h16);
        assert (dut.expevt == 'h120 && dut.fpscr == 'h10840 && retired_pc == 'h14 &&
                dut.fpu_regs.fr_odd[1] == 'h7fc0_0000)
            else $fatal(1, "FMAC misclassified or overwrote the new addend");

        // FIPR writes the last lane. FTRV uses the opposite bank in column order
        // and reads every source lane before publishing the first result.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'he000);
        emit('h02, 'h406a);
        literal('h04, 5, 'h80);
        emit('h06, 'hfbfd);
        for (int lane = 0; lane < 16; lane++)
            emit('h08 + lane * 2, {4'hf, 4'(lane), 8'h59});
        emit('h28, 'hfbfd);
        for (int lane = 4; lane < 12; lane++)
            emit('h2a + (lane - 4) * 2, {4'hf, 4'(lane), 8'h59});
        emit('h3a, 'hf9ed); // FIPR FV4,FV8
        emit('h3c, 'hf5fd); // FTRV XMTRX,FV4
        emit('h3e, 'h086a); // STS FPSCR,R8
        literal('h40, 0, 'h84);
        emit('h42, 'h406a);
        emit('h44, 'hf5fd); // EN.V traps before any matrix result writes.
        image['h80 >> 2] = 'h200;
        image['h84 >> 2] = 'h800;
        image['h200 >> 2] = 'h3f80_0000; // Matrix column 0: (1,2,0,0)
        image['h204 >> 2] = 'h4000_0000;
        image['h208 >> 2] = 0;
        image['h20c >> 2] = 0;
        image['h210 >> 2] = 0;           // Matrix column 1: (0,1,-1,0)
        image['h214 >> 2] = 'h3f80_0000;
        image['h218 >> 2] = 'hbf80_0000;
        image['h21c >> 2] = 0;
        image['h220 >> 2] = 0;           // Matrix column 2: (0,0,1,0)
        image['h224 >> 2] = 0;
        image['h228 >> 2] = 'h3f80_0000;
        image['h22c >> 2] = 0;
        image['h230 >> 2] = 'h4080_0000; // Matrix column 3: (4,0,0,1)
        image['h234 >> 2] = 0;
        image['h238 >> 2] = 0;
        image['h23c >> 2] = 'h3f80_0000;
        image['h240 >> 2] = 'h3f80_0000; // FV4: (1,2,3,4)
        image['h244 >> 2] = 'h4000_0000;
        image['h248 >> 2] = 'h4040_0000;
        image['h24c >> 2] = 'h4080_0000;
        image['h250 >> 2] = 'h40a0_0000; // FV8: (5,6,7,8)
        image['h254 >> 2] = 'h40c0_0000;
        image['h258 >> 2] = 'h40e0_0000;
        image['h25c >> 2] = 'h4100_0000;
        start_bus();
        begin : measure_vector_latency
            int cycles, lower_terms, upper_terms, writes;
            wait (retired && retired_pc == 'h3a);
            writes = 0;
            cycles = 0;
            lower_terms = 0;
            upper_terms = 0;
            do begin
                @(negedge clk);
                cycles++;
                if (dut.pc == 'h3c && dut.fp_write_register) begin
                    assert (dut.fpu_regs.write_pair && dut.fpu_regs.write_number == (writes == 0 ? 4 : 6))
                        else $fatal(1, "FTRV wrote the wrong pair or bank");
                    writes++;
                end
                if (dut.fp_dot_low_offer && dut.fp_dot_low_ready)
                    lower_terms++;
                if (dut.fp_dot_high_offer && dut.fp_dot_high_ready)
                    upper_terms++;
            end while (!(retired && retired_pc == 'h3c) && fault == 0 && cycles <= 33);
            assert (retired && retired_pc == 'h3c && cycles <= 33)
                else $fatal(1, "Paired FTRV missed 33 clocks after FIPR (%0d clocks)", cycles);
            assert (writes == 2) else $fatal(1, "FTRV used %0d write edges", writes);
            assert (lower_terms == 8 && upper_terms == 8)
                else $fatal(1, "Wrong per-lane accepted term count %0d/%0d", lower_terms, upper_terms);
            $display("PAIRED_FTRV_CYCLES %0d LOWER %0d UPPER %0d", cycles, lower_terms, upper_terms);
        end
        expect_stop(13, 'h44);
        assert (dut.fpu_regs.fr_odd[5] == 'h428c_0000 &&
                dut.fpu_regs.fr_even[2] == 'h4188_0000 && dut.fpu_regs.fr_odd[2] == 'h4080_0000 &&
                dut.fpu_regs.fr_even[3] == 'h3f80_0000 && dut.fpu_regs.fr_odd[3] == 'h4080_0000 &&
                dut.gpr[8] == 'h1004 && dut.fpscr == 'h1804)
            else $fatal(1, "Vector execution or precise FTRV software trap failed");

        // Reuse the initialized matrix and FV4. Reset clears FPSCR but
        // leaves both register banks intact. Abort the next FTRV while
        // its second pair is starting and its first pair is still busy.
        emit('h00, 'hf5fd);
        start_bus();
        while (!(dut.fp_vector_offer && dut.fp_matrix_upper &&
                 dut.fp_vector_lane == 1) && fault == 0 && cycle < 100)
            @(negedge clk);
        assert (fault == 0 && cycle < 100 && dut.fp_matrix_first_done == 0)
            else $fatal(1, "Second matrix pair failed to overlap the first");
        reset = 1;
        repeat (3) @(negedge clk);
        assert (!dut.fp_dot_low_done && !dut.fp_dot_high_done && !dut.fp_write_register &&
                dut.fpu_regs.fr_even[2] == 'h4188_0000 && dut.fpu_regs.fr_odd[2] == 'h4080_0000 &&
                dut.fpu_regs.fr_even[3] == 'h3f80_0000 && dut.fpu_regs.fr_odd[3] == 'h4080_0000)
            else $fatal(1, "Reset failed to cancel the overlapping rows");

        // Cancel FIPR and each of the four finite FTRV results on the
        // exact edge the shared packer would return it. The write port
        // must ignore the old result even for a single reset edge.
        for (int stop_at = 0; stop_at <= 4; stop_at++) begin
            int replies;
            logic [31:0] saved_fr11;
            saved_fr11 = dut.fpu_regs.fr_odd[5];
            image = '{default:32'h0009_0009};
            emit('h00, stop_at == 0 ? 16'hf9ed : 16'hf5fd);
            start_bus();
            replies = 0;
            while (!(dut.dot_pair.fin_done && replies == (stop_at == 0 ? 0 : stop_at - 1)) &&
                   fault == 0 && cycle < 100) begin
                if (dut.dot_pair.fin_done)
                    replies++;
                @(negedge clk);
            end
            assert (fault == 0 && cycle < 100 && (dut.fp_dot_low_done || dut.fp_dot_high_done))
                else $fatal(1, "Missing dot return at reset case %0d", stop_at);
            reset = 1;
            @(negedge clk);
            reset = 0;
            ext_mem = '{default:32'h0009_0009};
            repeat (16) begin
                assert (!dut.fp_dot_low_done && !dut.fp_dot_high_done && !dut.fp_write_register &&
                        !dut.matrix_pending && !dut.matrix_upper_due &&
                        dut.fpu_regs.fr_odd[5] == saved_fr11 &&
                        dut.fpu_regs.fr_even[2] == 'h4188_0000 && dut.fpu_regs.fr_odd[2] == 'h4080_0000 &&
                        dut.fpu_regs.fr_even[3] == 'h3f80_0000 && dut.fpu_regs.fr_odd[3] == 'h4080_0000)
                    else $fatal(1, "Stale dot completion after reset case %0d", stop_at);
                @(negedge clk);
            end
        end

        // A special row can finish term 3 before the other row even
        // accepts it (DN=0, minsub * minsub in term 2). Exercise both
        // physical lanes and require precise invalid handling before writes.
        for (int fast = 0; fast < 2; fast++) begin
            for (int trap = 0; trap < 2; trap++) begin
                int early_done, lower_terms, upper_terms, cycles;
                logic [31:0] v0, v1, v2, v3;
                image = '{default:32'hfffd_fffd};
                literal('h00, 0, 'h80);
                emit('h02, 'h406a); // DN=0; optionally enable invalid.
                literal('h04, 5, 'h84);
                emit('h06, 'hfbfd);
                for (int i = 0; i < 16; i++)
                    emit('h08 + 2*i, {4'hf, 4'(i), 8'h59});
                emit('h28, 'hfbfd);
                for (int i = 0; i < 4; i++)
                    emit('h2a + 2*i, {4'hf, 4'(i), 8'h59});
                emit('h32, 'hf1fd);
                image['h80 >> 2] = trap != 0 ? 32'h800 : 0;
                image['h84 >> 2] = 'h200;
                for (int i = 0; i < 16; i++) image[('h200 >> 2) + i] = 0;
                image[('h200 >> 2) + fast] = 'h7f80_0000;
                image[('h220 >> 2) + (1 - fast)] = 1;
                image[('h230 >> 2) + (1 - fast)] = 'h3f80_0000;
                image['h238 >> 2] = 'h4000_0000;
                image['h23c >> 2] = 'h4040_0000;
                image['h240 >> 2] = trap != 0 ? 0 : 'h3f80_0000;
                image['h244 >> 2] = 0;
                image['h248 >> 2] = 1;
                image['h24c >> 2] = 'h3f80_0000;
                early_done = 0;
                lower_terms = 0;
                upper_terms = 0;
                start_bus();
                for (cycles = 0; fault == 0 && cycles < 1200; cycles++) begin
                    @(negedge clk);
                    if (dut.fp_dot_low_offer && dut.fp_dot_low_ready) lower_terms++;
                    if (dut.fp_dot_high_offer && dut.fp_dot_high_ready) upper_terms++;
                    if (dut.fp_vector_offer && dut.fp_vector_lane == 3 && !dut.fp_dot_ready &&
                        (fast == 0 ? dut.fp_dot_low_done : dut.fp_dot_high_done)) early_done++;
                end
                assert (early_done == 1 && lower_terms == 8 && upper_terms == 8)
                    else $fatal(1, "Early FTRV result was lost or a term was duplicated");
                v0 = dut.fpu_regs.fr_even[0];
                v1 = dut.fpu_regs.fr_odd[0];
                v2 = dut.fpu_regs.fr_even[1];
                v3 = dut.fpu_regs.fr_odd[1];
                if (trap != 0) begin
                    assert (fault == 13 && fault_pc == 'h32 && dut.expevt == 'h120 && dut.fpscr == 'h11844 &&
                            {v0, v1, v2, v3} == 128'h00000000_00000000_00000001_3f800000)
                        else $fatal(1, "Early invalid FTRV result wrote a destination or lost its cause");
                end else begin
                    assert (fault == 1 && fault_pc == 'h34 && dut.fpscr == 'h1004 &&
                            v0 == (fast == 0 ? 32'h7f80_0000 : 32'h3f80_0000) &&
                            v1 == (fast == 1 ? 32'h7f80_0000 : 32'h3f80_0000) &&
                            v2 == 'h4000_0000 && v3 == 'h4040_0000)
                        else $fatal(1, "Early FTRV result did not retire in the correct vector lane");
                end
            end
        end
        $display("PAIRED_FTRV_ASYMMETRIC PASS");

        // The three compound instructions are illegal in double-precision mode.
        for (int instruction = 0; instruction < 3; instruction++) begin
            image = '{default:32'hfffd_fffd};
            literal('h00, 0, 'h80);
            emit('h02, 'h406a);
            case (instruction)
                0: emit('h04, 'hf20e);
                1: emit('h04, 'hf9ed);
                2: emit('h04, 'hf5fd);
                default: ;
            endcase
            image['h80 >> 2] = 'h0008_0000;
            start_bus();
            expect_stop(1, 'h04);
        end

        // FSRRA writes a reciprocal root and FSCA writes an even/odd pair.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'he000);
        emit('h02, 'h406a);
        literal('h04, 5, 'h80);
        emit('h06, 'hf459); // 4.0 in FR4
        emit('h08, 'hf47d); // FSRRA FR4
        emit('h0a, 'hf41d);
        emit('h0c, 'h085a);
        literal('h0e, 0, 'h84);
        emit('h10, 'h405a);
        emit('h12, 'hf2fd); // FSCA FPUL,DR2, a quarter revolution
        emit('h14, 'h096a);
        literal('h16, 0, 'h8c);
        emit('h18, 'h405a);
        emit('h1a, 'hf4fd); // FSCA at the midpoint of the chord below pi/2.
        literal('h1c, 0, 'h88);
        emit('h1e, 'h406a);
        emit('h20, 'he000);
        emit('h22, 'h405a);
        emit('h24, 'hf2fd); // EN.I traps before overwriting either lane.
        image['h80 >> 2] = 'h200;
        image['h84 >> 2] = 'h0123_4000;
        image['h88 >> 2] = 'h80;
        image['h8c >> 2] = 'h3ff8;
        image['h200 >> 2] = 'h4080_0000;
        start_bus();
        expect_stop(13, 'h24);
        assert (dut.gpr[8] == 'h3f00_0000 && dut.gpr[9] == 'h1004 &&
                dut.fpu_regs.fr_even[1] == 'h3f80_0000 && dut.fpu_regs.fr_odd[1][30:0] == 0 &&
                dut.fpu_regs.fr_even[2] == 'h3f7f_fffb &&
                dut.fpu_regs.fr_odd[2] inside {[32'h3a49_0d00:32'h3a49_1100]} &&
                dut.fpscr == 'h1084)
            else $fatal(1, "Approximate floating-point instruction failed");

        // Banked control transfers always use the bank opposite SR.RB.
        // When LDC.L restores SR, the postincrement belongs to the old bank.
        image = '{default:32'hfffd_fffd};
        emit('h00, 'he211);
        emit('h02, 'h42be); // LDC R2,R3_BANK
        emit('h04, 'h08b2); // STC R3_BANK,R8
        emit('h06, 'he322);
        literal('h08, 15, 'h80);
        emit('h0a, 'h4fb3); // STC.L R3_BANK,@-R15
        emit('h0c, 'h4fc7); // LDC.L @R15+,R4_BANK
        emit('h0e, 'h42fa); // LDC R2,DBR
        emit('h10, 'h09fa); // STC DBR,R9
        emit('h12, 'h4ff2); // STC.L DBR,@-R15
        emit('h14, 'h4f17); // LDC.L @R15+,GBR
        literal('h16, 1, 'h84);
        emit('h18, 'h4107); // LDC.L @R1+,SR, switching to bank zero
        emit('h1a, 'h0a92); // STC R1_BANK,R10, now looking at bank one
        emit('h1c, 'h0bb2); // STC R3_BANK,R11, the previously active R3
        emit('h1e, 'h0c12); // STC GBR,R12
        emit('h20, 'h0d02); // STC SR,R13
        emit('h22, 'he000);
        emit('h24, 'h400e); // Enter user mode
        emit('h26, 'h4f13); // STC.L GBR,@-R15 is legal in user mode
        emit('h28, 'h401e); // Zero GBR
        emit('h2a, 'h4f17); // Restore GBR from the user stack
        emit('h2c, 'h0e12); // STC GBR,R14
        emit('h2e, 'h4f87); // User LDC.L to a bank register is illegal
        image['h80 >> 2] = 'h300;
        image['h84 >> 2] = 'h204;
        image['h204 >> 2] = 'h4000_0001;
        start_bus();
        expect_stop(1, 'h100);
        assert (dut.gpr_storage[3] == 'h11 && dut.gpr_storage[4] == 'h11 &&
                dut.gpr_storage[19] == 'h22 && dut.gpr[8] == 'h11 && dut.gpr[9] == 'h11 &&
                dut.gpr[10] == 'h208 && dut.gpr[11] == 'h22 && dut.gpr[12] == 'h11 &&
                dut.gpr[13] == 'h4000_0001 && dut.gpr[14] == 'h11 && dut.gpr[15] == 'h300 &&
                dut.spc == 'h2e && dut.ssr == 0)
            else $fatal(1, "Control transfer, privilege, or old-bank postincrement was incorrect");

        // Load the saved context through separate stack slots, then save it
        // in reverse order. DBR has a distinct encoding from R7_BANK.
        image = '{default:32'hfffd_fffd};
        literal('h00, 15, 'h80);
        emit('h02, 'h4f27); // LDC.L @R15+,VBR
        emit('h04, 'h4f37); // LDC.L @R15+,SSR
        emit('h06, 'h4f47); // LDC.L @R15+,SPC
        emit('h08, 'h4ff6); // LDC.L @R15+,DBR
        emit('h0a, 'h7f20); // Save to a different stack area
        emit('h0c, 'h4ff2); // STC.L DBR,@-R15
        emit('h0e, 'h4f43); // STC.L SPC,@-R15
        emit('h10, 'h4f33); // STC.L SSR,@-R15
        emit('h12, 'h4f23); // STC.L VBR,@-R15
        emit('h14, 'h4f03); // STC.L SR,@-R15
        emit('h16, 'h4f07); // LDC.L @R15+,SR
        image['h80 >> 2] = 'h200;
        image['h200 >> 2] = 'ha000_0800;
        image['h204 >> 2] = 'h7000_8303;
        image['h208 >> 2] = 'ha000_1234;
        image['h20c >> 2] = 'h9876_5432;
        start_bus();
        expect_stop(1, 'h18);
        assert (dut.vbr == 'ha000_0800 && dut.ssr == 'h7000_8303 && dut.spc == 'ha000_1234 &&
                dut.dbr == 'h9876_5432 && dut.gpr[15] == 'h220 &&
                ext_mem['h21c >> 2] == 'h7000_00f0 && ext_mem['h220 >> 2] == 'ha000_0800 &&
                ext_mem['h224 >> 2] == 'h7000_8303 && ext_mem['h228 >> 2] == 'ha000_1234 &&
                ext_mem['h22c >> 2] == 'h9876_5432)
            else $fatal(1, "Longword stack transfers did not round trip control state");

        image['h80 >> 2] = 'h201;
        emit('h02, 'h4f07);
        start_bus();
        expect_stop(4, 'h02);
        assert (dut.gpr[15] == 'h201 && dut.sr == 'h7000_00f0)
            else $fatal(1, "Faulting LDC.L changed SR or postincremented its base");
        image['h80 >> 2] = 'h200;
        emit('h02, 'ha002); // BRA with LDC.L in the slot
        emit('h04, 'h4f07);
        start_bus();
        expect_stop(2, 'h04);
        assert (dut.gpr[15] == 'h200 && dut.sr == 'h7000_00f0)
            else $fatal(1, "Slot-illegal LDC.L changed architectural state");

        // Enter the next trap with the newly committed VBR. The vector
        // addition wraps at 32 bits and preserves the low VBR bits.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        emit('h02, 'h412e); // LDC R1,VBR
        emit('h04, 'he000);
        emit('h06, 'h400e); // Clear BL
        emit('h08, 'hc317); // TRAPA #0x17
        emit('hfe, 'he37d); // Handler at (VBR + 0x100) modulo 2^32
        image['h80 >> 2] = 'hffff_fffe;
        start_bus();
        expect_stop(1, 'h100);
        assert (dut.gpr[3] == 'h7d && dut.vbr == 'hffff_fffe && dut.spc == 'ha && dut.tra == 'h17)
            else $fatal(1, "Trap did not select the updated, wrapped VBR vector");

        // Write and read back distinct values at the consecutive P4 status
        // registers without letting one side effect update another index.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        literal('h02, 2, 'h84);
        emit('h04, 'h1120); // MOV.L R2,@(0,R1)  TRA
        emit('h06, 'h7204);
        emit('h08, 'h1121); // MOV.L R2,@(4,R1)  EXPEVT
        emit('h0a, 'h7204);
        emit('h0c, 'h1122); // MOV.L R2,@(8,R1)  INTEVT
        emit('h0e, 'h5410);
        emit('h10, 'h5511);
        emit('h12, 'h5612);
        image['h80 >> 2] = 'hff00_0020;
        image['h84 >> 2] = 'h02a8;
        start_bus();
        expect_stop(1, 'h14);
        assert (dut.gpr[4] == 'h02a8 && dut.gpr[5] == 'h02ac && dut.gpr[6] == 'h02b0)
            else $fatal(1, "P4 status register stores wrote the wrong values or indices");

        // Equal-priority interrupts remain masked. Raising the priority as
        // the branch retires must defer acknowledgement until after its slot.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        emit('h02, 'h410e); // LDC R1,SR
        emit('h04, 'he20a);
        emit('h06, 'hef50);
        emit('h08, 'hed00);
        emit('h0a, 'ha005); // BRA 0x18
        emit('h0c, 'h7201); // ADD #1,R2 in the slot
        emit('h18, 'h7202);
        emit('h1a, 'h001b); // SLEEP
        emit('h1c, 'h7204);
        emit('h600, 'h0842); // STC SPC,R8
        emit('h602, 'h0932); // STC SSR,R9
        emit('h604, 'h4f32); // STC.L SGR,@-R15
        emit('h606, 'h6af6); // MOV.L @R15+,R10
        literal('h608, 1, 'h640);
        emit('h60a, 'h6b12); // Read INTEVT into R11
        emit('h60c, 'h7d01); // Count entries in shared R13
        emit('h60e, 'h002b); // RTE
        emit('h610, 'h0009);
        image['h80 >> 2] = 32'h4000_0050;
        image['h640 >> 2] = 32'hff00_0028;
        irq_level = 5;
        irq_event = 'h340;
        start_bus();
        wait (retired && retired_pc == 'ha);
        assert (!irq_ack && dut.intevt == 0) else $fatal(1, "Equal-priority IRQ was accepted");
        @(negedge clk);
        irq_level = 6;
        wait (irq_ack);
        @(negedge clk);
        // The controller can present a different event after acknowledgement.
        irq_level = 5;
        irq_event = 'h300;
        @(negedge clk);
        assert (dut.spc == 'h18 && dut.gpr_storage[2] == 11 && dut.gpr[13] == 0 &&
                dut.ssr == 'h4000_0050 && dut.sgr == 'h50 && dut.intevt == 'h340)
            else $fatal(1, "IRQ interrupted a delay slot or saved incorrect state");
        wait (retired && retired_pc == 'h1a);
        @(negedge clk); // Let the SLEEP retirement pulse complete.
        repeat (20) begin
            @(negedge clk);
            assert (!retired && !irq_ack) else $fatal(1, "Masked IRQ woke SLEEP");
        end
        assert (dut.gpr[8] == 'h18 && dut.gpr[9] == 'h4000_0050 && dut.gpr[10] == 'h50 &&
                dut.gpr[11] == 'h340 && dut.gpr[13] == 1 && dut.gpr[2] == 13)
            else $fatal(1, "First IRQ handler or RTE did not complete");
        irq_level = 7;
        irq_event = 'h420;
        wait (irq_ack);
        @(negedge clk);
        irq_level = 0;
        expect_stop(1, 'h100);
        assert (dut.gpr[8] == 'h1c && dut.gpr[9] == 'h4000_0050 && dut.gpr[11] == 'h420 &&
                dut.gpr[13] == 2 && dut.gpr_storage[2] == 17 && dut.intevt == 'h420)
            else $fatal(1, "IRQ did not wake SLEEP and resume at the next instruction");

        // A newly asserted NMI also wins when both inputs first arrive on
        // the same cycle while asleep.
        start_bus();
        wait (retired && retired_pc == 'h1a);
        @(negedge clk);
        irq_level = 15;
        irq_event = 'h400;
        nmi = 1;
        @(negedge clk);
        assert (!irq_ack && nmi_ack && dut.intevt == 'h1c0)
            else $fatal(1, "A new NMI lost priority to a simultaneous IRQ");
        irq_level = 0;
        nmi = 0;
        @(negedge clk);
        assert (dut.spc == 'h1c && dut.ssr == 'h4000_0050 && dut.sgr == 'h50)
            else $fatal(1, "NMI did not save the interrupted context");
        expect_stop(1, 'h100);
        assert (dut.gpr[11] == 'h1c0 && dut.gpr_storage[2] == 17)
            else $fatal(1, "NMI did not wake SLEEP and return");

        // BL still blocks normal execution, but SLEEP can accept an IRQ
        // above IMASK and saves the original BL bit for RTE.
        image['h80 >> 2] = 32'h5000_0050;
        irq_level = 6;
        irq_event = 'h320;
        start_bus();
        wait (retired && retired_pc == 'h1a);
        assert (!irq_ack && dut.intevt == 0)
            else $fatal(1, "IRQ escaped BL before SLEEP");
        wait (irq_ack);
        @(negedge clk);
        irq_level = 0;
        @(negedge clk);
        assert (dut.spc == 'h1c && dut.ssr == 'h5000_0050 && dut.intevt == 'h320)
            else $fatal(1, "IRQ did not wake SLEEP with BL set");
        wait (retired && retired_pc == 'h1c);
        assert (dut.sr == 'h5000_0050 && dut.gpr_storage[2] == 17)
            else $fatal(1, "RTE did not restore the blocked state and resume after SLEEP");
        expect_stop(1, 'h1e);
        image['h80 >> 2] = 32'h4000_0050;

        // An NMI edge captured with BL set takes priority over a pending IRQ
        // when BL clears. Holding the NMI input high must yield a single entry.
        emit('h08, 'h0009);
        emit('h0e, 'hfffd);
        emit('h604, 'h0a3a); // STC SGR,R10
        emit('h606, 'h0009);
        emit('h60c, 'h0009);
        irq_level = 15;
        irq_event = 'h400;
        nmi = 1;
        start_bus();
        wait (retired && retired_pc == 'h60a);
        assert (!irq_ack && dut.gpr[8] == 4 && dut.gpr[11] == 'h1c0)
            else $fatal(1, "Latched NMI did not take priority over IRQ");
        wait (irq_ack);
        @(negedge clk);
        irq_level = 0;
        @(negedge clk);
        assert (dut.spc == 4 && dut.intevt == 'h400) else $fatal(1, "Pending IRQ was lost after NMI");
        wait (retired && retired_pc == 'h18);
        assert (dut.gpr[11] == 'h400) else $fatal(1, "Held NMI was taken twice");
        nmi = 0;
        reset = 1;

        // The interrupt controller can permit NMI entry with BL still set.
        nmi = 1;
        nmi_while_blocked = 1;
        start_bus();
        wait (retired && retired_pc == 'h60a);
        assert (!irq_ack && dut.gpr[8] == 0 && dut.gpr[9] == 'h7000_00f0 && dut.gpr[11] == 'h1c0)
            else $fatal(1, "NMI override did not enter with BL set");
        nmi = 0;
        nmi_while_blocked = 0;

        // Exercise the on-chip timer and interrupt arbitration through
        // the same wrapper that is used for the Quartus diagnostic.
        @(negedge clk);
        reset = 1;
        bram_reset = 1;
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        literal('h02, 2, 'h84);
        emit('h04, 'h2121); // IPRA: TMU0 priority 5
        literal('h06, 3, 'h88);
        emit('h08, 'he210);
        emit('h0a, 'h1323); // TCNT0 = 16, allowing SLEEP to retire even with bus arbitration
        literal('h0c, 4, 'h8c);
        emit('h0e, 'he220);
        emit('h10, 'h2421); // TCR0: interrupt enable, peripheral clock /4
        literal('h12, 5, 'h90);
        emit('h14, 'h450e); // Clear BL and IMASK while remaining privileged
        literal('h16, 6, 'h94);
        emit('h18, 'he001);
        emit('h1a, 'h2600); // TSTR: start timer 0
        emit('h1c, 'h001b); // SLEEP
        emit('h1e, 'hee2d);
        image['h80 >> 2] = 'hffd0_0004;
        image['h84 >> 2] = 'h5000;
        image['h88 >> 2] = 'hffd8_0000;
        image['h8c >> 2] = 'hffd8_0010;
        image['h90 >> 2] = 'h4000_0000;
        image['h94 >> 2] = 'hffd8_0004;
        literal('h600, 1, 'h640);
        emit('h602, 'he000);
        emit('h604, 'h2100); // Stop TMU0
        literal('h606, 2, 'h644);
        emit('h608, 'h2201); // Clear UNF
        literal('h60a, 3, 'h648);
        emit('h60c, 'h6d32); // Read INTEVT in the interrupt handler
        emit('h60e, 'h002b);
        emit('h610, 'h0009);
        image['h640 >> 2] = 'hffd8_0004;
        image['h644 >> 2] = 'hffd8_0010;
        image['h648 >> 2] = 'hff00_0028;
        for (int word = 0; word <= 'h648 >> 2; word++) begin
            @(negedge clk);
            load_we = 1;
            load_word_addr = 9'(word);
            load_data = image[word];
        end
        @(negedge clk);
        load_we = 0;
        bram_reset = 0;
        wait (bram_fault != 0 || (bram_retired && bram_retired_pc == 'h1e));
        @(negedge clk);
        assert (bram_fault == 0 && bram.system_cpu.cpu.gpr[13] == 'h400 &&
                bram.system_cpu.cpu.gpr[14] == 'h2d)
            else $fatal(1, "TMU guest fault %d at %h, INTEVT %h, marker %h",
                        bram_fault, bram_fault_pc, bram.system_cpu.cpu.gpr[13], bram.system_cpu.cpu.gpr[14]);
        bram_reset = 1;

        // Program the DMAC through P4, then take its completion interrupt.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        literal('h02, 2, 'h84);
        emit('h04, 'h2121); // IPRC: DMAC priority 5
        literal('h06, 1, 'h88);
        literal('h08, 2, 'h8c);
        emit('h0a, 'h2122); // SAR0
        literal('h0c, 2, 'h90);
        emit('h0e, 'h1121); // DAR0
        emit('h10, 'he201);
        emit('h12, 'h1122); // DMATCR0
        literal('h14, 3, 'h94);
        emit('h16, 'h1133); // CHCR0
        literal('h18, 4, 'h98);
        emit('h1a, 'h440e); // Enable interrupts
        literal('h1c, 1, 'h9c);
        emit('h1e, 'he201);
        emit('h20, 'h2122); // DMAOR: start
        emit('h22, 'h001b); // SLEEP
        literal('h24, 1, 'ha0);
        emit('h26, 'h6e12); // Read the destination for the first time
        image['h80 >> 2] = 'hffd0_000c;
        image['h84 >> 2] = 'h0500;
        image['h88 >> 2] = 'hffa0_0000;
        image['h8c >> 2] = 'h0100;
        image['h90 >> 2] = 'h0140;
        image['h94 >> 2] = 'h5445;
        image['h98 >> 2] = 'h4000_0000;
        image['h9c >> 2] = 'hffa0_0040;
        image['ha0 >> 2] = 'h0140;
        image['h100 >> 2] = 'h0929_3aec;
        literal('h600, 1, 'h640);
        emit('h602, 'h6212); // Read CHCR0 before clearing TE
        emit('h604, 'he200);
        emit('h606, 'h2122);
        literal('h608, 3, 'h644);
        emit('h60a, 'h6d32); // Read INTEVT
        emit('h60c, 'h002b);
        emit('h60e, 'h0009);
        image['h640 >> 2] = 'hffa0_000c;
        image['h644 >> 2] = 'hff00_0028;
        for (int word = 0; word <= 'h644 >> 2; word++) begin
            @(negedge clk);
            load_we = 1;
            load_word_addr = 9'(word);
            load_data = image[word];
        end
        @(negedge clk);
        load_we = 0;
        bram_reset = 0;
        wait (bram_fault != 0 || (bram_retired && bram_retired_pc == 'h26));
        @(negedge clk);
        assert (bram_fault == 0 && bram.system_cpu.cpu.gpr[13] == 'h640 &&
                bram.system_cpu.cpu.gpr[14] == 'h0929_3aec)
            else $fatal(1, "DMA guest fault %d at %h, INTEVT %h, destination %h",
                        bram_fault, bram_fault_pc, bram.system_cpu.cpu.gpr[13], bram.system_cpu.cpu.gpr[14]);
        bram_reset = 1;

        // The reset handler sees the watchdog flag and manual reset event.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        emit('h02, 'h6010); // MOV.B @R1,R0 (WTCSR)
        emit('h04, 'hc810); // TST #0x10,R0
        emit('h06, 'h8b0b); // BF 0x20 once the watchdog has reset the core
        literal('h08, 2, 'h84);
        literal('h0a, 3, 'h88);
        emit('h0c, 'h2231); // WTCNT: keyed write of 0xff
        literal('h0e, 3, 'h8c);
        emit('h10, 'h2131); // WTCSR: start in manual reset mode
        emit('h12, 'h001b); // SLEEP
        literal('h20, 2, 'h90);
        emit('h22, 'h6d22); // EXPEVT
        literal('h24, 3, 'h94);
        emit('h26, 'h2131); // Stop the watchdog and clear WOVF
        emit('h28, 'hee71);
        image['h80 >> 2] = 'hffc0_000c;
        image['h84 >> 2] = 'hffc0_0008;
        image['h88 >> 2] = 'h5aff;
        image['h8c >> 2] = 'ha5e0;
        image['h90 >> 2] = 'hff00_0024;
        image['h94 >> 2] = 'ha500;
        for (int word = 0; word <= 'h94 >> 2; word++) begin
            @(negedge clk);
            load_we = 1;
            load_word_addr = 9'(word);
            load_data = image[word];
        end
        @(negedge clk);
        load_we = 0;
        bram_reset = 0;
        wait (bram_fault != 0 || (bram_retired && bram_retired_pc == 'h28));
        @(negedge clk);
        assert (bram_fault == 0 && bram.system_cpu.cpu.gpr[13] == 'h020 &&
                bram.system_cpu.cpu.gpr[14] == 'h71)
            else $fatal(1, "Watchdog restart fault %d at %h, EXPEVT %h",
                        bram_fault, bram_fault_pc, bram.system_cpu.cpu.gpr[13]);
        bram_reset = 1;

        // Enable NMI entry with BL set, then verify that acceptance clears NMIB.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        literal('h02, 2, 'h84);
        emit('h04, 'h2121); // ICR.NMIB
        emit('h06, 'h0009);
        emit('h08, 'haffe); // BRA 0x08
        emit('h0a, 'h0009);
        image['h80 >> 2] = 'hffd0_0000;
        image['h84 >> 2] = 'h0200;
        literal('h600, 1, 'h640);
        emit('h602, 'h6d12); // INTEVT
        literal('h604, 2, 'h644);
        emit('h606, 'h6e21); // ICR after NMI
        image['h640 >> 2] = 'hff00_0028;
        image['h644 >> 2] = 'hffd0_0000;
        for (int word = 0; word <= 'h644 >> 2; word++) begin
            @(negedge clk);
            load_we = 1;
            load_word_addr = 9'(word);
            load_data = image[word];
        end
        @(negedge clk);
        load_we = 0;
        bram_reset = 0;
        wait (bram_fault != 0 || (bram_retired && bram_retired_pc == 'h06));
        @(negedge clk);
        assert (bram_fault == 0);
        bram_nmi = 1;
        wait (bram_fault != 0 || (bram_retired && bram_retired_pc == 'h606));
        @(negedge clk);
        assert (bram_fault == 0 && bram.system_cpu.cpu.gpr[13] == 'h1c0 &&
                bram.system_cpu.cpu.gpr[14] == 0)
            else $fatal(1, "ICR guest fault %d at %h, INTEVT %h, ICR %h",
                        bram_fault, bram_fault_pc, bram.system_cpu.cpu.gpr[13], bram.system_cpu.cpu.gpr[14]);
        bram_nmi = 0;
        bram_reset = 1;

        // Wake on the RTC periodic interrupt from the board's oscillator tick.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        emit('h02, 'he205);
        emit('h04, 'h2121); // IPRA: RTC priority 5
        literal('h06, 1, 'h84);
        emit('h08, 'he219);
        emit('h0a, 'h2120); // RTC periodic interrupt every 128 oscillator ticks
        literal('h0c, 3, 'h88);
        emit('h0e, 'h430e); // Enable interrupts
        emit('h10, 'h001b);
        emit('h12, 'hee53);
        image['h80 >> 2] = 'hffd0_0004;
        image['h84 >> 2] = 'hffc8_003c;
        image['h88 >> 2] = 'h4000_0000;
        literal('h600, 1, 'h640);
        emit('h602, 'he209);
        emit('h604, 'h2120); // Clear PEF and disable periodic requests
        literal('h606, 3, 'h644);
        emit('h608, 'h6d32); // INTEVT
        emit('h60a, 'h002b);
        emit('h60c, 'h0009);
        image['h640 >> 2] = 'hffc8_003c;
        image['h644 >> 2] = 'hff00_0028;
        for (int word = 0; word <= 'h644 >> 2; word++) begin
            @(negedge clk);
            load_we = 1;
            load_word_addr = 9'(word);
            load_data = image[word];
        end
        @(negedge clk);
        load_we = 0;
        bram_reset = 0;
        wait (bram_fault != 0 || (bram_retired && bram_retired_pc == 'h10));
        @(negedge clk);
        assert (bram_fault == 0);
        bram_rtc_tick = 1;
        wait (bram_fault != 0 || (bram_retired && bram_retired_pc == 'h12));
        @(negedge clk);
        assert (bram_fault == 0 && bram.system_cpu.cpu.gpr[13] == 'h4a0 &&
                bram.system_cpu.cpu.gpr[14] == 'h53)
            else $fatal(1, "RTC guest fault %d at %h, INTEVT %h",
                        bram_fault, bram_fault_pc, bram.system_cpu.cpu.gpr[13]);
        bram_rtc_tick = 0;
        bram_reset = 1;

        // Move two bytes through each serial port using separate TX and RX DMA channels.
        for (int port = 0; port < 2; port++) begin
            logic logical_sci;
            logical_sci = port == 1;
            image = '{default:32'hfffd_fffd};
            literal('h00, 1, 'h80);
            emit('h02, 'he200);
            emit('h04, 'h2120); // SCBRR = 0
            literal('h06, 1, 'h84);
            emit('h08, 'he201);
            emit('h0a, logical_sci ? 16'h0009 : 16'h2121); // SCFCR.LOOP or external test loopback
            literal('h0c, 1, 'h88);
            emit('h0e, 'he230);
            emit('h10, logical_sci ? 16'h2120 : 16'h2121); // SCSCR.TE and RE
            literal('h12, 1, 'h8c);
            literal('h14, 2, 'h90);
            emit('h16, 'h2122); // SAR0
            literal('h18, 2, 'h94);
            emit('h1a, 'h1121); // DAR0
            emit('h1c, 'he202);
            emit('h1e, 'h1122); // DMATCR0
            literal('h20, 3, 'h98);
            emit('h22, 'h1133); // CHCR0
            literal('h24, 1, 'h9c);
            literal('h26, 3, 'ha0);
            emit('h28, 'h2132); // SAR1
            literal('h2a, 3, 'ha4);
            emit('h2c, 'h1131); // DAR1
            emit('h2e, 'h1122); // DMATCR1
            literal('h30, 3, 'ha8);
            emit('h32, 'h1133); // CHCR1
            literal('h34, 1, 'hac);
            emit('h36, 'he201);
            emit('h38, 'h2122); // Start the DMAC.
            literal('h3a, 1, 'hb0);
            emit('h3c, 'h6012); // Wait for CHCR1.TE.
            emit('h3e, 'hc802);
            emit('h40, 'h89fc);
            literal('h42, 1, 'ha4);
            emit('h44, 'h6e12);
            image['h80 >> 2] = logical_sci ? 32'hffe0_0004 : 32'hffe8_0004;
            image['h84 >> 2] = 'hffe8_0018;
            image['h88 >> 2] = logical_sci ? 32'hffe0_0008 : 32'hffe8_0008;
            image['h8c >> 2] = 'hffa0_0000;
            image['h90 >> 2] = 'h0180;
            image['h94 >> 2] = logical_sci ? 32'hffe0_000c : 32'hffe8_000c;
            image['h98 >> 2] = logical_sci ? 32'h1811 : 32'h1a11;
            image['h9c >> 2] = 'hffa0_0010;
            image['ha0 >> 2] = logical_sci ? 32'hffe0_0014 : 32'hffe8_0014;
            image['ha4 >> 2] = 'h0184;
            image['ha8 >> 2] = logical_sci ? 32'h4911 : 32'h4b11;
            image['hac >> 2] = 'hffa0_0040;
            image['hb0 >> 2] = 'hffa0_001c;
            image['h180 >> 2] = 'h4893;
            image['h184 >> 2] = 0;
            for (int word = 0; word <= 'h184 >> 2; word++) begin
                @(negedge clk);
                load_we = 1;
                load_word_addr = 9'(word);
                load_data = image[word];
            end
            @(negedge clk);
            load_we = 0;
            bram_reset = 0;
            wait (bram_fault != 0 || (bram_retired && bram_retired_pc == 'h44));
            @(negedge clk);
            assert (bram_fault == 0 && bram.system_cpu.cpu.gpr[14] == 'h4893)
                else $fatal(1, "Serial DMA port %d fault %d at %h, buffer %h", logical_sci,
                            bram_fault, bram_fault_pc, bram.system_cpu.cpu.gpr[14]);
            bram_reset = 1;

        end

        // PORTEN and GPIOIC route a pin transition to the guest handler.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        literal('h02, 2, 'h84);
        emit('h04, 'h2121); // BCR2.PORTEN
        literal('h06, 1, 'h88);
        emit('h08, 'he201);
        emit('h0a, 'h2121); // PDTRA: prepare pin 0 high
        literal('h0c, 1, 'h8c);
        emit('h0e, 'h2122); // PCTRA: configure pin 0 as an output
        literal('h10, 1, 'h90);
        emit('h12, 'he204);
        emit('h14, 'h2121); // GPIOIC: enable input pin 2
        literal('h16, 1, 'h94);
        literal('h18, 2, 'h98);
        emit('h1a, 'h2121); // IPRC: GPIO priority 5
        literal('h1c, 4, 'h9c);
        emit('h1e, 'h440e); // Enable interrupts
        emit('h20, 'h001b);
        emit('h22, 'hee62);
        image['h80 >> 2] = 'hff80_0004;
        image['h84 >> 2] = 'h3ffd;
        image['h88 >> 2] = 'hff80_0030;
        image['h8c >> 2] = 'hff80_002c;
        image['h90 >> 2] = 'hff80_0048;
        image['h94 >> 2] = 'hffd0_000c;
        image['h98 >> 2] = 'h5000;
        image['h9c >> 2] = 'h4000_0000;
        literal('h600, 3, 'h640);
        emit('h602, 'h6d32); // INTEVT
        literal('h604, 3, 'h644);
        emit('h606, 'h6c31); // PDTRA
        literal('h608, 3, 'h648);
        emit('h60a, 'he200);
        emit('h60c, 'h2321); // Mask GPIO interrupt
        emit('h60e, 'h002b);
        emit('h610, 'h0009);
        image['h640 >> 2] = 'hff00_0028;
        image['h644 >> 2] = 'hff80_0030;
        image['h648 >> 2] = 'hff80_0048;
        for (int word = 0; word <= 'h648 >> 2; word++) begin
            @(negedge clk);
            load_we = 1;
            load_word_addr = 9'(word);
            load_data = image[word];
        end
        @(negedge clk);
        load_we = 0;
        bram_reset = 0;
        wait (bram_fault != 0 || (bram_retired && bram_retired_pc == 'h20));
        @(negedge clk);
        assert (bram_fault == 0 && bram_gpio_out == 20'h1 && bram_gpio_oe == 20'h1 &&
                bram_gpio_pullup == 20'hf_fffe)
            else $fatal(1, "GPIO pins did not follow BCR2 and PCTRA");
        bram_gpio_in[2] = 0;
        wait (bram_fault != 0 || (bram_retired && bram_retired_pc == 'h22));
        @(negedge clk);
        assert (bram_fault == 0 && bram.system_cpu.cpu.gpr[13] == 'h620 &&
                bram.system_cpu.cpu.gpr[12] == 'hffff_fffb && bram.system_cpu.cpu.gpr[14] == 'h62)
            else $fatal(1, "GPIO guest fault %d at %h, INTEVT %h, PDTRA %h", bram_fault,
                        bram_fault_pc, bram.system_cpu.cpu.gpr[13], bram.system_cpu.cpu.gpr[12]);
        bram_reset = 1;
        bram_gpio_in = '1;

        // Type 1 standby waits for the watchdog's 32-tick stabilization.
        // The SCI register port is inaccessible with MSTP0 set.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        literal('h02, 2, 'h84);
        emit('h04, 'h2121); // FRQCR
        literal('h06, 1, 'h88);
        emit('h08, 'he220);
        emit('h0a, 'h2120); // SCSCR1.TE
        literal('h0c, 1, 'h8c);
        emit('h0e, 'he2c1);
        emit('h10, 'h2120); // Enter standby on SLEEP, enable PHZ and MSTP0
        literal('h12, 1, 'h88);
        emit('h14, 'h6b10); // Stopped SCI read
        literal('h16, 1, 'h90);
        literal('h18, 2, 'h94);
        emit('h1a, 'h2121); // WTCNT = 0xff
        emit('h1c, 'h001b);
        literal('h1e, 1, 'h8c);
        emit('h20, 'he200);
        emit('h22, 'h2120); // Restart SCI
        literal('h24, 1, 'h88);
        emit('h26, 'h6c10); // SCSCR1 resets while stopped
        emit('h28, 'hee71);
        image['h80 >> 2] = 'hffc0_0000;
        image['h84 >> 2] = 'h0e0b;
        image['h88 >> 2] = 'hffe0_0008;
        image['h8c >> 2] = 'hffc0_0004;
        image['h90 >> 2] = 'hffc0_0008;
        image['h94 >> 2] = 'h5aff;
        literal('h600, 1, 'h640);
        emit('h602, 'h6d12); // INTEVT
        literal('h604, 1, 'h644);
        emit('h606, 'h6a10); // WTCSR: stabilization must not set WOVF or IOVF
        emit('h608, 'h002b);
        emit('h60a, 'h0009);
        image['h640 >> 2] = 'hff00_0028;
        image['h644 >> 2] = 'hffc0_000c;
        for (int word = 0; word <= 'h644 >> 2; word++) begin
            @(negedge clk);
            load_we = 1;
            load_word_addr = 9'(word);
            load_data = image[word];
        end
        @(negedge clk);
        load_we = 0;
        bram_reset = 0;
        wait (bram_fault != 0 || bram_freq_change);
        assert (bram_fault == 0 && bram_frequency_control == 'he0b)
            else $fatal(1, "FRQCR access did not report the new clock control");
        wait (bram_fault != 0 || bram_standby);
        @(negedge clk);
        assert (bram_fault == 0 && bram_processor_status == 1 && bram_high_z &&
                bram_peripheral_pullup && !bram_deep_sleep);
        bram_nmi = 1;
        repeat (31) @(negedge clk);
        assert (bram_standby) else $fatal(1, "Standby bypassed watchdog stabilization");
        wait (!bram_standby);
        wait (bram_fault != 0 || (bram_retired && bram_retired_pc == 'h28));
        @(negedge clk);
        assert (bram_fault == 0 && bram.system_cpu.cpu.gpr[10] == 0 &&
                bram.system_cpu.cpu.gpr[11] == 0 && bram.system_cpu.cpu.gpr[12] == 0 &&
                bram.system_cpu.cpu.gpr[13] == 'h1c0 && bram.system_cpu.cpu.gpr[14] == 'h71)
            else $fatal(1, "Standby wake or SCI reset failed at %h, INTEVT %h",
                        bram_fault_pc, bram.system_cpu.cpu.gpr[13]);
        bram_reset = 1;
        bram_nmi = 0;

        // Deep sleep exits on NMI without the watchdog stabilization delay.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        emit('h02, 'he280);
        emit('h04, 'h2120); // STBCR2.DSLP
        emit('h06, 'h001b);
        emit('h08, 'hee27);
        image['h80 >> 2] = 'hffc0_0010;
        emit('h600, 'h002b);
        emit('h602, 'h0009);
        for (int word = 0; word <= 'h602 >> 2; word++) begin
            @(negedge clk);
            load_we = 1;
            load_word_addr = 9'(word);
            load_data = image[word];
        end
        @(negedge clk);
        load_we = 0;
        bram_reset = 0;
        wait (bram_fault != 0 || bram_deep_sleep);
        @(negedge clk);
        assert (bram_fault == 0 && !bram_standby && bram_processor_status == 2);
        bram_nmi = 1;
        repeat (8) @(negedge clk);
        assert (!bram_deep_sleep) else $fatal(1, "Deep sleep unexpectedly delayed NMI wake");
        wait (bram_fault != 0 || (bram_retired && bram_retired_pc == 'h08));
        @(negedge clk);
        assert (bram_fault == 0 && bram.system_cpu.cpu.gpr[14] == 'h27);
        bram_reset = 1;
        bram_nmi = 0;

        // Exercise pre/post instruction breaks, a delay-slot break and a
        // data-value watchpoint through the guest-visible P4 registers.
        for (int kind = 0; kind < 5; kind++) begin
            int handler;
            handler = kind == 1 ? 'h140 : 'h100;
            image = '{default:32'hfffd_fffd};
            literal('h00, 1, 'h80);
            literal('h02, 2, 'h84);
            emit('h04, 'h2122); // BARA/BARB
            literal('h06, 1, 'h88);
            emit('h08, 'he204);
            emit('h0a, 'h2120); // BAMR: ignore ASID
            literal('h0c, 1, 'h8c);
            literal('h0e, 2, 'h90);
            emit('h10, 'h2121); // BRCR
            literal('h12, 1, 'h94);
            literal('h14, 2, 'h98);
            emit('h16, 'h2121); // BBRA/BBRB
            literal('h18, 1, 'h9c);
            emit('h1a, 'h410e); // Clear BL and IMASK
            emit('h1c, 'hee00);
            literal('h1e, 1, 'ha0);
            emit('h20, 'he25a);
            literal('h22, 3, 'ha4);
            emit('h24, 'h43fa); // DBR
            emit('h26, 'h0009);
            literal('h28, 3, 'ha8);
            emit('h2a, 'h2322); // BDRB
            literal('h2c, 3, 'hac);
            emit('h2e, 'he400);
            emit('h30, 'h2342); // BDMRB
            for (int at = 'h32; at < 'h40; at += 2)
                emit(at, 'h0009);
            emit('h40, (kind inside {2, 4}) ? 16'ha002 : kind == 3 ? 16'h2122 : 16'h7e01);
            emit('h42, (kind inside {2, 4}) ? 16'h7e01 : 16'h0009);
            emit('h44, 'h0009);
            emit('h46, 'h0009);
            emit('h48, 'h0009);
            image['h80 >> 2] = kind == 3 ? 'hff20_000c : 'hff20_0000;
            image['h84 >> 2] = kind == 3 ? 'h180 : kind == 2 ? 'h42 : 'h40;
            image['h88 >> 2] = kind == 3 ? 'hff20_0010 : 'hff20_0004;
            image['h8c >> 2] = 'hff20_0020;
            image['h90 >> 2] = kind == 1 ? 'h0401 : kind == 4 ? 'h0400 : kind == 3 ? 'h80 : 0;
            image['h94 >> 2] = kind == 3 ? 'hff20_0014 : 'hff20_0008;
            image['h98 >> 2] = kind == 3 ? 'h2b : 'h16;
            image['h9c >> 2] = 'h4000_0000;
            image['ha0 >> 2] = 'h180;
            image['ha4 >> 2] = 'h140;
            image['ha8 >> 2] = 'hff20_0018;
            image['hac >> 2] = 'hff20_001c;
            emit(handler + 0, 'h6be3); // Save R14 as it was on exception entry.
            emit(handler + 2, 'h0c42); // SPC
            literal(handler + 4, 2, handler + 'h40);
            emit(handler + 6, 'h6d22); // EXPEVT
            literal(handler + 8, 2, handler + 'h44);
            emit(handler + 10, 'h6a21); // BRCR
            literal(handler + 12, 2, handler + 'h48);
            emit(handler + 14, 'he100);
            emit(handler + 16, 'h2211); // Disable the breakpoint.
            emit(handler + 18, 'h002b);
            emit(handler + 20, 'h0009);
            image[(handler + 'h40) >> 2] = 'hff00_0024;
            image[(handler + 'h44) >> 2] = 'hff20_0020;
            image[(handler + 'h48) >> 2] = image['h94 >> 2];
            if (kind == 3)
                image['h180 >> 2] = 0;
            for (int word = 0; word <= 'h188 >> 2; word++) begin
                @(negedge clk);
                load_we = 1;
                load_word_addr = 9'(word);
                load_data = image[word];
            end
            @(negedge clk);
            load_we = 0;
            bram_reset = 0;
            wait (bram_fault != 0 || (bram_retired && bram_retired_pc == 'h48));
            @(negedge clk);
`ifdef FES_DC_NO_USER_BREAK
            // The same programmed conditions leave the registers set, run
            // the watched instruction once and never enter the handler.
            assert (bram_fault == 0 && !user_break_handler_ran &&
                    bram.system_cpu.cpu.expevt != 'h1e0 &&
                    bram.system_cpu.cpu.gpr[14] == (kind == 3 ? 0 : 1) &&
                    bram.system_cpu.cpu.ubc.matched == 0 &&
                    bram.system_cpu.cpu.ubc.break_bus[kind == 3 ? 1 : 0] == (kind == 3 ? 'h2b : 'h16))
                else $fatal(1, "User break %d fault %d at %h expevt %h handler %d R14 %h",
                            kind, bram_fault, bram_fault_pc, bram.system_cpu.cpu.expevt,
                            user_break_handler_ran, bram.system_cpu.cpu.gpr[14]);
`else
            assert (bram_fault == 0 && bram.system_cpu.cpu.gpr[13] == 'h1e0 &&
                    bram.system_cpu.cpu.gpr[11] == ((kind inside {1, 4}) ? 1 : 0) &&
                    bram.system_cpu.cpu.gpr[12] == (kind == 4 ? 'h48 : (kind inside {1, 3}) ? 'h42 : 'h40) &&
                    bram.system_cpu.cpu.gpr[14] == (kind == 3 ? 0 : 1) &&
                    bram.system_cpu.cpu.gpr[10][kind == 3 ? 14 : 15])
                else $fatal(1, "User break %d fault %d at %h expevt %h SPC %h R14 on entry %h",
                            kind, bram_fault, bram_fault_pc, bram.system_cpu.cpu.gpr[13],
                            bram.system_cpu.cpu.gpr[12], bram.system_cpu.cpu.gpr[11]);
`endif
            bram_reset = 1;
        end

`ifdef FES_DC_NO_USER_BREAK
        // A guest writes every user break register at its own width and
        // reads it back. With BL clear, BAMRA and BBRA match every fetch and
        // BAMRB and BBRB match every operand access. The program still runs.
        begin
            static logic [31:0] ubc_address [11] = '{'hff20_0000, 'hff20_0004, 'hff20_0008, 'hff20_000c,
                'hff20_0010, 'hff20_0014, 'hff20_0018, 'hff20_001c, 'hff20_0020, 'hff00_0014, 'hff00_0018};
            static logic [1:0] ubc_size [11] = '{2, 0, 1, 2, 0, 1, 2, 2, 1, 0, 0};
            static logic [31:0] ubc_value [11] = '{'h1234_5678, 'hf7, 'hff94, 'h0000_0060, 'hf7, 'hffac,
                'h1122_3344, 'hffff_00ff, 'hffff, 'h17, 'h91};
            static logic [31:0] ubc_expected [11] = '{'h1234_5678, 'h7, 'h14, 'h0000_0060, 'h7, 'h2c,
                'h1122_3344, 'hffff_00ff, 'hffff_c4c9, 'h17, 'hffff_ff91};
            image = '{default:32'hfffd_fffd};
            literal('h00, 1, 'h1f8);
            emit('h02, 'h410e); // Clear BL and IMASK
            for (int register = 0; register < 11; register++) begin
                literal(8 * register + 4, 1, 'h100 + 8 * register);
                literal(8 * register + 6, 2, 'h104 + 8 * register);
                emit(8 * register + 8, 16'h2120 | 16'(ubc_size[register])); // Store R2 at the register.
                emit(8 * register + 10, 16'h6010 | 16'((register + 3) << 8) | 16'(ubc_size[register]));
                image[('h100 + 8 * register) >> 2] = ubc_address[register];
                image[('h104 + 8 * register) >> 2] = ubc_value[register];
            end
            literal('h5c, 1, 'h1fc);
            emit('h5e, 'h2122); // A watched operand write
            emit('h60, 'h6e12); // and read.
            for (int at = 'h62; at < 'h70; at += 2)
                emit(at, 'h0009);
            image['h1f0 >> 2] = 0;
            image['h1f8 >> 2] = 'h4000_0000;
            image['h1fc >> 2] = 'h1f0;
            for (int word = 0; word <= 'h1fc >> 2; word++) begin
                @(negedge clk);
                load_we = 1;
                load_word_addr = 9'(word);
                load_data = image[word];
            end
            @(negedge clk);
            load_we = 0;
            bram_reset = 0;
            wait (bram_fault != 0 || (bram_retired && bram_retired_pc == 'h68));
            @(negedge clk);
            assert (bram_fault == 0 && !user_break_handler_ran && bram.system_cpu.cpu.expevt != 'h1e0 &&
                    bram.system_cpu.cpu.gpr[14] == 'h91)
                else $fatal(1, "User break register access fault %d at %h expevt %h R14 %h",
                            bram_fault, bram_fault_pc, bram.system_cpu.cpu.expevt, bram.system_cpu.cpu.gpr[14]);
            for (int register = 0; register < 11; register++)
                assert (bram.system_cpu.cpu.gpr[register + 3] == ubc_expected[register])
                    else $fatal(1, "User break register %h read %h, expected %h", ubc_address[register],
                                bram.system_cpu.cpu.gpr[register + 3], ubc_expected[register]);
            bram_reset = 1;
        end
`endif

        // Re-enter the reset vector with a BRAM marker left by the first
        // pass. TCOR0 distinguishes a CPU-only reset from a manual SoC reset.
        for (int kind = 0; kind < 3; kind++) begin
            image = '{default:32'hfffd_fffd};
            literal('h00, 1, 'h80);       // Marker address
            emit('h02, 'h6012);           // MOV.L @R1,R0
            emit('h04, 'h8800);           // CMP/EQ #0,R0
            emit('h06, 'h8b2b);           // BF 0x60 on second boot
            emit('h08, 'he001);           // MOV #1,R0
            emit('h0a, 'h2102);           // MOV.L R0,@R1
            literal('h0c, 2, 'h84);       // TCOR0
            emit('h0e, 'h2202);           // MOV.L R0,@R2
            if (kind != 0) begin
                literal('h10, 3, 'h88);   // PTEH
                literal('h12, 0, 'h8c);   // VPN 0, ASID 0x2a
                emit('h14, 'h2302);       // MOV.L R0,@R3
                literal('h16, 0, 'h90);   // Identity mapping, 1 KiB
                emit('h18, 'h1301);       // MOV.L R0,@(4,R3)
                emit('h1a, 'h0038);       // LDTLB, UTLB entry 0
                literal('h1c, 0, 'h94);   // VPN 0x4000, ASID 0x2a
                emit('h1e, 'h2302);
                literal('h20, 0, 'h98);   // URC 1
                emit('h22, 'h1304);       // MOV.L R0,@(16,R3)
                emit('h24, 'h0038);       // LDTLB, UTLB entry 1
                literal('h26, 0, 'h9c);   // URC 2
                emit('h28, 'h1304);
                emit('h2a, 'h0038);       // LDTLB, UTLB entry 2
                literal('h2c, 4, 'ha0);   // Conflicting virtual address
                emit('h2e, 'he001);
                emit('h30, 'h1304);       // Enable address translation
                emit('h32, kind == 1 ? 16'ha04d : 16'h442b); // BRA 0xd0 or JMP @R4
                emit('h34, 'h0009);       // Branch delay slot
            end
            literal('h60, 3, 'h88);
            emit('h62, 'h5d39);           // EXPEVT -> R13
            emit('h64, 'h5c33);           // TEA -> R12
            emit('h66, 'h6b32);           // PTEH -> R11
            emit('h68, 'h5a34);           // MMUCR -> R10
            literal('h6a, 2, 'h84);
            emit('h6c, 'h6922);           // TCOR0 -> R9
            emit('h6e, 'h0009);
            emit('h70, 'h0802);           // STC SR,R8
            image['h80 >> 2] = 'hc0;
            image['h84 >> 2] = 'hffd8_0008;
            image['h88 >> 2] = 'hff00_0000;
            image['h8c >> 2] = 'h2a;
            image['h90 >> 2] = 'h164;
            image['h94 >> 2] = 'h402a;
            image['h98 >> 2] = 'h400;
            image['h9c >> 2] = 'h800;
            image['ha0 >> 2] = 'h4004;
            image['hc0 >> 2] = 0;
            if (kind == 1) begin
                // Start a 32-byte automatic DMA unit just before the fault.
                literal('hd0, 6, 'h100); // SAR0
                literal('hd2, 7, 'h104); // Source
                emit('hd4, 'h2672);
                literal('hd6, 7, 'h108); // Destination
                emit('hd8, 'h1671);
                emit('hda, 'he701);     // Count
                emit('hdc, 'h1672);
                literal('hde, 7, 'h10c); // CHCR: automatic, 32 bytes, enabled
                emit('he0, 'h1673);
                literal('he2, 6, 'h110); // DMAOR
                emit('he4, 'h2602);     // DMAOR.DME = 1
                emit('he6, 'h6542);     // MOV.L @R4,R5 triggers the multiple hit
                literal('h72, 1, 'h114); // Check the last word after restart
                emit('h74, 'h6712);
                image['h100 >> 2] = 'hffa0_0000;
                image['h104 >> 2] = 'h180;
                image['h108 >> 2] = 'h1a0;
                image['h10c >> 2] = 'h441;
                image['h110 >> 2] = 'hffa0_0040;
                image['h114 >> 2] = 'h1bc;
                image['h19c >> 2] = 'h1357_9bdf;
            end
            for (int word = 0; word <= 'h1bc >> 2; word++) begin
                @(negedge clk);
                load_we = 1;
                load_word_addr = 9'(word);
                load_data = image[word];
            end
            @(negedge clk);
            load_we = 0;
            bram_reset = 0;
            wait (bram_fault != 0 || (bram_retired && bram_retired_pc == 'h70));
            @(negedge clk);
            assert (bram_fault == 0 && bram.system_cpu.cpu.gpr[13] == (kind == 0 ? 'h020 : 'h140) &&
                    bram.system_cpu.cpu.gpr[12] == (kind == 0 ? 0 : 'h4004) &&
                    bram.system_cpu.cpu.gpr[11] == (kind == 0 ? 0 : 'h402a) &&
                    bram.system_cpu.cpu.gpr[10] == 0 &&
                    bram.system_cpu.cpu.gpr[9] == (kind == 0 ? 1 : '1) &&
                    (bram.system_cpu.cpu.gpr[8] & ~32'b1) == 'h7000_00f0)
                else $fatal(1, "Reset kind %d: EXPEVT %h TEA %h PTEH %h MMUCR %h TCOR0 %h SR %h",
                            kind, bram.system_cpu.cpu.gpr[13], bram.system_cpu.cpu.gpr[12],
                            bram.system_cpu.cpu.gpr[11], bram.system_cpu.cpu.gpr[10],
                            bram.system_cpu.cpu.gpr[9], bram.system_cpu.cpu.gpr[8]);
            if (kind == 1) begin
                wait (bram_retired && bram_retired_pc == 'h74);
                @(negedge clk);
                assert (restart_waited_for_dma &&
                        bram.system_cpu.cpu.gpr[7] == 'h1357_9bdf)
                    else $fatal(1, "DMA did not drain before the multiple-hit reset");
            end
            bram_reset = 1;
        end

        // Program both the SH7091 and Holly sides of a Dreamcast texture transfer.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80); // DMAC base
        literal('h02, 0, 'h84); // DMAOR value
        literal('h04, 2, 'h90); // DMAOR address
        emit('h06, 'h2202);
        literal('h08, 0, 'h88); // SAR2
        emit('h0a, 'h1108);
        emit('h0c, 'he002);     // DMATCR2 = two 32-byte blocks
        emit('h0e, 'h110a);
        literal('h10, 0, 'h8c); // CHCR2
        emit('h12, 'h110b);
        literal('h14, 2, 'h94); // Holly SB_C2DSTAT
        literal('h16, 0, 'h98); // Texture destination
        emit('h18, 'h2202);
        emit('h1a, 'he040);     // SB_C2DLEN = 64 bytes
        emit('h1c, 'h1201);
        literal('h1e, 3, 'h9c); // SB_LMMODE0
        literal('h20, 4, 'ha0); // SB_IML6NRM
        literal('h22, 0, 'ha4); // Install the completion interrupt mask
        emit('h24, 'h2402);
        emit('h26, 'he001);
        emit('h28, 'h2302);     // LMMODE0 = 32-bit path
        literal('h2a, 5, 'hac); // SB_DBREQM
        emit('h2c, 'h2502);     // Mask Holly requests before starting the transfer.
        emit('h2e, 'h1202);     // SB_C2DST = start
        emit('h30, 'he000);
        emit('h32, 'h0009);
        emit('h34, 'h2502);     // Unmask the pending request.
        emit('h36, 'h5822);     // Poll busy
        emit('h38, 'h2888);     // TST R8,R8
        emit('h3a, 'h8bfc);     // BF 0x36
        emit('h3c, 'h5920);     // Destination after completion
        emit('h3e, 'h5a21);     // Residue after completion
        literal('h40, 4, 'ha8); // SB_ISTNRM
        emit('h42, 'h6b42);
        emit('h44, 'h24b2);     // Acknowledge completion
        emit('h46, 'h6c42);
        emit('h48, 'haffe);
        emit('h4a, 'h0009);
        image['h80 >> 2] = 'hffa0_0000;
        image['h84 >> 2] = 'h8201;
        image['h88 >> 2] = 'h100;
        image['h8c >> 2] = 'h12c1;
        image['h90 >> 2] = 'hffa0_0040;
        image['h94 >> 2] = 'ha05f_6800;
        image['h98 >> 2] = 'h1140_0000;
        image['h9c >> 2] = 'ha05f_6884;
        image['ha0 >> 2] = 'ha05f_6930;
        image['ha4 >> 2] = 'h8_0000;
        image['ha8 >> 2] = 'ha05f_6900;
        image['hac >> 2] = 'ha05f_6840;
        for (int i = 0; i < 16; i++)
            image[('h100 >> 2) + i] = 32'hcafe_0000 + 32'(i);
        for (int word = 0; word < 'h140 >> 2; word++) begin
            @(negedge clk);
            load_we = 1;
            load_word_addr = 9'(word);
            load_data = image[word];
        end
        @(negedge clk);
        load_we = 0;
        bram_reset = 0;
        wait (bram_retired && bram_retired_pc == 'h32);
        @(negedge clk);
        assert (bram.dbreq_mask && bram.c2_busy && !pvr_valid && bram.system_cpu.dmac.count[2] == 2);
        for (int i = 0; i < 16; i++) begin
            wait (pvr_valid);
            repeat (2) begin
                @(negedge clk);
                assert (pvr_valid && pvr_lmmode && pvr_address == 29'h1140_0000 + (29'(i) << 2) &&
                        pvr_data == 32'hcafe_0000 + 32'(i) && pvr_last == (i % 8 == 7))
                    else $fatal(1, "Dreamcast DMA beat %0d at the PVR port: %h %h", i, pvr_address, pvr_data);
            end
            pvr_ready = 1;
            @(negedge clk);
            pvr_ready = 0;
        end
        repeat (2) @(negedge clk);
        assert (bram.holly_irq_level == 6 && bram.holly_irq_event == 'h320);
        wait (bram_retired && bram_retired_pc == 'h46);
        @(negedge clk);
        assert (bram.system_cpu.dmac.count[2] == 0 && bram.system_cpu.dmac.chcr[2][1] &&
                bram.system_cpu.dmac.sar[2] == 'h140 && bram_fault == 0 &&
                bram.system_cpu.cpu.gpr[9] == 'h1140_0040 && bram.system_cpu.cpu.gpr[10] == 0 &&
                bram.system_cpu.cpu.gpr[11] == 'h8_0000 && bram.system_cpu.cpu.gpr[12] == 0 &&
                bram.holly_irq_level == 0);
        bram_reset = 1;

        // Sort DMA reads its link table and polygons through SH7091 channel 0.
        // Exercise a control unit before the global parameters, a next link,
        // and both table sentinels. Check both link widths and a malformed header.
        for (int kind = 0; kind < 3; kind++) begin
            bit expect_error;
            expect_error = kind == 1;
            image = '{default:32'hfffd_fffd};
            literal('h00, 1, 'h80); // DMAOR
            literal('h02, 0, 'h84);
            emit('h04, 'h2102);
            literal('h06, 2, 'h88); // SB_SDSTAW
            literal('h08, 0, 'h8c); // Table address
            emit('h0a, 'h2202);
            literal('h0c, 0, 'h90); // Link base
            emit('h0e, 'h1201);
            emit('h10, kind == 0 ? 16'he001 : 16'he000);
            emit('h12, 'h1202);     // Link width
            emit('h14, 'h1203);     // Link shift
            literal('h16, 3, 'h94); // Interrupt mask
            literal('h18, 0, 'h98);
            emit('h1a, 'h2302);
            emit('h1c, 'he001);
            emit('h1e, 'h1204);     // SB_SDST
            emit('h20, 'h5824);     // Poll SB_SDST
            emit('h22, 'h2888);
            emit('h24, 'h8bfc);
            emit('h26, 'h5920);     // SB_SDSTAW
            literal('h28, 3, 'h9c); // SB_SDDIV
            emit('h2a, 'h6a32);
            literal('h2c, 4, 'ha0); // Interrupt status
            emit('h2e, 'h6b42);
            emit('h30, 'h24b2);
            emit('h32, 'h6c42);
            emit('h34, 'haffe);
            emit('h36, 'h0009);
            image['h80 >> 2] = 'hffa0_0040;
            image['h84 >> 2] = 'h8201;
            image['h88 >> 2] = 'ha05f_6810;
            image['h8c >> 2] = 'h180;
            image['h90 >> 2] = 'h200;
            image['h94 >> 2] = expect_error ? 'ha05f_6928 : 'ha05f_6920;
            image['h98 >> 2] = expect_error ? 'h1000_0000 : 'h10_0000;
            image['h9c >> 2] = 'ha05f_6860;
            image['ha0 >> 2] = expect_error ? 'ha05f_6908 : 'ha05f_6900;
            image['h180 >> 2] = expect_error ? 0 : 1;
            image['h184 >> 2] = kind == 2 ? 2 : 0;
            image['h188 >> 2] = 2;
            for (int i = 0; i < 40; i++)
                image[('h200 >> 2) + i] = 32'h1357_0000 + 32'(i);
            image['h200 >> 2] = expect_error ? 'he000_0000 : 'h2000_0000; // Clip or invalid vertex.
            image['h220 >> 2] = 'h8200_0000; // Translucent polygon global parameters.
            image['h238 >> 2] = 5;
            image['h23c >> 2] = kind == 0 ? 8 : 'h100; // Link to 0x300.
            for (int i = 0; i < 32; i++)
                image[('h300 >> 2) + i] = 32'h2468_0000 + 32'(i);
            image['h300 >> 2] = 'ha200_0000;
            image['h318 >> 2] = 4;
            image['h31c >> 2] = 1;         // Fetch the next table entry.
            for (int word = 0; word < 'h380 >> 2; word++) begin
                @(negedge clk);
                load_we = 1;
                load_word_addr = 9'(word);
                load_data = image[word];
            end
            @(negedge clk);
            load_we = 0;
            bram_reset = 0;
            if (!expect_error)
                for (int i = 0; i < 72; i++) begin
                    wait (pvr_valid);
                    repeat (2) begin
                        @(negedge clk);
                        assert (pvr_valid && !pvr_lmmode && pvr_address == 29'h1000_0000 &&
                                pvr_data == image[i < 40 ? ('h200 >> 2) + i : ('h300 >> 2) + i - 40] &&
                                pvr_last == (i % 8 == 7))
                            else $fatal(1, "Sort-DMA beat %0d at PVR port: %h", i, pvr_data);
                    end
                    pvr_ready = 1;
                    @(negedge clk);
                    pvr_ready = 0;
                end
            wait (bram_retired && bram_retired_pc == 'h2e);
            @(negedge clk);
            assert (!pvr_valid && bram.holly_irq_level == 4 && bram.holly_irq_event == 'h360);
            wait (bram_retired && bram_retired_pc == 'h32);
            @(negedge clk);
            assert (bram_fault == 0 && bram.holly_irq_level == 0 &&
                    bram.system_cpu.cpu.gpr[9] == (expect_error ? 'h180 : 'h1a0) &&
                    bram.system_cpu.cpu.gpr[10] == (expect_error ? 1 : 3) &&
                    bram.system_cpu.cpu.gpr[11] == (expect_error ? 'h1000_0000 : 'h10_0000) &&
                    bram.system_cpu.cpu.gpr[12] == 0)
                else $fatal(1, "Sort-DMA status %d base %h index %h irq %h", kind,
                            bram.system_cpu.cpu.gpr[9], bram.system_cpu.cpu.gpr[10],
                            bram.system_cpu.cpu.gpr[11]);
            bram_reset = 1;
        end

        // An external Holly device wakes the SH-4, which reads INTEVT and returns.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);    // Holly level-4 external mask
        emit('h02, 'he002);
        emit('h04, 'h2102);
        literal('h06, 0, 'h84);    // Supervisor, IMASK below Holly level 4
        emit('h08, 'h400e);        // LDC R0,SR
        emit('h0a, 'h001b);        // SLEEP
        emit('h0c, 'hea59);        // Resumed instruction
        emit('h0e, 'haffe);
        emit('h10, 'h0009);
        image['h80 >> 2] = 'ha25f_6924; // Area-0 mirror of the Holly mask.
        image['h84 >> 2] = 'h4000_0030;
        literal('h600, 1, 'h610);  // INTEVT
        emit('h602, 'h6c12);
        emit('h604, 'h002b);       // RTE
        emit('h606, 'h0009);
        image['h610 >> 2] = 'hff00_0028;
        for (int word = 0; word <= 'h610 >> 2; word++) begin
            @(negedge clk);
            load_we = 1;
            load_word_addr = 9'(word);
            load_data = image[word];
        end
        @(negedge clk);
        load_we = 0;
        bram_reset = 0;
        holly_irq_guest = 1;
        wait (bram.system_cpu.sleeping);
        @(negedge clk);
        holly_external_level = 2;
        wait (bram_irq_ack);
        @(negedge clk);
        holly_external_level = 0;
        wait (bram_retired && bram_retired_pc == 'h0c);
        @(negedge clk);
        assert (bram_fault == 0 && bram.system_cpu.cpu.gpr[10] == 'h59 &&
                bram.system_cpu.cpu.gpr[12] == 'h360 && bram.system_cpu.cpu.sr[7:4] == 3);
        bram_reset = 1;
        holly_irq_guest = 0;

        // Maple is a Holly client of DMA channel 0 in both directions.
        // Check software launch, VBlank launch, no reply, and RAM protection.
        for (int kind = 0; kind < 3; kind++) begin
            image = '{default:32'hfffd_fffd};
            literal('h00, 1, 'h80); // DMAOR
            literal('h02, 0, 'h84);
            emit('h04, 'h2102);
            literal('h06, 8, 'h88); // Maple register base
            literal('h08, 0, 'h8c); // Table physical address
            emit('h0a, 'h1801);     // SB_MDSTAR
            literal('h0c, 1, 'h90); // Protection register
            literal('h0e, 0, 'h94); // Key and address range
            emit('h10, 'h2102);
            literal('h12, 1, 'h98); // System control
            literal('h14, 0, 'h9c); // 64 peripheral clocks to receive each word
            emit('h16, 'h2102);
            literal('h18, 1, 'ha0); // SB_MMSEL
            emit('h1a, kind == 1 ? 16'he000 : 16'he001);
            emit('h1c, 'h2102);
            emit('h1e, kind == 1 ? 16'he001 : 16'he000);
            emit('h20, 'h1804);     // SB_MDTSEL
            emit('h22, 'he001);
            emit('h24, 'h1805);     // SB_MDEN
            emit('h26, 'h1806);     // SB_MDST must be ignored in hardware mode
            emit('h28, 'h5986);     // Poll SB_MDST
            emit('h2a, 'h2998);
            emit('h2c, 'h8bfc);     // BF 0x28
            literal('h2e, 1, 'ha4); // Response buffer
            emit('h30, 'h6a12);
            emit('h32, 'h5b11);
            literal('h34, 4, 'ha8); // Holly IRQ status
            emit('h36, 'h6c42);
            emit('h38, 'h24c2);     // Acknowledge
            emit('h3a, 'h6d42);
            emit('h3c, 'haffe);
            emit('h3e, 'h0009);
            image['h80 >> 2] = 'hffa0_0040;
            image['h84 >> 2] = 'h8201;
            image['h88 >> 2] = 'ha05f_6c00;
            image['h8c >> 2] = 'h0c00_0100;
            image['h90 >> 2] = 'ha05f_6c8c;
            image['h94 >> 2] = kind == 2 ? 'h6155_4141 : 'h6155_4040;
            image['h98 >> 2] = 'ha05f_6c80;
            image['h9c >> 2] = 'h0040_1000; // Test manual rearm for the VBlank launch.
            image['ha0 >> 2] = 'ha05f_6ce8;
            image['ha4 >> 2] = 'hac00_0180;
            image['ha8 >> 2] = kind == 2 ? 'ha05f_6908 : 'ha05f_6900;
            image['h100 >> 2] = 'h0001_0001; // Two words, port 1.
            image['h104 >> 2] = 'h0c00_0180;
            image['h108 >> 2] = 'h0121_2009;
            image['h10c >> 2] = 'h1122_3344;
            image['h110 >> 2] = 'h8002_0700; // Last descriptor: NOP.
            image['h180 >> 2] = 'h0020_8000;
            image['h184 >> 2] = 'h0020_8001;
            for (int word = 0; word <= 'h184 >> 2; word++) begin
                @(negedge clk);
                load_we = 1;
                load_word_addr = 9'(word);
                load_data = image[word];
            end
            @(negedge clk);
            load_we = 0;
            bram_reset = 0;
            if (kind == 1) begin
                wait (bram_retired && bram_retired_pc == 'h26);
                @(negedge clk);
                holly_normal_event[3] = 1; // IN cannot start Maple.
                @(negedge clk);
                assert (!bram.maple.trigger_pending && !bram.maple_ddt_valid);
                holly_normal_event = 22'h10; // OUT
                @(negedge clk);
                assert (bram.maple.trigger_pending);
                holly_normal_event = 0;
            end
            if (kind < 2) begin
                for (int word = 0; word < 2; word++) begin
                    wait (maple_tx_valid);
                    repeat (3) begin
                        @(negedge clk);
                        assert (maple_tx_valid && maple_port == 1 && maple_tx_operation == 0 &&
                                maple_tx_last == (word == 1) &&
                                maple_tx_data == (word == 0 ? (kind == 0 ? 'h0121_2009 : 'h0920_2101) :
                                                            (kind == 0 ? 'h1122_3344 : 'h4433_2211)))
                            else $fatal(1, "Maple guest %d frame word %0d gave %h", kind, word, maple_tx_data);
                    end
                    maple_tx_ready = 1;
                    @(negedge clk);
                    maple_tx_ready = 0;
                end
                if (kind == 0)
                    for (int word = 0; word < 2; word++) begin
                        wait (maple_rx_ready);
                        @(negedge clk);
                        maple_rx_last = word == 1;
                        maple_rx_data = 32'h8765_4321 + 32'(word);
                        maple_rx_valid = 1;
                        @(negedge clk);
                        maple_rx_valid = 0;
                    end
                else
                    wait (maple_cancel);
            end
            wait (bram_retired && bram_retired_pc == 'h3a);
            @(negedge clk);
            assert (bram_fault == 0 && !maple_tx_valid &&
                    bram.system_cpu.cpu.gpr[10] == (kind == 0 ? 'h8765_4321 : kind == 1 ? '1 : 'h0020_8000) &&
                    bram.system_cpu.cpu.gpr[11] == (kind == 0 ? 'h8765_4322 : 'h0020_8001) &&
                    bram.system_cpu.cpu.gpr[12] == (kind == 0 ? 'h1000 : kind == 1 ? 'h1018 : 'h100) &&
                    bram.system_cpu.cpu.gpr[13] == 0)
                else $fatal(1, "Maple guest %d response %h %h interrupt %h", kind,
                            bram.system_cpu.cpu.gpr[10], bram.system_cpu.cpu.gpr[11], bram.system_cpu.cpu.gpr[12]);
            bram_reset = 1;
        end

        // KallistiOS reactivates G1 by reading the selected ROM extent.
        image = '{default:32'h0009_0009};
        literal('h00, 1, 'h80);  // G1RESET
        literal('h02, 2, 'h84);  // G1ROMSTATUS
        literal('h04, 3, 'h88);  // uncached ROM
        literal('h06, 4, 'h8c);  // word count
        emit('h08, 'h6922);      // initial status into R9
        literal('h0a, 0, 'h90);
        emit('h0c, 'h2102);      // request 1 KiB sequence
        emit('h0e, 'h6a22);      // busy status into R10
        emit('h10, 'h6536);      // MOV.L @R3+,R5
        emit('h12, 'h4410);      // DT R4
        emit('h14, 'h8bfc);      // BF 0x10
        emit('h16, 'h6b22);      // completed status into R11
        emit('h18, 'he000);
        emit('h1a, 'h2102);      // invalid extent
        emit('h1c, 'h6c22);
        emit('h1e, 'haffe);
        emit('h20, 'h0009);
        image['h80 >> 2] = 'ha05f_74e4;
        image['h84 >> 2] = 'ha05f_74ec;
        image['h88 >> 2] = 'ha000_0000;
        image['h8c >> 2] = 256;
        image['h90 >> 2] = 'h3ff;
        for (int word = 0; word <= 'h90 >> 2; word++) begin
            @(negedge clk);
            load_we = 1;
            load_word_addr = 9'(word);
            load_data = image[word];
        end
        @(negedge clk);
        load_we = 0;
        bram_reset = 0;
        wait (bram_retired && bram_retired_pc == 'h20);
        @(negedge clk);
        assert (bram.system_cpu.cpu.gpr[9] == 2 && bram.system_cpu.cpu.gpr[10] == 0 &&
                bram.system_cpu.cpu.gpr[11] == 3 && bram.system_cpu.cpu.gpr[12] == 2)
            else $fatal(1, "G1 reactivation status %x %x %x %x", bram.system_cpu.cpu.gpr[9],
                        bram.system_cpu.cpu.gpr[10], bram.system_cpu.cpu.gpr[11], bram.system_cpu.cpu.gpr[12]);
        bram_reset = 1;

        // GD-ROM DMA transfers complete 32-byte units in each direction.
        // An empty drive can leave DMA armed until the BIOS clears GDEN.
        // Check counters, protection errors, interrupt status and the Area-0 alias.
        for (int kind = 0; kind < 5; kind++) begin
            gd_dmarq = 0;
            image = '{default:32'hfffd_fffd};
            literal('h00, 1, 'h80); // DMAOR
            literal('h02, 0, 'h84);
            emit('h04, 'h2102);
            literal('h06, 1, 'h88); // Protection
            literal('h08, 0, 'h8c);
            emit('h0a, 'h2102);
            literal('h0c, 8, 'h90); // G1 DMA register base
            literal('h0e, 0, 'h94);
            emit('h10, 'h1801);    // SB_GDSTAR
            emit('h12, kind == 1 ? 16'he020 : 16'he040);
            emit('h14, 'h1802);    // SB_GDLEN
            emit('h16, kind == 1 ? 16'he000 : 16'he001);
            emit('h18, 'h1803);    // SB_GDDIR
            emit('h1a, 'he001);
            emit('h1c, 'h1805);    // SB_GDEN
            emit('h1e, 'h1806);    // SB_GDST
            emit('h20, 'h5986);
            emit('h22, 'h2998);
            emit('h24, 'h8bfc);    // BF 0x20
            if (kind == 4) begin
                emit('h20, 'h5986); // Read GDST while armed without DMARQ.
                emit('h22, 'he000);
                emit('h24, 'h1805); // Cancel via GDEN.
            end
            literal('h26, 1, 'h98); // DMA count registers
            emit('h28, 'h6a12);    // SB_GDSTARD
            emit('h2a, 'h5b11);    // SB_GDLEND
            literal('h2c, 4, 'h9c);
            emit('h2e, 'h6c42);    // Interrupt status
            emit('h30, 'h24c2);    // Acknowledge
            emit('h32, 'h6d42);
            literal('h34, 1, 'ha0);
            emit('h36, 'h6e12);    // First word in diagnostic RAM
            emit('h38, 'haffe);
            emit('h3a, 'h0009);
            image['h80 >> 2] = 'hffa0_0040;
            image['h84 >> 2] = 'h8201;
            image['h88 >> 2] = 'ha05f_74b8;
            image['h8c >> 2] = kind == 2 ? 'h8843_4141 : 'h8843_4040;
            image['h90 >> 2] = kind == 1 ? 'ha25f_7400 : 'ha05f_7400;
            image['h94 >> 2] = kind == 3 ? 'h0c0f_ffe0 : 'h0c00_0100;
            image['h98 >> 2] = 'ha05f_74f4;
            image['h9c >> 2] = kind inside {2, 3} ? 'ha05f_6908 : 'ha05f_6900;
            image['ha0 >> 2] = 'hac00_0100;
            for (int word = 0; word < 16; word++)
                image[('h100 >> 2) + word] = 32'h1234_0000 + 32'(word);
            for (int word = 0; word < 'h140 >> 2; word++) begin
                @(negedge clk);
                load_we = 1;
                load_word_addr = 9'(word);
                load_data = image[word];
            end
            @(negedge clk);
            load_we = 0;
            bram_reset = 0;
            if (kind inside {0, 1, 3}) begin
                wait (gd_dma_active);
                repeat (4) @(negedge clk);
                assert (!bram.g1_ddt_valid && !gd_rx_ready && !gd_tx_valid)
                    else $fatal(1, "GD-ROM DMA claimed a unit before DMARQ");
                gd_dmarq = 1;
            end
            if (kind == 0 || kind == 3) begin
                for (int word = 0; word < (kind == 0 ? 16 : 8); word++) begin
                    wait (gd_rx_ready);
                    repeat (2) @(negedge clk);
                    assert (gd_dma_active && gd_dma_read && gd_rx_ready && !gd_tx_valid)
                        else $fatal(1, "GD-ROM DMA receive handshake on word %0d", word);
                    gd_rx_data = 32'h7654_0000 + 32'(word);
                    gd_rx_valid = 1;
                    @(negedge clk);
                    gd_rx_valid = 0;
                end
            end else if (kind == 1) begin
                for (int word = 0; word < 8; word++) begin
                    wait (gd_tx_valid);
                    repeat (2) @(negedge clk);
                    assert (gd_dma_active && !gd_dma_read && gd_tx_valid && !gd_rx_ready &&
                            gd_tx_data == 32'h1234_0000 + 32'(word))
                        else $fatal(1, "GD-ROM DMA transmit word %0d was %h", word, gd_tx_data);
                    gd_tx_ready = 1;
                    @(negedge clk);
                    gd_tx_ready = 0;
                end
            end
            wait (bram_retired && bram_retired_pc == 'h38);
            assert (!gd_dma_active && !gd_rx_ready && !gd_tx_valid &&
                    bram.system_cpu.cpu.gpr[10] == (kind == 0 ? 'h0c00_0140 : kind == 1 ? 'h0c00_0120 :
                                                    kind inside {2, 4} ? 'h0c00_0100 : 'h0c10_0000) &&
                    bram.system_cpu.cpu.gpr[11] == (kind == 0 ? 64 : kind inside {2, 4} ? 0 : 32) &&
                    bram.system_cpu.cpu.gpr[12] == (kind == 2 ? 'h1000 : kind == 3 ? 'h2000 : kind == 4 ? 0 : 'h4000) &&
                    bram.system_cpu.cpu.gpr[13] == 0 &&
                    (kind != 4 || bram.system_cpu.cpu.gpr[9] == 1) &&
                    bram.system_cpu.cpu.gpr[14] == (kind == 0 ? 'h7654_0000 : 'h1234_0000))
                else $fatal(1, "GD-ROM DMA guest %d counter %h %h interrupt %h ack %h memory %h", kind,
                            bram.system_cpu.cpu.gpr[10], bram.system_cpu.cpu.gpr[11], bram.system_cpu.cpu.gpr[12],
                            bram.system_cpu.cpu.gpr[13], bram.system_cpu.cpu.gpr[14]);
            bram_reset = 1;
        end

        // G2 covers all four channel register banks, trigger modes, both
        // transfer directions, suspend and errors from either bus.
        for (int kind = 0; kind < 6; kind++) begin
            int channel_number, byte_count, endpoint_words;
            logic [31:0] target_start, root_start, expected_interrupt;
            channel_number = kind < 4 ? kind : 0;
            target_start = 32'h0081_0000 + (32'(channel_number) << 16);
            root_start = kind == 5 ? 'h0c0f_ffe0 : 'h0c00_0100;
            byte_count = kind == 0 || kind == 5 ? 64 : 32;
            endpoint_words = kind == 0 ? 16 : kind == 1 || kind == 2 || kind == 5 ? 8 : 0;
            expected_interrupt = kind == 3 ? 'h800000 : kind == 4 ? 'h8000 :
                                 kind == 5 ? 'h10000 : (32'h8000 << channel_number) | (kind == 2 ? 32'h8 : 32'h0);
            image = '{default:32'hfffd_fffd};
            literal('h00, 1, 'h90); // DMAOR
            literal('h02, 0, 'h94);
            emit('h04, 'h2102);
            literal('h06, 1, 'h98); // G2 protection
            literal('h08, 0, 'h9c);
            emit('h0a, 'h2102);
            literal('h0c, 8, 'ha0); // Channel register base
            literal('h0e, 0, 'ha4);
            emit('h10, 'h1800);     // STAG
            literal('h12, 0, 'ha8);
            emit('h14, 'h1801);     // STAR
            literal('h16, 0, 'hac);
            emit('h18, 'h1802);     // LEN
            emit('h1a, 16'he000 | 16'(kind == 1 || kind == 2 || kind == 5));
            emit('h1c, 'h1803);     // DIR
            emit('h1e, 16'he000 | (kind == 0 ? 16'd4 : kind == 1 ? 16'd1 : kind == 2 ? 16'd2 : 16'd0));
            emit('h20, 'h1804);     // TSEL
            literal('h22, 1, 'hb0);
            emit('h24, 'he008);
            emit('h26, 'h2102);     // Route VBlank-in to the G2 trigger.
            emit('h28, 'he001);
            emit('h2a, 'h1805);     // EN
            emit('h2c, kind == 0 ? 16'h1807 : 16'h0009);
            emit('h2e, kind == 1 || kind == 2 ? 16'h0009 : 16'h1806);
            emit('h30, 'h5f87);     // Read suspend status before resuming.
            emit('h32, 'he000);
            emit('h34, 'h1807);
            emit('h36, 'h5986);
            emit('h38, 'h2998);
            emit('h3a, 'h8bfc);     // BF 0x36
            literal('h3c, 1, 'hb4); // Counter register base
            emit('h3e, 'h6a12);
            emit('h40, 'h5b11);
            emit('h42, 'h5712);
            literal('h44, 4, 'hb8);
            emit('h46, 'h6c42);
            emit('h48, 'h24c2);
            emit('h4a, 'h6d42);
            literal('h4c, 1, 'hbc);
            emit('h4e, 'h6e12);
            emit('h50, 'h5685);     // Read EN after the transfer.
            literal('h52, 1, 'hc0);
            emit('h54, 'he000);
            emit('h56, 'h2102);     // Acknowledge reserved startup writes.
            emit('h58, 'h6512);     // Reserved slots return zero.
            emit('h5a, 'haffe);
            emit('h5c, 'h0009);
            image['h90 >> 2] = 'hffa0_0040;
            image['h94 >> 2] = 'h8201;
            image['h98 >> 2] = 'ha05f_78bc;
            image['h9c >> 2] = kind == 4 ? 'h4659_4141 : 'h4659_4040;
            image['ha0 >> 2] = (kind == 1 ? 'ha25f_7800 : 'ha05f_7800) + (32'(channel_number) << 5);
            image['ha4 >> 2] = target_start;
            image['ha8 >> 2] = root_start;
            image['hac >> 2] = 32'(byte_count) | (kind == 0 ? 32'h8000_0000 : 32'b0);
            image['hb0 >> 2] = 'ha05f_6950;
            image['hb4 >> 2] = 'ha05f_78c0 + (32'(channel_number) << 4);
            image['hb8 >> 2] = kind >= 3 ? 'ha05f_6908 : 'ha05f_6900;
            image['hbc >> 2] = 'hac00_0100;
            image['hc0 >> 2] = 'ha05f_78a0 + 4*kind;
            for (int word = 0; word < 16; word++)
                image[('h100 >> 2) + word] = 32'h7654_0000 + 32'(word);
            for (int word = 0; word < 'h140 >> 2; word++) begin
                @(negedge clk);
                load_we = 1;
                load_word_addr = 9'(word);
                load_data = image[word];
            end
            @(negedge clk);
            load_we = 0;
            bram_reset = 0;
            if (kind == 1 || kind == 2) begin
                wait (bram_retired && bram_retired_pc == 'h2e);
                @(negedge clk);
                g2_hardware_trigger[1] = kind == 1;
                holly_normal_event[3] = kind == 2;
                @(negedge clk);
                g2_hardware_trigger = 0;
                holly_normal_event = 0;
            end
            for (int word = 0; word < endpoint_words; word++) begin
                wait (g2_valid);
                repeat (2) @(negedge clk);
                assert (g2_valid && !g2_pio && g2_mask == 4'hf && g2_last == (word % 8 == 7) &&
                        g2_channel == 2'(channel_number) && g2_write == (kind == 0) &&
                        g2_address == 29'(target_start + 4*word) &&
                        (kind != 0 || g2_wdata == 32'h7654_0000 + 32'(word)))
                    else $fatal(1, "G2 channel %d word %0d got address %h data %h", kind, word, g2_address, g2_wdata);
                assert (bram.g2_fifo_status == (kind == 0 ? (5'h10 | (5'b1 << channel_number)) : 5'b0))
                    else $fatal(1, "Holly FIFO status did not track the G2 write buffer");
                g2_rdata = 32'hbeef_0000 + 32'(word);
                g2_ready = 1;
                @(negedge clk);
                g2_ready = 0;
            end
            if (kind == 3) begin
                wait (g2_valid);
                @(negedge clk);
                g2_timeout = 1;
                @(negedge clk);
                g2_timeout = 0;
            end
            wait (bram_retired && bram_retired_pc == 'h5a);
            assert (!g2_valid && bram.system_cpu.cpu.gpr[5] == 0 &&
                    bram.system_cpu.cpu.gpr[10] == target_start + 4*endpoint_words &&
                    bram.system_cpu.cpu.gpr[11] == root_start + 4*endpoint_words &&
                    bram.system_cpu.cpu.gpr[7] == 4*endpoint_words &&
                    bram.system_cpu.cpu.gpr[12] == expected_interrupt &&
                    bram.system_cpu.cpu.gpr[13] == 0 &&
                    bram.system_cpu.cpu.gpr[14] == (kind == 1 || kind == 2 ? 'hbeef_0000 : 'h7654_0000) &&
                    bram.system_cpu.cpu.gpr[6] == (kind == 1 || kind == 2 ? 1 : 0) &&
                    (kind != 0 || bram.system_cpu.cpu.gpr[15] == 'h11))
                else $fatal(1, "G2 guest %d counts %h %h %h interrupt %h ack %h memory %h EN %h SUSP %h",
                            kind, bram.system_cpu.cpu.gpr[10], bram.system_cpu.cpu.gpr[11],
                            bram.system_cpu.cpu.gpr[7], bram.system_cpu.cpu.gpr[12], bram.system_cpu.cpu.gpr[13],
                            bram.system_cpu.cpu.gpr[14], bram.system_cpu.cpu.gpr[6], bram.system_cpu.cpu.gpr[15]);
            bram_reset = 1;
        end

        // PVR DMA uses root-bus channel 0, including transfers to palette
        // RAM and from VRAM. The TA stream stays independent.
        for (int kind = 0; kind < 6; kind++) begin
            logic [31:0] pvr_start_addr, root_start_addr, expected_interrupt;
            int endpoint_words;
            pvr_start_addr = kind == 0 ? 'h005f_9000 : kind == 4 ? 'h0080_0000 : 'h0440_0000;
            root_start_addr = kind == 3 ? 'h0c0f_ffe0 : 'h0c00_0100;
            endpoint_words = kind == 0 ? 16 : kind == 1 || kind == 3 ? 8 : 0;
            expected_interrupt = kind == 0 ? 'h800 : kind == 1 ? 'h808 : kind == 3 ? 'h80 : 'h40;
            image = '{default:32'hfffd_fffd};
            literal('h00, 1, 'h90); // DMAOR
            literal('h02, 0, 'h94);
            emit('h04, 'h2102);
            literal('h06, 1, 'h98); // PVR DMA protection
            literal('h08, 0, 'h9c);
            emit('h0a, 'h2102);
            literal('h0c, 8, 'ha0); // PVR DMA register base
            literal('h0e, 0, 'ha4);
            emit('h10, 'h1800);     // PDSTAP
            literal('h12, 0, 'ha8);
            emit('h14, 'h1801);     // PDSTAR
            emit('h16, kind == 1 ? 16'he020 : 16'he040);
            emit('h18, 'h1802);     // PDLEN
            emit('h1a, kind == 0 ? 16'he000 : 16'he001);
            emit('h1c, 'h1803);     // PDDIR
            emit('h1e, kind == 1 ? 16'he001 : 16'he000);
            emit('h20, 'h1804);     // PDTSEL
            literal('h22, 1, 'hac);
            emit('h24, 'he008);
            emit('h26, 'h2102);     // Route VBlank-in to the PVR DMA trigger.
            emit('h28, 'he001);
            emit('h2a, 'h1805);     // PDEN
            emit('h2c, kind == 1 ? 16'h0009 : 16'h1806);
            emit('h2e, 'h5986);
            emit('h30, 'h2998);
            emit('h32, 'h8bfc);     // BF 0x2e
            literal('h34, 1, 'hb0); // Counters
            emit('h36, 'h6a12);
            emit('h38, 'h5b11);
            emit('h3a, 'h5712);
            literal('h3c, 4, 'hb4);
            emit('h3e, 'h6c42);
            emit('h40, 'h24c2);
            emit('h42, 'h6d42);
            literal('h44, 1, 'hb8);
            emit('h46, 'h6e12);
            emit('h48, 'h5685);     // PDEN stays set.
            emit('h4a, 'haffe);
            emit('h4c, 'h0009);
            image['h90 >> 2] = 'hffa0_0040;
            image['h94 >> 2] = 'h8201;
            image['h98 >> 2] = 'ha05f_7c80;
            image['h9c >> 2] = kind == 2 ? 'h6702_4141 : kind == 5 ? 'h6703_4040 : 'h6702_4040;
            image['ha0 >> 2] = kind == 1 ? 'ha25f_7c00 : 'ha05f_7c00;
            image['ha4 >> 2] = pvr_start_addr;
            image['ha8 >> 2] = root_start_addr;
            image['hac >> 2] = 'ha05f_6940;
            image['hb0 >> 2] = 'ha05f_7cf0;
            image['hb4 >> 2] = kind >= 2 ? 'ha05f_6908 : 'ha05f_6900;
            image['hb8 >> 2] = 'hac00_0100;
            for (int word = 0; word < 16; word++)
                image[('h100 >> 2) + word] = 32'h1357_0000 + 32'(word);
            for (int word = 0; word < 'h140 >> 2; word++) begin
                @(negedge clk);
                load_we = 1;
                load_word_addr = 9'(word);
                load_data = image[word];
            end
            @(negedge clk);
            load_we = 0;
            bram_reset = 0;
            if (kind == 1) begin
                wait (bram_retired && bram_retired_pc == 'h2c);
                @(negedge clk);
                holly_normal_event[3] = 1;
                @(negedge clk);
                holly_normal_event = 0;
            end
            for (int word = 0; word < endpoint_words; word++) begin
                wait (pvr_mem_valid);
                repeat (2) @(negedge clk);
                assert (pvr_mem_valid && !pvr_valid && !pvr_mem_pio && pvr_mem_mask == 4'hf &&
                        pvr_mem_last == (word % 8 == 7) && pvr_mem_write == (kind == 0) &&
                        pvr_mem_address == 29'(pvr_start_addr + 4*word) &&
                        (kind != 0 || pvr_mem_wdata == 32'h1357_0000 + 32'(word)))
                    else $fatal(1, "PVR DMA case %d word %0d got address %h data %h",
                                kind, word, pvr_mem_address, pvr_mem_wdata);
                pvr_mem_rdata = 32'h2468_0000 + 32'(word);
                pvr_mem_ready = 1;
                @(negedge clk);
                pvr_mem_ready = 0;
            end
            wait (bram_retired && bram_retired_pc == 'h4a);
            assert (!pvr_mem_valid &&
                    bram.system_cpu.cpu.gpr[10] == pvr_start_addr + 4*endpoint_words &&
                    bram.system_cpu.cpu.gpr[11] == root_start_addr + 4*endpoint_words &&
                    bram.system_cpu.cpu.gpr[7] == 4*endpoint_words &&
                    bram.system_cpu.cpu.gpr[12] == expected_interrupt &&
                    bram.system_cpu.cpu.gpr[13] == 0 &&
                    bram.system_cpu.cpu.gpr[14] == (kind == 1 ? 'h2468_0000 : 'h1357_0000) &&
                    bram.system_cpu.cpu.gpr[6] == 1)
                else $fatal(1, "PVR DMA guest %d counts %h %h %h interrupt %h ack %h memory %h EN %h",
                            kind, bram.system_cpu.cpu.gpr[10], bram.system_cpu.cpu.gpr[11],
                            bram.system_cpu.cpu.gpr[7], bram.system_cpu.cpu.gpr[12], bram.system_cpu.cpu.gpr[13],
                            bram.system_cpu.cpu.gpr[14], bram.system_cpu.cpu.gpr[6]);
            bram_reset = 1;
        end

        // Programmed byte and halfword accesses retain their lanes through
        // a shared G2 endpoint. A timed-out expansion read reports open bus.
        image = '{default:32'hfffd_fffd};
        literal('h00, 8, 'h50);
        emit('h02, 'h6a80);      // MOV.B @R8,R10, low lane
        emit('h04, 'h7802);
        emit('h06, 'h6b81);      // MOV.W @R8,R11, high halfword
        emit('h08, 'h7801);
        emit('h0a, 'he05a);
        emit('h0c, 'h2800);      // MOV.B R0,@R8, high lane
        literal('h0e, 8, 'h54);
        emit('h10, 'h6c82);      // MOV.L @R8,R12, expansion timeout
        literal('h12, 8, 'h58);
        emit('h14, 'h6d82);      // Read Holly error status
        emit('h16, 'haffe);
        emit('h18, 'h0009);
        image['h50 >> 2] = 'ha260_0004;
        image['h54 >> 2] = 'ha300_0080;
        image['h58 >> 2] = 'ha05f_6908;
        for (int word = 0; word <= 'h58 >> 2; word++) begin
            @(negedge clk);
            load_we = 1;
            load_word_addr = 9'(word);
            load_data = image[word];
        end
        @(negedge clk);
        load_we = 0;
        bram_reset = 0;
        for (int access = 0; access < 4; access++) begin
            wait (g2_valid);
            repeat (3) begin
                @(negedge clk);
                assert (g2_valid && g2_pio && g2_last && g2_write == (access == 2) &&
                        g2_mask == (access == 0 ? 4'h1 : access == 1 ? 4'hc : access == 2 ? 4'h8 : 4'hf) &&
                        g2_address == (access == 3 ? 29'h0100_0080 : 29'h0060_0004) &&
                        (access != 2 || g2_wdata[31:24] == 8'h5a))
                    else $fatal(1, "G2 programmed access %d at %h mask %h data %h",
                                access, g2_address, g2_mask, g2_wdata);
            end
            g2_rdata = 'hcafe_3410;
            g2_ready = access != 3;
            g2_timeout = access == 3 ? 1 : 0;
            @(negedge clk);
            g2_ready = 0;
            g2_timeout = 0;
        end
        wait (bram_retired && bram_retired_pc == 'h16);
        assert (!g2_valid && bram.system_cpu.cpu.gpr[10] == 'h10 &&
                bram.system_cpu.cpu.gpr[11] == 'hffff_cafe && bram.system_cpu.cpu.gpr[12] == 'hffff_ffff &&
                bram.system_cpu.cpu.gpr[13] == 'h0080_0000)
            else $fatal(1, "G2 programmed read results %h %h %h status %h",
                        bram.system_cpu.cpu.gpr[10], bram.system_cpu.cpu.gpr[11],
                        bram.system_cpu.cpu.gpr[12], bram.system_cpu.cpu.gpr[13]);
        bram_reset = 1;

        // Publish both SH-4 store queues into the two TA windows. Keep the
        // endpoint stalled on each beat to check payload and packet boundaries.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        literal('h02, 3, 'h84);
        literal('h04, 4, 'h88);
        emit('h06, 'he010); // QACR0 and QACR1 select area 4
        emit('h08, 'h1100);
        emit('h0a, 'h1101);
        for (int word_index = 0; word_index < 8; word_index++) begin
            emit('h0c + 8*word_index, 'he020 + 16'(word_index));
            emit('h0e + 8*word_index, 'h1300 + 16'(word_index));
            emit('h10 + 8*word_index, 'he040 + 16'(word_index));
            emit('h12 + 8*word_index, 'h1400 + 16'(word_index));
        end
        emit('h4c, 'h0383); // PREF @R3
        emit('h4e, 'h0483); // PREF @R4
        emit('h50, 'haffe);
        emit('h52, 'h0009);
        image['h80 >> 2] = 'hff00_0038;
        image['h84 >> 2] = 'he000_0000;
        image['h88 >> 2] = 'he200_0020;
        for (int word = 0; word <= 'h88 >> 2; word++) begin
            @(negedge clk);
            load_we = 1;
            load_word_addr = 9'(word);
            load_data = image[word];
        end
        @(negedge clk);
        load_we = 0;
        bram_reset = 0;
        for (int packet = 0; packet < 2; packet++) begin
            for (int beat = 0; beat < 8; beat++) begin
                wait (pvr_valid);
                repeat (3) begin
                    @(negedge clk);
                    assert (pvr_valid && pvr_last == (beat == 7) &&
                            pvr_address == (packet == 0 ? 29'h10000000 : 29'h12000020) + 29'(4*beat) &&
                            pvr_data == (packet == 0 ? 'h20 : 'h40) + beat)
                        else $fatal(1, "SQ to TA packet %d beat %d: %h %h", packet, beat, pvr_address, pvr_data);
                end
                pvr_ready = 1;
                @(negedge clk);
                pvr_ready = 0;
            end
        end
        wait (bram_retired && bram_retired_pc == 'h50);
        bram_reset = 1;

        // Execute the KOS timer sequence with guest word and longword accesses.
        image = '{default:32'hfffd_fffd};
        literal('h00, 8, 'h50);    // PRFC0 control
        literal('h02, 9, 'h54);    // PRFC0 low
        literal('h04, 0, 'h58);    // Enable + start + elapsed CPU cycles
        emit('h06, 'h2801);        // mov.w r0,@r8
        emit('h08, 'h6a81);        // Read back sign-extended control
        emit('h0a, 'h6b92);        // First running sample
        emit('h0c, 'h6c92);        // Second running sample
        emit('h0e, 'he023);        // Stop, preserving event selection
        emit('h10, 'h2801);
        emit('h12, 'h6d92);
        emit('h14, 'h6e92);        // Stopped samples must agree
        literal('h16, 0, 'h5c);
        emit('h18, 'h2801);        // Clear while stopped
        emit('h1a, 'h6f92);        // Cleared count
        emit('h1c, 'h6081);        // Clear bit reads zero
        emit('h1e, 'h7804);        // PRFC1 control
        literal('h20, 1, 'h60);    // Start PRFC1 in bus-ratio mode
        emit('h22, 'h2811);
        emit('h24, 'h5291);        // PRFC1 high at PRFC0 low + 4
        emit('h26, 'h5392);        // PRFC1 low at PRFC0 low + 8
        emit('h28, 'h5492);
        emit('h2a, 'h6592);        // PRFC0 still stopped and clear
        emit('h2c, 'haffe);
        emit('h2e, 'h0009);
        image['h50 >> 2] = 'hff00_0084;
        image['h54 >> 2] = 'hff10_0008;
        image['h58 >> 2] = 'hc023;
        image['h5c >> 2] = 'h2023;
        image['h60 >> 2] = 'hc123;
        for (int word = 0; word <= 'h60 >> 2; word++) begin
            @(negedge clk);
            load_we = 1;
            load_word_addr = 9'(word);
            load_data = image[word];
        end
        @(negedge clk);
        load_we = 0;
        bram_reset = 0;
        wait (bram_retired && bram_retired_pc == 'h2c);
        assert (bram.system_cpu.cpu.gpr[10] == 32'hffff_c023 &&
                bram.system_cpu.cpu.gpr[11] != 0 &&
                bram.system_cpu.cpu.gpr[12] > bram.system_cpu.cpu.gpr[11] &&
                bram.system_cpu.cpu.gpr[13] == bram.system_cpu.cpu.gpr[14] &&
                bram.system_cpu.cpu.gpr[2] == 0 && bram.system_cpu.cpu.gpr[3] > 0 &&
                bram.system_cpu.cpu.gpr[4] > bram.system_cpu.cpu.gpr[3] &&
                bram.system_cpu.cpu.gpr[4] % 12 == 0 && bram.system_cpu.cpu.gpr[5] == 0 &&
                bram.system_cpu.cpu.gpr[15] == 0 && bram.system_cpu.cpu.gpr[0] == 'h23)
            else $fatal(1, "SH7091 elapsed-cycle counter start, stop or clear failed");
        bram_reset = 1;

        // The BIOS accesses the AICA clock with longwords. Exercise both
        // aliases, the write latch, and carry across the two timestamp halves.
        image = '{default:32'hfffd_fffd};
        literal('h00, 8, 'h50);
        emit('h02, 'he001);
        emit('h04, 'h1802);     // Enable timestamp writes
        emit('h06, 'he0ff);
        emit('h08, 'h1801);     // Low = ffff
        literal('h0a, 0, 'h54);
        emit('h0c, 'h1800);     // High = 1234, lock again
        emit('h0e, 'h1801);     // Locked low write must be ignored
        literal('h10, 8, 'h58);
        emit('h12, 'h5982);     // Write-enable reads as zero
        emit('h14, 'h5a80);     // Read high
        emit('h16, 'h5b81);     // Read low
        emit('h18, 'haffc);     // Repeat reads starting at 0x14
        emit('h1a, 'h0009);
        image['h50 >> 2] = 'ha271_0000;
        image['h54 >> 2] = 'h1234;
        image['h58 >> 2] = 'ha071_0000;
        for (int word = 0; word <= 'h58 >> 2; word++) begin
            @(negedge clk);
            load_we = 1;
            load_word_addr = 9'(word);
            load_data = image[word];
        end
        @(negedge clk);
        load_we = 0;
        bram_reset = 0;
        wait (bram_retired && bram_retired_pc == 'h18);
        @(negedge clk);
        assert (bram.system_cpu.cpu.gpr[9] == 0 && bram.system_cpu.cpu.gpr[10] == 'h1234 &&
                bram.system_cpu.cpu.gpr[11] == 'hffff) else $fatal(1, "AICA RTC latch/readback");
        bram_rtc_tick = 1;
        repeat (32767) @(negedge clk);
        assert (bram.aica_rtc.seconds == 32'h1234_ffff && bram.aica_rtc.divider == 15'h7fff)
            else $fatal(1, "AICA RTC rolled before a full second");
        @(negedge clk);
        bram_rtc_tick = 0;
        assert (bram.aica_rtc.seconds == 32'h1235_0000 && bram.aica_rtc.divider == 0)
            else $fatal(1, "AICA RTC rollover edge");
        // Sample at falling edges to count two distinct iterations. A
        // level-sensitive wait can count one branch on both clock phases.
        repeat (2) begin
            do @(negedge clk); while (!(bram_retired && bram_retired_pc == 'h18));
        end
        assert (bram.system_cpu.cpu.gpr[10] == 'h1235 && bram.system_cpu.cpu.gpr[11] == 0)
            else $fatal(1, "AICA RTC seconds rollover");
        bram_reset = 1;

        // Texture-memory configuration is retained across Area-0 mirrors.
        // Programmed VRAM, palette and fog traffic uses the shared memory port.
        image = '{default:32'hfffd_fffd};
        literal('h00, 8, 'h70); // PVR SDRAM registers through the mirror
        emit('h02, 'h5a82);     // Read SDRAM_CFG reset value
        literal('h04, 0, 'h74);
        emit('h06, 'h1802);     // Write SDRAM_CFG
        emit('h08, 'he055);
        emit('h0a, 'h1800);     // Write SDRAM_REFRESH
        emit('h0c, 'he033);
        emit('h0e, 'h1801);     // Write SDRAM_ARB_CFG
        literal('h10, 8, 'h78); // Read SDRAM_CFG through primary alias
        emit('h12, 'h5b82);
        literal('h14, 8, 'h7c); // PVR core ID
        emit('h16, 'h6e82);
        literal('h18, 8, 'h80); // 64-bit-addressed VRAM mirror
        emit('h1a, 'h6c81);     // 16-bit load in high halfword
        emit('h1c, 'h78ff);
        emit('h1e, 'he05a);
        emit('h20, 'h2800);     // byte store in lane 1
        literal('h22, 8, 'h84); // Palette aperture through its Area-0 mirror
        emit('h24, 'h6d82);
        literal('h26, 8, 'h88); // Texture stride through the mirror.
        emit('h28, 'he0ff);
        emit('h2a, 'h2802);
        emit('h2c, 'he000);
        emit('h2e, 'h2800);     // Byte writes must not affect the renderer.
        emit('h30, 'h6982);
        literal('h32, 8, 'h8c); // Palette format.
        emit('h34, 'he007);
        emit('h36, 'h2802);
        emit('h38, 'h6782);
        literal('h3a, 8, 'h90); // Render target address.
        literal('h3c, 0, 'h94);
        emit('h3e, 'h2802);
        emit('h40, 'h6f82);
        literal('h42, 8, 'h98); // First fog entry through the Area-0 mirror.
        emit('h44, 'h2802);
        literal('h46, 8, 'h9c); // Last fog entry through the primary aperture.
        emit('h48, 'h6682);
        emit('h4a, 'haffe);
        emit('h4c, 'h0009);
        image['h70 >> 2] = 'ha25f_80a0;
        image['h74 >> 2] = 'h15d1_c951;
        image['h78 >> 2] = 'ha05f_80a0;
        image['h7c >> 2] = 'ha05f_8000;
        image['h80 >> 2] = 'ha600_0006;
        image['h84 >> 2] = 'ha25f_9000;
        image['h88 >> 2] = 'ha25f_80e4;
        image['h8c >> 2] = 'ha05f_8108;
        image['h90 >> 2] = 'ha05f_8060;
        image['h94 >> 2] = 'hffff_ffff;
        image['h98 >> 2] = 'ha25f_8200;
        image['h9c >> 2] = 'ha05f_83fc;
        for (int word = 0; word <= 'h9c >> 2; word++) begin
            @(negedge clk);
            load_we = 1;
            load_word_addr = 9'(word);
            load_data = image[word];
        end
        @(negedge clk);
        load_we = 0;
        bram_reset = 0;
        for (int access = 0; access < 3; access++) begin
            wait (pvr_mem_valid);
            repeat (3) begin
                @(negedge clk);
                assert (pvr_mem_valid && pvr_mem_pio && pvr_mem_last &&
                        pvr_mem_write == (access == 1) &&
                        pvr_mem_mask == (access == 0 ? 4'hc : access == 1 ? 4'h2 : 4'hf) &&
                        pvr_mem_address == (access == 2 ? 29'h005f_9000 : 29'h0600_0004) &&
                        (access != 1 || pvr_mem_wdata[15:8] == 8'h5a))
                    else $fatal(1, "PVR programmed access %d at %h mask %h data %h",
                                access, pvr_mem_address, pvr_mem_mask, pvr_mem_wdata);
            end
            pvr_mem_rdata = access == 2 ? 'h1234_5678 : 'hfedc_3412;
            pvr_mem_ready = 1;
            @(negedge clk);
            pvr_mem_ready = 0;
        end
        @(negedge clk);
        wait (pvr_render_update);
        assert (pvr_render_word == 7'h39 && pvr_render_data == 32'h1f)
            else $fatal(1, "PVR texture stride update %h %h", pvr_render_word, pvr_render_data);
        @(posedge pvr_render_update);
        assert (pvr_render_word == 7'h42 && pvr_render_data == 32'h3)
            else $fatal(1, "PVR palette format update %h %h", pvr_render_word, pvr_render_data);
        @(posedge pvr_render_update);
        assert (pvr_render_word == 7'h18 && pvr_render_data == 32'h01ff_fffc)
            else $fatal(1, "PVR framebuffer address update %h %h", pvr_render_word, pvr_render_data);
        for (int access = 0; access < 2; access++) begin
            wait (pvr_mem_valid);
            repeat (3) begin
                @(negedge clk);
                assert (pvr_mem_valid && pvr_mem_pio && pvr_mem_last && pvr_mem_mask == 4'hf &&
                        pvr_mem_write == (access == 0) &&
                        pvr_mem_address == (access == 0 ? 29'h005f_8200 : 29'h005f_83fc) &&
                        (access != 0 || pvr_mem_wdata == 32'hffff_ffff))
                    else $fatal(1, "PVR fog access %d at %h mask %h data %h",
                                access, pvr_mem_address, pvr_mem_mask, pvr_mem_wdata);
            end
            pvr_mem_rdata = 'h7f80;
            pvr_mem_ready = 1;
            @(negedge clk);
            pvr_mem_ready = 0;
        end
        wait (bram_retired && bram_retired_pc == 'h4a);
        assert (bram.system_cpu.cpu.gpr[9] == 'h1f && bram.system_cpu.cpu.gpr[7] == 'h3 &&
                bram.system_cpu.cpu.gpr[15] == 'h01ff_fffc && bram.system_cpu.cpu.gpr[6] == 'h7f80)
            else $fatal(1, "PVR renderer register masks or readback failed");
        assert (!pvr_mem_valid && pvr_sdram_config == 'h15d1_c951 &&
                pvr_sdram_refresh == 'h55 && pvr_sdram_arb_config == 'h33 &&
                bram.system_cpu.cpu.gpr[10] == 'h15f2_8997 && bram.system_cpu.cpu.gpr[11] == 'h15d1_c951 &&
                bram.system_cpu.cpu.gpr[12] == 'hffff_fedc && bram.system_cpu.cpu.gpr[13] == 'h1234_5678 &&
                bram.system_cpu.cpu.gpr[14] == 'h17fd_11db)
            else $fatal(1, "PVR configuration or memory readback failed");
        bram_reset = 1;

        // Set up the TA through the Area-0 mirror and read the current pointers.
        image = '{default:32'hfffd_fffd};
        literal('h00, 8, 'h50); // TA_OL_BASE
        literal('h02, 9, 'h54); // TA_LIST_CONT
        literal('h04, 0, 'h58);
        emit('h06, 'h1800);     // TA_OL_BASE
        literal('h08, 0, 'h5c);
        emit('h0a, 'h1801);     // TA_ISP_BASE
        literal('h0c, 0, 'h60);
        emit('h0e, 'h1901);     // TA_NEXT_OPB_INIT
        emit('h10, 'h5a84);     // Uninitialized TA_NEXT_OPB
        emit('h12, 'he000);
        emit('h14, 'h1808);     // A clear command bit leaves the TA idle.
        emit('h16, 'h5b85);     // Uninitialized TA_ITP_CURRENT
        literal('h18, 0, 'h64);
        emit('h1a, 'h1808);     // TA_LIST_INIT
        emit('h1c, 'h5c88);     // Command readback
        emit('h1e, 'h1804);     // TA_NEXT_OPB is read only.
        emit('h20, 'h1805);     // TA_ITP_CURRENT is read only.
        emit('h22, 'h1900);     // Continue without resetting either pointer.
        emit('h24, 'h5d84);
        emit('h26, 'h5e85);
        emit('h28, 'h5f80);
        emit('h2a, 'h5484);     // Read the pointers updated by the backend.
        emit('h2c, 'h5585);
        literal('h2e, 8, 'h68); // STARTRENDER through the Area-0 mirror.
        emit('h30, 'h2802);
        emit('h32, 'h6682);     // Command reads as zero.
        emit('h34, 'haffe);
        emit('h36, 'h0009);
        image['h50 >> 2] = 'ha25f_8124;
        image['h54 >> 2] = 'ha05f_8160;
        image['h58 >> 2] = 'h004c_0000;
        image['h5c >> 2] = 'h0018_0000;
        image['h60 >> 2] = 'h004c_1000;
        image['h64 >> 2] = 'h8000_00ff;
        image['h68 >> 2] = 'ha25f_8014;
        for (int word = 0; word <= 'h68 >> 2; word++) begin
            @(negedge clk);
            load_we = 1;
            load_word_addr = 9'(word);
            load_data = image[word];
        end
        @(negedge clk);
        load_we = 0;
        bram_reset = 0;
        for (int update = 0; update < 5; update++) begin
            @(posedge pvr_render_update);
            @(negedge clk);
            case (update)
                0: assert ({pvr_render_word, pvr_render_data} == {7'h49, 32'h004c_0000});
                1: assert ({pvr_render_word, pvr_render_data} == {7'h4a, 32'h0018_0000});
                2: assert ({pvr_render_word, pvr_render_data} == {7'h59, 32'h004c_1000});
                3: assert ({pvr_render_word, pvr_render_data} == {7'h51, 32'h8000_0000});
                4: assert ({pvr_render_word, pvr_render_data} == {7'h58, 32'h8000_00ff});
                default: $fatal(1, "Unexpected TA update index");
            endcase
        end
        wait (bram_retired && bram_retired_pc == 'h28);
        assert (bram.system_cpu.cpu.gpr[10] == 0 && bram.system_cpu.cpu.gpr[11] == 0 &&
                bram.system_cpu.cpu.gpr[12] == 0 && bram.system_cpu.cpu.gpr[13] == 'h004c_1000 &&
                bram.system_cpu.cpu.gpr[14] == 'h0018_0000 && bram.system_cpu.cpu.gpr[15] == 'h004c_0000)
            else $fatal(1, "PowerVR TA setup and pointer readback failed");
        @(negedge clk);
        pvr_ta_next_opb = 'h004c_1080;
        pvr_ta_itp_current = 'h0018_0040;
        pvr_ta_progress = 1;
        @(negedge clk);
        pvr_ta_progress = 0;
        @(posedge pvr_render_update);
        @(negedge clk);
        assert ({pvr_render_word, pvr_render_data} == {7'h05, 32'h8000_00ff})
            else $fatal(1, "PowerVR STARTRENDER command was not forwarded");
        wait (bram_retired && bram_retired_pc == 'h34);
        assert (bram.system_cpu.cpu.gpr[4] == 'h004c_1080 && bram.system_cpu.cpu.gpr[5] == 'h0018_0040 &&
                bram.system_cpu.cpu.gpr[6] == 0)
            else $fatal(1, "PowerVR backend pointer or render command readback failed");
        bram_reset = 1;

        // Program an eight-pixel by four-line mode, then wait in the guest
        // for independently generated horizontal and vertical interrupts.
        image = '{default:32'hfffd_fffd};
        literal('h00, 8, 'h80); // SOFTRESET
        emit('h02, 'h6982);
        literal('h04, 8, 'h84); // FB_R_CTRL
        literal('h06, 0, 'h88);
        emit('h08, 'h2802);
        literal('h0a, 8, 'h8c); // SPG_HBLANK_INT base
        literal('h0c, 0, 'h90);
        emit('h0e, 'h1800);
        emit('h10, 'he002);
        emit('h12, 'h1801);     // VBlank-in line 2, out line 0
        emit('h14, 'he000);
        emit('h16, 'h1802);     // Progressive
        literal('h18, 0, 'h94);
        emit('h1a, 'h1803);     // HBlank from 6 to 1 (wrapped)
        literal('h1c, 0, 'h98);
        emit('h1e, 'h1804);     // Inclusive totals 7, 3
        emit('h20, 'he002);
        emit('h22, 'h1805);     // VBlank from line 2 to line 0
        literal('h24, 0, 'h9c);
        emit('h26, 'h1806);
        literal('h28, 8, 'ha0);
        literal('h2a, 0, 'ha4);
        emit('h2c, 'h1800);     // Framebuffer 1
        literal('h2e, 0, 'ha8);
        emit('h30, 'h1801);
        literal('h32, 8, 'h80);
        emit('h34, 'he000);
        emit('h36, 'h2802);     // Release PVR reset
        literal('h38, 4, 'hac);
        emit('h3a, 'he038);
        emit('h3c, 'h6c42);
        emit('h3e, 'h2c09);
        emit('h40, 'h3c00);
        emit('h42, 'h8bfb);     // Poll until all three blanking IRQs latched
        literal('h44, 1, 'hb0);
        emit('h46, 'h6d12);
        literal('h48, 1, 'hb4);
        emit('h4a, 'h6e12);
        emit('h4c, 'haffe);
        emit('h4e, 'h0009);
        image['h80 >> 2] = 'ha25f_8008;
        image['h84 >> 2] = 'ha05f_8044;
        image['h88 >> 2] = 'h0080_0001;
        image['h8c >> 2] = 'ha05f_80c8;
        image['h90 >> 2] = 'h0005_2000;
        image['h94 >> 2] = 'h0001_0006;
        image['h98 >> 2] = 'h0003_0007;
        image['h9c >> 2] = 'h0000_0202;
        image['ha0 >> 2] = 'ha05f_8050;
        image['ha4 >> 2] = 'h0012_3454;
        image['ha8 >> 2] = 'h0023_4568;
        image['hac >> 2] = 'ha05f_6900;
        image['hb0 >> 2] = 'ha05f_810c;
        image['hb4 >> 2] = 'ha05f_8114;
        for (int word = 0; word <= 'hb4 >> 2; word++) begin
            @(negedge clk);
            load_we = 1;
            load_word_addr = 9'(word);
            load_data = image[word];
        end
        @(negedge clk);
        load_we = 0;
        bram_reset = 0;
        wait (pvr_soft_reset == 0);
        @(negedge clk);
        pvr_reference_tick = 1;
        for (int tick = 1; tick <= 32; tick++) begin
            @(negedge clk);
            // The internal Maple trigger follows OUT at line 0, not IN at line 2.
            assert (bram.maple.vblank == (tick == 32));
            assert (pvr_pixel_tick && !pvr_field_number &&
                    pvr_raster_x == 10'(tick % 8) && pvr_raster_y == 10'((tick / 8) % 4) &&
                    pvr_hblank == (tick % 8 >= 6 || tick % 8 == 0) && pvr_vblank == ((tick / 8) % 4 >= 2))
                else $fatal(1, "PVR raster tick %0d gave x=%d y=%d blank=%b%b", tick,
                            pvr_raster_x, pvr_raster_y, pvr_hblank, pvr_vblank);
        end
        wait (bram_retired && bram_retired_pc == 'h4c);
        assert (bram.system_cpu.cpu.gpr[9] == 7 && bram.system_cpu.cpu.gpr[12] == 'h38 &&
                bram.system_cpu.cpu.gpr[13][9:0] <= 3 && bram.system_cpu.cpu.gpr[14] == 'h0012_3454 &&
                pvr_fb_read_address == 24'h123454)
            else $fatal(1, "PVR status or framebuffer readback failed");
        pvr_reference_tick = 0;
        bram_reset = 1;

        assert (root_finished) else $fatal(1, "Holly root-bus test did not finish");
        assert (c2_finished) else $fatal(1, "Holly C2 DMA test did not finish");
        assert (g2_finished) else $fatal(1, "Holly G2 DMA stop tests did not finish");
        assert (g2_bus_finished) else $fatal(1, "Holly G2 bus tests did not finish");
        assert (ubc_finished) else $fatal(1, "UBC test did not finish");
        assert (cpg_finished) else $fatal(1, "CPG test did not finish");
        assert (gpio_finished) else $fatal(1, "GPIO test did not finish");
        assert (fp_arith_finished) else $fatal(1, "Floating-point arithmetic checks did not finish");
        assert (mmu_done) else $fatal(1, "MMU unit check did not finish");
        assert (cache_cancel_done) else $fatal(1, "Cache cancellation check did not finish");

        assert (tmu_finished) else $fatal(1, "TMU/INTC regression timed out");
        assert (dma_finished) else $fatal(1, "DMAC regression timed out");
        assert (bsc_finished) else $fatal(1, "BSC regression timed out");
        wait (rtc_finished && scif_finished && sci_finished);
        $display("PASS SH-4 integer, stalls, delay slots, caches, SH-4 MMU control, page sizes, permissions, area 7, exception reset and return, extended integer execution, MAC, control transfers, interrupts, byte operations, copy-back, cache maintenance, cache index and RAM modes, store queues, TLB arrays, cache arrays, FPU transfers, arithmetic, comparisons, conversions, vectors, FSCA, FSRRA, BSC, TMU, DMAC, WDT, RTC, SCI, SCIF, GPIO, CPG, standby, UBC, Holly root bus, channel-2 DMA, Sort-DMA, Maple, GD-ROM, G2 and PVR DMA, G2 and PVR programmed I/O, PVR scan timing, and bus and interrupt arbitration");
        $finish;
    end

    initial begin
        #1100000;
        $display("Diagnostic BRAM reset %b, last retirement %h, fault %d at %h",
                 bram_reset, bram_retired_pc, bram_fault, bram_fault_pc);
        $fatal(1, "Timed out at PC %h (last retirement %h, fault %d at %h)",
               dut.pc, retired_pc, fault, fault_pc);
    end
endmodule
