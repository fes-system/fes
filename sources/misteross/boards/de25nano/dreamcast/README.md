# DE25-Nano Dreamcast LPDDR4 diagnostic

The combined SH-4 and Holly RTL uses the first 8 MiB of FPGA-side LPDDR4
bank B for texture reads, framebuffer writes, SH-4 PIO, and PVR DMA. Direct
TA texture uploads join the same port and use the aperture selected by
LMMODE. The 64-bit aperture interleaves four-byte words from the two Dreamcast
banks. The 32-bit aperture places those banks end to end. Both views share
the same LPDDR4 bytes. Both apertures use an 8 KiB direct-mapped M20K cache
with 256 physical 32-byte lines. A byte write from the loader or PVR invalidates
the affected line. A framebuffer burst invalidates each line as AXI accepts
its data beat. The upper half of each aperture reads as all ones
and discards writes.

The PVR memory port also serves 128 fog-table entries at `0x005f8200–0x005f83fc`
and 1,024 palette entries at `0x005f9000–0x005f9ffc` from local FPGA RAM. Both
tables honor byte strobes. Fog entries store the low 16 bits and read back
with zero in the upper halfword. The same endpoint serves the Area-0 mirror
and PVR DMA.

Holly collects each visible 32-pixel tile row before requesting the shared
memory port. One queued row holds its address, RGB565 pixels and last lane
through the final AXI write response. Holly can fill the next row in parallel.
The AXI master emits masked, interleaved 256-bit beats; a row crossing a
128-byte physical group uses two bursts under the same request. Frame
completion waits for the final queued row to drain. Other PVR
requests use single aligned beats. The adapter handles independent address
and data handshakes and reports AXI errors through a sticky fault. The FPGA-only board diagnostic uses the pinned Terasic B
pin map, EMIF memory and PHY settings, and calibration sequence. An I/O PLL
drives the SH-4 core at 200 MHz and Holly, the external bus, and the AXI
user port at 100 MHz from CLOCK0_50. The board loader configuration uses
one-hot SH-4 execution stages to reduce feedback through the state decoder.
Bus transfers occur on the shared
rising edge. A divide-by-two enable supplies the 50 MHz peripheral tick. The calibration
register port uses CLOCK0_50. The core starts after calibration and controller
readiness. The SH-4 and Holly arbitrate for one AXI master, alternating when both have a
pending request. The headless board top gives unused external device inputs
idle values. The system simulation still exposes these interfaces to the
peripheral models.

| Contents | SH-4 physical address | LPDDR4 bank B byte offset |
| --- | --- | --- |
| Video RAM, 8 MiB | Two PVR apertures described above | `0x0000000` |
| BIOS ROM, 2 MiB | `0x00000000` | `0x0800000` |
| Settings flash, 128 KiB | `0x00200000` | `0x0a00000` |
| Work RAM, 16 MiB | `0x0c000000` (mirrored through `0x0fffffff`) | `0x1000000` |

The SH-4 operand cache can request one aligned whole WRAM line using the
same Bank B port. The adapter streams eight 32-bit replies on consecutive
100 MHz edges from its held line or one physical 256-bit LPDDR4 reply.
The 200 MHz CPU samples only the shared bus edges. A non-OK or malformed
AXI reply ends the stream as an ordinary scalar reply, so the cache can
request the remaining words individually. DMA and loader writes cannot
split an accepted line, and existing RAM tag invalidation still applies.

The external-memory Holly system stages two 32-byte SH-4 store-queue
packets. The CPU can fill the next packet while Holly drains the current
one. The selected owner retains its turn through that packet's last
accepted word. Ordered guest PVR/TA commands wait for both slots to drain,
including any packet the CPU has only partially filled.
Other boards and the private BRAM diagnostic retain the unbuffered path.

The simulator preloads BIOS and settings bytes into the LPDDR4 model before
reset release. Fetches, settings reads, byte programming, erases, and RAM reads
and writes pass through RTL. The BIOS window ignores writes. The flash command
decoder preserves the protected factory sector. Settings live in volatile
LPDDR4 for the session.

```sh
make -C sources/misteross/boards/de25nano/dreamcast sim fit
```

The simulator runs the same PVR and AXI adapter RTL against a functional
256-bit user-port model that independently stalls the AXI channels. Run
`make test-readback` in this directory with GNU SH-4 binutils installed. Set
`CROSS_COMPILE` if the tools have a different prefix. The test checks that
the SH-4 guest reaches its pass loop after checking RAM mirrors, ROM write protection, NOR programming, sector and chip
erase, and both VRAM aliases with byte strobes at the end of the 8 MiB window. Captured-frame guests may submit TA packets, upload textures
by channel-2 DMA, and use `BIOS_FRAMES` and `BIOS_FRAME_OUT` to record and verify
framebuffer output.

## Opt-in AICA stereo audio

The managed `project`, `synth` and `build` commands accept `--aica-audio` in the
`--wip --native-aica --aica-sdram` configuration. This routes the native
AICA dry mixer through a stereo rate converter and the DE25 HDMI I²S
serializer. The mixer-visible configuration words are mirrored into two
byte RAMs, so feeding the mixer does not add a read port to the full
ARM/G2 scratch RAM. Wave samples still use the board SDRAM controller.
The dry audio diagnostic uses the same physical 50 MHz reference as the
200/100 MHz machine PLL. The fixed wet profile described below uses the
board's separate `CLOCK1_50` reference for the same nominal 12.288 MHz audio
PLL. Only the Dreamcast sidecar drives the audio pins.
The diagnostic SDC places a 10 ns flight bound on the 32 held PCM bits
and three first-stage control paths between Holly and the audio PLL.
It leaves the receiving-domain stages and downstream PLL reset recovery
timed. The two reset-release chains receive asynchronous PLL lock loss.
The first four clear pins are constrained as asynchronous inputs.
Mute crosses from one Holly-clock register and stays asserted until a
fresh sample has been published after reset.
I²S data and word select use falling audio-master-clock output registers.
Their receiver setup and hold are checked against the forwarded bit clock.

```sh
make -C sources/misteross/boards/de25nano/dreamcast test-aica-i2s
python3 sources/misteross/boards/de25nano/dreamcast/managed.py synth \
  --wip --native-aica --aica-sdram --aica-audio \
  --vendor-archive "$DE25_VENDOR_ARCHIVE" --output "$DREAMCAST_SYNTH_OUTPUT"
```

The synthesis command retains its input identity and Quartus reports,
and produces no fitted or loadable artifact. A managed build runs the
normal fitter and package checks, including the audio PLL, PCM crossings,
and routed receiver setup and hold; it exports a package only if they pass.
The default managed WIP profile still selects the silent path. The current
dry path does not implement the AICA effects DSP.

## Headless board readback

The JTAG-to-Avalon master stages the diagnostic ROM and settings in bank B
after LPDDR4 calibration. The SH-4 remains in reset until the host verifies
both images and the cleared result word. After launch, JTAG can read firmware
and work RAM. The readback guest writes `0x44435244` to SH-4 address
`0xac040000` after its RAM, flash, VRAM and PVR table checks pass.

For a clean stock boot, call `de25dreamcast::clear_work_ram` on the claimed
master before launch. The full-word `CLR!` command at offset `0x08` clears
only bank B `0x01000000–0x01ffffff`. Offset `0x18` reports `0x57524100` plus
the clear state (`0` idle, `1` busy, `2` complete, `3` failed). The loader
waits for the last DDR write response, ignores launch during the clear and
rejects launch after a failed clear. A new successful clear can recover
from an interruption once DDR is ready again. Do not reconfigure the FPGA
between clearing or verifying work RAM and starting the stock guest.

