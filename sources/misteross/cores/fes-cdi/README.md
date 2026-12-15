# Original FES CD-i machine

A CD-i player written from the parts' own documents. Nothing here is taken
from another CD-i core or from an emulator. It is simulation only: there is
no board top, no package and no recipe.

## What it is today

| Part | State |
| --- | --- |
| Processor | The first-party SCC68070 in `cores/fes-common/rtl/m68070` |
| MCD212, system half | `rtl/cdi_mcd212.sv`: the reset memory swap, the address decode, the two DRAM banks, the ROM's data acknowledge delay, the bus-error watchdog with its flag, the control and status registers, the interrupt equation, and the line and field counters behind the DA and PA status bits |
| MCD212, video half | **Not written.** The display registers are held and nothing reads them: no ICA or DCA, no pixel decoding, no planes, no cursor, no sync or picture outputs |
| Machine | `rtl/cdi_machine.sv` joins the two. The DRAM, the ROM and the system I/O devices are ports |
| CD drive and audio, the slave processor and pointing-device port, the clock and non-volatile RAM, digital video | **Not written** |

No Philips ROM has been run. None is in this repository and none was
downloaded. Running one is the test that matters, and it needs the rest of
the machine first.

## What is not known yet

No document read so far says which player board to build, what answers at
the MCD212's system I/O select, how a player decodes addresses above
`h800000`, or which processor interrupt the MCD212's INT pin drives. Until
one does:

- `cdi_machine` selects the MCD212 for every address below `h800000` and
  leaves everything above to its `ext_*` ports;
- `video_irq` is an output and is not connected to the processor.

Addresses for these parts can be found in emulator source. They are not used
here, because an emulator's map is not a document about the machine.

## Choices

The data sheet leaves these open. Each is a marked `CHOICE` in the RTL:

- Nothing is selected at `h500000`-`h7FFFFF`, which table 3-1 leaves out.
- The watchdog watches every cycle, selected or not, and ends one at the
  second line start after it began.
- Table 3-2 gives the ROM delay as "11 >= 12" clocks and so on. The
  acknowledge comes in the 12th, 4th, 6th, 8th or 10th clock of the request.
- The DRAM is acknowledged as soon as the memory outside answers. The
  16-clock system slots of figure 4-1 are not modelled, so nothing here has
  the real machine's memory timing.
- Only word accesses count toward the four of the memory swap.
- Write-only registers and unused status bits read zero.
- The line and field counters run from reset whether or not DE is set. The
  start-up sequence in section 3.2 waits on DA before it sets DE.
- An interlaced frame is a field of J lines and one of J + 1. The half lines
  of table 5-7 are not modelled. PA is zero without interlace.
- `clk` is the MCD212's CLK and the processor runs on the same clock. The
  processor has no instruction timing of its own.

## Verification

`make sim-fes-cdi` runs two Verilator benches.

`mcd212` drives `cdi_mcd212` as the bus master and checks it against the data
sheet's tables: the four swapped accesses and the fifth; every row of the
address map; the five ROM delays; the DRAM bank map for both device types
and a bank that is not fitted; the line length, lines in a field and active
lines for four modes; DA and PA in the status register; interlace; the
watchdog off and on with its flag; and the interrupt bits and both disables.

`machine` runs a program of this bench's own from the ROM: reset vectors
through the swap, all four DRAM quarters, an absent address ending in the
processor's bus-error exception with the flag set in the MCD212, and the
start-up sequence followed by polling DA.

These are host simulations. They establish no timing, area or hardware
behaviour, and no real software has run.

## Sources

Read for this, with SHA-256 of the copy read:

- Motorola, *MCD212 Video Decoder and System Controller*, revision 0, 87
  pages (<http://www.icdia.co.uk/docs/mcd212rev0.pdf>,
  `fac8b26b1830bd7899245c6f0bd56d2c42991ac80a3960578ff16dc7b1bb5947`).
  Sections 3, 4.1, 5.3 and 9.1; tables 3-1, 3-2, 4-1, 5-5, 5-6 and 9-2 to
  9-8 were read from the page images, not from extracted text.

Fetched from the same site and not yet used:

- *Technical Training Manual, Philips CDI910*
  (<http://www.icdia.co.uk/techdocs/tech_training_cdi910.pdf>,
  `71f98fcd453b5fbc4e48a662589e847a630e2e39875ca62896d890d56e3ff484`). It
  describes a board with two video system controllers, not an MCD212.
- *CDI 605 technical documentation*
  (<http://www.icdia.co.uk/techdocs/cdi605_techdoc.pdf>,
  `00f4b338945b426e68158dc0df650f4bbca34528ffd500b88cb81e83926a0d99`) and
  *CDI660/CDI670 technical documentation*
  (<http://www.icdia.co.uk/techdocs/cdi660_cdi670_techdoc.pdf>,
  `7ba23b025795e53c26a24af6d44cd8614e724d18ebdc23028ab6eee95ccf3553`).
- *Pointing devices* (<http://www.icdia.co.uk/docs/pointing_devices.pdf>,
  `660cf0d8cabfaf37236b2c11b1c522d07a0e39d60ee5a0abf0e55f96479c64ee`), the
  digital video extension note
  (<http://www.icdia.co.uk/docs/fmv_extension.pdf>,
  `2e24208dd5db8f6a99fa41925585cb930a3a75642eabd2115d3cad15b57aaa81`) and
  the M48T08 data sheet (<http://www.icdia.co.uk/docs/m48t08.pdf>,
  `fccd50a5c00109c94ff7e16fae896e9be96c729e54a23c7525379641e154b9aa`).

A web search summary quoted an emulator's memory map for a player. It was
not opened and nothing rests on it.
