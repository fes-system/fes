// SPDX-License-Identifier: MIT
// Native 6569 PAL, 6567R8 NTSC and 6567R56A early NTSC and 6572 PAL-N timing. VIC bus cycles are numbered from 1.
`ifndef C64_TIMING_VH
`define C64_TIMING_VH

`define C64_PAL_CPU_HZ 985_248
`define C64_PAL_TOD_HZ 50
`define C64_NTSC_CPU_HZ 1_022_730
`define C64_NTSC_TOD_HZ 60
`define C64_PALN_CPU_HZ 1_023_440
`define C64_PALN_TOD_HZ 50
// Region (the machine's `region` input, held while it runs).
`define C64_REGION_PAL 2'd0
`define C64_REGION_NTSC 2'd1
`define C64_REGION_EARLY_NTSC 2'd2
`define C64_REGION_PALN 2'd3
`define C64_CYCLES_PER_LINE(region) ((region) == 2'd2 ? 7'd64 : (region) != 2'd0 ? 7'd65 : 7'd63)
`define C64_LINES_PER_FRAME(region) ((region) == 2'd2 ? 9'd262 : (region) == 2'd1 ? 9'd263 : 9'd312)

// Cycle 14 starts at beam X=0. The capture includes both borders.
`define C64_X_ZERO_CYCLE 14
`define C64_CAPTURE_FIRST_CYCLE 13
`define C64_CAPTURE_LAST_CYCLE 60
`define C64_PAL_CAPTURE_FIRST_LINE 16
`define C64_PAL_CAPTURE_LAST_LINE 287
`define C64_BORDER_TOP_25 51
`define C64_BORDER_BOTTOM_25 251
`define C64_BORDER_TOP_24 55
`define C64_BORDER_BOTTOM_24 247
`define C64_BORDER_LEFT_CYCLE 17
`define C64_BORDER_RIGHT_40 57
`define C64_BORDER_RIGHT_38 55

// First half reads graphics, second half reads the matrix on badlines.
`define C64_BADLINE_FIRST 48
`define C64_BADLINE_LAST 247
`define C64_MATRIX_FIRST 15
`define C64_MATRIX_LAST 54
`define C64_GLYPH_FIRST 16
`define C64_GLYPH_LAST 55
`define C64_ROW_UPDATE 58

// See VICE x64sc, src/viciisc/vicii-chip-model.c, cycle_tab_pal and
// cycle_tab_ntsc. Each sprite occupies a pointer cycle and the following
// cycle. On the 6567R8 sprite 3's pointer and row straddle the line end.
// The schedule is the same sequence in every region; only its first cycle and
// the line length move. c64_vic counts it as sprite slots: slot 0 is the DMA
// check (cycle 55 on PAL, 56 elsewhere), sprite n's pointer is slot 3+2n and
// its row slot 4+2n.
`define C64_SPRITE_SLOT_AT_CYCLE1(region) (((region) == 2'd1 || (region) == 2'd3) ? 5'd10 : 5'd9)
`define C64_SPRITE_EXPAND_CYCLE 56

`endif
