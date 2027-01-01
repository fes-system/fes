package whdload

// GuardRAM is a small program of our own that the image runs before WHDLoad
// when it is among the system's files. It takes the last 8 bytes of each fast
// RAM, for good.
//
// WHDLoad 20 reads two bytes past the end of its memory while it unpacks
// itself. On an A4000 no memory answers there, which is a bus error. A 68040's
// Kickstart 3.1 takes that for an illegal instruction and ends the program,
// unless Commodore's 68040.library is loaded. With GuardRAM the bytes exist.
var GuardRAM = SystemFile{Path: "C/GuardRAM", Data: []byte{
	0, 0, 0x03, 0xf3, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 14, // one hunk
	0, 0, 0x03, 0xe9, 0, 0, 0, 14, // code, 14 longs
	0x48, 0xe7, 0x20, 0x22, //             movem.l d2/a2/a6,-(sp)
	0x2c, 0x78, 0x00, 0x04, //             move.l  4.w,a6
	0x4e, 0xae, 0xff, 0x7c, //             jsr     Forbid(a6)
	0x24, 0x6e, 0x01, 0x42, //             move.l  MemList(a6),a2
	0x24, 0x12, //                 memory: move.l  (a2),d2         ; the next one
	0x67, 0x18, //                         beq.s   done
	0x08, 0x2a, 0x00, 0x01, 0x00, 0x0f, // btst    #MEMB_CHIP,mh_Attributes+1(a2)
	0x66, 0x0c, //                         bne.s   next
	0x22, 0x6a, 0x00, 0x18, //             move.l  mh_Upper(a2),a1
	0x51, 0x89, //                         subq.l  #8,a1
	0x70, 0x08, //                         moveq   #8,d0
	0x4e, 0xae, 0xff, 0x34, //             jsr     AllocAbs(a6)
	0x24, 0x42, //                 next:   move.l  d2,a2
	0x60, 0xe4, //                         bra.s   memory
	0x4e, 0xae, 0xff, 0x76, //     done:   jsr     Permit(a6)
	0x70, 0x00, //                         moveq   #0,d0
	0x4c, 0xdf, 0x44, 0x04, //             movem.l (sp)+,d2/a2/a6
	0x4e, 0x75, //                         rts
	0, 0, 0x03, 0xf2, // end
}}
