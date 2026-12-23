# IBM PC/XT and RISC-V Build Architecture

Part of [Current build architecture](../architecture.md).

## Proposed FES IBM PC/XT core

`cores/fes-pcxt` currently implements an 8088 development frontend, ISA transaction fabric, portable
registered slot boundaries, card endpoints and a diagnostic I/O/memory/DMA
probe. `make sim-fes-pcxt` exercises eight logical slots through the real RTL
and boots an original diagnostic ROM on a pinned MCL86 CPU. The CPU wrapper
fixes 8088 mode and native FLAGS, with a 100 MHz fabric clock and nominal
4.772727 MHz guest clock. It handles READY, split byte cycles, LOCK and INTA.
`cpu_roms` emits four byte lanes from the unchanged 4096-word microcode image.
Each lane has a kept local address register, driven by the same next-PC value
and reset as the CPU's microcode PC. The intervening operand-phase system edge
reads each ROM before the next execute edge captures its word. Address setup
and ROM output paths each have a full 10 ns system cycle. The former +90-degree
ROM clock and its private ports are removed. The separate SDRAM capture clock
stays at +180 degrees; system and pixel targets remain 100 and 74.25 MHz.
Operand selectors are decoded from the raw ROM read before independent
system-edge output registers. The EU alternates operand-read and
execute/writeback phases on that physical clock. Four 16-bit operand registers
separate selection from the ALU; a registered prefetch byte preserves dispatch
when the BIU consumes it. Architectural state, local ROM addresses and
word/control outputs advance together on execute edges. Reset initializes the
outputs from the generated reset-entry word. The BIU and sticky completion
capture remain active every physical cycle; a private strobe-valid signal
prevents duplicate consumption of a held command. No new clock domain or
multicycle exception is introduced. Sequencer lead is preserved, but maximum
EU throughput becomes 50 million microwords per second and guest instruction
latencies can increase. The `cpu-timing` simulation measures that tradeoff;
unchanged pin clocks do not establish silicon cycle conformance. Checks
reconstruct all 4096 words from the byte lanes, prove the original
PC/call-stack/stall equations under execute holds, and prove local address-copy
equality after reset. Symbolic checks retain the actual read and
output stages across both phases, with arbitrary registered-address payloads
and resets. Both full-cycle paths require fresh routed and Quartus qualification. The prefetch-empty flag compares its low pointer bits
directly; all-input equivalence checks the original zero-difference equation.

The same generator emits `mcl86_facts.vh` from every control word. Separate ADD
operand muxes retain only sources used by ADD words; other operations use the
full muxes. The adder sum and carry flags are consumed only for ADD, so this
specialization covers arbitrary guest firmware and register values. A reserved
jump-source hold is retained automatically if the image uses it. Exhaustive
table checks and symbolic operand/jump-condition checks cover these boundaries. ADD controls use independent rising-edge register processes,
preserved through synthesis, to separate their physical fanout from the full
logic-operation muxes. The copies capture the same ROM stage on the same enabled edge;
symbolic read-alignment checks include both copies. DMA arbitration evaluates
all four circular priority masks in parallel; whole-DMA sequential equivalence
checks its state and interface against the original indexed priority loop. Mode validity and operation flags are decoded when the guest programs each channel. Twelve configuration bits remove mode-byte decoding from grant dispatch without changing arbitration, completion latency or reset behavior; sequential equivalence checks all DMA state and interface bits. Motherboard local reads retain their phase-8 sample in an independent byte register and copy it to the shared memory/ISA return register at phase-17 completion. The existing nine release clocks absorb this staging; CPU and DMA completion cycles are unchanged. An inductive check proves the original sampled byte and completed return value with the actual peripherals.

Only the full logic operand-1 mux uses `pcxt_logic_operand1_mux` and the
post-synthesis `synth/logic_operand1_map.v` map. Six parallel masked groups
feed one OR level; the measured BIU-return and immediate groups use fast
inputs. ADD-specific muxes remain independently inferred. The generic helper
and mapped LUT truth tables are equivalent for every data/select vector,
including non-one-hot selects; structural checks require two data levels.

The native map disconnects inputs whose AND product is provably zero from
compile-time pin constants, preserving the Boolean result while avoiding
spurious primitive timing arcs through unused status data or selectors.
Each ISA boundary preserves its one-bit request-reset register separately
from the payload process, preventing cross-slot reset-flop merging without
changing request/response latency. Whole-boundary equivalence proves all 80
original state/interface bits for arbitrary request, response and reset streams.


The CPU guest enable is predicted from phase 178..198 and registered on the
phase-update edge, preserving its original cycle while removing divider
comparison logic from DMA control fanout. Sequential equivalence checks phase,
pin clock and enable against the original divider.
The motherboard router decodes RAM/ROM and integrates pinned KF8259 PIC, KF8253
PIT and KF8255 PPI imports. The machine diagnostic receives timer, ISA and
keyboard interrupts through the real two-INTA path and generates speaker PCM.
Original 8237A-subset RTL adds DMA ownership, both memory/peripheral transfer
halves, XT pages and PIT1-triggered refresh.
The storage lane connects conventional RAM and a reset-only 64 KiB firmware
loader through the existing addon SDRAM controller. Its diagnostic loads and
boots the 8088 display ROM through physical SDRAM commands, including a warm
reboot without firmware reload; other fixtures retain independent storage models. See the
[CPU import](../../cores/fes-pcxt/vendor/mcl86/README.md) for provenance and limits.
The shared `fes.fabric.pcxt-isa` 1.0 constants are generated from mister-packages;
its [wire contract](../../../mister-packages/docs/pcxt-isa.md) defines handshakes,
reset and side-effect ordering. The [core README](../../cores/fes-pcxt/README.md)
lists coverage and limitations.

The assembled machine exposes keyboard cable and font signals alongside the
existing reset-only firmware byte port. A separate host simulation supplies a
hash-pinned GLaBIOS XT/5160 ROM, an ASCII diagnostic font, and a timed XT
keyboard, with no floppy installed. It loads the full top-aligned firmware
window through the SDRAM controller; the BIOS runs on the RTL 8088. The test
checks POST, the 640 KiB/CGA equipment profile, keyboard self-test and a typed
key before bootstrap. This diskless fixture is not a packaged BIOS, a host HID
path or kit acceptance. The diagnostic board ties its
keyboard cable inactive and retains its fixed glyph input.

**The full PC/XT product remains in development.** `fes.pcxt-dos` is its sole
installable package. The diagnostic ROM, focused simulations and raw board
builders remain development checks and have no separate registry/catalog entry.
The format-2 DOS package uses `fes.computer` 1.1, inline CGA Direct video,
a common 100 MHz board clock and a forwarded HDMI clock phased by 8.979 ns.
All declared Quartus seeds must pass the complete reported internal checks,
and the first seed's RBF must reproduce independently. External physical
timing/reset qualification and exact-artifact acceptance remain separate.
Physical socket admission remains closed until an exact shell is qualified.

