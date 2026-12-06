# FES i386 CPU design

**Status:** The complete CPU and `fes.pc386` machine remain proposals. Phase 0's
pinned Bochs oracle adapter and corpus runners ([#1071](https://github.com/DeanoC/fes/pull/1071))
are implemented. Phase 1 has built the twelve-stage F1–WB pipeline, with DC
decode, D's address forwarding and the AG address unit. The current CPU slice
executes register, immediate and memory-operand forms, models variable data
port latency, and includes near stack and control-transfer operations (PUSH,
POP, CALL rel, RET, LEAVE and JMP r/m), plus real-mode far JMP/CALL/RETF and
LES, LDS, LSS, LFS and LGS. The current memory slice adds L1I, L1D and the bus
interface on HPS DDR port 0; its recorded RTL and netlist lockstep covers
1,744,099 corpus states and 32,000 random programs, and the RTL machine bench
boots FreeDOS ([memory-path record](validation/2026-10-28-i386-memory-path.md)).
The L2 cache and measurements of DDR and SDRAM line fills through the CPU
remain.

Three rounds of four-seed routed spikes measured the front end, D+AG, and the
M2 model, with per-stage timing endpoints recorded: the
[first slice](validation/2026-10-25-i386-phase1-spikes.md)
([#1080](https://github.com/DeanoC/fes/pull/1080)), the
[cuts](validation/2026-10-25-i386-phase1-cuts.md)
([#1091](https://github.com/DeanoC/fes/pull/1091)) and the
[front-end fixes](validation/2026-10-25-i386-phase1-front-end-fixes.md)
([#1095](https://github.com/DeanoC/fes/pull/1095)). The #1095 Q range of
76.1–86.0 MHz is historical. The later isolated front-end reroute puts Q at
78.7–82.5 MHz, but it predates DC and the data-port freeze. The #1115
register-only whole-CPU route is also historical: 62.6–64.8 MHz in nextpnr,
limited by D, and 96.3–100.8 MHz in Quartus. The latest whole-CPU record used
here is the far-transfer slice: 69.43, 70.48, 74.40 and 70.34 MHz in nextpnr,
and 103.73, 98.34, 100.78 and 104.47 MHz in Quartus ([far-transfer record](https://github.com/DeanoC/fes/blob/main/sources/misteross/docs/validation/2026-10-26-i386-far.md#result)).
See [the clock table](#the-clock-on-each-flow).

The first slice's front-end routes used pre-correction RTL whose synthesized
length decoder omitted some ModRM and immediate bytes; the later rounds route
the corrected decoder. See the [RTL README](../cores/fes-common/rtl/i386/README.md)
and [simulation README](../cores/fes-common/sim/i386/README.md). The full
machine, package, RBF and kit evidence do not exist. Every clock, area, latency
and performance figure below is a budget or estimate unless it names its
measurement. Isolated spike results are not full-CPU timing or seal evidence.
The whole-CPU Quartus oracle on the same Yosys netlist shows a
place-and-route gap ([DeanoC/nextpnr#300](https://github.com/DeanoC/nextpnr/issues/300));
the historical #1115, earlier #1141 near-stack, and current #1143 far-transfer
clocks on each flow are in [the clock table](#the-clock-on-each-flow).

**Owners:** misteross for the CPU RTL, microcode, test harness and producer.
The machine around the CPU (AT chipset, VGA, audio, storage, firmware) is a
separate design, proposed here as `fes.pc386`. mister-packages,
libmister-runtime and FogCast take part only through that machine's package
interfaces.

## Intended result

`fes_i386_cpu` is an original CPU that executes the Intel 386 architecture. It
is built to run 386-era PC games, roughly 1987–1994, as fast as the DE10-Nano
allows:

- real-mode DOS games, including those that use 386 instructions and unreal
  mode;
- DOS under EMM386-class memory managers, which run DOS in V86 mode with paging
  on;
- 32-bit DOS-extender games (DOS/4GW class) in flat protected mode.

Fast means x86 instructions retired per second on that code. It does not mean
clock rate, and it does not mean cycle fidelity. Games that depend on period
speed get a governor that slows the CPU to a chosen reference machine
([speed control](#speed-control)). Architectural results never depend on speed.
Wolfenstein 3D, Ultima VI, DOOM and the DOS editions of Ultima VII: The Black
Gate and Ultima VII Part Two: Serpent Isle from The Ultima Collection are the
first titles it must play ([first acceptance games](#first-acceptance-games)).

### Yardstick

[ao486 on MiSTer](https://github.com/MiSTer-devel/ao486_MiSTer) is the
comparison. Its README gives a 90 MHz default with L1 and L2 on and "486SX33
performance (no-FPU)". It is a reference only; nothing here reuses its RTL.

At about 80 MHz the estimate is about 50 million instructions per second on
cache-resident integer code ([estimate](#performance-estimate)); on the latest
69.43–74.40 MHz whole-CPU nextpnr routes, it is about 43–46 million. These
cache-resident CPI estimates are not measurements on the verification
benchmark set, so they establish neither gate below. The current Quartus
range is 98.34–104.47 MHz, with seed 2 below 100 MHz and the other three above
100 MHz
([clock](#the-clock-on-each-flow)).

Gates, measured on the benchmark set in [verification](#verification) against
published period-hardware results:

| Gate | Requirement |
| --- | --- |
| Minimum | At least a 486DX2-66 on every integer benchmark in the set |
| Target | At least 1.5× a 486DX2-66 on the set's geometric mean |

### Not in scope

- Cycle-exact 386 bus or instruction timing. The
  [PC/XT core](architecture/cores-x86-riscv.md#proposed-fes-ibm-pcxt-core) is the place for
  cycle-exact early-PC behaviour; this CPU has the governor instead.
- Pentium and later ISA: CPUID in the default profile, RDTSC, CMOV, MMX, CR4,
  VME, PSE.
- SMP, PCI, SMM and 386SL power management.
- Interpreting or translating x86 on the HPS.

## First acceptance games

Wolfenstein 3D, Ultima VI, DOOM and the DOS editions of Ultima VII: The Black
Gate and Ultima VII Part Two: Serpent Isle from The Ultima Collection are the
first titles the CPU and its machine must play. They set the machine's scope,
its firmware and the speed defaults. Games are user-supplied; none ships.

| Title | CPU and memory | Video | Sound | Speed |
| --- | --- | --- | --- | --- |
| Wolfenstein 3D | 286 or better, real mode; 575 KiB free conventional memory; EMS or XMS optional, recommended for speed | VGA, unchained 256-colour | AdLib music; Sound Blaster or Sound Source effects | Paced by the timer: a faster CPU gives a smoother frame rate. Runs at `max`. |
| Ultima VI | Real mode, 640 KiB | MCGA/VGA 256-colour; EGA, CGA, Hercules and Tandy also supported | AdLib or Roland music; PC speaker effects | Tuned for a roughly 10 MHz machine. Much faster breaks walking speed and the speaker effects. Needs a 286-class preset. |
| DOOM (v1.9) | 386 or better, 4 MiB RAM. The DOS/4GW extender in flat protected mode: under HIMEM, with no EMS manager, it runs at CPL 0 through 386 interrupt gates, with far CALL and RETF, LDT loads, LAR and LSL and 16-bit code segments whose limits are below FFFFh, and no paging, V86, task switch or IOPL ([#1411](https://github.com/DeanoC/fes/pull/1411)'s census). It probes for an FPU and runs without one | VGA, unchained 256-colour | Sound Blaster effects and its OPL for music; its set-up program offers other cards too | Game logic runs at a fixed 35 tics a second, and it draws at most one frame per tic, so a faster CPU raises the frame rate only up to 35 fps. `-timedemo` draws every tic without waiting, so its result measures the CPU past that cap. Runs at `max`. |
| Ultima VII: The Black Gate (DOS edition from The Ultima Collection) | 386SX or better; unreal mode (the Voodoo memory manager); 548 KiB conventional and 2 MiB XMS free; HIMEM is fine, an EMS manager such as EMM386 must not be loaded | VGA 256-colour | AdLib, Sound Blaster, Sound Blaster Pro or MT-32 | Has no frame limiter and runs as fast as the CPU, so it needs a 386-class preset. |
| Ultima VII Part Two: Serpent Isle (DOS edition from The Ultima Collection) | 386SX or better; unreal mode (the Voodoo memory manager); 573 KiB conventional and 2 MiB XMS free; HIMEM is fine, an EMS manager such as EMM386 must not be loaded | VGA 256-colour | AdLib, Sound Blaster, Sound Blaster Pro or MT-32 | Caps its own speed and runs at `max`. |

Sources: the Wolfenstein 3D v1.4 help file (`W3DHELP.TXT`);
[Ultima Codex on Ultima VI](https://wiki.ultimacodex.com/wiki/Computer_ports_of_Ultima_VI);
the DOOM v1.9 `README.TXT`;
the [original Ultima VII: The Black Gate install guide](https://www.mocagh.org/origin/u7-install.pdf)
and [Ultima Collection reference card](https://www.mocagh.org/origin/u9dragon-ucollrefcard.pdf);
the [DOSBox wiki on The Black Gate](https://dosbox.com/wiki/GAMES:Ultima_VII:_The_Black_Gate).
The original Black Gate guide varies its free conventional-memory requirement
by configuration (524,000 bytes without sound, or 561,144 bytes with sound and
speech); acceptance uses the named DOS editions from The Ultima Collection
and that edition's separate memory figures above.

Windows for Workgroups 3.11 is a standing check beside the games (from
12 November 2026). It needs more than they do: 386 enhanced mode runs paging,
V86 machines at CPL 3 and WDCTRL's own disk access. A CPU slice or machine
change reruns its kit acceptance on the change's seal with the games, and its
RTL simulation runs periodically
([Windows corpus](pc386-windows-corpus.md)).

What the set decides:

- **CPU modes.** Real mode, plus the protected-mode entry and segment loads that
  unreal mode uses, and the flat protected mode DOOM's DOS/4GW runs at CPL 0:
  delivery through interrupt and trap gates with its exceptions, far CALL and
  RETF, LDT loads, LAR and LSL, and the general CS-limit check. None of the five
  needs V86 or paging. Wolfenstein 3D uses them only when EMM386 supplies its
  EMS, and DOS/4GW only through VCPI when an EMS manager is loaded. None needs
  an FPU: DOOM probes for one and runs without it, as on a 386 with an empty
  387 socket ([FPU](#fpu)). The [milestones](#milestones) put V86 and paging
  after the first playable machine.
- **Machine scope (`fes.pc386`):**
  - AT core: two 8259 PICs, an 8254 PIT, two 8237 DMA controllers, an 8042
    keyboard controller with A20 gate, CPU reset and a PS/2 mouse port, port
    92h fast A20, and an MC146818 RTC with CMOS.
  - VGA at register level, behind the MMIO FIFO: text modes, mode 13h and
    unchained 256-colour.
  - Audio: the PC speaker from PIT channel 2 and from direct port 61h toggling
    (Ultima VI's effects toggle it in CPU-timed loops), an OPL2 for AdLib music,
    and a Sound Blaster 2.0-class DSP with 8-bit DMA.
  - Mouse: PS/2 through the 8042, fed from `fes.mouse.relative`.
  - Storage: one ATA hard-disk image in HPS DDR, where other cores already keep
    their media. All five titles install to a hard disk.
  - Deferred until a title needs them: floppy controller, game port, serial
    and parallel ports, OPL3 and Sound Blaster Pro stereo, MT-32, CMS, Sound
    Source and CD-ROM.
- **Firmware.** They use only standard BIOS services: INT 10h modes, INT
  13h disk, INT 15h extended memory and A20 for HIMEM, INT 16h, INT 1Ah and
  PS/2 mouse services. The package ships an open system BIOS and VGA BIOS,
  vendored with a source and licence record as the PC/XT's imports are. Start
  from the Bochs ROM BIOS and the LGPL VGABIOS, both LGPL and both written for
  an emulated AT-class PC; SeaBIOS is the alternative if they prove harder to
  fit. User-linked firmware through a ROM map stays possible. FreeDOS is the
  open test OS. The disk image is user content, so a player may install
  another DOS.
- **Speed.** No single setting suits them all. Wolfenstein 3D, DOOM and Serpent
  Isle want `max`, The Black Gate a 386-class preset and Ultima VI a 286-class
  one.
  The default stays `max`, and Ultima VI and The Black Gate carry per-game
  presets in their library entries. The preset list gains a 286-class entry.
  Phase 3 tunes both presets on a kit by play (walking speed, speaker effects, NPC
  animation pace) and records the values. DOSBox guidance, about 3,000 cycles
  for Ultima VI and 9,000–11,000 for The Black Gate, is a starting point, not
  the answer.

## Compatibility contract

### Architecture

The CPU implements the complete i386 architecture of the Intel 80386
Programmer's Reference Manual (1986):

- real mode, 16- and 32-bit protected mode, V86 mode and two-level 4 KiB
  paging;
- every integer instruction, including BCD adjust, bit test and scan,
  SHLD/SHRD, SETcc, MOVZX/MOVSX, and the string instructions with every prefix
  and LOCK;
- call, interrupt, trap and task gates, task switches through 16- and 32-bit
  TSSs, the I/O permission bitmap, and the IOPL-sensitive instructions in V86
  mode;
- every exception with its 386 error code and fault/trap class, double fault,
  and shutdown on triple fault;
- DR0–DR3, DR6 and DR7 with instruction and data breakpoints, RF and single
  step. MOV to or from DR4 and DR5 follows the reference results.
- TR4-TR7 accept MOV without #UD, with a register or a memory ModRM, as
  the 386's decoder routes them (TR0-TR3 are #UD); each keeps what is
  written. The TLB test function of TR6 and TR7 is not implemented, and
  what the 386's TR4 and TR5 hold is not known. This is a recorded
  deviation; no target software is known to use it (#1730).
- The 386's other undocumented instructions follow its decoder ROM and
  microcode (#1730): ICEBP (F1h) is INT 1 delivered as an exception (no
  IOPL or gate-DPL check, EXT set, DR7.GD cleared, no DR6 bit; DR7 bit 12's
  break to an ICE is ignored), and UMOV (0F 10-0F 13) is MOV. LOADALL
  (0F 07) stops the CPU as not built (Phase 7).

The segment-cache contract for the completed CPU follows the 386:

- A real-mode load of DS, ES, FS, GS or SS (`MOV Sreg`, `POP Sreg`, LDS and
  its kin) updates the selector and sets the base to selector × 16. The
  cached limit, type, DPL, G and D/B stay as they were; P and S are set, as
  Bochs's `load_seg_reg` sets them, so a cache that a null selector's
  protected-mode load left not present is usable again.
- A real-mode CS load (far JMP, CALL, RETF, IRET, an interrupt's or
  exception's delivery) sets the base to selector × 16, the limit to FFFFh,
  D/B=0 and G=0, and access-rights byte 93h (P=1, DPL=0, S=1, read/write,
  expand-up, accessed data segment). This is the 386 rule described by
  Collins. Bochs 3.1 keeps CS's cached limit and access rights instead.
- Clearing PE keeps CS's cache but makes it a writable data segment (P and S
  set, type 3), its DPL, limit, G and D/B kept, as Bochs's
  `handleCpuModeChange` does; the 386's behaviour there is not documented,
  and every return to real mode far-jumps before it matters.
- In V86 mode every segment load sets the base to selector × 16, the limit to
  FFFFh and the attributes to V86 values (Phase 5).
- A protected-mode load replaces the whole cache from the descriptor, with
  the limit scaled by G and the accessed bit set (Phase 2;
  [RTL source](../cores/fes-common/rtl/i386/fes_i386_cpu.sv)). A null
  selector loads a cache with base and limit 0 and access rights 10h, not
  present, which refuses every access.

So unreal mode works for DS, ES, FS, GS and SS. Software loads one of those
segments with a large limit in protected mode and clears PE; its cached limit
and attributes survive every later real-mode reload of that register. They
are replaced when the register is loaded in protected or V86 mode. Under the
386 contract, a real-mode CS load resets CS to limit FFFFh and the access-rights
byte 93h (read/write, expand-up, accessed data segment). DOS
reloads DS and ES on every call, so unreal-mode programs that call DOS depend
on the data-segment behavior, and Ultima VII's Voodoo memory manager runs in
unreal mode. Every data access is checked against the cached limit, and the
cached type (present, readable or writable, expand-down), in every mode, as
Bochs checks them: with a normal real-mode segment, a word access at offset
FFFFh raises #GP (#SS for a stack access), while an unreal-mode data segment
uses its cached extended limit.

The evidence:

- The 386 manual's procedure for returning to real mode
  ([§14.5](https://courses.cs.washington.edu/courses/cse451/25wi/documentation/i386/s14_05.htm))
  first loads CS with a 64K limit before PE is cleared. Its step 3 loads SS,
  DS, ES, FS and GS with 64K-limit, byte-granular (G=0), expand-up (E=0),
  writable (W=1), present (P=1) descriptors. Those descriptors establish the
  limit and data/stack attributes retained by later real-mode loads of those
  registers. Step 6 says the far jump sets CS access rights to appropriate
  values; the manual does not say that a later real-mode CS load preserves an
  extended limit.
- Robert Collins's [segment-cache analysis](https://www.rcollins.org/ddj/Aug98/Aug98.html),
  also cited in Bochs's source comment as an x86.org finding, says that on the
  286, 386 and 486 a real-mode CS load receives fixed real-mode values, while
  other segment registers retain their cached limit and access rights. This
  design follows that 386-specific rule for CS: access-rights byte 93h (P=1,
  DPL=0, S=1, read/write, expand-up, accessed data segment), 16-bit default
  size (D/B=0), byte-granular limit (G=0) and limit FFFFh.
- Bochs 3.1, the lockstep oracle (`REL_3_1_FINAL`, `cpu/segment_ctrl_pro.cc`,
  `load_seg_reg`), keeps limit and access-right attributes on every real-mode
  load, including CS; its real-mode far-transfer path uses that loader. It
  agrees with the design for DS, ES, FS, GS and SS, but differs for CS. It sets
  FFFFh and V86 attributes in V86 mode.
- Neither corpus observes hidden CS limit or access-right state:
  SingleStepTests/80386 has no unreal-mode set yet, and test386.asm has no
  unreal-mode test. This oracle difference is a known limit, not an
  oracle-versus-corpus divergence. The directed unreal-mode test checks the
  RTL's 386 CS rule, and the lockstep gives the oracle the RTL's CS cache
  after each real-mode CS load that Bochs left differing; see the simulation
  [known-limits entry](../cores/fes-common/sim/i386/README.md#known-limits).

### The 386, not the 486

The default identity is `i386dx`. It keeps the answers CPU-detection code
relies on:

- EFLAGS.AC (bit 18) is not writable. That is how software tells a 386 from a
  486.
- No CPUID.
- No CR0.WP: supervisor accesses ignore page R/W protection.
- BSWAP, XADD, CMPXCHG, INVD, WBINVD and INVLPG raise #UD, as does every
  other encoding the 386's decoder rejects: XBTS and IBTS (0F A6, 0F A7),
  which only the B-step 386 ran, and 0F 0D among them (#1701; the 386's
  decoder ROM, reenigne/x86_microcode `80386/decoder23.txt`).
- At reset, DX holds the profile's component and revision ID.

### The i486 identity

`fes_i386_cpu`'s build parameter `I486` (and `pc386_system`'s, which passes
it down) selects a 486SX of a later stepping, with CPUID and without VME, so
without CR4 (tracker [#1962](https://github.com/DeanoC/fes/issues/1962),
Deano's choices of 18 November 2026; slice 2,
[#2044](https://github.com/DeanoC/fes/issues/2044)). It is a build parameter,
not a reset-sampled input: every package builds `I486 = 0`, and at 0 every
486 register, flag, decode and sequence folds away (the two EFLAGS registers
are 18 bits wide again). Whether a runtime strap replaces it is Deano's
decision, open after the
[fit spike](../../../docs/validation/2026-11-18-i486-s1-fit/summary.md).

With `I486 = 1`:

- **Instructions.** BSWAP (one uop, a byte reversal in EX; a 16-bit operand,
  which the PRM leaves undefined, writes a zero low word, as Bochs and later
  parts do); XADD and CMPXCHG, registers and memory, LOCK allowed on the
  memory forms only; INVD and WBINVD, CPL-0 NOPs on caches that are
  coherent; INVLPG, CPL 0, flushing both TLBs whole, which the architecture
  permits, and making no access for its operand; CPUID (below). XADD's and
  CMPXCHG's memory forms start with a load checked and translated as a
  write, as XCHG's is, so a segment or page they cannot write faults, with W
  in #PF's error code, before CMPXCHG's compare writes the flags. CMPXCHG
  always writes its operand, as a 486 does.
- **CPUID.** Leaf 0: highest leaf 1, "GenuineIntel". Leaf 1: EAX the
  signature `0000042Bh` (family 4, model 2 the SX, stepping Bh: a CPUID-capable
  SX stepping), EBX, ECX and EDX zero (no FPU). Above 1: zeros in all four, as
  the Intel486 data book's Appendix B gives it. Bochs's level 4 is a DX4
  (`0480h`, the FPU bit) and answers a higher leaf with leaf 1: both are
  lockstep stops by design.
- **CR0.** NE, WP, AM, NW and CD are stored; the reserved bits read 0 and ET
  reads 1; NW set with CD clear is #GP(0); LMSW changes none of them. WP
  makes a supervisor write obey R/W, in the DTLB's rights check and in the
  walker's. CD and NW have no effect.
- **EFLAGS.** AC (18) and ID (21) are writable by POPFD, IRETD and a task
  switch's load. A real-mode delivery clears AC, as the SDM's INT pseudocode
  and Bochs do (the 1992 PRM's lists only IF and TF); a protected-mode one
  keeps it.
- **#AC (vector 17, error code 0).** At CPL 3 with AM and AC set, a data
  access of 2, 4 or 8 bytes at an address not a multiple of its size, or of
  6 bytes at an odd one; for MOVS (a st2 uop) its store's address too.
  Accesses made at privilege 0 are excepted: system accesses (descriptor
  tables, the TSS) and a delivery's pushes to its new stack. A delivery
  that stays at CPL 3 pushes onto the current stack as CPL-3 accesses, so
  a misaligned push raises #AC. Its error code is 0 even inside another
  event's delivery, without EXT, as the PRM's Table 9-8 has it ("always
  zero"; Deano, 21 November 2026), where Bochs pushes 1. With gate 17
  also to CPL 3 the CPU never leaves the delivery, and neither does
  hardware (Deano, 21 November 2026; CVE-2015-5307). Far pointers,
  BOUND and SGDT are checked as the separate accesses they make. It is
  checked at M1 on the linear address, after the segment's checks and before
  the page walk: the PRM's Table 9-2 ranks alignment faults above page
  faults. Under AM at CPL 3 an access waits in D for an older EFLAGS load.
- **TR3** is storage, as TR4 to TR7 are; none has its test function.
- **Reset.** A machine with the identity resets DX to the signature, CR0 to
  `60000010h` and DR6 to `FFFF0FF0h` (`pc386_system`'s `init_*`). DR6's bit
  12 is then held as on the 386: a MOV to DR6 may set it (Intel SDM vol. 3,
  the debug registers' compatibility notes: on the Intel486 it is possible
  to write a 1 there).
- **Speed.** The governor costs each new instruction at the i486's count on
  every table (governor.toml).

Not in the identity yet: the BIOS clearing CD and NW (with a build
parameter it is a per-identity ROM, with a strap a runtime test, so it waits
for that decision); a `queue32` self-modifying-code profile; and the
386-microcode behaviours no 486 document settles (DR6, RF on #DB, ICEBP, UMOV,
the undefined flags, an SX's ESC with EM clear), which stay the 386's (plan
open question 6). The level-4 directed cases and the lockstep at both
identities are `scripts/test_fes_i486_lockstep.py`.

### Undocumented behaviour

Flags and results the manuals leave undefined follow the i386. Two corpora
decide them:

- [SingleStepTests/80386](https://github.com/SingleStepTests/80386):
  per-instruction real-mode states captured from a 386EX. It does not exercise
  the prefetch queue, interrupts, the trap flag or wait states, and it has no
  protected-mode set yet.
- [test386.asm](https://github.com/barotto/test386.asm): a BIOS-replacement
  test ROM. Its `TEST_UNDEF` set documents i386 results for AAA, AAS, shifts,
  RCL/RCR, BT and others. Its notes cover i386 POPAD, segment PUSH and
  invalid-SIB LEA behaviour. Its README says the ROM was never run on real
  hardware; a contributor reports checking its undefined-flag results against
  a 386SX.

Where they disagree, the choice is a recorded decision naming the case that
decides it, never a silent pick.

### Self-modifying code

A 386 keeps up to 16 prefetched bytes, and its manual requires a jump before
modified code runs. Two profiles:

| Profile | Behaviour |
| --- | --- |
| `coherent` (default) | A store to the bytes of any later instruction already fetched takes effect before that instruction executes. Correct for every program that follows the documented rule. |
| `queue16` | In-flight bytes within 16 bytes after the storing instruction keep their old values. Everything further ahead is coherent. |

`queue16` exists for the anti-debugging idiom that patches the next
instruction and expects the old one to run; a debugger's single step flushes
the queue and exposes the patch. Real 386 queue contents depend on bus timing,
so no profile is exact. It is a per-game core setting. `coherent` is more
coherent than a 386, which runs the bytes it has queued until a jump: code
that detects the prefetch queue, or patches the next instruction to catch a
debugger, takes the patched path under it.

Under both profiles the instruction that stores completes as it was decoded,
as the 386EX does, and a byte the front end has not fetched yet reads new.
Under `queue16` a store past the 16 bytes takes effect for the first
instruction that reaches past them, as a 386 refetches once it runs past its
queue, so a HLT within them still halts. A jump, a fault, an interrupt or an
uncached load's replay ends the window, as a jump empties a 386's queue. The
lockstep checks `coherent` against Bochs and `queue16` against the
SingleStepTests corpus, a 386EX's, whose REP MOVS and STOS over their own
encoding and the bytes after it halt on the HLT the 386EX had queued
([record](validation/2026-10-29-i386-smc.md)).

A DMA write into the bytes in flight restarts the next instruction not yet
begun, under either profile: the first whose first uop has not entered WB
and whose uncached load has not read its device. An instruction restarted
for self-modifying code is not restarted again before it enters WB, so a
stream of DMA writes cannot hold the CPU. A write that lands while it
refetches restarts the instruction after it instead, and may leave it
running bytes from before that write: a bounded staleness, kept for forward
progress.

### FPU

Until the [x87](#x87) phase's last slice every package ships with the
`i386dx+387` identity clear, and with it clear the CPU behaves as a 386 on
an AT board with an empty 387 socket; this section describes that socket.
The 387 itself is `fes_i386_x87`, behind the identity: slice 2 builds its
state, interface, AT error path, loads, stores, register forms, constants
and the environment and save layouts, and slice 3 adds the arithmetic -- add,
subtract, multiply, the compares, FRNDINT, FSCALE and FXTRACT, under
precision as well as rounding control. Divide, square root and the
remainders are slice 4's and the transcendentals and BCD slice 5's
([#1768](https://github.com/DeanoC/fes/issues/1768)). Intel's 386 hardware reference requires
pull-up resistors on the data bus when no coprocessor is fitted, and a
386DX-33 with an empty socket writes FFFFh for FNSTSW
([OS/2 Museum](https://www.os2museum.com/wp/learn-something-old-every-day-part-xviii-how-does-fpu-detection-work/)).
So:

- CR0.ET is 0 after reset, and MOV to CR0 can change it, as on the 386DX.
- EM, MP and TS act as architected. ESC raises #NM when EM or TS is set. WAIT
  raises #NM only when MP and TS are both set. Software FPU emulators and lazy
  FPU context switching rely on this. The evidence:
  - The 386 manual's
    [§11.1](https://courses.cs.washington.edu/courses/cse451/25wi/documentation/i386/s11_01.htm)
    says "If, when interpreting one of the ESC instructions, the CPU finds TS
    already set, it causes exception 7", and its
    [§4.1.3](https://courses.cs.washington.edu/courses/cse451/25wi/documentation/i386/s04_01.htm)
    says the processor "tests TS when interpreting coprocessor instructions".
  - The summary list in §11.1.5.1 names only EM, or MP and TS together, for
    ESC. It is narrower than the section's own TS paragraph, and this design
    follows the TS paragraph.
  - Bochs, the lockstep oracle, does the same: `BxNoFPU` in
    `cpu/proc_ctrl.cc` raises #NM on EM or TS, and WAIT in `cpu/fpu_emu.cc`
    raises it only on TS with MP. Intel's later SDM table for EM, MP and TS
    gives the same answer for TS alone: an FPU instruction raises #NM and WAIT
    executes.
  - Neither corpus covers it, since SingleStepTests/80386 leaves out D8–DF.
- Otherwise ESC instructions complete without an FPU exception of their own and
  never raise IRQ13. WAIT does nothing.
- On a tested 386DX-33 with an empty 387 socket, FNSTSW to memory and FNSTCW
  write FFFFh; FNSTSW AX sets AX to FFFFh. FNSTENV and FNSAVE write their
  16- or 32-bit layouts: the CPU-maintained instruction and data pointer fields
  contain their tracked values, while fields supplied by the absent FPU are
  all ones. The same test found that FST and FIST memory forms do not write
  their destinations. Other absent-387 store forms, including FBSTP, remain
  uncharacterized and have no result prescribed here.
- Forms that read memory (FLD, FILD, FBLD, FLDCW, FLDENV, FRSTOR, and
  arithmetic with a memory operand) do the read and discard the data.
- Only forms that actually access memory get normal segment and page checks.
  Thus an invalid address faults for the forms above that read memory and for
  the FNSTSW, FNSTCW, FNSTENV and FNSAVE forms that write memory; the no-write
  FST and FIST forms do not access or check their destination.
- Other register forms, FNINIT and FNCLEX do nothing.

FNSAVE, FNSTENV, FRSTOR and FLDENV are microcode loops over the 387's 16- or
32-bit layouts, and an 8- or 10-byte operand's read takes a uop for each
dword or word; the other forms are one uop. With this behaviour, Intel's
FNSTSW check, the FNSTCW high-byte check and BIOS POST detection report no
coprocessor. The all-ones values apply to fields the 386 writes on behalf of
the absent FPU, not every byte of an environment or save image and not forms
that perform no memory access. Boards that skipped the pull-ups returned other
values, so all-ones for those fields is a recorded fidelity choice, like the
PC/XT's FFh for unclaimed reads.

## Platform constraints

| Item | Value | Source |
| --- | --- | --- |
| Device | 5CSEBA6U23I7: 41,910 ALMs (83,820 COMB cells), 553 M10K, 112 DSP blocks | [RISC-V QoR](../cores/fes-riscv/qor.md); DSP count from the Cyclone V SE A6 device table |
| Compilers | Yosys and nextpnr-mistral with the GPU router, one lock per core. The i386 routes in #1115, #1141 and #1143 use Yosys `238eac9a49`, nextpnr `bd7a1c0d` and Mistral `8fcc4cb4`. The lock now shares Yosys `d273c1cb` (yosys#81) with pc386; full old/new lockstep and frontend checks cover the compiler move ([dated record](validation/2026-11-22-yosys81-pin-bump/README.md)) | [i386 lock on main](https://github.com/DeanoC/fes/blob/main/sources/misteross/cores/fes-common/rtl/i386/toolchain.lock), [Yosys pin record](https://github.com/DeanoC/fes/blob/main/sources/misteross/docs/validation/2026-10-25-i386-yosys-238eac9a49.md) |
| CPU clocks seen | Pipelined RV32I cores 79.7–83.6 MHz in the QoR harness; the sealed `fes.riscv` system 75–79 MHz | [RISC-V QoR](../cores/fes-riscv/qor.md) |
| i386 Phase 1 spikes | Historical four-seed isolated endpoints, in MHz; F1–Q share the front-end route, D and AG share pre-DC D+AG, and M2 is separate. The #1095 ranges use the older Yosys `3a5accbd`. The later record-RTL reroute on Yosys `d4ac300d9d` measured F1 83.0–105.6, F2 82.6–87.8, L1 89.5–93.2, L2 89.2–94.5, Q 78.7–82.5, D 85.8–90.1 and AG 85.5–95.7. The M2 control spike is 97.8–106.5 MHz (one seed below 100); it was not re-routed for that RTL. These routes predate DC and the data-port freeze | [#1095](https://github.com/DeanoC/fes/pull/1095), [toolchain-lock record](validation/2026-10-25-i386-toolchain-lock.md) |
| Memory clocks seen | HPS DDR and SDRAM domains ship at 100 MHz; RAM-test experiments reached about 117–118 MHz; 130 MHz is unresolved | [RAM tester](../cores/fes-ramtest/README.md), [dated records](README.md#dated-records) |
| HPS DDR | 256 MiB core window at `0x30000000`; port 0 is 128-bit, ports 1 and 2 are 64-bit; about 1,570 MB/s measured on port 0 and 700 MB/s on each of the others at 100 MHz. Linear scaling gives about 1,250/560 MB/s at the 80 MHz target, 980–1,020/440–455 at the historical 62.6–64.8 MHz #1115 route, and 1,090–1,170/486–521 at the current 69.43–74.40 MHz far-transfer route | [HPS DDR](../../../docs/hps-ddr.md), [kit diagnostic](../../../docs/validation/2026-09-27-hps-ddr-kit-diagnostic.md), [far-transfer record](https://github.com/DeanoC/fes/blob/main/sources/misteross/docs/validation/2026-10-26-i386-far.md#result) |
| RAM rules | M10K reads are synchronous (producers reject asynchronous M10K); current producers forbid MLAB | [Architecture](architecture.md) |
| DSP | A recipe may permit DSP cells, as the [Atari ST shell](../scripts/build_fes_atari_st_oss.py) does; the RISC-V recipe forbids them. This CPU's recipe permits them | Producer scripts |

Rules that follow, checked in review and against every routed critical path:

1. No stage has an M10K output and a 32-bit carry chain in series. The routed
   RISC-V critical path was exactly that series.
2. No stage has two dependent carry chains.
3. Small tables (register file, segment caches, TLBs, return stack, store
   buffer) are flip-flops. Large arrays are M10K with a registered address and
   one cycle of read latency. No LUT RAM.
4. One clock drives the CPU, its caches and the DDR port. About 80 MHz is the
   target suggested by the isolated front-end spikes; the latest whole-CPU
   nextpnr routes used here are 69.43–74.40 MHz, with D, Q, DC and DC limiting
   seeds 1–4. The sealed clock is whatever routes. The machine derives every
   guest time base (PIT, VGA dot clocks, governor reference) from fractional
   enables parameterised by the sealed frequency, so the clock is a speed
   result, never a compatibility input.
5. Do not change the architecture to chase a few MHz before a routed
   measurement says where the path is.
6. Use DSP blocks wherever they save logic or cycles: the integer multiplier,
   AAM and AAD, and the x87 multiplier and wide shifts.
7. In the stage where an M10K output arrives, it feeds at most equality
   compares and a way select. That is M2's shape. Its earlier control spike
   routed at 102–110 MHz; the later i386-lock control routes were 97.8–106.5
   MHz, with one seed below 100. M2 was not re-routed for the record RTL.
   Decoding M10K data waits for the next stage: the first front end, with seven
   LUT levels of length decode behind the M10K, routed at 70–74 MHz on the
   pre-correction RTL.
8. A stage with a 32-bit carry chain has at most two LUT levels before the
   chain and one after it. The first AG, with four or five levels before and
   two after, routed at 77–81 MHz.
9. Each cut is re-measured with the spike harness before the next one is made.
   The 78.7–82.5 MHz isolated Q range is historical and predates DC and the
   data-port freeze. The latest whole-CPU route used here, the far-transfer
   slice, is 69.43, 70.48, 74.40 and 70.34 MHz: D limits seed 1, Q seed 2, and
   DC seeds 3 and 4. Its average is 71.2 MHz; about 80 MHz remains a target,
   not the measured clock. Seed 1's D path is the far-pointer selector
   displacement (`dc` → `ag_disp`), a 32-bit carry chain; seeds 3 and 4 are
   D's issue into `dc` through the sequencer's three-way input select. Moving
   the selector displacement sum into DC or AG's rows is the next cut. The
   start-after-next idea for Q ([#1097](https://github.com/DeanoC/fes/issues/1097))
   can be reconsidered if Q continues to limit after these measured cuts
   ([far-transfer record](https://github.com/DeanoC/fes/blob/main/sources/misteross/docs/validation/2026-10-26-i386-far.md#result)).
10. A Quartus 17.0.2 fit of the same Yosys netlist helps separate RTL limits
    from OSS-flow limits. Under the accepted FES policy, a labelled `quartus`
    build may ship alongside the `oss` build when complete sign-off results
    differ significantly. The i386 measurements motivate this comparison;
    eligibility follows the complete passing sign-off seed sets in the
    [Quartus-built cores policy](../../../docs/design/quartus-cores.md).
    Variant recipe and package-selection support is still rollout work, so
    this fit remains an oracle/check until that path lands ([#1112](https://github.com/DeanoC/fes/pull/1112)).
    An RTL cut is worth making when it lifts the Quartus figure too; a gap
    that only nextpnr shows belongs to the flow and goes to its fork.
    From the memory path on, until the CPU works, Quartus at its best
    ([#1184](https://github.com/DeanoC/fes/pull/1184)'s mapping) is the
    i386's timing reference and no new nextpnr routes run. The gap between
    the flows is a project of its own after bring-up
    ([DeanoC/fes#1235](https://github.com/DeanoC/fes/issues/1235), with
    [DeanoC/nextpnr#300](https://github.com/DeanoC/nextpnr/issues/300)).

### The clock on each flow

Whole-CPU routes, seeds 1–4. The nextpnr and Quartus results in each row use
the same RTL input; #1115, #1141 and #1143 use Yosys `238eac9a49`.

| Round | nextpnr `bd7a1c0d` | Quartus 17.0.2 (oracle) | Limiter |
| --- | --- | --- | --- |
| Before the EX cut ([#1112](https://github.com/DeanoC/fes/pull/1112)) | 57.8–62.4 MHz | 85.2–88.8 MHz | EX on both |
| After the EX cut ([#1115](https://github.com/DeanoC/fes/pull/1115), historical) | 62.6–64.8 MHz | 96.3–100.8 MHz | D on nextpnr; Q, D and EX within 4 MHz on Quartus |
| After the D cut ([#1124](https://github.com/DeanoC/fes/pull/1124), [record](https://github.com/DeanoC/fes/blob/main/sources/misteross/docs/validation/2026-10-25-i386-d-cut.md)) | 68.6–74.6 MHz | 100.4–103.3 MHz | EX on nextpnr; Q on Quartus |
| After the second EX cut ([#1127](https://github.com/DeanoC/fes/pull/1127), [record](https://github.com/DeanoC/fes/blob/main/sources/misteross/docs/validation/2026-10-26-i386-ex-cut2.md)) | 71.8–83.3 MHz | 102.8–106.1 MHz | D or Q on nextpnr; Q on Quartus |
| Earlier near-stack slice after its review fix ([#1141](https://github.com/DeanoC/fes/pull/1141), [record](https://github.com/DeanoC/fes/blob/main/sources/misteross/docs/validation/2026-10-26-i386-stack.md#the-review-fix-routed-and-on-the-netlist)) | 68.89, 70.38, 74.12, 68.02 MHz | 103.69, 99.80, 99.44, 102.13 MHz | AG, DC, Q, Q on nextpnr; Q on every Quartus seed |
| Far-transfer slice ([#1143](https://github.com/DeanoC/fes/pull/1143), [record](https://github.com/DeanoC/fes/blob/main/sources/misteross/docs/validation/2026-10-26-i386-far.md#result)) | 69.43, 70.48, 74.40, 70.34 MHz | 103.73, 98.34, 100.78, 104.47 MHz | D, Q, DC, DC on nextpnr; Q on every Quartus seed |
| Memory path, slice 1 ([#1230](https://github.com/DeanoC/fes/pull/1230), [record](validation/2026-10-28-i386-memory-path.md#quartus)); Quartus with #1184's mapping at 120 MHz | 47.50, 48.70, 48.51, 48.40 MHz | 99.85, 100.76, 99.59, 101.19 MHz; after its review fix 98.85, 101.39, 94.82, 97.71 | D, D, MEM, MEM on nextpnr; EX, Q, F1, Q on Quartus; after the fix F1, Q, MEM, EX |
| Self-modifying code, slice 2 ([#1234](https://github.com/DeanoC/fes/pull/1234), [record](validation/2026-10-29-i386-smc.md#quartus)); Quartus as slice 1 | 43.99, 38.12, 44.80, 43.36 MHz | 99.96, 100.40, 98.73, 101.14 MHz; with both review fixes 99.99, 99.57, 102.12, 99.44 | MEM, MEM, EX, MEM on nextpnr; F2, D, F2, Q on Quartus; with the fixes F2, Q, EX, Q |

- **Far-transfer nextpnr result:** the four seeds average 71.2 MHz. D limits seed 1,
  Q seed 2, and DC seeds 3 and 4.
- **Far-transfer Quartus result:** the four seeds average 101.8 MHz; every seed is
  Q-limited. Seed 2 is 98.34 MHz and the other three are above 100 MHz.
- **The memory path's Quartus result:** slice 1 averages 100.3 MHz, against
  102.2 for its base fitted the same way. Q limits two seeds, EX one, and
  the L1I's hit select into F1 one. Its review fix averages 98.2: the fix's
  own logic, in M1, costs nothing measurable, and the L1I's hit select,
  which it does not change, falls 3 to 4 MHz and limits two seeds. Its
  nextpnr routes average 48.3 MHz, against the base's 61.5: wire, which
  Quartus does not show. Slice 2, the self-modifying-code check, averages
  100.1 MHz, and 100.3 with both slices' review fixes; that L1I hit path,
  into F2, limits two of its seeds before the fixes and one after.
- **The last nextpnr clock before the memory path** is 69.43–74.40 MHz, the
  far-transfer slice's, not the historical 62.6–64.8 MHz #1115 result. About
  80 MHz remains a target. The place-and-route gap remains tracked as
  [DeanoC/nextpnr#300](https://github.com/DeanoC/nextpnr/issues/300).

The area budget is in [budgets](#budgets).

## What game code spends time on

These facts drive the choices below.

1. **16-bit real-mode code**, most titles of the era. It uses segment-override
   and 66h prefixes, far CALL and RETF (large-model compilers make every call
   far), real-mode segment loads (LES, LDS, MOV ES) and BIOS/DOS INT calls.
2. **V86 under a memory manager.** EMM386-class managers keep paging on and send
   every software interrupt and IRQ through the IDT to a ring-0 monitor, which
   reflects it to the real-mode handler. Paging cannot be a slow path, and
   protected-mode interrupt entry and IRET to V86 matter.
3. **Flat 32-bit code.** Doom-class renderers: IMUL/IDIV fixed point,
   SHLD/SHRD, table lookups and pointer-increment inner loops.
4. **Blits.** REP MOVSD and REP STOSD into system RAM and into VGA memory;
   planar (Mode X) writes and latch copies that read VGA memory.
5. **Timing.** PIT, retrace polling, IRQ0 reprogrammed to tens of kHz for sample
   playback, and delay loops that are calibrated once or hard-coded.
6. **Self-modifying code.** Compiled sprites, patched loops and the occasional
   prefetch-queue trick.

## Microarchitecture

Single-issue, in-order, twelve stages. An x86 instruction with a memory operand,
read-modify-write included, goes through the pipeline once: decode at DC,
address at AG, load at M1–M2, ALU at EX, store at WB. That is the 486's shape
with stages cut for this FPGA. Complex instructions run microcode routines
that issue micro-operations (uops) into the same pipeline.

```mermaid
flowchart LR
    BTB[BTB and return stack] --> F1
    F1[F1 fetch] --> F2[F2 way select] --> L1[L1 length classes]
    L1 --> L2S[L2 lengths and ends] --> Q[Q select and align]
    Q --> DC[DC decode and address mode] --> D[D register reads and issue]
    D --> AG[AG address and early ALU]
    AG --> M1[M1 L1D and DTLB] --> M2[M2 tag check and load data]
    M2 --> EX[EX ALU, shift, multiply, divide] --> WB[WB commit]
    WB --> WBUF[Write buffer] --> L2[L2 128 KiB]
    F2 -. miss .-> L2
    M2 -. miss .-> L2
    L2 --> DDR[HPS DDR port 0]
    DMA[Machine DMA] --> L2
    WB --> IO[MMIO and I/O ports]
```

The table describes the full CPU architecture; only the slices described above
are implemented. Most endpoint ranges are from historical four-seed isolated
spikes: F1–Q share each front-end route, D and AG share a pre-DC D+AG route,
and M2 is a separate control route. They are not independently routed stages
and do not include DC or the data-port freeze. The current whole-CPU clock is
in [the clock table](#the-clock-on-each-flow); the latest D and DC stage
endpoints are recorded in the [far-transfer record](https://github.com/DeanoC/fes/blob/main/sources/misteross/docs/validation/2026-10-26-i386-far.md#result).

| Stage | Work | Timing budget | Per-stage endpoint fmax (historical isolated spikes unless noted) |
| --- | --- | --- | --- |
| F1 | Choose the fetch address: sequential, BTB, return stack or redirect. Read L1I data and tags, the BTB and the ITLB. | One 28-bit incrementer and a 4:1 select into M10K address registers | 83.0–105.6 MHz |
| F2 | Compare L1I tags with the ITLB page in eight replicated hit sets, select a way, register 16 bytes, and hold the block until its memory response is ready. A BTB hit redirects F1. | M10K output, equality compares, way mux: M2's shape. No decode, no carry chain | 82.6–87.8 MHz |
| L1 | Run the 16 per-byte length decoders on F2's register and register each byte's length classes. | Decoder logic from flip-flops; no M10K output, no carry chain | 89.5–93.2 MHz |
| L2 | Sum each byte's classes, for every 66h/67h accumulator variant, into its length, end and next-half bit; write the fetch buffer. | Small sums built from LUTs; no carry chain | 89.2–94.5 MHz |
| Q | Pick the stored end at the current start by the accumulator's flags, check availability, strip the last prefix, rotate the instruction bytes. | 32:1 select of a stored end; no add in the loop | 78.7–82.5 MHz, slowest isolated front-end endpoint |
| DC | Decode Q's instruction and address mode into a `decoded_t` record, including immediate, displacement, memory and segment controls; hold it in the two-entry `dc`/`dc_skid` buffer. | Opcode and address-mode logic; no carry chain | 70.0–75.8 MHz in the latest far-transfer whole-CPU stage report |
| D | Read GPRs and segment bases, select forwarded operands from a per-GPR table, scale the index, check hazards and issue the decoded uop; governor gate and CS-limit checks. | Register and forwarding muxes, index scale, and the far-selector displacement add; one 32-bit carry chain from `dc` to `ag_disp` | 69.4–77.4 MHz in the latest far-transfer whole-CPU stage report; 85.8–90.1 MHz in the historical pre-DC D+AG route |
| AG | Take the operands registered by D plus at most one late operand; compute the linear address and offset; run the early ALU; resolve early branches; adjust ESP; check the fetch and instruction breakpoints. | Last 3:2 row and compression, one carry chain, one select | 85.5–95.7 MHz (address unit, D+AG route) |
| M1 | Read L1D data (index from linear bits 11:5); compare the L1D tags, read as the uop entered M1, with the physical page and register the hit; look up the DTLB; check the segment limit; compare data breakpoints. | M10K output and equality compares into a register; DTLB CAM; the limit compare is the only carry chain | — |
| M2 | Select the way M1's hit names; merge bytes from older in-flight stores; decide faults and the memory type. | M10K output, a way select, muxes; no carry chain | 97.8–106.5 MHz (control spike, with M2's tag compare; fixes RTL, not re-routed for record RTL) |
| EX | Consume operands prepared in M2, including aligned and extended load data; late ALU and shifter, with shift controls decoded in M2 and shift flags applied a cycle later from WB; issue multiply and divide; resolve branches; check descriptors. | Byte rotate, one carry chain, result mux; the shifter stays off the flag path | 66.6–70.0 MHz on nextpnr, 97.2–105.5 on Quartus in the historical #1115 whole-CPU route |
| WB | Retire in order: registers, EFLAGS, stores to L1D and the write buffer, I/O and uncached accesses, exceptions and interrupts, self-modifying-code checks. | Control only | — |

When a load's bytes are not ready, D through WB hold together until they
arrive. Both D forwarding tables, `fes_i386_dops` and `fes_i386_dfwd`, hold
with those stages. WB flushes and redirects wait for this freeze too.

### Latencies

| Case | Cycles |
| --- | --- |
| One-uop instruction | 1 |
| Prefixes (66, 67, segment, REP, LOCK) | The last before the opcode is free; each earlier one costs 1. The 0F escape is part of the opcode. |
| Load-op (`ADD r, [m]`) or read-modify-write (`ADD [m], r`) | 1 |
| LES, LDS, LSS, LFS or LGS | 1 extra cycle vs MOV r, m in the current fixed sequence ([far-transfer record](https://github.com/DeanoC/fes/blob/main/sources/misteross/docs/validation/2026-10-26-i386-far.md#cycle-costs)) |
| Load result into the next instruction's ALU | 0 extra after the bytes arrive |
| Load result into the next instruction's address | +2 after the bytes arrive |
| Early-ALU result into an address | 0 extra |
| Late-ALU result into the next instruction's address | +3 |
| Any of the three results above used as a scaled index | +1 on its row |
| Predicted taken branch | One fetch bubble, normally hidden by the fetch buffer: a DEC and a taken JNZ loop runs in 2.0 clocks an iteration ([BTB record](../../../docs/validation/2026-11-06-i386-phase4-btb/summary.md)) |
| Mispredict resolved at AG / at EX | +7 / +10; DC adds one cycle to every redirect ([#1124](https://github.com/DeanoC/fes/pull/1124)) |
| Taken branch the BTB does not predict | Resolved at EX, redirected from WB: the target retires 11.3–12.2 clocks after the branch in game code, 20–28 after an indirect or protected-mode far one ([Phase 4 profile](#phase-4-speed)). A predicted branch that is not taken costs the same |
| Fetch check's replay | A flush and a restart at the instruction, as an uncached load's, without serial issue |
| Redirect to the next instruction's issue | 6 cycles measured, 7 in 12 of 56 prefix-free runs; the DC cut adds one cycle ([#1124](https://github.com/DeanoC/fes/pull/1124)) |
| Load bytes not yet returned | Freeze D through WB, including both forwarding tables, until the bytes arrive ([data-latency record](https://github.com/DeanoC/fes/blob/main/sources/misteross/docs/validation/2026-10-26-i386-data-latency.md)) |
| Push or pop immediately after another push or pop | 1 cycle; ESP forwarding adds no wait in the latency-free run ([#1141](https://github.com/DeanoC/fes/pull/1141)) |
| Pop immediately after push | At least 2 cycles for the load-after-store ([#1141](https://github.com/DeanoC/fes/pull/1141)) |
| Flag reader (ADC, SBB, Jcc, SETcc, RCL, RCR, LAHF, CMC, LOOPE, LOOPNE) right after a shift or rotate | +1, held at D; shift flags apply from WB ([#1115](https://github.com/DeanoC/fes/pull/1115)) |
| Access inside one 32-byte line, any alignment | 0 extra |
| Access crossing a line / a page | +1 / +1 and a possible walk |
| L1 miss that hits L2 | About 6–8 (estimate) |
| L2 miss | DDR latency plus two beats (estimate; full-path measurement pending) |

### Performance estimate

Assumptions for cache-resident integer game code, from before the RTL ran
games. The measured profile in [Phase 4](#phase-4-speed) replaces them: DOOM's
timedemo runs at CPI 2.54, of which taken-branch redirects are 0.87.

| Contribution | CPI |
| --- | ---: |
| Base, one uop per instruction | 1.00 |
| Extra prefixes | 0.03 |
| Mispredicts: 18% branches, 10% mispredicted, about 8 cycles on average | 0.14 |
| Load-to-address and late-ALU-to-address stalls | 0.08 |
| Late scaled-index stalls | 0.01 |
| Flag readers right after a shift or rotate | about 0.045 (99,743 pairs in the latency-free reruns of seeds 1 and 2, about 2.1M retirements; [EX-cut record](https://github.com/DeanoC/fes/blob/main/sources/misteross/docs/validation/2026-10-25-i386-ex-cut.md#cost)) |
| Microcoded instructions beyond their first uop | 0.10 |
| L1 misses that hit L2: 0.5 accesses per instruction, 3% miss, 8 cycles | 0.12 |
| L2 misses: 0.5% of accesses, about 400 ns, which is 32 cycles at 80 MHz | 0.08 |
| Total | about 1.61 |

At 80 MHz, 80 / 1.61 is about 50 million instructions per second; at the
current 69.43–74.40 MHz nextpnr range, with a 400 ns L2 miss taking about
28–30 cycles, the estimate is about 43–46 million.
Taking about 2 CPI for a 486 on the same code, which is also an estimate, a
486DX2-66 retires about 33 million. These are cache-resident model estimates,
not results on the verification benchmark set, so they establish neither the
per-benchmark minimum nor the 1.5× geometric-mean target. The two L stages cost
about 2% against the nine-stage pipeline first drawn.

The L2-miss row is a budget. The bare DDR port's median first data is about
185 ns ([#1076](https://github.com/DeanoC/fes/pull/1076)); the CPU's path
through L2 is still to measure.

### Alternatives rejected

| Alternative | Why not |
| --- | --- |
| Dual issue (Pentium U/V) | Two length decodes per cycle double the front end's critical loop. Two AG and cache ports and a four-times-larger forwarding network cost clock and area, and 386-scheduled game code pairs poorly. Revisit only with measured single-issue profiles. |
| Cycle-exact 386 | Slower than the hardware allows, and the games still need a speed setting. |
| Multicycle microcoded core | The shape of the yardstick this design exists to beat. |
| Decoded-uop or trace cache | Parallel per-byte length decode handles x86 length cheaply. The M10K is better spent on L2. |
| Write-back L1D | Write-through, the 486's choice, keeps DMA reads and self-modifying-code detection simple. A coalescing write buffer and the L2 absorb the store traffic. |
| Virtually tagged L1D | EMM386 maps one physical page at several linear addresses, and the aliases would go stale. |
| Lengths predecoded into the L1I's spare bits | Two spare bits per byte cannot hold a length for every operand- and address-size variant, and fills would need the decoders anyway. A separate stage would add one cycle to recovery. The L split moved AG/EX mispredict penalties from +4/+7 to +6/+9; adding DC makes the current penalties +7/+10, about 0.054 CPI or 3% at the estimate's branch rate. |
| Splitting AG into two stages | Every address-forwarding penalty would grow by a cycle, and the early ALU's zero-cycle forward into the next address would be lost. Moving forwarding and scaling into D keeps both. |
| More front-end cuts toward 100 MHz now | The three early rounds measured 69.74–74.35 MHz for the pre-correction first-slice front end, 61.43–67.54 MHz after the cuts, and 76.1–86.0 MHz after the front-end fixes on an older Yosys lock. The current far-transfer whole-CPU route is 69.43–74.40 MHz, with D limiting seed 1, Q seed 2, and DC seeds 3 and 4; D's seed-1 path includes the far-pointer selector displacement carry chain. The start-after-next idea for Q ([#1097](https://github.com/DeanoC/fes/issues/1097)) can be reconsidered if Q continues to limit after the measured D and EX cuts ([rule 9](#platform-constraints)). |
| Translation on the HPS | Not a CPU core, and capped by the Cortex-A9. |

## Front end

### Fetch and L1I

Fetch works in linear addresses (CS base plus EIP). L1I is 16 KiB, 4-way,
32-byte lines, physically tagged and indexed by linear bits 11:5. A way is one
4 KiB page, so the index needs no translation. F2 registers 16 bytes per
cycle; L1 decodes their length classes and L2 writes the bytes and lengths
into a 32-byte fetch buffer. F2 holds its registered block until the memory
response is ready; a miss can empty L2 while Q crosses the buffer halves, so
Q's stored availability must withhold instructions that reach into a missing
half. The ITLB has 8 fully associative entries in flip-flops, looked up in F1
on the chosen block address beside the L1I's read; a miss starts the shared
page walker ([Phase 5](#itlb-and-fetch)).

F2 compares the ITLB page in eight replicated hit sets, one per two bytes, so
no hit drives more than 16 way-select bits. Each set compares against its own
kept copy of the page register, because Yosys merges identical logic even on
kept wires ([DeanoC/yosys#51](https://github.com/DeanoC/yosys/issues/51)). In
the pre-`mem_ready` routes, the replicas did not lift F2, which measured
78–89 MHz; their extra load cost F1, which fell from 100–139 to 88–95 MHz.
F2's remaining limit is still to trace.

Fetch may run ahead of the CS limit. D checks `EIP + length - 1 <= CS.limit`
for each instruction and raises #GP only for an instruction that would
execute. In 16-bit code EIP does not wrap at 64 KiB: past FFFFh it faults
under a 64 KiB limit and runs on under a larger one, as Bochs's does. A taken
near branch, call or return checks its target against the limit and raises
#GP at the branch.

The L1I tags are a dual-port M10K. Port A serves fetch. Port B serves fills,
the self-modifying-code snoop and L2 back-invalidation. The M10Ks Yosys maps
have one read port, so the first memory slice keeps a second copy of the
tags for the snoop, written with the first, and holds valid bits in
flip-flops, which DMA, FLUSH or reset clears at once and a store on the edge
after its commit. Until paging,
the ITLB's page is the linear one with A20M applied.

### Prediction

- **BTB (built, [Phase 4 slice 2](#slices)):** 512 entries, two ways of 256
  sets, in M10K (`fes_i386_btb`). An entry belongs to the 16-byte block that
  holds a branch's last byte: it is indexed by linear bits 11:4 and tagged
  with bits 31:12. It holds that byte's offset, the branch's linear target,
  a 2-bit counter and whether the branch is unconditional. It covers Jcc,
  LOOP, LOOPE, LOOPNE, JCXZ, JMP rel and CALL rel, and near RET and JMP and
  CALL r/m (below).
  - **Fetch.** F1 reads the BTB with the L1I. F2 compares the tags and
    registers its choice. An entry counts only if its branch's last byte is
    at or past the offset fetch entered the block at: a redirect's or a
    target's offset, else 0. When both ways count, one predicted taken
    wins, then the one that ends first. A taken entry sends F1 to its target
    on the next edge, in place of the sequential block it loaded with F2's
    pass: one bubble.
  - **Buffer and Q.** The fetch buffer fills its halves alternately from the
    redirect's half, not by address, so the target's block follows its
    branch's block. Each half keeps its block's lookup and whether the block
    follows the one before it. Per byte and variant, a register says the
    instruction there ends where a half's entry says its branch ends.
    Q then goes on at the target's offset in the next half: one select bit
    and a 2:1 in its loop.
  - **D.** The instruction after a predicted branch gets the branch's own
    target EIP, EIP plus length plus displacement, wrapped by operand size,
    a three-input add beside D's next EIP.
  - **Resolution.** EX resolves the branch as before. WB redirects only when
    the branch is taken and was not predicted, or was predicted and is not
    taken. A matched branch's retirement updates its counter. A taken one
    that was not matched allocates an entry with the counter at 2, in a way
    taken in turn. The two ways can hold two branches of one block.
  - **Checks.** Nothing in an entry is trusted. AG checks each
    instruction's fetched linear address against CS.base plus its EIP. Q
    flags an instruction whose bytes, or a prefix consumed at a half's last
    byte, run into a half that does not follow (`xbad`). Either marks the
    instruction `FAULT_REPLAY` at once, so it touches no memory, and WB
    replays it without serial issue and clears the BTB sets that sent fetch
    there. This one check covers a wrong target, code changed under an
    entry, a non-branch where an entry ends, and an entry from the other
    code size. It replaces the plan's DC type check.
  - **queue16.** The profile predicts nothing, since a taken branch there
    must refetch as the 386's queue does.
  - **Self-modifying code.** With prediction, the bytes after WB's
    instruction are no longer one run of lines. The check compares a store's
    or DMA write's line with the lines of the instructions in Q, DC and D to
    EX, and of the blocks the front end holds or loads next.
- **Return stack (built, [Phase 4 slice 3](#slices)):** 16 linear return
  addresses in one MLAB (one write port, asynchronous read; #1581 S2) and a
  top pointer, in the front end (`fes_i386_ras`). It predicts near RET (C3h, C2h).
  - **Entries.** The BTB keeps an entry for every near RET and CALL rel, with
    a bit for each and the CALL's operand size. WB allocates a RET's entry as
    it does a taken branch's, always taken.
  - **Fetch.** When F2 passes on a block whose chosen entry is a CALL rel's,
    the stack pushes its return address on the next edge. A 16-bit CALL pushes
    CS.base plus the low 16 bits of the next EIP; a 32-bit CALL pushes the
    full fall-through linear address. When it is a RET's, F1 goes to the top,
    which the stack pops.
    Only a block F2 passes on moves the stack, and only once. The top's
    16:1 select feeds only F1's predicted block register and the half's
    target field. Nothing changes in Q's loop: Q goes on at the target's
    offset as for any predicted branch.
  - **D and EX.** Q gives the RET the target's linear address. D gives the
    next instruction that address less CS.base as its EIP, not wrapped by
    operand size. EX compares the EIP the RET pops with it. A RET that was
    not predicted, or whose target differs, redirects to the popped target as
    a mispredicted branch does. A RET that faults never redirects through
    this compare.
  - **Why EX checks.** The fetch check cannot catch a wrong return target.
    The next instruction's EIP comes from the address fetch went to, so it
    passes by construction. The fetch check still covers a RET entry where
    no RET ends, and EX's compare covers the target.
  - **Recovery.** Pushes and pops at F2 are speculative. WB keeps the
    committed pointer: near CALLs committed (CALL rel and CALL r/m) less
    near RETs, modulo 16. Every redirect flushes everything younger than
    WB and sets the front end's pointer to that count. The redirecting
    branch in WB commits on the same edge and is counted; a fault's or an
    interrupt's redirect commits nothing. The selects key on the registers
    `redirect_linear`'s do.
  - **Unpredicted CALLs.** A near CALL the front end did not push always
    redirects at WB: a CALL rel or CALL r/m the BTB missed. So does a CALL
    r/m predicted to another target, whose push was right. On that redirect
    WB writes its return address at the new top, truncating the next EIP for a
    16-bit CALL before adding CS.base, as in the speculative push.
  - **Entries are not repaired.** A wrong path's push over a live entry
    costs a later misprediction, never a result.
  - **Overflow and underflow.** The pointer wraps. A seventeenth CALL
    overwrites the oldest entry, so the RETs out of deep recursion predict
    wrongly once the stack has wrapped. A RET past the bottom predicts
    whatever entry the wrap gives. Both redirect at EX.
  - **Programs that drop or rewrite a return address.** These are a CALL
    whose callee pops its address and jumps (`POP AX`; `JMP AX`), an
    `ADD SP` past it, a store over it, or a `PUSH`; `RET` with no CALL. Each
    leaves the stack out of step with the program. The next RETs predict
    wrongly and redirect, until a redirect sets the pointer back to WB's
    count. That count is out of step too, so a program that drops return
    addresses keeps a shifted stack until its returns run out. The cost is
    redirects, never results.
  - **Interrupts, exceptions and far transfers.** INT, IRET, far CALL,
    RETF, task switches and mode changes neither push nor pop. Their
    redirect or flush sets the pointer back like any other, and a handler's
    own CALLs and RETs balance. A CS change flushes the front end. An entry
    left from another CS base then predicts the wrong linear address, and
    EX's compare redirects it.
  - **queue16.** Nothing is predicted. WB writes no BTB entry, so no
    entry pushes or pops.
- **Indirect JMP and CALL (built, [Phase 4 slice 5](#slices)):** near JMP
  and CALL r/m (FFh /4, /2) are predicted to the target they last went to.
  - **Entries.** WB writes an always-taken entry at every indirect JMP's or
    CALL's retirement, with the target it went to, as it does a RET's. A
    CALL's entry has the call bit, so F2 pushes its return address as for a
    CALL rel. The BTB, the return stack and the fetch buffer are unchanged.
  - **D and EX.** As after a RET, D gives the next instruction the predicted
    target's linear address less CS.base as its EIP. EX compares the EIP the
    JMP or CALL computes with it (RET's compare, `peip`). A JMP or CALL that
    was not predicted, or whose target differs, redirects to the computed
    target, and WB writes that target into the entry. Only a CALL r/m's
    last uop, the jump, carries the prediction.
  - **Checks.** The fetch check passes the target by construction, as after
    a RET, so EX's compare is the target's check. The fetch check still
    covers an entry where no branch now ends. A JMP or CALL whose target is
    past CS's limit faults at EX and never redirects through the compare.
  - **Policy.** Last target only, no history. In DOOM's bench window 98.9%
    of indirect CALLs and every indirect JMP go to their site's last target
    ([the slice's record](../../../docs/validation/2026-11-08-i386-phase4-indirect/summary.md)).
- **Real-mode and V86 far transfers are branches.** Fetch is linear, and in
  these modes a far CALL, JMP or RETF sets the CS base to selector × 16 with no
  descriptor read. In the current Phase 1 slice, far transfers are plain taken
  branches without BTB or return-stack prediction, so they pay the normal
  redirect cost. In the proposed full design, the BTB and return stack predict
  the linear target; the CS update travels with the uop and is verified at EX.
  Large-model 16-bit code can then take no pipeline flush for a far call or
  return. Protected-mode far transfers run microcode and serialize.
- A change of default operand size (CS.D) flushes the front end.
- Later, if measured counters are poor: a gshare direction table.

### Length decode and alignment

The x86 length is the front end's critical loop: the next start is this start
plus the length found at this start. The design breaks the loop.

1. F2 registers each 16-byte block. In L1, 16 per-byte decoders work out the
   instruction that would start at each byte, reading up to four following
   bytes. Each decoder recognises one prefix and the 0F escape ahead of the
   opcode, and registers that byte's length classes: prefix and run flags,
   opcode and fixed-immediate bytes, ModRM bytes per address size, and the
   size-dependent immediate and offset flags. L1 takes the previous block's
   bytes 12–15 from L2's register, since that block may not have reached the
   buffer yet.
2. L2 sums each byte's classes for every 66h/67h accumulator variant into its
   length, end and next-half bit, and writes the fetch buffer. CS.D and the
   byte's own prefix are folded in; a change of CS.D already flushes.
3. Q selects the stored end at the current start, by the accumulator's flags
   and then by start: one instruction per cycle, with no add in the loop.
4. The aligner rotates the instruction to its opcode and passes the stripped
   prefix as flags. A run of prefixes is consumed one byte per cycle into the
   prefix accumulator until one prefix remains. The 486 charges a cycle for
   every prefix; this design charges for all but the last.

Phase 1 checked L1 and L2 together against the oracle on every opcode, ModRM,
SIB and single-prefix combination in both default sizes, and checked each of
the four accumulator variants, with no mismatch. Prefix-free code issues one
instruction per cycle through both stages
([#1095](https://github.com/DeanoC/fes/pull/1095)).

Why there are two L stages:
- Decoding straight from the M10K output in F2 routed at 70–74 MHz on the
  pre-correction RTL ([rule 7](#platform-constraints)).
- A single L stage then routed at 61–68 MHz
  ([#1091](https://github.com/DeanoC/fes/pull/1091)).
- Split, L1 and L2 route at 90–94 MHz. The split costs a cycle on every
  redirect.

The I-cache's ×40 spare bits stay unused: two bits per byte cannot hold a
length for every size variant.

Q reads a registered availability bit per byte and variant, as part of its
select. An intermediate split-L A/B measured 73–78 MHz with it and 76–82
without; the final front-end-fixes range was 76.1–86.0 MHz, and the current
i386-lock reroute is 78.7–82.5 MHz. It costs L2 about 10%. It stays until Q's
next change, which should drop it
([#1097](https://github.com/DeanoC/fes/issues/1097)).

**Requirement when fetch can stall.** Q's availability for the next half
assumes a release whenever Q is in that half. That term matters only when L2
is empty as Q leaves a half. `frontend_tb.cpp`'s `stallable_fetch_stream`
holds block 2 across the half release: over 100 response-wait cycles, Q waits
at the boundary for 82 cycles, issues no instruction early, then issues one
10-byte cross-half MOV that matches Bochs
([front-end fixes record](validation/2026-10-25-i386-phase1-front-end-fixes.md)).
This covers the empty-L2 case in the memory-model bench. The integrated L1I
slice must repeat it with real misses.

## Decode and microcode

The uop is the pipeline's only instruction format:

| Field | Content |
| --- | --- |
| Operation | ALU, shift, multiply, divide, branch, segment, system or special |
| Registers | Up to two sources and one destination among the GPRs, microcode temporaries T0–T7, and segment and control registers |
| Size | 8, 16 or 32 bits, with AH–BH byte selection |
| Immediate | 32 bits |
| Memory | None, load, store or read-modify-write; size; segment; displacement; address size; locked; system access (descriptor, TSS and page-table accesses use supervisor rights at any CPL) |
| Flags | Read and write masks over CF and the OF/SF/ZF/AF/PF group |
| Control | Branch condition and prediction; end of x86 instruction; fault behaviour |

**One-uop instructions:** MOV except to or from a segment register in protected
mode and to or from control, debug and test registers; every ALU operation in
every r/m form; INC, DEC, NEG, NOT, TEST, CMP, LEA; PUSH and POP of registers
and immediates; near JMP, CALL, RET and Jcc; LOOP and JCXZ; SETcc, MOVZX,
MOVSX; shifts and rotates, SHLD and SHRD included; BT with a register bit
offset; CBW, CWDE, CWD, CDQ; the flag set and clear instructions; real-mode
and V86 segment loads from a register.

**Fixed sequences,** decoded without the microcode ROM, include POP to memory,
XCHG, LES/LDS/LFS/LGS/LSS in real mode and V86, real-mode far JMP/CALL/RETF,
and LEAVE. A far pointer in memory loads its selector into T0 and offset into
T1 in separate uops before the transfer. A direct far CALL's first uop is a
stack probe; a memory far CALL loads the pointer first, then probes. After the
probe, the call pushes CS, pushes the next EIP, then performs the far jump. The
probe reads and checks the lower return-address slot before either push; the
later CS push checks the higher slot as the first write. If the stack cannot
hold the full return address, the call faults without writing anything
([far-transfer record](https://github.com/DeanoC/fes/blob/main/sources/misteross/docs/validation/2026-10-26-i386-far.md#what-the-386ex-does)).

**Microcode routines:** PUSHA and POPA; ENTER; MUL and DIV, which issue to their
units; the string instructions, one uop per element; INT, INTO, BOUND and IRET;
protected-mode segment loads (descriptor fetch, checks, accessed bit);
protected-mode far transfers and gates; task switches; exception and interrupt
entry; CR, DR and TR moves; LGDT, LIDT, LLDT, LTR and the rest of the system
group; LAR, LSL, VERR, VERW, ARPL; BCD adjust; XLAT; BT, BTS, BTR and BTC with
a memory operand and a register offset; HLT.

The microcode ROM is M10K, about 2,048 words of 80–96 bits (16–24 blocks,
estimate). A script generates it from a source table and checks every entry
point and microbranch target. Microcode branches resolve at EX and drain the
pipeline at that point, so they appear only on slow paths. A one-uop
instruction never microbranches.

### String instructions

The string sequencer in D issues one uop per element. A MOVS uop carries both
addresses: AG computes the source (DS:ESI, or the override) and the destination
(ES:EDI) with its two adders. The load runs at M1–M2 and the store at WB. The
sequencer keeps its own copies of ESI, EDI and ECX while it runs, so REP MOVS
and REP STOS issue an element every cycle. REPE and REPNE CMPS and SCAS issue
ahead of the flag result. Uops past the terminating element are discarded at
WB, and their loads take a fault only if they would have retired. Interrupts
are taken between elements with ESI, EDI, ECX and EIP consistent.

Later option, measured first: line-wide REP MOVSD and STOSD when both sides are
cacheable RAM, the direction flag is clear and no limit or page boundary is
near.

### Segment writes

In real mode and V86 a segment write's new base is selector × 16. It is ready
where the selector is: at AG for a register source, after M2 for a load such
as LES. It forwards to younger uops like a GPR result. A protected-mode
segment load holds younger uops that name that segment until its
descriptor-cache write retires.

## Registers, address generation and the early ALU

- **GPRs:** eight 32-bit registers in flip-flops with byte-lane writes. Eight
  registers, byte writes and four read ports suit flip-flops, not the M10K
  file the RISC-V uses. A byte or word write merges into the old value, which
  is an implicit source.
- **Segment registers:** six, each with selector, base, limit and attributes.
  At load time each also stores its limit already adjusted for 1-, 2- and
  4-byte accesses, its expand-down bounds, and `base[31:16] + 1`. The limit
  check at M1 is then one compare.
- **Forwarding:** D reads registers, selects forwarded values from the M1, M2,
  EX and WB pipeline registers, and scales the index, so AG starts from
  registered operands. D keeps a per-GPR table, written a cycle ahead from the
  tags of the uops in AG–EX, of where each register's youngest value will be,
  so it picks base and index by register number with no tag compare. **Both
  forwarding tables follow the pipeline:** when a late load freezes D through
  WB, `fes_i386_dops` and `fes_i386_dfwd` hold their state with those stages;
  neither table may advance while its producers are held. One value per uop can
  still arrive late: a result
  finished in the cycle the uop leaves D (the previous uop's early-ALU result,
  load data from M2 or a late-ALU result from EX). It enters AG's last 3:2 row
  as a base or an unscaled index. A late scaled index waits one cycle in D
  instead. Uops in M1 and M2 capture late-ALU results from the EX result bus by
  register tag, so EX has no wide forwarding mux.
- **Address adders:** AG computes
  `linear = segment base + base + (index << scale) + displacement` with 4:2
  compression and one carry chain. In parallel it computes
  `offset = base + (index << scale) + displacement` for the limit check. Phase
  1's first AG put the five-way forwarding mux and the scaling in front of the
  compression and routed at 77–81 MHz; that is why D now does both
  ([rule 8](#platform-constraints)).
- **16-bit wrap without a second chain.** With a 16-bit address size the offset
  wraps at 64 KiB but the linear sum must not carry the wrap. Correct and raw
  linear addresses differ only in bits 31:16. AG adds the base's low 16 bits to
  the 16-bit operands for linear bits 15:0, takes the wrap count from bits
  17:16 of the offset adder, and picks bits 31:16 from the stored `base[31:16]`
  or `base[31:16] + 1` by the carry left after removing the wrap. The two
  chains run in parallel. The high-half choice depends only on the shorter
  16-bit sums, so after the 32-bit chain AG adds just the address-size select.
  `[si+bx]` with BX = FFFFh then costs nothing.
- **Stack:** PUSH, POP, CALL and RET compute the new ESP or SP at AG; SS.B
  selects the width. ESP is an early result, so back-to-back pushes do not
  stall.
- **Early ALU (as built, Phase 4 slice 6):** AG's address adder gives the
  result of a uop that is a sum of registers and a constant, so a younger
  address or operand takes it from the M1 register as it takes a 32-bit LEA's.
  - **Forms.** One-uop instructions with no memory operand that write a GPR:
    at a 32-bit operand size ADD r, imm and ADD r, r2 (r + imm, r + r2), INC
    and DEC (r + 1, r − 1), MOV r, imm and MOV r, r2; at 16 bits ADD r, imm,
    INC and DEC. DC sets the uop's base, index and displacement from its
    registers and immediate (`decoded_t ealu`), so D's forwarding and AG's
    adder need no new input.
  - **16 bits.** The sum wraps as a 16-bit address does, and the result
    keeps the register's high half: the late value's, else D's
    (`fes_i386_dfwd base_hi`), as a 16-bit stack's ESP does.
  - **When.** The uop is early only when D's address forwarding has its
    operands (`lea_stall` clear). Otherwise it is an ordinary late uop and
    runs at EX: the early ALU never makes D wait.
  - **EX.** EX still computes every result and the flags from its own
    operands, so WB retires the same values in order and exceptions stay
    precise. The early value only forwards.
  - **Not built.** SUB, ADC, SBB, the logic ops, a 16-bit LEA, MOVZX and
    MOVSX, and the 16-bit ADD r, r2 and MOV. In DOOM's and 3DBench's
    profiles they wait on loads or are rare. Jcc and LOOP still resolve at
    EX.
- **Load forwarding (as built, Phase 4 slice 6b):** a load whose result is
  its load data, whole, forwards that data to a younger address as soon as
  M2 has it (`fes_i386_dfwd`'s load kind, `pipe_t ldfwd`).
  - **Forms.** MOV r32 and POP r32 from memory, and MOVZX r32, whose load
    data is zero above its size. A 16-bit load keeps its register's high
    half, and MOVSX and a load-op change the value in EX, so they stay late.
  - **When.** D issues the younger uop while the load is in M2, and AG takes
    the value late from the EX register's load data (`pipe_t ld`), not its
    result. While the load is in EX, D takes the value from that load data
    too: the table keeps, per GPR, whether its EX value is load data or EX's
    result, as a POP's register and its ESP are in EX together. A late scaled
    index still waits one cycle in D.
  - **Data operands.** Unchanged (`fes_i386_dops`): a load is not early
    there, and EX takes its value through its own bypass.
- **Early branches:** a Jcc whose flags are ready at AG, and a LOOP or JCXZ whose
  ECX is ready there, resolve at AG.

## Memory pipeline

### L1D

16 KiB, 4-way, 32-byte lines, virtually indexed (linear bits 11:5) and
physically tagged. The data is two 32-bit banks, even and odd dwords, so any
access of up to four bytes inside a line takes one cycle at any alignment.
Six- and eight-byte accesses (far pointers, descriptors) take two. A far
pointer uses two uops through T0 and T1: its offset and selector are separate
accesses, and each part is checked on its own. RETF checks the selector stack
slot using the operand size
([far-transfer record](https://github.com/DeanoC/fes/blob/main/sources/misteross/docs/validation/2026-10-26-i386-far.md#what-the-386ex-does)). A later one-load 16-bit LES-family form could
read all four bytes in one access, with the high half from `pipe.ld`. A
line-crossing access takes two passes; a page-crossing access translates both
pages.

Write-through with no write allocate. A store hit updates the array at WB
through the data M10K's second port, and every store enters the write buffer.
A load miss stalls the pipeline until the critical dword arrives from L2.
The lookup tags are read for AG's address as the uop enters M1, and M1
registers the hit, so the D to WB freeze waits only on registers: the freeze
reaches every enable, and with an M10K output and the valid bits' 128-way
select ahead of it the first slice routed at 36 MHz against the base's 61
([record](validation/2026-10-28-i386-memory-path.md#timing)).

### DTLB and paging

- 16 entries, fully associative, in flip-flops at M1. Each entry's physical
  page is compared with the four L1D tags in parallel with the linear-page
  CAM, so the hit's path gains two LUT levels and no select
  ([Phase 5](#dtlb)). M1 registers the matching physical page for M2, which
  decodes the memory type from it. With paging off the linear page is the
  physical page.
- The hardware walker reads the PDE and PTE through the L1D's slow path like
  any data. It sets the A and D bits with a locked read-modify-write, only
  for a uop that is the oldest, and raises #PF with CR2 and the error code
  ([the walker](#the-walker)).
- 386 rules: a CR3 write flushes every entry; no INVLPG outside `i486-isa`; no
  global pages; supervisor writes ignore R/W. The TLB is not coherent with
  page-table stores, as on a 386.
- Later, if walks show up in profiles: a second-level TLB. The Phase 5
  census found 16 entries miss on at most 0.47% of data accesses, so none is
  planned.

### A20

A20M masks physical bit 20 after translation, before M1's tag compare and
the memory-type decode; under paging it masks each DTLB and ITLB entry's
page as it is compared ([Phase 5](#dtlb)). Caches are physically tagged and
the TLBs hold unmasked pages, so toggling A20 needs no flush. The I/O write that toggles it (port 92h or the keyboard controller)
already completes at commit.

### Stores and forwarding

- A load at M2 merges, byte by byte, data from older stores that have not yet
  written the array; the youngest older store wins. The match is by physical
  address, and only a store's bytes that write RAM count: read-only RAM and
  holes drop the store, and a device answers for itself.
- The write buffer holds four 32-byte line entries with byte masks and
  coalesces sequential stores, so REP STOSD fills whole lines. A load that
  misses L1D checks it; in the first memory slice it waits for the entries
  holding its line to drain.
- A committed store enters the write buffer a cycle after it retires, from
  a commit register, so the buffer's logic never waits on the freeze; the
  commit register counts as part of the buffer for whatever waits on it.
- A load cannot take bytes from the store directly ahead of it: when the
  load is in M2 that store is in EX, which computes its data in the same
  cycle. So D holds a load for one cycle behind a store in AG, and the store
  is in WB when the load reaches M2. Since Phase 4's slice 4, D holds it only
  when the two may share a byte ([the store-to-load check](#the-store-to-load-check)).
- I/O instructions and uncached loads drain the write buffer first. A DMA
  buffer written before the OUT that starts the DMA is then visible to the
  device. A locked operation does not: the bus interface serves DMA in the
  buffer's order, so with DMA the only other master nothing can see the
  difference.

### The store-to-load check

D holds a load behind the store in AG only when a byte of each may be the
same physical byte (`store_hazard`, `st_near`). As built:

- **What it compares.** Bits 11:0 of the linear address, modulo 4096. Two
  bytes are the same physical byte only if these bits agree:
  - A20M masks bit 20 and the reset alias moves bits 31:16.
  - Paging, when it is built, keeps a page's offset.
  So linear and physical addresses agree in these bits, and a load and a
  store through two aliases of a byte (A20M, the reset alias) still wait.
- **Granularity.** Bytes. The load's bytes are L to L + nl − 1 and the store's
  S to S + ns − 1, so they may meet when L − S, modulo 4096, is between
  −(nl − 1) and ns − 1. D checks e = L − S + nl − 1 ≤ nl + ns − 2. Only the
  bits' agreement counts, so a load 4 KiB from the store waits for nothing it
  needs.
- **Where the address comes from.** D works out bits 11:0 from what it hands
  AG: the segment term, the row, the last operand and the displacement
  (`d_lo`). A store keeps its value as it enters AG (`ag_slo`).
  - When a late value from M1, EX or WB replaces the last operand, those bits
    are not known at D, on either side, and the load waits as before. This
    covers a load through ESP right after a push, since the push writes ESP
    from AG.
  - The sum is 12 bits wide and needs no carry chain from AG's adder. The
    store's side is a register.
- **Misaligned and page-crossing accesses.** Each byte counts where it lands.
  Modulo 4096, an access that crosses a line or a page needs nothing
  more.
- **Segment wrap.** A 16-bit offset wraps at 64 KiB, a multiple of 4096, so
  bits 11:0 of each byte are the same either way. A linear address that
  wraps at 4 GiB is the same.
- **Strings and REP.** A string element's offset is the engine's register
  copy, the displacement in D's sum, so its bits 11:0 are exact. A MOVS
  element is a load whose store goes with it (st2), never a store D holds a
  load behind. STOS and INS elements are stores, and the next load is
  checked against each of them.
- **Uncached loads, MMIO and I/O.** Nothing changes. Memory type is not known
  at D, and the check does not need it:
  - An uncached load reads its device only as the oldest uop. A store in EX
    or WB makes it replay, whether D held it or not, and the write buffer
    drains first.
  - M2's merge takes only bytes that write RAM, so a load never takes a byte
    from an MMIO store.
  - IN, OUT, INS and OUTS run at commit after the write buffer drains, and
    nothing younger issues before they retire.
- **Forwarding.** None is added. A load that may meet the store waits one
  cycle, as before, and then M2 merges the store's bytes from the WB
  register. One that cannot meet it follows directly. M2's merge does not
  compare it with that store, because no byte can match.
- **Self-modifying code.** The check is unaffected. It is made at a store's
  commit, against the lines in flight, whatever loads do.

### Memory types

The machine programs a memory-attribute map:

| Range | Attribute |
| --- | --- |
| 0–640 KiB, and 1 MiB to the top of RAM | Cacheable RAM |
| 640 KiB–1 MiB, per 16 KiB | RAM, read-only RAM (shadowed ROM: cacheable, writes dropped), uncached MMIO, or hole |
| Top of RAM to 4 GiB | Hole, except `FFFF0000–FFFFFFFF`, a read-only alias of the `F0000` shadow for the reset fetch |

A hole reads FFh and drops writes.

Uncached loads can have side effects (a VGA read loads the latches), so they
never run speculatively. An uncached load reads its device only as the oldest
uop: EX and WB hold nothing, or only earlier uops of its own instruction that
neither store, end an instruction or REP element, branch, fault, multiply nor
divide, and no interrupt is being taken. Then nothing older can flush it, and
once the write buffer has drained every older store has reached its device.
D through WB only ever hold together, so a load cannot wait at M2 for older
uops to retire: one that reaches M2 behind them takes no data and replays
instead. Every uncached load waits a cycle in M2 first and decides then, so
the freeze never waits on this test. WB restarts its instruction, as a fault would, and D issues that
instruction one uop at a time until it ends, so the load comes back as the
oldest. Microcode writes nothing architectural before its last uop that can
fault, so a restart is safe wherever a fault is, with two exceptions that
repeat what they did with the same values: POPA writes each GPR as its load
retires, and a restart pops them again; ENTER with a nesting level, whose
pushes precede its frame copies, repeats those pushes when a copy from MMIO
restarts it. Loads that only check a slot (probes) or reload an operand
(the multiply and divide unit's) read nothing. Uncached stores post in order
at commit to the MMIO port, which accepts one store per cycle into a FIFO.
Planar VGA logic sits behind it, in the machine.

**Open divergence: a shift or rotate of a memory operand by zero.** The CPU
makes the read-modify-write's write, of the byte it read; Bochs, the
lockstep's oracle, makes none. On RAM the write changes nothing. On a device
it may: in VGA's planar modes the write modes, the bit mask and the latches
act on the byte written. Whether a 386 makes that write cycle for a count of
zero is not known here (the 386 manual says only that the flags are left
alone). Until a 386 bus trace, or a reference that decides it, settles it,
the lockstep's mixing device takes the CPU's byte
([memory path record](validation/2026-10-28-i386-memory-path.md#the-review-fix)).

The machine's FLUSH request invalidates L1 and writes back and invalidates L2.
The machine uses it when it changes the attribute map (shadow RAM control).
The L2 controller serves FLUSH and DMA without the pipeline, so both complete
whether the CPU is running, halted, in shutdown or held in reset.

### I/O

IN, OUT, INS and OUTS run at commit, after the write buffer drains, never
speculatively. In protected mode with CPL > IOPL, and always in V86, microcode
checks the TSS I/O bitmap. An I/O access completes no sooner than the
machine's device timing allows; the CPU never shortens it. Delay loops built
from port accesses, such as OPL status reads after a register write or port
80h writes, keep their length at any CPU speed.

### Locked operations

LOCK, XCHG with memory, descriptor accessed-bit updates and page-table A/D
updates hold the L2's DMA port between their read and their write.

## L2 and coherence

- The first memory slice has no L2 yet: the L1s fill straight from port 0,
  the write buffer drains there, and the bus interface serves DMA in the
  buffer's order and invalidates both L1s' sets on a DMA write
  ([memory slices](#memory-slices)).
- L2 is 128 KiB, 4-way, 32-byte lines, write-back, and inclusive of L1I and
  L1D. Tags and state are M10K. Data is 128 bits wide, two beats per line. A
  hit returns the first dword in about 4–6 cycles (estimate).
- L2 is the point of coherence. Machine DMA (8237 channels for the floppy and
  Sound Blaster, and any later bus master) reads and writes physical memory
  through the L2's DMA port. A DMA access first drains any write-buffer entry
  for its line, so it is ordered after every committed store. A DMA write then
  back-invalidates any L1 copy; a DMA read sees dirty L2 data. L1D is
  write-through, so nothing newer hides there.
- Guest RAM is in HPS DDR, not the SDRAM addon. L2 misses and write-backs use
  `fes.memory.hps-ddr` port 0. Guest RAM defaults to 16 MiB with a 64 MiB
  maximum, leaving the rest of the window to the machine for disk images and,
  if it chooses, video memory. Existing shells give the display plane port 0.
  Guest RAM needs port 0's 128-bit width for its line fills; whether the plane
  moves to port 2 or shares port 0 is the
  [machine design](https://github.com/DeanoC/fes/pull/1077)'s decision.
- Why DDR: the RAM tester scanned the whole window on all three ports on Kit
  A, and the Spectrum cores load tapes from DDR on both kits. FES has no
  qualified SDRAM pad timing; the [PC/XT notes](../cores/fes-pcxt/README.md)
  list it as open. Port 0 measured about 1,570 MB/s at 100 MHz (about
  1,250 MB/s at 80 MHz, 980–1,020 MB/s at the historical #1115 route's
  62.6–64.8 MHz, and 1,090–1,170 MB/s at the current 69.43–74.40 MHz
  far-transfer route); the addon's 16-bit bus at 100 MHz peaks at 200 MB/s. DDR
  returns a 32-byte line in two beats once data
  starts, where the SDRAM needs 16 beats plus row opening, about 22 cycles. No
  addon is needed.
- The check: if DDR's first data takes much more than about 400 ns (40 cycles
  at 100 MHz, 32 at 80 MHz, 25–26 at the historical #1115 route's 62.6–64.8
  MHz, and 28–30 at the current 69.43–74.40 MHz far-transfer route), or Linux
  activity makes it erratic, revisit the choice. The RAM tester measured the
  bare ports on Kit A at 100 MHz
  ([#1076](https://github.com/DeanoC/fes/pull/1076)):

  | DDR port 0 first data | Linux idle | Under load |
  | --- | --- | --- |
  | Median | 18–19 cycles | 19–29 cycles |
  | Slowest 1% | 47–51 cycles | 64–87 cycles |

  The worst read seen was 135 cycles. Typical reads pass the 40-cycle check,
  but the tail does not. The full-CPU
  Phase 1 check still needs to measure line fills through the CPU path on both
  memories; the current slice exercises memory operands through a latency
  model, but not L1D/L2 fills from DDR or SDRAM. The SDRAM would then become a
  faster tier in front of DDR, not a replacement. DDR jitter costs speed only; nothing
  in the machine times itself by memory latency.
- **Self-modifying code:** every committed store looks up the L1I tags through
  port B and invalidates a hit on the edge after it. Fetch is sequential with
  no prediction and every redirect comes from WB, so the instructions in
  flight after the one in WB are one run of lines, from CS.base + EIP to the
  block F1 loads next. Each committed store, and each DMA write, compares its
  line with that run, by line bits 19:5 as two carry chains, with registers
  in and registers out. A hit restarts an instruction after it through the
  uncached load's replay path: the next one under `coherent` or for DMA, once
  the storing instruction ends, or for DMA at once while WB is empty between
  instructions and the next has read no device; under `queue16`, none for a
  store within or behind the 16 bytes after the storing instruction, and the
  first one to reach past them otherwise. The restart refetches after the L1I
  has cleared the line, and the fill waits for the store's write-buffer
  entry. With prediction the run is no longer one stretch, and the check
  needs the predicted path's lines; with the L2, DMA writes into code take
  the same check and the L2 back-invalidation.

### Memory slices

Phase 1 builds the memory path in slices, each with its RTL and netlist
lockstep, the FreeDOS boot on the RTL CPU and a record timed with Quartus:

1. **L1I, L1D and the bus interface on port 0**
   ([record](validation/2026-10-28-i386-memory-path.md)): both L1s as above,
   filled straight from port 0; the write buffer; uncached MMIO with replay;
   read-only RAM and holes; DMA and FLUSH; the store snoop of the L1I.
2. **Self-modifying code in flight**
   ([record](validation/2026-10-29-i386-smc.md)): each committed store and
   DMA write against the lines of the instructions from F2 to WB, the
   `coherent` and `queue16` profiles.
3. **L2**: 128 KiB between the L1s and port 0, DMA and FLUSH through it, a
   CPU reset that keeps it; write-buffer forwarding to a missing load.
4. **The kit's line fills**: the DDR check above through the CPU path on
   both kits, and whatever Quartus then asks of F2's hit path (a registered
   hit, as M2's), and critical word first.
5. **TLBs and paging** come with Phase 5 ([its slice 1](#phase-5-v86-paging-and-task-switches)).

Slice 1's nextpnr routes are 13 MHz below its base, on wire, every stage
alike. Quartus fits it within 2 MHz of its base
([record](validation/2026-10-28-i386-memory-path.md#quartus)). So the freeze's
distribution and the memory system's placement belong to the nextpnr project
after bring-up, not to a memory slice.

## Execute

- **Late ALU:** add, logic and flags. ZF comes from the operands rather than from
  the sum, which avoids a 32-input NOR after the carry chain.
- **Shifter:** a 64-bit funnel shifter for SHLD, SHRD and the 33-bit RCL/RCR,
  with counts masked to five bits as on the 386, in one cycle. A flag consumer
  immediately after a shift or rotate waits one extra cycle at D for the flags
  applied from WB ([#1115](https://github.com/DeanoC/fes/pull/1115)).
- **Multiplier:** MUL and IMUL at 8, 16 and 32 bits on DSP blocks, pipelined over
  three cycles; only dependent uops wait. The two- and three-operand IMUL
  forms use the same unit.
- **Divider:** radix-2 non-restoring with leading-zero skip, at most 34 cycles for
  32 bits (estimate; a 386 takes 38 for DIV r32). Divide by zero and quotient
  overflow raise #DE on the DIV itself. Later, if profiles show divide time
  (perspective-correct renderers divide often): a DSP-assisted divider that
  refines a reciprocal estimate by multiplication and then corrects the
  quotient and remainder exactly.
- **Bit scan:** BSF and BSR use a one-cycle priority encoder. The destination for
  a zero source follows the corpora.
- **BCD:** AAA, AAS, DAA and DAS are one uop each with the i386's undefined-flag
  results. AAM and AAD use the divider and multiplier; AAM 0 raises #DE.
- **Branch check:** actual direction and target against the prediction. A
  mismatch redirects F1 and discards younger uops.
- **Descriptor check:** type, DPL, RPL, CPL and present checks in one cycle for
  microcode segment loads and gates.

## Commit, exceptions and interrupts

- WB retires in order. GPRs, EFLAGS, EIP, segment caches and control registers
  change only there.
- A fault travels with its uop and is taken at WB: flush, then the microcode
  exception routine. Fault and trap classes, error codes, double fault and
  shutdown follow the 386 (built in Phase 2's second slice). Shutdown
  asserts SHUTDOWN, which the machine turns into a CPU reset as an AT does.
- **A CPU reset keeps memory.** `reset` is driven by the machine after
  SHUTDOWN, from the 8042 or from port 92h. It first lets the write buffer
  drain into L2, then clears the pipeline, the TLBs and both L1s. The L2 keeps
  its lines, dirty ones included, as RAM survives a real 386 reset. Only
  `cold_reset`, the machine's start, clears the L2. Without this, a
  triple-fault reset would lose stores still held only in the L2; the
  [machine design](https://github.com/DeanoC/fes/pull/1077) found the gap.
- INTR is sampled at instruction boundaries, with the one-instruction shadow
  after MOV SS, POP SS and STI. NMI is edge-triggered and blocked until IRET.
  The INTA handshake returns the vector from the machine's PICs.
- Instruction breakpoints compare the instruction's linear address at AG,
  not at D, whose slack Phase 4 used ([Phase 5](#debug-registers)). Data
  breakpoints compare the linear address and size at M1. Reporting, RF and TF
  follow the 386 rules.
- HLT idles the pipeline until INTR, NMI or reset. Governor debt pays down
  while halted.

## Machine interface

The CPU is one module with these ports. The machine owns everything behind
them. The first memory slice builds the memory, DMA, MMIO, A20M, FLUSH and
attribute-map ports (`fes_i386_cpu`): its memory port is port 0 itself, with
no L2 between, and `cold_reset` empties the write buffer.

| Port | Direction | Contract |
| --- | --- | --- |
| `clk`, `reset` | In | One clock. `reset` is the CPU reset to the 386 reset state: it drains the write buffer and keeps the L2's contents |
| `cold_reset` | In | Machine start: also clears the L2 |
| Memory | Out | L2 to `fes.memory.hps-ddr` port 0: 32-byte line reads and write-backs, guest physical addresses offset into the window |
| DMA | In | Physical byte, word and dword reads and writes through L2, coherent with both L1s |
| MMIO | Out | Uncached dword reads with byte enables (blocking) and posted writes (in order, one per cycle into the machine's FIFO) |
| I/O | Out | IN and OUT of a byte, word or dword at commit; the machine signals completion after device timing |
| Interrupts | In/out | INTR level, NMI edge, INTA request and the returned vector |
| A20M | In | Masks physical bit 20 |
| SHUTDOWN | Out | Triple fault or shutdown |
| FLUSH | In | Invalidate L1; write back and invalidate L2. Completes while the CPU runs, is halted, is in shutdown or is held in reset |
| Attribute map | In | The memory-type table above |
| Profile | In | `i386dx` or `i486-isa`, `coherent` or `queue16`, sampled at reset |
| Governor | In | Preset (its reference cost table, frequency, wait states and bus), frequency override and turbo, sampled at reset; `GOV_N`/`GOV_D`, 100 kHz as a fraction of the clock ([speed control](#speed-control)) |
| FERR, IGNNE | Out/in | x87 milestone |
| Trace | Out | Retirement trace for simulation and kit diagnostics |

Requirements on the machine that matter for speed:

- VGA memory sits behind the MMIO FIFO with local-bus behaviour, not ISA
  timing. Real ISA VGA cards were a bottleneck. Reproducing their wait states
  belongs to the governor, not the bus, and it charges them
  ([speed control](#speed-control)).
- Suggested for the machine: VGA memory on DDR port 1 until the SDRAM addon is
  qualified. Real ISA VGA reads were slow, so DDR latency costs little there.
- I/O devices keep their ISA-era access timing ([I/O](#io)).
- PIT, RTC, VGA dot clocks and audio derive from the sealed clock by
  fractional enables and never stop while the CPU stalls.

## Speed control

Some games of the era run their logic in delay loops, or calibrate once and
then overflow on a fast CPU; Turbo Pascal's CRT unit is the known case. The
governor (`fes_i386_governor`, [RTL README](../cores/fes-common/rtl/i386/README.md#speed-governor))
slows the CPU without changing any result.

- **Modes:** `max`, and reference presets 286-12, 386SX-16, 386DX-25,
  386DX-33, 386DX-40, 486DX-33 and 486DX2-66. A preset is a timing table, a
  frequency, a wait-state charge and a data bus width
  ([`governor.toml`](../cores/fes-common/rtl/i386/governor.toml)), and a
  per-game setting may move the frequency. A turbo control switches between
  the chosen preset and `max`: at launch since [#1357](https://github.com/DeanoC/fes/issues/1357);
  while running is [#1358](https://github.com/DeanoC/fes/issues/1358).

  | ID | Preset | Table | Frequency | Wait states | Bus |
  | ---: | --- | --- | ---: | ---: | ---: |
  | 0 | `max` | — | — | — | — |
  | 1 | 286-12 | 80286 | 12 MHz | 1 | 16 |
  | 2 | 386SX-16 | Intel386 | 16 MHz | 1 | 16 |
  | 3 | 386DX-25 | Intel386 | 25 MHz | 0 | 32 |
  | 4 | 386DX-33 | Intel386 | 33.3 MHz | 0 | 32 |
  | 5 | 386DX-40 | Intel386 | 40 MHz | 0 | 32 |
  | 6 | 486DX-33 | i486 | 33.3 MHz | 0 | 32 |
  | 7 | 486DX2-66 | i486 | 66.7 MHz | 0 | 32 |

  The wait states are starting points; Phase 3 tunes the presets by play.
- **Mechanism:** each instruction WB retires adds its reference cycle cost to
  a debt counter. Costs come from the 80286, Intel386 SX and DX, and i486
  data-sheet timing tables in real mode, with their next-instruction term
  taken as one, one clock more for an address of base, index and
  displacement, a per-preset wait-state charge per memory bus cycle (a
  read-modify-write makes two), and for the 16-bit bus of the 286 and SX
  presets a second bus cycle (two clocks and its waits) per dword access. A
  branch WB takes charges the taken count. A REP string charges each element
  as it retires and its base as it ends. A count the instruction's bytes do
  not give takes a typical value (the middle of an early-out multiply's
  range). I/O and VGA memory accesses also charge the period AT's ISA bus
  time (below). A fractional enable at the preset frequency pays the debt
  down;
  the debt stops at zero, so time the CPU spends waiting (I/O, memory, HLT)
  banks nothing. D stops issuing new x86 instructions, and new REP elements,
  while the debt exceeds a window of 64 reference cycles, which keeps
  interrupt latency and pacing smooth. Prefixes, and the 386's and 486's
  queue and cache effects, are not charged.
- **ISA bus time:** the data sheets' counts assume a zero-wait-state local
  bus. On a period AT an 8-bit ISA cycle took six bus clocks and a 16-bit
  one three, and an ISA VGA held the CPU on every display memory access, so
  the governor charges that time too ([#1362](https://github.com/DeanoC/fes/issues/1362),
  `governor.toml`'s `[isa]`):
  - an I/O access takes the cycles the AT's bus controller splits it into,
    as the machine's `pc386_io` does: from its first port up, a 16-bit cycle
    of 360 ns at the ATA data port 1F0h with two or more bytes left, else an
    8-bit cycle of 720 ns a byte. A word at 1F0h is one 16-bit cycle, a byte
    there one 8-bit cycle, a dword there a 16-bit cycle and 8-bit ones at
    1F2h and 1F3h. It charges them less the two clocks of the bus cycle its
    instruction's count holds. VGA ports are 8-bit ports here, as they were
    on ISA VGAs;
  - an access to VGA memory (MMIO in the attribute map) takes a 720 ns cycle
    per 16-bit half of the bus it touches, in place of the local bus cycle
    its count and the wait-state charge give it.
- **Local-bus video:** a VL-Bus or PCI VGA sat on the CPU's 32-bit bus, so
  under the 486 presets ([#2005](https://github.com/DeanoC/fes/issues/2005),
  `governor.toml`'s `[local_bus]` and each preset's `video`) a VGA memory
  access takes one 150 ns
  cycle (five 30 ns clocks of a 33.3 MHz bus) per 32-bit dword it touches
  instead, less the same local bus cycle. The figure is the median of the
  486DX2-66 VL-Bus rows of a 1995 Vidspeed table
  ([record](../../../docs/validation/2026-11-19-pc386-local-bus-video/method.md)).
  Reads are charged as writes. Other MMIO (the EMS board's frame, an ISA
  card) and I/O, the VGA ports included, keep the ISA charge. The 286 and
  386 presets keep ISA video. A per-game choice is not offered: it would
  need a new `fes.pc386.machine` layout version
  ([record](../../../docs/validation/2026-11-19-pc386-local-bus-video/summary.md)).

  The cycles are 120 ns ISA clocks (8.33 MHz, the machine's), in reference
  clocks at the frequency the governor runs at, rounded: an 8-bit cycle is
  9 clocks at 286-12 and 18 at 386DX-25. The WB uop's I/O port and size
  give the I/O cycles; the attribute of its operand's address and of a
  `st2` store's give the MMIO ones. That attribute is the access's first
  byte's, so an unaligned access across the window's edge counts whole: a
  word at 9FFFFh is not charged and one at BFFFFh is charged as VGA memory.
  The governor does not split such an access; no period program is known to
  make one.
- **Timing:** the class lookup, the cost ROM, the charge, the debt and its
  compare are each a register, five clocks from a retirement to the hold, so
  none of it is on D's or WB's paths; D's issue gains one registered term.
  The ISA charges are worked out beside the ROM's address.
- **Scope:** the governor never touches architectural state, timers or I/O
  timing. It charges an I/O or VGA memory access its period ISA time, and
  the machine's device time stays as its [I/O timing](pc386-machine-design.md#io-timing)
  classes give it: 720 ns for an 8-bit port, and local-bus time for VGA
  memory and ports. Time belongs to the governor, device timing to the
  machine. While the CPU is ahead of the reference, device time spends that
  lead, so a loop of port accesses takes the larger of its charged time and
  its device time, not their sum.
- **Setting:** a core setting persisted per library game through the
  [core persistence](../../../docs/core-persistence.md) path: the
  `fes.pc386.machine` record's words 0 (preset), 1 (frequency override, in
  100 kHz units) and 3 (turbo at launch), which the CPU samples at its reset.
  The default is `max`; Ultima VI and The Black Gate carry presets
  ([first acceptance games](#first-acceptance-games)).
- **Reach:** the governor only slows the CPU. At 61.44 MHz the RTL is slower
  than both 486 presets on loops with taken branches (a redirect costs about
  11 cycles until Phase 4's prediction), so those loops run at its own speed
  there; the 386 and 286 presets are within reach on every measured loop.
- **Check:** microbenchmark loops retire within 5% of the preset's table time
  (budget), and the Turbo Pascal CRT delay calibration lands in the reference
  machine's range ([governor record](../../../docs/validation/2026-11-01-pc386-m5-governor/summary.md)).

## x87

A later milestone adds a 387-compatible unit and an `i386dx+387` identity.
The [x87 plan](../../../docs/validation/2026-11-12-i386-x87-plan/summary.md)
measures which titles use a 387 and how, on the oracle with a 387 fitted,
and orders the work into slices. From it:

- Quake and Screamer need a 387; Chris's 3D Benchmark, SpeedSys and
  Terminal Velocity use one when present; DOOM, Rise of the Triad, Descent,
  Duke Nukem 3D, One Must Fall 2097, U.S. Navy Fighters, Frontier and Falcon
  3.0 only probe for one in their runs. In the four that compute in volume,
  loads, stores, FXCH, add, multiply and compare are 86–96% of x87
  instructions, divide at most 1.8%, transcendentals under 1%; Quake
  computes at 24-bit precision, Screamer and Terminal Velocity at 53.
- The unit is integrated, not a coprocessor bus, but keeps what software sees
  of a 387 on an AT board: an unmasked exception sets ES and raises IRQ 13
  through a latch that holds BUSY until a write to port F0h; F1h resets the
  unit; every ESC but FNINIT and FNCLEX waits for BUSY, and the no-wait
  forms (FNSTSW, FNSTCW, FNSTENV, FNSAVE) skip only the pending-error check;
  an operand across a page or a limit faults before any of it moves, as the
  386's probes of its ends make it (no exception 9, which the 386's
  microcode never delivers; #2020); ET and CMOS 14h bit 1 follow the identity. Exception 16 is not used,
  as on an AT.
- Eight 80-bit registers, and the tag, status and control words. A fast path
  for loads, stores, FXCH, add and multiply (the multiplier on DSP blocks);
  divide, square root, remainder and transcendentals in microcode on the same
  datapath, divide and square root stopping early at 24 or 53 bits.
- Add, subtract, multiply, divide and square root are bit-exact IEEE under
  x87 precision and rounding control. Integer and BCD stores, FRNDINT, and
  stores to a 32- or 64-bit real round under rounding control only and
  ignore precision control; loads are exact. FPREM1 is the IEEE
  remainder; FPREM truncates its quotient as the 8087 and 287 do; both are
  exact, ignore rounding and precision control, and may return a partial
  remainder with C2 set. The 387's
  transcendentals use a modified CORDIC whose details are not public, so
  they cannot be bit-exact to a 387; whether they match Bochs's algorithm or
  follow the 387's method within a bound is open (below).
- Integer uops keep issuing while an x87 operation runs. WAIT and integer reads
  of x87 state synchronise.
- The budget row below (7,000 ALMs) is more than the device has left; the
  plan estimates a lean unit at about 2,400 ALMs, still above the area
  audit's 92% working ceiling, and makes a fit spike its first RTL slice.

## Budgets

These are budgets for the planned full CPU, not measured totals. The current
Phase 1 slice has been synthesized and routed: the far-transfer record reports
14,097 ALUTs and 8,266 flip-flops in Yosys and 8,131–8,157 ALMs in Quartus
([far-transfer record](https://github.com/DeanoC/fes/blob/main/sources/misteross/docs/validation/2026-10-26-i386-far.md#size)).
The earlier register-only pre-EX-cut fit in [#1112](https://github.com/DeanoC/fes/pull/1112)
used about 6,220 ALMs. Neither includes the full L1D/L2 cache and DDR
integration budgeted below, so full-CPU area remains unmeasured. Isolated
front-end, D+AG and M2 spike counts and timing are recorded in the [first
slice](validation/2026-10-25-i386-phase1-spikes.md), [cuts](validation/2026-10-25-i386-phase1-cuts.md)
and [front-end fixes](validation/2026-10-25-i386-phase1-front-end-fixes.md)
records; those routed harnesses do not replace the CPU budgets below.

| Block | ALMs | M10K | DSP blocks |
| --- | ---: | ---: | ---: |
| Front end: fetch, L1I, BTB, length decode, align | 3,000 | 22 | 0 |
| Decode, microcode sequencer and ROM | 3,000 | 24 | 0 |
| Registers, forwarding, AG, early ALU | 1,500 | 0 | 0 |
| L1D, DTLB, ITLB, walker, write buffer | 3,000 | 18 | 0 |
| EX: ALU, shifter, multiplier, divider | 2,500 | 0 | 4 |
| Segmentation and protection | 1,500 | 0 | 0 |
| Commit, exceptions, CR/DR, governor | 1,000 | 0 | 0 |
| L2 controller and array | 500 | 136 | 0 |
| CPU total | 16,000 (38%) | 200 (36%) | 4 |
| x87, later | 7,000 | 8 | 9 |
| Left for the machine | about 18,900 | about 345 | about 99 |

## Verification

Current evidence includes host-only lockstep through memory operands, near
stack operations, real-mode far transfers and far pointer loads, isolated
routed diagnostics and a four-seed whole-CPU route for that Phase 1 slice. The
far-transfer record reports 1,369,500 corpus states and 15,321,783 random
retirements. No package, RBF or kit acceptance exists; the remaining checks
below are the plan for the complete CPU and machine.

1. **Oracle and corpus runners (implemented).** Phase 0 pins Bochs 3.1 at CPU
   level 3 behind a thin adapter. It was selected over MAME's i386 core because
   it passed more of both corpora ([#1071](https://github.com/DeanoC/fes/pull/1071)).
   The adapter and runners cover SingleStepTests/80386 and test386.asm, with a
   divergence list naming the deciding case for each disagreement. The oracle
   and test inputs never ship. See the
   [simulation README](../cores/fes-common/sim/i386/README.md).
2. **Corpus scope.** SingleStepTests/80386 is pinned test data and compares
   architectural state only; it comes from a 386EX's 16-bit bus, whose bus
   cycles this CPU does not reproduce. The test386.asm runner uses the pinned
   GPL-3 test input with `TEST_UNDEF` set and records the POST stream and final
   memory. These oracle runners are implemented; booting test386 as a simulated
   ROM on the RTL and comparing its final memory with the oracle remains part
   of CPU validation. Test inputs never enter a package.
3. **RTL checks (implemented for the built stages).** Verilator checks the
   length decoders through L1 and L2 exhaustively against Bochs `decode()`, for
   every accumulator variant. It samples the whole front end and checks D and
   AG cycle by cycle over every memory ModRM, SIB and address size. Every check
   also runs on the seal's Yosys netlist with `--netlist`. They do not constitute whole-CPU
   instruction lockstep; coverage and results are in the
   [simulation README](../cores/fes-common/sim/i386/README.md).
4. **Routed diagnostics (implemented for isolated blocks and the current
   whole-CPU slice).** Three rounds of four-seed timing runs cover the grouped
   F1–Q front end, the pre-DC D+AG path and the M2 model. Results and
   critical paths are in the
   [first slice](validation/2026-10-25-i386-phase1-spikes.md),
   [cuts](validation/2026-10-25-i386-phase1-cuts.md) and
   [front-end fixes](validation/2026-10-25-i386-phase1-front-end-fixes.md)
   records. The current Phase 1 slice also has whole-CPU route results in the
   [far-transfer record](https://github.com/DeanoC/fes/blob/main/sources/misteross/docs/validation/2026-10-26-i386-far.md#result); neither isolated spikes
   nor these slice routes are a package seal or hardware result.
5. **Whole-CPU RTL lockstep (implemented for the current instruction subset;
   extend as the CPU grows).** Verilator runs the RTL beside Bochs and compares
   each retirement's EIP, GPRs, EFLAGS, segment registers and caches, memory
   writes and exceptions. The current scope passes 1,369,500 corpus states and
   15,321,783 random retirements, also on the Yosys `238eac9a49` netlist
   ([far-transfer record](https://github.com/DeanoC/fes/blob/main/sources/misteross/docs/validation/2026-10-26-i386-far.md#checks)). The complete cache,
   interrupt, I/O and protected-mode cases remain as those paths are built.
   Random programs rewrite later instructions under `coherent`, directed
   cases cover both self-modifying-code profiles, and the corpus runs under
   `queue16` ([record](validation/2026-10-29-i386-smc.md#checks)).
6. **Directed tests (planned):** A20 toggling,
   DMA against CPU stores (randomised), unreal mode, 16-bit wrap cases, page
   faults inside REP, segment-limit edges, LOCK against DMA, governor pacing,
   every no-387 ESC form with the common FPU-detection routines, dirty L2 lines
   surviving a reset after shutdown, and FLUSH while running, halted, in
   shutdown and in reset.
7. **Random programs (planned):** constrained-random instruction streams in each
   mode, against the oracle.
8. **System (planned):** in the `fes.pc386` simulation and then on a kit, FreeDOS and the
   [first acceptance games](#first-acceptance-games), each in the setup its
   install guide names and at its recorded speed. Later breadth: JEMM386 (V86
   with paging) with Wolfenstein 3D using its EMS and DOOM's DOS/4GW through
   VCPI, and DOS32A- or CWSDPMI-based test programs for flat protected mode.
   Commercial games are user-supplied like any ROM.
9. **Performance (planned):** one microbenchmark per row of the latency table, plus Doom
   `-timedemo demo3`, 3DBench, PCPBench and a cache and memory benchmark
   (Speedsys or CACHECHK) against published period results. Every performance
   feature lands with its before and after.
10. **Timing and seal (planned):** extend the grouped Phase 1 spike coverage to
    the remaining blocks, then route the complete CPU and the machine
    producer. Seal evidence follows AGENTS.md and requires an
    authenticated HIP or CUDA backend. Existing isolated-block spikes are not
    full-CPU timing or seal evidence.

## Phase 4: speed

Phase 4 makes the CPU faster at `max` on the code the acceptance games run.
Every slice follows from a measured profile, lands with its before and after,
and changes no architectural result.

### Where the clocks go

The [Phase 4 profile](../../../docs/validation/2026-11-04-i386-phase4-profile/summary.md)
classifies every system clock of `fes_i386_cpu` on the RTL machine bench
(`machine_tb --cpu rtl`, governor `max`):
- **Hook.** Each clock is put in one bucket at D: an issued uop, a freeze (L1D
  miss, MMIO, multiply or divide, I/O, INTA, a full store buffer), refill after
  a redirect, an L1I miss or empty front end, or the hazard that held D. Each
  retirement's clocks go to its instruction's class. A taken instruction's
  redirect is charged by the gap to its target's retirement.
- **Windows.**
  - DOOM v1.9's `-timedemo demo3` and the shareware DOOM timedemo at the DOS
    Benchmark Pack's maximum detail run on Bochs until the 40th page flip,
    then on the RTL.
  - Wolfenstein 3D's play window runs on the RTL from 16.5 s.
  - 3DBench and PCPBench run on the RTL from 4 s.
- **Clock correction.** The bench clocks the CPU at 100 MHz and port 0's
  first data takes 18 of those clocks. At the kit's 61.44 MHz it takes 11, so
  the kit-equivalent clock counts charge each L1 miss 7 clocks fewer. On that
  basis DOOM's window takes 2.11M clocks a frame. Kit B's whole demo
  averages 2.30M (26.7 fps, [games smoke record](../../../docs/validation/2026-11-04-pc386-games-smoke/summary.md)).
  The window holds 433 of the demo's frames, about a ninth of them.

| Share of clocks | DOOM `demo3` | Wolfenstein 3D play | 3DBench |
| --- | ---: | ---: | ---: |
| Uops that retire | 40.6% | 32.9% | 37.0% |
| Taken-branch redirects: refill | 18.6% | 20.6% | 23.3% |
| Taken-branch redirects: wrong-path uops | 15.6% | 16.0% | 19.7% |
| L1D miss to port 0 (bench clocks) | 10.4% | 2.1% | 5.1% |
| Load or late result into an address (AGI) | 5.9% | 0.9% | 3.5% |
| Multiply and divide | 2.5% | 1.3% | 3.2% |
| Store-to-load wait | 2.1% | 11.1% | 1.3% |
| Store buffer full (VGA writes) | 0.1% | 9.1% | 1.6% |
| I/O | 1.2% | 3.8% | 0.2% |
| Everything else | 3.0% | 2.1% | 5.1% |
| CPI | 2.54 | 3.17 | 3.26 |

In DOOM, a taken Jcc, JMP rel, CALL rel or RET costs 11–12 clocks, an
indirect CALL 22, and far transfers and deliveries 17–39. Taken branches take
34–43% of every workload's time. In DOOM, the column drawer's loop-back branch alone is 10%
of all clocks. In Wolfenstein 3D, one seven-instruction loop is 60% of all
clocks, and its loop-back branch is 35%. 3DBench takes a quarter of its taken
branches through LOOP. Redirects after far CALL and RETF are 2.2% of
Wolfenstein 3D's clocks, 0.02% of DOOM's (in protected mode) and none of
3DBench's.

### Estimated gains

These are the kit-equivalent clocks each feature removes, and DOOM's
timedemo frame rate from Kit B's 26.7 fps:
- **Accuracy assumed.** A correctly predicted taken branch leaves the
  target its average cost plus one bubble. Jcc prediction is 85–95% right,
  direct JMP and CALL and RET 95–99%, indirect 70–90%.
- **False taken.** 5% of not-taken Jcc are predicted taken and pay a full
  redirect plus the predicted bubble, less a fall-through's average cost.

| Feature | DOOM `demo3` | DOOM fps | Wolfenstein 3D | 3DBench |
| --- | ---: | ---: | ---: | ---: |
| BTB: Jcc, LOOP and JCXZ | 22–25% | 34.3–35.5 | 25–28% | 32–36% |
| BTB: JMP and CALL rel | 4% | 27.9 | 2.5% | 6% |
| Return stack | 2.7% | 27.4 | 0.6% | 2.8% |
| BTB: indirect JMP and CALL | 0.7–0.9% | 26.9 | 0% | 0.1% |
| Real-mode far prediction | 0% | 26.7 | 1.6% | 0% |
| Prediction, all five | 29–33% | 37.8–39.6 | 29–33% | 41–46% |
| Store-to-load wait only where the load may overlap the store | 1–2% | 27.0–27.3 | 6–11% | 0.7–1.4% |
| Early ALU at AG | 2–5% | 27.2–28.1 | 0.3–0.8% | 1–3% |
| L2, 128 KiB (Phase 3's design, not built) | 3–5% | 27.6–28.1 | 0.5–0.8% | 0% |
| Faster divider (DIV only; the DSP multiplier stays) | 0.6–1.2% | 26.9–27.0 | 0.2–0.3% | 0.2–0.5% |

The far-branch classes count both modes. DOOM's far branches, 0.1% of its
clocks, are DOS/4GW's in protected mode, which real-mode far prediction does
not cover. Wolfenstein 3D and 3DBench retire nothing in protected mode.

Prediction is the phase: all of it together takes DOOM from 26.7 to about
38–40 fps, Wolfenstein 3D from a kit-equivalent 44 to about 62–65, and
3DBench to about 1.7–1.8 times its speed.

The two biggest items that are not prediction are the store-to-load wait in
Wolfenstein 3D and a missing L2 in DOOM. The early ALU's figure is an upper
bound until the profile splits AGI by producer.

Wolfenstein 3D's VGA writes, which fill the store buffer, are a machine
bandwidth limit, not a CPU feature.

Governed games gain nothing from this phase. Ultima VI at 286-12 and The Black
Gate at 386DX-25 already run at their table time. What changes is
[speed control's reach](#speed-control): the 486 presets become reachable on
loops with taken branches.

### Timing budget

The pc386 seal runs the system clock at 61.44 MHz, a 16.28 ns period. A
Quartus 17.0.2 rebuild of main `d646bcd7e`, with the 109 sealed inputs of
Kit B's package `499f4805`, gives the CPU's worst setup slack at the
−40 °C corner for each stage's registers:

| Stage | Worst slack |
| --- | ---: |
| Q to DC decode | +2.40 ns |
| L1I valid bits | +3.07 ns |
| Q's start and prefix accumulator | +3.20 ns |
| Segment limits | +3.31 ns |
| L1D wait | +3.74 ns |
| AG | +4.73 ns |
| D's EIP and the string offsets | +5.0–5.4 ns |
| Forwarding tables | +5.4–6.4 ns |
| EX | +6.59 ns |
| M1 | +6.92 ns |

The governor's ISA charge, at +1.22 ns, is the system clock's worst path. The
front end, where the BTB and return stack go, has the least room. The back
end, where the early ALU, the store-to-load check and far prediction go, has
4–7 ns.

The design has 29,119 of 41,910 ALMs, 259 of 553 M10K blocks and 36 of 112
DSP blocks in use.

After slice 2 (the BTB), the seal gives the system clock +0.80 ns, still at
the governor's ISA charge. The changes from the table are:
- Q's start loop: +2.09 ns, from +3.20, with the jump's select bit and 2:1.
- Q to DC: +2.15 ns.
- The fetch buffer's registers, the jump bits among them: +3.01 ns.
- The BTB's address registers: +4.65 ns.
The design uses 31,502 ALMs and 264 M10K blocks. Main's seal `01e1eebb`
used 29,485 ALMs and 259 blocks, so the slice costs about 2,000 ALMs, the
fetch check and the self-modifying-code compares included, and 5 blocks
([record](../../../docs/validation/2026-11-06-i386-phase4-btb/summary.md)).

### Slices

Each slice is its own PR. Before it can merge, it needs:
- its microbenchmark, before and after, on the RTL machine bench;
- the period benchmarks and the profile windows rerun;
- lockstep against Bochs on RTL and netlist, with the slice's directed cases
  and random programs;
- a Quartus 17.0.2 seal with every analysis met;
- a kit run on that seal.

A timing miss stops the slice; it never relaxes a check. Wolfenstein 3D's
frame rate on Kit B's capture is held at the capture's 30 fps. Its check is
therefore its page flips per second on the bench, with the kit run as a
regression check. DOOM's `-timedemo demo3` is the kit's frame-rate check, as
it runs uncapped.

1. **Measurement baseline.**
   - **Bench.** Land the profile hook as `machine_tb --cpu-profile`, with the
     Bochs-to-RTL handover at a page flip.
   - **Microbenchmarks.** Write one per row of the latency table that Phase 4
     changes: a taken Jcc loop, CALL and RET, indirect CALL, a far CALL and
     RETF loop in real mode, an AGI chain, and a store then a load. Each is a
     loop in the [governor bench](../cores/fes-common/sim/i386/governor_bench.asm)'s
     form.
   - **Period benchmarks.** Run 3DBench, PCPBench and TopBench from scratch
     disks; the DOS Benchmark Pack is never committed. Record Kit B's scores
     on the current seal beside DOOM's.
   - **Baseline.** The [baseline record](../../../docs/validation/2026-11-05-i386-phase4-baseline/summary.md)
     has the microbenchmarks (`scripts/test_fes_i386_latency.py`) and each
     preset's kit scores. The bench is `machine_tb --cpu-profile`.
2. **BTB for Jcc, LOOP, JCXZ and direct JMP and CALL.** Built
   ([record](../../../docs/validation/2026-11-06-i386-phase4-btb/summary.md)):
   Kit A's DOOM `demo3` goes from 26.7 to 37.5 fps and 3DBench from 50.0 to
   71.4. In DOOM's bench window, direct branches are predicted with 94.2%
   accuracy, and CPI falls from 2.54 to 1.81. [Prediction](#prediction) describes the BTB as built. It differs
   from the plan below in its checks: one fetch check, at AG and in Q,
   replaces DC's type check.
   - **Structure.** 512 entries, two-way, in M10K, read at F1 with the L1I. F2
     compares the tag and registers the redirect, which F1 takes on the next
     clock. That is one bubble, kept off F2's tag compare.
   - **Checks.** DC confirms that the instruction at the entry's end offset
     is a branch of the entry's type, else it redirects. WB checks direction,
     target and type. A mispredict redirects as today.
   - **Lockstep.** Directed cases: a store that changes a predicted branch's
     displacement, DMA into its bytes, FLUSH, a CS.D change, an interrupt
     between a predicted branch and its target, and a replay through a
     predicted branch. Random programs with loops long enough to saturate the
     counters.
   - **Gain.** 26–29% of DOOM's clocks: 26.7 to about 36–38 fps. The slice
     records the BTB's measured Jcc accuracy; below the 85% assumed here is
     the measured need Phase 7's gshare waits for.
   - **Risk.** About 6–8 M10K blocks and 500 ALMs. F1's address select gains an
     input, and the front end has +2.4–3.2 ns. This slice also updates speed
     control's reach.
3. **Return stack.** Built
   ([record](../../../docs/validation/2026-11-06-i386-phase4-ras/summary.md)):
   Kit A's DOOM `demo3` goes from 37.5 to 38.7 fps and 3DBench from 71.4 to
   76.9. In DOOM's bench window, a near RET costs 2.55 clocks where it cost
   12.15, 94.1% of near RETs retire without a redirect, and CPI falls from
   1.81 to 1.74. [Prediction](#prediction) describes the stack as built. It
   differs from the plan below in its repair: WB sets the pointer back on
   every redirect, and EX, not the fetch check, checks the target.
   - **Plan.** Sixteen entries in flip-flops. CALL pushes at F2 on a BTB hit
     of type call, RET pops, and WB repairs it on a mispredict.
   - **Lockstep.** A return to a modified address, unbalanced CALL and RET,
     and stack switches.
   - **Gain.** DOOM and 3DBench about 3%; PCPBench spends most of its set-up
     in CALL and RET.
   - **Risk.** Low, about 600 flip-flops.
4. **Store-to-load wait only on a possible overlap.** Built
   ([record](../../../docs/validation/2026-11-06-i386-phase4-stld/summary.md)):
   D holds a load behind a store in AG only when a byte of each agrees in
   linear address bits 11:0 ([the store-to-load check](#the-store-to-load-check)).
   - **DOOM.** Kit A's `demo3` goes from 38.7 to 39.2 fps (+1.3%) after slice
     3, and from 37.5 to 37.9 on slice 2's tree. In the bench window the
     wait falls from 2.65% of clocks to 0.10%, and AGI takes back about 45%
     of that.
   - **Wolfenstein 3D.** No gain. The plan's 6–11% came from the game's wait
     for a timer tick, whose two loads read the bytes just stored.
   - **Timing.** The seal meets every analysis, but D's registers lose about
     4 ns: D's EIP has +1.13 ns, from +5.57. The check's 12-bit sum is on
     `issue`'s path, so slice 6 has much less room in D and AG than this
     plan assumed.
5. **Indirect JMP and CALL.** Built
   ([record](../../../docs/validation/2026-11-08-i386-phase4-indirect/summary.md)):
   the BTB keeps the last target ([Prediction](#prediction)).
   - **Policy.** Measured first: in DOOM's bench window 98.9% of indirect
     CALLs go to their site's last target. 3DBench's one site repeats 4.3%
     of the time, so it gains nothing.
   - **Result.** Kit A's DOOM `demo3` goes from 39.7 to 40.05 fps (+0.8%), and
     the Pack's DOOM by 0.8–1.1%. A CALL r/m's target retires 13.29 clocks
     after it, from 23.04; the rest, against a CALL rel's 2.44, is its jump
     waiting at D for T1.
   - **Risk.** None beyond slice 2: the seal's setup slack is +1.180 ns.
6. **Early ALU.**
   - **First step.** Split the AGI counter by producer: a load, or a late ALU
     result. Done ([record](../../../docs/validation/2026-11-06-i386-phase4-early-alu/summary.md)):
     `machine_tb --cpu-profile` charges each AGI clock to its producer's
     class and stage. In DOOM's window AGI is 9.1% of the clocks. Producers
     an early ALU would run cause 2.0–2.3%, nearly all 32-bit ADD, INC, DEC,
     SUB with an immediate, and MOV. Loads cause 4.0%, and half of that is
     the clock `fes_i386_dfwd`'s load kind, then unused, would save. In 3DBench
     the early ALU's 3.1% is almost all 16-bit ADD, INC and DEC.
   - **Build.** If the ALU share warrants it, the register and immediate
     ALU forms execute at AG, and Jcc and LOOP resolve there when their
     flags or ECX are ready. As built, AG's address adder runs the sums
     ([Early ALU](#registers-address-generation-and-the-early-alu)); Jcc and
     LOOP stay at EX, since the BTB predicts them. The latency bench's AGI
     chain (ADD SI, 2; MOV AX, [SI]) costs 2.50 clocks a case, from 5.13.
   - **Result.** Kit A's DOOM `demo3` goes from 39.2 to 39.5 fps (+0.7%),
     and the Pack's DOOM by 0.7–0.9%. In DOOM's bench window more than half
     of the AGI clocks saved come back as an empty front end: D now issues
     faster than the front end decodes. 3DBench's window retires 3.0% more,
     though its kit score does not move. The seal keeps D's and AG's slack
     ([record](../../../docs/validation/2026-11-06-i386-phase4-early-alu/summary.md)).
   - **Gain.** DOOM up to 2–5%, less what loads cause.
   - **Risk.** Moderate: AG has +4.7 ns, and the result and flag paths join
     the forwarding tables.
   - **Load forwarding (6b).** The profile's split found that
     `fes_i386_dfwd`'s load kind was never driven. MOV r32, POP r32 and
     MOVZX r32 loads now forward their load data into a younger address
     ([Load forwarding](#registers-address-generation-and-the-early-alu)).
     In DOOM's bench window a load's AGI falls by 1.1% of the clocks.
     Kit A's `demo3` goes from 39.5 to 39.8 fps (+0.8%), and the Pack's
     DOOM by 0.7–0.9%
     ([record](../../../docs/validation/2026-11-06-i386-phase4-load-fwd/summary.md)).
     MOVSX and 16-bit loads still wait.
   - **Front-end split.** After 6b, D's empty clocks were split by Q's
     reason. Sequential fetch keeps up. Redirect refill is the largest
     share, and the front end's own limit is a predicted target's bytes
     12–15, whose decode waits for the next block. The record ranks the
     next slices: indirect prediction, a direction predictor, and a
     one-pass decode of a target's tail
     ([record](../../../docs/validation/2026-11-07-i386-phase4-front-end/summary.md)).
7. **Real-mode far prediction.**
   - **Structure.** Far CALL, JMP and RETF in real and V86 mode enter the
     BTB and return stack with their selector. The CS base travels with the
     uop and is checked at EX.
   - **Condition.** Only if another real-mode game or benchmark shows more
     than Wolfenstein 3D's 1.6%. 3DBench has no far branches, and DOOM's
     are in protected mode.
   - **Risk.** Moderate: the far selector's displacement add already
     limited a D route.

After these, the profile decides between the L2 (DOOM 3–5%), a deeper store
buffer for VGA writes (a machine change) and a faster divider (DOOM about
1%). The Phase 7 options stay where they are.

## Phase 5: V86, paging and task switches

Phase 5 builds the rest of the 386's protected mode: two-level paging, V86
mode, task switches and the debug registers. Its exit is test386.asm passing
completely, JEMM386 booting, and Wolfenstein 3D running with EMS under it.
The plan comes from the pc386 compatibility census
([#1533](https://github.com/DeanoC/fes/pull/1533)) and an oracle census of
the titles it blocks
([record](../../../docs/validation/2026-11-08-i386-phase5-plan/summary.md)).

Tracker [#1548](https://github.com/DeanoC/fes/issues/1548). Phase 2's third slice ([#1535](https://github.com/DeanoC/fes/issues/1535))
comes first ([#1552](https://github.com/DeanoC/fes/pull/1552)) and builds
ring 3: IRET to CPL 3, deliveries to CPL 0 through interrupt and trap gates
and the TSS's stack (286 and 386 gates and TSSs), #TS, CLI and STI under
IOPL, and the I/O permission bitmap for IN and OUT. A MOV DRn there gets
only its CPL check. Phase 5 therefore also builds what that slice leaves
unbuilt: the debug registers, far CALL through a call gate to an inner
privilege (and the RETF back), the bitmap for INS and OUTS, and task gates
and task switches.

### What the titles use

From the [record](../../../docs/validation/2026-11-08-i386-phase5-plan/summary.md),
20 simulated seconds of each title on the oracle:

| Title (host) | Paging | Task switches | V86 | Debug registers | Also needs |
| --- | --- | --- | --- | --- | --- |
| Jump 'n Bump, Angband, NetHack, Chris's 3D Benchmark, Quake (CWSDPMI) | yes; PG toggled around each DOS call; #PF at CPL 3 for demand paging | far JMP to a 32-bit TSS, CPL 0 to 3 and back: 1,500–5,800 | no | MOV writes and reads; DR7 never armed | #1535; a call gate to CPL 0 (Jump 'n Bump, Angband); Quake then an x87 |
| Descent (DOS/4GW Professional) | yes, CPL 0; 829 #PF | each #PF through a task gate, and back by IRET with NT | no | no | none |
| Time Circle (Borland 32RTM) | yes; 126 #PF | no | no | no | #1535 |
| U.S. Navy Fighters (own extender) | yes | no | no | MOV only | #1535; a call gate to CPL 0; then a CD-ROM |
| Pinball Fantasies (eXceed) | no | no | IOPL 3; INT n reflected from #GP(vector × 8 + 2) | no | #1535's I/O bitmap |
| Strike Commander (own manager) | yes; 18,960 CR3 writes | one: IRETD with NT into a V86 task | IOPL 3; INT n reflected from #GP | MOV only | none |
| Wolfenstein 3D, DOOM and Master of Orion under JEMM386 | yes | no (VCPI reloads TR) | IOPL 3; every INT n through DPL-3 gates to the monitor; every IN and OUT through the bitmap | no | none |
| Ultima Underworld, Master of Orion, Darklands, Frontier (EMS) | under JEMM386 | as JEMM386 | as JEMM386 | no | each title's own recheck |

- No title arms a breakpoint, raises #DB, uses INVLPG or uses a 16-bit TSS.
- test386.asm runs its POSTs in the order 08, 09, 20, 21, 22, 0B–1C, E0,
  EE, FF. It turns paging on at POST 08, before any other protected-mode
  test. POST 20 is ring 3, POST 21 V86, and POST 22 task switches through
  16- and 32-bit TSSs and task gates, including one into V86. POST 11, which
  checks #PF's codes and the D bit, runs only after those. It does not
  touch the debug registers.
- Under JEMM386, Wolfenstein 3D makes about 1M V86 interrupt round trips and
  26.5M bitmap-checked I/O accesses in 24 simulated seconds. At 61.44 MHz,
  every 100 clocks of a round trip costs about 7% of the machine, so the V86
  delivery and the IRETD back are hot paths, not cold microcode.

### Paging

The 386's rules:

- CR0.PG turns paging on; CR3 holds the page directory's page; CR2 takes a
  page fault's linear address. A CR3 write flushes every TLB entry, and so
  does a CR0 write that changes PG. There is no INVLPG (#UD under
  `i386dx`), no global page and no 4 MiB page.
- A translation reads the PDE at CR3 plus bits 31:22 times 4, then the PTE
  at the PDE's page plus bits 21:12 times 4. Rights are the PDE's and the
  PTE's together. An access at CPL 3, V86 included, needs U/S set in both,
  and a write there needs R/W set in both. CPL 0–2 ignore U/S and R/W (no
  CR0.WP). Descriptor, TSS, IDT and page-table accesses are supervisor
  accesses at any CPL (the uop's system bit).
- A walk sets A in the PDE and the PTE, and a write sets D in the PTE. A
  TLB entry a read made keeps D clear, so the first write through it walks
  again to set D.
- #PF carries CR2 and an error code: P (a protection fault, not a
  not-present one), W/R and U/S (a user access: at CPL 3 or in V86, and
  not a system access, which is a supervisor access at any CPL).
- An access that crosses a page translates both pages before either part
  commits; a fault in either part is that part's #PF.
- The TLBs are not coherent with page-table stores; software flushes by
  writing CR3.

#### DTLB

The [2026-10-29 decision](#decisions) compares the L1D's tags with the
physical page in M1 and registers the hit for M2, so that the D to WB freeze
waits only on registers. A CAM ahead of that compare would put the CAM, a
select of the physical page and the tag compare in series, in M1 (+6.92 ns)
and the L1D's wait (+3.74 ns). The DTLB instead compares in parallel:

- **16 entries, fully associative, in flip-flops at M1.** Each holds the
  linear page, the physical page as `phys()` gives it (PA − 12 = 14 bits
  and the bit that marks a page above guest RAM's window, a hole; a PTE
  frame at FFFF0000h–FFFFFFFFh becomes the F0000h shadow's page, as the
  reset alias does now), U/S and R/W combined
  from PDE and PTE, and D. Sixteen entries miss on at most 0.47% of data
  accesses in every run (Angband), 0.12% or less in seven of the twelve,
  and 0.035% of Wolfenstein 3D's under JEMM386.
- **The lookup.** M1 compares each entry's linear page with its address
  register. In parallel, it compares each of the four L1D tags, the M10K
  output, with each entry's physical page, bit 20 masked by A20M (a gate on
  one input of each compare; a hole page never hits): 64 compares of 14
  bits, each as deep as the one compare per way M1 makes now. A way hits when an entry
  matches the linear page and its physical page matches the way's tag: an
  AND-OR over 16 terms, two LUT levels after the compares. Those two levels
  are what paging adds to the hit's path.
- **The rest of M1.** The matching entry's masked physical page goes to the
  memory-type decode and M2's register as the page does now.
- **Paging off.** A seventeenth term compares the tags with `phys()` of the
  address, as M1 does now, and joins the same AND-OR. So there is one path,
  and unpaged code, real mode included, takes the same two levels.
- **A miss** is an L1D miss: it enters the slow path through the same wait,
  and the walker fills an entry while D to WB hold.
- **Checks.** U/S and R/W are checked in M1 against the matching entry's
  bits; a failure marks the uop with #PF, taken at WB like every fault. A
  store through an entry with D clear is a miss.
- **Fallback.** If the seal cannot meet M1 with 16 entries, the plan is 8
  entries in M1 and a 64-entry 4-way second level in MLAB looked up during
  the miss's wait. Eight alone are not enough: Wolfenstein 3D under JEMM386
  misses on 2.86% of its data accesses, and a walk takes 6–10 clocks.
- **No second level otherwise.** A 64-entry 4-way second level behind 16
  entries saves at most 0.3 walks per 100 data accesses (Angband), one per
  about 330: under 1% of Angband's clocks at 6–10 clocks a walk. It stays a
  Phase 7 option.
- **Cost.** About 500 ALMs: the 64 compares and the 16 CAM compares are
  most of it.

#### The walker

- **Reads.** One walker serves both TLBs. It reads the PDE and the PTE
  through the L1D's slow path, so a page-table line software stored into
  comes from the L1D or the write buffer as for any load. About 6–10 clocks
  when both hit the L1D.
- **A and D are architectural.** Bochs, the lockstep's oracle, sets them only
  for accesses that retire, so a wrong-path access must not set them. A walk
  on any path may read, and may fill a TLB entry whose A bits (and D, for a
  store) are set already. A walk that would set A or D waits until its uop
  is the oldest, as an uncached load does. If the uop is not the oldest, it
  replays (`FAULT_REPLAY`) and WB restarts its instruction, which issues
  alone and walks as the oldest. Pages are touched first rarely, so a replay
  costs once per page, not per access.
- **The A/D write** is a locked read-modify-write of the entry, held against
  DMA at the bus interface as a descriptor's accessed bit is now. It goes
  through the write buffer and updates the L1D line if the L1D holds it, so
  later page-table reads see the bit.
- **Faults.** #PF needs no walker state: the uop carries the fault and its
  error code to WB, and WB writes CR2 as it takes the fault.
- **Cost.** About 400 ALMs: the state machine, the PDE and PTE address muxes,
  the rights combine and the port into the L1D's slow path.

#### ITLB and fetch

Fetch stays linear. The L1I is indexed by linear bits 11:5 and tagged with
the physical page, and F1 registers the block's physical page for F2's
eight replicated hit sets.

- **Eight entries, fully associative, in flip-flops, looked up in F1** on
  the block address F1 chooses, in parallel with the L1I's M10K read. The
  matching entry's physical page, bit 20 masked by A20M, goes into the
  replicated page registers in place of today's `phys()` of the address. A current-page register alone
  would miss on up to 12% of instructions (CWSDPMI's hot loop spans three
  pages). Eight entries miss on at most 1.1% (Master of Orion's idle DOS
  prompt), 0.70% in U.S. Navy Fighters, and 0.21% or less in every other
  run.
- **A miss** holds F2's block as an L1I miss does, and the walker fills an
  entry.
- **Rights.** Each entry keeps U/S combined from PDE and PTE, and each
  fetch block carries its entry's bit. D checks it for every instruction at
  CPL 3 or in V86, so an entry CPL 0 filled for a supervisor page raises #PF
  when CPL 3 executes from it, on a hit as on a walk. An instruction whose
  bytes come from two blocks, across a page, takes both blocks' bits and
  fault marks, and faults on the second page's, with CR2 that page's first
  byte; the lockstep checks CR2 against Bochs.
- **Faults wait for execution.** A fetch whose walk faults, or would set A,
  marks the block. D raises the #PF, or the replay, only for an instruction
  that would execute, as the CS-limit check does now.
- **Timing.** The lookup adds a 20-bit CAM and an 8:1 select to the page
  registers' path in F1, not to the M10K's address. If F1 cannot meet it,
  the fallback looks each source of the next block up a cycle ahead: the
  sequential block, the BTB's and the return stack's targets as F2
  registers them, and the redirect from WB's register.
- **BTB and return stack stay linear.** Nothing in an entry is trusted. The
  fetch check at AG and in Q, and EX's return compare, catch a target in a
  remapped page (a non-branch where an entry ends, or bytes that do not
  follow) and replay. So a CR3 write needs no BTB flush. `queue16` predicts
  nothing, as now.
- **Cost.** About 250 ALMs.

#### Self-modifying code, the store-to-load check and memory types

- **Self-modifying code** compares a store's or DMA write's physical line
  with the lines in flight, by bits 19:5. Under paging those lines are
  linear, and linear and physical agree only in bits 11:0. Each fetch block
  therefore carries its page's physical bits 19:12 from the ITLB in place of
  the linear ones. Each instruction from Q to EX carries them for its first
  byte's page and, when it crosses a page, its last byte's, and its last
  line is compared in that page, since the two pages need not be adjacent. The compare keeps its
  width and depth, and an alias 1 MiB apart still restarts for nothing.
- **The store-to-load check** compares bits 11:0 and needs nothing.
- **M2's merge** and the **memory type** use the physical page already.
- **A20M** masks bit 20 of each TLB entry's physical page as it is compared
  and selected, so the L1s' tags, the memory type and the self-modifying-code
  lines all see the masked page.

### V86 mode

- **Entry.** IRETD at CPL 0 popping EFLAGS with VM set, which also pops ESP,
  SS, ES, DS, FS and GS, or a task switch to a TSS with VM set.
- **Segments** behave as in real mode at CPL 3: each load sets the base to
  selector × 16, the limit to FFFFh and V86 attributes. The real-mode
  segment path already does this.
- **Exit.** An interrupt or exception through an interrupt or trap gate to
  a non-conforming CPL-0 code segment. It pushes GS, FS, DS and ES, then
  SS, ESP, EFLAGS, CS and EIP, on the CPL-0 stack from the TSS, and loads
  null into DS, ES, FS and GS. An interrupt or trap gate to any other code
  segment is #GP(selector). A task gate is a task switch (slice 4): it saves
  the V86 task with VM set in its EFLAGS image, and the handler's IRET
  returns to it.
- **IOPL-sensitive instructions.** Below IOPL 3, CLI, STI, PUSHF, POPF,
  INT n and IRET raise #GP(0). INT n at IOPL 3 through a gate whose DPL is
  below 3 raises #GP(vector × 8 + 2), which eXceed and Strike Commander rely
  on. INT3 and INTO are not IOPL-sensitive. POPF at IOPL 3 leaves IOPL
  alone. HLT, LMSW, CLTS and MOV to or from CRn and DRn raise #GP(0). LAR,
  LSL, VERR, VERW, ARPL and the 0F00 group raise #UD.
- **LOCK below IOPL 3, #GP(0).** The 386 manual
  ([§15.4](https://www.css.csail.mit.edu/6.858/2013/readings/i386/s15_04.htm))
  also lists LOCK as IOPL-sensitive in V86, a #GP(0) below IOPL 3. Bochs,
  the lockstep's oracle, does not trap it, and Intel's later manuals drop
  it. No V86 monitor in the census runs below IOPL 3. The plan follows the
  386 manual, as [the 386, not the 486](#the-386-not-the-486) does
  elsewhere. Slice 3 records the decision with a directed case, and the
  lockstep then gives the oracle the CPU's result there, as for its other
  known limits.
- **I/O.** IN, OUT, INS and OUTS in V86 always read the TSS I/O bitmap
  (#1552 builds it for IN and OUT; slice 3 adds INS and OUTS), whatever
  IOPL is. The bitmap's read is one load uop with
  the access, never a routine: under JEMM386 it runs about a million times a
  simulated second.
- **No VME, no VIF.** They are Pentium features; a 386 has neither.
- **Microcode.** The V86 delivery's four extra pushes and segment clears,
  and the IRETD to V86's four extra pops, about 30–40 uops. Both are hot
  under JEMM386, so each is a straight sequence with no microbranch after
  its first uop.
- **Cost.** About 400 ALMs, mostly in D's and EX's CPL and VM checks.

### Task switches

- **Forms.** JMP or CALL to a TSS descriptor or a task gate; INT n, an
  exception or an interrupt through a task gate; IRET with NT set. 16-bit
  (types 1 and 3) and 32-bit (types 9 and B) TSSs. The titles use only the
  32-bit TSS, but test386.asm checks both.
- **The switch** saves EIP, EFLAGS, the GPRs and the selectors into the
  old TSS, in the old TSS's format: a 32-bit TSS takes all six selectors, a
  16-bit one 16-bit fields and only ES, CS, SS and DS. It clears the old
  busy bit for JMP and IRET and sets the new one for every form but IRET.
  A nesting switch, CALL or an interrupt or exception through a task gate,
  writes the back link and sets NT in the new task. JMP, through a task gate
  too, writes no back link and loads NT from the new TSS unchanged. IRET
  clears NT in the EFLAGS image it saves into the old TSS. These are the 386
  manual's task-linking rules and Bochs's (`tasking.cc`). Then, in Bochs's
  order:
  - it reads the new TSS's fields, loads TR, sets CR0.TS and clears DR7's
    local enables (L0–L3 and LE), keeping the global ones;
  - it loads CR3 from a 32-bit TSS, only while paging is on, and flushes the
    TLBs. A 16-bit TSS has no CR3 field, and with PG clear CR3 keeps its
    value. This comes before any descriptor load, so the new task's GDT and
    LDT are read through its own address space;
  - it loads EFLAGS, EIP, the GPRs and the selectors, then LDTR's
    descriptor and the segments' descriptors with their checks. A 32-bit
    TSS gives all six selectors; a 16-bit one gives ES, CS, SS and DS, and
    FS and GS become null.

  A 32-bit TSS whose EFLAGS image has VM set enters V86. EFLAGS loads
  first, and the six selectors then load as V86 segments (base selector ×
  16, limit FFFFh, V86 attributes) with no descriptor read or check, at
  CPL 3, as in Bochs.
- **Checks.** #TS, #NP, #GP and #SS with the 386's selectors and order. A
  fault after the commit point is raised in the new task.
- **Microcode.** About 80–100 uops, with the 16-bit TSS as a size variant.
  Slice 2 grew the ROM to 512 words (277 used) for the call gates' routine,
  so slice 4's routine needs no more M10K. New uop forms: a TSS field access through TR's
  base (a system access), a CR3 load inside a routine, and a busy-bit store
  like LTR's.
- **Speed.** The busiest title switches about 290 times a simulated second
  (Jump 'n Bump). Nothing in a switch is on a fast path.
- **Cost.** About 300 ALMs, mostly the new uop forms' controls in D and EX.

### Debug registers

- **Registers.** MOV to and from DR0–DR3, DR6 and DR7 at CPL 0; #GP(0) at
  CPL > 0 and in V86. DR4 and DR5 follow the reference results, as the
  compatibility contract says. DR6's and DR7's fixed bits read as the 386
  sets them. DR7.GD makes the next MOV DRn raise #DB with DR6.BD and clear
  GD, so the handler can read and write the registers. This is all
  CWSDPMI, U.S. Navy Fighters and Strike Commander use.
- **Breakpoints.** DR7's enables, R/W and LEN fields arm four breakpoints.
  - Instruction breakpoints compare the instruction's linear address at AG,
    where the fetch check already has it. The design first placed them at
    D, but D's EIP had +1.13 ns after Phase 4's slice 4.
  - Data breakpoints compare the linear address and length at M1.
  - A hit marks the uop, as a fault does, off the freeze. It raises #DB with
    DR6's B bits: an instruction breakpoint as a fault, which RF suppresses
    after IRETD, a data breakpoint as a trap after the instruction. A task
    switch to a TSS with its T bit set traps too, with DR6.BT.
- **Single step.** With TF set, #DB with DR6.BS traps
  after each instruction, after any data breakpoint's B bits. The
  instruction that sets TF takes no trap. MOV SS and POP SS take none
  either; the instruction after them runs and then traps. An INT n or a
  delivery clears TF for its handler.
- **Cost.** Registers and MOV: about 150 ALMs. Breakpoints: four 32-bit
  compares with length masks at AG and at M1, about 250 ALMs.

### Budget and timing risk

| Feature | ALMs | M10K | Timing risk |
| --- | ---: | ---: | --- |
| DTLB, 16 entries at M1 | 500 | 0 | Medium: two LUT levels on M1's hit, into the L1D's wait (+3.74 ns) |
| Walker and A/D replay | 400 | 0 | Low: slow path, behind the freeze |
| ITLB, 8 entries at F1 | 250 | 0 | Medium-high: the front end has the least slack; a fallback is planned |
| Physical lines for self-modifying code, CR2, CR3 and PG | 150 | 0 | Low: same compare width |
| V86 | 400 | 0 | Low: CPL and VM checks beside today's |
| Task switches | 300 | 3 | Low: cold microcode |
| Debug registers and MOV | 150 | 0 | None |
| Inner call gates and RETF across privileges | 200 | 0 | Low: microcode beside #1552's inner deliveries |
| Breakpoints and single step | 300 | 0 | Low-moderate: AG (+4.73 ns) and M1, off the freeze |
| Phase 5 | about 2,650 | 3 | |

The pc386 seal of Phase 4's slice 6b used 33,118 of 41,910 ALMs; Phase 5
takes it to about 35,800 (85%).

### Slices

Each slice is its own PR. Before it can merge, it needs:
- lockstep against Bochs on RTL and on the locked-Yosys netlist, with the
  slice's directed cases and random programs in each mode it adds;
- test386.asm on the RTL to the POST the slice reaches;
- a Quartus 17.0.2 seal with every analysis met;
- a kit run on that seal: the titles it unlocks, and DOOM's `-timedemo
  demo3`, the acceptance games and the WfW 3.11 kit acceptance
  ([Windows corpus](pc386-windows-corpus.md)) rechecked, since paging off
  must keep today's speed. This is the slice's own evidence, as in Phase 4;
  the merge gate's HIL stays N/A for pc386.

A timing miss stops the slice; it never relaxes a check. Titles that need
#1535 count as unlocked once both have landed.

0. **Census.** Land the record's census extensions in `machine_tb --census`
   (paged stems, system registers by number, task switches, V86, the TLB
   models, and a flush on every CR3 write), so each slice reruns the record.
   The keys are in [`pc386-game-drives.md`, "Instruction census"](pc386-game-drives.md#instruction-census).
1. **Paging.** CR0.PG, CR2, CR3 and their flushes; the 16-entry DTLB, the
   8-entry ITLB and the walker; A and D; #PF; physical lines for
   self-modifying code. Built
   ([record](../../../docs/validation/2026-11-08-i386-phase5-paging/summary.md);
   the RTL README's [Paging](../cores/fes-common/rtl/i386/README.md#paging)).
   As built, where it differs from the plan above:
   - **The walker runs only for the oldest uop.** A uop the DTLB cannot
     serve waits as an uncached load does and walks only as the oldest, else
     it replays and its instruction issues alone to the end of its REP
     element. So no walk is on a wrong path, A and D need no separate rule,
     and no older store is in flight. After the walk the access reads memory
     through the slow path, with no fill and nothing forwarded, and does not
     replay.
   - **Fetch walks go through D.** A block whose page the ITLB does not hold
     reads as a hole with a mark; D turns the instruction that uses it, or
     one from a supervisor page at CPL 3, into a walk uop, which fills the
     ITLB and restarts the instruction, or raises its #PF. There is no
     front-end walker.
   - **Deliveries under paging issue serially,** so none replays.
   - **Probes do not translate:** the pushes fault, as Bochs's do.
   - **Store-to-load forwarding** compares linear addresses under paging,
     and a load that meets a store's offset through another linear page
     walks as the oldest (an alias). F1's next blocks, not looked up yet,
     compare for self-modifying code by bits 11:5 alone.
   - **The flushes** also cover a change of A20M or the attribute map, which
     each entry's page and attribute were made with.
   - **Lockstep.** #PF inside REP MOVS and STOS; a page-crossing access
     faulting on its second page; D set by the first write through a read's
     entry; a CR3 write mid-REP; a wrong path that must not set A or D; a
     store into a live page table; every PDE and PTE rights combination at
     CPL 0 and 3; CPL 3 executing from a supervisor page the ITLB holds; a
     #PF on a descriptor or IDT read at CPL 3, whose U/S is 0; a store into
     the second page of an instruction that crosses into a non-adjacent
     frame; an instruction at CPL 3 whose tail is in a supervisor or
     not-present page; a PTE frame
     at or above 64 MiB (a hole) and at FFFF0000h; A20M toggled
     with a paged alias at bit 20; paging toggled around a far jump, as
     CWSDPMI does.
   - **Exit.** test386.asm passes POSTs 08 and 09 and stops at POST 20, or
     at POST 21 with #1535. Its #PF checks (POST 11) run only after POST
     22, so the directed cases above carry the slice's paging coverage.
     Paging off keeps DOOM's demo3 rate.
   - **Unlocks.** Time Circle (32RTM), with #1535. Its loader's first stop
     on the RTL is a MOV CR0 that sets PE and PG together (19CB:0A1B), so
     slice 1 builds that write as well as PG set from protected mode.
2. **Debug register file and inner call gates.** MOV DRn, DR6 and DR7's
   fixed bits, GD; far CALL through a call gate to an inner privilege, with
   the stack switch from the TSS, the parameter copy, and RETF to the outer
   privilege. CWSDPMI's first stop on the RTL is its MOV DRn
   (0018:2B93), before its task switches; Jump 'n Bump, Angband and U.S.
   Navy Fighters return to CPL 0 through a call gate. Built
   ([record](../../../docs/validation/2026-11-09-i386-phase5-dr-callgate/summary.md);
   the RTL README's [Protected mode](../cores/fes-common/rtl/i386/README.md#protected-mode)).
   As built, where it differs from the plan above:
   - **Call gates to the same privilege too.** Phase 2's third slice built
     none, so this slice builds both: far CALL through 286 and 386 gates to
     the same privilege (pushes at the gate's size, wrapping as PUSH does)
     and to an inner one. Far JMP through a call gate stays not built: no
     census title uses one.
   - **The parameter copy repeats two ROM words**, a load from the old stack
     and a store to the new one, by stepping the ROM address back; with no
     microbranch elsewhere, a far CALL's routine holds the direct, the
     same-privilege and the inner forms as conditional uops, and the direct
     CALL and the same-privilege RETF end at their own jumps. The ROM grows
     to 512 words now, not in slice 4.
   - **Bochs's order on the inner path**: the stores to the new stack, then
     the gate's offset against its CS's limit, so a fault there leaves the
     stores written, as Bochs's do.
   - **#DB from GD** has RF clear in its frame (Bochs clears RF before each
     instruction), and a DR7 write does not flush the TLBs (Bochs's does; a
     386's does not).
   - **Lockstep.** Every DRn at CPL 0 and 3, and GD with its clear on #DB;
     call gates of each size with parameter counts 0 and above, #TS and
     #SS on the stack switch, and RETF across privileges.
   - **Unlocks.** U.S. Navy Fighters to its CD-ROM check, with slice 1 and
     #1535.
3. **V86.** Entry by IRETD, the V86 delivery to CPL 0, IOPL-sensitive
   faults, #GP(vector × 8 + 2), I/O through the bitmap in V86 and INS and
   OUTS through it at CPL > IOPL too, V86 segment
   loads. Built
   ([record](../../../docs/validation/2026-11-10-i386-phase5-v86/summary.md);
   the RTL README's [V86 mode](../cores/fes-common/rtl/i386/README.md#v86-mode)).
   As built, where it differs from the plan above:
   - **IRETD branches at its descriptor read.** Bochs reads EFLAGS', CS's
     and EIP's slots before it tests VM, and so does the RTL; the word that
     reads CS's descriptor, which waits for T0 and so finds T4 settled,
     branches for an IRETD into V86 mode: it and the word after it become
     NOPs and the ROM goes on at the V86 return, so a protected-mode IRET
     pays nothing. The return probes the four slots below GS's before its
     first segment load, since Bochs reads all six before writing any.
   - **The delivery from V86 mode is its own routine,** picked in DC from
     VM, rather than conditional uops in `pint`, so no other delivery pays
     for its four extra pushes. VM changes only at the far jump, so a fault
     part way through the delivery is delivered from V86 mode again, as
     Bochs's.
   - **LOCK below IOPL 3 raises #GP(0),** after LOCK's own #UD, as the
     plan above set out.
   - **POPF below IOPL 3 raises #GP(0) before its pop,** as PUSHF, INT n
     and IRET do. The 386's microcode tests IOPL at each one's V86 entry
     before its stack access (reenigne/x86_microcode,
     `80386/microcode_notes.txt`, 7F7-7FF: `7FB if (CPL <= IOPL) goto
     "p POPFd"`, the read at 803). Bochs pops POPF first, so a stack fault
     comes first there, and it runs a LOCK: for both the lockstep's oracle
     steps CLI in the opcode's place, which Bochs faults the same way, and
     compares the deliveries (its `v86-iopl-gp` rule).
   - **A delivery's entry is not checked against CS's limit.** IRETD in V86
     mode loads EIP whole, as Bochs does, so EIP may pass FFFFh until the
     next fetch faults; the entry of that #GP fetches nothing.
   - **The bitmap's read is #1552's routine** (`iochk`: three ROM uops and
     the access), not one load uop with the access; INS and OUTS run it too
     (`iostr`) before the string starts.
   - **Speed.** An INT from V86 mode through a DPL-3 gate and the IRETD
     back take 166 clocks on the latency bench, IN through the bitmap 26.
     About 50 uops make the round trip, most of them ROM words at two
     clocks each.
   - **Lockstep.** test386.asm's V86 cases; INT n at IOPL 0 and 3 through
     gates of DPL 0 and 3; IRETD to V86 from CPL 0 and its refusal from
     elsewhere; I/O at each bitmap edge; an interrupt and a #PF taken from
     V86; HLT and the #UD forms; a LOCK-prefixed instruction at IOPL 0.
   - **Speed.** The V86 delivery's and IRETD's clocks on the latency bench;
     Wolfenstein 3D's page flips per second under JEMM386 against without.
   - **Exit.** test386.asm through POST 21, stopping at POST 22. JEMM386
     boots on the RTL, and
     Wolfenstein 3D runs with EMS under it on the kit.
   - **Unlocks.** Pinball Fantasies (with #1535's bitmap); JEMM386, and with
     it Wolfenstein 3D with EMS and DOOM through VCPI; Ultima Underworld,
     Master of Orion, Darklands and Frontier past their EMS checks, each
     then rechecked.
4. **Task switches.** Every form above, both TSS sizes, busy bits, the back
   link, NT, CR0.TS, and a switch into V86. Built
   ([record](../../../docs/validation/2026-11-11-i386-phase5-tasks/summary.md);
   the RTL README's [Task switches](../cores/fes-common/rtl/i386/README.md#task-switches)).
   As built, where it differs from the plan above:
   - **The 386's order, not Bochs's,** where it shows, from its microcode
     (reenigne/x86_microcode, `80386/microcode_notes.txt` 65C-7E4 and its
     protection tests): the new TSS's busy bit before the old task's save
     (74B-74C); an IRET with NT saves the old task before it reads and
     checks the back link (65F-667), so a back link that faults leaves the
     old TSS written; the new task's LDT, SS, CS and then the data
     segments (7AB-7CE), where Bochs loads CS last; SS's privilege before
     its presence (`TST_DES_SS`); no check of the new EIP against CS's
     limit in the switch (7D0-7E2), so the first fetch faults. Where the
     386 can't be established the RTL takes Bochs's: the TSS limit checks
     up front, the new TSS's read probes before anything is written, CPL 3
     through the LDT's and SS's loads.
   - **The new task's descriptors load after the commit** in a routine DC
     takes as it takes a fault's entry, at the new EIP and length 0
     (`tsload`, `tsv86`), so a fault there is the new task's with no more
     machinery. The commit is a far jump that does not end the instruction;
     a delivery's exception stays active through it.
   - **One shared body.** A far JMP's or CALL's descriptor check and a
     delivery's gate are tgo words that go on at the switch for a TSS or a
     task gate (`fes_i386_seq`), as IRETD's vgo goes on at the V86 return;
     an IRET with NT set starts there from DC, which replays IRET when an
     older POPF changed NT under it. 103 ROM words, 435 of 512 in all; the
     word grows to 133 bits.
   - **The new task's registers load straight from its TSS,** after reads
     of its first and last bytes, so no temporaries hold them; the switch's
     uops issue one at a time under paging, so none replays part way.
   - **Lockstep rules.** A fault at the first fetch of a transfer's target
     (a handler's, a new task's) is within the transfer's step in Bochs and
     the RTL's next event, as on a 386, which the lockstep takes into the
     step (`fetch_rule`; this fixes #1663); the oracle takes the old TSS's
     bytes an IRET with NT saved before its back link faulted
     (`iret_save_rule`). Task-switch programs (`--task-programs`) add a
     handler task and its task gates, and JMP, CALL, INT and V86 switches,
     from the generator's side stream, so earlier seeds' programs stay.
   - **Titles (Kit A).** Descent reaches its main menu; Jump 'n Bump and
     NetHack start. Angband exits with DJGPP's SIGNOFP at its first ESC: a
     machine without a 387 needs `EMU387.DXE`, which its drive lacks (the
     census's oracle had a 387).
   - **Lockstep.** test386.asm's task cases; #PF through a task gate and
     back by IRET with NT, as Descent does, and the old task's saved NT
     cleared; a JMP to a TSS whose EFLAGS image has NT set; a switch whose
     new CR3 maps the GDT or LDT differently; a switch into
     a V86 task with selectors that are not valid descriptors; an interrupt
     from V86 through a task gate and the IRET back; far JMP to a TSS between CPL 0
     and 3, as CWSDPMI does; each #TS case; a busy TSS; a fault after the
     commit point; a switch with paging off, which must leave CR3 alone; a
     switch to a 16-bit TSS from code with live FS and GS, and one out of a
     16-bit task.
   - **Exit.** test386.asm passes completely, POST 11's #PF table included:
     Phase 5's exit with slice 3.
   - **Unlocks.** Descent; Jump 'n Bump, Angband, NetHack and Chris's 3D
     Benchmark, with #1535; Quake to its x87 stop; Strike Commander.
5. **Breakpoints and single step.** DR7's instruction and data
   breakpoints, RF, DR6's B, BS and BT bits, the T bit's trap and TF's
   single step, for the compatibility contract.
   - **Lockstep.** Each breakpoint kind and length, RF after IRETD, a data
     breakpoint inside REP, a breakpoint in V86, and local and global
     enables across a task switch; a switch to a TSS with T set; TF over
     each instruction class, REP strings, MOV SS (the trap after its
     follower), INT n and a fault.
   - **Unlocks.** No title in the census; DOS debuggers.
   Built ([record](../../../docs/validation/2026-11-11-i386-phase5-debug/summary.md);
   the RTL README's
   [Breakpoints and single step](../cores/fes-common/rtl/i386/README.md#breakpoints-and-single-step)).
   As built, where it differs from the plan above:
   - **The 386's DR6 and RF.** A #DB never clears DR6's bits, only ORs in
     its own (the 386's microcode 3A3, 93F, 7E0; its manual's 12.2.3), and
     a #DB's EFLAGS image has RF as it is (BREAKPOINT_CMN skips FAULT's RF
     set), where Bochs clears B0-B3 and BT first and clears RF before an
     instruction runs; slice 2's GD #DB changes with them. RF clears as an
     instruction completes, not at its first uop. The lockstep's
     `dr6_rule` and `db_rf_rule` carry the two differences
     (`divergences.toml`'s `[[lockstep]]`).
   - **Instruction breakpoints fault at EX, not at AG.** AG compares the
     fetched linear address it already holds; RF and a MOV SS shadow are
     only certain at EX, so M1 stops the matching uop touching memory
     (no read, walk or fault), and EX makes it the #DB or, suppressed, a
     replay that skips the breakpoint once.
   - **Traps are boundary events,** beside NMI and INTR, not WB faults: the
     CPU takes two cycles at the boundary to compare the next instruction's
     address with the breakpoints, so a trap and the next instruction's
     breakpoint come as one #DB, and both come before NMI and INTR (the
     386 manual's table 9-2). An interrupt costs those two cycles more.
   - **The T bit** costs one ROM word (436 of 512): a 386 TSS's word at 64h
     into T5 during the switch.

After slice 4, by the census, eight titles that stop on Phase 5 today run:
Time Circle, Pinball Fantasies, Descent, Strike Commander and the four
CWSDPMI titles that need nothing else. U.S. Navy Fighters and Quake reach
their next stops, the four EMS titles get past their EMS checks, and
Wolfenstein 3D runs with EMS under JEMM386.

## Milestones

| Milestone | Content | Exit |
| --- | --- | --- |
| Phase 0 | Oracle adapter and corpus runners | **Complete:** Bochs is selected; both corpora run against it and known divergences have deciding cases |
| Phase 1 | Real-mode pipeline: twelve stages, data-port latency model, static not-taken prediction and real-mode microcode | **In progress:** the first [memory slice](#memory-slices) puts L1I, L1D and the bus interface on DDR port 0, with uncached MMIO, DMA and FLUSH ([record](validation/2026-10-28-i386-memory-path.md)). That record covers 1,744,099 corpus states, 32,000 random programs, and an RTL machine boot of FreeDOS. DC decodes ahead of D; the current slice includes register, immediate and memory-operand forms, a D–WB load freeze, near stack operations, real-mode far JMP/CALL/RETF and LES/LDS/LSS/LFS/LGS. The record's Quartus fits and nextpnr routes time this memory slice as diagnostics, not package or hardware acceptance. L2, real-mode microcode and measurements of DDR and SDRAM line fills through the CPU remain. Extend lockstep and route coverage as slices land. Exit requires full real-mode lockstep, whole-CPU routed fmax and area, and DDR and SDRAM line-fill measurements through the CPU path against the [DDR check](#l2-and-coherence) ([far-transfer record](https://github.com/DeanoC/fes/blob/main/sources/misteross/docs/validation/2026-10-26-i386-far.md#result)) |
| Phase 2 | Protected mode without V86 or paging: descriptor loads, privilege, interrupt and trap gates, exceptions, and MOV DRn privilege checks. Enough for unreal mode and DOS extenders | **In progress:** the first slice ([#1369](https://github.com/DeanoC/fes/issues/1369)) builds MOV to and from CR0, CR2 and CR3, LMSW, SMSW, LGDT, SGDT, LIDT and SIDT, protected-mode segment loads from the GDT with their checks, error codes and accessed bit, and far JMP to a code segment at CPL 0: enough for unreal mode, which HIMEMX's XMS moves and Ultima VII's Voodoo memory manager use ([record](../../../docs/validation/2026-11-01-i386-phase2-unreal/summary.md)). The second slice ([#1406](https://github.com/DeanoC/fes/issues/1406)) delivers exceptions, INTR and NMI at CPL 0 through interrupt and trap gates with their error codes, EXT, double fault and shutdown, and builds INT n, INT3, INTO and IRET, far CALL and RETF to the same privilege, LLDT and TI=1 loads, LTR, SLDT, STR, LAR, LSL, VERR, VERW and ARPL ([record](../../../docs/validation/2026-11-02-i386-phase2-idt/summary.md)). The general CS-limit check ([#1414](https://github.com/DeanoC/fes/issues/1414)) raises #GP(0) for an instruction that starts or runs past CS's limit and for a near branch, call or return to past it, under any limit and in either mode, as DOS/4GW's 16-bit kernel segments need ([record](../../../docs/validation/2026-11-02-i386-cs-limit/summary.md)). The third slice ([#1535](https://github.com/DeanoC/fes/issues/1535)) takes its scope from the pc386 compatibility census's ring-3 DPMI hosts, measured on the Bochs CPU ([record](../../../docs/validation/2026-11-07-i386-phase2-ring3/summary.md)). Borland's DPMI16BI and RTM (Jazz Jackrabbit, Tyrian, Cyberdogs) use: IRET from CPL 0 to CPL 3 with SS:ESP from the frame and DS, ES, FS and GS nulled below the new CPL; exceptions, INTR and INT n from CPL 3 through 286 interrupt gates at DPL 3 to CPL 0 on a 286 TSS's 16-bit SS0:SP0 (#GP(0) from HLT at CPL 3, #NP from segment loads, far CALL and RETF); far CALL, RETF and IRET at CPL 3; segment loads with their CPL checks; IOPL 3, so CLI, STI, IN, OUT, POPF and IRET run at CPL 3 without the I/O permission bitmap; no call gate, task switch, paging, V86 or debug register. The slice builds CPL as architectural state with every descriptor check against it, IRET to an outer privilege, deliveries to an inner privilege through 286 and 386 gates on 286 and 386 TSSs with #TS, the instructions only CPL 0 runs (#GP(0)), CLI and STI under IOPL, POPF's and IRET's IF and IOPL by CPL and IOPL, and the I/O permission bitmap for IN and OUT. CWSDPMI (Jump 'n Bump, Angband, NetHack, Chris's 3D Benchmark, Quake) turns paging on, switches tasks by far JMP to TSSs, calls through a 386 call gate and writes DR0-DR3 and DR7, and Borland's 32RTM (Time Circle) turns paging on from its real-mode loader: Phase 5. Still not built, each stopping the CPU with its reason: RETF to an outer privilege, call gates, task gates and task switches, INS and OUTS under the bitmap, and debug registers. MOV DRn gets only its CPL check; debug-register behavior, inner call gates, INS/OUTS bitmap checks, and task gates and task switches are Phase 5. test386.asm enters protected mode with paging on, so its protected-mode part waits for Phase 5's paging. Exit: test386.asm's real- and protected-mode parts pass in RTL; random protected-mode lockstep clean |
| Phase 3 | First playable: the CPU in `fes.pc386` with the scope the acceptance games set, L2 on DDR, the open BIOS, the governor | FreeDOS boots in simulation; first sealed package; Wolfenstein 3D, Ultima VI, DOOM and both Ultima VII games play on a kit, with the two presets recorded |
| Phase 4 | Speed: BTB, return stack, early ALU, real-mode far-branch prediction; the [plan](#phase-4-speed) adds the store-to-load wait and orders the slices by the measured profile | Each feature with its microbenchmark and period-benchmark change, DOOM's `-timedemo demo3` frame rate on the kit before and after, and Wolfenstein 3D's page flips a second on the bench (the kit's capture holds it at 30 fps, so the kit run checks for regressions) |
| Phase 5 | V86, paging and task switches, and the debug registers; the [plan](#phase-5-v86-paging-and-task-switches) orders five slices by the titles each unlocks: paging, the debug register file, V86, task switches, breakpoints ([#1535](https://github.com/DeanoC/fes/issues/1535)'s ring 3 first) | test386.asm passes completely; JEMM386 boots; Wolfenstein 3D runs with EMS under it |
| Phase 6 | x87: the [plan](../../../docs/validation/2026-11-12-i386-x87-plan/summary.md)'s slices: the oracle's AT error path and census, a fit spike, then the unit's interface and state, add and multiply, divide and square root, transcendentals, and the governor's 387 timing | Quake's timedemo and Screamer run on a kit; TestFloat's extF80 vectors and random x87 lockstep pass; Linux 2.0.0 boots with its 387 |
| Phase 7 | Options: `i486-isa`, second-level TLB, line-wide strings, gshare, descriptor lookaside, LOADALL (0F07) | Only with a measured need |

## Decisions

Settled on 2026-10-24:

- DSP blocks are used wherever they help ([rule 6](#platform-constraints)).
- Guest RAM is in HPS DDR port 0. The Phase 1 data-port latency model and
  D–WB freeze are checked in host lockstep; actual DDR and SDRAM line fills
  through the CPU remain to be measured
  ([latency check](#l2-and-coherence)).
- `i486-isa` is a later extension (Phase 7), not part of the first acceptance.
- The [first acceptance games](#first-acceptance-games) set the machine's
  scope, its open firmware and the speed defaults: `max`, with per-game
  presets for Ultima VI and The Black Gate.
- Without an FPU, the CPU behaves as a 386 with an empty 387 socket on an AT
  board ([FPU](#fpu)).

Settled through 2026-10-26:

- After the first Phase 1 spikes, the front end gained the L stage and D took
  over operand forwarding and index scaling
  ([microarchitecture](#microarchitecture)).
- DC now separates opcode and address-mode decode from D's register reads,
  forwarding, hazards and issue. The twelve-stage pipeline adds one cycle to
  every redirect; a taken branch is 11 cycles from the next retirement,
  compared with 10 before the cut ([#1124](https://github.com/DeanoC/fes/pull/1124)).
- A late load freezes D through WB until its bytes arrive. Both forwarding
  tables hold during the freeze; WB flushes and redirects wait for it
  ([data-latency record](https://github.com/DeanoC/fes/blob/main/sources/misteross/docs/validation/2026-10-26-i386-data-latency.md)).
- The latest whole-CPU far-transfer route used here is 69.43, 70.48, 74.40
  and 70.34 MHz in nextpnr, limited by D on seed 1, Q on seed 2, and DC on
  seeds 3 and 4. The Quartus oracle is 103.73, 98.34, 100.78 and 104.47 MHz,
  Q-limited on every seed with seed 2 below 100 MHz. About 80 MHz remains a target;
  the route gap remains tracked in
  [DeanoC/nextpnr#300](https://github.com/DeanoC/nextpnr/issues/300).
- The start-after-next idea for Q
  ([#1097](https://github.com/DeanoC/fes/issues/1097)) can be reconsidered if
  Q continues to limit after the measured D and EX cuts.
- Shift and rotate flags apply a cycle late, from WB; a flag reader right after
  one waits one cycle at D ([#1115](https://github.com/DeanoC/fes/pull/1115)).
- Near PUSH, POP, CALL rel, RET, LEAVE and JMP r/m operations, plus real-mode
  far JMP/CALL/RETF and LES/LDS/LSS/LFS/LGS, are implemented. Both forwarding
  tables track the early ESP result; a far CALL probes the stack before its
  writes ([#1141](https://github.com/DeanoC/fes/pull/1141), [#1143](https://github.com/DeanoC/fes/pull/1143)).
- A CPU reset keeps the L2's contents, and FLUSH completes in every CPU state
  ([commit](#commit-exceptions-and-interrupts)).

Settled on 2026-10-28:

- An uncached load that reaches M2 behind older uops replays: WB restarts its
  instruction and D issues it one uop at a time, rather than M2 holding while
  EX and WB drain, which D's forwarding tables and the freeze, built for D
  to WB holding together, do not allow ([memory types](#memory-types)).

Settled on 2026-10-29:

- The L1D's tags are compared in M1 and the hit registered for M2, and every
  input of the D to WB freeze is one register: the L1D's wait is computed
  from its next state, an uncached load waits a cycle before deciding to read
  or replay, and the write buffer takes stores from a commit register. The
  first slice's tag compare in M2 put the freeze 9–13 LUT levels deep, and
  it routed at 36 MHz against the base's 61.5; with the cuts it routes at
  48.3, the rest wire across a larger design
  ([memory types](#memory-types),
  [record](validation/2026-10-28-i386-memory-path.md#timing)). With paging,
  the DTLB's page reaches M1's compare a stage earlier than the design had it.
- Self-modifying code is checked against one run of lines, from CS.base + EIP
  to the block F1 loads next, which sequential fetch makes the whole of what
  is in flight, rather than against each stage's lines. A hit restarts an
  instruction through the replay path once the storing instruction has
  ended, rather than flushing on the spot, so the decision reaches only
  registers and the storing instruction completes as decoded. The corpus, a
  386EX's, runs under `queue16`; random programs and directed cases check
  `coherent` against Bochs
  ([self-modifying code](#self-modifying-code),
  [record](validation/2026-10-29-i386-smc.md)).

Settled on 2026-11-08 ([Phase 5](#phase-5-v86-paging-and-task-switches)):

- The DTLB is 16 entries at M1, each entry's physical page compared with the
  L1D's tags in parallel with its linear-page CAM, so the 2026-10-29
  decision's registered hit stands. No second-level TLB, and 8 ITLB entries
  looked up in F1, from the oracle census of the Phase 5 titles.
- A walk that sets A or D waits until its uop is the oldest, replaying
  otherwise, so no wrong path changes a page table.
- The BTB and return stack stay linear, with no flush on a CR3 write: the
  fetch check and EX's return compare already catch a remapped target.
- Phase 5's slices run paging, the debug register file, V86, task switches,
  then breakpoints. Paging alone unlocks no blocked title, and a switch
  into V86 needs V86 first.

Open for the x87 phase (the [plan](../../../docs/validation/2026-11-12-i386-x87-plan/summary.md#open-questions-for-deano)):
all-fabric or the HPS for the slow operations; what to give up if the unit
does not fit under 92%; whether transcendentals match Bochs or follow the
387's method; real-387 measurements; and the identity's default.

## Location

The RTL goes in `cores/fes-common/rtl/i386/` beside `z80/` and `riscv/`, with
`fes_i386_cpu` as its top. The microcode source table and its generator go in
`scripts/`, and the Verilator harness and oracle adapter go in
`cores/fes-common/sim/`.
