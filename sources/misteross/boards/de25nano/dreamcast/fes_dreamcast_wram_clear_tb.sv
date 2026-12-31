// Exercise the exact loader and board AXI adapter, using nonzero RAM contents.
module fes_dreamcast_wram_clear_tb;
    localparam logic [31:0] CLR = 32'h434c5221, RUN = 32'h52554e21, WRAM = 32'h57524100;
    localparam int MAIN_WORDS = 1 << 22, WORDS = MAIN_WORDS + (1 << 19);
    bit clk, reset, memory_reset, mem_ready, hold_reply, bad_reply;
    always #5 clk <= !clk;

    logic [31:0] host_address, host_writedata, host_readdata;
    logic [3:0] host_byteenable;
    bit host_read, host_write;
    wire waitrequest, readvalid, running, fault, idle;
    wire loader_valid, loader_write, loader_started, loader_done;
    wire [24:2] loader_word;
    wire [3:0] loader_mask;
    wire [31:0] loader_wdata, loader_rdata;
    fes_dreamcast_loader #(.CLEAR_WAVE(1)) loader (
        .clk, .reset, .memory_reset, .memory_ready(mem_ready), .memory_fault(fault), .memory_idle(idle),
        .host_address, .host_writedata, .host_byteenable, .host_read, .host_write,
        .fb_control('0), .fb_size('0), .fb_address('0), .fb_field(1'b0),
        .host_waitrequest(waitrequest), .host_readdatavalid(readvalid), .host_readdata, .running,
        .memory_valid(loader_valid), .memory_write(loader_write), .memory_word(loader_word),
        .memory_mask(loader_mask), .memory_wdata(loader_wdata), .memory_started(loader_started),
        .memory_done(loader_done), .memory_rdata(loader_rdata)
    );

    wire [24:0] awaddr;
    wire awvalid, wvalid, wlast, bready;
    wire [7:0] awlen;
    wire [255:0] wdata;
    wire [31:0] wstrb;
    bit bvalid, pending_reply;
    bit [1:0] cycle;
    wire allow_write = !cycle[1];
    /* verilator lint_off PINCONNECTEMPTY */
    wire unused_system_last;
    wire framebuffer_read;
    wire [1:0] framebuffer_read_beat;
    always @(posedge clk) assert (!framebuffer_read)
        else $fatal(1, "unexpected framebuffer prefetch %0d", framebuffer_read_beat);
    wire unused_pending, unused_done, unused_unretired, unused_hint_taken, unused_hint_ar;
    wire [7:0] unused_arlen;
    wire [3:0] unused_mvc_bus;
    wire row_inflight, row_retire;
    wire unused_region_offer, unused_texture_offer, unused_pair;
    wire [22:4] unused_region_tag;
    wire [31:0] unused_first, unused_partner;
    always @(posedge clk) assert (!row_inflight && !row_retire);
    wire unused_full;
    wire [63:0] unused_payload;
    wire [255:0] unused_wram_prefix;
    wire [127:0] unused_wram_pixels;
    wire [1:0] unused_wram_source;
    wire [1:0] unused_pack_next, unused_pack_prefetch;
    fes_dreamcast_vram_axi adapter (
        .wram_prefix(unused_wram_prefix), .wram_pixels(unused_wram_pixels),
        .wram_source(unused_wram_source),
        .wram_line(unused_wram_prefix), .wram_overlay(9'd0), .wram_row_ready(allow_write),
        .row_inflight, .row_retire, .region_offer(unused_region_offer),
        .texture_offer(unused_texture_offer), .region_line_tag(unused_region_tag),
        .sys_bundle(1'b0), .sys_victim('0), .sys_preview('0),
        .sys_full(unused_full), .sys_payload(unused_payload),
        .sys_narrow(1'b1), .sys_first(unused_first), .sys_partner(unused_partner), .sys_pair(unused_pair),
        .mvc_bus(unused_mvc_bus),
        .texture_select(1'b0), .hint_valid(1'b0), .hint_address('0), .bin_select(1'b0),
        .bin_pending(unused_pending), .bin_done(unused_done), .bin_unretired(unused_unretired),
        .hint_taken(unused_hint_taken), .hint_ar(unused_hint_ar), .axi_arlen(unused_arlen),
        .sys_held(1'b1), .sys_held_addr('0),
        .sys_read_line(1'b0), .sys_read_aligned(1'b1), .sys_r_last(unused_system_last),
        .clk, .reset(reset || memory_reset), .memory_ready(mem_ready),
        .valid(1'b0), .write(1'b0), .pvr_mem_pack_next(unused_pack_next), .pvr_mem_pack_prefetch(unused_pack_prefetch), .pvr_mem_pack_data('0), .pvr_mem_pack_mask('0), .framebuffer_write(1'b0), .framebuffer_read, .framebuffer_read_beat,
        .framebuffer_row_beat('0),
        .framebuffer_last_lane('0), .address('0), .mask('0), .wdata('0),
        .ready(), .fault, .rdata(loader_rdata), .read_line(), .region_snoop(), .region_snoop_line(),
        .sys_valid(1'b0), .sys_ram(1'b0), .sys_flash(1'b0), .sys_address('0), .sys_mask('0),
        .sys_wdata('0), .sys_ready(), .sys_line_done(), .sys_rvalid(), .sys_rdata(),
        .wave_valid(1'b0), .wave_write(1'b0), .wave_word('0), .wave_mask('0),
        .wave_wdata('0), .wave_ready(), .wave_rdata(),
        .loader_valid, .loader_write, .loader_word, .loader_mask, .loader_wdata, .loader_started,
        .loader_ready(loader_done), .idle,
        .axi_awaddr(awaddr), .axi_araddr(), .axi_awvalid(awvalid), .axi_arvalid(), .axi_wvalid(wvalid),
        .axi_awready(allow_write), .axi_arready(1'b0), .axi_wready(allow_write), .axi_awlen(awlen),
        .axi_wlast(wlast), .axi_wdata(wdata), .axi_wstrb(wstrb), .axi_bvalid(bvalid), .axi_rvalid(1'b0),
        .axi_rlast(1'b0), .axi_bresp({bad_reply, 1'b0}), .axi_rresp('0), .axi_rdata('0),
        .axi_bready(bready), .axi_rready()
    );
    /* verilator lint_on PINCONNECTEMPTY */

    logic [31:0] ram [WORDS];
    int writes;
    always @(posedge clk) begin
        if (reset || memory_reset) begin
            pending_reply <= 0;
            bvalid <= 0;
            writes <= 0;
            cycle <= 0;
        end else begin
            cycle <= cycle + 1'b1;
            if (host_write && !waitrequest && host_address == 8 && host_writedata == CLR &&
                host_byteenable == 15 && !running && idle && mem_ready && !fault)
                writes <= 0;
            if (awvalid && allow_write) begin
                assert (wvalid && wlast && awlen == 0 && !running && !pending_reply && !bvalid);
                assert (writes < WORDS);
                assert (awaddr == (writes < MAIN_WORDS ? {1'b1, writes[21:3], 5'b0} :
                                                         {4'b0110, writes[18:3], 5'b0}));
                assert (wdata == '0 && wstrb == (32'hf << {writes[2:0], 2'b0}));
                ram[writes] <= wdata[{writes[2:0], 5'b0}+:32];
                writes <= writes + 1;
                pending_reply <= 1;
            end
            if (pending_reply && !hold_reply) begin
                bvalid <= 1;
                pending_reply <= 0;
            end
            if (bvalid && bready) bvalid <= 0;
        end
    end

    task automatic command(input logic [31:0] word, input logic [3:0] mask = 15);
        host_address = 8;
        host_writedata = word;
        host_byteenable = mask;
        host_write = 1;
        @(posedge clk); assert (!waitrequest);
        @(negedge clk); host_write = 0;
    endtask

    task automatic status(input logic [31:0] address, expected);
        host_address = address;
        host_read = 1;
        @(posedge clk); assert (!waitrequest);
        @(negedge clk); host_read = 0;
        assert (readvalid && host_readdata == expected)
            else $fatal(1,"loader status %h got %h expected %h", address, host_readdata, expected);
    endtask

    initial begin
        foreach (ram[i]) ram[i] = 32'habcd0000 | 32'(i);
        reset = 1;
        repeat (2) @(negedge clk);
        reset = 0;
        mem_ready = 1;
        command(CLR, 1);
        status(24, WRAM);

        // A bad write response fails the clear and cannot release the guest.
        bad_reply = 1;
        command(CLR);
        status(24, WRAM | 1);
        command(RUN);
        assert (!running);
        repeat (16) @(negedge clk);
        status(24, WRAM | 3);
        command(RUN);
        assert (!running && writes == 1);

        // Drop calibration with a write in flight, then drain the old B.
        reset = 1;
        repeat (2) @(negedge clk);
        reset = 0;
        bad_reply = 0;
        for (int reset_controller = 0; reset_controller <= 1; reset_controller++) begin
            hold_reply = 1;
            command(CLR);
            do @(negedge clk); while (writes == 0);
            mem_ready = 0;
            memory_reset = reset_controller != 0;
            repeat (2) @(negedge clk);
            hold_reply = 0;
            repeat (6) @(negedge clk);
            mem_ready = 1;
            memory_reset = 0;
            status(24, WRAM | 3);
            command(RUN);
            assert (!running);
        end

        command(CLR);
        status(24, WRAM | 1);
        host_address = 32'h00800000;
        host_write = 1;
        repeat (5) begin
            @(posedge clk); assert (waitrequest && !running);
        end
        @(negedge clk); host_write = 0;
        command(RUN);
        assert (!running);
        wait (writes == WORDS);
        @(negedge clk); status(24, WRAM | 1); // The last B has not returned yet.
        repeat (6) @(negedge clk);
        status(24, WRAM | 2);
        status(4, 1);
        foreach (ram[i]) assert (ram[i] == 0) else $fatal(1,"uncleared RAM word %h", i);
        command(RUN);
        status(4, 3);
        command(CLR);
        repeat (6) @(negedge clk);
        assert (running && writes == WORDS);
        $display("PASS loader cleared 16 MiB main + 2 MiB wave RAM under reset, propagated faults and fenced launch");
        $finish;
    end

    initial begin
        repeat (50000000) @(posedge clk);
        $fatal(1, "WRAM clear timed out at word %0d", writes);
    end
endmodule