Use `make test-wram-clear` to check the full range through the board's AXI
adapter, including launch fencing, interruption and retry.

Use `make test-loader` to exercise staging, reset release, and the guest result
through the board loader and the simulated LPDDR4 interface. It withdraws
Avalon requests after AXI accepts a write or read address, checks that the next
request gets its own response, and retries across calibration loss and EMIF
controller reset. After calibration recovers, the guest stays in reset until
another launch command. The test checks that host writes cannot change
firmware or the result after launch. Use `make readback-images` to assemble the
standalone inputs for System Console.

On the claimed board, link System Console to the loaded diagnostic and select
its `loader_jtag` master service. Pass the exact service path from the linked
design and the two files from `readback-images`.

```tcl
source /absolute/path/to/dreamcast/boot.tcl
puts [de25dreamcast::readback $loader_service /absolute/build/vram_readback.bin /absolute/build/readback-flash.bin]
```

After the guest enables its framebuffer, `de25dreamcast::capture_field`
reads the active 16-bit field into a raw little-endian file and returns its
dimensions, pixel depth, field number, and source stride. It samples the
display registers in the Holly clock domain and reads VRAM through the
loader's read-only window at `0x02000000–0x027fffff`.

Set `VENDOR_ARCHIVE` to the locked Terasic ZIP if it is stored elsewhere.
The board build keeps the generated project, version, Quartus logs and reports
under `BUILD_DIR`. Use TimeQuest's setup and hold results for the clock target.

## Managed HPS-first build

Use `make fit-managed` from a clean commit to fit the Dreamcast diagnostic
alongside the regular DE25 MENU and its HPS boot and scanout logic. Linux uses
the existing MENU interfaces. The Dreamcast bus and JTAG loader reach only
FPGA-side LPDDR4 bank B. The HPS and its Linux-managed DMA routes come from
the standard managed shell.

The managed Dreamcast recipe uses High density packing to give the dense
build more placement room. It records that Fitter setting in the package
build identity and keeps the existing clock and timing signoff requirements.

The optional `--mmu-cam-m20k` selector for private managed `project` and
`synth` diagnostics uses 32 hard M20Ks for the SH-4 unified TLB comparison
keys. Each block holds two 33-bit keys. The MMU compares one half in each of
its existing MATCH and GROUP cycles. The recipe binds the storage selection
and staged MMU RTL in the build identity. By default, including in packages
and portable simulations, the original 64-entry parallel compare remains
selected. The diagnostic does not admit a package or change the 200 MHz CPU
target or timing signoff requirements.

Use `managed.py project --holly-stream-reciprocal` with the usual output and
vendor archive options to stage the exact Holly streaming UV reciprocal
diagnostic. It can also be added to the existing managed AICA `synth`
command. The selector replaces only streaming point and bilinear coordinate
division, leaving the full Gouraud divider and its cadence unchanged. By
default the original divider remains selected. This diagnostic is rejected
for build, package export, and signoff. It retains the original clock and
timing requirements.

The recipe derives the reviewed diagnostic sampler from the unchanged
stock RTL using the board-local reciprocal helper. Its build identity
binds the stock, derivation, helper, ROM, and exact generated sampler digest.
The generated project keeps `uv-reciprocal.hex` in the Dreamcast source
directory and beside the combined QSF, where Quartus runs the sampler's
relative `$readmemh`. The synthesis receipt binds both ROM copies and the
initial, post-IP, and post-synthesis QSF hashes.

The build retains the fitted SOF, HPS-first split, core RBF and reports under
`BUILD_DIR/fit-managed/managed/combined/hps`. With `MANAGED_PACKAGE=1` and
`BUILD_DIR` inside `sources/misteross`, the standard MENU timing and signoff
gate controls export of the private diagnostic package. The Kit D25 trial
loads that package through the volatile MENU path and verifies return to the
recorded baseline.

The sidecar signoff review binds the JTAG and calibration reset inventories,
their recovery and removal at all four corners, and the Bank B hard-IP
setup and hold reports to the fitted database. The review also checks the
listed calibration and divider advisories against their compiled sources.
Fitted PVR passthrough registers must have a named PVR grant in their input
cone and a renderer region register in their output cone, in addition to
nonnegative setup and hold in both directions at all four corners on the
Holly clock. Quartus's generated register numbers and coordinates are not
used as proof of the connection. Changed rows and unreviewed findings block
package export.

For the fixed wet WIP profile, a mixer snapshot may consume one of the exact
reviewed replicas only if the fitted data, clock and control drivers and
polarities match the original. The wave reset pending replica requires its
own fitted load census and timing proof. A fitted fabric-reset stage copy
also requires a separate Q/D/clear-pin proof. Its eight fabric-release
timings must match the common reset census exactly, and its related SDRAM
clock consumers are timed independently. Both wave-service synchronizers
require four-corner recovery and removal through their physical clear pins.
For the reviewed folded controller-ready stage, verify its fitted bypass and
video reset polarity from a final Verilog export as well as four-corner
native timing. The reviewed physical replica layout also times each active
copy and its sinks on both related clocks. When fabric release is the
worst setup peer of the reviewed framebuffer writer captures, a separate
fitted proof checks the actual address enable path and its directed setup
and hold at all four corners. A new stage or an unreviewed alias still fails.
These checks do not replace the common board timing or change the dry
diagnostic profile. The wet build record binds post-fit checker files and
receipts without making those files inputs to the hardware BUILD_ID. Older
records retain the identity policy they were built with.

On the 6d area fit, Quartus retimes AICA frame route bit 0 of lane 1. Its
package review checks the 16 × 9 register-transfer functions on a final
Verilog export, including simultaneous MMIO writes and frame capture. It
also verifies the two placed wave-request release registers, their shared
first stage, and the packet and acknowledgement state transitions under
backpressure and reset. The same native fit supplies the four-corner
timing, the bulk FIFO live release, and the pending-reset consumers. Two
additional high-fanout advisories require the full registered cones and
the worst incoming and outgoing paths for the Holly texture half-offset and
G2 write-word registers. The HDMI audio crossing proof checks both guard
LUT truth tables at their placed pins, all three control chains and all
32 held PCM lanes. The alternate layout is selected only for its
authenticated RBF. Replaying a saved fit preserves its original build
record in the package. The area proof also records the clean checker
revision, verifies both Git source closures and compares the design,
toolchain and evidence identities. To run the
staged bridge regression at both clock alignments, use
`python3 -m unittest discover -s tests -p test_dreamcast_area_proof.py`
from `sources/misteross`.

## Live HDMI diagnostic

Set `MANAGED_GDROM=1 MANAGED_LIVE_VIDEO=1` on `make fit-managed` to enable
the Dreamcast viewport in the managed 720p HDMI raster. The guest framebuffer
appears at its native 640-pixel width. The 480-line progressive RGB565 layout
is displayed directly. The 238- to 240-line RGB565 and XRGB8888 field layouts
repeat each selected field line vertically, with unused lines left black.
XRGB8888 retains all eight bits of each color channel. The viewport samples
the guest scanout base and format once per HDMI frame and uses two line
buffers between the 100 MHz memory and HDMI pixel clocks. A missed line
blanks the remaining picture for that frame. The board keeps its existing
HDMI transmitter configuration and uses idle MENU until an eligible guest
framebuffer is available.

