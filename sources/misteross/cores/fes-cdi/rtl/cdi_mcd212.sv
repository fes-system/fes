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
// The DRAM port is shared with the controllers. A cycle is `ram_req` held
// with its address until `ram_ack`; the next may start on the clock after
// with no gap. A controller's fetch waits for the processor's cycle to end
// and the processor's cycle waits for a fetch, one word at a time. A
// pixel read goes ahead of a controller's fetch, and the controllers take
// turns.
//
// The data sheet leaves these open; the choices are marked CHOICE below.
//   - Nothing is selected at h500000-h7FFFFF, which table 3-1 leaves out.
//   - The watchdog watches every cycle, selected by CS or not, and ends one
//     at the second line start after it began: the first full line that
//     passed without an acknowledge.
//   - Table 3-2 gives the ROM delay as "11 >= 12" and so on; the acknowledge
//     here comes in the 12th, 4th, 6th, 8th or 10th clock of the request.
//   - The DRAM is acknowledged when the memory outside answers; the 16-clock
//     system slots of figure 4-1 are not modelled.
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
    output logic [20:0] ram_addr,          // within the bank
    output logic        ram_we, ram_word,  // the processor's, or a word read for a controller
    input  logic        ram_ack,
    input  logic [15:0] ram_rdata,
    output logic        rom_cs,            // CSROM: also up for a write
    output logic [19:0] rom_addr,
    input  logic [15:0] rom_rdata,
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

    // ---- The controllers' fetches, through the same table.
    logic        video_owns, video_second, video_pixel;
    logic        fetch1_req, fetch2_req, pixel_req;
    logic [21:1] fetch1_addr, fetch2_addr, pixel_addr;
    wire [21:1]  fetch_addr = video_pixel ? pixel_addr : video_second ? fetch2_addr : fetch1_addr;
    wire         fetch_wanted = video_pixel ? pixel_req : video_second ? fetch2_req : fetch1_req;
    wire         fetch_bank = td ? fetch_addr[20] : fetch_addr[18];
    wire         fetch_there = (td || fetch_addr[20:19] == 2'b00) && (fetch_bank ? bank2 : bank1);
    wire         fetch_ack = video_owns && (ram_ack || !fetch_there);
    wire [15:0]  fetch_data = fetch_there ? ram_rdata : 16'h0000;
    wire         it1_set = instr1_valid && instr1[31:28] == 4'd6;
    wire         it2_set = instr2_valid && instr2[31:28] == 4'd6;

    assign ram_bank = video_owns ? fetch_bank : bank;
    assign ram_addr = video_owns ? (td ? {fetch_addr[21], fetch_addr[19:1], 1'b0} : {2'b00, fetch_addr[21], fetch_addr[17:1], 1'b0}) :
                      td ? {addr[21], addr[19:0]} : {2'b00, addr[21], addr[17:0]};
    assign ram_req = video_owns ? fetch_there : cpu_ram;
    assign ram_word = video_owns || word;
    assign ram_we = !video_owns && we;
    assign rom_cs = req && in_rom;
    assign rom_addr = addr[19:0];
    assign io_cs = req && in_io;

    // ---- Data acknowledge for the ROM, table 3-2.
    wire [3:0] rom_clocks = !dd ? 4'd12 : {1'b0, dd1, dd2, 1'b0} + 4'd4;
    logic [3:0] rom_count;
    wire rom_ack = rom_cs && rom_count == rom_clocks - 4'd1;

    // ---- The watchdog: one whole line without an acknowledge.
    logic [1:0] lines_waited;
    wire timed_out = req && watchdog && lines_waited == 2'd2;

    wire strobe = req && in_reg;
    wire answered = strobe || (cpu_ram && !video_owns && ram_ack) || rom_ack || (io_cs && io_ack);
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

    assign rdata = strobe ? reg_rdata : cpu_ram ? ram_rdata : rom_cs ? rom_rdata : io_rdata;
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
    logic [3:0] sixteenth;
    logic [6:0] cycle;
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
        .fetch_req(fetch1_req), .fetch_addr(fetch1_addr), .fetch_ack(fetch_ack && !video_pixel && !video_second), .fetch_data,
        .valid(instr1_valid), .instr(instr1), .in_dca(instr1_dca)
    );
    cdi_mcd212_control control2 (
        .clk, .reset, .field, .ica(de && dcr2[9]), .ica_at(even ? 21'h100202 : 21'h100200), .retrace_end,
        .line(line_ended && de && dcr2[9] && dcr2[8]), .wide(cf), .dcp({ddr2[5:0], dcp2[15:2], 2'b00}),
        .fetch_req(fetch2_req), .fetch_addr(fetch2_addr), .fetch_ack(fetch_ack && !video_pixel && video_second), .fetch_data,
        .valid(instr2_valid), .instr(instr2), .in_dca(instr2_dca)
    );

    cdi_mcd212_picture picture (
        .clk, .reset, .line_start, .line, .cycle, .sixteenth, .first_active, .active_lines,
        .cf, .st(standard), .fd, .de, .even,
        .vsr1({dcr1[5:0], vsr1}), .vsr2({dcr2[5:0], vsr2}),
        .cm1(dcr1[11]), .cm2(dcr2[11]), .file1(ddr1[9:8]), .file2(ddr2[9:8]),
        .instr1_valid, .instr2_valid, .instr1, .instr2, .instr1_dca, .instr2_dca,
        .busy(fetch1_req || fetch2_req),
        .fetch_req(pixel_req), .fetch_addr(pixel_addr), .fetch_ack(fetch_ack && video_pixel), .fetch_data,
        .red, .green, .blue, .hsync, .vsync, .hblank, .vblank, .pixel_ce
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

        // The DRAM port: a fetch takes it when the processor's cycle ends or
        // none is running, and gives it back after its one word.
        if (video_owns) begin
            if (fetch_ack || !fetch_wanted) video_owns <= 1'b0;
        end else if ((pixel_req || fetch1_req || fetch2_req) && (!cpu_ram || ram_ack)) begin
            video_owns <= 1'b1;
            video_pixel <= pixel_req;
            if (!pixel_req) video_second <= fetch1_req && fetch2_req ? !video_second : !fetch1_req;   // in turn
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

        rom_count <= rom_cs && !rom_ack ? rom_count + 4'd1 : 4'd0;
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
            video_owns <= 1'b0;
            video_second <= 1'b0;
            video_pixel <= 1'b0;
        end
    end
endmodule
