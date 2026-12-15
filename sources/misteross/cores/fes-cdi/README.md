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
- DA is up for the K active lines of tables 5-6 and 5-7 and no others. The
  data sheet says only that it is the vertical display active information.
- `clk` is the MCD212's CLK and the processor runs on the same clock. The
  processor has no instruction timing of its own.
- `reset` is the system reset. The MCD212's own RSTOUT and HALT, held for
  eight frames after RSTIN, are not modelled, and the processor's RESET
  instruction does not reach the MCD212.
- An interrupt acknowledge cycle is kept from the MCD212, so the watchdog
  does not end one that nothing answers.

Where the data sheet disagrees with itself:

- Section 3.6 and table 9-3 say DI1 set to 1 keeps IT1 from the INT pin.
  The text under table 9-7 says INT goes low "if the DI1 bit is set to 1".
  The first two are followed.
- Section 5.2 says FD and ST affect the display only without interlace;
  table 5-7 gives interlaced timings that vary with both. The table is
  followed.
- The PA bit's text names an "interlace field repeat mode" that table 5-3
  does not have. SM alone selects interlace here.

## Verification

`make sim-fes-cdi` runs two Verilator benches.

`mcd212` drives `cdi_mcd212` as the bus master and checks it against the data
sheet's tables: the four swapped accesses and the fifth; every row of the
address map; the five ROM delays; the DRAM bank map for both device types
and a bank that is not fitted; the line length, lines in a field and active
lines for four modes; DA and PA in the status register; interlace; the
watchdog off and on with its flag; the interrupt bits and both disables; and
byte accesses to the registers and during the swap.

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

Read and found not to settle the open points:

- Motorola application note AN492/D, *A video display board for CD-i
  development* (<http://www.icdia.co.uk/docs/an492d.pdf>,
  `6b8b6e10278c1caafafd0afe3fddef0d721d2ce65d43b231b49228803a21f095`). Its
  board gives the MCD212's interrupt a programmable level; it is not a
  player.
- Motorola, *Multimedia Device Data* (1995), the MCD212 technical summary
  (<https://bitsavers.org/components/motorola/_dataBooks/1995_Motorola_Multimedia_Device_Data.pdf>,
  `e7e95a6e49e0bd75bc115dba6e23d1f31e700a292abe7efd96596e584f4d1730`). Its
  CD-i example is Motorola's own chip set (MC68341, MCD221, an HC05), not a
  Philips player.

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
