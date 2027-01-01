// Check the guest-visible words and both directions of additional OPB allocation.
module fes_holly_bin_tb;
    logic [7:0] opb_external_write_pages=0;
    logic clk, reset=1, init=0, continuation=0;
    initial begin
        clk = 0;
        forever #5 clk = !clk;
    end
    logic [22:0] ol_base='h1020, ol_limit, isp_base='h400, isp_limit='hfff, opb_init='h1800;
    logic [5:0] clip_x=0, clip_y=0;
    logic [20:0] alloc;
    logic strip_valid=0, textured=0, shadow=0;
    logic [2:0] list=0, read_vertex, read_field;
    logic [3:0] strip_size=3;
    logic [31:0] isp='hc0000000,tsp='h20800000,tcw=0,vertex_word;
    logic [7:0][15:0] vx='0,vy='0;
    logic [7:0] finite_vertex='1;
    logic [1:0] user_clip_mode=0;
    logic [5:0] user_xmin=0,user_xmax=0;
    logic [3:0] user_ymin=0,user_ymax=0;
    logic strip_ready,idle,fault,progress,valid,write,ready;
    logic [23:0] itp,next_opb;
    logic [22:0] address, modifier_record_address;
    logic parameter_write_port, modifier_record_valid;
    logic [31:0] wdata,rdata;
    logic [31:0] ram[2048];
    int cycles, opb_reads, forwarded;
    int fast_accepts, fast_stalls, link_hits;
    logic stall=0;
    logic edit=0;
    logic [10:0] edited_word;
    logic [31:0] edit_data;
    assign ready=!stall && cycles%4!=0;
    assign rdata=valid && !write ? ram[address[12:2]] : 32'hdeadbeef;
    wire local_walk = dut.state == dut.WALK && dut.resumed;
    logic [2:0] vertex_q;
    always_ff @(posedge clk) vertex_q <= read_vertex;
    assign vertex_word=32'h12340000 | (32'(vertex_q)<<8) | 32'(read_field);
    wire unused_fields = &{1'b0,progress,address};
    always_ff @(posedge clk) begin
        if (reset)
            cycles <= 0;
        else begin
            cycles <= cycles+1;
            assert (cycles<20000);
        end
        if (valid && ready && !write) opb_reads <= opb_reads + 1;
        if (local_walk) begin
            // The marker is local. Only a safe, non-link slot may issue
            // the object write while WALK consumes that marker.
            assert (!valid || (write && opb_append && address == dut.slot[22:0]));
            if (!reset && !init && !continuation && dut.safe_to_resume) begin
                if (dut.slot_index + 5'd1 == dut.block_bytes[6:2]) begin
                    assert (!valid && !opb_append);
                    link_hits <= link_hits + 1;
                end else begin
                    assert (valid && write && opb_append && !parameter_write_port);
                    if (ready) fast_accepts <= fast_accepts + 1;
                    else fast_stalls <= fast_stalls + 1;
                end
                assert (ram[address[12:2]] == 32'hf0000000)
                    else $fatal(1,"Missing committed OPB marker at %h",address);
                forwarded <= forwarded + 1;
            end else assert (!valid && !opb_append);
        end
        if (valid && ready && write) begin
            // The test scenes keep the ISP and object list ranges disjoint.
            assert (parameter_write_port == (address >= isp_base && address <= isp_limit));
            ram[address[12:2]] <= wdata;
        end
        if (edit) ram[edited_word] <= edit_data;
    end
    wire unused_parameter_tail;
    wire opb_append;
    fes_holly_bin dut (.vx(vx[vertex_q]), .vy(vy[vertex_q]),
        .finite_vertex(finite_vertex[vertex_q]), .write_fence(1'b0), .early_release(1'b0), .opb_append,
        .parameter_tail(unused_parameter_tail), .*);
    task automatic submit;
        logic [22:0] record_start;
        record_start=itp[22:0];
        strip_valid=1;
        do @(negedge clk); while (!strip_ready && !fault);
        assert (modifier_record_valid == (strip_ready && list==1 && strip_size==3));
        if (modifier_record_valid) assert (modifier_record_address==record_start);
        strip_valid=0;
        @(negedge clk);
    endtask
    task automatic exercise(input bit descending);
        int extra;
        ol_base='h1020;
        alloc=descending ? 'h100001 : 1;
        ol_limit=descending ? 'h1400 : 'h1fff;
        init=1;
        @(negedge clk);
        init=0;
        do @(negedge clk); while (!idle);
        assert (ram['h408]=='hf0000000);
        for (int i=0;i<9;i++) begin
            submit();
            assert (!fault && itp==24'('h400+(i+1)*60));
            assert (ram['h100+i*15]==isp && ram['h101+i*15]==tsp &&
                    ram['h102+i*15]==tcw && ram['h10e+i*15]=='h12340203);
        end
        extra=descending ? 'h17e0 : 'h1800;
        assert (ram['h40e]==(32'h40200000 | ('h100+6*15)));
        assert (ram['h40f]==(32'he0000000 | extra));
        assert (ram[extra/4]==(32'h40200000 | ('h100+7*15)));
        assert (ram[extra/4+1]==(32'h40200000 | ('h100+8*15)));
        assert (ram[extra/4+2]=='hf0000000);
        assert (next_opb==(descending ? 24'h17e0 : 24'h1820));
        ol_base='h1200;
        continuation=1;
        @(negedge clk);
        continuation=0;
        do @(negedge clk); while (!idle);
        submit();
        assert (ram['h480]==(32'h40200000 | ('h100+9*15)));
        assert (itp=='h658 && ram['h481]=='hf0000000);
    endtask
    task automatic exercise_clip(input logic [1:0] mode);
        clip_x=1;
        clip_y=1;
        ol_base='h1020;
        ol_limit='h1fff;
        alloc=1;
        user_xmin=1;
        user_xmax=1;
        user_ymin=0;
        user_ymax=0;
        user_clip_mode=mode;
        vx[1]=16'd1024;
        vy[2]=16'd1024;
        init=1;
        @(negedge clk);
        init=0;
        do @(negedge clk); while (!idle);
        submit();
        assert (!fault);
        for (int tile=0;tile<4;tile++) begin
            bit include_tile;
            include_tile = mode == 0 || (mode == 2 ? tile == 1 : tile != 1);
            assert (ram['h408+tile*8] == (include_tile ? 32'h40200100 : 32'hf0000000))
                else $fatal(1, "Clip mode %0d tile %0d include=%0d OPB=%h", mode, tile,
                            include_tile, ram['h408+tile*8]);
        end
    endtask
    task automatic exercise_geometry();
        clip_x=0;
        clip_y=0;
        ol_base='h1020;
        ol_limit='h1fff;
        alloc=1;
        user_clip_mode=0;
        strip_size=4;
        finite_vertex=8'b11111110;
        init=1;
        @(negedge clk);
        init=0;
        do @(negedge clk); while (!idle);
        submit();
        // The non-finite vertex excludes only triangle 0, not the strip.
        assert (!fault && ram['h408]==32'h20200100);
        list=1;
        strip_size=3;
        finite_vertex='1;
        alloc='h10;
        init=1;
        @(negedge clk);
        init=0;
        do @(negedge clk); while (!idle);
        submit();
        assert (!fault && ram['h408]==32'h80000100 && itp=='h428);
        assert (ram['h100]==isp && ram['h101]=='h12340000 && ram['h109]=='h12340202);
    endtask
    task automatic exercise_bounded_strip(input int geometry);
        int started;
        clip_x=5;
        clip_y=4;
        ol_base='h1020;
        ol_limit='h1fff;
        alloc=1;
        strip_size=3;
        list=0;
        case (geometry)
            // Two adjacent tiles with a nonzero row and column origin.
            0: begin
                vx[0]=16'd2056; vx[1]=16'd2568; vx[2]=16'd2056;
                vy[0]=16'd1544; vy[1]=16'd1552; vy[2]=16'd1560;
            end
            // Negative X clamps to zero, but X=512 is still before the
            // first pixel center of tile 1 and must not append to its OPB.
            1: begin
                vx[0]=16'hfff8; vx[1]=16'd512; vx[2]=16'd8;
                vy[0]=16'd8; vy[1]=16'd16; vy[2]=16'd24;
            end
            // A strip wholly past the right edge still writes ISP words.
            default: begin
                vx[0]=16'd3080; vx[1]=16'd3100; vx[2]=16'd3120;
                vy[0]=16'd8; vy[1]=16'd16; vy[2]=16'd24;
            end
        endcase
        init=1;
        @(negedge clk);
        init=0;
        do @(negedge clk); while (!idle);
        started=cycles;
        submit();
        assert (!fault && itp=='h43c && cycles-started<45);
        for (int tile=0;tile<30;tile++) begin
            bit in_bounds;
            in_bounds = (geometry==0 && tile inside {22,23}) || (geometry==1 && tile==0);
            assert (ram['h408+tile*8] == (in_bounds ? 32'h40200100 : 32'hf0000000));
            if (in_bounds) assert (ram['h409+tile*8] == 32'hf0000000);
        end
    endtask
    task automatic init_owned;
        isp_base='h400; isp_limit='hfff; clip_y=0; strip_size=3;
        list=0; user_clip_mode=0; textured=0; shadow=0;
        vx='0; vy='0; vx[1]=16'd160; vy[2]=16'd160; finite_vertex='1;
        init=1;
        @(negedge clk);
        init=0;
        do @(negedge clk); while (!idle);
        repeat (2048) @(negedge clk);
    endtask
    task automatic check_list_limit(input bit descending);
        // Seven entries fill the first tile. The next two strips also
        // touch a second tile, which still has space for both pointers.
        clip_x=1; alloc=descending ? 'h100001 : 1;
        ol_base='h101020;
        // A descending limit inside the initial blocks aliases tile 1.
        // Overwriting that word on the second overflow loses its first strip.
        ol_limit=descending ? 'h101040 : 'h101600;
        opb_init=descending ? ol_base : 'h101800;
        init_owned();
        for (int i=0;i<7;i++) submit();
        assert (ram['h40f]=='hf0000000 && dut.trusted);
        vx[1]=16'd768;
        repeat (2) begin
            submit();
            assert (!fault && next_opb=={1'b0,opb_init});
        end
        if (descending) begin
            assert (ram['h40f]=='hf0000000);
        end else begin
            assert (!dut.trusted);
            assert (ram['h40f]=='he0101600 && ram['h580]=='hf0000000);
        end
        assert (ram['h410]==(32'h40200000 | ('h100+7*15)));
        assert (ram['h411]==(32'h40200000 | ('h100+8*15)));
        assert (ram['h412]=='hf0000000);
    endtask
    task automatic check_external_edit(input bit descending);
        int initial_reads, initial_forwards, extra;
        ol_base='h101020; opb_init=descending ? 'h101000 : 'h101800;
        ol_limit=descending ? 'h100800 : 'h101fff;
        extra=descending ? 'h100fe0 : 'h101800;
        clip_x=0; alloc=descending ? 'h100001 : 1;
        init_owned();
        initial_reads=opb_reads;
        initial_forwards=forwarded;
        for (int i=0;i<9;i++) submit();
        // Nine hits include the initial marker, the link slot and the new overflow block.
        assert (opb_reads-initial_reads==0 && forwarded-initial_forwards==9)
            else $fatal(1,"OPB descending=%b reads=%0d forwards=%0d",descending,
                        opb_reads-initial_reads,forwarded-initial_forwards);
        assert (ram['h40f]==(32'he0000000 | extra) && ram[extra[12:2]+2]==32'hf0000000);
        // An unrelated framebuffer page is safe. Shorten this chain at
        // lookup or on the local read edge without editing its old tail.
        opb_external_write_pages=8'h80;
        @(negedge clk); opb_external_write_pages=0;
        assert (dut.trusted);
        strip_valid=1;
        // With the row already probed, this three-vertex strip resolves
        // the cached marker in MASK. Stop if the probe ever misses it.
        do begin
            @(negedge clk);
            assert (!strip_ready && !fault);
        end while (!(descending ? dut.state == dut.MASK : local_walk));
        if (descending) begin
            assert (dut.probe_live && dut.cached.live && dut.cached.tag == dut.tail_tag);
        end
        edit=1; edited_word='h409; edit_data=32'hf0000000;
        opb_external_write_pages=8'h02;
        @(negedge clk); edit=0; opb_external_write_pages=0;
        assert (valid && !write && address==ol_base);
        do @(negedge clk); while (!strip_ready);
        strip_valid=0;
        @(negedge clk);
        assert (!dut.trusted && ram['h409]==(32'h40200000 | ('h100+9*15)));
        assert (ram['h40a]==32'hf0000000 && ram[extra[12:2]+2]==32'hf0000000);
        assert (opb_reads-initial_reads==2) else $fatal(1,"Foreign edit read %0d",opb_reads-initial_reads);
        submit();
        assert (forwarded-initial_forwards==9 && ram['h40b]==32'hf0000000);
        continuation=1; @(negedge clk); continuation=0;
        do @(negedge clk); while (!idle);
        assert (!dut.trusted);
    endtask
    task automatic check_tail_reset;
        int initial_reads, initial_forwards;
        ol_base='h101020; opb_init='h101800; ol_limit='h101fff;
        clip_x=0; alloc=1;
        init_owned();
        submit();
        initial_forwards=forwarded;
        strip_valid=1;
        do @(negedge clk); while (!local_walk);
        reset=1; strip_valid=0;
        @(negedge clk); reset=0;
        assert (idle && !dut.trusted && forwarded==initial_forwards && ram['h409]=='hf0000000);
        init_owned();
        initial_reads=opb_reads;
        submit();
        assert (opb_reads-initial_reads==0 && forwarded==initial_forwards+1);
        initial_forwards=forwarded;
        // The local hit can offer its append straight away. With READY
        // held low, the append must wait and the RAM must retain the marker.
        strip_valid=1;
        do @(negedge clk); while (!local_walk);
        stall=1;
        repeat (3) @(negedge clk);
        assert (forwarded==initial_forwards+1 && valid && write && address==ol_base+4);
        assert (ram['h409]==32'hf0000000);
        stall=0;
        do @(negedge clk); while (dut.state != dut.TERMINATE);
        stall=1;
        repeat (3) @(negedge clk);
        assert (!dut.write_tail && valid && write && address==ol_base+8);
        opb_external_write_pages=8'h02; stall=0;
        @(negedge clk); opb_external_write_pages=0;
        do @(negedge clk); while (!strip_ready);
        strip_valid=0;
        @(negedge clk);
        assert (!dut.trusted);
        initial_reads=opb_reads;
        submit();
        assert (opb_reads-initial_reads==3 && forwarded==initial_forwards+1);
    endtask
    task automatic check_missed_tail;
        int initial_reads, initial_forwards;
        reset=1; @(negedge clk); reset=0;
        ol_base='h101020; opb_init='h101800; ol_limit='h101fff;
        clip_x=0; alloc=1;
        init_owned();
        init=1; @(negedge clk); init=0;
        do @(negedge clk); while (!idle);
        initial_reads=opb_reads;
        initial_forwards=forwarded;
        submit();
        assert (dut.missed_tail && dut.clearing_tails && dut.trusted);
        repeat (2048) @(negedge clk);
        submit(); submit();
        assert (opb_reads-initial_reads==3 && forwarded==initial_forwards+1 &&
                ram['h40b]==32'hf0000000);
    endtask
    task automatic check_tail_collision;
        int initial_reads;
        // Tile columns 0 and 32 map to the same entry but have different tags.
        ol_base='h101020; opb_init='h101800; ol_limit='h101fff;
        clip_x=32; alloc=1;
        init_owned();
        submit(); submit();
        vx[0]=16'd16392; vx[1]=16'd16400; vx[2]=16'd16392;
        submit(); submit();
        initial_reads=opb_reads;
        vx='0; vx[1]=16'd160;
        submit();
        assert (!fault && dut.trusted && opb_reads-initial_reads==3);
        assert (ram['h40a]==(32'h40200000 | ('h100+4*15)) && ram['h40b]==32'hf0000000);
        assert (ram['h50a]==32'hf0000000);
    endtask
    task automatic check_untrusted_walk(input bit isp_on_opb_page);
        int initial_reads, initial_forwards;
        // The ISP starts at 0x400. On a shared page even disjoint parameter
        // writes disable forwarding. A continuation also loses ownership.
        ol_base=isp_on_opb_page ? 'h1020 : 'h101020;
        opb_init=isp_on_opb_page ? 'h1800 : 'h101800;
        ol_limit=isp_on_opb_page ? 'h1fff : 'h101fff;
        clip_x=0; alloc=1;
        init_owned();
        if (!isp_on_opb_page) begin
            submit();
            assert (dut.trusted);
            continuation=1; @(negedge clk); continuation=0;
            do @(negedge clk); while (!idle);
            repeat (2048) @(negedge clk);
        end
        initial_reads=opb_reads;
        initial_forwards=forwarded;
        submit(); submit();
        assert (!fault && !dut.trusted && opb_reads-initial_reads==3);
        assert (forwarded==initial_forwards && ram['h40a]==32'hf0000000);
    endtask
    task automatic check_allocation_overlap(input bit crosses_page);
        clip_x=1;
        if (crosses_page) begin
            ol_base=23'h100000; opb_init=ol_base; ol_limit=23'h0ff000;
            alloc='h100001;
        end else begin
            // The first overflow block overlaps tile one's initial block.
            ol_base='h101020; opb_init=ol_base+32; ol_limit='h101fff;
            alloc=1;
        end
        init_owned();
        assert (dut.trusted);
        for (int i=0;i<8;i++) submit();
        assert (!fault && !dut.trusted);
    endtask
    initial begin
        repeat (3) @(negedge clk);
        reset=0;
        vx[1]=16'd160;
        vy[2]=16'd160;
        exercise(0);
        exercise(1);
        exercise_clip(0);
        exercise_clip(2);
        exercise_clip(3);
        exercise_geometry();
        exercise_bounded_strip(0);
        exercise_bounded_strip(1);
        exercise_bounded_strip(2);
        check_list_limit(0);
        check_list_limit(1);
        check_external_edit(0);
        check_external_edit(1);
        check_tail_reset();
        check_missed_tail();
        check_tail_collision();
        check_untrusted_walk(0);
        check_untrusted_walk(1);
        check_allocation_overlap(0);
        check_allocation_overlap(1);
        $display("Native ISP words, OPB links and forwarding, clipping, finite masks, modifiers and bounded strip walks PASS");
        assert (fast_accepts > 0 && fast_stalls > 0 && link_hits > 0);
        $display("Forwarded marker accepts=%0d stalls=%0d links=%0d",
                 fast_accepts, fast_stalls, link_hits);
        $finish;
    end
endmodule
