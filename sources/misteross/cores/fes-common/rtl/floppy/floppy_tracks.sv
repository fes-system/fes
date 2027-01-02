// SPDX-License-Identifier: GPL-3.0-or-later
// The head of a drive over an image of raw tracks: what a disk holds that no
// list of sectors can, such as a copy-protected original. FES makes the image from
// an IPF file (sources/FogCast/amigatracks).
//
// The image has 16 KiB for each track, cylinder * 2 + side, in beats of eight
// words. Beat 0 says how many beats of data follow (word 2) and how many cells
// the last one has (word 3). A beat of data is 112 MFM cells, the first one on
// top, and a word: bit 15 marks a beat with noise, bits 12 to 0 are the clocks
// that its cells last. The beats of a track last one revolution together, so
// cells that are longer or shorter than their neighbours pass at their own speed.
//
// The drive's clock is 28.37632 MHz, 5,675,264 clocks for a revolution of 200 ms. A
// machine with a faster clock holds ce for the share of its clocks that make this
// rate, and ties it high if its own clock is that one. The memory port runs at clk.
module floppy_tracks (
    input  logic        clk, rst,
    input  logic        ce,                  // one clock of the drive
    input  logic        turning,
    input  logic        listening,           // low: the disk turns, but no cells are read
    input  logic [7:0]  track,
    output logic        pulse,               // a flux transition, 8 drive clocks long
    output logic        index,
    output logic        mem_req,             // one word at a time; ack ends it
    output logic [20:0] mem_addr,
    input  logic        mem_ack,
    input  logic [15:0] mem_rdata
);
    // 200 ms. The index hole is as wide as the one of an ADF.
    localparam logic [22:0] REVOLUTION = 23'd5675264, HOLE = 23'd57344;
    logic [22:0] angle;
    always_ff @(posedge clk)
        if (rst) angle <= '0;
        else if (ce && turning) angle <= angle == REVOLUTION - 23'd1 ? 23'd0 : angle + 23'd1;
    assign index = angle < HOLE;
    wire reading = turning && listening;

    // A word can arrive between two drive clocks. It waits for the next one.
    logic        req, got;
    logic [15:0] got_data;
    wire         ack  = mem_ack || got;
    wire  [15:0] data = got ? got_data : mem_rdata;
    assign mem_req = req && !got;
    always_ff @(posedge clk)
        if (rst || ce) got <= 1'b0;
        else if (mem_ack) begin got <= 1'b1; got_data <= mem_rdata; end

    // After a step or a head change the cells of the new track come in at the next
    // beat, from the place that is under the head: angle * beats / REVOLUTION.
    enum logic [2:0] {STOPPED, HEADER, DIVIDE, AIM, WAIT, PLAY} state;
    logic [7:0]  track_q;
    logic [9:0]  beats, beat, load;          // from 0; beat: first in the queue, load: read next
    logic [6:0]  last_cells;
    logic [3:0]  n;                          // step of the division
    logic [33:0] rest;                       // within the beat, in clocks * beats
    wire  [33:0] part = 34'(REVOLUTION) << n;
    wire         move = reading && track != track_q;
    wire  [9:0]  beat_after = beat == beats - 10'd1 ? 10'd0 : beat + 10'd1;
    wire  [9:0]  load_after = load == beats - 10'd1 ? 10'd0 : load + 10'd1;

    // The queue holds two beats. The last one of a track can be a single cell, and
    // then the first one has to be there already.
    logic [2:0]   word;
    logic         loaded, asked, stale;      // stale: the answer is for another place
    logic [111:0] load_cells;
    logic         load_noisy;
    logic [12:0]  load_clocks;
    logic         queued;
    logic [111:0] next_cells;
    logic         next_noisy;
    logic [12:0]  next_clocks;
    logic         start;                     // the queue's beat begins

    // The beat under the head.
    logic [111:0] cells;
    logic         noisy;
    logic [12:0]  clocks;
    logic [6:0]   count, left;               // its cells; those still to come after this one
    logic [13:0]  acc;                       // the cell ends when it reaches clocks
    logic [5:0]   since;                     // clocks since the cell began
    logic         flux;
    wire  [13:0]  acc_next  = acc + 14'(count);
    wire          cell_end  = state == PLAY && acc_next >= {1'b0, clocks};
    wire          beat_end  = cell_end && left == 0;

    // Where nothing was written the drive turns up its gain until it hears
    // something. That happens after three empty cells and stops at the next
    // transition.
    logic [1:0]   empty;
    logic         deaf;
    logic [16:0]  dice;
    always_ff @(posedge clk) if (rst || ce) dice <= rst ? 17'd1 : {dice[15:0], dice[16] ^ dice[13]};
    wire          from   = start ? next_cells[111] : cells[111];
    wire          marked = start ? next_noisy : noisy;
    wire          hears  = marked && !from && (deaf || empty == 2'd3);
    wire          flux_next = from || (hears && !flux && dice[0]);

    assign pulse = state == PLAY && reading && !move && flux && since >= 6'd24 && since < 6'd32;

    // rest runs on while the queue fills, so the beat starts on time.
    wire          due = rest + 34'(beats) >= 34'(REVOLUTION);
    wire          late = state == WAIT && due && !queued;   // the memory was too slow
    wire          dry  = state == PLAY && beat_end && !queued;
    logic         was_still;                 // the header is read when reading starts
    wire          wake = state == STOPPED && was_still;
    always_ff @(posedge clk) if (rst || ce) was_still <= rst || !reading;
    assign start = reading && !move && queued && (state == PLAY ? beat_end : state == WAIT && due);

    always_ff @(posedge clk) begin
        if (rst) begin
            state <= STOPPED; {track_q, beats, beat, load, last_cells, n, rest, word, queued, loaded, asked, stale} <= '0;
            {load_cells, load_noisy, load_clocks} <= '0;
            {next_cells, next_noisy, next_clocks, req, mem_addr} <= '0;
            {cells, noisy, clocks, count, left, acc, since, flux, empty, deaf} <= '0;
        end else if (ce) begin
            // Memory.
            if (ack) begin
                req <= 1'b0; asked <= 1'b0; stale <= 1'b0;
                if (asked && !stale) begin
                    word <= word + 3'd1;
                    if (state == HEADER) begin
                        if (word == 3'd2) beats <= data[9:0];
                        else begin
                            last_cells <= data[6:0];
                            state <= beats == 0 ? STOPPED : DIVIDE;
                            n <= 4'd9; beat <= '0; rest <= 34'(angle) * 34'(beats);
                        end
                    end else if (word == 3'd7) begin
                        load_noisy <= data[15]; load_clocks <= data[12:0]; loaded <= 1'b1;
                    end
                    else load_cells <= {load_cells[95:0], data};
                end
            end else if (!asked && (state == HEADER || ((state == WAIT || state == PLAY) && !loaded)) &&
                         reading && !move && !late && !dry) begin
                asked <= 1'b1; req <= 1'b1;
                mem_addr <= {track_q, state == HEADER ? 10'd0 : load + 10'd1, word};
            end

            if (start) queued <= 1'b0;
            if (loaded && (!queued || start)) begin
                next_cells <= load_cells; next_noisy <= load_noisy; next_clocks <= load_clocks;
                queued <= 1'b1; loaded <= 1'b0; load <= load_after;
            end

            case (state)
                DIVIDE: begin
                    if (rest >= part) begin rest <= rest - part; beat[n] <= 1'b1; end
                    n <= n - 4'd1;
                    if (n == 0) state <= AIM;
                end
                AIM: begin
                    state <= WAIT; beat <= beat_after; load <= beat_after; word <= '0;
                    queued <= 1'b0; loaded <= 1'b0;
                end
                WAIT: begin
                    rest <= rest + 34'(beats);
                    if (late) begin
                        rest <= rest + 34'(beats) - 34'(REVOLUTION);
                        beat <= beat_after; load <= beat_after; word <= '0;
                        queued <= 1'b0; loaded <= 1'b0; stale <= asked && !ack;
                    end
                end
                PLAY: begin
                    acc <= cell_end ? acc_next - {1'b0, clocks} : acc_next;
                    since <= cell_end ? 6'd0 : since + 6'(since != '1);
                    if (cell_end) begin
                        cells <= {cells[110:0], 1'b0}; left <= left - 7'd1;
                        flux <= flux_next;
                    end
                    if (dry) begin                      // find the place again
                        queued <= 1'b0; loaded <= 1'b0;
                        state <= DIVIDE; n <= 4'd9; beat <= '0; rest <= 34'(angle) * 34'(beats);
                        stale <= asked && !ack;
                    end
                end
                default: ;
            endcase
            if (start) begin
                state <= PLAY;
                // The first cell goes to flux now.
                cells <= {next_cells[110:0], 1'b0}; noisy <= next_noisy; clocks <= next_clocks;
                count <= beat == beats - 10'd1 ? last_cells : 7'd112;
                left  <= (beat == beats - 10'd1 ? last_cells : 7'd112) - 7'd1;
                acc <= '0; since <= '0; flux <= flux_next;
                beat <= beat_after;
            end
            if (start || cell_end) begin
                deaf  <= hears;
                empty <= from ? 2'd0 : empty + 2'(empty != '1);
            end

            if (!reading) begin
                state <= STOPPED; track_q <= track; stale <= asked && !ack;
            end else if (move || wake) begin
                state <= HEADER; track_q <= track; word <= 3'd2; queued <= 1'b0; loaded <= 1'b0;
                stale <= asked && !ack;
            end
        end
    end
endmodule
