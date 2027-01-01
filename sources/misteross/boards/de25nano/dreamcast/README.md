# DE25-Nano Dreamcast

See [tested-software.md](tested-software.md) for the retail compatibility ledger on the sealed `#1033` CPU HDMI development package.

## CPU HDMI core

The Linux launcher uses an independently sealed format-2 `fes.dreamcast`
package. The CPU presents the guest image through the shared HDMI plane,
delivers input to Maple and services GD-ROM reads. The BIOS, settings
flash and disc are separate inputs. No firmware or game data is part of
the FPGA project.

Maple port A identifies its pad as `Dreamcast Controller` in the 30-byte,
space-padded DEVINFO product field. Sega Bass Fishing checks that name
before it accepts controller input, even at the memory card prompt.

To stage the hardware for inspection from the FES root, run

```sh
make -C sources/misteross/boards/de25nano/dreamcast project-playable
```

Set `VENDOR_ARCHIVE` to the pinned DE25 resource ZIP if it lives elsewhere.
The default output is
`out/de25-dreamcast/project-playable/managed/combined/hps`.
Inspect `inputs.json` there and the files under `project/dreamcast`.
Staging is offline: a build makes the memory's system, the audio clock and
the reset file with Quartus, from [`../ip`](../ip), before it generates the IP. The project identity is for inspection only.

For a Linux and FesOS library build, run the following from a clean,
committed checkout with a fresh `BUILD_DIR`. Set `QUARTUS_LICENSE_FILE`
for a file-based license.

```sh
make -C sources/misteross/boards/de25nano/dreamcast synth-playable
```

The target enters the Quartus Pro queue for seed 4. It records
`dreamcast_playable=de25-cpu-hdmi-gdi-v1` before generating the embedded
build ID. The profile fixes CPU HDMI, HPS-only boot, read-only GDI,
the City renderer with TA reset, the direct-address SH-4, full serial
and user break logic. The producer verifies both FIFO selections, the
generated assignments and clocks. `FES_DC_PLAYABLE` removes the RCL1
event recorder. Its four selectors read zero. The live counters remain.
The `project-cpu-hdmi` and `synth-cpu-hdmi` measurement targets retain
the recorder and cannot supply a playable package.

The synthesis record is in `out/de25-dreamcast/synth-playable/build-inputs.json`
by default. Complete the fit and multicorner timing on that project.
The independent package reader must check the ordinary playable profile,
the placement and all timing findings, HPS compatibility, assembly and
the exact payload against the original sources before sealing. Verify
the archive with that source checkout before installation. The generic
`build --package` path rejects both CPU HDMI profiles.

The reference is the sealed build `8239895393dc966533bab8a687a335e6`
from source `6c19e6baec9fd4bfa6a99c86755cd51fe7342e7c`. Keep that
archive intact when testing compatibility. A new build has its own
identity and needs fresh evidence. Main has a newer shared SDRAM
controller and device defaults. Only this profile explicitly preserves
the reference wave RAM timings in picoseconds. At 50 MHz, tRCD and
tRP each take two clocks (22,500 ps), tRAS takes three (45,000 ps),
tRC takes four (67,500 ps) and tRRD takes one (15,000 ps). The deadline
and pin-level simulations use these values too.

The core runs without address translation. Enabling MMUCR.AT stops the
guest. The HPS boot interface also claims writes at the drive's offsets
`0x34` and `0x38`. These writes cannot reach CD-DA data and control on
this build, even if the drive status advertises CD-DA. Leave CD audio
streaming disabled. AICA remains active.

### Network monitor audio

The CPU HDMI writer copies each stereo pair accepted by the HDMI audio
transport in the 100 MHz domain. It uses the existing 48 kHz PCM2 ring
at byte offset `0x01005000` in the same HPS grant as the video slots.
The [network stream](../../../../../docs/de25-kit-hil.md) reports
`X-FES-Audio-Source: pcm2` when attached to a live ring. A core built
before this writer supplies no samples to the monitor.

The writer packs four stereo pairs per beat and uses the same shift
register for headers. It waits for the video burst and its response
before borrowing the port for one beat. It invalidates each slot before
reuse and publishes a sequence only after the 128 pairs, IEEE CRC-32
and metadata reach memory. A missed pair leaves a sequence gap. HDMI
never waits for a reader. Holding the window drains the current write
and a fresh grant clears the publication head.

The host sees transfer errors from both writers. An audio write failure
leaves video page tracking active so the exporter can still discard a
field that the renderer overwrites during the copy.

Run `make test-aica-i2s` for the HDMI sample comparison and
`make test-frame-export` for stereo layout, CRC, concurrent video,
ring wrap, stalls, write failures and regrant.

## Bank B memory

