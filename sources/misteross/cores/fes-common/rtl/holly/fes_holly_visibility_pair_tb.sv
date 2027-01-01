module fes_holly_visibility_pair_tb;
  bit clk=0, reset=1, launch=0, clearing=0, vis=1, width=0, equal=0, force_stall=0;
  logic signed [2:0][25:0] xs,ys;
  logic [2:0][31:0] zs;
  logic [9:0] span_begin=0;
  logic [26:0] tag=0;
  logic [31:0] placeholder=0;
  wire [1:0] tready,frag,tr_ready,go,cv;
  wire [1:0][4:0] x,y;
  wire [1:0][31:0] z;
  wire pair;
  wire [31:0] z2;
  wire [1:0][1:0] op;
  wire [1:0][31:0] base_z;
  integer cycle=0, nt[2], nw[2], pairs=0, odd=0, tail=0, stalls=0, wide_pairs=0;
  integer tie_strict=0,tie_equal=0, dual_win=0, one_win=0, final_wait=0, reset_killed=0;
  integer overlap_rw=0;
  logic [41:0] trace_frag[2][1024], held_frag[2];
  logic [69:0] trace_write[2][1024];
  logic [1:0] held_v;
  logic held_pair;
  logic [31:0] held_z2;
  wire permit= !force_stall && cycle%11>=3;
  logic unused_scalar_pair;
  logic [31:0] unused_scalar_depth;
  logic [1:0][34:0] unused_area;
  logic [1:0][2:0][34:0] unused_weights;
  logic [1:0] unused_mip_valid, unused_pixel_valid;
  logic [1:0][46:0] unused_mip_area;
  logic [1:0][2:0][27:0] unused_mip_dx, unused_mip_dy;
  logic [1:0][3:0][27:0] unused_tags;
  wire [1:0] unused_shadow_ready, draw_ready, context_ready;
  for (genvar n=0; n<2; n++) begin : check_ready
    always_ff @(posedge clk) if (!reset && (op[n]==1 || op[n]==3))
      assert (draw_ready[n]==tready[n] && context_ready[n]==tready[n]);
  end
  logic [1:0][23:0] unused_pixel_rgb;
  logic [1:0][15:0] unused_pixel_color;
  logic [1:0][31:0] unused_pixel_depth;
  always #1 clk<=~clk;
  for(genvar j=0;j<2;j++) begin : flow
    assign go[j]=tready[j]&&permit;
    assign cv[j]= clearing || (frag[j]&&permit);
    assign op[j]= clearing ? 2'd0 : 2'd3;
    assign base_z[j]= clearing ? 32'd0 : z[j];
  end
  wire [1:0] unused_p_available;
  wire [1:0] unused_p_setup;
  wire [1:0] unused_p_pending;
  wire [1:0] unused_p_xy_valid;
  wire [1:0] unused_p_xy_pair;
  wire [1:0][4:0] unused_p_xy_x;
  wire [1:0][4:0] unused_p_xy_y;
`define TPORT(i) \
                .p_fire('0), .p_lane_ready('0), .p_available(unused_p_available[i]), .p_setup(unused_p_setup[i]), \
                .p_pending(unused_p_pending[i]), .p_xy_valid(unused_p_xy_valid[i]), .p_xy_pair(unused_p_xy_pair[i]), .p_xy_x(unused_p_xy_x[i]), \
                .p_xy_y(unused_p_xy_y[i]), \
                .clk, .reset, .drop_rows(2'b00), .visibility_rows(vis), .discard_rows(clearing), .cull_mode(2'b0), .tri_valid(launch), .repeat_span(1'b0), \
                .clip_rows(1'b1), .skip_depth(1'b0), .wide_coordinates(width), \
                .span_first(span_begin), .span_last_x(5'd31), .tri_ready(tr_ready[i]), \
                .tri_x(xs), .tri_y(ys), .tri_depth(zs), .fragment_valid(frag[i]), \
                .fragment_ready(go[i]), .fragment_x(x[i]), .fragment_y(y[i]), .fragment_depth(z[i]), \
                .triangle_area(unused_area[i]), .fragment_weights(unused_weights[i]), \
                .mip_mul(1'b0), .mip_y(1'b0), .mip_left('0), .mip_right('0), .mip_difference(), \
                .mip_setup_valid(unused_mip_valid[i]), .mip_area(unused_mip_area[i]), \
                .mip_dx(unused_mip_dx[i]), .mip_dy(unused_mip_dy[i])
  fes_holly_triangle g0 (`TPORT(0),.fragment_pair(unused_scalar_pair),.fragment_depth_pair(unused_scalar_depth));
  fes_holly_triangle #(.VIS_PAIR(1)) g1 (`TPORT(1),.fragment_pair(pair),.fragment_depth_pair(z2));