The scanout uses a read-only client on the same Bank B AXI read channel as
the guest. It fetches up to eight 32-byte beats per turn and alternates
with waiting guest reads between bursts. Each burst stays within a
256-byte block and decodes each beat into the selected linear VRAM bank.
Guest writes retain their original path. Run `make test-live-video` for
a full-raster check of progressive RGB565, 238- and 239-line RGB565 fields, and
both XRGB8888 fields with delayed memory responses, continuous guest
read traffic, and framebuffer flips.

After fabric reset, the 239-line scanout gate is off until the guest enables
a 239-line framebuffer. It turns off when the guest disables the framebuffer
or picks another height. The PVR's display registers, guest VBlank interrupts,
and other scanout modes are unchanged.

For a boot comparison on one fitted package, use `gdrom-hps` with
`--disable-scanout-239`, `--enable-scanout-239`, or `--demand-scanout-239`
on the leased HPS after loading the package and before releasing the guest.
The selected policy survives guest stop and ignores writes during a run.
`--video-boot-report` records the first enabled 239-line request and first
accepted scanout field separately, even if the early register history fills.

Run `gdrom-hps --video-boot-report` while the guest is running. It reports
the first 16 applied writes to `FB_R_CTRL` and `FB_R_SIZE`, including repeated
values, with both registers' resulting values, Holly ticks, and cumulative
VBlank-in/out IRQ counts. The summary includes the last interrupt tick and
whether any later writes were omitted. The write mask uses bit 0 for control
and bit 1 for size. Counts wrap at 16 bits in the summary and 15 bits in
each row. Ticks are 32-bit at 100 MHz. The trace resets on the next guest
start and must be read without another trace-selector client running. The
ordinary GD-ROM and AICA service can run concurrently.

## Headless GDI boot

Set `MANAGED_GDROM=1` for an opt-in managed diagnostic with a read-only
GD-ROM endpoint. The HPS lightweight bridge maps a private 64-byte window
at `0x20010400`. Platform Designer crosses the MMIO transactions into the
100 MHz Holly domain. The endpoint orders the external task-file accesses,
updates the drive interrupt, and presents one G1 DMA word at a time.
The host advances the mounted image only after Holly accepts the word.
Device reset discards staged DMA data and keeps the disc mounted.
The same mailbox serves the AICA wave RAM, ARM reset, sample timers and
disconnected modem registers. The HPS diagnostic interprets ARM-state sound
code from shared wave RAM. The always-available wave RAM asserts the AICA DMA
request while the mailbox acknowledges each G2 word separately. The host
advances at most one overdue ARM/timer tick per mailbox poll during a
GD-ROM DMA read, or up to eight between reads. It retains any remaining
sample debt instead of skipping timer ticks. On ARM reset release, only new
sample periods execute the newly released program. This path does not synthesize
sound. The board supplies the headless PVR and RTC ticks.

Set `MANAGED_GDROM=1 MANAGED_NATIVE_AICA=1` for the experimental
fabric sound-boot path. The FPGA serves AICA G2 register and wave RAM
requests and runs an ARM-state boot subset with banked FIQ handling. Its
44.1 kHz timers run from the 100 MHz fabric clock. The 2 MiB wave RAM is
shared with the ARM at physical Bank B offsets `0x00c00000–0x00dfffff`.
The shared AXI adapter holds sixteen 32-byte wave RAM read lines. Hits can
return while SH-4 or Holly traffic occupies the controller. G2, ARM and
loader writes still go through the shared arbiter and invalidate that index
before acknowledging the write.
The loader's existing clear command clears this range after main RAM, before
releasing the guest. The HPS still services GD-ROM media and non-AICA G2
devices, but its AICA interpreter and timer loop are disabled in this mode.
Managed bitstreams still run headless. They do not implement Thumb or emit
mixed PCM. The optional `MIX_AUDIO` RTL path is used by the simulations below.
`--boot-trace` reads the fabric ARM PC, fault and wave mailbox for this profile.

For the separate board-SDRAM comparison, add `MANAGED_AICA_SDRAM=1`, or
`--aica-sdram` to the managed producer with `--native-aica`. Only the 2 MiB
AICA wave aperture moves. SH-4 main RAM, firmware and Holly VRAM remain on
FPGA LPDDR4 Bank B. AICA and G2 still share one ordered wave-memory port.
The loader clears main RAM and then clears wave RAM on its new bus before
releasing the guest. The SDRAM path has a 128-line wave read cache with
16-byte lines. Each miss takes one BL8 command on the shared 50 MHz DE25
PHY. Word writes invalidate only the matching line, carry four byte
strobes and acknowledge after the controller drains the burst. The
request, response, and output-pin timing remain checked at all fitted corners.

`make test-aica-sdram` drives that path through the real shared controller
and SDRAM pin models. `BIOS_AICA_SDRAM=1` selects the same bridge with the
controller's command port modeled in the complete DE25 BIOS simulation.
This option is a private comparison build, not a catalog or compatibility
change.

`make test-aica-boot-io` checks timer counts and both interrupt interfaces
against the corrected headless model, including reset, IRQ latch/acknowledge
and a host-service gap. `make test-aica-boot` runs a synthetic ARM driver
through G2 with wave-traffic backpressure. Optionally set `AICA_WAVE_IMAGE` to
an operator-supplied 2 MiB replay image that posts `EXEC` at wave offset
`0xf8`. For the complete DE25 AXI simulation, set
`BIOS_BOARD_GDROM=1 BIOS_NATIVE_AICA=1` on the SH-4 `bios-lpddr4-model` target.

`make test-aica-mixer` exercises the optional dry voice engine through the
native AICA endpoint. It walks 64 slots at 44.1 kHz, with PCM16, PCM8 and
Yamaha ADPCM decoding, pitch and loop state, key execution, pan, attenuation,
and the position/loop monitor. An independent 64-word sample cache snoops
accepted wave writes. `AICA_FLYCAST_STATE` and `AICA_FLYCAST_PCM` optionally
replay the local City Escape V59 reference checkpoint against signed stereo
PCM, with no game or firmware data in the test. `make test-aica-mixer-sdram`
runs the mixer and G2 traffic through the shared SDRAM controller and pin model.
The engine does not yet model envelopes, the voice low-pass filter, LFO,
noise, CDDA or the effects DSP. Its PCM valid can move within a sample period,
so the board audio path still needs an output buffer and rate conversion.

The managed `project` and `synth` diagnostics can select the experimental wet
path with `--wip --native-aica --aica-sdram --aica-audio --aica-wet-dsp`.
It is not enabled for ordinary builds or packages. `make test-aica-wet` checks
synthetic PCM, MIXS register accesses, DSP register polling at the sample
boundary, and default-off behavior. It also runs a synthetic ARM driver that
programs the voice and DSP while G2 accesses wave RAM. CDDA and external
inputs are still missing. The wet path's fitted area and timing have not been qualified.

