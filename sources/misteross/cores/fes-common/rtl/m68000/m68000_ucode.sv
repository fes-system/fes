// SPDX-License-Identifier: GPL-3.0-or-later
// FES 68000: the step table.
//
// Written from the bus activity the 68000 shows for each instruction, not from
// Motorola's microcode. In the comments P is a prefetch, r/w are operand
// cycles, n is an internal step of 2 clocks.
//
// s is the current step. s_q is the same one clk later: registers behind the
// table, or with STEP_RAM = 1 a block RAM of 256 x 68 bits (two M10K or M20K).
// The table then only takes logic for the few fields the core reads from s.
module m68000_ucode
    import m68000_pkg::*;
#(
    parameter integer STEP_RAM = 0
) (
    input  logic   clk,
    input  uaddr_t upc,
    output ustep_t s,
    output ustep_t s_q
);
    function automatic ustep_t step(input uaddr_t n);
        ustep_t u;
        u         = '0;     // every field's zero value means "nothing"
        u.nxt     = U_END;
        u.alt     = U_END;
        case (n)
        // ---------------------------------------------------------- operands
        // Immediates go to I, memory operands to M.
        U_IMW:   begin u.bus=B_FETCH; u.i=TI_IRC;   u.fp=FP_PC; u.nxt=U_EA; end
        U_IMH:   begin u.bus=B_FETCH; u.i=TI_IRCHI; u.fp=FP_PC; u.nxt=U_IML; end
        U_IML:   begin u.bus=B_FETCH; u.i=TI_IRCLO; u.fp=FP_PC; u.nxt=U_EA; end
        // (An), (An)+
        U_AIW:   begin u.bus=B_RD; u.base=AB_AY; u.off=AO_PINC; u.ea=EA_BASE; u.m=TM_BUSW; u.rw=RW_AU_AYPI; u.rwfault=1; u.nxt=U_EX; end
        U_AIL:   begin u.bus=B_RD; u.base=AB_AY; u.off=AO_P2; u.ea=EA_AU; u.m=TM_BUSHI; u.nxt=U_AIL2; end
        U_AIL2:  begin u.bus=B_RD; u.base=AB_EA; u.off=AO_P2; u.m=TM_BUSLO; u.rw=RW_AU_AYPI; u.nxt=U_EX; end
        // -(An)
        U_PDW:   begin u.base=AB_AY; u.off=AO_MINC; u.ea=EA_AU; u.rw=RW_AU_AY; u.nxt=U_PDW2; end
        U_PDW2:  begin u.bus=B_RD; u.base=AB_EA; u.m=TM_BUSW; u.fp=FP_PC; u.nxt=U_EX; end
        U_PDL:   begin u.base=AB_AY; u.off=AO_MINC; u.ea=EA_AU; u.rw=RW_AU_AY; u.nxt=U_RDL; end
        // d16(An), d16(PC), d8(An,Xn), d8(PC,Xn), abs.w, abs.l
        U_D16:   begin u.bus=B_FETCH; u.base=AB_PCREL; u.off=AO_D16; u.ea=EA_AU; u.nxt=U_RD; end
        U_XN:    begin u.base=AB_PCREL; u.off=AO_XN; u.ea=EA_AU; u.nxt=U_XN2; end
        U_XN2:   begin u.bus=B_FETCH; u.base=AB_EA; u.off=AO_D8; u.ea=EA_AU; u.nxt=U_RD; end
        U_ABSW:  begin u.bus=B_FETCH; u.base=AB_ZERO; u.off=AO_D16; u.ea=EA_AU; u.fp=FP_PC; u.nxt=U_RD; end
        U_ABSH:  begin u.bus=B_FETCH; u.ea=EA_IRC; u.fp=FP_PC; u.nxt=U_ABSL; end
        U_ABSL:  begin u.bus=B_FETCH; u.base=AB_EA; u.ea=EA_AU; u.fp=FP_PC; u.nxt=U_RD; end
        U_RDW:   begin u.bus=B_RD; u.prog=1; u.base=AB_EA; u.m=TM_BUSW; u.nxt=U_EX; end
        U_RDL:   begin u.bus=B_RD; u.prog=1; u.base=AB_EA; u.off=AO_P2; u.ea=EA_AU; u.m=TM_BUSHI; u.nxt=U_RDL2; end
        U_RDL2:  begin u.bus=B_RD; u.prog=1; u.base=AB_EA; u.m=TM_BUSLO; u.nxt=U_EX; end

        // --------------------------------------- register results: P, P n, P nn
        U_ALU0:  begin u.bus=B_FETCH; u.last=1; u.rw=RW_RES; u.sp=SP_FLAGS; end
        U_ALU1:  begin u.bus=B_FETCH; u.last=1; u.rw=RW_RES; u.sp=SP_FLAGS; u.nxt=U_IDLE1; end
        U_ALU2:  begin u.bus=B_FETCH; u.last=1; u.rw=RW_RES; u.sp=SP_FLAGS; u.nxt=U_IDLE2; end
        U_IDLE3: begin u.nxt=U_IDLE2; end
        U_IDLE2: begin u.nxt=U_IDLE1; end
        U_IDLE1: begin end
        U_FIN2:  begin u.bus=B_FETCH; u.nxt=U_FIN; end
        U_FIN:   begin u.bus=B_FETCH; u.last=1; end

        // ----------------------------- read-modify-write: P w, long P w(lo) w(hi)
        U_RMWW:  begin u.bus=B_FETCH; u.last=1; u.m=TM_RES; u.sp=SP_FLAGS; u.nxt=U_RMWW2; end
        U_RMWW2: begin u.bus=B_WR; u.base=AB_EA; u.wd=WD_MLO; end
        U_RMWL:  begin u.bus=B_FETCH; u.last=1; u.m=TM_RES; u.sp=SP_FLAGS; u.nxt=U_RMWL2; end
        U_RMWL2: begin u.bus=B_WR; u.base=AB_EA; u.off=AO_M2; u.ea=EA_AU; u.wd=WD_MLO; u.nxt=U_RMWL3; end
        U_RMWL3: begin u.bus=B_WR; u.base=AB_EA; u.wd=WD_MHI; end

        // -------------------------------------------- MOVE to memory, by mode
        U_MVIW:  begin u.bus=B_WR; u.base=AB_AX; u.off=AO_PINC; u.rw=RW_AU_PID; u.wd=WD_RESLO; u.fp=FP_PC; u.sp=SP_FLAGS; u.flfault=1; u.smp=SM_DEC; u.nxt=U_FIN; end
        U_MVIL:  begin u.bus=B_WR; u.base=AB_AX; u.off=AO_P2; u.ea=EA_AU; u.wd=WD_RESHI; u.fp=FP_PC; u.flfault=1; u.nxt=U_MVIL2; end
        U_MVIL2: begin u.bus=B_WR; u.base=AB_EA; u.off=AO_P2; u.rw=RW_AU_PID; u.wd=WD_RESLO; u.sp=SP_FLAGS; u.smp=SM_DEC; u.nxt=U_FIN; end
        U_MVPW:  begin u.bus=B_FETCH; u.last=1; u.base=AB_AX; u.off=AO_MINC; u.ea=EA_AU; u.rw=RW_AU_AX; u.m=TM_RES; u.fp=FP_PC; u.sp=SP_FLAGS; u.nxt=U_MVPW2; end
        U_MVPW2: begin u.bus=B_WR; u.base=AB_EA; u.wd=WD_MLO; end
        U_MVPL:  begin u.bus=B_FETCH; u.last=1; u.base=AB_AX; u.off=AO_M2; u.ea=EA_AU; u.fp=FP_PC; u.sp=SP_FLAGS; u.nxt=U_MVPL2; end
        U_MVPL2: begin u.bus=B_WR; u.base=AB_EA; u.wd=WD_RESLO; u.nxt=U_MVPL3; end
        U_MVPL3: begin u.bus=B_WR; u.base=AB_EA; u.off=AO_M2; u.auaddr=1; u.rw=RW_AU_AX; u.wd=WD_RESHI; end
        U_MVD16: begin u.bus=B_FETCH; u.base=AB_AX; u.off=AO_D16; u.ea=EA_AU; u.fp=FP_PC; u.sp=SP_FLAGSNZ; u.cond=C_LONG; u.nxt=U_MVWW; u.alt=U_MVWL; end
        U_MVXN:  begin u.base=AB_AX; u.off=AO_XN; u.ea=EA_AU; u.nxt=U_MVXN2; end
        U_MVXN2: begin u.bus=B_FETCH; u.base=AB_EA; u.off=AO_D8; u.ea=EA_AU; u.fp=FP_PC; u.sp=SP_FLAGSNZ; u.cond=C_LONG; u.nxt=U_MVWW; u.alt=U_MVWL; end
        U_MVABSW:begin u.bus=B_FETCH; u.base=AB_ZERO; u.off=AO_D16; u.ea=EA_AU; u.fp=FP_PC; u.sp=SP_FLAGS; u.cond=C_LONG; u.nxt=U_MVWW; u.alt=U_MVWL; end
        U_MVABSH:begin u.bus=B_FETCH; u.ea=EA_IRC; u.fp=FP_PC; u.nxt=U_MVABSL; end
        U_MVABSL:begin u.bus=B_FETCH; u.base=AB_EA; u.ea=EA_AU; u.fp=FP_PC; u.sp=SP_FLAGS; u.cond=C_LONG; u.nxt=U_MVWW; u.alt=U_MVWL; end
        U_MVWW:  begin u.bus=B_WR; u.base=AB_EA; u.wd=WD_RESLO; u.nxt=U_FIN; end
        U_MVWL:  begin u.bus=B_WR; u.base=AB_EA; u.off=AO_P2; u.ea=EA_AU; u.wd=WD_RESHI; u.nxt=U_MVWL2; end
        U_MVWL2: begin u.bus=B_WR; u.base=AB_EA; u.wd=WD_RESLO; u.sp=SP_FLAGS; u.smp=SM_DEC; u.nxt=U_FIN; end
        // memory to abs.l writes before it has replaced the low address word
        U_MVMAH: begin u.bus=B_FETCH; u.ea=EA_IRC; u.fp=FP_PC; u.sp=SP_FLAGSLO; u.cond=C_LONG; u.nxt=U_MVMAW; u.alt=U_MVMAL; end
        U_MVMAW: begin u.bus=B_WR; u.base=AB_EA; u.wd=WD_RESLO; u.nxt=U_FIN2; end
        U_MVMAL: begin u.bus=B_WR; u.base=AB_EA; u.off=AO_P2; u.ea=EA_AU; u.wd=WD_RESHI; u.nxt=U_MVMAL2; end
        U_MVMAL2:begin u.bus=B_WR; u.base=AB_EA; u.wd=WD_RESLO; u.sp=SP_FLAGS; u.nxt=U_FIN2; end

        // ------------------------------------------------- CMPM, ADDX -(An)
        U_CMPMW: begin u.bus=B_RD; u.base=AB_AY; u.off=AO_PINC; u.rw=RW_AU_AY; u.rwfault=1; u.i=TI_BUSW; u.fp=FP_PC; u.nxt=U_CMPMW2; end
        U_CMPMW2:begin u.bus=B_RD; u.base=AB_AX; u.off=AO_PINC; u.rw=RW_AU_AX; u.m=TM_BUSW; u.smp=SM_EARLY; u.nxt=U_ALU0; end
        U_CMPML: begin u.bus=B_RD; u.base=AB_AY; u.off=AO_P2; u.rw=RW_AU_AY; u.rwfault=1; u.i=TI_BUSHI; u.fp=FP_PC; u.nxt=U_CMPML2; end
        U_CMPML2:begin u.bus=B_RD; u.base=AB_AY; u.off=AO_P2; u.rw=RW_AU_AY; u.i=TI_BUSLO; u.nxt=U_CMPML3; end
        U_CMPML3:begin u.bus=B_RD; u.base=AB_AX; u.off=AO_P2; u.rw=RW_AU_AX; u.m=TM_BUSHI; u.smp=SM_EARLY; u.nxt=U_CMPML4; end
        U_CMPML4:begin u.bus=B_RD; u.base=AB_AX; u.off=AO_P2; u.rw=RW_AU_AX; u.m=TM_BUSLO; u.nxt=U_ALU0; end
        U_ADXW:  begin u.base=AB_AY; u.off=AO_MINC; u.ea=EA_AU; u.rw=RW_AU_AY; u.nxt=U_ADXW2; end
        U_ADXW2: begin u.bus=B_RD; u.base=AB_EA; u.i=TI_BUSW; u.fp=FP_PC; u.nxt=U_ADXW3; end
        U_ADXW3: begin u.bus=B_RD; u.base=AB_AX; u.off=AO_MINC; u.auaddr=1; u.ea=EA_AU; u.rw=RW_AU_AX; u.rwfault=1; u.m=TM_BUSW; u.smp=SM_EARLY; u.nxt=U_RMWW; end
        // long: n r(lo) r(hi) r(lo) r(hi) w(lo) P w(hi)
        U_ADXL:  begin u.base=AB_AY; u.off=AO_M2; u.ea=EA_AU; u.nxt=U_ADXL2; end
        U_ADXL2: begin u.bus=B_RD; u.base=AB_EA; u.i=TI_BUSLO; u.fp=FP_PC; u.nxt=U_ADXL3; end
        U_ADXL3: begin u.bus=B_RD; u.base=AB_EA; u.off=AO_M2; u.auaddr=1; u.rw=RW_AU_AY; u.i=TI_BUSHI; u.nxt=U_ADXL4; end
        U_ADXL4: begin u.bus=B_RD; u.base=AB_AX; u.off=AO_M2; u.auaddr=1; u.ea=EA_AU; u.m=TM_BUSLO; u.nxt=U_ADXL5; end
        U_ADXL5: begin u.bus=B_RD; u.base=AB_EA; u.off=AO_M2; u.auaddr=1; u.ea=EA_AU; u.rw=RW_AU_AX; u.m=TM_BUSHI; u.nxt=U_ADXL6; end
        U_ADXL6: begin u.bus=B_WR; u.base=AB_EA; u.off=AO_P2; u.auaddr=1; u.wd=WD_RESLO; u.smp=SM_EARLY; u.nxt=U_ADXL7; end
        U_ADXL7: begin u.bus=B_FETCH; u.last=1; u.m=TM_RES; u.sp=SP_FLAGS; u.nxt=U_RMWL3; end

        // ------------------------------------------ bits, Scc, shifts, MUL, DIV
        U_BIT:   begin u.bus=B_FETCH; u.last=1; u.rw=RW_RES; u.sp=SP_FLAGS; u.cond=C_BITHI; u.nxt=U_IDLE1; u.alt=U_IDLE2; end
        U_BCLR:  begin u.bus=B_FETCH; u.last=1; u.rw=RW_RES; u.sp=SP_FLAGS; u.cond=C_BITHI; u.nxt=U_IDLE2; u.alt=U_IDLE3; end
        U_SCC:   begin u.bus=B_FETCH; u.last=1; u.rw=RW_RES; u.cond=C_CC; u.alt=U_IDLE1; end
        U_SHW:   begin u.bus=B_FETCH; u.last=1; u.m=TM_REGB; u.sp=SP_SHLOAD; u.nxt=U_SHW2; end
        U_SHW2:  begin u.rw=RW_RES; u.m=TM_RES; u.sp=SP_SHSTEP; u.cond=C_CNT; u.alt=U_SHW2; end
        U_SHL:   begin u.bus=B_FETCH; u.last=1; u.m=TM_REGB; u.sp=SP_SHLOAD; u.nxt=U_SHL2; end
        U_SHL2:  begin u.rw=RW_RES; u.m=TM_RES; u.sp=SP_SHSTEP; u.cond=C_CNT; u.alt=U_SHL2; u.nxt=U_IDLE1; end
        U_MUL:   begin u.bus=B_FETCH; u.last=1; u.sp=SP_MULLOAD; u.nxt=U_MUL2; end
        U_MUL2:  begin u.rw=RW_MULDIV; u.sp=SP_MULDIV; u.cond=C_MDBUSY; u.alt=U_MUL2; end
        U_DIV:   begin u.sp=SP_DIVLOAD; u.cond=C_DIV0; u.alt=U_DIVZ; u.nxt=U_DIV2; end
        U_DIV2:  begin u.rw=RW_MULDIV; u.sp=SP_MULDIV; u.cond=C_MDBUSY; u.alt=U_DIV2; u.nxt=U_FIN; end
        U_DIVZ:  begin u.sp=SP_VDIV0; u.fp=FP_PC2; u.nxt=U_TRW2; end
        U_CHK:   begin u.sp=SP_CHK; u.cond=C_CHKHI; u.alt=U_CHKT; u.nxt=U_CHK2; end
        U_CHK2:  begin u.cond=C_CHKNEG; u.alt=U_CHKT; u.nxt=U_CHK3; end
        U_CHK3:  begin u.nxt=U_FIN; end
        U_CHKT:  begin u.sp=SP_VCHK; u.fp=FP_PC2; u.nxt=U_TRW2; end

        // ----------------------------------------------------------- LEA, PEA
        U_LEAAI: begin u.bus=B_FETCH; u.last=1; u.base=AB_AY; u.rw=RW_AU_AX; end
        U_LEAX:  begin u.nxt=U_LEA; end
        U_LEA:   begin u.bus=B_FETCH; u.last=1; u.base=AB_EA; u.rw=RW_AU_AX; end
        U_PEAAI: begin u.bus=B_FETCH; u.last=1; u.base=AB_AY; u.ea=EA_AU; u.nxt=U_PEAW; end
        U_PEAX:  begin u.smp=SM_EARLY; u.nxt=U_PEA; end
        U_PEA:   begin u.bus=B_FETCH; u.last=1; u.nxt=U_PEAW; end
        U_PEAW:  begin u.bus=B_WR; u.word=1; u.base=AB_SP; u.off=AO_M4; u.auaddr=1; u.rw=RW_AU_SP; u.wd=WD_EAHI; u.nxt=U_PEAW2; end
        U_PEAW2: begin u.bus=B_WR; u.word=1; u.base=AB_SP; u.off=AO_P2; u.auaddr=1; u.wd=WD_EALO; end
        U_PEAA:  begin u.bus=B_WR; u.word=1; u.base=AB_SP; u.off=AO_M4; u.auaddr=1; u.rw=RW_AU_SP; u.wd=WD_EAHI; u.nxt=U_PEAA2; end
        U_PEAA2: begin u.bus=B_WR; u.word=1; u.base=AB_SP; u.off=AO_P2; u.auaddr=1; u.wd=WD_EALO; u.nxt=U_FIN; end

        // ----------------------------------------------------------- JMP, JSR
        U_JAI:   begin u.bus=B_JUMP; u.base=AB_AY; u.cond=C_JSR; u.alt=U_JSRW; u.nxt=U_FIN; end
        U_JD16:  begin u.base=AB_PCREL; u.off=AO_D16; u.ea=EA_AU; u.fp=FP_JSRPC; u.nxt=U_JEA; end
        U_JXN:   begin u.base=AB_PCREL; u.off=AO_XN; u.ea=EA_AU; u.fp=FP_JSRPC; u.nxt=U_JXN2; end
        U_JXN2:  begin u.base=AB_EA; u.off=AO_D8; u.ea=EA_AU; u.nxt=U_JXN3; end
        U_JXN3:  begin u.nxt=U_JEA; end
        U_JABSW: begin u.base=AB_ZERO; u.off=AO_D16; u.ea=EA_AU; u.fp=FP_JSRPC; u.nxt=U_JEA; end
        U_JABSH: begin u.bus=B_FETCH; u.ea=EA_IRC; u.nxt=U_JABSL; end
        U_JABSL: begin u.bus=B_JUMP; u.base=AB_EA; u.fp=FP_JSRPC; u.cond=C_JSR; u.alt=U_JSRW; u.nxt=U_FIN; end
        U_JEA:   begin u.bus=B_JUMP; u.base=AB_EA; u.cond=C_JSR; u.alt=U_JSRW; u.nxt=U_FIN; end
        U_JSRW:  begin u.bus=B_WR; u.word=1; u.base=AB_SP; u.off=AO_M4; u.auaddr=1; u.rw=RW_AU_SP; u.wd=WD_FPCHI; u.nxt=U_JSRW2; end
        U_JSRW2: begin u.bus=B_WR; u.word=1; u.base=AB_SP; u.off=AO_P2; u.auaddr=1; u.wd=WD_FPCLO; u.nxt=U_FIN; end

        // ----------------------------------------------------- Bcc, BSR, DBcc
        U_BCC:   begin u.base=AB_PC2; u.off=AO_BRA; u.ea=EA_AU; u.cond=C_CC; u.alt=U_BTAKEN; u.nxt=U_BCCN; end
        U_BTAKEN:begin u.bus=B_JUMP; u.base=AB_EA; u.nxt=U_FIN; end
        U_BCCN:  begin u.cond=C_SHORT; u.alt=U_FIN; u.nxt=U_FIN2; end
        U_BSR:   begin u.base=AB_PC2; u.off=AO_BRA; u.ea=EA_AU; u.fp=FP_BSRPC; u.nxt=U_BSR2; end
        U_BSR2:  begin u.bus=B_WR; u.word=1; u.base=AB_SP; u.off=AO_M4; u.auaddr=1; u.rw=RW_AU_SP; u.wd=WD_FPCHI; u.nxt=U_BSR3; end
        U_BSR3:  begin u.bus=B_WR; u.word=1; u.base=AB_SP; u.off=AO_P2; u.auaddr=1; u.wd=WD_FPCLO; u.nxt=U_BSR4; end
        U_BSR4:  begin u.bus=B_JUMP; u.base=AB_EA; u.fp=FP_EA; u.nxt=U_FIN; end
        U_DBCC:  begin u.base=AB_PC2; u.off=AO_D16; u.ea=EA_AU; u.cond=C_CC; u.alt=U_DBCCN; u.nxt=U_DBL; end
        U_DBCCN: begin u.nxt=U_FIN2; end
        // a loop that runs out still fetches the branch target once
        U_DBL:   begin u.bus=B_JUMP; u.base=AB_EA; u.fp=FP_PC; u.rw=RW_RES; u.cond=C_DBEND; u.alt=U_DBX; u.nxt=U_FIN; end
        U_DBX:   begin u.bus=B_JUMP; u.base=AB_FPC; u.nxt=U_FIN; end

        // ------------------------------------------- returns, LINK, UNLK, EXG
        U_RTS:   begin u.bus=B_RD; u.word=1; u.base=AB_SP; u.off=AO_P2; u.rw=RW_AU_SP; u.ea=EA_BUSHI; u.nxt=U_RTS2; end
        U_RTS2:  begin u.bus=B_RD; u.word=1; u.base=AB_SP; u.off=AO_P2; u.rw=RW_AU_SP; u.ea=EA_BUSLO; u.nxt=U_BTAKEN; end
        U_RTR:   begin u.bus=B_RD; u.word=1; u.base=AB_SP; u.off=AO_P2; u.rw=RW_AU_SP; u.i=TI_BUSW; u.nxt=U_RTR2; end
        U_RTR2:  begin u.bus=B_RD; u.word=1; u.base=AB_SP; u.off=AO_P2; u.rw=RW_AU_SP; u.ea=EA_BUSHI; u.nxt=U_RTR3; end
        U_RTR3:  begin u.bus=B_RD; u.word=1; u.base=AB_SP; u.off=AO_P2; u.rw=RW_AU_SP; u.ea=EA_BUSLO; u.sp=SP_RTE; u.nxt=U_BTAKEN; end
        U_LINK:  begin u.bus=B_FETCH; u.i=TI_IRC; u.base=AB_SP; u.off=AO_M4; u.ea=EA_AU; u.nxt=U_LINK2; end
        U_LINK2: begin u.bus=B_WR; u.word=1; u.base=AB_EA; u.off=AO_P2; u.ea=EA_AU; u.wd=WD_RESHI; u.smp=SM_EARLY; u.nxt=U_LINK3; end
        U_LINK3: begin u.bus=B_WR; u.word=1; u.base=AB_EA; u.off=AO_M2; u.ea=EA_AU; u.rw=RW_AU_AY; u.wd=WD_RESLO; u.nxt=U_LINK4; end
        U_LINK4: begin u.bus=B_FETCH; u.last=1; u.base=AB_EA; u.off=AO_I; u.rw=RW_AU_SP; end
        U_UNLK:  begin u.bus=B_RD; u.word=1; u.base=AB_AY; u.off=AO_P4; u.ea=EA_BASE; u.rw=RW_AU_SP; u.m=TM_BUSHI; u.fp=FP_PC; u.nxt=U_UNLK2; end
        U_UNLK2: begin u.bus=B_RD; u.word=1; u.base=AB_EA; u.off=AO_P2; u.auaddr=1; u.m=TM_BUSLO; u.smp=SM_EARLY; u.nxt=U_UNLK3; end
        U_UNLK3: begin u.bus=B_FETCH; u.last=1; u.rw=RW_RES; end
        U_EXG:   begin u.bus=B_FETCH; u.last=1; u.rw=RW_RES; u.base=AB_ZERO; u.off=AO_RA; u.ea=EA_AU; u.nxt=U_EXG2; end
        U_EXG2:  begin u.base=AB_EA; u.rw=RW_AU_RY; end

        // -------------------------------------------------------------- MOVEM
        U_MM:    begin u.bus=B_FETCH; u.i=TI_IRC; u.base=AB_AY; u.ea=EA_AU; u.nxt=U_EA; end
        // loads read one word more than they need
        U_MMRW:  begin u.bus=B_RD; u.prog=1; u.base=AB_EA; u.off=AO_P2; u.ea=EA_AU; u.rw=RW_MOVEM; u.i=TI_MASKCLR; u.fp=FP_PC; u.smp=SM_DEC; u.cond=C_MASK0; u.alt=U_MMRE; u.nxt=U_MMRW; end
        U_MMRL:  begin u.bus=B_RD; u.prog=1; u.base=AB_EA; u.off=AO_P2; u.ea=EA_AU; u.m=TM_BUSHI; u.fp=FP_PC; u.smp=SM_DEC; u.cond=C_MASK0; u.alt=U_MMRE; u.nxt=U_MMRL2; end
        U_MMRL2: begin u.bus=B_RD; u.prog=1; u.base=AB_EA; u.off=AO_P2; u.ea=EA_AU; u.rw=RW_MOVEM; u.i=TI_MASKCLR; u.nxt=U_MMRL; end
        U_MMRE:  begin u.bus=B_FETCH; u.last=1; u.base=AB_EA; u.off=AO_M2; u.rw=RW_AU_AYPI; end
        U_MMWW:  begin u.bus=B_WR; u.base=AB_EA; u.off=AO_P2; u.ea=EA_AU; u.i=TI_MASKCLR; u.wd=WD_RESLO; u.fp=FP_PC; u.cond=C_MASKN; u.alt=U_FIN; u.nxt=U_MMWW; end
        U_MMWL:  begin u.bus=B_WR; u.base=AB_EA; u.off=AO_P2; u.ea=EA_AU; u.wd=WD_RESHI; u.fp=FP_PC; u.nxt=U_MMWL2; end
        U_MMWL2: begin u.bus=B_WR; u.base=AB_EA; u.off=AO_P2; u.ea=EA_AU; u.i=TI_MASKCLR; u.wd=WD_RESLO; u.cond=C_MASKN; u.alt=U_FIN; u.nxt=U_MMWL; end
        U_MMPW:  begin u.bus=B_WR; u.base=AB_EA; u.off=AO_M2; u.auaddr=1; u.ea=EA_AU; u.i=TI_MASKCLR; u.wd=WD_RESLO; u.fp=FP_PC; u.cond=C_MASKN; u.alt=U_MMPE; u.nxt=U_MMPW; end
        U_MMPL:  begin u.bus=B_WR; u.base=AB_EA; u.off=AO_M2; u.auaddr=1; u.ea=EA_AU; u.wd=WD_RESLO; u.fp=FP_PC; u.nxt=U_MMPL2; end
        U_MMPL2: begin u.bus=B_WR; u.base=AB_EA; u.off=AO_M2; u.auaddr=1; u.ea=EA_AU; u.i=TI_MASKCLR; u.wd=WD_RESHI; u.cond=C_MASKN; u.alt=U_MMPE; u.nxt=U_MMPL; end
        U_MMPE:  begin u.bus=B_FETCH; u.last=1; u.base=AB_EA; u.rw=RW_AU_AY; end

        // -------------------------------------------------------------- MOVEP
        U_MPR:   begin u.bus=B_FETCH; u.base=AB_AY; u.off=AO_D16; u.ea=EA_AU; u.cond=C_LONG; u.alt=U_MPR1; u.nxt=U_MPR3; end
        U_MPR1:  begin u.bus=B_RD; u.base=AB_EA; u.off=AO_P2; u.ea=EA_AU; u.m=TM_BUSSH; u.nxt=U_MPR2; end
        U_MPR2:  begin u.bus=B_RD; u.base=AB_EA; u.off=AO_P2; u.ea=EA_AU; u.m=TM_BUSSH; u.nxt=U_MPR3; end
        U_MPR3:  begin u.bus=B_RD; u.base=AB_EA; u.off=AO_P2; u.ea=EA_AU; u.m=TM_BUSSH; u.nxt=U_MPR4; end
        U_MPR4:  begin u.bus=B_RD; u.base=AB_EA; u.m=TM_BUSSH; u.smp=SM_EARLY; u.nxt=U_ALU0; end
        U_MPW:   begin u.bus=B_FETCH; u.base=AB_AY; u.off=AO_D16; u.ea=EA_AU; u.cond=C_LONG; u.alt=U_MPW1; u.nxt=U_MPW3; end
        U_MPW1:  begin u.bus=B_WR; u.base=AB_EA; u.off=AO_P2; u.ea=EA_AU; u.wd=WD_RESHI; u.wdh=1; u.nxt=U_MPW2; end
        U_MPW2:  begin u.bus=B_WR; u.base=AB_EA; u.off=AO_P2; u.ea=EA_AU; u.wd=WD_RESHI; u.nxt=U_MPW3; end
        U_MPW3:  begin u.bus=B_WR; u.base=AB_EA; u.off=AO_P2; u.ea=EA_AU; u.wd=WD_RESLO; u.wdh=1; u.nxt=U_MPW4; end
        U_MPW4:  begin u.bus=B_WR; u.base=AB_EA; u.wd=WD_RESLO; u.nxt=U_FIN; end

        // --------------------------------------------------- TAS, SR, USP, misc
        U_TAS:   begin u.m=TM_RES; u.sp=SP_FLAGS; u.nxt=U_TAS2; end
        U_TAS2:  begin u.bus=B_WR; u.base=AB_EA; u.wd=WD_MLO; u.nxt=U_FIN; end
        U_TOSRI: begin u.nxt=U_TOSRI2; end
        U_TOSRI2:begin u.nxt=U_TOSR; end
        U_TOSR:  begin u.nxt=U_TOSR2; end
        U_TOSR2: begin u.sp=SP_SR; u.nxt=U_TOSR3; end
        U_TOSR3: begin u.bus=B_JUMP; u.base=AB_PC2; u.nxt=U_FIN; end
        // STOP repeats passes of 4 clocks until an exception ends it
        U_STOP:  begin u.smp=SM_HERE; u.nxt=U_STOP2; end
        U_STOP2: begin u.sp=SP_STOP; u.nxt=U_STOPPED; end
        U_STOPPED: begin u.smp=SM_HERE; u.nxt=U_STOPPED2; end
        U_STOPPED2:begin u.nxt=U_STOPPED; end
        U_RSTI:  begin u.sp=SP_RESETON; u.nxt=U_RSTI2; end
        U_RSTI2: begin u.sp=SP_RESET; u.cond=C_RSTCNT; u.alt=U_RSTI2; u.nxt=U_FIN; end

        // --------------------------------------------------------- exceptions
        // Frame: PC low, SR, PC high, in that order on the bus.
        U_TRAPN: begin u.sp=SP_SUPER; u.nxt=U_TRW3; end              // PC of the next instruction
        U_TRAPI: begin u.sp=SP_SUPER; u.fp=FP_INT; u.nxt=U_TRW3; end // PC of this instruction
        U_TRW2:  begin u.nxt=U_TRW3; end
        U_TRW3:  begin u.nxt=U_FR1; end
        U_TRAPV: begin u.bus=B_FETCH; u.last=1; u.sp=SP_VTRAPV; u.cond=C_V; u.alt=U_FR1; end
        U_FR1:   begin u.bus=B_WR; u.word=1; u.base=AB_SP; u.off=AO_M2; u.auaddr=1; u.ea=EA_AU; u.wd=WD_FPCLO; u.nxt=U_FR2; end
        U_FR2:   begin u.bus=B_WR; u.word=1; u.base=AB_EA; u.off=AO_M4; u.auaddr=1; u.ea=EA_AU; u.rw=RW_AU_SP; u.wd=WD_SR; u.nxt=U_FR3; end
        U_FR3:   begin u.bus=B_WR; u.word=1; u.base=AB_EA; u.off=AO_P2; u.auaddr=1; u.ea=EA_AU; u.wd=WD_FPCHI; u.cond=C_G0; u.alt=U_G0F1; u.nxt=U_VEC; end
        U_VEC:   begin u.bus=B_RD; u.word=1; u.base=AB_VEC; u.ea=EA_BUSHI; u.nxt=U_VEC2; end
        U_VEC2:  begin u.bus=B_RD; u.word=1; u.base=AB_VEC; u.off=AO_P2; u.auaddr=1; u.ea=EA_BUSLO; u.nxt=U_VEC3; end
        U_VEC3:  begin u.bus=B_JUMP; u.base=AB_EA; u.nxt=U_VEC4; end
        U_VEC4:  begin u.nxt=U_FIN; end
        // address and bus error: nnnn, then the short frame and four more words
        U_G0:    begin u.sp=SP_SUPER; u.nxt=U_G0B; end
        U_G0B:   begin u.nxt=U_TRW2; end
        U_G0F1:  begin u.bus=B_WR; u.word=1; u.base=AB_EA; u.off=AO_M4; u.auaddr=1; u.ea=EA_AU; u.wd=WD_FIR; u.nxt=U_G0F2; end
        U_G0F2:  begin u.bus=B_WR; u.word=1; u.base=AB_EA; u.off=AO_M2; u.auaddr=1; u.ea=EA_AU; u.wd=WD_FALO; u.nxt=U_G0F3; end
        U_G0F3:  begin u.bus=B_WR; u.word=1; u.base=AB_EA; u.off=AO_M4; u.auaddr=1; u.ea=EA_AU; u.rw=RW_AU_SP; u.wd=WD_FSSW; u.nxt=U_G0F4; end
        U_G0F4:  begin u.bus=B_WR; u.word=1; u.base=AB_EA; u.off=AO_P2; u.auaddr=1; u.wd=WD_FAHI; u.nxt=U_VEC; end
        // interrupt: nnn w(PC low) iack nn w w, then the vector
        U_INT:   begin u.sp=SP_INTR; u.fp=FP_INT; u.nxt=U_INT2; end
        U_INT2:  begin u.nxt=U_INT3; end
        U_INT3:  begin u.nxt=U_INT4; end
        U_INT4:  begin u.bus=B_WR; u.word=1; u.base=AB_SP; u.off=AO_M2; u.auaddr=1; u.ea=EA_AU; u.wd=WD_FPCLO; u.nxt=U_INT5; end
        U_INT5:  begin u.bus=B_IACK; u.word=1; u.sp=SP_VEC; u.nxt=U_INT6; end
        U_INT6:  begin u.nxt=U_INT7; end
        U_INT7:  begin u.nxt=U_FR2; end
        // reset: 14 clocks, SSP, PC, first fetches
        U_RESET0:begin u.sp=SP_RESET; u.cond=C_RSTCNT; u.alt=U_RESET0; u.nxt=U_RESET1; end
        U_RESET1:begin u.bus=B_RD; u.word=1; u.base=AB_VEC; u.m=TM_BUSHI; u.nxt=U_RESET2; end
        U_RESET2:begin u.bus=B_RD; u.word=1; u.base=AB_VEC; u.off=AO_P2; u.auaddr=1; u.rw=RW_BUSSP; u.sp=SP_VECPC; u.nxt=U_VEC; end
        U_HALT:  begin u.nxt=U_HALT; end
        default: begin u.nxt=U_HALT; end
        endcase
        step = u;
    endfunction

    assign s = step(upc);

    generate
        if (STEP_RAM != 0) begin : g_ram
            (* ram_style = "block", romstyle = "M20K" *)
            logic [$bits(ustep_t)-1:0] rom [0:255];
            initial for (int n = 0; n < 256; n++) rom[n] = step(uaddr_t'(n));
            always_ff @(posedge clk) s_q <= rom[upc];
        end else begin : g_ff
            // Without this Quartus makes a block RAM of the registered table.
            (* romstyle = "logic" *) ustep_t r;
            always_ff @(posedge clk) r <= s;
            assign s_q = r;
        end
    endgenerate
endmodule
