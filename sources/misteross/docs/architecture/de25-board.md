# DE25-Nano Architecture and Embedded Control

Part of [Current build architecture](../architecture.md).

## Embedded control endpoint

The shared package reader recognizes Nano format-3 `cpu-csr-v1` held-ROM maps:
one required `fes.embedded.rom` 1.0 interface and a 4/8 KiB firmware source,
with no bitstream destinations or physical addresses in the map. Its payload
stays unchanged and the source is delivered separately by a compatible native
runtime. Cyclone V maps and linking retain their existing rules. This structural
recognition does not register a Nano programming profile or establish physical
activation support. The explicit held-ROM diagnostic producer exports format 3
with a size-bound map and unchanged FPGA payload; ordinary diagnostic variants
retain format 2. The separate firmware source is selected by the native runtime.

The experimental `fes_embedded_control` component supplies immutable build/ABI
identity and generation/cookie-bound drain for one single-ID AXI read port.
Its CSR constants come from the separate `fes.fabric.embedded.control` package.
It holds an offered AR through disable, drains accepted bursts, and makes read
protocol faults sticky. It is single-clock; board interconnect/CDC, DDR window
validation, global containment, scanout and Nano pin/clock/reset glue are not
provided. No shipped core or production producer includes it. The standalone
`prototypes/embedded_control/producer.py` producer creates a format-2 functional
input record, derives its 128-bit ID with the existing `build_identity`, and
passes that ID and an explicit experimental ABI value into a simulation top
that instantiates the endpoint. It emits a host executable and diagnostic
descriptor under FES `out/`; verification compares the record, artifact hash,
live identity and held-read drain. The FES native integration check reads the
same descriptor and exercises the Go control adapter against that model.
This is an experimental simulation, not a package, RBF, authenticated toolchain
seal or board producer. FES also integrates its Verilator
test with the portable firmware adapter and actual prepared TF-A C functions;
see the [contract](../../../mister-packages/docs/embedded-control.md) and
[verifier](../../../../platform/embedded/firmware/README.md). This simulation is
not an RBF, timing result or hardware acceptance.

The separate `prototypes/embedded_control/verify_window.py` simulation connects
the endpoint to a fixed XRGB8888 window source. It renders the actual tenfoot
App/Presenter, stages those pixels through the native `scanout.Surface`, and
checks every returned pixel against an independent external AXI memory model.
Requests stop at each row and 4 KiB boundary; padded rows do not enter the pixel
stream. Full frames may repeat within an admitted reader generation. A partial
or aborted frame requires a strictly newer admitted generation before restart;
the endpoint exposes that generation directly to the source. A frame-complete
event is only delivery, and never supplies the endpoint's generation/cookie
drain acknowledgement or permission to reclaim memory.
Resetting only the window cannot adopt a previously active endpoint; losing
only the endpoint generation poisons the still-owned window source.

The model covers held addresses, consumer stalls through the final beat,
four outstanding reads, missing/error/stale responses, rejected stops, reset,
and reuse only after actual response drain. Invalid windows offer no read.
Its functional record binds the RTL, parameters, actual renderer executable and
both frame images. A digested sidecar records the selected first-party renderer
source closure within the existing functional-record size bound.

The real Nano Avalon adapter now has a separate `hps-ddr-window` diagnostic
backend (`0x10203042`). It connects this source to a fixed 1280×720/5120-byte
stride, 4 MiB bus window and an IEEE CRC32 sink. CPU START must match the enabled
reader generation and carry a fresh cookie. STATUS latches the frame generation,
cookie, byte counts and CRC together; completion grants no reader drain. Up to
four reads use the same AXI endpoint and its actual disable/drain ledger. The
new native `scanout.WindowReader` checks the live identity and geometry, submits
each command once, verifies full counts and expected CRC, and checks ownership
again before publishing a result. Uncertain operations retire it and leave
memory and containment with the platform. The integrated host model exercises
the actual Avalon wrapper and native driver, including corruption, coherent
observations, cancellation, concurrency and owner changes after completion.

Backend/window/profile and both window RTL units enter the sealed board source
closure. Generated handoff verification checks those installed bytes and the
four-read issuing contract. The dedicated native cold path binds the full
4 MiB reservation through secure firmware and retains it until reboot.
The [matched full-width diagnostic](../../../../docs/validation/2026-11-04-de25-fullwidth-window/README.md)
passes one 3,686,400-byte frame, reader/master drain and hardware bridge closure
on TRWU8CBL. Its FPGA producer uses 256-bit HPS reads and retains both 128-bit
response halves in the endpoint's drain ledger. Pixel-clock crossing, HDMI,
buffer reuse and registered Nano admission remain unfinished. Physical evidence
applies to the exact producer and native sources named in that record.

The opt-in `prototypes/embedded_control/fes_embedded_menu_scanout.sv` now
connects the existing menu video/FIFO to that owned read endpoint. Unlike the
window CRC sink, this path produces the actual 1280×720 RGB/sync stream. Two
4 MiB slots in one fixed 8 MiB arena supply packed XRGB frames. An explicit
Start requires an observed endpoint retirement and a newer live generation;
submissions alternate slots and use strictly increasing nonzero sequences.
The existing `COMPLETE_FRAME_ACK` mode acknowledges only a fully scanned frame,
including its final pixel. Underflow blanks missed pixels without shifting the
remaining stream and cannot acknowledge an incomplete submission.

The shared pipeline's ports use one qualified pixel clock. The board producer
now has an explicit `hps-ddr-menu` personality, described below; its matched
native boot selection and physical HDMI qualification remain open. The existing
4 MiB window profile cannot authorize this 8 MiB source. The runtime keeps both slots
pinned, publishes immutable pixels before submission, and waits for the new slot's
complete-frame acknowledgement before updating its predecessor. Local Quiesce
stops new frames, preserves a stalled command and drains the menu reader before
reporting Stopped. It neither disables the owned AXI endpoint nor grants memory
reclamation; firmware's endpoint/all-master stop and bridge closure still follow.
Ownership loss, invalid submissions and an uncertain source reset cannot create
a new session. Faults blank RGB and require containment rather than replay.

`verify_menu.py` runs actual Tenfoot-rendered/native-copy frames through that
source, the real menu video/reader, embedded endpoint and Nano 128/256-bit DDR
adapter. Its independent memory/raster model checks every active pixel, page and
slot bounds, complete-frame acknowledgement, normal backpressure, stalled stop,
underflow, bus errors, stale submissions and video-only reset. A prefetch-time
acknowledgement mutation must fail, and a one-slot reservation must offer no DDR
read. The only menu-reader derivation is the existing guarded M10K-to-M20K RAM
hint replacement. Verilator suppresses inherited empty-pin and unused-signal
style warnings; functional warnings remain fatal. This is a host simulation,
not a compiled Nano package, physical HDMI result or runtime admission grant.

The separate private `fes_embedded_menu_control.sv` now binds that source to
relative CSR commands in the upper aperture: generation/sequence/slot staging,
Start, Submit and Quiesce, plus coherent STATUS/result and fixed geometry reads.
Its FMS1 layout and `0x10203043` test ABI are experimental; no registered package
or production profile selects them. The host top's opt-in CSR mode shares the
existing endpoint response channel and the same qualified pixel clock.

The native `scanout.MenuPresenter` now drives those controls through injected
platform ownership, memory and register hooks. It copies only the spare slot
through `Surface.Present`, orders publication, then submits once and waits for
full display completion. Once the preceding frame completes, CSR submission
capacity stays available through repeat-frame prefetch. One accepted descriptor
is held until the video side can consume it; a second outstanding descriptor
rejects. Staging-register changes cannot alter that pending descriptor. Stop or
ownership loss discards the pending handoff without releasing either slot.
Stop must complete local Quiesce before the existing
endpoint Disable/drain. Both slots stay pinned and firmware's independent
all-master stop/bridge closure is still required. Unknown ownership, partial
copy/publication, uncertain commands and failed stops retire without replay.
The explicit native menu diagnostic selects a matching sealed Nano package;
ordinary appliance and physical display acceptance remain separate.

`nativefabric.MenuSession` now requires its own compiled source/control/memory/
access contracts, an ordered boot-pinned 8 MiB arena and the same owner's fresh
completed transfer. It supplies the presenter's private CSR and memory hooks,
then independently requests the existing firmware master-stop and bridge close.
The menu ABI's maintenance-held register is `0xcc`; the board selection derives
it from the same static hold that drives its maintenance reset output. The C
helper accepts only the explicit ABI/8 MiB pair. Native ownership/failure tests
inject secure responses; separate actual C/RTL tests check active and already
locally drained stop, wrong geometry and lost ownership. No test grants physical
DDR, HDMI, memory release or menu storage/reconfiguration acceptance.

