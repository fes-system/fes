// SPDX-License-Identifier: GPL-3.0-or-later
// FES 68000: shared types.
//
// The core executes a list of "steps". A step is either an internal step
// (2 clocks) or a bus step (one 68000 bus cycle, 4 clocks plus waits). Every
// step does its bus work, one address calculation and at most one register
// write, and commits everything at its end. m68000_ucode.sv holds the steps,
// m68000_decode.sv picks the steps an opcode uses, m68000.sv is the datapath.
package m68000_pkg;

    // ------------------------------------------------------------------ bus
    typedef enum logic [2:0] {
        B_NONE,     // internal, 2 clocks
        B_FETCH,    // prefetch the next word: IR <- IRC (if last), IRC <- bus
        B_JUMP,     // first prefetch at a new address
        B_RD,       // operand read
        B_WR,       // operand write
        B_IACK      // interrupt acknowledge
    } bus_t;

    // ------------------------------------------------- address calculation
    typedef enum logic [3:0] {
        AB_EA,      // address temporary
        AB_AY,      // A[ir 2:0]
        AB_AX,      // A[ir 11:9]
        AB_PCREL,   // address of the word in IRC if PC relative, else AB_AY
        AB_PC2,     // address of the word in IRC
        AB_SP,      // active stack pointer
        AB_FPC,     // saved PC
        AB_ZERO,
        AB_VEC      // vector number * 4
    } abase_t;

    typedef enum logic [3:0] {
        AO_0, AO_P2, AO_M2, AO_P4, AO_M4,
        AO_PINC,    // + operand size
        AO_MINC,    // - operand size
        AO_D16,     // + IRC sign extended
        AO_D8,      // + IRC[7:0] sign extended
        AO_XN,      // + index register named by IRC
        AO_BRA,     // + branch displacement (IR[7:0], or IRC if that is zero)
        AO_I,       // + I
        AO_RA       // + register port A
    } aoff_t;

    typedef enum logic [2:0] {
        EA_KEEP,
        EA_AU,      // address unit result
        EA_BASE,    // address unit base, before the offset
        EA_IRC,     // high half from IRC, low half from the bus
        EA_BUSHI,   // high half from the bus
        EA_BUSLO    // low half from the bus
    } eaload_t;

    // ------------------------------------------------------ temporaries M, I
    typedef enum logic [3:0] {
        TM_KEEP  = 4'b0000,
        TM_BUSW  = 4'b1100, // bus word, or the addressed byte for byte size (low half)
        TM_BUSHI = 4'b1000,
        TM_BUSLO = 4'b0100,
        TM_BUSSH = 4'b1101, // shift in one byte (MOVEP)
        TM_RES   = 4'b1110, // ALU result
        TM_REGB  = 4'b1111  // register port B
    } mload_t;              // {load high, load low, source}

    typedef enum logic [3:0] {
        TI_KEEP  = 4'b0000,
        TI_BUSW  = 4'b1100, // as for M
        TI_BUSHI = 4'b1000,
        TI_BUSLO = 4'b0100,
        TI_IRC   = 4'b1110, // IRC sign extended
        TI_IRCHI = 4'b1010,
        TI_IRCLO = 4'b0110,
        TI_MASKCLR = 4'b0101 // drop the MOVEM register just transferred
    } iload_t;              // {load high, load low, from IRC, mask}

    // ------------------------------------------------------ register write
    typedef enum logic [4:0] {
        RW_NONE,
        RW_RES,     // ALU result to the decoded destination
        RW_AU_AY,   // address unit result to A[ir 2:0]
        RW_AU_AYPI, // same, only if the operand is (An)+
        RW_AU_AX,   // address unit result to A[ir 11:9]
        RW_AU_PID,  // same, only if the MOVE destination is (An)+
        RW_AU_SP,   // address unit result to the active stack pointer
        RW_AU_RY,   // address unit result to the register in ir 2:0 (EXG)
        RW_MOVEM,   // bus data to the current MOVEM register
        RW_MULDIV,  // multiply/divide result to D[ir 11:9]
        RW_BUSSP    // {M high half, bus} to the active stack pointer (reset)
    } regw_t;

    // --------------------------------------------------------- write data
    typedef enum logic [3:0] {
        WD_RESHI, WD_RESLO, WD_MHI, WD_MLO,
        WD_EAHI, WD_EALO,
        WD_FPCHI, WD_FPCLO,
        WD_SR,
        WD_FAHI, WD_FALO,               // fault address
        WD_FIR, WD_FSSW                 // fault opcode and status word
    } wdata_t;

    // ---------------------------------------- saved PC (FPC) update
    // FPC is the PC that exception frames and JSR/BSR push. The *_START forms
    // take effect when the step begins, so a fault in the step sees them.
    typedef enum logic [2:0] {
        FP_KEEP,
        FP_PC,      // PC of the next prefetch
        FP_PC2,     // address of the word in IRC
        FP_PC4,     // address of the word in IR
        FP_EA,      // address temporary
        FP_JSRPC,   // FP_PC for JSR only
        FP_BSRPC,   // FP_PC for word displacement branches only
        FP_INT      // FP_PC4, or FP_PC when leaving STOP
    } fpc_t;

    // ------------------------------------------------------------- special
    typedef enum logic [4:0] {
        SP_NONE,
        SP_FLAGS,       // commit condition codes from the ALU
        // A long MOVE sets the codes in stages. Only an address error on the
        // write can show the stages in between; for word and byte size both
        // are the same as SP_FLAGS.
        SP_FLAGSNZ,     // N and Z only, unless the source was in memory
        SP_FLAGSLO,     // codes of the low word
        SP_SR,          // SR or CCR <- ALU result
        SP_RTE,         // SR or CCR <- I
        SP_SUPER,       // enter supervisor state, keep the old SR for the frame
        SP_INTR,        // same, and raise the interrupt mask
        SP_VEC,         // vector from IACK
        SP_VCHK, SP_VDIV0, SP_VTRAPV,
        SP_SHLOAD,      // load shift count
        SP_SHSTEP,      // shift by one, or commit when the count is zero
        SP_MULLOAD, SP_DIVLOAD,
        SP_MULDIV,      // one multiply/divide microcycle, commit when done
        SP_CHK,         // condition codes for CHK
        SP_STOP,        // SR <- IRC
        SP_RESETON, SP_RESET, // RESET instruction output
        SP_VECPC        // vector 1, the reset PC
    } special_t;

    // -------------------------------------------------------- step branches
    typedef enum logic [4:0] {
        C_NEVER,
        C_CC,           // condition in ir 11:8 is true
        C_SHORT,        // branch displacement is in the opcode
        C_BITHI,        // bit number above 15
        C_CNT,          // shift count not zero
        C_LONG,         // operand size is long
        C_MASK0,        // MOVEM mask empty
        C_MASKN,        // MOVEM mask empty after this transfer
        C_MDBUSY,       // multiply/divide still running
        C_DIV0,
        C_CHKHI, C_CHKNEG,
        C_V,
        C_DBEND,        // low word of Dn is zero
        C_G0,           // group 0 frame wanted
        C_JSR,
        C_RSTCNT        // RESET counter still running
    } cond_t;

    // ----------------------------------------------------- interrupt sampling
    // An instruction decides once whether an interrupt follows it. It does so
    // where the 68000 loads its instruction register from the prefetched word.
    // For most instructions that is the last prefetch (steps with "last").
    typedef enum logic [1:0] {
        SM_LAST,        // only if "last" is set
        SM_HERE,        // in this step (STOP)
        SM_EARLY,       // in this step and not again in the last prefetch
        SM_DEC          // SM_EARLY if the decoder says so
    } smp_t;

    // ---------------------------------------------------------- step numbers
    // Values from U_END up are not steps, they select where to go next.
    localparam int UW = 8;
    typedef logic [UW-1:0] uaddr_t;
    localparam uaddr_t U_END = 8'hF8;   // instruction finished
    localparam uaddr_t U_EA  = 8'hF9;   // after immediates: operand address
    localparam uaddr_t U_RD  = 8'hFA;   // address ready: operand read
    localparam uaddr_t U_EX  = 8'hFB;   // operand ready: execute

    localparam uaddr_t
        U_IMW=0, U_IMH=1, U_IML=2, U_AIW=3, U_AIL=4, U_AIL2=5, U_PDW=6, U_PDW2=7, U_PDL=8, U_D16=9,
        U_XN=10, U_XN2=11, U_ABSW=12, U_ABSH=13, U_ABSL=14, U_RDW=15, U_RDL=16, U_RDL2=17,
        U_ALU0=18, U_ALU1=19, U_ALU2=20, U_IDLE3=21, U_IDLE2=22, U_IDLE1=23, U_FIN2=24, U_FIN=25,
        U_RMWW=26, U_RMWW2=27, U_RMWL=28, U_RMWL2=29, U_RMWL3=30, U_MVIW=31, U_MVIL=32, U_MVIL2=33,
        U_MVPW=34, U_MVPW2=35, U_MVPL=36, U_MVPL2=37, U_MVPL3=38, U_MVD16=39, U_MVXN=40, U_MVXN2=41,
        U_MVABSW=42, U_MVABSH=43, U_MVABSL=44, U_MVWW=45, U_MVWL=46, U_MVWL2=47, U_MVMAH=48,
        U_MVMAW=49, U_MVMAL=50, U_MVMAL2=51, U_CMPMW=52, U_CMPMW2=53, U_CMPML=54, U_CMPML2=55,
        U_CMPML3=56, U_CMPML4=57, U_ADXW=58, U_ADXW2=59, U_ADXW3=60, U_ADXL=61, U_ADXL2=62,
        U_ADXL3=63, U_ADXL4=64, U_ADXL5=65, U_ADXL6=66, U_ADXL7=67, U_BIT=68, U_BCLR=69, U_SCC=70,
        U_SHW=71, U_SHW2=72, U_SHL=73, U_SHL2=74, U_MUL=75, U_MUL2=76, U_DIV=77, U_DIV2=78,
        U_DIVZ=79, U_CHK=80, U_CHK2=81, U_CHK3=82, U_CHKT=83, U_LEAAI=84, U_LEAX=85, U_LEA=86,
        U_PEAAI=87, U_PEAX=88, U_PEA=89, U_PEAW=90, U_PEAW2=91, U_PEAA=92, U_PEAA2=93, U_JAI=94,
        U_JD16=95, U_JXN=96, U_JXN2=97, U_JXN3=98, U_JABSW=99, U_JABSH=100, U_JABSL=101, U_JEA=102,
        U_JSRW=103, U_JSRW2=104, U_BCC=105, U_BTAKEN=106, U_BCCN=107, U_BSR=108, U_BSR2=109,
        U_BSR3=110, U_BSR4=111, U_DBCC=112, U_DBCCN=113, U_DBL=114, U_DBX=115, U_RTS=116,
        U_RTS2=117, U_RTR=118, U_RTR2=119, U_RTR3=120, U_LINK=121, U_LINK2=122, U_LINK3=123,
        U_LINK4=124, U_UNLK=125, U_UNLK2=126, U_UNLK3=127, U_EXG=128, U_EXG2=129, U_MM=130,
        U_MMRW=131, U_MMRL=132, U_MMRL2=133, U_MMRE=134, U_MMWW=135, U_MMWL=136, U_MMWL2=137,
        U_MMPW=138, U_MMPL=139, U_MMPL2=140, U_MMPE=141, U_MPR=142, U_MPR1=143, U_MPR2=144,
        U_MPR3=145, U_MPR4=146, U_MPW=147, U_MPW1=148, U_MPW2=149, U_MPW3=150, U_MPW4=151,
        U_TAS=152, U_TAS2=153, U_TOSRI=154, U_TOSRI2=155, U_TOSR=156, U_TOSR2=157, U_TOSR3=158,
        U_STOP=159, U_STOP2=160, U_STOPPED=161, U_RSTI=162, U_RSTI2=163, U_TRAPN=164, U_TRAPI=165,
        U_TRW2=166, U_TRW3=167, U_TRAPV=168, U_FR1=169, U_FR2=170, U_FR3=171, U_VEC=172, U_VEC2=173,
        U_VEC3=174, U_VEC4=175, U_G0=176, U_G0B=177, U_G0F1=178, U_G0F2=179, U_G0F3=180, U_G0F4=181,
        U_INT=182, U_INT2=183, U_INT3=184, U_INT4=185, U_INT5=186, U_INT6=187, U_INT7=188,
        U_RESET0=189, U_RESET1=190, U_RESET2=191, U_HALT=192, U_STOPPED2=193;

    typedef struct packed {
        bus_t     bus;
        logic     word;     // word transfer whatever the operand size
        logic     prog;     // program space if the operand is PC relative
        logic     last;     // B_FETCH that ends the instruction: IR <- IRC
        abase_t   base;
        aoff_t    off;
        logic     auaddr;   // bus address is base+off, not base
        eaload_t  ea;
        mload_t   m;
        iload_t   i;
        regw_t    rw;
        logic     rwfault;  // register write happens even on an address error
        logic     flfault;  // condition codes too
        wdata_t   wd;
        logic     wdh;      // a byte comes from the high half of wd (MOVEP)
        fpc_t     fp;
        special_t sp;
        smp_t     smp;
        cond_t    cond;
        uaddr_t   nxt;      // next step
        uaddr_t   alt;      // next step if cond is true
    } ustep_t;

    // ------------------------------------------------------------------ ALU
    typedef enum logic [5:0] {
        A_MOVE, A_ADD, A_SUB, A_CMP, A_ADDX, A_SUBX, A_NEG, A_NEGX,
        A_AND, A_OR, A_EOR, A_NOT, A_CLR,
        A_ABCD, A_SBCD, A_NBCD,
        A_SWAP,
        A_BTST, A_BCHG, A_BCLR, A_BSET,
        A_SCC, A_TAS,
        A_ADDNF, A_SUBNF, A_MOVENF,     // no condition codes
        A_ASL, A_LSL, A_ROXL, A_ROL, A_ASR, A_LSR, A_ROXR, A_ROR
    } aluop_t;

    // The low two bits pick a register, M, I or a constant
    typedef enum logic [3:0] {
        AS_RX    = 4'b0000,
        AS_RY    = 4'b0100,
        AS_MOVEM = 4'b1000, // current MOVEM register
        AS_USP   = 4'b1100,
        AS_M     = 4'b0001,
        AS_I     = 4'b0010,
        AS_QUICK = 4'b0011, // 1 to 8 from the opcode
        AS_MOVEQ = 4'b0111,
        AS_ONE   = 4'b1011,
        AS_SR    = 4'b1111
    } asel_t;
    typedef enum logic [2:0] {
        BS_RX = 3'b000, BS_RY = 3'b100, BS_M = 3'b001, BS_I = 3'b010, BS_SR = 3'b011
    } bsel_t;
    typedef enum logic [1:0] { D_NONE, D_RX, D_RY, D_USP } dsel_t;

    localparam logic [1:0] SZ_B = 2'd0, SZ_W = 2'd1, SZ_L = 2'd2;

    typedef enum logic [2:0] { V_ILL, V_PRIV, V_LINEA, V_LINEF, V_TRAP } dvec_t;

    typedef struct packed {
        uaddr_t  entry;     // first step
        uaddr_t  eastep;    // operand address step, used after immediates
        uaddr_t  rdstep;    // operand read step (or U_EX for address only)
        uaddr_t  exstep;
        logic [1:0] size;   // operand size on the bus
        logic [1:0] alusize;
        logic    asext;     // sign extend operand A from word
        logic    asextb;    // sign extend operand A from byte, to a word
        asel_t   as;
        bsel_t   bs;
        aluop_t  op;
        dsel_t   dst;
        logic    rxa;       // register in ir 11:9 is an address register
        logic    rya;       // register in ir 2:0 is an address register
        logic    pcrel;
        logic    postinc;
        logic    predec;
        logic    tosr;      // SP_SR writes the whole SR, not only CCR
        logic    priv;      // privileged
        logic    exc;       // illegal, line A/F or TRAP
        dvec_t   vec;
        logic    mdsigned;  // MULS, DIVS
        logic    mmstore;   // MOVEM registers to memory
        logic    early;     // interrupts are sampled at the SM_DEC step
    } dec_t;

endpackage
