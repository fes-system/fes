// SPDX-License-Identifier: GPL-3.0-or-later
// FES 68000: cycle-accurate MC68000 with the original external bus.
//
// Written from Motorola's manuals and from the published bus behaviour of the
// part. No RTL or microcode from another core is used.
//
// One clock, two enables: clk_en_p marks the rising edges of the CPU clock and
// clk_en_n the falling edges. They must alternate and never coincide; any
// spacing from one clk upwards works (see ADDR_REG). Bus states S0, S2, S4, S6 start at
// clk_en_p and S1, S3, S5, S7 at clk_en_n. Outputs are registered; FC follows
// the start of S0 by one clk. Inputs have to be synchronous to clk.
//
// There are no internal tristates. bus_oe is low while the CPU has released
// the bus (address, FC, strobes, R/W and data); it stays high when HALT stops
// the CPU. reset_out and halt_out are active high and mean "pull the open
// drain line low".
//
// ADDR_REG = 1 gives the address unit three clks instead of one, for a clk too
// fast to look up the step and add the address in one period. The pins do not
// change, but there have to be at least two clks without an enable between two
// enables.
module m68000
    import m68000_pkg::*;
#(
    parameter integer ADDR_REG = 0
) (
    input  logic        clk,
    input  logic        rst,            // synchronous power-on reset
    input  logic        clk_en_p,
    input  logic        clk_en_n,

    output logic [23:1] addr,
    output logic        as_n,
    output logic        uds_n,
    output logic        lds_n,
    output logic        rw,             // 1 = read
    input  logic [15:0] data_in,
    output logic [15:0] data_out,
    output logic        data_oe,
    output logic [2:0]  fc,
    input  logic        dtack_n,
    input  logic        berr_n,
    input  logic        vpa_n,
    output logic        vma_n,
    output logic        e,
    input  logic [2:0]  ipl_n,
    input  logic        br_n,
    output logic        bg_n,
    input  logic        bgack_n,
    input  logic        reset_in_n,     // both low resets the processor
    input  logic        halt_in_n,
    output logic        reset_out,      // RESET instruction
    output logic        halt_out,       // double bus fault
    output logic        bus_oe
);
    // ================================================================ state
    uaddr_t      upc;
    ustep_t      u, u_q;                // u_q: one clk later
    dec_t        dec, dec_next;

    // Index 0-7 D0-D7, 8-14 A0-A6, 15 USP, 16 SSP. Split by byte lane so that
    // a tool can put it in LUT RAM.
    logic [15:0] rf_h [0:16];
    logic [7:0]  rf_m [0:16];
    logic [7:0]  rf_l [0:16];

    logic        sr_t, sr_s;
    logic [2:0]  sr_i;
    logic [4:0]  ccr;                   // X N Z V C
    logic [31:0] ea;                    // address temporary
    logic [31:0] m, i;                  // operand temporaries
    logic [31:0] pc;                    // next word to prefetch
    logic [31:0] pc2;                   // address of the word in irc
    logic [31:0] pc4;                   // address of the word in irn
    logic [31:0] fpc;                   // PC for frames and return addresses
    logic [15:0] irc;                   // prefetched word
    logic [15:0] irn;                   // next opcode
    logic [15:0] ir;                    // opcode being executed

    logic [7:0]  vec;
    logic [15:0] srs;                   // SR for the exception frame
    logic        trace;                 // trace exception due after this instruction
    logic        group0;                // reset, bus or address error in progress
    logic        in_exc;                // group 0 or 1 exception in progress
    logic        in_reset;
    logic        stopped;
    logic [31:0] fault_a;
    logic [15:0] fault_ir, fault_sw;
    logic [2:0]  ilvl;                  // level being acknowledged

    logic [5:0]  cnt;                   // shift or reset counter
    logic        sh_x, sh_v, sh_c;

    wire  [15:0] sr = {sr_t, 1'b0, sr_s, 2'b00, sr_i, 3'b000, ccr};

    // ================================================================ reset
    logic [1:0] rst_pins;
    logic       cpu_rst;
    always_ff @(posedge clk) begin
        if (rst) begin
            rst_pins <= 2'b11;
            cpu_rst  <= 1'b1;
        end else begin
            if (clk_en_n) rst_pins <= {rst_pins[0], !reset_in_n && !halt_in_n};
            cpu_rst <= &rst_pins;
        end
    end

    // =============================================================== decode
    // A step takes four enables or more. What it works on changes at the end of
    // the step before, irn and fpc at its first enable, and results are used from
    // the third enable on, the flags and the next step from the fourth. That
    // leaves clocks for the registers below (u_q, dec_next, au_q, base_q, alu_a to
    // alu_f, cond, target and those of the multiplier) at any enable spacing; they
    // do not delay anything. Only what the first enable takes needs u itself.
    dec_t dec_irn;
    m68000_ucode  ucode  (.upc(upc), .u(u));
    m68000_decode decode (.ir(irn), .d(dec_irn));
    always_ff @(posedge clk) begin
        u_q      <= u;
        dec_next <= dec_irn;
    end

    wire [2:0] rx = ir[11:9];
    wire [2:0] ry = ir[2:0];

    // physical register: A7 is USP or SSP
    function automatic logic [4:0] preg(input logic an, input logic [2:0] n, input logic s);
        preg = (an && n == 3'd7 && s) ? 5'd16 : {1'b0, an, n};
    endfunction

    // ================================================================ MOVEM
    // The mask is in i. The lowest set bit is the next register; for -(An) the
    // mask is stored in reverse order.
    logic [3:0] mm_bit;
    always_comb begin
        mm_bit = 4'd0;
        for (int n = 15; n >= 0; n--)
            if (i[n]) mm_bit = 4'(n);
    end
    wire [3:0]  mm_reg   = dec.predec ? ~mm_bit : mm_bit;
    wire [15:0] mm_after = i[15:0] & (i[15:0] - 16'd1);
    wire        mm_empty = (u_q.i == TL_IRC ? irc : i[15:0]) == 16'd0;

    // ======================================================== register read
    logic [4:0] ra_a, ra_b, ra_c;
    always_comb begin
        case (dec.as)
        AS_RX:    ra_a = preg(dec.rxa, rx, sr_s);
        AS_MOVEM: ra_a = preg(mm_reg[3], mm_reg[2:0], sr_s);
        AS_USP:   ra_a = 5'd15;
        default:  ra_a = preg(dec.rya, ry, sr_s);
        endcase

        // The index register uses port B: port A waits for the MOVEM mask.
        ra_b = (dec.bs == BS_RX) ? preg(dec.rxa, rx, sr_s) : preg(dec.rya, ry, sr_s);
        if (u.off == AO_XN) ra_b = preg(irc[15], irc[14:12], sr_s);

        case (u.base)
        AB_AX:   ra_c = preg(1'b1, rx, sr_s);
        AB_SP:   ra_c = preg(1'b1, 3'd7, sr_s);
        AB_SSP:  ra_c = 5'd16;
        default: ra_c = preg(1'b1, ry, sr_s);
        endcase
    end
    wire [31:0] rd_a = {rf_h[ra_a], rf_m[ra_a], rf_l[ra_a]};
    wire [31:0] rd_b = {rf_h[ra_b], rf_m[ra_b], rf_l[ra_b]};
    wire [31:0] rd_c = {rf_h[ra_c], rf_m[ra_c], rf_l[ra_c]};

    // ========================================================= address unit
    // With ADDR_REG the operands are registered, and so is the sum.
    logic [31:0] au_base_d, au_off_d, au_base_r, au_off_r;
    logic [31:0] au_base, au_off, au, baddr, baddr_q, s_addr;
    ustep_t      ua;                                    // the step the sum is for
    logic [31:0] au_q, base_q;                          // for the end of the step
    logic [31:0] inc;
    always_comb begin
        case (dec.size)
        SZ_B:    inc = ((u.base == AB_AX ? rx : ry) == 3'd7) ? 32'd2 : 32'd1;
        SZ_W:    inc = 32'd2;
        default: inc = 32'd4;
        endcase

        case (u.base)
        AB_EA:    au_base_d = ea;
        AB_PCREL: au_base_d = dec.pcrel ? pc2 : rd_c;
        AB_PC2:   au_base_d = pc2;
        AB_FPC:   au_base_d = fpc;
        AB_ZERO:  au_base_d = 32'd0;
        AB_ABSL:  au_base_d = {ea[31:16], irc};
        AB_VEC:   au_base_d = {22'd0, vec, 2'b00};
        default:  au_base_d = rd_c;
        endcase

        case (u.off)
        AO_P2:   au_off_d = 32'd2;
        AO_M2:   au_off_d = -32'd2;
        AO_P4:   au_off_d = 32'd4;
        AO_M4:   au_off_d = -32'd4;
        AO_PINC: au_off_d = inc;
        AO_MINC: au_off_d = -inc;
        AO_D16:  au_off_d = {{16{irc[15]}}, irc};
        AO_D8:   au_off_d = {{24{irc[7]}}, irc[7:0]};
        AO_XN:   au_off_d = irc[11] ? rd_b : {{16{rd_b[15]}}, rd_b[15:0]};
        AO_BRA:  au_off_d = (ir[7:0] == 8'd0) ? {{16{irc[15]}}, irc} : {{24{ir[7]}}, ir[7:0]};
        AO_I:    au_off_d = i;
        default: au_off_d = 32'd0;
        endcase
    end
    assign ua      = (ADDR_REG != 0) ? u_q       : u;
    assign au_base = (ADDR_REG != 0) ? au_base_r : au_base_d;
    assign au_off  = (ADDR_REG != 0) ? au_off_r  : au_off_d;
    always_comb begin
        au = au_base + au_off;

        case (ua.bus)
        B_FETCH: baddr = pc;
        B_IACK:  baddr = {28'hFFFFFFF, ilvl, 1'b0};
        default: baddr = ua.auaddr ? au : au_base;
        endcase
    end
    always_ff @(posedge clk) begin
        au_base_r <= au_base_d;
        au_off_r  <= au_off_d;
        au_q    <= au;
        base_q  <= au_base;
        baddr_q <= baddr;
    end
    assign s_addr = (ADDR_REG != 0) ? baddr_q : baddr;

    // ================================================================== ALU
    logic [31:0] alu_a0, alu_a_d, alu_b_d;
    logic [31:0] alu_a, alu_b, alu_r;                   // registered, as is alu_f
    logic [4:0]  alu_f;
    logic        cc;
    wire         reg_shift = u_q.sp == SP_SHSTEP;
    always_comb begin
        case (dec.as)
        AS_M:     alu_a0 = m;
        AS_I:     alu_a0 = i;
        AS_QUICK: alu_a0 = {28'd0, rx == 3'd0, rx};
        AS_MOVEQ: alu_a0 = {{24{ir[7]}}, ir[7:0]};
        AS_ONE:   alu_a0 = 32'd1;
        AS_SR:    alu_a0 = {16'd0, sr};
        default:  alu_a0 = rd_a;
        endcase
        alu_a_d = dec.asext ? {{16{alu_a0[15]}}, alu_a0[15:0]} : alu_a0;
        case (dec.bs)
        BS_M:    alu_b_d = m;
        BS_I:    alu_b_d = i;
        BS_SR:   alu_b_d = {16'd0, sr};
        default: alu_b_d = rd_b;
        endcase

        case (ir[11:9])
        3'd0: cc = 1'b1;                                // T, F
        3'd1: cc = !(ccr[0] | ccr[2]);                  // HI, LS
        3'd2: cc = !ccr[0];                             // CC, CS
        3'd3: cc = !ccr[2];                             // NE, EQ
        3'd4: cc = !ccr[1];                             // VC, VS
        3'd5: cc = !ccr[3];                             // PL, MI
        3'd6: cc = ccr[3] == ccr[1];                    // GE, LT
        default: cc = (ccr[3] == ccr[1]) && !ccr[2];    // GT, LE
        endcase
        cc = cc ^ ir[8];
    end

    m68000_alu alu (
        .clk(clk),
        .op(dec.op), .size(dec.alusize), .a(alu_a), .b(alu_b), .ccr(ccr), .cc(cc),
        .sh_en(!reg_shift || cnt != 6'd0),
        .sh_x(reg_shift ? sh_x : ccr[4]), .sh_v(reg_shift && sh_v), .sh_c(sh_c),
        .r(alu_r), .f(alu_f)
    );
    always_ff @(posedge clk) begin
        alu_a <= alu_a_d;
        alu_b <= alu_b_d;
    end

    // CHK compares by subtraction; an overflow takes the early trap as well
    wire [16:0] chk_diff = {alu_b[15], alu_b[15:0]} - {alu_a[15], alu_a[15:0]};
    wire        chk_hi   = (!chk_diff[16] && chk_diff[15:0] != 16'd0) ||
                           (chk_diff[16] != chk_diff[15]);

    // =============================================================== bus unit
    logic        step_begin, step_smp, step_end, fault_addr, fault_bus, autovec;
    logic [15:0] rdata, wdata;
    logic [31:0] cycle_addr;
    logic [2:0]  s_fc;
    wire s_bus   = u.bus != B_NONE;
    wire s_write = u_q.bus == B_WR;
    wire s_byte  = (u.bus == B_RD || u.bus == B_WR) && !u.word && dec.size == SZ_B;
    wire s_lock  = u_q.bus == B_RD && !u_q.word && dec.op == A_TAS;
    wire s_prog  = u.bus == B_FETCH || u.bus == B_JUMP || (u.prog && dec.pcrel) || in_reset;
    assign s_fc  = (u.bus == B_IACK) ? 3'b111 : {sr_s, s_prog, !s_prog};

    always_comb begin
        case (u_q.wd)
        WD_RESHI: wdata = alu_r[31:16];
        WD_MHI:   wdata = m[31:16];
        WD_MLO:   wdata = m[15:0];
        WD_B3:    wdata = {8'd0, alu_r[31:24]};
        WD_B2:    wdata = {8'd0, alu_r[23:16]};
        WD_B1:    wdata = {8'd0, alu_r[15:8]};
        WD_EAHI:  wdata = ea[31:16];
        WD_EALO:  wdata = ea[15:0];
        WD_FPCHI: wdata = fpc[31:16];
        WD_FPCLO: wdata = fpc[15:0];
        WD_SR:    wdata = srs;
        WD_FAHI:  wdata = fault_a[31:16];
        WD_FALO:  wdata = fault_a[15:0];
        WD_FIR:   wdata = fault_ir;
        WD_FSSW:  wdata = fault_sw;
        default:  wdata = alu_r[15:0];      // WD_RESLO, WD_B0
        endcase
        if (s_byte) wdata[15:8] = wdata[7:0];
    end

    m68000_bus bus (
        .clk(clk), .rst(rst), .cpu_rst(cpu_rst), .en_p(clk_en_p), .en_n(clk_en_n),
        .s_bus(s_bus), .s_write(s_write), .s_byte(s_byte), .s_lock(s_lock),
        .s_fc(s_fc), .s_addr(s_addr), .s_wdata(wdata),
        .step_begin(step_begin), .step_smp(step_smp), .step_end(step_end),
        .fault_addr(fault_addr), .fault_bus(fault_bus), .autovec(autovec),
        .rdata(rdata), .cycle_addr(cycle_addr),
        .addr(addr), .as_n(as_n), .uds_n(uds_n), .lds_n(lds_n), .rw(rw),
        .data_in(data_in), .data_out(data_out), .data_oe(data_oe), .fc(fc),
        .dtack_n(dtack_n), .berr_n(berr_n), .vpa_n(vpa_n), .vma_n(vma_n), .e(e),
        .br_n(br_n), .bg_n(bg_n), .bgack_n(bgack_n), .halt_n(halt_in_n),
        .bus_oe(bus_oe)
    );

    // BERR in an interrupt acknowledge cycle means a spurious interrupt
    wire fault = fault_addr || (fault_bus && u_q.bus != B_IACK);
    wire done  = step_end && !fault;

    wire [7:0]  rbyte = cycle_addr[0] ? rdata[7:0] : rdata[15:8];
    wire [15:0] roper = s_byte ? {8'd0, rbyte} : rdata;

    // ========================================================== multiply/divide
    logic        md_busy, md_ovf;
    logic [31:0] md_result;
    logic [3:0]  md_nzvc;
    m68000_muldiv muldiv (
        .clk(clk), .rst(cpu_rst),
        .load_mul(done && u_q.sp == SP_MULLOAD), .load_div(done && u_q.sp == SP_DIVLOAD),
        .step(done && u_q.sp == SP_MULDIV), .is_signed(dec.mdsigned),
        .src(alu_a[15:0]), .dst(alu_b),
        .busy(md_busy), .result(md_result), .overflow(md_ovf), .nzvc(md_nzvc)
    );

    // =========================================================== interrupts
    // A level counts once it has been the same at two falling edges. A change
    // to level 7 is remembered until it is served, whatever the mask is.
    logic [2:0] ipl_a, ipl;
    logic       nmi;
    // The decision for the end of the instruction, see smp_t. STOP also looks
    // at the S bit there.
    logic       int_s, int_held, stop_s;
    logic [2:0] int_l;
    wire        int_take;
    wire        early  = u_q.smp == SM_EARLY || (u_q.smp == SM_DEC && dec.early);
    wire        sample = step_smp && !int_held && (u_q.last || early || u_q.smp == SM_HERE);

    // ============================================================= sequencer
    logic cond;
    always_ff @(posedge clk) begin
        case (u_q.cond)
        C_CC:     cond <= cc;
        C_SHORT:  cond <= ir[7:0] != 8'd0;
        C_BITHI:  cond <= alu_a[4];
        C_CNT, C_RSTCNT: cond <= cnt != 6'd0;
        C_LONG:   cond <= dec.alusize == SZ_L;
        C_MASK0:  cond <= i[15:0] == 16'd0;
        C_MASKN:  cond <= mm_after == 16'd0;
        C_MDBUSY: cond <= md_busy;
        C_DIV0:   cond <= alu_a[15:0] == 16'd0;
        C_CHKHI:  cond <= chk_hi;
        C_CHKNEG: cond <= alu_b[15];
        C_V:      cond <= ccr[1];
        C_DBEND:  cond <= alu_b[15:0] == 16'd0;
        C_G0:     cond <= group0;
        C_JSR:    cond <= !ir[6];
        default:  cond <= 1'b0;
        endcase
    end
    uaddr_t target;
    always_ff @(posedge clk) target <= cond ? u_q.alt : u_q.nxt;

    // follow the selectors to a real step; a MOVEM store of nothing has none
    function automatic uaddr_t resolve(input uaddr_t t, input dec_t d, input logic empty);
        resolve = t;
        if (resolve == U_EA) resolve = d.eastep;
        if (resolve == U_RD) resolve = d.rdstep;
        if (resolve == U_EX) resolve = (d.mmstore && empty) ? U_FIN : d.exstep;
    endfunction

    wire insn_end = done && target == U_END;            // instruction boundary
    wire idle_end = done && target == U_STOPPED;        // STOP looks for work

    // ======================================================= register write
    logic        rf_we;
    logic [4:0]  rf_wa;
    logic [31:0] rf_wd;
    logic [1:0]  rf_ws;                                 // size written
    always_comb begin
        rf_we = 1'b1;
        rf_wa = preg(1'b1, ry, sr_s);
        rf_wd = au_q;
        rf_ws = SZ_L;
        case (u_q.rw)
        RW_RES: begin
            rf_wd = alu_r;
            rf_ws = dec.alusize;
            case (dec.dst)
            D_RX:    rf_wa = preg(dec.rxa, rx, sr_s);
            D_RY:    rf_wa = preg(dec.rya, ry, sr_s);
            D_USP:   rf_wa = 5'd15;
            default: rf_we = 1'b0;
            endcase
        end
        RW_AU_AY:   ;
        RW_AU_AYPI: rf_we = dec.postinc;
        RW_AU_AX:   rf_wa = preg(1'b1, rx, sr_s);
        RW_AU_PID:  begin rf_wa = preg(1'b1, rx, sr_s); rf_we = ir[8:6] == 3'd3; end
        RW_AU_SP:   rf_wa = preg(1'b1, 3'd7, sr_s);
        RW_AU_SSP:  rf_wa = 5'd16;
        RW_BASE_AY: rf_wd = base_q;
        RW_M_RY: begin
            rf_wa = preg(dec.rya, ry, sr_s);
            rf_wd = m;
            rf_ws = dec.alusize;
            rf_we = !(reg_shift && cnt != 6'd0);
        end
        RW_MOVEM: begin
            rf_wa = preg(mm_reg[3], mm_reg[2:0], sr_s);
            rf_wd = {(dec.size == SZ_L) ? m[31:16] : {16{rdata[15]}}, rdata};
            rf_we = i[15:0] != 16'd0;
        end
        RW_MULDIV: begin
            rf_wa = preg(1'b0, rx, sr_s);
            rf_wd = md_result;
            rf_we = !md_busy && !md_ovf;
        end
        RW_BUSSSP: begin rf_wa = 5'd16; rf_wd = {m[31:16], rdata}; end
        default:    rf_we = 1'b0;
        endcase
        if (!step_end || (fault && !u_q.rwfault)) rf_we = 1'b0;
    end

    always_ff @(posedge clk) begin
        if (rf_we) begin
            rf_l[rf_wa] <= rf_wd[7:0];
            if (rf_ws != SZ_B) rf_m[rf_wa] <= rf_wd[15:8];
            if (rf_ws == SZ_L) rf_h[rf_wa] <= rf_wd[31:16];
        end
    end

    // ============================================================ step commit
    task automatic load_sr(input logic [15:0] v, input logic whole);
        ccr <= v[4:0];
        if (whole) begin
            sr_t <= v[15];
            sr_s <= v[13];
            sr_i <= v[10:8];
        end
    endtask

    task automatic enter_super();
        srs  <= sr;
        sr_s <= 1'b1;
        sr_t <= 1'b0;
    endtask

    // condition codes of the low word of a long MOVE from memory
    wire [4:0] ccr_low = {ccr[4], m[15], m[15:0] == 16'd0, 2'b00};

    // the opcode a fault reports is already the next one in a final write
    wire [15:0] fault_op = (s_write && u_q.nxt == U_END) ? irn : ir;

    // trace comes before interrupts, interrupts before what the next opcode does
    assign int_take = (insn_end || idle_end) && !trace && int_s;

    always_ff @(posedge clk) begin
        if (cpu_rst) begin
            upc       <= U_RESET0;
            cnt       <= 6'd6;
            sr_t      <= 1'b0;
            sr_s      <= 1'b1;
            sr_i      <= 3'd7;
            ccr       <= 5'd0;
            vec       <= 8'd0;
            trace     <= 1'b0;
            group0    <= 1'b1;
            in_exc    <= 1'b1;
            in_reset  <= 1'b1;
            stopped   <= 1'b0;
            reset_out <= 1'b0;
            halt_out  <= 1'b0;
            int_s     <= 1'b0;
            int_held  <= 1'b0;
        end else begin
            if (sample) begin
                int_s    <= nmi || ipl > sr_i;
                int_l    <= nmi ? 3'd7 : ipl;
                int_held <= early;
                stop_s   <= sr_s;
            end

            if (step_begin) begin
                case (u.fp)
                FP_PC:    fpc <= pc;
                FP_PC2:   fpc <= pc2;
                FP_PC4:   fpc <= pc4;
                FP_EA:    fpc <= au_base;
                FP_JSRPC: if (!ir[6]) fpc <= pc;
                FP_BSRPC: if (ir[7:0] == 8'd0) fpc <= pc;
                FP_INT:   fpc <= stopped ? pc : pc4;
                default:  ;
                endcase
                if (u.bus == B_FETCH && u.last) irn <= irc;
            end

            if (step_end && fault) begin
                // ------------------------------------- bus or address error
                fault_a  <= cycle_addr;
                fault_ir <= fault_op;
                fault_sw <= {fault_op[15:5], !s_write, in_exc, fc};
                vec      <= fault_addr ? 8'd3 : 8'd2;
                trace    <= 1'b0;
                int_held <= 1'b0;
                group0   <= 1'b1;
                in_exc   <= 1'b1;
                upc      <= group0 ? U_HALT : U_G0;
                halt_out <= group0;
                if (u_q.flfault) begin
                    if (dec.alusize != SZ_L)   ccr <= alu_f;
                    else if (dec.as == AS_M)   ccr <= ccr_low;
                end
            end

            if (done) begin
                upc <= resolve(target, dec, mm_empty);

                case (u_q.ea)
                EA_AU:    ea <= au_q;
                EA_BASE:  ea <= base_q;
                EA_IRCHI: ea[31:16] <= irc;
                EA_BUSHI: ea[31:16] <= rdata;
                EA_BUSLO: ea[15:0]  <= rdata;
                default:  ;
                endcase

                case (u_q.m)
                TL_BUSW:  m <= {16'd0, roper};
                TL_BUSHI: m[31:16] <= rdata;
                TL_BUSLO: m[15:0]  <= rdata;
                TL_BUSSH: m <= {m[23:0], rbyte};
                TL_RES:   m <= alu_r;
                TL_REGB:  m <= rd_b;
                default:  ;
                endcase

                case (u_q.i)
                TL_BUSW:    i <= {16'd0, roper};
                TL_BUSHI:   i[31:16] <= rdata;
                TL_BUSLO:   i[15:0]  <= rdata;
                TL_IRC:     i <= {{16{irc[15]}}, irc};
                TL_IRCHI:   i[31:16] <= irc;
                TL_IRCLO:   i[15:0]  <= irc;
                TL_MASKCLR: i[15:0]  <= mm_after;
                default:    ;
                endcase

                if (u_q.bus == B_FETCH || u_q.bus == B_JUMP) begin
                    irc <= rdata;
                    pc4 <= pc2;
                    pc2 <= cycle_addr;
                    pc  <= cycle_addr + 32'd2;
                end

                case (u_q.sp)
                SP_FLAGS:   ccr <= alu_f;
                SP_FLAGSNZ: ccr <= (dec.alusize != SZ_L || dec.as == AS_M) ? alu_f :
                                   {alu_f[4:2], ccr[1:0]};
                SP_FLAGSLO: ccr <= (dec.alusize != SZ_L) ? alu_f : ccr_low;
                SP_SR:     load_sr(alu_r[15:0], dec.tosr);
                SP_RTE:    load_sr(i[15:0], dec.tosr);
                SP_SUPER:  enter_super();
                SP_INTR:   begin enter_super(); sr_i <= ilvl; end
                SP_VEC:    vec <= autovec   ? {5'b00011, ilvl} :
                                  fault_bus ? 8'd24 : rdata[7:0];
                SP_VECPC:  vec <= 8'd1;
                SP_VCHK:   begin enter_super(); vec <= 8'd6; end
                SP_VDIV0:  begin enter_super(); vec <= 8'd5; end
                SP_VTRAPV: if (ccr[1]) begin enter_super(); vec <= 8'd7; end
                SP_CHK:    ccr <= {ccr[4], alu_b[15], 3'b000};
                SP_DIVLOAD: ccr[3:0] <= 4'b0000;
                SP_MULDIV: if (!md_busy) ccr[3:0] <= md_nzvc;
                SP_SHLOAD: begin
                    cnt  <= alu_a[5:0];
                    sh_x <= ccr[4];
                    sh_v <= 1'b0;
                    sh_c <= (dec.op == A_ROXL || dec.op == A_ROXR) && ccr[4];
                end
                SP_SHSTEP: begin
                    if (cnt != 6'd0) begin
                        cnt  <= cnt - 6'd1;
                        m    <= alu_r;
                        sh_x <= alu_f[4];
                        sh_v <= alu_f[1];
                        sh_c <= alu_f[0];
                    end else ccr <= alu_f;
                end
                SP_STOP:    begin load_sr(irc, 1'b1); stopped <= 1'b1; end
                SP_RESETON: begin cnt <= 6'd62; reset_out <= 1'b1; end
                SP_RESET: begin
                    if (cnt != 6'd0) cnt <= cnt - 6'd1;
                    if (cnt == 6'd1) reset_out <= 1'b0;
                end
                default: ;
                endcase
                if (u_q.fp == FP_INT) stopped <= 1'b0;

                if (idle_end && (trace || !stop_s)) begin
                    // a STOP that cleared S is a privilege violation in its
                    // second pass
                    upc    <= U_TRAPI;
                    vec    <= trace ? 8'd9 : 8'd8;
                    trace  <= 1'b0;
                    in_exc <= 1'b1;
                end

                if (insn_end) begin
                    // --------------------------------------- next instruction
                    ir       <= irn;
                    dec      <= dec_next;
                    fpc      <= (u_q.bus == B_FETCH) ? cycle_addr : pc2;
                    int_held <= 1'b0;
                    group0   <= 1'b0;
                    in_reset <= 1'b0;
                    if (trace) begin
                        upc    <= U_TRAPI;
                        vec    <= 8'd9;
                        trace  <= 1'b0;
                        in_exc <= 1'b1;
                    end else if (dec_next.exc || (dec_next.priv && !sr_s)) begin
                        upc    <= dec_next.exc ? dec_next.entry : U_TRAPI;
                        case (dec_next.exc ? dec_next.vec : V_PRIV)
                        V_ILL:   vec <= 8'd4;
                        V_PRIV:  vec <= 8'd8;
                        V_LINEA: vec <= 8'd10;
                        V_LINEF: vec <= 8'd11;
                        default: vec <= {4'h2, irn[3:0]};       // TRAP
                        endcase
                        // only an instruction that ran is traced
                        trace  <= dec_next.exc && dec_next.vec == V_TRAP && sr_t;
                        in_exc <= !(dec_next.exc && dec_next.vec == V_TRAP);
                    end else begin
                        upc    <= resolve(dec_next.entry, dec_next, 1'b0);
                        trace  <= sr_t;
                        in_exc <= 1'b0;
                    end
                end

                if (int_take) begin
                    upc    <= U_INT;
                    ilvl   <= int_l;
                    trace  <= 1'b0;
                    in_exc <= 1'b1;
                end
            end
        end
    end

    always_ff @(posedge clk) begin
        if (rst) begin
            ipl_a <= 3'd0;
            ipl   <= 3'd0;
        end else if (clk_en_n) begin
            ipl_a <= ~ipl_n;
            if (ipl_a == ~ipl_n) ipl <= ipl_a;
        end
        // a level 7 that was there before the end of reset is no change
        if (cpu_rst)                                                        nmi <= 1'b0;
        else if (clk_en_n && &ipl_a && ipl_n == 3'd0 && ipl != 3'd7)        nmi <= 1'b1;
        else if (int_take && int_l == 3'd7)                                 nmi <= 1'b0;
    end
endmodule