`undef TPORT
  wire [1:0] unused_prefetch_grant, unused_prefetch_return;
  wire [1:0] unused_p_cleared;
  wire [1:0] unused_z_ready;
  wire [1:0][10:0] unused_z_floor;
`define MPORT(i) \
                .p_prime('0), .p_commit('0), .p_fragment('0), .p_clear_depth('0), \
                .early_test('0), .p_cleared(unused_p_cleared[i]), .z_ready(unused_z_ready[i]), \
                .clk, .reset, .dither(1'b0), .argb1555(1'b0), .fb_alpha_threshold('0), .cmd_valid(cv[i]), .cmd_ready(tready[i]), .cmd_op(op[i]), \
                .context_fast(op[i]==3), .context_address({y[i],x[i]}), .context_ready(context_ready[i]), \
                .draw_fast(op[i]==3), .draw_blend(1'b0), .draw_address({y[i],x[i]}), .draw_ready(draw_ready[i]), \
                .visibility(vis && !clearing), .primitive_tag(tag), .tag_read(1'b0), .tag_address(10'd0), \
                .prefetch_depth(1'b0), .carried_depth(1'b0), .prefetch_address(10'd0), \
                .prefetch_grant(unused_prefetch_grant[i]), .prefetch_return(unused_prefetch_return[i]), \
                .tag_rows(2'd0), .z_floor(unused_z_floor[i]), \
                .tag_data(unused_tags[i]), .cmd_x(x[i]), .cmd_y(y[i]), .cmd_color(16'd0), .cmd_depth(base_z[i]), \
                .cmd_depth_equal(equal), .cmd_blend(1'b0), .cmd_keep_depth(1'b0), .cmd_blend_mode(4'b0000), .cmd_depth_always(1'b0), \
                .cmd_argb(placeholder), .cmd_fog_mode(2'd2), .fog_table_wstrb(2'd0), \
                .fog_rgb(24'd0), .vertex_fog_rgb('0), .cmd_fog_alpha('0), .fog_density(16'd0), .fog_table_word(7'd0), .fog_table_data(16'd0), \
                .cmd_dx(32'sd0), .cmd_dy(32'sd0), .draw_bank(1'b0), .drain_bank(1'b1), .drain_read(1'b0), \
                .drain_address(10'd0), .pixel_valid(unused_pixel_valid[i]), .pixel_ready(1'b1), \
                .modifier_fragment(1'b0), .modifier_or(1'b0), .shadow_seed(1'b0), .shadow_receiver(1'b0), \
                .shadow_command_valid(1'b0), .shadow_command('0), .shadow_scale('0), \
                .shadow_command_ready(unused_shadow_ready[i]), \
                .pixel_rgb(unused_pixel_rgb[i]), .pixel_color(unused_pixel_color[i]), .pixel_depth(unused_pixel_depth[i])
  fes_holly_tile #(.BLENDING(1),.DEPTH_PLANE(0),.TAG_LANES(4)) d0 (`MPORT(0),.cmd_visibility_pair(1'b0),.cmd_depth_pair(32'd0));
  fes_holly_tile #(.BLENDING(1),.DEPTH_PLANE(0),.TAG_LANES(4),.VIS_PAIR(1)) d1 (`MPORT(1),.cmd_visibility_pair(pair),.cmd_depth_pair(z2));
