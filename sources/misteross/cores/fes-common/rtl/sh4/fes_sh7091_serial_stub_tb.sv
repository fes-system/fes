// Register contract of the SCI and SCIF stubs (FES_DC_STUB_SERIAL), first at
// their ports and then through the SH7091 with the DE25 pin ties.
module fes_sh7091_serial_stub_tb;
    logic clk;
    initial begin
        clk = 0;
        forever #5 clk = ~clk;
    end

    logic reset = 1, request = 0, sci_stopped = 0, scif_stopped = 0;
    logic [1:0] port = 0;
    logic [3:0] index, rmask, wstrb;
    logic [7:0] wdata;
    logic sci_rvalid, scif_rvalid;
    logic [31:0] sci_rdata, scif_rdata;
    logic [3:0] sci_irq, scif_irq;

    fes_sh7091_sci sci (.clk, .reset, .stopped(sci_stopped), .request(request && port[0]), .index, .rmask, .wstrb,
                        .wdata, .rvalid(sci_rvalid), .rdata(sci_rdata), .irq(sci_irq));
    fes_sh7091_scif scif (.clk, .reset, .stopped(scif_stopped), .request(request && port[1]), .index, .rmask, .wstrb,
                          .wdata, .rvalid(scif_rvalid), .rdata(scif_rdata), .irq(scif_irq));

    localparam logic [1:0] SCI = 2'b01, SCIF = 2'b10;
    localparam logic [3:0] BYTE = 4'h1, WORD = 4'h3, LONG = 4'hf;

    task automatic write_reg(input logic [1:0] target, input logic [3:0] offset, input logic [7:0] value,
                             input logic [3:0] lanes);
        @(negedge clk);
        port = target;
        index = offset;
        wstrb = lanes;
        wdata = value;
        request = 1;
        @(negedge clk);
        assert (!sci_rvalid && !scif_rvalid) else $fatal(1, "A write returned read data");
        request = 0;
    endtask

    task automatic read_reg(input logic [1:0] target, input logic [3:0] offset, input logic [31:0] expected,
                            input logic [3:0] lanes);
        @(negedge clk);
        port = target;
        index = offset;
        wstrb = 0;
        rmask = lanes;
        request = 1;
        @(negedge clk);
        assert ({scif_rvalid, sci_rvalid} == target && (target[0] ? sci_rdata : scif_rdata) == expected)
            else $fatal(1, "Serial port %b register %0d returned %h, expected %h", target, offset,
                        target[0] ? sci_rdata : scif_rdata, expected);
        request = 0;
        @(negedge clk);
        assert (!sci_rvalid && !scif_rvalid) else $fatal(1, "Read data was valid for more than one cycle");
    endtask

    task automatic scif_reset_state;
        read_reg(SCIF, 0, 'h0000, WORD); // SCSMR2
        read_reg(SCIF, 1, 'hff, BYTE);   // SCBRR2
        read_reg(SCIF, 2, 'h0000, WORD); // SCSCR2
        read_reg(SCIF, 3, 'h00, BYTE);   // SCFTDR2 is write only
        read_reg(SCIF, 4, 'h0060, WORD); // SCFSR2: TEND and TDFE
        read_reg(SCIF, 5, 'h00, BYTE);   // SCFRDR2
        read_reg(SCIF, 6, 'h0000, WORD); // SCFCR2
        read_reg(SCIF, 7, 'h0000, WORD); // SCFDR2
        read_reg(SCIF, 8, 'h0011, WORD); // SCSPTR2: CTS and RxD are high
        read_reg(SCIF, 9, 'h0000, WORD); // SCLSR2
        assert (scif_irq == 0) else $fatal(1, "SCIF raised an interrupt out of reset");
    endtask

    task automatic sci_reset_state;
        read_reg(SCI, 0, 'h00, BYTE); // SCSMR1
        read_reg(SCI, 1, 'hff, BYTE); // SCBRR1
        read_reg(SCI, 2, 'h00, BYTE); // SCSCR1
        read_reg(SCI, 3, 'hff, BYTE); // SCTDR1
        read_reg(SCI, 4, 'h84, BYTE); // SCSSR1: TDRE and TEND
        read_reg(SCI, 5, 'h00, BYTE); // SCRDR1
        read_reg(SCI, 6, 'h00, BYTE);
        read_reg(SCI, 7, 'h01, BYTE); // SCSPTR1: RxD is high
        assert (sci_irq == 0) else $fatal(1, "SCI raised an interrupt out of reset");
    endtask

    logic system_reset = 1, load_we = 0, retired;
    logic [8:0] load_word_addr;
    logic [31:0] load_data, retired_pc, fault_pc;
    logic [3:0] fault;
    logic [31:0] image [0:127];

    /* verilator lint_off PINCONNECTEMPTY */
    logic unused_held;
    logic [23:0] unused_held_addr;
    logic unused_read_aligned, unused_narrow, unused_bundle;
    logic [3:0] unused_map;
    logic [223:0] unused_victim;
    logic [14:0] unused_preview;
    fes_sh4_bram_system system (
        .ext_mem_held(unused_held), .ext_mem_held_addr(unused_held_addr),
        .ext_mem_read_aligned(unused_read_aligned),
        .ext_mem_map(unused_map), .ext_mem_narrow(unused_narrow), .ext_mem_pair(1'b0), .ext_mem_first('0), .ext_mem_partner('0),
        .ext_mem_full(1'b0), .ext_mem_payload('0),
        .ext_mem_preview(unused_preview), .ext_mem_victim(unused_victim), .ext_mem_bundle(unused_bundle),
        .pvr_row_inflight(1'b0), .pvr_row_retire(1'b0), .pvr_region_offer(1'b0),
        .pvr_texture_offer(1'b0), .pvr_region_line_tag('0),
        .clk(clk), .cpu_clk(clk), .reset(system_reset), .rtc_tick('0), .bus_tick(1'b0), .watchdog_tick(1'b0),
        .peripheral_tick(1'b0), .ext_mem_valid(), .ext_mem_read_line(), .ext_mem_ready('0), .ext_mem_line_done('0), .ext_mem_rvalid('0),
        .ext_mem_r_last(1'b1), .ext_mem_rmask(), .ext_mem_wstrb(), .ext_mem_addr(), .ext_mem_wdata(),
        .ext_mem_rdata('0), .sci_rxd(1'b1), .sci_sck('0), .scif_rxd(1'b1), .scif_cts_n(1'b1), .scif_tick('0),
        .sci_txd(), .sci_txd_enable(), .sci_sck_out(), .sci_sck_enable(), .scif_txd(), .scif_txd_enable(),
        .scif_rts_n(), .gpio_in('1), .gpio_out(), .gpio_oe(), .gpio_pullup(), .ddt_valid('0), .ddt_kind('0),
        .ddt_command('0), .ddt_ready(), .device_valid(), .device_write(), .device_last(), .device_channel(),
        .device_mask(), .device_wdata(), .device_ready('0), .device_rdata('0), .pvr_valid(), .pvr_last(),
        .pvr_lmmode(), .pvr_ready('0), .pvr_address(), .pvr_data(), .pvr_accept(), .holly_frame_valid(),
        .holly_frame_accept(), .holly_frame_done(), .holly_scene_fault(), .holly_frame_ready('0), .holly_frame_x(),
        .holly_primitive_count(), .holly_frame_y(), .holly_frame_color(), .pvr_mem_valid(), .pvr_mem_write(),
        .pvr_hint_valid(), .pvr_hint_address(), .pvr_hint_taken(1'b0),
        .pvr_bin_select(), .pvr_texture_select(),
        .pvr_bin_pending(1'b0), .pvr_bin_done(1'b0), .pvr_bin_unretired(1'b0),
        .pvr_mem_pio(), .pvr_mem_last(), .pvr_mem_address(), .pvr_mem_mask(), .pvr_mem_wdata(), .pvr_mem_pack_next(2'd0), .pvr_mem_pack_prefetch(2'd0), .pvr_mem_pack_data(), .pvr_mem_pack_mask(),
        .pvr_mem_ready('0),
        .pvr_mem_rdata('0), .texture_line('0), .pvr_region_line_available('0), .pvr_region_snoop('0),
        .pvr_region_snoop_line('0), .pvr_sdram_config(), .pvr_sdram_refresh(), .pvr_sdram_arb_config(),
        .pvr_ta_progress('0), .pvr_ta_next_opb('0), .pvr_ta_itp_current('0), .pvr_render_update(),
        .pvr_render_word(), .pvr_render_data(), .pvr_reference_tick('0), .pvr_soft_reset(), .pvr_pixel_tick(),
        .pvr_hblank(), .pvr_vblank(), .pvr_hsync(), .pvr_vsync(), .pvr_field_number(), .pvr_raster_x(),
        .pvr_raster_y(), .pvr_video_start_x(), .pvr_video_start_y(), .pvr_fb_read_control(), .pvr_fb_read_size(),
        .pvr_video_control(), .pvr_scaler_control(), .trace_video_events(), .pvr_fb_read_address(),
        .pvr_border_color(), .holly_normal_event('0), .holly_external_level('0), .holly_error_event('0),
        .dbreq_mask(), .root_bus_split(), .bavl_wait(), .c2_priority(), .c2_max_burst(), .pvr_dma_trigger(),
        .g2_dma_trigger(), .maple_tx_valid(), .maple_tx_last(), .maple_cancel(), .maple_tx_ready('0), .maple_port(),
        .maple_tx_operation(), .maple_tx_data(), .maple_system_control(), .maple_rx_valid('0), .maple_rx_last('0),
        .maple_rx_ready(), .maple_rx_data('0), .gd_dma_active(), .gd_dma_read(), .gd_dmarq('0), .gd_rx_valid('0),
        .gd_task_ready(1'b0), .gd_tx_ready('0), .gd_rx_ready(), .gd_tx_valid(), .gd_rx_data('0), .gd_tx_data(), .g1_config_write(),
        .g1_config_word(), .g1_config_data(), .g2_hardware_trigger('0), .g2_valid(), .g2_write(), .g2_pio(),
        .g2_last(), .g2_channel(), .g2_address(), .g2_mask(), .g2_wdata(), .g2_ready('0), .g2_rdata('0),
        .g2_timeout('0), .g2_ds_timeout(), .g2_tr_timeout(), .g2_modem_timeout(), .g2_modem_wait(), .irq_level('0),
        .irq_event('0), .nmi('0), .nmi_while_blocked('0), .irq_ack(), .load_we(load_we),
        .load_word_addr(load_word_addr), .load_data(load_data), .frequency_control(), .frequency_change(),
        .processor_status(), .standby(), .deep_sleep(), .peripheral_high_z(), .peripheral_pullup(),
        .retired(retired), .retired_pc(retired_pc), .fault(fault), .fault_pc(fault_pc), .framebuffer_write(),
        .framebuffer_read('0), .framebuffer_read_beat('0), .framebuffer_row_beat(), .framebuffer_last_lane(),
        .trace_render(), .trace_ta(), .trace_fb_register(), .trace_c2dma()
    );
    /* verilator lint_on PINCONNECTEMPTY */

    task automatic emit(input int address, input logic [15:0] opcode);
        image[address >> 2][16*address[1] +: 16] = opcode;
    endtask

    task automatic literal(input int address, input logic [3:0] destination, input int pool);
        emit(address, {4'hd, destination, 8'((pool - ((address + 4) & ~3)) >> 2)});
    endtask

    // Neither stub may ever present an interrupt other than a transmit one.
    always @(posedge clk)
        assert (reset || (sci_irq[1:0] == 0 && scif_irq[2:0] == 0)) else $fatal(1, "A receive interrupt was raised");

    initial begin
        repeat (3) @(negedge clk);
        reset = 0;
        scif_reset_state();
        sci_reset_state();

        // SCIF registers keep the width and the writable bits of the full controller.
        write_reg(SCIF, 0, 'hff, WORD);
        read_reg(SCIF, 0, 'h007b, WORD);
        write_reg(SCIF, 1, 'h19, BYTE);
        read_reg(SCIF, 1, 'h19, BYTE);
        write_reg(SCIF, 2, 'h7f, WORD);
        read_reg(SCIF, 2, 'h007a, WORD);
        assert (scif_irq == 0) else $fatal(1, "RIE, REIE, TE and RE raised a SCIF interrupt");
        write_reg(SCIF, 6, 'hff, WORD);
        read_reg(SCIF, 6, 'h00ff, WORD);
        // LOOP, both FIFO resets and MCE are set. Nothing is received and RTS reads low.
        write_reg(SCIF, 3, 'h55, BYTE);
        read_reg(SCIF, 7, 'h0000, WORD);
        read_reg(SCIF, 5, 'h00, BYTE);
        read_reg(SCIF, 4, 'h0060, WORD);
        write_reg(SCIF, 8, 'hff, WORD);
        read_reg(SCIF, 8, 'h00b3, WORD);
        write_reg(SCIF, 6, 'h00, WORD);
        read_reg(SCIF, 8, 'h00f3, WORD);
        write_reg(SCIF, 8, 'hac, WORD);
        read_reg(SCIF, 8, 'h00a1, WORD);
        write_reg(SCIF, 8, 'h00, WORD);
        read_reg(SCIF, 8, 'h0011, WORD);
        // The wrong width neither reads nor writes.
        write_reg(SCIF, 0, 'h00, BYTE);
        write_reg(SCIF, 1, 'h00, WORD);
        write_reg(SCIF, 2, 'h00, LONG);
        read_reg(SCIF, 0, 'h007b, WORD);
        read_reg(SCIF, 1, 'h19, BYTE);
        read_reg(SCIF, 2, 'h007a, WORD);
        read_reg(SCIF, 0, 0, BYTE);
        read_reg(SCIF, 1, 0, WORD);
        read_reg(SCIF, 4, 0, BYTE);
        read_reg(SCIF, 4, 0, LONG);

        // KallistiOS scif_init, scif_write, scif_flush and scif_read.
        write_reg(SCIF, 2, 'h00, WORD);
        write_reg(SCIF, 6, 'h06, WORD);
        write_reg(SCIF, 0, 'h00, WORD);
        write_reg(SCIF, 1, 'h1a, BYTE);
        write_reg(SCIF, 6, 'h40, WORD);
        write_reg(SCIF, 8, 'h00, WORD);
        write_reg(SCIF, 4, 'h60, WORD);
        write_reg(SCIF, 9, 'h00, WORD);
        write_reg(SCIF, 2, 'h30, WORD);
        for (int count = 0; count < 40; count++) begin
            read_reg(SCIF, 4, 'h0060, WORD);       // while (!(SCFSR2 & 0x20))
            write_reg(SCIF, 3, 8'(count), BYTE);   // SCFTDR2 = c
            write_reg(SCIF, 4, 'h9f, WORD);        // SCFSR2 &= 0xff9f
            read_reg(SCIF, 4, 'h0060, WORD);
        end
        write_reg(SCIF, 4, 'hbf, WORD);            // SCFSR2 &= 0xbf
        read_reg(SCIF, 4, 'h0060, WORD);           // while (!(SCFSR2 & 0x40))
        write_reg(SCIF, 4, 'h00, WORD);
        read_reg(SCIF, 4, 'h0060, WORD);
        read_reg(SCIF, 7, 'h0000, WORD);           // if (!(SCFDR2 & 0x1f)) return -1
        read_reg(SCIF, 9, 'h0000, WORD);
        write_reg(SCIF, 9, 'h01, WORD);
        read_reg(SCIF, 9, 'h0000, WORD);
        assert (scif_irq == 0) else $fatal(1, "A polled SCIF raised an interrupt");
        // TXI follows TIE alone, since TDFE is always set.
        write_reg(SCIF, 2, 'hb0, WORD);
        assert (scif_irq == 4'b1000) else $fatal(1, "SCSCR2.TIE did not raise TXI");
        write_reg(SCIF, 3, 'h41, BYTE);
        write_reg(SCIF, 4, 'h00, WORD);
        assert (scif_irq == 4'b1000) else $fatal(1, "TXI did not stay with TIE");
        write_reg(SCIF, 2, 'h7a, WORD);
        assert (scif_irq == 0) else $fatal(1, "TXI did not leave with TIE");

        // A stopped SCIF reads zero, ignores writes and keeps its registers.
        scif_stopped = 1;
        read_reg(SCIF, 2, 0, WORD);
        read_reg(SCIF, 4, 0, WORD);
        write_reg(SCIF, 2, 'h00, WORD);
        scif_stopped = 0;
        read_reg(SCIF, 2, 'h007a, WORD);
        read_reg(SCIF, 1, 'h1a, BYTE);

        // SCI: every register is a byte.
        write_reg(SCI, 0, 'ha5, BYTE);
        write_reg(SCI, 1, 'h3c, BYTE);
        write_reg(SCI, 2, 'h30, BYTE);
        write_reg(SCI, 3, 'h5a, BYTE);
        read_reg(SCI, 0, 'ha5, BYTE);
        read_reg(SCI, 1, 'h3c, BYTE);
        read_reg(SCI, 2, 'h30, BYTE);
        read_reg(SCI, 3, 'h5a, BYTE);
        read_reg(SCI, 4, 'h84, BYTE);
        write_reg(SCI, 4, 'h00, BYTE);  // Clear TDRE to send: it is empty again at once.
        read_reg(SCI, 4, 'h84, BYTE);
        write_reg(SCI, 4, 'h7b, BYTE);  // MPBT is the only bit a write changes.
        read_reg(SCI, 4, 'h85, BYTE);
        write_reg(SCI, 4, 'h84, BYTE);
        read_reg(SCI, 5, 'h00, BYTE);
        write_reg(SCI, 0, 'h00, WORD);
        read_reg(SCI, 0, 'ha5, BYTE);
        read_reg(SCI, 0, 0, WORD);
        assert (sci_irq == 0) else $fatal(1, "TE and RE raised an SCI interrupt");
        write_reg(SCI, 2, 'hf0, BYTE);
        assert (sci_irq == 4'b0100) else $fatal(1, "SCSCR1.TIE did not raise TXI alone");
        write_reg(SCI, 2, 'h74, BYTE);
        assert (sci_irq == 4'b1000) else $fatal(1, "SCSCR1.TEIE did not raise TEI alone");
        // SCSPTR1: SCK reads the port latch, or high where the serial clock would drive it.
        write_reg(SCI, 2, 'h00, BYTE);
        write_reg(SCI, 0, 'h00, BYTE);
        write_reg(SCI, 7, 'hff, BYTE);
        read_reg(SCI, 7, 'h8f, BYTE);
        write_reg(SCI, 7, 'h8b, BYTE);
        read_reg(SCI, 7, 'h8b, BYTE);
        write_reg(SCI, 7, 'h04, BYTE);
        read_reg(SCI, 7, 'h01, BYTE);
        write_reg(SCI, 2, 'h01, BYTE);
        read_reg(SCI, 7, 'h05, BYTE);
        write_reg(SCI, 2, 'h03, BYTE);
        read_reg(SCI, 7, 'h01, BYTE);
        write_reg(SCI, 2, 'h00, BYTE);
        write_reg(SCI, 0, 'h80, BYTE);
        read_reg(SCI, 7, 'h05, BYTE);
        // Module stop returns the SCI to its reset state.
        write_reg(SCI, 4, 'h01, BYTE);
        sci_stopped = 1;
        read_reg(SCI, 4, 0, BYTE);
        write_reg(SCI, 1, 'h00, BYTE);
        sci_stopped = 0;
        sci_reset_state();

        reset = 1;
        @(negedge clk);
        reset = 0;
        scif_reset_state();

        // The same polling as guest code, with both DMAC serial resources armed.
        image = '{default:32'hfffd_fffd};
        literal('h00, 1, 'h80);
        emit('h02, 'he000);
        emit('h04, 'h8114); // SCSCR2 = 0
        emit('h06, 'he040);
        emit('h08, 'h811c); // SCFCR2 = 0x40
        emit('h0a, 'he060);
        emit('h0c, 'h8118); // SCFSR2 = 0x60
        emit('h0e, 'he030);
        emit('h10, 'h8114); // SCSCR2 = TE | RE
        literal('h12, 4, 'h84);
        literal('h14, 5, 'h88);
        emit('h16, 'h1451); // DAR0 = SCFTDR2
        emit('h18, 'he502);
        emit('h1a, 'h1452); // DMATCR0 = 2
        emit('h1c, 'h1456); // DMATCR1 = 2
        literal('h1e, 5, 'h8c);
        emit('h20, 'h1453); // CHCR0: SCIF transmit request, byte units, enabled
        literal('h22, 5, 'h90);
        emit('h24, 'h1454); // SAR1 = SCRDR1
        literal('h26, 5, 'h94);
        emit('h28, 'h1457); // CHCR1: SCI receive request, byte units, enabled
        emit('h2a, 'he501);
        emit('h2c, 'h7440);
        emit('h2e, 'h2452); // DMAOR.DME
        emit('h30, 'h8518); // 1: SCFSR2
        emit('h32, 'hc820);
        emit('h34, 'h89fc); // BT 1b while TDFE is clear
        emit('h36, 'he041);
        emit('h38, 'h801c); // SCFTDR2 = 'A'
        emit('h3a, 'h8518);
        emit('h3c, 'he29f);
        emit('h3e, 'h2029);
        emit('h40, 'h8118); // SCFSR2 &= 0xff9f
        emit('h42, 'h8518);
        emit('h44, 'he2bf);
        emit('h46, 'h2029);
        emit('h48, 'h8118); // SCFSR2 &= 0xbf
        emit('h4a, 'h8518); // 2: SCFSR2
        emit('h4c, 'hc840);
        emit('h4e, 'h89fc); // BT 2b while TEND is clear
        emit('h50, 'h6803); // R8 = SCFSR2
        emit('h52, 'h851e);
        emit('h54, 'h6903); // R9 = SCFDR2
        emit('h56, 'h6313);
        emit('h58, 'h7320);
        emit('h5a, 'h8532);
        emit('h5c, 'h6a03); // R10 = SCLSR2
        emit('h5e, 'h8530);
        emit('h60, 'h6b03); // R11 = SCSPTR2
        emit('h62, 'h8514);
        emit('h64, 'h6c03); // R12 = SCSCR2
        emit('h66, 'h74c0);
        emit('h68, 'h5d43); // R13 = CHCR0
        emit('h6a, 'h5e47); // R14 = CHCR1
        emit('h6c, 'h0009);
        image['h80 >> 2] = 'hffe8_0000;
        image['h84 >> 2] = 'hffa0_0000;
        image['h88 >> 2] = 'hffe8_000c;
        image['h8c >> 2] = 'h1a11;
        image['h90 >> 2] = 'hffe0_0014;
        image['h94 >> 2] = 'h4911;
        for (int word = 0; word < 40; word++) begin
            @(negedge clk);
            load_we = 1;
            load_word_addr = 9'(word);
            load_data = image[word];
        end
        @(negedge clk);
        load_we = 0;
        system_reset = 0;
        wait (fault != 0 || (retired && retired_pc == 'h6c));
        @(negedge clk);
        assert (fault == 0) else $fatal(1, "Guest polling faulted with %d at %h", fault, fault_pc);
        assert (system.system_cpu.cpu.gpr[8] == 'h60 && system.system_cpu.cpu.gpr[9] == 0 &&
                system.system_cpu.cpu.gpr[10] == 0 && system.system_cpu.cpu.gpr[11] == 'h11 &&
                system.system_cpu.cpu.gpr[12] == 'h30)
            else $fatal(1, "Guest read SCFSR2 %h, SCFDR2 %h, SCLSR2 %h, SCSPTR2 %h, SCSCR2 %h",
                        system.system_cpu.cpu.gpr[8], system.system_cpu.cpu.gpr[9], system.system_cpu.cpu.gpr[10],
                        system.system_cpu.cpu.gpr[11], system.system_cpu.cpu.gpr[12]);
        // Neither serial resource is ever requested: both channels stay armed and idle.
        assert (system.system_cpu.cpu.gpr[13] == 'h1a11 && system.system_cpu.cpu.gpr[14] == 'h4911)
            else $fatal(1, "A serial DMA channel ran: CHCR0 %h, CHCR1 %h",
                        system.system_cpu.cpu.gpr[13], system.system_cpu.cpu.gpr[14]);
        $display("PASS SCI and SCIF register stubs: reset values, widths, write masks, module stop, transmit flags, empty receive, TXI and TEI, KallistiOS polling, guest polling through the SH7091 and idle serial DMA");
        $finish;
    end

    initial begin
        #400000;
        $fatal(1, "Timed out: fault %d at %h, last retirement %h", fault, fault_pc, retired_pc);
    end
endmodule
