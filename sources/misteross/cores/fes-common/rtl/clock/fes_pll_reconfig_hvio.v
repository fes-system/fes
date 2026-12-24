// SPDX-License-Identifier: GPL-2.0-or-later
// Cyclone V altera_pll_reconfig (mgmt_*) -> Agilex 5 HVIO IOPLL (core_avl_*) bridge.
//
// Translates standard Cyclone V altera_pll_reconfig writes into Agilex 5 HVIO
// 5-cycle core_avl_* read-modify-write transactions (production word addressing
// byte_offset >> 2 with >=5 idle cycles between transfers):
//   - Waitrequest mode (0x00 bit[0]=0) and polling mode (0x00 bit[0]=1, 0x01 status).
//   - Direct integer writes: N (0x03), M (0x04), C0..C6 (0x05), plus MIF/BW no-ops (0x08/0x09).
//   - Fractional K (0x07) matched against parameterized Cyclone V K-profile LUTs
//     to select pre-solved Agilex 5 (N, M, C0..C6) and optional C-divider modulation.
//   - Glitch-free C-only updates skip reset (0x80) and recalibration (0x48/0x58/0x88);
//   - N and M are fields of one word (0x40), written together in one
//     read-modify-write.
//   - N or M changes follow the order in Altera's Agilex 5 Clocking and PLL User
//     Guide (813671, 6.2.2): clear the calibration statuses (0x58[21,7]), write the
//     counters, pulse the PLL reset (0x80[2]), permit recalibration (0x48[14]),
//     request it (0x88[11]), wait for lock, then withdraw the permit (0x48[14]=0)
//     so the next reconfiguration can recalibrate again.
//   - For a while after the first lock the HVIO core_avl interface ignores
//     writes and reads all ones (seen on DE25). The init polls the N/M word
//     until it reads back real before writing the enable bit, and any other read
//     of all ones is retried, so a retune never rebuilds a word from all ones.
//   - A recalibration can end without a lock (1 start in 28 of a cascaded DE25
//     core). The bridge then starts again from its init, enable write included,
//     until the PLL locks, and does the same for a PLL that loses its lock for
//     as long as an attempt may take. init_done means that the PLL has locked.
module fes_pll_reconfig_hvio #(
    parameter                  PRODUCTION_WORD_ADDR = 1'b1,
    parameter integer          IDLE_CYCLES          = 5,
    parameter integer          RST_PULSE_CYCLES     = 8,
    // How long one recalibration may take to lock, 50 ms at 50 MHz: those that
    // lock on the DE25 do so within 4 ms, and starting again breaks one off.
    parameter integer          LOCK_TIMEOUT_CYCLES  = 2500000,
    // After the first lock the DE25's HVIO core_avl interface ignores writes
    // and reads all ones for a while. A read of all ones (no N, M, C or control
    // word is all ones) is retried after this many cycles; at init the enable
    // write is repeated first.
    parameter integer          READY_RETRY_CYCLES   = 50000,
    parameter                  RECAL_ON_INIT        = 1'b0,
    parameter [25:0]           DIAG_AT              = 26'd12500000,
    parameter integer          NUM_OUTPUTS          = 7,
    parameter integer          NUM_PROFILES         = 0,
    parameter integer          P_SLOTS              = (NUM_PROFILES > 0) ? NUM_PROFILES : 1,
    parameter [32*P_SLOTS-1:0] PROFILE_K            = {32*P_SLOTS{1'b0}},
    parameter [18*P_SLOTS-1:0] PROFILE_N            = {18*P_SLOTS{1'b0}},
    parameter [18*P_SLOTS-1:0] PROFILE_M            = {18*P_SLOTS{1'b0}},
    parameter [7*P_SLOTS-1:0]  PROFILE_C_MASK       = {7*P_SLOTS{1'b0}},
    parameter [126*P_SLOTS-1:0] PROFILE_C           = {126*P_SLOTS{1'b0}},
    parameter [P_SLOTS-1:0]    PROFILE_CDIV_EN      = {P_SLOTS{1'b0}},
    parameter [16*P_SLOTS-1:0] PROFILE_CDIV_NUM     = {16*P_SLOTS{1'b0}},
    parameter [16*P_SLOTS-1:0] PROFILE_CDIV_DEN     = {16*P_SLOTS{1'b0}}
) (
    // Cyclone V altera_pll_reconfig Avalon-MM interface
    input  wire        mgmt_clk,
    input  wire        mgmt_reset,
    output wire        mgmt_waitrequest,
    input  wire        mgmt_read,
    input  wire        mgmt_write,
    output wire [31:0] mgmt_readdata,
    input  wire [5:0]  mgmt_address,
    input  wire [31:0] mgmt_writedata,

    // Agilex 5 HVIO IOPLL Avalon-MM interface + lock
    input  wire        pll_locked,
    input  wire        ref_ready,
    output reg  [8:0]  core_avl_address,
    output reg         core_avl_read,
    output reg         core_avl_write,
    output reg  [7:0]  core_avl_writedata,
    input  wire [7:0]  core_avl_readdata,

    // Telemetry and optional C-divider modulator metadata
    output reg         init_done,
    output wire        reconfig_busy,
    output reg  [3:0]  active_profile,
    output reg         cdiv_enable,
    output reg  [15:0] cdiv_pulse_num,
    output reg  [15:0] cdiv_pulse_den,
    output reg  [15:0] reconfig_count,
    output reg         unmapped_k,
    output reg         lock_timeout,

    // SCRATCH, never for a release: what the start did, as text at 115200 baud 8N1.
    output reg         diag_txd
);
    initial diag_txd = 1'b1;
    localparam [8:0] BYTE_ENABLE_RW = 9'h010;
    // N and M share one word (813671 Table 21): N's high[7:0], bypass[8],
    // low[16:9] and odd[17] beside M's total[28:20] and bypass[31]. J8G read
    // 0x00C00301 here for M 12 with N bypassed (PR 428).
    localparam [8:0] BYTE_MN_CNT    = 9'h040;
    localparam [8:0] BYTE_RECAL_EN  = 9'h048;
    localparam [8:0] BYTE_CAL_STAT  = 9'h058;
    localparam [8:0] BYTE_C0_CNT    = 9'h05C;
    localparam [8:0] BYTE_PLL_RST   = 9'h080;
    localparam [8:0] BYTE_CAL_REQ   = 9'h088;

    function [8:0] hvio_addr;
        input [8:0] byte_off;
        begin
            hvio_addr = PRODUCTION_WORD_ADDR ? (byte_off >> 2) : byte_off;
        end
    endfunction

    function [31:0] pack_hvio_n;
        input [31:0] cur_word;
        input [17:0] cv_n; // {odd, bypass, high[7:0], low[7:0]}
        begin
            pack_hvio_n = {cur_word[31:18], cv_n[17], cv_n[7:0], cv_n[16], cv_n[15:8]};
        end
    endfunction

    function [31:0] pack_hvio_m;
        input [31:0] cur_word;
        input [17:0] cv_m; // {odd, bypass, high[7:0], low[7:0]}
        begin
            pack_hvio_m = {
                cv_m[16],
                cur_word[30:29],
                (cv_m[16] ? 9'd1 : ({1'b0, cv_m[15:8]} + {1'b0, cv_m[7:0]})),
                cur_word[19:0]
            };
        end
    endfunction

    function [8:0] cv_div;
        input [17:0] cv; // {odd, bypass, high[7:0], low[7:0]}
        begin
            cv_div = cv[16] ? 9'd1 : ({1'b0, cv[15:8]} + {1'b0, cv[7:0]});
        end
    endfunction
    function [8:0] hvio_n_div;
        input [31:0] word; // high[7:0], bypass[8], low[16:9]
        begin
            hvio_n_div = word[8] ? 9'd1 : ({1'b0, word[7:0]} + {1'b0, word[16:9]});
        end
    endfunction
    function [8:0] hvio_m_div;
        input [31:0] word; // total[28:20], bypass[31]
        begin
            hvio_m_div = word[31] ? 9'd1 : word[28:20];
        end
    endfunction
    function [31:0] pack_hvio_c;
        input [31:0] cur_word;
        input [17:0] cv_c; // {odd, bypass, high[7:0], low[7:0]}
        begin
            pack_hvio_c = {cv_c[17], cv_c[7:0], cur_word[22:9], cv_c[16], cv_c[15:8]};
        end
    endfunction

    localparam integer BUS_GAP_CYC = (IDLE_CYCLES < 1) ? 1 : IDLE_CYCLES;
    localparam integer EFF_OUTPUTS = (NUM_OUTPUTS < 1) ? 1 : ((NUM_OUTPUTS > 7) ? 7 : NUM_OUTPUTS);

    (* async_reg = "true", altera_attribute = "-name SYNCHRONIZER_IDENTIFICATION FORCED_IF_ASYNCHRONOUS" *)
    reg [1:0] lock_sync = 2'b00;
    always @(posedge mgmt_clk or posedge mgmt_reset) begin
        if (mgmt_reset) lock_sync <= 2'b00;
        else            lock_sync <= {lock_sync[0], pll_locked};
    end
    wire locked_s = lock_sync[1];

    // Low-level 5-cycle HVIO Avalon-MM engine with mandatory inter-transaction idle gap.
    localparam [2:0] BUS_IDLE  = 3'd0,
                     BUS_WR    = 3'd1,
                     BUS_RD    = 3'd2,
                     BUS_GAP   = 3'd3,
                     BUS_RETRY = 3'd4;
    reg [23:0] retry_cnt = 24'd0;
    wire       rd_all_ones = ({core_avl_readdata, bus_rx_word[23:0]} == 32'hFFFF_FFFF);

    reg [2:0]  bus_state   = BUS_IDLE;
    reg [2:0]  bus_cyc     = 3'd0;
    reg [7:0]  bus_gap_cnt = 8'd0;
    reg [31:0] bus_tx_word = 32'd0;
    reg [31:0] bus_rx_word = 32'd0;
    reg        bus_done    = 1'b0;

    // Upper sequencer FSM
    localparam [4:0] FSM_WAIT_INIT_LOCK = 5'd0,
                     FSM_INIT_EN_WR     = 5'd1,
                     FSM_INIT_MN_RD     = 5'd2,
                     FSM_INIT_C_RD      = 5'd4,
                     FSM_READY          = 5'd5,
                     FSM_APPLY_START    = 5'd6,
                     FSM_APPLY_MN_WR    = 5'd7,
                     FSM_APPLY_C_LOOP   = 5'd9,
                     FSM_RECAL_EN_RD    = 5'd10,
                     FSM_RECAL_EN_WR    = 5'd11,
                     FSM_CAL_CLR_RD     = 5'd12,
                     FSM_CAL_CLR_WR     = 5'd13,
                     FSM_RST_RD         = 5'd14,
                     FSM_RST_SET_WR     = 5'd15,
                     FSM_RST_HOLD       = 5'd16,
                     FSM_RST_CLR_WR     = 5'd17,
                     FSM_CAL_REQ_RD     = 5'd18,
                     FSM_CAL_REQ_WR     = 5'd19,
                     FSM_WAIT_RELOCK    = 5'd20,
                     FSM_WR_ACK         = 5'd21,
                     FSM_APPLY_PRE      = 5'd22,
                     FSM_RECAL_DIS_RD   = 5'd23,
                     FSM_RECAL_DIS_WR   = 5'd24,
                     FSM_INIT_RETRY     = 5'd25,
                     FSM_DIAG           = 5'd26;

    reg [4:0]  fsm_state = FSM_WAIT_INIT_LOCK;
    reg [2:0]  c_idx     = 3'd0;
    reg [31:0] wait_cnt  = 32'd0;
    reg        saw_unlock = 1'b0;
    reg [31:0] lost_cnt  = 32'd0;            // cycles without a lock while ready
    reg        init_recal = RECAL_ON_INIT;   // the next init recalibrates
    reg        init_recal_active = 1'b0;

    // Management register shadow & pending updates
    reg        polling_mode = 1'b0;
    reg [31:0] pend_k       = 32'd0;
    reg [17:0] pend_n       = 18'd0;
    reg [17:0] pend_m       = 18'd0;
    reg [17:0] pend_c [0:6];
    reg        dirty_k      = 1'b0;
    reg        dirty_n      = 1'b0;
    reg        dirty_m      = 1'b0;
    reg [6:0]  dirty_c      = 7'd0;
    reg        need_recal   = 1'b0;

    // HVIO register shadows
    reg [31:0] shadow_mn    = 32'd0;
    reg [31:0] shadow_c [0:6];
    reg [31:0] rmw_word     = 32'd0;
    reg [31:0] rd_latch     = 32'd0;

    wire       start_write_hit = mgmt_write && (mgmt_address == 6'h02);
    wire       status_ready    = init_done && (fsm_state == FSM_READY);

    assign reconfig_busy = !status_ready;
    assign mgmt_waitrequest = start_write_hit &&
        ((fsm_state != FSM_WR_ACK) && (!polling_mode || !init_done || (fsm_state != FSM_READY)));

    wire [31:0] live_readdata = (mgmt_address == 6'h01) ? {31'd0, status_ready} :
                                (mgmt_address == 6'h00) ? {31'd0, polling_mode} :
                                (mgmt_address == 6'h07) ? pend_k : 32'd0;
    assign mgmt_readdata = mgmt_read ? live_readdata : rd_latch;

    integer i;
    integer lut_p;
    reg [17:0] lut_n;
    reg [17:0] lut_m;
    reg [6:0]  lut_cmask;
    reg [17:0] lut_c [0:6];
    reg        lut_cdiv_en;
    reg [15:0] lut_cdiv_num;
    reg [15:0] lut_cdiv_den;
    reg [3:0]  lut_idx;
    reg        lut_found_k;

    always @* begin
        lut_found_k  = 1'b0;
        lut_idx      = 4'd0;
        lut_n        = 18'd0;
        lut_m        = 18'd0;
        lut_cmask    = 7'd0;
        lut_cdiv_en  = 1'b0;
        lut_cdiv_num = 16'd0;
        lut_cdiv_den = 16'd1;
        for (lut_p = 0; lut_p < 7; lut_p = lut_p + 1) begin
            lut_c[lut_p] = 18'd0;
        end
        if (NUM_PROFILES > 0) begin
            for (lut_p = 0; lut_p < NUM_PROFILES; lut_p = lut_p + 1) begin
                if (!lut_found_k && (pend_k == PROFILE_K[32*lut_p +: 32])) begin
                    lut_found_k  = 1'b1;
                    lut_idx      = lut_p[3:0];
                    lut_n        = PROFILE_N[18*lut_p +: 18];
                    lut_m        = PROFILE_M[18*lut_p +: 18];
                    lut_cmask    = PROFILE_C_MASK[7*lut_p +: 7];
                    lut_cdiv_en  = PROFILE_CDIV_EN[lut_p];
                    lut_cdiv_num = PROFILE_CDIV_NUM[16*lut_p +: 16];
                    lut_cdiv_den = PROFILE_CDIV_DEN[16*lut_p +: 16];
                    lut_c[0]     = PROFILE_C[126*lut_p + 0*18 +: 18];
                    lut_c[1]     = PROFILE_C[126*lut_p + 1*18 +: 18];
                    lut_c[2]     = PROFILE_C[126*lut_p + 2*18 +: 18];
                    lut_c[3]     = PROFILE_C[126*lut_p + 3*18 +: 18];
                    lut_c[4]     = PROFILE_C[126*lut_p + 4*18 +: 18];
                    lut_c[5]     = PROFILE_C[126*lut_p + 5*18 +: 18];
                    lut_c[6]     = PROFILE_C[126*lut_p + 6*18 +: 18];
                end
            end
        end
    end

    // N and M change only when the divide value changes. The PLL's own words
    // can encode the same value differently from ours (a bypassed N=1, or a
    // different high/low split), and rewriting them costs a reset and a
    // recalibration, so the raw words are not compared.
    wire [8:0]  n_want        = cv_div(dirty_k && !dirty_n ? lut_n : pend_n);
    wire [8:0]  m_want        = cv_div(dirty_k && !dirty_m ? lut_m : pend_m);
    wire        n_will_change = (dirty_k || dirty_n) && (n_want != hvio_n_div(shadow_mn));
    wire        m_will_change = (dirty_k || dirty_m) && (m_want != hvio_m_div(shadow_mn));
    wire [31:0] next_m_part   = dirty_m ? pack_hvio_m(shadow_mn, pend_m) : shadow_mn;
    wire [31:0] next_mn_word  = dirty_n ? pack_hvio_n(next_m_part, pend_n) : next_m_part;
    wire [31:0] next_c_word   = pack_hvio_c(shadow_c[c_idx], pend_c[c_idx]);
    wire [31:0] rst_set_word  = rmw_word | 32'h0000_0004;
    wire [31:0] rst_clr_word  = rmw_word & ~(32'h0000_0004);

    // ---- SCRATCH: records the start and prints it. Nothing here drives the bridge but diag_idx.
    function [8:0] diag_byte;
        input [2:0] idx;
        case (idx)
            3'd0: diag_byte = BYTE_ENABLE_RW;
            3'd1: diag_byte = BYTE_MN_CNT;
            3'd2: diag_byte = BYTE_RECAL_EN;
            3'd3: diag_byte = BYTE_CAL_STAT;
            3'd4: diag_byte = BYTE_PLL_RST;
            default: diag_byte = BYTE_CAL_REQ;
        endcase
    endfunction
    function [7:0] hexc;
        input [3:0] n;
        hexc = (n < 4'd10) ? (8'h30 + {4'd0, n}) : (8'h57 + {4'd0, n});
    endfunction
    function [15:0] hex2;
        input [7:0] b;
        hex2 = {hexc(b[7:4]), hexc(b[3:0])};
    endfunction
    function [63:0] hex8;
        input [31:0] w;
        hex8 = {hex2(w[31:24]), hex2(w[23:16]), hex2(w[15:8]), hex2(w[7:0])};
    endfunction
    reg [31:0] diag_t = 32'd0;       // CLK_50M periods since configuration
    reg [31:0] diag_ref = 32'd0;     // when the reference was first good
    reg [31:0] diag_ready = 32'd0;   // when the interface first read a real word
    reg [31:0] diag_req = 32'd0;     // when the last recalibration was requested
    reg [31:0] diag_lock = 32'd0;    // when it was seen locked
    reg [7:0]  diag_tries = 8'd0;    // recalibrations requested
    reg [15:0] diag_ones = 16'd0;    // reads of all ones
    reg [7:0]  diag_rises = 8'd0;    // rising edges of the lock
    reg [7:0]  diag_falls = 8'd0;    // falling edges of the lock after init_done
    reg        diag_failed = 1'b0;
    reg        diag_locked_d = 1'b0;
    reg [2:0]  diag_idx = 3'd0;
    reg [191:0] diag_bad = 192'd0, diag_good = 192'd0;
    always @(posedge mgmt_clk) begin
        diag_t <= diag_t + 32'd1;
        diag_locked_d <= locked_s;
        if (ref_ready && (diag_ref == 32'd0)) diag_ref <= diag_t;
        if (locked_s && !diag_locked_d && (diag_rises != 8'hFF)) diag_rises <= diag_rises + 8'd1;
        if (!locked_s && diag_locked_d && init_done && (diag_falls != 8'hFF)) diag_falls <= diag_falls + 8'd1;
        if ((bus_state == BUS_RD) && (bus_cyc == 3'd4) && rd_all_ones && (diag_ones != 16'hFFFF)) diag_ones <= diag_ones + 16'd1;
        if ((fsm_state == FSM_INIT_MN_RD) && bus_done && (bus_rx_word != 32'hFFFF_FFFF) && (diag_ready == 32'd0)) diag_ready <= diag_t;
        if ((fsm_state == FSM_CAL_REQ_WR) && bus_done) begin
            diag_req <= diag_t;
            if (diag_tries != 8'hFF) diag_tries <= diag_tries + 8'd1;
        end
        if (fsm_state == FSM_WAIT_RELOCK) begin
            diag_lock <= diag_t;
            diag_idx  <= 3'd0;
        end
        if ((fsm_state == FSM_DIAG) && bus_done) begin
            if (!lock_timeout) diag_good <= {diag_good[159:0], bus_rx_word};
            else if (!diag_failed) diag_bad <= {diag_bad[159:0], bus_rx_word};
            diag_idx <= diag_idx + 3'd1;
            if ((diag_idx == 3'd5) && lock_timeout) diag_failed <= 1'b1;
        end
    end
    // 61 + 57 + 57 characters, which the shell's 256-byte FIFO holds: a quarter of a second after the lock, and once more later.
    localparam integer DIAG_CHARS = 175;
    wire [8*DIAG_CHARS-1:0] diag_text = {
        "P1 a", hex2(diag_tries), " c", hex8(diag_ref), " r", hex8(diag_ready), " q", hex8(diag_req), " l", hex8(diag_lock),
        " o", hex2(diag_ones[15:8]), hex2(diag_ones[7:0]), " u", hex2(diag_rises), " f", hex2(diag_falls), 8'h0A,
        "P2 ", hex8(diag_bad[191:160]), " ", hex8(diag_bad[159:128]), " ", hex8(diag_bad[127:96]), " ", hex8(diag_bad[95:64]), " ", hex8(diag_bad[63:32]), " ", hex8(diag_bad[31:0]), 8'h0A,
        "P3 ", hex8(diag_good[191:160]), " ", hex8(diag_good[159:128]), " ", hex8(diag_good[127:96]), " ", hex8(diag_good[95:64]), " ", hex8(diag_good[63:32]), " ", hex8(diag_good[31:0]), 8'h0A};
    reg [8*DIAG_CHARS-1:0] diag_shift = {8*DIAG_CHARS{1'b0}};
    reg [25:0] diag_age = 26'd0;     // since init_done
    reg [8:0]  diag_baud = 9'd0;
    reg [3:0]  diag_bit = 4'd0;      // 0 idle, 1 start, 2..9 data, 10 stop
    reg [7:0]  diag_left = 8'd0;
    always @(posedge mgmt_clk) begin
        if (!init_done) diag_age <= 26'd0;
        else if (diag_age != 26'd50000001) diag_age <= diag_age + 26'd1;
        if (diag_baud != 9'd0) diag_baud <= diag_baud - 9'd1;
        else if (diag_bit != 4'd0) begin
            diag_baud <= 9'd433;
            diag_txd  <= (diag_bit == 4'd1) ? 1'b0 : (diag_bit == 4'd10) ? 1'b1 : diag_shift[8*DIAG_CHARS-8 + (diag_bit - 4'd2)];
            if (diag_bit == 4'd10) begin
                diag_bit   <= 4'd0;
                diag_shift <= {diag_shift[8*DIAG_CHARS-9:0], 8'd0};
                diag_left  <= diag_left - 8'd1;
            end else diag_bit <= diag_bit + 4'd1;
        end else if (diag_left != 8'd0) diag_bit <= 4'd1;
        else if ((diag_age == DIAG_AT) || (diag_age == 26'd50000000)) begin
            diag_shift <= diag_text;
            diag_left  <= DIAG_CHARS[7:0];
        end
    end

    always @(posedge mgmt_clk or posedge mgmt_reset) begin
        if (mgmt_reset) begin
            core_avl_address   <= 9'd0;
            core_avl_read      <= 1'b0;
            core_avl_write     <= 1'b0;
            core_avl_writedata <= 8'd0;
            bus_state          <= BUS_IDLE;
            bus_cyc            <= 3'd0;
            bus_gap_cnt        <= 8'd0;
            bus_tx_word        <= 32'd0;
            bus_rx_word        <= 32'd0;
            bus_done           <= 1'b0;

            fsm_state          <= FSM_WAIT_INIT_LOCK;
            c_idx              <= 3'd0;
            wait_cnt           <= 32'd0;
            saw_unlock         <= 1'b0;
            lost_cnt           <= 32'd0;
            init_recal         <= RECAL_ON_INIT;
            init_recal_active  <= 1'b0;

            polling_mode       <= 1'b0;
            pend_k             <= 32'd0;
            pend_n             <= 18'd0;
            pend_m             <= 18'd0;
            dirty_k            <= 1'b0;
            dirty_n            <= 1'b0;
            dirty_m            <= 1'b0;
            dirty_c            <= 7'd0;
            need_recal         <= 1'b0;

            shadow_mn          <= 32'd0;
            rmw_word           <= 32'd0;
            rd_latch           <= 32'd0;

            init_done          <= 1'b0;
            active_profile     <= 4'd0;
            cdiv_enable        <= 1'b0;
            cdiv_pulse_num     <= 16'd0;
            cdiv_pulse_den     <= 16'd1;
            reconfig_count     <= 16'd0;
            unmapped_k         <= 1'b0;
            lock_timeout       <= 1'b0;

            for (i = 0; i < 7; i = i + 1) begin
                pend_c[i]   <= 18'd0;
                shadow_c[i] <= 32'd0;
            end
        end else begin
            bus_done <= 1'b0;

            if (mgmt_read) begin
                rd_latch <= live_readdata;
            end

            // Capture configuration register writes while ready
            if (mgmt_write && !mgmt_waitrequest) begin
                case (mgmt_address)
                    6'h00: polling_mode <= mgmt_writedata[0];
                    6'h03: begin
                        pend_n  <= mgmt_writedata[17:0];
                        dirty_n <= 1'b1;
                    end
                    6'h04: begin
                        pend_m  <= mgmt_writedata[17:0];
                        dirty_m <= 1'b1;
                    end
                    6'h05: begin
                        if (mgmt_writedata[22:18] < 5'd7) begin
                            pend_c[mgmt_writedata[20:18]]  <= mgmt_writedata[17:0];
                            dirty_c[mgmt_writedata[20:18]] <= 1'b1;
                        end
                    end
                    6'h07: begin
                        pend_k  <= mgmt_writedata;
                        dirty_k <= 1'b1;
                    end
                    default: begin
                        // 0x02 (Start) and 0x08/0x09 (BW/CP no-ops) handled below or accepted cleanly
                    end
                endcase
            end

            // Low-level 5-cycle HVIO Avalon-MM engine
            case (bus_state)
                BUS_WR: begin
                    if (bus_cyc < 3'd4) begin
                        bus_cyc <= bus_cyc + 3'd1;
                        case (bus_cyc)
                            3'd0: core_avl_writedata <= bus_tx_word[15:8];
                            3'd1: core_avl_writedata <= bus_tx_word[23:16];
                            3'd2: core_avl_writedata <= bus_tx_word[31:24];
                            default: core_avl_writedata <= 8'h00;
                        endcase
                    end else begin
                        core_avl_write     <= 1'b0;
                        core_avl_writedata <= 8'h00;
                        bus_gap_cnt        <= 8'd0;
                        bus_state          <= BUS_GAP;
                    end
                end

                BUS_RD: begin
                    case (bus_cyc)
                        3'd1: bus_rx_word[7:0]   <= core_avl_readdata;
                        3'd2: bus_rx_word[15:8]  <= core_avl_readdata;
                        3'd3: bus_rx_word[23:16] <= core_avl_readdata;
                        3'd4: bus_rx_word[31:24] <= core_avl_readdata;
                        default: ;
                    endcase
                    if (bus_cyc < 3'd4) begin
                        bus_cyc <= bus_cyc + 3'd1;
                    end else if (rd_all_ones && (fsm_state != FSM_INIT_MN_RD)) begin
                        core_avl_read <= 1'b0;
                        retry_cnt     <= 24'd0;
                        bus_state     <= BUS_RETRY;
                    end else begin
                        core_avl_read <= 1'b0;
                        bus_gap_cnt   <= 8'd0;
                        bus_state     <= BUS_GAP;
                    end
                end

                BUS_RETRY: begin
                    if ({8'd0, retry_cnt} >= READY_RETRY_CYCLES - 1) begin
                        core_avl_read <= 1'b1;
                        bus_rx_word   <= 32'd0;
                        bus_cyc       <= 3'd0;
                        bus_state     <= BUS_RD;
                    end else begin
                        retry_cnt <= retry_cnt + 24'd1;
                    end
                end

                BUS_GAP: begin
                    if (bus_gap_cnt >= BUS_GAP_CYC[7:0] - 8'd1) begin
                        bus_state <= BUS_IDLE;
                        bus_done  <= 1'b1;
                    end else begin
                        bus_gap_cnt <= bus_gap_cnt + 8'd1;
                    end
                end

                default: ;
            endcase

            if ((fsm_state != FSM_READY) || locked_s) lost_cnt <= 32'd0;
            else                                      lost_cnt <= lost_cnt + 32'd1;

            // Upper reconfiguration sequencer
            case (fsm_state)
                FSM_WAIT_INIT_LOCK: begin
                    if ((init_recal ? ref_ready : locked_s) && (bus_state == BUS_IDLE) && !bus_done) begin
                        core_avl_address <= hvio_addr(BYTE_MN_CNT);
                        core_avl_read    <= 1'b1;
                        core_avl_write   <= 1'b0;
                        bus_rx_word      <= 32'd0;
                        bus_cyc          <= 3'd0;
                        bus_state        <= BUS_RD;
                        fsm_state        <= FSM_INIT_MN_RD;
                    end
                end

                FSM_INIT_MN_RD: begin
                    if (bus_done && (bus_rx_word == 32'hFFFF_FFFF)) begin
                        wait_cnt  <= 32'd0;
                        fsm_state <= FSM_INIT_RETRY;
                    end else if (bus_done) begin
                        shadow_mn          <= bus_rx_word;
                        core_avl_address   <= hvio_addr(BYTE_ENABLE_RW);
                        core_avl_write     <= 1'b1;
                        core_avl_read      <= 1'b0;
                        core_avl_writedata <= 8'h01;
                        bus_tx_word        <= 32'h0000_0001;
                        bus_cyc            <= 3'd0;
                        bus_state          <= BUS_WR;
                        fsm_state          <= FSM_INIT_EN_WR;
                    end
                end

                FSM_INIT_EN_WR: begin
                    if (bus_done) begin
                        c_idx            <= 3'd0;
                        core_avl_address <= hvio_addr(BYTE_C0_CNT);
                        core_avl_read    <= 1'b1;
                        core_avl_write   <= 1'b0;
                        bus_rx_word      <= 32'd0;
                        bus_cyc          <= 3'd0;
                        bus_state        <= BUS_RD;
                        fsm_state        <= FSM_INIT_C_RD;
                    end
                end

                FSM_INIT_C_RD: begin
                    if (bus_done) begin
                        shadow_c[c_idx] <= bus_rx_word;
                        if ({29'd0, c_idx} + 32'd1 < EFF_OUTPUTS) begin
                            c_idx            <= c_idx + 3'd1;
                            core_avl_address <= hvio_addr(BYTE_C0_CNT + (({6'd0, c_idx} + 9'd1) << 2));
                            core_avl_read    <= 1'b1;
                            core_avl_write   <= 1'b0;
                            bus_rx_word      <= 32'd0;
                            bus_cyc          <= 3'd0;
                            bus_state        <= BUS_RD;
                        end else if (init_recal) begin
                            init_recal_active <= 1'b1;
                            need_recal        <= 1'b1;
                            fsm_state         <= FSM_CAL_CLR_RD;
                        end else begin
                            init_done <= 1'b1;
                            fsm_state <= FSM_READY;
                        end
                    end
                end

                FSM_READY: begin
                    if (start_write_hit) begin
                        fsm_state <= FSM_APPLY_START;
                    end else if (RECAL_ON_INIT && !ref_ready && (bus_state == BUS_IDLE) && !bus_done) begin
                        init_done <= 1'b0;
                        fsm_state <= FSM_WAIT_INIT_LOCK;
                    end else if (lost_cnt >= LOCK_TIMEOUT_CYCLES) begin
                        lock_timeout <= 1'b1;
                        init_done    <= 1'b0;
                        init_recal   <= 1'b1;
                        fsm_state    <= FSM_WAIT_INIT_LOCK;
                    end
                end

                FSM_APPLY_START: begin
                    if (dirty_k && !lut_found_k) begin
                        unmapped_k <= 1'b1;
                        dirty_k    <= 1'b0;
                        dirty_n    <= 1'b0;
                        dirty_m    <= 1'b0;
                        dirty_c    <= 7'd0;
                        fsm_state  <= polling_mode ? FSM_READY : FSM_WR_ACK;
                    end else begin
                        if (dirty_k && lut_found_k) begin
                            unmapped_k     <= 1'b0;
                            active_profile <= lut_idx;
                            cdiv_enable    <= lut_cdiv_en;
                            cdiv_pulse_num <= lut_cdiv_num;
                            cdiv_pulse_den <= lut_cdiv_den;
                            if (!dirty_n) begin
                                pend_n <= lut_n;
                            end
                            if (!dirty_m) begin
                                pend_m <= lut_m;
                            end
                            dirty_n <= n_will_change;
                            dirty_m <= m_will_change;
                            for (i = 0; i < 7; i = i + 1) begin
                                if (!dirty_c[i] && lut_cmask[i]) begin
                                    pend_c[i]  <= lut_c[i];
                                    dirty_c[i] <= (pack_hvio_c(shadow_c[i], lut_c[i]) != shadow_c[i]);
                                end
                            end
                            need_recal <= n_will_change || m_will_change;
                        end else begin
                            dirty_n    <= n_will_change;
                            dirty_m    <= m_will_change;
                            need_recal <= n_will_change || m_will_change;
                        end
                        dirty_k        <= 1'b0;
                        c_idx          <= 3'd0;
                        reconfig_count <= reconfig_count + 16'd1;
                        fsm_state      <= FSM_APPLY_PRE;
                    end
                end

                FSM_INIT_RETRY: begin
                    if (RECAL_ON_INIT && !ref_ready) begin
                        wait_cnt  <= 32'd0;
                        fsm_state <= FSM_WAIT_INIT_LOCK;
                    end else if (wait_cnt >= READY_RETRY_CYCLES) begin
                        fsm_state <= FSM_WAIT_INIT_LOCK;
                    end else begin
                        wait_cnt <= wait_cnt + 32'd1;
                    end
                end

                FSM_APPLY_PRE: begin
                    fsm_state <= need_recal ? FSM_CAL_CLR_RD : FSM_APPLY_MN_WR;
                end

                FSM_APPLY_MN_WR: begin
                    if ((bus_state == BUS_IDLE) && !bus_done) begin
                        if (dirty_n || dirty_m) begin
                            shadow_mn          <= next_mn_word;
                            dirty_n            <= 1'b0;
                            dirty_m            <= 1'b0;
                            core_avl_address   <= hvio_addr(BYTE_MN_CNT);
                            core_avl_write     <= 1'b1;
                            core_avl_read      <= 1'b0;
                            core_avl_writedata <= next_mn_word[7:0];
                            bus_tx_word        <= next_mn_word;
                            bus_cyc            <= 3'd0;
                            bus_state          <= BUS_WR;
                        end else begin
                            c_idx     <= 3'd0;
                            fsm_state <= FSM_APPLY_C_LOOP;
                        end
                    end else if (bus_done) begin
                        c_idx     <= 3'd0;
                        fsm_state <= FSM_APPLY_C_LOOP;
                    end
                end

                FSM_APPLY_C_LOOP: begin
                    if (bus_done) begin
                        if (c_idx < 3'd6) begin
                            c_idx <= c_idx + 3'd1;
                        end else begin
                            fsm_state <= need_recal ? FSM_RST_RD : (polling_mode ? FSM_READY : FSM_WR_ACK);
                        end
                    end else if (bus_state == BUS_IDLE) begin
                        if (dirty_c[c_idx]) begin
                            shadow_c[c_idx]    <= next_c_word;
                            dirty_c[c_idx]     <= 1'b0;
                            core_avl_address   <= hvio_addr(BYTE_C0_CNT + ({6'd0, c_idx} << 2));
                            core_avl_write     <= 1'b1;
                            core_avl_read      <= 1'b0;
                            core_avl_writedata <= next_c_word[7:0];
                            bus_tx_word        <= next_c_word;
                            bus_cyc            <= 3'd0;
                            bus_state          <= BUS_WR;
                        end else if (c_idx < 3'd6) begin
                            c_idx <= c_idx + 3'd1;
                        end else begin
                            fsm_state <= need_recal ? FSM_RST_RD : (polling_mode ? FSM_READY : FSM_WR_ACK);
                        end
                    end
                end

                FSM_RECAL_EN_RD: begin
                    if ((bus_state == BUS_IDLE) && !bus_done) begin
                        core_avl_address <= hvio_addr(BYTE_RECAL_EN);
                        core_avl_read    <= 1'b1;
                        core_avl_write   <= 1'b0;
                        bus_rx_word      <= 32'd0;
                        bus_cyc          <= 3'd0;
                        bus_state        <= BUS_RD;
                    end else if (bus_done) begin
                        rmw_word  <= bus_rx_word | 32'h0000_4000; // bit[14] = 1
                        fsm_state <= FSM_RECAL_EN_WR;
                    end
                end

                FSM_RECAL_EN_WR: begin
                    if ((bus_state == BUS_IDLE) && !bus_done) begin
                        core_avl_address   <= hvio_addr(BYTE_RECAL_EN);
                        core_avl_write     <= 1'b1;
                        core_avl_read      <= 1'b0;
                        core_avl_writedata <= rmw_word[7:0];
                        bus_tx_word        <= rmw_word;
                        bus_cyc            <= 3'd0;
                        bus_state          <= BUS_WR;
                    end else if (bus_done) begin
                        fsm_state <= FSM_CAL_REQ_RD;
                    end
                end

                FSM_CAL_CLR_RD: begin
                    if ((bus_state == BUS_IDLE) && !bus_done) begin
                        core_avl_address <= hvio_addr(BYTE_CAL_STAT);
                        core_avl_read    <= 1'b1;
                        core_avl_write   <= 1'b0;
                        bus_rx_word      <= 32'd0;
                        bus_cyc          <= 3'd0;
                        bus_state        <= BUS_RD;
                    end else if (bus_done) begin
                        rmw_word  <= bus_rx_word & ~(32'h0020_0080); // clear bits [21] and [7]
                        fsm_state <= FSM_CAL_CLR_WR;
                    end
                end

                FSM_CAL_CLR_WR: begin
                    if ((bus_state == BUS_IDLE) && !bus_done) begin
                        core_avl_address   <= hvio_addr(BYTE_CAL_STAT);
                        core_avl_write     <= 1'b1;
                        core_avl_read      <= 1'b0;
                        core_avl_writedata <= rmw_word[7:0];
                        bus_tx_word        <= rmw_word;
                        bus_cyc            <= 3'd0;
                        bus_state          <= BUS_WR;
                    end else if (bus_done) begin
                        fsm_state <= init_recal_active ? FSM_RST_RD : FSM_APPLY_MN_WR;
                    end
                end

                FSM_RST_RD: begin
                    if ((bus_state == BUS_IDLE) && !bus_done) begin
                        core_avl_address <= hvio_addr(BYTE_PLL_RST);
                        core_avl_read    <= 1'b1;
                        core_avl_write   <= 1'b0;
                        bus_rx_word      <= 32'd0;
                        bus_cyc          <= 3'd0;
                        bus_state        <= BUS_RD;
                    end else if (bus_done) begin
                        rmw_word  <= bus_rx_word;
                        fsm_state <= FSM_RST_SET_WR;
                    end
                end

                FSM_RST_SET_WR: begin
                    if ((bus_state == BUS_IDLE) && !bus_done) begin
                        core_avl_address   <= hvio_addr(BYTE_PLL_RST);
                        core_avl_write     <= 1'b1;
                        core_avl_read      <= 1'b0;
                        core_avl_writedata <= rst_set_word[7:0];
                        bus_tx_word        <= rst_set_word;
                        bus_cyc            <= 3'd0;
                        bus_state          <= BUS_WR;
                    end else if (bus_done) begin
                        wait_cnt  <= 32'd0;
                        fsm_state <= FSM_RST_HOLD;
                    end
                end

                FSM_RST_HOLD: begin
                    if (wait_cnt >= RST_PULSE_CYCLES) begin
                        fsm_state <= FSM_RST_CLR_WR;
                    end else begin
                        wait_cnt <= wait_cnt + 32'd1;
                    end
                end

                FSM_RST_CLR_WR: begin
                    if ((bus_state == BUS_IDLE) && !bus_done) begin
                        core_avl_address   <= hvio_addr(BYTE_PLL_RST);
                        core_avl_write     <= 1'b1;
                        core_avl_read      <= 1'b0;
                        core_avl_writedata <= rst_clr_word[7:0];
                        bus_tx_word        <= rst_clr_word;
                        bus_cyc            <= 3'd0;
                        bus_state          <= BUS_WR;
                    end else if (bus_done) begin
                        fsm_state <= FSM_RECAL_EN_RD;
                    end
                end

                FSM_CAL_REQ_RD: begin
                    if ((bus_state == BUS_IDLE) && !bus_done) begin
                        core_avl_address <= hvio_addr(BYTE_CAL_REQ);
                        core_avl_read    <= 1'b1;
                        core_avl_write   <= 1'b0;
                        bus_rx_word      <= 32'd0;
                        bus_cyc          <= 3'd0;
                        bus_state        <= BUS_RD;
                    end else if (bus_done) begin
                        rmw_word  <= bus_rx_word | 32'h0000_0800; // bit[11] = 1
                        fsm_state <= FSM_CAL_REQ_WR;
                    end
                end

                FSM_CAL_REQ_WR: begin
                    if ((bus_state == BUS_IDLE) && !bus_done) begin
                        core_avl_address   <= hvio_addr(BYTE_CAL_REQ);
                        core_avl_write     <= 1'b1;
                        core_avl_read      <= 1'b0;
                        core_avl_writedata <= rmw_word[7:0];
                        bus_tx_word        <= rmw_word;
                        bus_cyc            <= 3'd0;
                        bus_state          <= BUS_WR;
                    end else if (bus_done) begin
                        wait_cnt   <= 32'd0;
                        saw_unlock <= 1'b0;
                        fsm_state  <= FSM_WAIT_RELOCK;
                    end
                end

                FSM_WAIT_RELOCK: begin
                    if (!locked_s) begin
                        saw_unlock <= 1'b1;
                    end
                    if ((wait_cnt >= 32'd4) && locked_s && (saw_unlock || (wait_cnt >= 32'd16))) begin
                        lock_timeout <= 1'b0;
                        need_recal   <= 1'b0;
                        fsm_state    <= FSM_DIAG;
                    end else if (wait_cnt >= LOCK_TIMEOUT_CYCLES) begin
                        lock_timeout <= 1'b1;
                        need_recal   <= 1'b0;
                        fsm_state    <= FSM_DIAG;
                    end else begin
                        wait_cnt <= wait_cnt + 32'd1;
                    end
                end

                FSM_DIAG: begin
                    if ((bus_state == BUS_IDLE) && !bus_done) begin
                        core_avl_address <= hvio_addr(diag_byte(diag_idx));
                        core_avl_read    <= 1'b1;
                        core_avl_write   <= 1'b0;
                        bus_rx_word      <= 32'd0;
                        bus_cyc          <= 3'd0;
                        bus_state        <= BUS_RD;
                    end else if (bus_done) begin
                        if (diag_idx == 3'd5) fsm_state <= FSM_RECAL_DIS_RD;
                    end
                end

                FSM_RECAL_DIS_RD: begin
                    if ((bus_state == BUS_IDLE) && !bus_done) begin
                        core_avl_address <= hvio_addr(BYTE_RECAL_EN);
                        core_avl_read    <= 1'b1;
                        core_avl_write   <= 1'b0;
                        bus_rx_word      <= 32'd0;
                        bus_cyc          <= 3'd0;
                        bus_state        <= BUS_RD;
                    end else if (bus_done) begin
                        rmw_word  <= bus_rx_word & ~(32'h0000_4000); // bit[14] = 0
                        fsm_state <= FSM_RECAL_DIS_WR;
                    end
                end

                FSM_RECAL_DIS_WR: begin
                    if ((bus_state == BUS_IDLE) && !bus_done) begin
                        core_avl_address   <= hvio_addr(BYTE_RECAL_EN);
                        core_avl_write     <= 1'b1;
                        core_avl_read      <= 1'b0;
                        core_avl_writedata <= rmw_word[7:0];
                        bus_tx_word        <= rmw_word;
                        bus_cyc            <= 3'd0;
                        bus_state          <= BUS_WR;
                    end else if (bus_done) begin
                        init_recal_active <= 1'b0;
                        if (lock_timeout) begin
                            // No lock: once more from the init. A core that waits
                            // on its start write gets its answer after the lock.
                            init_done  <= 1'b0;
                            init_recal <= 1'b1;
                            wait_cnt   <= 32'd0;
                            fsm_state  <= FSM_INIT_RETRY;
                        end else if (init_recal_active) begin
                            init_done <= 1'b1;
                            fsm_state <= FSM_READY;
                        end else begin
                            fsm_state <= polling_mode ? FSM_READY : FSM_WR_ACK;
                        end
                    end
                end

                FSM_WR_ACK: begin
                    fsm_state <= FSM_READY;
                end

                default: fsm_state <= FSM_READY;
            endcase
        end
    end
endmodule
