// SPDX-License-Identifier: GPL-2.0-or-later
// Timing-checking model of one 16-bit SDR SDRAM chip, for simulation only.
//
// It samples commands on the rising edge, as the chip does, and checks every
// datasheet interval it is given in picoseconds: tRCD, tRP, tRAS (minimum and
// maximum), tRC, tRRD, tWR, tRFC, tMRD, the power-up wait, the
// initialization order, the average refresh rate with at most POSTPONE_MAX
// refreshes owed, and command legality per bank state. An auto-precharge
// must not start before tRAS: the model does not assume the part delays it.
// Each broken rule prints a line and increments `violations`.
//
// Read data follows the programmed CAS latency and burst length; a burst that
// starts off its alignment wraps within it (sequential order). Mode register
// bit 9 (burst read, single write) makes writes one beat whatever the read
// burst length. Beat i of a
// READ sampled at edge k is driven during the cycle after edge k+CL-1+i, so
// a controller with no PHY registers takes it on edge k+CL+i. Outside those
// cycles dq_out carries a poison word, so a capture on the wrong edge fails
// (with BUS_HOLD=1 it keeps the last beat, like a floating board bus).
// The chip also counts as driving for one cycle after the last beat (output
// release); `drive` and the controller's output enable must never overlap.
// DQM masks write bytes on the same edge and read bytes two edges later, as
// the datasheets specify; a masked read byte comes back as poison.
//
// `fault` injects defects for checking that a tester sees them:
// 1 data bit 7 reads as one, 2 the top row bit is ignored, 3 DQM is ignored on
// writes, 4 the top column bit is ignored, 5 writes to bank 3 are lost. Faults
// 6-9 are the RAM tester's other write-mask defects: 6 DQML and DQMH swapped,
// 7 the lower byte never written, 8 the upper byte never written, 9 neither.
// Timing and widths are integer parameters, so the arithmetic below mixes
// 32-bit integers with sized counters on purpose; every counter is sized
// for its largest value at elaboration.
/* verilator lint_off WIDTHEXPAND */
/* verilator lint_off WIDTHTRUNC */
module fes_sdram_chip #(
    parameter integer CHIP = 0,
    parameter integer ROW_W = 13,
    parameter integer COL_W = 10,
    parameter integer BANK_W = 2,
    parameter integer CLK_PS = 10000,
    parameter integer T_RCD_PS = 18000,
    parameter integer T_RP_PS = 18000,
    parameter integer T_RAS_PS = 42000,
    parameter integer T_RAS_MAX_PS = 100000000,
    parameter integer T_RC_PS = 60000,
    parameter integer T_RRD_PS = 12000,
    parameter integer T_WR_PS = 15000,
    parameter integer T_RFC_PS = 80000,
    parameter integer T_MRD_PS = 0,
    parameter integer T_MRD_CK = 2,
    parameter integer T_INIT_PS = 200000000,
    // 64 ms / 8192 refreshes.
    parameter integer T_REFI_PS = 7812500,
    parameter integer POSTPONE_MAX = 8,
    // 0: two refreshes before the mode register; 1: two after it.
    parameter integer INIT_ORDER = 0,
    parameter integer EXPECT_EMRS = 0,
    // 1: outside its beats dq_out keeps the last beat instead of a poison word,
    // as an undriven board bus keeps its level (for read-window sweeps).
    parameter integer BUS_HOLD = 0
) (
    input  wire        clk,
    input  wire        cke,
    input  wire        cs_n,
    input  wire        ras_n,
    input  wire        cas_n,
    input  wire        we_n,
    input  wire [BANK_W-1:0] ba,
    input  wire [ROW_W-1:0]  a,
    input  wire [1:0]  dqm,
    input  wire [15:0] dq_in,
    input  wire        dq_in_oe,
    input  wire [3:0]  fault,
    output reg  [15:0] dq_out = 16'hdead,
    output reg         drive = 1'b0,
    output reg  [31:0] violations = 0,
    output reg  [31:0] refreshes = 0,
    output reg  [31:0] activates = 0,
    output reg  [31:0] columns = 0
);
    localparam integer NBANK = 1 << BANK_W;
    localparam integer WORDS = 1 << (BANK_W + ROW_W + COL_W);
    localparam integer SLOTS = 16;

    reg [15:0] mem [0:WORDS-1];

    reg [63:0] cycle = 0;
    reg [1:0] dqm_prev = 2'b11;
    reg [15:0] beat_data;
    wire [63:0] now = cycle * CLK_PS;
    reg cke_q = 1'b0;

    reg bank_open [0:NBANK-1];
    reg [ROW_W-1:0] bank_row [0:NBANK-1];
    reg [63:0] act_ps [0:NBANK-1];
    reg [63:0] idle_ps [0:NBANK-1];
    reg [63:0] wr_end_ps [0:NBANK-1];
    reg [63:0] rd_end_cycle [0:NBANK-1];
    reg [63:0] last_act_any = 0;
    reg [63:0] ref_ps = 0;
    reg [63:0] mrs_ps = 0;
    reg any_act = 1'b0, any_ref = 1'b0, any_mrs = 1'b0;

    reg pre_all_done = 1'b0, mrs_done = 1'b0, emrs_done = 1'b0, first_act = 1'b0;
    reg [7:0] ref_before = 0, ref_after = 0;
    reg [2:0] cl = 3'd2;
    reg [3:0] bl = 4'd1;
    reg [3:0] wbl = 4'd1;  // write burst length: bl, or 1 in burst-read single-write mode
    reg [63:0] refresh_start = 0;
    reg [31:0] refreshes_since = 0;
    reg refresh_late = 1'b0;

    // Burst state.
    reg [63:0] burst_end = 0;
    reg wr_active = 1'b0;
    reg [3:0] wr_beat = 0;
    reg [BANK_W-1:0] wr_bank;
    reg [ROW_W-1:0] wr_row;
    reg [COL_W-1:0] wr_col;
    reg sched_valid [0:SLOTS-1];
    reg sched_release [0:SLOTS-1];
    reg [BANK_W+ROW_W+COL_W-1:0] sched_addr [0:SLOTS-1];

    reg [1:0] wmask;
    // The write mask the faulted chip applies.
    function [1:0] write_mask;
        input [1:0] mask;
        begin
            case (fault)
                4'd3: write_mask = 2'b00;
                4'd6: write_mask = {mask[0], mask[1]};
                4'd7: write_mask = mask | 2'b01;
                4'd8: write_mask = mask | 2'b10;
                4'd9: write_mask = 2'b11;
                default: write_mask = mask;
            endcase
        end
    endfunction

    integer i;
    initial begin
        for (i = 0; i < NBANK; i = i + 1) begin
            bank_open[i] = 1'b0;
            bank_row[i] = 0;
            act_ps[i] = 0;
            idle_ps[i] = 0;
            wr_end_ps[i] = 0;
            rd_end_cycle[i] = 0;
        end
        for (i = 0; i < SLOTS; i = i + 1) begin
            sched_valid[i] = 1'b0;
            sched_release[i] = 1'b0;
            sched_addr[i] = 0;
        end
    end

    function [63:0] mrd_ps;
        input dummy;
        mrd_ps = (T_MRD_CK * CLK_PS > T_MRD_PS) ? T_MRD_CK * CLK_PS : T_MRD_PS;
    endfunction

    function [BANK_W+ROW_W+COL_W-1:0] word;
        input [BANK_W-1:0] bnk;
        input [ROW_W-1:0] row;
        input [COL_W-1:0] col;
        reg [ROW_W-1:0] r;
        reg [COL_W-1:0] c;
        begin
            r = row;
            c = col;
            if (fault == 4'd2) r[ROW_W-1] = 1'b0;
            if (fault == 4'd4) c[COL_W-1] = 1'b0;
            word = {bnk, r, c};
        end
    endfunction

    task violation;
        input [8*24-1:0] what;
        begin
            $display("SDRAM VIOLATION chip %0d cycle %0d: %0s", CHIP, cycle, what);
            violations = violations + 1;
        end
    endtask

    wire selected = !cs_n && cke_q;
    wire [2:0] cmd = {ras_n, cas_n, we_n};
    localparam [2:0] CMD_NOP = 3'b111, CMD_ACT = 3'b011, CMD_READ = 3'b101,
                     CMD_WRITE = 3'b100, CMD_PRE = 3'b010, CMD_REF = 3'b001,
                     CMD_MRS = 3'b000, CMD_BST = 3'b110;

    integer bb, beat;
    reg [COL_W-1:0] col;
    reg [63:0] ap_start;
    reg [BANK_W+ROW_W+COL_W-1:0] waddr;
    reg [15:0] old, merged;
    reg [3:0] slot;

    always @(posedge clk) begin
        cycle <= cycle + 1;
        cke_q <= cke;

        // ---- read data output for the cycle after this edge ----
        slot = cycle[3:0];
        dqm_prev <= dqm;
        if (sched_valid[slot]) begin
            beat_data = mem[sched_addr[slot]] | (fault == 4'd1 ? 16'h0080 : 16'h0000);
            // DQM registered on the previous edge masks the word taken on the next.
            if (dqm_prev[0]) beat_data[7:0] = 8'had ^ cycle[7:0];
            if (dqm_prev[1]) beat_data[15:8] = 8'hde ^ cycle[15:8];
            dq_out <= beat_data;
            drive <= 1'b1;
        end else if (sched_release[slot]) begin
            if (!BUS_HOLD) dq_out <= 16'hdead ^ cycle[15:0];
            drive <= 1'b1;
        end else begin
            if (!BUS_HOLD) dq_out <= 16'hdead ^ cycle[15:0];
            drive <= 1'b0;
        end
        sched_valid[slot] = 1'b0;
        sched_release[slot] = 1'b0;

        // ---- bus contention in the cycle that just ended ----
        if (drive && dq_in_oe) violation("DQ contention");

        // ---- write burst beats after the first ----
        if (wr_active) begin
            if (!dq_in_oe) violation("write beat without data");
            waddr = word(wr_bank, wr_row, wr_col + wr_beat);
            old = mem[waddr];
            merged = old;
            wmask = write_mask(dqm);
            if (!wmask[0]) merged[7:0] = dq_in[7:0];
            if (!wmask[1]) merged[15:8] = dq_in[15:8];
            if (!(fault == 4'd5 && wr_bank == 3)) mem[waddr] = merged;
            if (wr_beat == wbl - 1) wr_active <= 1'b0;
            wr_beat <= wr_beat + 1'b1;
        end

        // ---- refresh rate ----
        if (mrs_done) begin
            if ((now - refresh_start) / T_REFI_PS > refreshes_since + POSTPONE_MAX) begin
                if (!refresh_late) violation("refresh rate");
                refresh_late <= 1'b1;
            end else begin
                refresh_late <= 1'b0;
            end
        end
        for (bb = 0; bb < NBANK; bb = bb + 1)
            if (bank_open[bb] && now - act_ps[bb] > T_RAS_MAX_PS) begin
                violation("tRAS max");
                act_ps[bb] = now;
            end

        if (!cs_n && !cke_q && cmd != CMD_NOP) violation("command with CKE low");

        if (selected && cmd != CMD_NOP) begin
            if (now < T_INIT_PS) violation("power-up wait");
            if (any_ref && now - ref_ps < T_RFC_PS) violation("tRFC");
            if (any_mrs && now - mrs_ps < mrd_ps(0)) violation("tMRD");
            if (cmd == CMD_BST) violation("burst stop");
            if (cycle < burst_end && (cmd == CMD_READ || cmd == CMD_WRITE))
                violation("burst truncated");
        end

        if (selected) case (cmd)
            CMD_ACT: begin
                if (!mrs_done || (EXPECT_EMRS && !emrs_done)) violation("ACT before mode set");
                if (!first_act) begin
                    first_act <= 1'b1;
                    if (ref_before + ref_after < 2) violation("init refreshes");
                    if (INIT_ORDER == 1 && ref_after < 2) violation("init refresh order");
                end
                if (bank_open[ba]) violation("ACT to open bank");
                if (now < idle_ps[ba]) violation("tRP");
                if (act_ps[ba] != 0 && now - act_ps[ba] < T_RC_PS) violation("tRC");
                if (any_act && now - last_act_any < T_RRD_PS) violation("tRRD");
                bank_open[ba] = 1'b1;
                bank_row[ba] = a;
                act_ps[ba] = now;
                last_act_any <= now;
                any_act <= 1'b1;
                activates <= activates + 1;
            end
            CMD_READ, CMD_WRITE: begin
                columns <= columns + 1;
                col = a[COL_W-1:0];
                if (!bank_open[ba]) violation("column to idle bank");
                else if (now - act_ps[ba] < T_RCD_PS) violation("tRCD");
                if (cmd == CMD_WRITE && (col & (wbl - 1))) violation("unaligned burst");
                burst_end <= cycle + (cmd == CMD_READ ? bl : wbl);
                if (cmd == CMD_READ) begin
                    for (beat = 0; beat < bl; beat = beat + 1) begin
                        sched_valid[(cycle + cl - 1 + beat) % SLOTS] = 1'b1;
                        sched_addr[(cycle + cl - 1 + beat) % SLOTS] =
                            word(ba, bank_row[ba], (col & ~(bl - 1)) | ((col + beat) & (bl - 1)));
                    end
                    sched_release[(cycle + cl - 1 + bl) % SLOTS] = 1'b1;
                    rd_end_cycle[ba] = cycle + bl;
                end else begin
                    if (!dq_in_oe) violation("write without data");
                    waddr = word(ba, bank_row[ba], col);
                    old = mem[waddr];
                    merged = old;
                    wmask = write_mask(dqm);
                    if (!wmask[0]) merged[7:0] = dq_in[7:0];
                    if (!wmask[1]) merged[15:8] = dq_in[15:8];
                    if (!(fault == 4'd5 && ba == 3)) mem[waddr] = merged;
                    wr_end_ps[ba] = now + (wbl - 1) * CLK_PS;
                    if (wbl > 1) begin
                        wr_active <= 1'b1;
                        wr_beat <= 1;
                        wr_bank <= ba;
                        wr_row <= bank_row[ba];
                        wr_col <= col;
                    end
                end
                if (a[10] && bank_open[ba]) begin
                    // Auto-precharge starts on a clock edge after the burst, and
                    // for writes tWR later, rounded up to whole clocks.
                    ap_start = cmd == CMD_READ ? now + bl * CLK_PS :
                               wr_end_ps[ba] + ((T_WR_PS + CLK_PS - 1) / CLK_PS) * CLK_PS;
                    if (ap_start < act_ps[ba] + T_RAS_PS) violation("auto-precharge tRAS");
                    bank_open[ba] = 1'b0;
                    idle_ps[ba] = ap_start + T_RP_PS;
                end
            end
            CMD_PRE: begin
                for (bb = 0; bb < NBANK; bb = bb + 1)
                    if ((a[10] || bb == ba) && bank_open[bb]) begin
                        if (now - act_ps[bb] < T_RAS_PS) violation("tRAS");
                        if (now < wr_end_ps[bb] + T_WR_PS) violation("tWR");
                        if (cycle < rd_end_cycle[bb]) violation("read truncated");
                        bank_open[bb] = 1'b0;
                        idle_ps[bb] = now + T_RP_PS;
                    end
                if (a[10]) pre_all_done <= 1'b1;
            end
            CMD_REF: begin
                for (bb = 0; bb < NBANK; bb = bb + 1)
                    if (bank_open[bb] || now < idle_ps[bb]) violation("REF with bank busy");
                if (!pre_all_done) violation("REF before precharge");
                if (mrs_done) ref_after <= ref_after + 1;
                else ref_before <= ref_before + 1;
                ref_ps <= now;
                any_ref <= 1'b1;
                refreshes <= refreshes + 1;
                if (mrs_done) refreshes_since <= refreshes_since + 1;
                for (bb = 0; bb < NBANK; bb = bb + 1)
                    idle_ps[bb] = now + T_RFC_PS;
            end
            CMD_MRS: begin
                for (bb = 0; bb < NBANK; bb = bb + 1)
                    if (bank_open[bb] || now < idle_ps[bb]) violation("MRS with bank busy");
                mrs_ps <= now;
                any_mrs <= 1'b1;
                if (ba == 0) begin
                    if (!pre_all_done) violation("MRS before precharge");
                    if (INIT_ORDER == 0 && !mrs_done && ref_before < 2) violation("init refresh order");
                    if (a[6:4] != 3'd2 && a[6:4] != 3'd3) violation("CAS latency");
                    if (a[2:0] > 3'd3 || a[3]) violation("mode register");
                    cl <= a[6:4];
                    bl <= 4'd1 << a[2:0];
                    wbl <= a[9] ? 4'd1 : 4'd1 << a[2:0];
                    if (!mrs_done) refresh_start <= now;
                    mrs_done <= 1'b1;
                end else begin
                    emrs_done <= 1'b1;
                end
            end
            default: begin
            end
        endcase
    end
endmodule
/* verilator lint_on WIDTHTRUNC */
/* verilator lint_on WIDTHEXPAND */