The opt-in board producer selects `--reader-memory hps-ddr-menu` with HPS-first,
the reviewed board revision and the exact `0x95000000` / 8 MiB arena. It installs
`fes_de25_menu`: CPU Avalon control stays on the existing 100 MHz clock, while
the shared video/reader/width adapter uses the existing 74.25 MHz pixel clock.
The HDMI wrapper exports its qualified pixel reset. The generated video export
selects the menu's RGB/sync, while Platform Designer connects its read-only AXI
port to the retained HPS DDR adapter. Source/generation checks reject changed
clocks, reset/video exports, widths, master inventory, FIFO derivation or source.
Explicit parent clock/reset bridges supply that clock owner to generated
interconnect; their complete generated parameters and connections are checked.
Its distinct private HPS profile and canonical functional identity bind those
files, two-slot geometry and clock/timeout parameters. It registers no normal
FES menu programming profile.

`fes_de25_menu_cdc` carries one complete CSR request and response using a
four-phase handshake. Both packets remain stable until acknowledgement returns.
The CPU-side timeout is 1,048,576 clocks (about 10.49 ms at the declared rate).
After first use, pixel reset or timeout permanently retires that bridge; later
calls return an error. A timed-out request is uncertain and may have executed
once; timeout is neither cancellation nor drain. Backend reset waits for the
old request to withdraw before accepting another, so reset cannot replay it.
Error replies also return `0xffffffff`, which the existing native identity and
status checks reject, because generated upstream masters may discard Avalon
response codes. The error bit therefore remains physically observable in data.
The 45/33-bit packets have explicit 10 ns flight/skew bounds; only the three
first-stage control inputs and four raw reset-release ingress pins are cut.
Second stages, reset recovery/removal and HDMI output paths remain timed.
The menu has its own constraints because its predecessor's unused video logic
may be pruned; existing computer/window constraints are unchanged.

`prototypes/de25_board_control/verify_menu.py` tests that actual board module at
the 100/74.25 MHz ratio with independent memory/raster checks of actual Tenfoot
frames, three submissions, local stop and owned endpoint drain. It also checks
640 exact CSR packets over five phases and stopped-clock/reset failure cases.
Removing the reset re-arm fence or timeout must fail a negative control. The
standalone board verifier includes these checks. This is host simulation;
generated HPS AXI clock-crossing simulation, routed timing, matched native boot
and physical display/input remain separate gates.

The same verifier now runs the actual native presenter with race detection
against the CSR/video/DDR model. CPU writes populate independent model memory,
whose published bytes and output pixels must equal actual Tenfoot renderings.
It rejects writes into a currently fetched slot or outstanding DDR request.
The direct video checks retain their independent final-pixel/early-ack negative
control. Source-only reset, held addresses, corruption, callback failures and
concurrent/replayed calls supply no frame, drain or memory-release receipt.

The separate `prototypes/de25_board_control` overlay builds a private copy of
an explicitly selected DE25 ZX81 diagnostic producer and adds an Avalon
aperture for this endpoint. It includes its adapter and endpoint sources in
the board producer's existing source/vendor fingerprint, and supplies that
same fingerprint to the computer and embedded-control endpoints. The fingerprint
also binds the overlay's version-1.1 computer transport and generated register
headers. Its read-only fetch count/address sample actual Z80 bus activity,
preserve the count across execution Hold and add no clock, master or GP opcode.
The generated component HDL must match those installed source bytes. This
observation measures fetch cycles rather than retired instructions or video.

The overlay also owns the board-local capture HDL. Its system token owner uses
the computer's already qualified 100 MHz Platform Designer reset; its pixel
token owner and readiness synchronizer share one local pixel release chain.
Both resets assert asynchronously, including with stopped clocks, and release
on their own clock. The source-bound timing file rejects the removed private
release chains, removes their obsolete ingress cuts and retains recovery/removal
checks on the shared reset fan-out. Execution Hold does not reset or reclaim an outstanding
frame bank. A transport reset retires the enclosing computer epoch rather than
manufacturing a new ready session. Writer-control induction and full video
comparison cover identical qualified release inputs; the actual board ROM model
separately checks the enclosing reset wiring and stopped-clock retirement with
a broken-wiring negative control. The outer HDMI wrapper and vendor reset
controllers still have separate release cones; no reset-domain rule is waived.

The capture's external RGB/DE/sync mask is qualified in the pixel domain by
the same reset that owns scanout state. No direct system-reset mask reaches
those signals. Asynchronous assertion remains available with stopped clocks;
release waits for pixel edges. This closes a direct system-clock data path to
the HDMI pads without a reset-to-output timing exception. Pad skew/load and the
complete external timing contract remain separate qualification work.

Its source-bound SDC forwards the actual pixel PLL clock to the clock pad and
requires all 27 RGB/control pads to meet the ADV7513 Rev B receiver minima,
1.8 ns setup and 1.3 ns hold, including every launch source. Exact clock/target
and pad inventories reject missing constraints. This receiver-only requirement
has a zero board-skew reference; actual board skew/loading and the inherited
vendor clock-voltage discrepancy remain unresolved. It lets the fitter repair
receiver timing without claiming external electrical or board qualification.

The captured HDMI wrapper qualifies the asynchronous interrupt through two
50 MHz stages using the existing configuration reset. Only its first D pin
has an asynchronous-input exception; the second stage and divided-clock
consumer remain timed. A guarded initializer change waits for actual busy
entry before accepting completion, preventing a stale `END` from completing
a newly asserted `GO`. Its byte controller, divider and register table retain
their captured bytes. Original/derived source hashes enter verification.
The actual wrapper/reset and process-synthesized control circuit are tested
with an open-drain bus model, NACK retry, IRQ reinitialization, reset mid-transfer
and negative controls for both repairs. Digital circuit modeling does not
establish Quartus circuit equivalence or board I2C timing/loading.

The reviewed ROM/HPS-DDR variant declares the 100 MHz association on both reset
bridges. Platform Designer consequently shares the memory reset-request
controller's reset and early request with the peripheral devices through an
owned combinational bridge. The memory reset output itself asserts on a clock
edge, so its early asynchronous request is required to contain devices with
stopped clocks. Both inputs must clear before release. Its OCM reset/request
connections and complete sequencing parameters are checked in generated HDL;
the remaining peripheral controller synchronizes interconnect reset on both
edges. This preserves memory reset sequencing while removing the independent
peripheral asynchronous release. Native context verification binds the helper
and the generated ownership evidence. This does not qualify vendor maintenance
or outer HDMI reset reconvergence.

The separate ROM stream prototype buffers one 4 KiB or 8 KiB image in
synchronous FPGA RAM. It accepts complete little-endian 128-bit beats with
backpressure and exposes no read bytes until exact length, final-beat position
and IEEE CRC32 agree. Abort, lost execution Hold, a repeated Start or bad CRC
retires the image until reset. The portable ZX81 machine's explicit
`EXTERNAL_ROM` parameter selects its one-clock ROM read input; the default
internal and linked-ROM paths retain their existing source and address decode.
The simulation wrapper holds the real ZX80/ZX81 CPU through image admission,
then checks a streamed program's RAM write and HALT. No physical producer
selects that wrapper. The standalone verifier supplies only its synthetic
streamed image; it requires no bundled ZX81 firmware file, and the internal ROM
stays blank. A relative ROM CSR wrapper now joins the receiver to a
freestanding C firmware transfer. The shared fabric definition supplies
its C/Verilog offsets, identity, FIFO and status constants. Secure code must
supply owned, bounded MMIO hooks under its lifecycle lock; the transfer copies
the input, checks its CRC, brackets accesses with live ownership and verifies
held completion and build identity. It performs no CPU release, bridge opening,
retry or automatic cleanup. The opt-in strong cold provider connects the transfer
to the existing computer control-opening gate under its secure lock. Version-2
program bindings capture a fixed ROM extension and bind an aligned image within
the existing configuration reservation; SHA-384 checks the private input before
endpoint access. The gate returns success only after ROM completion, and uses
its existing containment path on failure. Model tests run that actual provider
include and gate against the RTL with injected platform/digest operations. No
generated cold profile enables the ROM binding, and ordinary native retained-
package admission remains incomplete. The producer's explicit `--external-rom`
variant adds the real computer/ROM conduit and a 128-byte slave at peripheral
offset `0x10500`, with a distinct HPS-first ROM diagnostic profile. It refreshes
the three reviewed machine/clock/mailbox files from the overlay revision and
names them in the canonical source roots. Generated-interface checks require
the exact slave, no new master, the same 100 MHz clock/reset and held ROM path.
The machine's rational clock defaults retain 1625/13056 at 52.224 MHz; DE25
selects 13/200 at 100 MHz. The board model exercises actual Avalon peripherals
and mailbox Run/Hold, with a separate reset gate for unloaded or failed ROM.
This source/model integration is not routed timing or a physical ROM result.

