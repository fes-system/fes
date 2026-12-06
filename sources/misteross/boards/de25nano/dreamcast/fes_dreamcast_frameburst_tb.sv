// Exercise the board adapter directly, independently backpressuring AW, W and B.
module fes_dreamcast_frameburst_tb;
    bit clk, reset, valid, fb, writing = 1, loader_valid;
    always #5 clk <= !clk;
    logic [31:0][15:0] pixels;
    logic [4:0] last_lane;
    logic [28:0] address;
    wire [3:0] mask = 0;
    wire [31:0] data = 0;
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
    logic sys_ready, sys_rvalid;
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
    fes_dreamcast_vram_axi dut (
        .clk, .reset, .memory_ready(1'b1), .valid, .write(writing),
        .framebuffer_write(fb), .framebuffer_pixels(pixels), .framebuffer_last_lane(last_lane), .address, .mask,
        .wdata(data), .ready, .fault, .rdata(read_data), .read_line,
        .sys_valid, .sys_ram(1'b1), .sys_flash(1'b0), .sys_address,
        .sys_mask, .sys_wdata(32'hff), .sys_ready,
        .sys_rvalid, .sys_rdata(sys_data),
        .wave_valid, .wave_write, .wave_word, .wave_mask, .wave_wdata, .wave_ready, .wave_rdata,
        .loader_valid, .loader_write, .loader_word, .loader_mask(4'b0001),
        .loader_wdata('0), .loader_started, .loader_ready, .idle,
        .axi_awaddr(awaddr), .axi_awlen(awlen), .axi_araddr(araddr), .axi_awvalid(awvalid),
        .axi_arvalid(arvalid), .axi_wvalid(wvalid), .axi_wlast(wlast), .axi_awready(awready),
        .axi_arready(1'b1), .axi_wready(wready), .axi_wdata(wdata), .axi_wstrb(wstrb),
        .axi_bvalid(bvalid), .axi_rvalid(rvalid), .axi_rlast(1'b1), .axi_bresp('0),
        .axi_rresp('0), .axi_rdata(read_beat), .axi_bready(bready), .axi_rready(rready)
    );

    task automatic row(input bit bank, input int first, last);
        address = 29'h05000000 + (bank ? 29'h400000 : 0) + 29'(first*2);
        last_lane = 5'(last);
        for (int x=first; x<=last; x++) pixels[x%32] = 16'hd000 + 16'(x);
        valid = 1;
        fb = 1;
        do @(posedge clk); while (!ready);
        @(negedge clk);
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
            expected = 0;
            for (int i=0; i<8; i++) begin
                int x, lane;
                x = beat*8+i;
                lane = (i/2)*8 + (bank ? 4 : 0) + (i%2)*2;
                if (x >= first && x <= last) begin
                    expected[lane+:2] = 2'b11;
                    assert (wdata[lane*8+:16] == 16'hd000 + 16'(x));
                end
            end
            repeat (2) @(posedge clk);
            assert (wvalid && wstrb == expected && wlast == (beat == hi));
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

    initial begin
        reset = 1;
        repeat (2) @(negedge clk);
        reset = 0;
        // Full row, then an unaligned clipped row crossing a 128-byte AXI group.
        fork
            begin
                row(0,0,31);
                row(1,29,38);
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
                burst(1,29,31,0);
                burst(1,32,38,1);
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
        $display("PASS framebuffer AXI tile bursts, clipped strobes, alias fence and independent channels");
        $finish;
    end
    initial #100000 $fatal(1,"framebuffer burst timeout");
endmodule
