// SPDX-License-Identifier: GPL-3.0-or-later
`include "fes_pc386_atapi_cd.vh"
// The disc for cdi_core's media port, from the runtime's CD service
// (fes.media.atapi-cd): the control page and ring of
// fes.fabric.pc386-atapi-cd in HPS DDR, unchanged. The service runs MMC
// commands against the disc image; this asks for whole 2352-byte frames with
// READ CD and gives them to the drive a byte a clock.
//
// The disc: READ CAPACITY gives its length, taken as one data track from
// 00:02:00, as cdi_drive has it (disc_frames, and the lead-out's time in
// BCD). The host status word's present bit and media generation say when a
// disc comes, goes or changes; while one is being looked at, disc_present is
// low. A refused READ CAPACITY (the first command after an insert is, for
// unit attention) is asked again at the next look.
//
// Frames. Storage behind the service may take many frame times to answer, so
// frames are read ahead of the drive into AHEAD frames of memory here. The
// first frame the drive asks for starts a READ CD run of CHUNK frames at it
// (fewer at the disc's end); its frames are copied from the ring as they are
// produced and there is room, and once the run's last is copied the next run
// is asked for at once, with up to AHEAD frames still to give. A frame asked
// for that is among those held, or the next to come, goes on with them, those
// before it dropped; any other drops them all and copies from it, out of the
// last run if it is in it, else from a new one. A run the service refuses
// (one bad frame refuses it all) is asked again as the one frame next to
// copy; a frame it refuses alone is given as zeros and counted in `errors`,
// as is a frame wanted when the disc has gone or changed to one without it
// (the drive waits for every frame it asks for).
//
// A frame is copied from the ring, a word at a time, once the produced count
// covers all of it; a run fits the ring (CHUNK * 2352 bytes) and the next is
// asked for only when all of it is copied, so nothing is overwritten while it
// is read and the consumed count is not used. A command that makes no
// progress for RETRY_CLOCKS is asked again under a new sequence number.
//
// mem_*: a 64-bit master, word addressed, one access at a time; BASE is the
// control page's byte address on it. While hold is high (the window port's
// reset: no grant) no access is made and one in flight is dropped (the port
// drains it); the disc is not present and the frames held are dropped, but a
// frame being given is finished, and one wanted is given as zeros (counted in
// `errors`), so the drive never waits on it.
// When hold falls the host status is read at once. active is high while an
// access is in flight (the CD unit's drain before Prepare and Eject).
module cdi_disc_ring #(
    parameter logic [31:0] BASE = 32'h0,
    parameter int CHUNK = 75,
    parameter int AHEAD = 16,
    parameter int POLL_CLOCKS = 64,
    parameter int STATUS_CLOCKS = 65536,
    parameter int RETRY_CLOCKS = 15000000
) (
    input  logic        clk,
    input  logic        reset,
    input  logic        hold,
    output logic        active,
    output logic        disc_present,
    output logic [19:0] disc_frames,
    output logic [23:0] disc_leadout,
    input  logic        media_req,
    input  logic [19:0] media_frame,
    output logic        media_valid,
    output logic [7:0]  media_data,
    output logic [28:0] mem_address,
    output logic        mem_read,
    output logic        mem_write,
    output logic [63:0] mem_writedata,
    output logic [7:0]  mem_byteenable,
    input  logic        mem_waitrequest,
    input  logic        mem_readdatavalid,
    input  logic [63:0] mem_readdata,
    output logic [15:0] errors
);
    localparam int FRAME_WORDS = 294;
    localparam logic [28:0] CTL = BASE[31:3];
    localparam logic [28:0] REQ_W = CTL + 29'(`FES_PC386_ATAPI_CD_REQUEST_OFFSET >> 3);
    localparam logic [28:0] PROD_W = CTL + 29'(`FES_PC386_ATAPI_CD_PRODUCED_OFFSET >> 3);
    localparam logic [28:0] FINAL_W = CTL + 29'(`FES_PC386_ATAPI_CD_FINAL_OFFSET >> 3);
    localparam logic [28:0] STATUS_W = CTL + 29'(`FES_PC386_ATAPI_CD_HOST_STATUS_OFFSET >> 3);
    localparam logic [28:0] RING_W = CTL + 29'((`FES_PC386_ATAPI_CD_RING_OFFSET - `FES_PC386_ATAPI_CD_CONTROL_OFFSET) >> 3);
    localparam logic [31:0] MAGIC = 32'(`FES_PC386_ATAPI_CD_MAGIC);

    generate
        if (AHEAD < 2) begin : bad_ahead
            cdi_disc_ring_ahead_must_be_two_or_more mismatch ();
        end
        if (CHUNK < 1 || CHUNK * 2352 > `FES_PC386_ATAPI_CD_RING_BYTES) begin : bad_chunk
            cdi_disc_ring_chunk_must_fit_the_ring mismatch ();
        end
    endgenerate

    function automatic logic [7:0] bcd(input logic [6:0] v);
        return {4'(v / 7'd10), 4'(v % 7'd10)};
    endfunction

    // One access at a time: go with the address (and data for a write);
    // done for a clock when it has been taken (a write) or answered (a read).
    // A state that asks holds go until done.
    logic        go, go_write, done;
    logic [28:0] go_address;
    logic [63:0] go_data, rdata;
    logic        busy, reading;
    assign mem_byteenable = 8'hff;
    assign active = busy;
    always_ff @(posedge clk) begin
        done <= 1'b0;
        if (reset || hold) begin
            busy <= 1'b0;
            reading <= 1'b0;
            mem_read <= 1'b0;
            mem_write <= 1'b0;
        end else if (!busy) begin
            if (go && !done) begin   // not the asker's old request, in the clock it is answered
                busy <= 1'b1;
                mem_address <= go_address;
                mem_writedata <= go_data;
                mem_read <= !go_write;
                mem_write <= go_write;
            end
        end else if ((mem_read || mem_write) && !mem_waitrequest) begin
            mem_read <= 1'b0;
            mem_write <= 1'b0;
            reading <= mem_read;
            if (mem_write) begin
                busy <= 1'b0;
                done <= 1'b1;
            end
        end else if (reading && mem_readdatavalid) begin
            reading <= 1'b0;
            busy <= 1'b0;
            done <= 1'b1;
            rdata <= mem_readdata;
        end
    end

    localparam int WORDS = AHEAD * FRAME_WORDS;
    localparam int AW = $clog2(WORDS);
    localparam int NW = $clog2(AHEAD + 1);
    localparam int SW = $clog2(AHEAD);

    // The frames held: AHEAD slots, each at its first word's address, filled
    // at `tail` and given at `head`. `tail` is always `head` + `held`.
    logic [63:0]      store [0:WORDS-1];
    logic [63:0]      store_q;
    logic [AW-1:0]    store_raddr;
    logic [AHEAD-1:0] bad;               // refused: given as zeros
    logic             placed;            // head and tail mean something
    logic [19:0]      head, tail;
    logic [NW-1:0]    held;
    logic [AW-1:0]    head_at, tail_at;
    logic [SW-1:0]    head_slot, tail_slot;
    function automatic logic [AW-1:0] next_at(input logic [AW-1:0] v);
        return v == AW'(WORDS - FRAME_WORDS) ? '0 : v + AW'(FRAME_WORDS);
    endfunction
    function automatic logic [SW-1:0] next_slot(input logic [SW-1:0] v);
        return v == SW'(AHEAD - 1) ? '0 : v + SW'(1);
    endfunction

    typedef enum logic [3:0] {
        IDLE, STATUS, ASK_LO, ASK_HI, ASK, PRODUCED, FINAL, CAPACITY, LEADOUT, WORD, WAIT
    } state_t;
    state_t      st;
    logic [31:0] seq;
    logic [7:0]  gen;
    logic        known;              // the disc's length is known
    logic        cap;                // the command is READ CAPACITY
    logic        run_ok;             // run_lba/run_n are the last READ CD's
    logic [19:0] run_lba, run_n;
    logic [31:0] avail;              // bytes produced for this command
    logic [31:0] since, timer;       // clocks since the command was asked; since the last look
    logic [31:0] poll;
    logic        moved;              // tail has moved from the frame being copied
    logic [19:0] k;                  // the frame being copied, within the run
    logic [8:0]  w;                  // its word
    logic [19:0] lo;
    logic [6:0]  minutes;

    // Giving a frame to the drive.
    typedef enum logic [1:0] {REST, FETCH, READ, BYTES} give_t;
    give_t       give;
    logic        pend;
    logic [19:0] pend_frame;
    logic        zeros;              // it is given as zeros
    logic        from_store;         // it is the frame at head
    logic [8:0]  gw;
    logic [2:0]  b;
    logic [63:0] word;

    wire         in_run = run_ok && tail >= run_lba && tail - run_lba < run_n;
    wire [19:0]  left = disc_frames - tail;
    wire [19:0]  count = left < 20'(CHUNK) ? left : 20'(CHUNK);
    // READ CD of run_n frames at run_lba, every byte of each (sync, headers,
    // user data, EDC and ECC); bytes from the first in the low byte.
    wire [95:0] read_cd = {8'h00, 8'h00, 8'hf8, run_n[7:0], run_n[15:8], 4'h0, run_n[19:16],
                           run_lba[7:0], run_lba[15:8], 4'h0, run_lba[19:16], 8'h00, 8'h00, 8'hbe};
    wire [95:0] read_capacity = 96'h25;
    wire [95:0] cdb = cap ? read_capacity : read_cd;
    wire [31:0] need = cap ? 32'd8 : (32'(k) + 32'd1) * 32'd2352;   // through the frame's end
    wire [12:0] in_minute = 13'(lo + 20'd150 - 20'd4500 * 20'(minutes));
    wire [28:0] ring_word = RING_W + 29'(k) * 29'd294 + 29'(w);

    // The drive's frame, settled a step a clock while nothing is being given.
    wire asked = pend && give == REST;
    wire lost = !known || pend_frame >= disc_frames;
    wire ahead = placed && pend_frame >= head && pend_frame <= tail;
    wire take = asked && !lost && ahead && held != '0 && pend_frame == head;
    wire skip = asked && !lost && ahead && held != '0 && pend_frame != head;
    wire move = asked && !lost && !ahead;
    wire given = give == BYTES && b == 3'd7 && gw == 9'(FRAME_WORDS - 1);
    wire drop = !known || hold;          // nothing held but the frame being given
    wire refused = st == FINAL && done && !cap && !moved && run_n == 20'd1 &&
                   rdata[31:0] == seq && rdata[39:32] != 8'd0;
    wire copied = (st == WORD && done && !moved && w == 9'(FRAME_WORDS - 1)) || refused;
    wire add = copied && placed && !drop && !move;
    wire less = skip || (given && from_store && placed);

    always_ff @(posedge clk) begin
        if (st == WORD && done && !moved) store[tail_at + AW'(w)] <= rdata;
        store_q <= store[store_raddr];
    end
    assign store_raddr = head_at + AW'(gw);

    always_ff @(posedge clk) begin
        if (move) begin
            placed <= 1'b1;
            head <= pend_frame;
            tail <= pend_frame;
            held <= '0;
            head_at <= '0;
            tail_at <= '0;
            head_slot <= '0;
            tail_slot <= '0;
        end else begin
            held <= held + NW'(add) - NW'(less);
            if (add) begin
                tail <= tail + 20'd1;
                tail_at <= next_at(tail_at);
                tail_slot <= next_slot(tail_slot);
                bad[tail_slot] <= refused;
            end
            if (less) begin
                head <= head + 20'd1;
                head_at <= next_at(head_at);
                head_slot <= next_slot(head_slot);
            end
            // The slot being given is left alone: nothing is copied until a
            // frame is asked for of the next disc.
            if (drop) placed <= 1'b0;
        end
        if (reset) begin
            placed <= 1'b0;
            held <= '0;
        end
    end

    always_ff @(posedge clk) begin
        media_valid <= 1'b0;
        if (media_req) begin
            pend <= 1'b1;
            pend_frame <= media_frame;
        end
        unique case (give)
            REST: begin
                gw <= 9'd0;
                b <= 3'd0;
                if (take || (asked && lost)) begin
                    pend <= media_req;
                    from_store <= take;
                    zeros <= lost || bad[head_slot];
                    if (lost || bad[head_slot]) errors <= errors + 16'd1;
                    give <= FETCH;
                end
            end
            FETCH: give <= READ;
            READ: begin
                word <= zeros ? 64'd0 : store_q;
                give <= BYTES;
            end
            BYTES: begin
                media_valid <= 1'b1;
                media_data <= word[8 * b +: 8];
                b <= b + 3'd1;
                if (b == 3'd7) begin
                    gw <= gw + 9'd1;
                    give <= given ? REST : FETCH;
                end
            end
        endcase
        if (reset) begin
            give <= REST;
            pend <= 1'b0;
            errors <= 16'd0;
        end
    end

    always_comb begin
        go = 1'b0;
        go_write = 1'b0;
        go_address = 29'd0;
        go_data = 64'd0;
        unique case (st)
            STATUS:   begin go = 1'b1; go_address = STATUS_W; end
            ASK_LO:   begin go = 1'b1; go_write = 1'b1; go_address = REQ_W + 29'd1; go_data = cdb[63:0]; end
            ASK_HI:   begin go = 1'b1; go_write = 1'b1; go_address = REQ_W + 29'd2; go_data = {32'd0, cdb[95:64]}; end
            ASK:      begin go = 1'b1; go_write = 1'b1; go_address = REQ_W; go_data = {32'd0, seq}; end
            PRODUCED: begin go = 1'b1; go_address = PROD_W; end
            FINAL:    begin go = 1'b1; go_address = FINAL_W; end
            CAPACITY: begin go = 1'b1; go_address = RING_W; end
            WORD:     begin go = 1'b1; go_address = ring_word; end
            default: ;
        endcase
    end

    always_ff @(posedge clk) begin
        timer <= timer + 32'd1;
        poll <= poll + 32'd1;
        if (since != 32'hffffffff) since <= since + 32'd1;
        if (reset) begin
            st <= IDLE;
            seq <= 32'd0;
            gen <= 8'd0;
            known <= 1'b0;
            run_ok <= 1'b0;
            moved <= 1'b0;
            disc_present <= 1'b0;
            disc_frames <= 20'd0;
            disc_leadout <= 24'd0;
            timer <= 32'd0;
        end else if (hold) begin
            known <= 1'b0;
            run_ok <= 1'b0;
            moved <= 1'b0;
            disc_present <= 1'b0;
            timer <= 32'(STATUS_CLOCKS);
            st <= IDLE;
        end else begin
            unique case (st)
                IDLE: begin
                    moved <= 1'b0;
                    w <= 9'd0;
                    k <= tail - run_lba;
                    cap <= 1'b0;
                    if (timer >= 32'(STATUS_CLOCKS)) begin
                        timer <= 32'd0;
                        st <= STATUS;
                    end else if (known && placed && tail < disc_frames) begin
                        if (!in_run) begin
                            run_ok <= 1'b1;
                            run_lba <= tail;
                            run_n <= count;
                            k <= 20'd0;
                            st <= ASK_LO;
                        end else if (held != NW'(AHEAD))
                            st <= avail >= (32'(tail - run_lba) + 32'd1) * 32'd2352 ? WORD : PRODUCED;
                    end
                end
                STATUS:
                    if (done) begin
                        st <= IDLE;
                        if (rdata[31:0] != MAGIC || !rdata[32]) begin
                            known <= 1'b0;
                            run_ok <= 1'b0;
                            disc_present <= 1'b0;
                        end else if (!known || rdata[47:40] != gen) begin
                            known <= 1'b0;
                            run_ok <= 1'b0;
                            disc_present <= 1'b0;
                            gen <= rdata[47:40];
                            cap <= 1'b1;
                            moved <= 1'b0;
                            st <= ASK_LO;
                        end
                    end
                ASK_LO: if (done) st <= ASK_HI;
                ASK_HI: if (done) begin
                    seq <= seq + 32'd1;
                    st <= ASK;
                end
                ASK: if (done) begin
                    avail <= 32'd0;
                    since <= 32'd0;
                    st <= cap ? PRODUCED : IDLE;
                end
                PRODUCED:
                    if (done) begin
                        if (rdata[63:32] == seq) avail <= rdata[31:0];
                        if (moved) st <= IDLE;
                        else if (rdata[63:32] == seq && rdata[31:0] >= need) st <= cap ? CAPACITY : WORD;
                        else st <= FINAL;
                    end
                FINAL:
                    if (done) begin
                        if (moved) st <= IDLE;
                        else if (rdata[31:0] == seq && rdata[39:32] != 8'd0) begin
                            // Refused: the disc's length at the next look; a
                            // run as its one frame next to copy; that frame
                            // as zeros (`refused`).
                            if (cap) st <= IDLE;
                            else if (run_n != 20'd1) begin
                                run_lba <= tail;
                                run_n <= 20'd1;
                                k <= 20'd0;
                                st <= ASK_LO;
                            end else begin
                                run_ok <= 1'b0;
                                st <= IDLE;
                            end
                        end else if (since >= 32'(RETRY_CLOCKS)) begin
                            st <= ASK_LO;
                        end else begin
                            poll <= 32'd0;
                            st <= WAIT;
                        end
                    end
                WAIT:
                    if (poll >= 32'(POLL_CLOCKS)) st <= cap ? PRODUCED : IDLE;
                CAPACITY:
                    if (done) begin
                        // Big-endian last LBA; the length is one more.
                        lo <= 20'({rdata[7:0], rdata[15:8], rdata[23:16], rdata[31:24]}) + 20'd1;
                        minutes <= 7'd0;
                        disc_frames <= 20'({rdata[7:0], rdata[15:8], rdata[23:16], rdata[31:24]}) + 20'd1;
                        st <= LEADOUT;
                    end
                LEADOUT: begin
                    // minutes, seconds and frames of the lead-out, 150 frames on
                    if (lo + 20'd150 >= 20'd4500 * (20'(minutes) + 20'd1) && minutes != 7'd99) minutes <= minutes + 7'd1;
                    else begin
                        disc_leadout <= {bcd(minutes), bcd(7'(in_minute / 13'd75)), bcd(7'(in_minute % 13'd75))};
                        known <= 1'b1;
                        disc_present <= 1'b1;
                        timer <= 32'd0;
                        st <= IDLE;
                    end
                end
                WORD:
                    if (done) begin
                        w <= w + 9'd1;
                        if (moved || w == 9'(FRAME_WORDS - 1)) st <= IDLE;
                    end
                default: st <= IDLE;
            endcase
            if (move) moved <= 1'b1;
        end
    end
endmodule