For wave-memory experiments, add `--aica-wave-service` to that diagnostic
configuration. It uses speculative voice and DSP reads, posted DSP stores,
and grouped G2 writes to reduce contention on the 50 MHz SDRAM interface.
The integrated lookahead shares a comparator for the upper address of a
write snoop and keeps separate enables for the two 16-byte halves. Grouped
G2 writes only reserve the queue when no older store remains. While a group
owns it, ordinary writes cannot enter. Demand and speculative cache tags
remain full-width.
It remains default-off and cannot be selected for a build or package. The
`make test-aica-wave-service` regression exercises store forwarding, grouped
writes and their reset and timeout boundaries against the SDRAM pin model.
The saturation case forces synthetic lookahead descriptors, not handshakes or
responses, and checks that a grouped unit retires while the real controller
continues servicing reads. It compares all enabled write bytes at the pins and
reads the unit back through the bridge. It observes natural legacy stalls and
competing reads between bulk grants. A powered-reset variant uses the PHY's
test-controlled stop input to stall a bulk offer and checks that the offer
stays stable across reset and later drains without a G2 completion. The
arbiter lets up to 64 competing PHY
requests through per queued bulk line, then lets the PHY drain and grants the
line. This limits competing grants, not elapsed cycles under PHY stalls. Clock
crossings, device fit and timing require fitted verification before hardware use.

`make test-aica-wave-deadline` runs an asset-free 64-voice PCM16 boundary
workload through the wet mixer, DSP join and SDRAM pin model. It checks each
sample against the 2,267-cycle service deadline, using both ordinary sample
placement and a legal placement that aliases a tested cache index. Separate
24-voice runs exercise DSP ring reads and writes in the same model, with and
without competing grouped G2 writes. They score stereo PCM, DSP request
address, order and data, and the words written at the SDRAM pins. The G2
pressure runs also require acceptance and retirement of different halves of
one unit on the same clock, without forcing a DUT handshake. These are
synthetic service-deadline tests, not retail audio or board timing signoff.

The same experimental synthesis lane requests 18 Agilex 5 M20Ks for the frozen
PRF1 and TAT1 host snapshots, one 32-bit word per block. A selector
write publishes all 18 words to the next slot. A host read selects one word
from the current slot, which never aliases the next write slot. The RAM samples
the slot at the host request edge and supplies the existing response in that
cycle, with no added host wait. The holding register preserves that response
while the host is idle. Reset invalidates the slot and reads return zero until
the next capture. `make test-gdrom-mailbox` tests the normal path and a model
of the primitive port contract, including wrap, reset and idle response hold.
Quartus must still verify the block allocation and timing.

For a private managed wave-service project or synthesis, add
`--gdrom-copy-publish` to the existing `--aica-wave-service` options.
This variant reuses three slots in each of the same 18 hard profile banks.
The existing host selector publishes the previous producer records even
when a producer updates on that edge. Host read latency and idle-response
hold are unchanged. The selector is opt-in and cannot export a package or
enter signoff. The managed synthesis receipt binds the unchanged raw
source, the exact derived endpoint and both local and combined selectors
across tool generation. The original waveform/profile mailbox tests
remain applicable. Quartus must still establish timing and placement for
a combined build.

`make test-gdrom-mailbox` drives the Verilated endpoint from the same
GDI reader used in the diagnostic service and checks PIO and DMA sector
reads after interrupting a transfer by either device reset path. It also checks
ARM reset release with timer debt through the mailbox. Use
`make gdrom-hps HPS_CXX=/path/to/aarch64-g++`
with the DE25 SDK to build the static Linux service. Pass `--no-disc` to
serve the BIOS menu with an empty drive while still servicing AICA and G2.

On the claimed kit, confirm the exact GD-ROM diagnostic package is active
before starting `gdrom-hps` with the generated diagnostic `.gdi` descriptor
and its three tracks. System Console's `de25dreamcast::readback` accepts the
expected disc payload as an optional fourth argument after the service,
retail BIOS and flash paths. It stages the caller's firmware, releases the
guest, then checks signature `0x46455344` and the loaded payload bytes.
Use the flash settings from `gdrom-boot-test`, which match the diagnostic
RTC at power-on. The BIOS and generated media remain local user inputs.

### Diagnostic menu input

The managed GD-ROM wrapper exposes a single Maple controller on port A.
It consumes transmit frames for the disconnected ports and leaves them to
time out normally. A full 32-bit HPS write to `0x2001043c` sets active-high
buttons in bits 15–0, signed main-stick X in bits 23–16 and signed Y in
bits 31–24. GETCOND snapshots all three inputs together. The Maple reply
adds 128 to each axis and leaves both triggers unpressed. Read the same
register to check the requested buttons in bits 15–0 and the buttons
sampled by the most recent valid GETCOND in bits 31–16. Zero releases all
controls, and the input resets when the guest stops. For example, Right
is `0x0080`, A is `0x0004` and full stick left with A is `0x00800004`.

The board model keeps its external Maple interface by default. Set
`BIOS_BOARD_GDROM=1 BIOS_MENU_CONTROLLER=1` on the SH-4
`bios-lpddr4-model` target to select the same endpoint as the managed kit.

### AICA startup trace

Run the HPS service as `gdrom-hps --boot-trace image.gdi` to timestamp GD-ROM
commands and DMA transitions alongside AICA reset, sound mailbox changes, ARM
PC and sample debt. The trace omits bulk wave RAM and GD-ROM payload writes so
the boot handoff stays visible even during a large upload. This works with the
same diagnostic bitstream and does not use either HDMI or the FPGA trace selector.

The mailbox records the latest completed G2 PIO word write of `0x300` to
`0x00702c00`. Read offset `0x38` for the `0xa1ca` identifier and request token.
Offset `0x34` holds the trigger count in bits 31–16, the number of event slots
in bits 7–4, the number of timed slots in bits 3–1 and the trigger flag in bit 0.
Write `(slot * 8) + word` to `0x2c`, then read `0x30`. Slot 0 is the trigger,
slots 1–11 are the first bus changes and slots 12–15 sample after 32, 1,024,
32,768 and 1,048,576 Holly clocks. Reading slot 16 in word order latches a
single live snapshot when word 0 is selected.

| Word | Value |
| --- | --- |
| 0 | Latest retired SH-4 PC sampled from the 200 MHz domain |
| 1 | SH-4 fault PC |
| 2 | External bus address while the request or response is asserted |
| 3 | Bus signals and SH-4 fault code |
| 4 | External bus read data while read-valid is asserted |
| 5 | Active G2 address |
| 6 | Active G2 write data |
| 7 | Holly clocks since the trigger |

Word 3 bits 0–6 carry external valid, ready and read-valid, then G2 valid,
ready, PIO and write. Bits 7–11 carry system-memory, flash and GD-ROM selects,
then system ready and read-valid. Bits 12–17 carry AXI ARVALID, accepted AR,
RVALID and RREADY, then PVR valid and accepted. Bits 18–19 carry memory-ready
and guest-running. Bits 20–23 and 24–27 carry the external write and read
masks. Bits 28–31 carry the SH-4 fault code.

### Holly channel-2 DMA trace

Write index `0x88` to mailbox offset `0x2c` to latch the channel-2
snapshot. Read each word at `0x30` after selecting its index.

| Index | Value |
| --- | --- |
| `0x88` | Holly channel-2 DMA and PVR handshakes |
| `0x89` | SH7091 DMA state and channel-2 configuration |
| `0x8a` | Last `SB_C2DST` reply on the SH-4 bus |
| `0x8b` | Snapshot format identifier `0x43324431` (`C2D1`) |