The DOS producer always selects the `HARDWARE_DOS`
top parameter. It enables the GLaBIOS XT/5160 ROM, a host HID to XT set-1
keyboard frontend with BAT response, PC speaker and writable floppy controller. The `fes.computer` 1.1
mailbox accepts a 360 KiB runtime floppy and writes it into SDRAM. When an
initial disk is being loaded, the first boot waits for complete physical writes
and media commit. Releasing execution with an empty drive starts the BIOS so
the display reports its POST/boot state instead of remaining black. Subsequent
eject or replacement does not reset the running guest, while cold reset
invalidates media. Guest reads use the SDRAM media-read path. The pinned FreeDOS simulation
fixture's exact source commits and SHA-256 are recorded in the core firmware
notices and `sim/freedos.lock`. The registered recipe points its HIL
gate at `scripts/pcxt_dos_hil_acceptance.py`, preferring Kit B and then Kit A.
That checker requires at least three full 16:9 HDMI captures with a meaningful change and
matches the final `A:\>` text using the font from the locked ROM. Static
signatures fail. Passing this prompt check is DOS boot evidence only; external
SDRAM/HDMI/HPS/reset qualification and broader compatibility remain separate.

The target is software for an IBM 5160-class machine, including bootable
floppy games and DOS games that access hardware directly. The baseline is an
8088 at nominal 4.77 MHz, 640 KiB conventional RAM, CGA, PC speaker and an
8-bit ISA backplane implemented inside the FPGA. An alternative 8086 CPU
configuration shares the instruction engine but has its own bus timing.
Neither configuration includes 80186 instructions, 286 protected mode, AT
chipset services or an 8087. IBM MDA is an alternative display configuration;
EGA is a subsequent graphics implementation for 8088-compatible software.
VGA, Hercules and Tandy graphics are outside the initial compatibility claim.

