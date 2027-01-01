# FES SH-4 RTL

The single-issue SH-4 targets the DE25-Nano's Agilex 5. Fetch and operand
read can overlap the execution and retirement of older instructions.
Eligible warm register operations retire on consecutive clocks. Forwarding
covers both destinations of a post-increment load. Exceptions, changes of
register bank and control hazards serialize the affected operations.
When a delayed branch consumes its slot at retirement, fetch can look up
the branch destination while the slot executes. This requires an aligned
target in the same direct, cacheable region and excludes RTE. The slot
still retires first, and a store or exception can discard the lookup.

The banked integer register file uses two synchronous read/write ports,
with operand reads in decode and writes at retirement. Destination writes
win if both writers select the same register. Three mirrored registers
provide the direct R0 and R15 taps, and initialize with the RAM at power-up.
Warm reset retains their contents. The storage requests M20K inference.

The 8 KiB direct-mapped instruction cache uses 256 lines of 32 bytes. Its data
and tags use synchronous M20K RAM. The DE25 build stores validity and
an eight-bit generation in a dual-port RAM. A global invalidation advances
the generation and clears a row before that generation can recur. The
ordinary simulation also supports the 16-bank valid-bit implementation.
`make icache-validity-test` tests the DE25 memory directly using a model
that changes the read data on write collisions. It checks same-index
snoops, immediate replacements and all 256 lines across three wraps.

A miss fills one line with eight ordered 32-bit words. Data accesses take
priority between requests. Fetch redirects discard the prefetched instruction
and drain any abandoned read through its terminal reply. External
writes accepted from the CPU, including copy-back write-backs, discard the
prefetched instruction and invalidate the corresponding cache index.
Software generating code in copy-back memory must first write back the data. P2 and
P4 instruction reads bypass the cache and issue only when the CPU needs the
instruction.

The 16 KiB direct-mapped data cache uses 512 lines of 32 bytes with synchronous
M20K data and tags and separate valid and dirty bits. A 32-entry presence RAM
records which lines contain current metadata. Reset and CCR.OCI clear only its
group-live mask. The first update of an invalidated group starts with all its
other lines absent. The cache reads the word, tag and metadata during address
translation. Only the next request can use that lookup. A dependent chain of
warm direct MOV.L loads can retire one load every two clocks. For sequential
MOV.L and FMOV loads, a prepared address within the current line can supply
one word per clock. Crossing a line requires a new lookup. Loads allocate on a miss.
Write-through stores update resident bytes on a hit and write to the external
bus without allocating on a miss. Copy-back stores allocate a line, update the
selected bytes and mark it dirty. A dirty victim writes all eight words to its
original address before the replacement refill. P2 and P4 bypass the cache.
An uncached alias access preserves dirty data by writing back the matching
line first. TAS.B also purges a matching clean line before the locked read.

The P4 CCR at `0xff00001c` controls cache enables, P1 copy-back mode, and
write-through for direct P0/P3 accesses. For translated pages, PTEL.WT
selects the write mode. CCR.ICI invalidates the instruction cache and CCR.OCI
discards the operand cache's valid and dirty state. Both command bits read as
zero. The core resets with caches disabled. The diagnostic sets its reset
parameter to enable both caches in write-through mode for its SRAM tests.
Data traffic, cache write-backs and instruction refills share the registered
single-outstanding bus. Where the external board enables `STREAM_WRAM_REFILL`,
a cacheable instruction or operand miss in physical work RAM requests the
aligned 32-byte line once.
The bus and its arbiter retain their owner through the terminal reply,
and the cache collects the returned words into its existing M20K line.
On DE25 a wide operand reply delivers four consecutive words in two
pairs, one pair on each CPU clock. Instruction fetch retains its ordered
single-word interface. An early terminal reply falls back to scalar
requests for the remaining words.

The in-order CPU holds one address and write payload through the bus
grant. An unlocked work RAM line can take the bridge's early path.
Eligible dirty victims and gathered store queues carry all eight words
on the same request. The first seven words share one instruction-cache
index, so four clocks cover three pairs and one word. Fetch stays fenced
through stalls. The final invalidation and retirement of the write
require the bus acknowledgment. Uncached alias writebacks, maintenance
operations and locked accesses keep their individual transfers.

OCBI discards a matching line, OCBWB writes a dirty line back and leaves it
resident, and OCBP writes back and invalidates. OCBI checks store permission,
while OCBWB and OCBP check load permission. MOVCA.L allocates a copy-back line
without a fill read. It initializes the other words to zero on allocation.
Software must treat those words as undefined, as on SH-4 hardware.

The MMU adds a fully associative 64-entry unified TLB and a four-entry
instruction TLB. Instruction misses search the UTLB and fill the ITLB using
the SH-4 LRUI state. Operand translations use the UTLB. The lookup pipeline
registers the match vector and reduces it in eight banks. Entries support
1 KiB, 4 KiB, 64 KiB and 1 MiB pages, ASID and shared-page matching, supervisor
single-virtual mode, permissions, the dirty bit and cacheability.

Longword accesses to the P4 control registers at `0xff000000` through
`0xff000010` and `0xff000034` expose PTEH, PTEL, TTB, TEA, MMUCR and PTEA.
`LDTLB` installs an entry at MMUCR.URC and MMUCR.TI clears both TLBs. P0/U0
and P3 translate when MMUCR.AT is set. The caches use virtual indexes,
physical tags, and the entry's C bit. Translated instruction lookups wait for the
architectural fetch PC to avoid speculative TLB changes. Direct-address
fetches still overlap execution.

Privileged longword accesses can read and write the ITLB address and data
arrays at `0xf2000000` and `0xf3000000`, and the UTLB arrays at
`0xf6000000` and `0xf7000000`. Data array 2 starts at `0xf3800000` or
`0xf7800000` and holds the page's SA and TC bits. LDTLB saves PTEA in the
entry, and an ITLB refill copies those bits with the mapping. An associative
UTLB address write uses PTEH.ASID and the supplied VPN, updates the matching
valid and dirty bits, and updates any matching ITLB entry. A multiple-hit
exception prevents the update. Indexed accesses and associative writes use
the translation pipeline's match and reduction stages.