In `0x88`, bits 0–5 indicate a start write, stop write, poll read, busy on
the last poll, accepted DDT request, and retired device unit. In bits 6–18
the order is busy, DDT valid, DDT grant, DDT ready, DBREQ masked, channel-2
device selected, device valid, device write, last device beat, routed device
ready, channel-2 device ready, channel-2 PVR valid, and PVR owner held.
Bits 19–20 hold the PVR owner and bits 21–22 hold the selected source.
Bits 23–26 indicate PVR target ready, PVR valid, PVR memory valid and PVR
memory ready.

In `0x89`, bits 0–2 indicate unit start, address error in CHECK, and unit
stop. Bits 3–6 hold the DMA state, 7–8 the selected channel, 9–11 the
channel-2 queue depth, 12–14 DMAOR bits 0–2, 15 DMAOR bit 15, and 16–31
CHCR2 bits 0–15.

### Private GAPC gap attribution

The `--gapc-diagnostic` source selection exposes GPJ2, the SH-4 detail revision
of the GPJ1 record. The window is unchanged. It measures writer DONE up to,
but not including, the next applied `STARTRENDER`, for adjacent request IDs
only. It counts both actual 200 MHz SH-4 edges per 100 MHz Holly tick in the
same 0–75, 75–150 and 150+ ms bands. An incomplete, canceled, mismatched or
overflowing interval is not reported as a complete record.

A TA-only soft reset clears the list builder without invalidating the pending
render, active raster or writer. GPJ1 keeps the bookends across that reset.
CPU restart and the other PVR soft-reset bits still cancel the interval.

The SH-4 distinguishes instruction fetch, operand read, dirty victim
writeback and other stores using the held bus winner. A store queue draining
to work RAM counts as a WRAM store. A TA-directed drain stays in the SQ
bucket. The AXI observer
captures that transaction's type and token at the actual CPU-owned WRAM
grant. It holds them through the last logical reply and does not infer an
owner from shared AXI traffic or a sampled PC. A stale token or inconsistent
direction invalidates the interval. Within the exclusive CPU budget, the
record separates pregrant and address service, accepted AR to first R,
physical response to first logical word, the adapter's narrow tail and the
remaining CPU-side tail. Writes distinguish AW/W service, B response and
local completion. Time before or after a qualified adapter phase stays in
the corresponding CPU/bridge bin. A first physical response can occur
while the SH-4 is still in SEND.
The observer holds the adapter phase, owner, fault and overlap sample in the CPU domain
after a shared edge, so both CPU slots use that exact sample.

Retire, sleep, FP, SQ, PIO, instruction-fetch wait, decode/execute and
residual slots close the rest of the same interval. GPJ2 refines three of those
bins while retaining the same CPU priority order.

- `retire_callback` and `retire_outside` partition retirements on the original
  COMMIT edge. The classifier samples the architectural PC at EXECUTE.
  The stock City Escape loop includes even PCs in `8c12cb98..8c12cbb2`
  and `8c12cbb8..8c12cbbe`. The two shared instructions at `8c12bf50`
  and `8c12bf52` count only with PR `8c12cba0`. `callback_entries` counts
  `8c12cb98` within the callback total. These are counts of instructions.
  A gap can start or end partway through an iteration.
- `fpu_wait` splits by the executing opcode captured at execute, not by the
  last retired PC or by prefetched instructions. The `fp_fsrra` and other
  opcode bins count `FP_WAIT` slots whose terminal result was not ready,
  not instructions or all time spent executing the opcode.
- `other_cpu` splits by core stage. The split separates issue/consume,
  instruction translation, issue/control, data translation, data TLB,
  request/byte modify, three data wait cases, integer result, multiply/MAC,
  FP setup and finish, local SQ, exception/debug and the remaining residual.
  Data wait distinguishes an owned external operand bus, a queued operand
  request and neither. The internal bin is not a cache-hit counter.

The VBT1 extension retains the three phases of `core_data_wait_internal` on
the same CPU edge as the parent. Each band has its own counters.

| Phase | Clocks counted inside the internal wait |
|---|---|
| `wait_cache_return` | The selected operand-cache or instruction-cache array completion is ready for the CPU, outside a line-refill handoff. This includes a store completion or an uncached read returned through the operand cache. |
| `wait_refill_handoff` | The operand cache has accepted word seven of an actual line refill. Count the following local DONE and, on a copy-back store miss, UPDATE. The final bus beat keeps its existing owner. |
| `wait_request_setup` | The remaining local control clocks, including tag checks on hits and misses, victim-word preparation, local updates and UBC register service. `DATA_REQ` and an already queued or externally owned operand have their own original bins. |

The I-cache independently bins every edge as no event, `ifill_started`
(first accepted cacheable read), `ifill_completed` (accepted word seven),
or `ifill_cancelled` (first flush of an outstanding fill, including between
words). A flush wins over the last response. Hits, uncached requests, a
flush before acceptance and draining a discarded reply contribute no event.
A completed line need not be consumed. A line crossing a cut contributes
each event to the band containing that edge. The reader checks that one
possible initial occupancy explains all three bands with at most one live
fill. A simultaneous retirement retains its own count.

VBT1 counts every outside retirement in the 0–75, 75–150 and 150 ms onward
bands. The SH-4 registers `retired_pc` at COMMIT. On the next CPU edge we
classify that PC with the delayed winning role. A stall cannot repeat the
previous PC. DONE counts and START is excluded. No PC can be both an
internal wait and a retirement, so they share the same histogram RAM.

| Inclusive virtual PC range | Stock City Escape work | Flycast instructions | Entry hits |
|---|---|---:|---:|
| `8c141b96..8c141c00` | FTRV and FSRRA transform | 118,986 | 34 |
| `8c155ab0..8c155c9e` | FP conversion and packing | 40,715 | 2 |
| `8c126df4..8c1270ce` | Nested load, FMAC and store queue helper | 100,982 | 200 |
| `8c1418ae..8c1419a4` | Second transform, excluding its helper | 83,458 | 26 |

The reference columns cover two retained stock Flycast START-to-START
intervals. Each range starts at the observed call target and ends with its
RTS delay slot. All 344,141 hits agree with the innermost matching call in
that trace. The counters include other paths within those bounds. They
exclude aliases and callers outside the ranges. An entry hit counts a visit
to that PC even if the transfer was a branch. A visit can cross a band cut.

The CSV `pc_<start>` counts include `entry_<start>` hits. The four range
counts plus `pc_other` must equal `retire_outside` in each band. Callback
and I-cache events keep their original definitions. The counts measure
instructions. Estimating time saved requires separate cycle evidence.

One controller starts, advances, cancels and holds all five histogram banks.
Each bank accepts one sample per CPU edge. The 100,000,000-cycle watchdog
keeps every count below the 27-bit limit. The receiver checks the AXI,
CPU, joined, shared wait/PC and fill totals separately against that same length.
IRQ and video events can coincide and retain parallel counters.

The legacy AXI/SQ and IRQ counters remain independent observations. Do not
add them or the SH-4 detail to the 32-bin budget or read the residual as guest
polling time.

GAPC is off by default. For standalone simulation, generate the board mailbox
wrapper with `python3 build.py sim --board-gdrom --gapc-diagnostic --output DIR`.
Use the six diagnostic CPU, cache, bridge and AXI source overlays from that same
output directory instead of compiling their stock copies. The generator and
the managed synthesis verifier bind both the unchanged stock digests and the
exact derived diagnostic bytes. The stock RTL, including the GD-ROM mailbox,
retains its native signoff source pins.
Compile the normal wrapper/board sources with the Verilog macro
`FES_DC_GAPC_DIAGNOSTIC` and add these board files to the simulator source list:

