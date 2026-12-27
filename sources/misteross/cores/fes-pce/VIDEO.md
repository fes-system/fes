<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# PC Engine and SuperGrafx video

The standalone [video top](rtl/pce_video.sv), [display controller](rtl/pce_vdc.sv)
and [bus test](sim/video_test.cpp) are original work released under the
[GNU GPL version 2](COPYING) or any later version. The two RTL files have
no board, CPU, PLL or vendor library dependencies.

## Selecting the VRAM implementation

By default each display controller has two synchronous read ports.
A board with a spare cycle per master tick can instead set
`SINGLE_READ_VRAM` to 1 on the console or the video top. This keeps
both 64 KiB banks and avoids duplicating the memory to serve a second
read. The DE25 adapter uses this option.

In that mode follow **every** cycle with `ce=1` by at least one rising
edge with `ce=0` and `sel=0`. CPU and DMA reads own the first cycle.
If a display read coincides with them, the VDC saves its address and
fetches the display word on the spare cycle. A simultaneous write and
display read use separate ports with old-data semantics. The test
suite exercises both implementations, including a CPU prefetch during
a tile fetch.

## Connecting the video top

Use one rising-edge clock and active-high synchronous reset. Drive `ce`
at 21.47727 MHz. It may stay high on a master-rate clock. Sample `de`,
`hsync`, `vsync` and `grb` on `pixel_ce`. Sync and active video are high
true. Color bits 8 to 0 are three bits each of green, red and blue.

Drive `sel` for one clock per CPU access, independently of `ce`. Supply
the byte address relative to physical address `$1FE000`, assert
`we` for writes, and sample combinational `rdata` before the edge for
reads. Assert `st_imm` only on ST0, ST1 and ST2 writes. Tie it low if
a bus adapter already handles their destination. Hold `sgx` stable while
running. The active-high `irq` connects to IRQ1.

| Offset | Function |
| --- | --- |
| `$000–$003` | VDC1 index and status, low and high data |
| `$008–$00F` | SuperGrafx priorities, two window positions and ST0–2 destination |
| `$010–$013` | SuperGrafx VDC2 |
| `$018–$01F` | SuperGrafx open bus, reads as `$FF` |
| `$400–$407` | VCE mode, palette address and 9-bit palette data |

The first 1 KiB repeats every four bytes on PC Engine and every 32 on
SuperGrafx, where each VDC repeats twice per group. The VCE repeats
every eight bytes. Reset leaves the contents of video and palette RAM
unspecified. Initialize both before enabling display.

## Rendering and interrupts

Each VDC has a synchronous 32K × 16 VRAM. One port handles CPU reads,
writes and copies. Writing MARR high prefetches the first word. Reading
VRR high fetches the next one. VWR high commits the latched low byte
and the high byte together. DMA uses two dot slots per word when the
display is blank or both layers are disabled. The SATB request takes
priority over an ongoing VRAM copy at vertical blank.

The other port fetches background map entries and planar patterns,
interleaved with sprite reads. The tile map wraps at 32, 64 or 128 columns
and 32 or 64 rows. A BYR write reloads the vertical scroll counter for
the following line. The sprite engine selects up to sixteen 16-dot cells
from 64 SAT entries, then paints the next line in reverse table order.
It handles 16- and 32-dot widths, 16-, 32- and 64-line heights, both
flips, transparent pen zero, priority and collisions with sprite zero.

The six interrupt enables gate which events set status. A status read
acknowledges that controller. Raster comparison counts the first active
line as 64. SATB completion is signalled four scanlines after the last
active line. In SuperGrafx mode the two IRQ outputs are ORed.

The VPC uses one priority nibble per window combination. Bits 0 and 1
enable VDC1 and VDC2. Bits 3 and 2 select how opaque pixels compete.
Modes 0 and 3 favor VDC1. Mode 1 also lets a VDC2 sprite cover VDC1
background. Mode 2 lets VDC2 background cover a VDC1 sprite. The
window comparisons use active X plus 64. These choices are testable
assumptions where published descriptions disagree.

## Validation and limits

Run `make test` from this directory. The video bench generates its own
tile maps, sprite patterns and colors, then checks the public bus and
the pixels of complete frames. It covers the three dot rates, 262 and
263 lines, scrolling across map edges, four-color background plane
selection, approximate monochrome, sprite clipping and overflow, DMA,
masked and acknowledged interrupts, VDC selection and all four priority
modes. Cases include continuous and alternate-clock enables.

The output is digital. Timing uses 1,365 master ticks per line with a
fixed sync pulse and a fresh dot divider at each line. HSW, HDS, HDW,
VSW, VDS and VDW place the active rectangle. HDE, VCR, unusual sync
modes, analog encoding, exact raster interrupt phase, slow sprite RAM
modes, mid-line register effects and hardware contention remain outside
the model. The CPU never waits for a VRAM slot, so BSY stays clear.
The tests establish behavior for generated data. Hardware comparison,
resource fit, timing and game compatibility remain open.

## Behavioral references

- [PCEdev memory map](https://pce.nesdev.org/wiki/CPU_memory_map) and
  [VCE pins](https://pce.nesdev.org/wiki/VCE_pinout) for bus decode and clocks.
- Emanuel Schleussinger's [VDC register and pattern notes](https://github.com/franckverrot/EmulationResources/blob/master/consoles/pc-engine/vdcdox.txt)
  and [Programmer sur PC-ENGINE](https://somanybits.com/docs/Programmer%20sur%20PC-ENGINE%20v0.9.pdf)
  for tile, sprite and DMA formats.
- [VDC hardware notes and timing discussion](https://forums.nesdev.org/viewtopic.php?start=30&t=14994)
  for mask behavior, scroll latching and SATB completion.
- [SuperGrafx hardware overview](https://nicole.express/2020/super-ultra-mega-tera-grafx.html)
  and [VPC priority observations](https://forums.nesdev.org/viewtopic.php?t=15436)
  for dual-controller composition and the mode-number ambiguity.
