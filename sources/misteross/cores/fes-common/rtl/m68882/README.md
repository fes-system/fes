# FES 68882

A floating-point coprocessor for the shared [68020 and 68030](../m68020/README.md), compatible with
Motorola's MC68882. It was written from Motorola's manuals and contains no RTL, microcode or tables from
another FPU. It has all the instructions, the four rounding modes, the three precisions, packed
decimal, the eight exceptions, and state frames for multitasking.

It has only run in simulation so far.

## Using it

Set `COPROCESSOR` of the processor to 1 and put `m68882.sv` on its bus as a 32-bit port:

- **Select.** The FPU is coprocessor 1 on every machine that we know of: function code 7 and address bits 19 to 13
  equal to `0010 001`. `cs` is that and AS, and in a write DS as well, so that the data is there. It has to be low
  for a clock between two bus cycles.
- **Answer.** `ready` goes high in the clock after `cs`, with `rdata`, and stays until `cs` falls. Answer
  with both DSACK lines low. Keep STERM high in such a cycle.
- **Clock.** `clk` may be faster than the processor. It has to be the clock that the bus pins
  are synchronous to. There is no enable: the FPU works on every edge.
- **Reset.** `rst` with the power-on reset, and with the processor's `reset_out`, so that `RESET` reaches it.
  The FPU then has its control registers clear and a NaN in each data register.
- **No FPU.** Leave it out and answer its addresses with BERR, or set `COPROCESSOR` to 0. Either gives the line F exception
  that software looks for.

[`fpu_system.sv`](../../sim/m68882/fpu_system.sv) shows the connection.

## How it works

| File | Contents |
| --- | --- |
| `m68882.sv` | The coprocessor interface registers, the dialogue with the processor, conditions, control registers, state frames |
| `m68882_engine.sv` | The arithmetic: one 80-bit multiplier, adder, shifter and divider step, and the sequence of each instruction |
| `m68882_rom.sv` | Microprogram and constants, written by [`ucode.py`](../../sim/m68882/ucode.py). Do not edit it |

Numbers have a sign, an 18-bit exponent and 80 bits of significand, of which the lowest is sticky. That is enough
to round the basic operations exactly. Everything longer than one operation is a microprogram: the
transcendental functions, `FMOD` and `FREM`, and the conversions of packed decimal. Angles are first reduced by an
exact remainder.

The FPU lets the processor go on as soon as it has the operand. The next FPU instruction waits for the
one before it, and an interrupt can come in while it waits. Clocks from the operand to the result:

| Instructions | Clocks of `clk` |
| --- | --- |
| `FMOVE`, `FCMP`, `FADD`, `FSUB`, `FMUL` | 10 to 17 |
| `FDIV`, `FSQRT` | 50 to 80 |
| `FETOX`, `FTWOTOX`, `FLOGN` | about 180 |
| `FSIN`, `FCOS`, `FSINCOS`, `FTAN`, `FATAN` | 200 to 400 |
| Packed decimal, in or out | 150 to 450 |
| `FMOD`, `FREM` | one for each bit between the two exponents |

On a DE25-Nano it takes about 4,200 ALMs, 5 M20K blocks and 9 DSP blocks. Its slowest path is 13.2 ns long, in
a build with a 17.6 ns clock.

## State frames

`FSAVE` writes the null frame, format word `$0000`, if there was no instruction since the reset, and
otherwise the MC68882's idle frame, `$1F38`, with 56 bytes behind it. The exceptional operand, the
operand register and the BIU flags are where the manual has them. Bit 27 of the BIU flags is low if an
exception is pending. The rest is this design's own.

There are no busy frames. While an instruction runs, `FSAVE` answers "not ready" and the processor asks again. It
takes interrupts meanwhile. `FRESTORE` refuses every other format word with a format error.

A handler of a bus error or page fault in the middle of an FPU instruction, also `FSAVE` or `FRESTORE`, may save, use
and restore the FPU. The state of the dialogue is in the frame.

## What differs from a real MC68882

- **Clocks** do not follow the manual. The dialogue does not either: the primitives and their order are those that an
  instruction needs, so a logic analyser sees other bus cycles.
- **Transcendental functions** are within one unit in the last place of extended precision before the final rounding, which
  is better than the manual promises. The last bits therefore differ from those of a real part. They always set `INEX2`, except where
  the result is exact, such as `FLOG2` or `FTWOTOX` of a power of two.
- **Angles** are exact up to about 2^62. Beyond that the results mean nothing, as on the real part, which
  loses its accuracy earlier.
- **`FMOVECR`** has the published constants, rounded as FPCR says. The other offsets, which Motorola calls reserved, give zero.
- **Instructions that do not exist** take the line F exception, and so do conditions above `$1F`. The real part
  runs some of the reserved opcodes as other instructions.
- **Protocol violations** are not looked for. The processors of this project do not cause them, and a program that writes to
  the coprocessor's registers with `MOVES` gets no such exception.
- **`FPIAR`** is only written while an exception is enabled in FPCR, as nothing else can need it.

## Where the behaviour comes from

- Instructions, conditions, exceptions and number formats: M68000 Family Programmer's Reference Manual.
- State frames, constants, and what the 68882 does after an exception: MC68881/MC68882 User's Manual.
- The dialogue: MC68030 User's Manual, section 10.
- Constants and polynomials: worked out with [mpmath](https://mpmath.org) in `ucode.py`.

## Tests

`make -C sources/misteross sim-fes-m68882` runs all of this in about a minute. It needs Verilator, a C++ compiler and Python.
All of it runs as programs on the FES 68030.

| Target | What it checks |
| --- | --- |
| `lint` | Verilator with all warnings, and with mpmath installed that the ROM is what `ucode.py` writes |
| `random` | 3,000 random instructions with random operands, formats, addressing modes, precisions and rounding modes, run four times: plain; with caches, bursts and interrupts; and with waits, narrow memory and another bus master. The registers, flags, `FPIAR` and memory have to match `model.py`, which works with exact integers and shares nothing with the RTL. Only the last place of a transcendental function may differ |
| `faults` | 600 of these with bus errors, or with page faults from random translation tables. The handlers save, spoil and restore the FPU, and so does the interrupt's |
| `program` | 22 directed tests in `fpu.S`: every kind of frame, each way of reporting an exception, handlers that do not clear it, instructions that do not exist, traces, privilege and reset |

`make fresh SEED=7` makes new random programs. It needs mpmath and an m68k assembler.