- `gapc_roles.sv` and `fes_dreamcast_gap_related.sv`
- `fes_dreamcast_gap_bridge.sv` and `fes_dreamcast_gap_histogram.sv`
- `fes_dreamcast_gap_cpu_profile.sv` and `fes_dreamcast_gap_cpu_transport.sv`

Preserve the 200 MHz CPU and 100 MHz Holly related-clock phase. Use
`make test-gapc` for asset-free executing-CPU, packet, aperture and host-reader tests. The
private managed `project --gapc-diagnostic` and
`synth --gapc-diagnostic` routes also require
`--wip --aica-audio --aica-sdram --native-aica`. Only the latter invokes
`quartus_syn`, with a GAPC-specific canonical build ID. The executable
must match the pinned Quartus wrapper. The staged QSF and raw native QSF
hashes are retained separately. The verifier admits only the known native
generated-IP assignments and equivalent placement-option rewrite, while
the clock/PLL, constraints and observed-domain RTL remain bound. This route
does not fit, assemble, run timing signoff, or export a package. A fitted
private diagnostic needs separate timing evidence and qualification.

Managed GAPC staging uses the fixed HPS-first profile's video and audio PLL
locations and routes the existing 50 MHz audio reference from `CLOCK1_50`.
It verifies both generated clock connections and the matching reference
constraint. This does not select wet AICA or change the 200/100 MHz machine
clocks. The assembled HPS I/O hash must still match the running boot profile
before considering a kit load.

`make gapc-hps` builds the matching GPJ2 reader for Linux on the HPS.
On an independently admitted fitted diagnostic image, `gapc-hps` emits raw CSV for up
to 60 seconds with a 5 ms delay between polls. It takes the nonblocking
`/run/fes-dreamcast-trace.lock` lock. `gapc-hps --check-lock` checks this lock
without accessing the FPGA. Once the diagnostic core is loaded,
`gapc-hps --check-aperture` checks the same lock and the GPJ2 and VBT1 identities without
consuming a record. Run exactly one cooperating reader. Do not run frame/boot
trace clients or swap the bitstream while collecting. The ordinary GD-ROM
data service uses separate registers.

If the CSV is empty, run `gapc-hps --health` during an actively rendering
scene before repeating a long capture. The five-second probe consumes the
records it reads and reports empty polls, lost pins, cursor rejections, valid
records, and the fabric's transport drop counter. It also reports these
totals before and after the probe and their deltas, even when nothing
publishes. It does not report gap timing.

| Counter | What it counts |
|---|---|
| `writer_dones` | Attempts to open a gap. Zero means no measured writer activity. |
| `marker_discards` | Rejected DONEs and marker aborts of still-counting gaps. One edge can reject a new DONE and cancel a different, open gap. |
| `axi_owner_discards` | First failing SH-4/AXI tag, direction, or adapter check in a candidate. |
| `sq_owner_discards` | First failing SQ ownership check, when the same slot was not already rejected by the AXI check. |
| `histogram_discards` | A held histogram blocked the start, or the interval ran past the histogram watchdog. |
| `marker_pairs`, `histogram_completions` | Progress through the marker bridge and the CPU histogram. These are milestones, not counts of host-visible records. |

An idle fault, a repeated fault after the gap is discarded, and the excluded
START edge do not add another ownership discard. An abort of a still-counting
gap takes precedence over an ownership failure on the same slot. Fabric
transport drops and lost host reads are separate. A probe can start or end
with a gap in flight, so the deltas are not required to balance. The reader
does not report deltas across an observer reset, saturation, or an unstable
read. Inspect `discard_delta_valid` before using them.

If `axi_owner_discards` increases, run `gapc-hps --axi-first-failure` while
the scene is active. It arms once, waits up to five seconds, and prints the
first discarded CPU slot in that arm without taking a GPJ1 timing record.
It prints `axi_failure_valid=0` and exits with status 1 if none was recorded.
`cpu_edge=shared` means the CPU edge coincides with the 100 MHz Holly sample.
`intervening` uses the held Holly sample and the live 200 MHz CPU inputs.
`on_done=1` identifies a rejection on the opening slot. Expected and observed
tags are the GPJ1 `{token, kind}` values, not the physical AXI IDs. The two
directions are shown separately. `cpu_sq=1` identifies a selected SH-4 store
queue drain, which can target work RAM as well as TA.

`adapter_phase` is 0 for idle, 1 for pregrant, 2 for address, 3 for write data,
4 for first response, 5 for wide tail, 6 for first logical word, and 7 for
the logical tail. `adapter_state` is the underlying adapter FSM (0 idle,
1 write beat, 2 write reply, 3 read address, 4 read reply, 5 read word,
6 done, 7 framebuffer row start). The two masks identify why this slot was
rejected, including adapter faults recorded even when the phase is idle.

| Bit | `reasons` | `adapter_faults` |
| --- | --- | --- |
| 0 | Adapter bad flag | Previously poisoned transaction |
| 1 | Unclassified wide tail | Memory not ready during the transaction |
| 2 | Tag mismatch | Misaligned system grant |
| 3 | Active phase has no valid CPU kind | AXI read response error |
| 4 | CPU kind conflicts with phase direction | AXI read without RLAST |
| 5 | WRAM operand role has an inconsistent kind | AXI write response error |

A published interval is single-use, even if its lease expires. The reader
rejects revoked or changed tokens, checks the mailbox epoch and rejects
repeated or older leases, even if an ordinal restarts. Logical resets revoke a pin
without reusing its token within the loaded image.

The tagged diagnostic page keeps its 34 exact aliases on this image only.
Under a pin, tagged `0x8c` rewinds the stream and reports the previous read
count. Repeated `0x8d` selections return the two overlap counts followed
by 64 words per band. Within the first 32 slots, offsets 0, 2 and 6 hold
outside, callback except entry, and entry retirements respectively. The
next 16 are FP opcode leaves and the final 16 are core-state leaves.
The reader reconstructs retire, FP wait and other CPU totals in the
original `b{0,75,150}_*` CSV columns and appends the
leaves as `sh4_b{0,75,150}_*` columns. The mailbox source and address map
are unchanged. The reader checks the GPJ2 identity, pin, interval length,
all three band totals and their fold back into the coarse CPU counters.
GPJ2 and older readers reject each other's aperture identity.
While unpinned, tagged `0xb7` advertises `VBT1` (0x56425431). Under a pin
it returns the original sequence. Readers reject a mismatched extension
before acquiring a pin. Words 194–241 hold three groups of 16 in band
order. Offsets 0–2 hold cache return, refill handoff and request setup.
Offset 3 counts all slots outside both the internal wait and outside
retirements. Offsets 4–11 hold four pairs in table order, each with
non-entry hits followed by entry hits. Offset 12 is `pc_other`. The last
three words must be zero. The reader checks the wait and PC splits against
their independent parents and all 16 words against the band's duration.
Words 242–253 hold three groups of four I-cache bins in the order above.
Words 254–259 report VBlank-in timing. All 260 words share the same record,
pin and sequence. The first four timing fields use one-based CPU slots.
Slot 1 is the writer DONE edge. STARTRENDER is excluded. Zero means the
event did not occur in this gap.

