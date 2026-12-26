# FES 68EC020

The shared Motorola 68020 with a 32-bit bus. It was written from Motorola's
manuals for the FES Amiga 1200 and moved here so that other cores can use it. It
contains no RTL or microcode from another core.

The Amiga 1200 and CD32 cores run on it on the DE25. The A1200 has passed a kit
test there with an open diagnostic ROM.

## Using it

`m68020.sv` is the top level. Its ports are the pins of an MC68020; an MC68EC020
is the same part with 24 address pins, so leave the upper lines open.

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

## How it works

| File | Contents |
| --- | --- |
| `m68020_pkg.sv` | Types shared by the others |
| `m68020_decode.sv` | What an opcode does, which opcodes are legal, and their clocks |
| `m68020_fetch.sv` | The 256-byte instruction cache and a queue of four words |
| `m68020_bus.sv` | Bus cycles, port sizes, misalignment, bus errors, retries, arbitration |
| `m68020_alu.sv` | Arithmetic, logic, decimal, shifts and flags |
| `m68020_muldiv.sv` | Multiply and divide, one bit per clock |
| `m68020.sv` | Registers, addressing, instruction sequence, exceptions |

In `m68020.sv` the state machine only chooses. For each step it names what goes into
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
- **`CALLM` and `RTM`** are illegal instructions, as on the 68030 and later. No
  Amiga software is known to use them.
- **Coprocessors.** There is no coprocessor interface. Every line F opcode takes
  the line F exception, which is what software sees on an A1200 without an FPU.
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
- An independent model: QEMU's 68020, through
  [Unicorn](https://github.com/unicorn-engine/unicorn) 2.1.4. It is run as a
  program and its source was not opened. It does not model time or the bus. Where it
  contradicts the manual the manual wins, and `gen.py` leaves these cases out:
  `PACK` and `UNPK` are missing, byte steps of A7 move it by one, `LINK` and `UNLK`
  of A7 give other results, and arithmetic and logical shifts of memory set the
  flags from the wrong bit. `program.S` tests them against the manual instead.

## Tests

`make -C sources/misteross sim-fes-m68020` runs everything below in about a
minute. It needs Verilator, a C++ compiler and Python.

| Target | What it checks |
| --- | --- |
| `lint` | Verilator with all warnings |
| `random` | 3,000 random instructions with random operands and addressing modes, run four times: plain; with waits, interrupts and another bus master; with random port sizes; and with all of it. All registers, flags and memory have to match the model |
| `faults` | The same instructions with a bus error on one cycle in 40, in `RTE` too. The handler in `faults.S` checks the frame, and then lets the cycle run again or does it itself. The results have to be the same |
| `program` | 73 directed tests: exception frames, the three stacks, traces, privilege, bus and address errors, the cache, `CAS2`, `MOVES`, extreme divisions |
| `timing` | 183 instructions and addressing modes against the manual's clock counts |

The bench also checks the bus protocol in every run. `make fresh SEED=7 COUNT=9000`
makes new random tests; about 100,000 have been run without a difference.

To see what these tests would miss, 90 random edits were made to the RTL, one at a
time, and 18 of them passed. Three of those led to new tests. The others change the
clock count of an instruction that `timing` does not list, bits of the format B
frame that the manual does not describe, or nothing at all.

## Size

Built alone for the DE25, with its test shell, it takes 6,201 ALMs, an eighth of the chip,
and two block RAMs for the cache. 289 of the ALMs came with bus fault recovery; without
them it took 5,746 in a whole A1200. Its longest path is 13.7 ns. The path from read data
through the ALU to the next instruction has only half a CPU clock and takes 11.7 ns, so
the CPU clock can reach about 42 MHz.

## Changing it without changing its clocks

The tests above compare results and 183 clock counts. To see that a change for size or
speed leaves every pin the same in every clock, run it beside the version before it:
`make -C sources/misteross/cores/fes-common/sim/m68020 lockstep OLD=<the old rtl/m68020>`.
It feeds both the same random programs with waits, bus errors, interrupts and resets.
`FAULTS=0` leaves out the bus errors, for a change to how they are handled.
