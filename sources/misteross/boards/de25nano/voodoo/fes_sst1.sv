// SST-1 posted-write front end, FBI and one TMU for DE25-Nano.
// The test boundary is after PCI address decoding. All writes, including
// initialization, are serialized here. Status is a live sideband read.
module fes_sst1 (
    input  logic clk, reset, setup_reset, raster_reset, sampler_reset, vblank,
    input logic front_grant, running,
    output logic front_request,
    input  logic host_valid,
    output logic host_ready,
    input  logic [23:0] host_addr,
    input  logic [1:0] host_halves,
    input  logic [31:0] host_data,
    output logic [31:0] status,
    output wire [15:0] card_events,
    output logic fault,
    output logic [23:0] fault_addr,
    output logic mem_valid, mem_read, gather,
    input wire [255:0] tmu_rdata,
    input  logic texture_ready, tmu_rvalid, read_ready, write_ready, mem_idle, mem_rvalid, mem_rdepth,
    input  logic [255:0] mem_rdata,
    output logic [22:5] mem_addr,
    output logic [255:0] mem_data,
    output logic [31:0] mem_be
);
    localparam logic [9:0] TRIANGLE = 'h080, FTRIANGLE = 'h100,
        COLORPATH = 'h104, FOGMODE = 'h108, ALPHAMODE = 'h10c, FBZMODE = 'h110,
        CLIP_X = 'h118, CLIP_Y = 'h11c, NOP = 'h120, FASTFILL = 'h124,
        SWAP = 'h128, ZACOLOR = 'h130, COLOR0 = 'h144, COLOR1 = 'h148,
        INIT3 = 'h21c, TEXMODE = 'h300, TLOD = 'h304, TEXBASE = 'h30c;

    function automatic logic to_fbi(input logic [1:0] aperture, input logic [3:0] chips);
        return aperture == 0 && (chips == 0 || chips[0]);
    endfunction

    logic [2:0] pending;
    logic [6:0] used;
    logic valid, space, take, rendering, front, draw_fill, negative;
    logic [23:0] addr;
    logic [31:0] data;
    wire incoming_swap = to_fbi(host_addr[23:22],host_addr[13:10]) && host_addr[9:0] == SWAP;
    wire allow = !fault && !(incoming_swap && &pending);
    assign host_ready = space && allow;
    wire [1:0] halves;
    fes_sst1_fifo queue (
        .clk, .reset, .in_valid(host_valid && allow), .in_ready(space),
        .in_addr(host_addr), .in_data(host_data), .out_valid(valid),
        .in_halves(host_halves), .out_halves(halves),
        .out_ready(take), .out_addr(addr), .out_data(data), .used
    );

    wire [9:0] reg_addr = addr[9:0];
    wire fbi = to_fbi(addr[23:22],addr[13:10]);
    wire tmu = addr[23:22] == 0 && (addr[13:10] == 0 || addr[11]);
    wire upload = addr[23:21] == 3'b100;
    wire swap = fbi && reg_addr == SWAP;
    wire triangle = fbi && (reg_addr == TRIANGLE || reg_addr == FTRIANGLE);
    wire fill = fbi && reg_addr == FASTFILL;
    logic last_vblank;
    logic [7:0] retraces;
    wire retrace = vblank && !last_vblank;
    wire swap_due = !data[0] || (retrace && retraces >= data[8:1]);
    logic [255:0] upload_data;
    logic [31:0] upload_be;
    logic [22:5] upload_line;
    logic held;
    wire dirty = |upload_be;
    logic setup_fbi, setup_tmu;
    wire setting_up = setup_fbi || setup_tmu;
    wire busy = used != 0 || rendering || !mem_idle || dirty || setting_up;
    wire [5:0] free_slots = used == 0 ? 6'd63 : -used[5:0];
    wire fes_sst1_pkg::texture_t tex;
    logic tex_enable, modulate, blend, subtract_dither, bilinear, clamp_s, clamp_t;
    logic [1:0][33:0] st_start, st_dx, st_dy;
    logic config_sense, pass_rgb;
    wire sense = config_sense && tex_enable && pass_rgb;
    assign tex.enable = tex_enable && !sense;
    assign tex.modulate = modulate;
    assign tex.blend = blend;
    assign tex.subtract_dither = subtract_dither;
    assign tex.bilinear = bilinear;
    assign tex.clamp_s = clamp_s;
    assign tex.clamp_t = clamp_t;
    assign tex.start = st_start;
    assign tex.dx = st_dx;
    assign tex.dy = st_dy;
    wire tmu_busy = dirty || (rendering && tex.enable && !draw_fill);
    assign status = {1'b0,pending,16'hffff,1'b0,front,busy,tmu_busy,rendering,!vblank,free_slots};

    // fbiInit3[0] selects the grouped-by-attribute layout only in the
    // upper half of the 4 MiB register aperture. Bit 7 selects IEEE input.
    logic remap;
    wire parameter_write = (reg_addr >= 'h008 && reg_addr < TRIANGLE) ||
                           (reg_addr >= 'h088 && reg_addr < FTRIANGLE);
    logic [4:0] slot;
    always_comb begin
        slot = addr[6:2];
        if (addr[21] && remap && slot >= 8) begin
            case (addr[6:2])
                8: slot = 8;   9: slot = 16; 10: slot = 24; // R, dR/dx, dR/dy
               11: slot = 9;  12: slot = 17; 13: slot = 25;
               14: slot = 10; 15: slot = 18; 16: slot = 26;
               17: slot = 11; 18: slot = 19; 19: slot = 27; // Z
               23: slot = 13; 24: slot = 21; 25: slot = 29; // S, T and W
               26: slot = 14; 27: slot = 22; 28: slot = 30;
               29: slot = 15; 30: slot = 23; 31: slot = 31;
               20: slot = 12; 21: slot = 20; default: slot = 28; // A
            endcase
        end
    end
    wire coord = slot < 8;
    wire channel = slot >= 8 && slot[2:0] < 3;
    wire z_channel = slot >= 8 && slot[2:0] == 3;
    logic [2:0][31:0] z_plane;
    logic z_test;
    logic [2:0] z_function;
    logic [2:0][37:0] w_plane;
    logic [2:0][23:0] alpha_plane;
    logic w_test, bias, bottom_origin, origin_479, iter_alpha;
    wire w_channel = slot >= 8 && slot[2:0] == 7;
    wire st = slot >= 8 && (slot[2:0] == 5 || slot[2:0] == 6);
    // Convert binary32 to signed 12.4, 12.12 or 20.12, truncating
    // magnitude towards zero. Smaller values (including denormals) give 0.
    wire [7:0] exponent = data[30:23];
    wire [7:0] shift = (coord ? 8'd154 : 8'd146) - exponent;
    wire [31:0] magnitude = shift >= 32 ? 0 : {1'b1,data[22:0],8'd0} >> shift[4:0];
    wire [31:0] fixed_value = !addr[7] ? data : data[31] ? -magnitude : magnitude;
    // Float setup can exceed the fixed BAR encodings. Preserve the
    // extra integer bits through interpolation and perspective division.
    wire [7:0] wide_shift = (w_channel ? 8'd134 : 8'd146) - exponent;
    wire [37:0] wide_mag = wide_shift >= 38 ? 0 : {1'b1,data[22:0],14'd0} >> wide_shift[5:0];
    wire [37:0] wide_value = !addr[7] ? {{6{data[31]}},data} : data[31] ? -wide_mag : wide_mag;
    // Glide snaps coordinates by adding 2^19 before submitting the float.
    wire snapped = coord && data[31:16] == 16'h4900;
    wire out_of_range = snapped ? 1'b0 : z_channel ? exponent >= 146 && data != 32'hc9000000 :
                             st ? exponent >= 142 && data != 32'hc7000000 :
                             w_channel ? exponent >= 134 && data != 32'hc3000000 :
                             channel ? exponent >= 146 :
                             exponent >= 138 && data != 32'hc5000000;

    logic [2:0][15:0] vx, vy;
    logic [2:0][23:0] colour, dc_dx, dc_dy;
    logic [23:0] color0, color1, key;
    logic [7:0] alpha0;
    logic chroma, key_source_ok, alpha_from_color0;
    assign tex.chroma = chroma;
    assign tex.key = key;
    assign tex.other = color1;
    logic [15:0] depth;
    logic [9:0] left, right, low_y, high_y;
    logic fog, bad_alpha, constant_rgb, use_color1, subpixel, bad_path, bad_test, bad_target;
    logic alpha_fog;
    logic [23:0] fog_rgb;
    assign tex.alpha_fog = alpha_fog;
    assign tex.fog_rgb = fog_rgb;
    logic solid_rgb, inverse_alpha, flat_alpha;
    assign tex.solid_rgb = solid_rgb;
    assign tex.inverse_alpha = inverse_alpha;
    assign tex.flat_alpha = flat_alpha;
    assign tex.alpha0 = alpha0;
    logic clip, dither, rgb, aux, draw_back;
    // Packed RGB565 uses a 1024-pixel PCI stride. Store only visible
    // pairs in the 40-beat rows used by raster and scanout.
    logic lfb_back, lfb_valid, lfb_depth, front_pending;
    logic [3:0] tiles_x;
    wire lfb = addr[23:22] == 1;
    wire [10:0] lfb_y = addr[21:11];
    // Keep Z at the raster's fixed base. The initialization probe uses
    // 13 tiles (832 pixels of pitch), crossing the 16-bit beat boundary.
    wire wide_z = lfb_depth && tiles_x == 13;
    wire outside_lfb = wide_z ? (lfb_y >= 600 || addr[10:1] >= 800) :
                                (lfb_y >= 480 || addr[10:1] >= 640);
    wire [16:0] lfb_base = lfb_depth ? 17'd38400 :
                           ((front ^ lfb_back) ? 17'd19200 : 17'd0);
    wire [16:0] row_y = {6'd0,lfb_y};
    wire [16:0] lfb_line = lfb_base + (row_y << 5) +
                           (wide_z ? (row_y << 4) + (row_y << 2) : (row_y << 3)) +
                           {11'd0,addr[10:5]};
    wire local_rgb = data[16:8] == 9'h061 && !data[7];
    wire iterated = data[16:8] == 0 && data[1:0] == 0;
    wire direct_color1 = data[16:8] == 0 && data[1:0] == 2;
    wire shaded_texture = data[25:0] == 26'h1420019 || data[25:0] == 26'h1422409 ||
                          data[25:0] == 26'h1422429;
    wire texture_path = data[25:17] == 0 && !data[7] && (data[3:0] == 5 || data[3:0] == 1) &&
                        (data[16:8] == 0 || (data[16:8] == 9'h024 && data[4]));
    // The TMU stores real texture bytes in the upper half of the 8 MiB
    // memory window. Loading uses the address LOD, sampling uses tLOD.
    logic [2:0] unit_w;
    logic [2:0][37:0] tmu_w;
    logic yiq, intensity, ncc_select, shade_rgb, shade_alpha;
    logic [7:0] factors;
    assign tex.w = tmu_w;
    assign tex.yiq = yiq;
    assign tex.intensity = intensity;
    assign tex.ncc_select = ncc_select;
    assign tex.shade_rgb = shade_rgb;
    assign tex.shade_alpha = shade_alpha;
    assign tex.factors = factors;
    logic [18:0] texbase;
    logic [11:0] lod;
    logic [1:0] aspect;
    logic s_wider, eight_bit, packed_rgb, sample_format, paletted, sequential, perspective, local_texel, lod_supported;
    // Isolated card test. Store raw paired words from the aperture.
    logic pair_upload, indexed_pair;
    assign tex.argb1555 = pair_upload && !indexed_pair;
    assign tex.ap88 = pair_upload && indexed_pair;
    wire paired = packed_rgb || pair_upload;
    wire [3:0] level = upload && !rendering ? addr[20:17] : lod[5:2];
    assign tex.level = level;
    assign tex.projected = perspective && (yiq || intensity || paletted || pair_upload);
    assign tex.max_level = lod[11:8];
    assign tex.aspect = aspect;
    assign tex.s_wider = s_wider;
    wire [3:0] major = 4'd8 - level;
    wire [3:0] minor = major > {2'b0,aspect} ? major - {2'b0,aspect} : 4'd0;
    assign tex.log_width = s_wider ? major : minor;
    assign tex.log_height = s_wider ? minor : major;
    assign tex.rgb565 = packed_rgb;
    // The final 2x1 level still occupies a full dword.
    wire [16:0] mip = level == 8 && aspect == 1 ? 17'h0aaac :
                      fes_sst1_pkg::mip_offset(level) >> aspect;
    assign tex.base = {texbase,3'b0} + ({5'd0,mip} << paired);
    wire shape_ok = (level <= 6 && tex.log_width >= 2 && major >= {2'b0,aspect}) ||
                    (!packed_rgb && level <= 8 && aspect <= 1);
    wire [7:0] load_s = paired ? addr[8:1] : sequential ? addr[7:0] : {addr[8:3],2'b00};
    wire [7:0] load_t = addr[16:9];
    wire [21:0] load_byte = tex.base + ((({14'b0,load_t} << tex.log_width) + {14'b0,load_s}) << paired);
    wire [21:0] destination = fes_sst1_pkg::tile(load_byte);
    wire [3:0] load_mask = paired || tex.log_width >= 2 ? 4'hf :
                           tex.log_width == 1 ? 4'h3 : 4'h1;
    // The aperture encodes a linear start texel. Narrow uploads can
    // continue onto the next row. Both texels must stay in the level.
    wire [16:0] pair_pos = ({9'b0,load_t} << tex.log_width) + {9'b0,load_s};
    wire [4:0] level_bits = {1'b0,tex.log_width} + {1'b0,tex.log_height};
    wire pair_bad = level > 7 || tex.log_width < 1 || major < {2'b0,aspect} ||
                    (pair_pos >> level_bits) != 0;
    wire other_bad = !(eight_bit || packed_rgb) || !shape_ok ||
                     (!packed_rgb && (sequential ? addr[8] : addr[2])) ||
                     (load_s >> tex.log_width) != 0 || (load_t >> tex.log_height) != 0;
    wire bad_load = !lod_supported || (pair_upload ? pair_bad : other_bad);
    // Exercise only the projected pairs and observed colour selector here.
    // Keep every level in the range representable by the offset table.
    logic pair_path;
    wire paired_sample_bad = !perspective || !pair_path || lod[11:8] < level ||
                             lod[11:8] > 7 || {1'b0,lod[11:8]} + {3'd0,aspect} > 5'd8;
    wire bad_sample = !sample_format || !local_texel || !lod_supported ||
                      lod[1:0] != 0 || lod[7:6] != 0 ||
                      (pair_upload ? paired_sample_bad : (!shape_ok ||
                       (tex.projected ? (aspect > 1 || lod[11:8] < level || lod[11:8] > 8) :
                       (lod[5:0] != lod[11:6] || (perspective && !(&unit_w))))));
    // Restrict the experimental paths to the operations checked by the
    // card bench. When the colour combiner discards the texel, bypass
    // filtering only if the downstream tests cannot observe it either.
    wire flat_blend = flat_alpha && tex.blend && factors == 8'h51 && !chroma;
    // Keep an invalid bit for each S, T and W coefficient. When the solid
    // colour path consumes no texture, it can legally leave these registers
    // undefined. A later draw must redefine any coefficient it would use.
    logic [2:0] invalid_s, invalid_t, invalid_texture_w, invalid_depth_w;
    wire ignore_parameter = solid_rgb && (st || w_channel);
    wire invalid_texture = |{invalid_s,invalid_t,invalid_texture_w};
    wire unsupported_triangle = bad_path ||
                                (tex.enable && !solid_rgb && invalid_texture) ||
                                (z_test && w_test && |invalid_depth_w) ||
                                (fog && !(alpha_fog && ((pair_path && pair_upload && tex.enable) || flat_blend))) ||
                                (solid_rgb && (tex.blend || chroma || !pair_upload)) ||
                                (pair_path && shade_rgb && !pair_upload) ||
                                (flat_alpha && !flat_blend) ||
                                (inverse_alpha && (!tex.blend || factors != 8'h10 || chroma)) ||
                                (tex.blend && factors == 8'h10 && !inverse_alpha) ||
                                bad_alpha || bad_test ||
                                (tex.enable ? bad_sample : (tex.blend && !iter_alpha)) ||
                                (chroma && !key_source_ok) ||
                                $signed(vy[0]) > $signed(vy[1]) || $signed(vy[1]) > $signed(vy[2]);
    // Keep passive setup writes in order. Catch holes in the register map
    // and writes to the read-only performance counters. Some initialization
    // sequences zero vRetrace (0x204) along with the other video registers.
    wire register_ok = reg_addr == 0 || parameter_write || reg_addr == TRIANGLE ||
                       (reg_addr >= FTRIANGLE && reg_addr <= 'h134) ||
                       (reg_addr >= 'h140 && reg_addr <= COLOR1) ||
                       (reg_addr >= 'h160 && reg_addr <= 'h1dc) ||
                       (reg_addr >= 'h200 && reg_addr <= 'h230) ||
                       (reg_addr >= TEXMODE && reg_addr <= 'h380);
    // TMU #3 is absent. Glide uses this aperture for a chip-select fence.
    // Unsupported texture and LFB writes stop at the offending transaction.
    // Keep both strobes together with their posted address and data.
    // A masked write is legal only for RGB565, never a register, texture or Z.
    wire bad_mask = !(&halves) && (!lfb || lfb_depth || !(|halves));
    wire unsupported = bad_mask || addr[1:0] != 0 || (addr[23:22] != 0 && addr[23:21] != 3'b111 && !upload && !lfb) ||
                       (lfb && (!lfb_valid || outside_lfb || (lfb_depth && !wide_z && tiles_x != 10))) ||
                       (tiles_x == 13 && ((fill && aux) || (triangle && z_test))) ||
                       (addr[23:22] == 0 && !register_ok) ||
                       (upload && bad_load) ||
                       (parameter_write && ((fbi && (coord || channel || z_channel)) || (tmu && st) || ((fbi || tmu) && w_channel)) &&
                        addr[7] && out_of_range && !ignore_parameter) ||
                       ((triangle || fill) && (bad_target || (bottom_origin && !origin_479))) || (triangle && unsupported_triangle);
    // After the final scan the pixel pipeline carries its own operands.
    // Accept only validated vertex and gradient writes while it drains.
    // Draws, configuration changes, faults and fences still wait for
    // every memory response. Triangle validation sees the final setup.
    wire parameters_free;
    wire early = parameters_free && running && parameter_write && addr[23:22] == 0 &&
                 !unsupported;
    wire available = valid && !fault && ((!rendering && mem_idle) || early) &&
                     !(setting_up && triangle) && (!swap || swap_due);
    // Request exclusive front access before issue and retain it through
    // the final write response, even after the FIFO head has advanced.
    wire needs_front = available && !dirty && !unsupported &&
                       (((fill || triangle) && !draw_back) || (lfb && !lfb_depth && !lfb_back));
    assign front_request = needs_front || front_pending;
    wire issue = available && !dirty && (!needs_front || front_grant);
    always_ff @(posedge clk) begin
        if (reset) front_pending <= 0;
        else if (needs_front && front_grant) front_pending <= 1;
        else if (!rendering && !dirty && mem_idle) front_pending <= 0;
    end

    // Merge consecutive 32-bit downloads hitting the same 32-byte line.
    // Flush on a full line, a gap, any other operation, or an address
    // change. Once offered to memory, never modify a stalled beat.
    wire collect = valid && !fault && !rendering && upload && !unsupported && !held &&
                   (!dirty || (upload_line == {1'b1,destination[21:5]} && !(&upload_be)));
    wire posting = dirty && !collect;
    // Retire one validated parameter each clock. Capture the decoded
    // slot and value together, including the original W representation
    // test, so the next FIFO word cannot change either destination.
    // Other register writes stay at the FIFO head for the commit cycle.
    logic staged, write_fbi, write_tmu, launch, setup_unit_w;
    logic [4:0] setup_slot;
    logic [37:0] setup_value;
    wire reg_issue = issue && !staged && !unsupported && addr[23:22] == 0 && !swap;
    wire stage = reg_issue && !parameter_write;
    wire [1:0] coefficient = slot[4:3] - 2'd1;
    always_ff @(posedge clk) begin
        if (setup_reset) begin
            {invalid_s,invalid_t,invalid_texture_w,invalid_depth_w} <= '0;
        end else if (reg_issue && parameter_write) begin
            if (tmu && st && slot[0]) invalid_s[coefficient] <= addr[7] && out_of_range;
            if (tmu && st && !slot[0]) invalid_t[coefficient] <= addr[7] && out_of_range;
            if (tmu && w_channel) invalid_texture_w[coefficient] <= addr[7] && out_of_range;
            if (fbi && w_channel) invalid_depth_w[coefficient] <= addr[7] && out_of_range;
        end
    end
    always_ff @(posedge clk) begin
        setup_fbi <= !reset && reg_issue && parameter_write && fbi;
        setup_tmu <= !reset && reg_issue && parameter_write && tmu;
        setup_slot <= slot;
        setup_value <= w_channel || st ? wide_value : {6'd0,fixed_value};
        setup_unit_w <= slot[4:3] == 1 ? data == (addr[7] ? 32'h3f800000 : 32'h40000000) :
                        addr[7] ? data[30:0] == 0 : data == 0;
        staged <= !reset && stage;
        write_fbi <= !reset && stage && fbi;
        write_tmu <= !reset && stage && tmu;
        launch <= !reset && stage && (fill || triangle);
    end
    assign take = staged || collect || (issue && !stage && (!upload || unsupported));
    wire [31:0] lfb_rgb = {
        fes_sst1_pkg::convert_lfb(data[31:16],{addr[2],1'b1},addr[12:11]),
        fes_sst1_pkg::convert_lfb(data[15:0],{addr[2],1'b0},addr[12:11])};
    always_ff @(posedge clk) begin
        if (reset || (posting && write_ready)) begin
            upload_be <= 0;
            held <= 0;
        end else if (posting) held <= 1;
        else if (issue && lfb && !unsupported) begin
            upload_line <= {1'b0,lfb_line};
            upload_data <= {8{dither && !lfb_depth ? lfb_rgb : data}};
            upload_be <= {28'b0,{2{halves[1]}},{2{halves[0]}}} << {addr[4:2],2'b0};
        end else if (collect) begin
            upload_line <= {1'b1,destination[21:5]};
            for (int j=0; j<4; j++) begin
                if (load_mask[j]) begin
                    upload_data[8*(destination[4:0]+5'(j)) +: 8] <= data[8*j +: 8];
                    upload_be[destination[4:0]+5'(j)] <= 1'b1;
                end
            end
        end
    end
    // synthesis translate_off
    always_ff @(posedge clk) if (!reset && rendering && take) begin
        assert (early && !unsupported && !launch && !stage && !staged &&
                !swap && !lfb && !upload && !posting);
    end
    // synthesis translate_on

    assign tex.ncc_addr = reg_addr[6:2] - 5'd9;
    assign tex.ncc_data = data;
    assign tex.ncc_write = write_tmu && reg_addr >= 'h324 && reg_addr <= 'h380 &&
                           !tex.palette_write;
    assign tex.paletted = paletted;
    assign tex.palette_write = write_tmu && reg_addr >= 'h334 && reg_addr <= 'h350 && data[31];
    assign tex.palette_index = {data[30:24],reg_addr[2] ^ 1'b1};
    assign tex.palette_rgb = data[23:0];
    wire commit_swap = issue && swap && !unsupported;
    wire accept_swap = host_valid && host_ready && incoming_swap;

    always_ff @(posedge clk) begin
        if (setup_reset) begin
            fault <= 0;
            fault_addr <= 0;
            pending <= 0;
            front <= 0;
            last_vblank <= 0;
            retraces <= 0;
            vx <= '0;
            vy <= '0;
            colour <= '0;
            z_plane <= '0;
            w_plane <= '0;
            alpha_plane <= '0;
            {w_test,bias,bottom_origin,origin_479,iter_alpha} <= 0;
            z_test <= 0;
            z_function <= 0;
            dc_dx <= '0;
            dc_dy <= '0;
            {clip,dither,rgb,aux,draw_back} <= 0;
            {bad_target,bad_test,bad_path,subpixel,constant_rgb,use_color1} <= 0;
            pair_upload <= 0;
            indexed_pair <= 0;
            pair_path <= 0;
            {solid_rgb,inverse_alpha,flat_alpha} <= 0;
            fog <= 0;
            alpha_fog <= 0;
            fog_rgb <= 0;
            bad_alpha <= 0;
            tex_enable <= 0;
            {config_sense,pass_rgb,packed_rgb,sample_format} <= 0;
            modulate <= 0;
            blend <= 0;
            subtract_dither <= 0;
            st_start <= '0;
            st_dx <= '0;
            st_dy <= '0;
            bilinear <= 0;
            clamp_s <= 0;
            clamp_t <= 0;
            {eight_bit,paletted,sequential,perspective,local_texel,s_wider} <= 0;
            unit_w <= 3'b110;
            tmu_w <= '0;
            {yiq,intensity,ncc_select,shade_rgb,shade_alpha,factors} <= 0;
            lod <= 0;
            lod_supported <= 1;
            aspect <= 0;
            texbase <= 0;
            color0 <= 0;
            alpha0 <= 0;
            key <= 0;
            chroma <= 0;
            key_source_ok <= 0;
            alpha_from_color0 <= 0;
            color1 <= 0;
            depth <= 0;
            remap <= 0;
            lfb_back <= 0;
            lfb_valid <= 0;
            lfb_depth <= 0;
            tiles_x <= 10;
            left <= 0;
            right <= 0;
            low_y <= 0;
            high_y <= 0;
        end else begin
            if (take && unsupported) begin
                fault <= 1;
                fault_addr <= addr;
            end
            last_vblank <= vblank;
            if (accept_swap != commit_swap) pending <= accept_swap ? pending + 1'b1 : pending - 1'b1;
            if (commit_swap) begin
                front <= !front;
                retraces <= 0;
            end else if (retrace && !(&retraces)) retraces <= retraces + 1'b1;

            if (setup_tmu && setup_slot >= 8) begin
                if (setup_slot[2:0] == 5 || setup_slot[2:0] == 6) begin
                    case (setup_slot[4:3])
                        1: st_start[setup_slot[1]] <= setup_value[33:0];
                        2: st_dx[setup_slot[1]] <= setup_value[33:0];
                        3: st_dy[setup_slot[1]] <= setup_value[33:0];
                        default: ;
                    endcase
                end else if (setup_slot[2:0] == 7) begin
                    tmu_w[setup_slot[4:3]-1'b1] <= setup_value;
                    unit_w[setup_slot[4:3]-1'b1] <= setup_unit_w;
                end
            end
            if (write_tmu) begin
                case (reg_addr)
                    TEXMODE: begin
                        eight_bit <= data[11:8] inside {4'd1,4'd2,4'd3,4'd5};
                        packed_rgb <= data[11:8] == 10;
                        pair_upload <= data[11:8] inside {4'd11,4'd14};
                        indexed_pair <= data[11:8] == 14;
                        sample_format <= data[11:8] inside {4'd1,4'd2,4'd3,4'd5,4'd10,4'd11,4'd14};
                        yiq <= data[11:8] == 1;
                        intensity <= data[11:8] == 3;
                        ncc_select <= data[5];
                        paletted <= data[11:8] == 5;
                        sequential <= data[31];
                        perspective <= data[0];
                        bilinear <= data[1];
                        {clamp_t,clamp_s} <= data[7:6];
                        // Local RGB and alpha, identical min/mag filters.
                        local_texel <= (data[30:12] == 19'h0c261 || (data[30:12] == 19'h08241 && data[11:8] == 10)) && data[2] == data[1] && !data[4];
                    end
                    TLOD: begin
                        lod <= data[11:0];
                        aspect <= data[22:21];
                        s_wider <= data[20];
                        lod_supported <= !data[19] && data[27:24] == 0;
                    end
                    'h320: config_sense <= data[18];
                    TEXBASE: texbase <= data[18:0];
                    default: ;
                endcase
            end
            if (setup_fbi) begin
                if (setup_slot < 8) begin
                    if (setup_slot[0]) vy[setup_slot[2:1]-1'b1] <= setup_value[15:0];
                    else vx[setup_slot[2:1]-1'b1] <= setup_value[15:0];
                end else case (setup_slot[2:0])
                    7: w_plane[setup_slot[4:3]-1'b1] <= setup_value;
                    4: alpha_plane[setup_slot[4:3]-1'b1] <= setup_value[23:0];
                    3: z_plane[setup_slot[4:3]-1'b1] <= setup_value[31:0];
                    0,1,2: case (setup_slot[4:3])
                        1: colour[setup_slot[1:0]] <= setup_value[23:0];
                        2: dc_dx[setup_slot[1:0]] <= setup_value[23:0];
                        3: dc_dy[setup_slot[1:0]] <= setup_value[23:0];
                        default: ;
                    endcase
                    default: ;
                endcase
            end
            if (write_fbi) begin
                case (reg_addr)
                    COLORPATH: begin
                        pair_path <= data inside {32'h0c000035,32'h0c002425,32'h0c004136};
                        solid_rgb <= data == 32'h0c004136;
                        inverse_alpha <= data == 32'h0702411a;
                        flat_alpha <= data == 32'h0502413a;
                        tex_enable <= data[27];
                        pass_rgb <= data[16:0] == 1;
                        iter_alpha <= data[25:0] inside {26'h142610a,26'h142613a} ||
                                      data inside {32'h0702411a,32'h0502413a};
                        alpha_from_color0 <= data[6:5] == 1;
                        key_source_ok <= data[1:0] == 2 || (data[27] && data[1:0] == 1);
                        modulate <= data[10];
                        shade_rgb <= (shaded_texture && !data[4]) || data == 32'h0c002425;
                        shade_alpha <= shaded_texture;
                        bad_path <= data[27] ? !(texture_path || shaded_texture ||
                            (data inside {32'h0c002425,32'h0c004136})) :
                            !(local_rgb || iterated || direct_color1 || (data inside {32'h0702411a,32'h0502413a}));
                        subpixel <= data[26];
                        constant_rgb <= (local_rgb && data[4]) || direct_color1 ||
                                        data inside {32'h0c004136,32'h0702411a,32'h0502413a};
                        use_color1 <= direct_color1 && !data[27];
                    end
                    FOGMODE: begin
                        fog <= data[0];
                        alpha_fog <= data == 9;
                    end
                    'h12c: fog_rgb <= data[23:0];
                    ALPHAMODE: begin
                        blend <= data[4];
                        factors <= data[15:8];
                        bad_alpha <= data[0] || (data[4] && !(data[15:8] inside {8'h51,8'h44,8'h02,8'h10}));
                    end
                    'h214: tiles_x <= data[7:4];
                    'h114: begin
                        lfb_back <= data[4];
                        // Read-buffer selection does not affect writes.
                        lfb_depth <= data[3:0] == 15;
                        lfb_valid <= (data & 32'hffffff2f) == 0 ||
                                     (data & 32'hffffff2f) == 15;
                    end
                    FBZMODE: begin
                        {clip,dither,rgb,aux,draw_back} <= {data[0],data[8],data[9],data[10],data[14]};
                        subtract_dither <= data[19] && data[8];
                        bottom_origin <= data[17];
                        w_test <= data[3];
                        bias <= data[16];
                        bad_target <= data[15] || data[18] || (data[8] && data[11]);
                        z_test <= data[4];
                        z_function <= data[7:5];
                        chroma <= data[1];
                        bad_test <= data[2] || data[13] ||
                                    (data[4] && (data[20] || data[21])) ||
                                    (data[10] && !data[4]);
                    end
                    CLIP_X: {left,right} <= {data[25:16],data[9:0]};
                    CLIP_Y: {low_y,high_y} <= {data[25:16],data[9:0]};
                    ZACOLOR: depth <= data[15:0];
                    'h134: key <= data[23:0];
                    COLOR0: {alpha0,color0} <= data;
                    COLOR1: color1 <= data[23:0];
                    INIT3: begin
                        remap <= data[0];
                        origin_479 <= data[31:22] == 479;
                    end
                    NOP: ; // Ordered with all writes and the memory drain.
                    default: ; // Inactive tables, video timing and TMU state.
                endcase
            end
        end
    end

    // The head advances when the draw starts. Save its two command bits;
    // the next vertex set can arrive while the final writes retire.
    always_ff @(posedge clk) if (launch) begin
        draw_fill <= fill;
        negative <= data[31];
    end
    wire is_clear = rendering ? draw_fill : fill;
    // Upload and raster requests are mutually exclusive. The next draw
    // waits for the upload buffer and all downstream writes to drain.
    logic draw_valid, draw_read;
    logic [22:5] draw_addr;
    logic [255:0] draw_data;
    logic [31:0] draw_be;
    assign mem_valid = !reset && (draw_valid || posting);
    assign mem_read = draw_read; // Direction is only sampled with mem_valid.
    assign mem_addr = posting ? upload_line : draw_addr;
    assign mem_data = posting ? upload_data : draw_data;
    assign mem_be = posting ? upload_be : draw_be;
    // A following draw must pass through the registered launch stage,
    // so invalidate on the clock after an upload leaves the collector.
    logic invalidate;
    always_ff @(posedge clk) invalidate <= !reset && posting && write_ready;
    wire [6:0] raster_events;
    assign card_events = {valid && take, rendering, dirty, mem_idle, valid, swap && !swap_due,
                          needs_front && !front_grant, commit_swap, used == 0, raster_events};
    fes_sst1_raster raster (
        .raster_events, .parameters_free,
        .clk, .reset(raster_reset), .sampler_reset, .start(launch), .fill(is_clear), .negative,
        .back(front ^ draw_back), .aux, .rgb, .dither, .subpixel, .constant_rgb(constant_rgb || sense),
        .left(clip || is_clear ? left : 10'd0), .right(clip || is_clear ? right : 10'd640),
        .low_y(clip || is_clear ? low_y : 10'd0), .high_y(clip || is_clear ? high_y : 10'd480),
        .vx, .vy, .colour, .dc_dx, .dc_dy, .flat_rgb((is_clear || use_color1) ? color1 :
            sense ? 24'h000001 : color0), .depth,
        .bias, .alpha_from_color0, .alpha0,
        .z_plane, .w_plane, .alpha_plane, .w_test, .bottom_origin, .z_test, .z_function, .tex, .invalidate, .busy(rendering),
        .gather, .mem_valid(draw_valid), .mem_read(draw_read), .texture_ready, .tmu_rvalid, .tmu_rdata, .read_ready, .write_ready, .mem_idle,
        .mem_rvalid, .mem_rdepth, .mem_rdata, .mem_addr(draw_addr), .mem_data(draw_data), .mem_be(draw_be)
    );
endmodule
