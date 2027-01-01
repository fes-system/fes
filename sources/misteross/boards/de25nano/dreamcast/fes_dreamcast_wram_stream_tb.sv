module fes_dreamcast_wram_stream_tb #(parameter bit STREAM = 1);
    // Shared 100/200 MHz rises at 5,15,... ns, with the intervening CPU rise.
    logic clk, cpu_clk, reset = 1;
    initial begin clk = 0; cpu_clk = 1; end
    always #5 clk <= ~clk;
    always #2.5 cpu_clk <= ~cpu_clk;
    logic ext_mem_valid, ext_mem_read_line, ext_mem_ready, ext_mem_line_done, ext_mem_rvalid, ext_mem_r_last;
    logic [3:0] ext_mem_wstrb, ext_mem_rmask, fault;
    logic [31:0] ext_mem_addr, ext_mem_wdata, ext_mem_rdata, retired_pc, fault_pc;
    logic ext_mem_full;
    logic [63:0] ext_mem_payload;
    logic ext_mem_held;
    logic [23:0] ext_mem_held_addr;
    logic ext_mem_read_aligned, ext_mem_narrow, ext_mem_pair, ext_mem_bundle;
    logic [31:0] ext_mem_first, ext_mem_partner;
    logic [14:0] ext_mem_preview;
    logic [223:0] ext_mem_victim;
    logic retired, ram_fault;
    logic [24:0] axi_araddr, axi_awaddr;
    logic axi_arvalid, axi_arready, axi_rvalid, axi_rready, axi_rlast;
    logic axi_awvalid, axi_awready, axi_wvalid, axi_wready, axi_wlast, axi_bvalid, axi_bready;
    logic [1:0] axi_rresp;
    wire [1:0] axi_bresp = 0;
    logic [255:0] axi_rdata, axi_wdata;
    logic [31:0] axi_wstrb;
    logic [31:0] rom [0:8191], ram [0:8191];
    logic [3:0] ext_mem_map;
    wire ext_work_ram = ext_mem_map[0];
    always @(posedge clk) if (!reset && ext_mem_valid)
        assert (ext_mem_map == {ext_mem_addr[28:8] == 21'h005f70,
                               ext_mem_addr[28:17] == 12'h010,
                               ext_mem_addr[28:21] == 0,
                               ext_mem_addr[28:26] == 3'b011});
    // All non-memory clients are quiescent. Unused outputs are intentionally open.
    /* verilator lint_off PINMISSING */
    fes_sh4_bram_system #(
        .EXTERNAL_MEMORY(1), .DOUBLE_CPU_CLOCK(1), .ONE_HOT_STAGE(1),
        .STOP_ON_RESET_EXCEPTION(1), .STREAM_WRAM_REFILL(STREAM)
    ) system (
        .clk, .cpu_clk, .reset,
        .ext_mem_held, .ext_mem_held_addr,
        .ext_mem_valid, .ext_mem_read_line, .ext_mem_read_aligned, .ext_mem_ready, .ext_mem_line_done, .ext_mem_rvalid, .ext_mem_r_last,
        .ext_mem_rmask, .ext_mem_wstrb, .ext_mem_addr, .ext_mem_wdata, .ext_mem_rdata,
        .ext_mem_full, .ext_mem_payload,
        .ext_mem_map, .ext_mem_narrow, .ext_mem_pair, .ext_mem_first, .ext_mem_partner,
        .ext_mem_preview, .ext_mem_bundle, .ext_mem_victim,
        .retired, .retired_pc, .fault, .fault_pc,
        .rtc_tick(1'b0), .bus_tick(1'b0), .watchdog_tick(1'b0), .peripheral_tick(1'b0),
        .sci_rxd(1'b1), .sci_sck(1'b1), .scif_rxd(1'b1), .scif_cts_n(1'b0), .scif_tick(1'b0),
        .gpio_in('1), .ddt_valid(1'b0), .ddt_kind('0), .ddt_command('0),
        .device_ready(1'b0), .device_rdata('0), .pvr_ready(1'b0), .holly_frame_ready(1'b0),
        .framebuffer_read(1'b0), .framebuffer_read_beat('0),
        .pvr_hint_taken(1'b0), .pvr_bin_pending(1'b0), .pvr_bin_done(1'b0), .pvr_bin_unretired(1'b0),
        .pvr_mem_pack_next(2'd0), .pvr_mem_pack_prefetch(2'd0), .pvr_mem_ready(1'b0), .pvr_mem_rdata('0), .texture_line('0),
        .pvr_region_line_available(1'b0), .pvr_region_snoop(1'b0), .pvr_region_snoop_line('0),
        .pvr_ta_progress(1'b0), .pvr_ta_next_opb('0), .pvr_ta_itp_current('0), .pvr_reference_tick(1'b0),
        .holly_normal_event('0), .holly_external_level('0), .holly_error_event('0),
        .maple_tx_ready(1'b0), .maple_rx_valid(1'b0), .maple_rx_last(1'b0), .maple_rx_data('0),
        .gd_dmarq(1'b0), .gd_rx_valid(1'b0), .gd_task_ready(ext_mem_ready), .gd_tx_ready(1'b0), .gd_rx_data('0),
        .g2_timeout('0), .g2_hardware_trigger('0), .g2_ready(1'b0), .g2_rdata('0),
        .irq_level('0), .irq_event('0), .nmi(1'b0), .nmi_while_blocked(1'b0),
        .load_we(1'b0), .load_word_addr('0), .load_data('0)
    );

    wire framebuffer_read;
    wire [1:0] framebuffer_read_beat;
    always @(posedge clk) assert (!framebuffer_read)
        else $fatal(1, "unexpected framebuffer prefetch %0d", framebuffer_read_beat);
    wire unused_pending, unused_done, unused_unretired, unused_hint_taken, unused_hint_ar;
    wire [7:0] unused_arlen;
    wire [3:0] unused_mvc_bus;
    wire [255:0] unused_wram_prefix;
    wire [127:0] unused_wram_pixels;
    wire [1:0] unused_wram_source;
    wire [1:0] unused_pack_next, unused_pack_prefetch;
    fes_dreamcast_vram_axi adapter (
        .wram_prefix(unused_wram_prefix), .wram_pixels(unused_wram_pixels),
        .wram_source(unused_wram_source),
        .wram_line(unused_wram_prefix), .wram_overlay(9'd0), .wram_row_ready(axi_wready),
        .mvc_bus(unused_mvc_bus),
        .texture_select(1'b0), .hint_valid(1'b0), .hint_address('0), .bin_select(1'b0),
        .bin_pending(unused_pending), .bin_done(unused_done), .bin_unretired(unused_unretired),
        .hint_taken(unused_hint_taken), .hint_ar(unused_hint_ar), .axi_arlen(unused_arlen),
        .clk, .reset, .memory_ready(1'b1),
        .sys_valid(ext_mem_valid), .sys_ram(ext_work_ram), .sys_flash(1'b0),
        .sys_held(ext_mem_held), .sys_held_addr(ext_mem_held_addr),
        .sys_read_aligned(ext_mem_read_aligned),
        .sys_read_line(ext_mem_read_line), .sys_address(ext_mem_addr[23:0]),
        .sys_full(ext_mem_full), .sys_payload(ext_mem_payload),
        .sys_narrow(ext_mem_narrow), .sys_pair(ext_mem_pair), .sys_first(ext_mem_first), .sys_partner(ext_mem_partner),
        .sys_preview(ext_mem_preview), .sys_bundle(ext_mem_bundle), .sys_victim(ext_mem_victim),
        .sys_mask(ext_mem_wstrb), .sys_wdata(ext_mem_wdata), .sys_ready(ext_mem_ready),
        .sys_line_done(ext_mem_line_done),
        .sys_rvalid(ext_mem_rvalid), .sys_r_last(ext_mem_r_last), .sys_rdata(ext_mem_rdata),
        .axi_araddr, .axi_arvalid, .axi_arready, .axi_rdata, .axi_rresp, .axi_rvalid, .axi_rready, .axi_rlast,
        .axi_awaddr, .axi_awvalid, .axi_awready, .axi_wdata, .axi_wstrb, .axi_wvalid, .axi_wready, .axi_wlast,
        .axi_bvalid, .axi_bready, .axi_bresp, .fault(ram_fault),
        .valid(1'b0), .write(1'b0), .address('0), .mask('0), .wdata('0),
        .pvr_mem_pack_next(unused_pack_next), .pvr_mem_pack_prefetch(unused_pack_prefetch), .pvr_mem_pack_data('0), .pvr_mem_pack_mask('0), .framebuffer_write(1'b0), .framebuffer_read, .framebuffer_read_beat,
        .framebuffer_row_beat('0), .framebuffer_last_lane('0),
        .loader_valid(1'b0), .loader_write(1'b0), .loader_word('0), .loader_mask('0), .loader_wdata('0),
        .wave_valid(1'b0), .wave_write(1'b0), .wave_word('0), .wave_mask('0), .wave_wdata('0)
    );
    /* verilator lint_on PINMISSING */

    // A word-addressed boot ROM and WRAM behind a 256-bit LPDDR beat.
    typedef enum int {DIRECT, MMU_UNCACHED, MMU_CACHED, FIRST_READ_ERROR} scenario_t;
    scenario_t phase;
    int cycle, rd_wait;
    logic beat_in_wram;
    logic [14:2] beat_word;
    logic write_done;
    int wr_ar, scalar_wr_reads, stream_req, stream_beat, stream_last, lanes_pending, lock_reads, lock_writes;
    int pair_count;
    int victim_writes, victim_a_writes, victim_b_writes, full_beats;
`ifdef FES_DC_WRAM_WRITE_GATHER
    localparam bit GATHER = STREAM;
`else
    localparam bit GATHER = 0;
`endif
    logic [31:0] lane_addr;
    logic committed_store_a, fault_injected, lock_pending;
    assign axi_arready = rd_wait == 0 && !axi_rvalid && cycle[1:0] == 2'b10;
    assign axi_awready = !write_done && axi_wvalid;
    assign axi_wready = !write_done && axi_awvalid;
    // Retirement is a one-CPU-clock pulse. Sample both halves of a
    // system clock so a different read latency cannot hide the store.
    always @(posedge cpu_clk) begin
        if (reset) committed_store_a <= 0;
        else if (phase == DIRECT && retired && retired_pc == 32'ha000_000c) begin
            assert (ram['h200>>2] == 32'h4433_2211 && victim_writes == 0)
                else $fatal(1, "initial copyback leaked through");
            committed_store_a <= 1;
        end
    end

    assign axi_bvalid = write_done;
    assign axi_rlast = axi_rvalid;
    always @(posedge clk) begin
        if (reset) begin
            cycle <= 0;
            rd_wait <= 0;
            axi_rvalid <= 0;
            write_done <= 0;
            wr_ar <= 0;
            scalar_wr_reads <= 0;
            stream_req <= 0;
            stream_beat <= 0;
            pair_count <= 0;
            stream_last <= 0;
            lanes_pending <= 0;
            lock_reads <= 0;
            lock_writes <= 0;
            victim_writes <= 0;
            full_beats <= 0;
            victim_a_writes <= 0;
            victim_b_writes <= 0;
            fault_injected <= 0;
            lock_pending <= 0;
            axi_rresp <= 0;
        end else begin
            cycle <= cycle+1;
            if (axi_rvalid && axi_rready)
                axi_rvalid <= 0;
            if (axi_arvalid && axi_arready) begin
                assert (axi_araddr[24:15] inside {10'h100, 10'h200} && axi_araddr[4:0] == 0)
                    else $fatal(1, "read outside the boot ROM or WRAM fixture: %h", axi_araddr);
                beat_in_wram <= axi_araddr[24];
                beat_word <= axi_araddr[14:2];
                rd_wait <= 3+(cycle%3);
                if (axi_araddr[24])
                    wr_ar <= wr_ar + 1;
            end else if (rd_wait != 0) begin
                rd_wait <= rd_wait-1;
                if (rd_wait == 1) begin
                    axi_rvalid <= 1;
                    axi_rresp <= 0;
                    if (phase == FIRST_READ_ERROR && beat_in_wram && !fault_injected) begin
                        axi_rresp <= 2;
                        fault_injected <= 1;
                    end
                    for (int i = 0;i<8;i++)
                        axi_rdata[32*i+:32] <= beat_in_wram ? ram[int'(beat_word)+i] : rom[int'(beat_word)+i];
                end
            end
            if (write_done && axi_bready)
                write_done <= 0;
            if (axi_awvalid && axi_awready && axi_wvalid && axi_wready) begin
                assert (axi_awaddr[24:15] == 10'h200 && axi_awaddr[4:0] == 0 && axi_wlast) else $fatal(1, "non-WRAM or nonword write");
                write_done <= 1;
                if (&axi_wstrb) begin
                    assert (GATHER && axi_awaddr[14:5] == 10'h010)
                        else $fatal(1, "only the dirty capacity victim may be gathered");
                    full_beats <= full_beats + 1;
                end
                for (int i = 0;i<32;i++)
                    if (axi_wstrb[i]) ram[int'(axi_awaddr[14:2])+(i>>2)][8*(i%4)+:8] <= axi_wdata[8*i+:8];
            end
            if (lock_pending)
                assert (system.system_cpu.mem_lock) else $fatal(1, "TAS lock dropped between accepted read/write");
            if (ext_mem_valid && ext_mem_ready && ext_work_ram) begin
                assert (lanes_pending == 0) else $fatal(1, "new request before line release");
                if (ext_mem_read_line && ext_mem_wstrb == 0) begin
                    assert (STREAM && ext_mem_wstrb == 0 && ext_mem_addr[4:0] == 0 && !system.system_cpu.mem_lock)
                        else $fatal(1, "invalid stream request at %h",ext_mem_addr);
                    stream_req <= stream_req+1;
                    lanes_pending <= phase == FIRST_READ_ERROR ? 1 : 8;
                    lane_addr <= ext_mem_addr;
                end else if (ext_mem_wstrb == 0) begin
                    if (phase == FIRST_READ_ERROR)
                        assert (int'(ext_mem_addr[4:2]) == scalar_wr_reads + int'(STREAM))
                            else $fatal(1, "scalar refill did not resume at the next word");
                    scalar_wr_reads <= scalar_wr_reads+1;
                    if (system.system_cpu.mem_lock) begin
                        assert (ext_mem_rmask == 4'b0100) else $fatal(1, "TAS read was not byte lane two");
                        lock_reads <= lock_reads+1;
                        lock_pending <= 1;
                    end
                end else begin
                    assert (ext_mem_read_line == (GATHER && ext_mem_addr[14:5] == 10'h010))
                        else $fatal(1, "unexpected victim marker at %h", ext_mem_addr);
                    assert (ext_mem_bundle == ext_mem_read_line)
                        else $fatal(1, "wrong terminal marker at %h", ext_mem_addr);
                    if (system.system_cpu.mem_lock) begin
                        assert (ext_mem_wstrb == 4'b0100) else $fatal(1, "TAS write was not byte lane two");
                        lock_writes <= lock_writes+1;
                        lock_pending <= 0;
                    end else begin
                        assert (ext_mem_wstrb == 4'hf) else $fatal(1, "victim writeback is not a full word");
                        victim_writes <= victim_writes+(ext_mem_bundle ? 8 : 1);
                        if (ext_mem_bundle) begin
                            assert (ext_mem_addr[4:2] == 7 && victim_a_writes == 0)
                                else $fatal(1, "victim A must arrive once at lane 7");
                            for (int n=0;n<7;n++)
                                assert (ext_mem_victim[32*n+:32] ==
                                        (n==0 ? 32'h4433_6a11 : 32'h4433_2211+32'h0101_0101*n))
                                    else $fatal(1, "wrong bundled victim word %0d", n);
                            assert (ext_mem_wdata == 32'h4433_2211+32'h0101_0101*7)
                                else $fatal(1, "wrong terminal victim word");
                            victim_a_writes <= 8;
                        end else if (ext_mem_addr[14:5] == 10'h010) begin
                            assert (int'(ext_mem_addr[4:2]) == victim_a_writes) else $fatal(1, "victim A write lane order");
                            victim_a_writes <= victim_a_writes+1;
                        end else if (ext_mem_addr[14:5] == 10'h210) begin
                            assert (int'(ext_mem_addr[4:2]) == victim_b_writes) else $fatal(1, "victim B write lane order");
                            victim_b_writes <= victim_b_writes+1;
                        end else $fatal(1, "invalid victim address %h",ext_mem_addr);
                    end
                end
            end
            // A pair carries two adjacent words in one reply. The failed
            // first beat still returns a single word and ends the stream.
            assert (!ext_mem_full || (ext_mem_pair && lanes_pending >= 4 && !lane_addr[3]))
                else $fatal(1, "unexpected four-word reply at %h",lane_addr);
            assert (!ext_mem_pair || (ext_mem_rvalid && lanes_pending >= 2 && !lane_addr[2]))
                else $fatal(1, "unexpected paired reply at %h", lane_addr);
            if (lanes_pending != 0) begin
                int words, pos;
                words = ext_mem_full ? 4 : ext_mem_pair ? 2 : 1;
                pos = int'(lane_addr[14:2]);
                assert (ext_mem_rvalid) else $fatal(1, "gap in continuous board replies");
                if (ext_mem_pair) begin
                    assert (ext_mem_partner == ram[pos+(ext_mem_full ? 2 : 1)])
                        else $fatal(1, "wrong partner word at %h",lane_addr);
                    assert (ext_mem_first == ram[pos]) else $fatal(1, "wrong first word at %h",lane_addr);
                    if (ext_mem_full)
                        assert (ext_mem_payload == {ram[pos+3],ram[pos+1]})
                            else $fatal(1, "wrong additional words at %h",lane_addr);
                    pair_count <= pair_count+(ext_mem_full ? 2 : 1);
                end
                assert (ext_mem_rdata == (phase == FIRST_READ_ERROR ? 32'hffff_ffff : ram[pos+(ext_mem_full ? 2 : words-1)]))
                    else $fatal(1, "wrong stream lane %h",lane_addr);
                assert (ext_mem_r_last == (lanes_pending == words)) else $fatal(1, "early/missing last");
                lanes_pending <= lanes_pending-words;
                lane_addr <= lane_addr+4*words;
                stream_beat <= stream_beat+words;
                if (ext_mem_r_last) stream_last <= stream_last+1;
            end
        end
    end
    task automatic emit(input int addr, input logic [15:0] opcode);
        rom[addr>>2][16*addr[1]+:16]=opcode;
    endtask
    task automatic lit(input int addr, input logic [3:0] regno, input int slot, input logic [31:0] value);
        emit(addr,{4'hd,regno,8'((slot-((addr+4)&~3))>>2)}); rom[slot>>2]=value;
    endtask
    task automatic begin_case;
        repeat (4) @(negedge clk);
        reset = 0;
    endtask
    task automatic stop_case(input logic [31:0] stop_pc);
        for (int n = 0;n<15000;n++) begin
            @(negedge clk);
            if (fault != 0) begin
                assert (fault == 1 && fault_pc == stop_pc && ram_fault == (phase == FIRST_READ_ERROR) && lanes_pending == 0)
                    else $fatal(1, "unexpected terminal fault %d pc %h",fault,fault_pc);
                return;
            end
        end
        $fatal(1,"timeout in phase %0d, retired pc %h",phase,retired_pc);
    endtask
    initial begin
        // Same-index P1 byte stores, dirty evictions, then an uncached alias and TAS.
        phase = DIRECT;
        rom = '{default:32'hfffd_fffd};
        ram = '{default:32'ha5a5_a5a5};
        for (int i = 0;i<8;i++) begin
            ram[('h200>>2)+i]=32'h4433_2211+32'h01010101*i;
            ram[('h4200>>2)+i]=32'h8877_6655+32'h01010101*i;
        end
        lit('h00,1,'h80,32'hff00_001c); // CCR
        lit('h02,2,'h84,32'h105); // IC/OC enabled, P1 copyback
        emit('h04,16'h2122);
        lit('h06,3,'h88,32'h8c00_0201); // A+1
        lit('h08,4,'h8c,32'h8c00_4202); // B+2 same index
        emit('h0a,16'he66a);
        emit('h0c,16'h2360); // MOV.B R6,@R3
        emit('h0e,16'he637);
        emit('h10,16'h2460); // MOV.B R6,@R4; evict dirty A, refill B and merge
        lit('h12,7,'h90,32'h8c00_4200);
        emit('h14,16'h6872); // MOV.L @R7,R8, cached merged word
        lit('h16,9,'h94,32'hac00_4200); // uncached P2 alias
        emit('h18,16'h6a92); // uncached read first writes back dirty B
        lit('h1a,5,'h98,32'hac00_4202);
        emit('h1c,16'h451b); // TAS.B, strictly scalar uncached locked RMW
        emit('h1e,16'h0b29); // MOVT R11
        emit('h20,16'h6c92); // verify locked write
        begin_case();
        stop_case(32'ha000_0022);
        assert (committed_store_a && system.system_cpu.cpu.gpr[8] == 32'h8837_6655 &&
                system.system_cpu.cpu.gpr[10] == 32'h8837_6655 && system.system_cpu.cpu.gpr[11] == 0 &&
                system.system_cpu.cpu.gpr[12] == 32'h88b7_6655 &&
                ram['h200>>2] == 32'h4433_6a11 && ram['h4200>>2] == 32'h88b7_6655 &&
                full_beats == int'(GATHER) && victim_writes == 16 && victim_a_writes == 8 && victim_b_writes == 8 && lock_reads == 1 && lock_writes == 1 &&
                stream_req == (STREAM?2:0) && stream_beat == (STREAM?16:0) && stream_last == (STREAM?2:0) &&
                pair_count == (STREAM?8:0) && scalar_wr_reads == (STREAM?3:19) && wr_ar == 4 && !lock_pending)
            else $fatal(1, "direct A/B/TAS result: A = %h B = %h r8 = %h r10 = %h r11 = %h r12 = %h stream = %0d/%0d wb = %0d a/b = %0d/%0d scalar = %0d lock = %0d/%0d",
                        ram['h200>>2],ram['h4200>>2],system.system_cpu.cpu.gpr[8],system.system_cpu.cpu.gpr[10],
                        system.system_cpu.cpu.gpr[11],system.system_cpu.cpu.gpr[12],stream_req,stream_beat,
                        victim_writes,victim_a_writes,victim_b_writes,scalar_wr_reads,lock_reads,lock_writes);
        for (int i = 1;i<8;i++) begin
            assert (ram[('h200>>2)+i] == 32'h4433_2211+32'h01010101*i) else $fatal(1, "victim A collateral");
            assert (ram[('h4200>>2)+i] == 32'h8877_6655+32'h01010101*i) else $fatal(1, "victim B collateral");
        end
        $display("WRAM full-line AXI write beats=%0d paired replies=%0d",full_beats,pair_count);
        $display("P1 dirty then partial copyback store merge, P2 bypass and TAS PASS stream = %0d CPU-read-requests = %0d physical-AR = %0d",STREAM,stream_req+scalar_wr_reads,wr_ar);
        // Exercise the new eligibility decode with a real UTLB mapping for each C bit.
        for (int cacheable = 0;cacheable<2;cacheable++) begin
            reset = 1;
            phase = (cacheable != 0) ? MMU_CACHED : MMU_UNCACHED;
            rom = '{default:32'hfffd_fffd};
            for (int i = 0;i<8;i++) ram[('h1000>>2)+i]=32'h3665_0010+i;
            lit('h00,1,'h80,32'hff00_001c);
            lit('h02,2,'h84,32'h105);
            emit('h04,16'h2122);
            lit('h06,1,'h88,32'hf600_0100);
            lit('h08,2,'h8c,32'h500);
            emit('h0a,16'h2122);
            lit('h0c,1,'h90,32'hf700_0100);
            lit('h0e,2,'h94,cacheable != 0 ? 32'h0c00_116d : 32'h0c00_1165);
            emit('h10,16'h2122);
            lit('h12,1,'h98,32'hff00_0010);
            emit('h14,16'he201);
            emit('h16,16'h2122); // MMUCR.AT
            lit('h18,7,'h9c,32'h410);
            emit('h1a,16'h6872);
            lit('h1c,7,'ha0,32'h41c);
            emit('h1e,16'h6972);
            // Execute through the ITLB on a different physical line.
            // The virtual PC is outside area 3. Only PTEL.C allows a stream.
            lit('h20,7,'ha4,32'h456);
            emit('h22,16'h472b); // JMP @R7
            emit('h24,16'h0009);
            ram['h1054>>2]=32'hea47_fffd; // MOV #0x47,R10 in the upper half
            ram['h1058>>2]=32'hfffd_fffd;
            begin_case();
            stop_case(32'h458);
            assert (system.system_cpu.cpu.gpr[8] == 32'h3665_0014 && system.system_cpu.cpu.gpr[9] == 32'h3665_0017 &&
                    system.system_cpu.cpu.gpr[10] == 32'h47 &&
                    stream_req == ((STREAM&&cacheable != 0)?2:0) && stream_last == stream_req &&
                    pair_count == stream_req*4 && stream_beat == stream_req*8 && scalar_wr_reads == (cacheable != 0 ? (STREAM?0:16) : 4) &&
                    wr_ar == 2 && victim_writes == 0)
                else $fatal(1, "translated WRAM cacheable = %0d r8 = %h r9 = %h streams = %0d scalar = %0d physical-ar = %0d",
                            cacheable,system.system_cpu.cpu.gpr[8],system.system_cpu.cpu.gpr[9],stream_req,scalar_wr_reads,wr_ar);
            $display("MMU translated cacheable = %0d WRAM PASS stream = %0d CPU-read-requests = %0d physical-AR = %0d",cacheable,STREAM,stream_req+scalar_wr_reads,wr_ar);
        end
        reset = 1;
        // A bad first beat must return the old scalar error word and retry lanes 1-7.
        phase = FIRST_READ_ERROR;
        rom = '{default:32'hfffd_fffd};
        for (int i = 0;i<8;i++) ram[('h600>>2)+i]=32'hcc60_fe00+i;
        lit('h00,1,'h80,32'hff00_001c);
        lit('h02,2,'h84,32'h105);
        emit('h04,16'h2122);
        lit('h06,7,'h88,32'h8c00_061c); // requested critical word is lane 7
        emit('h08,16'h6872);
        lit('h0a,7,'h8c,32'h8c00_0600);
        emit('h0c,16'h6972); // line word zero has the ordinary fault response
        begin_case();
        stop_case(32'ha000_000e);
        assert (pair_count == 0 && fault_injected && wr_ar == 8 && victim_writes == 0 &&
                system.system_cpu.cpu.gpr[8] == 32'hcc60_fe07 &&
                system.system_cpu.cpu.gpr[9] == 32'hffff_ffff &&
                stream_req == (STREAM?1:0) && stream_beat == stream_req &&
                stream_last == stream_req && scalar_wr_reads == (STREAM?7:8))
            else $fatal(1, "failed first beat r8 = %h r9 = %h ar = %0d stream = %0d/%0d scalar = %0d",
                        system.system_cpu.cpu.gpr[8],system.system_cpu.cpu.gpr[9],wr_ar,stream_req,stream_beat,scalar_wr_reads);
        $display("Transient first AXI SLVERR, all-ones lane 0 then scalar real words 1-7 PASS stream = %0d physical-AR = %0d",STREAM,wr_ar);
        $finish;
    end
endmodule
