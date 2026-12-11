# FES PC/AT 286 development core

This is a standalone 80286 CPU development slice, not a 386 speed preset.
The CPU is the pinned MIT-licensed [SPK286 import](vendor/spk286/README.md)
with its provisional 286 instruction scheduler. The FES wrapper uses a fixed
12 MHz guest clock and a 24-bit address, 16-bit data bus. Its normalized
transfers have a two-clock minimum (Ts and Tc), with optional extra Tc clocks
until the fabric responds. It does not model electrical pins or guarantee the
physical CPU's prefetch/execute overlap.

## Run the probe

From the repository root, with Verilator, GNU binutils for x86 and a C++ compiler:

```sh
make -C sources/misteross sim-fes-pc286
```

The test executes an original ROM starting at physical `FFFFF0h`, including
the far jump out of the reset alias, an odd-address word load and extra READY
waits. It checks all 6,000 iterations of a fixed delay, with the selected
scheduler's 8/4-clock taken/not-taken `LOOP` intervals after the first
iteration. The same guest drives the existing AT ISA, PIT and port B RTL.
It checks both a PIT-generated tone, on its own time base, and six edges made
by software toggling port `61h` bit 1 with the PIT gate off. The trace
`build/sim/fes-pc286/speaker.csv` under misteross records the reset and operand
bus completions, ISA strobes, instruction retirement and speaker edges on the
same clock axis. It uses no proprietary ROM, DOS image or game files.

## What must still be measured

The [earlier Ultima VI capture](../../../../docs/validation/2026-11-14-pc386-u6-u7-reference/summary.md#pitch-result)
found the 386 preset's two lute notes about 13% below the 12.5 MHz 86Box
reference, even though its CPU benchmark was faster. The lute uses software
delays and port `61h` transitions, so a correct PIT carrier or a matching
benchmark does not establish a correct lute pitch.

Next, name a physical 12 MHz AT-class machine and record its CPU part,
chipset, memory and ISA wait-state settings, and measured clock. Compare
fixed-work instruction and bus traces first, including warm prefetch,
taken branches, operand waits, DMA/refresh and byte I/O to port `61h`.
The [hardware-captured SingleStepTests corpus](https://github.com/SingleStepTests/80286)
covers useful no-wait real-mode cases on a Harris 286. It does not cover warm
prefetch, board wait states or interrupts. Use it alongside physical AT traces,
not as their replacement. Treat 86Box as a diagnostic comparison, not as the
cycle oracle.

The next machine slice needs the AT board's address/A20/reset and interrupt
paths and a BIOS/FreeDOS run on this actual CPU. Reuse AT devices where their
timing matches the chosen board. Measure the same Ultima VI save and lute keys
on the named reference and the eventual exact FES package, comparing the port
write and speaker edge intervals before comparing captured audio. Do not tune a
global throttle or PIT rate to one recording.

There is no FPGA fit, package, launcher route, game run or kit acceptance for
this slice. PC/XT, PC386 and Pentium behavior is unchanged.
