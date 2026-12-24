module fes_holly_texture_stream_tb;
    localparam int SAMPLES = 48;
    localparam int VQ_TEST_INDEX = 4 * 'h203 + 1024;
    localparam int VQ_TEST_BOOK = 4 * ('h203 + 'h80);
    logic clk;
    logic reset = 1;
    logic fragment_valid, fragment_ready, color_valid, color_ready, dividing;
    logic read_valid, read_ready;
    logic [28:0] read_address;
    logic [255:0] read_data;
    logic [31:0] color;
    logic [2:0][34:0] weight_set [SAMPLES];
    logic [2:0][34:0] weights;
    logic [2:0][23:0] depth;
    logic signed [2:0][17:0] u, v;
    logic [62:0] material;
    logic [1:0] texture_format, palette_format = 0;
    logic [3:0] palette_wstrb = 0;
    logic [9:0] palette_word;
    logic [31:0] palette_data;
    logic indexed_texture = 0;
    logic [5:0] palette_bank = 0;
    logic linear_texture, packed_gouraud, half_offset, stall, vq, mipmapped;
    logic [3:0] mip_drop = 0;
    logic mip_pending = 0;
    logic test_invalidate = 0, test_vram_write = 0, test_index_override = 0, test_book_override = 0;
    logic [22:0] test_write_word;
    logic [15:0] test_index_data;
    int test_index_address = VQ_TEST_INDEX;
    logic [2:0][31:0] face;
    logic [2:0][31:0] offset;
    logic [7:0] fog_alpha;
    int sent, received, clock_count, test_batch, vq_quads, vq_pairs, decoded_hits, raw_hits, taken;
    logic active;
`ifdef FES_TEST_CITY_SAMPLER
    // Direct quads retire at the footprint queue. Linear and VQ samples
    // still retire on the ordinary path. Count each reuse exactly once.
    wire repeat_quad = dut.queue_pop && dut.footprints.reuse_last[dut.footprints.rd];
    wire queued_pair = dut.footprints.count == 2 && !dut.footprints.push &&
        dut.footprints.reuse_last[dut.footprints.rd] &&
        dut.footprints.reuse_last[!dut.footprints.rd];
    int popped;
    always @(posedge clk) begin
        if (!active) popped <= 0;
        else if (dut.queue_pop) popped <= popped + 1;
        if (active) assert (!(repeat_quad && dut.footprint_hit));
    end
`else
    wire repeat_quad = 1'b0;