The board overlay also has an explicit `--sealed-computer` export choice for
the reviewed HPS-first CPU-fed ROM variant. It declares the existing
`fes.computer` 1.0 ABI and the shared `de25-native-computer-v1` compatibility
profile, with separate retained firmware. That choice and both shared
definitions enter the pre-synthesis functional identity, so its package and
build ID are distinct from the embedded diagnostic export. This is a package
candidate from the private two-revision producer; normal Nano boot/firmware
activation and physical acceptance remain separate and incomplete.

The fingerprint is diagnostic, not the canonical record or a sealed package identity. The
overlay records its board and overlay revisions separately. Generated handoff
checks the 256-byte peripheral-relative window, its clock/reset and the JTAG
route; a JTAG address is not a CPU physical address. The default on-chip responder
exercises held addresses, partial bursts and faults without DDR. The explicit
manual DDR variant routes the same control/drain endpoint's read-only AXI port to
the HPS memory adapter. It bounds each snapshotted request to a compiled bus
window and one 4 KiB page, permits one burst at a time, and uses actual AXI
response/error/backpressure signals. Backend, window and distinct control ABI
enter the source/vendor fingerprint and canonical functional identity. Its
generated interface and HPS route are checked separately from its external-bus
RTL model. The board's read-width adapter emits aligned 256-bit HPS transfers
and returns each response as two ordered 128-bit beats to the portable reader.
Its buffered upper half remains in the original reader's outstanding ledger;
raw response validity remains visible while empty so it cannot create a false
drain acknowledgement. Manual DDR requests require 32-byte alignment and an
even number of reader beats. The fixed frame retains its full byte count and
CRC contract. DDR mode disables the unused coherent F2H hard interface and removes
its maintenance manager/translator. Holding that manager in reset otherwise
lets synthesis prune its connection while leaving an enabled hard port
unconnected. Both remaining maintenance JTAG managers stay in reset through
checked generated routes. The inherited probe retains independent cancellation/drain requirements;
its actual Avalon RTL is tested with the native firmware stop helper. This
structural and model evidence does not prove complete master containment,
firmware operation, physical
MMIO, a Nano profile, reset lifetime or production admission. The overlay never
programs hardware. The hardware-independent verifier also exercises the same
Avalon adapter through the native Go control code.

The overlay's explicit computer model selects the captured ZX81 (default) or
ZX80 machine logic. ZX80 also derives its firmware from the reviewed combined
ROM into the decoder's first 4 KiB; a different source layout rejects. Both
retain the diagnostic's built-in 16 KiB RAM and existing HPS/DDR/master envelope.
The model enters the functional fingerprint and canonical record before
synthesis. Artifact verification checks the model macro and actual firmware
copies; the native computer RTL verifier applies the same selection. Neither
variant registers an ordinary Nano profile or establishes physical acceptance.

The diagnostic uses the standard Quartus Pro compile tasks separately, from
IP generation and synthesis through every fitter stage, signoff timing and
assembly. Each task has a 120-second limit, heartbeat and retained log. Failed
tasks stop sealing and terminate only their owned process group. The recipe
accepts an explicit 1–16 compiler worker limit, binding the selected count in
the project, functional record and build receipt. The default is two workers.
It changes no timing constraint, seed or optimization mode. Its canonical record
binds this bounded flow and the actual `quartus_syn` executable.
The [physical diagnostic](../../../../docs/validation/2026-10-30-de25-embedded-control-hardware/README.md)
checks that endpoint and its local responder on one exact DE25 SOF through JTAG;
it does not change the physical-DDR, firmware or package-admission boundaries.

## DE25-Nano board diagnostic

The standalone [SH-4 diagnostic](../../cores/fes-common/rtl/sh4/README.md)
uses a registered, little-endian memory interface. Its 8 KiB M20K instruction
cache overlaps fetch with execution. The 16 KiB M20K operand cache supports
write-through and copy-back modes. The pipelined MMU uses a 64-entry UTLB
and four-entry ITLB. Exception vectors and the RTE delay slot let the guest
populate the TLB and retry faulting accesses. The SH7091 wrapper adds
interrupt arbitration, timers, RTC, bus-state and DMA registers, and bus
ownership for CPU and DMA traffic. The DE25 virtual-pin diagnostic uses
a 2 KiB unified M20K memory. The combined build selects the external-memory
interface and attaches the Holly frame renderer.

The [Dreamcast Holly tile diagnostic](../../cores/fes-common/rtl/holly/README.md)
uses M20K for a 32×32 tile with color and reciprocal depth. The rasterizer
uses DSP products to set up edge and depth planes, and walks the tile with
incremental coverage and depth. The combined diagnostic takes TA words
from channel-2 and Sort-DMA and stores opaque and textured translucent
triangles in M20K. Its texture cache shares the external PVR port with
CPU/DMA traffic and 640×480 RGB565 framebuffer writes. The frame-complete
interrupt follows the last accepted write.
The simulator supplies ROM, RAM and an 8 MiB shared VRAM pool. The
[DE25 Dreamcast VRAM diagnostic](../../boards/de25nano/dreamcast/README.md)
maps the same 8 MiB window to FPGA-side LPDDR4 bank B. SH-4 and DMA traffic,
the texture cache and framebuffer writeback use the same 256-bit AXI adapter.
Both Dreamcast apertures resolve to the interleaved physical layout. AXI
functional simulation exercises this adapter with independent stalls.

The standard DE25 pc386 build has separate 486SX and 486DX models. The SX
disables x87; only the DX registers the derived `fes_i486dx_x87` source and
enables it in the machine. Its production derivation selects a four-entry
queue (the derivation also supports depth two). Register renaming lets a
qualifying `FXCH` exchange names and an ordinary `FLD m32` push into an empty
slot while older masked arithmetic runs. Younger arithmetic can wait in the
queue for the single executor. Stores, synchronization and operations needing
precise exception handling drain older work. This integrated stack queue is
part of the 486DX lane and is separate from the standalone arithmetic backend
described below.

Both models' board builds select `response-fifo-memory-blocks-v1`
(`RESPONSE_FIFO_STORAGE` in `boards/de25nano/pc386/build.py`; the other DE25
machine boards do not). Platform Designer generates two FIFOs on the memory
path with register storage: the F2SDRAM adapter's AXI agent holds each pending
write's command packet (16 entries, with a 16-entry read FIFO beside it), and
the agent in front of `fes_mem_cdc` holds one entry per pending read (193).
After generation and the shared FIFO reset derivation, `machine/board.py` sets
`USE_MEMORY_BLOCKS` on those two instances' parameter lists and changes nothing
else, so the compiled project differs from Platform Designer's output in those
two interconnect files. It refuses any other FIFO shape, keeps the generated
files in `combined/hps/response-fifo-originals/`, records both digests of each
in `combined/hps/response-fifo-storage.json`, and re-derives and compares the
project's files before and after the compile; `generation.json` carries the
same receipt. Depth, ports and latency are unchanged.
`boards/de25nano/machine/response_fifo_sim.py` simulates a generated project's
FIFO in both storages. That is host simulation and gives no hardware
acceptance.

The standalone [DE25 x87 arithmetic backend](../../boards/de25nano/x87/README.md)
accepts decoded 80-bit add/subtract/multiply/compare requests at one per clock,
with registered shared operand normalization, an iterative divide/square-root
lane and a shared precision/rounding pipeline. A 16-entry synchronous completion
RAM returns results in issue order under backpressure. Its private virtual-pin Quartus fit targets 200 MHz
on `A5EB013BB23BE4SCS`; host simulation compares results and exception flags
against real x87 instructions. It has no CPU or package consumer yet: stack
state, conversion, retirement, unmasked exceptions and the remaining x87
operations belong to future integration with the existing 387 architecture.
This diagnostic supplies no board or game acceptance.

The standard ZX81 machine/control/capture is `cores/fes-zx81/rtl/fes_zx81_core.v`.
The DE10 `top.v` supplies its clocks, HPS GP transport, HDMI, audio serializer,
registered expansion placement and session-plane memory adapter. The shared
module retains the standard HID, controller/audio capabilities, cassette SAVE,
machine models and display-control request/reply path. Its guest clock fraction
is parameterized independently of the board clock. The registered
`expansion.socket` instance and `plug_addr` aliases remain at the DE10 top level.
The session simulation runs the legacy simple-computer harness and this actual
standard computer core at a 100 MHz system clock with unrelated 74.25 MHz pixels.
The latter uses a modeled DE10 DDR adapter to exercise the shared display plane;
it does not qualify the DE25 allocation/transport adapters or a DE25 RBF.