| Word | CSV field | Observation |
| --- | --- | --- |
| 254 | `vblank_in_last_slot` | Last raw VBlank-in assertion |
| 255 | `vblank_in_irq_slot` | Last SH-4 interrupt acceptance with only VBlank-in eligible at the selected Holly priority |
| 256 | `vblank_in_shared_irq_slot` | Last acceptance with VBlank-in and another enabled source at that priority |
| 257 | `vblank_in_w1c_slot` | Last guest write to clear VBlank-in in normal interrupt status |
| 258 | `vblank_in_retire_callback` | Callback retirements from the last assertion through the slot before START |
| 259 | `vblank_in_retire_outside` | Other retirements in that same suffix |

Raw assertions and clears occur on shared edges, in odd-numbered slots.
IRQ acceptance uses either CPU edge. Each stamp stands alone. An interrupt
or clear may refer to a bit already pending at DONE. Both retirement counts
are zero without an assertion. Each new assertion restarts both counts and
includes its own slot. They overlap the per-band retirement counts.

In VBT1, `events_5` and `events_6` select VBlank-in alone and VBlank-in
shared respectively. VBlank-out at the same priority counts as another
source. Earlier revisions grouped the two VBlank sources. The raw counts
in `events_0` and `events_1` still distinguish IN and OUT.

For a nonzero timestamp `s`, the elapsed time since DONE is `(s - 1) / 200000`
ms and the time until START is `(2 * holly_ticks + 1 - s) / 200000` ms.
The number of earlier assertions is `events_0 - 1` when IN was observed.

Without a pin, the same two adjunct selectors still contain health.
Tagged `0x8c` rewinds the health stream and returns
`0x4744` in the high halfword and the observer reset epoch in the low one.
Tagged `0x8d` reads one word per select. The first three words pack writer
and marker counts, AXI and SQ counts, and the histogram discard count with a
zero high halfword, respectively. All five counts are saturating 16-bit
values. Words four and five are the 32-bit marker-pair and histogram-completion
counts. The five health words are unchanged. Reading health
does not make a packet unavailable.

The optional first-failure extension appends `GAX1`, the 16-bit arm sequence
above the 16-bit discard ordinal, and the latched slot. Both counters saturate.
A tagged `0xb3` arms the latch only from the unpinned page after all eight
words were selected and `0x8d` is still selected. Under a pin, `0xb3` still
reports the lease. The reader confirms the new arm sequence in the same reset
epoch before waiting. A later bad slot does not overwrite the first one.

C5 measures CPU-owned PIO SEND backpressure at the G2/PVR boundary, not
DMA, read replies, or full instruction stall time.

Save the raw capture from a single reader invocation, then run
`python3 gapc_summary.py city-gpj2.csv` in this directory. The report ranks
exclusive buckets by their share of counted time in each band and keeps
mailbox epochs separate. It checks the SH-4 splits against their parents
and reports them by band and across the full gap. The `core_data_wait_internal`
section reports each phase in milliseconds and as a fraction of that parent.
For PIF1, LPC1, PCR1 and VBT1, `activity_by_gap_duration` compares mean counts in 180 to under
190 ms gaps and gaps of at least 220 ms within each epoch. It reports the
difference only when both groups exist. Historical GPJ1 and GPJ2 CSVs
retain only the detail measured by those captures.
For PCR1 and VBT1, `activity_by_gap_duration_and_band_ms` repeats that comparison
for each band. A missing tail contributes zero to the whole-cohort mean.
Use the CSV for scene-matched comparisons if gap durations have shifted.
VBT1 adds `vblank_in` per epoch. Assertion and suffix medians include every
record with an IN assertion. Handler medians require strictly ordered last
assertion, unambiguous acceptance and clear, with no shared acceptance from
the assertion onward. Check `classification` for absent, shared or incomplete
observations. Ordering alone cannot prove which event caused the render.

For historical LPC1, `outside_pc_after_150_ms` reports the most sampled addresses
and 4 KiB page counts by duration group. A window with over 2,097,152
eligible instructions retains its full CPU counts and is flagged and
excluded from the PC comparison. Sample frequencies estimate instruction
mix. They do not measure elapsed time or identify a function by name.
Compare against an uninstrumented stock capture
before drawing a throughput conclusion. Off-board tests validate the counter
and its readout, not the native cause of the gap.

The retained scanout-on build `a5604a024` has a separate, exact-fit private
seal in `scripts/seal_de25_gpj1.py`. It runs from the original native review
host using the clean `fa6076687` misteross checkout and the retained fitted
input, platform, audio, PVR and HPS-first review records. Pass `--fit`,
`--review` and `--source` to validate them. Add `--seal-to` for the private
format-2 `.fcore` store. The pinned review profile and normal package reader
reject changes to the record, databases, reports, assembled phases and payload.
The ordinary `managed.py` GAPC selectors still cannot export packages. The
private dry-AICA package is for a core-only diagnostic, not the registered wet
profile, a catalog publish, hardware acceptance, or a kit claim.


### Cube frame profiling

On the leased kit, run `gdrom-hps --frame-profile` alongside the media service
once the cube is rotating. It polls for 60 seconds and prints a CSV row when a
render completes or the HDMI reader latches its source. It owns the diagnostic
trace selector during sampling. Other trace clients must run before or afterwards.

All times are unsigned 32-bit ticks of the 100 MHz Holly clock. Subtract modulo
2³². Frame zero contains no completed render. A new frame number supplies the
accepted render start, final framebuffer completion, cycles with an unaccepted
framebuffer write, cycles with an unaccepted external texture read, and cycles
in the perspective divider's iterative DIVIDE state. These three counters can
overlap. The independent scan sequence and timestamp identify when HDMI acquired
its source. Bits 23:0 of field_address are the actual VRAM address and bit 24
is the guest field. Match both interlaced addresses of each cube buffer when
counting flips. Sequence gaps identify missed observations.

Each raster writes its start timestamp into the slot it owns. Raster retirement
hands that slot to the writer without copying the timestamp. If a new raster
starts while the old framebuffer completion is recorded, the writer and host
snapshot still observe the pre-edge records.

The private mailbox selector at 0x2c accepts 0x90 to freeze both records. Read
0x30 after selecting each word 0x90–0x98 in CSV order. Selector 0x99 identifies
this layout as PRF1.

`gdrom-hps --ta-bank-trace` samples the render profile together with the last
raster's pending STARTRENDER sequence, latched FB_W_SOF1, REGION_BASE and
PARAM_BASE context. It records that geometry half's accepted TA packets,
completed strips, applied list-init generation, polygon C2 completions and
list-done mask both at the kick and at raster begin. An applied continuation
sets the corresponding sticky bit until that bank is initialized again.
Counters other than the global rising-edge TA soft-reset stamp are per
physical 4 MiB half. Counts are modulo 16 bits for packets and strips and
modulo 8 bits for init, reset and C2. TA events use a one-clock observation
stage. A trace snapshot contains the events already counted before that edge.
Each context register has a live and a frozen slot. STARTRENDER records the
live slot selections, and later register writes leave the frozen values
untouched until the next kick. The host trace layout and capture edges are
unchanged.

The separate raster sequence lets the reader associate a render kick with
the correct completed framebuffer profile even if the next raster begins
while the previous frame's last row is retiring. Never tie the two records
by row position. Both are frozen by the same 0x90 selector. TAT1 at 0xa8
identifies the extension, which is read at 0x9a–0x9f and 0xa9–0xab. The capture
time in Unix nanoseconds uses the same kit clock as the HDMI-independent
framebuffer probe.

