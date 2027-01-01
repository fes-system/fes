// Texture descriptor. All addresses are byte offsets in
// the TMU's 4 MiB window. S and T are signed 16.18 in level-zero texels.
package fes_sst1_pkg;
    typedef struct packed {
        logic chroma, alpha_fog, solid_rgb, inverse_alpha, flat_alpha;
        logic [7:0] alpha0;
        logic [23:0] fog_rgb;
        logic [23:0] key, other;
        logic paletted, palette_write, rgb565, argb1555, ap88;
        logic yiq, intensity, ncc_select, ncc_write, projected, shade_rgb, shade_alpha;
        logic [4:0] ncc_addr;
        logic [31:0] ncc_data;
        logic [7:0] factors;
        logic [2:0][37:0] w;
        logic [3:0] max_level;
        logic [1:0] aspect;
        logic s_wider;
        logic [7:0] palette_index;
        logic [23:0] palette_rgb;
        logic enable, modulate, blend, subtract_dither;
        logic bilinear, clamp_s, clamp_t;
        logic [3:0] level, log_width, log_height;
        logic [21:0] base;
        logic [1:0][33:0] start, dx, dy;
    } texture_t;

    typedef struct packed {
        logic emit_pixel, flush;
        logic [15:0] beat, depth;
        logic [3:0] lane;
        logic [1:0] row;
    } pixel_t;

    // Sum of the preceding square 8-bit levels in bytes. For a rectangle
    // the same sum is divided by the aspect ratio before adding texBase.
    function automatic logic [16:0] mip_offset(input logic [3:0] level);
        case (level)
            1: return 17'h10000;
            2: return 17'h14000;
            3: return 17'h15000;
            4: return 17'h15400;
            5: return 17'h15500;
            6: return 17'h15540;
            7: return 17'h15550;
            8: return 17'h15554;
            default: return 0;
        endcase
    endfunction

    function automatic logic [2:0] threshold(input logic [1:0] px, py);
        return {px[0]^py[0],py[0],px[1]^py[1]};
    endfunction
    // Include all four ordered-dither bits before dropping the fraction.
    function automatic logic [4:0] five(input logic [7:0] c,input logic [3:0] d);
        return 5'(({c,1'b0} - {5'b0,c[7:4]} + {8'b0,c[7]} + {5'b0,d}) >> 4);
    endfunction
    function automatic logic [5:0] six(input logic [7:0] c,input logic [3:0] d);
        return 6'(({c,2'b0} - {6'b0,c[7:4]} + {8'b0,c[7:6]} + {6'b0,d}) >> 4);
    endfunction
    function automatic logic [15:0] quantize(input logic [23:0] c, input logic [1:0] x,y);
        logic [3:0] d;
        d = {threshold(x,y),y[1]};
        return {five(c[23:16],d),six(c[15:8],d),five(c[7:0],d)};
    endfunction
    function automatic logic [15:0] convert_lfb(input logic [15:0] p,input logic [1:0] x,y);
        return quantize({p[15:11],p[15:13],p[10:5],p[10:9],p[4:0],p[4:2]},x,y);
    endfunction
    // Tile the physical TMU window in groups of four 256-byte rows.
    // The logical address is computed first, including mip offset,
    // texel width and wrap. Adjacent aligned dwords remain intact.
    function automatic logic [21:0] tile(input logic [21:0] a);
        return {a[21:10],a[7:3],a[9:8],a[2:0]};
    endfunction
endpackage