`boards/de25nano/zx81-hps/fes_de25_zx81_standard.v` connects that shared core
to the extracted atomic `fes_de25_computer_transport` and allocated session
adapter. It selects the 100 MHz guest fraction and disables the DE10 reserved
window. System and pixel reset releases are separate board-owned inputs; HDMI
readiness must be pixel-qualified. PCM samples and the standard expansion bus
remain explicit board outputs. The expansion conduit explicitly associates with
the system clock and system reset and exports `bus_reset` in that domain, using the same hold term supplied to the shared core
plus its execution reset. It therefore includes transport failure and expansion
freeze, independently of the software HOLD bit. The expansion simulation uses
this public reset to fence its registered bus and checks equivalence to the
actual private machine reset on every evaluation. Transport faults hold the machine and stop the
allocated scanout through its sticky clock-fault path. The reduced wrapper uses
the same extracted transport; its readiness CDC timing endpoints include the
new instance hierarchy, with the same two-stage chain and first-stage-only cut.

`zx81-hps/sim.py --bench standard` combines the actual standard core, atomic
register path and allocated display RTL. Its diagnostic ROM/internal16K model
checks real CPU writes and retained RAM across kernel-only display publication,
drain, new grant bases and sequence restart. It reuses the allocated frame bench;
`--bench all` includes it. These simulations do not qualify a package. The
canonical `boards/de25nano/producers/build_zx81_package.py` selects each model's stock internal
RAM (1 KiB ZX81 and ZX80, 2 KiB TS1000, 16 KiB TS1500),
and the explicit runtime profile uses the shared computer driver. The
[dated native evidence](../../../../docs/validation/2026-11-04-de25-standard-zx81/README.md#native-lost-process-recovery)
identifies its exact older sealed core; a rebuild with the new reset export
needs its own fit and hardware evidence. Physical PR and ROM/persona composition
remain open. The expansion simulation runs the actual `FesGpCoreDriver` over
its DE25 atomic transport and the actual `De25PrControl` against the standard
core, PR shell and empty/16K RAM personas. Its MMIO adapter only drives Avalon
pins; shared clients own identification, Start/Quiesce and freeze/configure/resume.
The captured runtime sources compile alongside the retained RTL. This diagnostic
ROM test is not a BASIC or physical RAM-pack proof.

`prepare_standard_component(output, revision)` in the existing ZX81-HPS builder
stages a source-captured Qsys component. Its two Avalon slaves retain separate
100 MHz computer and pixel-clock scanout interfaces, with independent reset
releases, the read-only allocated memory master, video/PCM and expansion conduits.
The expansion conduit carries the full machine reset as well as bus signals.
Source and derived-file hashes accompany the component. Existing guarded M20K
adaptations handle machine/tape/video RAM and the allocated reader; helpers run
from the retained source tree. This prepares component files only. The canonical
board recipe consumes it with the expansion socket disabled; exposing the reset
does not select a PR partition or enable dynamic persona loading.

The explicit experimental `link-proof` profile `zx81-standard` selects that same
managed standard board with `expansion_socket=True`. Its default-off selection
reuses the existing PR compiler and the canonical board's Linux DMA/display,
HPS/EMIF/boot preservation and reset verifiers. The canonical package's default
verifier still requires the socket disabled. An expected mode is supplied by the
selected recipe, never inferred from a mutable preparation receipt.

`link-proof/zx81-standard/bus.v` is the shared static registered boundary in the
project and expansion simulation. It fences the whole packed bus with the
public machine reset and captures persona responses. The project ties peek
address bits to zero; the model drives them for read-only RAM observations.
Every boundary FF, including constants, remains subject to existing synthesis
and paired all-corner timing checks. The PR parent has its own exact generated
source pin; the ten bridge/FIFO inputs retain their original pins. Only this PR
profile permits the five exact Pro26.3 HPS defaults found in byte-identical IP
from an independent internal16K generation control. Original HPS parameter
deltas still require the existing closed managed-Linux policy. The generated
PR-control aperture stays at
peripheral offset `0x10700` and adds no DMA initiator. This new profile is
unqualified: normal runtime builds keep physical PR dispatch disabled, and
standalone composition does not provide normal FES admission. Independent fits,
whole-board timing and physical acceptance remain required; internal16K audio
clock exceptions do not apply to this profile.

The standard PR base selects the same shared HPS-first split conversion as the
normal Linux package producer. Its payload is the fabric `linux-boot.core.rbf`,
with vendor-decoded POF0 identity and integrity checked against the compiled
base and personas. HPS boot artifacts remain separate, unprogrammed candidates;
the direct SOF-to-RBF boot phase is never selected as the Linux fabric payload.

The PR profile registers its combined system-domain execution/fault mute
before the audio synchronizer; the audit checks both incoming paths as well
as the two synchronizer stages. The default internal16K wrapper is unchanged.
The PR profile derives its shell SDC by replacing only the internal16K
constant-PCM assertion with `pcm-clocks.sdc`. The default source remains
unchanged. The mapped standard PCM is mono eight-bit data in bits14:7, with
merged stereo register aliases. The PR constraints enumerate every physical
payload register and all eight semantic bits, cut only the three control
synchronizers' first-D inputs, and retain 10 ns net/data/skew/min-max bundle
bounds. Its timing audit appends paired all-corner payload and interstage
coverage to the existing boundary report. This supplies internal crossing
checks; fitted numerical results and HDMI data-output timing remain required.

The PR profile opts into retiring the exact ignored manual EMIF reference-clock
declaration after the canonical managed-constraint source audit. The shared
auditor derives and checks the complete file from the locked original and binds
the generated-clock ownership in its receipt. The generated 6.000 ns clock
continues to be required by both PR clock constraints and the fitted boundary
audit. The ordinary internal16K constraint derivation stays unchanged; no
timing exception or warning exemption is introduced.

`fes_de25_audio.v` connects the standard coherent stereo PCM/I2S path to
Terasic HDMI_ASx4's separate `av_pll`, using `CLOCK1_50`. The resource PLL
requests 12.288 MHz from 50 MHz; its supplied integer dividers produce about
12.2881356 MHz (nominal48k samples). Device-only R1-to-SCS retargeting preserves
all clock parameters. Guest HOLD mutes samples without resetting the PLL or
transfer handshake. The standard-board integration below includes this wrapper;
audio pin/timing, transmitter integration and native capture remain unqualified.

`zx81-hps/build.py --standard-core` extends the managed allocated-display GHRD
with the standard ZX81 component at computer offset `0x10300`, preserving the
scanout guard at `0x10200`, its read-only memory master, SID and crossing FIFOs.
It captures the complete combined source closure before choosing the integration
identity, exports PCM to the stock audio PLL and selects internal 16K RAM, as the
standard DE10 base does without an expansion socket. The expansion bus is tied
inactive until a persona is linked. `project` permits inspection; `generate`
requires committed sources and checks the actual whole-GHRD handoff, slaves,
clocks, resets, credits and managed initiator inventory. The canonical package
producer separately requires complete timing and input-review evidence plus an
independent matching RBF. A generated component or diagnostic build alone cannot
admit a package. Existing scanout-only evidence cannot qualify machine, session
display, audio or PR crossings added by another configuration.

The standard board now selects `standard-clocks.sdc`, sourcing the same common
board/fabric constraints with the standard memory-fault endpoints. A system
register launches the sticky fault, and a pixel register launches drain
completion before the two-stage return synchronizer. Five additional first-D
crossings leave interstage and consumer paths timed. Display command/reply
bundles keep 10 ns net/data/skew and min/max path bounds during their toggle
round trips. The internal-16K base asserts that its unused PCM crossing is
optimized away; a live sound persona cannot inherit this timing selection.
Mapped and fitted validation, external timing admission and runtime acceptance
remain separate requirements.

The standard wrapper also registers pixel visibility before transport readiness
crosses into the system clock. Its I2S outputs are generated clocks at MCLK/4
and MCLK/256 from the serializer counter. Only this integration selects MLAB
for generated bridge FIFOs of depth four or less; all clock/port/depth/latency
parameters and the larger M20K response storage remain unchanged. The exact
guarded derivation and fitted signoff are required; resource warnings are not
waived by changing their thresholds.

The standard core's `HPS_DDR_WINDOW` parameter defaults to one for DE10. Setting
it to zero leaves the session-display capability intact and clears only the
reserved-window capability. The shared mailbox exposes the same independent
`ENABLE_HPS_DDR_WINDOW` selection. This is identity plumbing for a board-owned
memory backend; it allocates no memory and enables no new runtime or package
profile. The identity regression exercises the real mailbox and standard core,
including unchanged default/windowed identities. DE25 runtime admission remains
restricted until its complete standard-core adapter exists.

The shared display plane exposes its reader burst limit, FIFO size and read-ahead
selection as integration parameters, with unchanged DE10 defaults. The standard
ZX81 session test also runs a sixteen-beat/read-ahead case and observes the actual
guard-side request size while checking full-frame completion, guest state and
fault drain. Its memory remains the modeled window, not a DE25 allocation.

DE25 currently uses the separate bring-up wrapper described below. Porting the
standard core's board adapters replaces that reduced wrapper; adding more
guest features to the bring-up implementation is not the standard-core path.

`boards/de25nano/producers/build_zx81_package.py` provides the canonical format-2 BRAM ZX81
recipe for explicit `fes.zx81`/`de25-nano` lookup. It binds captured machine,
transport, ROM, board, producer and actual installed Quartus execution inputs
before Qsys generation and uses that BUILD_ID in both the HDL parameter and
the project macro. Its managed profile removes the DDR probe, external/JTAG
masters, ACE5-Lite translator and unused F2SDRAM adapter. Supported
`f2s_data_width=0` and `f2sdram_data_width=0` settings disable both fabric memory
interfaces; `Rst_hps_warm_en=true` preserves the warm-reset conduit. Only those
three original HPS parameters may change. HPS lightweight computer/mailbox
control and HPS-to-OCM remain; the complete generated graph permits only those
three CPU/relay initiators, no fabric ingress into HPS and no disabled parent
ports. Preparation retains its raw QSF; generation may retire only the exact
duplicate vendor version line and add the three declared mailbox/computer IP
references. The resulting bytes are checked throughout compilation. The
captured verifier and staged sources are checked before and after
compilation. The existing firmware-only programming profile leaves the
permanent Linux owner unavailable for DMA while retaining its programming
exclusion; this BRAM package advertises no DDR or allocated scanout interface.
The current reviewed two-input HDMI derivation and fitted review apply. The
board output policy uses the user-selected Terasic stock Linux/resources
reference rather than inventing PCB delay values. It checks the locked rev-B
HDMI_ASx4 example and SCS Golden_top against the actual 37 fitted pins, complete
pixel PLL parameters, forwarded-clock source and all33 transmitter values.
The scanout1.3 hotplug derivation checks one explicit clear-first ordering
correction and every derived byte, without changing pins, PLL or raw finding
scope. Exact1.3 admission requires matching generated consumers and kernel.
The complete derived controller/configuration bytes remain checked. Normal
MENU/ordinary ZX81 records select `de25-hdmi-video-output-timing-v1`: all27
video outputs must have finite nonnegative setup and hold in each of the four
fitted models, with exact endpoints/clocks and no path exception. This shrinks
the stock-reference missing-output-delay set to I2C/status outputs; ZX81 keeps
its separately approved two audio-clock findings. The source-bound collector
reads a private final database and retains all216 reports. Historical/static
profiles retain their original finding set and cannot inherit this proof.
The registered video outputs use a two-register pixel-domain reset release;
only its raw clear ingress is cut, while local recovery/removal stays timed.
The approved terminal-output reset review covers only the single RDC-50003
finding for that chain and the cold-only DMA reset receiver. Exact chain heads,
three reset sources, one pixel domain and26 terminal output/readiness consumers
must match each fit, with208 nonnegative recovery/removal paths. It permits no
additional reset consumer or warning. The forwarded HDMI clock explicitly
derives from the pixel PLL output at the same rate, inverted by 180°
(`assign HDMI_TX_CLK = ~pixel_clk`, `-invert`) so ADV7513 samples near the
center of the 74.25 MHz eye against the ADV7513 Rev. B receiver minima
(`tVSU >= 1.8 ns`, `tVHLD >= 1.3 ns`).
Raw findings remain visible; the ADV7513 pin budget still assumes zero board flight
time, so independently derived PCB timing is not claimed. All85 signoff rules, every internal timing
family, zero Quartus waivers and an independent identical RBF remain required;
other output, reset or clock-crossing findings still block export. The shared report reader
also checks Quartus's conditional Setup Data Delay rows for completeness,
duplicates and finite nonnegative slack/TNS; none replace the seven required
common timing families. Compile-only retains a
candidate. Firmware pairing, electrical/reset timing and native catalog
launch/return/relaunch acceptance remain separate; this recipe supplies no
in-play allocated display capability. The maintenance recipe keeps its
diagnostic profile and cannot substitute for canonical source production.
The canonical `timed-bram-system-reset-release-v1` profile removes the clear
exceptions from the two generated 100 MHz top/peripheral reset receivers and
the video owner's same-clock system release. Pixel reset ingress keeps its
asynchronous exceptions. The six generated reset SDCs must match the reviewed
Quartus 26.3 originals; preparation and generation retain the selected policy,
original bytes and derived hashes, and compilation rechecks both the generated
and board constraints before Linux phase conversion. This enables reset
recovery/removal analysis; other reset findings and physical acceptance remain
required. The standalone maintenance constraints keep their diagnostic profile.
The renderer's two-stage pixel release is shared with the computer readiness
crossing through `pixel_reset_n`. The duplicate release chain in the parent is
removed, so these two consumers observe one physical reset release. Its raw
ingress keeps the existing renderer exception; downstream recovery/removal,
readiness stages and frame-mask paths stay timed. The board qualifies its
distinct PLL/configuration reset on the existing 50 MHz reference; it has no
separate asynchronous pixel reset chain. A retained token/reply handshake
requires the pixel side to observe allow-low and close the visible line before
the reference controller permits rearming. Repeated lock losses keep the same
outstanding token. Pixel visibility then resumes only at a later complete HS
pulse outside VS. All four single-bit data crossings have two stages and
source-to-first-D exceptions; interstage and downstream paths stay timed.
HDMI completion and returned pixel activity feed registered reference-domain
readiness. Lock loss restarts HDMI configuration and immediately blanks data
and readiness without clipping sync. This does not merge the renderer's reset
with PLL loss or establish fitted reset coordination or physical acceptance.

`boards/de25nano/producers/build_menu_package.py` prepares the allocated-buffer MENU with a
canonical format-2 functional record before generating IP. Its record binds the
captured board inputs, MENU/splash RTL and transitive producer-script closure,
locked vendor resource archive,
actual Quartus 26.3 Pro tools, complete selected installation and controlled
execution. That record supplies the real Qsys BUILD_ID and explicit seed 1;
the diagnostic source/profile identity remains the default for the standalone
scanout recipe. `--compile-only` retains a candidate and never exports a package.
The standard ZX81 producer follows the same closure rule, including its shared
machine, CPU, generated contracts and audio inputs. Both records bind the fitted
qualification implementations and Tcl scripts. They use the existing compiler
Markdown policy, and exclude unrelated board diagnostics, simulations and script
entrypoints. A builder's capture declaration is itself an input, so selecting
another board file changes the identity. Export still re-enumerates every root,
checks captured bytes and verifies the recorded Git revision. The audio-clock
review helper selects the DE25 ZX81 hardware gate; it is a qualification input.
Existing sealed artifacts retain their original identities. These producer
changes require fresh fitting, independent reproduction and native acceptance.
The same ZX81 producer accepts `--static-expansion` with explicit `--placement`
and `--routing` regions. It uses the standard PR compiler and separate pre-IP
computer/package and controller identities: the controller ID is a functional
record input, while the computer exposes the resulting package build ID.
Its compile-only candidate retains all three revisions and raw reports. Format5
export requires every revision's complete numerical and whole-board signoff
checks plus independently identical base, empty and 16K RBFs. Internal16K review
receipts are refused for these revisions. Current raw findings still block
export; partial-asset publication and physical PR acceptance remain open.
This option never programs hardware and does not enable runtime static dispatch.

The parent recipe registry selects this producer explicitly for
`recipe_for("fes.menu", board="de25-nano")`; default lookup remains DE10.
The producer implements the shared clean-source, tool-authentication and
canonical-record interface, and accepts the shared root/identity CLI options.
Set `QUARTUS_ROOTDIR` to the selected Pro installation and provide the resource
ZIP with `--vendor-archive` or `FES_DE25_VENDOR_ARCHIVE`. The shared cache option
does not select or replace installed Quartus tools. Registration does not close
timing, seal or native-kit gates, and the ordinary DE25 source-build frontend
remains separate integration work.
The canonical `timed-system-reset-release-v3` profile times the three generated
reset receivers released by the same 100 MHz system clock. It removes their
clear exceptions from the private board/generated SDC copies, preserving pixel,
minimal-scanout CDC and debug exceptions; under `minimal_scanout = true`,
`fes_mailbox/clocks.sdc` is staged from `scanout/clocks_min.sdc`, which scopes
async clear false paths strictly to `rst_controller_001` so same-clock
`clk_sys` reset controllers stay timed. The six generated reset SDC files must
match the reviewed Quartus 26.3 input bytes. Original and derived bytes are
retained and rechecked after generation and compilation, before Linux phase
conversion; the canonical record binds the policy. The standalone diagnostic
recipe keeps its original reset constraints.

Canonical MENU selects `minimal_scanout = true` (`fes_de25_min_scanout`): direct
100 MHz `clk_sys` Avalon-MM control and 128-bit F2SDRAM read-master ports with
an internal dual-clock 3-M20K pixel FIFO bridging `clk_sys` to the 74.25 MHz
pixel clock. This removes the external `fes_ctrl_cdc` and `fes_mem_cdc`
clock-crossing bridges and drops `fifo_reset_sharing` (`shared-fifo-reset-release-v2`
remains only for non-minimal scanout builds and diagnostics that still
instantiate those bridges). Canonical MENU also selects
`menu_scanout_reset = first-lock-split-v1` (`output_reset.separate_scanout_reset`),
splitting the first-lock scanout reset release from the `system_ack` clock
enable in `fes_de25_scanout_board.v` so `first_lock_seen` does not drive both
an asynchronous reset and a clock enable (`LNT-30010`), and recording the
derived board digest and `split_first_lock = true` in `inputs.json`.

Under `minimal_scanout_cdc_review_policy = de25-reviewed-minimal-scanout-cdc-v1`
(`boards/de25nano/scanout/min_scanout_findings.py`), golden-top signoff binds
the compiled `fes_de25_min_scanout.v` and `clocks_min.sdc` bytes against
`build-inputs.json`, verifies the exact bounded SDC constraints (`set_max_skew`
and `set_net_delay` on the Gray-code FIFO pointers, plus `set_false_path` on
the single-bit and gated crossings), and fail-closed verifies the exact eight
reviewed minimal-scanout CDC crossings (`CDC-50001` ×2, `CDC-50008` ×2,
`CDC-50102` ×4, zero waivers). Global-reset allocation epochs and native
recovery remain separate acceptance gates.

Canonical MENU also selects `managed-scanout-initiators-v4` before generation.
It removes the vendor JTAG Avalon masters, their separate ACE5-Lite F2H
translator and the vendor on-chip memory, which nothing in FES addresses and
which held 128 M20K blocks. The normal HPS lightweight control path and sole
SID13 scanout-to-F2SDRAM path remain required. For minimal-scanout canonical
MENU, the generator checks the exact five initiator endpoints (`lwhps2fpga`,
`pb_cpu_0.m0`, `fes_scanout_guard.avm`, `fes_scanout.avm`,
`f2sdram_adapter.axi4_man`) and the direct
`fes_scanout_guard.avm -> fes_scanout.avs` control route (non-minimal scanout
builds with external CDC bridges check seven initiator endpoints), every
control ingress and the sole fabric-to-HPS route. It also checks the actual
generated parent RTL: removed instances and unused HPS F2H and H2F ports must be absent.
The supported HPS `f2s_data_width=0` and `H2F_Width=0` (Unused) settings disable
those bridges; the full HPS-to-FPGA bridge had the on-chip memory as its only
responder. Their child exports and parent clock/reset connections are removed as well.
Captured verifier bytes and the
complete generated graph receipt are checked before and after compilation;
the compiled and Linux-conversion receipts retain this graph. The
full vendor HPS/EMIF parameter review permits exactly the selected F2SDRAM SMMU
exposure and the F2H and H2F disables for canonical MENU. Actual HPS parameters, elaborated
interfaces and generated parent ports are checked before and after compilation.
This profile retires only the vendor GHRD's `source ./jtag.sdc` statement for
the removed fabric JTAG interfaces. The reviewed original GHRD/JTAG SDC hashes
are required, original and derived GHRD bytes are retained, and the exact
derivation is rechecked before and after compilation. Other constraints remain
present. This removes constraints for absent hardware and adds no exception.
The independent
maintenance recipe keeps its debug paths, and JTAG FPGA configuration remains
available. The F2H parameter change has no boot-firmware acceptance yet and
grants no IO, reset, physical DMA or native acceptance.

The package path requires the complete 85-rule signoff inventory and its detailed
results, all reported setup/hold/recovery/removal/pulse-width/skew/net-delay checks and zero waived
findings before using the normal exporter. DE25 producers compile once: Quartus 26.3 Pro's fit is
not reproducible across threads or project paths, so a byte-identical repeat is not required.
The approved `de25-menu-reviewed-async-inputs-v1` policy accepts only TMC-20011
for `HDMI_I2C_SDA` and `HDMI_TX_INT`. Each compilation
queries a private copy of the final fitted database: raw input and first-stage
fanout must follow the reviewed two-register chain, with only its intended
controller consumers (including Quartus copies of ACK1/2/3 and LUT_INDEX0..5
only after the second stage), passing stage setup/hold timing and no internal SDC
exception. Both chains must retain 50 MHz, two registers in one tile, included
MTBF above the tool's one-billion-year cap and the default 6.25 million
transitions/second assumption. The source record, RBF, compiled database and
raw reports bind that review; raw failed rules stay visible. This is a modeled
estimate for those chains, not a physical reliability measurement. Zero
unreviewed findings remains mandatory; output-delay and reset findings still
block package publication. These
checks do not establish whole-board timing, physical reset/CDC acceptance or a
managed-kit hardware pass. No build action programs hardware.
`tests/de25_reset_skew.py` adds a separate finite diagnostic to an existing
passing generated startup simulation. In private model copies it delays each
of the eight FIFO reset first stages independently by zero or one receiving
clock cycle. It monitors actual release edges and exercises early control,
accepted/drained reads and late-release poisoning. The generated producer
project is unchanged; this does not close RDC-50003 or qualify physical
metastability, outer clock monitors, live global reset or boot/allocation epochs.
DE25 package validation accepts formats 2 and 5 for its exact SCS device.
Format5 keeps `core.rbf` and the default empty `persona.rbf` separate, alongside
`manifest.toml`. The Python reader and exporter use the shared Go/C++/Python
conformance corpus, exact three-member identity, restricted-ustar order and
independent image bounds/hashes. Directory members and export inputs must be
regular, unlinked files; FIFO sources are refused without blocking.

`export_core_package.py --persona` requires format5, sibling producer outputs
and a source-closed format-2 Quartus build record. Its parameters bind the exact
`device`, `programming_profile`, `hps_initialization = "HPS FIRST"`,
`static_control_build_id` and `static_default_persona_id`. The existing source
pin/closure checks and atomic, read-only directory/archive/evidence publication
apply to both images. Frozen QDB/interface/clock-reset/POF0 output identities
are sealed in the manifest and package identity. They are not functional build
inputs: hashing post-fit outputs into a build ID embedded in the base is cyclic.
The producer still owns timing, frozen-partition reuse and independent-build
gates; this exporter does not qualify a vendor image. A canonical static
producer and runtime profile activation remain unfinished. No build command
loads hardware.

The existing format-3/4 ROM-map encoding and destination geometry describe
Cyclone V M10K storage and are refused for Agilex 5.

The scanout producer derives named HDMI cells from its locked Terasic sources.
Two 50 MHz stages synchronize external SDA acknowledgements and INT, with
pin-to-first-D exceptions only. Controller clocked assignments are normalized
to nonblocking semantics; the initializer waits for busy after GO before
accepting END, preventing stale completion from skipping the first LUT write.
The existing divider and register values remain unchanged. Derived source
hashes and synchronizer bindings are rechecked after generation/compilation.
The retained-controller protocol proof checks all 33 writes, interrupt restart
and three NACK positions, and checks synthesized controller equivalence with
explicit reset modeling. External IO timing, analog/MTBF and asynchronous reset
qualification remain separate gates.
The scanout initializer delays the controller's open-drain SDA request by
eight 50 MHz reference edges. This supplies 160 ns digital hold after the
controller's SCL falling edge; the receiver requires at least 100 ns. SCL,
controller state, ACK sampling, the divider and register values stay unchanged.
The protocol test checks ordinary master data-bit hold independently of its
explicit slave ACK model. Loading, electrical levels and board propagation
still require physical qualification.

`boards/de25nano/` is an independent FPGA-only bring-up project for
`A5EB013BB23BE4SCS` with Quartus Prime Pro 26.3.0. Its 50 MHz input and
active-low LED pins follow Terasic's revision B resource package; the shared
descriptive definition is
[`packages/board/de25_nano.yaml`](../../../mister-packages/packages/board/de25_nano.yaml).
The project generates the Reset Release IP before compilation and preserves
the vendor ASx4 configuration scheme and 125 MHz initialization clock.
The Verilator bench exercises reset hold/release, the clock divider and LED
sequence using a functional configuration endpoint model. Compilation
produces a JTAG `.sof`, retains the compiler reports, and never programs hardware.

The separate [`boards/de25nano/hps/`](../../boards/de25nano/hps/README.md) lane
extracts a locked Terasic GHRD into a fresh private project and adds a small
Avalon-MM mailbox through its existing lightweight HPS bridge. Shared fabric
constants generate the register values used by RTL and the Verilator bench.
The recipe regenerates IP with Quartus 26.3, retains original source hashes
and checks original HPS/EMIF parameters after generation. It creates no runtime
profile, physical MMIO address, boot image or QSPI programming command.
The copied top holds its debounce and heartbeat logic in reset until
configuration is complete and the fabric PLL is locked, then synchronizes
release to the 100 MHz clock. The generated subsystem reset controllers remain
in place and receive this synchronized common reset. Only the board-local reset
chain receives the raw configuration/PLL-lock qualification. The PLL
owns the 50 MHz reference-clock constraint; the board's
human-visible LED outputs have explicit asynchronous timing classification.
Reset crossings inside the generated HPS/debug interconnect still require
protocol review; compilation does not establish physical reset or MTBF acceptance.

The clock/LED diagnostic has no HPS instance, MMIO map, GP endpoint, display or memory
interface. It has no FES package producer or runtime programming profile.
Board metadata can be validated and reported before a complete platform
exists; it does not authorize a DE10-Nano image or package on Agilex 5.
The vendor manual's `A5EB013BB23BE4SR1` suffix differs from the golden
project's `A5EB013BB23BE4SCS`; only the latter is selected here. The board
README records the exact vendor inputs and the remaining hardware check.

The separate [`boards/de25nano/display/`](../../boards/de25nano/display/README.md)
lane builds standalone FPGA-only idle and menu-pattern HDMI SOFs with Quartus
26.3. It reuses `fes_splash_core` or the real menu reader/FIFO/video path with
its local pattern responder, and regenerates the pinned Terasic 74.25 MHz
Agilex PLL/Reset Release IP for SCS. Pins and mixed IO standards are checked
against the SCS golden board. There is no HPS, DDR, GP, menu blitter or runtime
upload/control interface, and default DE10 packages/images remain unchanged.
The Terasic pin locations and IO standards remain the bring-up baseline.
External ADV7513 timing and native acceptance remain qualification gates;
these SOFs are not boot/BSP artifacts.

The separate [`boards/de25nano/splash/`](../../boards/de25nano/splash/README.md)
lane (`splash/build.py`) builds the HPS-first pure-FPGA U-Boot loading screen
(`<output>/hps/linux-boot.core.rbf`) with Quartus 26.3. It preserves the GHRD
HPS instance with zero fabric-to-HPS bus masters (`f2s_data_width=0`,
`f2sdram_data_width=0`, `H2F_Width=0`) and `Rst_hps_warm_en=true`, and reuses
`fes_splash_core`, the 74.25 MHz pixel PLL, Reset Release IP, and FPGA-side
ADV7513 I2C initializer on `CLOCK0_50`. This lane is distinct from the
standalone `display/` and `combined/` `.sof` diagnostics and from `fes.menu`
(`/idle.rbf`); it is consumed opt-in via `--boot-splash` or
`APPLIANCE_BOOT_SPLASH` to stage `/splash.rbf` and `/boot.scr.uimg`.

[`boards/de25nano/zx81/`](../../boards/de25nano/zx81/README.md) combines the real
ZX81 machine/NMOS Z80 and its existing 720p capture renderer with that board's
HDMI pins and FPGA-side transmitter initializer. A native Agilex PLL targets
74.25 MHz for machine and video, with rational enables at 26/297 preserving
the 6.5 MHz ULA and 3.25 MHz CPU. The shared scheduler retains its DE10
1625/13056 default; WAIT/NMI are declared before use for Quartus Pro.
Board-local derived RAM sources change only the guarded device/block
selections to Agilex 5/M20K; DE10 producers are unchanged. KEY0 resets the machine
and KEY1 supplies ENTER. This FPGA-only diagnostic has no HPS, DDR, runtime
package, tape delivery or session-display plane. Both capture RAM ports use
the same board clock; startup/collision/frame-coherence limitations remain. External
IO timing and physical board acceptance remain open.

[`boards/de25nano/zx81-hps/`](../../boards/de25nano/zx81-hps/README.md) composes
the ZX81 with the preserved GHRD. A 32-bit Avalon endpoint at peripheral offset
0x10300 stores one atomic GPO command and exposes coherent GPI/status words.
It reuses the current `fes_computer_mailbox`, HID mapper and CRC-checked tape
store. Control and the machine share 100 MHz, with 13/200 ULA enables; the
renderer remains at 74.25 MHz. Readiness crosses a two-stage pixel-clock
synchronizer, and the computer's first-picture mask changes only at the
renderer frame tick. The board shell blanks RGB/DE on configuration reset or PLL loss,
then changes HDMI visibility and resumes picture only after a complete HS
pulse outside VS; active sync is not reset-gated.
No control CCB is required and stopped PIX
does not stop command completion or CPU/tape progress. Partial/busy/malformed
accesses and later peripheral resets permanently fault this diagnostic,
retaining GPO/ACK state while holding CPU and masking tape writes/presentation.
It does not fence inherited masters or acknowledge global warm reset.
The new path adds no DMA, but the GHRD's inherited DDR probe/debug paths remain.
Generated constants and an offline injectable Python client add no runtime
admission, physical MMIO address or boot image. Shared production RTL is unchanged.
The board tape adapter uses two explicit even/odd simple-dual-port M20K banks
with common-clock old-data reads, while retaining the exact portable module
in its native simulation branch. Its board-local video renderer replaces the
single capture array with two packed monochrome M20K banks. Source completion
publishes a bank through a request/acknowledgement crossing; scanout swaps only
at a complete 720p frame boundary and acknowledges before the source may reuse
the previous bank. Startup and epoch reset hide unwritten storage. On an
endpoint reset, capture and publish ownership reset asynchronously while the
raster, sync and selected bank keep running until the synchronized frame gate
closes at a raster boundary; other transport faults hold the machine and close
the same gate. Whole rows up to 328×270 are captured, excess rows cropped, and
absent bottom rows displayed as paper. Stopped clocks preserve ownership; HOLD
aborts partial capture. Capture arming combines the last sampled vertical blank
with a sticky source-frame observation, cleared by reset or HOLD. This preserves
the first complete-frame boundary without independently setting and clearing an
arm register on vertical blank.
The local SDC checks exact synchronizer/metadata endpoints and bounds the held
row-count bus without cutting whole clocks. Digital simulation does not accept
physical M20K timing, MTBF, clock recovery or HDMI.

The same endpoint/machine also serves the native `De25Computer` client through
the private-socket co-simulation in `zx81-hps/client_proof.py`. It snapshots the
actual runtime and RTL sources, runs native and static AArch64 clients against
one Verilated model, and checks real BASIC/HID/tape/RAM behavior plus uncertain
transactions and resets. Simulation controls advance clocks and inspect state;
they do not generate the client's mailbox commands. The existing board bench
shares those clock and observation helpers. This remains software/RTL evidence
with behavioral memory and no physical HPS/MMIO or programming backend.

The endpoint/machine benches in `zx81-hps/sim.py` and the combined RAM-persona
proof in `link-proof/zx81-computer/proof.py` expose internal RTL state read-only
through a generated Verilator configuration. Their C++ benches drive top-level
pins. This preserves internal observations without turning every internal signal
into an external writer; clock events, assertions and proof time limits are
unchanged. The separate board bench retains writable access for its modeled PLL
and HDMI-configuration injections.

[`boards/de25nano/combined/`](../../boards/de25nano/combined/README.md) composes
that local display with the preserved GHRD HPS/LPDDR4, mailbox and read-only
DDR probe. It uses a single configuration reset endpoint and separate system
and video PLLs. A committed source closure binds both helper lanes and the
guarded composition. Its display still uses local pattern memory; no FPGA DMA
scanout or Linux upload path is admitted. Warm-reset ACK is explicitly inactive
pending global bridge/master quiescence, and firmware pairing stays unqualified.

[`boards/de25nano/scanout/`](../../boards/de25nano/scanout/README.md) replaces
the combined lane's private pattern responder with a read-only allocated-buffer
path. The pixel-domain endpoint implements the shared `fes.fabric.de25-scanout`
contract: one immutable 8 MiB grant, two frame slots, atomic status snapshots
and completion only after a whole good frame. Explicit Platform Designer
`mm_ccb` bridges carry control from 100 MHz to 74.25 MHz and memory traffic
back to the preserved F2SDRAM path. The shared reader/video extensions are
opt-in; existing consumers retain their default configuration.
DE25 selects a 2,048-beat (32 KiB) local pixel FIFO, with bursts of at most 64
128-bit beats and accepted plus held responses capped at 511 beats inside a
512-beat crossing response FIFO. The nine-bit counter represents that entire
reservation without wrapping. Each AXI burst has at most 64 transfers on the
256-bit interface, below its 128-transfer limit; the generated path
retains its sixteen-transaction limit. Other consumers retain the 256-beat
reader reservation default. Temporary DDR service gaps are
modeled with complete-frame pixel checks; physical CPU/scanout contention
still requires native validation with zero underflows.
The generated path uses 16-byte narrow transfers on the 256-bit HPS interface.
The selected HPS component advertises narrow-transfer support; the pinned
E-series LPDDR4 single-channel configuration has lockstep disabled. Every AXI
read address remains 32-byte aligned, including clipped 4 KiB-boundary bursts.
The [EMIF narrow-transfer conditions](https://docs.altera.com/r/docs/817467/26.1.1/external-memory-interfaces-emif-ip-user-guide-agilex-5-fpgas-and-socs/lockstep-configuration?contentId=uO7W9Tgv69Ha2jfNn0z~fA)
and the [F2SDRAM bridge properties](https://docs.altera.com/r/docs/814346/26.1.1/hard-processor-system-technical-reference-manual-agilex-5-socs/fpga-to-sdram-bridge?contentId=9TkPOzEiGuh5ObqPVceaTg)
are separate from exact generated-path and physical qualification.

The internal `fes_de25_session_display` adapter reuses that same scanout CSR
with the machine raster and the shared `fes_display_compositor` blend pipeline.
It forwards actual pending/completed counters to the shared GP display control.
Only the kernel CSR publishes buffers: GP frame-submission commands are rejected.
GP close waits for kernel-proven drain and a hidden plane; CLEAR/reallocation
resets scanout ownership without resetting the machine or its video timing.
The standalone Qsys component retains its internal raster and terminates the
unused session taps. `scanout/sim.py --case session` tests actual endpoint,
control/CDC and compositor RTL with allocated response storage, complete blended
frames, a held-response close and a new base/generation/sequence. This is an
internal adapter selected by the explicit standard ZX81 generated-board variant,
with production runtime/profile admission still unfinished. Its standard SDC
binds each added synchronizer's launch and first-stage D separately, bounds the
held payload paths, and models the I2S divider and forwarded output clocks.
Numerical routed timing passes do not discharge external output-delay findings;
the board reference and package acceptance gates remain independent. The model
is not a physical DMA allocation or native full-machine acceptance.

For explicit `--linux-dma --hps-first`, the recipe exposes the fixed nonsecure
SMMU stream and removes the DDR probe/control window and external memory-debug
JTAG master/export/window. Generated topology must have exactly one scanout
master into the adapter and one adapter route into HPS F2SDRAM, with no extra
master or nonzero translation. The maintenance profile retains and verifies
its diagnostic paths. Input, generation, compilation and phase receipts bind
the selected profile; Linux phases additionally bind input/generation hashes.
This is a source/topology boundary, not physical SMMU or Linux domain admission.

Both crossing bridges share initial configuration reset. A retained 50 MHz
fault token records later pixel PLL loss without resetting live FIFO pointers
or outstanding-read accounting. The running system epoch never acknowledges
another token, so a short loss remains terminal even when a peer clock stops.
ClockFault latches within three system edges; DisplayReady closes within three
pixel edges. Acknowledgements retain their generation across global reset to
avoid token aliasing. Accepted reads still drain after clocks resume.

HDMI data/DE use reference qualification for immediate blanking and pixel
visibility state for complete-sync rearming. The reference side waits for
system/pixel acknowledgements and pixel inactivity before allowing visibility.
Raw HS/VS remain running and finish their pulses. Eight new CDC entries cut
only each registered source to stage0 D; later stages and consumers stay timed.

The producer retains generated topology/response checks and native RTL tests.
The generated-transport helper has finite startup and selected-board modes;
the latter exercises queued reads through actual FIFO/controller logic while
modeling PLL/I2C completion and M20K storage boundaries. Primitive equivalence,
physical CDC/reset, external HDMI output timing, DMA translation/backing,
global reset/boot allocation fencing and exact-artifact native acceptance
remain separate gates. No normal runtime profile is admitted by these models.

## MiSTer ports

`boards/de25nano/producers/build_mister_port_package.py` is the one producer
every MiSTer port builds with (ADR 0011). Its options are the port's core id,
fork and pinned commit from `config/ports.toml` in the FES parent. It fetches
the fork into the shared cache (`scripts/mister_port.py`), requires the pin on
the fork's `fes` branch, exports the commit without upstream `sys/`, reads
`fes/port.toml`, and requires the committed `fes/licenses.json` to equal a
fresh scan that passes the licence gate (`scripts/port_licenses.py`). It then
hands the tree to the DE25 MiSTer shell (`boards/de25nano/mister_shell/build.py`),
which compiles, applies the timing and review gates, writes the build record
and packages the core; the record carries the port's source provenance under
`parameters.port`. Until the shell lands, the producer stops with a build
error naming it. `--check-only` runs only the fetch and licence gate.

## Persistent HDMI+PR shell bundle (`de25-hdmi-pr-shell-v1`)

`boards/de25nano/producers/build_hdmi_pr_shell_package.py` compiles and seals the
persistent 720p60 HDMI shell base (`shell.core.rbf`) alongside its default 14
partial-reconfiguration personas (`idle`, `zx81`, `486sx`, `pong`, `riscv`,
`spectrum` emitting `persona_spectrum_b2.slot0.rbf` -> `persona_spectrum.rbf`,
`c64` emitting `persona_c64_b2.slot0.rbf` -> `persona_c64.rbf`,
`pcxt` emitting `persona_pcxt_b2.slot0.rbf` -> `persona_pcxt.rbf`,
`atari_st` emitting `persona_atari_st_b2.slot0.rbf` -> `persona_atari_st.rbf`,
`apple2` emitting `persona_apple2_b2.slot0.rbf` -> `persona_apple2.rbf`,
`pc286` emitting `persona_pc286_b2.slot0.rbf` -> `persona_pc286.rbf`,
`sg1000` emitting `persona_sg1000_b2.slot0.rbf` -> `persona_sg1000.rbf`,
`coleco` emitting `persona_coleco_b2.slot0.rbf` -> `persona_coleco.rbf`, and
`sms` emitting `persona_sms_b2.slot0.rbf` -> `persona_sms.rbf`).
Within that bundle, `spectrum` (`0xc0030006`, `fes.spectrum`) uses
`fes.fabric.firmware-upload` `1.0` for an uploaded 16 KiB ROM (held under reset
while loading) with a 128 KiB M20K dual-bank store for `fes.media.spectrum-tape`
and `fes.media.spectrum-snapshot`, `c64` (`0xc0030007`, `fes.c64`) uses
`fes.fabric.firmware-upload` `1.0` for an uploaded 36 KiB ROM with a
174,848-byte M20K dual-bank D64 disk store for `fes.media.c64-disk`, `pcxt`
(`0xc0030008`, `fes.pcxt-dos`) uploads 73,728 bytes of BIOS+font firmware via
`fes.fabric.firmware-upload` `1.0` and claims the 256 MiB HPS DDR window
(`pcxt_pr_window_memory`) for 1 MiB guest RAM/ROM and a writable 360 KiB floppy
with 720p60 CGA/MDA/Hercules output via `pcxt_video_dynamic` and
`pcxt_pr_video_dpram`, `atari_st` (`0xc0030009`, `fes.atari-st`) uses
`fes.fabric.firmware-upload` `1.0` for an uploaded 192 KiB TOS/diagnostic ROM
together with a 256 MiB HPS DDR SMMU window (`fes.memory.hps-ddr`) backing 512 KiB
ST RAM, 192 KiB ROM, and an 820 KiB writable `.st` floppy store
(`fes.media.atari-st-floppy`), `apple2` (`0xc003000a`, `fes.apple2`) uses
`fes.fabric.firmware-upload` `1.0` for an uploaded 16 KiB Apple II+ ROM with a
143,360-byte M20K dual-bank Disk II store (`fes.media.apple2-disk`),
`pc286` (`0xc003000b`, `fes.pc286`) uses a built-in 96 KiB M20K VGA+AT BIOS ROM
with the 256 MiB HPS DDR SMMU window (`fes.memory.hps-ddr` / `fes.fabric.de25-hps-window`)
and `fes.computer` `1.1` (`fes.media.ata-disk` / `fes.fabric.de25-ata-paged` and
`fes.keyboard.events`), and `sg1000` (`0xc003000c`, `fes.sg1000`, `fes.application` `1.0` `caps=0x0036`),
`coleco` (`0xc003000d`, `fes.coleco`, `fes.application` `1.0` `caps=0x007e` with built-in 8 KiB reset ROM),
and `sms` (`0xc003000e`, `fes.sms`, `fes.simple-computer` `1.0` `caps=0x001f`)
run 100 MHz M20K-inferred machines with `fes.media.blob`/`fes.media.blob-stream`
cartridge staging and deferred `ExecutionRelease`. See
[boards/de25nano/hdmi_pr_shell/README.md](../../boards/de25nano/hdmi_pr_shell/README.md)
for persona IDs, timing signoff, and bundle layout.