The combined SH-4 and Holly RTL uses the first 8 MiB of FPGA-side LPDDR4
bank B for texture reads, framebuffer writes, SH-4 PIO, and PVR DMA. Direct
TA texture uploads join the same port and use the aperture selected by
LMMODE. The 64-bit aperture interleaves four-byte words from the two Dreamcast
banks. The 32-bit aperture places those banks end to end. Both views share
the same LPDDR4 bytes. Both apertures share a 64 KiB four-way M20K cache
with 512 sets of 32-byte lines. A byte write from the loader or PVR invalidates
the affected line. A framebuffer burst invalidates each line as AXI accepts
its data beat. The upper half of each aperture reads as all ones
and discards writes.

The PVR memory port also serves 128 fog-table entries at `0x005f8200–0x005f83fc`
and 1,024 palette entries at `0x005f9000–0x005f9ffc` from local FPGA RAM. Both
tables honor byte strobes. Fog entries store the low 16 bits and read back
with zero in the upper halfword. The same endpoint serves the Area-0 mirror
and PVR DMA.

Holly queues a 32-pixel RGB565 row or up to 16 packed RGB888 pixels per
request. With 2:1 interlacing, a render writes only the selected field
and advances one stride per pair of raster lines. SCALER_CTL bit 18
selects the second field and FB_W_SOF2 when set. Vertical filtering
remains unimplemented. The writer uses the low two mask bits to suppress the
first and last byte of a clipped halfword. The writer can release a row slot after the adapter
takes the data. A pending response flag delays frame
completion until the final response. Even and odd halfword lanes have separate write paths.
Eight 16-bit banks each hold four beats for each of the two row slots.
A read returns one 128-bit quarter of the published row on the next clock.
The build slot can update adjacent halfwords in different banks even when
a packed pixel crosses a beat or wraps from lane 31 to lane 0.
The AXI master emits masked, interleaved 256-bit beats. A row crossing a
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
same Bank B port. The adapter can return a pair of 32-bit words on each
100 MHz edge from a held line or one 256-bit LPDDR4 reply. The bridge
delivers one word per 200 MHz core clock. An early terminal reply lets
the cache request the remaining words individually. Aligned channel 2
DMA reads can also use a full line, in the original word order.
DMA and loader writes cannot split an accepted line. Existing RAM tag
invalidation still applies.

The external-memory Holly system stages up to 64 32-byte SH-4 store-queue
packets. The CPU can fill the next packet while Holly drains the current
one. The selected owner retains its turn through that packet's last
accepted word. Ordered guest PVR/TA commands wait for the queue to drain,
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

## Compact City Escape project

Use `project-playable` above to select the City renderer. It stages the
Holly sources, the four-entry footprint queue, the exact City delta on the
Gouraud sampler, the viewport ROM and two native floating-point IP inputs.
The producer checks the TA reset policy and the fixed burst settings.
Keep the original 200 MHz SH-4 and 100 MHz Holly constraints and the native
reset, audio and HPS I/O checks for each new placement.

For tightly packed, page-aligned interlaced RGB888 fields, the CPU
capture path tracks which display pages have changed. It can skip a clean
repeat only after observing the alternating pages and a completed draw.
A capture that targets an active draw waits for completion and expires at
the next field. Other layouts keep the normal cadence. Run
`make test-frame-export` to check page changes, retries and write snoops.

The City sampler keeps raw four-tap reuse for direct and VQ textures.
Indexed and YUV422 requests use the full conversion path because a cached
halfword alone lacks the palette lane or the neighbouring chroma sample.

The City profile selects `FES_DC_WRAM_WRITE_GATHER`. An uninterrupted dirty capacity eviction writes all
eight words in a single 32-byte beat. A competing system request or loader access waits for the accepted
prefix to reach the AXI write response. PVR and wave requests can proceed
while gathering because their physical ranges are disjoint. A failed victim write holds the CPU and DMA until reset. Run
`make test-wram-writeback test-wram-stream test-wram-clear test-frameburst`
to check ordering and error handling. The new profile requires separate
fit, timing and hardware evidence.

## Fit without user breaks

Add `--no-user-break` to `managed.py project`, `synth` or `build` with
`--wet-wip-profile de25-wet-wip-v1` (with or without `--holly-city`) to define
`FES_DC_NO_USER_BREAK` for the SH-4. It is an area measurement, not a product:
the build record carries `dreamcast_user_break`, so its `BUILD_ID` differs, and
`build` stops after `timing.json` with no fitted review, signoff or package.
Without the flag the profile is unchanged.

