module fes_holly_ta_float_tb;
    logic clk = 0;
    always #5 clk <= !clk;

    bit expect_fault;
    logic reset = 1, new_list = 0;
    logic valid = 0, last = 0, strip_ready = 0;
    logic [31:0] data = 0;
    logic [2:0] read_vertex = 0, read_field = 0;
    wire ready, idle, strip_valid, textured, shadow, fault;
    wire [3:0] strip_size;
    wire [31:0] vertex_word, isp, tsp, tcw;
    wire [2:0] unused_list;
    wire [15:0] unused_vx, unused_vy;
    wire unused_finite_vertex;
    wire [1:0] user_clip_mode;
    wire [5:0] user_xmin, user_xmax;
    wire [3:0] user_ymin, user_ymax;
    wire [4:0] list_done;
    wire unused_modifier_valid, unused_modifier_end;
    wire [31:0] unused_modifier_isp;
    wire [1:0] unused_modifier_clip;
    fes_holly_ta dut (.may_stage(1'b0), .list(unused_list), .vx(unused_vx), .vy(unused_vy),
        .finite_vertex(unused_finite_vertex),
        .modifier_header_valid(unused_modifier_valid), .modifier_list_end(unused_modifier_end),
        .modifier_header_isp(unused_modifier_isp), .modifier_header_clip(unused_modifier_clip),
        .*);

    localparam logic [31:0] ISP = 32'hc8800000, TSP = 32'h2009a4e4, TCW = 32'h880d3650;
    localparam logic [31:0] X = 32'h41800000, Y = 32'h42000000, Z = 32'h3f800000;
    localparam logic [31:0] U = 32'h3e800000, V = 32'hbf000000;
    localparam logic [31:0] HALF = 32'h3f000000, QUARTER = 32'h3e800000;
    localparam logic [31:0] B[8] = '{32'he0000000, HALF, QUARTER, 32'h3f400000,
                                      Z, 32'hbf800000, 32'h3e000000, 32'h40000000};

    initial begin
        repeat (2000) @(posedge clk);
        $fatal(1, "TA test timed out");
    end

    always @(posedge clk) begin
        if (!reset && !new_list && !expect_fault && fault) $fatal(1, "unexpected TA fault");
    end

    task automatic word_in(input logic [31:0] value, input bit eop, input int gap);
        repeat (gap) @(negedge clk);
        data = value;
        valid = 1;
        last = eop;
        do @(posedge clk); while (!ready);
        @(negedge clk);
        valid = 0;
        last = 0;
    endtask

    task automatic packet(input logic [31:0] words[8]);
        for (int i = 0; i < 8; i++) word_in(words[i], i == 7, i % 3);
        repeat (4) @(negedge clk);
    endtask

    task automatic init_list(input bit restart_list);
        reset = !restart_list;
        new_list = restart_list;
        valid = 1;
        last = 1;
        @(posedge clk);
        assert (!ready && !strip_valid) else $fatal(1, "reset did not block handshakes");
        @(negedge clk);
        reset = 0;
        new_list = 0;
        valid = 0;
        last = 0;
        @(negedge clk);
        assert (ready && idle && !fault && strip_size == 0) else $fatal(1, "list not empty");
    endtask

    task automatic header(input bit uv16);
        packet('{32'h808c009e | 32'(uv16), ISP, TSP, TCW, 0, 0, 0, 0});
        assert (idle && textured && shadow && tsp == TSP && tcw == TCW &&
                isp == {ISP[31:26], 3'b111, uv16, ISP[21:0]});
    endtask

    task automatic first_half(input bit uv16, input logic [3:0] idx, input bit end_strip);
        packet('{end_strip ? 32'hf0000000 : 32'he0000000, X, Y, Z,
                 uv16 ? {U[31:16], V[31:16]} : U, uv16 ? 32'hdeadcafe : V,
                 32'hf00dcafe, 32'hf00ddead});
        assert (!idle && !strip_valid && strip_size == idx);
    endtask

    task automatic send_strip(input bit uv16);
        logic [31:0] expected[7];
        header(uv16);
        for (int j = 0; j < 3; j++) begin
            first_half(uv16, 4'(j), j == 2);
            // B[0] resembles a TA vertex opcode for the first two vertices.
            // It is a color word and must not affect framing or end-of-strip.
            for (int i = 0; i < 8; i++) begin
                assert (ready && !idle && !strip_valid && strip_size == 4'(j));
                word_in((j == 2 && i == 0) ? 32'h7fc10000 : B[i], i == 7, i % 3);
            end
            repeat (4) @(negedge clk);
            assert (strip_valid == (j == 2) && strip_size == 4'(j + 1));
        end
        for (int j = 0; j < 3; j++) begin
            expected = '{X, Y, Z, U, V, j == 2 ? 32'hff7f3fbf : 32'h007f3fbf, 32'hff001fff};
            for (int i = 0; i < 7; i++) begin
                read_vertex = 3'(j);
                read_field = 3'(i);
                @(negedge clk);
                assert (strip_valid && !ready && vertex_word == expected[i])
                    else $fatal(1, "UV16=%0b v%0d field%0d got %08x expected %08x",
                                uv16, j, i, vertex_word, expected[i]);
            end
        end
        strip_ready = 1;
        @(negedge clk);
        strip_ready = 0;
        repeat (3) @(negedge clk);
        assert (ready && idle && strip_size == 0);
        for (int i = 0; i < 8; i++) word_in(0, i == 7, 0);
        @(negedge clk);
        assert (list_done == 1 && idle);
    endtask

    task automatic short_strips();
        init_list(1);
        packet('{32'h848c000a, 32'hc2800000, 32'h9491a476, 32'h4006a800, 0, 0, 0, 0});
        // One and two vertices produce no binner transaction. The next
        // strip reuses the same punch-through header and starts afresh.
        for (int n = 1; n <= 3; n++) begin
            for (int j = 0; j < n; j++)
                packet('{j == n-1 ? 32'hf0000000 : 32'he0000000,
                         X, Y, Z, U, V, 32'(n*16+j), 0});
            if (n < 3) assert (idle && ready && !strip_valid && strip_size == 0);
        end
        assert (strip_valid && strip_size == 3 && textured && tcw == 32'h4006a800);
        read_field = 5;
        for (int j = 0; j < 3; j++) begin
            read_vertex = 3'(j);
            @(negedge clk);
            assert (vertex_word == 32'(48+j)) else $fatal(1,"stale vertex %0d", j);
        end
        strip_ready = 1;
        @(negedge clk);
        strip_ready = 0;
    endtask

    task automatic group_length();
        init_list(0);
        // Select six triangles, then start a new list with Group_En clear.
        packet('{32'h848c000a, 32'hc2800000, 32'h9491a476, 32'h4006a800, 0, 0, 0, 0});
        packet('{default:0});
        for (int pass = 0; pass < 2; pass++) begin
            // A TA reset, unlike a new list, restores the one-triangle limit.
            init_list(pass == 0);
            packet('{32'h8400000a, 32'hc2800000, 32'h9491a476, 32'h4006a800, 0, 0, 0, 0});
            for (int j = 0; j < (pass == 0 ? 8 : 3); j++) begin
                packet('{32'he0000000, X, Y, Z, U, V, 0, 0});
                assert (strip_valid == (j == (pass == 0 ? 7 : 2)))
                    else $fatal(1,"group length pass %0d vertex %0d", pass, j);
            end
        end
    endtask

    task automatic empty_intensity_header();
        init_list(0);
        packet('{32'h20000000, 0, 0, 0, 0, 0, 19, 14});
        // Outtrigger sends a textured intensity header with no vertices.
        // Its face alpha resembles a clip command selecting just row 6.
        packet('{32'h808e002c, 0, 0, 0, 0, 0, 0, 0});
        packet('{32'h3f800000, 32'h3f800000, 32'h3f800000, 32'h3f800000,
                 0, 32'h3ee66666, 32'h3ee66666, 32'h3ee66666});
        packet('{32'h808e000a, ISP, TSP, TCW, 0, 0, 0, 0});
        assert (idle && textured && user_clip_mode == 2 &&
                user_xmin == 0 && user_xmax == 19 && user_ymin == 0 && user_ymax == 14)
            else $fatal(1, "empty header changed clip to x=%0d..%0d y=%0d..%0d",
                        user_xmin, user_xmax, user_ymin, user_ymax);
    endtask

    task automatic reuse_face();
        init_list(1);
        // Flat intensity with offset has a second header. An intervening
        // float header must not replace either face colour with padding.
        packet('{32'h828c002c,32'h93000000,32'h9401a46d,TCW,0,0,0,0});
        packet('{32'h3f800000,32'h3f000000,32'h3f800000,0,
                 0,32'h3f800000,0,32'h3f000000});
        packet('{32'h828c001e,32'h93000000,32'h9401a46d,TCW,0,0,0,0});
        packet('{32'h828c003e,32'h9b000000,32'h9401a46d,TCW,0,0,0,0});
        for (int j = 0; j < 3; j++) begin
            packet('{j == 2 ? 32'hf0000000 : 32'he0000000, X,Y,Z,U,V,32'h3f000000,32'h3f800000});
            assert (strip_valid == (j == 2) && strip_size == 4'(j+1));
        end
        for (int j = 0; j < 3; j++) begin
            read_vertex = 3'(j);
            read_field = 5;
            @(negedge clk);
            assert (vertex_word == 32'hff3f7f00) else $fatal(1,"reused base %h",vertex_word);
            read_field = 6;
            @(negedge clk);
            assert (vertex_word == 32'h00ff007f) else $fatal(1,"reused offset %h",vertex_word);
        end
        strip_ready = 1;
        @(negedge clk);
        strip_ready = 0;
    endtask

    initial begin
        @(negedge clk);
        init_list(0);
        for (int i = 0; i < 2; i++) begin
            header(1'(i));
            first_half(1'(i), 0, 0);
            for (int j = 0; j < 4; j++) word_in(B[j], 0, j % 3);
            init_list(1'(i));
            send_strip(1'(i));
        end
        for (int list = 0; list <= 4; list += 2) begin
            init_list(1);
            packet('{32'h80020000 | (list << 24), 32'hd0000000, 32'h94880400, 0, 0, 0, 0, 0});
            for (int j = 0; j < 3; j++) begin
                packet('{j == 2 ? 32'hffffffff : 32'he0000000, V, V, V, 0, 0, 0, 0});
                assert (!strip_valid && !fault);
            end
            for (int i = 0; i < 8; i++) word_in(0, i == 7, 0);
            @(negedge clk);
            assert (idle && strip_size == 0 && list_done == (5'b1 << list));
        end
        // Virtua Tennis menu. With UseAlpha clear, source alpha is one
        // even when a packed vertex carries zero alpha.
        init_list(1);
        packet('{32'h808c0102, 32'h80000000, 32'h940000db, 0, 0, 0, 0, 0});
        packet('{32'he0000000, 0, 0, Z, 0, 0, 32'h00ff0000, 0});
        packet('{32'he0000000, X, 0, Z, 0, 0, 32'hff00ff00, 0});
        packet('{32'hf0000000, 0, Y, Z, 0, 0, 32'h800000ff, 0});
        assert (strip_valid && strip_size == 3 && !textured && tsp == 32'h940000db);
        // Enabling vertex alpha would require blending on the opaque list.
        init_list(1);
        packet('{32'h808c0102, 32'h80000000, 32'h941000db, 0, 0, 0, 0, 0});
        expect_fault = 1;
        packet('{32'he0000000, X, Y, Z, 0, 0, 32'h800000ff, 0});
        assert (fault && !strip_valid);
        init_list(1);
        expect_fault = 0;
        // StrideSel is invalid on twiddled direct-color textures.
        packet('{32'h808c000a, ISP, 32'h208000f8, 32'h0a000020, 0, 0, 0, 0});
        expect_fault = 1;
        packet('{32'he0000000, X, Y, Z, 0, 0, '1, 0});
        assert (fault && !strip_valid);
        init_list(1);
        expect_fault = 0;
        // With a mip chain the two trilinear passes still require LOD blending.
        for (int mode = 2; mode <= 3; mode++) begin
            init_list(1);
            packet('{32'h828e0028, ISP, 32'h941001ed | (mode << 13), 32'h88036000, Z, Z, Z, Z});
            expect_fault = 1;
            packet('{32'he0000000, X, Y, Z, 0, 0, Z, 0});
            assert (fault && !strip_valid);
            init_list(1);
            expect_fault = 0;
        end
        // SRCALPHA/DSTALPHA can only reuse ONE/DSTALPHA if texture
        // alpha is ignored. Reject real texture alpha on both lists.
        for (int list = 0; list <= 2; list += 2) begin
            init_list(1);
            packet('{list == 0 ? 32'h808c000a : 32'h828c000a, ISP,
                     list == 0 ? 32'h94800440 : 32'h9801a476, TCW, 0, 0, 0, 0});
            expect_fault = 1;
            packet('{32'he0000000, X, Y, Z, 0, 0, Z, 0});
            assert (fault && !strip_valid);
            init_list(1);
            expect_fault = 0;
        end
        // An unsupported strip cannot be discarded on its first vertex.
        init_list(1);
        packet('{32'h80020000, 32'hd0000000, 32'h94880400, 0, 0, 0, 0, 0});
        packet('{32'he0000000, V, V, V, 0, 0, 0, 0});
        expect_fault = 1;
        packet('{32'he0000000, X, Y, Z, 0, 0, 0, 0});
        assert (fault && !strip_valid);
        init_list(1);
        expect_fault = 0;
        // Ready 2 Rumble Boxing. Keep the polygon for autosorted tiles.
        init_list(1);
        packet('{32'h828c000a,32'h06800000,32'h949024ed,32'h04059e40,0,0,0,0});
        for (int j = 0; j < 3; j++)
            packet('{j == 2 ? 32'hf0000000 : 32'he0000000, X,Y,Z,U,V,32'hfe686868,0});
        assert (strip_valid && strip_size == 3 && textured && isp[31:29] == 0);
        short_strips();
        empty_intensity_header();
        reuse_face();
        group_length();
        $display("Holly split float TA UV32/UV16, face colour reuse and reset PASS");
        $finish;
    end
endmodule