## Opt-in DE25 WIP package

The managed producer's `--wip` mode (or `make fit-managed MANAGED_WIP=1
MANAGED_SEED=4`) exports `fes.dreamcast` with the
`de25-linux-dreamcast-v1` profile only after the normal fit and full package
signoff. It uses 200 MHz SH-4 and 100 MHz Holly. It neither replaces
`fes.menu` nor adds a catalog entry. Diagnostic builds retain their JTAG boot
path. The WIP package stages firmware through the HPS and does not use JTAG.

During a running WIP session, `gdrom-hps --framebuffer` writes one raw guest
field as PPM to stdout without using HDMI or JTAG. Both RGB565 and XRGB8888
are supported. The first metadata read latches the size, base and parity
before row reads, so field selection does not change partway through the
read. The guest can still render into memory, so pause it for a stable image.
`gdrom-hps --framebuffer-probe` samples 64 spaced VRAM words per observation
for ten seconds and prints CSV with start/end wall timestamps, source address,
field parity and nonblack-word count. Run one such diagnostic after the
runtime has finished booting, and finish it before asking the runtime to
stop. The HPS framebuffer capability is `FBR1` at loader cursor 28. The
loader's VRAM aperture remains read-only, is inactive while the guest is held,
and does not expose work RAM through the HPS. `make test-hps-boot` checks
that fencing and both banks. `make test-framebuffer-tool` checks field layout
and pixel conversion off-kit.

For the board-SDRAM WIP variant, add
`MANAGED_NATIVE_AICA=1 MANAGED_AICA_SDRAM=1` to the managed build, or pass
`--wip --native-aica --aica-sdram` together with `--gdrom --live-video` to
the producer. The HPS still boots the firmware and services disc requests.
The FPGA runs the AICA ARM boot subset and uses the board SDRAM for its
2 MiB wave RAM. This variant does not add a catalog entry.

The board-SDRAM WIP build selects M20K storage for the HPS scanout
interconnect’s 193-entry, 274-bit response FIFO. The producer checks the
generated FIFO and its parent against the reviewed sources, records the
original and derived parent digests in `combined/hps/generation.json`, and
verifies the one-parameter change before and after the compile.

The same build enables inferred RAM for the HPS SDRAM adapter’s 16-entry,
441-bit AXI read-response FIFO. It checks the generated adapter, interconnect
and FIFO sources and records the derived wrapper digest. The change applies
inside the read FIFO wrapper, leaving the adapter and write FIFO settings intact.

On the managed Linux DE25 kit, use kit software built from the same revision.
Stage the sealed core package under the runtime's existing package root (for
development, `/tmp/fogcast-development/core-packages`). With the ordinary MENU
idle and the kit claimed, opt in explicitly using the local launch command.
There is no service override or catalog change:

```sh
mister-runtime dreamcast-launch /absolute/package/directory PACKAGE_ID /absolute/dc_boot.bin /absolute/disc/disc.gdi
mister-runtime dreamcast-stop
```

The BIOS is a user-provided 2 MiB image. An optional final argument names
a user-provided 128 KiB flash image. Without one, launch starts with erased
flash; an already configured retail flash image is useful to skip first-boot
setup. Nothing is written back. Use an ordinary GDI with each track a regular
file next to the descriptor. Keep those files unchanged during play.
The runtime opens them read-only before programming and holds those handles
until Stop. No BIOS, flash or game media is distributed by the build.

Stop holds the SH-4, ends the disc service, drains the managed scanout and
returns to the selected idle MENU using the normal runtime lifecycle.
The dedicated Stop refuses to stop a different core. This WIP is intended
for kit-local use and offers HDMI and one controller with digital buttons
and the main analog stick.
It does not offer mixed audio, VMU, saved flash, disc swapping, or
automatic recovery of an interrupted WIP daemon. Use Stop before changing
the software bundle or restarting the service.

The private managed `project` and `synth` diagnostics can select
`--icache-validity-tdp`. This moves the SH-4 instruction-cache validity bits
into 16 explicit M20K banks while preserving the original fetch and
array-access schedule. The selector binds the reviewed I-cache source and
the staged and native QSFs. Standard builds leave it off. This option does
not admit a fitted artifact to packaging or sealing, and a synthesis
result does not establish 200 MHz timing.

The wet renderer uses the perspective quotient at the paired pixel in
each axis to select the texture level for supported small opaque VQ and
mipmapped 256-pixel opaque or sorted translucent VQ materials. The vote
stays with the winning fragment through tile replay and stalls. If the
paired quotient is outside the supported signed range, the sampler retains
the existing affine estimate. The stock non-Gouraud profile retains its
original selection. The Holly `test-mate_q` and `test-mate_qfifo` targets
exercise parity, stalled outputs, reset, and queue wrap.

For the exact reciprocal Gouraud diagnostic, append
`--holly-gouraud-reciprocal` to an existing managed `project` or `synth`
command using `--holly-stream-reciprocal`. It is not a build, package, or seal
option. Staging derives the reviewed Gouraud sampler from the exact streaming
sampler, preserving the stock checked-in sampler. Both the project and its
Dreamcast source directory carry identical `uv-reciprocal.hex` and
`color-seeds.hex` files, because the inferred ROMs use literal basenames.
The managed checks bind the sampler, ROMs and QSF phases before and after the
native tools. The matched whole-sampler OOC experiment measured 5,873 to 5,636
estimated ALMs at the cost of 32 additional DSP blocks. This is not a
whole-board fit or timing result.

The private managed wet wave `project` and `synth` actions can opt into
`--aica-live-trace-ram` alongside `--wip --aica-wave-service` and its normal
audio options. The option derives the reviewed e625 live trace leaf into
the existing staged source path and uses the existing GD-ROM snapshot
macro. It leaves the tracked stock trace source and ordinary package
source pin unchanged. Selected builds bind the derivation, exact output and
native QSF phases and cannot be packaged or sealed. The mode is off by default
and conveys no fitted or hardware signoff.

The managed `project`, `synth` and `build` actions also support
`--wet-wip-profile de25-wet-wip-v1`. This selects the fixed 200 MHz SH-4 and
100 MHz Holly combination with seed 4, native wet AICA and board wave SDRAM,
the explicit MMU and instruction-cache RAM, the streaming and Gouraud samplers,
and the stock AICA trace. Quartus synthesizes this profile for area and uses
maximum placement effort with the high-performance fitter. Do not combine the
profile with individual design selectors.
The profile has its own build identity and does not change ordinary `--wip`.
Only `build` can export a private WIP package. It runs the existing managed
source, timing, async input, reset and HDMI reviews, plus fitted wet mixer
routes, reset roles, SDRAM, wave CDC and PVR reset-copy checks. The fixed wet
layout keeps the video PLL at `IOPLL_X63_Y0_N91` and places the audio PLL at
`IOPLL_X106_Y53_N346` off `CLOCK1_50`, outside the HPS I/O bank. Neither change
alters the SH-4 or Holly clock target or audio crossing bounds.

Wet package admission also checks the HPS-first compatibility of the exact
compiled phase pair. The Quartus assembler and native PFG must report the
board baseline HPS I/O hash. The conversion receipt and assembler checksum
bind the phase files to the same fitted SOF whose timing was reviewed. PFG
must also report an intact fabric payload. This is a package check, not a
flash, boot-image change or claim of kit acceptance. Project/synthesis output
and a private placement fit cannot qualify a package for the kit.
