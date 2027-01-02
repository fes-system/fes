# Original FES SCC68070 CPU

`fes_68070_cpu` is the processor of the Philips SCC68070: the 68000
instruction set with the 68070's own exception stack frames. It is original
RTL. It does not instantiate, translate or include FX68K or any other 68000
core. The Atari ST uses the separate, cycle-accurate [`m68000`](../m68000/README.md),
which has the original part's pins, timing and stack frames. This engine is
written for the [CD-i core](https://github.com/fes-system/fes-cdi/blob/main/cores/fes-cdi/README.md).

`fes_68070` is the whole part: that CPU with its on-chip side,
`fes_68070_onchip`, which holds the address decode, the interrupt control,
the timer (`fes_68070_timer`), the UART (`fes_68070_uart`) and the I²C
interface (`fes_68070_i2c`). See "On-chip
side" below for what is there and what is not.

## What it is today

| Area | State |
| --- | --- |
| Instruction set | Every 68000 instruction and addressing mode, including the encodings that must take the illegal-instruction, line-1010 and line-1111 vectors. MOVEC, MOVES, RTD and MOVE from CCR are illegal, as the data sheet's instruction list has none of them |
| Short stack frame | Four words: status register, program counter, format 0 with the vector offset (data sheet figures 14 and 15) |
| Long stack frame | Seventeen words for bus and address errors, format 15, with the special status word, MOVEM mask, write data, fault address, read data and instruction words where figure 14 puts them. The three "internal information" words are zero |
| RTE | Unstacks format 0 and format 15; any other format takes the format-error vector, 14 |
| Interrupts | One requested level in, an acknowledge cycle out, a vector number or an autovector request back. Level 7 is taken on its edge, and again by the level comparison if an instruction (RTE included) lowers the mask below 7 while it is still requested (M68000 User's Manual, 6.3.2) |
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
  and arbitration with other bus masters (BRN, BGN, BGACKN). TAS marks its
  read with `bus_lock`; inside the part that keeps the DMA controller off
  the bus until the write is done, and the machine must do the same for
  anything else that shares the bus.

## On-chip side

| Block | State |
| --- | --- |
| Decode | A supervisor access at `$80000000`-`$BFFFFFFF` goes to the on-chip registers; the same address in user state goes to the bus (data sheet table 9) |
| Interrupt control | LIR, PICR1 and PICR2. Every request becomes one level for the CPU. A pin's acknowledge goes to the bus; an on-chip source is answered here with autovector 56 + level. Requests at one level are served in the order of data sheet table 6 |
| Timer | T0 with its reload register; T1 and T2 in match, capture and event-counter modes; TSR cleared by writing 1 |
| UART | 7 or 8 bits, parity, one or two stop bits, the eight baud divisors, break, CTS control, the error flags, local loopback |
| I²C | A single master (`fes_68070_i2c`): START, repeated START, STOP, sending, receiving with or without acknowledge, the 31 clock divisors, the interrupt at the end of each byte, and waiting for a slave that holds SCL. **No slave mode, address recognition or arbitration**: AL, AAS and AD0 read zero. How a transfer is started comes from an application note for a related part, not from the 68070's data sheet; see below |
| DMA | Both channels (`fes_68070_dma`): single-address transfers on either, dual-address on channel 2 with an 8-bit or 16-bit device port, burst and cycle-steal requests, RDYN, DONEN both ways, count, device, bus-error and software-abort endings, the error codes, the interrupt. The controller is given the bus between two CPU cycles, channel 1 first, and the CPU waits. **No rerun of a cycle ended by BERRN with HALTN, and no other bus masters** |
| MMU | Not written. Its addresses read as reserved |

The timer, the UART and the I²C interface do not count `clk`. The machine
gives `timer_tick` (one in every 96 CPU clock periods of the part),
`uart_tick` (the UART clock: a quarter of the crystal frequency, or XCKI)
and `i2c_tick` (a quarter of the crystal frequency). A UART bit is the
divisor of data sheet table 59 in ticks.

The data sheet leaves these open. Each is one marked `CHOICE` in the RTL:

- A reserved on-chip address is acknowledged, reads zero and ignores writes.
- An interrupt request is latched when its peripheral raises it, and cleared
  by its PIR bit or by the acknowledge that serves it. INT1N and INT2N latch
  on a falling edge.
- The timer's registers are zero after reset. A period is `$10000` less the
  reload value, in ticks. A match is taken when T0 arrives at the value.
- Table 62 prints `00` as "enable" and `01` as "disable" for the UART's
  transmitter and receiver. That is not followed: `01` enables, `10`
  disables and `00` changes nothing, as on the SCN2681, and both are
  disabled after reset. CD-i system ROMs write `$05` to UCR and then wait
  for TXRDY, and write `$2A`, `$3A` and `$4A` to stop both sides; with the
  table as printed the first of those never ends. The two reset commands
  also disable their side.
- The UART's receiver requests an interrupt when RXRDY sets, the
  transmitter when TXRDY sets. So the transmitter asks when it is
  enabled, and again each time a character leaves the holding register.
- Auto echo and remote loopback both send RXD straight to TXD.

### How the I²C interface is driven

The 68070 data sheets (April 1993, and the November 1985 PCB68070
development data) give every I²C register bit and say nothing of how
software starts or stops a transfer. Philips application note AN168 says it
for the serial interface of the PCF84Cxx and PCD33xx microcontrollers, which
has the same eight status bits. That the 68070 has the same interface is an
inference, on two grounds: the 1985 publication says the 68070's I²C
"interfaces directly with" the 84CXX family, and every divisor in AN168's
clock table is half of the 68070's (39, 45, 51 ... against 78, 90, 102 ...),
the 68070 printing its divisors against half the crystal frequency.

From AN168, moved to the 68070's registers (ESO and ACK are in ICR here, and
the 68070 documents no bit counter):

- writing ISR with MST, TRX and BB as ones makes a START and sends IDR;
- writing ISR with MST one and BB zero makes a STOP;
- a write to IDR sends it; a read of IDR as receiver gives the byte held and
  receives the next;
- PIN goes to zero when a byte and its acknowledge are done.

The last byte a master reads is refused by clearing ICR's ACK first, as data
sheet table 52 describes that bit; AN168 does it with the bit counter the
68070 does not have.

Neither document settles these, each a marked `CHOICE` in the RTL: TRX clears
itself after an address byte whose low bit is one; writing ISR with MST zero
while holding the bus releases nothing, which is how AN168's figure 7
prepares a repeated START; writes to ISR's low four bits do nothing, nor
does a zero written to PIN, or a STOP asked for when the bus is not held. A
one written to PIN sets it, which AN168 states. ICR's SEL is a slave-mode
flag and reads zero.

Table 54 of the 1993 data sheet prints divisor 996 for code 10000. 966 is
used: the 1985 data sheet prints 966, AN168 prints 483, and 966 keeps the
steps of 192 that run from 774 to 1542. The 1993 table's two frequency
columns disagree with each other on this row (10.175 kHz fits 966, 15.060
fits 996).

### The DMA controller

On the transaction bus a single-address transfer is one memory cycle with
`bus_dma` and `ack1` or `ack2` up. A device that sends puts its operand on
`dma_wdata`; a device that receives takes `bus_rdata` when `dtc` is up.
`done_low` is up through the cycle that moves the last operand of the count,
and `done_n` low in a single-address cycle ends the operation after that
operand. A dual-address transfer is a read and a write (or three cycles for a
word through an 8-bit device port), with no acknowledge to a device.

The data sheet leaves these open, or says two things. Each is a marked
`CHOICE` in the RTL:

- A DMA cycle carries the function code of supervisor data. The data sheet
  gives none.
- The transfer counter is 16 bits, as section 8.5.12 says, though table 29
  marks its high byte a dummy register. A count written as zero is 65536.
- SCR2's counter controls are held, as tables 38 and 39 say, though table
  29 marks SCR a dummy. SCR1 reads `$04`: its counter always counts up.
- MACH and DACH read zero; only 24 bits of each counter exist.
- Starting a channel whose status register is not clear sets ERR and COC
  with the timing-error code, and stops the channel if it was active.
- Software abort of a channel that is not active does nothing.
- The interrupt is requested for as long as COC and INE are both set. The
  channels have no pending-interrupt reset bit as the other on-chip sources
  do, so a handler takes the request away by clearing COC.
- Channel 1 is single-address whatever its device type. Channel 2 is
  dual-address for type 00 and single-address otherwise. Operand size
  follows OS0 alone.
- A dual-address operand waits for REQ2N like any other, and ignores RDYN
  (which the data sheet states) and DONEN. A word to or from an 8-bit device
  goes high byte first, and the device address then steps by two a byte.
- The acknowledge is raised at the start of a single-address cycle, as the
  data sheet says. RDYN then holds the bus request off until it is seen,
  and is not looked at after that: a request on this bus cannot be
  stretched once made.
- A counter steps after each cycle that ends without error, so after a bus
  error it holds the address that failed.

The data sheet calls the controller a subset of the 68430, 68440 and 68450.
Their data sheets, and the DMA pages of the 1985 PCB68070 data sheet, were
not read for this; they are where these choices could be checked.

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

`fes_68070` adds `bus_dma`: the cycle is the DMA controller's, the CPU is
waiting, and `bus_addr` is the channel's 24-bit counter.

`boundary`, `fault`, `halted` and `stopped` are for observation.

## Verification

From `sources/misteross`:

```sh
make sim-fes-m68070
python3 scripts/sim_fes_m68070.py --case lockstep --download
```

`cpu` and `part` are the cases in CI. `cpu` runs directed programs on the
CPU alone, with expected results worked out by hand. It covers:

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
  7 taken once per edge while the mask stays at 7, taken again when the mask
  is lowered with it still held, and waking a STOP.

`part` runs programs on `fes_68070` that leave what they saw in memory:

- a timer overflow at level 3 through autovector 59, its period, and TSR
  cleared by writing 1;
- a pin and the timer at one level, the pin served first and on the bus;
- T1 and T2 in match, capture and event-counter modes;
- the same address reaching the bus in user state and the reload register
  in supervisor state;
- a character through the UART in local loopback in every framing (7 or 8
  bits; no, odd or even parity; one or two stop bits), a frame read off TXD
  at 4096 ticks a bit, a frame sent to RXD raising the receiver's
  interrupt, a parity error and its reset command, and the transmitter's
  interrupt;
- the RESET instruction clearing the on-chip registers;
- the bits the data sheet fixes in UMR, UCSR, UCR, USR, ICCR, LIR and PICR2;
- I²C against a slave in the bench written from the bus definition: a
  write, a read with a repeated START whose last byte is not acknowledged,
  an address nobody answers, the SCL period at divisor 78, and the
  interrupt;
- the DMA controller against devices in the bench: the fixed register bits
  and the null register; a burst of words into memory held off by RDYN,
  with DONE on the last and the interrupt; cycle-steal bytes out of memory
  on channel 2, with the address stepping and held; a device ending the
  operation with DONEN; channel 1 before channel 2; a bus error on either
  side with its code and the counters at the failure; software abort and a
  start with the status set; dual-address copies with a 16-bit device port
  and both ways through an 8-bit one; a device that gives RDYN only after
  its acknowledge;
- a CPU loop of additions and TAS with channel 1 stealing cycles at seven
  request spacings and zero to two wait states: the CPU's result is
  unchanged, every stolen word is in memory, no cycle falls inside a TAS,
  and no bus request changes while it waits. The TAS check fails when the
  lock is taken out of the arbitration;
- INT1N at level 7 served once for each falling edge.

Not tested: break, framing and overrun errors, CTS control, auto echo and
remote loopback, INT2N, I²C clock stretching and the I²C divisors other
than the first. For DMA: the order of a DMA interrupt against another
source at the same level, a count of zero, the reserved device types and
operand sizes, and cycle-steal requests on a dual-address transfer. No
choice listed under "On-chip side" has been checked against a real part or
against software written for one, one by one. As a whole, the part compiles in
Quartus Pro and runs CD-i discs on a DE25-Nano in the CD-i build.

`lockstep` runs random instruction streams and compares the registers, both
stack pointers, the status register and every written byte after each
instruction with [Musashi](https://github.com/kstenerud/Musashi) (MIT), an
independent instruction-level emulator. `scripts/fes_68070_oracle.py` clones
the pinned revision into the ignored build directory and compiles it; nothing
of it is in this repository, and it is fetched only with `--download`.

The last run, on 2026-12-25, compared 3,837,018 instructions over 12,000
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
  status word, the vector table, the instruction list, and sections 5.11,
  5.12 and 9 to 12 for the on-chip side. It is the
  `scc68070_apr93.pdf` in <http://www.icdia.co.uk/docs/scc68070.zip>
  (archive SHA-256
  `d75ac767121f9a8890d220afba420530de3aa9961c28452e2e4de672a4daf8b8`, PDF
  `71fbb838b265693bd2b8374fdc73e25c88827f90c7c24c439862bd2990bc57ff`). The
  index that hosts it warns that these documents contain inaccuracies.
- Motorola, *M68000 Family Programmer's Reference Manual* (M68000PRM):
  instruction encodings and results.

- Philips Semiconductors, *Introducing the 68070* with the PCB68070
  development data of November 1985
  (<https://frank.pocnet.net/other/sos/Philips_68070.pdf>, SHA-256
  `ab8753214e4144fa9f6d720a8e47b183667b3dd814d72c59c415d4a1483f5bed`): the
  I²C clock table and the statement about the 84CXX family.
- Philips Semiconductors application note AN168, *The I²C serial bus:
  theory and practical consideration using Philips low-voltage PCF84Cxx and
  PCD33xx µC families*, December 1988, revised December 1993
  (<http://web.archive.org/web/20260613123311/https://www.b-kainka.de/Daten/Mikros/I2C.pdf>,
  SHA-256 `f65eccd899703a614b7af4bbaad94ade0dc8598e7774913a6466801b3a349147`):
  how a transfer is started, moved and stopped. It is about another part.

Not read: the *SCC68070 User Manual* (1991), whose contents list sections
on I²C start and stop conditions and which would settle the choices above;
no copy was found. A PCA84C data sheet was found but its PDF is encrypted.

A search result summarised a Mitsubishi data sheet as starting a transfer
the same way. It was not read and nothing rests on it.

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
