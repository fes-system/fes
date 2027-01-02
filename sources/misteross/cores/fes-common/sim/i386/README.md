# i386 lockstep oracle, corpus runners and RTL checks

Phase 0 of the i386 CPU design (archive DeanoC/fes#1068): an external emulator as the
lockstep oracle, checked against two corpora, with a divergence list naming the
deciding case for every disagreement. Phase 1 adds Verilator checks of the
[front-end, D and AG RTL](../../rtl/i386/README.md), the front end against the
oracle, the [whole-CPU lockstep](#whole-cpu-lockstep) of `fes_i386_cpu`
against the oracle, and the routed [timing spikes](#timing-spikes).

Everything here is test-only. The oracle, the corpora and the tools that build
them are fetched into the ignored `build/` directory and never enter a package
or an RTL source list.

## Oracle

The oracle is the [Bochs](https://github.com/bochs-emu/Bochs) CPU at revision
`30cfd566ecc8deb33e56e801e32b444a7041b6d2` (tag `REL_3_1_FINAL`,
LGPL-2.1-or-later), configured as a 386DX:

| Option | Why |
| --- | --- |
| `--enable-cpu-level=3` | 386 instruction set, CR0 reserved bits read as 1, no CPUID, BSWAP/XADD/CMPXCHG/INVD/WBINVD/INVLPG raise #UD, EFLAGS.AC not writable |
| `--enable-fpu` | WAIT and ESC take the architected EM, MP and TS exceptions. Without the FPU Bochs raises #UD for WAIT and never faults on ESC. Its 387 is made to read as an empty socket for each ESC step (the lockstep's no-387 rule, [Known limits](#known-limits)) |
| `--enable-x86-debugger` | DR0-DR3, DR6 and DR7 breakpoints |

The revision, the patch and the lists of oracle and suite sources live in
[`oracle_sources.toml`](oracle_sources.toml). `scripts/fes_i386_oracle.py`
reads them from there, and the pc386 seal hashes the files they name as data
without importing the provisioner (#1984). A file added to either list goes
into that data file.

`scripts/fes_i386_oracle.py` fetches that revision only when a runner is given
`--download`, refuses a checkout that is not the clean pinned commit, configures
it with the options above and builds the CPU, FPU and softfloat libraries plus
Bochs' parameter tree. Before configuring the copied build tree it applies the
maintained [386 stack-limit patch](bochs/flat-stack-limit.patch), licensed
LGPL-2.1-or-later like Bochs. The clean pinned checkout is never modified. The
patch bytes enter the build key and a copy is retained in the build tree; a
patch that does not apply with zero fuzz fails the build. The patch corrects a
flat 4 GiB SS write that straddles the segment limit: this is #SS before page
translation, as specified by the [80386 manual, section 6.3.1.2](https://pdos.csail.mit.edu/6.828/2018/readings/i386/s06_03.htm)
and [section 9.8.12](https://pdos.csail.mit.edu/6.828/2007/readings/i386/s09_08.htm).
The directed paging controls check cold and cached segment access, crossing and
adjacent in-limit 16- and 32-bit stack writes against the patched oracle and
expected exception frames. Lockstep reports record the upstream revision and
source digests for the built patch, provisioner, adapter and test suite, plus
digests of the linked oracle objects and testbench as execution evidence. The
pc386 sealer requires the declared source identity to match its target tree;
it does not require host-specific binaries to be identical. Older reports lack
these fields and must be regenerated. Nothing else of Bochs is compiled or
packaged.

### Choice

The design allowed MAME's i386 core or Bochs at CPU level 3, whichever passes
more of the corpora. Both were built behind the same adapter interface and run
against both corpora:

| Corpus | Bochs 3.1 (level 3) | MAME 0.289 `i386_device` |
| --- | --- | --- |
| SingleStepTests/80386 states passing (of 1,758,699) | 1,433,608 | 1,213,134 |
| test386.asm | reaches POST FFh; 9 divergence groups; POST EEh text identical to the reference | stops after POST 20h (hangs in the ring-3 tests); 12 failed checks before that; no POST E0h, EEh or FFh |

Bochs passes 220,474 more SingleStepTests states and is the only one that
finishes test386. MAME matches the 386EX where Bochs does not on 68,555 states,
almost all AF after shifts (63,622). Bochs matches where MAME does not on
289,029, including no #GP for real-mode limit violations such as a word access
at offset FFFFh (89,415, which the design requires), no #SS on stack wrap
(15,017), AND/OR/XOR/TEST leaving AF unchanged (100,073), a missing #UD for an
invalid LOCK (16,278), wrong RCL/RCR results (13,663) and MOV CS without #UD.
The MAME build used for this comparison (MAME's own sources against a stub
device framework, with data breakpoints stubbed) is not kept; nothing in the
corpora enables DR7.

### Adapter

[`i386_oracle.h`](i386_oracle.h) is backend-neutral; [`bochs_oracle.cpp`](bochs_oracle.cpp)
implements it and supplies the platform objects the Bochs CPU links against.

- `step()` either takes the event pending at the instruction boundary (a debug
  trap, NMI or INTR) and stops at the handler's first instruction, or executes
  one instruction. A faulting instruction delivers its exception within the
  step and does not retire. A REP string instruction retires in one step
  unless an event is pending between iterations, which it then takes. The
  result lists the events
  (exception, external interrupt, NMI, software interrupt), the linear and
  physical address and size of every write, and whether the CPU is halted or
  shut down. A debug trap due between a REP string's iterations (single
  step, a data breakpoint) is taken within the step after that iteration,
  as an interrupt raised there is.
- `get_state()` / `set_state()` cover the GPRs, EFLAGS, EIP, the six segment
  registers with their hidden caches, LDTR, TR, GDTR, IDTR, CR0, CR2, CR3 and
  DR0-DR3, DR6, DR7. `set_state()` keeps a pending debug trap (Bochs's
  `debug_trap`): the lockstep's rules hand the oracle the RTL's state
  between instructions, after which the trap the last instruction armed
  must still come; `reset()` clears it.
- Memory and I/O are served by a `Bus`. `page()` hands the oracle 4 KiB-aligned
  host pages ([`PageMemory`](i386_oracle.h) allocates them); instruction fetch
  needs them. Other memory goes through `read()` and `write()`. INTR is a level
  sampled at instruction boundaries and acknowledged through
  `interrupt_acknowledge()`; NMI is an edge, blocked until IRET.
- `set_iteration_hook()` names a function called after each iteration of a
  REP string instruction a step runs, with the iterations the step has run
  (Bochs's `BX_INSTR_REPEAT_ITERATION`). It may raise INTR or NMI, which the
  instruction takes after that iteration unless it is the last.
- `set_a20()` masks physical bit 20. `invalidate()` tells the oracle the
  harness changed memory behind it.
- `decode()` returns Bochs' decode of one instruction without executing it:
  whether it ends within 15 bytes, its length, and whether the configured CPU
  raises #UD for it. It touches no CPU state.

- `x87_state()` returns the whole coprocessor as FNSAVE stores it
  (`X87State`): control, status with TOP, the tag word FNSTENV computes,
  the last opcode, the x87 pointers and the eight physical registers.
  `x87_differences()` names the fields two states differ in.
- `set_at_coprocessor(true)` fits the 387 as on an AT board (#1768 slice 0;
  the `[[x87]]` entries of [`divergences.toml`](divergences.toml)). The
  CPU's ERROR# input is tied inactive, so no ESC or WAIT raises exception 16
  or sleeps for IGNNE# inside a step. `x87_irq13()` is the 387's ERROR#
  (ES), for the bench to drive into the slave PIC as IRQ 13. ERROR# going
  active latches BUSY#. While the latch is set, every ESC except FNINIT and
  FNCLEX, and WAIT, holds before it starts unless #NM or #UD comes first.
  The step retires nothing and sets `StepResult::x87_held`, and an NMI or
  INTR taken while held returns to that instruction. A byte written to
  port F0h clears the latch; one to F1h resets the 387 to control word 037Eh
  and status word 8081h, with B mirroring ES and every tag empty. Off by
  default: the lockstep without `FES_I386_X87=387` and the corpus runners run
  as before.
  [`x87_tb.cpp`](x87_tb.cpp) checks it on the oracle alone (if1, held-nmi,
  no-wait, fnstsw, nm-first, wait-mp0, wait-mp1, f1-reset, accessor, off, fresh, fsetpm),
  from `tests/test_fes_i386_oracle.py`.

Bochs pauses a REP string instruction whenever it stores near code it has
decoded; the adapter continues it within the step. A REP that overwrites its
own encoding is re-decoded by Bochs, which is one of the listed divergences.

### The level-4 oracle

A second configuration of the same pinned Bochs, at `--enable-cpu-level=4`,
for the 486 identities (archive DeanoC/fes#1962).
`scripts/fes_i486_oracle.py` builds it beside the level-3 oracle: its own
configured tree (`bochs-level4-*`), Bochs's CPU-model library
(`cpu/cpudb/libcpudb.a`), one edit to the copied Bochs tree in place of the
stack-limit patch (written for `BX_CPU_LEVEL == 3`; whether a 486 keeps that
#SS is not established): `gate_cr4_on_vme()` gives the two MOV CR4 entries
of Bochs's opcode table VME's feature in place of the 486's, and the build
fails unless each matched once. It has its own output directory
(`build/sim/fes-i386-oracle/bin-level4`).
`scripts/fes_i386_oracle.py` and the level-3 Bochs patch are not edited for it, so
the level-3 Bochs tree is built from the inputs it had. The adapter
(`bochs_oracle.cpp`) and the lockstep testbench (`lockstep_tb.cpp`) are
shared and compile for either level; what is level 4's in them is under
`BX_CPU_LEVEL == 4` or the testbench's `i486` flag.

The CPU is Bochs's one 486 model, `i486dx4`, with VME excluded: the six 486
instructions and CPUID, CR0's NE, WP, AM, NW and CD with WP enforced,
EFLAGS.AC and ID, and exception 17. That is a later-stepping 486 with CPUID.
The 486 identity has no VME (Deano, 18 November 2026; tracker #1962), so
it has no CR4 (data book 4.2.3.1: CR4 is only on parts with VME, PVI or
PSE). VME is excluded by one string in the adapter, and the level-4
provisioner gates MOV to and from CR4 on VME, so both are #UD; `State` has
no CR4.

It is not every 486, and in these places it is not a 486 at all:

| Item | Bochs level 4 | A 486 | What is done |
| --- | --- | --- | --- |
| Reset EDX | 0 (`cpu/init.cc`) | The identifier, family 04h in DH (Intel486 Programmer's Reference Manual 10.1 and Figure 10-1; data book 241731-002, Tables 9-8 and 9-9) | The adapter's `reset()` sets EDX to CPUID leaf 1's EAX, 0480h |
| DR6 at reset | FFFF1FF0h (`cpu/init.cc`) | FFFF0FF0h (Intel486 Programmer's Reference Manual, Table 10-1) | The adapter's `reset()` sets it |
| DR7 at reset | 00000400h | 00000000h in both documents (PRM Table 10-1, data book Table 9-8), which call undefined bits reserved | Nothing: bit 10 reads 1 on the RTL's 386 too. What a 486 reads there is a question for a real one |
| MOV TRn | #UD at every level | TR3 to TR7 exist (PRM Appendix E, Table 10.1; data book 14.0 item 9) | The lockstep's MOV TRn rule steps a substitute on the oracle; against the level-4 oracle it takes in TR3. The registers' cache and TLB test functions have no oracle |
| MOV CR4 | Runs: CR4 reads 0 and a set bit is #GP(0) | CR4 is only on parts with VME, PVI or PSE (data book 4.2.3.1); the 486 identity has none | The level-4 provisioner gates MOV CR4 on VME, so it is #UD, as on a 486 without CR4 |
| A 486 without an FPU | None: the model enables the x87 and a 486 model without it is fatal (`cpu/cpudb/intel/i486dx4.cc`, `cpu/cpuid.cc`) | The 486SX | An SX is to be checked as the empty 387 socket is, by the no-387 rule. Not built yet |
| CPUID leaf 1 | EAX 0480h, EDX bit 0 set | Per part (data book Table 9-9, AP-485) | The suite pins the DX4's values; another identity's are its build parameter's. In random programs the CPUID rule (below) holds the oracle to them and the RTL to the 486SX's |
| CPUID above leaf 1 | Leaf 1's answer | Zeros (data book Appendix B) | The CPUID rule |
| DR6 bit 12 | Settable by MOV | Settable on the Intel486 (Intel SDM vol. 3, the debug registers' compatibility notes) | Nothing: both sides hold it; reset clears it (above) |

`scripts/fes_i486_cases.py` holds the directed cases of the 486's differences
from a 386, each a program with the result a 486 gives and the document
section that says so. `scripts/test_fes_i486_lockstep.py` runs them twice:

- **the oracle's self-check**: `i486_tb.cpp` runs each on the oracle alone,
  and its ending and registers must equal the case's row, as must the state
  after reset. A row whose source is "Bochs" records what the oracle does
  where no document read says;
- **the CPU in lockstep**: `lockstep_tb.cpp` in `FES_I386_MODE=i486`, which
  runs only against this oracle (of the other modes only `random` runs against
  it, below), at each CPU
  identity: the 386 (`I486 = 0`, which every package builds) and the 486SX
  (`I486 = 1`, i486 slice 2; `docs/i386-cpu-design.md`, "The i486
  identity"), on the RTL or, with `--netlist`, on the seal's netlist. Each
  case either keeps step to its end or stops at its first mismatch. A stop
  before the case's probe, the first instruction that needs a 486, fails;
  and each identity's stops must equal its list:
  [`i486-expected-stops.txt`](i486-expected-stops.txt) for the 386, where
  every 486 case stops, and
  [`i486-expected-stops-486sx.txt`](i486-expected-stops-486sx.txt) for the
  486SX, where only by-design stops remain. A change to what either identity
  does edits its list in the same commit.

In the `i486` mode the state comparison uses the 486's masks: CR0 under
E005003Fh, EFLAGS with AC and ID. The cases start from CR0 60050030h, with
CD, NW, AM, WP and NE set, because the RTL's 386 reads CR0 bits 30-5 as
ones and the 486SX holds the bits: so the two sides agree until a case
changes one of those bits, and a case that needs AM or WP clear writes CR0
itself as its probe. After the
cases the mode runs the #UD probes a 486 keeps (`ud_probes16(true)`), each
alone in real mode as a row `ud-<name>`, which must raise #UD on both sides.

```
python3 scripts/test_fes_i486_lockstep.py --download
python3 scripts/test_fes_i486_lockstep.py --oracle-only
```

`scripts/sim_fes_pc386.py --cpu-level 4` boots the machine on this oracle
(boot, game and wfw), under `build/sim/fes-pc386-level4`. With `--cpu rtl`
the RTL is then the 486SX identity (`I486 = 1`): the oracle backs its stops,
and a reset starts it with the 486SX's signature, 042Bh, in EDX.
With it the instruction census adds `ac:<stem>` and `id:<stem>` (EFLAGS.AC
or ID changed), `cr0.486:<bits>:<stem>` (CR0's NE, WP, AM, NW or CD changed)
and `exc:<vector>:<stem>` (exception 6, 16 or 17 raised, which names an
instruction the CPU rejected: it did not retire, so no other key has it).

#### The 486 lockstep scope

What the lockstep is for a 486 identity. At level 4 the `i486` mode runs
the 486 masks, the directed cases and the 486's #UD probes, and the `random`
mode runs the random programs ([Random programs at level
4](#random-programs-at-level-4)); the testbench refuses every other mode
against the level-4 oracle. Each row below says what is built. The
counts are the plan record's (`docs/validation/2026-11-17-i486-plan/summary.md`
in archive DeanoC/fes#1963, "What ran, and what it
showed"), from the unchanged level-3 suite run against a level-4 oracle at
reduced program counts.

| Part of the lockstep | Level 3, the 386 | A 486 identity |
| --- | --- | --- |
| State comparison, CR0 | Mask 8000000Fh: PE, MP, EM, TS, PG | Mask E005003Fh: those and ET, NE, WP, AM, NW, CD (built: `i486` mode) |
| State comparison, EFLAGS | Mask 0003FFFFh | Mask 0027FFFFh, adding AC (bit 18) and ID (bit 21) (built: `i486` mode) |
| A run's starting CR0 | Bits 30-5 ones, as Bochs's 386 reads them | The directed cases: 60050030h (above). The random programs: ET, and the cache, AM, WP and NE bits chosen per program (below) |
| Directed 486 cases | None | `scripts/fes_i486_cases.py` (built); each moves to `agree` as its feature is built |
| The #UD probes (`ud_probes16`) | CPUID, INVD, CMPXCHG, BSWAP, MOV CR4 and MOV TR3 are #UD | All but MOV CR4 leave the list; the rest run in the `i486` mode (built) |
| The every-encoding sweep (`unbuilt`) | The 0F 08, 09, A2, B0, B1, C0, C1, C8-CF and 0F 01 /7 rows are #UD | They execute: 3,904 of 53,008 encodings change |
| `divergences.toml` | `ud-invlpg`: Bochs runs INVLPG, the 386 rejects it | `ud-invlpg` is no divergence for a 486: the `invlpg` and `invlpg-reg` cases hold its answer, and the `i486` mode reads no divergence list (built). The random programs read the whole list, as at level 3 (below). `mov-tr` takes in TR3 (built: the lockstep's MOV TRn rule). `dr6-sticky`, `db-frame-rf`, `icebp-gd`, `umov` and `ud-0f0d` each need a 486 answer, which no document read gives. The five `[[x87]]` entries are the 387's BUSY# latch and need 486DX versions |
| Random, protected-mode, task, debug and undefined programs | Treat CR0's upper bits as inert | Built: the `random` mode with `isa486` chooses CR0's bits and adds the 486's forms (below) |
| SingleStepTests corpus | The 386EX's results decide | Stays a 386 corpus. It runs on the 386 identity only |
| test386 | `CPU_FAMILY=3`, undefined flags checked | A 386 test. On a 486 identity only with `TEST_UNDEF` off |
| No-387 rule | The empty socket | The 486SX, with ET's value excepted (ET reads 1) |
| Stack-limit patch | Applied | Not applied. Whether a 486 keeps that #SS is not established |

#### Random programs at level 4

`scripts/test_fes_i486_lockstep.py` runs the level-3 suite's five random sets
(`FES_I386_MODE=random`, with the level-3 runner's seeds and sizes, and two
seeds again without latency) at the 486SX identity against this oracle,
after the oracle's self-check and before the directed cases in lockstep;
`--random-only` runs them alone, and
`--netlist` runs them on the seal's netlist. With the level-4 oracle the
testbench sets the generator's `isa486`, whose choices all come from its
`side` stream, so a level-3 seed's programs are byte for byte as before:

- **Start state.** CR0 has ET; CD and NW both set, CD alone or neither; AM
  three times in four; WP and NE at random. EFLAGS.AC and ID at random.
- **486 forms**, a tenth of instructions: BSWAP of 32 and 16 bits; XADD and
  CMPXCHG of each size, register and memory, LOCK now and then (on a
  register form, #UD); INVD; WBINVD; INVLPG m; CPUID of leaf 0, 1, 2 or a
  random leaf; AC toggled by POPFD.
- **Paging bursts** add INVLPG, and PTE stores followed by the INVLPG of
  their page; **ring-3 bodies** add alignment checks: misaligned and
  aligned loads and stores, and a misaligned stack (DEC ESP, PUSH, POP,
  INC ESP). The undefined-encoding lists drop what a 486 runs.

The level-3 rules apply as they are, `divergences.toml` included: where a
486's answer is not documented, the 486SX keeps the 386's (the vectors'
undefined flags, `dr6-sticky`, the CS-limit, IRET-save and #SS-error rules).
Four rules are level 4's:

| Rule | What it does | Source |
| --- | --- | --- |
| CPUID (`cpuid_rule`, counted as `cpuid-486sx`) | At a CPUID of a leaf other than 0 that retires with no event, the oracle's EAX, EBX, ECX and EDX must be the DX4's leaf 1 (`0480h`, 0, 0, 1); they are then set to the 486SX's, leaf 1 `042Bh` and zeros, zeros above it, which the RTL is held to | `cpu/cpudb/intel/i486dx4.cc`; Deano, 21 November 2026 (`042Bh`); data book Appendix B (zeros above leaf 1) |
| DR6 of disabled breakpoints (`dr6-disabled-b`) | At a #DB, DR6's B0-B3 of breakpoints that DR7 does not enable are taken from the RTL; an enabled one's is compared. Bochs keeps a disabled breakpoint's match pending into a later #DB | Intel SDM vol. 3, DR6: a B bit "may or may not be set if the breakpoint is not enabled by the Ln or the Gn flags" |
| #AC's error code (`ac-error-zero`) | When the oracle's last event is an #AC with error code 1 (EXT: raised in another event's delivery), the RTL's error code and the bytes it pushed for it must be 0; the oracle then takes them | PRM Table 9-8 (#AC's error code is always zero); Deano, 21 November 2026 ("Push 0 now") |
| The #AC delivery loop (`ac-delivery-loop`) | At CPL 3 with AM and AC set, a delivery that stays at CPL 3 raises #AC on a misaligned push, on both sides. When gate 17 is also to CPL 3 that never ends: the RTL times out in #AC's delivery and Bochs recurses until the host's stack overflows. The run stops there, before the oracle steps, only when the RTL timed out delivering #AC from such a step and gate 17 (read from the IDT) is an interrupt or trap gate to a conforming or DPL-3 code segment | Deano, 21 November 2026, as hardware; CVE-2015-5307 (a ring-3 #AC handler on an unaligned stack loops in microcode) |

The forms each run retired are in the report's `i486_forms`, which must
include every form in the runner's `REQUIRED_FORMS`.

## Corpora

### SingleStepTests/80386

`scripts/test_fes_i386_vectors.py` runs
[SingleStepTests/80386](https://github.com/SingleStepTests/80386) at revision
`459d49fbe6280e9ed46fee887b58dacd9cb880ab`: 1,758,700 real-mode instruction
states captured from an 80386EX (MIT; data public domain). It reads only the
README, LICENSE, `revocation_list.txt` and the MOO files, verifies every file
against its pinned Git blob, and skips revoked tests.

Each test loads the initial registers and RAM, steps the oracle until it
executes the test's terminating HLT, and compares architectural state only: the
20 MOO registers (EFLAGS bits 0-17), every final RAM byte, writes to bytes the
corpus did not list, and the exception or interrupt taken. Bus cycles are not
compared. Undefined flags are compared; the corpus decides them.

```sh
python3 scripts/test_fes_i386_vectors.py --download
python3 scripts/test_fes_i386_vectors.py --opcode D3.4 --opcode 6661
```

`FES_I386_TRACE=1` makes the testbench print every step. A run writes
`build/sim/fes-i386-vectors/report.json` with the failures grouped by file and
failing key.

### test386.asm

`scripts/test_fes_i386_test386.py` assembles
[test386.asm](https://github.com/barotto/test386.asm) at revision
`cfd052d1e64d5375dea5a681c1eadeed64ceda2c` (GPL-3.0-or-later, test input only)
with NASM 2.16.03 (BSD-2-Clause; the release tarball is hash-checked and built
in `build/`). The ROM is the 128 KiB version with every configuration EQU set:
`TEST_UNDEF=1`, `CPU_FAMILY=3`, POST codes on port 190h, text on port E9h, no
LPT or COM output.

[`test386_tb.cpp`](test386_tb.cpp) maps the ROM at E0000h and FFFE0000h with RAM
below it, boots from reset, records each POST code, keeps the POST EEh text and
writes the final 640 KiB of RAM to `build/sim/fes-i386-test386/test386-dump.bin`.
The runner compares the text with `test386-EE-reference.txt`.

test386 halts at its first failed check, which would hide every later test, so
the testbench steps over exactly the checks the divergence list names, by the
linear address of the failing branch or faulting instruction. Checks are mapped
through the NASM listing; a check in code test386 copies to RAM is named by its
address and instruction bytes instead.

```sh
python3 scripts/test_fes_i386_test386.py --download
```

`--cpu rtl` runs the ROM on `fes_i386_cpu` alone (`lockstep_tb.cpp`'s
test386 mode, up to the runner's 200,000,000-retirement limit) and reports
its POST codes, failed checks and end; it does not compare POST EEh's text.
Since Phase 5's slice 4 the RTL reaches POST FFh with no failed check. Its
POST EEh text differs from the reference in four lines, `IDIV AX` and `IDIV
EAX` overflows that the 386EX's check lets through (the
`idiv-unchecked-overflow` predicate holds for each), which the RTL completes
with a quotient of 8000h or 80000000h where Bochs and the reference raise #DE.

### Cross-check

The test386 runner also checks test386's i386 undefined-behaviour cases
against SingleStepTests states with the same inputs: the TEST_UNDEF flag cases
(AAA, AAS, AAD, AAM, DAA, DAS, SHL, SHR, BT*, RCL, RCR), PUSH Sreg with a 32-bit
operand, POPAD with a 16-bit stack and LEA with SIB index 100b. It needs the
SingleStepTests corpus; `--no-cross-check` skips it.

## Divergence list

[`divergences.toml`](divergences.toml) has one entry per behaviour where the
oracle and a corpus disagree, or the corpora disagree with each other. Each
entry names its deciding case, says what each side does, and which side the
FES CPU follows. The runners fail on any failure no entry covers and on any
entry that no longer matches a failure.

| Section | Entries | Covers |
| --- | --- | --- |
| `[[vectors]]` | 21 | all 325,091 failing SingleStepTests states |
| `[[test386]]` | 9 | every failed test386 check (655 stepped over in one run) |
| `[[corpora]]` | 0 | the corpora agree on all 8,695 overlapping states |
| `[[lockstep]]` | 15 | whole-CPU rules where FES follows the 386 and Bochs does not: DR6, a #DB fault's RF image, two rejected encodings, ARPL paging and the 386's undocumented instructions; and the transcendental rule's recorded differences from the 387 (`x87-*`, #1958), one of them open |

Most entries are i386 undefined flags (BT* OF, MUL/IMUL/DIV flags, BSF/BSR,
BCD adjusts, shift AF/OF/CF), where Bochs follows later Intel CPUs. The rest are
real-mode details Bochs does not model: SIB index 100b with a scale, POPAD's
ESP high word, the order of a real-mode interrupt's vector read and pushes,
partial PUSHAD/POPA transfers that hit the stack limit, LOCK #UD before the
15-byte limit, IDIV overflows that the 386EX's check lets through (the
`idiv-unchecked-overflow` predicate, which both runners work out from the
operands, memory included), ARPL without a write, and a REP overwriting
itself. One entry
follows the oracle: the 386EX answers port 22h from an on-chip register, which
is not CPU behaviour.

## Known limits

Behaviour the design specifies that no corpus covers yet, where the oracle
differs. Directed tests in later phases decide these, not the oracle:

- Bochs models a 387: MOV CR0 forces ET to 1 and ESC instructions return 387
  results. Its FERR# is routed only with `set_at_coprocessor` (the AT's
  IRQ 13, [Adapter](#adapter)). With the identity clear the FES CPU models
  an empty socket, which is what every package ships until the x87 phase's
  last slice. With `FES_I386_X87=387` (the i386dx+387 identity) the lockstep
  fits the 387 as on an AT, drops the no-387 rule, and compares `X87State`
  at every retirement against the RTL's own 387
  ([fes_i386_x87](../../rtl/i386/README.md#the-387)). The RTL builds the
  x87 phase's slice 2: the state, the loads and stores, the register forms,
  the constants, FXAM, FTST, the control and status words and the
  environment and save layouts. A form a later slice builds -- any
  arithmetic -- ends the run as not built (`unbuilt` 387), so a run's end
  marks how far the slices have come rather than the absence of a unit. For
  an ESC instruction with EM and TS clear and no LOCK the lockstep applies
  the no-387 rule (`EscStep`, counted as `no387_rule`):
  - before the step the adapter makes Bochs's 387 read as an empty socket
    (`empty_socket`): control and tag words, opcode and registers all ones,
    and the status word all ones for FNSTSW, FNSTENV and FNSAVE, else clear
    so no exception is pending. Bochs then stores what the FES CPU stores,
    and FNSTSW AX gives FFFFh;
  - FNINIT, FNSAVE, FLDENV and FRSTOR keep the x87 pointers, which Bochs
    clears or loads and the FES CPU leaves;
  - a memory form that accesses nothing on the FES CPU (FST, FSTP, FIST,
    FISTP, FBSTP and the reserved ones) and a register form Bochs's 386
    rejects as #UD are not stepped (`no387_skips`): the oracle moves past
    it and takes the x87 pointers it writes, its CS and EIP and a memory
    form's segment selector and offset, which the bench works out
    (`esc_operand`). Such a step is refused where an event could be due
    (random programs, TF), so it runs only in the directed cases;
  - with EM or TS set, a form Bochs's 386 rejects as #UD raises #NM on the
    FES CPU, as every ESC form does: the oracle steps FNOP, or FLD m32real
    with the same ModRM, in its place, which raises it.
  Bochs's own x87 pointer updates (`FPU_update_last_instruction`) follow
  the FES CPU's for every other form, so FNSTENV's and FNSAVE's pointer
  fields are compared with Bochs's. The directed no-387 cases check what
  the empty socket gives apart from the oracle as well. Bochs reads and
  writes an 8-byte part of a 10-byte operand or of FNSAVE's and FRSTOR's
  register image as a qword, the FES CPU as two dwords, each wrapped at
  64 KiB under a 16-bit address size: where such a qword straddles the
  wrap the two differ, so no case puts one there.
- LOADALL is not modelled.
- Bochs below CPU level 6 keeps the 0F 38 and 0F 3A three-byte escapes in its
  decoder table without an opcode table and dereferences null decoding them.
  `decode()` reports both as #UD without calling the decoder; `step()` on
  either still crashes Bochs. No corpus case reaches them.
- SingleStepTests has no protected-mode, V86 or paging set yet, so those paths
  are checked only by test386 and the lockstep's protected-mode programs.
- A real-mode CS load: the FES CPU sets CS's limit to FFFFh and its access
  rights to 93h (the 386 rule the design names), where Bochs 3.1 keeps CS's
  cache. The lockstep gives the oracle the RTL's CS limit and access rights
  after each such load that left them differing (`cs_rule`), and the
  directed unreal-mode cases check the rule on the RTL.
- Bochs does no limit check on a flat segment (base 0, limit FFFFFFFFh), so
  an access there that wraps past 4 GiB does not fault in Bochs; the FES CPU
  checks it. The generated programs keep their addresses clear of it.
- fetch-past-4g: an instruction that straddles 2^32 under a CS limit of
  FFFFFFFFh raises #GP(0) at its fetch on the FES CPU, as any instruction
  running past CS's limit does; Bochs wraps EIP to 0 and runs it. The 386
  manual's limit rule (80386 Programmer's Reference Manual §6.3.1.2: a byte
  past the limit, a word at or past it) has no exception for a 4 GiB limit;
  the Intel SDM calls an access at that limit implementation-specific (vol. 3
  §5.3) and gives the Pentium Pro faulting on such an instruction and the
  Pentium 4 not (§22.33.1), naming neither the 386 nor the 486. The FES CPU
  keeps the fault (decided 10 Nov 2026, #1514). The directed case
  `cs32-4g-fetch-wrap` checks it on the RTL alone; `cs32-4g-last-byte` runs
  the last byte, FFFFFFFFh, against the oracle.
- ud-0f0d, ud-invlpg (`[[lockstep]]`, #1701): Bochs at CPU level 3 runs
  0F 0D as NOP Ev and 0F 01 /7 with a memory operand as INVLPG; the 386's
  decoder sends both to its #UD entry (reenigne/x86_microcode
  `80386/decoder23.txt`, `microcode_notes.txt` 82B), as the FES CPU does.
  The unbuilt sweep raises their #UD on the RTL alone and checks that the
  oracle's decode still runs them; the random programs leave them out.
- Bochs 3.1 below CPU level 6 keeps 0F 38 and 0F 3A in its decoder with no
  opcode table, and its step dereferences null on them (the adapter's
  decode reports them as #UD). Both are #UD on the 386; the unbuilt sweep
  checks them on the RTL alone, and the random programs leave them out.
- The 386's undocumented instructions (`[[lockstep]]` icebp-gd, umov,
  mov-tr; #1730), which the FES CPU builds:
  - ICEBP (F1h): Bochs runs INT1 as the 386 does, an exception's delivery
    of vector 1 with no IOPL or gate-DPL check and EXT set, but leaves
    DR7.GD, which the 386 clears (`microcode_notes.txt` 94C). After the
    oracle's step of an ICEBP that began its delivery, the lockstep clears
    GD on the oracle (`icebp-gd` counts them).
  - UMOV (0F 10-0F 13): Bochs at CPU level 3 raises #UD; the 386's decoder
    runs MOV's entries. The oracle steps the MOV (88h-8Bh) with a REP prefix
    in the 0Fh's place, the same length (`umov`).
  - MOV to and from TR4-TR7 (0F 24, 0F 26, either ModRM form): Bochs raises
    #UD. At CPL 0 the oracle steps a MOV of the r/m register to itself
    (F3 89 /r) and the testbench's copy of TR4-TR7 gives a read's result or
    takes a write's value; above CPL 0 it steps MOV r32, CR0 (0F 20 /r),
    whose #GP(0) matches the 386's (`mov-tr`). TR6's TLB test is not built
    on either side (the design's recorded deviation).
  LOADALL (0F 07) is the one encoding the 386 defines that the FES CPU does
  not build: it stops as not built, so no lockstep compares it.
- The eight transcendentals (`[[lockstep]]` `x87-*`, #1958; the lockstep's
  `x87trans` suite, DE25 backend). Bochs's results for F2XM1, FYL2X, FPTAN,
  FPATAN, FYL2XP1, FSINCOS, FSIN and FCOS are not a 387's, so the lockstep
  compares a finite non-zero result within `--transcendental-ulp-oracle`
  representable values (no default; unset, the compare fails) and everything
  else exactly, then sets the oracle's result and C1 to the RTL's
  (`Oracle::set_x87_register`, `set_x87_status_bits`) so the difference goes
  no further. Six differences in flags and special results are recorded and
  accepted as exactly what each entry states: C2 after a trigonometric form
  of an infinity, FYL2XP1 at and below -1, and three where Bochs's underflow
  and denormal flags come from its own working rather than the operands and
  the result.
- Bochs's 386 reads CR0's bits 30-5 as ones and forces ET with its 387; the
  corpus's 386EX reads bit 16 as 0. The lockstep compares PE, MP, EM, TS and
  PG, and the random programs start from Bochs's reset CR0 and write ET set.
- A protected-mode far CALL whose push faults: Bochs's #SS
  (`write_new_stack_*`) has SS's selector as its error code when the RPL it
  keeps for SS differs from CPL. A real-mode load leaves that RPL 0 and
  `set_state` the selector's own, so it is hidden state. The FES CPU raises
  #SS(0), as a CALL to the same privilege does on a 386 (SS's RPL is CPL
  once SS is loaded in protected mode); the lockstep gives the oracle the
  RTL's error code there (`ss_error_rule`).
- Bochs reads ARPL's memory operand as a read-modify-write, which the
  adapter logs as a write of the bytes unchanged even when ARPL writes
  nothing; with ZF clear after ARPL the lockstep leaves that out (the
  divergence `arpl-no-write-no-fault` decides the write and the write
  check, and the generated programs give ARPL a writable flat FS).
  Under paging Bochs also translates that initial read as a write. The
  `arpl-page-read` directed cases run the RTL alone and check the read's
  #PF error, PTE A/D bits, unchanged word and ZF when no adjustment is
  needed, and the separate write's protection check and dirty bit when it is.
- test386.asm enters protected mode with paging on (POST 08h sets PE and PG
  together), and paging is Phase 5: the RTL passes its real-mode part,
  POST 00h-06h, and stops there as not built.
- Task switches (Phase 5's fourth slice) follow the 386's microcode
  (reenigne/x86_microcode, `80386/microcode_notes.txt`) where it shows,
  where Bochs's `task_switch` differs:
  - task-load-order: the 386 loads the new task's CS before its data
    segments (7B3-7CE), Bochs last; with CS and a data segment both bad
    the 386 faults on CS. The directed case `ts-cs-before-ds` checks it on
    the RTL alone, and the task-switch programs make at most one bad field.
  - task-ss-order: the 386 tests SS's privilege before its presence
    (`TST_DES_SS`), Bochs presence first: `ts-ss-dpl-before-p`, the RTL
    alone.
  - iret-task-save: an IRET with NT set saves the old task before it reads
    the back link (65F-667); the oracle takes those bytes
    (`iret_save_rule`).
  - task-eip-limit: Bochs checks the new EIP against CS's limit within the
    switch; the 386 does not, and its next fetch faults, which
    `fetch_rule` takes into the step, but for a switch an exception made,
    where Bochs's #GP is within that delivery (EXT set) and the 386's is
    not: `ts-ud-gate-eip-past`, the RTL alone.
  Where the 386 can't be established the RTL takes Bochs's: the new and
  old TSS limit checks up front (the 386 has none, its accesses to the TSS
  meeting the limit as they go), the read probes of the new TSS before
  anything is written (the 386 has none, its task's registers loading as
  it reads them), CPL 3 through the new LDT's and SS's loads (the 386 sets
  the CPL to CS's RPL there, but how a fault's delivery then runs with SS
  not valid is not shown). A #PF part way through the old task's save
  leaves its bytes written on the RTL and on the 386, where Bochs probes
  the old TSS's pages first: the generated programs keep their TSS pages
  present. The T bit's #DB (slice 5) has directed cases; no generated TSS
  sets it.
- Breakpoints and single step (Phase 5's fifth slice) follow the 386 where
  its manual or microcode shows, where Bochs differs (`[[lockstep]]` in the
  divergence list): DR6's bits are never cleared by a #DB (`dr6_rule`),
  and a #DB fault's image has RF as it is (`db_rf_rule`). Where the 386
  can't be established the RTL takes Bochs's: B bits of a disabled
  breakpoint's match reported only with a #DB at that edge and none while
  no breakpoint is enabled; data breakpoints on a descriptor's, gate's and
  TSS's accesses too (Bochs's `system_read` checks a page that holds one);
  LEN 10 as eight bytes and a LEN other than
  00 on an instruction breakpoint as a range; RF cleared by POPF and a
  16-bit IRET; a single step pending at a task switch dropped; an
  instruction breakpoint ignored after a MOV SS or POP SS that shadows
  it; data breakpoints always exact, which the 386 is with GE or LE set
  (without them it may report late). GD's #DB with TF set reports BD
  alone on the RTL, as the 386's GD_HIT ORs only BD into DR6, where Bochs
  adds BS: no program sets GD under TF. Programs keep HLT out of a TF
  stretch (Bochs waits in HLT for an interrupt before the trap; the RTL
  traps after it) and a T bit out of the task-switch programs (a T bit on
  the task-gated #DB handler's own TSS loops on the 386 too). A task switch
  whose new EIP is past CS's limit with the T bit set is not compared:
  the 386 takes the #DB before the fetch, Bochs its #GP within the switch.
- Bochs keeps CPL as CS's RPL. The adapter's state carries the CPL
  (`State::cpl`), since protected-mode entry keeps CPL 0 whatever the
  real-mode CS selector's low bits are, which `set_state` would otherwise
  take for it.

## Verilator

Every i386 simulation runner (`test_fes_i386_frontend.py`,
`test_fes_i386_lockstep.py`, `test_fes_i386_latency.py`,
`test_fes_i386_governor.py` and `test_fes_i386_test386.py --cpu rtl`) builds
its testbenches with the Verilator that
[`toolchain.lock`](../../rtl/i386/toolchain.lock) pins, taken from that
Verilator's install in the shared toolchain cache and authenticated there
(`scripts/i386_verilator.py`). None of them reads `verilator` from `PATH`.
Every lock pinning the same Verilator commit shares that install.
Provision it once per host with
`make toolchain-fes-i386 CACHE_ROOT=/abs/out/cache/misteross-toolchains`. Then
pass the runners `--cache-root`, or set `FES_TOOLCHAIN_CACHE_ROOT`, and the
unit tests below read the same variable. Each report records the Verilator
commit, digest and version under `verilator`.

The RTL builds run with `-Wall -Wno-UNUSEDSIGNAL` and fail on any other
warning. Builds of a Yosys netlist (`--netlist`) also waive the lint classes
that Yosys's flat output raises by construction: `CASEOVERLAP`, `UNDRIVEN`,
`UNOPTFLAT`, `WIDTHEXPAND` and `WIDTHTRUNC`. They also pass `--no-assert-case`.
Yosys marks every `$pmux` `parallel_case`. Verilator 5.054 checks that by
default, and the 5.032 runs before it never did. The first site observed in
the original run had selects that were equalities on the same field
([S3 record](../../../../../../docs/validation/2026-11-10-1581-verilator-lock/README.md#warnings)).

`scripts/audit_fes_i386_case.py` builds a **diagnostic-only** CPU netlist with
the locked Yosys and Verilator and case assertions enabled. It adds probes for
the exact one-hot selectors, counts each assertion non-fatally, and compares
the selector after the same testbench evaluation returns. The ordinary
`--yosys` lockstep flags and CPU RTL do not change. The report lists all fired
sites, their assertion-event counts and their transient/settled evaluation
counts, as well as unobserved sites and the modes exercised. A selector still
multi-hot at the sampled boundary fails the audit. This is sampled simulation,
not proof about unseen inputs; the added probes can affect simulator scheduling.
Before simulation, a separate two-state SAT check cuts every generated pmux
output to an unconstrained value, leaves register and memory outputs free, and
proves the selectors one-hot-or-zero over that combinational overapproximation.
It also requires the unmodified model to be satisfiable, an injected multi-hot
selector to refute the proof, and free-register and free-memory controls to
produce counterexamples. This proof covers the generated netlist and toolchain
in the report, not a later source, four-state behavior or hardware.

```sh
timeout 1800s python3 scripts/audit_fes_i386_case.py \
  --cache-root /abs/out/cache/misteross-toolchains --output /abs/new-audit --jobs 4
```

The audit runs the reset, directed, unreal, protected, paging, no-387 and
memory modes and 100 programs for each listed random variant. Add `--unbuilt`
for the exhaustive unbuilt-encoding sweep and `--corpus /abs/pinned-corpus`
for every in-scope MOO file in a receipt-backed pinned corpus. Without these
options those inputs are not exercised; `--limit-per-file` further bounds
the corpus and is recorded in the report.
`--negative-control SITE` forces that pmux selector multi-hot and runs the
reset-store diagnostic; it succeeds only if the sampled selector remains
multi-hot. Both the output directory and Bochs build must be task-private;
`--download` fetches the pinned Bochs if absent.

## Front-end and address checks

`scripts/test_fes_i386_frontend.py` builds three Verilator testbenches and
writes `build/sim/fes-i386-frontend/report.json`:

| Testbench | Scope | Coverage |
| --- | --- | --- |
| [`lendec_tb.cpp`](lendec_tb.cpp) | The per-byte length decode, L1's 16 decoders feeding L2's sums through [`lendec_tb_top.sv`](lendec_tb_top.sv) | Exhaustive: no prefix or each of the eleven, every one- and two-byte opcode, every ModRM and every SIB byte, in 16- and 32-bit default size, against `decode()`. Each byte's length for all four prefix-accumulator variants, against the oracle's decode behind the variant's extra 66h and 67h; each variant's end and next-half bit. Up to four cases share an evaluation and rotate through all 16 decoders. Plus directed checks of prefix runs and of MOV TR6/TR7 |
| [`frontend_tb.cpp`](frontend_tb.cpp) | F1 to Q through [`frontend_tb_top.sv`](frontend_tb_top.sv) | Sampled: random bytes (with and without D stalls), prefix-heavy bytes, long prefix runs, and generated defined instructions with 0-4 prefixes whose issue cycles are checked exactly, as is each redirect's first issue. Then random bytes, instructions and long instructions again with each fetch block delayed 0-12 cycles and garbage on the port until it arrives, untimed. A directed 32-bit case delays a fetch response after Q releases the first half; a 10-byte MOV crosses back into it. The check requires Q to wait for the response and then match Bochs. |
| [`dag_tb.cpp`](dag_tb.cpp) | D's address operands and AG through [`dag_tb_top.sv`](dag_tb_top.sv), cycle by cycle | Every memory ModRM, every SIB and both address sizes as a uop stream whose producers move through AG, M1, M2, EX and WB, most writing a register one of the next uops reads: each cycle D must stall exactly when the late-operand rule says, and AG must otherwise give the architectural linear address and offset; a stalled uop is checked again until it leaves. Then each kind of result into the next uop's base, unscaled index and scaled index, timed against the design's latencies. Needs no oracle |

A case is compared where the oracle defines the encoding; for LOCK, the
encoding without LOCK, since LOCK's validity is D's check. An instruction the
oracle cannot fit in 15 bytes must come out `too_long`.

Fetch latency is what reaches Q's next-half availability term: without it L2
always holds the next block when Q leaves a half. Each `*-fetch-latency`
stream counts the cycles in which Q left a half that L2 held no block for
(`l2_empty_release`, read from the RTL's internals, so a run on Yosys's
netlist reports zero). The memory model is not an L1I: the L1I slice's real
misses still need the check repeated with them.

The bench's `mem_valid` qualifies the response for the block at the registered
memory address. The directed case withholds block 2 after block 1 has filled
the other half, so the L2 pipeline empties while Q releases the first half.
Q jumps from a far CALL at byte 15 to a 10-byte MOV at byte 23. The MOV's
first bytes are in half 1 and its immediate crosses into the released half 0;
the test verifies that it does not issue until block 2 arrives.

```sh
python3 scripts/test_fes_i386_frontend.py --download
python3 scripts/test_fes_i386_frontend.py --bench frontend --instructions 50000 --seed 7
python3 scripts/test_fes_i386_frontend.py --netlist
```

`--netlist` runs every check on the netlist the seal's Yosys program
(`scripts/yosys_netlist.py`) writes from the RTL, with the pc386 lock's Yosys
from the `--cache-root` slot, instead of the RTL itself. The seal and the spikes
are built from Yosys's reading of the SystemVerilog, and Yosys has misread
constructs without an error. The pc386, i386 and repository locks pin the
same Yosys `a4f4f071` (#1581 D2).

## Whole-CPU lockstep

`make -C sources/misteross sim-fes-i386` runs this lockstep and the 486's with
the Verilator `scripts/ci_verilator.sh` builds, without the corpus; CI runs its
smaller `sim-fes-i386-smoke` on pull requests and the full one in the nightly.
Seal evidence comes from the runners below, not from it.

[`lockstep_tb.cpp`](lockstep_tb.cpp) runs `fes_i386_cpu` beside the oracle.
The oracle steps one instruction and the RTL runs until it retires one; the
two architectural states are then compared: EIP, the eight GPRs, EFLAGS bits
0-17, the six segment registers with their hidden caches, CR0's PE, MP, EM,
TS and PG, CR2, CR3, GDTR, IDTR, LDTR and TR (selector, base, limit and
access rights; LDTR's valid bit), and in protected mode the CPL. Memory writes
are compared as each side reports them: each instruction must write the same
bytes, with the same values, on both sides. So are I/O accesses, each
instruction's in order, with their ports, lengths and data. Each side has its
own I/O space (`IoSpace`): in corpus mode every port reads all ones and
ignores writes, as the corpus's test bus did; in random programs each port
holds a byte, which an OUT writes and an IN reads and then increments, a word
or dword access covering the next ports, wrapping at 64K. An instruction that faults in
the oracle must fault in the RTL with the same vector, nothing of it
retired. Both deliver it, and the delivery is compared as a retirement, its
frame included. A fault in a delivery, which the oracle shows as a second
event, is delivered in its place on both sides (as a double fault when both
are contributory): the oracle's last event is what the RTL must deliver.
Where a delivery or a protected-mode far CALL faults part way, Bochs has
pushed some of its slots first, where the RTL checks each slot before it
pushes: the last delivery's frame must match, and besides it the RTL may
write only bytes the oracle wrote, which the oracle then takes from the
RTL. A fault in a double fault's delivery must shut both down, with nothing
of the instruction retired and nothing of the delivery written. What the
instruction wrote before its fault may stand: ENTER's pushes, or a REP
string's elements with their steps of ESI, EDI and ECX. Each byte the RTL
wrote must be one the oracle wrote before its delivery began (each oracle
event counts the writes before it), with the oracle's value unless the
oracle's partial frame wrote it again. The RTL may write less: its far CALL
and INT check their slots before they push, as the 386EX does. Once a task
switch has committed on the way (the instruction's own, or a delivery's
through a task gate: TR changed), the shutdown is the new task's: each byte
the RTL wrote the oracle wrote too, with its value, and the state is the
oracle's but RF, TF, IF and NT, which the oracle's failed deliveries
change before their faults and the RTL's only at their jumps.
A fault at the first fetch of a transfer's target (an interrupt's or
exception's handler, a task switch's new task) is within the transfer's
step in Bochs, and the RTL's next event, as on a 386, which takes it at
its next fetch (#1663): when the RTL's transfer ends without the oracle's
last exception, a #PF or #GP, its next event, that exception's delivery,
is taken into the step (`fetch_rule`). An IRET with NT set whose back link
faults has saved the old task in its TSS first on the RTL, as on the 386;
Bochs checks the link first and writes nothing, and the oracle takes the
RTL's bytes there (`iret_save_rule`). HLT ends a
run on both sides. Every byte either side writes is
cleared after the run.

The RTL starts each run from the state its `init_*` ports load at reset,
which also empties both L1s. It reaches memory through its own caches and
bus interface: HPS DDR port 0 is the port-0 model of
[`pc386_ddr_model.h`](../../../fes-pc386/sim/pc386_ddr_model.h) (`Port0`),
serving the guest RAM behind the caches (`Rtl::ddr`) with the latency Kit A
measured with Linux idle (`FES_I386_LATENCY=1`, the default) or a fixed 18
clocks with no refusals or gaps. Each run starts cold, so fetches and loads
miss. What the lockstep compares is memory as the retired stores leave it
(`Rtl::ram`, from the CPU's store trace); after a run, once the CPU is held
in reset until its write buffer has drained, DDR must hold the same bytes
(`ddr.<address>`). The random runs report the cycles spent waiting for
memory (a load in M2, a full write buffer, or F2 for the L1I). The I/O port
takes a random 0-12 cycle delay: a request completes 0-12 cycles after it
rises, the access made then on the RTL's I/O space, with `io_ack` and IN's
data on that edge and garbage in `io_rdata` otherwise. The request must hold
its port, size and data until then. The runs report how many I/O accesses
they compared.

**MMIO window.** A0000h-BFFFFh is uncached MMIO in the CPU's attribute map
for every corpus state whose code starts and ends 16 bytes clear of it, and
every random program whose code does; the oracle's bus then routes the
window through `read` and `write`. The device keeps bytes like RAM, answers
a read after 0-12 cycles and refuses a request one cycle in four. Each side
logs every byte it reads or writes there:
- each instruction's reads must be the oracle's, as a set (an instruction's
  loads come in its microcode's order), so a load on a wrong path or a load
  made twice fails (`mmio-reads`). Bochs's INS reads its destination before
  the port, which a 386 does not, so those reads are left out; an
  instruction that faults may read less than Bochs; and where a divergence
  leaves memory to the corpus, the oracle may read elsewhere;
- every store must reach the device once, in the order it retired
  (`mmio-wrong-write`), and before any read of a later instruction
  (`mmio-early-read`); the stores themselves are compared with the
  oracle's as any store is.

A run whose code reaches the window stops (`window_code_stops`): neither side
fetches from MMIO, and Bochs cannot. The runs report the runs with the
window, the MMIO bytes compared and the instructions the RTL restarted for an
uncached load (`replays`).

**Mixed memory.** The random programs and the memory cases (not the corpus,
whose final memory is a plain RAM's) add to the window read-only RAM at
C0000h-C3FFFh and a hole at C4000h-C7FFFh, where the oracle's bus drops
writes and the hole reads FFh, and in B8000h-BBFFFh a device that reads back
each byte XOR a hash of its address. So a load given a store's bytes in
place of what the memory or the device holds there fails. Code stays clear
of C8000h too. A program whose stack or far pointers land in mixed memory
reads back a return address or flags image that is no longer its own: a run
stops once its code leaves the program and the injected interrupts'
handler, once the instruction after one that read mixed memory is not within
16 bytes on from it, or once TF is set outside the debug programs
(`stray_stops`, about 5% of runs). A shift or rotate
of a device operand by zero writes back the byte the device read, where
Bochs logs the write and makes none; the oracle takes the RTL's byte.

Random programs also take interrupts, injected by the testbench:
- **Each side has a PIC** (`Pic`): INTR, held until INTA returns the vector
  and drops it, and NMI. The RTL's INTA completes after the same random
  delay, and each step must make as many INTAs on each side, with INTR up.
- **Alignment.** The RTL samples INTR and NMI as an instruction retires,
  or a REP string's element; the oracle before the next instruction starts,
  or after a REP string's iteration. Each step runs the RTL first. So an
  interrupt for the boundary after a step reaches the RTL before its window
  for that step, and the oracle after its first iteration if the step is a
  REP string, else before the next step: both take it at the same boundary,
  or both wait (IF clear, the shadow, NMI blocked) and look again at every
  boundary after. A line raised on the RTL as a REP string's element m
  retires (the testbench counts them by ECX, which each steps at WB) is
  taken as element m + 1 retires, and the oracle raises it after iteration
  m + 1 (`set_iteration_hook()`), or before its next step if the step does
  not get there. The RTL's NMI is a one-cycle pulse, never raised on two
  steps in a row.
- **What is raised.** INTR now and then on vectors 8-15, more often after
  STI, CLI, MOV SS, POP SS, POPF and IRET, whose boundaries are special, and
  NMI rarely, but often after the handler's NOP, where it meets the one
  being handled. A REP string of more than one element raises INTR after
  one of its first 16 elements one time in two, and NMI one in eight; the
  runs report how many interrupts were taken between elements
  (`rep_interrupts`). The vectors' entries and NMI's point at a handler, NOP and
  IRET, at FFFF:FFE0, above any program's code. A program may write over them. The run then
  stops when an interrupt would go through the rewritten entry, before the
  sides part (`vector_moved_stops`), since what runs next is data. A
  run stops there too, counted under `interrupt-vector-before-push`, when
  a real-mode delivery faults with its frame over the entry of the vector
  the oracle then delivers (a #DF's): Bochs pushes before it reads a
  vector, so it reads the frame, where the RTL, as the 386EX, reads first.
- **HLT wakes.** The generator puts STI, HLT in programs now and then, and a
  HLT before the program's last, with IF set, wakes on INTR.
- **Per program,** the oracle is reset before its state is set, since
  `set_state()` keeps a pending or blocked NMI, and each program's
  interrupts come from their own seed, so `FES_I386_FIRST` reruns them.

Where the oracle and SingleStepTests disagree, [`divergences.toml`](divergences.toml)
says which side the FES CPU follows. For an entry that follows the corpus,
each retirement it applies to leaves the fields it names out of the
comparison with the oracle, and the oracle takes the RTL's values so both run
on from the same state, memory included; the testbench works out each
entry's opcode stem and `when` predicates from the instruction, as the
vectors runner does. An entry that leaves every field to the corpus also
decides whether the instruction faults and with which vector, and whether
the RTL halts after it: the RTL's outcome stands. The corpus itself then
checks those values. An entry's
`stack.flags` fields let a delivery's pushed FLAGS image differ in those
flags, and the oracle takes the RTL's: a divide error pushes the flags the
386EX's divide changed, where Bochs pushes them unchanged. Its `eflags`
fields may also differ when the delivery then faults (a double fault).

`scripts/test_fes_i386_lockstep.py` drives it several ways:

| Source | What runs | Checked |
| --- | --- | --- |
| SingleStepTests/80386 | Every state of the instruction forms the CPU executes (the runner's `SCOPE` table), from its initial state to its HLT, under the `queue16` profile, as the corpus is a 386EX's with its prefetch queue | Every retirement against the oracle, then the RTL's final state against the corpus's, undefined flags and RAM included |
| Random programs | Register, immediate and 16-bit-addressed memory forms of the same instructions with segment, REP, 66h and 67h prefixes (and now and then a LOCK), forward branches, bounded LOOPs, backward jumps, pushes and pops, CALLs to subroutines that return with RET or RET imm16 (two deep, their bodies leaving ESP, SS and the return address alone), far CALLs returning with RETF or RETF imm16, through a pointer in the instruction or one stored just before, far JMPs, PUSH BP / MOV BP, SP / LEAVE frames, the far pointer loads, XCHG, MOV with a direct offset, XLAT, SALC, PUSH and POP r/m, POP m with 32-bit addressing after ESP is set below 10000h (now and then to 0, so the pop wraps SP), CALL r/m near through a register or a stored pointer (until a far transfer moves CS), PUSHA and POPA, PUSHF/POPF pairs, interrupt blocks (SS above the vector table, the vector's entry stored as the handler's CS:IP, INT n, INT3 or INTO, and a handler that IRETs), MUL and IMUL in all three forms, AAM (now and then AAM 0) and AAD, BOUND with bounds stored at a direct offset, CLTS and WAIT with CR0 MP and TS varied, and DIV and IDIV after a setup that keeps the quotient in range (AH or (E)DX cleared, or CBW, CWD or CDQ) by a register, now and then one loaded with a nonzero immediate just before, or a direct memory operand stored just before; a few without the setup; the string instructions with REP, REPE and REPNE (SI, DI and a CX of 0-9 set first, now and then CLD or STD; a quarter REP MOVS or CMPS over two seeded words at SI, overlapping within 4 bytes, with ES = DS set by PUSH DS / POP ES just before), ENTER / LEAVE frames at any nesting level, and IN and OUT of a byte, word or dword, imm8 and DX forms, on a few ports (DX = FFFFh among them, whose word wraps), now and then just after DX, AH or eAX is written, or REP INS and OUTS (and one without REP) of up to four elements with ES = DS, BT, BTS, BTR and BTC by an immediate (mostly below 32) or a register, BSF and BSR, DAA, DAS, AAA and AAS, half of them right after an ADD, ADC, SUB or SBB into AL, STI, HLT, the interrupt shadow's cases back to back (MOV SS twice, POP SS twice, MOV SS then STI, CLI then STI twice, STI then POP SS, or CLI and STI, MOV SS or POP SS just before a REP string), and stores through CS that rewrite one or both bytes of a later MOV r16, imm16's or ALU AX, imm16's immediate, MOV r8, imm8's, or a one-byte instruction as another, the next instruction, one after up to three others, or one 14 to 33 bytes of others on (until a far transfer moves CS), from random register states and zeroed memory. INTR and NMI are injected throughout (above). A far target is a CS:IP for the target's linear address, so the program's state is chosen before its layout | Every retirement against the oracle, an interrupt's delivery included, under the `coherent` profile: no instruction may retire over a byte a store wrote after the front end fetched it, before the front end fetched out of sequence (`Rtl::stale`, from the fetch and store traces). A run stops at its last HLT, a delivered exception, 2,000 retirements, an interrupt through a vector entry it rewrote, or a store into its own code other than those rewrites, after which it may run anything. Two seeds run again without latency and must retire the same trace (a hash of every retirement's state) |
| Directed checks | 66 E8 with a 32-bit target past FFFFh, a 32-bit RET to 10000h, and JMP EBX and CALL EBX to 10000h, with the #GP entry at a HLT; ENTER whose check of its final slot, at SP FFFFh, raises #SS; INT 20h at SP 1, the 66 E8 case at SP 3, and ENTER 0, 2 at SP 5 (its frame pointer's push straddles the wrap), whose deliveries fault; divide errors, with the #DE entry at a HLT: DIV BL by zero, DIV BX overflowing, DIV of a zero word in memory, IDIV EBX overflowing, AAM 0, and IDIV BL of AX −129 by 1, which overflows only once the one the 386EX owes its one's complement is added; and count-zero REP MOVS with expand-down DS and ES. Self-modifying code from CS:0 under `coherent`: a store into the next instruction's immediate and over a NOP, 20 bytes ahead, a word across a line, before a taken JMP, by PUSH with the stack in the code, by REP STOSB over the instructions after it, over the storing instruction's own bytes, through DS and in a loop that increments the immediate it adds. Then the RTL alone, to its HLT, under each profile: a store into the next instruction, the 16th and 17th bytes after the storing one, a word over both, REP STOSW over its own encoding and the next instruction, and REP STOSB over the HLT after it and 22 bytes on | Bochs throughout, the divergence list applying; the fault (#GP(0), #SS(0) or #DE) delivered with the faulting CS:IP pushed, then the handler's HLT followed by 32 cycles with no fetch request, D issue or data read. The nested cases stop the RTL with nothing of the delivery written. Both REP MOVS cases must retire as a NOP and reach the following HLT without an exception. The self-modifying-code cases run against Bochs, then the profile cases check one register each: under `queue16` the bytes up to the 16th after the storing instruction keep what the front end fetched, and a HLT among them halts |
| Memory cases | From 0000:1000, the RTL alone: a load loop that a DMA write to its cached line must end; JMP $ cached in the L1I, which a DMA write of HLT over it must stop; a DMA read made as a store retires, with the store still in the write buffer; FLUSH made as a store retires; a store of CL, 0-3 NOPs and a load of its byte, twice in a LOOP at each of 16 alignments, to RAM, read-only RAM, a hole, the mixing device (also with the load's address from MOV BX, DI or INC BX just before the store), and under A20M through FFFF:0010h to physical 0, and without A20M; MOV BL, 1, whose immediate a DMA write rewrites at each cycle of a sweep, under both profiles, in six programs: behind six DIVs, after a loop's last JZ (WB empty), heading a loop whose JMP back lies in the next line with its target in the upper half of the line before, straight after reset, as a stream of writes, and after an uncached load of A0000h | The loop and the JMP reach HLT; the DMA read returns the store's byte; DDR holds the store when FLUSH is done; each load reads the store's byte from RAM, AAh from the ROM, FFh from the hole, the device's read of the byte, and the aliased store's byte under A20M only; each run of the MOV loads the DMA's byte when the write is done two cycles or more before it retires, the old one when after, and some write restarts it; no instruction runs the old byte once the CPU has taken the write before it (`Rtl::stale`); the stream halts; the uncached load reads its device once |
| Protected mode | Random programs as above with protected-mode blocks, 2 per hundred items, and as many seeds of programs dense with them (30 per hundred, `--pm-programs`, seeds from 1001): from real mode, LGDT of a GDT of 28 descriptors (64K and flat data, read-only, expand-down, code at the program's CS base, execute-only, conforming, not present, DPL 1-3, random, a system descriptor, eight random bytes, flat 32-bit code for the handlers, an LDT, a TSS with its ring-0 stack and an I/O permission bitmap, 16-bit handler code, a call gate, 16- and 32-bit code at the program's CS base under a small limit, and at DPL 3 16-bit code at the program's CS base, a flat 32-bit stack, 64K of data and a 16-bit stack) and mostly LIDT of an IDT of 48 gates (386 and 286 interrupt and trap gates to NOP, IRET handlers in 32- and 16-bit code, a third of them at DPL 3, and now and then one that fails a check or a task gate; gate 2Fh, at DPL 3, to a handler that far-jumps back to the block's continuation), PE set by MOV CR0 or LMSW, now and then a far jump (direct or through memory) to a code descriptor; segment loads by MOV Sreg from a register or memory, POP Sreg and LES and its kin with sane or random selectors, the LDT's after LLDT, accesses near their limits, SMSW, MOV to and from CR2 and CR3, SGDT and SIDT then LGDT and LIDT back, INT n, INT3 and INTO, far CALLs (direct and through memory, 16- and 32-bit) returning by RETF or RETF imm16, LLDT, LTR, SLDT, STR, LAR, LSL, VERR, VERW and ARPL by register and memory, STI, pushes and pops and random instructions, CPL 3 (`pm_ring3`: LTR of the TSS if the program has not, IOPL 0-3 by POPF, an IRET or IRETD to DPL-3 code with a DPL-3 stack, now and then a frame that fails a check, which nulls the data segments; at CPL 3 CLI, STI, POPF and PUSHF, IN and OUT by imm8 and DX through the I/O permission bitmap, INT n, INT3 and INTO, data segment loads, data accesses, the instructions only CPL 0 runs, a far CALL to DPL-3 code and RETF, IRET to CPL 3, LAR's kin and random instructions; then INT 2Fh back to CPL 0 on the TSS's stack; every delivery from CPL 3, injected interrupts' included, switches to that stack and IRETs back), and code near a small CS limit (`pm_limit`: a far jump to the 16- or 32-bit small-limit descriptor, whose limit the program's first such jump sets up to 1K past its target, mostly a few bytes; instructions, near jumps and Jcc, LOOP, JCXZ, JMP through a register, and CALL rel or through a register to a subroutine that returns by RET or RET imm16, each forward over a few instructions, any of which may lie past the limit; a far jump back, which 16-bit code may leave out, so the block goes on, and leaves protected mode, under the limit); then LIDT of the real-mode table, sane segments, PE clear and a real-mode far jump, and accesses past 64K through the segments kept (unreal mode). Now and then, while the program has not set the 16-bit small-limit descriptor's limit, the exit runs under it instead, with that limit set to FFE1h-FFFEh (the real-mode vector table's #GP entry, FFFF:FFE0, under it), and goes on in real mode with no far jump: 0-2 instructions under the limit CS keeps, then a near JMP or CALL (rel16, rel32, through BX or EBX) or a Jcc rel32 to a target past it (#GP(0) through the real-mode vector table, `real-gp`; a CALL's slot written first, SP as it was) | Every retirement against the oracle, CR0's PE, MP, EM, TS and PG, CR2, CR3, GDTR, IDTR, LDTR, TR and CPL with the rest. An exception or interrupt with PE set is delivered through the IDT on both sides and compared as any delivery is, its frame and error code included; the injected interrupts' handlers IRET back. A fault in a delivery is delivered in its place (EXT, a double fault), and shutdown ends the run on both sides. What this build does not build stops the RTL with its reason (`trace_unbuilt`), which the oracle's step must show the like of, and ends the run (`unbuilt_stops`): any fault, or for a far JMP through a call gate a CS change. Paging, a 16-bit stack slot past 64 KiB, and INS and OUTS at a CPL above IOPL stop the RTL wherever they arise, and are not compared with the oracle's step. The runs count the deliveries by vector (`pm_deliveries`), this slice's instructions retired with PE set (`pm_kinds`), and the retirements and #GP deliveries under a CS limit other than FFFFh and FFFFFFFFh, with PE set and clear (`cs_limit`) |
| Task switches (`--task-programs`, seeds from 3001, `FES_I386_TASKS`) | Protected-mode programs as above, with, from the generator's side stream (so a seed's programs without it stay as they were): a handler task H (a 386 TSS at the tables' +400h, GDT A8h, its task NOP; IRET; a jump back, so each switch to it returns by IRET with NT), a task gate to it at GDT 78h, a sixteenth of the IDT's gates task gates to it (DPL 3 a third of the time: INT n from CPL 3 and V86 mode, exceptions and injected interrupts switch to H and back), and blocks (`pm_task`) that JMP or CALL to H, directly or through the gate, INT through a task gate they write into the IDT, or JMP to H as a V86 task, which returns by INT through a DPL-3 task gate to the program's TSS; H runs the block's own code there (its EIP, CS, and for V86 mode its flags and segments, stored into its TSS first) and comes back by JMP or IRET | As the protected-mode programs; `pm_kinds` counts the task switches by what made them (`task-jmp`, `task-call`, `task-delivery`, `task-iret`) and into a 286 TSS and V86 mode |
| Breakpoints and single step (`--debug-programs`, seeds from 5001, `FES_I386_DEBUG`) | Real-mode random programs as above with, from the generator's side stream, a #DB handler at FFFF:FFE4 through vector 1 (PUSH EAX; DR7 &= FFFFFF00h; POP EAX; IRET) and blocks (`debug_block`) that arm DR0-DR3 by MOV DRn: an instruction breakpoint on a later instruction (now and then one byte into it, after a MOV SS that shadows it, or with a LEN other than 00); a data breakpoint, R/W 01 or 11 and any LEN, in a scratch area FS addresses, with loads, stores, read-modify-writes, XCHG, PUSH and POP of memory and REP STOS, MOVS and LODS over it either way; TF set by POPF over MOV SS, POP SS, STI, INT n, short REP strings and PUSHF and POPF; and data breakpoints under TF. The other breakpoints' fields are random and disabled (their matches show in DR6), GE and LE random, GD never; each block ends with DR7 cleared. Runs go on past each #DB | As the random programs, with DR0-DR3, DR6 and DR7 compared at every step and the `dr6_rule`; `debug_kinds` counts the #DB deliveries by what DR6 reports (B bits, BS, BT, BD, from V86 or protected mode, within a REP string) and the steps run with TF set and with a breakpoint enabled |
| Protected mode, directed (`FES_I386_MODE=pmode`, run_pmode_cases) | From 0000:1000: CLI, LGDT, LIDT, PE set, JMP to 16-bit code, flat-enough segments; then #UD; #NP(sel), #GP(sel) past the GDT, #GP(sel) and #SS(sel) for SS; #GP(0) and #SS(0) at FFFFh; #DE through a 386 and a 286 gate; INT n past the IDT's limit, through a not-present gate, a data descriptor, a null CS, a data CS, a not-present CS and an offset past CS's limit; a hardware exception's gate not present (EXT), a contributory fault in a contributory delivery (#DF), and one in the double fault's (shutdown); INT n through a 286 interrupt gate and a 386 trap gate whose handlers IRET and IRETD back, INTO, INT3, a trap gate keeping IF; an IRETD that sets RF returning to a 16-bit IRET (Bochs clears RF as the IRET is fetched, so it ends clear); far CALL ptr16:16, ptr16:32 and m16:16 to a RETF or RETF imm16, past CS's limit, to a not-present CS and with SP 2 (no wrap); RETF to data, IRET to a not-present CS; IRET, IRETD, RETF and RETF (32-bit) whose frame runs past a 16-bit stack's limit at 10000h, the stack in the MMIO window (#SS(0) before any read: Bochs reads IRET's slots from EFLAGS down and RETF's from CS down); CPL 3, entered by IRET from LTR of a 386 or 286 TSS (`to_r3`): HLT, CLI, STI, LGDT, MOV from CR0 and LTR (#GP(0)); INT n through 386 and 286 gates at DPL 3 whose handlers IRETD and IRET back (the stack switch both ways), and through gates at DPL 0 (INT n, INT3, INTO: #GP with the IDT entry); near CALL rel32, CALL EBX and CALL DWORD [BP] to a target past CS's limit (the slot written on the ring-3 stack, then #GP(0) with ESP as it was: #1510); POPF and POPFD of IF and IOPL, which do not change; the nulled DS (#GP(0)), PUSH ES and FS (selector 0); loads of DS and ES at DPL 0 (#GP(sel)), DPL 3 and RPL 0, and conforming code, and of SS with RPL 0 or DPL 0 (#GP(sel)); LAR and VERR of DPL 0 and 3; IN through the I/O permission bitmap (a TSS's own bytes under a base of 0, allowed ports, a denied one, a word whose second port is denied, a port past TR's limit, a 286 TSS: #GP(0)) and INS (not built); the TSS's SS0 null, not present, at DPL 3 or read-only (#TS or #SS, then shutdown), an ESP0 whose pushes wrap a 16-bit stack, a small limit (#SS(SS0)), a 32-bit SS0; far CALL and RETF at CPL 3; a far JMP to conforming DPL-0 code (CPL stays 3) and to DPL-0 code (#GP(sel)); IRET to CPL 3 of IF and IOPL; from CPL 0, IRET to CPL 3 with SS RPL 0 (#GP(sel)), SS not present (#SS(sel)), CS DPL 0 at RPL 3 (#GP(sel)), CS not present (#NP(sel)), IRETD to CPL 3, IRET with IOPL 3 (CLI, STI and IN run), RETF to CPL 3 (not built); IRET from CPL 3 to CS RPL 0 (#GP(sel)); LLDT and LDT loads, a not-present LDT descriptor, a TI=1 load after a null LLDT, LLDT of a data descriptor; LTR with STR, LTR of a busy TSS, LTR of a null selector; LAR, LSL, VERR and VERW of code, data, a TSS and a selector past the GDT; ARPL by memory (raising RPL and not) and register; LLDT and ARPL in real mode (#UD); CS's limit (a far jump to code under 16- and 32-bit descriptors of limit 0Fh, and 32- and 16-bit ones of limit 1FFFh by G): off the end, an instruction or a prefix across it, to the last byte; JMP, a Jcc taken and not, LOOP, CALL rel16 and rel32, CALL and JMP r/m, RET and RET imm16 to the last byte and past it, JMP rel16 in 32-bit code; a far jump to an offset past it; 16-bit code under a 4 GiB limit running on past offset FFFFh; 32-bit code under a 4 GiB limit to its last byte, FFFFFFFFh, and an instruction straddling 2^32 (#GP(0), the RTL alone: fetch-past-4g); and, after LIDT of the real-mode table and PE clear under a limit of 1Fh, off the end, INT n past the limit and under it, JMP rel8, and far JMP, CALL, RETF and IRET past it; task switches (Phase 5's fourth slice; the GDT runs on with a 386 TSS, a 286 TSS, task gates and a DPL-3 386 TSS): JMP and CALL to a 386 and a 286 TSS from a 386 and a 286 task, through a task gate, INT n and INT3 through one, a CALL chain of three tasks, #UD, #GP(0) and #NP through task gates (the error code on the new task's stack, at its TSS's size), IRET with NT back each time, NT kept from a JMP's new image, CR3 kept with paging off, a 286 TSS's null FS and GS, a new task's LDT; a busy TSS, not present, RPL above its DPL, a limit short of 67h or 2Bh, the old TSS's short of 5Fh, a task gate not present, RPL above its DPL, to a busy TSS, a TI=1, null or data selector, a TSS not present, an IDT task gate not present or to a busy TSS; IRET with NT to a busy TSS and to each back link that faults (null, TI=1, not busy, not present, past the GDT); after the commit, each fault of the new task's LDT, SS, CS, DS, ES, FS and GS (in the new task, its frame there), one in an exception's switch (#DF) and in an INT n's, EIP past the new CS's limit; a V86 task with selectors that name no descriptor, entered by JMP and by CALL, an INT n from it through a task gate and the IRET back; CPL 3 and back through a DPL-3 TSS and task gate (CWSDPMI's); and, the RTL alone (Bochs differs): CS null and DS not present (#TS(0), CS first), SS not present with RPL not CS's (#TS), an exception into a task whose EIP is past CS's limit (#GP(0) at its fetch, EXT clear); breakpoints and single step (Phase 5's fifth slice): instruction breakpoints with a disabled match beside them, L and G, LEN 01 one byte on and LEN 00 one byte in (none), ahead of #UD and #GP(0), RF from a handler's IRETD past one and then a second breakpoint, RF over an instruction that reads the MMIO window (LDS: each byte read once), DR6's bits kept past GD's #DB; data breakpoints writing a word, a read under R/W 01 (none) then a write, R/W 11 on a read, LEN 10 (eight bytes) and 11, a dword across the field, a miss, a read-modify-write, PUSH, XCHG, REP STOS, LODS (down) and MOVS hitting part way, two hits in a row; TF from POPF and from IRETD's image, after MOV SS and POP SS (the trap after the next instruction), over INT n (its handler not stepped, the shadow's trap dropped), into a fault (none), over a REP string by elements until a POPF clears it, merged with the next instruction's breakpoint, a data breakpoint's and a disabled one's match; in V86 mode and real mode; the T bit by JMP, CALL, INT n through a task gate and IRET back (BT), none in a 286 TSS; G0 kept across a switch and L0 cleared | Bochs throughout, the divergence list applying: each case's ending (HLT, after the software interrupt it names; the exception its handler halts in, with its error code from the frame; shutdown; or the stop as not built) |
| Undefined encodings (`--undefined-programs`, seeds from 7001, `FES_I386_UNDEFINED`) | Protected-mode programs as above, in which now and then (from the generator's side stream) an encoding the 386's decoder rejects stands in for an instruction (#1701): undefined 0Fh opcodes, XBTS and IBTS among them; FE /2-/7, FF /7, 0F BA /0-/3, 8F, C6h and C7h with reg not 0; LEA, LES, LDS, BOUND, LSS, LFS and LGS of a register; group 7's /5, its /7 and /0-/3 by register; MOV of CR1, CR4-CR7 and TR0-TR3; MOV of segment registers 6 and 7 and to CS; group 6's /6 and /7; with prefixes, now and then LOCK, and operand bytes. Not 0F 0D, 0F 01 /7 with memory, 0F 38 or 0F 3A (below) | As the protected-mode programs: the #UD is delivered, from real mode, either CPL or V86 mode, and compared as any delivery is; the program ends there |
| Protected mode, directed (`FES_I386_MODE=pmode`, run_pmode_cases) | From 0000:1000: CLI, LGDT, LIDT, PE set, JMP to 16-bit code, flat-enough segments; then #UD; #NP(sel), #GP(sel) past the GDT, #GP(sel) and #SS(sel) for SS; #GP(0) and #SS(0) at FFFFh; #DE through a 386 and a 286 gate; INT n past the IDT's limit, through a not-present gate, a data descriptor, a null CS, a data CS, a not-present CS and an offset past CS's limit; a hardware exception's gate not present (EXT), a contributory fault in a contributory delivery (#DF), and one in the double fault's (shutdown); INT n through a 286 interrupt gate and a 386 trap gate whose handlers IRET and IRETD back, INTO, INT3, a trap gate keeping IF; an IRETD that sets RF returning to a 16-bit IRET (Bochs clears RF as the IRET is fetched, so it ends clear); far CALL ptr16:16, ptr16:32 and m16:16 to a RETF or RETF imm16, past CS's limit, to a not-present CS and with SP 2 (no wrap); RETF to data, IRET to a not-present CS; IRET, IRETD, RETF and RETF (32-bit) whose frame runs past a 16-bit stack's limit at 10000h, the stack in the MMIO window (#SS(0) before any read: Bochs reads IRET's slots from EFLAGS down and RETF's from CS down); CPL 3, entered by IRET from LTR of a 386 or 286 TSS (`to_r3`): HLT, CLI, STI, LGDT, MOV from CR0 and LTR (#GP(0)); INT n through 386 and 286 gates at DPL 3 whose handlers IRETD and IRET back (the stack switch both ways), and through gates at DPL 0 (INT n, INT3, INTO: #GP with the IDT entry); near CALL rel32, CALL EBX and CALL DWORD [BP] to a target past CS's limit (the slot written on the ring-3 stack, then #GP(0) with ESP as it was: #1510); POPF and POPFD of IF and IOPL, which do not change; the nulled DS (#GP(0)), PUSH ES and FS (selector 0); loads of DS and ES at DPL 0 (#GP(sel)), DPL 3 and RPL 0, and conforming code, and of SS with RPL 0 or DPL 0 (#GP(sel)); LAR and VERR of DPL 0 and 3; IN through the I/O permission bitmap (a TSS's own bytes under a base of 0, allowed ports, a denied one, a word whose second port is denied, a port past TR's limit, a 286 TSS: #GP(0)) and INS (not built); the TSS's SS0 null, not present, at DPL 3 or read-only (#TS or #SS, then shutdown), an ESP0 whose pushes wrap a 16-bit stack, a small limit (#SS(SS0)), a 32-bit SS0; far CALL and RETF at CPL 3; a far JMP to conforming DPL-0 code (CPL stays 3) and to DPL-0 code (#GP(sel)); IRET to CPL 3 of IF and IOPL; from CPL 0, IRET to CPL 3 with SS RPL 0 (#GP(sel)), SS not present (#SS(sel)), CS DPL 0 at RPL 3 (#GP(sel)), CS not present (#NP(sel)), IRETD to CPL 3, IRET with IOPL 3 (CLI, STI and IN run), RETF to CPL 3 (not built); IRET from CPL 3 to CS RPL 0 (#GP(sel)); LLDT and LDT loads, a not-present LDT descriptor, a TI=1 load after a null LLDT, LLDT of a data descriptor; LTR with STR, LTR of a busy TSS, LTR of a null selector; LAR, LSL, VERR and VERW of code, data, a TSS and a selector past the GDT; ARPL by memory (raising RPL and not) and register; LLDT and ARPL in real mode (#UD); CS's limit (a far jump to code under 16- and 32-bit descriptors of limit 0Fh, and 32- and 16-bit ones of limit 1FFFh by G): off the end, an instruction or a prefix across it, to the last byte; JMP, a Jcc taken and not, LOOP, CALL rel16 and rel32, CALL and JMP r/m, RET and RET imm16 to the last byte and past it, JMP rel16 in 32-bit code; a far jump to an offset past it; 16-bit code under a 4 GiB limit running on past offset FFFFh; 32-bit code under a 4 GiB limit to its last byte, FFFFFFFFh, and an instruction straddling 2^32 (#GP(0), the RTL alone: fetch-past-4g); and, after LIDT of the real-mode table and PE clear under a limit of 1Fh, off the end, INT n past the limit and under it, JMP rel8, and far JMP, CALL, RETF and IRET past it; task switches (Phase 5's fourth slice; the GDT runs on with a 386 TSS, a 286 TSS, task gates and a DPL-3 386 TSS): JMP and CALL to a 386 and a 286 TSS from a 386 and a 286 task, through a task gate, INT n and INT3 through one, a CALL chain of three tasks, #UD, #GP(0) and #NP through task gates (the error code on the new task's stack, at its TSS's size), IRET with NT back each time, NT kept from a JMP's new image, CR3 kept with paging off, a 286 TSS's null FS and GS, a new task's LDT; a busy TSS, not present, RPL above its DPL, a limit short of 67h or 2Bh, the old TSS's short of 5Fh, a task gate not present, RPL above its DPL, to a busy TSS, a TI=1, null or data selector, a TSS not present, an IDT task gate not present or to a busy TSS; IRET with NT to a busy TSS and to each back link that faults (null, TI=1, not busy, not present, past the GDT); after the commit, each fault of the new task's LDT, SS, CS, DS, ES, FS and GS (in the new task, its frame there), one in an exception's switch (#DF) and in an INT n's, EIP past the new CS's limit; a V86 task with selectors that name no descriptor, entered by JMP and by CALL, an INT n from it through a task gate and the IRET back; CPL 3 and back through a DPL-3 TSS and task gate (CWSDPMI's); and, the RTL alone (Bochs differs): CS null and DS not present (#TS(0), CS first), SS not present with RPL not CS's (#TS), an exception into a task whose EIP is past CS's limit (#GP(0) at its fetch, EXT clear) | Bochs throughout, the divergence list applying: each case's ending (HLT, after the software interrupt it names; the exception its handler halts in, with its error code from the frame; shutdown; or the stop as not built) |
| Paging, directed (`FES_I386_MODE=paging`, run_paging_cases) | From 0000:1000: LGDT, LIDT, CR3 at a page directory (8000h; pages 0-0Fh identity-mapped user pages), PE set (with PG in one MOV CR0 for `pg-pe-pg-together`), a far jump to 32-bit flat code, PG set; at CPL 0, or at CPL 3 entered by IRETD after LTR and LLDT: walks setting A in the PDE and PTE and D on a write, D by the first write through a read's entry and by a read-modify-write; #PF for a PTE and a PDE not present, read, write and read-modify-write; CPL 0 writing a read-only supervisor page; at CPL 3 every PDE and PTE combination of U/S and R/W, read and write; CPL 3 running from a supervisor page the ITLB holds; descriptor reads at CPL 3 from a supervisor GDT page, and a TI=1 load whose LDT page is not present (#PF without U/S); page-crossing reads and writes in non-adjacent frames and their #PF on the second page (nothing of a crossing write made); page-crossing instructions, their #PF on the second page, and at CPL 3 a supervisor or not-present tail; a fetch from a page not present; self-modifying code through an alias, into an instruction past the fetch buffer and into a crossing instruction's second page; a load meeting a store through an alias; a CR3 write's flush after a PTE store; a wrong path's load (no A); #PF inside REP MOVS and STOS, a MOVSW whose destination faults, REP MOVSD across three pages each side, a MOVSB whose source faults with its destination past ES's limit; frames past guest RAM, in the reset shadow and at 1 MiB under A20M; a #PF whose delivery's gate CS is null (#DF), a stack not present (#PF, #DF, shutdown), a #GP delivered onto a stack whose first push faults and fourth slot wraps; XCHG m through a code or read-only DS on a page not present (#GP(0), the store's segment check, before the load's #PF) and through a writable one (#PF, W/R set); at CPL 3 in 16-bit code (GDT 50h), CALL rel32 and CALL EBX to a target past CS's limit whose push's page is not present or read-only (#PF, before the target's #GP(0)) or present and writable (the slot written, then #GP(0): #1510); paging off around a far jump and on again; task switches: #PF through a task gate to a handler task that maps the page and IRETs back, twice (DOS/4GW Professional's, as Descent runs it), a new CR3 that maps the GDT's page elsewhere (the new task's descriptors from there), a new TSS on a page not present and running into one (#PF before anything is written), an IRETD right after the POPFD that sets NT with ESP on a page no access has walked (the task return reads no stack: the new task reads the PTE's A) | Bochs throughout, CR2 included: each case's ending (HLT, after the software interrupt it names; the exception its handler halts in, with its error code from the frame and CR2; or shutdown), and A and D through the PTEs the case reads back into registers |
| Encodings the 386 rejects and the unbuilt ones (`FES_I386_MODE=unbuilt`, run_unbuilt) | Every one-byte and 0Fh opcode with every following byte that the runner's `i386_class` (from the 386's decoder ROMs, reenigne/x86_microcode `80386/decoder23.txt`) classes as rejected or as defined but outside `SCOPE`, from 1000:0100 in real mode, 16 bytes with zeros after | Rejected: #UD against the oracle (`ud`), its delivery and pushed IP; where the oracle cannot step it (0F 38, 0F 3A) or runs it (the `[[lockstep]]` `ud_rtl` entries: 0F 0D, 0F 01 /7 with memory), the RTL alone (`ud-rtl`, `ud-rtl-runs`, the latter also checking the oracle's decode still runs it): #UD first, nothing retired, the handler's HLT. Defined but not built (LOADALL): FAULT_UNIMPLEMENTED before anything retires. It, ICEBP, UMOV and MOV TRn each with a LOCK prefix too, as `ud` (an invalid LOCK is #UD whatever the instruction) |
| test386.asm on the RTL (`test_fes_i386_test386.py --cpu rtl`) | The ROM on the RTL alone (lockstep_tb.cpp's `test386` mode): RAM below E0000h, the ROM read-only at E0000h, every port all ones, the checks the divergence list names stepped over as on the oracle | How far it gets: its POST codes, the error routine's entries, and what stops it (`rtl-report.json`) |
| No 387, directed (`FES_I386_MODE=no387`, run_no387_cases) | In real mode (CS 0FF0h, so the linear instruction pointer has bit 16 set), 16-bit and 32-bit protected mode: every ESC ModRM (the register forms by byte, the memory forms by reg field at [100h]) after an FLD that sets the x87 pointers and before an FNSTENV that stores them; every memory form at DS:FFFFh in real mode, four at SS:FFFFh, and in 16-bit protected mode a read-only DS and one of 256 bytes, with FNSAVE's register image past it; a 32-bit FNSTENV that wraps at 64 KiB; FNINIT, FNSTSW AX, FNOP, FCMOVB (DA C0), DB E7, FLD, FST, D9 /1, FNSTENV, FNSAVE, FRSTOR and WAIT under each combination of EM, MP and TS; LOCK on FNINIT and FLD, with EM clear and set, and before ES on FLD; FNSTENV and FNSAVE in both operand sizes in each mode after a load through ES, through a SIB address, and through a 32-bit address in real mode; FPU detection routines (Intel's FNSTSW and FNSTCW 103Fh test, the FNSTCW high byte, the WAIT forms FINIT and FSTSW, FNSTSW AX, DOS/4GW's FNINIT, FNSTSW and FNSTCW) in real and 32-bit protected mode | Bochs throughout under the no-387 rule, and apart from it the bytes the bench works out: each form's stores (FFFFh; the layouts) and nothing else at its operand, AX, the x87 pointers FNSTENV stores after it (the form's unless it is a control form), each case's ending (HLT, or the exception: #GP(0) or #SS(0) for a form that accesses memory, none for one that does not; #NM on EM or TS, WAIT's on MP and TS; #UD for LOCK), and BL 0 (no coprocessor) after each detection routine |
| Unreal mode (directed) | From 0000:1000: enter protected mode, far-jump to a 16-bit code descriptor, load DS, ES, FS, GS and SS, clear PE, far-jump in real mode, reload them in real mode, and read and write at 2 MiB through each; the same with GS or SS loaded with a 64K descriptor and a word at FFFFh; the same through a 4 GiB code descriptor, reading at CS:10000h with PE clear and then a word at CS:FFFFh after the real-mode far jump; one that halts after that jump; one that raises #GP(0) after a real-mode 32-bit far jump to 0000:00012345h, reaches the handler, and checks pushed IP 2345h; and, in protected mode, MOV ES reading its selector from the last word of a 64K DS | Against Bochs throughout: the accesses at 2 MiB pass and the RTL's DS, ES, FS, GS and SS keep limit FFFFFFFFh; the 64K GS and SS raise #GP(0) and #SS(0) at FFFFh; the real-mode far jump sets the RTL's CS to limit FFFFh and access rights 93h where Bochs kept the 4 GiB descriptor's (taken into the oracle, `cs_rule`), so the word at CS:FFFFh raises #GP(0); the out-of-limit far target delivers #GP(0) through the IVT, reaches the handler, and pushes IP 2345h; MOV ES, [FFFEh] reads a word and loads ES without a fault |

When a random program's unplanned REP store overlaps the bytes of its own
instruction, Bochs can stop the REP after one element while the 386 retains
the decoded instruction and the RTL completes it. For a non-paged, directly
mapped instruction, the runner stops that run as a code store before comparing
the two different partial steps. It still compares earlier instructions and
does not take this exit on exceptions, interrupts, planned rewrites or stores
that do not overlap the active instruction. Paged or physically aliased cases
are not covered by this early-stop rule, nor are fetches crossing a 16-bit IP,
CS-limit or linear-address boundary. Seven directed cases exercise the
self-write, adjacent-code and ordinary-data paths, a prior mismatch, and a
planned rewrite, plus IP-wrap and linear-overflow guards.

The latency-free reruns also give the cycles between retirements: in
sequence, after an instruction with more than one prefix, after a taken
branch, after a shift or rotate, and after a store. These check D's holds
cycle-exactly, or the run fails: an instruction that consumes the flags
(ADC, SBB, Jcc, SETcc, RCL, RCR, LAHF, CMC, LOOPE, LOOPNE) must retire two
cycles after a shift and anything else one; an instruction that reads memory
must retire at least two cycles after a store, and any other instruction
without a memory operand one; a push or pop right after another must retire
one cycle behind it, as its ESP is early from AG, unless it is a pop after a
push (a load after a store) or follows a segment load. CALL, PUSH and POP
of r/m, RETF, PUSHA, POPA, INT and IRET (several uops), LEAVE, PUSH and POP
of (E)SP, which read ESP as data, and anything after POP (E)SP or POPA,
which load ESP, are left out of that check. XCHG of registers, three uops,
has a bucket of its own, and so do MUL, IMUL, DIV, IDIV, AAM and AAD, which
freeze D to WB while the multiply and divide unit works, and any
retirement that waited for one (the CPU's `trace_md_wait`), since the uop
in WB waits too. A store counts for the store holds only as an
instruction's last uop (not XCHG's with memory, nor POP m's, nor a string's
or ENTER's). ENTER is left out of the stack hold as the later instruction.
Anything within five instructions after a string has a bucket of its own:
one that reads ESI, EDI or ECX waits in D until the string's last element
retires. IN and OUT, which wait in WB for their access, are with the
several-uop instructions, and the instruction after an I/O one, a string's
included, has a bucket of its own: it waits in D until that retires. Any
retirement within 16 cycles of a wait for memory (`trace_mem_wait`: a cache
miss, an uncached access, a full write buffer) is memory's (`memory`), since
the latency-free runs still miss in the caches.

A fault or a software interrupt (INT n, INT3, INTO) is the corpus's
exception: the run goes on into the handler, to its HLT, and the corpus's
final state, the pushed frame included, is compared. A random program stops
once it has delivered an exception, after the delivery is compared.

Each later slice adds its instruction forms to `SCOPE`, its ports to the
memory model, and its instructions to the random generator; the comparison
and the divergence handling stay.

```sh
python3 scripts/test_fes_i386_lockstep.py --download
python3 scripts/test_fes_i386_lockstep.py --opcode 00 --opcode D3.4 --random-programs 0
python3 scripts/test_fes_i386_lockstep.py --netlist
```

`--netlist` simulates the netlist the pc386 seal's Yosys program writes from
the CPU (`scripts/yosys_netlist.py`, top `fes_i386_cpu`), with the pc386
lock's Yosys from the `--cache-root` slot, instead of the RTL. The report's
`netlist` records the same program, CPU source and Yosys identity as the seal
summary.

`--preset N` runs every mode under that governor preset
([speed governor](../../rtl/i386/README.md#speed-governor)), which only holds
D, so `--same-as` with max's `report.json` must find every architectural
result unchanged: the counts, faults, interrupts, divergences and each
file's and seed's trace hash. Timing (cycles, memory waits, replays, the
latency-free gaps) is left out, and a governed run does not check the
holds' cycle counts.

## Governor bench

`FES_I386_MODE=governor` runs a flat program on the RTL alone, at
0000:1000h with port 0 at its fixed latency, and prints every OUT to ports
80h-8Fh with its cycle and the reference clocks the governor had charged
before it. [`governor_bench.asm`](governor_bench.asm) is seventeen loops
between such marks (ALU, memory, dword, branches, stack, multiply and divide,
strings, shifts, Turbo Pascal's CRT delay loop, I/O, INT and IRET, a far
pointer load with XCHG and LEA, LOOP, PUSHA and POPA, 386 instructions,
direct-address loads and stores, ESC instructions), then a loop that the
bench interrupts. `scripts/test_fes_i386_governor.py` runs it
under max and every preset at the sealed clock's `GOV_N`/`GOV_D`: each
loop's charge must equal the table's, which the script lists instruction by
instruction, and its time must be within 5% of the table time unless max
itself is slower (the 486 presets on branchy loops). It also checks the
interrupt latency, the frequency override and turbo. With `--i486` it builds
the 486 identity (`I486 = 1`), runs the same bench, then
[`governor_bench_486.asm`](governor_bench_486.asm): loops of BSWAP, XADD,
CMPXCHG, CPUID, INVD and WBINVD, and INVLPG, whose charges must equal the
table's 486 clocks (`report-i486.json`).

```sh
python3 scripts/test_fes_i386_governor.py
python3 scripts/test_fes_i386_governor.py --i486
python3 scripts/test_fes_i386_lockstep.py --preset 1 --same-as /abs/path/to/max/report.json
```

## Latency bench

[`latency_bench.asm`](latency_bench.asm) is the governor bench's form with one
loop per row of the latency table that CPU Phase 4 changes
([design](../../../../docs/i386-cpu-design.md#phase-4-speed)): a bare taken
Jcc loop, taken Jcc, CALL and RET, indirect CALL through a register and
through memory, real-mode far CALL and RETF, LOOP, a load-into-address (AGI)
chain, an ALU result into an address, and a store then a load from the same
and from another address. `scripts/test_fes_i386_latency.py` runs it on the RTL
alone under max, as governor mode does, and prints each loop's clocks, per
iteration and per case (the bare loop's DEC and JNZ taken out). The RTL alone
is deterministic, so each loop must take exactly the clocks in the script's
`EXPECTED`; a slice that changes them updates `EXPECTED` and gives the before
and after in its record. It takes about 20 seconds.

```sh
python3 scripts/test_fes_i386_latency.py
```

## Timing spikes

[`spike/`](spike) holds five routed spikes, each a block inside a
stimulus and signature envelope with one clock, KEY0 and LED0 on pads:

| Spike | Block |
| --- | --- |
| `spike_frontend.sv` | F1, F2 behind a 16 KiB 4-way L1I model (M10K tags and data, compares against a registered ITLB page, way select with the hit signals replicated per two bytes), L1, L2, the buffer and Q |
| `spike_dag.sv` | D's address operands (addressing decode, register file, the forwarding table, scaling, segment select) and AG, with the producers moving through AG-EX registers; D's opcode decode, not built, is stimulus |
| `spike_m2.sv` | The M2 stage of a 16 KiB 4-way L1D: M10K tag and data reads, four tag compares against a registered page, way select |
| `spike_cpu.sv` | `fes_i386_cpu`, F1 to WB, behind `spike_frontend`'s L1I model, with a registered fetch-valid bit and the reset state from the stimulus |
| `spike_rom.sv` | A registered case-table ROM, synthesized without `proc -norom` so it maps to an M10K: checks DeanoC/yosys#40's fix, since the i386 RTL keeps its own tables in logic |

`scripts/benchmark_fes_i386.py` synthesizes them with the selected lock's
authenticated Yosys, by default the i386 lock's (M10K and DSP allowed, no LUT
RAM), and routes each seed
with nextpnr's GPU router through `gpu-run`, CPU fallback rejected. Timing is
allowed to fail so a miss is measured; it writes `summary.json` and
`runs.jsonl` with each seed's fmax, critical path, a figure per pipeline
stage (the worst setup slack among the registers the stage writes) and the
envelope's worst endpoints. Each JSONL row joins the route to the lock, tool,
source, synthesis, logic-depth, and cell-count identities from `summary.json`;
`--version` supplies its run label. `cells_by_stage` counts the labeled FF and
M10K cells. Each synthesis also records every stage's deepest logic path
before placement: LUT levels, carry cells and the named nets on it.

```sh
FES_TOOLCHAIN_CACHE_ROOT=/abs/out/cache/misteross-toolchains \
  FES_TOOLCHAIN_LOCKFILE="$PWD/cores/fes-common/rtl/i386/toolchain.lock" \
  FES_TOOLCHAIN_GPU_ROUTER=HIP FES_TOOLCHAIN_HIP_ARCHITECTURES='gfx1100;gfx1201' \
  scripts/bootstrap.sh   # provisions the i386 lock's toolchain once
python3 scripts/benchmark_fes_i386.py --cache-root /abs/out/cache/misteross-toolchains \
    --version "phase 1 whole CPU"
```

## Tests

`tests/test_fes_i386_oracle.py` covers MOO parsing, failure classification, the
divergence-list schema, listing parsing and test386 case extraction without
network access; its oracle smoke test runs when the pinned Bochs checkout is
already in `build/`. `tests/test_fes_i386_frontend.py` covers the runner and
the spike harness's report reading; it lints the spikes and runs the D and AG
check when `FES_TOOLCHAIN_CACHE_ROOT` names a cache holding the
[locked Verilator](#verilator), runs the oracle-backed front-end checks when
the pinned Bochs checkout is present too, and runs the D and AG check on the
seal's netlist when the same cache holds the pc386 lock's slot.
`tests/test_fes_i386_lockstep.py` covers the lockstep runner's scope,
divergence and output handling, and runs a short lockstep when the locked Verilator, the
pinned Bochs checkout and the pinned corpus are present (and on the seal's
netlist when the same cache holds the pc386 lock's slot).
