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
    int cycles, opb_reads, resumed_reads;
    logic edit=0;
    logic [10:0] edited_word;
    logic [31:0] edit_data;
    assign ready=cycles%4!=0;
    assign rdata=ram[address[12:2]];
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
        if (valid && ready && !write) begin
            opb_reads <= opb_reads + 1;
            if (dut.resumed) resumed_reads <= resumed_reads + 1;
        end
        if (valid && ready && write) begin
            // The test scenes keep the ISP and object list ranges disjoint.
            assert (parameter_write_port == (address >= isp_base && address <= isp_limit));
            ram[address[12:2]] <= wdata;
        end
        if (edit) ram[edited_word] <= edit_data;
    end
    fes_holly_bin dut (.*);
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
    task automatic check_external_edit;
        int initial_reads, cached_reads;
        ol_base='h101020; opb_init='h101800; ol_limit='h101fff;
        clip_x=0; alloc=1;
        init_owned();
        initial_reads=opb_reads;
        cached_reads=resumed_reads;
        for (int i=0;i<9;i++) submit();
        // Nine appends cross a block link, and each sees one actual marker.
        assert (opb_reads-initial_reads==9 && resumed_reads-cached_reads==8)
            else $fatal(1,"Unexpected OPB reads %0d, resumed %0d",opb_reads-initial_reads,resumed_reads-cached_reads);
        assert (ram['h40f]==32'he0101800 && ram['h602]==32'hf0000000);
        // An unrelated framebuffer page is safe. Modify an earlier object
        // pointer while the subsequent cached-tail read is in flight.
        opb_external_write_pages=8'h80;
        @(negedge clk); opb_external_write_pages=0;
        assert (dut.trusted);
        strip_valid=1;
        do @(negedge clk); while (!(valid && !write && dut.resumed));
        edit=1; edited_word='h409; edit_data=32'hf0000000;
        opb_external_write_pages=8'h02;
        @(negedge clk); edit=0; opb_external_write_pages=0;
        do @(negedge clk); while (!strip_ready);
        strip_valid=0;
        @(negedge clk);
        assert (!dut.trusted && ram['h409]==(32'h40200000 | ('h100+9*15)));
        assert (ram['h40a]==32'hf0000000 && ram['h602]==32'hf0000000);
        cached_reads=resumed_reads;
        submit();
        assert (cached_reads==resumed_reads && ram['h40b]==32'hf0000000);
        continuation=1; @(negedge clk); continuation=0;
        do @(negedge clk); while (!idle);
        assert (!dut.trusted);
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
        check_external_edit();
        check_tail_collision();
        check_allocation_overlap(0);
        check_allocation_overlap(1);
        $display("Native ISP words, OPB links, clipping, finite masks, modifiers and bounded strip walks PASS");
        $finish;
    end
endmodule