The SH-4 keeps the user break registers and has no address, ASID or data
comparator, no probe wait and no break exception. A guest can still write and
read BARA, BAMRA, BBRA, BARB, BAMRB, BBRB, BDRB, BDMRB and BRCR at
`0xff200000`–`0xff200020` and BASRA and BASRB at `0xff000014` and
`0xff000018`, at the same widths and with the same reset values. BASRB holds
its own byte here, where the full controller returns BRCR. No access
raises EXPEVT `0x1e0`, and BRCR.CMFA and CMFB change only when the guest writes
them. Run `make -C ../../../cores/fes-common/rtl/sh4 test NO_USER_BREAK=1`
with both `TEST_ONE_HOT_STAGE` values to check this.

### MMU-off City diagnostic

Add `--mmu-off` to the wet lean City project or synthesis invocation with
`--lean-telemetry --no-jtag-loader`. It compiles out
TLB translation and retains the direct address regions, cache controls,
and QACR store queues. Boot code may clear the TLB arrays while AT is
clear. A guest that sets MMUCR.AT stops with diagnostic fault 14 at the
enabling instruction. Use the full-MMU build for software that uses
virtual memory. The default profile still builds the full MMU.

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

For the FP32 City fit at `1015e631d`, the checker requires the original
hardware record and RBF. It traces one LAB register and ten active routing
registers back to controller stage zero. The two video control LUTs use
separate registered copies. The proof checks their polarity, all six VRAM
terminal connections, the idle-state copy and 272 native timing paths.
The mixer review checks the physical MMIO bit 3 copy and every output
control. Two of those bits use a bypassed LAB register followed by a routing
register. The review includes setup and hold for the entire output bank at
all four corners.

The same City export must reproduce both sides of the wave RAM handshake.
Quartus retimed the host state into 13 registers. The checker explores the
42 reachable states with all 64 input combinations per state, including
reset, cache hits, backpressure and replies. The registered launch drives
one two-stage request synchronizer. Its second stage and the bulk FIFO
release each have one physical receiver. The review joins their exact
pin and timing records to the fitted state transitions.

On this fit the reset-pending register and its copy have the same D,
clock and synchronous clear. The original feeds the two pending registers.
The copy controls mute and G2 write grouping. The proof checks that reset
stays pending through an outstanding write, lookup, group or bridge reply.
It joins the 25 fitted D inputs with the controller and wave state proofs.

The HDMI audio review traces all 32 held sample bits and the request,
acknowledgement and mute synchronizers. It checks the active-low fitted
mute state, request toggle and PCM capture equations against the final
Verilog export, then matches the drivers to the physical pins in the
independent audio timing review. Passing these individual checks alone
grants no package or hardware acceptance.

The City SOFTRESET check covers two endpoint groups. Bit zero resets the
TA and bit one resets the ISP. The final Verilog must agree with the
native register and pin inventory. The checker traces the staged write
address, enable and data, the thirteen ISP receivers and the nine abort
receivers. It maps timing endpoints back to placed atoms and recomputes
both centroids and total distances. The startup proof requires an asserted
Holly edge before the first observation, even with arbitrary power-up
values in the synchronous reset receivers. The no-advisory 6d fit and
the single-advisory c2cc fit keep their own source and topology checks.

The City readback proof follows the synchronous GD-ROM command to the
boot-history selector and all 32 reply bits. Writing `0x80` to the trace
selector captures the live sample. Reading word 3 at index `0x83` must
then return the system read-valid flag on bit 11. The proof leaves the
saved trace RAM contents arbitrary. It also checks both port bank copies,
the snoop, the VRAM owner and the retimed SH-4 SEND logic against 32
matching worst paths in the main timing report. The independent check
requires 360 setup and hold measurements and no asynchronous loads on
the eight selected registers.

The City routing check covers 60 further groups in the store queue,
sort DMA, G2, PVR and VRAM paths. It checks all first-register inputs
and outputs and both timing directions at four corners. Eighteen
sources have feedback paths. Those paths count in timing and fanout.
Only other destination atoms contribute to the placement distances.
The checker recomputes every centroid and tension value from the final
netlist and checks that every controller copy has a separate proof.

The City FP32 fit uses 329 of 358 M20Ks to help keep logic usage
within the device budget. Quartus flags 182 blocks below 10% utilization
with FLP-10000. Their 75,800 implemented bits include narrow data banks,
short queues and fragments of wider memories. The review matches every
warning to its fitted location, logical owners, bit count and percentage.
It reconciles the 15 shared blocks and checks storage per connected set of
memories. The 16 I-cache validity banks appear only in the allocation
summary. The review binds both native reports to the same hardware record
and payload and leaves all warnings unwaived.

The projected-road fit at `ae1c892b` has its own controller placement.
The original VRAM IDLE register drives the ready terminal. Its duplicate
shares the same data input. The controller proof checks the seven active
stage-one copies and all seven inverted terminal loads against the final
netlist. The raster `load_context` register drives ten synchronous clears
and 32 enables on bypassed cells. The checker compares the placed pins and
the functional netlist, then checks 176 controller paths and 48 additional
VRAM and raster paths across four corners.