`undef MPORT
  always @(posedge clk) begin
    cycle <= cycle+1;
    if(reset) held_v<=0;
    else begin
      stalls<=stalls+int'(held_v[0])+int'(held_v[1]);
      foreach (nt[i]) begin
        if(held_v[i])begin
          if(!frag[i] || {y[i],x[i],z[i]}!==held_frag[i])$fatal(1,"held fragment changed");
          if(i==1 && ({pair,z2}!=={held_pair,held_z2}))$fatal(1,"held lane 1 changed");
        end
        held_v[i]<=frag[i]&&!go[i];
        if(frag[i]&&!go[i])begin
          held_frag[i]<={y[i],x[i],z[i]};
          if(i==1)begin held_pair<=pair;held_z2<=z2;end
        end
        if(frag[i] && go[i])begin
          if (i==1 && span_begin[9:5]!=0 && pair)
            $fatal(1,"nonzero starting row was paired");
          trace_frag[i][10'(nt[i])]<={y[i],x[i],z[i]};
          if(i==1 && pair)begin
            if(x[i][0] || x[i]==31)$fatal(1,"unaligned pair");
            trace_frag[i][10'(nt[i]+1)]<={y[i],x[i]|5'd1,z2};
            nt[i]<=nt[i]+2;
            pairs<=pairs+1;
            wide_pairs<=wide_pairs+int'(width);
          end else begin
            nt[i]<=nt[i]+1;
            if(i==1)begin
              odd<=odd+int'(x[i][0] && (x[i]==g1.row_left[4:0]));
              tail<=tail+int'(!x[i][0] && (x[i]==g1.last_x));
            end
          end
        end
      end
      if(d0.fast_write) begin
        trace_write[0][10'(nw[0])]<={d0.address,d0.write_depth,d0.alpha_blending.write_tag,1'b1};
        nw[0]<=nw[0]+1;
      end
      if(d1.fast_write)trace_write[1][10'(nw[1])]<={d1.address,d1.write_depth,d1.alpha_blending.write_tag,1'b1};
      if(d1.alpha_blending.pair_write)
        trace_write[1][10'(nw[1]+int'(d1.fast_write))]<={d1.address|10'd1,d1.alpha_blending.pair_depth,d1.alpha_blending.write_tag,1'b1};
      nw[1]<=nw[1]+int'(d1.fast_write)+int'(d1.alpha_blending.pair_write);
      if (d1.alpha_blending.pair_write && d1.read_enable) begin
        if (d1.command_address[9:1] == d1.address[9:1]) $fatal(1,"unexpected overlapping pair word");
        overlap_rw<=overlap_rw+1;
      end
      if(d1.alpha_blending.fast_pair)begin
        dual_win<=dual_win+int'(d1.fast_write && d1.alpha_blending.pair_write);
        one_win<=one_win+int'(d1.fast_write != d1.alpha_blending.pair_write);
        if(d1.alpha_blending.pair_depth==d1.alpha_blending.pair_old_depth)begin
          if(d1.alpha_blending.pair_write!==equal)$fatal(1,"pair equality mode");
          tie_strict<=tie_strict+int'(!equal);
          tie_equal<=tie_equal+int'(equal);
        end
      end
    end
  end
  function automatic logic[31:0] actual_dep(input int i);
    case(i%4)
      0:return d1.alpha_blending.paired_depth.lane[0].depths[i>>2];
      1:return d1.alpha_blending.paired_depth.lane[1].depths[i>>2];
      2:return d1.alpha_blending.paired_depth.lane[2].depths[i>>2];
      default:return d1.alpha_blending.paired_depth.lane[3].depths[i>>2];
    endcase
  endfunction
  function automatic logic[31:0] actual_color(input int i);
    case(i%4)
      0:return d1.alpha_blending.colors[0].paired.lane[0].pixels[i>>2];
      1:return d1.alpha_blending.colors[0].paired.lane[1].pixels[i>>2];
      2:return d1.alpha_blending.colors[0].paired.lane[2].pixels[i>>2];
      default:return d1.alpha_blending.colors[0].paired.lane[3].pixels[i>>2];
    endcase
  endfunction
  function automatic logic[31:0] golden_tag(input int i);
    case(i%4)
      0:return d0.alpha_blending.banked_owner.bank[0].owners[i>>2];
      1:return d0.alpha_blending.banked_owner.bank[1].owners[i>>2];
      2:return d0.alpha_blending.banked_owner.bank[2].owners[i>>2];
      default:return d0.alpha_blending.banked_owner.bank[3].owners[i>>2];
    endcase
  endfunction
  function automatic logic[31:0] actual_tag(input int i);
    case(i%4)
      0:return d1.alpha_blending.banked_owner.bank[0].owners[i>>2];
      1:return d1.alpha_blending.banked_owner.bank[1].owners[i>>2];
      2:return d1.alpha_blending.banked_owner.bank[2].owners[i>>2];
      default:return d1.alpha_blending.banked_owner.bank[3].owners[i>>2];
    endcase
  endfunction
  task automatic planes;
    for(int q=0;q<1024;q++)begin
      if(actual_dep(q)!==d0.alpha_blending.scalar_depth.depths[q] || actual_tag(q)!==golden_tag(q) ||
         actual_color(q)!==d0.alpha_blending.colors[0].scalar.pixels[q])$fatal(1,"plane mismatch address %0d tag=%0d",q,tag);
    end
  endtask
  task automatic clear;
    clearing=1;
    @(negedge clk);clearing=0;
    while(tready!=2'b11)@(negedge clk);
    planes();
  endtask
  task automatic draw(input int a,b,c,d,e,f,input logic[31:0] z0,z1,z2i,input bit wide,eq);
    integer unit;
    width=wide;equal=eq;tag++;placeholder=32'ha5082c13^32'(tag*67891);
    unit=wide?256:16384;
    xs={26'(a*unit),26'(b*unit),26'(c*unit)};ys={26'(d*unit),26'(e*unit),26'(f*unit)};
    zs={z0,z1,z2i};nt='{0,0};nw='{0,0};
    launch=1;
    @(negedge clk);launch=0;
    while(tr_ready!=2'b11 || tready!=2'b11 || d0.fast_pending || d1.fast_pending)begin
      if(tr_ready[1]&&d1.fast_pending)final_wait++;
      @(negedge clk);
    end
    if(nt[0]!=nt[1]||nw[0]!=nw[1])$fatal(1,"accepted fragments/depth write count %p %p",nt,nw);
    for(int j=0;j<nt[0];j++)if(trace_frag[0][j]!==trace_frag[1][j])
      $fatal(1,"ordered depth metadata mismatch tag %0d at %0d (%h %h)",tag,j,trace_frag[0][j],trace_frag[1][j]);
    for(int j=0;j<nw[0];j++)if(trace_write[0][j]!==trace_write[1][j])
      $fatal(1,"ordered winner mismatch tag %0d at %0d",tag,j);
    planes();
  endtask
  initial begin
    logic [9:0] pending;
    logic [31:0] before0,before1,c0,c1;
    logic [31:0] tag0,tag1;
    repeat(3)@(negedge clk);
    reset=0;@(negedge clk);clear();
    // A flat zero-depth triangle can reach WALK before the floor scrub
    // finishes. Let it finish while the very first fragment is stalled.
    vis=0;@(negedge clk);vis=1;force_stall=1;
    fork
      draw(-1,10,-1,-1,-1,10,0,0,0,0,1);
      begin
        wait (frag[1]);
        if (g1.scrub[5] || x[1]!=0 || !(&g1.covered_next) || pair)
          $fatal(1,"did not reach an unpaired head before scrub completed");
        wait (g1.scrub[5]);
        repeat(2) @(negedge clk);
        force_stall=0;
      end
    join
    draw(-8,84,-8,-8,-8,84,'h05500000,'h05500000,'h05500000,0,0);
    draw(-8,84,-8,-8,-8,84,'h05500000,'h05500000,'h05500000,0,0);
    draw(-8,84,-8,-8,-8,84,'h05500000,'h05500000,'h05500000,0,1);
    draw(1,31,11,-1,5,30,'h0a000000,'h24500000,'h00800000,0,0);
    draw(-8,-8,84,-8,84,-8,'hf3000000,'h180fffff,'hbb000001,1,1);
    draw(0,40,9,0,5,31,'h00010000,'hfffffff0,'haabbffff,1,0);
    for (int k = 0; k < 70; k++)
      draw((k*11)%34-4,38-k%6,(k*9)%33-12,(k*7)%7-3,k%25,(20+k%13),
           32'h00c0_0000+32'(k<<12),32'h1000_0000-32'(k<<20),32'h4100_0000+32'(k<<17),k[0],k[1]);
    // Both coordinate guard bands, horizontal edges, reversed winding
    // and a short zero-depth setup must respect the same clipped interval.
    clear();
    draw(-2048,2047,-2048,0,0,2047,0,0,0,0,1);
    draw(-2048,-2048,2047,0,31,31,'h01123456,'h11123456,'h21123456,0,0);
    draw(-131072,131071,-131072,-131072,-131072,131071,0,0,0,1,1);
    draw(-131072,-131072,131071,0,31,31,32'hfffffff0,5,'h21123456,1,0);
    draw(-131072,131071,0,-1,31,0,'h12340000,2,'h2100ffff,1,0);
    span_begin=10'd64;
    draw(-1,10,-1,-1,-1,10,'h12340000,'h12340000,'h12340000,0,1);
    if(nt[1]==0)$fatal(1,"missing nonzero-row visibility coverage");
    span_begin=0;
    // Force reset before a would-be pair write and verify both old pixels survive unchanged.
    clear();
    tag++;placeholder=32'hab673aff;nt='{0,0};nw='{0,0};
    xs={26'(-8*16384),26'(84*16384),26'(-8*16384)};
    ys={26'(-8*16384),26'(-8*16384),26'(84*16384)};
    zs={3{32'haabbccdd}};width=0;launch=1;
    @(negedge clk);launch=0;
    while (!d1.alpha_blending.fast_pair) @(negedge clk);
    if(!d1.alpha_blending.pair_write || !d1.fast_write)$fatal(1,"did not stage two winning pixels");
    pending=d1.address;before0=actual_dep(int'(pending));before1=actual_dep(int'(pending)+1);
    c0=actual_color(int'(pending));c1=actual_color(int'(pending)+1);
    tag0=actual_tag(int'(pending));tag1=actual_tag(int'(pending)+1);
    reset=1;
    repeat(3)@(negedge clk);
    if(actual_dep(int'(pending))!==before0 || actual_dep(int'(pending)+1)!==before1 ||
       actual_color(int'(pending))!==c0 || actual_color(int'(pending)+1)!==c1 ||
       actual_tag(int'(pending))!==tag0 || actual_tag(int'(pending)+1)!==tag1)
      $fatal(1,"reset failed to kill pair");
    reset_killed++;
    reset=0;clear();
    draw(1,34,7,0,8,31,'h00400000,'h90000000,'h88800000,0,0);
    if(!(pairs>0 && odd>0 && tail>0 && stalls>0 && wide_pairs>0 && tie_strict>0 &&
         tie_equal>0 && dual_win>0 && one_win>0 && final_wait>0 && reset_killed>0 && overlap_rw>0))$fatal(1,"missing coverage");
    $display("PASS pairs=%0d odd=%0d even-tail=%0d stalled=%0d wide=%0d strict_tie=%0d equal_tie=%0d dual_win=%0d one_win=%0d final_retire_wait=%0d reset=%0d disjoint read/write=%0d",
      pairs,odd,tail,stalls,wide_pairs,tie_strict,tie_equal,dual_win,one_win,final_wait,reset_killed,overlap_rw);
    $finish;
  end
  initial begin repeat(500000)@(posedge clk);$fatal(1,"timeout"); end
endmodule
