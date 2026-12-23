/* verilator lint_off BLKSEQ */
module fes_holly_region_batch_tb;
    import fes_holly_coords::*;
    bit clk;
    always #5 clk = !clk;
    bit reset=1, start=0;
    logic [22:0] address, scene_address;
    logic valid, ready, clear_tile, draw, write_tile, done, fault;
    logic visibility, resolve, sorted_translucent, punch_through, repeat_decoded;
    logic [31:0] rdata, clear_argb, clear_depth;
    logic [5:0] tile_x, tile_y;
    logic wide_coordinates;
    logic [268:0] triangle;
    logic [88:0] material;
    logic [2:0][23:0] texture_depth;
    logic [2:0][31:0] offset_argb;
    logic [2:1][31:0] argb;
    logic [2:0][17:0] u,v;
    logic [1:0] fog_mode;
    logic [3:0] mip_d_adjust;
    logic [9:0] tag_address,span_first;
    logic [4:0] span_last_x;
    logic [26:0] primitive_tag;
    logic tag_read;
    logic [3:0][27:0] tag_data;
    bit stall_offer;
    logic accepted;
    logic [31:0] ram[2048];
    logic [22:0] scene_region_base;
    bit global_presort=1;
    localparam logic [22:0] BLOCK=23'h500, FIRST=BLOCK+12;
    localparam int OPAQUE=64, TRANS=96, PUNCH=112;
    localparam logic [22:0] CROSS=23'h7f0;
    localparam logic [5:0] VERT=6'd7, HEADER=6'd6, SORTZ=6'd18;
    localparam logic [31:0] X0=32'h3f804000, Y0=32'h3b000000, Z0=32'h3f800000,
                            X1=32'hbf80c000, Y1=32'h41000000, Y1_NEW=32'h41c00000,
                            X2=32'h41300801, Y2=32'h3b000001, COLOR=32'hff842173;
    logic [22:0] used_block;
    logic [31:0] used_y1;

    // One registered scene owner, held until acknowledgment. A renderer
    // reset doesn't retract a previously offered external request, but
    // suppresses delivery of its final beat to a restarted region walker.
    bit scene_valid, scene_cancelled;
    wire accept_ext=scene_valid && !stall_offer;
    assign ready=accept_ext && !scene_cancelled && !reset;
    wire scene_was_vertex = vertex_owner;
    bit vertex_owner;
    int accepted_vertex, accepted_other, cancelled_ack;
    int vis_draws, resolve_draws, pt_draws, trans_draws, sort_reads;
    int held_vertex, cached_consumes;
    int vertex_count_at_draw[$];
    logic [22:0] raw_vertex_addresses[$];
    wire is_vertex = dut.state == VERT;
    wire is_header = dut.state == HEADER;
    wire is_sort = dut.state == SORTZ;
    wire [23:0] physical_word = {1'b0,scene_address};
    assign rdata=ram[physical_word[12:2]];
    assign accepted=!reset && (clear_tile || draw || write_tile);
    bit uv_case;
    logic [1:0] uv_expect;
    int uv_draws;
    wire [26:0] TAG_BITS={BLOCK[22:2],uv_case ? 3'd3 : 3'd1,3'd0};
    always_ff @(posedge clk) if (tag_read)
        for (int lane = 0; lane < 4; lane++)
            tag_data[lane] <= used_block==BLOCK && int'(tag_address)+lane<32 ? {1'b1,TAG_BITS} : 28'd0;

    logic [1:0] uv_half;
    wire regular_bilinear;
    wire unused_shadow_lookup_en, unused_modifier_draw, unused_modifier_or, unused_shadow_receiver;
    wire [4:0] unused_shadow_lookup_index;
    wire unused_shadow_command_valid;
    wire [1:0] unused_shadow_command;
    wire unused_caption_begin_valid, unused_caption_anchor_second, unused_caption_point_vq;
    wire unused_caption_vq_clamp_u, unused_caption_word_valid, unused_caption_constant, unused_caption_hazard;
    wire [31:0] unused_caption_word_data;
    wire [2:0] unused_caption_size_u, unused_caption_size_v;
`ifdef FES_DE25_HOLLY_FP_DEPTH
    wire [31:0] raw_x0;
    wire unused_depth_background, unused_depth_clipped;
`endif
    logic unused_depth_offer, unused_depth_present;
    wire unused_color_clamp;
    fes_holly_region #(.TAG_LANES(4)) dut (
        .shadow_roster_valid(1'b1), .shadow_scope_count('0), .shadow_lookup_valid(1'b0),
        .shadow_lookup_start('0), .shadow_lookup_end('0), .shadow_lookup_exclude(1'b0),
        .shadow_command_ready(1'b1), .shadow_lookup_en(unused_shadow_lookup_en), .shadow_lookup_index(unused_shadow_lookup_index),
        .modifier_draw(unused_modifier_draw), .modifier_or(unused_modifier_or), .shadow_receiver(unused_shadow_receiver), .shadow_command_valid(unused_shadow_command_valid), .shadow_command(unused_shadow_command),
        .caption_enable(1'b0), .caption_allow_vq(1'b0), .caption_begin_ready(1'b1),
        .caption_begin_valid(unused_caption_begin_valid), .caption_anchor_second(unused_caption_anchor_second), .caption_point_vq(unused_caption_point_vq), .caption_vq_clamp_u(unused_caption_vq_clamp_u),
        .caption_word_valid(unused_caption_word_valid), .caption_constant(unused_caption_constant), .caption_hazard(unused_caption_hazard), .caption_word_data(unused_caption_word_data),
        .caption_size_u(unused_caption_size_u), .caption_size_v(unused_caption_size_v),
`ifdef FES_DE25_HOLLY_FP_DEPTH
        .depth_offer(unused_depth_offer), .depth_present(unused_depth_present),
        .depth_read_address('0), .depth_read_data(raw_x0), .depth_background(unused_depth_background), .depth_clipped(unused_depth_clipped),
`endif
        .clamp_supported(1'b1), .color_clamp(unused_color_clamp), .regular_bilinear,
        .uv_half(uv_half),
        .clk,.reset,.start,.region_base(scene_region_base),.render_context(4'd0),
        .stride_32(5'd0),.six_words(1'b1),.feed_presort(global_presort),.background_tag(27'd0),.background_depth(32'd0),
        .valid,.address,.ready,.rdata,.clear_tile,.draw,.write_tile,.done,.fault,
        .clear_argb,.clear_depth,.visibility,.resolve,.sorted_translucent,.punch_through,
        .repeat_decoded,.fog_mode,.mip_d_adjust,.primitive_tag,.raster_idle(1'b1),
        .tag_read,.tag_address,.span_first,.span_last_x,.tag_data,.accepted,.tile_x,.tile_y,
        .wide_coordinates,.triangle,.material,.texture_depth,.argb,.offset_argb,.u,.v
        ,.batch_line_available(1'b1),.batch_snoop,.batch_snoop_line,.batch_allow_hit
    );
    wire unused = &{1'b0,clear_argb,clear_depth,tile_x,tile_y,wide_coordinates,triangle[268:252],
                    texture_depth,argb,offset_argb,u,v,material[88:52],material[19:0],
                    repeat_decoded,fog_mode,mip_d_adjust,span_first,span_last_x,physical_word[23:13],
                    physical_word[1:0],FIRST,X0,Y0,Z0,X1,Y1_NEW,X2,Y2,used_block};

    bit batch_snoop;
    bit [17:0] batch_snoop_line;
    bit batch_allow_hit=1;
    wire cached_word_used = dut.batch_hit_word;
    int wait_probes;
    always @(posedge clk) if (!reset && dut.batch_wait_lookup) begin
        assert(!valid && !cached_word_used && !ready);
        wait_probes++;
    end

    always @(posedge clk) begin
        if (!scene_valid) begin
            if (valid && !reset) begin
                scene_valid <= 1;
                scene_address <= address;
                vertex_owner <= is_vertex;
                scene_cancelled <= 0;
            end
        end else begin
            if (reset) scene_cancelled <= 1;
            if (accept_ext) begin
                if (ready) begin
                    assert(is_vertex==scene_was_vertex && address==scene_address)
                        else $fatal(1,"scene response delivered to wrong state/address");
                    if (is_vertex) begin
                        accepted_vertex++;
                        raw_vertex_addresses.push_back(address);
                    end else begin
                        accepted_other++;
                        if (is_sort) sort_reads++;
                    end
                end else cancelled_ack++;
                scene_valid <= 0;
            end
            if (stall_offer) begin
                if (scene_was_vertex) held_vertex++;
            end
        end
        if (cached_word_used && !reset) begin
            assert(is_vertex && !ready) else $fatal(1,"double advance/nonvertex cache result");
            cached_consumes++;
        end
        if (!reset) assert (!fault) else $fatal(1,"region fault state=%0d",dut.state);
        if (is_header && valid && !reset) assert (!cached_word_used);
        if (accepted && draw) begin
            assert (triangle[78+26+:26] == 26'(screen_fixed_wide(used_y1)))
                else $fatal(1,"stale/incorrect vertex[1].y %x want %x, draws %0d/%0d",triangle[78+26+:26],
                    26'(screen_fixed_wide(used_y1)),vis_draws,resolve_draws);
`ifdef FES_DE25_HOLLY_FP_DEPTH
            // X0 is a tie rounding down, X1 a negative tie rounding up in
            // magnitude. X2 and Y2 are one FP32 step above a tie and Y0 is
            // exactly half of the first grid unit.
            assert ({triangle[155:130],triangle[103:78],triangle[77:0]} ==
                    {26'd64,26'd0,26'd180288,-26'sd16512,26'd16384})
                else $fatal(1,"incorrect subpixel grid on draw: %h",triangle[155:0]);
            assert (raw_x0 == X0) else $fatal(1,"depth setup received rounded vertex X");
`else
            assert (triangle[25:0] == 26'(screen_fixed_wide(X0)) &&
                triangle[51:26] == 26'(screen_fixed_wide(X1)) &&
                triangle[77:52] == 26'(screen_fixed_wide(X2)) &&
                triangle[103:78] == 26'(screen_fixed_wide(Y0)) &&
                triangle[155:130] == 26'(screen_fixed_wide(Y2)))
                    else $fatal(1,"wrong XYZ assembly");
`endif
            assert (triangle[251:156]=={depth_fixed(Z0),depth_fixed(Z0),depth_fixed(Z0)})
                else $fatal(1,"wrong depth assembly");
            if (uv_case && !visibility) begin
                uv_draws++;
                assert (uv_half==uv_expect)
                    else $fatal(1,"wrong per-axis TSP exponent %b expected %b",uv_half,uv_expect);
                if (uv_half[0]) assert (u=={-18'sd70656,18'sd70656,-18'sd70656})
                    else $fatal(1,"U scale/center changed between raw and cached vertex paths");
                if (uv_half[1]) assert (v=={-18'sd70656,18'sd70656,-18'sd70656})
                    else $fatal(1,"V scale/center changed between raw and cached vertex paths");
            end
            if (!visibility) assert (material[51:20] == COLOR)
                else $fatal(1,"wrong full vertex color");
            assert(!sorted_translucent || (!visibility && !resolve && !punch_through && !regular_bilinear));
            assert(!regular_bilinear || resolve);
            assert(!visibility || primitive_tag == TAG_BITS || used_block != BLOCK);
            if (visibility) vis_draws++;
            else if (resolve) resolve_draws++;
            else if (punch_through) pt_draws++;
            else trans_draws++;
            vertex_count_at_draw.push_back(accepted_vertex);
        end
    end

    task automatic load_scene(input logic [22:0] block, input int copies, input bit extras, input bit sort);
        int q;
        assert(block[22:13]==0);
        used_block=block;
        used_y1=Y1;
        q=int'(block[12:2]);
        scene_region_base=0;
        global_presort=!sort;
        for(int i=0;i<2048;i++) ram[i]=0;
        // Last six-word region, clear + writeout, presort chosen per fixture.
        ram[0]=sort ? 32'h80000000 : 32'ha0000000;
        ram[1]=copies!=0 ? 32'h100 : 32'h80000000;
        ram[2]=32'h80000000; // opaque modifier (legacy skips)
        ram[3]=extras ? 32'h180 : 32'h80000000;
        ram[4]=32'h80000000; // translucent modifier (legacy skips)
        ram[5]=extras ? 32'h1c0 : 32'h80000000;
        for(int i=0;i<copies;i++) ram[OPAQUE+i]=32'h40200000|32'(q);
        ram[OPAQUE+copies]=32'hf0000000;
        ram[TRANS]=32'h40200000|32'(q);
        ram[TRANS+1]=32'hf0000000;
        ram[PUNCH]=32'h40200000|32'(q);
        ram[PUNCH+1]=32'hf0000000;
        ram[q]=32'hc8800000; // untextured, exactly one following word after XYZ
        ram[q+1]=0;
        ram[q+2]=0;
        ram[q+3]=X0; ram[q+4]=Y0; ram[q+5]=Z0; ram[q+6]=COLOR;
        ram[q+7]=X1; ram[q+8]=Y1; ram[q+9]=Z0; ram[q+10]=COLOR;
        ram[q+11]=X2; ram[q+12]=Y2; ram[q+13]=Z0; ram[q+14]=COLOR;
    endtask
    task automatic load_uv_case(input logic [1:0] mode, clamps, input bit u_still_wide,
                                input logic [1:0] expected);
        int q;
        counts_clear();
        load_scene(BLOCK,3,0,0);
        uv_case=1;
        uv_expect=expected;
        uv_draws=0;
        q=int'(BLOCK[12:2]);
        for (int i=0;i<3;i++) ram[OPAQUE+i]=32'h40600000|32'(q);
        ram[q]=32'hca800000;
        // Set mirror both axes and give each its own clamp bit.
        ram[q+1]=32'h00060000 | (32'(clamps)<<15) | (32'(mode)<<13);
        ram[q+2]=0;
        ram[q+3]=X0; ram[q+4]=Y0; ram[q+5]=Z0;
        ram[q+6]=32'h3fb00000; ram[q+7]=32'h3fb00000; ram[q+8]=COLOR;
        ram[q+9]=X1; ram[q+10]=Y1; ram[q+11]=Z0;
        ram[q+12]=u_still_wide ? 32'h42128000 : 32'h41950000;
        ram[q+13]=32'h41950000; ram[q+14]=COLOR;
        ram[q+15]=X2; ram[q+16]=Y2; ram[q+17]=Z0;
        ram[q+18]=32'h3fb00000; ram[q+19]=32'h3fb00000; ram[q+20]=COLOR;
        start_region();
        allow_scrub_before_vertices();
        finish_region();
        assert (vis_draws==3 && uv_draws==1 && cached_consumes>0 && accepted_vertex>0)
            else $fatal(1,"TSP fixture missed raw/cached draws");
        $display("PASS exact TSP mode=%b clamps=%b too_wide=%b exponent=%b",mode,clamps,u_still_wide,uv_expect);
        uv_case=0;
    endtask
    task automatic start_region();
        assert(!scene_valid && !reset) else $fatal(1,"attempted new region before owner retirement");
        start=1;
        @(negedge clk);start=0;
    endtask
    task automatic allow_scrub_before_vertices();
        // Keep the first region memory fetch pending so the production
        // frame-start epoch scrub has finished before the first VERTEX.
        stall_offer=1;
        repeat(270) @(negedge clk);
        assert(scene_valid && !ready && !is_vertex);
        stall_offer=0;
    endtask
    task automatic finish_region();
        wait(done); repeat(2) @(negedge clk);
    endtask
    task automatic counts_clear();
        accepted_vertex=0; accepted_other=0; vis_draws=0;resolve_draws=0;pt_draws=0;
        trans_draws=0;sort_reads=0;cached_consumes=0;
        raw_vertex_addresses.delete();vertex_count_at_draw.delete();
    endtask
    task automatic hold_raw(input logic [22:0] target,input int n);
        wait(valid && is_vertex && address==target);
        @(negedge clk); stall_offer=1;
        repeat(n+1) begin
            @(negedge clk);
            assert(scene_valid && scene_address==target && address==target && is_vertex && !ready)
                else $fatal(1,"held raw request escaped");
        end
        stall_offer=0;
    endtask
    initial begin
        #200000; $fatal(1,"region regression timeout");
    end
    initial begin
        @(negedge clk);reset=0;
        load_scene(BLOCK,3,1,1);
        start_region();
        allow_scrub_before_vertices();
        hold_raw(FIRST,4);
        finish_region();
        assert(vis_draws==3 && resolve_draws==1 && pt_draws==1 && trans_draws==1);
        assert(sort_reads==3 && accepted_other==27 && held_vertex>=4);
        assert(accepted_vertex==21 && cached_consumes==42 && wait_probes>0)
            else $fatal(1,"cold then cached VERTEX counts raw=%0d cache=%0d wait=%0d",
                        accepted_vertex,cached_consumes,wait_probes);
        assert(vertex_count_at_draw[0]==9 && vertex_count_at_draw[1]==9 && vertex_count_at_draw[2]==9);
        $display("PASS initial real region: vertex=%0d other=%0d cache=%0d vis=%0d resolve=%0d PT=%0d sorted=%0d",
                 accepted_vertex,accepted_other,cached_consumes,vis_draws,resolve_draws,pt_draws,trans_draws);

        // Independent renderer abort while a real raw VERTEX word is already
        // offered, followed by arch-visible late acknowledgement and replay.
        counts_clear();
        load_scene(CROSS,2,0,0);
        start_region();
        allow_scrub_before_vertices();
        wait(valid && is_vertex && address==CROSS+12);
        @(negedge clk);stall_offer=1;
        repeat(3) @(negedge clk);
        assert(scene_valid && is_vertex && scene_address==CROSS+12);
        reset=1;
        @(negedge clk); reset=0;
        repeat(2) @(negedge clk);
        assert(scene_valid && scene_cancelled && !valid && !ready);
        stall_offer=0;
        @(negedge clk);
        assert(cancelled_ack==1 && !scene_valid && vis_draws==0);
        start_region();
        allow_scrub_before_vertices();
        finish_region();
        assert(vis_draws==2 && accepted_vertex==18 && cached_consumes==0)
            else $fatal(1,"cross-page or canceled-path behavior: vis=%0d raw=%0d cached=%0d",
                        vis_draws,accepted_vertex,cached_consumes);
        $display("PASS held aborted VERTEX response and two crossing-page raw batches: cancelled=%0d",cancelled_ack);
        // New frame clears, then the second copy is demonstrably a hit.
        counts_clear();
        load_scene(BLOCK,3,0,0);
        start_region();
        allow_scrub_before_vertices();
        wait(vis_draws==1 && dut.batch_cached_valid && is_vertex &&
             dut.vertex_index==1 && dut.field_index==1);
        @(negedge clk);
        batch_allow_hit=0;
        #1;
        assert(!dut.batch_hit_word && !valid && dut.field_index==1);
        @(negedge clk);
        assert(dut.field_index==1 && dut.vertex_index==1)
            else $fatal(1,"bin conflict fence advanced parked hit");
        batch_allow_hit=1;
        batch_snoop_line=BLOCK[21:4];
        batch_snoop=1;
        used_y1=Y1_NEW;
        ram[int'(BLOCK[12:2])+8]=used_y1;
        #1;
        assert(!dut.batch_hit_word) else $fatal(1,"stale hit on exact snoop edge");
        @(negedge clk);batch_snoop=0;
        wait(accepted_vertex>9);
        @(negedge clk);
        assert(raw_vertex_addresses[9]==FIRST+20)
            else $fatal(1,"snoop retry did not read the interrupted raw word");
        finish_region();
        assert(vis_draws==3 && resolve_draws==1 && vertex_count_at_draw[1]==14 &&
               vertex_count_at_draw[2]==23)
            else $fatal(1,"wrong per-batch raw counts after mid-hit conflict");
        $display("PASS mid-hit real snoop and held-hit fence: resumed raw address=%06x vis=%0d raw=%0d",
                 raw_vertex_addresses[9],vis_draws,accepted_vertex);

        // A partly-filled cache-line attempt is dirtied while the original
        // owner sits on an outstanding old read. Reset must suppress its
        // arch response even when the external bus acknowledges much later.
        counts_clear();
        load_scene(BLOCK,2,0,0);
        start_region();
        allow_scrub_before_vertices();
        wait(valid && is_vertex && address==FIRST+20);
        @(negedge clk);
        stall_offer=1;
        assert(dut.batch_cache.watcher_active && dut.batch_cache.clean && dut.batch_raw)
            else $fatal(1,"expected a live clean cache fill before snoop");
        batch_snoop_line=BLOCK[21:4];
        batch_snoop=1;
        used_y1=Y1_NEW;
        ram[int'(BLOCK[12:2])+8]=used_y1;
        #1;
        assert(!dut.batch_cache.clean && !dut.batch_cache.publish)
            else $fatal(1,"fill failed to observe same-edge page dirt");
        @(negedge clk);batch_snoop=0;
        assert(accepted_vertex==4 && scene_valid && !dut.batch_hit_word);
        reset=1;
        @(negedge clk);reset=0;
        repeat(3) @(negedge clk);
        assert(scene_valid && scene_cancelled && !valid && !ready);
        stall_offer=0;
        @(negedge clk);
        assert(cancelled_ack==2 && !scene_valid && vis_draws==0);
        counts_clear();
        start_region();
        allow_scrub_before_vertices();
        finish_region();
        assert(vis_draws==2 && resolve_draws==1 && vertex_count_at_draw[0]==9 &&
             vertex_count_at_draw[1]==9 && accepted_vertex==21 && cached_consumes==9)
                 else $fatal(1,"dirty aborted fill was reused or old epoch crossed");
        $display("PASS dirty fill below held owner, late raw cancel and fresh recovery: cancelled=%0d",cancelled_ack);
        load_uv_case(2'b00,2'b00,0,2'b00); // point
        load_uv_case(2'b01,2'b00,0,2'b11); // bilinear
        load_uv_case(2'b10,2'b00,0,2'b00); // trilinear-A follows point
        load_uv_case(2'b11,2'b00,0,2'b11); // trilinear-B follows bilinear
        load_uv_case(2'b01,2'b10,0,2'b10); // U clamped only
        load_uv_case(2'b01,2'b01,0,2'b01); // V clamped only
        load_uv_case(2'b01,2'b11,0,2'b00); // both clamped
        load_uv_case(2'b01,2'b00,1,2'b10); // U not representable even in Q13
        $finish;
    end
endmodule
