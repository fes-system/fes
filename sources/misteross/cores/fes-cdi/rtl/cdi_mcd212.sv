// SPDX-License-Identifier: GPL-3.0-or-later
// The system half of the Motorola MCD212 video decoder and system controller
// (VDSC): reset memory swap, address decode, DRAM banks, data acknowledge,
// the bus-error watchdog, the control and status registers, the interrupt,
// the line and field counters behind the DA and PA status bits, and the two
// ICA/DCA controllers with the registers their instructions load. MCD212
// data sheet sections 3, 4.1, 5.3, 5.4 and 9.1. See ../README.md.
//
// The picture is cdi_mcd212_picture, in here: it takes the instructions for
// the decoder, h80-hFF in their top byte, and reads the video memory.
//
// The bus is fes_68070's: a request held until ack, a byte in the low byte
// of the data. `clk` is the part's CLK, so a line is 16 * 112 or 16 * 120
// clocks. The DRAM, the ROM and the system I/O devices are outside; this
// module selects them and passes their data back.
//
// The DRAM is shared in slots, section 4.2 and figures 4-1 to 4-3. While
// a controller fetches or a line's pixels are read, time runs in display
// periods of 32 clocks: channel 1's slot of 11 clocks and a system slot of
// 5, then channel 2's and another system slot. A channel slot reads up to
// four words for that channel's controller or plane, stopping at the end
// of a DRAM row (table 4-2); a system slot is one access by the processor
// or DMA. Otherwise the DRAM runs free, and a system access starts when it
// is asked for and takes 5 clocks.
//
// The port: `ram_req` is held with the first word's address and
// `ram_count` until `ram_ack` takes the request; a read's words come back
// in order on `ram_rvalid`. A channel slot asks on its first clock and
// takes its words on its 11th, so they must be back on its 10th. `ram_late`
// is set, until reset, if they ever were not; the slot then waits for
// them. A system slot answers the processor on its 5th clock. A write asks
// on the slot's first clock and must be taken by then. A read asks as soon
// as the processor does and the port is free, which may be well before its
// slot, so a memory slower than a DRAM can still have the word back by the
// 5th clock. If it has not, the slot still ends there, so the channel slots
// keep their times, and the processor waits for the word: `ram_wait` is up
// for each clock it waits. When the memory answers within these times has no
// effect on anything here.
//
// `ram_refresh` is up while a refresh started now would make no word late:
// in display time on the 2nd to 11th clocks of a cycle once the channel's
// words are back, and otherwise while the processor asks for nothing. A
// refresh (with the precharge before it) of about four clocks then ends
// before the next channel slot asks, and before the system slot's 5th
// clock, where a write in it is answered.
//
// The data sheet leaves these open; the choices are marked CHOICE below.
//   - Nothing is selected at h500000-h7FFFFF, which table 3-1 leaves out.
//   - The watchdog watches every cycle, selected by CS or not, and ends one
//     at the second line start after it began: the first full line that
//     passed without an acknowledge.
//   - Table 3-2 gives the ROM delay as "11 >= 12" and so on; the acknowledge
//     here comes in the 12th, 4th, 6th, 8th or 10th clock of the request.
//   - Channel 1's slot comes first in a period, and a period starts on an
//     even cycle of the line. The refresh slots of figure 4-2 are left to
//     the memory, which refreshes when `ram_refresh` lets it; a line's
//     channel slots run on through them.
//   - A processor read goes to the memory before its slot, and one that is
//     late is answered when its word comes, outside any slot. A DRAM is
//     never late, so neither happens on the real part.
//   - A slot whose channel has nothing to read is not given to anything
//     else. A system access waits for the next system slot, or, when the
//     DRAM is running free, starts at once; one that is running when a
//     period would start delays that period's channel slot to the next.
//   - A run-length line is read in its channel's slots like a bitmap. The
//     data sheet counts run-length files as free-running time.
//   - A controller's slot reads four words from where it is fetching; it
//     takes them while it asks for those addresses in order, and the rest
//     are dropped when it asks for another or the channel's next slot
//     starts.
//   - Only word accesses are counted for the memory swap.
//   - Write-only registers and unused status bits read zero.
//   - The counters run from reset whether or not DE is set; the start-up
//     sequence of section 3.2 waits on DA before it sets DE.
//   - An interlaced frame is a field of J lines and one of J + 1; the half
//     lines of table 5-7 are not modelled.
//   - PA is one without interlace. The data sheet gives it for interlace
//     alone; table 5-8 gives non-interlace the odd field's ICA pointer, and
//     the CDI 490's video driver waits for PA with interlace off.
//   - DA is up for the K active lines of tables 5-6 and 5-7 and no others.
//   - A field starts at line 0 and the ICA with it, and the ICA is ended a
//     line before DA rises. A line's DCA runs after its display, as figure
//     4-2 draws it, and what it loads is for the following line, as section
//     5.10 says of the VSR: here it runs as the following line starts,
//     before that line's pixels are read. The last active line has one too.
//   - A fetch from an address table 4-1 does not map, or in a bank not
//     fitted, reads zeros: a stop.
//   - A register written by the processor in the clock an instruction loads
//     it keeps the processor's value.
//   - Bit 27 of "reload display parameters" is not looked at; the CDI 490's
//     ROM sets other bits beside it that table 5-11 does not name.
//   - RSTOUT and HALT, which the part holds for eight frames after RSTIN,
//     are not here: `reset` is the system reset.
module cdi_mcd212 (
    input  logic        clk,
    input  logic        reset,
    input  logic        bank1, bank2,      // the CAS1 and CAS2 straps: the bank is fitted

    input  logic        req,
    input  logic        cs,
    input  logic        we,
    input  logic        word,
    input  logic [22:0] addr,
    input  logic [15:0] wdata,
    input  logic        other_ack,         // the cycle was answered by a device this part does not select
    output logic        ack,
    output logic        err,
    output logic [15:0] rdata,

    output logic        ram_req,
    output logic        ram_bank,          // 0 is bank 1
    output logic [20:0] ram_addr,          // within the bank, the first word's
    output logic [2:0]  ram_count,         // words, 1 to 4: more than one only for a read in a channel slot
    output logic        ram_we, ram_word,  // the processor's, or words read for a channel
    input  logic        ram_ack,           // the request is taken; a write is done
    input  logic        ram_rvalid,        // a read's next word
    input  logic [15:0] ram_rdata,
    output logic        ram_soon,          // a channel slot may start within four clocks: hold other reads
    output logic        ram_near,          // a channel slot may start within eight clocks
    output logic        ram_channel,       // or one is asking for its words
    output logic        ram_late,          // the memory once missed a channel slot's time
    output logic        ram_wait,          // the processor waits for a late word this clock
    output logic        ram_refresh,       // the memory may start a refresh now
    output logic        rom_cs,            // CSROM: also up for a write
    output logic [19:0] rom_addr,
    input  logic [15:0] rom_rdata,
    input  logic        rom_ready,         // rom_rdata is the word read: up at once for a ROM chip
    output logic        rom_wait,          // a ROM read is held past its count for rom_ready
    output logic        io_cs,             // CSIO: the device acknowledges
    input  logic        io_ack,
    input  logic [15:0] io_rdata,

    output logic        irq,               // the INT pin, active high here

    output logic        da,                // lines of the active display
    output logic        pa,                // the odd field of an interlaced frame
    output logic        line_start,        // one clk
    output logic [9:0]  line,              // counted from the start of VSYNC
    output logic [15:0] dcr1, dcr2, ddr1, ddr2, vsr1, vsr2, dcp1, dcp2,
    output logic        standard,          // CSR1W's ST

    // Every instruction the controllers carry out; the decoder's are h80-hFF.
    output logic        instr1_valid, instr2_valid,
    output logic [31:0] instr1, instr2,
    output logic        instr1_dca, instr2_dca,

    // The picture, a line later than the raster above.
    output logic [7:0]  red, green, blue,
    output logic        hsync, vsync, hblank, vblank,
    output logic        ext_video,         // VSD, section 8.2
    output logic        pixel_ce
);
    logic       di1, di2, dd1, dd2, td, dd, watchdog;
    logic       it1, it2, be_flag;
    logic       odd;
    assign pa = !sm || odd;
    logic [2:0] swap;                      // word accesses still to be sent to the ROM

    // ---- Decode, table 3-1.
    wire swapping = swap != 3'd0;
    wire in_dram = cs && !swapping && !addr[22];
    wire in_high = cs && !swapping && addr[22:20] == 3'b100;           // h400000-h4FFFFF
    wire in_top = in_high && addr[19:10] == 10'h3ff;                   // h4FFC00-h4FFFFF
    wire in_reg = in_top && addr[9:5] == 5'b11111;                     // h4FFFE0-h4FFFFF
    wire in_io = in_top && !in_reg;
    wire in_rom = (cs && swapping) || (in_high && !in_top);

    // Table 4-1.
    wire bank = td ? addr[20] : addr[18];
    wire mapped = td || addr[20:19] == 2'b00;
    wire cpu_ram = req && in_dram && mapped && (bank ? bank2 : bank1);

    // ---- The DRAM's slots.
    logic [3:0]  sixteenth;                // the clock in a cycle of the line
    logic [6:0]  cycle;
    logic        fetch1_req, fetch2_req, fetch1_ack, fetch2_ack;
    logic [21:1] fetch1_addr, fetch2_addr;
    logic [15:0] fetch1_data, fetch2_data;
    logic [1:0]  fill_want, fill_grant;
    logic [21:1] fill_addr [2];
    logic [2:0]  fill_room [2];
    logic        fill_push, fill_plane, reading;
    logic [15:0] fill_data;
    wire         it1_set = instr1_valid && instr1[31:28] == 4'd6;
    wire         it2_set = instr2_valid && instr2[31:28] == 4'd6;

    // Display periods run while either channel has video work.
    wire grid = fetch1_req || fetch2_req || reading;
    typedef enum logic [1:0] {FREE, CHANNEL, SYSTEM} slot_t;
    slot_t       slot;
    logic [3:0]  slot_clock;               // clocks into the slot
    logic        slot_ch;                  // CHANNEL: 0 for channel 1
    logic        slot_pixels;              // CHANNEL: for the plane, not the controller
    logic        asking;                   // ram_req is up
    logic [2:0]  want, got;                // words asked for and back
    logic [15:0] words [4];
    logic [21:1] base;                     // CHANNEL: the first word's address
    // The processor's read, asked for before its slot: up to and after the
    // ask, while its word is coming, and once its word is in.
    logic        cpu_asking, cpu_coming, cpu_in;
    logic        cpu_slot_passed;              // its slot reached its 5th clock
    logic [15:0] cpu_word;
    // The slot to come: whose words, from where, and how many.
    wire         slot_ch_next = !cycle[0];        // for the cycle to come: channel 1 on even cycles
    wire         c_ctl = slot_ch_next ? fetch2_req : fetch1_req;
    wire [21:1]  c_addr = c_ctl ? (slot_ch_next ? fetch2_addr : fetch1_addr) : fill_addr[slot_ch_next];
    wire         c_any = c_ctl || fill_want[slot_ch_next];
    wire         c_bank = td ? c_addr[20] : c_addr[18];
    wire         c_there = (td || c_addr[20:19] == 2'b00) && (c_bank ? bank2 : bank1);
    // Table 4-2: the column is A1-A9, with A10 in the row (Ax), or A1-A10
    // with TD set.
    wire [10:0]  row_left = td ? 11'd1024 - {1'b0, c_addr[10:1]} : 11'd512 - {2'b00, c_addr[9:1]};
    wire [2:0]   room = c_ctl ? 3'd4 : fill_room[slot_ch_next];
    wire [2:0]   c_count = !c_any ? 3'd0 : row_left < 11'(room) ? row_left[2:0] : room;
    // A slot is decided on the clock before its first: a channel slot runs
    // on clocks 0-10 of a cycle and a system slot in grid time on 11-15.
    wire         slot_done = !asking && got == want;
    wire         cpu_read = cpu_ram && !we;
    wire         slot_answers = slot == SYSTEM && slot_clock >= 4'd4;
    wire         cpu_answered = cpu_ram && (we ? slot_answers && slot_done :
                                            (slot_answers || cpu_slot_passed) && cpu_in);
    wire         channel_ends = slot == CHANNEL && slot_clock >= 4'd10 && slot_done;
    wire         system_ends = slot == SYSTEM && slot_clock >= 4'd4 && slot_done;
    wire         channel_starts = (slot == FREE || channel_ends || system_ends) && sixteenth == 4'd15 && grid;
    wire         system_starts = (slot == FREE || channel_ends) && !channel_starts && cpu_ram &&
                                 !cpu_slot_passed && (!grid || sixteenth == 4'd10);
    // The read asks when the port is free: nothing asking, and no channel
    // words still to come, so its word comes back before any later slot's.
    // CHOICE: not while `ram_soon`, before a channel slot may start: a
    // memory that is slow to change rows (SDRAM) would then still be busy
    // with the read when the channel asks. A read seen then is answered in
    // the next system slot all the same, as the one under way was decided
    // on clock 10.
    assign ram_soon = grid && sixteenth >= 4'd12;
    // For the FMV board's requests (cdi_memory): one that changes rows must be
    // done before a channel slot, so only those that do not go once it is near.
    assign ram_near = grid && sixteenth >= 4'd8;
    assign ram_channel = slot == CHANNEL && asking;
    wire         cpu_asks = cpu_read && !cpu_asking && !cpu_coming && !cpu_in && !asking &&
                            !(slot == CHANNEL && got != want) && !ram_soon;
    assign ram_wait = cpu_read && (slot_answers || cpu_slot_passed) && !cpu_in;   // the answer is held back
    assign ram_refresh = grid ? sixteenth >= 4'd1 && sixteenth <= 4'd10 && !asking && !cpu_asking &&
                                !(slot == CHANNEL && got != want) :
                                !cpu_ram && !asking && !cpu_asking;

    // The processor's read was asked for first, so it goes first.
    wire         port_cpu = cpu_asking || (asking && slot == SYSTEM);
    assign ram_bank = port_cpu ? bank : td ? base[20] : base[18];
    assign ram_addr = port_cpu ? (td ? {addr[21], addr[19:0]} : {2'b00, addr[21], addr[17:0]}) :
                      td ? {base[21], base[19:1], 1'b0} : {2'b00, base[21], base[17:1], 1'b0};
    assign ram_req = asking || cpu_asking;
    assign ram_count = port_cpu ? 3'd1 : want;
    assign ram_word = !port_cpu || word;
    assign ram_we = !cpu_asking && asking && slot == SYSTEM && we;
    assign rom_cs = req && in_rom;
    assign rom_addr = addr[19:0];
    assign io_cs = req && in_io;

    // A controller's words, taken while it asks for them in order.
    logic [15:0] held [2][4];
    logic [21:1] held_at [2];
    logic [2:0]  held_n [2], held_k [2];
    wire hit1 = fetch1_req && held_k[0] < held_n[0] && fetch1_addr == held_at[0] + 21'(held_k[0]);
    wire hit2 = fetch2_req && held_k[1] < held_n[1] && fetch2_addr == held_at[1] + 21'(held_k[1]);
    assign fetch1_ack = hit1;
    assign fetch2_ack = hit2;
    assign fetch1_data = held[0][held_k[0][1:0]];
    assign fetch2_data = held[1][held_k[1][1:0]];

    // A plane's words, put into its queue one a clock after its slot.
    logic [15:0] pushing [4];
    logic [2:0]  push_n, push_k;
    logic        push_plane;
    assign fill_push = push_k < push_n;
    assign fill_plane = push_plane;
    assign fill_data = pushing[push_k[1:0]];

    // ---- Data acknowledge for the ROM, table 3-2. CHOICE: a read is held
    // past its count until `rom_ready`, for a ROM in memory slower than
    // the chips (SDRAM); the processor then waits.
    wire [3:0] rom_clocks = !dd ? 4'd12 : {1'b0, dd1, dd2, 1'b0} + 4'd4;
    logic [3:0] rom_count;
    wire rom_due = rom_cs && rom_count >= rom_clocks - 4'd1;
    wire rom_ack = rom_due && (we || rom_ready);
    assign rom_wait = rom_due && !we && !rom_ready;

    // ---- The watchdog: one whole line without an acknowledge.
    logic [1:0] lines_waited;
    wire timed_out = req && watchdog && lines_waited == 2'd2;

    wire strobe = req && in_reg;
    wire answered = strobe || (cpu_ram && cpu_answered) || rom_ack || (io_cs && io_ack);
    assign ack = answered || timed_out;
    assign err = timed_out && !answered;
    wire done = ack || other_ack;

    // ---- Registers, table 9-2. Channel 1 is at h4FFFF0, channel 2 at h4FFFE0.
    wire lane_hi = word || !addr[0];
    wire lane_lo = word || addr[0];
    wire [15:0] lane_wdata = word ? wdata : {2{wdata[7:0]}};
    wire first = addr[4];
    wire [7:0] status = first ? {da, 1'b0, pa, 5'b00000} : {5'b00000, it1, it2, be_flag};
    wire [15:0] reg_rdata = addr[3:1] == 3'd0 && lane_lo ? {8'h00, status} : 16'h0000;
    wire read_status2 = strobe && !we && !first && addr[3:1] == 3'd0 && lane_lo;

    assign rdata = strobe ? reg_rdata : cpu_ram ? cpu_word : rom_cs ? rom_rdata : io_rdata;
    assign irq = (!di1 && it1) || (!di2 && it2);

    task automatic store(inout logic [15:0] value);
        if (lane_hi) value[15:8] = lane_wdata[15:8];
        if (lane_lo) value[7:0] = lane_wdata[7:0];
    endtask

    // ---- Lines and fields, tables 5-5 to 5-7.
    wire fd = dcr1[13], cf = dcr1[14], sm = dcr1[12];
    wire [6:0] cycles = cf ? 7'd120 : 7'd112;
    wire [9:0] lines = (fd ? 10'd262 : 10'd312) + {9'd0, sm && !pa};
    wire [9:0] first_active = fd ? 10'd18 : standard ? 10'd46 : 10'd26;
    wire [9:0] active_lines = fd || standard ? 10'd240 : 10'd280;
    assign da = line >= first_active && line < first_active + active_lines;

    // ---- ICA and DCA, section 5.4.
    wire de = dcr1[15];
    wire field = line_start && line == 10'd0;
    wire retrace_end = line_start && line == first_active - 10'd1;
    wire line_ended = line_start && line > first_active && line <= first_active + active_lines;
    wire even = sm && !pa;
    cdi_mcd212_control control1 (
        .clk, .reset, .field, .ica(de && dcr1[9]), .ica_at(even ? 21'h000202 : 21'h000200), .retrace_end,
        .line(line_ended && de && dcr1[9] && dcr1[8]), .wide(cf), .dcp({ddr1[5:0], dcp1[15:2], 2'b00}),
        .fetch_req(fetch1_req), .fetch_addr(fetch1_addr), .fetch_ack(fetch1_ack), .fetch_data(fetch1_data),
        .valid(instr1_valid), .instr(instr1), .in_dca(instr1_dca)
    );
    cdi_mcd212_control control2 (
        .clk, .reset, .field, .ica(de && dcr2[9]), .ica_at(even ? 21'h100202 : 21'h100200), .retrace_end,
        .line(line_ended && de && dcr2[9] && dcr2[8]), .wide(cf), .dcp({ddr2[5:0], dcp2[15:2], 2'b00}),
        .fetch_req(fetch2_req), .fetch_addr(fetch2_addr), .fetch_ack(fetch2_ack), .fetch_data(fetch2_data),
        .valid(instr2_valid), .instr(instr2), .in_dca(instr2_dca)
    );

    cdi_mcd212_picture picture (
        .clk, .reset, .line_start, .line, .cycle, .sixteenth, .first_active, .active_lines,
        .cf, .st(standard), .fd, .de, .even,
        .vsr1({dcr1[5:0], vsr1}), .vsr2({dcr2[5:0], vsr2}),
        .cm1(dcr1[11]), .cm2(dcr2[11]), .file1(ddr1[9:8]), .file2(ddr2[9:8]),
        .instr1_valid, .instr2_valid, .instr1, .instr2, .instr1_dca, .instr2_dca,
        .busy(fetch1_req || fetch2_req),
        .fill_want, .fill_addr, .fill_room, .fill_grant, .fill_push, .fill_plane, .fill_data, .reading,
        .red, .green, .blue, .hsync, .vsync, .hblank, .vblank, .ext_video, .pixel_ce
    );

    // What an instruction loads, tables 5-11 and 5-12.
    task automatic carry_out(input logic [3:0] op, input logic [21:0] instr, input logic dca,
                             inout logic [15:0] dcr, inout logic [15:0] ddr, inout logic [15:0] vsr, inout logic [15:0] dcp);
        case (op)
            4'd2: if (!dca) begin ddr[5:0] = instr[21:16]; dcp = {instr[15:2], 2'b00}; end
            4'd3: begin ddr[5:0] = instr[21:16]; dcp = {instr[15:2], 2'b00}; end
            4'd4: if (dca) begin dcr[5:0] = instr[21:16]; vsr = instr[15:0]; end
            4'd5: begin dcr[5:0] = instr[21:16]; vsr = instr[15:0]; end
            // CM: bit 4 in table 5-12, bit 8 (BP 01) in the Green Book; see the README.
            4'd7: begin dcr[11] = instr[4] || instr[8]; ddr[11:8] = instr[3:0]; end
            default: ;
        endcase
    endtask

    always_ff @(posedge clk) begin
        line_start <= 1'b0;
        sixteenth <= sixteenth + 4'd1;
        if (sixteenth == 4'd15) begin
            if (cycle != cycles - 7'd1) cycle <= cycle + 7'd1;
            else begin
                cycle <= 7'd0;
                line_start <= 1'b1;
                if (line < lines - 10'd1) line <= line + 10'd1;
                else begin
                    line <= 10'd0;
                    odd <= !odd;
                end
            end
        end

        // The DRAM's slots.
        fill_grant <= 2'b00;
        if (ram_ack) begin
            if (cpu_asking) begin
                cpu_asking <= 1'b0;
                cpu_coming <= 1'b1;
            end else asking <= 1'b0;
        end
        if (ram_rvalid && cpu_coming) begin
            cpu_word <= ram_rdata;
            cpu_coming <= 1'b0;
            cpu_in <= 1'b1;
        end else if (ram_rvalid && got < want) begin
            words[got[1:0]] <= ram_rdata;
            got <= got + 3'd1;
        end
        if (fill_push) push_k <= push_k + 3'd1;
        if (hit1) held_k[0] <= held_k[0] + 3'd1;
        else if (fetch1_req && held_k[0] < held_n[0]) held_n[0] <= 3'd0;      // it went elsewhere
        if (hit2) held_k[1] <= held_k[1] + 3'd1;
        else if (fetch2_req && held_k[1] < held_n[1]) held_n[1] <= 3'd0;
        // The slot that ends.
        if (channel_ends) begin
            slot <= FREE;
            if (slot_pixels) begin
                pushing <= words;
                push_n <= want;
                push_k <= 3'd0;
                push_plane <= slot_ch;
            end else begin
                held[slot_ch] <= words;
                held_at[slot_ch] <= base;
                held_n[slot_ch] <= want;
                held_k[slot_ch] <= 3'd0;
            end
        end
        if (system_ends) slot <= FREE;
        if (system_ends && !cpu_answered) cpu_slot_passed <= 1'b1;
        if (cpu_answered) begin
            cpu_slot_passed <= 1'b0;
            cpu_in <= 1'b0;
        end
        if (cpu_asks) cpu_asking <= 1'b1;
        if (slot != FREE && slot_clock != 4'd15) slot_clock <= slot_clock + 4'd1;
        if (slot == CHANNEL && slot_clock >= 4'd10 && !slot_done) ram_late <= 1'b1;
        // The slot that starts.
        if (channel_starts) begin
            slot <= CHANNEL;
            slot_clock <= 4'd0;
            slot_ch <= slot_ch_next;
            slot_pixels <= !c_ctl;
            base <= c_addr;
            want <= c_count;
            got <= c_there ? 3'd0 : c_count;         // CHOICE: a word from no bank is zero
            if (!c_there) for (int k = 0; k < 4; k++) words[k] <= 16'h0000;
            asking <= c_there && c_count != 3'd0;
            held_n[slot_ch_next] <= 3'd0;            // the channel's words before are dropped
            if (!c_ctl && c_count != 3'd0) fill_grant[slot_ch_next] <= 1'b1;
        end else if (system_starts) begin
            slot <= SYSTEM;
            slot_clock <= 4'd0;
            want <= 3'd0;                            // a read's word is the processor's own
            got <= 3'd0;
            asking <= we;
        end

        if (instr1_valid) begin
            logic [15:0] a, b, c, d;
            {a, b, c, d} = {dcr1, ddr1, vsr1, dcp1};
            carry_out(instr1[31:28], instr1[21:0], instr1_dca, a, b, c, d);
            {dcr1, ddr1, vsr1, dcp1} <= {a, b, c, d};
        end
        if (instr2_valid) begin
            logic [15:0] a, b, c, d;
            {a, b, c, d} = {dcr2, ddr2, vsr2, dcp2};
            carry_out(instr2[31:28], instr2[21:0], instr2_dca, a, b, c, d);
            {dcr2, ddr2, vsr2, dcp2} <= {a, b, c, d};
        end

        rom_count <= !rom_cs || rom_ack ? 4'd0 : rom_due ? rom_count : rom_count + 4'd1;
        if (!req || done) lines_waited <= 2'd0;
        else if (line_start && lines_waited != 2'd2) lines_waited <= lines_waited + 2'd1;
        if (req && done && word && swapping) swap <= swap - 3'd1;

        if (it1_set) it1 <= 1'b1;
        if (it2_set) it2 <= 1'b1;
        if (err) be_flag <= 1'b1;
        if (read_status2) begin            // reading CSR2R clears what it showed
            it1 <= it1_set;
            it2 <= it2_set;
            be_flag <= 1'b0;
        end

        if (strobe && we) begin
            logic [15:0] value;
            case ({first, addr[3:1]})
                4'b1_000: begin
                    value = {di1, 5'd0, dd1, dd2, 2'd0, td, 1'b0, dd, 1'b0, standard, watchdog};
                    store(value);
                    {di1, dd1, dd2, td, dd, standard, watchdog} <= {value[15], value[9:8], value[5], value[3], value[1:0]};
                end
                4'b0_000: if (lane_hi) di2 <= lane_wdata[15];
                4'b1_001: begin value = dcr1; store(value); dcr1 <= value; end
                4'b0_001: begin value = dcr2; store(value); dcr2 <= value; end
                4'b1_010: begin value = vsr1; store(value); vsr1 <= value; end
                4'b0_010: begin value = vsr2; store(value); vsr2 <= value; end
                4'b1_100: begin value = ddr1; store(value); ddr1 <= value; end
                4'b0_100: begin value = ddr2; store(value); ddr2 <= value; end
                4'b1_101: begin value = dcp1; store(value); dcp1 <= value; end
                4'b0_101: begin value = dcp2; store(value); dcp2 <= value; end
                default: ;
            endcase
        end

        // Section 3.1 lists what RESET clears; the low halves of the display
        // registers, the video start registers and the pointers are not in it.
        if (reset) begin
            swap <= 3'd4;
            {di1, di2, dd1, dd2, td, dd, standard, watchdog} <= '0;
            {it1, it2, be_flag} <= '0;
            dcr1[15:8] <= 8'd0;
            dcr2[15:8] <= 8'd0;
            ddr1[11:8] <= 4'd0;
            ddr2[11:8] <= 4'd0;
            sixteenth <= 4'd0;
            cycle <= 7'd0;
            line <= 10'd0;
            odd <= 1'b0;
            line_start <= 1'b0;
            rom_count <= 4'd0;
            lines_waited <= 2'd0;
            slot <= FREE;
            asking <= 1'b0;
            ram_late <= 1'b0;
            cpu_asking <= 1'b0;
            cpu_coming <= 1'b0;
            cpu_in <= 1'b0;
            cpu_slot_passed <= 1'b0;
            push_n <= 3'd0;
            push_k <= 3'd0;
            held_n[0] <= 3'd0;
            held_n[1] <= 3'd0;
            held_k[0] <= 3'd0;
            held_k[1] <= 3'd0;
        end
    end
endmodule