The same road fit has 144 direct mixer outputs. Its MMIO captures use
copies of data bits 0, 2 and 4 and the write strobe. The checker requires
the same copy on every lane, with the original input, enable and clear
functions. The wave bridge has one request release, two FIFO live releases
and one initialization release. The original bulk completion register
drives the first Holly stage. Its copy feeds the local toggle logic.
Verification joins the fitted timing and physical pin evidence with the
state transitions, the retimed quota and queue bits, and the 19 sources
of the pending reset. The original pending register drives the mute signal.
The duplicate feeds back into the pending registers and seals the group.

The road fit routes the HDMI sample request through a copy of serializer
phase bit 2. Both registers must have identical data and clock inputs and
clear on loss of lock. The sample tick requires lock and all eight phase
bits high. The capture comparator receives `ack_sync` on DATAD and
`request` on DATAE. The physical pins, LUT equations and timing roots
must agree for the request, source hold and all 32 held sample clears.

On this placement the ISP reset has a direct register and a bypassed
duplicate. The reset proof checks their common inputs, seven routing
registers and ten abort receivers. TimeQuest measures both ends of 23
bus pairs and four trace readback pairs. The common bus and routing
reports must reproduce the selected paths at each applicable corner.
The original channel owner drives both feedback inputs and the transfer.

For a full mailbox write to 0x2c, low byte 0x80 captures live trace
bit 112 and 0x88 captures C2 snapshot bit 26. With no loader read in
flight, reads at 0x30 with index 0x83 or 0x88 return the respective
values on bits 16 and 26. The checker leaves unrelated memory outputs
unconstrained. It checks all 32 reply RAM data inputs and measures
both data and write enable for each RAM in all four timing corners.

The combined City and disc fit at `32a1804e6` has its own post-fit
review. Its selector matches the payload, original build record and
compiled City sources together. The checker verifies the reader revision
separately. Changes to design inputs, toolchain or evidence identity
invalidate the saved fit. Replaying the review leaves clocks, constraints
and the original record unchanged.

Four controller copies trigger endpoint warnings. The review also covers
the fifth copy that clears the video path. It checks the reset equation at
both synchronizer data inputs, separates 100 MHz and 200 MHz loads and
requires all 144 four-corner timing rows. The wave bridge has one pending
reset register. The state transition check uses the same 31 data sources
as the placed pins. The HDMI audio, wave and mixer checks use the same
final export as the controller.

The two LNT-30023 reports involve synchronous zero-data muxes. Posting
a TA packet zeros the read mask. Entry to that state initializes the
word counter. Background triangles clear texture fields while ordinary
triangles clear constant depth. The checker joins all 56 SCLR pins to
the fitted logic, including 19 bypassed cells feeding 89 Hyper-Registers.
It checks both polarities with arbitrary data, enable and prior state,
requires zero asynchronous loads, and verifies 1,160 setup and hold
paths through the actual pins across four corners.