The [Renesas SH-4 software manual](https://www.renesas.com/en/document/mas/sh-4-software-manual?r=1055166)
defines instruction encodings and behavior. The implemented slice includes:

- Register and immediate MOV and ADD, SUB, ADDC, SUBC, AND, OR, XOR, NOT, TST,
  integer compares, shifts and rotates, T-bit and S-bit access, extensions,
  SWAP, XTRCT, DT, and the DIV0U/DIV0S/DIV1 division steps.
- MUL.L, MULS.W, MULU.W, DMULS.L and DMULU.L, with pipelined partial products.
  MAC.W and MAC.L share the multiplier and use separate translated operand
  reads. Both postincrements and the accumulator update retire together.
  CLRMAC and register and stack transfers expose MACH and MACL.
- Byte, word, and longword MOV through a register, including predecrement
  stores and postincrement loads, base-plus-displacement forms, PC-relative
  literal loads, indexed and GBR-relative forms, and MOVA.
- TST.B, AND.B, XOR.B and OR.B with GBR-relative byte addressing, and
  TAS.B with a locked byte read and write. TAS.B checks store permission
  and the dirty bit before touching memory, then uses the uncached path.
- BT, BF, BT/S, BF/S, BRA, BSR, BRAF, BSRF, JMP, JSR, RTS, and NOP. The branch decision and
  target are captured before the delay slot executes.
- LDTLB, TRAPA, RTE, SLEEP, and register and stack forms of LDC/STC for SR,
  GBR, VBR, SSR, SPC, DBR and the inactive R0–R7 bank. STC also reads and
  stacks SGR. STS/LDS support PR register and stack transfers.

## Cache index and RAM modes

CCR.IIX substitutes effective-address bit 25 for bit 12 of the
instruction cache index. CCR.OIX substitutes bit 25 for bit 13 of the
operand cache index. Both modes retain physical tags. The P4 cache
arrays address raw cache entries in either mode.

With CCR.ORA and CCR.OCE set, operand cache entries 128–255 and 384–511
become two 4 KiB RAM banks. Data accesses at `0x7c000000–0x7fffffff`
use those banks without translation or external bus activity. Bank
selection uses effective-address bit 13 in normal index mode and bit
25 in OC index mode. Bits 11–0 select a byte within the bank. Normal
cache accesses use the remaining 8 KiB. Byte enables apply to RAM
writes, and an aligned paired transfer reads or writes both words in
the bank. Instruction fetches from this range raise an address error
while RAM mode is enabled.

## Cache arrays

Privileged longword accesses can read and write instruction cache tags
and words at `0xf0000000` and `0xf1000000`, and operand cache tags and
words at `0xf4000000` and `0xf5000000`. Indexed tag writes set the physical
tag and valid bit, plus the dirty bit for the operand cache. An operand
retag writes back a valid dirty victim before replacing the tag.
Associative writes leave a mismatched or invalid line alone. With
translation enabled they compare the supplied virtual tag through the
ITLB for instructions or UTLB for operands. Translation misses leave
the line intact. Software is responsible for maintaining coherence
between distinct virtual indexes that alias the same physical address.

## Floating-point execution

FPSCR selects the FR and XF banks, controls pair size for FMOV, and holds
the architectural mode and exception fields. The transfer path supports
FPUL and FPSCR register and stack moves, the FPUL/FR moves FLDS and FSTS,
FRCHG, FSCHG, FLDI0, FLDI1, FABS and FNEG, and all single and paired FMOV
addressing forms. A paired memory transfer uses two ordered longwords
through the normal operand path. It checks eight-byte alignment and
translation before touching memory and retires its destination or
address update after both words complete. The lower address holds the even-numbered FR or XF and the next address
holds the odd-numbered register.

The SR.FD gate distinguishes a general FPU-disable exception (0x800)
from a delay-slot FPU-disable exception (0x820). The handler may clear FD
in SSR and use RTE to retry.

Scalar arithmetic shares the register file's read port across decode and
execute. FMAC reads FRm at decode and FR0 at execute. As the multiplier
accepts those operands, the CPU captures the old FRn for classification
on the following cycle. Register moves and sign changes prepare their
result at execute. Only commit updates the scalar destination.

The CPU captures exception causes alongside each completed result. With
all FPSCR enables clear, scalar arithmetic and FSCA proceed directly to
commit unless the unit reports an unimplemented operation (cause E).
Commit updates FPSCR cause and sticky flags with the scalar result.
Enabled exceptions and vector operations use a registered trap check.
A trap publishes the flags without writing the destination. FTRV merges
the causes of both row pairs before authorizing any vector write.

FADD, FSUB, FMUL, FDIV, and FSQRT share classification, rounding, and
result packing for single and double precision. Classification registers
the exponent and significand comparisons before selecting the add/subtract
alignment operands. Division reuses the significand comparison for its
initial quotient scaling. FMUL forms diagonals of registered 18-bit DSP
partial products during exponent setup. A single-precision significand
has 29 trailing zeros in this datapath. The product therefore has 58
trailing zeros. FMUL and FMAC can start at column 3 with the carry from
the middle partial product and still retain all 48 product bits. Double
precision uses the full column sequence.

Alignment shifts by eight bits per clock while folding discarded bits
into sticky. The final alignment clock captures the remaining zero to
seven bits of shift for addition or rounding.
FDIV and FSQRT use a restoring digit step with a registered trial
subtraction. Single precision generates 26 quotient or root bits, and
double precision generates 55, followed by a sticky bit from the remainder.

FCMP/EQ and FCMP/GT write SR.T. FLOAT converts a signed integer in FPUL
to the selected floating-point precision. FTRC truncates to a signed
integer in FPUL. FCNVSD widens a single-precision value in FPUL into a
double register, and FCNVDS rounds a double into a single in FPUL.
These instructions share the arithmetic unit's classification and, where
needed, rounding. FTRC shifts the 32 potentially integral bits in separate
coarse and fine stages before applying sign and saturation.

FMAC uses the single-precision multiply datapath, aligns the full product
with the old FRn value, and rounds once after addition. Product capture also
registers the significand comparison in two slices, before the alignment
stage selects the larger operand. FIPR uses one four-term dot-product
head, and FTRV runs two heads in parallel. The two heads share a terminal
normalization and rounding unit, so overlapping finite results finish in
sequence. Each head retains 28 significand
bits per product and aligns the products to 30 bits before summing them. The four
terms overlap through the coarse shift, fine shift and rounding stages before
the accumulator accepts them in order. The CPU reads the next operand
pair while the preceding term is in flight. The DSP product starts from
registered operands during classification. Nonfinite and zero terms bypass
that product. Normal significands can
only require a one-bit product shift, which the product capture stage
handles directly. The same multiplier and iterative path still handle
denormals.
FIPR writes the last lane of its destination vector. FTRV reads two XF matrix
rows at a time through the paired FPR read port. Each engine accepts its term
independently, and the CPU retains either row result if it finishes ahead of
its peer. FTRV buffers all four output lanes and combines their causes before
checking FPSCR and committing results. The vector operations report inexact
because they use finite-width intermediate results.

FSRRA computes two bits per clock in its narrow restoring loop. Each
iteration tests digits 1, 2 and 3 in parallel and takes the largest one
that leaves a nonnegative remainder, or zero if none fits. It computes
30 root bits in 15 iterations and 26 reciprocal bits in 13 iterations,
then rounds once. The wider loop for FSQRT and FDIV is unchanged.
FSCA uses the low 16 bits of FPUL as a fraction of a revolution. It
interpolates one quarter-wave table for both sine and cosine and commits
the register pair together. The high 27 bits of each ROM word hold
the sample rounded from `2^26 * sin(pi * i / 2048)`. The low 17 bits hold
the difference to the next rounded sample. A phase-dependent quadratic correction accounts for the curvature between samples before the final binary32 rounding.

The arithmetic supports nearest-even and toward-zero rounding, FPSCR
denormal handling, and the SH-4 NaN encodings. An arithmetic exception
updates FPSCR cause and sticky flags and enters VBR + 0x100 with EXPEVT
0x120 before changing the destination. The SH-4's O/U/I
software-completion traps also apply to normal operands with an exact
result. FSQRT and FLOAT use the inexact enable for this behavior.
FMAC, FIPR, and FTRV check the O/U/I enables for all operands. FTRV
also checks the invalid-operation enable. FSCA reports inexact for
every input. FSRRA reports inexact for positive normal inputs.

## Prefetch and store queues

Outside the queue window, PREF fills a cacheable 32-byte operand line. It
ignores disabled or uncached accesses and suppressed translation faults
leave TEA and PTEH unchanged.

A direct P1 PREF can retire during the fill when the instruction cache
already holds the next sequential FTRV. The operand cache must have
finished any dirty writeback and be requesting a read. Only that FTRV
can issue before the fill finishes. Even an interrupt handler waits for
the operand cache to return to idle before issuing its first instruction.
This overlap excludes delay slots, enabled address translation or break
comparisons, disabled floating point, double precision and enabled FP
exceptions.

Aligned longword stores to `0xe0000000` through `0xe3ffffff` populate the
two 32-byte store queues. The address selects a queue at bit 5 and a word
at bits 4–2. PREF in that window publishes the selected queue to one
aligned external line. With translation disabled, QACR0 and QACR1 at
`0xff000038` and `0xff00003c` supply the destination's upper address bits.
With translation enabled, the UTLB supplies the destination and checks
store permission for a queue write and read permission for queue PREF.
MMUCR.SQMD can restrict queue access to supervisor mode.

With posted TA transfers enabled, the SH7091 reserves the selected queue
on the first grant for `0x10000000` or `0x12000000`. PREF can retire then.
The bus reads the other seven words from the reserved half, blocking writes
to that half while allowing the other queue to fill. The downstream stage
holds up to 64 complete packets. Only word seven publishes a packet.
Ordered device accesses wait for the drain. A watchdog abort discards the
partial tail and leaves committed packets in order. Other destinations
keep their final acknowledgement, including the write response for a
combined WRAM store.

The shared-bus interface marks the eight ordered longword writes with
`mem_sq`, sampled with an accepted request. No CPU instruction read
interleaves the marked writes. An adapter can use the marker and beat
address to assemble a native 32-byte transaction. Software must initialize
the queue contents before publishing them.

## On-chip register aliases

Uncached TLB mappings into physical addresses `0x1f000000–0x1fffffff`
reach the corresponding control register addresses in P4. The read-only SH7091
processor version register at `0xff000030` returns `0x040205c1` through either
path. The TLB
controls access to the mapped page, including user-mode access.
The alias and direct P4 paths share the CCR, QACR, event and MMU
registers. Other mapped control-register requests reach the bus at
their canonical P4 addresses. An invalid alias access records its
original virtual address in TEA.

## Exception entry and return

TLB misses enter at VBR + 0x400. Address errors, illegal instructions, TLB
protection and initial-write exceptions, and TRAPA enter at VBR + 0x100. Entry
saves SR, the restart PC and R15 in SSR, SPC and SGR, sets SR.MD, SR.RB and
SR.BL, and records EXPEVT. Delay-slot faults save the branch PC for replay.
TRAPA saves the next PC and makes its immediate available through TRA. The
longword P4 registers are TRA at `0xff000020` and EXPEVT at `0xff000024`.
Acceptance records the event and selects the vector. The existing exception
redirect stage saves the context as it redirects the PC, with no added
instruction or exception cycles.

Privileged SR.RB selects the second bank of R0–R7. RTE restores SR from SSR
and jumps to SPC after executing its delay slot. The slot is fetched with
the original privilege and executes with the restored SR and register bank.
The guest TLB handler can read TEA and PTEH, load PTEL, execute LDTLB, then
return and retry the faulting access.

Maskable interrupts enter at VBR + 0x600 between instructions. A request
must exceed SR.IMASK. SR.BL masks requests during execution. Sleep and
standby can accept a wake interrupt with SR.BL set. Interrupt entry saves the next
PC in SPC, saves SR and R15 in SSR and SGR, switches to the privileged register
bank, and exposes the event in INTEVT at P4 address `0xff000028`. Delayed
branches retire their slots before interrupts can enter. NMI latches a rising
edge, takes priority over the maskable request, and uses event code 0x1c0.
SLEEP suspends instruction issue until an eligible interrupt arrives.

The interrupt controller presents a synchronous selected priority
in `irq_level` and event code in `irq_event` until the CPU pulses `irq_ack`.
Level zero means idle. The synchronous `nmi` input is edge-triggered, and
`nmi_while_blocked` lets the controller permit NMI while SR.BL is set.

Board bus signaling, PTEA PCMCIA behavior and instruction cases outside
the supported sets still need integration.
A synchronous fault with SR.BL set reports EXPEVT 0x020, restarts the CPU
at the reset vector and leaves the peripherals running. Instruction and operand TLB multiple hits
restart the CPU and apply a manual reset to the peripherals. They report
EXPEVT 0x140 and preserve TEA and PTEH for the boot code. The core waits for
accepted bus transactions before restarting. The SH-4 manual leaves
exceptions in an RTE delay slot undefined. This core restarts in that case.

With `STOP_ON_RESET_EXCEPTION` enabled for simulation, terminal fault codes 1–4 indicate an unsupported or privileged opcode, a
prohibited delay slot, an unaligned fetch, and an unaligned data access.
Codes 5–10 indicate a TLB miss, multiple hit, protection violation, initial
page write, address error, and TRAPA. `fault_pc` records the instruction or
attempted fetch at a diagnostic stop. TLB faults capture the virtual address
in TEA and its page number in PTEH. General registers have no defined reset
values. Software must initialize them before reading them.

## User break controller

BARA/BARB, BAMRA/BAMRB, BBRA/BBRB, BDRB, BDMRB and BRCR occupy
the UBC P4 window at `0xff200000`. BASRA and BASRB hold the ASID
comparands. A and B can act independently or as an A-then-B sequence.
Channel B can also compare the operand data. The controller reports
match flags in BRCR and uses EXPEVT `0x1e0` on exception entry.
BRCR can select DBR as the destination.

Pre-execution breaks use the architectural PC and can stop a delayed
branch before its slot runs. Post-execution breaks allow retirement
before saving the next PC in SPC. Operand matching observes the cache
and external data path using the guest virtual address. It also sees
cache maintenance addresses. Some internally handled CPU register and
store-queue accesses bypass the operand comparator. The normal
instruction path overlaps fetch when neither channel is configured.

`FES_DC_NO_USER_BREAK` builds the registers without the controller. Every
register keeps its address, width, write lanes and reset value and reads
back what the guest wrote. There is no comparator, probe wait, `UBC_FINISH`
stage or break exception, so EXPEVT never becomes `0x1e0` and the BRCR
match flags change only on a guest write. In this build BASRB at
`0xff000018` holds its own byte. The comparing controller decodes that
address onto BRCR: a read returns BRCR and a write is dropped.
`make test NO_USER_BREAK=1` runs the suite on this build with the break
cases replaced by register and no-break checks.

## Bus state controller

The SH7091 performance counters expose elapsed-time mode (event `0x23`).
Each 48-bit counter has a 16-bit control register (`0xff000084` or
`0xff000088`) and read-only high/low longwords starting at `0xff100004`
or `0xff10000c`. Enable and start together begin counting. Clearing the
run bits pauses the count and the clear command zeros it. CPU-cycle mode
increments once per processor edge and ratio mode increments by 12 for
the Dreamcast's 2:1 CPU/bus clocks. Other profiling events are unimplemented.

The `fes_sh7091` wrapper routes BSC accesses to on-chip registers and
forwards other requests to its external memory port. BCR and WCR
registers expose the configured widths and timing fields. The refresh
timer counts the supplied `bus_tick` enables, supports keyed writes
and sticky interrupt flags, and exposes compare and overflow requests.
Writes to the SDMR apertures emit area, mode/precharge, and address
signals to the board memory controller. The wrapper's external
memory port uses a request/response handshake. The board memory
controller drives SDRAM wire timing.

The wrapper also handles the three TMU channels and INTC priority
registers. TMU counts down from the programmed value and reloads on
underflow. It accepts prescaled peripheral clocks, RTC ticks, and
external clock edges. Channel 2 captures its count and signals an
interrupt and a DMA request when configured. The priority encoder
combines timer and refresh interrupts with the external encoded
request. Acknowledgement returns to the external device only for
an external interrupt.

The INTC control register selects the external interrupt mode and NMI
edge. The board supplies the inverted NMI pin as `nmi` and the inverse
of the four IRL pins as `irq_level`. In encoded mode, the board also
supplies the event code. Independent mode supplies the SH7091 IRL levels
and events. ICR reports the pin level, supports MAI masking and clears
NMIB on NMI entry. Changing the edge selection inhibits detection for
six `bus_tick` enables. The board provides synchronized and filtered inputs.

## General-purpose I/O

The GPIO block provides the PCTRA, PDTRA, PCTRB, PDTRB and GPIOIC
registers at the BSC's P4 addresses. BCR2.PORTEN enables the twenty
GPIO pins. Inputs are synchronized and sampled on `bus_tick`.
The wrapper exposes the output latch, output enables and pull-up
enables for the board to apply to the shared pins. BCR2, pin direction
and the interrupt mask survive a manual reset. Data latches retain
their values during reset.

The sixteen port A inputs can generate a shared active-low level
interrupt. The handler reads PDTRA to identify the inputs. IPRC
sets its priority and INTEVT reports `0x620`.

## Clock and standby control

FRQCR exposes the requested clock ratios, PLL settings and clock output
enable. The core keeps one FPGA fabric clock. The wrapper exports the
programmed control and a change pulse for the board clock-enable and
PLL logic. The reset value is parameterized.

STBCR selects standby on SLEEP and controls module stops. STBCR2 selects
deep sleep, which defers new DMA units until wake. Ordinary sleep leaves
the peripherals running. The wrapper exports processor status, standby
mode, and the peripheral high-impedance and pull-up requests for the
board pins. Module stops gate the register ports and the relevant
peripheral activity. SCI state initializes when stopped and its output
pins hold their previous levels.

The RTC stays active in standby. NMI, RTC interrupts and eligible
external interrupts can start a watchdog stabilization count. The CPU
takes the wake interrupt only after the count wraps. This wrap neither
requests a reset nor sets an overflow flag. The board supplies the
watchdog and oscillator clock enables, and implements the physical
clock and pin changes.

## Watchdog timer

The watchdog timer supports the keyed WTCNT and WTCSR writes, eight
prescaler settings and interval interrupt event `0x560`. The board
supplies the divider input as synchronous `watchdog_tick` enables.
Watchdog overflow resets the core and its peripherals and publishes the
selected reset kind on `watchdog_reset` for the board. The external bus
responder flushes outstanding responses when either reset output is set.
The timer and its overflow state survive that internal reset. The reset handler reads
EXPEVT `0x020` following a manual watchdog reset. Physical oscillator and PLL control and reset of external devices are
outside this wrapper. See the watchdog and interrupt controller chapters
of the [Renesas SH7750-series hardware manual](https://www.renesas.com/en/document/mah/sh7750-sh7750s-sh7750r-group-users-manual-hardware?r=1055161).

## Real-time clock

The RTC takes a synchronous 32.768 kHz enable on `rtc_tick`. It supplies
the TMU and TCLK output from the oscillator divider and exposes the BCD
calendar, alarm and control registers through P4. Alarm, periodic and
carry requests use the RTC priority in IPRA. The clock continues counting
through processor reset when its oscillator enable is active. Divider reset and 30-second adjustment are available
through RCR2. The board supplies oscillator startup and persistence
across FPGA reconfiguration.

## Serial interfaces

SCI exposes the SH7091 byte registers at `0xffe00000`. It has separate
transmit and receive data registers and supports asynchronous framing,
multiprocessor reception, and internally or externally clocked
synchronous transfers. The SCI pin interface exposes RxD, TxD and SCK
with separate output enables. SCI smart-card mode remains outside the wrapper.

SCIF exposes its byte and word registers at `0xffe80000`. It has
16-byte transmit and receive FIFOs, programmable thresholds, an
asynchronous baud generator, modem flow control and loopback. The
external clock input is a synchronous enable at 16 times the bit
rate. The board implements the external pin directions.

Both blocks feed INTC and can request byte DMA independently of their
interrupt enables. The DMAC supports their transmit and receive
resource selectors, and routes the serial beat to the local register
port. A simultaneous CPU access to the same peripheral waits for that
beat. The external memory half of the transfer uses the normal bus.

## DMA controller

The four-channel DMAC exposes SAR, DAR, DMATCR, CHCR and DMAOR through
the SH7091 P4 register window. It supports dual-address memory copies, single-
and dual-address DREQ transfers on channels 0 and 1, and TMU2 capture requests.
The capture value can supply the data for a 32-bit transfer. DREQ inputs are
active low, with an active-high acknowledgement when the DMAC starts a unit.

The DMA engine buffers each 1-, 2-, 4-, 8- or 32-byte transfer unit and
moves it through the shared 32-bit port. Completion and address errors
feed INTC. DMA accesses physical memory and software manages cache
coherency around DMA buffers.

With DMAOR.DDT set, the board can submit a 64-bit DTR command on
`ddt_valid && ddt_ready` with `ddt_kind=0`. Kind 1 requests another unit
on the previous DTR channel, and kind 2 requests a unit directly on channel 2.
DTR commands configure channel 0 from the request fields, with support for
continuous edge bursts, per-unit requests, and transfer termination.
Channels 1–3 use their CPU-programmed registers and can queue four external
requests apiece. A board bridge can use the direct channel-2 request for
Dreamcast display-list, YUV or texture transfers.

Single-address transfers use a separate device port. A beat transfers on
`device_valid && device_ready` with data packed in the low-order bytes.
`device_write` selects the memory-to-device direction. `device_channel`
identifies the active DMA channel, `device_mask` marks the bytes in the beat,
and `device_last` marks the end of the transfer unit. The board bridge
supplies physical DBREQ/BAVL/TR/TDACK and DREQ pin timing.

The diagnostic system connects Holly's channel-2 registers to the SH7091
direct DMA request port. SB_C2DST starts the transfer and can stop it after
the current 32-byte unit. SB_C2DLEN reports the remaining bytes. The bridge
advances the destination for direct texture DMA and keeps the programmed
address for TA and YUV FIFO transfers. The PVR port carries the target
address, word, unit boundary and selected LMMODE through a ready/valid
handshake. Completion sets SB_ISTNRM bit 19 and uses the highest enabled
Holly interrupt mask.

Sort-DMA reads the 16- or 32-bit start link table and follows polygon links
with byte or 32-byte offsets. It fetches table entries and polygon units
through SH7091 channel 0 and streams them to the TA input. The engine
recognizes end-of-list and end-of-DMA markers, tracks the table entries read
in SB_SDDIV, and reports completion and malformed parameters through
Holly's normal and error interrupt registers. A stop drains the accepted
transfer unit.

Maple DMA reads command descriptors from main RAM and returns replies through
SH7091 channel 0. With SB_MDEN enabled, SB_MDTSEL selects software (0)
or VBlank-out (1). Only software mode accepts a start by writing one to
SB_MDST. Reads report busy in either mode. Hardware mode uses the scan
generator OUT pulse or external normal event bit 4 (System Architecture,
pp. 299–300). Maple honors the keyed main RAM protection range and supports
both SB_MMSEL byte orders.
Each word address passes a protection check before the DMA request is issued.
The board endpoint exchanges framed 32-bit words with ready/valid handshakes,
port selection, control operations, frame boundaries and cancellation. The
DMA writes a timeout marker if no complete response arrives and raises the
completion interrupt after the final RAM write. A physical Maple link or a
controller model must provide the endpoint.

G1 exposes the GD-ROM DMA registers and moves data through channel 0 in
32-byte units in either direction. SB_GDAPRO controls main RAM access.
The DMA address and length counters advance when each unit retires, and
Holly reports completion, invalid addresses, overruns and ROM accesses that
occur during DMA. GDST arms the transfer. On a disc read, G1
accepts eight words from the drive before requesting channel 0. No words
of the next unit can enter until the current unit retires. DMARQ starts
each unit. The reverse direction still streams directly to the drive.
Clearing GDEN before the first word cancels the request. After the first
word it drains the current unit only. ATA NOP, DEVICE RESET and software
reset discard a partial read. A full unit drains even through a drive
abort. Only normal retirement of the final unit raises completion.
The G1 endpoint carries 32-bit data and receives setup and reset writes
with their byte strobes. The board implements physical G1 wait states and
the GD-ROM command and media interface.

G2 implements four independently programmed DMA channels for AICA, the two
external devices, and the development device. A shared 32-byte buffer keeps
root-bus transfers separate from endpoint stalls. Software, hardware, and
masked Holly events can start DMA. The engine schedules one unit at a time,
supports suspension between units, advances both addresses on retirement,
and reports completion, protected addresses, overruns and endpoint timeouts.
The board receives a word address, channel and direction with each beat and
uses the exported timeout settings for physical G2 timing.
The reserved startup slots at 0x005f78a0–0x005f78b8 acknowledge accesses
without keeping register state.

Programmed accesses to the modem, AICA sound registers, wave RAM, and the
G2 expansion aperture share that endpoint. The bridge forwards the aligned
address, read or write byte lanes, and data. It holds an access until the
endpoint acknowledges or reports a timeout. DMA retains the endpoint through
the end of its 32-byte unit. A timed-out programmed read returns all ones
and records the endpoint's timeout event in Holly.

The G2 arbiter routes AICA RTC accesses to an internal RTL endpoint.
The 32.768 kHz enable advances the 32-bit seconds counter once per second.
The high and low halves are at 0x00710000 and 0x00710004. Writing bit 0 at
0x00710008 enables timestamp writes, and writing the high half locks them
again. FPGA configuration starts the clock at the Dreamcast epoch
(1950-01-01). System reset retains the running clock and locks writes.

PVR DMA moves 32-byte units between main RAM and palette RAM or VRAM.
SB_PDST or the masked Holly interrupt triggers a transfer. The engine checks
the keyed RAM window in SB_PDAPRO, reports invalid addresses and overruns,
and advances its counters after each SH7091 DMA unit retires. The memory
endpoint acknowledges aligned words and supplies read data on acceptance.
SH-4 store-queue flushes to the TA windows at 0x10000000 and 0x12000000 share
the packet stream with channel-2 and Sort-DMA. The arbiter holds each grant
through the eighth accepted word, including gaps and stalls.
Programmed VRAM, fog-table and palette accesses share the memory endpoint
with PVR DMA. The 128 fog entries each occupy the low half of a word in
`0x005f8200–0x005f83fc` and use the same address through the Area-0 mirror.
They carry a byte-lane mask and retain the VRAM aperture address so the
backend can distinguish the 32-bit and 64-bit address layouts and mirrors.
PVR identification and revision are readable, and the SDRAM_CFG,
SDRAM_REFRESH, and SDRAM_ARB_CFG words are retained and exposed to the backend.

The PowerVR configuration bank retains the ISP/TSP parameter, framebuffer
write, texture and fog control registers. CPU readback uses synchronous M20K
memory with a written-word map for power-on defaults and a bypass for a read
during its matching write. The renderer update port presents the longword
register index and effective data together on each accepted write.

The Tile Accelerator setup registers use the same bank and update port.
A longword TA_LIST_INIT command with bit 31 set loads TA_NEXT_OPB and
TA_ITP_CURRENT from their programmed starting addresses. The command reads
as zero. TA_LIST_CONT reaches the backend and preserves both pointers.
`pvr_ta_progress` samples both current pointers from the backend on the
same edge. A longword STARTRENDER write forwards the command on the update
port and reads as zero. The accepted write edge captures the STARTRENDER
or TA_LIST_INIT qualification alongside its address and data, so forwarding
does not decode the captured slot again. The renderer supplies completion
events through the existing Holly interrupt inputs.

PVR SOFTRESET exposes the three reset controls to the backend. The scan
generator advances on a 27 MHz reference enable and uses FB_R_CTRL to select
the full or divided pixel rate. Programmable line and field totals, wrapped
blanking windows, and sync widths drive SPG_STATUS and the scan outputs.
Bit 13 reports the vertical sync pulse. Bit 11 reports horizontal or vertical
blanking. The programmed FB_R_SOF registers read back independently of
FB_C_SOF. The latter and the scanout port keep the base chosen for the
current field. A field rollover takes the already committed address for
the incoming field. The initial scan starts with field 1. See the Sega
[framebuffer read registers](https://segaretro.org/images/7/78/DreamcastDevBoxSystemArchitecture.pdf#page=344)
and [current address](https://segaretro.org/images/7/78/DreamcastDevBoxSystemArchitecture.pdf#page=361).

The generator raises Holly's three blanking events and supplies VBlank-out to
Maple. Framebuffer and video-output settings are available for a scanout
backend. External genlock and pixel rendering remain board integration work.

Holly's root-bus registers include bus request masking, BAVL wait count,
channel-2 priority and burst limits, root-bus split, and the bus revision.
The Area-0 mirror reaches the same registers. The two reserved startup
slots at 0x005f68a4 and 0x005f68ac acknowledge writes without state.
SB_DBREQM defers new Holly DMA requests while an accepted unit drains.
The diagnostic exports the wait, priority, burst and split fields for a
physical bus bridge. It uses a fixed-width ready/valid transport.
Holly's SB_FFST reports pending G2 writes and the destination DMA channel.
Programmed AICA writes also assert the AICA bit until the endpoint accepts them.
The shared interrupt block latches normal and error events, observes
external interrupt levels, and selects the highest enabled Holly interrupt
level for the SH7091. Levels 6, 4 and 2 present INTEVT `0x320`, `0x360`
and `0x3a0`, respectively. G2 and PVR DMA consume their trigger mask outputs.
Physical MPX timing remains board integration work.

## Memory contract

`mem_valid && mem_ready` accepts one aligned byte-addressed request.
`mem_wstrb == 0` selects a read, with `mem_rmask` marking the requested byte
lanes. Cache fills and instruction reads request a whole word. A write
completes when accepted, with one strobe per little-endian byte lane.
A read returns exactly one `mem_rvalid` pulse at
least one cycle after acceptance. The core holds its request while stalled and
has at most one outstanding read. Already accepted instruction reads can
complete after a redirect or diagnostic fault. Cacheable executable memory
must permit speculation. All cacheable memory must permit whole-line fills.
External writers must reset the core before execution resumes to invalidate
both caches and flush outstanding reads in the surrounding memory interface.
The bus carries translated physical addresses for mapped accesses and retains
architectural addresses for direct accesses, including the default reset
address `0xa0000000`.

For TAS.B, `mem_lock` stays high from the first byte read request through
acceptance of the matching byte write. A shared-bus arbiter must preserve
exclusive ownership from acceptance of the locked read until the locked
write is accepted. The core defers intervening instruction reads. Any dirty TAS.B line is
written back before the lock begins. The
SH7091 arbiter preserves TAS ownership and keeps all eight store-queue
writes together. The diagnostic RAM has no read side effects.

The diagnostic top resets to address zero and exposes a host-side word loader
while reset is asserted. It uses four synchronous byte banks for a 2 KiB
unified memory. In this top, out-of-range reads return zero and out-of-range
stores are discarded.

## Validation

From the repository root:

```sh
make -C sources/misteross sim-fes-sh4
make -C sources/misteross/cores/fes-common/rtl/sh4 fit QUARTUS_ROOTDIR=/data/altera_pro/26.3/quartus
```

The Verilator test runs hand-encoded integer code against the synchronous RAM
and a memory model that stalls requests and delays read responses. It checks
warm-hit retirement cadence, cache conflicts, abandoned fills, instruction
stores, uncached fetches, and fault retirement and restart. The operand cache
test checks warm hits, partial writes, conflict refills, an uncached alias
read and write, and a cold store that leaves the line unallocated. MMU checks
cover all page sizes, ITLB replacement and hits, ASID/shared-page rules,
faults, and guest code that programs the TLB and accesses remapped code and
data. The exception tests execute an in-guest refill handler for a data read,
an instruction fetch, and a store in a branch delay slot. They check restart
through RTE, the restored register bank, and the general TRAPA vector.
Additional guest programs exercise signed and unsigned division and
multiplication, flag updates, indexed moves, and nested calls that save PR
on the stack. MAC tests cover both saturation widths, shared-base
postincrement, and a TLB miss on the second operand followed by RTE.
Control transfer tests cover stack round trips, user-mode GBR transfers,
privilege violations and a faulting SR load. They also check that an
LDC.L changing SR.RB increments the original bank's address register.
Byte-operation tests cover lane selection, preservation of neighboring bytes,
T-bit behavior, lock duration, and a TAS.B retry after a TLB miss. Read-only
and initial-write faults must precede any TAS.B bus request. Copy-back tests
cover partial-byte store allocation, eviction to the victim's address, PTEL.WT
selection, TAS.B on a dirty P2 alias, and dirty-line discard through CCR.OCI.
Line-operation tests cover permission checks on misses, preserving or
discarding resident lines, and MOVCA.L allocation without refill traffic.
Store-queue tests cover QACR selection, UTLB translation, ordered bursts,
privilege and initial-write faults, and PREF misses both inside and outside
the queue window. TLB array tests cover indexed data and attributes, ITLB
refill, associative invalidation and refresh, ASID matching, and multiple
matches. A guest also enables translation using mappings installed through
the P4 arrays. Cache-array regressions exercise injected instruction
words, associative invalidation, translated operand tags, and dirty
write-back on an operand retag. Index-mode tests cover instruction and operand
indexes and raw P4 entries. Operand RAM tests cover mirrored banks,
byte masks, paired transfers, concurrent use of the cache half, and
access with the MMU enabled. Floating-point transfer tests cover both
banks, single and paired moves, endian order, alignment, system-register
stack transfers, a TLB retry, and FPU-disable exception return. Arithmetic tests
cover signed cancellation, normalization, ties, overflow, subnormal results,
NaNs, divide by zero, and precise arithmetic traps with delay-slot replay.
Comparisons and conversions cover signed zero, NaNs, integer saturation,
narrowing and integer rounding, both precisions, and preservation of SR.T
on an invalid-operation trap. FMAC tests distinguish fused rounding from
separate multiply and add, and check cancellation on both sides of the
significand comparison boundary. Vector tests check the matrix bank, lane
destination and preservation of the full destination on an FTRV trap. They
also exercise an early special-case result from either dot lane while the
other lane is still normalizing a denormal product.
FSCA and FSRRA regressions exercise guest decode, the inexact trap,
signed zero, infinity, and denormal inputs.
Interrupt tests cover priority masking, delay-slot completion, RTE,
SLEEP and wakeup, and NMI priority and block behavior. BSC checks cover
reset straps, access widths, masked fields, refresh keys and flags,
and the address carried by an SDRAM mode write. TMU checks cover
underflow and reload, capture and DMA request acknowledgement, and
priority tie handling. A guest program wakes from SLEEP on a TMU0
interrupt, clears the source in its handler, and resumes through RTE.
DMA checks cover a stalled read, a 32-byte unit, byte lane steering, register
writeback, sticky flag acknowledgement, an alignment error, a capture
transfer and an external request. Demand DMA tests check DTR setup,
repeat and halt commands, queued requests and device backpressure. A guest
programs both sides of a Dreamcast channel-2 transfer, sends two 32-byte
units through the PVR port and acknowledges Holly's completion interrupt.
A focused test covers stop and resume with backpressure and interrupt
priority. Sort-DMA guests cover both link widths, shifted links, control and
global parameters, interrupt acknowledgment, and malformed parameter data.
Maple guests cover a software-started exchange with transmit backpressure,
a VBlank-out timeout with swapped byte order, response visibility at
completion and rejection of a command table outside the protected range.
G1 guests check both DMA directions with a stalled endpoint, the Area-0
mirror, the post-transfer counters, and Holly's address and overrun errors.
`make g1-test` checks read buffering, backpressure, next-unit ordering,
stops, partial resets and aborts, and same-address restart.
G2 guests cover all four channels, three trigger modes, data in both
directions, suspend and resume, counters, and errors from either bus.
A focused test checks stopping before and during SH7091 DMA acceptance.
G2 bus tests cover byte and halfword lanes, Area-0 mirrors, reads under
backpressure, open-bus replies on timeout, and DMA/PIO arbitration.
PVR DMA guests cover palette writes, VRAM reads, backpressure, interrupt
triggers, the Area-0 mirror, counters, and address protection.
Programmed PVR guests check core identification, SDRAM register reset and
readback, mirrored addresses, byte lanes and endpoint backpressure.
A guest programs a short scan mode, releases reset, and polls Holly for all
three blanking interrupts while the test checks the coordinates and windows.
The root-bus regression checks register widths, interrupt priority, external
level handling, concurrent acknowledgment and event arrival, and DMA trigger
masks. A channel-2 guest confirms that DBREQ masking holds a pending request
until it is unmasked. The shared-bus tests check that DMA
respects TAS and store-queue ownership. A guest configures a DMA copy,
wakes on the completion interrupt, and reads the destination after RTE.
ICR regressions cover both NMI edges, masking and independent IRL input.
A guest uses NMIB to accept NMI with SR.BL set and reads the cleared NMIB.
Watchdog checks cover keyed accesses, divider timing, interrupt priority,
and a guest that restarts at the reset vector and reads WOVF and EXPEVT.
RTC checks cover all three interrupt sources, leap and ordinary calendar
rollover, time adjustment and reset retention. A guest wakes on an RTC
periodic interrupt and resumes through RTE. Serial tests cover FIFO
loopback, multiprocessor filtering, SCI clock modes, and interrupt
priority. Guest programs send data from RAM and receive it back into
RAM through separate TX and RX DMA channels on each serial port.
GPIO tests cover register widths, pin direction, pull-ups and reset
retention. A guest enables BCR2.PORTEN, wakes on a port A interrupt,
reads the triggered input and resumes through RTE.
CPG regressions check FRQCR writes, module-stop access, standby wake
after watchdog stabilization and direct NMI wake from deep sleep.
The DMA test checks that a paused controller defers a pending transfer.
Guest UBC tests check before and after instruction breaks, delayed
branches, a DBR vector, and a store watched by address and data.
Focused tests check address and ASID masks, sequential A/B conditions
and discarding a post-execution match when the instruction is abandoned.

### Dreamcast BIOS probe

The probe runs the same SH7091 and Holly DMA bridge with an external memory
model and the architectural reset PC. It accepts a local, read-only ROM file
and models 16 MiB of mirrored main RAM. The four Maple ports start disconnected.
Set `BIOS_MAPLE_BUTTONS` to the path of a text file to connect a standard
controller on port A. Each GETCOND reads one hexadecimal button mask from
the file. Use `0000` for released, `0004` for A, `0008` for Start, or
`0080` for Right. Replace the file atomically when changing buttons during
a live boot. The probe logs changes when the guest requests a condition
report. The Holly Maple DMA writes DEVINFO and GETCOND responses to guest RAM.
The GPIO model includes the VA0 board's shared A0/A1 pull-up, which the boot
ROM tests using PORT0 and PORT1. The probe stops at the first access to an
unmodeled device and reports the retirement count and memory traffic.
By default it reads generated Japanese factory settings from the flash
window. Set `BIOS_FLASH` to a 128 KiB image to supply console settings.
The input file is opened read-only.

```sh
make -C sources/misteross/cores/fes-common/rtl/sh4 bios BIOS_ROM="/path/to/bios.bin"
```

The probe uses fixed memory wait states. Its PVR memory endpoint models
the 8 MiB VRAM, both address layouts, the fog table and palette RAM. Its G2 endpoint supplies modem
identification, reset, and power-on self-test registers for a disconnected
line. The AICA endpoint provides wave RAM, master and video control, ARM
reset, voice and DSP register storage, and sample-clocked timers and IRQs.
The host interpreter executes ARM-state sound code against that wave RAM
and register state. Audio synthesis and DSP execution are not modeled.
The GD-ROM probe defaults to a closed, empty drive. Set `BIOS_GDROM_IMAGE`
to the absolute path of a flat Mode 1 data track (2,048 bytes per sector,
first FAD 150). The mounted drive reports one track and one session. It
supports user-data CD READ by FAD in PIO and DMA modes. The task file supplies status,
sense, session and TOC replies through PIO. G1 takes each 32-byte DMA unit
on DMARQ and the drive advances on accepted data words.
Set `BIOS_GDROM_IMAGE` to a `.gdi` descriptor to mount a read-only disc.
The probe uses its track filenames, byte offsets and lengths for addressing,
the two density areas, and session and TOC replies. It reads Mode 1 user data
from 2,048-byte sectors and raw 2,352-byte sectors. Audio tracks appear in the
TOC. Run `make bios-gdrom-test` to exercise track and session replies and PIO
and DMA across generated tracks. Run `make gdrom-read-test` with GNU SH-4
binutils for a two-sector GDI read through the split-clock system into guest RAM.

Run `make gdrom-boot-test BIOS_ROM=/path/to/bios.bin` with GNU SH-4 binutils
and `genisoimage` for a cold disc boot through the Japanese v1.004 retail
BIOS. The test generates a three-track GDI with a data track at FAD 45150,
with the executable at LBA 450000 to meet the retail BIOS location check.
It starts the simulated AICA clock at 2026-12-01 14:00 and seeds the same
date in the diagnostic flash settings for automatic boot through the
retail BIOS.
It uses the caller's ROM for the license block and its own assembly bootstrap
and program. The simulator checks retirement at the program's entry
address, all 3,076 loaded bytes and the program's RAM signature. The payload
draws horizontal red, green and blue bands directly into the 32-bit VRAM
aperture. The probe checks all 307,200 pixels in LPDDR4 and saves their
little-endian RGB565 values in `gdrom-boot.rgb565`.

Run `make gdrom-app-boot-test BIOS_ROM=/path/to/bios.bin APP_BINARY=/path/to/application.bin` to package a flat SH-4 application and boot it through the FPGA GD-ROM transport in simulation. Set `BIOS_FRAMES=N` to stop after N completed application renders. The probe checks each framebuffer against LPDDR4 readback.

For a general GDI application, set `BIOS_GDROM_IMAGE` to its descriptor and
`BIOS_APP_BINARY` to its flat executable. The probe compares the loaded
bytes in work RAM when the SH-4 first retires at `0x8c010000`, then continues
running the application. Set `BIOS_FRAMES=0` to run past the BIOS frames.
The generated disc bootstrap hands off with R15 at the top of 16 MiB RAM
so the application's startup code can disable operand-cache RAM safely.

Add `BIOS_BOARD_GDROM=1` to either GDI test to stage the firmware through
the DE25 loader and route the CPU task file, G2 accesses, G1 DMA and
interrupts through the board mailbox. The simulator runs the same polling
logic and GDI reader as the HPS service. Each host MMIO read or write takes
a Holly bus edge. Use `BUILD_DIR` to keep this model and its captures together.

The
descriptor and its track files are generated under `BUILD_DIR` and include
bytes from the local ROM. For flat images, `BIOS_GDROM_HIGH_DENSITY=1`
selects the synthetic GD-ROM track layout. A flat image indexes 2,048-byte
sectors from FAD 150, with the high-density track at image sector 45000.
`BIOS_GDROM_TRACE=1` records packet commands and sector ranges.

For the interactive textured quad, run `make gdrom-quad-fast-test` with GNU
SH-4 binutils. A reset program copies the exact disc executable into guest
RAM and jumps to its entry at `0x8c010000`. This takes the BIOS and disc
loader out of the iteration loop and requires no retail firmware. The guest
uploads an 8×8 texture to VRAM, submits a four-vertex strip through the SH-4
store queue, and renders into alternating VRAM framebuffers at 0 and 2 MiB.
After each render it waits for VBlank to select the completed buffer for scanout.
Maple Right and Left move the quad 32 pixels per poll within the screen bounds.
The fast test holds Right for two polls, releases for two, and presses Left.
It checks all six 640×480 RGB565 captures, the Maple replies, and the order
of rendering and framebuffer flips. The guest keeps running on hardware.

Run `make gdrom-quad-boot-test BIOS_ROM=/path/to/bios.bin` for the retail
cold boot through the board GD-ROM mailbox. Both targets use the same
payload and controller test. The captures are `present-1.rgb565` through
`present-6.rgb565` under `BUILD_DIR/quad-fast` or `BUILD_DIR/quad-disc`.
The disc test also leaves its generated GDI in the latter directory.

Other G2 devices require their own models.
`BIOS_CYCLES` sets the cycle limit. The probe returns 3
for an unmodeled device and 5 for the cycle limit. Build only the simulator
with `bios-model` when running it on a host that already holds the ROM.
Run the executable from a directory containing `fes_sh4_fsca.hex`.

The external-memory configuration registers the bus request before decoding
the downstream endpoint. Endpoint acceptance and read data return through
registers. Requests remain in order, with one downstream transaction at a time.

The Quartus Pro build uses the shared builder lease and leaves reports under
`out/sh4/fit/output_files`. It targets
the DE25-Nano part at 200 MHz. The clock is the only physical port in the
virtual-pin project. The fit and timing reports cover internal logic and RAM.
Pinout, programming and on-board behavior require a board-level design.

### Combined SH-4 and Holly diagnostic

`fit-holly` elaborates the external-memory SH-4 and the RTL Holly frame
renderer in one project at 200 MHz, staging the City sampler and ROMs via
`../holly/sim/stage_city.py` together with `caption_ip/dsp_add.ip` and
`caption_ip/dsp_mul.ip` from `boards/de25nano/dreamcast/caption_ip`. Its
reports are in `out/sh4/fit-holly/output_files` (override with `BUILD_DIR`).
The store-queue, channel-2 and Sort-DMA TA aperture
streams enter the Holly packet decoder over the existing ready/valid
interface. Non-TA aperture writes still go to the external VRAM endpoint.
List completion and frame completion assert the corresponding Holly normal
interrupts. STARTRENDER starts the scan of the stored primitives and snapshots
the framebuffer base, stride and clipping registers. The RTL writer sends
masked RGB565 writes to the 32-bit VRAM aperture through the same memory
port used for CPU and DMA accesses. Frame completion waits for the last
write to be accepted.

```sh
make -C sources/misteross/cores/fes-common/rtl/sh4 fit-holly
make -C sources/misteross/cores/fes-common/rtl/sh4 bios-model BIOS_HOLLY=1
```

### Experimental hybrid SH-4 AppCore bridge (non-shipping)

`fit-holly-hybrid` and `hybrid-holly-cosim` form an experimental, non-shipping
comparison and co-simulation lane for offloading the SH-4 CPU to a DE25
Cortex-A76 AppCore (`fes.appcore.v1`) via `fes_sh4_bridge.sv`. These targets
do **not** replace or modify the sealed `fes.dreamcast` build, and they leave
the canonical `fes_sh7091.sv` and `fes_sh4_bram_system.sv` files untouched in
the source tree so sealed SHA256 digests stay pinned. At build or simulation
time, `stage_hybrid.py` writes bridge-enabled copies of those two files into
the output directory and replaces `fes_sh4` with `fes_sh4_bridge`.

- **`fit-holly-hybrid`**: Runs an apples-to-apples Agilex 5 (`A5EB013BB23BE4SCS`)
  Quartus Pro 26.3 comparison fit through `scripts/quartus_jobs.py`, using the
  same 200 MHz `clk` constraint, City sampler, `caption_ip` DSP IPs, and ROMs
  as `fit-holly`, while omitting `SH4_CPU_RTL` in favor of `fes_sh4_bridge.sv`.
  Outputs land in `out/sh4/fit-holly-hybrid/output_files` (override with
  `BUILD_DIR`).
- **`hybrid-holly-cosim`**: Stages the hybrid wrappers and City sampler,
  compiles the freestanding C11 AppCore sources under `../../cpu/sh4_appcore/`
  separately with `-std=c11 -Wall -Wextra -Werror`, and links them into a
  Verilated `fes_sh4_bram_system` (`EXTERNAL_MEMORY=1`, `INTERNAL_HOLLY=1`)
  driven by `hybrid_holly_cosim.cpp` using `hybrid_holly_cosim.vlt` (scoped
  waivers for 5 pre-existing Holly City files whose line numbers drifted past
  `sim/dreamcast-replay.vlt`; zero waivers apply to `fes_sh4_bridge.sv`).
  Outputs land in `out/sh4/hybrid-holly-cosim`. On listed build hosts, run it
  through `scripts/verilator_jobs.py` (or `tests/test_sh4_hybrid_holly.py`).
- **`hybrid-coh-cosim`**: Combines `fes_de25_coherent_arena` (256-bit
  ACE5-Lite manager + DMA guard), `fes_sh4_sq_dma` (autonomous coherent-L3 SQ
  ring drain and IRQ doorbell engine), `fes_sh4_bridge`, and the real Holly
  PVR/TA RTL in `hybrid_coh_cosim_top.sv` driven by `hybrid_coh_cosim.cpp`
  (with `FES_APPCORE_COSIM_WAIT_HOOK=fes_cosim_on_coherent_wait` waking SH-4
  `SLEEP` directly from the ACE5-Lite doorbell write). Outputs land in
  `out/sh4/hybrid-coh-cosim` (`tests/test_sh4_hybrid_coh.py`).

```sh
make -C sources/misteross/cores/fes-common/rtl/sh4 fit-holly-hybrid
python3 sources/misteross/scripts/verilator_jobs.py remote --host auto \
  --label dc-hybrid-holly-cosim --cap-minutes 15 -- \
  make -C cores/fes-common/rtl/sh4 VERILATOR=/data/fes-verilator/bin/verilator hybrid-holly-cosim
python3 sources/misteross/scripts/verilator_jobs.py remote --host auto \
  --label dc-hybrid-coh-cosim --cap-minutes 15 -- \
  make -C cores/fes-common/rtl/sh4 VERILATOR=/data/fes-verilator/bin/verilator hybrid-coh-cosim
```

The combined BIOS probe stops after the first full RTL frame by default.
Set `BIOS_FRAMES` to capture more frames, or set it to zero to keep running
through the probe's cycle limit. `BIOS_FRAME_OUT` saves a 640×480
little-endian RGB565 image per frame. `BIOS_TA_OUT` saves accepted TA packets
as eight hex words per line. The probe supplies separate ROM, main RAM and
an 8 MiB VRAM pool shared across both VRAM apertures. It checks the RTL
writes against the rendered pixels without populating the framebuffer
itself. The internal fit leaves VRAM on the external memory interface.

The internal renderer stores the TA polygon parameters and per-tile object
lists in the same 8 MiB VRAM as textures, the BIOS region array and the
framebuffer. On the DE25 this is FPGA-side LPDDR4. The TA reports its
parameter and additional-block cursors through TA_ITP_CURRENT and
TA_NEXT_OPB. See the Holly RTL README for supported polygon formats.

The Linux LPDDR4 BIOS simulator can save the full machine immediately after
a completed frame. Keep the executable alongside the checkpoint. For example,
from its build directory, with the BIOS path in `rom`:

```sh
BIOS_SAVE=menu.sav BIOS_SAVE_FRAME=171 BIOS_FRAMES=171 ./Vfes_de25_dreamcast_system "$rom" 7500000000
BIOS_RESTORE=menu.sav BIOS_FRAMES=0 BIOS_FRAME_OUT=resumed BIOS_SCENE_OUT=scene ./Vfes_de25_dreamcast_system "$rom" 7500000000
```

The cycle limit and frame numbers are absolute, including on restore. With `BIOS_APP_BINARY`, frame numbers count completed application renders. The board GD-ROM model saves at the first complete HPS poll boundary after the selected frame.
Use the same simulator binary, BIOS, disc contents, application and controller connection.
The pad samples its external button file during resumed play, so repeat
any input that happened after the checkpoint when comparing runs.
The save includes guest RAM, flash, VRAM, host devices and in-flight RTL
state. Keep saves and captures with your local ROM test data.
