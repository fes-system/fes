// Exercise the board adapter directly, independently backpressuring AW, W and B.
module fes_dreamcast_frameburst_tb;
    logic [1:0] read_response=0;
    bit flash_select;
    logic [31:0] sys_wdata=32'hff;
    bit clk, reset, valid, fb, writing = 1, loader_valid;
    always #5 clk <= !clk;
    logic [31:0][15:0] pixels;
    logic framebuffer_read;
    logic [1:0] framebuffer_read_beat;
    logic [127:0] framebuffer_row_beat;
    logic [1:0] row_prefetches [32];
    int prefetch_count;
    // The queued row presents one synchronous eight-pixel read, not a
    // combinational full-row bus. Retain the old row until final B.
    always @(posedge clk) if (framebuffer_read) begin
        assert (!reset && valid && fb && !ready && (!wvalid || wready));
        assert (prefetch_count < $size(row_prefetches));
        row_prefetches[prefetch_count] <= framebuffer_read_beat;
        prefetch_count <= prefetch_count + 1;
        framebuffer_row_beat <= pixels[{framebuffer_read_beat, 3'b000}+:8];
    end
    logic [4:0] last_lane;
    logic [28:0] address;
    logic [3:0] mask = 0;
    logic [31:0] data = 0;
    logic [3:0] pack_mask = 0;
    wire [3:0] unused_mvc_bus;
    localparam logic [3:0][31:0] PACK_WORD = {32'h12345678,32'h87654321,32'hfeedbaad,32'h01020304};
    bit memory_ready = 1;
    logic [31:0] read_data;
    logic [255:0] read_line;
    localparam logic [255:0] READ_BEAT = {32'd7,32'd6,32'd5,32'd4,32'd3,32'd2,32'd1,32'hcafe1234};
    logic ready, fault, awvalid, wvalid, wlast, bready, arvalid, rready;
    logic [24:0] awaddr, araddr;
    logic [7:0] awlen;
    logic [255:0] wdata;
    logic [31:0] wstrb;
    bit awready, wready, bvalid, rvalid;
    logic loader_started, loader_ready, idle;
    bit sys_valid, loader_write;
    logic sys_ready, sys_rvalid, unused_line_done;
    logic [23:0] sys_address;
    logic [3:0] sys_mask;
    logic [24:2] loader_word;
    logic [31:0] sys_data;
    logic wave_valid, wave_write;
    logic [20:2] wave_word;
    logic [3:0] wave_mask;
    logic [31:0] wave_wdata, wave_rdata;
    logic wave_ready;
    logic [255:0] read_beat = READ_BEAT;
    logic region_snoop;
    logic [17:0] region_snoop_line;
    logic [22:2] region_probe;
    wire [22:4] region_fill_line = address[24] ? address[22:4] : {address[2],address[22:5]};
    logic region_hit, checked;
    logic [31:0] region_word;
    wire walk_hit, walk_known;
    always @(posedge clk)
        assert ({walk_hit, walk_known} == {region_hit, checked});
    fes_holly_region_line region_line(
        .walk_line(region_probe[22:4]), .walk_hit, .walk_known,
        .clk, .reset(reset || !memory_ready), .fill(ready && valid && !writing && !fault),
        .advance(1'b0), .fill_line(region_fill_line), .fill_data(read_line),
        .snoop(region_snoop), .snoop_line(region_snoop_line),
        .read_address(region_probe), .hit(region_hit), .known(checked), .data(region_word)
    );
    bit sys_read_line;
    wire sys_r_last;
    wire unused_pending, unused_done, unused_unretired, unused_hint_taken, unused_hint_ar;
    wire [7:0] unused_arlen;
    wire row_inflight, row_retire;
    wire unused_region_offer, unused_texture_offer, unused_pair;
    wire [22:4] unused_region_tag;
    wire [31:0] unused_first, unused_partner;
    wire unused_full;
    wire [63:0] unused_payload;
    wire [255:0] unused_wram_prefix;
    wire [127:0] unused_wram_pixels;
    wire [1:0] unused_wram_source;
    wire [1:0] unused_pack_next, unused_pack_prefetch;
    fes_dreamcast_vram_axi dut (
        .wram_prefix(unused_wram_prefix), .wram_pixels(unused_wram_pixels),
        .wram_source(unused_wram_source),
        .wram_line(unused_wram_prefix), .wram_overlay(9'd0), .wram_row_ready(wready),
        .row_inflight, .row_retire, .region_offer(unused_region_offer),
        .texture_offer(unused_texture_offer), .region_line_tag(unused_region_tag),
        .sys_bundle(1'b0), .sys_victim('0), .sys_preview('0),
        .sys_full(unused_full), .sys_payload(unused_payload),
        .sys_narrow(1'b1), .sys_first(unused_first), .sys_partner(unused_partner), .sys_pair(unused_pair),
        .texture_select(1'b0), .hint_valid(1'b0), .hint_address('0), .bin_select(1'b0),
        .bin_pending(unused_pending), .bin_done(unused_done), .bin_unretired(unused_unretired),
        .hint_taken(unused_hint_taken), .hint_ar(unused_hint_ar), .axi_arlen(unused_arlen),
        .mvc_bus(unused_mvc_bus),
        .sys_read_line, .sys_r_last,
        .sys_held(1'b1), .sys_held_addr(sys_address),
        .sys_read_aligned(sys_mask == 0 && sys_address[1:0] == 0 && (!sys_read_line || sys_address[4:2] == 0)),
        .region_snoop, .region_snoop_line,
        .clk, .reset, .memory_ready, .valid(valid && !row_inflight), .write(writing),
        .pvr_mem_pack_next(unused_pack_next), .pvr_mem_pack_prefetch(unused_pack_prefetch), .pvr_mem_pack_data(PACK_WORD), .pvr_mem_pack_mask({12'd0,pack_mask}),
        .framebuffer_write(fb), .framebuffer_read, .framebuffer_read_beat, .framebuffer_row_beat,
        .framebuffer_last_lane(last_lane), .address, .mask,
        .wdata(data), .ready, .fault, .rdata(read_data), .read_line,
        .sys_valid, .sys_ram(!flash_select), .sys_flash(flash_select), .sys_address,
        .sys_mask, .sys_wdata, .sys_ready, .sys_line_done(unused_line_done),
        .sys_rvalid, .sys_rdata(sys_data),
        .wave_valid, .wave_write, .wave_word, .wave_mask, .wave_wdata, .wave_ready, .wave_rdata,
        .loader_valid, .loader_write, .loader_word, .loader_mask(4'b0001),
        .loader_wdata('0), .loader_started, .loader_ready, .idle,
        .axi_awaddr(awaddr), .axi_awlen(awlen), .axi_araddr(araddr), .axi_awvalid(awvalid),
        .axi_arvalid(arvalid), .axi_wvalid(wvalid), .axi_wlast(wlast), .axi_awready(awready),
        .axi_arready(1'b1), .axi_wready(wready), .axi_wdata(wdata), .axi_wstrb(wstrb),
        .axi_bvalid(bvalid), .axi_rvalid(rvalid), .axi_rlast(1'b1), .axi_bresp('0),
        .axi_rresp(read_response), .axi_rdata(read_beat), .axi_bready(bready), .axi_rready(rready)
    );

    task automatic flash_set(input logic [23:0] byte_address, input logic [7:0] value);
        flash_select = 1;
        sys_valid = 1;
        sys_address = {byte_address[23:2],2'b0};
        sys_mask = 4'b1 << byte_address[1:0];
        sys_wdata = {24'b0,value} << {byte_address[1:0],3'b0};
    endtask

    task automatic isp_pack(input bit bank, input logic [3:0] lanes);
        @(negedge clk);
        writing = 1;
        fb = 0;
        valid = 1;
        pack_mask = lanes;
        address = 29'h0500010c | (bank ? 29'h400000 : 29'd0);
        do @(posedge clk); while (!awvalid || !wvalid);
        repeat (3) begin
            assert (!ready && !framebuffer_read && awaddr == 25'h200 && awlen == 0 && wlast);
            for (int i=0; i<4; i++) begin
                assert (wstrb[8*i +: 8] == (bank ? { {4{lanes[i]}}, 4'b0} : {4'b0, {4{lanes[i]}}}));
                assert (wdata[64*i +: 64] == {2{PACK_WORD[i]}});
            end
            @(posedge clk);
        end
        @(negedge clk); wready = 1;
        @(posedge clk); assert (wvalid && !ready);
        @(negedge clk); wready = 0; awready = 1;
        @(posedge clk); assert (awvalid && !ready);
        @(negedge clk); awready = 0;
        repeat (4) begin
            @(posedge clk); assert (bready && !ready && !wvalid && !awvalid);
        end
        @(negedge clk); bvalid = 1;
        @(posedge clk); assert (bready && !ready);
        @(negedge clk); bvalid = 0;
        @(posedge clk); assert (ready && !fault);
        @(negedge clk); valid = 0; pack_mask = 0;
    endtask

    task automatic flash_command(input logic [23:0] byte_address, input logic [7:0] value);
        flash_set(byte_address, value);
        do begin
            @(posedge clk); assert (!arvalid && !awvalid && !wvalid);
        end while (!sys_ready);
        @(negedge clk); sys_valid = 0;
    endtask

    task automatic flash_program(input bit failed);
        flash_command(24'h200555,8'haa);
        flash_command(24'h2002aa,8'h55);
        flash_command(24'h200555,8'ha0);
        flash_set(24'h200015,8'h53);
        read_beat[5*32+:32] = 32'h35eb76a0;
        read_response = failed ? 2 : 0;
        do @(posedge clk); while (!arvalid);
        assert (araddr == 25'h0a00000);
        @(negedge clk); rvalid = 1;
        @(posedge clk); assert (rready);
        @(negedge clk); rvalid = 0; read_response = 0;
        if (!failed) begin
            do @(posedge clk); while (!wvalid);
            assert (awvalid && awaddr == 25'h0a00000 && awlen == 0 && wlast &&
                    wstrb == 32'h00200000 && wdata == {8{32'h00005200}});
            @(negedge clk); awready=1; wready=1;
            @(posedge clk);
            @(negedge clk); awready=0; wready=0; bvalid=1;
            @(posedge clk); assert (bready);
            @(negedge clk); bvalid=0;
        end
        do begin
            @(posedge clk); assert (!awvalid && !wvalid && !arvalid);
        end while (!sys_ready);
        assert (fault == failed);
        if (failed) assert (read_line == '1);
        @(negedge clk); sys_valid=0; flash_select=0; sys_mask=0; sys_wdata=32'hff;
    endtask

    always @(posedge clk) begin
        assert (!(dut.line_store && (dut.line_lookup || dut.reply_fetch)));
        if (dut.scrub_write_d) assert (dut.next_set[7] == 0);
        if (dut.scrub_write) begin
            assert (dut.line_store && dut.set_index == dut.scrub_index);
            assert (!dut.cache_ready && !dut.video_hit);
        end
    end

    task automatic row(input bit bank, input int first, last);
        int start_read;
        start_read = prefetch_count;
        address = 29'h05000000 + (bank ? 29'h400000 : 0) + 29'(first*2);
        last_lane = 5'(last);
        for (int x=first; x<=last; x++) pixels[x%32] = 16'hd000 + 16'(x);
        valid = 1;
        fb = 1;
        // Hold the row until the final B. The port can service a
        // different client once both write channels have been accepted.
        do begin
            @(posedge clk);
            assert (!ready && !(row_inflight && framebuffer_read));
        end while (!row_retire);
        assert (row_inflight && bready && bvalid);
        @(negedge clk);
        assert (prefetch_count - start_read == last/8 - first/8 + 1);
        for (int beat=first/8; beat<=last/8; beat++)
            assert (row_prefetches[start_read + beat - first/8] == 2'(beat));
        valid = 0;
    endtask

    task automatic aica_read(input logic [20:2] word_addr, input bit miss, input logic [31:0] expected);
        wave_word = word_addr;
        wave_valid = 1;
        if (miss) begin
            do @(posedge clk); while (!arvalid);
            assert (araddr == {4'b0110, word_addr[20:5], 5'b0});
            @(negedge clk); rvalid = 1;
            @(posedge clk); assert (rready);
            @(negedge clk); rvalid = 0;
        end
        do begin
            @(posedge clk);
            assert (!arvalid && !ready && !sys_ready && !loader_ready)
                else $fatal(1, "Wave read %05x issued an unexpected AXI request or response", word_addr);
        end while (!wave_ready);
        assert (wave_rdata == expected)
            else $fatal(1, "Wave read %05x got %08x, expected %08x", word_addr, wave_rdata, expected);
        @(negedge clk);
        wave_valid = 0;
    endtask

    task automatic aica_write;
        wave_word = 19'h7ffff;
        wave_valid = 1;
        wave_write = 1;
        wave_mask = 4'b0101;
        wave_wdata = 32'ha1b2c3d4;
        awready = 1;
        wready = 1;
        do @(posedge clk); while (!wvalid);
        assert (awvalid && awaddr == 25'h0dfffe0 && awlen == 0 && wlast);
        assert (wstrb == 32'h50000000 && wdata[255:224] == wave_wdata);
        @(negedge clk); bvalid = 1;
        @(posedge clk); assert (bready);
        @(negedge clk); bvalid = 0;
        do @(posedge clk); while (!wave_ready);
        @(negedge clk);
        wave_valid = 0;
        wave_write = 0;
        awready = 0;
        wready = 0;
    endtask

    task automatic aica_loader_write;
        // A held-reset initialization write uses the same physical aperture.
        loader_word = {4'b0110, 19'h7ffff};
        loader_valid = 1;
        loader_write = 1;
        awready = 1;
        wready = 1;
        do @(posedge clk); while (!wvalid);
        assert (awvalid && awaddr == 25'h0dfffe0 && awlen == 0 && wlast);
        assert (wstrb == 32'h10000000);
        @(negedge clk); bvalid = 1;
        @(posedge clk); assert (bready);
        @(negedge clk); bvalid = 0;
        do @(posedge clk); while (!loader_ready);
        @(negedge clk);
        loader_valid = 0;
        loader_write = 0;
        awready = 0;
        wready = 0;
    endtask

    task automatic burst(input bit bank, input int first, last, input bit data_first);
        int lo, hi;
        lo = first / 8;
        hi = last / 8;
        wait (awvalid && wvalid);
        assert (awaddr == 25'(32*lo) && awlen == 8'(hi-lo));
        if (!data_first) begin
            @(negedge clk); awready = 1;
            @(negedge clk); awready = 0;
        end
        for (int beat=lo; beat<=hi; beat++) begin
            logic [31:0] expected;
            logic [255:0] held_data;
            held_data = wdata;
            expected = 0;
            for (int i=0; i<8; i++) begin
                int x, lane;
                x = beat*8+i;
                lane = (i/2)*8 + (bank ? 4 : 0) + (i%2)*2;
                if (x >= first && x <= last) begin
                    expected[lane+:2] = 2'b11;
                    if (mask[0] && x == 29) expected[lane] = 0;
                    if (mask[1] && x == 38) expected[lane+1] = 0;
                    assert (wdata[lane*8+:16] == 16'hd000 + 16'(x));
                end
            end
            repeat (2) begin
                @(posedge clk);
                assert (wvalid && wdata == held_data && wstrb == expected && wlast == (beat == hi));
            end
            @(negedge clk); wready = 1;
            @(negedge clk); wready = 0;
        end
        if (data_first) begin
            assert (awvalid && awaddr == 25'(32*lo) && awlen == 8'(hi-lo));
            awready = 1;
            @(negedge clk); awready = 0;
        end
        repeat (3) begin
            @(posedge clk);
            assert (!ready && !loader_started && !loader_ready && !arvalid);
        end
        @(negedge clk); bvalid = 1;
        @(posedge clk); assert (bready);
        @(negedge clk); bvalid = 0;
    endtask

    task automatic ram_read(input logic [23:0] addr, input bit miss, input logic [31:0] expected);
        sys_address = addr;
        sys_valid = 1;
        if (miss) begin
            do @(posedge clk); while (!arvalid);
            assert (araddr == {1'b1,addr[23:5],5'b0});
            @(negedge clk); rvalid = 1;
            @(posedge clk); assert (rready);
            @(negedge clk); rvalid = 0;
        end
        do begin
            @(posedge clk);
            assert (!arvalid);
        end while (!sys_ready);
        @(negedge clk);
        sys_valid = 0;
        assert (sys_rvalid && sys_data == expected);
    endtask

    task automatic ram_stream(input logic [23:0] addr, input bit miss,
                              input bit error_reply, input int abort_after=0);
        @(negedge clk);
        sys_address = addr;
        sys_valid = 1;
        sys_read_line = 1;
        if (miss) begin
            do @(posedge clk); while (!arvalid);
            assert (araddr == {1'b1,addr[23:5],5'b0} && !sys_ready);
            @(negedge clk);
            rvalid = 1;
            read_response = error_reply ? 2'b10 : 2'b00;
            // The final fill beat acknowledges the request. Lane zero
            // follows on the next clock, just as on a resident hit.
            @(posedge clk); assert (rready && sys_ready && !sys_rvalid);
            @(negedge clk);
            rvalid = 0;
            read_response = 0;
        end else begin
            do begin
                @(posedge clk);
                assert (!arvalid && !sys_rvalid);
            end while (!sys_ready);
            @(negedge clk);
        end
        sys_valid = 0;
        sys_read_line = 0;
        // Pending loader write must not become owner or invalidate the
        // live payload halfway through a correct stream.
        loader_valid = !error_reply;
        loader_write = !error_reply;
        loader_word = {1'b1, addr[23:2]};
        for (int lane=0; lane<(error_reply ? 1 : abort_after != 0 ? abort_after : 8); lane++) begin
            assert (sys_rvalid && !sys_ready && !loader_started && !loader_ready && !awvalid && !arvalid);
            assert (sys_r_last == (lane == 7 || error_reply));
            assert (sys_data == (error_reply ? 32'hffff_ffff : read_beat[lane*32+:32]))
                else $fatal(1,"wrong WRAM stream lane %0d, got %h",lane,sys_data);
            @(negedge clk);
        end
        if (abort_after != 0) begin
            // Abort between actual beats, discard the remaining tag.
            assert (sys_rvalid && !sys_r_last);
            loader_valid = 0;
            loader_write = 0;
            reset = 1;
            repeat (2) @(negedge clk);
            assert (!sys_rvalid && !sys_ready && !arvalid);
            reset = 0;
        end else begin
            assert (!sys_rvalid && idle && (loader_started == !error_reply));
            loader_valid = 0;
            loader_write = 0;
        end
    endtask

    task automatic ram_write(input bit loader);
        sys_address = 24'h104;
        loader_word = 23'h400041;
        sys_mask = 4'b0001;
        loader_write = loader;
        loader_valid = loader;
        sys_valid = !loader;
        awready = 1;
        wready = 1;
        do @(posedge clk); while (!wvalid);
        assert (awvalid && awaddr == 25'h1000100 && wstrb == 32'h10);
        @(negedge clk);
        bvalid = 1;
        @(posedge clk); assert (bready);
        @(negedge clk); bvalid = 0;
        do @(posedge clk); while (!(loader ? loader_ready : sys_ready));
        @(negedge clk);
        loader_valid = 0;
        sys_valid = 0;
        sys_mask = 0;
        loader_write = 0;
        awready = 0;
        wready = 0;
    endtask

    task automatic competing_reads();
        // The system just won the previous turn. Keep a VRAM miss and a
        // cached CPU read pending together. The former goes first, but the
        // latter still wins the next turn with VRAM continuously requesting.
        fb = 0;
        writing = 0;
        address = 29'h04000400;
        sys_address = 24'h104;
        valid = 1;
        sys_valid = 1;
        for (int i=0; i<3; i++) begin
            if (i == 1) begin
                do begin
                    @(posedge clk);
                    assert (!arvalid && !ready && !wave_ready && !loader_ready);
                end while (!sys_ready);
                @(negedge clk);
                assert (sys_rvalid && sys_data == 32'h11223344);
                sys_valid = 0;
            end else if (i == 2) begin
                do begin
                    @(posedge clk);
                    assert (!arvalid && !sys_ready && !wave_ready && !loader_ready);
                end while (!ready);
                assert (read_data == 32'hcafe1234);
                @(negedge clk);
            end else begin
                do begin
                    @(posedge clk);
                    assert (!sys_ready && !wave_ready && !loader_ready);
                end while (!arvalid);
                assert (araddr == 25'h400);
                @(negedge clk); rvalid = 1;
                @(posedge clk); assert (rready);
                @(negedge clk); rvalid = 0;
                do begin
                    @(posedge clk);
                    assert (!sys_ready && !wave_ready && !loader_ready);
                end while (!ready);
                @(negedge clk);
            end
        end
        valid = 0;
    endtask

    task automatic probe_region(input logic [22:2] addr, input bit expect_hit, input logic [31:0] expected);
        region_probe = addr;
        repeat (2) @(negedge clk);
        assert (checked && region_hit == expect_hit && (!expect_hit || region_word == expected))
            else $fatal(1, "region word %h hit %b data %h expected hit %b data %h",
                        addr, region_hit, region_word, expect_hit, expected);
    endtask

    task automatic vram_read(input logic [28:0] addr, input bit miss, input logic [31:0] expected);
        address = addr;
        valid = 1;
        writing = 0;
        fb = 0;
        if (miss) begin
            do @(posedge clk); while (!arvalid);
            assert (araddr == (addr[24] ? {2'b0,addr[21:4],5'b0} : {2'b0,addr[22:5],5'b0}));
            @(negedge clk); rvalid = 1;
            @(posedge clk); assert (rready);
            @(negedge clk); rvalid = 0;
        end
        do begin
            @(posedge clk);
            assert (!arvalid && !loader_ready);
        end while (!ready);
        assert (read_data == expected) else $fatal(1,"VRAM %08x got %08x expected %08x", addr, read_data, expected);
        @(negedge clk); valid = 0;
    endtask

    task automatic vram_byte_write(input bit loader, input bit physical_aperture=0);
        address = physical_aperture ? 29'h04000404 : 29'h05400200;
        loader_word = (23'h400 >> 2) + 1;
        loader_write = loader;
        loader_valid = loader;
        valid = !loader;
        writing = 1;
        fb = 0;
        mask = 1;
        data = 32'h42;
        awready = 1;
        wready = 1;
        do @(posedge clk); while (!wvalid);
        assert (awvalid && awaddr == 25'h400 && wstrb == 32'h10);
        @(negedge clk); bvalid = 1;
        @(posedge clk); assert (bready);
        @(negedge clk); bvalid = 0;
        do @(posedge clk); while (!(loader ? loader_ready : ready));
        @(negedge clk);
        loader_valid = 0;
        loader_write = 0;
        valid = 0;
        writing = 0;
        awready = 0;
        wready = 0;
        mask = 0;
    endtask

    initial begin
        reset = 1;
        repeat (2) @(negedge clk);
        reset = 0;
        // Full row, then an unaligned clipped row crossing a 128-byte AXI group.
        fork
            begin
                row(0,0,31);
                mask = 3; // clip the outside bytes only, across both physical quarters
                row(1,29,38);
                mask = 0;
                // Request the loader while the single-pixel row is already in flight.
                fork
                    row(0,2,2);
                    begin
                        wait (awvalid);
                        @(negedge clk);
                        loader_valid = 1;
                    end
                join
                do @(posedge clk); while (!loader_started);
                do @(posedge clk); while (!arvalid);
                assert (araddr == 0);
                @(negedge clk); rvalid = 1;
                @(posedge clk); assert (rready);
                @(negedge clk); rvalid = 0;
                wait (loader_ready);
                assert (read_line == READ_BEAT);
                assert (read_data == 32'hcafe1234 && !fault);
                @(negedge clk); loader_valid = 0;
            end
            begin
                burst(0,0,31,1);
                burst(1,29,38,0);
                burst(0,2,2,0);
            end
        join
        @(negedge clk); assert (idle);
        ram_read(24'h118, 1, 6);
        for (int i=0; i<8; i++)
            ram_read(24'h100 + 24'(4*i), 0, READ_BEAT[i*32+:32]);
        ram_write(0);
        read_beat[63:32] = 32'haabbccff;
        ram_read(24'h104, 1, 32'haabbccff);
        ram_write(1);
        read_beat[63:32] = 32'h11223344;
        ram_read(24'h104, 1, 32'h11223344);
        wait (dut.cache_ready); @(negedge clk);
        competing_reads();
        $display("PASS independent response routing and fair continuous RAM/VRAM requests");
        aica_read(19'h7ffff, 1, 7);
        aica_read(19'h7fffe, 0, 6);
        aica_read(19'h7fff0, 1, 32'hcafe1234);
        aica_read(19'h7ffff, 0, 7);
        // A wave read hit must not wait for an outstanding main-RAM miss.
        sys_address = 24'h200;
        sys_valid = 1;
        do @(posedge clk); while (!arvalid);
        assert (araddr == 25'h1000200);
        @(negedge clk);
        aica_read(19'h7fff0, 0, 32'hcafe1234);
        rvalid = 1;
        @(posedge clk); assert (rready);
        @(negedge clk); rvalid = 0;
        do @(posedge clk); while (!sys_ready);
        @(negedge clk);
        sys_valid = 0;
        assert (sys_rvalid && sys_data == 32'hcafe1234);
        aica_write();
        read_beat[255:224] = 32'h00b200d4;
        aica_read(19'h7ffff, 1, 32'h00b200d4);
        aica_read(19'h7fffe, 0, 6);
        aica_read(19'h7fff0, 0, 32'hcafe1234);
        aica_loader_write();
        read_beat[255:224] = 32'h00b20000;
        aica_read(19'h7ffff, 1, 32'h00b20000);
        aica_read(19'h7ff7f, 1, 32'h00b20000); // Different tag, same cache index.
        aica_read(19'h7ffff, 1, 32'h00b20000);
        $display("PASS AICA wave RAM aperture, independent hit, replacement and byte-strobed write invalidation");
        ram_read(24'h124, 1, 32'h11223344);
        ram_read(24'h104, 1, 32'h11223344);
        $display("PASS full main-RAM beat reuse, line replacement and CPU/loader write invalidation");
        // The test changes its fake DRAM contents out of band. Recalibrate
        // before starting the independent alias checks with the fresh backing data.
        memory_ready = 0;
        repeat (3) @(negedge clk);
        memory_ready = 1;
        read_beat = READ_BEAT;
        // A write may win the ordinary memory arbiter while the cache clears a
        // completely different slot. Both reads must bypass the old contents.
        vram_byte_write(0);
        vram_read(29'h05000200, 1, 32'hcafe1234);
        vram_read(29'h05000200, 1, 32'hcafe1234);
        vram_byte_write(1);
        fork
            row(1,29,38);
            begin
                burst(1,29,38,0);
            end
        join
        assert (!dut.cache_ready);
        wait (dut.cache_ready);
        @(negedge clk);
        vram_read(29'h05000200, 1, 32'hcafe1234);
        vram_read(29'h05400200, 0, 1);
        vram_read(29'h04000404, 0, 1);
        vram_byte_write(0);
        read_beat[63:32] = 32'h42;
        vram_read(29'h05400200, 1, 32'h42);
        vram_read(29'h05000200, 0, 32'hcafe1234);
        vram_byte_write(1);
        read_beat[63:32] = 0;
        vram_read(29'h04000404, 1, 0);
        vram_read(29'h05000200, 0, 32'hcafe1234);
        memory_ready = 0;
        repeat (3) @(negedge clk);
        memory_ready = 1;
        // Reset again mid-scrub and present the first lookup on the last clear
        // clock. The lookup did not use the RAM and must still miss.
        repeat (27) @(negedge clk);
        reset=1; @(negedge clk); reset=0;
        repeat (2047) @(negedge clk);
        assert (!dut.cache_ready);
        vram_read(29'h04000404, 1, 0);
        assert (dut.cache_ready);
        // The region validity banks can be deeper than the adapter tags.
        // Keep the last-clear-cycle check above, then wait for both caches.
        while (region_line.clearing) begin
            assert (!region_hit);
            @(negedge clk);
        end
        // Lines 8 KiB apart use different slots. Also force direct evictions at a fixed XOR index.
        vram_read(29'h04000420, 1, 32'hcafe1234);
        vram_read(29'h04000404, 0, 0);
        read_beat[31:0] = 32'hf00d1234;
        vram_read(29'h04002420, 1, 32'hf00d1234);
        vram_read(29'h04000420, 0, 32'hcafe1234);
        vram_read(29'h04004400, 1, 32'hf00d1234);
        vram_read(29'h04008460, 1, 32'hf00d1234);
        vram_read(29'h0400c440, 1, 32'hf00d1234);
        vram_read(29'h040104a0, 1, 32'hf00d1234);
        vram_read(29'h04000420, 0, 32'hcafe1234);
        vram_read(29'h04014480, 1, 32'hf00d1234);
        vram_read(29'h04028560, 1, 32'hf00d1234);
        vram_read(29'h04014480, 1, 32'hf00d1234);
        vram_read(29'h04014480, 0, 32'hf00d1234);
        read_beat[31:0] = 32'h12344321;
        vram_read(29'h04000420, 1, 32'h12344321);
        vram_read(29'h04000404, 0, 0);
        // A split row crosses from physical beat 3 to beat 4. Masked writes
        // still change the beat shared by both apertures.
        vram_read(29'h04000060, 1, 32'h12344321);
        vram_read(29'h04000080, 1, 32'h12344321);
        vram_read(29'h040000a0, 1, 32'h12344321);
        fork
            row(1,29,38);
            begin
                burst(1,29,38,0);
            end
        join
        read_beat[31:0] = 32'h01020304;
        vram_read(29'h04000060, 1, 32'h01020304);
        vram_read(29'h04000080, 1, 32'h01020304);
        vram_read(29'h040000a0, 0, 32'h12344321);
        // This beat holds four words in each bank of the linear aperture.
        vram_read(29'h05400040, 0, read_beat[63:32]);
        for (int i=0; i<4; i++) begin
            probe_region(21'h100010 + 21'(i), 1, read_beat[64*i+32+:32]);
            probe_region(21'h000010 + 21'(i), 0, 0);
        end
        // A region-line fill retains only the selected half. The
        // opposite half should hit in the physical-line adapter.
        vram_read(29'h05000040, 0, read_beat[31:0]);
        for (int i=0; i<4; i++) begin
            probe_region(21'h100010 + 21'(i), 0, 0);
            probe_region(21'h000010 + 21'(i), 1, read_beat[64*i+:32]);
        end
        vram_byte_write(0);
        probe_region(21'h000010, 1, read_beat[31:0]);
        fork
            row(1, 29, 38);
            begin
                burst(1,29,38,0);
            end
        join
        probe_region(21'h000010, 0, 0);
        vram_read(29'h05000200, 1, read_beat[31:0]);
        probe_region(21'h000080, 1, read_beat[31:0]);
        vram_byte_write(1);
        probe_region(21'h000080, 0, 0);
        vram_read(29'h05400200, 1, read_beat[63:32]);
        probe_region(21'h100080, 1, read_beat[63:32]);
        vram_byte_write(0, 1);
        probe_region(21'h100080, 0, 0);
        vram_read(29'h05400200, 1, read_beat[63:32]);
        probe_region(21'h100080, 1, read_beat[63:32]);
        vram_byte_write(0);
        probe_region(21'h100080, 0, 0);
        vram_read(29'h05400200, 1, read_beat[63:32]);
        probe_region(21'h100080, 1, read_beat[63:32]);
        memory_ready = 0;
        repeat (2) @(negedge clk);
        assert (!region_hit);
        memory_ready = 1;
        wait (dut.cache_ready);
        @(negedge clk);
        read_beat[31:0] = 32'h12344321;
        vram_read(29'h040000a0, 1, 32'h12344321);
        flash_program(0);
        // Failed AXI read returns ones on both contracts and cannot poison a
        // pre-existing valid slot with the same index.
        read_response = 2;
        vram_read(29'h04014000, 1, 32'hffffffff);
        assert (read_line == '1 && fault);
        read_response = 0;
        vram_read(29'h040000a0, 0, 32'h12344321);
        reset=1; @(negedge clk); reset=0;
        flash_program(1);
        $display("PASS NOR read-modify-write, error response prevents programming");
        $display("PASS reset/recalibration scrub, concurrent stores, full-line read errors and aliasing");
        $display("PASS interleaved video line reuse, opposite aperture, PVR/loader byte stores and memory-ready invalidation");
        $display("PASS framebuffer AXI tile bursts, clipped strobes, alias fence and independent channels");
        // A separate reset keeps these stream/fallback cases independent
        // of the ordinary fault and alias cases above.
        @(negedge clk);
        reset = 1;
        repeat (2) @(negedge clk);
        reset = 0;
        read_beat = READ_BEAT;
        ram_stream(24'hffffe0, 1, 0);
        ram_stream(24'hffffe0, 0, 0);
        ram_stream(24'h000100, 1, 0);
        ram_write(1);
        read_beat[63:32] = 32'h42424343;
        ram_stream(24'h000100, 1, 0);
        ram_stream(24'h000100, 0, 0, 3);
        ram_stream(24'h000100, 1, 0);
        ram_stream(24'h000120, 1, 1);
        assert (fault);
        ram_read(24'h00013c, 1, read_beat[255:224]);
        $display("PASS streamed WRAM miss/hit, last address, deferred loader invalidation, reset drain, and single-word AXI error fallback");

        // Drop a prefetched row while both channels are stalled. Holding
        // valid low through reset matches the flushed row producer. The
        // restarted row must independently fetch quarter one and finish.
        @(negedge clk);
        address = 29'h05000020;
        last_lane = 5'd23;
        pixels = {32{16'hbadd}};
        valid = 1;
        fb = 1;
        writing = 1;
        wait (awvalid && wvalid);
        @(negedge clk);
        assert (!awready && !wready && !ready && awaddr == 25'h40);
        assert (prefetch_count == 14 && row_prefetches[13] == 2'd2);
        reset = 1;
        valid = 0;
        fb = 0;
        @(negedge clk);
        assert (!framebuffer_read && !awvalid && !wvalid && !bready && !ready);
        reset = 0;
        fork
            row(0,8,15);
            burst(0,8,15,0);
        join
        assert (!fault && prefetch_count == 15);
        // At the last group of a 4 KiB page the clipped row must split.
        mask = 0;
        fork
            row(1,1021,1030);
            begin
                burst(1,1021,1023,0);
                burst(1,1024,1030,1);
            end
        join
        assert(!fault && prefetch_count == 17);
        isp_pack(0, 4'b0110);
        isp_pack(1, 4'b1111);
        $display("PASS ISP partial and full beats, both banks, and retirement after B");
        $display("PASS framebuffer synchronous quarter reads, hold/backpressure, split B, and reset/refetch (%0d reads)", prefetch_count);
        $finish;
    end
    // Account only for the extra deterministic region clear above.
    localparam int REGION_ROWS = 1 << 14;
    initial assert (REGION_ROWS == 1 << $bits(region_line.clear_index));
    localparam int EXTRA_CLEAR = REGION_ROWS > 2048 ? REGION_ROWS - 2048 : 0;
    initial #(100000 + 10 * EXTRA_CLEAR) $fatal(1,"framebuffer burst timeout");
endmodule
