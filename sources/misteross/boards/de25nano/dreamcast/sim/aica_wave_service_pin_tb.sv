module aica_wave_service_pin_tb;
    timeunit 1ps; timeprecision 1ps;
    bit clk, sdram_clk, reset = 1, audio_reset = 1;
    always #5000 clk = ~clk;
    initial begin #2000; forever #10000 sdram_clk = ~sdram_clk; end
    bit reg_valid, ddt_ready, device_valid, device_done;
    logic [28:2] reg_address;
    logic [3:0] reg_wstrb;
    logic [31:0] reg_wdata, reg_rdata, device_data, g2_data;
    logic [63:0] ddt_command;
    wire g2_valid, g2_write, g2_last, g2_ready, ddt_valid, device_ready;
    wire [28:0] g2_address;
    wire reg_rvalid;
    wire [3:0] complete, illegal_address, overrun;
    wire [4:0] timeout_event, endpoint_dma_timeout;
    logic [4:0] port_timeout;
    wire pending, retired, muted, reset_ack, initialized, idle;
    bit dma_phase, manual, manual_valid, manual_last, demand_valid, pio;
    logic [28:0] manual_address;
    logic [31:0] manual_data;
    logic [20:2] demand_word;
    bit loader_valid, loader_write;
    logic [20:2] loader_word;
    logic [31:0] loader_data, loader_rdata;
    wire loader_started, loader_done;
    wire ep_valid, ep_write, ep_pio, ep_last, ep_ready, dma_ready, group_route, group_ready, done, pio_rvalid;
    wire [28:0] ep_addr;
    wire [31:0] ep_data, rdata, pio_rdata;
    wire [3:0] ep_mask;
    wire phy_initialized, req_valid, req_ready, req_write, rd_valid, wr_ack, phy_busy;
    wire [22:0] req_addr;
    wire [127:0] req_wdata, rd_data;
    wire [15:0] req_be;
    wire [31:0] violations, refreshes;
    bit saturation;
    logic [4:0] recycle_tick;
    logic [16:0] saturation_line;
    initial saturation_line = 17'h08000;
    int accepted_reads, returned_reads, accepted_bulks, reads_between_bulks;
    int legacy_stall_cycles, bulk_stall_cycles;
    bit phy_stop, held_offer;
    logic [167:0] held_request;
    wire [167:0] request = {req_write, req_addr, req_wdata, req_be};
    localparam logic [28:0] TARGET = 29'h0810000;
    localparam logic [20:2] WAVE = 19'h04000, OTHER = 19'h08000;
    localparam logic [31:0] FIRST = 32'h52a10000, OLD = 32'hbeef1230, SENTINEL = 32'h89abcdef;
    assign g2_ready = !manual && dma_ready;
    assign ep_ready = group_route ? group_ready : done && !demand_valid;
    fes_dreamcast_g2 control(
        .clk,.reset(muted),.reg_valid,.reg_address,.reg_wstrb,.reg_wdata,.reg_selected(),.reg_rvalid,.reg_rdata,
        .hardware_trigger(4'b0),.interrupt_trigger(1'b0),.complete,.illegal_address,.overrun,.timeout_event,
        .ddt_valid,.ddt_ready,.ddt_command,.device_valid,.device_write(1'b1),.device_done,
        .device_ready,.device_data,.device_rdata(),
        .g2_valid,.g2_write,.g2_last,.g2_channel(),.g2_address,.g2_wdata(g2_data),.g2_ready,
        .g2_retire_pending(pending),.g2_retired(retired),.g2_rdata(32'b0),.g2_timeout(endpoint_dma_timeout),.ds_timeout(),.tr_timeout(),.modem_timeout(),.modem_wait());
    fes_dreamcast_peripheral_bus bus (
        .clk,.reset(muted),.mem_valid(pio),.mem_selected(1'b1),
        .mem_address(TARGET[28:2]+27'd7),.mem_rmask(4'hf),.mem_wstrb('0),.mem_wdata('0),
        .mem_ready(),.mem_rvalid(pio_rvalid),.mem_rdata(pio_rdata),.pio_timeout(),
        .dma_valid(manual ? manual_valid : g2_valid),.dma_write(manual || g2_write),
        .dma_last(manual ? manual_last : g2_last),.dma_channel('0),
        .dma_address(manual ? manual_address : g2_address),.dma_wdata(manual ? manual_data : g2_data),
        .dma_ready,.dma_timeout(endpoint_dma_timeout),.port_valid(ep_valid),.port_write(ep_write),
        .port_pio(ep_pio),.port_last(ep_last),.port_channel(),.port_address(ep_addr),.port_mask(ep_mask),
        .port_wdata(ep_data),.port_ready(ep_ready),.port_rdata(rdata),
        .port_retire_pending(pending),.port_retired(retired),.port_timeout
    );
    fes_dreamcast_aica_wave_service service (
        .clk,.sdram_clk,.bridge_reset(reset),.sdram_reset(reset),.audio_reset,
        .combine_enable(1'b1),.g2_valid(ep_valid),.g2_pio(ep_pio),.g2_write(ep_write),.g2_last(ep_last),
        .g2_abort(audio_reset || (|port_timeout)),.g2_address(ep_addr),.g2_mask(ep_mask),.g2_wdata(ep_data),
        .group_route,.group_ready,.external_wave_invalidate(),.g2_retire_pending(pending),.g2_retired(retired),
        .audio_muted(muted),.powered_reset_ack(reset_ack),.look_enable(1'b1),.store_enable(1'b1),
        .valid(demand_valid || (ep_valid && !group_route)),.write(!demand_valid && ep_write),
        .word_address(demand_valid ? demand_word : ep_addr[20:2]),
        .mask(demand_valid ? 4'hf : ep_mask),.wdata(ep_data),.done,.rdata,
        .loader_valid,.loader_write,.loader_word,.loader_mask(4'hf),.loader_data,
        .loader_started,.loader_done,.loader_rdata,.idle,.initialized,.local_voice_ready(),.local_voice_data(),
        .voice_probe('0),.voice_demand('0),.voice_word('0),.voice_slot('0),
        .voice_wanted('0),.voice_playing('0),.voice_begin(saturation && (&recycle_tick)),.voice_save('0),.voice_pos('0),.voice_held('0),
        .voice_cache_write('0),.voice_cache_invalidate('0),.voice_cfg('0),.voice_cfg_slot('0),
        .voice_cfg_low('0),.voice_cfg_mask('0),.voice_cfg_data('0),.dsp_idle_hint('0),.dsp_active_hint('0),
        .dsp_cfg_hint('0),.dsp_bank_hint('0),.dsp_addr_hint('0),.dsp_data_hint('0),
        .dsp_base_hint('0),.dsp_length_hint('0),.dsp_dec_hint('0),.wave_owner(demand_valid ? 2'd0 : 2'd1),
        .wave_voice_owned('0),.arm_store_pending('0),.arm_store_line('0),.g2_store_pending('0),.g2_store_line('0),
        .phy_initialized,.req_valid,.req_write,.req_addr,.req_wdata,.req_be,.req_ready,.rd_valid,.wr_ack,.phy_busy,.rd_data
    );
    fes_sdram_bench #(
        .CLK_PS(20000), .CAS(2), .BURST(8), .CS_COUNT(2), .DE25_PHY(1),
        .T_RCD_PS(22500), .T_RP_PS(22500), .T_RAS_PS(45000),
        .T_RC_PS(67500), .T_RRD_PS(15000), .T_INIT_PS(100000000),
        .M_T_RCD_PS(22500), .M_T_RP_PS(22500), .M_T_RAS_PS(45000),
        .M_T_RC_PS(67500), .M_T_RRD_PS(15000), .M_T_INIT_PS(100000000), .M_INIT_ORDER(2)
    ) board (
        .clk(sdram_clk), .cap_clk(~sdram_clk), .step_clk(sdram_clk),
        .reset(reset), .ready(phy_initialized),
        .req_valid,.req_ready,.req_write,.req_addr({9'b0,req_addr}),.req_wdata,.req_be,
        .rd_valid,.rd_data,.wr_ack,.stop(phy_stop),.busy(phy_busy),.fault('0),.fault_chip('0),.violations,.refreshes,.refresh_allow(1'b1),.refresh_outside(),
        .activates(),.columns(),.pin_cs_n(),.pin_ras_n(),.pin_cas_n(),.pin_we_n(),.pin_dq_oe(),.pin_dqm()
    );
    // Decode the actual chip-facing commands and all eight DQ/DQM cycles.
    // These are pin-model signals, not internal wave-service bookkeeping.
    int pin_lines, pin_words, expected_prefix;
    logic [12:0] active_row[4];
    always @(posedge board.chip_clk) begin
        if (!board.chip_cs_n[0] && {board.p_ras_n,board.p_cas_n,board.p_we_n} == 3'b011)
            active_row[board.p_ba] = board.p_a;
        if (dma_phase) begin
            if ({board.p_ras_n,board.p_cas_n,board.p_we_n} == 3'b100) assert(board.chip_cs_n[1]);
            if (!board.chip_cs_n[0] && {board.p_ras_n,board.p_cas_n,board.p_we_n} == 3'b100) begin
                // 0x10000 maps to bank 0, row 8, column 0 with this pin geometry.
                assert(pin_words == pin_lines*8 && active_row[0] == 13'd8 && board.p_ba == 0 &&
                       board.p_a[9:0] == 10'(pin_lines*8) && board.p_dq_oe);
                pin_lines++;
            end
            if (board.p_dq_oe) begin
                logic [31:0] word_data;
                assert(pin_words < pin_lines*8);
                word_data = FIRST+32'(pin_words/2);
                if (pin_words/2 < expected_prefix) begin
                    assert(board.p_dqm == 2'b00 && board.p_dq == (pin_words%2 == 0 ? word_data[15:0] : word_data[31:16]));
                end else assert(board.p_dqm == 2'b11);
                pin_words++;
            end
        end
    end

    // Force only the synthetic descriptor source, not a handshake, PHY
    // input/output, or result. Periodic empty sample epochs let the normal
    // lookahead allocator recycle slots. Nothing here models a retail title.
    always @(negedge clk) begin
        if (saturation) begin
            force service.look.present = 1'b1;
            force service.look.can_skip = 1'b0;
            force service.look.planned_line = saturation_line;
        end else begin
            release service.look.present;
            release service.look.can_skip;
            release service.look.planned_line;
        end
    end
    always @(posedge clk) begin
        recycle_tick <= recycle_tick+1'b1;
        if (saturation && service.look.queued) saturation_line <= saturation_line+1'b1;
    end
    always @(posedge sdram_clk) begin
        if (reset) held_offer <= 0;
        else begin
            if (held_offer)
                assert(req_valid && request === held_request)
                    else $fatal(1,"withdrawn or changed stalled SDRAM request");
            held_offer <= req_valid && !req_ready;
            if (req_valid && !req_ready) held_request <= request;
        end
        if (saturation) begin
            if (req_valid && req_ready) begin
                if (req_write) accepted_bulks <= accepted_bulks+1;
                else begin
                    accepted_reads <= accepted_reads+1;
                    if (accepted_bulks == 1) reads_between_bulks <= reads_between_bulks+1;
                end
            end
            if (req_valid && !req_ready) begin
                if (req_write) bulk_stall_cycles <= bulk_stall_cycles+1;
                else legacy_stall_cycles <= legacy_stall_cycles+1;
            end
            if (rd_valid) returned_reads <= returned_reads+1;
        end
    end

    int acks, completions, faults, retire_edges, pios;
    always @(posedge clk) if (!reset) begin
        if ((manual ? manual_valid : g2_valid) && dma_ready) acks++;
        if (|complete) begin
            assert(retire_edges == 1) else $fatal(1, "completion before physical retirement");
            completions++;
        end
        if (retired) begin
            assert(pin_words == 16);
            retire_edges++;
        end
        if (|timeout_event) begin
            assert(timeout_event == 5'b00100);
            faults++;
        end
        if (pio_rvalid) begin
            assert(pio && retire_edges == 1 && pio_rdata == FIRST+7);
            pios++;
        end
        assert(violations == 0 && illegal_address == 0 && overrun == 0);
        if (pending) assert(!(|complete) && !ddt_valid);
    end

    // Loader accesses the independent SDRAM model through the physical bridge.
    // Read back under quiesce to check the final ARAM image, including unmodified suffix words.
    task automatic loader(input bit wr, input logic [20:2] word_addr, input logic [31:0] expected);
        @(negedge clk);
        loader_valid = 1; loader_write = wr; loader_word = word_addr; loader_data = expected;
        do @(posedge clk); while (!loader_started);
        @(negedge clk); loader_valid = 0;
        do @(posedge clk); while (!loader_done);
        if (!wr)
            assert(loader_rdata == expected) else $fatal(1, "ARAM %h got %h expected %h", word_addr, loader_rdata, expected);
    endtask

    task automatic beat(input int index);
        manual_address = TARGET+29'(index*4); manual_data = FIRST+32'(index);
        manual_valid = 1; manual_last = index == 7;
        do @(posedge clk); while (!dma_ready);
        @(negedge clk); manual_valid = 0;
    endtask

    task automatic race;
        manual = 1;
        for (int i=0; i<4; i++) beat(i);
        demand_word = WAVE+19'd4; demand_valid = 1;
        repeat (8) begin
            @(posedge clk);
            assert(!done) else $fatal(1, "unpublished second-half demand completed");
        end
        @(negedge clk);
        fork
            beat(4);
            begin
                do @(posedge clk); while (!done);
                assert(rdata == FIRST+4) else $fatal(1, "second-half demand returned %h", rdata);
                // No bubble: any old DIRECT completion can satisfy this demand incorrectly.
                @(negedge clk); demand_word = OTHER;
                do @(posedge clk); while (!done);
                assert(rdata == SENTINEL) else $fatal(1, "unrelated demand returned stale %h", rdata);
                @(negedge clk); demand_valid = 0;
            end
        join
        for (int i=5; i<8; i++) beat(i);
        wait(idle);
        assert(acks == 8 && retire_edges == 1);
    endtask
    task automatic wr(input logic [28:2] address,input logic [31:0] value);
        @(negedge clk); reg_address=address; reg_valid=1; reg_wstrb=15; reg_wdata=value;
        @(negedge clk);reg_valid=0;
    endtask
    task automatic read_reg(input logic [28:2] address, input logic [31:0] expected);
        @(negedge clk); reg_address=address; reg_valid=1; reg_wstrb=0;
        @(negedge clk); reg_valid=0;
        assert(reg_rvalid && reg_rdata==expected) else $fatal(1,"G2 read %h: got %h expected %h",address,reg_rdata,expected);
    endtask
    task automatic launch;
        wr(27'h017de2f,32'h4659007f);
        wr(27'h017de00,{3'b0,TARGET});
        wr(27'h017de01,32'h0c300020); wr(27'h017de02,32'h80000020);
        wr(27'h017de04,0); wr(27'h017de05,1); wr(27'h017de06,1);
        wait(ddt_valid); @(negedge clk);
        assert(ddt_command[28:0]==29'h0c300020);
        ddt_ready=1; @(negedge clk); ddt_ready=0;
        for(int i=0;i<8;i++) begin
            assert(device_ready);
            device_valid=1; device_data=FIRST+32'(i); @(negedge clk);
        end
        device_valid=0; device_done=1; @(negedge clk); device_done=0;
    endtask

    string scenario;
    int prefix;
    initial begin
        if (!$value$plusargs("scenario=%s",scenario)) $fatal(1,"missing scenario");
        expected_prefix = (scenario == "reset-prefix" || scenario == "timeout-prefix") ? 3 : 8;
        repeat (8) @(negedge clk); reset = 0;
        wait(initialized);
        for (int i=0;i<8;i++) loader(1,WAVE+19'(i),OLD+32'(i));
        loader(1,OTHER,SENTINEL);
        @(negedge clk); audio_reset = 0;
        wait(!muted); @(negedge clk); dma_phase=1;
        if (scenario == "race") begin
            race(); prefix = 8;
        end else begin
            if (scenario == "saturation" || scenario == "saturation-reset") begin
                saturation = 1;
                wait(accepted_reads >= 16); @(negedge clk);
            end
            launch();
            if (scenario == "saturation") begin
                int start_reads, start_returns;
                wait(acks == 8); @(negedge clk);
                start_reads = accepted_reads;
                start_returns = returned_reads;
                // Fixed observation window for this 100/50 MHz pin model,
                // not an asserted latency bound under arbitrary PHY stalls.
                repeat (3000) @(negedge clk);
                $display("Saturation read accepts=%0d returns=%0d BL8=%0d completions=%0d",
                         accepted_reads-start_reads, returned_reads-start_returns, pin_lines, completions);
                assert(accepted_reads-start_reads > 100 && returned_reads-start_returns > 100);
                assert(completions == 1 && retire_edges == 1 && faults == 0 &&
                       pin_lines == 2 && pin_words == 16)
                    else $fatal(1,"grouped writes starved during sustained lookahead traffic");
                $display("Saturation legacy stall cycles=%0d reads between bulk handshakes=%0d",
                         legacy_stall_cycles, reads_between_bulks);
                assert(legacy_stall_cycles > 0 && accepted_bulks == 2 && reads_between_bulks == 64);
                saturation = 0;
                prefix = 8;
            end else if (scenario == "saturation-reset") begin
                wait(acks == 8); @(negedge clk);
                // The idle controller normally accepts bulk immediately.
                // Use its real stop input to stall the first bulk offer.
                wait(req_valid && req_write); @(negedge sdram_clk);
                assert(req_valid && req_write && req_ready);
                phy_stop = 1;
                wait(bulk_stall_cycles >= 4); @(negedge clk);
                assert(completions == 0 && retire_edges == 0 && pin_lines == 0);
                audio_reset = 1;
                repeat (5) @(negedge sdram_clk);
                assert(!reset_ack && req_valid && req_write && !req_ready);
                phy_stop = 0;
                wait(reset_ack); @(negedge clk);
                assert(acks == 8 && completions == 0 && retire_edges == 1 && faults == 0 &&
                       accepted_bulks == 2 && pin_lines == 2 && pin_words == 16 &&
                       legacy_stall_cycles > 0 && bulk_stall_cycles >= 8)
                    else $fatal(1,"reset drain ACK=%0d completion=%0d retire=%0d faults=%0d bulk=%0d BL8=%0d pin beats=%0d legacy stalls=%0d bulk stalls=%0d",
                                acks, completions, retire_edges, faults, accepted_bulks, pin_lines,
                                pin_words, legacy_stall_cycles, bulk_stall_cycles);
                $display("Saturation reset legacy stall cycles=%0d bulk stall cycles=%0d",
                         legacy_stall_cycles, bulk_stall_cycles);
                saturation = 0;
                prefix = 8;
            end else if (scenario == "normal") begin
                wait(acks == 3); @(negedge clk); pio = 1;
                wait(acks == 8);
                read_reg(27'h017de06,1);
                read_reg(27'h017de32,0);
                assert(retire_edges == 0 && completions == 0);
                wait(pios == 1); @(negedge clk); pio = 0;
                wait(completions == 1); @(negedge clk);
                read_reg(27'h017de06,0);
                read_reg(27'h017de32,32);
                prefix = 8;
                assert(faults == 0 && acks == 8 && pios == 1 && retire_edges == 1);
            end else begin
                prefix = expected_prefix;
                wait(acks == prefix);
                if (scenario == "reset-pin" || scenario == "timeout-pin") wait(pin_words == 9);
                @(negedge clk);
                assert(completions == 0 && retire_edges == 0);
                if (scenario == "reset-prefix" || scenario == "reset-last" || scenario == "reset-pin") begin
                    audio_reset = 1;
                    wait(reset_ack); @(negedge clk);
                    assert(faults == 0);
                end else if (scenario == "timeout-prefix" || scenario == "timeout-last" || scenario == "timeout-pin") begin
                    port_timeout = 5'b00100;
                    @(negedge clk); port_timeout = 0;
                    wait(idle); @(negedge clk);
                    assert(faults == 1);
                end else $fatal(1,"unknown scenario %s",scenario);
                assert(acks == prefix && completions == 0 && !ddt_valid);
            end
        end
        @(negedge clk); audio_reset = 1;
        wait(reset_ack); @(negedge clk); dma_phase=0;
        assert(pin_lines == (prefix+3)/4 && pin_words == pin_lines*8);
        for (int i=0;i<8;i++) loader(0,WAVE+19'(i),(i<prefix ? FIRST : OLD)+32'(i));
        loader(0,OTHER,SENTINEL);
        $display("PASS %s acknowledged=%0d completion=%0d fault=%0d PIO=%0d BL8=%0d; ARAM prefix and untouched suffix",scenario,acks,completions,faults,pios,pin_lines);
        $finish;
    end
    initial begin #300000000; $fatal(1,"scenario stalled: %s (%0d ACK)",scenario,acks); end
endmodule
