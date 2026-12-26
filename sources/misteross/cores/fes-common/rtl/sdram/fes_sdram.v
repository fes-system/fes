// SPDX-License-Identifier: GPL-2.0-or-later
// fes_sdram: small, fast, vendor-neutral 16-bit SDR SDRAM controller.
//
// This module is only the command scheduler. It has no FPGA primitive. A
// board PHY wrapper forwards the SDRAM clock, registers or packs the pins,
// captures read data and drives DQ. PHY_READ_EXTRA counts every register the
// PHY adds between these command registers and sd_dq_in (output stages plus
// input capture stages), so read data is taken on the right fabric edge.
//
// Timing is given in picoseconds from the part's datasheet and converted to
// clocks at elaboration, rounding up. CLK_PS is the clock period rounded
// down, so every minimum is met; the refresh interval is rounded down too.
// Part tables live in parts.toml beside this file.
//
// Client port: one request per valid/ready handshake. A request moves BURST
// consecutive halfwords: req_wdata/rd_data beat 0 is bits [15:0]. req_be has
// two bits per beat, beat 0 in [1:0]. Requests run strictly in order. Read
// data returns in order with rd_valid. wr_ack pulses when a write's column
// command issues; its data is then committed to the pins. The address is in
// BURST-halfword units: {chip, row, bank, column}, so a linear stream walks a
// row in each bank in turn before it changes row. BANK_LOW=1 selects
// {chip, row, column, bank}: consecutive requests rotate through the banks,
// which suits OPEN_ROW=0, where each access opens its own row.
//
// OPEN_ROW=1 keeps one row open per bank per chip, so a row hit costs only the
// column command, and commands to other banks overlap. OPEN_ROW=0 closes every
// access with auto-precharge and never relies on the part delaying an
// auto-precharge for tRAS.
//
// Refresh is owed every tREFI. Owed refreshes run when no request is waiting,
// and take priority once REFRESH_POSTPONE are owed (at most 8 by JEDEC).
// REFRESH_WINDOW=1 is for a client whose requests must not meet a refresh at
// some moments: an owed refresh is then decided only on a clock with
// refresh_allow high and no request waiting, and starts on the next; once
// REFRESH_POSTPONE are owed it takes priority whatever refresh_allow is. A
// refresh, with the precharge before it, runs to the end once started, so the
// client keeps refresh_allow low from tRP + tRFC (and the pipeline) before it
// needs the memory. With REFRESH_WINDOW=0 refresh_allow is not looked at.
// refresh_owed is the count owed, for a client that must make room for
// refreshes in time.
//
// stop refuses new requests; anything already accepted completes. busy is
// high while any accepted request or its data is still in flight, including
// the last write beat on its way through the PHY: it falls only after the
// chip has sampled that beat.
//
// DQM_ON_ADDR=1 is for boards whose chip DQML/DQMH pins are wired to A11/A12
// (the MiSTer addon). The controller then drives the mask on A11/A12 on
// every clock except ACT and MRS, where those pins carry row or mode bits,
// and holds ACT off while a mask matters: through the read data's two-clock
// DQM latency and the later beats of a write burst. sd_dqm still carries the
// mask for a PHY with separate pins.
// Timing and widths are integer parameters, so the arithmetic below mixes
// 32-bit integers with sized counters on purpose; every counter is sized
// for its largest value at elaboration.
/* verilator lint_off WIDTHEXPAND */
/* verilator lint_off WIDTHTRUNC */
module fes_sdram #(
    parameter integer CLK_PS = 10000,
    parameter integer CAS = 2,
    parameter integer BURST = 1,
    // 0: the chip bursts BURST beats on reads and writes. 2 (with BURST=1): the
    // chip runs burst read, single write (mode register bit 9) with two-beat
    // reads, so a stream of reads, at most one every two clocks, keeps the
    // read bus driven; only beat 0 of each read is kept.
    parameter integer READ_SPAN = 0,
    parameter integer OPEN_ROW = 1,
    parameter integer BANK_LOW = 0,
    parameter integer DQM_ON_ADDR = 0,
    parameter integer ROW_W = 13,
    parameter integer COL_W = 10,
    parameter integer BANK_W = 2,
    parameter integer CS_COUNT = 1,
    // 1: precharge-all and refresh go to every chip in one command (separate
    // chip selects). 0: one chip at a time (a single encoded chip-select pin).
    parameter integer CS_BROADCAST = 1,
    parameter integer PHY_READ_EXTRA = 0,
    parameter integer T_RCD_PS = 18000,
    parameter integer T_RP_PS = 18000,
    parameter integer T_RAS_PS = 42000,
    parameter integer T_RC_PS = 60000,
    parameter integer T_RRD_PS = 12000,
    parameter integer T_WR_PS = 15000,
    parameter integer T_RFC_PS = 80000,
    parameter integer T_MRD_PS = 0,
    parameter integer T_MRD_CK = 2,
    parameter integer T_REFI_PS = 7800000,
    parameter integer T_INIT_PS = 200000000,
    // CKE low through the power-up wait (Etron/Alliance), or high (ISSI VM).
    parameter integer INIT_CKE_LOW = 1,
    // Refreshes before and after the mode register. Doing both satisfies
    // parts that order them either way.
    parameter integer INIT_REFRESH_BEFORE = 2,
    parameter integer INIT_REFRESH_AFTER = 2,
    parameter integer EMRS = 0,
    parameter [12:0] EMRS_VALUE = 13'd0,
    parameter [1:0] EMRS_BA = 2'b10,
    parameter integer REFRESH_POSTPONE = 4,
    parameter integer REFRESH_WINDOW = 0,
    // Derived widths; do not override.
    parameter integer CS_W = CS_COUNT > 1 ? 1 : 0,
    parameter integer BURST_W = BURST == 8 ? 3 : BURST == 4 ? 2 : BURST == 2 ? 1 : 0,
    parameter integer ADDR_W = CS_W + ROW_W + BANK_W + COL_W - BURST_W,
    parameter integer DATA_W = 16 * BURST,
    parameter integer BE_W = 2 * BURST
) (
    input  wire                  clk,
    input  wire                  reset,
    output reg                   ready = 1'b0,
    input  wire                  req_valid,
    output wire                  req_ready,
    input  wire                  req_write,
    input  wire [ADDR_W-1:0]     req_addr,
    input  wire [DATA_W-1:0]     req_wdata,
    input  wire [BE_W-1:0]       req_be,
    output reg                   rd_valid = 1'b0,
    output reg  [DATA_W-1:0]     rd_data = {DATA_W{1'b0}},
    output reg                   wr_ack = 1'b0,
    input  wire                  stop,
    input  wire                  refresh_allow,
    output wire [3:0]            refresh_owed,
    output wire                  busy,
    output reg                   sd_cke = 1'b0,
    output reg  [CS_COUNT-1:0]   sd_cs_n = {CS_COUNT{1'b1}},
    output reg                   sd_ras_n = 1'b1,
    output reg                   sd_cas_n = 1'b1,
    output reg                   sd_we_n = 1'b1,
    output reg  [BANK_W-1:0]     sd_ba = {BANK_W{1'b0}},
    output reg  [ROW_W-1:0]      sd_a = {ROW_W{1'b0}},
    output reg  [1:0]            sd_dqm = 2'b11,
    output reg  [15:0]           sd_dq_out = 16'h0000,
    output reg                   sd_dq_oe = 1'b0,
    input  wire [15:0]           sd_dq_in
);
    function integer cycles;
        input integer ps;
        begin
            cycles = (ps + CLK_PS - 1) / CLK_PS;
            if (cycles < 1) cycles = 1;
        end
    endfunction
    function integer max2;
        input integer a, b;
        max2 = a > b ? a : b;
    endfunction

    localparam integer NB = CS_COUNT << BANK_W;
    localparam integer COLB = COL_W - BURST_W;
    localparam integer C_RCD = cycles(T_RCD_PS);
    localparam integer C_RP = cycles(T_RP_PS);
    localparam integer C_RAS = cycles(T_RAS_PS);
    localparam integer C_RC = cycles(T_RC_PS);
    localparam integer C_RRD = cycles(T_RRD_PS);
    localparam integer C_WR = cycles(T_WR_PS);
    localparam integer C_RFC = cycles(T_RFC_PS);
    localparam integer C_MRD = max2(cycles(T_MRD_PS), T_MRD_CK);
    localparam integer C_REFI = T_REFI_PS / CLK_PS;
    localparam integer C_INIT = cycles(T_INIT_PS);
    // Command register to the fabric edge that takes beat 0.
    localparam integer RD_LAT = CAS + 1 + PHY_READ_EXTRA;
    // Last write beat to precharge, and write to the next activate (tDAL).
    localparam integer C_WR_PRE = BURST - 1 + C_WR;
    localparam integer C_WR_ACT = C_WR_PRE + C_RP;
    // The beats the chip drives for a READ.
    localparam integer RS = READ_SPAN == 0 ? BURST : READ_SPAN;
    localparam integer C_RD_ACT = RS + C_RP;
    // Read to write: the chip drives CAS+RS cycles plus one release cycle.
    localparam integer C_RD_WR = CAS + RS + 1;
    // Close-page: the auto-precharge must not start before tRAS.
    localparam integer C_AP_RD = max2(C_RCD, C_RAS - RS);
    localparam integer C_AP_WR = max2(C_RCD, C_RAS - C_WR_PRE);
    localparam integer CNT_MAX = max2(max2(max2(max2(C_RC, C_RFC), max2(C_WR_ACT, C_RD_ACT)),
                                           max2(max2(C_RD_WR, C_MRD), max2(C_AP_RD, C_AP_WR))),
                                      max2(max2(C_RAS, C_RCD), max2(C_RRD, C_WR_PRE)));
    localparam integer CW = $clog2(CNT_MAX + 1);
    localparam integer TW = $clog2(max2(C_INIT, CNT_MAX) + 1);
    localparam integer RW_ = $clog2(C_REFI + 1);
    localparam [2:0] BL_CODE = RS == 8 ? 3'd3 : RS == 4 ? 3'd2 : RS == 2 ? 3'd1 : 3'd0;
    localparam [2:0] CL_CODE = CAS == 3 ? 3'd3 : 3'd2;
    // Sequential burst type; burst write, or single write when reads span more.
    localparam [12:0] MRS_VALUE = {3'd0, RS != BURST, 2'd0, CL_CODE, 1'b0, BL_CODE};

    // Command encodings {ras_n, cas_n, we_n}.
    localparam [2:0] CMD_NOP = 3'b111, CMD_ACT = 3'b011, CMD_READ = 3'b101,
                     CMD_WRITE = 3'b100, CMD_PRE = 3'b010, CMD_REF = 3'b001,
                     CMD_MRS = 3'b000;

    // ------------------------------------------------------------------
    // Two-entry request queue. q0 is the request being scheduled.
    reg q0_v = 1'b0, q1_v = 1'b0;
    reg q0_w, q1_w;
    reg [ADDR_W-1:0] q0_a, q1_a;
    reg [DATA_W-1:0] q0_d, q1_d;
    reg [BE_W-1:0] q0_be, q1_be;
    assign req_ready = ready && !q1_v && !stop;
    wire accept = req_valid && req_ready;

    wire [COLB-1:0] q0_col = BANK_LOW ? q0_a[BANK_W +: COLB] : q0_a[COLB-1:0];
    wire [BANK_W-1:0] q0_bank = BANK_LOW ? q0_a[BANK_W-1:0] : q0_a[COLB +: BANK_W];
    wire [ROW_W-1:0] q0_row = q0_a[COLB + BANK_W +: ROW_W];
    wire [CS_W:0] q0_cs;
    generate
        if (CS_COUNT > 1) begin : two_cs
            assign q0_cs = {1'b0, q0_a[ADDR_W-1]};
        end else begin : one_cs
            assign q0_cs = 0;
        end
    endgenerate
    wire [CS_W+BANK_W:0] q0_bi = {q0_cs, q0_bank};
    generate
        if (!(READ_SPAN == 0 || READ_SPAN == BURST || (BURST == 1 && READ_SPAN == 2))) begin : bad_read_span
            fes_sdram_read_span_unsupported mismatch ();
        end
    endgenerate

    // ------------------------------------------------------------------
    // Bank state. Each wait counter must be zero before its command.
    // Requests run in order from one queue head, so a column command or a
    // precharge can wait on the newest ACT, write or read to any bank rather
    // than to its own: that is never earlier than the per-bank rule allows,
    // and it saves a counter set per bank. Activates keep a counter per bank
    // (tRP, tRC, tRFC, auto-precharge), so other banks still overlap.
    reg [NB-1:0] open_v = {NB{1'b0}};
    reg [NB*ROW_W-1:0] open_row = {NB*ROW_W{1'b0}};
    reg [CW-1:0] col_wait = 0;
    reg [CW-1:0] pre_wait = 0;
    reg [NB*CW-1:0] act_wait = {NB*CW{1'b0}};
    reg [CW-1:0] rrd_wait = 0, rd_wait = 0, wr_wait = 0;
    // A read from the other chip waits one more clock, so the last chip's
    // output release never meets the next chip's first beat.
    reg [CW-1:0] rd_x_wait = 0;
    // Clocks during which A11/A12 must carry DQM (DQM_ON_ADDR only).
    reg [CW-1:0] dqm_wait = 0;
    reg [CS_W:0] last_rd_cs = 0;

    wire q0_open = open_v[q0_bi];
    // Open-row: q0_eq[b] holds "the head's row is bank b's open row", for
    // every bank, so the decision only selects a bit by the head's bank, as
    // q0_open does, and never waits on the row table. Each clock compares the
    // next head's row against the next row table, so it is exact without
    // special cases. Close-page: only the head opens a bank, and its own
    // auto-precharge or a refresh closes it, so no row compare is needed.
    reg [NB-1:0] q0_eq = {NB{1'b0}};
    wire q0_hit = q0_open && (!OPEN_ROW || q0_eq[q0_bi]);
    wire q0_col_ok = col_wait == 0 &&
                     (q0_w ? wr_wait == 0 :
                      (q0_cs == last_rd_cs ? rd_wait == 0 : rd_x_wait == 0));
    wire q0_pre_ok = pre_wait == 0;
    wire q0_act_ok = act_wait[q0_bi*CW +: CW] == 0 && rrd_wait == 0 &&
                     (!DQM_ON_ADDR || dqm_wait == 0);

    // ------------------------------------------------------------------
    // Refresh accounting.
    reg [RW_-1:0] refi_count = 0;
    reg [3:0] owed = 4'd0;
    reg ref_active = 1'b0;
    reg [CS_W:0] ref_cs = 0;
    wire [NB-1:0] ref_banks;
    genvar gb;
    generate
        for (gb = 0; gb < NB; gb = gb + 1) begin : ref_mask
            assign ref_banks[gb] = CS_BROADCAST || CS_COUNT == 1 || (gb >> BANK_W) == ref_cs;
        end
    endgenerate
    wire ref_any_open = |(open_v & ref_banks);
    reg ref_pre_ok, ref_act_ok;
    integer i;
    always @* begin
        ref_pre_ok = 1'b1;
        ref_act_ok = 1'b1;
        for (i = 0; i < NB; i = i + 1) begin
            if (ref_banks[i] && open_v[i] && pre_wait != 0) ref_pre_ok = 1'b0;
            if (ref_banks[i] && act_wait[i*CW +: CW] != 0) ref_act_ok = 1'b0;
        end
    end
    assign refresh_owed = owed;
    wire want_refresh = owed >= REFRESH_POSTPONE ||
                        (owed != 0 && !q0_v && (REFRESH_WINDOW == 0 || refresh_allow));

    // ------------------------------------------------------------------
    // Data path state.
    // The read pipe starts on the command's apply clock, one after its edge.
    localparam integer RD_APPLY = RD_LAT - 1;
    reg [RD_APPLY-1:0] rd_pipe = {RD_APPLY{1'b0}};
    reg [3:0] rd_beat = 4'd0;
    reg [DATA_W-1:0] rd_acc = {DATA_W{1'b0}};
    reg [3:0] wr_left = 4'd0;
    reg [DATA_W-1:0] wr_shift = {DATA_W{1'b0}};
    reg [BE_W-1:0] wr_be_shift = {BE_W{1'b0}};
    // Clocks until the last registered write beat has passed PHY_READ_EXTRA
    // stages (at least every output stage) and the chip edge that takes it.
    reg [3:0] wr_tail = 4'd0;
    assign busy = q0_v || q1_v || (|rd_pipe) || rd_beat != 0 || wr_left != 0 || wr_tail != 0;
    // Beat 0 ends up in the low halfword.
    wire [DATA_W-1:0] rd_next;
    generate
        if (BURST == 1) begin : rd_one
            assign rd_next = sd_dq_in;
        end else begin : rd_many
            assign rd_next = {sd_dq_in, rd_acc[DATA_W-1:16]};
        end
    endgenerate

    // ------------------------------------------------------------------
    // Initialization sequencer.
    localparam [2:0] I_WAIT = 3'd0, I_PRE = 3'd1, I_REF1 = 3'd2, I_MRS = 3'd3,
                     I_EMRS = 3'd4, I_REF2 = 3'd5, I_DONE = 3'd6;
    reg [2:0] init_step = I_WAIT;
    reg [TW-1:0] init_timer = 0;
    reg [3:0] init_rep = 4'd0;
    reg [CS_W:0] init_cs = 0;
    reg cke_raised = 1'b0;

    // Command spacing, applied on the clock after the command: a spacing of N
    // clocks from the command's edge leaves N-2 blocked edges after the apply
    // edge. A spacing of 1 needs nothing, since the scheduler never issues on
    // the edge after a command.
    function [CW-1:0] later;
        input [CW-1:0] current;
        input integer spacing;
        begin
            if (spacing >= 2 && current < spacing - 2)
                later = spacing - 2;
            else
                later = current;
        end
    endfunction

    // ------------------------------------------------------------------
    // The command issued on the last edge, read back from the pin
    // registers. The scheduler decides from registered state into the pin
    // registers; the next clock applies that command's effects. It issues
    // nothing on that clock, so it never decides from state that misses a
    // command: commands are at least two clocks apart.
    wire [2:0] iss_cmd = {sd_ras_n, sd_cas_n, sd_we_n};
    wire iss = ready && iss_cmd != CMD_NOP;
    // The queue head's chip and bank, registered with its command. Refresh
    // commands select their banks by chip select instead.
    reg [CS_W+BANK_W:0] iss_bi = 0;
    wire [CS_W:0] iss_cs = iss_bi[CS_W+BANK_W:BANK_W];
    wire iss_last_ref = CS_BROADCAST || CS_COUNT == 1 || ref_cs == CS_COUNT - 1;
    // The head's row after this clock: q1 or the client's request when the
    // head moves on or is empty (an empty head that stays empty does not
    // matter), otherwise its own.
    wire col_apply = iss && (iss_cmd == CMD_READ || iss_cmd == CMD_WRITE);
    wire [ROW_W-1:0] q0_row_n = col_apply && q1_v ? q1_a[COLB + BANK_W +: ROW_W] :
                                col_apply || !q0_v ? req_addr[COLB + BANK_W +: ROW_W] : q0_row;

    reg [NB*CW-1:0] act_n;
    reg [CW-1:0] col_n, pre_n;
    reg [CW-1:0] rrd_n, rd_n, wr_n, rd_x_n, dqm_n;
    reg [1:0] dqm_v;
    reg [NB-1:0] open_n;
    reg [NB*ROW_W-1:0] row_n;
    reg [2:0] cmd;
    reg [CS_COUNT-1:0] cs_n;
    reg [BANK_W-1:0] ba;
    reg [ROW_W-1:0] a;
    reg issue_write;
    integer b;

    always @(posedge clk) begin
        // Counters run down every clock.
        for (b = 0; b < NB; b = b + 1) begin
            act_n[b*CW +: CW] = act_wait[b*CW +: CW] == 0 ? 0 : act_wait[b*CW +: CW] - 1'b1;
        end
        col_n = col_wait == 0 ? 0 : col_wait - 1'b1;
        pre_n = pre_wait == 0 ? 0 : pre_wait - 1'b1;
        rrd_n = rrd_wait == 0 ? 0 : rrd_wait - 1'b1;
        rd_n = rd_wait == 0 ? 0 : rd_wait - 1'b1;
        wr_n = wr_wait == 0 ? 0 : wr_wait - 1'b1;
        rd_x_n = rd_x_wait == 0 ? 0 : rd_x_wait - 1'b1;
        dqm_n = dqm_wait == 0 ? 0 : dqm_wait - 1'b1;
        open_n = open_v;
        row_n = open_row;
        cmd = CMD_NOP;
        cs_n = {CS_COUNT{1'b1}};
        ba = sd_ba;
        a = sd_a;
        issue_write = 1'b0;

        rd_valid <= 1'b0;
        wr_ack <= 1'b0;

        if (!ready) begin
            // ---------------- initialization ----------------
            if (init_timer != 0) begin
                init_timer <= init_timer - 1'b1;
            end else begin
                case (init_step)
                    I_WAIT: begin
                        // NOPs for the power-up time, then CKE (if it was
                        // held low) and a few more NOPs before the first command.
                        if (init_rep == 4'd0) begin
                            init_rep <= 4'd1;
                            init_timer <= C_INIT - 1;
                        end else if (init_rep == 4'd1) begin
                            init_rep <= 4'd2;
                            cke_raised <= 1'b1;
                            init_timer <= 3;
                        end else begin
                            init_rep <= 4'd0;
                            init_step <= I_PRE;
                        end
                    end
                    I_PRE: begin
                        cmd = CMD_PRE;
                        a[10] = 1'b1;
                        cs_n = ~({{CS_COUNT{1'b0}}, 1'b1} << init_cs);
                        init_timer <= C_RP - 1;
                    end
                    I_REF1, I_REF2: begin
                        cmd = CMD_REF;
                        cs_n = ~({{CS_COUNT{1'b0}}, 1'b1} << init_cs);
                        init_timer <= C_RFC - 1;
                    end
                    I_MRS, I_EMRS: begin
                        cmd = CMD_MRS;
                        ba = init_step == I_EMRS ? EMRS_BA : {BANK_W{1'b0}};
                        a = init_step == I_EMRS ? EMRS_VALUE : MRS_VALUE;
                        cs_n = ~({{CS_COUNT{1'b0}}, 1'b1} << init_cs);
                        init_timer <= C_MRD - 1;
                    end
                    default: begin
                    end
                endcase
                if (init_step != I_WAIT && init_step != I_DONE) begin
                    if (init_cs != CS_COUNT - 1) begin
                        init_cs <= init_cs + 1'b1;
                    end else begin
                        init_cs <= 0;
                        if ((init_step == I_REF1 && init_rep + 1 < INIT_REFRESH_BEFORE) ||
                            (init_step == I_REF2 && init_rep + 1 < INIT_REFRESH_AFTER)) begin
                            init_rep <= init_rep + 1'b1;
                        end else begin
                            init_rep <= 4'd0;
                            case (init_step)
                                I_PRE: init_step <= INIT_REFRESH_BEFORE != 0 ? I_REF1 : I_MRS;
                                I_REF1: init_step <= I_MRS;
                                I_MRS: init_step <= EMRS ? I_EMRS :
                                                    INIT_REFRESH_AFTER != 0 ? I_REF2 : I_DONE;
                                I_EMRS: init_step <= INIT_REFRESH_AFTER != 0 ? I_REF2 : I_DONE;
                                default: init_step <= I_DONE;
                            endcase
                        end
                    end
                end
                if (init_step == I_DONE) begin
                    ready <= 1'b1;
                    // Banks are idle; the last command's spacing still applies.
                    for (b = 0; b < NB; b = b + 1)
                        act_n[b*CW +: CW] = 0;
                end
            end
        end else if (iss) begin
            // ---------------- apply the last command ----------------
            // Nothing issues on this clock.
            case (iss_cmd)
                CMD_ACT: begin
                    open_n[iss_bi] = 1'b1;
                    row_n[iss_bi*ROW_W +: ROW_W] = sd_a;
                    col_n = later(col_n,
                        OPEN_ROW ? C_RCD : (q0_w ? C_AP_WR : C_AP_RD));
                    pre_n = later(pre_n, C_RAS);
                    act_n[iss_bi*CW +: CW] = later(act_n[iss_bi*CW +: CW], C_RC);
                    rrd_n = later(rrd_n, C_RRD);
                end
                CMD_PRE: begin
                    // Precharge all (A10) is refresh's; one bank is a row miss.
                    for (b = 0; b < NB; b = b + 1)
                        if (sd_a[10] ? (!sd_cs_n[b >> BANK_W] && open_v[b]) : b == iss_bi) begin
                            open_n[b] = 1'b0;
                            act_n[b*CW +: CW] = later(act_n[b*CW +: CW], C_RP);
                        end
                end
                CMD_REF: begin
                    for (b = 0; b < NB; b = b + 1)
                        if (!sd_cs_n[b >> BANK_W])
                            act_n[b*CW +: CW] = later(act_n[b*CW +: CW], C_RFC);
                    ref_active <= 1'b0;
                    ref_cs <= iss_last_ref ? 0 : ref_cs + 1'b1;
                end
                CMD_WRITE: begin
                    // The later beats' masks travel on A11/A12.
                    dqm_n = later(dqm_n, BURST);
                    pre_n = later(pre_n, C_WR_PRE);
                    wr_n = later(wr_n, BURST);
                    rd_n = later(rd_n, BURST);
                    rd_x_n = later(rd_x_n, BURST);
                    if (!OPEN_ROW) begin
                        open_n[iss_bi] = 1'b0;
                        act_n[iss_bi*CW +: CW] = later(act_n[iss_bi*CW +: CW], C_WR_ACT);
                    end
                end
                CMD_READ: begin
                    // DQM two clocks before each beat must stay low.
                    dqm_n = later(dqm_n, CAS + RS - 1);
                    last_rd_cs <= iss_cs;
                    pre_n = later(pre_n, RS);
                    rd_n = later(rd_n, RS);
                    rd_x_n = later(rd_x_n, RS + 1);
                    wr_n = later(wr_n, C_RD_WR);
                    if (!OPEN_ROW) begin
                        open_n[iss_bi] = 1'b0;
                        act_n[iss_bi*CW +: CW] = later(act_n[iss_bi*CW +: CW], C_RD_ACT);
                    end
                end
                default: begin
                end
            endcase
        end else if (ref_active) begin
            // ---------------- refresh ----------------
            if (ref_any_open) begin
                if (ref_pre_ok) begin
                    cmd = CMD_PRE;
                    a[10] = 1'b1;
                    cs_n = (CS_BROADCAST || CS_COUNT == 1) ? {CS_COUNT{1'b0}} :
                           ~({{CS_COUNT{1'b0}}, 1'b1} << ref_cs);
                end
            end else if (ref_act_ok) begin
                cmd = CMD_REF;
                cs_n = (CS_BROADCAST || CS_COUNT == 1) ? {CS_COUNT{1'b0}} :
                       ~({{CS_COUNT{1'b0}}, 1'b1} << ref_cs);
            end
        end else if (want_refresh) begin
            ref_active <= 1'b1;
        end else if (q0_v) begin
            // ---------------- request ----------------
            if (q0_hit) begin
                if (q0_col_ok) begin
                    cmd = q0_w ? CMD_WRITE : CMD_READ;
                    cs_n = ~({{CS_COUNT{1'b0}}, 1'b1} << q0_cs);
                    ba = q0_bank;
                    a = {ROW_W{1'b0}};
                    a[COL_W-1:BURST_W] = q0_col;
                    a[10] = !OPEN_ROW;
                    issue_write = q0_w;
                end
            end else if (q0_open) begin
                if (q0_pre_ok) begin
                    cmd = CMD_PRE;
                    cs_n = ~({{CS_COUNT{1'b0}}, 1'b1} << q0_cs);
                    ba = q0_bank;
                    a[10] = 1'b0;
                end
            end else if (q0_act_ok) begin
                cmd = CMD_ACT;
                cs_n = ~({{CS_COUNT{1'b0}}, 1'b1} << q0_cs);
                ba = q0_bank;
                a = q0_row;
            end
        end

        iss_bi <= q0_bi;

        // ---------------- refresh owed ----------------
        if (!ready || refi_count == C_REFI - 1) begin
            refi_count <= 0;
        end else begin
            refi_count <= refi_count + 1'b1;
        end
        if (ready) begin
            if (refi_count == C_REFI - 1 && !(iss && iss_cmd == CMD_REF && iss_last_ref))
                owed <= owed == 4'd15 ? owed : owed + 1'b1;
            else if (refi_count != C_REFI - 1 && iss && iss_cmd == CMD_REF && iss_last_ref)
                owed <= owed - 1'b1;
        end

        // ---------------- queue ----------------
        // A column command's request leaves on its apply clock.
        if (iss && (iss_cmd == CMD_READ || iss_cmd == CMD_WRITE)) begin
            if (q1_v) begin
                q0_w <= q1_w; q0_a <= q1_a; q0_d <= q1_d; q0_be <= q1_be;
                q1_v <= accept;
            end else begin
                q0_v <= accept;
            end
            if (accept) begin
                if (q1_v) begin
                    q1_w <= req_write; q1_a <= req_addr; q1_d <= req_wdata; q1_be <= req_be;
                end else begin
                    q0_w <= req_write; q0_a <= req_addr; q0_d <= req_wdata; q0_be <= req_be;
                    end
            end
        end else if (accept) begin
            if (!q0_v) begin
                q0_v <= 1'b1;
                q0_w <= req_write; q0_a <= req_addr; q0_d <= req_wdata; q0_be <= req_be;
            end else begin
                q1_v <= 1'b1;
                q1_w <= req_write; q1_a <= req_addr; q1_d <= req_wdata; q1_be <= req_be;
            end
        end

        // ---------------- write data ----------------
        if (issue_write || wr_left != 0)
            wr_tail <= PHY_READ_EXTRA + 1;
        else if (wr_tail != 0)
            wr_tail <= wr_tail - 1'b1;
        // Outside a burst the data registers follow the queue head on every
        // clock, so beat 0 is already there if this clock issues its WRITE;
        // only the output enable, masks and beat count wait on the decision.
        if (wr_left != 0) begin
            sd_dq_out <= wr_shift[15:0];
            wr_shift <= wr_shift >> 16;
            wr_be_shift <= wr_be_shift >> 2;
        end else begin
            sd_dq_out <= q0_d[15:0];
            wr_shift <= q0_d >> 16;
            wr_be_shift <= q0_be >> 2;
        end
        if (issue_write) begin
            sd_dq_oe <= 1'b1;
            dqm_v = ~q0_be[1:0];
            wr_left <= BURST - 1;
            wr_ack <= 1'b1;
        end else if (wr_left != 0) begin
            sd_dq_oe <= 1'b1;
            dqm_v = ~wr_be_shift[1:0];
            wr_left <= wr_left - 1'b1;
        end else begin
            sd_dq_oe <= 1'b0;
            // Masks high until initialization ends, as the parts recommend.
            dqm_v = ready ? 2'b00 : 2'b11;
        end
        sd_dqm <= dqm_v;
        if (DQM_ON_ADDR && cmd != CMD_ACT && cmd != CMD_MRS)
            a[12:11] = dqm_v;

        // ---------------- read data ----------------
        rd_pipe <= {rd_pipe[RD_APPLY-2:0], iss && iss_cmd == CMD_READ};
        if (rd_pipe[RD_APPLY-1] || rd_beat != 0) begin
            if (rd_beat == BURST - 1) begin
                rd_beat <= 4'd0;
                rd_valid <= 1'b1;
                rd_data <= rd_next;
            end else begin
                rd_beat <= rd_beat + 1'b1;
                if (BURST > 1) rd_acc <= rd_next;
            end
        end

        // ---------------- command registers ----------------
        sd_cke <= INIT_CKE_LOW ? cke_raised : 1'b1;
        sd_cs_n <= cmd == CMD_NOP ? {CS_COUNT{1'b1}} : cs_n;
        {sd_ras_n, sd_cas_n, sd_we_n} <= cmd;
        sd_ba <= ba;
        sd_a <= a;
        col_wait <= col_n;
        pre_wait <= pre_n;
        act_wait <= act_n;
        rrd_wait <= rrd_n;
        rd_wait <= rd_n;
        wr_wait <= wr_n;
        rd_x_wait <= rd_x_n;
        dqm_wait <= dqm_n;
        open_v <= open_n;
        open_row <= row_n;
        for (b = 0; b < NB; b = b + 1)
            q0_eq[b] <= q0_row_n == row_n[b*ROW_W +: ROW_W];

        if (reset) begin
            ready <= 1'b0;
            init_step <= I_WAIT;
            init_timer <= 0;
            init_rep <= 4'd0;
            init_cs <= 0;
            cke_raised <= 1'b0;
            sd_cke <= 1'b0;
            sd_cs_n <= {CS_COUNT{1'b1}};
            {sd_ras_n, sd_cas_n, sd_we_n} <= CMD_NOP;
            sd_dq_oe <= 1'b0;
            sd_dqm <= 2'b11;
            q0_v <= 1'b0;
            q1_v <= 1'b0;
            open_v <= {NB{1'b0}};
            col_wait <= 0;
            pre_wait <= 0;
            act_wait <= {NB*CW{1'b0}};
            rrd_wait <= 0;
            rd_wait <= 0;
            wr_wait <= 0;
            rd_x_wait <= 0;
            dqm_wait <= 0;
            refi_count <= 0;
            owed <= 4'd0;
            ref_active <= 1'b0;
            ref_cs <= 0;
            rd_pipe <= {RD_APPLY{1'b0}};
            rd_beat <= 4'd0;
            wr_left <= 4'd0;
            wr_tail <= 4'd0;
            rd_valid <= 1'b0;
            wr_ack <= 1'b0;
        end
    end
endmodule
/* verilator lint_on WIDTHTRUNC */
/* verilator lint_on WIDTHEXPAND */
