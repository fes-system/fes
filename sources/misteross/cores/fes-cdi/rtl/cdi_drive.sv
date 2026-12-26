// SPDX-License-Identifier: GPL-3.0-or-later
// A stand-in for the CD drive of a CDI 490 as its system ROM meets it: the
// drive half of the IKAT's program, the CD7 servo and decoder, and the disc.
// None of it is documented; the packets are the ones the ROM's CD driver
// sends and takes on the slave's channel D, read by this project and, for
// their names, in the notes of the cdichips repository. See ../README.md.
//
// The disc is one data track, as a CD-i disc without audio tracks is: the
// frames `disc_frames` from 00:02:00, each asked for by number on the media
// port and given as its 2352 bytes.
//
// Packets are four bytes each way. From the host:
//   B0        status, answered  B0 00 b2 b3
//   B1        answered  B1 00 02 00, where the disc starts
//   B2        answered  B2 10 01 00, taken to say one disc in a tray
//   C0        go to the lead-in: the table of contents comes out as Q frames
//   E1 m s f  go to that time, BCD, and read: frames come out with their Q
//   E0 m s f  the same, since there is no audio track to play
//   C1        go on after C3      C2  stop      C3  hold
//   A6        open the tray       A7  close it
// and anything else is taken and ignored.
//
// CHOICE, all of it guided by the ROM's driver alone:
//   - b3 is 1 with the tray open, hF while going somewhere, hE once on
//     arriving, 5 with a disc in and the tray shut, 0 with none. b2 is 2
//     with a disc in and 0 without. The driver waits for a b2 that is not
//     zero, refuses to read at b3 = 1, and rearms the CIAP when hE follows
//     hF; its programs take 1 for an open tray and 5 for a loaded disc.
//     What a shut tray with no disc reports is not known.
//   - A status packet is also sent, unasked, on arriving, when the tray
//     has moved, and when a disc comes or goes with the tray shut (the
//     runtime's live insert; the shell starts a disc only on that report).
//   - Going somewhere takes SEEK_FRAMES frame times, wherever it is, and
//     longer while the media port still owes a frame asked for before: that
//     frame comes out before the arrival and does not move the new place on.
//   - The lead-in repeats four Q frames: points A0 (first track 1, disc
//     type h10, CD-i), A1 (last track 1), A2 (the lead-out, from
//     `disc_leadout`) and 01 (00:02:00), each with control and ADR h41.
//     Past the track's end the Q frames have track hAA and there is no
//     sector.
//   - A frame the media port gives late (by a sixteenth of a frame time)
//     starts the frame time again: the next is a whole frame time behind it,
//     as on a disc, so the host has the time it always has to empty a buffer.
//   - Held or stopped, the drive sends no frames.
//   - A time before 00:02:00 is treated as past the track's end.
module cdi_drive #(
    parameter int FRAME_CLOCKS = 400000,   // a 75th of a second
    parameter int SEEK_FRAMES = 8
) (
    input  logic        clk,
    input  logic        reset,

    // The slave's channel D, from the microcontroller's side.
    output logic        send,
    output logic [7:0]  wdata,
    input  logic        sent,
    input  logic        ready,
    input  logic [7:0]  rdata,
    output logic        take,

    // Frames for the CIAP.
    output logic        rx_valid,
    output logic        rx_q,
    output logic [7:0]  rx_data,
    output logic        rx_end,

    // The disc.
    input  logic        disc_present,
    input  logic [19:0] disc_frames,
    input  logic [23:0] disc_leadout,      // minutes, seconds, frames, BCD
    output logic        media_req,         // one clk: send frame media_frame
    output logic [19:0] media_frame,
    input  logic        media_valid,
    input  logic [7:0]  media_data,
    output logic        tray_open
);
    typedef enum logic [2:0] {IDLE, GOING, LEADIN, READING, HELD} mode_t;
    mode_t       mode, target, held_from;
    logic [23:0] command;
    logic [1:0]  command_n;
    logic [2:0]  wanted;                   // B0, B1, B2 to send
    logic        arrived;
    logic        had_disc;                 // disc_present, as last seen
    logic [31:0] packet;
    logic        sending;
    logic [1:0]  index;
    logic [31:0] timer;
    logic [7:0]  frames_left;
    logic [23:0] at;                       // BCD
    logic [19:0] number;                   // the frame at `at`, from 00:02:00; meaningless held_from it
    logic [1:0]  entry;
    logic        frame_busy, frame_main;
    logic [11:0] byte_n;
    logic [3:0]  q_n;
    logic [79:0] q;

    function automatic logic [7:0] bcd_up(input logic [7:0] v);
        return v[3:0] == 4'd9 ? {v[7:4] + 4'd1, 4'd0} : v + 8'd1;
    endfunction
    function automatic logic [7:0] bcd_down(input logic [7:0] v);
        return v[3:0] == 4'd0 ? {v[7:4] - 4'd1, 4'd9} : v - 8'd1;
    endfunction
    function automatic logic [19:0] binary(input logic [7:0] v);
        return 20'(v[7:4]) * 20'd10 + 20'(v[3:0]);
    endfunction
    // Two seconds less: the time within the track.
    wire [7:0]  second_1 = at[15:8] == 8'h00 ? 8'h59 : bcd_down(at[15:8]);
    wire [7:0]  second_2 = second_1 == 8'h00 ? 8'h59 : bcd_down(second_1);
    wire        borrow = at[15:8] < 8'h02;
    wire [23:0] in_track = {borrow ? bcd_down(at[23:16]) : at[23:16], second_2, at[7:0]};
    wire        loaded = disc_present && !tray_open;
    wire        past = number >= disc_frames;

    assign take = ready;
    assign send = sending;
    assign wdata = packet[31 - 8 * index -: 8];

    always_ff @(posedge clk) begin
        media_req <= 1'b0;
        rx_valid <= 1'b0;
        rx_end <= 1'b0;

        // Packets to the host, whole and only into an empty FIFO.
        if (sending) begin
            index <= index + 2'd1;
            if (index == 2'd3) sending <= 1'b0;
        end else if (wanted != 3'd0 && sent) begin
            sending <= 1'b1;
            index <= 2'd0;
            if (wanted[0]) begin
                packet <= {8'hb0, 8'h00, loaded ? 8'h02 : 8'h00,
                           tray_open ? 8'h01 : mode == GOING ? 8'h0f : arrived ? 8'h0e : loaded ? 8'h05 : 8'h00};
                wanted[0] <= 1'b0;
                if (mode != GOING) arrived <= 1'b0;
            end else if (wanted[1]) begin
                packet <= 32'hb1000200;
                wanted[1] <= 1'b0;
            end else begin
                packet <= 32'hb2100100;
                wanted[2] <= 1'b0;
            end
        end

        // A disc that comes or goes with the tray shut is reported unasked,
        // as a tray that has moved is: the runtime puts a disc in without the
        // tray, and the ROM's shell starts a disc only on that report.
        had_disc <= disc_present;
        if (disc_present != had_disc && !tray_open) wanted[0] <= 1'b1;

        // Frame times.
        timer <= timer + 32'd1;
        if (timer == 32'(FRAME_CLOCKS - 1)) begin
            timer <= 32'd0;
            if (mode == GOING) begin
                if (frames_left != 8'd1) frames_left <= frames_left - 8'd1;
                else if (!frame_busy) begin
                    mode <= loaded ? target : IDLE;
                    arrived <= 1'b1;
                    wanted[0] <= 1'b1;
                end
            end else if (mode == LEADIN && !frame_busy) begin
                frame_busy <= 1'b1;
                frame_main <= 1'b0;
                byte_n <= 12'd2352;
                q_n <= 4'd0;
                entry <= entry + 2'd1;
                unique case (entry)
                    2'd0: q <= {8'h41, 8'h00, 8'ha0, at, 8'h00, 24'h011000};
                    2'd1: q <= {8'h41, 8'h00, 8'ha1, at, 8'h00, 24'h010000};
                    2'd2: q <= {8'h41, 8'h00, 8'ha2, at, 8'h00, disc_leadout};
                    default: q <= {8'h41, 8'h00, 8'h01, at, 8'h00, 24'h000200};
                endcase
            end else if (mode == READING && !frame_busy) begin
                frame_busy <= 1'b1;
                frame_main <= !past;
                byte_n <= past ? 12'd2352 : 12'd0;
                q_n <= 4'd0;
                media_req <= !past;
                media_frame <= number;
                q <= {8'h41, past ? 8'haa : 8'h01, 8'h01, in_track, 8'h00, at};
            end
        end

        // A frame on its way to the CIAP: the sector without its sync, then Q.
        if (frame_busy) begin
            if (byte_n != 12'd2352) begin
                if (media_valid) begin
                    if (byte_n == 12'd0 && mode == READING && timer > 32'(FRAME_CLOCKS / 16)) timer <= 32'd0;
                    byte_n <= byte_n + 12'd1;
                    rx_valid <= byte_n >= 12'd12;
                    rx_q <= 1'b0;
                    rx_data <= media_data;
                end
            end else if (q_n != 4'd10) begin
                q_n <= q_n + 4'd1;
                rx_valid <= 1'b1;
                rx_q <= 1'b1;
                rx_data <= q[79 - 8 * q_n -: 8];
            end else begin
                rx_end <= 1'b1;
                frame_busy <= 1'b0;
                if ((frame_main || mode == READING) && mode != GOING) begin
                    number <= number + 20'd1;
                    if (at[7:0] != 8'h74) at[7:0] <= bcd_up(at[7:0]);
                    else begin
                        at[7:0] <= 8'h00;
                        if (at[15:8] != 8'h59) at[15:8] <= bcd_up(at[15:8]);
                        else begin
                            at[15:8] <= 8'h00;
                            at[23:16] <= bcd_up(at[23:16]);
                        end
                    end
                end
            end
        end

        // Packets from the host. A place to go to, given while a frame is on
        // its way out, is not stepped by that frame's end: these come last.
        if (ready) begin
            command <= {command[15:0], rdata};
            command_n <= command_n + 2'd1;
            if (command_n == 2'd3) unique case (command[23:16])
                8'hb0: wanted[0] <= 1'b1;
                8'hb1: wanted[1] <= 1'b1;
                8'hb2: wanted[2] <= 1'b1;
                8'hc0, 8'he0, 8'he1: if (loaded) begin
                    mode <= GOING;
                    target <= command[23:16] == 8'hc0 ? LEADIN : READING;
                    frames_left <= 8'(SEEK_FRAMES);
                    timer <= 32'd0;
                    at <= {command[15:0], rdata};
                    number <= binary(command[15:8]) * 20'd4500 + binary(command[7:0]) * 20'd75 + binary(rdata) - 20'd150;
                    entry <= 2'd0;
                    arrived <= 1'b0;
                end
                8'hc1: if (mode == HELD) mode <= held_from;
                8'hc2: if (mode != GOING) mode <= IDLE;
                8'hc3: if (mode == LEADIN || mode == READING) begin
                    held_from <= mode;
                    mode <= HELD;
                end
                8'ha6: begin
                    tray_open <= 1'b1;
                    mode <= IDLE;
                    wanted[0] <= 1'b1;
                end
                8'ha7: begin
                    tray_open <= 1'b0;
                    wanted[0] <= 1'b1;
                end
                default: ;
            endcase
        end

        if (reset) begin
            mode <= IDLE;
            target <= IDLE;
            held_from <= IDLE;
            command_n <= 2'd0;
            wanted <= 3'd0;
            arrived <= 1'b0;
            had_disc <= disc_present;
            sending <= 1'b0;
            index <= 2'd0;
            timer <= 32'd0;
            frame_busy <= 1'b0;
            tray_open <= 1'b0;
            at <= 24'd0;
            number <= 20'd0;
            entry <= 2'd0;
        end
    end
endmodule
