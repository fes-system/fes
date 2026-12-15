// SPDX-License-Identifier: GPL-3.0-or-later
// The system half of the Motorola MCD212 video decoder and system controller
// (VDSC): reset memory swap, address decode, DRAM banks, data acknowledge,
// the bus-error watchdog, the control and status registers, the interrupt
// and the line and field counters behind the DA and PA status bits. MCD212
// data sheet sections 3, 4.1, 5.3 and 9.1. See ../README.md.
//
// Not here: everything that makes a picture. The display registers are held
// but nothing reads them, and nothing sets IT1 or IT2 except the it1_set and
// it2_set inputs, which are for the ICA/DCA controllers when they exist.
//
// The bus is fes_68070's: a request held until ack, a byte in the low byte
// of the data. `clk` is the part's CLK, so a line is 16 * 112 or 16 * 120
// clocks. The DRAM, the ROM and the system I/O devices are outside; this
// module selects them and passes their data back.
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
    input  logic        ram_ack,
    input  logic [15:0] ram_rdata,
    output logic        rom_cs,            // CSROM: also up for a write
    output logic [19:0] rom_addr,
    input  logic [15:0] rom_rdata,
    output logic        io_cs,             // CSIO: the device acknowledges
    input  logic        io_ack,
    input  logic [15:0] io_rdata,

    input  logic        it1_set, it2_set,  // an interrupt instruction was fetched
    output logic        irq,               // the INT pin, active high here

    output logic        da,                // lines of the active display
    output logic        pa,                // the odd field of an interlaced frame
    output logic        line_start,        // one clk
    output logic [9:0]  line,              // counted from the start of VSYNC
    output logic [15:0] dcr1, dcr2, ddr1, ddr2, vsr1, vsr2, dcp1, dcp2,
    output logic        standard           // CSR1W's ST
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
    assign ram_bank = bank;
    assign ram_addr = td ? {addr[21], addr[19:0]} : {2'b00, addr[21], addr[17:0]};
    assign ram_req = req && in_dram && mapped && (bank ? bank2 : bank1);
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
    wire answered = strobe || ram_ack || rom_ack || (io_cs && io_ack);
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

    assign rdata = strobe ? reg_rdata : ram_req ? ram_rdata : rom_cs ? rom_rdata : io_rdata;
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
        end
    end
endmodule