Quartus retimes both CPU arbitration and the mixer write fields. The
review follows ARM and G2 byte enables, data shifts and feedback through
the 16 channels. It checks 576 register transitions and 432 connections
from MMIO capture through frame and accepted metadata to output controls.
The PVR review joins 35 bus and routing pairs to the worst paths and
maps packed register inputs back to their eight DSPs through the fitter
report. The 333 allocated M20Ks include four 1024 × 8 palette banks.
This layout still requires the complete board, timing and HPS I/O checks
before package export.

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
appears at its native 640-pixel width. Progressive RGB565 and RGB888
layouts display all 480 lines. The 238- to 240-line field layouts repeat
each selected field line vertically, with unused lines left black.
RGB888 uses 480 words per line with either contiguous or interlaced field
stride. XRGB8888 uses 640 words per line with interlaced stride. Both
retain all eight bits of each color channel. The viewport samples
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
a full-raster check of progressive RGB565 and RGB888, their 238- and 239-line fields, and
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
at `0x20010400` on boards without a capture window. On CPU HDMI boards,
the window occupies that address and the mailbox starts at `0x20010440`.
Platform Designer crosses the MMIO transactions into the
100 MHz Holly domain. The endpoint orders the external task-file accesses,
updates the drive interrupt, and presents one G1 DMA word at a time.
The host advances the mounted image only after Holly accepts the word.
Device reset discards staged DMA data and keeps the disc mounted.
The Linux host supplies the Q position as raw symbols in GET SCD format 0
and as frame addresses in format 1. CD PLAY and pause/resume track
the audio range and repeat count at 75 sectors per second. Native audio
profiles deliver [CD audio](#cd-audio) to AICA.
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
noise or the effects DSP. Its PCM valid can move within a sample period,
so the board audio path still needs an output buffer and rate conversion.

The managed `project` and `synth` diagnostics can select the experimental wet
path with `--wip --native-aica --aica-sdram --aica-audio --aica-wet-dsp`.
It is not enabled for ordinary builds or packages. `make test-aica-wet` checks
synthetic PCM, MIXS register accesses, DSP register polling at the sample
boundary, and default-off behavior. It also runs a synthetic ARM driver that
programs the voice and DSP while G2 accesses wave RAM. The wet path's fitted
area and timing have not been qualified.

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

### CD audio

When native audio is enabled, the HPS streams signed 16-bit stereo pairs
from raw GDI audio tracks. Each accepted AICA frame takes one pair at
44.1 kHz. The direct mixer snapshots EFSDL and EFPAN at offsets `0x2040`
and `0x2044`, applies the two Q15 gains, and sums both channels with the
voices before mono, master volume and clipping. EXTS0 and EXTS1 at
`0x45c0` and `0x45c4` expose the unscaled samples. The wet path also
holds this pair for DSP inputs 48 and 49 when it publishes the frame.

The private GD-ROM mailbox uses the following offsets. Reads of the two
write ports still return the [AICA startup trace](#aica-startup-trace).

| Offset and direction | Value |
| --- | --- |
| `0x04` read | Bit 4 advertises CD-DA. Bits 15–6 give FIFO occupancy from 0 to 512 stereo pairs. Bits 31–16 hold the run epoch. |
| `0x34` write | Left sample in bits 15–0 and right sample in bits 31–16. Accepted only during playback with space available. |
| `0x38` write | Current epoch in bits 31–16. Write 0 to stop and flush, 1 to resume, 2 to pause, or 3 to replace the range and start. Bits 15–2 are zero. |

Pause preserves queued pairs. An empty FIFO yields silence until the
next pair arrives. The Q position follows consumption, so an underrun
does not skip disc samples. A headless profile keeps drive-clock timing.
`make test-gdrom-mailbox` checks the transport with generated GDI samples.
`make test-aica-mixer` checks all level and pan codes. `make test-aica-wet`
combines an active voice with both direct and DSP external inputs.
`make test-aica-i2s` decodes nine voices and a stereo CD pair from
the simulated output pins after reset.

### Diagnostic menu input

The managed GD-ROM wrapper exposes a single Maple controller on port A.
Its replies address the host (0x00) and identify the controller (0x20)
as the sender. The [Maple command and reply layouts](https://segaretro.org/images/7/78/DreamcastDevBoxSystemArchitecture.pdf#page=249)
put the destination byte first in both directions.
It consumes transmit frames for the disconnected ports and leaves them to
time out normally. A full 32-bit HPS write to mailbox offset `0x3c` sets active-high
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

GAPC is off by default. For standalone simulation, generate the board mailbox
wrapper with `python3 build.py sim --board-gdrom --gapc-diagnostic --output DIR`.
Compile the normal wrapper/board sources with the Verilog macro
`FES_DC_GAPC_DIAGNOSTIC` and add these board files to the simulator source list:

- `gapc_roles.sv` and `fes_dreamcast_gap_related.sv`
- `fes_dreamcast_gap_bridge.sv` and `fes_dreamcast_gap_histogram.sv`
- `fes_dreamcast_gap_cpu_profile.sv` and `fes_dreamcast_gap_cpu_transport.sv`

Preserve the 200 MHz CPU and 100 MHz Holly related-clock phase. Use
`make test-gapc` for asset-free packet, aperture and host-reader tests. The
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

`make gapc-hps` builds the separate diagnostic reader for Linux on the HPS.
On a fitted diagnostic image, `gapc-hps` emits raw CSV for up
to 60 seconds with a 5 ms delay between polls. It takes the nonblocking
`/run/lock/fes-dreamcast-trace.lock` lock. Run exactly one cooperating
reader and do not run frame/boot trace clients or swap the bitstream while
collecting. The ordinary GD-ROM data service uses separate registers.
A published interval is single-use, even if its lease expires. The reader
rejects revoked or changed tokens, checks the mailbox epoch and rejects
repeated or older leases, even if an ordinal restarts. Logical resets revoke a pin
without reusing its token within the loaded image.

The tagged diagnostic page reserves 34 exact aliases on this image only.
C5 measures CPU-owned PIO SEND backpressure at the G2/PVR boundary, not
DMA, read replies, or full instruction stall time. Synthetic packet tests
do not establish the causes of the gap in a live game.


### Lean telemetry fit

`managed.py build --wet-wip-profile de25-wet-wip-v1 --lean-telemetry` (with or
without `--holly-city`) defines `FES_DC_LEAN_TELEMETRY` for the GD-ROM endpoint.
It is an area measurement, not a product: the build stops after `timing.json`
with no fitted review, signoff or package, because those reviews name the
removed capture registers. Without the flag the profile is unchanged.

The lean endpoint keeps the PIO/DMA transport, the menu controller, the
239-line control (`0xa0`, `0xa1`, `0xa6`) and the AICA status words
(`0xac`–`0xaf`). It removes the PRF1 frame profile, the TAT1 bank trace, their
18 RAM banks, the VBT1 history and snapshot, the C2D1 snapshot and the AICA
reset trace. Offsets `0x34` and `0x38` and every removed selector read zero.

Selector `0x99` reads `LTM1` (`0x4c544d31`) in place of `PRF1`. `0xa1` is then
live status: bit 7 is the running guest and bit 6 the 239-line enable. Three
live words remain for frame rates:

| Selector | Value |
| --- | --- |
| `0x90` | Holly clock ticks at 100 MHz while the guest runs |
| `0x91` | Accepted render starts |
| `0x92` | HDMI source acquisitions |

Run `gdrom-hps --fps` on the leased kit with the guest running. It samples
the counters once a second for 60 seconds. Render starts can outnumber
completed frames if the guest resets the ISP. Scanout can keep acquiring
the same picture while the game is stalled.

Before writing any selector, `gdrom-hps` reads the block identity. If it finds
the managed HPS window, it verifies the window version and advances by the
control span. It requires the GD-ROM identity (`DCG1`) at the resulting
address. `make test-gdrom-hps-registers` checks both layouts and verifies
that an unknown identity or window version causes no writes.

On an LTM1 bitstream `--frame-profile`, `--ta-bank-trace` and
`--video-boot-report` say the report is not in this bitstream and exit zero.
`--boot-trace` prints one `BOOT_AICA_TRACE` line when `0x38` has no `0xa1ca`
identifier.

### Render completion history

The private Soul timing build also returns `RCL1` at selector `0x93`.
The observer collects simultaneous events on a single 100 MHz clock. It
cannot pause rendering or acknowledge an interrupt. Selector `0x94` gives
the 16-bit count of committed records. For record n, OR `(n & 511) << 8`
into selectors `0x95` (low 32 bits) and `0x96` (high eight bits). Read
only committed slots. Check the producer count again after draining and
discard ranges of 512 or more slots from the starting cursor. Stopping
resets the counters and invalidates history.

Bits 27 through 0 give the low 28 bits of the commit tick. Subtract one
modulo 2^28 to recover the event edge. TA traces already have one register
stage. The observer delays the other pulses by one clock to match them.
Anchor the event ticks to live clock samples more often than every
2.68 seconds. Bits 39 through 28 contain the following flags.

| Flag bit | Event |
| --- | --- |
| 0 | STARTRENDER write at the frame controller |
| 1 | frame_begin |
| 2 | frame_end |
| 3 | holly_frame_done |
| 4 | VBlank IN |
| 5–9 | completed_lists in the original bit order |
| 10 | TA-targeted channel 2 DMA completion |
| 11 | TA_LIST_INIT write |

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

The fixed wet profile still compiles the bank B JTAG-to-Avalon master.
`--no-jtag-loader`, valid only with `--wet-wip-profile`, omits that master:
the build does not run `loader-jtag.tcl`, the project does not
assign `jtag.sdc`, and the wrapper connects the HPS boot stager straight to
the loader. The build record carries `dreamcast_loader_host` so the design
identity differs from the sealed profile. This variant fits and must meet
timing, but it has no fitted signoff and exports no package: the fitted
reviews name the JTAG reset chains, IP sources and RAM. `boot.tcl` readback
does not work on it.

During a running WIP session, `gdrom-hps --framebuffer` writes one raw guest
field as PPM to stdout without using HDMI or JTAG. RGB565, packed RGB888 and
XRGB8888 are supported. The first metadata read latches the size, base and parity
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

The board-SDRAM WIP build enables inferred RAM for the HPS SDRAM adapter’s 16-entry,
447-bit AXI read-response FIFO with the minimal `clk_sys` scanout IP
(`fes_de25_min_scanout`, without `fes_ctrl_cdc` and `fes_mem_cdc`). It checks the generated adapter, interconnect
and FIFO sources and records the derived wrapper digest. The change applies
inside the read FIFO wrapper, leaving the adapter and write FIFO settings intact.

When `--gdrom` is also selected, `shared_resets.py` derives only the two
100 MHz reset-release delays for `fes_gdrom_cdc`.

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

### Serial stub fit

`managed.py build --wet-wip-profile de25-wet-wip-v1 --stub-serial` (with or
without `--holly-city`) defines `FES_DC_STUB_SERIAL`. The SH7091 SCI and SCIF
become register stubs, because this board connects neither port: the wrapper
ties their receive and CTS pins high and leaves their outputs open. It is an
area measurement, not a product. The build stops after `timing.json` with no
fitted review, signoff or package, because those reviews were authored on the
full controllers. The build record carries `dreamcast_sh7091_serial` so its
identity differs from the sealed profile. Without the flag the profile is
unchanged.

The stubs remove both FIFOs, the baud generators, the shifters and receivers,
SCIF loopback and flow control, the SCI clocked mode and the serial DMA path.
Transmit completes at once and the byte is discarded. Nothing is ever received,
including the `0xff` frames the full SCI clocks in from its tied-high pin in
clocked mode. The DMAC source is unchanged; its serial resource decode is
unreachable.

SCIF (`0xffe80000`). An access of the wrong width reads zero or is ignored. A
stopped module reads zero, ignores writes and keeps its registers.

| Register | Offset | Width | Stub behaviour |
| --- | --- | --- | --- |
| SCSMR2 | `0x00` | 16 | Read/write, reset `0x0000`, bits 6:3 and 1:0 |
| SCBRR2 | `0x04` | 8 | Read/write, reset `0xff` |
| SCSCR2 | `0x08` | 16 | Read/write, reset `0x0000`, bits 7:3 and 1 |
| SCFTDR2 | `0x0c` | 8 | Write discarded, reads zero |
| SCFSR2 | `0x10` | 16 | Always `0x0060` (TEND, TDFE). Writes change nothing |
| SCFRDR2 | `0x14` | 8 | Always `0x00` |
| SCFCR2 | `0x18` | 16 | Read/write, reset `0x0000`, bits 7:0. LOOP, TFRST, RFRST and MCE only read back |
| SCFDR2 | `0x1c` | 16 | Always `0x0000` |
| SCSPTR2 | `0x20` | 16 | RTSIO, CTSIO and SPB2IO read back. RTSDT reads RTSIO and its latch, or 0 with MCE. CTSDT reads its latch with CTSIO, else 1. SPB2DT reads 1. Reset reads `0x0011` |
| SCLSR2 | `0x24` | 16 | Always `0x0000`. Writes change nothing |

SCI (`0xffe00000`). Every register is one byte. Standby or module stop resets
them, as in the full controller.

| Register | Offset | Stub behaviour |
| --- | --- | --- |
| SCSMR1 | `0x00` | Read/write, reset `0x00` |
| SCBRR1 | `0x04` | Read/write, reset `0xff` |
| SCSCR1 | `0x08` | Read/write, reset `0x00` |
| SCTDR1 | `0x0c` | Read/write, reset `0xff`. The byte is never sent |
| SCSSR1 | `0x10` | `0x84` (TDRE, TEND) plus MPBT, the only writable bit |
| SCRDR1 | `0x14` | Always `0x00` |
| SCSPTR1 | `0x1c` | EIO, SPB1IO and SPB0IO read back. SPB1DT reads its latch while the port drives SCK, 1 where the full controller would drive a serial clock, else 0. SPB0DT reads 1 |

The transmit flags are constants because the full controllers set them again
on the clock edge that a guest clears them whenever the transmitter is empty
and idle. A guest that polls TDFE, TDRE or TEND therefore never waits.

The transmit interrupts stay: SCIF TXI follows SCSCR2.TIE, SCI TXI follows
SCSCR1.TIE and SCI TEI follows SCSCR1.TEIE. The full controllers raise them
the same way while idle, and an interrupt-driven transmitter that never saw
TXI would stop draining its queue. No receive, error or break interrupt
exists. Neither port requests DMA, so a DMAC channel whose CHCR.RS is 8 to 11
stays enabled and never transfers or sets TE.

`make -C cores/fes-common/rtl/sh4 serial-stub-test` checks this contract, and
`BIOS_STUB_SERIAL=1` builds the BIOS models with the stubs.

Wet package admission also checks the HPS-first compatibility of the exact
compiled phase pair. The Quartus assembler and native PFG must report the
board baseline HPS I/O hash. The conversion receipt and assembler checksum
bind the phase files to the same fitted SOF whose timing was reviewed. PFG
must also report an intact fabric payload. This is a package check, not a
flash, boot-image change or claim of kit acceptance. Project/synthesis output
and a private placement fit cannot qualify a package for the kit.

### P0 Area 7 reads

In the lean board wrapper, reads at `0x3c000000` through `0x3fffffff`
complete locally with zero on the existing registered read path. The board
ties the unused external port's ready and response inputs low. Forwarding
these reads there would leave the SH-4 waiting indefinitely. Writes keep
their existing route, as do the operand RAM window and P4 registers.

This is a compatibility policy matching Flycast's unmapped reads. In
Confidential Mission the first shot animation uses `0x3f800000` as a
pointer and reads a word at offset four. The SH-4 can start by refilling
the cache line at offset zero. The regression exercises both addresses
and the boundaries of this mirror in the generated board logic.

### Marvel polygon-read signoff

The board wrapper completes reads from the write-only TA polygon FIFO and its
mirror with zero. This matches the Flycast compatibility behavior observed at
the Marvel frame 540 stall. The wrapper leaves TA writes and store-queue
traffic on their existing paths.

The native reader recognizes the retained seed-4 fit of 9e9bf5c85 by its
canonical build record. An admission replay uses the original assembled
`managed` directory, the native async-input review, and its
`dreamcast-sidecar/mvc-poly` evidence directory. That sidecar contains
`fit-report.json` and the five report directories `proof` through `proof5`.
The fitted netlist, report inventories and tool identities are checked before
the mixer, PVR arbitration, reset, scanout and native timing proofs run.

The package gate binds the reviewed timing report and the original payload.
Full review is required for a different placement. Build back the original
source to reproduce the fitted design, or replay the retained proof with
`python3 -B scripts/dreamcast_mvc_9e/replay.py MANAGED MVC_POLY_EVIDENCE QUARTUS_ROOT`
from the FES checkout. This standalone command produces a proof result.
Native package admission also checks the board review, HPS I/O and seal inputs.

### CPU HDMI framebuffer export experiment

`make test-frame-export` exercises the Dreamcast Bank B video reader and
the prototype fixed-slot HPS DDR writer. It models Avalon
wait and response cycles, concurrent guest reads, a 4 MiB VRAM bank crossing,
slot reuse and four input formats. RGB555 expands to RGB565 by repeating
the high green bit in the low green position. Both use `FV56`.
BGRX8888 uses `FVC1`, and
packed BGR888 uses `FV24`. The latter keeps the three native bytes per
pixel and lets the runtime expand them before scaling. The exporter
copies 640-pixel rows of progressive 480-line frames or native 237-, 238-, 239-,
and 240-line fields. It also accepts the 227- and 231-line interleaved
RGB565 fields used by Street Fighter III 3rd Strike.

For contiguous 320-by-240 images, Gunbird 2 uses RGB555 and The King of
Fighters '99 Evolution uses BGR888. RGB565 works with the same row geometry
as RGB555. Ready 2 Rumble Boxing uses interleaved 320-by-239 BGR888 fields
with a 1920-byte source stride. For all of these the exporter reports width
320 and keeps the slot stride at 1600 bytes for FV56 or 2400 bytes for FV24.
Short fields are padded with black to 240 rows.
The PVR's latched field address and source stride
determine which lines are copied.

Charge 'N Blast alternates two page-aligned RGB565 framebuffers. Its
640-pixel fields have 239 source rows, a 2560-byte stride and a 1280-byte
offset between fields. From the first framebuffer write until render
completion, both fields on that page can be incomplete. The exporter
defers a request for the affected page and retries it only while the same
field is selected. If the writer reaches the source during a copy, the
exporter drains the pending transfer and leaves that slot unpublished.
The other page remains available throughout.

The writer publishes completed slots only. It clears the old sequence before
reuse, uses one buffer for the outbound burst, and waits for each response.
It publishes the new sequence after
pixels, format and dimensions have completed. A field that expires before
source acquisition completes is discarded. The simulation includes failed
memory transfers, invalid grants, and window hold/drain/regrant. The writer
rebases only the three fixed capture slots to the managed HPS grant. On hold,
it drains the offered burst through its response before reporting idle.

When CPU HDMI owns a Dreamcast session, the runtime's screenshot request reads
the last complete composed 720p output, including overlays and CRT effects.
Frame and stripe delivery use the presented slot. Beam delivery waits for a
complete update of the active slot. The prototype exporter publishes complete
input frames. It does not emit a stripe progress watermark.

Use `make test-frame-export` to exercise the shared reader and writer,
including hold and resume with outstanding reads. The CPU HDMI profile
connects the Avalon window, response and grant controls in the board shell.

The seed-4 CPU HDMI producer accepts `--cpu-hdmi` for project and
synthesis measurements and selects MMU-off automatically. This profile
replaces guest FPGA pixel scanout with the
fixed-slot writer and feeds the same shared HDMI output plane from the CPU.
It uses the board's managed window at `0x10400` and places the GD-ROM mailbox
at `0x10440`. Its native boot diagnostic retains firmware reads and writes.
CPU HDMI handles screenshots for this profile. The generated HPS AXI
write-response metadata FIFO uses block RAM with the existing 16-entry
depth and one-cycle empty latency. The build record binds the storage
policy and verifies the generated network interface, wrapper, FIFO model
and parent. The read-response FIFO retains its generated storage.
Package export requires a fitted review of the writer, shared HPS routes,
storage and placement.