Primary implementation references are the
[IBM PC/XT Technical Reference, April 1984](https://www.bitsavers.org/pdf/ibm/pc/xt/6361459_PC_XT_Technical_Reference_Apr84.pdf)
(system board, I/O channel and adapter descriptions) and the
[Intel 8086 Family User's Manual, October 1979](https://bitsavers.org/components/intel/8086/9800722-03_The_8086_Family_Users_Manual_Oct79.pdf)
(instruction semantics and bus operation). PPI/keyboard wiring and serial timing
use the [IBM 5155/5160 Technical Reference, March 1986](https://sharktastica.co.uk/resources/docs/IBM_6139821_5155-5160-Tech-Ref_1986.pdf),
printed pages 1-27/28, 4-5 and 4-32/33; PPI mode control follows the
[Intel 8255A data sheet](https://deramp.com/downloads/intel/8255.pdf). Adapter-specific manuals and chip
datasheets must accompany later peripheral implementations. These references
define behavior to reproduce, not permission to redistribute firmware.

An experimental default-off `HALF_RATE_BOARD` diagnostic keeps the CPU and
byte adapter at 100 MHz while the motherboard, ISA/storage and framebuffer
capture run at 50 MHz. Held transaction snapshots and CPU falling-edge transfer
registers connect the related domains; guest tick delivery preserves the
nominal guest rate. The pixel clock remains 74.25 MHz. This experimental top
forwards a second video PLL output at phase 8979 ps through a global buffer to
HDMI; pixel state stays on phase zero and the receiver samples between updates.
The default profile retains its common pixel/HDMI clock. Display dot and speaker
sample generators use the board rate. The ordinary diagnostic producer selects
the board50 pad constraints and explicit harmonic/FF-clear reference timing,
with the cohort search budget fixed at zero. Timing failures remain fatal.
A separately merged source/deassertion-validated FF reference confirms the
unchanged model limits; physical reset qualification remains open. The
[core guide](../../cores/fes-pcxt/README.md#experimental-cpu100--board50-diagnostic)
describes the regression and remaining physical gates. No accepted package or
hardware status follows from this profile.

The PC/XT HPS-I2C auditor binds the frozen route receipt to all four native
enable/feedback identities and proves constant-low pad data without borrowing
a fabric launch clock. The separate Quartus characterizer retains explicit OE
buffers and complete four-corner 0/30 pF boundary observations. Unsupported
native source waveforms remain unknown, and the reference's own routes grant
no native fast-corner, hard-IP, board or hardware qualification. Both commands
are host diagnostics described in the core guide.

The separate `scripts/quartus_fes_pcxt.py` whole-board diagnostic elaborates
the CPU100/board50 CGA Direct RTL with the PC/XT lock's Yosys, preserving large
memories for Quartus 17.0.2 synthesis and fitting. It captures isolated sources,
three declared seeds by default, all four operating conditions, clock-pair
endpoint counts, setup/hold, recovery/removal, pulse widths and uncovered
interfaces. Its initial SDC derives PLL clocks and uncertainty without timing
exceptions or external budgets. A complete diagnostic capture can contain
timing failures; it neither seals a package nor supplies physical acceptance.
Its default-off `--video-mailbox-contract` mode additionally runs the captured
ownership proof, verifies the declared chains and common reset assertion, and
checks direct interstage paths at every corner. Its generated QSF identifies
the six mailbox stages with Quartus 17's `SYNCHRONIZER_IDENTIFICATION FORCED`
assignment so fitter logic duplication cannot replicate the synchronizers.
Its SDC false-paths only three asynchronous pairs: `received` to `ack_meta`,
`sent` to `sent_meta`, and `machine_reset` to `hold_meta`. The held
`published_bank` payload path to `front` remains timed with a one-pixel-period
`set_max_delay`, matching the ownership proof's two-sample stability window.
It adds no clock-group exception or physical acceptance.

### Machine partition and timing

```mermaid
flowchart LR
    CPU[8088 / 8086 execution and bus units] --> BUS[Memory / I/O / INTA fabric]
    BUS --> RAM[SDRAM arbiter and conventional RAM]
    BUS --> ROM[Linked BIOS and option ROMs]
    BUS --> MB[PIC / PIT / DMA / PPI / XT keyboard]
    BUS --> ISA[Virtual 8-bit ISA backplane]
    ISA --> VIDEO[CGA or MDA adapter]
    ISA --> FDC[Floppy controller and disk buffer]
    ISA --> CARDS[Serial / parallel / game port / optional cards]
    DMA[8237 DMA master] --> BUS
    VIDEO --> OUT[Frame capture and 720p output]
    MB --> AUDIO[Speaker and PCM output]
```

Keep the CPU, chipset and virtual backplane synchronous to one fabric clock.
Generate guest clock enables from the nominal 14.31818 MHz master reference:
CPU /3 and PIT /12. Use a PLL-derived reference where feasible, otherwise
specify and measure fractional-enable jitter. Fabric frequency and PLL choices
remain subject to synthesis and routed timing; they are not guest speed knobs.
CPU stalls must not stop PIT, keyboard, video, floppy rotation or refresh.

The bus unit models T states, READY waits, prefetch and DMA ownership. Fabric
RAM latency must fit inside guest cycles or introduce the waits that a real
selected device would impose. Reserve memory bandwidth for video and refresh;
bound worst-case CPU and DMA latency with all clients active. Start with an
uncached CPU path. Caching that changes observable execution timing needs a
separate compatibility configuration. Provide a cycle trace for instruction
fetches, memory/I/O transfers, DMA, interrupt acknowledge and video contention.

### CPU implementation contract

Use one shared instruction engine with separate 8088 and 8086 bus units.
The development frontend selects MCL86 following a source/license audit,
focused instruction/bus tests and locked Cyclone V diagnostic synthesis.
Full instruction and silicon timing qualification remain open; the diagnostic
ROM does not establish game compatibility. The FES wrapper currently exposes
8088 only; 8086 needs separate bus-path qualification. An instruction-only interpreter with arbitrary cycle counts
is insufficient for the intended game compatibility.

The architectural model includes 16-bit registers, segment:offset addressing,
20-bit physical address wrap, flags, byte/word operands, all original integer
instructions, string/repeat operations and segment overrides. Reset fetches at
physical `FFFF0`. Include divide errors, traps, NMI, INTR/INTA, interrupt
inhibition after relevant instructions, HLT wakeup and interruptible REP.
Specify original-silicon behavior for undefined opcodes and flags using CPU
tests rather than silently adopting later x86 behavior.

8088 mode uses an 8-bit external bus and four-byte prefetch queue. 8086 mode
uses a 16-bit memory path and six-byte queue; odd words split correctly.
Both serialize ISA transfers into byte cycles, including word IN/OUT. Branches,
interrupts and segment changes flush prefetch where required; self-modifying
code must observe queued bytes. Model HOLD/HLDA and LOCK arbitration. CPU
mode is selected before reset, never switched during execution. Qualify the
8088 configuration first; 8086 mode is not timing-equivalent to an IBM XT.

### Memory and motherboard

| Physical address | Decode / intended storage |
| --- | --- |
| `00000–9FFFF` | 640 KiB conventional RAM in addon SDRAM |
| `A0000–AFFFF` | Unclaimed baseline; reserved for a later EGA adapter |
| `B0000–B7FFF` | MDA aperture when selected, with adapter-defined mirroring |
| `B8000–BFFFF` | CGA aperture when selected, with adapter-defined mirroring |
| `C0000–EFFFF` | Selected option ROMs or expansion memory; holes remain unclaimed |
| `F0000–FFFFF` | System firmware window, reset vector included |

BIOS size and decode aliases are explicit profile inputs. Unclaimed reads return
`FF`; unclaimed writes have no effect. This deterministic choice is a fidelity
limit where actual bus residue matters. No hidden RAM or modern BIOS shortcuts
may occupy holes. Link user-selected firmware through an authenticated ROM
map; validate option ROM placement, headers, length and checksum. Supply an
original diagnostic ROM first. A legally supplied IBM-compatible BIOS and
DOS image are later boot-test inputs; neither is bundled implicitly.

The implemented byte router holds one accepted request through downstream
completion. It suppresses system-ROM writes, routes the video/option windows
to ISA, and exposes one byte storage port. `pcxt_memory.sv` connects that
port to the unchanged addon SDRAM controller using its CAS-2 100 MHz rate-3
path and one fabric stage after board input capture. Physical halfwords use
guest byte addresses shifted right by one; DQM preserves the other byte.
A separate reset-only loader writes the 64 KiB F0000 firmware window. The caller
holds motherboard reset through initialization and the last loader DONE. Warm
reset drains issued operations, suppresses stale CPU responses and preserves
physical refresh; cold reset restarts initialization. Board capture registers,
PLL phases, pads and routed setup/hold remain unqualified. See the
[storage interface and tests](../../cores/fes-pcxt/README.md#sdram-storage).

Local PIC (`20–3F`, A0),
PIT (`40–5F`, A1:0) and PPI (`60–7F`, A1:0) decode ignores A15:10. INTA selects
the PIC independently of address. The adapter supplies one setup, eight active and nine release
100 MHz clocks; address/CS remain stable through retirement of chip bus side
effects. This latency is not yet an original-board bus-timing qualification.
PIT pins advance from CPU guest enables divided by four through READY waits
and HLT. Its saturating one/two-step binary/BCD decrement uses direct constant-step
arithmetic and parallel digit borrows. SAT checks every 17-bit input against the
original serial equations. Internal registers precompute both encodings between
sampled falling count-clock edges; such edges cannot occur on adjacent fabric
clocks. Reset/inactive counters clear these candidates, and current BCD selection
applies at consumption. Induction checks candidate freshness at every consuming
edge. Scalar terminal-count flags are precomputed in the same stage and selected
in parallel with next-count data; original count/output register timing is unchanged. PIC inputs are PIT0, the XT receiver IRQ1 and ISA IRQ2–7. Channel 1
output requests DMA0 refresh; PPI PB0 gates channel 2.
Reset must cancel requests in the router and its downstream storage/ISA.
The imported PIC resolves circular priority using parallel per-level masks;
Yosys SAT checks equivalence against its original rotation equations for
arbitrary requests, service/mask vectors and nested modes. Register boundaries
and the motherboard's bus setup/active/release timing are unchanged.

Original `fes_dma8237.sv` (shared with pc386 in `fes-common`) implements, at its default parameters, the XT subset of the
[Intel 8237A](https://read.seas.harvard.edu/~kohler/class/04f-aos/ref/hardware/8237A.pdf).
Ports `00–1F` select controller registers through A3:0; write-only four-bit page
latches at `80–9F` use A1:0 (DMA2 index 1, DMA3 index 2, DMA1/refresh index 3).
Both ranges ignore A15:10. The shared byte pointer, base/current address/count,
TC status, masks, demand/single/block/verify, software block requests, DREQ sense,
auto-init and fixed/rotating priority are implemented. New services resolve
priority after CPU ownership is released; demand rechecks DREQ before each
byte. Low-address wrap stays
within the selected 64 KiB page. Master clear preserves address/count/mode/page
programming; read-clear TC status changes only once per accepted register read.

The motherboard grants ownership between completed requests, excludes live
CPU LOCK and the entire INTA pair, and backpressures CPU requests through READY.
A peripheral transaction and its RAM/ROM or ISA-memory half finish before
address/count advance; single mode yields to a waiting CPU between bytes.
AEN/channel/TC use the existing ISA fabric contract. DMA completion cannot
retire a CPU request. Each byte has a minimum five guest-enable budget plus
transaction waits. Pin-level HOLD/HLDA and original 8237 T-state timing remain
unqualified; compressed/extended-write and DACK polarity controls do not change
abstract handshakes. Memory-to-memory, cascade, illegal transfer type and DMA0
memory-write requests fault visibly; external EOP and ISA bus mastering remain
unimplemented. A fault stops the controller without advancing address/count or
retrying a committed device operation. Reset cancels pending work but does not
undo completed writes or peripheral reads.

PIT1 edges latch DMA0 refresh until service starts; an edge during a delayed
read can queue one further refresh. That latch output is the DREQ0 pin, so
the command register's DREQ-sense bit applies to it with the external DRQ pins. Read mode performs a memory read without
a DMA peripheral packet. This models guest-visible bus activity, not physical
SDRAM retention. The storage backend separately refreshes its own
SDRAM, including during warm reset. Do not replace floppy DMA with BIOS-level interception.

The implemented PPI wrapper uses mode 0 (`99h`), with PA scan-code input,
PB controls and PC equipment/status inputs. PB0 gates PIT2; PB1 ANDs PIT2 OUT
into the speaker; PB3 selects the low/high nibble of profile-supplied switch
levels; PB4/5 expose active-low parity/channel-check enables. PC5 reflects PIT2
OUT; PC6/7 are external error status hooks. Error latches, parity generation
and NMI routing are not implemented. Mode-set writes reset output latches;
port-C BSR and diagnostic output-mode readback are covered by tests. Reset
puts the PPI ports in input mode; the wrapper inhibits keyboard clock and
mutes speaker/check enables until configured. Disabled PA reads use `FF`.

The XT receiver synchronizes external clock/data, ignores leading-zero RTS,
then samples start-one and eight LSB-first data bits on falling clock edges.
It holds IRQ1 and pulls DATA low for busy/CTS until PB7 acknowledges; reads of
port 60h leave IRQ1 asserted. PB6 separately releases/inhibits CLOCK. PB7
clears the receiver without clamping those cable lines. The
single-byte VALID/READY serializer supplies 80 us CTS-to-clock setup, 40 us
high/low phases and at least 3 us data hold; clock inhibit pauses the frame.
READY stays low while PB7 holds the receiver clear, so an on-fabric producer
does not retire a byte that cannot raise IRQ1. A byte already accepted still
finishes its frame. Tests check timing, ordering, busy handling, held-clear
admission and reset. Integrated CPU runs read switch profiles `2D` and `73`.
The DOS profile translates settled FES HID snapshots into XT set-1 make and
break bytes with modifier ordering and typematic. ISO HID usage `0x32` (`#~`)
shares the XT backslash code `0x2b` with usage `0x31`. It combines the original
XT keyboard's control, alternate and keypad/navigation aliases and ignores
enhanced-only keys. A pending byte is held until the receiver accepts it;
eight settled snapshots can wait while the link is stalled. On overflow,
intermediate snapshots can coalesce, and the latest settled state is queued
once space returns. A slow handover between equivalent keys in different HID
rows can appear as a release and new press because the row protocol is not
atomic. A long inhibit resets
the frontend and gives BAT priority. Host keyboard use on a kit requires its
own exact-artifact acceptance. This is an XT interface, not an AT 8042.

Speaker transitions are integrated at 100 MHz into signed mono 48 kHz PCM
with a roughly 30 Hz DC blocker. Tests cover PIT tones, static-drive decay and
rapid modulation above the sample rate. This is a development filter; the
production shell audio connection and measured analog fidelity remain open.

### Graphics compatibility

CGA and MDA are separate implemented ISA display cards under
`cores/fes-pcxt/expansions`, using the registered endpoint and commit handshake.
Each owns VRAM, register decode and a shared original MC6845 timing/address
subset. The motherboard routes accesses through ISA with no graphics shortcuts.
The display fixture assigns CGA to logical slot 2 and MDA to slot 3, testing
coexistence; physical socket containment remains unqualified.

CGA owns the `B8000–BFFFF` aperture with 16 KiB mirrors and ten-bit `3D0–3DF`
I/O decode. It supports 40/80-column text, 320×200 four-colour and 640×200 one-bit
RGBI graphics, interleaved banks, palette/intensity, border, blink, cursor,
start address, status polling and light-pen latching. MDA owns `B0000–B7FFF`
with 4 KiB mirrors and `3B0–3BF` decode: 80×25 text with 9×14 cells, monochrome
attributes/underline, ninth-column continuation, blink, cursor and raster status.
Its printer interface is not implemented. Neither card generates IRQ/DRQ.
Both use a separately supplied normalized font ROM; no IBM glyph ROM is bundled.
See the [core README](../../cores/fes-pcxt/README.md#isa-display-cards) for the exact
ports, font layout, primary references and simulation coverage.

At 100 MHz the independent guest streams use fractional master-dot enables:
14.318180 MHz CGA and 16.257 MHz MDA. Their clock-enable decode compares the
current accumulator phase against the wrap threshold, without an addition on
the CRTC enable path. SAT checks phase and enable equivalence at every phase
value for both rates. With standard IBM register values the
complete rasters are 912×262 and 882×370; active regions are 640×200 (low-res
pixels repeated) and 720×350. RGBI, DE, active-high HS/VS, SOF/EOL are sampled
with each pixel enable, including blanking. Live palette/VRAM/register accesses
change the running raster without BIOS interception or frame reconstruction.
Each card captures its rendering inputs before colour selection. The complete
pixel/DE/sync/SOF/EOL snapshot is emitted one system cycle later; cadence and
pixel order are preserved. The MDA status nonzero predicate retains its original
bus-visible cycle. A prepared memory-write/byte-select register keeps VRAM
address/type decode off commit enables without adding a transaction cycle.
Symbolic checks prove the retimed stream and status behavior for arbitrary
inputs/reset, and the write eligibility at every possible endpoint commit.
The card stream feeds `pcxt_video.sv`, a shell-owned adapter into the existing
`fes.fabric.video.raster-rgb888` 1.0 interface. `pcxt_video_output.sv` selects the
unchanged shared Direct or Scanlines part behind the existing two-register
raster boundary. The Coleco-only native-pixel geometry/encoding stays unchanged.
Non-interlaced IBM CRTC programming is supported; interlace is flagged. Original
contention/wait-state timing, CGA snow and composite artifact colours need
separate modeling and qualification. MDA supplies no Hercules graphics.
A later EGA card requires planar VRAM, latches, write modes,
sequencer, graphics/attribute controllers and its own BIOS.

Guest raster generation remains independent of 720p60 output. The adapter uses
three packed banks in the existing dual-clock framebuffer helper and transfers
only stable publication/acknowledgement tokens across the 100/74.25 MHz domains.
Capture never writes the displayed or published bank. Complete surfaces swap
at output SOF; a pending third surface waits for ownership, and backpressure
skips a whole source frame. The scanout registers the packed read address before distributed M10K fanout,
then registers each 64 KiB bank's local RAM read before bank/palette selection.
This removes the global three-bank read mux from the RAM-to-register path.
Bank/subpixel/raster fields carry matching latency, preserving pixel timing. Source pauses repeat the last complete frame.
HOLD mutes RGB/aborts partial capture while raster timing and complete-bank
ownership continue. Coordinated resets are required in both domains.

CGA 640×200 RGBI and MDA 720×350 luminance scale by rational nearest-neighbour
DDA to a centered 960×720 viewport in the existing fixed 1280×720p60 raster.
CGA brown correction and MDA normal/bright luminance are applied before the
shared effect. CGA stores four bits/pixel; MDA stores two, preserving its three
levels. Both elaborated profiles reserve three 64 KiB banks. The diagnostic board shell
selects one output profile; the two-output machine simulation is not a
whole-device resource qualification. See the [core README](../../cores/fes-pcxt/README.md#shared-directscanlines-output)
for exact control/reset semantics, focused suites and diagnostic synthesis.

Physical containment and exact-shell Direct/Scanlines parts still require a
reserved regions and routed timing. The diagnostic `fes_pcxt_top.sv` supplies
100 MHz controller/capture clocks, a 74.25 MHz pixel PLL, coordinated reset
release, SDRAM pads and inline HDMI. `pcxt_machine.sv` and `pcxt_system.sv`
assemble CPU/motherboard, separate ISA cards, real storage and one video
pipeline; `pcxt_boot.sv` copies the original assembled diagnostic firmware
through the sequential 64 KiB loader before machine release. Its continuous
registered ROM read uses the existing completion-to-offer gap. Motherboard
I/O strobes and PIC/PIT/PPI chip selects are registered predictions of the
existing state/phase decode, preserving every active/release cycle while
removing that decode from the peripheral's same-cycle control path. Warm reset/HOLD
preserve storage/refresh; HOLD resets the machine and mutes video.
`python3 scripts/build_fes_pcxt.py --cache-root /absolute/cache` retains each standalone
diagnostic synthesis/route attempt under `build/diagnostic/fes-pcxt/`.
`python3 scripts/core_dev.py prepare --core fes.pcxt-dos --output out/pcxt-package`
uses the registered Quartus producer to create an installable RBF and manifest
under `build/packages/`. Export requires all declared timing seeds and the
independent repeat to pass; missing or failing internal timing blocks it.
The standalone nextpnr diagnostic's default seed-3 route uses fixed timing weight 2000 and criticality exponent 5,
with unchanged 100/74.25 MHz constraints and the phase-shifted HDMI output.
An explicit unsigned 64-bit `--seed` selects a reproducible diagnostic run; it
does not start a seed search. The
receipt binds that seed and all generated ROM/facts bytes. The producer preserves `gpu-run`'s ROCr
lease mask while removing only an identical redundant HIP mask; route settings
and visibility are recorded in the diagnostic receipt.
The [board diagnostic guide](../../cores/fes-pcxt/README.md#assembled-board-diagnostic)
defines the firmware, clock/capture choices, profiles and test coverage.
The existing Coleco/ST physical layouts are not admitted as PC/XT layouts.
The inline output changes neither linker/runtime policies nor the shared
fabric definitions. The installable package remains diagnostic. Its dated
acceptance record covers the named artifact's internal timing and hardware
diagnostic, while whole-board physical qualification remains open.

### Emulated ISA expansion ports

The backplane represents eight logical XT slots. These are virtual connectors;
this design does not drive physical ISA cards or supply 5 V electrical signals.
The preferred implementation extends the existing linkable multi-socket
expansion mechanism used by Apple II, Spectrum and C64. Independently built
ISA cards are composed into an exact frozen PC/XT shell before programming;
this is a full-chip RBF composition, not live partial reconfiguration. A
compile-in card is a simulation/bring-up option, not the intended expansion
product model. Changing cards follows the normal Stop, compose and Play path.

Reuse `expansion.ComposeSlotsContext`, exact-shell archive admission, sorted
`slot_index` composition identity and per-socket CRAM containment. Extend their
closed supported-target policies with proposed bus `fes.expansion.pcxt-isa`
1.0 and layout `fes.pcxt-isa.sockets/1`; these identifiers are not registered
today. Keep existing bus contracts unchanged. The Apple II request word cannot
carry ISA addressing, READY or DMA semantics; define and generate a PC/XT
request/response packing through mister-packages, then extend its consumers.

Eight logical XT slots do not guarantee eight physical link regions. Qualify
an initial layout with a small number of independently linkable sockets after
CPU, SDRAM and video placement budgets are known. Record exactly which logical
slot indices have physical regions; reject cards targeting any other index.
Reserve larger regions for graphics or sound only when demonstrated necessary.
Do not copy another core's rectangles or advertise eight routable sockets
without evidence. A layout change requires a new layout identity and rebuilt
cards against the newly sealed shell.

Proposed internal transaction interface:

| Signal group | Contract |
| --- | --- |
| Request | `valid`, memory/I/O/INTA kind, 20-bit address, byte write data, read/write, `aen`, `lock` |
| Response | Per-card `claim`, byte read data and `ready`; sampled only on accepted completion |
| Interrupt | Per-card IRQ requests routed to configured XT PIC lines |
| DMA | DRQ/DACK for channels 1–3, direction, byte handshake and terminal count; channel 0 reserved for refresh |
| Timing | Guest clock enable, ALE/strobe phases, reset and guest-cycle counter |

Hold requests stable through waits. Commit each write/read side effect once,
at completion; the INTA sequence is distinct from ordinary reads. AEN prevents
I/O devices from decoding DMA address cycles. Memory-to-device DMA reads RAM
then acknowledges the device; device-to-memory DMA latches the device byte
before committing RAM. Advance counts only after the entire transfer finishes.
Return DMA ownership at the specified guest boundary, respecting locked CPU
operations. Initial bus mastering is limited to the CPU and motherboard DMA.

Each card declares memory/I/O decode masks (including partial address decode),
IRQ and DMA wiring, ROM windows and wait behavior. Reject overlapping exclusive
decoders before reset and assert against multiple runtime read claims. Combine
IRQ/DRQ wires, not register data. Unclaimed I/O reads return `FF`. Preserve the
16-bit CPU I/O address while allowing each historical card's actual decode
mask; never globally truncate all I/O addresses to ten bits.

#### Linkable ISA card boundary

Keep the CPU, RAM controller, BIOS, PIC/PIT/DMA/PPI, shared media transport,
PCM mixer and output timing in the frozen shell. Put card-specific decode,
registers and device state inside each card's fence. Use the Apple II card
producer's frozen scaffold and named cart-region pattern, with PC-specific
pinned boundary registers and clock coverage. Shell routes and other socket
regions must remain unchanged when any one card is built.

The implemented shared registered request carries a transaction toggle, held
until completion. Each response echoes that identifier with claim/ready/data;
the shell ignores stale responses after reset or a preceding transaction.
Allow the known request/response register latency before deciding that an
address is unclaimed. A claiming slow card holds completion pending; it must
not receive a repeated write when the CPU remains in a wait state. Propagate
commit/retire back to the card so side effects occur exactly once. Idle socket
responses are zero, hence inactive claim/IRQ/DRQ, not a permanent CPU wait.
Guest bus phase enables remain distinct from fabric boundary pipeline cycles.

DMA requests and acknowledgements, terminal count, interrupts and audio cross
registered, explicitly versioned ports. Card audio goes to a shell mixer;
cards never own the HDMI or audio PLL. A graphics card additionally needs a
qualified pixel stream and bounded VRAM/SDRAM service at the socket boundary.
A storage card uses a bounded shell-owned block-buffer service. Both services
must reserve their interface and routing before the shell freezes. Begin
linkable-card qualification with an I/O/IRQ probe, then a DMA loopback card;
keep inline CGA/floppy bring-up available until those wider service boundaries
are qualified. The preferred endpoint is separately linked graphics, disk and
sound cards, subject to demonstrated resource fit.

Existing expansion manifests authenticate shell identity and payload but do
not describe ISA resource assignments. Add a versioned canonical card resource
descriptor, covered by archive identity, for memory/I/O decode masks, IRQ/DMA
routing and required shell services. Extend parsing/admission in the shared
linker and runtime, and selection in FogCast, before accepting those archives.
Validate conflicts against motherboard devices, built-in adapters and all
selected cards before composing; enforce the same constraints in RTL assertions.
Do not put unauthenticated resource sidecars beside an otherwise valid archive.

Reuse `ComposeSlotsROM` where its existing firmware mapping fits. Card-local
option ROMs require an explicit authenticated destination map and composition
order: the current generic ROM path rejects destinations inside socket fences.
Extend that contract deliberately if ROM splicing into card regions is needed;
never bypass it. Firmware linking must preserve every selected card's unrelated
bits, and card linking must preserve the system firmware map and other cards.
Graphics and output-part composition must also reject overlapping reservations.

Each new layout needs Python/Go agreement on socket regions and the generated
RTL packing, exact-shell mismatch and duplicate-slot rejection, permutation-stable
composition IDs, unclaimed-slot behavior and outside-fence corruption tests.
Then route probe and DMA cards independently against the same shell and verify
combined timing, all-card containment and whole-RBF readback. Rebuilding the
shell invalidates its old cards. The portable fabric and diagnostic probe have
host simulation and diagnostic synthesis coverage; physical linking and its
admission remain unimplemented. `make synth-fes-pcxt-isa CACHE_ROOT=...` uses
the shared authenticated tools, writes cell counts and source hashes under
`build/synth/fes-pcxt/`, and does not route or seal a package.

Proposed baseline assignments, with exact aliases governed by device models:

| Device | Conventional ports | Interrupt / DMA |
| --- | --- | --- |
| Motherboard DMA / PIC / PIT / PPI | `000–00F`, `020–021`, `040–043`, `060–063` | IRQ0 timer, IRQ1 keyboard; DMA0 refresh |
| DMA page registers / NMI control | Board-specific decode around `080–08F` / `0A0` | NMI mask and parity behavior |
| Game adapter | `201` | Timed analogue-axis discharge and button bits |
| MDA / printer | `3B0–3BF` | Display plus configured printer IRQ7 |
| CGA | `3D0–3DF` | No vertical-retrace IRQ shortcut |
| Floppy adapter | `3F0–3F7` selected registers | IRQ6 / DMA2 |
| COM1 / COM2 | `3F8–3FF` / `2F8–2FF` | IRQ4 / IRQ3 |
| Parallel adapter | `378–37F` | Configurable IRQ7 |
| Optional XT hard disk | Card-specific, commonly `320–323` | IRQ5 / DMA3, option ROM |

Baseline cards are CGA, a 765-compatible floppy adapter, 8250 UART, parallel
port and game adapter. UART and printer need bounded host queues and explicit
absent/offline status when no backend is attached. Joystick timing must use
guest time, not host polling intervals. An optional XT hard disk adapter is a
separate controller model; an IDE register bank is not an emulated IBM XT disk
controller. Later AdLib or 8-bit Sound Blaster cards are useful game extensions
but require their own sound, IRQ and DMA qualification. Base audio is PC speaker.

### FES integration and acceptance boundary

The host simulation now has an optional inline XT 765-family adapter with a
read-only command subset, IRQ6 and DMA2. Its byte service reads a 360 KiB raw
image from physical SDRAM `100000–159FFF`, beyond the guest's address map.
The PC/XT media profile connects a `fes.computer` 1.1 mailbox to an ordered
byte loader; the drive is present only after all SDRAM writes and a successful
CRC commit. Begin or eject hides the drive without resetting execution, and an
in-flight floppy read drains before an overwrite. Releasing execution with an
empty drive starts the BIOS; an initial image selected for boot must be committed
before execution is released. Warm reset retains the image; cold reset invalidates
it. CPU/DMA, media reads and host uploads arbitrate for the controller while
physical refresh continues. The image has 40 cylinders, two heads and nine
512-byte sectors per track. A pinned 8086-compatible FreeDOS image and GLaBIOS
form a separate whole-machine test for BIOS POST, keyboard BAT, the boot sector,
DOS prompt, directory listing and live eject/replacement. Both registered PC/XT
packages connect the runtime media ABI. Host simulation does not qualify a newly
built package on hardware; writes, persistence and flux images remain outside
this path.

Use `fes.computer` and implemented keyboard/audio/video services where their
contracts fit. PC floppy transport uses `fes.media.pcxt-floppy`; hard-disk
transport remains future work. Initial DOS upload populates the bounded buffer
before boot; later rotating-media events and sector transfers follow guest time.
Start with 360 KiB raw
floppies and explicit geometry. Model seek, motor spin-up, command/result phases,
IRQ6, DMA2, terminal count and write protection. Raw sector images cannot express
all copy protection; such games need a later flux/track representation.

Writable images follow FES's explicit library binding and persistence contract.
Serialize snapshots with in-flight DMA/controller operations; acknowledge eject
only after those operations drain. Stop mutes output and clears held host input;
warm guest reset, cold machine reset and physical Stop have distinct semantics.
FogCast owns selection and sessions; the runtime owns upload and FPGA lifecycle.

The transaction RTL lives under `cores/fes-pcxt/`; put a reusable CPU under
`cores/fes-common/rtl/x86/` only when implemented. A future BIOS/floppy producer
must authenticate firmware, character ROM, CPU mode,
adapter set, RAM geometry and disk-controller configuration. Resource estimates
must account for CPU microcode/prefetch, adapter VRAM, SDRAM arbitration, frame
capture, audio and reserved linkable socket fences. No fit or frequency is claimed.

Acceptance requires independent instruction/flag and bus traces for each CPU
mode, directed chipset/ISA tests with delayed acknowledgements, DMA boundary
and collision cases, and whole-machine firmware boots through actual SDRAM.
Graphics tests compare memory layouts, programmed timings, polling and pixel
captures; storage tests include boot, read/write, terminal-count errors and
complete saved-image byte comparisons. Use a legally supplied game matrix
covering booters, DOS CGA games, keyboard, joystick, speaker modulation and
raster effects; record exact versions and failures instead of claiming all
PC/XT games work. EGA and composite titles remain separate entries.

Host simulations establish only simulated behavior. A clean-source package
must subsequently pass synthesis, full routed setup/hold and clock checks on
the selected FPGA. Hardware diagnostics then verify the exact package's BIOS
boot, game input, HDMI, audio, disk persistence and Stop/relaunch under the kit
lease. Factory-image selection and exact-image acceptance are later FES decisions.

## FES PC/AT 286

The [PC286 development core](../../cores/fes-pc286/README.md) has two
separate simulation paths. The first-party core supplies its own 80286
address/fetch, bus, instruction decode and execution logic. The 12 MHz SPK286
speaker control remains available without sharing CPU execution with it.

The [Intel local-bus reference](https://www.dosdays.co.uk/media/intel/210760-002_80286_Hardware_Reference_Manual_1987.pdf#page=68)
permits back-to-back Ts/Tc cycles and repeated Tc on a READY wait. The native
bus can accept the next request at the same clock that completes Tc. The
address output is latched at Ts for the board adapter. It does not model
electrical CPU pins or the next-address presentation inside Tc. The address
unit retains the hidden reset CS base and limits sequential prefetch to the
code segment. The bus feeds six raw bytes and the instruction unit holds up
to three decoded instructions, following the
[Intel pipeline partition](https://bitsavers.org/components/intel/80286/1983_iAPX_286_Hardware_Reference.pdf#page=46).
The execution unit includes the bootstrap real-mode transfers, legacy ALU
and string operations, branches, stack, software interrupts and signed and
unsigned multiply/divide. A queued transfer stops subsequent decode
and holds sequential prefetch once the initial burst is complete. A
fall-through reopens the existing queue. A redirect replaces both queues at
target admission. The [Intel prefetch rule](https://datasheets.chipdb.org/Intel/x86/286/datashts/intel-80286.pdf#page=31)
sets a six-byte upper bound. The precise visibility of the stop signal
during refill is inferred from the cold-start traces.
The instruction unit can assemble a long instruction across fills without
reserving space for both the buffered bytes and the next fetch word.
The operand sequencer keeps address and byte lanes stable until READY and
can follow the first half of an odd word directly with its second Ts.
PUSHA, POPA, SGDT and SIDT can chain words on the last Tc. HOLD may
separate words and the sequencer retains the next address until admission.
The [experimental protected entry](../../cores/fes-pc286/README.md#experimental-protected-mode-entry)
uses the same three-word bus sequence for LGDT, GDT and LDT descriptor reads.
It validates the selector against the full eight-byte slot before any read.
The execution unit checks the descriptor and waits for any accessed-bit
store before installing the cache. A far jump uses the normal redirect to
flush prefetch and decode. The fetch unit clips the final lane to CS.limit.
Protected dispatch checks data and stack limits before the operand sequencer
can start. The DE10 producer enables this path in both the scheduled CPU
and the AT devices. DE25 leaves it disabled.

Setting PE preserves the real-mode segment caches. Protected port I/O
uses the same CPL and IOPL comparison as CLI and STI. INS and OUTS
use the protected string checks before starting each transfer through
the operand sequencer. Only real mode chains consecutive iterations
directly on the bus.

The protected dispatch checks the complete operand width against the
cached bounds and write permission. For expand-down data the lower bound
is one byte past the descriptor limit and the upper bound is FFFFh. The
17-bit lower bound preserves the empty segment when the limit is FFFFh.
Stack checks use the same bounds for complete frames and individual words.
The same type bit on code denotes a conforming segment. Calling it
keeps the caller's CPL and stack. A return uses the saved selector's RPL.
Segment loads defer POP's SP update and LDS/LES's register update until
the selector validates. String
instructions retain the source override and check each element before
issuing either operand. A fault preserves the prefix IP and the indices
and count of the next element. Taken near branches check CS.limit before
changing CX or SP. LAR, LSL, VERR and VERW use a separate read-only
descriptor lookup that reports visibility in ZF without filling caches.
The [FreeDOS protected guest](../../cores/fes-pc286/sim/pm286.S) exercises
the transition through normal DOS program loading in the native bench.

For event delivery the execution unit reuses the table sequencer
to read the IDT gate and its target code descriptor. The limit check covers
the full eight-byte slot. Gate type, presence, target offset and space
for the entire stack frame are checked before the first push. The handler
receives FLAGS, CS, IP and, for faults that supply one, a final error word.
The interrupted IP is kept separately from instruction retirement state
so a fault can restart an instruction while a software interrupt resumes
after it. Interrupt gates clear IF and trap gates preserve it. Both clear
TF and NT. Same-level IRET reads all three words without advancing SP,
validates the target descriptor and commits the return through the normal
redirect path. An invalid return can therefore fault on the original stack.

Failed double-fault delivery issues one shutdown status cycle with A1
low. HLT drives A1 high. Neither cycle needs READY. The standalone
processor waits for reset after shutdown. With protected mode enabled,
the native AT wrapper resets the processor at the end of that cycle,
leaving the clock divider, RAM and devices running. The experimental
[BIOS return path](../../cores/fes-pc286/sim/bootstrap.S) checks CMOS
register 0Fh before using the stack. For 09h it clears the byte, loads
SP and SS from the pointer at 0040:0067, restores DS, ES and the PUSHA
frame, then executes IRET. The [reset test](../../cores/fes-pc286/sim/native_shutdown_tb.sv)
uses the AT bus and the assembled ROM.

LLDT and LTR cache GDT system descriptors. LTR waits for its busy-bit
store before exposing the new TR. A selector with TI set uses the cached
LDT and preserves TI in selector errors. The execution unit checks CPL,
RPL and descriptor privilege separately. Software interrupts also check
the gate DPL. An inward gate reads SP and SS at offsets 2 + 4 × DPL and
4 + 4 × DPL in the current TSS. An outward IRET obtains them from the
last two words of the five-word frame. Both paths stage the code cache
while validating the new stack. The original CPL determines which FLAGS
bits IRET may change. Cached DS and ES privileges determine which data
selectors must be cleared on return.

A protected far transfer first resolves the operand selector. Code
descriptors, call gates, task gates and TSS descriptors have separate
privilege checks. Inward call gates use the current task’s privilege
stack. The CPU checks both stack ranges and copies up to 31 parameter
words in descending address order before saving CS and IP. Outer RETF
skips the inner arguments to find SP and SS and applies the same byte
adjustment to the restored SP. CALL and RETF leave FLAGS alone.

Task switches use ordinary operand bus transfers. After checking the
target TSS descriptor the CPU saves IP through DS at offsets 0Eh through
28h of the old TSS. The static LDT selector at 2Ah stays in memory.
CALL and IDT task gates retain the old busy bit and write a backlink.
JMP releases the outgoing task. IRET with NT set follows a busy backlink
and saves the outgoing flags with NT cleared. Each switch sets MSW.TS.
The CPU suspends sequential fetch while loading the incoming registers,
LDT and segment caches. A bad incoming selector faults in the new task.
A task gate can handle that fault even before SS is usable. A fault with
an error code pushes it on the incoming task’s stack before redirect.

The [DOS instruction tests](../../cores/fes-pc286/README.md#stack-transfers-and-flags)
also exercise XLAT, the byte arithmetic used in AAM and AAD, and the I/O
sequence emitted by ESC with an empty 287 socket.
Maskable INTR is accepted at instruction boundaries, with the STI and
stack-segment interrupt shadows and wake from HLT. A repeated string
instruction also accepts INTR after a complete element if another iteration
is due, following the [Intel REP algorithm](https://bitsavers.trailing-edge.com/components/intel/80286/210498-005_80286_and_80287_Programmers_Reference_Manual_1987.pdf#page=301).
The handler sees updated indices and count. IRET returns to the first
prefix, or to the next instruction if the comparison ended the repeat.
The bus presents
two normalized INTA requests and takes the second response on D7:D0,
with the intervening idle clocks and extra vector Tc from the
[Intel INTA timing description](https://bitsavers.org/components/intel/80286/1983_iAPX_286_Hardware_Reference.pdf#page=65).
HOLD is sampled on the CPU clock. An active transfer finishes and the
bus passes through Ti before HLDA rises. Both bytes of a split memory
or I/O word, the paired acknowledgements and both halves of a memory
XCHG retain the bus. The CPU can dispatch queued instructions during
the grant. HLDA falls one clock after sampling release and a new Ts
can follow one clock later. The scheduled CPU updates HLDA at the
same guest edge, using the previous committed state. See the
[refresh phase tests](../../cores/fes-pc286/README.md#refresh-phase-and-calibration).
Physical pin tri-state and explicit LOCK prefixes remain open.
Refill and dispatch alignment are working hypotheses calibrated to cold-start
captures. The immediate AL path uses three clocks in a running stream and
an extra clock at refill. A short jump redirects at the same time as a
taken conditional jump. Near and far jumps retain provisional timings.

For timing, published per-clock hardware observations take precedence over
instruction tables and emulator accounting. For example, the pinned
[86Box I/O handler](https://github.com/86Box/86Box/blob/e3e60363b09eee6e9573687056ce2a0c76c4f01c/src/cpu/x86_ops_io.h#L21-L72)
charges IN and OUT separately and accounts for prefetch, while
[MAME's i286 model](https://github.com/mamedev/mame/blob/148ff819fe7d13dde7a208f65566f4e747b5f3c5/src/devices/cpu/i86/i286.cpp#L93-L135)
uses an instruction timing table. These help check architectural behavior
and identify timing questions. Neither accounts for this particular capture's
exact Ts/Tc transitions or qualifies a physical AT audio result.

In the FreeDOS fixture, the test ROM and model provide a read-only disk
endpoint and an initial sector in RAM. The guest loader executes the normal
FAT boot code, loads the kernel with software-interrupt calls and transfers
control to it. The data, stack and vector transactions pass through the CPU's
local bus. The fixture verifies the loaded and relocated kernel, reaches
the FreeCOM prompt, and uses the BIOS keyboard ring to enter a command
that reads a file from the floppy. Diagnostic BIOS services and the
testbench-managed BIOS tick count are not an AT controller, interrupt
timing or graphics validation.

The opt-in private game probe attaches a CHS fixed disk to that fixture.
It forwards native CPU I/O and VGA window accesses to the existing VGA,
ISA sequencer, PIT, PICs and port B RTL. Timer IRQ0 now enters the guest
BIOS through the PIC and native INTA cycles rather than a host BDA write.
The backend runs at a separate 100 MHz
simulated fabric rate and can stretch the native CPU's READY wait. The
diagnostic option-ROM path uses a 286 build of LGPL VGA BIOS with VBE and
PCI disabled, not the PC386 firmware artifact. The PC-speaker trace
records simulated port B writes and speaker edges on the common timebase.
It is not a measurement of a physical AT.

The native fabric adapter `pc286_at_bus` connects the local bus to
the 286 motherboard `pc286_at`. It applies the board's A20 mask to memory while
preserving the high reset-ROM decode, and maps the 286 byte lanes to ISA
byte and word requests. Each CPU INTA uses one ISA byte slot. The
motherboard suppresses normal I/O strobes for that slot and routes the
strobe to the PIC. The dedicated `pc286_neat_io` sequences the two BCLKs
per SYSCLK, wait fields and command delay. `pc286_neat_refresh` requests
HOLD from PIT1 and drives port B bit 4 on the refresh grant. The
[board profile](../../cores/fes-pc286/README.md#at-bus-and-refresh)
documents the C&T register subset. The PC386 decoder and devices are
unchanged. The fabric bench runs a guest through PIT IRQ0 and IRET,
reads a 512-byte boot sector with ATA PIO, verifies it in RAM and
executes it. The FreeDOS fabric test uses a variant of the test ROM
that installs the IVT and BIOS Data Area. Its read-only BIOS drive A
translates the pinned floppy image's CHS calls into ATA LBA reads on the
same board. The drive 80h variant reads CMOS type 47 geometry, executes
the MBR and boots the FAT16 partition from LBA 63. Keyboard events pass through the shared 8042 and IRQ1 to
the guest BIOS keyboard ring.

In the [protected AT simulation](../../cores/fes-pc286/README.md#protected-at-system-simulation),
`pc286_system` passes `PROTECTED_ENTRY` through the machine to the bus and
motherboard. The bus enables CPU-only reset on shutdown. The motherboard
decodes the shared floppy controller at 3F2h, 3F4h, 3F5h and 3F7h and routes
IRQ6 to the master PIC. ATA retains 3F6h. Both the RTC and controller report
one empty 1.44 MB drive. The controller has no DMA or media connection.
The simulator uses the existing cascaded PIC, RTC IRQ8, 8042 and ATA IRQ14
without host I/O emulation. The board and scheduled CPU keep this option off.

The native VGA bench has 4 MiB of memory with CMOS size reporting and
8042 A20 control. Its BIOS reserves the last KiB of conventional memory
and runs INT 15h block moves on the CPU using LOADALL and REP MOVSW.
`fes_286_loadall` stages 51 reads from 800h through 865h before committing
the real-mode registers and hidden bases together. SMSW and SGDT expose
the machine status and global table saved by a 286 XMS manager. SIDT
reports the default interrupt table. PE remains clear. Fetch byte lanes follow
the physical address even when the code base is odd. A segment reload
restores the ordinary paragraph base. The supported descriptor types and
timing assumptions are documented in the [core guide](../../cores/fes-pc286/README.md#vga-keyboard-and-speaker-through-the-native-at-bus).

`pc286_vga` steers A0000h through BFFFFh into the VGA
memory FIFO. A1 selects the half dword and the CPU lanes select bytes.
A write completes at FIFO acceptance. A read drops its request on acceptance
and holds the CPU until the single response returns. The testbench supplies
RAM, ATA backing and the two DDR ports. It samples port B at the ISA strobe
and counts completed mode 13h frames. The older diagnostic game fixture
forwards INTA pulses directly to its PIC and uses BIOS disk and keyboard
services.

The VGA bench and the DE10 package share `pc286_machine`. The latter
uses `pc286_system` to connect the GP mailbox, key event port and storage
endpoint. `pc286_memory` translates the aligned 16-bit beat onto DDR port 0
with the 96 KiB ROM in front. DDR port 1 serves VGA. The capture, presenter,
session plane and ATA disk share DDR port 2. Stopping waits for bus grant,
memory idle and ATA writer drain before holding DDR. The CRC pass can
use port 2 with the CPU in reset. Speaker duty is accumulated over each
48 kHz interval, DC filtered and sent to the I2S output. The board clears
4 MiB guest RAM and 2 MiB of VGA storage before the first CPU tick, then
initializes the VGA option ROM and boots drive 80h. The fixed 12 MHz
profile has no machine settings. The ATA disk uses the per-game media
save path. The [producer](../../scripts/build_fes_pc286_quartus.py)
binds firmware hashes and a nonzero design ID, checks the scheduled
CPU against RTL and requires two matching timed builds. General DMA
arbitration, NMI and protected mode remain open.

## FES RISC-V

`cores/fes-riscv` places the original first-party RV32I CPU
(`cores/fes-common/rtl/riscv`: `fes_rv32_cpu`, `fes_rv32_csr`, `fes_rv32_alu`)
on the shared `fes.application` 1.0 shell with `fes.gamepad` 1.0 and the
fixed 720p raster. `fes_riscv_system.sv` owns the bus: 32 KiB of byte-lane
M10K RAM at 0 initialised from the checked-in firmware lane images, a
160x120 RGB332 framebuffer at `0x1000_0000` read by the raster through the
lanes' second port, and the I/O block at `0x2000_0000` (buttons, frame
counter, 64-bit `mtime`/`mtimecmp` timer interrupt, vertical-blank flag with
an optional external interrupt, identification and software interrupt).
Other addresses fault. The CPU, memories, raster and I/O share the 74.25 MHz
pixel clock; there is no second clock domain and no DDR.

The CPU separates result capture in EXEC from completion in COMMIT. ALU,
address/PC, branch, alignment, store and CSR operands cross that register
boundary before side effects. This adds one execution cycle per instruction
while preserving the shared pixel clock and precise instruction completions.

The firmware is hand-written RV32I assembled by `cores/fes-riscv/firmware/assemble.py`
into `firmware.hex` and four lane images. Source, assembler and images are
pinned producer inputs, and `scripts/build_fes_riscv.py` re-assembles the
source and refuses images that differ. The producer authenticates
`cores/fes-riscv/toolchain.lock`, synthesises with M10K enabled (MLAB, DSP and the HPS SDRAM
bridge forbidden), runs a bounded first-pass HeAP seed search that stops at
the first placement meeting 74.25 MHz, validates the shared board, PLL and
I2C evidence and exports a format-2 package (`fes.riscv` 0.1.0, profile
`fes-gp-v1`). Output is `build/fes-riscv/`. `make sim-fes-riscv` covers the
CPU against an independent model, the firmware images, the system through
its HDMI pixel stream and the board shell through the mailbox. The system
case checks every static output pixel against the complete scene for 600
consecutive frames while the CPU and timer run, excluding the animated box.
The CPU
contract is [its README](../../cores/fes-common/rtl/riscv/README.md); the
machine contract is [the core README](../../cores/fes-riscv/README.md). FES
registers the recipe as package-only; the factory image does not select it.

The default placement order is seeds 1 through 8. For a package study with a
single declared route attempt, invoke `scripts/build_fes_riscv.py --single-seed 1`
(or `build(..., single_seed=1)`). This routes only that seed; a miss fails the
build without trying the remaining ladder. The selected seed order is part of
the functional build identity and `qor-ranking.json` records the one-attempt
budget. A placement seed is independent of the input data or firmware selected
by a benchmark study.