`endif
    logic hold_color = 0;
    logic snoop_fill_check = 0;
    logic [5:0] snoop_fill_slot;
    logic [100:0] snoop_fill_entry;
    int raw_cycles, seam_folds, snoop_folds, blocked_quads, released_quads;
    wire raw_collision = vq && material[62] && dut.sample_state == dut.FETCH &&
        dut.texel_valid && !dut.filter_quad && !(&dut.response_tap) &&
        dut.decoded_vq_fill &&
        dut.decoded_slot(dut.vq_next_index_byte) == dut.decoded_write_slot;
    logic [31:0] expected [SAMPLES];

    initial begin
        clk = 0;
        forever #5ns clk = !clk;
    end
    assign fragment_valid = active && sent < SAMPLES;
    assign weights = weight_set[sent < SAMPLES ? sent : 0];
    assign read_ready = read_valid && (!stall || (clock_count % 11 > 6));
    assign color_ready = !hold_color && (!stall || (material[62] ? clock_count % 71 > 54 : clock_count % 23 > 12));

    logic [1:0] uv_half = 0;
`ifdef FES_TEST_CITY_SAMPLER
    logic shade_request_valid, shade_request_ready, shade_response_valid, shade_response_ready;
    logic [2:0][23:0] shade_request_weights;
    logic [2:0][63:0] shared_channels;
    logic [2:0][34:0] shared_weights;
    logic [63:0] shade_response_color;
    for (genvar n=0;n<3;n++) begin : color_input
        assign shared_channels[n] = {offset[n],face[n]};
        assign shared_weights[n] = {11'b0,shade_request_weights[n]};
    end
    fes_holly_gouraud_shared shared_gouraud (
        .slot_in(1'b0),.slot_out(1'b0),
        .clk,.reset,.cancel(1'b0),
        .in_valid(shade_request_valid),.tex(1'b1),
        .out_take(shade_response_ready),.area('0),
        .weights(shared_weights),.channels(shared_channels),
        .in_ready(shade_request_ready),.out_valid(shade_response_valid),
        .out_zero(),.result(shade_response_color)
    );
`endif
    fes_holly_texture dut (
`ifdef FES_TEST_CITY_SAMPLER
        .bank_id(1'b0), .retiring(1'b0), .join_setup(1'b0),
        .texture_offer(1'b0), .offer_tag('0),
        .width_base(4'd3+{1'b0,material[57:55]}), .height_base(4'd3+{1'b0,material[54:52]}),
        .vq_index_page(material[19:8]+12'd1),
        .interpolate_shade(packed_gouraud &&
             (face[0]!=face[1] || face[0]!=face[2] || offset[0]!=offset[1] || offset[0]!=offset[2])),
        .front_u(u), .front_v(v), .joined_launch(), .footprint_push(), .ordinary_color(),
        .dual_enable(1'b0), .second_ready(1'b0), .second_valid(), .second_address(),
        .project_quad('0), .geom_sorted(1'b0), .geom_road(1'b0), .geom_uv_shift('0),
        .geom_u_center('0),.geom_v_center('0),
        .shade_request_valid, .shade_request_ready, .shade_request_weights,
        .shade_response_ready, .shade_response_valid, .shade_response_color,
        .caption_direct(1'b0), .caption_req_ready(1'b0), .caption_result_valid(1'b0),
        .caption_result_u('0), .caption_result_v('0),
        .caption_req_fire(), .caption_req_x(), .caption_req_y(), .caption_result_ready(),
`endif
        .shade_instruction(2'd3),
        .ignore_texture_alpha(1'b0), .ignore_vertex_alpha(1'b0),
        .perspective_dividing(dividing), .clk, .reset,
        .invalidate_all(test_invalidate), .write_valid(test_vram_write), .write_word(test_write_word), .write_span(3'b0),
        .fragment_valid, .fragment_ready, .weights, .depth, .u, .v, .material, .uv_half,
        .palette_wstrb, .palette_word, .palette_data, .palette_format, .indexed_texture, .palette_bank,
        .texture_format, .linear_texture, .packed_gouraud, .half_offset, .vq, .mipmapped, .mip_drop, .mip_pending,
        .project_q('0), .project_parity('0), .geom_mate(1'b0),
        .geom_wait(1'b0), .geom_enable(1'b0), .geom_track(1'b0), .geom_clear(1'b0),
        .geom_small(1'b0), .geom_coeff('0), .geom_exp('0),
        .vertex_colors(face), .vertex_offsets(offset),
        .read_valid, .read_ready, .read_address, .read_data, .color_valid, .color_ready, .color, .fog_alpha
    );

    function automatic logic [15:0] memory_texel(input int address);
        if (test_index_override && address == test_index_address) return test_index_data;
        if (test_book_override && address == VQ_TEST_BOOK) return 16'h7654;
        return 16'(((address << 1)*17573) ^ (address >> 4));
    endfunction
    for (genvar i = 0; i < 16; ++i) begin : memory_beat
        wire [21:0] address = read_address[22:1] + 22'(i);
        assign read_data[16*i+:16] = memory_texel(int'(address));
    end

    // Model the fixed-point weight precision, then use mathematical signed
    // division and addressing rather than the RTL's radix-four stages.
    function automatic int wrap(input int c, size, input bit clamp, flip);
        int mask;
        mask = size - 1;
        if (clamp) return c < 0 ? 0 : c > mask ? mask : c;
        return flip && (c & size) != 0 ? (~c & mask) : (c & mask);
    endfunction

    function automatic logic [31:0] palette_value(input int address);
        return (address * 32'h3f5a78b1) ^ 32'h47c25a83;
    endfunction

    function automatic logic [7:0] clip_byte(input int value);
        return 8'(value < 0 ? 0 : value > 255 ? 255 : value);
    endfunction

    function automatic logic [31:0] lookup(input int column, row, dw, dh);
        int x, y, minor, upper, texel, base_word, mip_block_count;
        logic [15:0] word_at;
        x = wrap(column, 1 << dw, material[59], material[61]);
        y = wrap(row, 1 << dh, material[58], material[60]);
        if (linear_texture && texture_format == 3 && palette_bank[4:0] != 0)
            texel = y * 32 * int'(palette_bank[4:0]) + x;
        else if (linear_texture) texel = (y << dw) + x;
        else begin
            minor = dw < dh ? dw : dh;
            upper = dw > dh ? x : y;
            texel = (upper >> minor) << (2 * minor);
            for (int i = 0; i < minor; ++i)
                texel |= (((x >> i) & 1) << (2*i+1)) | (((y >> i) & 1) << (2*i));
        end
        base_word = 4*int'(material[19:0]);
        // Sum the smaller levels, including the three padding texels before
        // 1x1. VQ uses one byte per four texels and a 2048-byte codebook.
        mip_block_count = mipmapped ? ((1 << (2 * dw)) + 8) / 12 : 0;
        if (vq) begin
            logic [15:0] indices;
            logic [7:0] code;
            int index_byte;
            index_byte = base_word*2 + 2048 + mip_block_count + texel/4;
            indices = memory_texel((index_byte/2) & 32'h003fffff);
            code = (index_byte & 1) != 0 ? indices[15:8] : indices[7:0];
            word_at = memory_texel((base_word + int'(code)*4 + (dw == 0 ? 3 : texel & 3)) & 32'h003fffff);
        end else word_at = memory_texel((base_word + (dw == 0 ? 3 : mip_block_count*4) + texel) & 32'h003fffff);
        if (indexed_texture) begin
            int index;
            logic [31:0] entry;
            // Each packed level follows three pad texels and all smaller squares.
            if (mipmapped) begin
                texel += 3;
                for (int level = 0; level < dw; level++) texel += 1 << (2*level);
            end
            if (texture_format == 1) begin
                word_at = memory_texel(base_word + texel/4);
                index = int'(palette_bank)*16 + ((int'(word_at) >> ((texel%4)*4)) & 15);
            end else begin
                word_at = memory_texel(base_word + texel/2);
                index = int'(palette_bank[5:4])*256 + ((int'(word_at) >> ((texel%2)*8)) & 255);
            end
            entry = palette_value(index);
            if (palette_format == 3) return entry;
            word_at = entry[15:0];
        end else if (texture_format == 3) begin
            int step_x, luma, cb, cr;
            step_x = linear_texture ? 1 : 2;
            luma = int'(word_at[15:8]);
            cb = (int'(memory_texel(base_word + (texel & ~step_x))) & 255) - 128;
            cr = (int'(memory_texel(base_word + (texel | step_x))) & 255) - 128;
            return {8'hff,clip_byte(luma + ((11*cr) >>> 3)),
                    clip_byte(luma - ((11*cb + 22*cr) >>> 5)),clip_byte(luma + ((110*cb) >>> 6))};
        end
        case (indexed_texture ? palette_format : texture_format)
            0: return {{8{word_at[15]}}, word_at[14:10], word_at[14:12],
                       word_at[9:5], word_at[9:7], word_at[4:0], word_at[4:2]};
            1: return {8'hff, word_at[15:11], word_at[15:13],
                       word_at[10:5], word_at[10:9], word_at[4:0], word_at[4:2]};
            default: return {word_at[15:12], word_at[15:12], word_at[11:8], word_at[11:8],
                             word_at[7:4], word_at[7:4], word_at[3:0], word_at[3:0]};
        endcase
    endfunction

    function automatic logic [31:0] predict(input logic [2:0][34:0] w);
        longint scaled [3];
        longint hi, d, nu, nv;
        int x, y, dw, dh, fx, fy, ch, su, sv, shift;
        logic [31:0] rgba [4], shade;
        hi = 0;
        for (int i = 0; i < 3; ++i) begin
            scaled[i] = longint'(w[i]) * longint'(depth[i]);
            hi |= scaled[i];
        end
        shift = 0;
        for (int i = 0; i < 59; ++i)
            if (hi[i]) shift = 58 - i;
        d = 0;
        nu = 0;
        nv = 0;
        for (int i = 0; i < 3; ++i) begin
            longint wn;
            wn = (scaled[i] << shift) >> 35;
            d += wn;
            nu += wn * longint'($signed(u[i]));
            nv += wn * longint'($signed(v[i]));
        end
        dw = int'(material[57:55]) + 3 - (mipmapped ? int'(mip_drop) : 0);
        dh = mipmapped ? dw : int'(material[54:52]) + 3;
        x = ((d == 0 ? 0 : int'(nu / d)) << (dw + int'(uv_half[0]))) >>> 9;
        y = ((d == 0 ? 0 : int'(nv / d)) << (dh + int'(uv_half[1]))) >>> 9;
        if (material[62] && half_offset) begin
            x -= 16;
            y -= 16;
        end
        fx = x & 31;
        fy = y & 31;
        x >>>= 5;
        y >>>= 5;
        for (int i = 0; i < 4; ++i)
            rgba[i] = lookup(x + (i & 1), y + (i >> 1), dw, dh);
        shade = packed_gouraud && d != 0 ? face[0] : material[51:20];
        if (test_batch inside {445, 489}) shade = w[2] != 0 ? face[2] : w[1] != 0 ? face[1] : face[0];
        for (int i = 0; i < 4; ++i) begin
            int row0, row1;
            row0 = ((32-fx)*int'(rgba[0][8*i+:8]) + fx*int'(rgba[1][8*i+:8])) >> 5;
            row1 = ((32-fx)*int'(rgba[2][8*i+:8]) + fx*int'(rgba[3][8*i+:8])) >> 5;
            su = material[62] ? ((32-fy)*row0 + fy*row1) >> 5 : int'(rgba[0][8*i+:8]);
            sv = int'(shade[8*i+:8]);
            ch = ((su + int'(i == 3 && su == 255)) * (sv + int'(sv == 255))) >> 8;
            if (i < 3) ch += int'(offset[(test_batch inside {445, 489}) ? (w[2] != 0 ? 2 : w[1] != 0 ? 1 : 0) : 0][8*i+:8]);
            predict[8*i+:8] = ch > 255 ? 8'hff : 8'(ch);
        end
    endfunction

    assert property (@(posedge clk) disable iff (reset)
        color_valid && !color_ready |=> color_valid && $stable({color,fog_alpha}));

    task automatic change_footprint_index(input int first_changed_sample);
        logic [31:0] old_color;
        old_color = expected[first_changed_sample];
        // The mipmapped 8x8 level follows six smaller index bytes.
        test_index_address = VQ_TEST_INDEX + 3;
        test_write_word = 23'(test_index_address / 2);
        test_index_data = memory_texel(test_index_address) ^ 16'h00ff;
        test_index_override = 1;
        test_vram_write = 1;
        #1;
        assert (!dut.footprint_hit);
        for (int n=first_changed_sample; n<SAMPLES; n++)
            expected[n] = predict(weight_set[n]);
        assert (expected[first_changed_sample] != old_color)
            else $fatal(1, "index mutation must change sample %0d", first_changed_sample);
    endtask

    assert property (@(posedge clk) disable iff (reset)
        test_batch == 470 && raw_collision |=>
            dut.vq_state == dut.VQ_ADDRESS && dut.decoded_vq_read);
    assert property (@(posedge clk) disable iff (reset)
        test_batch == 471 && dut.fold_vq_address && test_vram_write |=>
            !dut.decoded_read_valid && dut.decoded_vq_valid == 0 && !dut.decoded_fill_allowed);
    assert property (@(posedge clk) disable iff (reset)
        test_batch == 472 && dut.fold_vq_address |=>
            dut.vq_state == dut.VQ_INDEX && dut.vq_index_byte == 23'h1818 && dut.vq_second_half);
    assert property (@(posedge clk) disable iff (reset)
        test_batch == 473 && dut.sample_state == dut.QUAD_ROW1 && !dut.row_ready |=>
            dut.sample_state == dut.ROW_SUM && !dut.quad_tail);

    always @(posedge clk) begin
        snoop_fill_check <= active && test_batch == 471 && dut.fold_vq_address && test_vram_write;
        if (snoop_fill_check)
            assert (dut.decoded_vq[snoop_fill_slot] == snoop_fill_entry)
                else $fatal(1, "snoop allowed the concurrent decoded RAM write");
        if (active && test_batch == 470 && raw_collision) begin
            assert (!dut.fold_vq_address && !dut.decoded_vq_read);
            assert (dut.vq_index_byte == 23'h1a02 && dut.vq_next_index_byte == 23'h1958);
            raw_cycles <= raw_cycles + 1;
        end
        if (active && test_batch == 471 && dut.fold_vq_address && test_vram_write) begin
            assert (dut.vq_block_fill && dut.decoded_vq_fill && dut.decoded_vq_read);
            snoop_fill_slot <= dut.decoded_write_slot;
            snoop_fill_entry <= dut.decoded_vq[dut.decoded_write_slot];
            snoop_folds <= snoop_folds + 1;
        end
        if (active && test_batch == 472 && dut.fold_vq_address) begin
            assert (dut.vq_index_byte == 23'h1822 && dut.vq_next_index_byte == 23'h1818);
            assert (dut.vq_first_half && dut.vq_pair_x && dut.response_tap == 0);
            seam_folds <= seam_folds + 1;
        end
        if (active && test_batch == 473) begin
            if (dut.sample_state == dut.QUAD_ROW1 && !dut.row_ready) begin
                assert (!dut.early_quad_take && !dut.take_uv);
                blocked_quads <= blocked_quads + 1;
            end
            if (dut.early_quad_take && !hold_color) released_quads <= released_quads + 1;
        end
        clock_count <= clock_count + 1;
        if (read_valid)
            assert (read_address[28:23] == 6'h08 && read_address[4:0] == 0)
                else $fatal(1, "unaligned or non-VRAM cache request");
        if (!active) begin
            sent <= 0;
            received <= 0;
            vq_quads <= 0;
            vq_pairs <= 0;
            decoded_hits <= 0;
            raw_hits <= 0;
            taken <= 0;
        end else begin
            if (fragment_valid && fragment_ready) sent <= sent + 1;
            if (vq && dut.quad_response && !dut.footprint_hit && dut.vq_quad) vq_quads <= vq_quads + 1;
            if (vq && dut.quad_response && !dut.footprint_hit && dut.vq_second_half) vq_pairs <= vq_pairs + 1;
            if (dut.take_uv) taken <= taken + 1;
            if (dut.footprint_hit || repeat_quad) raw_hits <= raw_hits + 1;
            if (dut.decoded_vq_hit) decoded_hits <= decoded_hits + 1;
            if (color_valid && color_ready) begin
                assert (received < sent && color == expected[received])
                    else $fatal(1, "batch %d bilinear=%b result %d wanted %h got %h",
                                test_batch, material[62], received, expected[received], color);
                if (test_batch inside {445, 489}) begin
                    assert (fog_alpha == offset[weight_set[received][2] != 0 ? 2 :
                                                weight_set[received][1] != 0 ? 1 : 0][31:24]);
                end else begin
                    assert (fog_alpha == offset[0][31:24]);
                end
                received <= received + 1;
            end
        end
    end

    initial begin
        #20000000ns;
        $fatal(1, "texture stream timed out");
    end

    initial begin
        logic [31:0] alias_color;
        repeat (3) @(negedge clk);
        reset = 0;
        for (int entry=0; entry<1024; ++entry) begin
            palette_word = 10'(entry);
            palette_data = palette_value(entry) ^ 32'hff00ff00;
            palette_wstrb = 4'b0101;
            @(negedge clk);
            palette_data = palette_value(entry) ^ 32'h00ff00ff;
            palette_wstrb = 4'b1010;
            @(negedge clk);
        end
        palette_wstrb = 0;
        for (int batch = 0; batch <= 542; ++batch) begin
            int start_cycle;
`ifndef FES_TEST_CITY_SAMPLER
            if (batch inside {[479:490]}) continue;
`endif
            test_batch = batch;
            uv_half = 0;
            mip_drop = 0;
            stall = batch != 0 && batch != 257;
            material = {batch > 256 && (batch % 5 != 0), 4'($urandom), 6'($urandom),
                        32'($urandom), 20'($urandom)};
            linear_texture = 1'($urandom);
            vq = batch > 384 && (batch % 3 != 0);
            mipmapped = batch > 384 && (batch % 2 == 0 || !vq);
            if (vq || mipmapped) linear_texture = 0;
            half_offset = 1'($urandom);
            texture_format = 2'($urandom_range(0,2));
            packed_gouraud = 1'($urandom);
            face[0] = $urandom;
            face[2:1] = {2{face[0]}};
            offset[0] = $urandom;
            offset[2:1] = {2{offset[0]}};
            for (int i = 0; i < 3; ++i) begin
                depth[i] = 24'($urandom);
                u[i] = batch == 0 ? 18'd7 : batch % 3 == 0 ? 18'(-1-batch) : 18'($urandom);
                v[i] = batch == 0 ? 18'd7 : batch % 5 == 0 ? 18'(-16384+batch) : 18'($urandom);
            end
            // Same-line quads at (1.25, 1.25), then quads crossing a
            // Morton block at (3.8125, 2.75). Both use the same 8x8 texture.
            if (batch == 257 || batch == 258) begin
                material = {1'b1, 4'b0, 6'b0, 32'hffffffff, 20'h200};
                linear_texture = 0;
                half_offset = 0;
                packed_gouraud = 0;
                u = {3{batch == 257 ? 18'd2560 : 18'd7808}};
                v = {3{batch == 257 ? 18'd2560 : 18'd5632}};
            end
            // Same VQ 2x2 at (0.25, 0.25), then across the 2x2 boundary
            // at (1.75, 0.25). The latter also uses mip-base and stalls.
            if (batch inside {[439:478]}) begin
                material = {1'b1, 4'b0, 6'b0, 32'hffffffff, 20'h203};
                stall = batch == 440;
                linear_texture = 0;
                vq = 1;
                mipmapped = batch == 440;
                half_offset = 0;
                packed_gouraud = 0;
                u = {3{batch == 439 ? 18'd512 : 18'd3584}};
                v = {3{18'd512}};
            end
            // Warm an index, change its code, then change codebook data at
            // that code's address. Each write must expire both local buffers.
            if (batch inside {[441:443]}) begin
                material[62] = 0;
                u = '0;
                v = '0;
                if (batch == 442) begin
                    assert (dut.vq_memo_valid && dut.vq_memo_address == 22'(VQ_TEST_INDEX))
                        else $fatal(1, "VQ index was not cached before the write");
                end
                if (batch == 443) begin
                    assert ((dut.vq_block_valid[0] && dut.vq_block_tag[0] == 20'(VQ_TEST_BOOK / 4)) ||
                            (dut.vq_block_valid[1] && dut.vq_block_tag[1] == 20'(VQ_TEST_BOOK / 4)))
                        else $fatal(1, "VQ block was not cached before the write");
                    test_book_override = 1;
                    test_write_word = 23'(VQ_TEST_BOOK / 2);
                end else begin
                    test_index_override = 1;
                    test_index_data = batch == 441 ? 16'h4411 : 16'h4480;
                    test_write_word = 23'(VQ_TEST_INDEX / 2);
                end
                test_vram_write = 1;
                @(negedge clk);
                assert (!dut.vq_memo_valid && dut.vq_block_valid == 0 && dut.decoded_vq_valid == 0)
                    else $fatal(1, "VRAM write did not expire the saved VQ data");
                test_vram_write = 0;
            end
            if (batch inside {[444:445]}) begin
                // Crossing only Y is also a pair. Crossing both axes still
                // needs four blocks and must not enter the gather path.
                test_index_override = 0;
                test_book_override = 0;
                stall = 1;
                mipmapped = 1;
                u = {3{batch == 444 ? 18'd512 : 18'd3584}};
                v = {3{18'd3584}};
            end
            if (batch inside {[446:448]}) begin
                test_index_override = 0;
                test_book_override = 0;
                material[62] = 0;
                material[19:0] = batch == 446 ? 20'h300 : batch == 447 ? 20'h301 : 20'h155;
                mipmapped = 0;
                texture_format = 1;
                stall = batch == 448;
                u = {3{batch == 446 ? 18'd8192 : 18'd0}};
                v = '0;
            end
            if (batch inside {[449:464]}) begin
                // Exercise each level of an 8x8 chain through both filter
                // modes and both layouts, including the padded 1x1 level.
                material[62] = (batch-449) % 8 >= 4;
                material[57:55] = 0;
                material[19:0] = 20'h260;
                test_index_override = 0;
                test_book_override = 0;
                vq = batch >= 457;
                mipmapped = 1;
                mip_drop = 4'((batch-449) % 4);
                stall = 1;
                u = {3{18'd5312}};
                v = {3{18'd8052}};
            end
            // The index bytes at $2800 and $2840 coexist in the folded
            // decoded cache. $2842 occupies $2800's slot with another tag.
            // Read A, B, A, C, A from one 32x32 VQ texture and one codebook.
            if (batch inside {[465:469]}) begin
                material = {1'b1, 4'b0, 3'd2, 3'd2, 32'hffffffff, 20'h400};
                texture_format = 1;
                stall = 0;
                u = {3{batch == 468 ? 18'd1152 : 18'd128}};
                v = {3{batch inside {466, 468} ? 18'd8320 : 18'd128}};
            end
            if (batch inside {[470:473]}) begin
                // The rectangular wrapped 32x64 seam uses index bytes
                // 1a02/1958, distinct tags of the same decoded RAM slot.
                if (batch == 470) begin
                    material[57:52] = {3'd2,3'd3};
                    u = {3{18'd16256}}; // u=31.75
                    v = {3{18'd12352}}; // v=48.25
                end else begin
                    u = {3{batch == 473 ? 18'd512 : 18'd15872}}; // u=0.25 or 7.75
                    v = {3{18'd512}};
                end
                test_write_word = 0;
                test_vram_write = 1;
                @(negedge clk);
                test_vram_write = 0;
                hold_color = batch == 473;
            end
            if (batch inside {446, 448, 465}) begin
                test_write_word = 0;
                test_vram_write = 1;
                @(negedge clk);
                test_vram_write = 0;
            end
            if (batch == 439) begin
                // Three different fractions of the same quad, chosen by weights.
                u = {18'd1856,18'd960,18'd192};
                v = {18'd256,18'd832,18'd1728};
            end
            if (batch == 445) begin
                // Four separate taps and a different shade/offset for each sample.
                packed_gouraud = 1;
                face = {32'hff80c0ff,32'hff40c050,32'hffb09020};
                offset = {32'h8a050306,32'h42010b08,32'hff100503};
            end
            if (batch inside {[474:478]}) begin
                uv_half = batch == 474 ? 2'b01 : batch == 475 ? 2'b10 :
                          batch == 478 ? 2'b00 : 2'b11;
                // Both negative and positive sample axes, mirrored repeat,
                // rectangular and VQ mipped textures, bus/output stalls.
                material = {1'b1, 4'b1100, 3'd3, 3'd2, 32'hffffffff, 20'h555};
                texture_format = 1;
                mipmapped = batch >= 476;
                vq = batch >= 476;
                mip_drop = mipmapped ? 1 : 0;
                half_offset = 1;
                stall = 1;
                u = {-18'sd81911,18'sd99521,-18'sd124512};
                v = {18'sd122313,-18'sd94134,18'sd71211};
            end
            if (batch inside {[479:490]}) begin
                // Twiddled quad, recoding, VQ/direct tag transitions, linear
                // wrap, mirror, clamp, mip, write during hit, clear, Gouraud.
                material = {1'b1, 4'b0, 6'b0, 32'hffffffff, 20'h2b4};
                linear_texture = batch inside {483,484,485};
                vq = batch == 481;
                mipmapped = batch == 486;
                half_offset = 0;
                packed_gouraud = batch == 489;
                texture_format = batch==480 ? 2 : 1;
                offset = 0;
                stall = batch != 479;
                depth = {3{24'd2345678}};
                u = {18'd1856,18'd960,18'd192};
                v = {18'd256,18'd832,18'd1728};
                if (batch inside {483,484,485}) begin
                    u = {18'd16192,18'd15296,18'd14528};
                    v = {-18'sd1600,-18'sd64,-18'sd960};
                    if (batch==484) material[61:58] = 4'b1100;
                    if (batch==485) material[61:58] = 4'b0011;
                end
                if(batch == 486) begin
                    material[57:52] = 6'b001001;
                    mip_drop = 1;
                end
                if(batch == 489) begin
                    face = {32'hff80c0ff,32'hff40c050,32'hffb09020};
                    offset = {32'h8a050306,32'h42010b08,32'hff100503};
                end
            end
            // Each palette format, both index sizes, and both YUV layouts.
            // Vary the low address bits on every request under backpressure.
            if (batch >= 491) begin
                indexed_texture = batch < 507;
                palette_format = 2'((batch-491)/4);
                palette_bank = indexed_texture ? 6'h35 : 0;
                texture_format = !indexed_texture ? 3 : batch[1] ? 1 : 2;
                linear_texture = !indexed_texture && batch[1];
                material = {batch[0],4'b0,3'd2,3'd1,32'hffffffff,20'h0555};
                vq = 0;
                mipmapped = 0;
                offset = 0;
                packed_gouraud = 0;
                u = {18'd757,18'd2652,18'd335};
                v = {18'd5524,18'd1633,18'd17};
            end
            // Point and bilinear pairs. Exercise the minimum, movie and
            // maximum nonzero pitches and a 1024-wide natural layout.
            if (batch inside {[511:518]}) begin
                linear_texture = 1;
                case (batch)
                    511,512: palette_bank = 1;
                    513,514: palette_bank = 10;
                    515,516: palette_bank = 31;
                    default: palette_bank = 0;
                endcase
                material[57:52] = batch <= 514 ? {3'd6,3'd5} : {3'd7,3'd7};
                u = {-18'sd1835,18'sd16601,18'sd10175};
                v = {18'sd16383,-18'sd45,18'sd15424};
            end
            // Both index widths, point and bilinear, through the 1x1 tail.
            if (batch > 518) begin
                indexed_texture = 1;
                texture_format = batch[1] ? 1 : 2;
                palette_bank = 6'h35;
                linear_texture = 0;
                mipmapped = 1;
                mip_drop = 4'((batch - 519) / 4);
                stall = 1;
            end
            for (int n = 0; n < SAMPLES; ++n) begin
                for (int i = 0; i < 3; ++i)
                    weight_set[n][i] = (batch inside {439,445,[479:490]}) ? (i==n%3 ? (35'd1 << 30) : 0) :
                                       (batch inside {[439:478]}) ? (35'd1 << 30) :
                                       n % 17 == 0 ? 0 : 35'({$urandom,$urandom} >> ($urandom_range(0,25)));
                expected[n] = predict(weight_set[n]);
            end
            // These share an absolute index byte (offset 8 from base $300,
            // zero from $301), but resolve through different codebooks.
            if (batch == 446) alias_color = expected[0];
            if (batch == 447) assert (expected[0] != alias_color);
            start_cycle = clock_count;
            if (batch inside {[449:464]}) begin
                active = 1;
                mip_pending = 1;
                mip_drop = 0;
                repeat (28) begin
                    @(negedge clk);
                    assert (!read_valid && !color_valid)
                        else $fatal(1, "mip address issued before the selected level was available");
                end
                mip_drop = 4'((batch-449) % 4);
                mip_pending = 0;
            end else active = 1;
            // Change the first tap while a raw hit is pending. A write
            // installs new data, then an invalidation restores the original.
`ifdef FES_TEST_CITY_SAMPLER
            if (batch inside {488,490}) begin
                // Wait for two unconsumed repeats with no simultaneous push.
                // The write or flush must kill both and no earlier result.
                do @(negedge clk); while (!queued_pair || popped==0);
                if (batch == 488) begin
                    test_index_address = 4 * int'(material[19:0]);
                    test_write_word = 23'(test_index_address/2);
                    test_index_data = memory_texel(test_index_address) ^ 16'hffff;
                    test_index_override = 1;
                    test_vram_write = 1;
                end else begin
                    test_index_override = 0;
                    test_invalidate = 1;
                end
                #1;
                assert (!dut.footprint_hit && !dut.queue_pop && !dut.queue_full_quad && popped < SAMPLES-1);
                assert (&dut.footprints.killed[dut.footprints.rd]);
                assert (&dut.footprints.killed[!dut.footprints.rd]);
                assert (expected[popped] != predict(weight_set[popped]));
                assert (expected[popped+1] != predict(weight_set[popped+1]));
                for (int n=popped; n<SAMPLES; n++) expected[n]=predict(weight_set[n]);
                @(negedge clk);
                test_vram_write = 0;
                test_invalidate = 0;
                assert (!dut.footprint_valid);
                assert (!dut.footprints.reuse_last[dut.footprints.rd]);
                assert (!dut.footprints.reuse_last[!dut.footprints.rd]);
            end
`endif
            if (batch == 440) begin
                do @(negedge clk); while (!dut.footprint_pending);
                test_invalidate = 1;
                #1; assert (!dut.footprint_hit);
                @(negedge clk);
                test_invalidate = 0;
                assert (!dut.footprint_valid);
            end
            if (batch == 445) begin
                // Only tap zero reads the changed byte. Once the sampler
                // has consumed it, this sample keeps its old top-left texel.
                do @(negedge clk); while (!dut.footprint_response || dut.response_tap != 1);
                change_footprint_index(taken);
                @(negedge clk);
                test_vram_write = 0;
                assert (!dut.footprint_fill && !dut.footprint_valid);
                do @(negedge clk); while (!dut.take_uv);
                assert (!dut.footprint_valid);
                // Then invalidate a previously matched first request before
                // raw data can be consumed. It must issue fresh VQ reads.
                do @(negedge clk); while (!dut.footprint_pending);
                change_footprint_index(taken-1);
                @(negedge clk);
                test_vram_write = 0;
                assert (!dut.footprint_valid);
            end
            if (batch == 448) begin
                do @(negedge clk); while (dut.vq_state != dut.VQ_TEXEL_WAIT || dut.cache_texel_valid);
                assert (dut.decoded_fill_allowed && dut.decoded_vq_valid == 0);
                // Invalidate while the first codebook response is in flight.
                // The unrelated write leaves the color unchanged, but must
                // stop the older transaction filling the decoded cache.
                test_vram_write = 1;
                @(negedge clk);
                test_vram_write = 0;
                while (dut.vq_state == dut.VQ_TEXEL_WAIT) begin
                    assert (!dut.decoded_vq_fill);
                    @(negedge clk);
                end
                assert (dut.decoded_vq_valid == 0);
            end
            if (batch == 471) begin
                do @(negedge clk); while (!dut.fold_vq_address || !dut.vq_block_fill);
                // No texture byte changes. The same edge would otherwise
                // install one decoded entry and read the next entry.
                test_vram_write = 1;
                @(negedge clk);
                test_vram_write = 0;
            end
            if (batch == 473) begin
                do @(negedge clk); while (dut.sample_state != dut.QUAD_ROW1 || dut.row_ready);
                @(negedge clk);
                repeat (3) begin
                    assert (dut.sample_state == dut.ROW_SUM && !dut.row_ready && !dut.take_uv);
                    @(negedge clk);
                end
                hold_color = 0;
                #1;
                assert (dut.sample_state == dut.ROW_SUM && dut.row_ready &&
                        !dut.quad_tail && dut.launch_vertical)
                    else $fatal(1, "blocked quad did not resume through the ordinary row-sum path");
            end
            while (received < SAMPLES) @(negedge clk);
            if (batch == 0) begin
                $display("48 same-line point lookups retired in %0d clocks", clock_count - start_cycle);
                assert (clock_count - start_cycle <= 128)
                    else $fatal(1, "48 same-line point lookups took %d cycles", clock_count - start_cycle);
            end
            if (batch inside {[479:490]}) begin
                $display("Bilinear reuse batch %0d hits=%0d/%0d", batch, raw_hits, received);
                assert (expected[2]!=expected[1] || expected[0]!=expected[1] || batch inside {484,485});
                // Every change of layout or addressing forces one
                // miss. Changing only format or shading preserves all taps.
                if (batch inside {488,490}) begin
                    assert (raw_hits == SAMPLES-2);
                end else if (batch inside {480,489}) begin
                    assert (raw_hits == SAMPLES);
                end else begin
                    assert (raw_hits == SAMPLES-1);
                end
            end
            if (batch == 257) begin
                $display("48 same-line bilinear lookups retired in %0d clocks", clock_count - start_cycle);
                assert (clock_count - start_cycle <= 380)
                    else $fatal(1, "bilinear first-tap lookahead stalled the same-line stream");
            end
            if (batch == 439)
                assert (clock_count - start_cycle <= 200)
                    else $fatal(1, "first VQ taps stalled a one-block bilinear stream");
            if (batch inside {[465:469]})
                assert (decoded_hits == (batch == 467 ? SAMPLES : SAMPLES - 1))
                    else $fatal(1, "folded VQ collision in batch %0d: %0d hits", batch, decoded_hits);
            if (batch inside {439, 440, 444, 445}) begin
                assert (vq_quads == (batch == 439 ? SAMPLES - raw_hits : 0))
                    else $fatal(1, "VQ quad used for %0d out of %0d samples in batch %0d", vq_quads, SAMPLES, batch);
                assert (vq_pairs == ((batch inside {440, 444}) ? SAMPLES - raw_hits : 0))
                    else $fatal(1, "VQ pair used for %0d out of %0d samples in batch %0d", vq_pairs, SAMPLES, batch);
                assert (raw_hits >= SAMPLES - 5);
                $display("Raw footprint reuse batch %0d: %0d/%0d",test_batch,raw_hits,SAMPLES);
                $display("48 VQ bilinear lookups retired in %0d clocks (%0d one-block, %0d two-block)",
                         clock_count - start_cycle, vq_quads, vq_pairs);
            end
            if (batch inside {[441:443], 446, 447, 448})
                assert (decoded_hits == SAMPLES - (batch == 448 ? 2 : 1))
                    else $fatal(1, "decoded VQ hits after alias or write in batch %0d: %0d", batch, decoded_hits);
            active = 0;
            @(negedge clk);
        end
        assert (raw_cycles > 0 && seam_folds > 0 && snoop_folds == 1 &&
                blocked_quads > 0 && released_quads > 0)
            else $fatal(1, "VQ tap/quad hazards were not exercised");
        $display("VQ tap/quad directed coverage RAW=%0d snoop=%0d seam=%0d blocked=%0d released=%0d",
                 raw_cycles,snoop_folds,seam_folds,blocked_quads,released_quads);
        $display("PASS ordered point/bilinear, PAL4/8, YUV422, VQ and mip-base samples with signed UVs and stalls (last divide=%b)", dividing);
        $finish;
    end
endmodule
