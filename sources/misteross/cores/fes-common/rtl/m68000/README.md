# FES 68000

The shared Motorola 68000: cycle-accurate, with the original external bus. It was
written for the FES Amiga and moved here so that other cores can use it. It
contains no RTL or microcode from another core.

The Atari ST runs on it. On 2026-12-25 both boards met timing and booted to the
TOS 1.04 desktop, with mouse, keyboard and floppy working. On the DE10
nextpnr reached 52.94 MHz of the 52.22 needed; the slowest path was then in the
Atari ST's address decoding, not in the CPU.

## Using it

`m68000.sv` is the top level. Its ports are the pins of the real part, so any
other CPU with a 68000 bus can take its place.

- **Clock.** One `clk` and two enables. `clk_en_p` marks the rising edges of the
  CPU clock and `clk_en_n` the falling ones. They have to alternate; the number
  of `clk` cycles between them is free and may vary.
- **Fast clocks.** By default the bus address is looked up, added and registered
  in one `clk`. `ADDR_REG = 1` gives that path three. It needs at least two `clk`
  cycles without an enable between two enables, and changes nothing at the pins.
  The other long paths (ALU, flags, conditions, decoder, multiplier results)
  always have registers in them, because a step leaves them the clocks at any
  spacing. The Atari ST runs it with `ADDR_REG = 1` at 52.224 MHz.
- **Block RAM or LUTs.** By default the step table is logic. `STEP_RAM = 1` puts it
  in two block RAMs (M10K or M20K, 256 x 69 bits) and saves about 530 LUTs on
  Cyclone V, or 160 ALMs in the DE25 Atari ST. It changes no clock at any enable spacing. Each core chooses with its
  own instance.
- **Bus states.** S0, S2, S4 and S6 start at `clk_en_p`; S1, S3, S5 and S7 at
  `clk_en_n`. Outputs are registered, so they change on the `clk` edge that ends
  the enable. FC is the exception: it changes one `clk` after S0 starts.
- **Inputs.** `dtack_n`, `berr_n` and `vpa_n` are sampled by the `clk_en_n` that
  ends S4, `data_in` by the one that ends S6. They have to be synchronous to
  `clk`; there are no synchronisers inside.
- **Open drain and tristate pins.** RESET and HALT are split into `reset_in_n`,
  `halt_in_n`, `reset_out` and `halt_out`. The outputs are active high and mean
  "pull the line low". `bus_oe` is low while another master has the bus.
- **Reset.** `rst` is the power-on reset of the logic. `reset_in_n` and
  `halt_in_n` low together reset the processor and leave the E clock running.

## How it works

| File | Contents |
| --- | --- |
| `m68000_pkg.sv` | Types shared by the others |
| `m68000_decode.sv` | Which steps an opcode uses, and which opcodes are legal |
| `m68000_ucode.sv` | The step table |
| `m68000.sv` | Registers, prefetch queue, address unit, exceptions, interrupts |
| `m68000_alu.sv` | Arithmetic, logic, decimal, shifts and flags |
| `m68000_muldiv.sv` | Multiply and divide, with the data-dependent timing |
| `m68000_bus.sv` | S0 to S7, wait states, E, VPA/VMA, bus errors, HALT, arbitration |

An instruction is a list of steps. A step is one bus cycle (4 clocks and any
waits) or 2 internal clocks. It does one bus access, one address calculation and
at most one register write, and commits them at its end. The table was written
from the bus activity of each instruction, not from Motorola's microcode.

The prefetch queue has the real part's two words (`irc`, `irn`) and `ir`, so
self-modifying code sees the same stale words.

**Interrupts.** A level counts once two falling edges in a row have seen it. It
is compared with the mask at the end of S1 of the prefetch that loads the next
opcode, normally the last cycle of the instruction. Some instructions decide one
or more cycles earlier, for example `MOVE` to `(An)+`, `CMPM`, `LINK`, `UNLK` and
`ADDX -(An),-(An)`. Those are the steps marked `SM_EARLY` and `SM_DEC`. On an
Amiga this moves the start of an interrupt handler by several clocks.

## Where the behaviour comes from

