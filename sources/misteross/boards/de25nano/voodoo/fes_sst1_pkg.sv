// Single-level 8-bit texture descriptor. All addresses are byte offsets in
// the TMU's 4 MiB window. S and T are signed 14.18 in level-zero texels.
package fes_sst1_pkg;
    typedef struct packed {
        logic paletted, palette_write;
        logic [7:0] palette_index;
        logic [23:0] palette_rgb;
        logic enable, modulate, blend, subtract_dither;
        logic bilinear, clamp_s, clamp_t;
        logic [3:0] level, log_width, log_height;
        logic [21:0] base;
        logic [1:0][31:0] start, dx, dy;
    } texture_t;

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
            default: return 0;
        endcase
    endfunction

    function automatic logic [2:0] threshold(input logic [1:0] px, py);
        return {px[0]^py[0],py[0],px[1]^py[1]};
    endfunction
endpackage
