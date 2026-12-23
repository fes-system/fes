// SPDX-License-Identifier: GPL-3.0-or-later
// fes.mister-shell 1.4: the shell's one 128-bit HPS window master in
// machine_clk (`fes.fabric.de25-hps-window` 1.0), shared by the raw-frame
// capture (p0, write bursts) and the core's DDRAM (through fes_mister_ddram:
// read and write bursts).
//
// Addresses. Capture gives 128-bit word offsets into the window. The core's
// DDRAM_ADDR is a 64-bit word address in upstream's map, where the window is
// the 256 MiB at WINDOW_BASE (0x30000000): its byte address less WINDOW_BASE
// is its offset. The capture slots take window offsets [RESERVED_LO,
// RESERVED_HI), which every DE25 runtime reads, so DDRAM offsets in that
// range are moved to the same span at the window's top, and DDRAM offsets
// in that top span are refused: a core sees one contiguous span from
// 0x30000000 up to GRANT_BYTES less the slots' size. Both bounds are 4 KiB
// aligned, so no 4 KiB segment straddles them. Every command is rebased by
// adding the grant base, and must lie, with its whole burst, inside the
// span. A command that breaks that rule, or comes without a grant, is never
// issued: the first such command latches the sticky fault (port bit 0 for
// capture, bit 1 for DDRAM, and why), and its port waits.
//
// Bursts. A DDRAM command becomes 128-bit window beats: the halves the core
// did not ask for are masked on writes and dropped on reads. It is split so
// that no window burst crosses a BOUNDARY_BYTES (4 KiB) boundary.
//
// Arbitration. A write burst is never interleaved: the master is given to
// capture or DDRAM at a burst start, in turn when both wait. A command the
// window stalls keeps the master: its source is latched when it is first
// presented and kept until the window takes it, so another request or a
// hold arriving during the stall never replaces or withdraws it (the
// waitrequest rule of the shell's zero-allowance Avalon master). Outstanding
// write bursts (both sources) stay below MAX_WRITES and outstanding DDRAM
// read bursts below MAX_READS (the read tags).
//
// Order. The bridge may complete a read before a write issued ahead of it, so
// a DDRAM read waits for the response of every earlier DDRAM write burst that
// shares a beat with it, and goes past the others and past capture's, whose
// slots a DDRAM command never reaches. A DDRAM write waits for all read data.
//
// Hold. While hold is high nothing new starts; a command or beat already
// stalled on the master is still presented, unchanged, until it is taken. Capture keeps its guard's
// semantics (fes_hps_ddr_guard). A DDRAM write burst in progress is finished
// with byte enables cleared, read data still owed is discarded, and the DDRAM
// FIFOs are flushed. idle proves nothing is in flight on the master.
module fes_mister_window #(
    parameter [31:0] GRANT_BYTES = 32'h10000000,
    parameter [31:0] WINDOW_BASE = 32'h30000000,
    parameter [27:0] RESERVED_LO = 28'h0A00000,
    parameter [27:0] RESERVED_HI = 28'h1000000,
    parameter integer MAX_WRITES = 12,
    parameter integer MAX_READS = 16
) (
    input  wire         clk,          // machine_clk
    input  wire         reset_n,
    input  wire         hold,
    input  wire         grant_valid,
    input  wire [31:0]  grant_base,
    input  wire         fault_clear,
    output wire [2:0]   fault_port,
    output wire         fault_no_grant,
    output wire         fault_outside,

    // Capture.
    output wire         p0_reset,
    output wire         p0_drained,
    input  wire [27:0]  p0_address,
    input  wire [7:0]   p0_burstcount,
    output wire         p0_waitrequest,
    input  wire         p0_write,
    input  wire [127:0] p0_writedata,
    input  wire [15:0]  p0_byteenable,

    // DDRAM, from fes_mister_ddram.
    output wire         ddram_flush,
    input  wire         ddram_flushing,
    input  wire         cmd_valid,
    input  wire         cmd_write,
    input  wire [28:0]  cmd_addr,
    input  wire [7:0]   cmd_burst,
    output wire         cmd_pop,
    input  wire         wdata_valid,
    input  wire [127:0] wdata,
    input  wire [15:0]  wdata_be,
    output wire         wdata_pop,
    output reg          rdata_push = 1'b0,
    output reg  [1:0]   rdata_mask = 2'b00,
    output reg  [127:0] rdata = 128'd0,

    output wire [31:0]  win_address,
    output wire [7:0]   win_burstcount,
    output wire         win_read,
    output wire         win_write,
    output wire [127:0] win_writedata,
    output wire [15:0]  win_byteenable,
    input  wire         win_waitrequest,
    input  wire [127:0] win_readdata,
    input  wire         win_readdatavalid,
    input  wire         win_writeresponsevalid,
    output wire         idle
);
    localparam integer UNITS_PER_BOUNDARY = 256; // 16-byte units in 4 KiB

    // ------------------------------------------------------------ hold
    (* async_reg = "true" *) reg [1:0] hold_sync = 2'b11;
    (* preserve, dont_merge *) reg local_reset = 1'b1;
    always @(posedge clk or negedge reset_n)
        if (!reset_n) local_reset <= 1'b1;
        else local_reset <= 1'b0;
    always @(posedge clk) hold_sync <= local_reset ? 2'b11 : {hold_sync[0], hold};
    wire held = local_reset || hold_sync[1];
    assign p0_reset = held;

    // ------------------------------------------------------------ capture
    wire [27:0]  g0_address;
    wire [7:0]   g0_burstcount;
    wire         g0_write;
    wire [127:0] g0_writedata;
    wire [15:0]  g0_byteenable;
    wire         g0_waitrequest;
    wire         unused_g0_read, unused_g0_rvalid;
    wire [127:0] unused_g0_rdata;
    fes_hps_ddr_guard #(.DATA_W(128), .ADDR_W(28)) port0 (
        .clk(clk), .hold(held), .drained(p0_drained),
        .address(p0_address), .burstcount(p0_burstcount), .waitrequest(p0_waitrequest),
        .readdata(unused_g0_rdata), .readdatavalid(unused_g0_rvalid), .read(1'b0),
        .writedata(p0_writedata), .byteenable(p0_byteenable), .write(p0_write),
        .m_address(g0_address), .m_burstcount(g0_burstcount), .m_waitrequest(g0_waitrequest),
        .m_readdata(128'd0), .m_readdatavalid(1'b0), .m_read(unused_g0_read),
        .m_writedata(g0_writedata), .m_byteenable(g0_byteenable), .m_write(g0_write)
    );
    wire [32:0] c_offset = {1'b0, g0_address, 4'b0000};
    wire [33:0] c_end = {1'b0, c_offset} + {22'd0, g0_burstcount, 4'b0000};
    wire c_ok = !local_reset && grant_valid && !c_offset[32] && c_end <= {2'b0, GRANT_BYTES};

    // The first fault (see the faults section below).
    reg [2:0] port_fault = 3'b000;
    wire      faulted = port_fault != 3'b000;

    // ------------------------------------------------------------ DDRAM commands
    // The command at the head of the queue, checked before it is taken.
    wire [31:0] d_byte = {cmd_addr, 3'b000};
    wire [32:0] d_offset = {1'b0, d_byte} - {1'b0, WINDOW_BASE};
    wire [33:0] d_end = {1'b0, d_offset} + {23'd0, cmd_burst, 3'b000};
    wire d_inside = !d_offset[32] && d_end <= {2'b0, GRANT_BYTES} && cmd_burst != 8'd0;
    localparam [27:0] MOVED = RESERVED_HI - RESERVED_LO;
    localparam [31:0] DDRAM_SPAN = GRANT_BYTES - {4'd0, MOVED};
    wire d_clear = d_end <= {2'b0, DDRAM_SPAN};
    wire d_ok = grant_valid && d_inside && d_clear;
    // Window beats: the halves it spans, rounded up to whole beats.
    wire [8:0] d_halves = {8'd0, d_offset[3]} + {1'b0, cmd_burst};
    wire [7:0] d_beats = (d_halves + 9'd1) >> 1;

    // The command being issued.
    reg         active = 1'b0;      // a DDRAM command has segments left
    reg         act_write = 1'b0;
    reg [23:0]  act_unit = 24'd0;   // next 16-byte unit offset
    reg [7:0]   act_left = 8'd0;    // beats not yet in an issued segment
    reg         act_first = 1'b0;   // the next segment is the command's first
    reg         act_first_high = 1'b0;
    reg         act_last_low = 1'b0;
    wire [8:0]  to_boundary = UNITS_PER_BOUNDARY - {1'b0, act_unit[7:0]};
    wire [7:0]  seg_beats = ({1'b0, act_left} < to_boundary) ? act_left : to_boundary[7:0];
    wire        seg_last = seg_beats == act_left;

    // A hold ends a DDRAM command: abort stays set until a DDRAM write burst
    // already on the master has been finished with fillers.
    reg  abort = 1'b0;
    reg  discard = 1'b0;      // drop read data owed before a hold
    wire taking = cmd_valid && !active && !ddram_flushing && !held && !discard;
    wire ddram_bad = taking && !d_ok;
    assign cmd_pop = taking && d_ok && !faulted;

    // ------------------------------------------------------------ the master
    reg [7:0] burst_rem = 8'd0;     // write beats left in the burst on the master
    reg       burst_ddram = 1'b0;   // that burst is DDRAM's
    reg       last_ddram = 1'b0;    // the last burst start went to DDRAM
    reg [4:0] pending_writes = 5'd0;
    reg       stalled = 1'b0;        // a command or beat was presented and not taken
    reg       stalled_ddram = 1'b0;  // ... and it is DDRAM's
    reg       stalled_filler = 1'b0; // ... a DDRAM filler beat
    wire      burst_active = burst_rem != 8'd0;
    wire      write_room = pending_writes < MAX_WRITES[4:0];

    // Read tags, one per issued segment: beats, and its masked first and last.
    reg [7:0] tag_beats [0:MAX_READS - 1];
    reg       tag_first_high [0:MAX_READS - 1];
    reg       tag_last_low [0:MAX_READS - 1];
    reg [4:0] tag_head = 5'd0, tag_tail = 5'd0;
    wire [4:0] tag_count = tag_tail - tag_head;
    wire       tag_room = tag_count < MAX_READS[4:0];
    reg [7:0]  tag_seen = 8'd0;     // beats of the head segment already returned

    wire c_wants = g0_write && c_ok;
    // The write bursts still owed a response, in the order they come back in:
    // window offsets of DDRAM's; capture's only hold their place.
    reg [15:0] owed_ddram = 16'd0;
    reg [15:0] owed_page [0:15];
    reg [7:0]  owed_first [0:15];
    reg [7:0]  owed_last [0:15];
    reg [3:0]  owed_head = 4'd0, owed_tail = 4'd0;
    wire [27:0] d_win_offset;
    wire [7:0]  read_last = d_win_offset[11:4] + seg_beats - 8'd1;
    reg         read_blocked;
    integer     w;
    always @* begin
        read_blocked = 1'b0;
        for (w = 0; w < 16; w = w + 1)
            if (owed_ddram[w] && owed_page[w] == d_win_offset[27:12] &&
                owed_first[w] <= read_last && owed_last[w] >= d_win_offset[11:4]) read_blocked = 1'b1;
    end
    wire d_wants_write = active && act_write && !held && !abort && write_room && tag_count == 5'd0;
    wire d_wants_read = active && !act_write && !held && !abort && tag_room && !read_blocked;
    // At a burst start the master goes to one source; DDRAM reads take one
    // command cycle and never hold it.
    // A stalled start keeps its source until it is taken.
    wire start_free = !burst_active;
    wire choose_ddram = (d_wants_write || d_wants_read) && (!c_wants || !write_room || !last_ddram);
    wire pick_ddram = start_free && (stalled ? stalled_ddram : choose_ddram);
    wire pick_capture = start_free && (stalled ? !stalled_ddram : c_wants && write_room && !choose_ddram);
    wire stalled_on_ddram = stalled && stalled_ddram;
    // A stalled DDRAM beat is read from the write FIFO's head, so a hold
    // flushes the FIFOs only once that beat has been taken.
    assign ddram_flush = held && !stalled_on_ddram;

    // The DDRAM write beat: the queued data, or, under hold, a beat with its
    // byte enables cleared that finishes a burst already on the master. A
    // stalled beat stays what it was presented as: data or filler.
    wire        d_filler = stalled_on_ddram ? stalled_filler : (held || abort);
    wire        d_beat_ready = d_filler || wdata_valid;
    wire        on_ddram = burst_active ? burst_ddram : pick_ddram;
    wire        on_capture = burst_active ? !burst_ddram : pick_capture;

    // The slots' span of DDRAM offsets lives at the window's top.
    wire [27:0] d_core_offset = {act_unit, 4'b0000};
    wire        d_moved = d_core_offset >= RESERVED_LO && d_core_offset < RESERVED_HI;
    assign      d_win_offset = d_moved ? d_core_offset + (GRANT_BYTES[27:0] - RESERVED_HI) : d_core_offset;
    wire [27:0] offset = on_ddram ? d_win_offset : c_offset[27:0];
    // A burst keeps its first beat's address and count on every beat.
    reg  [27:0] burst_offset = 28'd0;
    reg  [7:0]  burst_count = 8'd0;
    wire [27:0] beat_offset = burst_active ? burst_offset : offset;
    wire [7:0]  beat_count = burst_active ? burst_count : (on_ddram ? seg_beats : g0_burstcount);

    assign win_address = {grant_base[31:12] + {4'd0, beat_offset[27:12]}, beat_offset[11:0]};
    assign win_burstcount = beat_count;
    wire   act_write_beat = (burst_active ? burst_ddram : (pick_ddram && act_write)) && d_beat_ready;
    assign win_read = !burst_active && pick_ddram && !act_write;
    assign win_write = on_capture ? g0_write && (burst_active || c_ok) :
                       on_ddram ? act_write_beat : 1'b0;
    assign win_writedata = on_capture ? g0_writedata : (d_filler ? 128'd0 : wdata);
    assign win_byteenable = on_capture ? g0_byteenable : ((d_filler || !wdata_valid) ? 16'd0 : wdata_be);
    assign g0_waitrequest = !(on_capture && !win_waitrequest && (burst_active || c_ok));
    assign wdata_pop = on_ddram && act_write_beat && !win_waitrequest && !d_filler && wdata_valid;

    wire beat_taken = win_write && !win_waitrequest;
    wire burst_done = beat_taken && (burst_active ? burst_rem == 8'd1 : beat_count == 8'd1);
    wire read_taken = win_read && !win_waitrequest;
    always @(posedge clk) begin
        if (burst_done) begin
            owed_page[owed_tail] <= beat_offset[27:12];
            owed_first[owed_tail] <= beat_offset[11:4];
            owed_last[owed_tail] <= beat_offset[11:4] + beat_count - 8'd1;
        end
    end
    wire seg_taken = read_taken || (beat_taken && !burst_active && on_ddram);

    always @(posedge clk or negedge reset_n) begin
        if (!reset_n) begin
            burst_rem <= 8'd0;
            burst_ddram <= 1'b0;
            last_ddram <= 1'b0;
            stalled <= 1'b0;
            stalled_ddram <= 1'b0;
            stalled_filler <= 1'b0;
            pending_writes <= 5'd0;
            owed_ddram <= 16'd0;
            owed_head <= 4'd0;
            owed_tail <= 4'd0;
            active <= 1'b0;
            abort <= 1'b0;
            // Every register this block writes is reset here, so the reset
            // never doubles as a clock enable (Design Assistant LNT-30010).
            burst_offset <= 28'd0;
            burst_count <= 8'd0;
            act_write <= 1'b0;
            act_unit <= 24'd0;
            act_left <= 8'd0;
            act_first <= 1'b0;
            act_first_high <= 1'b0;
            act_last_low <= 1'b0;
        end else begin
            if (beat_taken) begin
                if (!burst_active) begin
                    burst_rem <= beat_count - 8'd1;
                    burst_ddram <= on_ddram;
                    burst_offset <= offset;
                    burst_count <= beat_count;
                end else begin
                    burst_rem <= burst_rem - 8'd1;
                end
            end
            if (!burst_active && (beat_taken || read_taken)) last_ddram <= on_ddram;
            stalled <= (win_read || win_write) && win_waitrequest;
            if (win_read || win_write) begin
                stalled_ddram <= on_ddram;
                stalled_filler <= d_filler;
            end
            pending_writes <= pending_writes + {4'd0, burst_done} - {4'd0, win_writeresponsevalid};
            if (win_writeresponsevalid) begin
                owed_ddram[owed_head] <= 1'b0;
                owed_head <= owed_head + 4'd1;
            end
            if (burst_done) begin
                owed_ddram[owed_tail] <= on_ddram;
                owed_tail <= owed_tail + 4'd1;
            end

            // DDRAM command progress: take a checked command, then issue its
            // segments; a hold ends it after the segment on the master.
            if (cmd_pop) begin
                active <= 1'b1;
                act_write <= cmd_write;
                act_unit <= d_offset[27:4];
                act_left <= d_beats;
                act_first <= 1'b1;
                act_first_high <= d_offset[3];
                act_last_low <= d_halves[0];
            end else if (seg_taken) begin
                act_unit <= act_unit + {16'd0, seg_beats};
                act_left <= act_left - seg_beats;
                act_first <= 1'b0;
                if (seg_last) active <= 1'b0;
            end
            if (held && (active || (burst_active && burst_ddram))) abort <= 1'b1;
            if ((held || abort) && !(burst_active && burst_ddram) && !stalled_on_ddram) begin
                active <= 1'b0;
                if (!held) abort <= 1'b0;
            end
        end
    end

    // ------------------------------------------------------------ read return
    wire tag_push = read_taken;
    wire [4:0] tag_index = tag_head;
    wire head_first = tag_seen == 8'd0;
    wire head_last = tag_seen == tag_beats[tag_index[3:0]] - 8'd1;
    always @(posedge clk) begin
        if (tag_push) begin
            tag_beats[tag_tail[3:0]] <= seg_beats;
            tag_first_high[tag_tail[3:0]] <= act_first && act_first_high;
            tag_last_low[tag_tail[3:0]] <= seg_last && act_last_low;
        end
    end
    always @(posedge clk or negedge reset_n) begin
        if (!reset_n) begin
            tag_head <= 5'd0;
            tag_tail <= 5'd0;
            tag_seen <= 8'd0;
            discard <= 1'b0;
            rdata_push <= 1'b0;
            rdata <= 128'd0;     // as above: no reset-as-enable
            rdata_mask <= 2'b00;
        end else begin
            if (tag_push) tag_tail <= tag_tail + 5'd1;
            rdata_push <= 1'b0;
            if (win_readdatavalid) begin
                rdata <= win_readdata;
                rdata_mask <= {!(head_last && tag_last_low[tag_index[3:0]]),
                               !(head_first && tag_first_high[tag_index[3:0]])};
                rdata_push <= !(discard || held || ddram_flushing);
                if (head_last) begin
                    tag_head <= tag_head + 5'd1;
                    tag_seen <= 8'd0;
                end else begin
                    tag_seen <= tag_seen + 8'd1;
                end
            end
            // Data owed when a hold comes is dropped until it has all returned.
            if (held) discard <= 1'b1;
            else if (tag_count == 5'd0) discard <= 1'b0;
        end
    end

    // ------------------------------------------------------------ faults
    wire bad_capture = g0_write && !c_ok;
    reg       no_grant = 1'b0;
    reg       outside = 1'b0;
    always @(posedge clk or negedge reset_n) begin
        if (!reset_n) begin
            port_fault <= 3'b000;
            no_grant <= 1'b0;
            outside <= 1'b0;
        end else if (fault_clear) begin
            port_fault <= 3'b000;
            no_grant <= 1'b0;
            outside <= 1'b0;
        end else if (!faulted && (bad_capture || ddram_bad)) begin
            port_fault <= {1'b0, ddram_bad, bad_capture};
            no_grant <= !grant_valid;
            outside <= grant_valid;
        end
    end
    assign fault_port = port_fault;
    assign fault_no_grant = no_grant;
    assign fault_outside = outside;

    assign idle = p0_drained && !burst_active && pending_writes == 5'd0 && !active &&
                  tag_count == 5'd0 && !rdata_push;
    wire unused_window = ^{grant_base[11:0], unused_g0_read, unused_g0_rvalid, unused_g0_rdata};
endmodule
