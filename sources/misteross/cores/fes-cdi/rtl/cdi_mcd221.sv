// SPDX-License-Identifier: GPL-3.0-or-later
// The MCD221 CD interface and audio processor (CIAP), as far as it is
// written: the path of a sector from the drive to the host. See
// ../README.md for where each fact comes from; in short, Motorola's
// technical summary gives the register and buffer addresses and nothing of
// their bits, Philips' CDI 470 service manual gives the identification
// register, and the rest is how the CDI 490's system ROM uses the chip,
// read twice: by this project, and in the notes of the cdichips repository.
//
// A frame from the drive is 2340 main channel bytes (a sector without its
// sync) and 10 subcode Q bytes, or the Q bytes alone. While decoding is on,
// each frame goes into the buffers of one of the two sets in turn:
//   h1200 data 0   h1B24 Q 0      h1BC2 data 1   h24E6 Q 1
// and the chip then sets that set's flags in BMAN and bits in ISR.
//   h2584 IER   an ISR bit set here requests the interrupt
//   h2586 ISR   bit 0 a sector is in a data buffer, bit 2 Q bytes are in a
//               Q buffer; reading it clears it
//   h2594 BMAN  bit 2/3 data buffer 0/1 holds a sector, bit 4/5 Q buffer 0/1
//   h2592 FILE  bits 7-0, the file number of the sectors to select
//   h258C TCM1  a bit for each of channels 0-15 to select, and
//   h2590 ACM2  one for each of channels 16-31
//   h2596 CCR   h0100 stops decoding; a word with bit 2 or bit 4 starts it;
//               bit 3 turns selection on, from the second sector after
//   h259A A_SHDW the format of sound the host puts in an ADPCM buffer:
//               bit 11 stereo, 12 18.9 kHz, 13 8 bits, 3 emphasis, the
//               coding byte's bits 0, 2, 4 and 6
//   h25A6 APCR  a word with bit 5 asks the audio processor for its
//               interrupt, ISR bit 3 and ASTAT bit 7: at once, or with bit
//               7 when the sound in the ADPCM buffers has been played; a
//               word with bit 6 takes such a wait back
//   h25AA ASTAT h0400, and bit 7 once the audio processor has interrupted
//   h25B4       read: where the audio processor is playing, the word of the
//               ADPCM buffers its sound group starts at
//   h25C2 DMACTL bit 14 starts a DMA transfer (REQ), bit 13 is its
//               direction (set: chip to memory), bits 12-0 the word it
//               starts at; the word steps with each operand and DONE ends it
//   h25C4       identification register: hCD02, CIAP 1.5
//   h2588 TACS  a bit for each of channels 0-15: an audio sector of a
//               channel set here goes to the audio processor
//   h25A6 APCR  also: a word with bit 8 starts playing, one with bit 9
//               stops it
//   h0000 ADPCM buffer 0, h0900 ADPCM buffer 1: the 2304 sound bytes of an
//               audio sector, its 18 sound groups; BMAN bit 0/1 says the
//               buffer holds a sector not yet played
// Every other address holds what is written to it, the microcode the host
// downloads included, and does nothing.
//
// Sound: the audio processor plays the buffers in turn while it is playing,
// each sample through cdi_adpcm, and gives a stereo sample at 37.8 kHz,
// paced from FRAME_CLOCKS, the clocks in a 75th of a second: 504 samples a
// frame time. A sound group is 16 bytes of sound parameters, bytes 0-3 and
// 8-11 the parameter bytes of units 0-7 (4-7 and 12-15 repeat them), and
// 112 bytes of data, 28 rows of four bytes, unit 2k's word in the low four
// bits of byte k of a row and unit 2k+1's in the high four; row s is the
// units' sample s. A parameter byte is the range in bits 3-0 and the filter
// in bits 5-4. The units of a group play in turn, in mono; in stereo units
// 0, 2, 4 and 6 are the left and 1, 3, 5 and 7 the right. The coding byte
// of the sector's subheader gives stereo (bit 0) and 18.9 kHz (bit 2). The
// sound group's size and parts and the 18 groups a sector are in Pioneer's
// US patent 5,336,844 (figure 3); the rest of the layout was read from a
// disc and checked by decoding it and comparing with an emulator's sound.
// The Green Book's chapter IV (IV.3.4 to IV.3.6) gives the same layout.
//
// 8-bit sound (level A, bit 4 of the coding byte), from the Green Book's
// section IV.3.5: a group has four units, bytes 0-3 their parameter bytes
// (4-15 repeat them), and the data byte of unit j's sample s is byte
// 16 + j + 4s, the whole byte the word. In mono the units play in turn; in
// stereo units 0 and 2 are the left and 1 and 3 the right, in pairs. The
// gain is 2^(8-R) (IV.5.3, in cdi_adpcm).
//
// Not written: emphasis, CD-DA, the mixing and volume registers,
// external audio, the error flags of a sector or of Q, the R-W subcode,
// the self test, the vector the chip can give.
//
// Selection: the cdichips notes name the three registers and CCR's h0008,
// and say a mode 2 sector must match them to go to memory. What the chip
// says of a sector it does not give is from ciapdriv: on an interrupt with
// no data buffer flagged it takes ISR bit 9 as the submode's trigger bit
// and bit 10 as its end of file bit. It has nothing there for the end of
// record bit, which it counts in every sector it is given: so a record's
// end on a channel not selected does not end a play. The 7th Guest has one
// between a picture and the film that follows it in the same play.
//
// CHOICE, where the ROM's use does not settle it:
//   - A written one clears a BMAN flag of bits 7-2. The ROM writes both
//     flags of a pair after it has used a buffer. The cdichips notes say a
//     written one toggles the bit.
//   - The sets are filled in turn whether or not the host has taken the
//     last, starting with set 0 after reset.
//   - CCR's words are known only by when the ROM writes them: h0100 at the
//     end of every operation, and h00C4, h0094, h0044 or h0010 where one
//     starts. Decoding turns on with the frame after the write.
//   - A CCR word that stops or starts decoding turns selection off: the ROM
//     writes h0008 again in each play, two sectors before its first.
//   - The sector after that write is given whatever it is, and selection
//     starts with the one after it: ciapdriv throws the next sector it is
//     given away unseen and takes the play's first from the one after, so a
//     sector held back there would cost the play its first.
//   - A sector not selected raises ISR bits 9 and 10 only if its file is the
//     one in FILE. Its Q is given as any sector's is, and the next sector
//     goes to the same buffers, so the last one given stays as it was. A
//     sector that is not mode 2 has no subheader and is always given.
//   - The ROM writes APCR h0020 or h00A0 and then waits for ISR bit 3 with
//     ASTAT bit 7. It writes h0020 to break off, and h00A0 once a sound
//     map's last buffer is filled, or for a play asked for while another's
//     sound is on; at the interrupt it stops the player. When more sound is
//     queued before that, it writes h0040 and fills the free buffer. So
//     h00A0 is taken as asking for the end of the sound and h0040 as no
//     longer asking; with nothing to play h00A0 is answered at once.
//     Answered at once while a buffer was still to play, it cost
//     Burn:Cycle's music the last buffer of each sound map. ASTAT's bit 7 is not cleared
//     again, and its h0400 is the reset value the cdichips notes give; the
//     ROM is not seen to need either.
//   - The registers repeat every 16 KB: the chip has address pins A13-A1.
//   - An audio sector of a TACS channel goes to an ADPCM buffer while
//     decoding is on: the cdichips notes say it is decoded "without being
//     passed to the host processor". Its header and subheader still go to
//     the data buffer, with its flag and ISR bit 0, and its Q is given as
//     any sector's is: the ROM reads the subheader, takes nothing by DMA,
//     and gives the buffer back, and without it Backgammon's first film
//     stays black (an audio sector holds that file's trigger bit). What
//     the data buffer holds past the subheader is not known; here the
//     bytes before and after the sound.
//   - The ROM writes APCR h0142 after it has set TACS and h0200 when it is
//     done with the sound; bit 8 and bit 9 are taken as start and stop.
//     Stopping empties both ADPCM buffers. Starting sets the decoder's
//     delays to zero, as the beginning of reproduction does in Philips'
//     patent, and plays from the start of the buffer it is pointed at.
//     Sectors are taken while stopped too, until both buffers are full.
//   - While nothing is ready to play the output is zero, and the delays
//     keep their values.
//   - An 18.9 kHz sample is given twice.
//   - A host write of BMAN bits 0-1 marks an ADPCM buffer full, and the
//     buffer takes A_SHDW as its coding byte, as the cdichips notes have it;
//     the ROM's ciapdriv sets A_SHDW from a sound map's coding byte by the
//     bit mapping above before each such write. A sector of TACS takes its
//     own coding byte instead.
//   - When a buffer has been played, ISR bit 1 is set (CHOICE): the notes
//     leave bit 1 unnamed, but ciapdriv enables it in IER (h060B) and, on
//     bit 1 or bit 13 while it plays a sound map, refills whichever buffer
//     BMAN shows empty. Bit 13, which leads it to stop, is never set here.
//   - h25B4 has no name or meaning in the notes. When ciapdriv is given a
//     sound map while another plays it doubles what it reads there; below
//     h0900 it fills buffer 1, else it takes h0900 off and fills buffer 0;
//     and with 16 groups or more behind the player it leaves the filling to
//     the next interrupt. So it is taken as the player's place in the
//     buffers in words, given to the sound group. Burn:Cycle queues its
//     sound this way.
//   - Stopping also points both the filling and the playing back at
//     buffer 0; a sector that comes while both buffers are full is dropped,
//     and the host still has its subheader.
module cdi_mcd221 #(
    parameter int FRAME_CLOCKS = 400000    // a 75th of a second in clocks
) (
    input  logic        clk,
    input  logic        reset,

    input  logic        cs,
    input  logic        we,
    input  logic [13:1] addr,
    input  logic [15:0] wdata,
    output logic        ack,
    output logic [15:0] rdata,
    output logic        irq,

    // The 68070's DMA channel: a single-address cycle with `dma_ack` up.
    output logic        dma_req,
    input  logic        dma_ack,
    input  logic        dma_dtc,           // the cycle ending now moved its operand
    input  logic        dma_done,          // and it is the last
    output logic [15:0] dma_wdata,         // chip to memory
    input  logic [15:0] dma_rdata,         // memory to chip

    // A frame from the drive: its main channel bytes, then its Q bytes,
    // then `rx_end` for a clock.
    input  logic        rx_valid,
    input  logic        rx_q,
    input  logic [7:0]  rx_data,
    input  logic        rx_end,

    // Sound: a stereo sample each time `audio_ce` is high.
    output logic        audio_ce,
    output logic signed [15:0] audio_left, audio_right
);
    localparam logic [12:0] IER = 13'h12c2, ISR = 13'h12c3, TACS = 13'h12c4, BMAN = 13'h12ca, CCR = 13'h12cb,
                            TCM1 = 13'h12c6, ACM2 = 13'h12c8, FILE = 13'h12c9,
                            APCR = 13'h12d3, ASTAT = 13'h12d5, DMACTL = 13'h12e1, IDR = 13'h12e2, ASHDW = 13'h12cd, APOS = 13'h12da;

    logic [15:0] ram [8192];
    // The host's read: the buffer's word read every clock, so the buffer is
    // block RAM with registered reads, or a register's, chosen after.
    logic [15:0] host_word, rdata_q;
    logic        rdata_ram;
    assign rdata = rdata_ram ? host_word : rdata_q;
    logic [15:0] ier, isr;
    logic [7:0]  bman;
    logic        decoding, taking, set, between, audio_int;
    logic        end_asked;                    // an interrupt asked for at the sound's end
    logic [11:0] main_n;
    logic [3:0]  q_n;
    logic [7:0]  high;
    logic        dma_out;
    logic [12:0] dma_at;
    logic [15:0] tacs;
    logic        audio_sector, keep, aset;     // this frame is an audio one of TACS, there is room for it, and where
    logic        mode2;
    logic [7:0]  chan;
    logic        selecting, armed, filter;     // selection asked for, as the last frame began, and on for this one
    logic [31:0] channels;                     // ACM2 and TCM1
    logic [7:0]  file;
    logic        same_file, skip;              // this sector: of FILE's file, and not selected
    logic [1:0]  marks;                        // what ISR says of it: end of file, trigger
    wire         selected = !filter || !mode2 || (same_file && chan < 8'd32 && channels[chan[4:0]]);
    logic [7:0]  coding [2];                    // the coding byte of the sound in each
    logic [7:0]  shadow;                       // A_SHDW as a coding byte

    // ---- The audio processor.
    typedef enum logic [2:0] {A_WAIT, A_PREAD, A_PARAM, A_WREAD, A_WORD, A_NEXT, A_PAIR} astate_t;
    astate_t     astate;
    logic        playing, pbuf;                 // the buffer being played
    logic [4:0]  group;
    logic [2:0]  unit;
    logic [4:0]  row;
    logic [5:0]  param;
    logic [7:0]  nib;                           // the word, in the top bits
    logic signed [21:0] h1 [2], h2 [2];         // the delays, by channel
    logic signed [15:0] got [2];                // the samples of this tick
    logic        half;                          // the second giving of an 18.9 kHz sample
    logic [31:0] pace;
    logic        tick;
    wire         stereo = coding[pbuf][0];
    wire         slow = coding[pbuf][2];
    wire         eight = coding[pbuf][4];
    // The byte of the buffer a unit's parameter or its word for this row is in.
    wire [11:0]  group_at = 12'(group) * 12'd128;
    wire [11:0]  param_at = group_at + {9'd0, unit} + (unit[2] ? 12'd4 : 12'd0);
    wire [11:0]  word_at = group_at + 12'd16 + 12'(row) * 12'd4 + (eight ? 12'(unit[1:0]) : 12'(unit[2:1]));
    wire [12:0]  abase = pbuf ? 13'h0480 : 13'h0000;
    logic [11:0] abyte;                         // the byte the player reads, a clock later in `aword`
    logic [15:0] aword;
    logic        alow;
    wire [7:0]   abyte_v = alow ? aword[7:0] : aword[15:8];
    wire         ach = stereo && unit[0];
    logic signed [21:0] dsum;
    logic signed [15:0] dsample;
    cdi_adpcm decode (
        .word(nib), .range(param[3:0]), .filter(param[5:4]), .s1(h1[ach]), .s2(h2[ach]), .sum(dsum), .sample(dsample)
    );

    // A stereo pair takes 12 clocks to decode, and must be done by the next sample.
    if (FRAME_CLOCKS < 504 * 16) begin : too_fast
        $error("cdi_mcd221: FRAME_CLOCKS leaves too few clocks a sample");
    end

    assign irq = |(isr & ier);
    wire [12:0] data_base = set ? 13'h0de1 : 13'h0900;
    wire [12:0] q_base = set ? 13'h1273 : 13'h0d92;
    wire        mine = cs && !ack;
    wire        rx_word = rx_valid && (taking || (!between && decoding)) && (rx_q ? q_n[0] : main_n[0]);
    // A sector's bytes 4-7 are its subheader: file, channel, submode, coding.
    // Its 2304 sound bytes start at byte 12.
    wire        to_audio = audio_sector && keep && !rx_q && main_n >= 12'd12 && main_n < 12'd2316;
    wire [12:0] rx_at = rx_q ? q_base + 13'(q_n[3:1]) :
                        to_audio ? (aset ? 13'h0480 : 13'h0000) + 13'((main_n - 12'd12) >> 1) : data_base + 13'(main_n[11:1]);
    wire        dma_step = dma_req && dma_ack && dma_dtc;
    wire [12:0] dma_next = dma_at + 13'(dma_step);
    // A word from memory that comes in a clock the drive's is stored in waits
    // for the next: the drive's come every other clock at most.
    wire         dma_in = dma_step && !dma_out;
    logic        held;
    logic [12:0] held_at;
    logic [15:0] held_word;

    always_ff @(posedge clk) begin
        ack <= 1'b0;
        dma_wdata <= ram[dma_next];
        aword <= ram[abase + 13'(abyte[11:1])];
        host_word <= ram[addr];
        alow <= abyte[0];
        dma_at <= dma_next;
        if (dma_step && dma_done) dma_req <= 1'b0;

        // One write a clock: the drive's first, then the DMA's, then the host's.
        if (rx_word) ram[rx_at] <= {high, rx_data};
        else if (held) ram[held_at] <= held_word;
        else if (dma_in) ram[dma_at] <= dma_rdata;
        else if (mine && we) ram[addr] <= wdata;
        if (dma_in && (rx_word || held)) begin
            held <= 1'b1;
            held_at <= dma_at;
            held_word <= dma_rdata;
        end else if (!rx_word) held <= 1'b0;

        if (mine && !held && !(we && (rx_word || dma_in))) begin
            ack <= 1'b1;
            rdata_ram <= 1'b0;
            unique case (addr)
                ISR: rdata_q <= isr;
                BMAN: rdata_q <= {8'd0, bman};
                IDR: rdata_q <= 16'hcd02;
                ASTAT: rdata_q <= {8'h04, audio_int, 7'd0};
                APOS: rdata_q <= {3'd0, abase + 13'(group_at[11:1])};
                default: rdata_ram <= 1'b1;
            endcase
            if (!we && addr == ISR) isr <= 16'd0;
            if (we) unique case (addr)
                IER: ier <= wdata;
                TACS: tacs <= wdata;
                BMAN: begin
                    bman <= {bman[7:2] & ~wdata[7:2], bman[1:0] | wdata[1:0]};
                    for (int n = 0; n < 2; n++)
                        if (wdata[n]) coding[n] <= shadow;
                end
                ASHDW: shadow <= {1'b0, wdata[3], 1'b0, wdata[13], 1'b0, wdata[12], 1'b0, wdata[11]};
                FILE: file <= wdata[7:0];
                TCM1: channels[15:0] <= wdata;
                ACM2: channels[31:16] <= wdata;
                CCR: if (wdata[8] || wdata[2] || wdata[4]) begin
                    decoding <= !wdata[8];
                    selecting <= 1'b0;
                    armed <= 1'b0;
                end else if (wdata[3]) selecting <= 1'b1;
                APCR: begin
                    if (wdata[5] && !wdata[7]) begin
                        isr[3] <= 1'b1;
                        audio_int <= 1'b1;
                    end
                    if (wdata[5] || wdata[6]) end_asked <= wdata[5] && wdata[7];
                    if (wdata[9]) begin
                        playing <= 1'b0;
                        bman[1:0] <= 2'b00;
                        aset <= 1'b0;
                        pbuf <= 1'b0;
                    end else if (wdata[8]) begin
                        playing <= 1'b1;
                        group <= 5'd0;
                        unit <= 3'd0;
                        row <= 5'd0;
                        half <= 1'b0;
                        astate <= A_WAIT;
                        h1[0] <= 22'sd0; h2[0] <= 22'sd0;
                        h1[1] <= 22'sd0; h2[1] <= 22'sd0;
                    end
                end
                DMACTL: begin
                    dma_req <= wdata[14];
                    dma_out <= wdata[13];
                    dma_at <= wdata[12:0];
                end
                default: ;
            endcase
        end

        if (rx_valid) begin
            between <= 1'b1;
            if (!between) begin
                taking <= decoding;
                armed <= selecting;
                filter <= selecting && armed;
            end
            // The coding byte: the sector is an audio one of a channel TACS has.
            if (!rx_q && main_n == 12'd3) mode2 <= rx_data == 8'h02;
            if (!rx_q && main_n == 12'd4) same_file <= rx_data == file;
            if (!rx_q && main_n == 12'd5) chan <= rx_data;
            // At the coding byte, `high` is the submode: bit 2 an audio sector.
            if (!rx_q && main_n == 12'd7) begin
                skip <= !selected;
                marks <= same_file ? {high[7], high[4]} : 2'b00;
            end
            if (taking && !rx_q && main_n == 12'd7 && selected && mode2 && high[2] && chan < 8'd16 && tacs[chan[3:0]]) begin
                audio_sector <= 1'b1;
                keep <= !bman[{2'b00, aset}];
                if (!bman[{2'b00, aset}]) coding[aset] <= rx_data;
            end
            high <= rx_data;
            if (rx_q) q_n <= q_n + 4'd1;
            else main_n <= main_n + 12'd1;
        end
        if (rx_end) begin
            if (taking && audio_sector) begin
                if (keep) begin
                    bman[{2'b00, aset}] <= 1'b1;
                    aset <= !aset;
                end
                bman[set ? 3 : 2] <= 1'b1;
                isr[0] <= 1'b1;
                if (q_n != 4'd0) begin
                    bman[set ? 5 : 4] <= 1'b1;
                    isr[2] <= 1'b1;
                end
                set <= !set;
            end else if (taking && skip) begin
                isr[10:9] <= isr[10:9] | marks;
                if (q_n != 4'd0) begin
                    bman[set ? 5 : 4] <= 1'b1;
                    isr[2] <= 1'b1;
                end
            end else if (taking) begin
                if (main_n != 12'd0) begin
                    bman[set ? 3 : 2] <= 1'b1;
                    isr[0] <= 1'b1;
                end
                if (q_n != 4'd0) begin
                    bman[set ? 5 : 4] <= 1'b1;
                    isr[2] <= 1'b1;
                end
                set <= !set;
            end
            between <= 1'b0;
            taking <= 1'b0;
            audio_sector <= 1'b0;
            skip <= 1'b0;
            main_n <= 12'd0;
            q_n <= 4'd0;
        end

        // The interrupt asked for at the sound's end; a write that takes the
        // asking back comes first.
        if (end_asked && !(playing && bman[1:0] != 2'b00) && !(mine && we && addr == APCR)) begin
            end_asked <= 1'b0;
            isr[3] <= 1'b1;
            audio_int <= 1'b1;
        end

        // The audio processor: a tick at 37.8 kHz, and between ticks the
        // next samples decoded, a parameter byte and a word at a time.
        tick <= 1'b0;
        if (pace + 32'd504 >= 32'(FRAME_CLOCKS)) begin
            pace <= pace + 32'd504 - 32'(FRAME_CLOCKS);
            tick <= 1'b1;
        end else pace <= pace + 32'd504;
        audio_ce <= tick;
        if (tick) begin
            audio_left <= got[0];
            audio_right <= got[1];
        end
        if (!playing) begin
            astate <= A_WAIT;
            got[0] <= 16'sd0;
            got[1] <= 16'sd0;
        end else unique case (astate)
            A_WAIT: if (tick) begin
                // The second giving first: it is the last sample's, whatever
                // the next buffer's rate, and whether or not it is in yet.
                if (half) half <= 1'b0;
                else if (!bman[{2'b00, pbuf}]) begin
                    got[0] <= 16'sd0;
                    got[1] <= 16'sd0;
                end else begin
                    half <= slow;
                    abyte <= param_at;
                    astate <= A_PREAD;
                end
            end
            A_PREAD: astate <= A_PARAM;
            A_PARAM: begin
                param <= abyte_v[5:0];
                abyte <= word_at;
                astate <= A_WREAD;
            end
            A_WREAD: astate <= A_WORD;
            A_WORD: begin
                nib <= eight ? abyte_v : {unit[0] ? abyte_v[7:4] : abyte_v[3:0], 4'd0};
                astate <= A_NEXT;
            end
            A_NEXT: begin
                // One sample of one unit.
                h2[ach] <= h1[ach];
                h1[ach] <= dsum;
                got[ach] <= dsample;
                if (!stereo) got[1] <= dsample;
                // The next unit, row, group and buffer: in stereo the
                // odd unit of the pair, then the next row of the pair.
                if (stereo && !unit[0]) begin
                    unit <= unit + 3'd1;
                    astate <= A_PAIR;
                end else begin
                    if (row != 5'd27) begin
                        row <= row + 5'd1;
                        if (stereo) unit <= unit - 3'd1;
                    end else begin
                        row <= 5'd0;
                        unit <= eight && unit == 3'd3 ? 3'd0 : unit + 3'd1;
                        if (unit == (eight ? 3'd3 : 3'd7)) begin
                            if (group != 5'd17) group <= group + 5'd1;
                            else begin
                                group <= 5'd0;
                                bman[{2'b00, pbuf}] <= 1'b0;
                                isr[1] <= 1'b1;
                                pbuf <= !pbuf;
                            end
                        end
                    end
                    astate <= A_WAIT;
                end
            end
            A_PAIR: begin
                // The right channel's unit.
                abyte <= param_at;
                astate <= A_PREAD;
            end
            default: astate <= A_WAIT;
        endcase

        if (reset) begin
            ack <= 1'b0;
            tacs <= 16'd0;
            shadow <= 8'd0;
            playing <= 1'b0;
            audio_sector <= 1'b0;
            keep <= 1'b0;
            aset <= 1'b0;
            pbuf <= 1'b0;
            abyte <= 12'd0;
            astate <= A_WAIT;
            pace <= 32'd0;
            audio_left <= 16'sd0;
            audio_right <= 16'sd0;
            got[0] <= 16'sd0;
            got[1] <= 16'sd0;
            ier <= 16'd0;
            isr <= 16'd0;
            bman <= 8'd0;
            decoding <= 1'b0;
            selecting <= 1'b0;
            armed <= 1'b0;
            filter <= 1'b0;
            channels <= 32'd0;
            file <= 8'd0;
            skip <= 1'b0;
            audio_int <= 1'b0;
            end_asked <= 1'b0;
            taking <= 1'b0;
            between <= 1'b0;
            set <= 1'b0;
            main_n <= 12'd0;
            q_n <= 4'd0;
            dma_req <= 1'b0;
            dma_out <= 1'b0;
            dma_at <= 13'd0;
            held <= 1'b0;
        end
    end
endmodule
