# Original FES SCC68070 CPU

`fes_68070_cpu` is the processor of the Philips SCC68070: the 68000
instruction set with the 68070's own exception stack frames. It is original
RTL. It does not instantiate, translate or include FX68K or any other 68000
core, and the Atari ST keeps FX68K. No machine uses it yet; it is being built
for a CD-i core.

It is the CPU only. The 68070's on-chip UART, I²C, timers, DMA, MMU and
interrupt controller are separate modules, not written yet.

## What it is today

| Area | State |
| --- | --- |
| Instruction set | Every 68000 instruction and addressing mode, including the encodings that must take the illegal-instruction, line-1010 and line-1111 vectors. MOVEC, MOVES, RTD and MOVE from CCR are illegal, as the data sheet's instruction list has none of them |
| Short stack frame | Four words: status register, program counter, format 0 with the vector offset (data sheet figures 14 and 15) |
| Long stack frame | Seventeen words for bus and address errors, format 15, with the special status word, MOVEM mask, write data, fault address, read data and instruction words where figure 14 puts them. The three "internal information" words are zero |
| RTE | Unstacks format 0 and format 15; any other format takes the format-error vector, 14 |
| Interrupts | One requested level in, an acknowledge cycle out, a vector number or an autovector request back. Level 7 is taken on its edge |
| Bus | Transaction level: one byte or word request held until acknowledged, a long as two words. No pin cycles |
| Timing | None of the 68070's clock counts. An instruction takes however many clocks its states and the bus need |

Not done:

- **Bus-error recovery.** The data sheet says RTE from a long frame re-runs
  the faulty bus cycle and finishes the instruction, unless the handler sets
  the frame's rerun bit. This engine stacks the address of the next word it
  would have fetched and RTE carries on from there; registers an addressing
  mode had already stepped stay stepped. A handler that abandons the
  instruction works. One that expects the instruction to complete does not.
- **Instruction timing.** Data sheet tables 11 to 23 give the clock counts.
  They belong in the bus unit, as padding after each instruction.
- **Pin-level bus.** AS, UDS, LDS, DTACK, BERR with HALT to re-run a cycle,
  and bus arbitration for the DMA controller.
- **Read-modify-write.** TAS marks its read with `bus_lock`; nothing yet
  keeps the bus between the read and the write.

## Interface

A request is `bus_req` with `bus_addr`, `bus_word`, `bus_we`, `bus_wdata`
and `bus_fc`, all held until `bus_ack`. Word requests are at even addresses.
A byte travels in the low byte of `bus_wdata` and `bus_rdata` whichever lane
the address selects; the bus unit places it. `bus_err` with `bus_ack` is a
bus error. `bus_fc` is `{supervisor, program, data}` and `111` for an
interrupt acknowledge, which carries the level in `bus_addr[3:1]` and expects
a vector number in `bus_rdata[7:0]`, or `bus_avec` for the level's autovector
(24 + level). The on-chip peripherals' autovectors are 56 + level; their
interrupt controller returns that number itself.

`bus_addr` is 32 bits. The 68070 decodes its on-chip peripherals from the
full address and allows them only in supervisor state; that decode is outside
this module and uses `bus_fc[2]`.

`boundary`, `fault`, `halted` and `stopped` are for observation.

## Verification

From `sources/misteross`:

```sh
make sim-fes-m68070
python3 scripts/sim_fes_m68070.py --case lockstep --download
```

`cpu` runs directed programs whose expected results are worked out by hand.
It is the only case in CI. It covers:

- arithmetic, a store and a subroutine, with and without bus wait states;
- TRAP, illegal instruction and zero divide with the words of their short
  frames, and RTE from each;
- an address error on a read and a bus error on a write with the words of
  their long frames, RTE from one, and a format error;
- MOVEC, MOVES, RTD, MOVE from CCR and BKPT taking the illegal vector;
- MOVE from SR in supervisor and user state, and STOP in user state as a
  privilege violation;
- ABCD, SBCD and NBCD over every pair of decimal operands and both values
  of X, against decimal arithmetic;
- an autovectored, a vectored, a masked and a spurious interrupt, and level
  7 taken once per edge and waking a STOP.

`lockstep` runs random instruction streams and compares the registers, both
stack pointers, the status register and every written byte after each
instruction with [Musashi](https://github.com/kstenerud/Musashi) (MIT), an
independent instruction-level emulator. `scripts/fes_68070_oracle.py` clones
the pinned revision into the ignored build directory and compiles it; nothing
of it is in this repository, and it is fetched only with `--download`.

The last run, on 2026-12-15, compared 3,837,018 instructions over 12,000
seeds with no difference. They began with 38,215 different first words. Only
1,267 ran in user state and 1,424 with the trace bit set, so those two are
thinly covered.

What that run does not cover:

- Musashi is set to 68010, not to its SCC68070 type, which decodes 68020
  extension words and shift flags the 68070 does not have. The 68010 has the
  68000's instruction results and the same four-word frame. The streams leave
  out what the two differ in: the 68010's extra instructions, MOVE from SR,
  and RTE. Those rest on the directed programs.
- Musashi does not model address errors. A stream ends when the engine takes
  one, which is how five in six of the seeds ended, after about 320
  instructions on average.
- No stream raises an interrupt or a bus error, and STOP is left out. The
  directed programs cover one case of each.
- The flags the manual leaves undefined are not compared where the engine
  keeps the manual's result: N, Z and C of a divide that overflows, and N
  and V of the decimal instructions.

These are host simulations. They establish no timing, area or hardware
behaviour.

## Sources and provenance

The RTL is written from the manufacturers' documents:

- Philips Semiconductors, *SCC68070 16/32-bit microprocessor* data sheet,
  April 1993 edition: exception processing, the stack formats, the special
  status word, the vector table and the instruction list. It is the
  `scc68070_apr93.pdf` in <http://www.icdia.co.uk/docs/scc68070.zip>
  (archive SHA-256
  `d75ac767121f9a8890d220afba420530de3aa9961c28452e2e4de672a4daf8b8`, PDF
  `71fbb838b265693bd2b8374fdc73e25c88827f90c7c24c439862bd2990bc57ff`). The
  index that hosts it warns that these documents contain inaccuracies.
- Motorola, *M68000 Family Programmer's Reference Manual* (M68000PRM):
  instruction encodings and results.

The data sheet's function-code table and "68010 compatible" short frame
settle what an unmodified 68000 gets wrong. Its read/write bit in the special
status word has no stated polarity; this engine sets it for a read.

Before the data sheet was obtained, the exception-frame code of two
emulators (MAME's `m68kcpu.h` and CeDImu's `SCC68070`) was read to find out
whether the 68070's frames differ from the 68000's. Every frame fact in the
RTL was then taken from the data sheet instead, which differs from both in
the long frame's layout. Apart from the undefined results described next, no emulator or other CPU
core source was used to write the instruction set.

Where the Motorola manual leaves a result undefined, the engine was made to
agree with the oracle: Z, V and C of CHK, and the results of ABCD, SBCD and
NBCD on operands that are not decimal digits. The decimal results on such
operands follow the oracle's method (binary arithmetic with a correction of
each digit, and NBCD as $9A less the operand), which I knew of rather than
derived. To get the bench working I also read the oracle's reset and
CPU-type code and about forty lines of its CHK and signed-divide handlers.
These are the oracle's behaviour, not a measured 68070's.

The data sheet does not say which instructions are privileged. MOVE from SR
is unprivileged here because the data sheet calls the 68070 object-code
compatible with the 68000.

The RTL and benches are GPL-3.0-or-later; each file carries its SPDX
identifier.
