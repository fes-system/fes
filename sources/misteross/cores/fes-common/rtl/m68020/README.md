# FES 68EC020, 68EC030 and 68030

The shared Motorola 68020 and 68030 with a 32-bit bus. They were written from
Motorola's manuals, the 68020 first, for the FES Amiga 1200. They contain no RTL or
microcode from another core. All use the same execution unit.

- **68EC020**, `m68020.sv`: the Amiga 1200 and CD32 cores run on it on the DE25. The
  A1200 has passed a kit test there with an open diagnostic ROM.
- **68EC030**, `m68ec030.sv`: being built. It has both caches, the 68030's bus and
  its clock counts, and has only run in simulation.
- **68030**, `m68030.sv`: the 68EC030 with the MMU. It too has only run in simulation.

## Using it

The ports of `m68020.sv` are the pins of an MC68020; an MC68EC020 is the same part
with 24 address pins, so leave the upper lines open. `m68ec030.sv` has the same ports
and those in [the next section](#the-68ec030s-bus-and-caches).

- **Clock.** One `clk` and two enables, as for the
  [FES 68000](../m68000/README.md). `clk_en_p` marks the rising edges of the CPU
  clock and `clk_en_n` the falling ones. They have to alternate; the number of
  `clk` cycles between them is free and may vary.
- **Bus.** Asynchronous cycles of three clocks, S0 to S5. S0, S2 and S4 start at
  `clk_en_p`. `dsack_n`, `berr_n`, `avec_n` and `data_in` are sampled by the
  `clk_en_n` that ends S2 and S4, and have to be synchronous to `clk`.
- **Port size.** `dsack_n` says for each cycle whether 32, 16 or 8 bits answered.
  The processor repeats the cycle for the rest. Operands may be misaligned.
- **CPU space.** Function code 7 marks interrupt acknowledges, breakpoints and
  coprocessor accesses. Something has to answer them: on an Amiga, AVEC for
  interrupts and BERR for the rest.
- **Open drain and tristate pins.** RESET is split into `reset_in_n` and
  `reset_out`; `halt_out` means a double bus fault. The outputs are active high.
  `bus_oe` is low while another master has the bus.
- **Reset.** `rst` is the power-on reset of the logic. Registers that a real
  68020 leaves undefined are not cleared.

## The 68EC030's bus and caches

Everything above holds, and a machine that ties `sterm_n`, `ciin_n` and `cback_n` high
gets the 68020's bus cycles. Both caches are off after reset, as on the real part.

- **Synchronous cycles.** `sterm_n` ends a cycle on a 32-bit port. It is sampled by
  `clk_en_p`, first by the one that ends S1, and `data_in` and `berr_n` by the
  `clk_en_n` after it. So the shortest cycle takes two clocks. A write that ends this
  early never drives DS low. Use either `sterm_n` or `dsack_n` in one cycle, not both.
- **Bursts.** `cbreq_n` goes low with AS when a cache wants the whole line. Answer STERM
  with `cback_n` low to say that another long word can follow. The address pins stay as
  they are: count A3 and A2 up yourself, wrapping within the 16 bytes. Each STERM gives
  the next long word, at best one per clock.
- **Cache inhibit.** Hold `ciin_n` low in every cycle that reads chip registers or memory
  that others write to. The processor then uses the data but does not keep it. It is
  sampled with STERM, or with DSACK. It has no effect on writes.
- **Access control registers.** `ciout_n` is low, from the start of the cycle, if `AC0` or
  `AC1` keeps its block out of the caches. An external cache has to leave such a cycle out,
  too. It comes with the address, and nothing else needs it.
- **Port width.** A read that may go into a cache fetches the whole long word. So a
  cacheable port has to drive its full width whatever SIZ says, and a narrow port gets
  extra cycles for the bytes that nobody asked for.
- **Other masters.** Nothing watches the bus. If another master writes to cacheable
  memory, software has to clear the data cache.

Both caches have 16 lines of four long words, and a valid bit for each long word. The data
cache is written through. Its tag has the whole function code, and it leaves out CPU space.
A read that hits takes no bus cycle, and can finish while a write is still on the bus or
another master has it.

`CACR` has the 68030's bits: enable, freeze, clear entry, clear and burst enable for each
cache, and write allocate.

`AC0` and `AC1` are the 68030's `TT0` and `TT1`: `PMOVE` reaches them with the same opcodes.
Reset clears them. `PTEST` sets bit 6 of `ACUSR` if one of them has the address, and
`PFLUSH` and `PLOAD` do nothing.

## The 68030's MMU

`m68030.sv` has the ports of `m68ec030.sv`. Everything above holds, and `AC0` and `AC1` are
`TT0` and `TT1` here. Reset turns translation off, and it then has the 68EC030's clocks.

- **Address.** `addr` is physical. It is worked out in the first half of S0, so it settles later
  than the other pins; it is there when AS falls.
- **Table searches.** A cycle whose page is not in the translation cache waits while the
  processor reads the tables, as supervisor data with RMC low and with synchronous or
  asynchronous cycles, never as bursts. To set the used and modified bits it writes one byte.
- **CIOUT** also goes low for a page with the cache inhibit bit.
- **Caches.** Both hold logical addresses, as on the real part. A hit needs no translation. The
  data cache does not take a write that the MMU refuses.
- **Errors.** An access that the tables do not allow ends in a bus error exception, with the logical
  address in the frame. `PTEST` finds out why, and `RTE` runs the access again.

The translation cache has 22 entries. `PMOVE`, `PTEST`, `PLOAD` and `PFLUSH` work as in the
MC68030 User's Manual, also with translation off.

## A coprocessor

Set the parameter `COPROCESSOR` of any of the three to 1 and it talks to coprocessors such as an
MC68881 or MC68882, as in section 10 of the MC68030 User's Manual. The default is 0: then every such opcode is a line F
exception without a bus cycle, which is what an A1200 without an FPU does. This is only
the processor's side; the FPU is the [68882](../m68882/README.md).

- **Bus.** The coprocessor's registers are at `0002x0rr` with function code 7; bits 15 to 13 are its number, and
  bits 4 to 0 the register. The FPU is number 1 on every machine that we know of. The port may have any width.
- **Nobody there.** Answer with BERR and the instruction becomes a line F exception, as software that looks for an
  FPU expects. This holds for the first access of an instruction. A bus error on a later one is a
  bus error exception, and `RTE` runs the access again.
- **What works.** All the instructions, response primitives and frames of the manual. The 68020 has eight
  coprocessors. On the 68030 number 0 is the MMU.
- **Interrupts** come in where the coprocessor allows them: at a null primitive with IA, at busy, and at a
  `cpSAVE` that is not ready.

## How it works

| File | Contents |
| --- | --- |
| `m68020_pkg.sv` | Types shared by the others |
| `m68020_decode.sv` | What an opcode does, which opcodes are legal, and their clocks |
| `m68030_clocks.sv` | 68EC030 and 68030: the clocks of each instruction, in place of the 68020's |
| `m68020_fetch.sv` | The 256-byte instruction cache and a queue of four words, for all |
| `m68020_bus.sv` | 68EC020: bus cycles, port sizes, misalignment, bus errors, retries, arbitration |
| `m68030_bus.sv` | 68EC030 and 68030: the same with synchronous cycles, bursts and the data cache |
| `m68030_mmu.sv` | 68030: the translation cache and the table search |
| `m68030_ram.sv` | 68EC030 and 68030: the memory of the data cache |
| `m68020_alu.sv` | Arithmetic, logic, decimal, shifts and flags |
| `m68020_muldiv.sv` | Multiply and divide, one bit per clock |
| `m680x0.sv` | Registers, addressing, instruction sequence, exceptions, for all |
| `m68020.sv`, `m68ec030.sv`, `m68030.sv` | The three processors with their pins |

In `m680x0.sv` the state machine only chooses. For each step it names what goes into
the one address adder, onto the bus and into each register, and the multiplexers
below it do the work. So a new step should pick from the existing choices: an
expression written into the state machine becomes another adder. The ALU has one adder
and one shifter, which bit fields, `CHK` and `MOVEP` use too. Multiply, divide and
their signs share one adder.

A state machine does one step per clock. Each instruction also has a budget: the
clocks that Motorola's tables give it when it comes from the cache. Its last step
waits until they are used up. Waits for the bus and for instruction words come on
top. Writes are posted, so the next instruction starts while the write is
still on the bus.

## What differs from the real part

- **Clock counts.** They follow the "cache case" of the manual's tables. The real
  part overlaps neighbouring instructions (the "best case"), and this one does not.
  Without the cache the order of prefetches and operands on the bus is not that of
  the real part either. It is not cycle-accurate the way the 68000 is.
  `MOVEM` to memory and `MOVEP` from memory take one clock too many.
- **68EC030 clock counts.** They follow the "instruction-cache case" of the 68030's tables, where
  reads and writes take two clocks, and the overlaps that the manual gives as head and tail:
  the next instruction starts in the last clock of a write. Known differences:
  - `PEA`, and `MOVE` of a register to `-(An)`, have a tail of two clocks in the manual, and one here.
    `MOVES` to memory has none here. `MOVEP.L` from memory takes one clock too many.
  - `MOVEM` from memory has two spare clocks for each register, as in the manual, but counts them over the
    whole instruction. With two wait states it runs late after about six registers. With three or
    more it can be a few clocks early.
  - A read that hits the data cache still counts as a two-clock read.
  - The copy of the manual that was used is hard to read in places. The clocks of an immediate
    followed by an indexed address are worked out from the tables around them. The manual has none
    for `PMOVE` and `PTEST`, so they are a guess.
  - Exceptions and `RTE` do not follow the tables.
- **68030 table searches.** Their clocks do not follow the manual: a level takes three clocks on top of its bus
  cycles, and starting and ending a search three. `N` in `MMUSR` counts an indirect descriptor as a level, which the
  manual does not say. `PMOVE` and `PFLUSH` do not touch the caches, as on the real part, so clear them
  when addresses change their meaning.
- **68EC030 without an MMU.** `PMOVE` with `TC`, `CRP` or `SRP` takes the line F exception. What
  the real part does with them is not documented. `ACUSR` has bit 6 only.
- **A block that `AC0` or `AC1` has just closed to the caches** can still hit what the data cache
  holds from before. Clear the cache with it.
- **`CALLM` and `RTM`** are illegal instructions, as on the 68030 and later. No
  Amiga software is known to use them.
- **Coprocessors.** The clocks of their instructions do not follow the manual: a primitive takes a few clocks on top of its
  bus cycles, and more if it moves data. The address that "write to previously evaluated effective address" uses
  after "transfer multiple coprocessor registers" is not in the manual, and here it is that of the first register.
  An operand of three bytes, or the last three of a longer one, moves in one cycle of that size.
- **Bus errors.** All of them build the long frame, format B, and the instruction goes on
  from there. The documented fields are as in the manual: the status word, the fault
  address, stage B's address and the two data buffers. The others hold this processor's
  own state, with its own version number, which `RTE` checks. So a handler may change the
  documented fields, but must not make up such a frame.
  - `RTE` runs the failed cycle again if the handler left DF set. If the handler has cleared
    it, `RTE` takes a read's bytes from the data input buffer, at its right-hand end.
    SIZE says how many bytes were missing, and the fault address is that of the first of them.
  - `TAS`, `CAS` and `CAS2` run again as a whole, or, with DF clear, count as done by the
    handler, registers and flags included.
  - An instruction word that failed is always fetched again, also when the handler has
    cleared the rerun bit. It has to repair the memory.
  - `(A7)+` moves the stack pointer before the read. If that read fails on the supervisor's stack, the frame lies over
    the operand, and `RTE` reads something else.
  - A bus error while `RTE` reads the frame starts `RTE` again. There is one gap: if the read
    of the data input buffer fails after the rest of the frame was read, the new frame
    overwrites the old one. An access that an MMU refuses cannot cause this, because the
    words around the buffer were read just before.
- **`BFFFO`** with an offset in a data register returns the full 32-bit offset plus
  the position, as the manual says, also when the field itself is in a register.
- **Undefined flags** (after `CHK`, `DIVU` with overflow and the like) are this
  design's choice.

## Where the behaviour comes from

- Instructions and flags: M68000 Family Programmer's Reference Manual.
- Bus, cache, exceptions and clock counts: MC68020 User's Manual, sections 5 to 8.
- The 68030's bus, caches and clock counts: MC68030 User's Manual, sections 6, 7 and 11.
- Coprocessors: MC68030 User's Manual, section 10.
- An independent model: QEMU's 68020, through
  [Unicorn](https://github.com/unicorn-engine/unicorn) 2.1.4. It is run as a
  program and its source was not opened. It does not model time or the bus. Where it
  contradicts the manual the manual wins, and `gen.py` leaves these cases out:
  `PACK` and `UNPK` are missing, byte steps of A7 move it by one, `LINK` and `UNLK`
  of A7 give other results, and arithmetic and logical shifts of memory set the
  flags from the wrong bit. `program.S` tests them against the manual instead.

## Tests

`make -C sources/misteross sim-fes-m68020` runs everything below in one to
two minutes. It needs Verilator, a C++ compiler and Python.

| Target | What it checks |
| --- | --- |
| `lint` | Verilator with all warnings |
| `random` | 3,000 random instructions with random operands and addressing modes, run four times: plain; with waits, interrupts and another bus master; with random port sizes; and with all of it. All registers, flags and memory have to match the model |
| `faults` | The same instructions with a bus error on one cycle in 40, in `RTE` too. The handler in `faults.S` checks the frame, and then lets the cycle run again or does it itself. The results have to be the same |
| `program` | 74 directed tests: exception frames, the three stacks, traces, privilege, bus and address errors, the cache, `CAS2`, `MOVES`, extreme divisions |
| `timing` | Instructions and addressing modes against the clock counts of the manuals: 187 on the 68EC020, 449 on the 68EC030 |
| `m68030` | The 68EC030 with its caches on: `random`, `faults` and `program` again, now with synchronous cycles, bursts and uncached memory, and 30 directed tests of the caches and the access control registers in `cache.S` |
| `mmu` | The 68030 behind random translation tables: `random` again, with page sizes, table shapes and descriptors that depend on the seed. Nearly every page faults at first. The bench (`mmu_model.h`) has its own table search. With it, it checks each physical address, the used and modified bits and what `PTEST` tells the handler in `paging.S`. Then it repairs the tables, and breaks others. Then 14 directed tests of the registers, the statuses, flushes, limits, protection and transparent translation in `mmu.S` |
| `copro` | The 68020 and the 68030 with `COPROCESSOR`. 1,500 random coprocessor instructions with a random dialogue each, written by `gen_cp.py` with its own model of the manual. The bench plays the coprocessor and checks every access to it, in order. They run with waits, narrow ports, interrupts, retries, bus errors and page faults. Then the directed tests in `copro.S`: every exception and its frame, protocol violations, addresses of the wrong kind, `cpSAVE` and `cpRESTORE`, traces, interrupts and control registers |

The bench also checks the bus protocol in every run. `make fresh SEED=7 COUNT=9000`
makes new random tests; about 100,000 have been run without a difference. `make fresh-copro` does it
for the coprocessor.

To see what these tests would miss, 90 random edits were made to the RTL, one at a
time, and 18 of them passed. Three of those led to new tests. The others change the
clock count of an instruction that `timing` does not list, bits of the format B
frame that the manual does not describe, or nothing at all.

## Size

Each built alone for the DE25, with its test shell:

| | 68EC020 | 68EC030 | 68030 |
| --- | --- | --- | --- |
| ALMs, of 46,800 | 6,251 | 7,283 | 8,557 |
| Block RAMs, for the instruction cache | 2 | 2 | 2 |
| Read data through the ALU to the next instruction, half a CPU clock | 11.3 ns | 12.9 ns | 12.8 ns |
| Highest CPU clock from that | about 44 MHz | about 39 MHz | about 39 MHz |
| ALMs with `COPROCESSOR` | 7,312 | not built | 9,743 |
| The same path with it | 12.1 ns | not built | 12.6 ns |

One Quartus fit each, so a few percent is noise. New states go at the end of `state_t`: a bus error frame
holds the number of a state, so Quartus keeps the numbers, and changing the old ones cost 4% of speed.

The MMU is 1,130 of the 68030's ALMs. Its lookup shares the first half of S0 with that of the data
cache, and both are done well before AS falls.

The data cache is in MLABs. Quartus is particular about them: see `m68030_ram.sv`.

## Changing it without changing its clocks

The tests above compare results and a few hundred clock counts. To see that a change for size or
speed leaves every pin the same in every clock, run it beside the version before it:
`make -C sources/misteross/cores/fes-common/sim/m68020 lockstep OLD=<the old rtl/m68020>`.
It feeds both the same random programs with waits, bus errors, interrupts and resets.
`FAULTS=0` leaves out the bus errors, for a change to how they are handled.
