<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# PC Engine / TurboGrafx-16, SuperGrafx and CD

This directory contains a standalone SystemVerilog console and an optional
DE25 adapter. It is development hardware. It has no catalog entry. Simulation
checks exercise individual chips and small programs. They do not establish
game compatibility, System Card boot, physical timing or kit acceptance.

## Reusing the parts

The original RTL, build files, tests and documentation here are free software
under **GPL-2.0-or-later**. You may redistribute and modify them under the
[GNU General Public License version 2](COPYING) or any later version, including
[version 3](COPYING.GPL3), without warranty. Keep the notices and supply
corresponding source when distributing compiled versions. The FES shell and its
diagnostic are separate GPL-3.0-or-later inputs. Use GPLv3 for the combined
FES build. No vendor library, ROM, BIOS, disc, game, third-party CPU RTL,
copied MiSTer console logic or precomputed palette is included here.

For a board-independent build, take this directory and run the following
with GNU Make, a C++17 compiler, Verilator 5 and Yosys with ABC.

```sh
make test
make synth
```

The tests generate their own transactions and program bytes. Synthesis writes
`.build/pce_console.json` with six-input LUTs, flip-flops and inferred
memories. Set `BUILD=/absolute/path` for another output directory. The netlist
still requires a target memory mapper, placement and routing.

| Module | Interface and coverage |
| --- | --- |
| [pce_cpu](CPU.md) | HuC6280, 21-bit physical bus and optional SingleStepTests replay |
| [pce_video and pce_vdc](VIDEO.md) | Dual HuC6270 controllers, HuC6202 priority and HuC6260 palette |
| [pce_psg](rtl/pce_psg.sv) | Six 32-step wavetables, direct DAC, noise, stereo attenuation and LFO |
| [pce_cd and pce_adpcm](CD.md) | Sector handshake, commands, stereo CD audio and ADPCM |
| [pce_console](rtl/pce_console.sv) | Memory map, clocks, timer, IRQ, two-button pad and backup memory |
| [pce_cart](rtl/pce_cart.sv) and [pce_iso](rtl/pce_iso.sv) | Optional 64-bit DDR cartridge and 512-byte block adapters |

## Connecting a system

Use the seven files in `PCE` in the Makefile. All state uses the rising
edge of `clk`. Assert synchronous `reset` for at least one edge. Supply
`ce` at 21.47727 MHz. The DE25 adapter uses every other clock
and sets `SINGLE_READ_VRAM=1` to share a VRAM port. Leave the parameter
at its default of 0 for consecutive master ticks. Keep
`sgx`, `usa`, `cd` and the ROM size stable while running. The ROM request
uses a byte address. Supply the selected byte while `rom_ready` is high,
or leave ready low until available. A miss stalls the CPU. Video and sound
continue running. The console adds one CPU wait cycle on video accesses.

Supply a headerless, normalized image. Supported address maps are powers of
two from 8 KiB through 1 MiB, split 384/768 KiB and banked 2.5 MiB. On CD,
supply a user-owned System Card as ROM. The core provides 64 KiB CD RAM and
192 KiB extra System Card RAM. Load the track table after reset as in
[CD.md](CD.md). The optional ISO adapter serves one data track only.

Drive the pad bits high for pressed buttons. In ascending order they are I,
II, Select, Run, Up, Right, Down and Left. While reset is high, write 2 KiB
backup RAM with `save_we`, `save_addr` and `save_in`, or read it through
`save_out` with one clock of latency. Watch `save_written` while running.
The caller owns persistence and initial formatting.

Sample native GGG RRR BBB on `pixel_ce` while `de` is high. Sync is active
high. Sound is signed 16-bit stereo. A standalone PSG takes a 3.579545 MHz
tick and register offsets 0 to 9. Channel gain uses nominal 1.5 dB steps
with 320 units of peak gain per sample code. This is a digital approximation.
Noise, LFO, analog balance, mapper variants and peripheral timing still need
comparison to hardware. There is no Arcade Card, multitap or six-button pad.

## FES development build

In a FES checkout, run `make sim-fes-pce` from `sources/misteross`.
From this directory use `make diagnostic shell-test` with cc65 installed.
The first test boots the original FES HuCard diagnostic and verifies colour,
sound and backup memory. The second drives the FES shell's real `hps_io`
with a simulated DDR port and an externally supplied clock. It replaces
the cartridge with a synthetic System Card in SuperGrafx mode, mounts
an ISO, serves four blocks over the host bus and checks the guest's
readback through the backup RAM port. The PLL model in
`sim/shell_top.sv` is test-only. `make check-fes` runs the existing licence
gate, shell inspection and frequency plan. [The record](fes/licenses.json)
is generated with `python3 ../../scripts/port_licenses.py scan --tree . --project PCE`.

The [DE25 adapter](PCE.sv) accepts a HuCard or System Card in slot 0 and
SuperGrafx in slot 1. It uses the shell's HPS DDR window and a one-track
ISO slot. Load the card first and then mount the ISO. Replacing a loaded
card detaches the old disc. A region or SuperGrafx mode change resets the
console. Downloads clear backup RAM. Soft resets preserve it.
It does not yet export saves or implement the FES mixed-disc transport.
The adapter runs its fixed PLL directly from the board clock from power-up.
It depends on the FES shell holding RESET until the host asserts RUN and
the DDR window is granted. A three-stage synchronizer brings that request
into the console clock domain. For a diagnostic
fit use the [DE25 shell workflow](../../boards/de25nano/mister_shell/README.md#building)
from a clean commit, with `--port cores/fes-pce --core-id mister.pce`.
This generates no signed or sealed package.

## Sources and scope

The [memory map](https://pce.nesdev.org/wiki/CPU_memory_map),
[controller notes](https://raw.githubusercontent.com/asterick/TurboSharp/master/Text/pcetech.txt)
and [sound register reference](https://github.com/drhelius/Geargrafx/blob/main/skills/geargrafx-debugging/references/huc6280_psg.md)
describe hardware behaviour. The chip guides above record their references
and test boundaries. These parts were written for this project after an
upstream licence audit. There is no claim of formal clean-room certification.
The FES shell, optional test vectors and cc65 diagnostic are outside this
directory and unnecessary for the standalone build.