- Instructions and flags: M68000 Family Programmer's Reference Manual.
- Bus, exceptions and timing: M68000 User's Manual, 9th edition.
- Bus activity inside each instruction: the
  [SingleStepTests](https://github.com/SingleStepTests/m68000) vectors. They were
  made with MAME's microcoded 68000 and share any mistake it has. Their README
  does not vouch for `TAS` and `TRAPV`.
- Interrupt sampling point and `STOP`: the
  [measurements by emu198x](https://github.com/emu198x/emu198x/blob/d8627528606893293759e39f727c0167a52140ae/decisions/motorola-68000-interrupt-sample-point.md).
  They were made by running fx68k, and partly checked against photographs of an
  A500's screen. Only the resulting table was used here, no RTL. For `MOVEM` from
  `(An)+` there is no confirmation from a real machine.

These are decisions where the sources are silent or leave room:

- VMA falls two clocks before E rises.
- An interrupt's level is latched when the decision is made. A higher level that
  arrives during the exception waits for the next instruction.
- A level 7 that is already there when reset ends is not a change and is not taken.
- Reset takes 40 clocks to the end of the second opcode fetch, the first 14 idle.
- No bus cycle starts while BERR is still low.
- While HALT stops the CPU it still owns the bus, so `bus_oe` stays high.
- Division by zero clears N, Z, V and C. `CHK` sets N for a negative value and
  clears Z, V and C.
- The word fetched after a `TRAPV` that traps is read in the mode the program ran in.

## Tests

`make -C sources/misteross sim-fes-m68000` runs everything below in about a
minute. It needs Verilator, a C++ compiler and Python, and passes with Verilator
5.020 and 5.054, the version FES CI uses.

| Target | What it checks |
| --- | --- |
| `lint` | Verilator with all warnings, with `ADDR_REG` 0 and 1 and with `STEP_RAM` |
| `sst` | 3,968 vectors out of SingleStepTests: registers, flags, memory, and each bus cycle with its clock |
| `corner` | 64,762 vectors for operands that random data never has, against a model written from the manuals |
| `pins` | 47 tests at the pins: waveforms, waits, 6800 cycles, arbitration, bus errors, HALT, reset, interrupts, trace, `STOP`; then all 65,536 opcodes for legality and privilege. All of it with `ADDR_REG` 0 and 1, and the 47 tests with `STEP_RAM` |
| `prog` | A compiled C program under random waits, 6800 cycles, interrupts, DMA, retries and HALT. Its results have to match the same program on the host |

The full SingleStepTests set has 317,500 vectors in 132 MB, and all of them
pass. `make -C sources/misteross/cores/fes-common/sim/m68000 sst SST=<checkout>/v1` runs it.

`corner` exists because passing that set proves less than it seems to. The
operands are random, so for `MOVE.L`, `TST.L`, `ADDX.L`, `MULU`, `DIVS` and many
others not one vector has a zero result, nothing divides by zero, and no `DBcc`
runs out.

To see what these tests would miss, 138 random edits were made to the RTL, one at
a time. Six of them could not have any effect. The other 132 all make `test` fail.

## Size

Yosys maps it to about 3,500 LUTs and 1,550 flip-flops for Cyclone V, or to about
2,900 LUTs, 1,000 flip-flops and 64 MLAB cells when it may put the registers in LUT
RAM. It uses no DSP, no block RAM unless `STEP_RAM = 1` asks for two, and has no latches
or combinational loops. With `STEP_RAM = 1` the first figure is about 3,000 LUTs.
The mapping is for Cyclone V, because Yosys has none for Agilex 5.

What keeps it small, and what a change should keep:

- The register file has two read ports. The address unit takes its base register
  from the port of ALU input B and its index register from the port of input A, so
  no step may need both uses of a port. `corner` and `sst` fail if one does.
- The multiplier and divider have one adder between them. It also takes the signs
  off and puts them back, in microcycles in which the real part is busy anyway.
- The ALU has one adder. Logic and bit operations go through it, and decimal
  results are corrected one clk after it.
- Operand selects are coded as the select inputs of the multiplexers they drive
  (`mload_t`, `iload_t`, `asel_t`, `bsel_t`).
