// SPDX-License-Identifier: GPL-3.0-or-later
// The MPEG-1 video decoder's parser (ISO 11172-2, 2.4.2 syntax, 2.4.3
// semantics, annex B tables): the video elementary stream in, a byte at a
// time; out, the quantiser matrices, and a record a macroblock with its
// coefficients for cdi_fmv_recon, which it drives directly.
//
// It keeps what the stream predicts from one macroblock to the next: the
// three DC values (2.4.4.1), the forward and backward motion vectors
// (2.4.4.2), and the type and vectors a skipped macroblock in a B picture
// takes from the one before it. A record's vectors are in half pels,
// doubled where the picture header says full pels.
//
// A picture: after its header the parser shows its type and temporal
// reference on pic_valid and waits for pic_go, given once the stores are
// set (cdi_fmv_recon's cur, fwd and bwd), with pic_refs_ok saying whether
// the references a P or B picture needs are there. Its slices follow; when
// the next picture, group or sequence start code (or the sequence end)
// ends it, a blank record goes for each macroblock no slice gave, and once
// the last is written, pic_done.
//
// CHOICE, for streams the standard does not allow or a decoder cannot use:
//   - a code not in its table, a coefficient past the 64th, or a skipped
//     run or address past the picture ends the slice there; a block it
//     ends in is marked abandoned (see cdi_fmv_recon);
//   - a picture without its references, of a type other than I, P or B,
//     or with an f_code of 0, is left blank; so is any macroblock no slice
//     reached;
//   - a picture with no sequence before it (or one over 31 macroblocks
//     either way) is shown on pic_valid with pic_noseq and not decoded:
//     no store is written for it;
//   - an intra DC is limited to 12 bits on its way to the inverse DCT
//     (the prediction keeps the whole value).
// The model these choices were made with decodes every disc seen the same.
//
// Bits are read through a window of 56 that takes the stream's bytes; a
// start code (00 00 01) ends what came before it, and past that end the
// window reads zeros, as the standard's next_start_code expects of stuffing.
module cdi_fmv_parse (
    input  logic        clk,
    input  logic        reset,
    input  logic        flush,               // forget the stream (as a reset)
    // The elementary stream.
    input  logic        es_valid,
    output logic        es_ready,
    input  logic [7:0]  es_data,
    // The sequence.
    output logic        have_seq,
    output logic [11:0] width,
    output logic [11:0] height,
    output logic [5:0]  mbw,
    output logic [5:0]  mbh,
    // A picture.
    output logic        pic_valid,
    output logic [2:0]  pic_type,
    output logic [9:0]  pic_tref,
    output logic        pic_noseq,           // no sequence to decode it in: nothing is written
    input  logic        pic_go,
    input  logic        pic_refs_ok,
    output logic        pic_done,            // one clock
    output logic        pic_decoded,         // the picture's slices were decoded (its references there, its type I, P or B)
    output logic        error,               // one clock, a slice or picture given up
    // cdi_fmv_recon.
    output logic        q_we,
    output logic        q_intra,
    output logic [5:0]  q_index,
    output logic [7:0]  q_value,
    output logic        mb_valid,
    input  logic        mb_ready,
    output logic [5:0]  mb_x,
    output logic [5:0]  mb_y,
    output logic        mb_blank,
    output logic        mb_intra,
    output logic        mb_fwd,
    output logic        mb_bwd,
    output logic signed [12:0] mb_fx, mb_fy, mb_bx, mb_by,
    output logic [4:0]  mb_qscale,
    output logic [5:0]  mb_pattern,
    output logic        coef_valid,
    input  logic        coef_ready,
    output logic [5:0]  coef_index,
    output logic signed [11:0] coef_level,
    output logic        coef_dc,
    output logic        coef_last,
    output logic        coef_abandon,
    input  logic        recon_busy
);
    // ------------------------------------------------------------------
    // Tables.
    function automatic logic [5:0] zigzag(input logic [5:0] i);
        logic [383:0] t;
        t = {6'd63, 6'd62, 6'd55, 6'd47, 6'd54, 6'd61, 6'd60, 6'd53, 6'd46, 6'd39, 6'd31, 6'd38, 6'd45, 6'd52, 6'd59, 6'd58,
             6'd51, 6'd44, 6'd37, 6'd30, 6'd23, 6'd15, 6'd22, 6'd29, 6'd36, 6'd43, 6'd50, 6'd57, 6'd56, 6'd49, 6'd42, 6'd35,
             6'd28, 6'd21, 6'd14, 6'd7, 6'd6, 6'd13, 6'd20, 6'd27, 6'd34, 6'd41, 6'd48, 6'd40, 6'd33, 6'd26, 6'd19, 6'd12,
             6'd5, 6'd4, 6'd11, 6'd18, 6'd25, 6'd32, 6'd24, 6'd17, 6'd10, 6'd3, 6'd2, 6'd9, 6'd16, 6'd8, 6'd1, 6'd0};
        return t[i * 6 +: 6];
    endfunction
    // 2.4.3.2, the default intra matrix, in natural order.
    function automatic logic [7:0] default_intra(input logic [5:0] i);
        logic [511:0] t;
        t = {8'd83, 8'd69, 8'd56, 8'd46, 8'd38, 8'd35, 8'd29, 8'd27, 8'd69, 8'd56, 8'd46, 8'd38, 8'd34, 8'd29, 8'd27, 8'd26,
             8'd58, 8'd48, 8'd40, 8'd35, 8'd32, 8'd29, 8'd27, 8'd26, 8'd48, 8'd40, 8'd35, 8'd32, 8'd29, 8'd27, 8'd26, 8'd22,
             8'd40, 8'd37, 8'd34, 8'd29, 8'd27, 8'd26, 8'd22, 8'd22, 8'd38, 8'd34, 8'd34, 8'd29, 8'd27, 8'd26, 8'd22, 8'd19,
             8'd37, 8'd34, 8'd29, 8'd27, 8'd24, 8'd22, 8'd16, 8'd16, 8'd34, 8'd29, 8'd27, 8'd26, 8'd22, 8'd19, 8'd16, 8'd8};
        return t[i * 8 +: 8];
    endfunction
    // Table B.1, macroblock_address_increment: 1-33, 34 stuffing, 35 escape.
    function automatic logic [10:0] vlc_mba(input logic [15:0] b);   // {length, value}; length 0: no code
        casez (b)
            16'b1???????????????: return {5'd1, 6'd1};
            16'b011?????????????: return {5'd3, 6'd2};
            16'b010?????????????: return {5'd3, 6'd3};
            16'b0011????????????: return {5'd4, 6'd4};
            16'b0010????????????: return {5'd4, 6'd5};
            16'b00011???????????: return {5'd5, 6'd6};
            16'b00010???????????: return {5'd5, 6'd7};
            16'b0000111?????????: return {5'd7, 6'd8};
            16'b0000110?????????: return {5'd7, 6'd9};
            16'b00001011????????: return {5'd8, 6'd10};
            16'b00001010????????: return {5'd8, 6'd11};
            16'b00001001????????: return {5'd8, 6'd12};
            16'b00001000????????: return {5'd8, 6'd13};
            16'b00000111????????: return {5'd8, 6'd14};
            16'b00000110????????: return {5'd8, 6'd15};
            16'b0000010111??????: return {5'd10, 6'd16};
            16'b0000010110??????: return {5'd10, 6'd17};
            16'b0000010101??????: return {5'd10, 6'd18};
            16'b0000010100??????: return {5'd10, 6'd19};
            16'b0000010011??????: return {5'd10, 6'd20};
            16'b0000010010??????: return {5'd10, 6'd21};
            16'b00000100011?????: return {5'd11, 6'd22};
            16'b00000100010?????: return {5'd11, 6'd23};
            16'b00000100001?????: return {5'd11, 6'd24};
            16'b00000100000?????: return {5'd11, 6'd25};
            16'b00000011111?????: return {5'd11, 6'd26};
            16'b00000011110?????: return {5'd11, 6'd27};
            16'b00000011101?????: return {5'd11, 6'd28};
            16'b00000011100?????: return {5'd11, 6'd29};
            16'b00000011011?????: return {5'd11, 6'd30};
            16'b00000011010?????: return {5'd11, 6'd31};
            16'b00000011001?????: return {5'd11, 6'd32};
            16'b00000011000?????: return {5'd11, 6'd33};
            16'b00000001111?????: return {5'd11, 6'd34};
            16'b00000001000?????: return {5'd11, 6'd35};
            default: return '0;
        endcase
    endfunction
    // Table B.2a, macroblock_type in I pictures: {quant, forward, backward, pattern, intra}.
    function automatic logic [9:0] vlc_type_i(input logic [15:0] b);   // {length, value}; length 0: no code
        casez (b)
            16'b1???????????????: return {5'd1, 5'b00001};
            16'b01??????????????: return {5'd2, 5'b10001};
            default: return '0;
        endcase
    endfunction
    // Table B.2b, in P pictures.
    function automatic logic [9:0] vlc_type_p(input logic [15:0] b);   // {length, value}; length 0: no code
        casez (b)
            16'b1???????????????: return {5'd1, 5'b01010};
            16'b01??????????????: return {5'd2, 5'b00010};
            16'b001?????????????: return {5'd3, 5'b01000};
            16'b00011???????????: return {5'd5, 5'b00001};
            16'b00010???????????: return {5'd5, 5'b11010};
            16'b00001???????????: return {5'd5, 5'b10010};
            16'b000001??????????: return {5'd6, 5'b10001};
            default: return '0;
        endcase
    endfunction
    // Table B.2c, in B pictures.
    function automatic logic [9:0] vlc_type_b(input logic [15:0] b);   // {length, value}; length 0: no code
        casez (b)
            16'b10??????????????: return {5'd2, 5'b01100};
            16'b11??????????????: return {5'd2, 5'b01110};
            16'b010?????????????: return {5'd3, 5'b00100};
            16'b011?????????????: return {5'd3, 5'b00110};
            16'b0010????????????: return {5'd4, 5'b01000};
            16'b0011????????????: return {5'd4, 5'b01010};
            16'b00011???????????: return {5'd5, 5'b00001};
            16'b00010???????????: return {5'd5, 5'b11110};
            16'b000011??????????: return {5'd6, 5'b11010};
            16'b000010??????????: return {5'd6, 5'b10110};
            16'b000001??????????: return {5'd6, 5'b10001};
            default: return '0;
        endcase
    endfunction
    // Table B.3, coded_block_pattern.
    function automatic logic [10:0] vlc_cbp(input logic [15:0] b);   // {length, value}; length 0: no code
        casez (b)
            16'b111?????????????: return {5'd3, 6'd60};
            16'b1101????????????: return {5'd4, 6'd4};
            16'b1100????????????: return {5'd4, 6'd8};
            16'b1011????????????: return {5'd4, 6'd16};
            16'b1010????????????: return {5'd4, 6'd32};
            16'b10011???????????: return {5'd5, 6'd12};
            16'b10010???????????: return {5'd5, 6'd48};
            16'b10001???????????: return {5'd5, 6'd20};
            16'b10000???????????: return {5'd5, 6'd40};
            16'b01111???????????: return {5'd5, 6'd28};
            16'b01110???????????: return {5'd5, 6'd44};
            16'b01101???????????: return {5'd5, 6'd52};
            16'b01100???????????: return {5'd5, 6'd56};
            16'b01011???????????: return {5'd5, 6'd1};
            16'b01010???????????: return {5'd5, 6'd61};
            16'b01001???????????: return {5'd5, 6'd2};
            16'b01000???????????: return {5'd5, 6'd62};
            16'b001111??????????: return {5'd6, 6'd24};
            16'b001110??????????: return {5'd6, 6'd36};
            16'b001101??????????: return {5'd6, 6'd3};
            16'b001100??????????: return {5'd6, 6'd63};
            16'b0010111?????????: return {5'd7, 6'd5};
            16'b0010110?????????: return {5'd7, 6'd9};
            16'b0010101?????????: return {5'd7, 6'd17};
            16'b0010100?????????: return {5'd7, 6'd33};
            16'b0010011?????????: return {5'd7, 6'd6};
            16'b0010010?????????: return {5'd7, 6'd10};
            16'b0010001?????????: return {5'd7, 6'd18};
            16'b0010000?????????: return {5'd7, 6'd34};
            16'b00011111????????: return {5'd8, 6'd7};
            16'b00011110????????: return {5'd8, 6'd11};
            16'b00011101????????: return {5'd8, 6'd19};
            16'b00011100????????: return {5'd8, 6'd35};
            16'b00011011????????: return {5'd8, 6'd13};
            16'b00011010????????: return {5'd8, 6'd49};
            16'b00011001????????: return {5'd8, 6'd21};
            16'b00011000????????: return {5'd8, 6'd41};
            16'b00010111????????: return {5'd8, 6'd14};
            16'b00010110????????: return {5'd8, 6'd50};
            16'b00010101????????: return {5'd8, 6'd22};
            16'b00010100????????: return {5'd8, 6'd42};
            16'b00010011????????: return {5'd8, 6'd15};
            16'b00010010????????: return {5'd8, 6'd51};
            16'b00010001????????: return {5'd8, 6'd23};
            16'b00010000????????: return {5'd8, 6'd43};
            16'b00001111????????: return {5'd8, 6'd25};
            16'b00001110????????: return {5'd8, 6'd37};
            16'b00001101????????: return {5'd8, 6'd26};
            16'b00001100????????: return {5'd8, 6'd38};
            16'b00001011????????: return {5'd8, 6'd29};
            16'b00001010????????: return {5'd8, 6'd45};
            16'b00001001????????: return {5'd8, 6'd53};
            16'b00001000????????: return {5'd8, 6'd57};
            16'b00000111????????: return {5'd8, 6'd30};
            16'b00000110????????: return {5'd8, 6'd46};
            16'b00000101????????: return {5'd8, 6'd54};
            16'b00000100????????: return {5'd8, 6'd58};
            16'b000000111???????: return {5'd9, 6'd31};
            16'b000000110???????: return {5'd9, 6'd47};
            16'b000000101???????: return {5'd9, 6'd55};
            16'b000000100???????: return {5'd9, 6'd59};
            16'b000000011???????: return {5'd9, 6'd27};
            16'b000000010???????: return {5'd9, 6'd39};
            default: return '0;
        endcase
    endfunction
    // Table B.4, motion_code.
    function automatic logic [10:0] vlc_motion(input logic [15:0] b);   // {length, value}; length 0: no code
        casez (b)
            16'b1???????????????: return {5'd1, 6'sd0};
            16'b010?????????????: return {5'd3, 6'sd1};
            16'b011?????????????: return {5'd3, -6'sd1};
            16'b0010????????????: return {5'd4, 6'sd2};
            16'b0011????????????: return {5'd4, -6'sd2};
            16'b00010???????????: return {5'd5, 6'sd3};
            16'b00011???????????: return {5'd5, -6'sd3};
            16'b0000110?????????: return {5'd7, 6'sd4};
            16'b0000111?????????: return {5'd7, -6'sd4};
            16'b00001010????????: return {5'd8, 6'sd5};
            16'b00001011????????: return {5'd8, -6'sd5};
            16'b00001000????????: return {5'd8, 6'sd6};
            16'b00001001????????: return {5'd8, -6'sd6};
            16'b00000110????????: return {5'd8, 6'sd7};
            16'b00000111????????: return {5'd8, -6'sd7};
            16'b0000010110??????: return {5'd10, 6'sd8};
            16'b0000010111??????: return {5'd10, -6'sd8};
            16'b0000010100??????: return {5'd10, 6'sd9};
            16'b0000010101??????: return {5'd10, -6'sd9};
            16'b0000010010??????: return {5'd10, 6'sd10};
            16'b0000010011??????: return {5'd10, -6'sd10};
            16'b00000100010?????: return {5'd11, 6'sd11};
            16'b00000100011?????: return {5'd11, -6'sd11};
            16'b00000100000?????: return {5'd11, 6'sd12};
            16'b00000100001?????: return {5'd11, -6'sd12};
            16'b00000011110?????: return {5'd11, 6'sd13};
            16'b00000011111?????: return {5'd11, -6'sd13};
            16'b00000011100?????: return {5'd11, 6'sd14};
            16'b00000011101?????: return {5'd11, -6'sd14};
            16'b00000011010?????: return {5'd11, 6'sd15};
            16'b00000011011?????: return {5'd11, -6'sd15};
            16'b00000011000?????: return {5'd11, 6'sd16};
            16'b00000011001?????: return {5'd11, -6'sd16};
            default: return '0;
        endcase
    endfunction
    // Table B.5a, dct_dc_size_luminance.
    function automatic logic [8:0] vlc_dc_luma(input logic [15:0] b);   // {length, value}; length 0: no code
        casez (b)
            16'b100?????????????: return {5'd3, 4'd0};
            16'b00??????????????: return {5'd2, 4'd1};
            16'b01??????????????: return {5'd2, 4'd2};
            16'b101?????????????: return {5'd3, 4'd3};
            16'b110?????????????: return {5'd3, 4'd4};
            16'b1110????????????: return {5'd4, 4'd5};
            16'b11110???????????: return {5'd5, 4'd6};
            16'b111110??????????: return {5'd6, 4'd7};
            16'b1111110?????????: return {5'd7, 4'd8};
            default: return '0;
        endcase
    endfunction
    // Table B.5b, dct_dc_size_chrominance.
    function automatic logic [8:0] vlc_dc_chroma(input logic [15:0] b);   // {length, value}; length 0: no code
        casez (b)
            16'b00??????????????: return {5'd2, 4'd0};
            16'b01??????????????: return {5'd2, 4'd1};
            16'b10??????????????: return {5'd2, 4'd2};
            16'b110?????????????: return {5'd3, 4'd3};
            16'b1110????????????: return {5'd4, 4'd4};
            16'b11110???????????: return {5'd5, 4'd5};
            16'b111110??????????: return {5'd6, 4'd6};
            16'b1111110?????????: return {5'd7, 4'd7};
            16'b11111110????????: return {5'd8, 4'd8};
            default: return '0;
        endcase
    endfunction
    // Table B.5c, dct_coeff_next (the sign follows): {end of block, escape, run, level}.
    function automatic logic [17:0] vlc_coef(input logic [15:0] b);   // {length, value}; length 0: no code
        casez (b)
            16'b10??????????????: return {5'd2, {1'b1, 1'b0, 5'd0, 6'd0}};
            16'b11??????????????: return {5'd2, {1'b0, 1'b0, 5'd0, 6'd1}};
            16'b011?????????????: return {5'd3, {1'b0, 1'b0, 5'd1, 6'd1}};
            16'b0100????????????: return {5'd4, {1'b0, 1'b0, 5'd0, 6'd2}};
            16'b0101????????????: return {5'd4, {1'b0, 1'b0, 5'd2, 6'd1}};
            16'b00101???????????: return {5'd5, {1'b0, 1'b0, 5'd0, 6'd3}};
            16'b00111???????????: return {5'd5, {1'b0, 1'b0, 5'd3, 6'd1}};
            16'b00110???????????: return {5'd5, {1'b0, 1'b0, 5'd4, 6'd1}};
            16'b000110??????????: return {5'd6, {1'b0, 1'b0, 5'd1, 6'd2}};
            16'b000111??????????: return {5'd6, {1'b0, 1'b0, 5'd5, 6'd1}};
            16'b000101??????????: return {5'd6, {1'b0, 1'b0, 5'd6, 6'd1}};
            16'b000100??????????: return {5'd6, {1'b0, 1'b0, 5'd7, 6'd1}};
            16'b0000110?????????: return {5'd7, {1'b0, 1'b0, 5'd0, 6'd4}};
            16'b0000100?????????: return {5'd7, {1'b0, 1'b0, 5'd2, 6'd2}};
            16'b0000111?????????: return {5'd7, {1'b0, 1'b0, 5'd8, 6'd1}};
            16'b0000101?????????: return {5'd7, {1'b0, 1'b0, 5'd9, 6'd1}};
            16'b000001??????????: return {5'd6, {1'b0, 1'b1, 5'd0, 6'd0}};
            16'b00100110????????: return {5'd8, {1'b0, 1'b0, 5'd0, 6'd5}};
            16'b00100001????????: return {5'd8, {1'b0, 1'b0, 5'd0, 6'd6}};
            16'b00100101????????: return {5'd8, {1'b0, 1'b0, 5'd1, 6'd3}};
            16'b00100100????????: return {5'd8, {1'b0, 1'b0, 5'd3, 6'd2}};
            16'b00100111????????: return {5'd8, {1'b0, 1'b0, 5'd10, 6'd1}};
            16'b00100011????????: return {5'd8, {1'b0, 1'b0, 5'd11, 6'd1}};
            16'b00100010????????: return {5'd8, {1'b0, 1'b0, 5'd12, 6'd1}};
            16'b00100000????????: return {5'd8, {1'b0, 1'b0, 5'd13, 6'd1}};
            16'b0000001010??????: return {5'd10, {1'b0, 1'b0, 5'd0, 6'd7}};
            16'b0000001100??????: return {5'd10, {1'b0, 1'b0, 5'd1, 6'd4}};
            16'b0000001011??????: return {5'd10, {1'b0, 1'b0, 5'd2, 6'd3}};
            16'b0000001111??????: return {5'd10, {1'b0, 1'b0, 5'd4, 6'd2}};
            16'b0000001001??????: return {5'd10, {1'b0, 1'b0, 5'd5, 6'd2}};
            16'b0000001110??????: return {5'd10, {1'b0, 1'b0, 5'd14, 6'd1}};
            16'b0000001101??????: return {5'd10, {1'b0, 1'b0, 5'd15, 6'd1}};
            16'b0000001000??????: return {5'd10, {1'b0, 1'b0, 5'd16, 6'd1}};
            16'b000000011101????: return {5'd12, {1'b0, 1'b0, 5'd0, 6'd8}};
            16'b000000011000????: return {5'd12, {1'b0, 1'b0, 5'd0, 6'd9}};
            16'b000000010011????: return {5'd12, {1'b0, 1'b0, 5'd0, 6'd10}};
            16'b000000010000????: return {5'd12, {1'b0, 1'b0, 5'd0, 6'd11}};
            16'b000000011011????: return {5'd12, {1'b0, 1'b0, 5'd1, 6'd5}};
            16'b000000010100????: return {5'd12, {1'b0, 1'b0, 5'd2, 6'd4}};
            16'b000000011100????: return {5'd12, {1'b0, 1'b0, 5'd3, 6'd3}};
            16'b000000010010????: return {5'd12, {1'b0, 1'b0, 5'd4, 6'd3}};
            16'b000000011110????: return {5'd12, {1'b0, 1'b0, 5'd6, 6'd2}};
            16'b000000010101????: return {5'd12, {1'b0, 1'b0, 5'd7, 6'd2}};
            16'b000000010001????: return {5'd12, {1'b0, 1'b0, 5'd8, 6'd2}};
            16'b000000011111????: return {5'd12, {1'b0, 1'b0, 5'd17, 6'd1}};
            16'b000000011010????: return {5'd12, {1'b0, 1'b0, 5'd18, 6'd1}};
            16'b000000011001????: return {5'd12, {1'b0, 1'b0, 5'd19, 6'd1}};
            16'b000000010111????: return {5'd12, {1'b0, 1'b0, 5'd20, 6'd1}};
            16'b000000010110????: return {5'd12, {1'b0, 1'b0, 5'd21, 6'd1}};
            16'b0000000011010???: return {5'd13, {1'b0, 1'b0, 5'd0, 6'd12}};
            16'b0000000011001???: return {5'd13, {1'b0, 1'b0, 5'd0, 6'd13}};
            16'b0000000011000???: return {5'd13, {1'b0, 1'b0, 5'd0, 6'd14}};
            16'b0000000010111???: return {5'd13, {1'b0, 1'b0, 5'd0, 6'd15}};
            16'b0000000010110???: return {5'd13, {1'b0, 1'b0, 5'd1, 6'd6}};
            16'b0000000010101???: return {5'd13, {1'b0, 1'b0, 5'd1, 6'd7}};
            16'b0000000010100???: return {5'd13, {1'b0, 1'b0, 5'd2, 6'd5}};
            16'b0000000010011???: return {5'd13, {1'b0, 1'b0, 5'd3, 6'd4}};
            16'b0000000010010???: return {5'd13, {1'b0, 1'b0, 5'd5, 6'd3}};
            16'b0000000010001???: return {5'd13, {1'b0, 1'b0, 5'd9, 6'd2}};
            16'b0000000010000???: return {5'd13, {1'b0, 1'b0, 5'd10, 6'd2}};
            16'b0000000011111???: return {5'd13, {1'b0, 1'b0, 5'd22, 6'd1}};
            16'b0000000011110???: return {5'd13, {1'b0, 1'b0, 5'd23, 6'd1}};
            16'b0000000011101???: return {5'd13, {1'b0, 1'b0, 5'd24, 6'd1}};
            16'b0000000011100???: return {5'd13, {1'b0, 1'b0, 5'd25, 6'd1}};
            16'b0000000011011???: return {5'd13, {1'b0, 1'b0, 5'd26, 6'd1}};
            16'b00000000011111??: return {5'd14, {1'b0, 1'b0, 5'd0, 6'd16}};
            16'b00000000011110??: return {5'd14, {1'b0, 1'b0, 5'd0, 6'd17}};
            16'b00000000011101??: return {5'd14, {1'b0, 1'b0, 5'd0, 6'd18}};
            16'b00000000011100??: return {5'd14, {1'b0, 1'b0, 5'd0, 6'd19}};
            16'b00000000011011??: return {5'd14, {1'b0, 1'b0, 5'd0, 6'd20}};
            16'b00000000011010??: return {5'd14, {1'b0, 1'b0, 5'd0, 6'd21}};
            16'b00000000011001??: return {5'd14, {1'b0, 1'b0, 5'd0, 6'd22}};
            16'b00000000011000??: return {5'd14, {1'b0, 1'b0, 5'd0, 6'd23}};
            16'b00000000010111??: return {5'd14, {1'b0, 1'b0, 5'd0, 6'd24}};
            16'b00000000010110??: return {5'd14, {1'b0, 1'b0, 5'd0, 6'd25}};
            16'b00000000010101??: return {5'd14, {1'b0, 1'b0, 5'd0, 6'd26}};
            16'b00000000010100??: return {5'd14, {1'b0, 1'b0, 5'd0, 6'd27}};
            16'b00000000010011??: return {5'd14, {1'b0, 1'b0, 5'd0, 6'd28}};
            16'b00000000010010??: return {5'd14, {1'b0, 1'b0, 5'd0, 6'd29}};
            16'b00000000010001??: return {5'd14, {1'b0, 1'b0, 5'd0, 6'd30}};
            16'b00000000010000??: return {5'd14, {1'b0, 1'b0, 5'd0, 6'd31}};
            16'b000000000011000?: return {5'd15, {1'b0, 1'b0, 5'd0, 6'd32}};
            16'b000000000010111?: return {5'd15, {1'b0, 1'b0, 5'd0, 6'd33}};
            16'b000000000010110?: return {5'd15, {1'b0, 1'b0, 5'd0, 6'd34}};
            16'b000000000010101?: return {5'd15, {1'b0, 1'b0, 5'd0, 6'd35}};
            16'b000000000010100?: return {5'd15, {1'b0, 1'b0, 5'd0, 6'd36}};
            16'b000000000010011?: return {5'd15, {1'b0, 1'b0, 5'd0, 6'd37}};
            16'b000000000010010?: return {5'd15, {1'b0, 1'b0, 5'd0, 6'd38}};
            16'b000000000010001?: return {5'd15, {1'b0, 1'b0, 5'd0, 6'd39}};
            16'b000000000010000?: return {5'd15, {1'b0, 1'b0, 5'd0, 6'd40}};
            16'b000000000011111?: return {5'd15, {1'b0, 1'b0, 5'd1, 6'd8}};
            16'b000000000011110?: return {5'd15, {1'b0, 1'b0, 5'd1, 6'd9}};
            16'b000000000011101?: return {5'd15, {1'b0, 1'b0, 5'd1, 6'd10}};
            16'b000000000011100?: return {5'd15, {1'b0, 1'b0, 5'd1, 6'd11}};
            16'b000000000011011?: return {5'd15, {1'b0, 1'b0, 5'd1, 6'd12}};
            16'b000000000011010?: return {5'd15, {1'b0, 1'b0, 5'd1, 6'd13}};
            16'b000000000011001?: return {5'd15, {1'b0, 1'b0, 5'd1, 6'd14}};
            16'b0000000000010011: return {5'd16, {1'b0, 1'b0, 5'd1, 6'd15}};
            16'b0000000000010010: return {5'd16, {1'b0, 1'b0, 5'd1, 6'd16}};
            16'b0000000000010001: return {5'd16, {1'b0, 1'b0, 5'd1, 6'd17}};
            16'b0000000000010000: return {5'd16, {1'b0, 1'b0, 5'd1, 6'd18}};
            16'b0000000000010100: return {5'd16, {1'b0, 1'b0, 5'd6, 6'd3}};
            16'b0000000000011010: return {5'd16, {1'b0, 1'b0, 5'd11, 6'd2}};
            16'b0000000000011001: return {5'd16, {1'b0, 1'b0, 5'd12, 6'd2}};
            16'b0000000000011000: return {5'd16, {1'b0, 1'b0, 5'd13, 6'd2}};
            16'b0000000000010111: return {5'd16, {1'b0, 1'b0, 5'd14, 6'd2}};
            16'b0000000000010110: return {5'd16, {1'b0, 1'b0, 5'd15, 6'd2}};
            16'b0000000000010101: return {5'd16, {1'b0, 1'b0, 5'd16, 6'd2}};
            16'b0000000000011111: return {5'd16, {1'b0, 1'b0, 5'd27, 6'd1}};
            16'b0000000000011110: return {5'd16, {1'b0, 1'b0, 5'd28, 6'd1}};
            16'b0000000000011101: return {5'd16, {1'b0, 1'b0, 5'd29, 6'd1}};
            16'b0000000000011100: return {5'd16, {1'b0, 1'b0, 5'd30, 6'd1}};
            16'b0000000000011011: return {5'd16, {1'b0, 1'b0, 5'd31, 6'd1}};
            default: return '0;
        endcase
    endfunction
    // ------------------------------------------------------------------
    // The bit window and the start codes.
    logic [55:0] win;                        // the next bits, first at bit 55
    logic [5:0]  cnt;                        // how many are the stream's; the rest are zero
    logic [1:0]  zeros;                      // zero bytes held back: they may begin a start code
    logic        pad;                        // a start code ended what is in the window
    logic        want_code;                  // the byte after 00 00 01
    logic        code_valid;
    logic [7:0]  code;
    logic        skipping;                   // drop bytes until the next start code
    logic [23:0] top;
    logic        have;                       // 24 bits to read (zeros past the end count)
    logic        past_end;
    assign top = win[55:32];
    assign have = pad || cnt >= 6'd24;
    assign past_end = pad && cnt == 6'd0;
    assign es_ready = want_code || (!pad && !code_valid && (skipping || cnt <= 6'd32));

    // ------------------------------------------------------------------
    typedef enum logic [5:0] {
        DISPATCH, SEEK, FINISH, FINISH_WAIT,
        SEQ_WAIT, SEQ1, SEQ2, SEQ3, SEQ4, QLOAD, QDEF, SEQ_END, SEQ_MAP,
        PIC0, PIC1, PIC2, PIC3, PIC_ASK,
        SLICE0, SLICE1, MB_TOP, MBA, STEP, SKIPREC, TYPE, QUANT, MV, CBP, REC,
        BLK, DC, COEF, ESC, PUSH, END, BERR, ERR
    } state_t;
    state_t st;

    logic        in_pic, decodable, parity;
    assign pic_decoded = decodable;
    logic [7:0]  vpos;
    logic        full_f, full_b;
    logic [2:0]  f_f, f_b;
    logic        q_second;                   // the non-intra matrix
    logic [5:0]  qi;
    logic        map [1024];                 // the macroblocks this picture has written: == parity
    logic [9:0]  addr;
    logic [9:0]  sweep;
    logic signed [6:0] x;                    // -1 before a slice's first macroblock
    logic [7:0]  y;
    logic [15:0] steps;
    logic        first;
    logic [4:0]  qscale;
    logic [4:0]  t;                          // {quant, forward, backward, pattern, intra}
    logic [1:0]  last_type;                  // {forward, backward} of the macroblock before
    logic [1:0]  mvc;                        // forward x, y, backward x, y
    logic signed [11:0] pf_x, pf_y, pb_x, pb_y;
    logic signed [23:0] dc [3];
    logic [5:0]  pattern;
    logic [2:0]  blk;
    logic [6:0]  pos;                        // the next coefficient's place in the scan
    logic        firstc;
    logic        hold_valid;
    logic [5:0]  hold_index, nxt_index;
    logic signed [11:0] hold_level, nxt_level;
    logic        hold_dc, nxt_dc;

    assign addr = 10'(y) * 10'(mbw) + 10'(x);
    initial for (int i = 0; i < 1024; ++i) map[i] = 1'b0;
    assign coef_valid = (st == PUSH && hold_valid) || st == END || st == BERR;
    assign coef_index = st == BERR && !hold_valid ? 6'd0 : hold_index;
    assign coef_level = st == BERR && !hold_valid ? 12'sd0 : hold_level;
    assign coef_dc = st == BERR && !hold_valid ? 1'b0 : hold_dc;
    assign coef_last = st == END || st == BERR;
    assign coef_abandon = st == BERR;

    // One motion vector component (2.4.4.2) from the window.
    logic [10:0] mv_d;
    logic signed [5:0] mv_code;
    logic [2:0]  mv_rs;
    logic [5:0]  mv_after;                   // the six bits after the code
    logic [5:0]  mv_r;
    logic signed [13:0] mv_delta, mv_v, mv_f;
    logic signed [11:0] mv_pred;
    logic [4:0]  mv_len;
    always_comb begin
        mv_d = vlc_motion(top[23:8]);
        mv_code = $signed(mv_d[5:0]);
        mv_rs = (mvc[1] ? f_b : f_f) - 3'd1;
        mv_after = 6'((top << mv_d[10:6]) >> 18);
        mv_r = mv_after >> (3'd6 - mv_rs);
        mv_f = 14'sd1 <<< mv_rs;
        mv_pred = mvc == 2'd0 ? pf_x : mvc == 2'd1 ? pf_y : mvc == 2'd2 ? pb_x : pb_y;
        if (mv_rs == 3'd0 || mv_code == 6'sd0) begin
            mv_delta = 14'(mv_code);
            mv_len = mv_d[10:6];
        end else begin
            mv_delta = ((mv_code < 0 ? -14'(mv_code) : 14'(mv_code)) - 14'sd1) * mv_f + 14'($signed({1'b0, mv_r})) + 14'sd1;
            if (mv_code < 0) mv_delta = -mv_delta;
            mv_len = mv_d[10:6] + 5'(mv_rs);
        end
        mv_v = 14'(mv_pred) + mv_delta;
        if (mv_v < -(mv_f <<< 4)) mv_v = mv_v + (mv_f <<< 5);
        if (mv_v > (mv_f <<< 4) - 14'sd1) mv_v = mv_v - (mv_f <<< 5);
    end

    // The DC difference (2.4.3.7) from the window.
    logic [8:0]  dc_d;
    logic [3:0]  dc_size;
    logic [7:0]  dc_after;                   // the eight bits after the size
    logic [7:0]  dc_bits;
    logic signed [11:0] dc_diff;
    logic signed [23:0] dc_new;
    logic [1:0]  cc;
    always_comb begin
        cc = blk < 3'd4 ? 2'd0 : 2'(blk - 3'd3);
        dc_d = blk < 3'd4 ? vlc_dc_luma(top[23:8]) : vlc_dc_chroma(top[23:8]);
        dc_size = dc_d[3:0];
        dc_after = 8'((top << dc_d[8:4]) >> 16);
        dc_bits = dc_size == 4'd0 ? 8'd0 : dc_after >> (4'd8 - dc_size);
        dc_diff = dc_size == 4'd0 ? 12'sd0
                : !dc_bits[3'(dc_size - 4'd1)] ? 12'($signed({4'd0, dc_bits})) - ((12'sd1 <<< dc_size) - 12'sd1)
                : 12'($signed({4'd0, dc_bits}));
        dc_new = dc[cc] + 24'(dc_diff) * 24'sd8;
    end

    // A coefficient (2.4.2.7, table B.5c) from the window.
    logic [17:0] cf_d;
    logic [4:0]  cf_len;
    logic        cf_sign;
    logic [7:0]  esc_l;
    always_comb begin
        cf_d = vlc_coef(top[23:8]);
        cf_len = cf_d[17:13];
        cf_sign = top[5'd23 - cf_len];
        esc_l = top[17:10];
    end

    always_ff @(posedge clk) begin
        logic [4:0] k;                       // bits read this clock
        logic       take_code, seek;
        logic       have_pair;
        logic [5:0] run;
        logic signed [11:0] level;
        logic [6:0] place;
        logic [10:0] d11;
        logic [9:0]  d10;
        logic [10:0] dmba;
        logic [5:0]  w;
        k = '0; take_code = 1'b0; seek = 1'b0; have_pair = 1'b0;
        run = '0; level = '0;
        q_we <= 1'b0;
        pic_done <= 1'b0;
        error <= 1'b0;
        if (mb_valid && mb_ready) mb_valid <= 1'b0;

        unique case (st)
            DISPATCH: if (code_valid) begin
                if (in_pic && (code == 8'h00 || code == 8'hB3 || code == 8'hB8 || code == 8'hB7)) begin
                    x <= '0; y <= '0; st <= pic_noseq ? FINISH_WAIT : FINISH;
                end else begin
                    take_code = 1'b1;
                    vpos <= code;
                    if (code == 8'hB3) st <= SEQ_WAIT;
                    else if (code == 8'h00) st <= PIC0;
                    else if (code >= 8'h01 && code <= 8'hAF && in_pic && decodable) st <= SLICE0;
                    else st <= SEEK;
                end
            end
            SEEK: begin seek = 1'b1; st <= DISPATCH; end

            // The picture's end: blank what no slice gave, wait for the last write.
            FINISH: if (!mb_valid) begin
                map[addr] <= parity;
                if (map[addr] != parity) begin
                    mb_valid <= 1'b1; mb_blank <= 1'b1; mb_intra <= 1'b0; mb_fwd <= 1'b0; mb_bwd <= 1'b0;
                    mb_x <= 6'(x); mb_y <= 6'(y); mb_pattern <= '0;
                end
                if (7'(x) + 7'd1 == 7'(mbw)) begin
                    x <= '0; y <= y + 8'd1;
                    if (y + 8'd1 == 8'(mbh)) st <= FINISH_WAIT;
                end else x <= x + 7'sd1;
            end
            FINISH_WAIT: if (!mb_valid && !recon_busy) begin
                pic_done <= 1'b1; parity <= !parity; in_pic <= 1'b0; st <= DISPATCH;
            end

            // 2.4.2.3, the sequence header.
            SEQ_WAIT: if (!mb_valid && !recon_busy) st <= SEQ1;
            SEQ1: if (have) begin width <= top[23:12]; height <= top[11:0]; k = 5'd24; st <= SEQ2; end
            SEQ2: if (have) begin k = 5'd24; st <= SEQ3; end
            SEQ3: if (have) begin k = 5'd14; q_second <= 1'b0; st <= SEQ4; end
            SEQ4: if (have) begin k = 5'd1; qi <= '0; st <= top[23] ? QLOAD : QDEF; end
            QLOAD: if (have) begin
                q_we <= 1'b1; q_intra <= !q_second; q_index <= zigzag(qi); q_value <= top[23:16]; k = 5'd8;
                qi <= qi + 6'd1;
                if (qi == 6'd63) begin q_second <= 1'b1; st <= q_second ? SEQ_END : SEQ4; end
            end
            QDEF: begin
                q_we <= 1'b1; q_intra <= !q_second; q_index <= qi; q_value <= q_second ? 8'd16 : default_intra(qi);
                qi <= qi + 6'd1;
                if (qi == 6'd63) begin q_second <= 1'b1; st <= q_second ? SEQ_END : SEQ4; end
            end
            SEQ_END: begin
                if (width == 12'd0 || height == 12'd0 || width > 12'd496 || height > 12'd496) have_seq <= 1'b0;
                else begin
                    have_seq <= 1'b1;
                    mbw <= 6'((width + 12'd15) >> 4); mbh <= 6'((height + 12'd15) >> 4);
                end
                sweep <= '0;
                st <= SEQ_MAP;
            end
            // The size may have changed: every entry of the map marked
            // unwritten for the next picture (which writes `parity`), so a
            // macroblock the old size never reached is not taken as written.
            SEQ_MAP: begin
                map[sweep] <= !parity;
                sweep <= sweep + 10'd1;
                if (sweep == 10'd1023) st <= SEEK;
            end

            // 2.4.2.5, the picture header.
            PIC0: if (have) begin pic_tref <= top[23:14]; pic_type <= top[13:11]; k = 5'd13; st <= PIC1; end
            PIC1: if (have) begin k = 5'd16; f_f <= '0; f_b <= '0; st <= pic_type == 3'd2 || pic_type == 3'd3 ? PIC2 : PIC_ASK; end
            PIC2: if (have) begin full_f <= top[23]; f_f <= top[22:20]; k = 5'd4; st <= pic_type == 3'd3 ? PIC3 : PIC_ASK; end
            PIC3: if (have) begin full_b <= top[23]; f_b <= top[22:20]; k = 5'd4; st <= PIC_ASK; end
            PIC_ASK: if (!pic_valid) begin pic_valid <= 1'b1; pic_noseq <= !have_seq; end
            else if (pic_go) begin
                pic_valid <= 1'b0;
                in_pic <= 1'b1;
                decodable <= have_seq && (pic_type == 3'd1 || ((pic_type == 3'd2 || pic_type == 3'd3) && f_f != 3'd0
                              && (pic_type == 3'd2 || f_b != 3'd0) && pic_refs_ok));
                if (have_seq && !(pic_type == 3'd1 || ((pic_type == 3'd2 || pic_type == 3'd3) && f_f != 3'd0
                      && (pic_type == 3'd2 || f_b != 3'd0) && pic_refs_ok))) error <= 1'b1;
                st <= SEEK;
            end

            // 2.4.2.6, a slice.
            SLICE0: if (have) begin
                qscale <= top[23:19]; k = 5'd5;
                x <= -7'sd1; y <= vpos - 8'd1; first <= 1'b1;
                dc[0] <= 24'sd1024; dc[1] <= 24'sd1024; dc[2] <= 24'sd1024;
                pf_x <= '0; pf_y <= '0; pb_x <= '0; pb_y <= '0; last_type <= '0;
                st <= SLICE1;
            end
            SLICE1: if (have) begin
                if (top[23]) k = 5'd9;
                else begin k = 5'd1; st <= MB_TOP; end
            end
            MB_TOP: if (have) begin
                if (past_end || (!first && top[23:1] == 23'd0)) st <= SEEK;
                else begin steps <= '0; st <= MBA; end
            end
            // 2.4.2.7, a macroblock.
            MBA: if (have) begin
                dmba = vlc_mba(top[23:8]);
                k = dmba[10:6];
                if (dmba[10:6] == 5'd0) st <= ERR;
                // (steps stops short of wrapping: far past any picture, the walk ends in an error all the same)
                else if (dmba[5:0] == 6'd35) steps <= steps > 16'hFF00 ? steps : steps + 16'd33;
                else if (dmba[5:0] != 6'd34) begin steps <= steps > 16'hFF00 ? steps : steps + 16'(dmba[5:0]); st <= STEP; end
            end
            // Walk to the macroblock; each one passed over in a slice after its first is skipped.
            STEP: if (steps == 16'd0) st <= TYPE;
            else begin
                if (7'(x) + 7'd1 == 7'(mbw) && x >= 7'sd0) begin x <= '0; y <= y + 8'd1; end
                else x <= x + 7'sd1;
                steps <= steps - 16'd1;
                if ((7'(x) + 7'd1 == 7'(mbw) && x >= 7'sd0 ? y + 8'd1 : y) >= 8'(mbh)) st <= ERR;
                else if (!first && steps != 16'd1) st <= SKIPREC;
            end
            SKIPREC: if (!mb_valid) begin
                mb_valid <= 1'b1; mb_blank <= 1'b0; mb_intra <= 1'b0;
                mb_x <= 6'(x); mb_y <= 6'(y); mb_qscale <= qscale; mb_pattern <= '0;
                map[addr] <= parity;
                dc[0] <= 24'sd1024; dc[1] <= 24'sd1024; dc[2] <= 24'sd1024;
                if (pic_type == 3'd2) begin
                    pf_x <= '0; pf_y <= '0;
                    mb_fwd <= 1'b1; mb_bwd <= 1'b0; mb_fx <= '0; mb_fy <= '0; mb_bx <= '0; mb_by <= '0;
                end else begin
                    mb_fwd <= last_type[1]; mb_bwd <= last_type[0];
                    mb_fx <= full_f ? 13'(pf_x) <<< 1 : 13'(pf_x); mb_fy <= full_f ? 13'(pf_y) <<< 1 : 13'(pf_y);
                    mb_bx <= full_b ? 13'(pb_x) <<< 1 : 13'(pb_x); mb_by <= full_b ? 13'(pb_y) <<< 1 : 13'(pb_y);
                end
                st <= STEP;
            end
            TYPE: if (have) begin
                w = '0;
                unique case (pic_type)
                    3'd1: begin d10 = 10'(vlc_type_i(top[23:8])); w = {1'b0, d10[9:5]}; t <= d10[4:0]; end
                    3'd2: begin d10 = 10'(vlc_type_p(top[23:8])); w = {1'b0, d10[9:5]}; t <= d10[4:0]; end
                    default: begin d10 = 10'(vlc_type_b(top[23:8])); w = {1'b0, d10[9:5]}; t <= d10[4:0]; end
                endcase
                k = w[4:0];
                first <= 1'b0;
                st <= w == 6'd0 ? ERR : QUANT;
            end
            QUANT: if (have) begin
                if (t[4]) begin qscale <= top[23:19]; k = 5'd5; end
                mvc <= t[3] ? 2'd0 : 2'd2;
                st <= t[3] || t[2] ? MV : CBP;
            end
            MV: if (have) begin
                if (mv_d[10:6] == 5'd0) st <= ERR;
                else begin
                    k = mv_len;
                    unique case (mvc)
                        2'd0: pf_x <= 12'(mv_v);
                        2'd1: pf_y <= 12'(mv_v);
                        2'd2: pb_x <= 12'(mv_v);
                        default: pb_y <= 12'(mv_v);
                    endcase
                    mvc <= mvc + 2'd1;
                    if (mvc == 2'd3 || (mvc == 2'd1 && !t[2])) st <= CBP;
                end
            end
            CBP: if (have) begin
                d11 = vlc_cbp(top[23:8]);
                if (t[1] && d11[10:6] == 5'd0) st <= ERR;
                else begin
                    if (t[1]) k = d11[10:6];
                    pattern <= t[1] ? d11[5:0] : t[0] ? 6'd63 : 6'd0;
                    if (t[0]) begin pf_x <= '0; pf_y <= '0; pb_x <= '0; pb_y <= '0; end
                    else begin
                        dc[0] <= 24'sd1024; dc[1] <= 24'sd1024; dc[2] <= 24'sd1024;
                        if (pic_type == 3'd2 && !t[3]) begin pf_x <= '0; pf_y <= '0; end
                    end
                    st <= REC;
                end
            end
            REC: if (!mb_valid) begin
                mb_valid <= 1'b1; mb_blank <= 1'b0; mb_intra <= t[0];
                mb_x <= 6'(x); mb_y <= 6'(y); mb_qscale <= qscale; mb_pattern <= pattern;
                mb_fwd <= !t[0] && (pic_type == 3'd2 || t[3]); mb_bwd <= !t[0] && pic_type != 3'd2 && t[2];
                mb_fx <= full_f ? 13'(pf_x) <<< 1 : 13'(pf_x); mb_fy <= full_f ? 13'(pf_y) <<< 1 : 13'(pf_y);
                mb_bx <= full_b ? 13'(pb_x) <<< 1 : 13'(pb_x); mb_by <= full_b ? 13'(pb_y) <<< 1 : 13'(pb_y);
                map[addr] <= parity;
                last_type <= t[3:2];
                blk <= '0;
                st <= BLK;
            end

            // 2.4.2.8, a block.
            BLK: if (blk == 3'd6) st <= MB_TOP;
            else if (!pattern[3'd5 - blk]) blk <= blk + 3'd1;
            else if (t[0]) st <= DC;
            else begin pos <= '0; firstc <= 1'b1; st <= COEF; end
            DC: if (have) begin
                if (dc_d[8:4] == 5'd0) st <= BERR;
                else begin
                    k = dc_d[8:4] + 5'(dc_size);
                    dc[cc] <= dc_new;
                    nxt_index <= '0; nxt_dc <= 1'b1;
                    nxt_level <= dc_new < -24'sd2048 ? -12'sd2048 : dc_new > 24'sd2047 ? 12'sd2047 : 12'(dc_new);
                    pos <= 7'd1; firstc <= 1'b0;
                    st <= PUSH;
                end
            end
            COEF: if (have) begin
                if (firstc && top[23]) begin
                    k = 5'd2; run = '0; level = top[22] ? -12'sd1 : 12'sd1; have_pair = 1'b1;
                end else if (cf_len == 5'd0) st <= BERR;
                else if (cf_d[12]) begin k = cf_len; st <= END; end
                else if (cf_d[11]) begin k = cf_len; st <= ESC; end
                else begin
                    k = cf_len + 5'd1; run = {1'b0, cf_d[10:6]};
                    level = cf_sign ? -12'($signed({1'b0, cf_d[5:0]})) : 12'($signed({1'b0, cf_d[5:0]}));
                    have_pair = 1'b1;
                end
            end
            ESC: if (have) begin
                run = top[23:18];
                if (esc_l == 8'd0) begin k = 5'd22; level = 12'($signed({1'b0, top[9:2]})); end
                else if (esc_l == 8'd128) begin k = 5'd22; level = 12'($signed({1'b0, top[9:2]})) - 12'sd256; end
                else begin k = 5'd14; level = esc_l > 8'd128 ? 12'($signed({1'b0, esc_l})) - 12'sd256 : 12'($signed({1'b0, esc_l})); end
                have_pair = 1'b1;
            end
            PUSH: if (!hold_valid || coef_ready) begin
                hold_valid <= 1'b1; hold_index <= nxt_index; hold_level <= nxt_level; hold_dc <= nxt_dc;
                st <= COEF;
            end
            END: if (coef_ready) begin hold_valid <= 1'b0; blk <= blk + 3'd1; st <= BLK; end
            BERR: if (coef_ready) begin hold_valid <= 1'b0; st <= ERR; end
            ERR: begin error <= 1'b1; st <= SEEK; end
            default: st <= DISPATCH;
        endcase
        // A coefficient read: its place in the scan (2.4.4.1).
        if (have_pair) begin
            place = pos + 7'(run);
            firstc <= 1'b0;
            if (place > 7'd63) st <= BERR;
            else begin
                pos <= place + 7'd1;
                nxt_index <= 6'(place); nxt_level <= level; nxt_dc <= 1'b0;
                st <= PUSH;
            end
        end

        // The window: k bits gone, a byte in.
        begin
            logic [55:0] nw;
            logic [5:0]  nc;
            nw = win << k;
            nc = cnt > 6'(k) ? cnt - 6'(k) : 6'd0;
            if (es_valid && es_ready) begin
                if (want_code) begin code <= es_data; code_valid <= 1'b1; want_code <= 1'b0; end
                else if (es_data == 8'h00 && zeros != 2'd2) zeros <= zeros + 2'd1;
                else if (es_data == 8'h01 && zeros == 2'd2) begin zeros <= '0; want_code <= 1'b1; pad <= 1'b1; end
                else if (es_data == 8'h00) begin   // a third zero: the first is stuffing
                    if (!skipping) nc = nc + 6'd8;
                end else begin
                    if (!skipping) begin
                        nw = nw | (56'(es_data) << (6'd48 - nc - 6'(zeros) * 6'd8));
                        nc = nc + 6'd8 + 6'(zeros) * 6'd8;
                    end
                    zeros <= '0;
                end
            end
            if (take_code) begin code_valid <= 1'b0; pad <= 1'b0; skipping <= 1'b0; nw = '0; nc = '0; end
            if (seek) begin skipping <= 1'b1; nw = '0; nc = '0; end
            win <= nw; cnt <= nc;
        end

        if (reset || flush) begin
            st <= DISPATCH; in_pic <= 1'b0; parity <= 1'b1; have_seq <= 1'b0; pic_valid <= 1'b0; mb_valid <= 1'b0;
            hold_valid <= 1'b0; win <= '0; cnt <= '0; zeros <= '0; pad <= 1'b0; want_code <= 1'b0; code_valid <= 1'b0;
            skipping <= 1'b1; mbw <= 6'd1; mbh <= 6'd1;
        end
    end
endmodule
