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
    logic [89:0] material;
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
    localparam logic [5:0] VERT=6'd7, SORTZ=6'd18;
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
    int held_vertex;
    int vertex_count_at_draw[$];
    logic [22:0] raw_vertex_addresses[$];
    wire is_vertex = dut.state == VERT;
    wire is_sort = dut.state == SORTZ;
    wire [23:0] physical_word = {1'b0,scene_address};
    assign rdata=ram[physical_word[12:2]];
    assign accepted=!reset && (clear_tile || draw || write_tile);
    bit uv_case;
    logic [1:0] uv_expect;
    int uv_draws;
    wire [26:0] TAG_BITS={BLOCK[22:2],uv_case ? 3'd3 : 3'd1,3'd0};
    bit field_test;
    always_ff @(posedge clk) if (tag_read)
        for (int lane = 0; lane < 4; lane++)
            tag_data[lane] <= used_block==BLOCK && (field_test || int'(tag_address)+lane<32) ? {1'b1,TAG_BITS} : 28'd0;

    logic [1:0] uv_half;
    wire regular_bilinear;
    wire unused_shadow_lookup_en, unused_modifier_draw, unused_modifier_or, unused_shadow_receiver;
    wire [4:0] unused_shadow_lookup_index;
    wire unused_shadow_command_valid;
    wire [1:0] unused_shadow_command;
    wire unused_depth_narrow, unused_depth_nonzero;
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
    wire [1:0] omitted_rows;
    bit [1:0] discard_parity;
    bit five_words, restricted_range;
    bit [31:0] resolved;
    int cleared, written, header_reads;
    logic [22:0] second_header;
    always @(posedge clk) if (!reset && field_test) begin
        if (ready && address == second_header) header_reads++;
        if (clear_tile && accepted) cleared++;
        if (write_tile && accepted) begin
            assert (tile_y == 0 && tile_x <= 1);
            if (tile_x == 1) assert (omitted_rows == 0);
            written++;
        end
        if (resolve && accepted) begin
            assert (tile_x == 0 && !resolved[span_first[9:5]]);
            assert (span_first[4:0] == 0 && span_last_x == 31);
            resolved[span_first[9:5]] = 1;
        end
    end
    wire unused_p_prime;
    wire unused_p_window;
    wire unused_p_six;
    wire unused_p_held;
    wire [5:0] unused_p_x;
    wire [5:0] unused_p_y;
    wire unused_line_step;
    wire [22:4] demand_line;
    always @(posedge clk) if (!reset && valid) assert (demand_line == address[22:4]);
    wire unused_lead;
    wire signed [33:0] unused_p_screen;
    wire [2:0][25:0] tile_adjusted_x, tile_adjusted_y;
    wire tile_adjusted_bad;
    // Compare the registered local vertices to a full-width translation.
    logic [2:0] clamped;
    for (genvar n=0;n<3;n++) begin : translated
        wire signed [27:0] lx=28'($signed(triangle[26*n+:26])) -
            (wide_coordinates ? $signed({11'b0,tile_x,11'b0}) : $signed({3'b0,tile_x,19'b0}));
        wire signed [27:0] ly=28'($signed(triangle[78+26*n+:26])) -
            (wide_coordinates ? $signed({11'b0,tile_y,11'b0}) : $signed({3'b0,tile_y,19'b0}));
        assign clamped[n]=(lx < -28'sd33554432) || (ly < -28'sd33554432);
        always_ff @(posedge clk) if (!reset && draw) begin
            assert(tile_adjusted_x[n]==(lx < -28'sd33554432 ? 26'h2000000 : lx[25:0]));
            assert(tile_adjusted_y[n]==(ly < -28'sd33554432 ? 26'h2000000 : ly[25:0]));
        end
    end
    always_ff @(posedge clk) if (!reset && draw) assert(tile_adjusted_bad==(|clamped));
    fes_holly_region #(.TAG_LANES(4)) dut (
        .demand_line, .lead_index('0), .p_commit('0), .p_coord('0), .p_resume('0),
        .p_block_live('0), .p_shadow('0), .p_object('0), .p_block('0),
        .p_idx('0), .p_skip('0), .p_mask('0), .p_rdata('0),
        .p_record('0), .p_slot('0), .p_prime(unused_p_prime), .p_window(unused_p_window),
        .p_six(unused_p_six), .p_held(unused_p_held), .p_x(unused_p_x), .p_y(unused_p_y),
        .tile_adjusted_x, .tile_adjusted_y, .tile_adjusted_bad,
        .line_step(unused_line_step), .lead(unused_lead), .p_screen(unused_p_screen),
        .discard_parity, .omitted_rows,
        .shadow_roster_valid(1'b1), .shadow_scope_count('0), .shadow_lookup_valid(1'b0),
        .shadow_lookup_start('0), .shadow_lookup_end('0), .shadow_lookup_exclude(1'b0),
        .shadow_command_ready(1'b1), .shadow_lookup_en(unused_shadow_lookup_en), .shadow_lookup_index(unused_shadow_lookup_index),
        .modifier_draw(unused_modifier_draw), .modifier_or(unused_modifier_or), .shadow_receiver(unused_shadow_receiver), .shadow_command_valid(unused_shadow_command_valid), .shadow_command(unused_shadow_command),
        .depth_narrow(unused_depth_narrow), .depth_nonzero(unused_depth_nonzero),
        .caption_enable(1'b0), .caption_allow_vq(1'b0), .caption_begin_ready(1'b1),
        .caption_begin_valid(unused_caption_begin_valid), .caption_anchor_second(unused_caption_anchor_second), .caption_point_vq(unused_caption_point_vq), .caption_vq_clamp_u(unused_caption_vq_clamp_u),
        .caption_word_valid(unused_caption_word_valid), .caption_constant(unused_caption_constant), .caption_hazard(unused_caption_hazard), .caption_word_data(unused_caption_word_data),
        .caption_size_u(unused_caption_size_u), .caption_size_v(unused_caption_size_v),
`ifdef FES_DE25_HOLLY_FP_DEPTH
        .depth_offer(unused_depth_offer), .depth_present(unused_depth_present),
        .depth_read_address('0), .depth_read_data(raw_x0), .depth_background(unused_depth_background), .depth_clipped(unused_depth_clipped),
`endif
        .clamp_supported(1'b1), .color_clamp(unused_color_clamp), .regular_bilinear,
        .full_color_range(!restricted_range),
        .uv_half(uv_half),
        .clk,.reset,.start,.region_base(scene_region_base),.render_context(4'd0),
        .stride_32(5'd0),.six_words(!five_words),.feed_presort(global_presort),.background_tag(27'd0),.background_depth(32'd0),
        .valid,.address,.ready,.rdata,.clear_tile,.draw,.write_tile,.done,.fault,
        .clear_argb,.clear_depth,.visibility,.resolve,.sorted_translucent,.punch_through,
        .repeat_decoded,.fog_mode,.mip_d_adjust,.primitive_tag,.raster_idle(1'b1),
        .tag_read,.tag_address,.span_first,.span_last_x,.tag_data,.accepted,.tile_x,.tile_y,
        .wide_coordinates,.triangle,.material,.texture_depth,.argb,.offset_argb,.u,.v
        ,.batch_line_available(1'b1),.batch_snoop,.batch_snoop_line
    );
    wire unused = &{1'b0,clear_argb,clear_depth,tile_x,tile_y,wide_coordinates,triangle[268:252],
                    texture_depth,argb,offset_argb,u,v,material[89:52],material[19:0],
                    repeat_decoded,fog_mode,mip_d_adjust,span_first,span_last_x,physical_word[23:13],
                    physical_word[1:0],FIRST,X0,Y0,Z0,X1,Y1_NEW,X2,Y2,used_block};

    bit batch_snoop;
    bit [17:0] batch_snoop_line;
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
        if (!reset) assert (!fault) else $fatal(1,"region fault state=%0d",dut.state);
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
                    else $fatal(1,"U scale/center changed between passes");
                if (uv_half[1]) assert (v=={-18'sd70656,18'sd70656,-18'sd70656})
                    else $fatal(1,"V scale/center changed between passes");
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
        hold_initial_read();
        finish_region();
        assert (vis_draws==3 && uv_draws==1 && accepted_vertex==27+18)
            else $fatal(1,"unexpected TSP vertex count %0d",accepted_vertex);
        $display("PASS exact TSP mode=%b clamps=%b too_wide=%b exponent=%b",mode,clamps,u_still_wide,uv_expect);
        uv_case=0;
    endtask
    task automatic start_region();
        assert(!scene_valid && !reset) else $fatal(1,"attempted new region before owner retirement");
        start=1;
        @(negedge clk);start=0;
    endtask
    task automatic hold_initial_read();
        // Exercise a long initial read stall before the first vertex.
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
        trans_draws=0;sort_reads=0;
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
    // All 32 rows have one full-width winning span each. The final
    // region is empty. Force a held descriptor, a snoop of its line
    // after acceptance and a cancellation while the request is held.
    task automatic field_case(input logic [1:0] discard, input bit five, restrict_range,
                              no_write, keep_color, abort_request);
        int next_word;
        bit fetch_early;
        logic [31:0] expected;
        counts_clear();
        load_scene(BLOCK,1,0,0);
        field_test=1;
        uv_case=0;
        five_words=five;
        restricted_range=restrict_range;
        discard_parity=discard;
        resolved=0;
        header_reads=0;
        written=0;
        cleared=0;
        next_word=five ? 5 : 6;
        second_header=23'(4*next_word);
        ram[0]=no_write ? 32'h10000000 : 0;
        ram[next_word]=keep_color ? 32'hc0000004 : 32'h80000004;
        for(int i=1;i<next_word;i++) ram[next_word+i]=32'h80000000;
        fetch_early=discard!=0 && !restrict_range && !no_write;
        expected=!fetch_early || keep_color ? 32'hffffffff :
                 discard==2'b01 ? 32'haaaaaaaa : 32'h55555555;
        start_region();
        if (fetch_early) begin
            while (!(valid && address==second_header)) @(negedge clk);
            stall_offer=1;
            repeat(17) begin
                @(negedge clk);
                assert(scene_valid && address==second_header && scene_address==address &&
                       !clear_tile && !ready && !draw && omitted_rows==0);
            end
            if (abort_request) begin
                reset=1;
                @(negedge clk); reset=0;
                @(negedge clk); stall_offer=0;
                @(negedge clk);
                assert(!scene_valid && !dut.have_header && omitted_rows==0 && !valid && header_reads==0);
            end else begin
                stall_offer=0;
                @(negedge clk);
                assert(clear_tile && header_reads==1 && cleared==0);
                assert(omitted_rows==(keep_color ? 0 : discard));
                // The next descriptor has already been consumed. The list
                // pointers remain live and are still read at their own turns.
                ram[next_word]=32'h90000008;
                batch_snoop=1;
                batch_snoop_line=0;
                @(negedge clk); batch_snoop=0;
            end
        end
        if (!abort_request) begin
            finish_region();
            assert(header_reads==1 && cleared==(keep_color ? 1 : 2) && written==(no_write ? 1 : 2));
            assert(vis_draws==1 && resolve_draws==$countones(expected) && resolved==expected);
            assert(!dut.have_header && omitted_rows==0);
        end
        field_test=0;
    endtask
    // A type-one no-writeout prefix can select a six-word stride. Its
    // presort control still comes from the global register, including
    // when the final descriptor comes from the early header read.
    task automatic inferred_stride_field();
        counts_clear();
        load_scene(BLOCK,0,0,1);
        five_words=1;
        restricted_range=0;
        discard_parity=2'b10;
        second_header=23'd48;
        header_reads=0;
        written=0;
        cleared=0;
        field_test=1;
        ram[0]=32'h30000000;
        ram[6]=0;
        ram[12]=32'ha0000004;
        for(int i=1;i<6;i++) begin
            ram[6+i]=32'h80000000;
            ram[12+i]=32'h80000000;
        end
        start_region();
        while (!done) begin
            if (clear_tile) begin
                assert(dut.six && !dut.type_two && dut.auto_sort);
                assert(omitted_rows == (cleared==1 ? 2'b10 : 2'b00));
                if (cleared==1) begin
                    assert(dut.have_header && header_reads==1);
                    ram[12]=32'h40000000;
                end
            end
            @(negedge clk);
        end
        finish_region();
        assert(header_reads==1 && cleared==3 && written==2 && !dut.have_header);
        field_test=0;
    endtask
    initial begin
        #200000; $fatal(1,"region regression timeout");
    end
    initial begin
        @(negedge clk);reset=0;
        load_scene(BLOCK,3,1,1);
        start_region();
        hold_initial_read();
        hold_raw(FIRST,4);
        finish_region();
        assert(vis_draws==3 && resolve_draws==1 && pt_draws==1 && trans_draws==1);
        assert(sort_reads==3 && accepted_other==27 && held_vertex>=4);
        // Three nine-word visibility reads and three full four-field
        // triangles for the remaining passes. Every field has one owner.
        assert(accepted_vertex==63 && vertex_count_at_draw[0]==9 &&
            vertex_count_at_draw[1]==18 && vertex_count_at_draw[2]==27)
            else $fatal(1,"initial vertex count %0d",accepted_vertex);
        $display("PASS initial region with %0d vertex and %0d other reads, %0d vis, %0d resolve, %0d PT and %0d sorted",
                 accepted_vertex,accepted_other,vis_draws,resolve_draws,pt_draws,trans_draws);

        // Independent renderer abort while a real raw VERTEX word is already
        // offered, followed by arch-visible late acknowledgement and replay.
        counts_clear();
        load_scene(CROSS,2,0,0);
        start_region();
        hold_initial_read();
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
        hold_initial_read();
        finish_region();
        assert(vis_draws==2 && accepted_vertex==18)
            else $fatal(1,"cross-page or canceled-path behavior: vis=%0d raw=%0d",
                        vis_draws,accepted_vertex);
        $display("PASS held aborted VERTEX response and two crossing-page raw batches: cancelled=%0d",cancelled_ack);
        // A held read must not consume old Y when the source changes.
        counts_clear();
        load_scene(BLOCK,3,0,0);
        start_region();
        hold_initial_read();
        wait(vis_draws==1 && valid && is_vertex && address==FIRST+20);
        @(negedge clk);
        stall_offer=1;
        repeat(3) begin
            @(negedge clk);
            assert(scene_valid && !ready && address==FIRST+20 && scene_address==address &&
                   accepted_vertex==13 && dut.field_index==1 && dut.vertex_index==1);
        end
        batch_snoop_line=BLOCK[21:4];
        batch_snoop=1;
        used_y1=Y1_NEW;
        ram[int'(BLOCK[12:2])+8]=used_y1;
        @(negedge clk);
        assert(!ready && address==FIRST+20 && accepted_vertex==13);
        batch_snoop=0;
        stall_offer=0;
        finish_region();
        assert(vis_draws==3 && resolve_draws==1 && accepted_vertex==39 &&
               vertex_count_at_draw[1]==18 && vertex_count_at_draw[2]==27 &&
               raw_vertex_addresses[13]==FIRST+20)
            else $fatal(1,"held vertex was skipped or repeated");
        $display("PASS held vertex changed before delivery at %06x",raw_vertex_addresses[13]);

        // A vertex changes while the registered scene
        // owner sits on an outstanding old read. Reset must suppress its
        // arch response even when the external bus acknowledges much later.
        counts_clear();
        load_scene(BLOCK,2,0,0);
        start_region();
        hold_initial_read();
        wait(valid && is_vertex && address==FIRST+20);
        @(negedge clk);
        stall_offer=1;
        batch_snoop_line=BLOCK[21:4];
        batch_snoop=1;
        used_y1=Y1_NEW;
        ram[int'(BLOCK[12:2])+8]=used_y1;
        #1;
        assert(!ready && is_vertex && address==FIRST+20);
        @(negedge clk);batch_snoop=0;
        assert(accepted_vertex==4 && scene_valid && !ready);
        reset=1;
        @(negedge clk);reset=0;
        repeat(3) @(negedge clk);
        assert(scene_valid && scene_cancelled && !valid && !ready);
        stall_offer=0;
        @(negedge clk);
        assert(cancelled_ack==2 && !scene_valid && vis_draws==0);
        counts_clear();
        start_region();
        hold_initial_read();
        finish_region();
        assert(vis_draws==2 && resolve_draws==1 && vertex_count_at_draw[0]==9 &&
             vertex_count_at_draw[1]==18 && accepted_vertex==30)
                 else $fatal(1,"canceled vertex carried into a new draw");
        $display("PASS late cancellation and recovery, cancelled=%0d",cancelled_ack);
        load_uv_case(2'b00,2'b00,0,2'b00); // point
        load_uv_case(2'b01,2'b00,0,2'b11); // bilinear
        load_uv_case(2'b10,2'b00,0,2'b11); // single-level trilinear A
        load_uv_case(2'b11,2'b00,0,2'b11); // single-level trilinear B
        load_uv_case(2'b01,2'b10,0,2'b10); // U clamped only
        load_uv_case(2'b01,2'b01,0,2'b01); // V clamped only
        load_uv_case(2'b01,2'b11,0,2'b00); // both clamped
        load_uv_case(2'b01,2'b00,1,2'b10); // U not representable even in Q13
        field_case(2'b10,0,0,0,0,1);
        field_case(2'b00,1,0,0,0,0);
        field_case(2'b10,0,0,0,0,0);
        field_case(2'b01,1,0,0,0,0);
        field_case(2'b10,1,0,0,1,0);
        field_case(2'b01,0,0,0,1,0);
        field_case(2'b10,0,1,0,0,0);
        field_case(2'b01,1,0,1,0,0);
        inferred_stride_field();
        $display("PASS field parity, flush, no-clear, color clamp, hold and abort");
        $finish;
    end
endmodule
