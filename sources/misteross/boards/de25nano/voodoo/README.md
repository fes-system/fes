# DE25-Nano Voodoo Graphics replay

Drive `fes_sst1_de25` with the **32-bit writes a driver makes to an SST-1 card**.
A host feeds offsets and data through a 64-entry FIFO. The card owns the
registers, triangle setup, texture sampling, pixel operations and buffer swaps.
This lets a testbench, the HPS feeder or a guest PCI bridge use the same
hardware interface. A [single-shot ROM player](fes_sst1_player.sv) can drive
the FIFO entirely in hardware. The [managed machine](fes_de25_voodoo.sv)
uses that sequencer, LPDDR4 B for the FBI, onboard SDRAM for the TMU,
raw frame capture and HDMI. Its [IA-32 application mode](#ia-32-application-mode)
also runs guest instructions on the FPGA. The sequencer and external
feed remain usable independently of the CPU.

The RTL and the test renderer here are original FES code. Register semantics
come from the [Voodoo Graphics specification, revision 1.60](https://vgamuseum.info/images/doc/3dfx/voodoo_graphics.pdf)
sections 4, 5, 7, 8 and 9. External inputs use the
[public v1 trace format](https://github.com/fayalalebrun/SpinalVoodoo/blob/92c56afa0e98763ccd794cd39512cad2822bd86e/emu/trace/voodoo_trace_format.h).
The optional captures contain software-generated Glide traffic. They provide
no physical PCI timing or reference pixels from a retail card.

## Reproduce the tests

Run from `sources/misteross`. For a pushed commit let the
[Verilator queue](../../../../../docs/design/verilator-hosts.md) choose a
host. The dispatcher checks out the commit and reports its run directory.

```sh
python3 scripts/verilator_jobs.py remote --host auto --jobs 2 --label sst1 -- make sim-fes-de25-voodoo
```

For uncommitted changes or host-local outputs, replace `remote --host auto`
with `run --stay`. The offline suite needs Verilator, Python 3.11 or newer
and a C++17 compiler. It covers
trace decoding and malformed files, FIFO wrap and saturation, clipped RGB
and depth clears, two triangles sharing pixel centres, 64 gradient cases,
thin triangles across all 16 starting lanes with both windings,
A8 and P8 filtering, ARGB1555 and AP88 across eight row widths, RGB565,
intensity, NCC decoding, Z/W comparisons, LFB writes, independent AXI stalls,
partial byte masks, aligned bursts, 4 KiB page splits,
response errors, a reset during a stalled write, retrace intervals, pending
swaps and faults. It needs no external ROM, network or guest OS.

The test generates a **23-write triangle** in `build/sim/de25-voodoo/`.
Inspect `triangle.bin` for the v1 capture, `triangle.hex` for the synthesized
player's input, `triangle.sst` for ROM upload and `triangle.ppm` for the simulated frame
after the swap. [The command list](run.py) sets the clip, clears the back
buffer, supplies the vertices and colour gradients, then draws and swaps.
A second seven-record input expands to 8,192 writes to exercise a full ROM.

For integration with local inputs, put the four binary files from the
[pinned capture set](https://github.com/fayalalebrun/SpinalVoodoo/tree/92c56afa0e98763ccd794cd39512cad2822bd86e/traces)
in one local directory. Use the actual Git LFS contents. No external
traces, reference implementation or images are included in this tree.

```sh
python3 scripts/verilator_jobs.py run --stay --jobs 2 --label sst1-captures -- \
    python3 boards/de25nano/voodoo/run.py --captures /path/to/traces
```

| Input | Records | Writes after RLE | Triangles before text | Total triangles |
| --- | ---: | ---: | ---: | ---: |
| `test02.bin` | 3,979 | 3,992 | 200 | 230 |
| `test04.bin` | 3,024 | 3,037 | 1 | 31 |
| `test16.bin` | 7,497 | 7,511 | 200 | 390 |
| `test28.bin` | 3,015 | 3,028 | 3 | 33 |

`run.py` checks the input SHA-256, exercises the isolated FIFO, draws the
prefix ending before the first TMU0 upload, then draws the **entire**
stream through its original swap. After successful direct replay it exports
the expanded writes as `.hex`, drives the same card from that ROM and checks
the resulting displayed P6 image against a regression hash. Outputs live in
`build/sim/de25-voodoo/` by default. Use `--build-dir` to choose another
working directory.

To turn a single local v1 trace into board media, use a local lease on the
machine that holds the input. This names each output after the input SHA-256.

```sh
python3 scripts/verilator_jobs.py run --stay --jobs 2 --label sst1-local -- \
    python3 boards/de25nano/voodoo/run.py --trace /path/to/trace.bin
```

The [board bench](sim/board.cpp) loads the cartridge through the actual
Avalon-MM mailbox, releases execution and delays LPDDR4 calibration. It
models separate read and write stalls, supplies a guarded capture window
and checks its committed FV56 frame plus every active HDMI pixel. The
standalone and managed benches initialise unused memory differently. Use
a self-contained trace that initialises its resources and draws the whole
displayed surface. Only a successful comparison publishes the `.sst`.
The offline suite also checks both 720p refresh modes, a restart between
write channels, an interrupted read, underrun recovery and error screens.

Every draw runs once without stalls and once with a fixed seed for memory
backpressure and response delays. Host runs also introduce random gaps.
The ROM runs as fast as the card accepts writes, including a reset while
the first word is stalled during calibration. The bench checks accepted writes at
dequeue, occupancy, status, response ordering and stalled request stability.
It compares the two runs and checks all three surfaces and texture memory
against [a separate C++ model](sim/reference.cpp) that evaluates each sample
directly with cross products and binary fractions. This checks the arithmetic
and bus contract of this subset. The model shares the stated approximations.

## Replay another capture

After building the bench, pass a local v1 capture to its executable.

```sh
python3 scripts/verilator_jobs.py run --stay --jobs 2 --label sst1-trace -- \
    build/sim/de25-voodoo/Vfes_sst1_tb --trace /path/to/trace.bin --image /tmp/card.ppm
```

* `--records N` limits replay to the first N on-disk records. The reader
  validates the whole file even for a prefix. Fault locations are zero based.
* The image defaults to the displayed surface after draining. Use
  `--records 392 --buffer 1` with `test04.bin` to inspect the unswapped
  Gouraud triangle. `--buffer` takes the physical surface number, 0 or 1.
* `--fifo-only` checks transport alone in a separate instance of the same
  FIFO. It never submits writes to the renderer or produces an image.
* `--rom-out FILE.hex` exports a successful draw of up to 8,192 expanded
  writes. On a subsequent run `--rom-in FILE.hex` checks that the ROM matches
  the input trace and drives the stalled run from that ROM. Combine it with
  `--image FILE.ppm` to inspect the result.

The reader accepts a 64-byte little-endian v1 SST-1 header with one TMU
and 24-byte entries for aligned register, LFB or texture dword writes
(types 0, 2 and 4). Drawing requires a header declaring 4 MiB each for the
FBI and TMU. FIFO-only replay ignores the memory sizes. Addresses are byte
offsets within the 16 MiB BAR.
The repeat count includes the original write. The reader rejects unknown
entry types, bad alignment, type/address mismatches, bad counts, truncated
records and more than 4,194,304 expanded writes. The two timestamp fields
do not pace playback. Simulated retrace lasts 16 clocks every 8,192 clocks.
The cycle counts describe this bench only.

## Card boundary

The card interface uses `clk`. Reset the card and the memory interface together.
Synchronous active-high reset clears the FIFO, command state, texture tags
and outstanding transfers. It leaves VRAM contents alone. Assert
`memory_ready` after calibration and keep it high while running.

* Hold `host_valid`, `host_addr[23:0]` and `host_data[31:0]` until
  `host_ready` accepts the write. Register mirrors, per-chip masks and the
  `fbiInit3[0]` grouped parameter map are decoded in the card. The absent
  TMU3 aperture accepts the documented synchronization writes.
  With no concurrent scanout, tie `front_grant` high. Otherwise wait for
  `front_request`, stop display reads at retrace and grant exclusive
  access until the request drops after the final memory response.
* `status` exposes current FIFO space, active-low retrace, engine and card
  busy, displayed buffer and pending swaps. The external memory FIFO field
  reads empty. A swap waits for previous writes to drain and optionally for
  rising edges of `vblank`. `fault` and `fault_addr` latch at the first
  unsupported transaction. Reset is required to continue.
* The [optional ROM top](fes_sst1_rom_de25.sv) replaces the host with an
  M20K ROM. Each line of `replay.hex` contains six hexadecimal address digits
  followed by eight data digits. The first line is word zero. `WORDS` is the
  line count. For Quartus, `fit.py` zero-pads a copy to the ROM address space
  in `replay_init.hex` and records both digests. The padding is never issued.
  The player runs once after reset and holds its current word
  while the host port stalls. `done` requires all words accepted, the card
  idle and both fault outputs clear. It stays high until reset. The test
  shell must still provide memory, calibration and retrace.
* The [DE25 adapter](fes_sst1_de25.sv) drives a single-ID AXI4 manager
  for FPGA LPDDR4 B. The shell supplies INCR, ID zero and 32-byte beat
  size. `WINDOW` selects an 8 MiB region in the bank. Two 16-beat queues
  share one 32-entry payload RAM. Only the single-port reference bench
  and ROM adapter send texture uploads through the colour queue.
  Each queue collects up to eight adjacent masked beats across gaps in
  a draw. Runs end at a discontinuity, aligned 256-byte boundary, queue
  pressure, hold, fault or draw fence. No burst crosses a 4 KiB page.
  A full 640×480 surface takes 2,400 write bursts.
  Round-robin arbitration selects a complete burst and holds the plane
  through independent AW and W handshakes. Up to eight bursts can await B.
  Four single-beat reads can overlap the writes. All four may be for
  depth, or one can serve the sampler. The adapter records the destination on
  admission and releases its credit at RLAST, including during fault
  drain. A pending second depth write can share a clock with accumulation
  of the next pixel until that pixel needs to flush. Texture storage
  is separate and each destination beat is posted after its last lane.
  The next draw, LFB access or swap waits for both tails and all responses.
  An error on B or R, or a read without RLAST, latches
  `mem_fault`, stops host admission and prevents buffer publication.
* On the [card side](fes_sst1.sv), `mem_valid && mem_ready` transfers a
  request. `mem_addr[22:5]` is a beat index. `mem_read=0` uses the 32 byte
  enables in `mem_be`. Consecutive texture downloads to the same beat
  combine before posting. Lane zero is the lowest address. `mem_idle`
  includes completion of write responses. The simulation makes writes
  visible only on a successful B response.
  The card registers read data and valid together. The bus drains on the
  final handshake. The renderer consumes that beat one clock later.
* The lower 4 MiB hold two linear 640×480 RGB565 surfaces and a 16-bit
  auxiliary surface at byte offsets 0, 614400 and 1228800. The upper 4 MiB
  hold TMU0 data. Within each 1,024-byte region the texture port
  groups four 256-byte rows into 32 tiles. Each beat contains the same
  eight columns from all four rows. Downloads and all texture formats
  use this mapping after computing the logical byte address. The
  standalone AXI model reconstructs linear bytes for comparison.
  In the managed design, address bit 22 selects the independent
  [texture port](fes_sst1_sdram.sv). Colour, blend reads, Z and display
  stay on FPGA LPDDR4 B. The shared issue point accepts one line at a
  time, but the SDRAM and AXI paths can return on the same machine clock.
* The texture port uses the first 4 MiB of onboard x16 SDRAM at 100 MHz
  CAS 3. Each 32-byte request becomes two sequential BL8 transfers.
  The request toggle holds the address, byte enables and data stable
  until both halves complete. The return toggle holds both read halves
  until the next request. The card includes this round trip in drain.
  A replay hold leaves the controller running for refresh.
  A separate PLL takes the LPDDR4 B reference pin directly. The inverted
  clock drives the chips and the capture clock samples 15.583 ns after
  launch, following the fixed RAM tester model. The managed test models
  the two clocks digitally and checks SDRAM commands, masks and DQ
  against an independent single-port render. It cannot verify pin timing.

## Drawing limits

The [register decoder](fes_sst1.sv) accepts one setup parameter per
clock. It latches the converted value, chip selects and destination
slot together. After the last scan the pixel pipeline carries its own
operands, so the next vertex set and gradients can load while the
previous writes drain. Configuration, memory access, fences and
draw commands still wait for all responses. A following triangle
waits for the final update before checking Y order and the texture
W plane.

The [span generator](fes_sst1_spans.sv) intersects the three edges at
pixel centres with the clipped row. Each edge solves its integer limit
in five radix-four steps in parallel with the other edges. Each step
compares one, two and three times the current divisor and subtracts
the largest multiple that fits. After six clocks the first result is
ready. Each transfer can then expose a new row on the next clock. A
stall holds the complete pipeline. The [row test](sim/spans.cpp)
checks the limits against independent signed division with random
stalls, full-height triangles and resets during setup and delivery.
Increasing edges include a tie and decreasing edges exclude it.
Horizontal edges either include the whole row or reject it. The generator
can prepare the next row while the current span runs. Empty rows never
enter the pixel pipeline.

Each nonempty span starts its colour, depth, alpha and texture planes at
the first covered sample. Each accepted pixel advances them by one X
gradient. The last covered sample flushes any partial beat. Clears still
advance by one 16-pixel beat per accepted step.

The FBI takes Y-sorted signed 12.4 vertices, signed 12.12 colour planes
and 14.18 S/T planes, or their binary32 register equivalents. Conversion
truncates toward zero. It evaluates pixel centres with a top-left tie rule,
flat Color0, direct Color1 or iterated colour, optional subpixel adjustment and a 4×4 ordered
RGB565 dither. All four Bayer bits contribute before truncation.
Coverage, dither, filter precision and rounding are model
choices pending a silicon comparison. Resend the starting parameters for
each subpixel-corrected triangle.

The FBI interpolates signed 20.12 Z, saturates to 16 bits and implements
all eight Z comparisons. RGB and depth writes have independent masks.
Enable Z testing for triangle depth writes. When the span solver finishes
a row, the depth cursor starts walking its covered 16-pixel beats. A
16-entry FIFO stores the two 10-bit endpoints of each row for later
interpolation (320 bits). One slot stays empty. Depth lookup can
continue while the filter or writer stalls. Empty
rows occupy a slot but issue no reads. Counting them keeps the interpolator
on the right row without storing the row number.

The sampler has priority when both request an address in the same clock.
Four ordered LPDDR4 reads can be in flight. A local hit between misses
can complete before any of the replies.

After a full depth clear, a 512-line direct-mapped cache retains
16 KiB of depth data. Each 32-byte entry has a 7-bit tag. The row
queue lets misses start while the filter is still working on earlier
pixels. Each reserved depth beat records the last safe row for lookup.
The solver can advance at most 11 rows beyond the oldest unretired beat.
At 40 beats per row, opposite ends of two such rows are at most
479 beats apart. A twelfth row can wrap the 512-line cache and use
a hit just before an earlier write evicts it. The limit keeps read
traffic independent of memory stalls in both Y directions.

A 19,200-bit map gives the clear value priority over old tags until
a triangle writes that beat. The map packs 16 flags per word. A full
clear sets whole words. Dirty updates forward the last word to both
the next update and the lookup port on collisions. Partial depth clears
and external writes disable both shortcuts until the next full depth clear.

A 32-slot queue holds original depths from lookup through retirement.
One slot stays empty to distinguish full from empty. Each probe reserves
a slot in span order. A DDR read remembers that slot and has write-port
priority on return. The scanner waits for its own slot to fill, then
advances on the last lane of the beat. At retirement the writer merges
only enabled lanes with the original depth values, even when the projected
sampler runs behind the scan. A refill uses the same cache write port even if all
lanes failed the test or depth writes were disabled. Those cases leave
the clear map and external memory untouched. All masked writes still go
to LPDDR4. The simulation checks redraws, read-only tests, partial masks,
clear transitions and collisions exactly 2,048 beats apart.

W buffering uses a signed
8.30 reciprocal plane and encodes depth with four exponent bits and
twelve mantissa bits. A signed 16-bit zaColor bias saturates after depth
conversion. Constant comparison sources remain unsupported. A bottom origin requires fbiInit3 to specify row 479.
The floating vertex decoder accepts Glide's 2^19 snap bias.

TMU0 supports A8, P8, RGB565, ARGB1555, AP88, intensity and YIQ. The configuration sense
mode reports one revision-1 TMU. Packed RGB565 uses two texels per word.
For square and 2:1 byte textures, levels 7 and 8 mask unused bytes and
reserve at least one dword per level. YIQ expands via the selected NCC
table before filtering. Blending includes source alpha, saturated addition
and destination-colour modulation for the tested paths. Exact chroma
keying compares Color1 or the filtered texture colour before modulation
and suppresses both colour and depth writes. The local Color0 path can
supply constant RGB and alpha for source-alpha blending.

For opaque point and bilinear P8 draws, the [pipelined sampler](fes_sst1_p8.sv)
accepts one scan step per advancing clock. It handles clamped 256×256
textures with a 32-byte aligned base and fixed level zero. For positive W
that fits in 44 bits, eight radix-4 stages compute both 8.4 coordinates.
At the high edge, saturating the divider input to W minus one gives
4095 for W of at least 4096. Both clamped taps then select texel 255.
Smaller W with an out-of-range coordinate and any risk of signed
quotient overflow use full division.

The same projection stages, tile store, palette ports and RGB filters
serve projected ARGB1555 and AP88. The word path computes signed 12.4
coordinates using the selected mip level, with independent wrap and
clamp per axis. The fast path needs positive scaled W fitting 48 bits,
a quotient magnitude below 65536 and at least two texels per axis.
The general sampler covers the other coordinates. The word path filters
alpha in parallel and truncates each horizontal result before vertical
interpolation. Fog mode 9 uses the interpolated vertex alpha on the supported word and
flat blend paths. Only a fractional
source alpha needs a destination beat for source-over blending.
A 16-entry queue decouples filtered pixels from retirement. A fractional
lane can reserve one of two destination beats while earlier lanes are
still draining. Per-slot reference counts prevent replacing a beat
before the last dependent pixel retires. The card shares the non-depth
response channel between these reads and texture refills.

The four banks each supply one word. Column parity selects the first
bank bit. The other bit uses row parity. For row sizes of 8 to 128
bytes the row bit lies outside the tiled beat, so XOR it with byte bit
2 to balance the fill. Cache tags distinguish row widths and byte mode.
This avoids a second texture store when switching formats.

The direct card simulation accepts up to 16,777,216 BAR writes and
both individual halfword masks on RGB565 LFB writes. The managed DMA
and guest bridge still issue whole words. Both OS receivers retain
their existing package and transport limits.

The two-way cache holds 2,048 tiles of 32 bytes. A tile contains
eight P8 texels on each of four adjacent rows. The low ten tile
address bits select a set. A miss takes a free slot or replaces
the older fill. Each of the four banks holds the seven high address bits, four layout bits
and eight bytes per slot, selected by physical row and column parity.
A base displacement can carry into the next row at one of two adjacent
columns. The lookup and palette routing both include that carry.
One fill updates all banks and the shared validity and replacement
mask, then retries the lookup.

Point samples use the centre of the selected texel so both axes reuse
one index without fetching neighbouring cache lines. Bilinear samples
also reuse an index at clamps and zero-weight neighbours. Palette
edits take effect without refilling. The bench checks row conflicts,
bank order, clamps, filter changes and the number of reads at exact
texel centres and point-sampled line boundaries.
Two-entry queues isolate projection, filtering and beat packing. Each stage holds the lane, beat
address, depth and colour until the next stage accepts them. The final pixel
retires before the next triangle starts.

Untextured blends use the interpolated foreground at issue and reuse a
destination beat within a primitive. A neighbour can start as the previous
lane retires into that beat. Flushing a beat still fences the next read.

Other projected P8, ARGB1555 and AP88 samples drain the pipeline and use the same general
sampler as intensity and YIQ. Its two parallel radix-4
dividers take 8 clocks when both scaled quotient magnitudes fit
in 16 bits and 34 otherwise. Floating-point S and T use signed
16.18 planes. Fixed BAR writes retain the original 14.18 and 2.30
encodings and sign extend into the wider planes. Nonpositive reciprocal W
maps to zero coordinates. The integer mip estimate uses the largest
absolute S/T gradient component divided by reciprocal W and clamps to
the programmed range. It omits fractional LOD, bias and trilinear filtering.
Other formats require fixed LOD and affine coordinates or unit W.
Both minification and magnification must use the same filter. Upload valid
texture data before drawing. P8 uses NCC0 I/Q writes at 0x334 through
0x350 with bit 31 set. Bits 30 through 24 and the register parity select
the entry. Lookup precedes filtering. Undefined entries resolve to black.
The generated `palette-depth.sst` exercises palette replacement and two
intersecting Z planes over an RGB565 background.

Program lfbMode (0x114) before any packed RGB565 write. Set bit 4 for
the back buffer or clear it for the front. Bits 7 and 6 select the read
buffer and have no write effect. Leave all other bits clear. The aperture
uses 2048 bytes per row. Each address selects an aligned pair inside
640×480. The direct card can mask either half. With dithering enabled,
colour writes expand to RGB888 and quantize at the destination pixel.

For direct packed depth writes set bits 3 to 0 to 15. Both halfwords
write the auxiliary surface, independent of front/back selection and
colour masks. The 2048-byte aperture row maps to a 640-pixel Z row by
default (fbiInit1 bits 7 to 4 equal 10). With 13 tiles, initialization
can probe 800×600 using an 832-pixel Z pitch at the same auxiliary base.
Other tile counts reject depth writes. Restore 10 tiles before Z rendering.
The wide probe does not change the colour surfaces, raster or scanout.
This models linear storage without SST-1 physical bank aliasing.

LFB reads, other LFB and texture formats, other fog modes, chroma ranges, stipple, alpha testing
and other active combine modes are outside this subset. Inactive state,
video timing, inactive initialization and unused table writes retain their
place in the stream but have no display or memory-controller side effects.
There is no general register readback, performance-counter or PCI emulation.

## Managed board

The DE25 `fes.core` machine starts with the built-in 23-write triangle.
An optional `replay` cartridge selects a replacement stream via the
existing ROM-load transport. Each `.sst` record contains the zero-extended
24-bit BAR offset then the data, both little-endian 32-bit words. The
machine accepts 1 to 8,192 records in order. Unsupported requests and
malformed records give a red error screen. An amber screen reports a
missed scanline deadline.

Hold controller 1 button A to restart the replay on release. The board
outputs a quiet square wave while A is down. It is silent during playback.
Use Stop before changing the cartridge.

The machine clock (62.67 MHz) drives the card, the FPGA LPDDR4 B AXI port
and the AXI4-Lite calibration reader. Both ports use the same reset.
The machine PLL takes CLOCK1_50 directly. Its two dividers produce
188/3 MHz and the unchanged 12.287582 MHz audio clock. The TMU and CPU
share a separate PLL driven by the LPDDR4 B reference pin.
The display begins reading after boot replay and all responses complete.
It fetches five bursts of eight 256-bit beats per row, returning the same
RGB565 pixels to native 640×480 capture and a two-line buffer for the
74.25 MHz display clock. The 960×720 image is centred in 1280×720. The
HPS window carries capture writes and command reads. The display, overlay, input and
optional media use the existing FES interfaces on both DE25 OS targets.

From `sources/misteross` on a pushed revision with the managed vendor archive,
run the following command.

```sh
python3 scripts/quartus_jobs.py remote --host auto --edition pro --needs-vendor de25 \
    --cap-minutes 180 --label sst1-board -- \
    python3 boards/de25nano/producers/build_voodoo_package.py --package-output '{run}/package'
```

With the timing-admitted package on a [claimed DE25 kit](../../../../../docs/de25-kit-hil.md),
use a [private FogCast host](../../../../../docs/run-a-core.md). A core entry
with no media runs the built-in triangle. For a trace, import the `.sst` with
`core-media-install` and bind its media ID to unit 0, role `cartridge`.
Use a FogCast host and target from this revision for cartridge launch.
The host sends the package and the trace together. The target checks
both identities, commits the trace while held, and then starts the core.
An attempted live insert after release is rejected by the mailbox.
For raw capture, use a Linux runtime or FesOS build with native frame
readback for `de25-core-v2`. FPGA scanout stays in control of HDMI. An
older runtime can launch the core yet reject the raw frame request.
Compare direct capture to the matching output of `run.py` with FFmpeg
installed. This checks all 307,200 native RGB565 values without resizing.

```sh
curl -fsS "$API/api/v1/session/frame?source=raw&format=png" -o frame.png
python3 boards/de25nano/voodoo/compare.py build/sim/de25-voodoo/triangle.ppm frame.png
```

Record the active package and session around the capture and verify the
serial-bound baseline and menu after Stop. A simulated frame comparison
alone cannot confirm physical memory calibration or HDMI output.

### Live HPS feeder

After the boot stream drains, a session owner can send further .sst records
through the private 32-byte Avalon slave at peripheral offset `0x10340`.
The peripheral accepts one access at a time. Two-stage request and
reply toggles carry held data to and from the machine clock. This is separate from
the GP mailbox and the capture grant. It is present only on this version
of the Voodoo development component. Bind it only after matching the
loaded package and build. Never probe an unknown FPGA configuration.

| Byte offset | Direction | Meaning |
|---|---|---|
| 0 | Read | Identity `0x31545353` |
| 4 | Read | Free record count, 0 to 2048. In DMA mode, latest snapshot swap number, initially zero |
| 8 | Read | Start snapshot readout (freeze on request in paired mode). Return `0x31504617` or `0x32504623` in application mode |
| 12 | Read | Pop one 32-bit word from the frozen snapshot, zero after 23 words or 35 in application mode |
| 8 | Write | Stage an aligned 24-bit BAR byte offset |
| 12 | Write | Commit its 32-bit data |
| 16 | Write | Write 1 after the first complete batch to begin draining |
| 16 | Read | Bits 0 to 5 are ready, running, partial pair, fault, busy, front index. Bit 6 advertises front-write interlocking and packed RGB565 writes. Bit 7 advertises packed depth writes. Bit 8 permits interlocked front triangles. Bit 9 indicates DMA can start. Bit 10 indicates DMA mode |
| 20 | Write | Launch once with 1 to 8,388,608 records on a fresh DMA-capable session. Bit 31 selects an application with 1 to 4,194,288 setup records |
| 20 | Read | Records accepted since reset, modulo 2³². On CPU trap, reason code |
| 24 | Read | Records delivered to the card FIFO, modulo 2³². On CPU trap, EIP |
| 28 | Read | Card status |

Use the [C++ producer](stream.hpp) or the
[Go producer](../../../../../platform/embedded/fesos/computer/sst1/stream.go)
with ordered, bounded 32-bit MMIO operations relative to this slave.
Both use one producer per session. Wait for ready, then post a buffer of
little-endian records. Advance by the byte count returned. On a short
write, yield and retry only the unconsumed suffix with a caller deadline.
The first call can prefill 16 KiB. Subsequent batches stream through the
same ring into the 64-entry card FIFO. Poll drained for a GPU fence.
The final swap may precede the next native capture.

Set fbzMode before live draws. Bit 14 selects the back surface.
Front triangles, clears and colour LFB writes pause scanout at retrace and can blank
whole display frames until the writes drain. Use retrace-synchronised
swaps (swap command bit 0 set). The display has priority at AXI address issue.
A stalled address keeps its grant. One display burst can be outstanding
alongside the four card reads. Responses follow address order on ID zero.
Each reader owns its response through RLAST.

The display fetches one source row ahead. A falling VS requests row zero.
For each new visible source row except the last, the pixel clock requests
the next row. Each request changes one of two toggles, then waits for
the returned parity before either can change again. The reader counts
rows in the memory clock domain, including each retried request just
once. If a row misses its deadline the display stops reading the line
store and waits for a new frame and a completed fill before restarting.

Writes to the back surface proceed independently. Hold stops admission
and discards staged records, then drains outstanding memory traffic before
reset. A release plays the boot scene again. Discard the producer on a
hold, session change or bus error. A malformed, overflowing or unsafe
write returns a slave error and stops the feed until reset.

The portable drivers are for owners of an existing device mapping.
The SSH bridge below requires an explicit sender. FogCast does not
automatically stream writes. Ordinary cartridge launches remain one-shot. The queued bench
drives the peripheral-side slave, checks changing scenes on both outputs,
and exercises FIFO wrap, a 250 µs producer pause, texture reads during
scanout, front clears, interlocked front triangles, unsynchronised swaps and restart.

### Prebuffered commands

The [DMA reader](fes_sst1_dma.sv) takes the count only. There is no
programmable bus address. Each command is a little-endian 32-bit BAR
offset followed by a 32-bit value. The store starts 64 MiB into the
current 256 MiB HPS window, spans at most 64 MiB and never aliases raw
capture at 10–16 MiB. The reader reserves a complete burst buffer before
requesting up to 32 contiguous 128-bit beats. It requests a whole final
beat even with an odd count and discards the unused half. Capture writes
have priority between requests. A stalled address remains stable. Hold
discards unconsumed data and drains any pending read before release.
A failed read, invalid record or mixed producer stops the feed.

The hardware freezes the 23 counters on each committed DMA swap. Read
offset 4 before and after the bank and require both values and counter
22 to match the expected swap number. In DMA mode counter 21 counts
records consumed by the card through that swap so prefetched commands
belong to the following frame. Sampling never pauses the card.

### IA-32 application mode

The [processor](ia32/fes_ia32.sv) resumes a running 32-bit protected-mode
application. After the last setup swap the FPGA fetches instructions and
data from the guest's own RAM. Branches, integer and x87 operations, timer
polls, BAR reads and all subsequent SST-1 writes execute on the board.
No instruction stream, branch trace or future draws go into the checkpoint.

The diagnostic accepts flat, unpaged code, data and stack segments with a
shared data selector, forward string operations and an empty x87 stack at
entry. The [decoder](ia32/fes_ia32_decode.sv) implements the integer,
string and x87 subset used by the measured loops. Dword IMUL captures
the r/m operand directly on a checked cache hit or a completed load,
including the final part of a split read. The other input is a
register or immediate. The following cycle writes
the low product and sets CF and OF. The one-operand form takes EAX as
input and writes both halves to EDX:EAX. The [integer divider](ia32/fes_ia32_divide.sv)
skips leading zero groups and resolves three quotient bits per clock.
It needs at most eleven radix-eight steps. A double-width dividend
that would overflow an unsigned result faults before the first step.
The signed range check follows the last step.
Comparisons update the x87 condition bits from the registered operands.
In 53-bit round-to-nearest mode a [short pipeline](ia32/fes_ia32_real53.sv)
handles pairs of normal operands with at most 53 significant bits and
biased exponents from 0x3000 to 0x4fff. For addition, subtraction and
multiplication one input may also be signed zero. These operations
normally take four clocks. If the result port is free, a product of two
operands of at most 26 significant bits or an operation with one zero
returns after two clocks. Both cases are exact at 53 bits. [Division](ia32/fes_ia32_fdiv53.sv) produces three
quotient bits per step and shares the final rounding slot. All other
operands and modes use the shared x87 execution and rounding pipelines.
Both can return in one clock to different physical registers.
[One DPMI service](ia32/fes_ia32_cd.sv)
handles MSCDEX IOCTL status queries for a stationary data disc. A polled
timer word replaces the timer interrupt. Input state comes from the
checkpoint. BIOS, DOS startup, VGA, live keyboard interrupts, audio and
disc streaming stay outside this experiment. A trap terminates the run.

The CPU runs at 125 MHz from the TMU PLL's third output. The decode
cache holds 16,384 entries in four independently indexed banks. Each
bank folds a different address slice into the low 12 bits. Each 70-bit
entry holds the high 13 address bits, a nonzero length and a decoded
instruction. Its operand field takes a signed 24-bit displacement or
literal, or a signed 12-bit displacement alongside an unsigned 12-bit
literal. A wider instruction uses both of the first two banks. Both
tags must match, so evicting either half forces a fresh decode. For
single-bank instructions the first empty slot wins. Full sets use a
round-robin victim indexed by the first bank.
The CPU checks instruction bounds before filling from the immutable
executable range. It resolves direct branch targets at fill time.
Single-bank direct jumps and calls predict the target. For conditional
jumps 4,096 two-bit counters train on retirement. A 16-entry circular
return stack predicts the next fetch only. RET retires when the checked stack
read completes. The next cycle compares all 32 loaded bits against the
predicted PC before the next instruction can issue or start a code
fill. A mismatch redirects fetch to the loaded address. Wider branches
use the full target at execution.
Speculative lookups can neither issue memory requests nor raise faults.

A single decode slot can retire two instructions. A short Jcc after
CMP or TEST uses the comparison's committed flags. The fetch unit
discards a wrong prediction before it can issue or start a code fill.
Both instructions must fit the 12-byte window and executable range.
The target must share the comparison's 4 KiB page. A pair stores a
single signed 8-bit operand alongside the target and condition.

Two independent dword MOVs can also share a slot. The first writes a
register and can load memory. Its single operand must fit 18 signed
bits. The second copies between registers. Both destinations enter the
scoreboard together and neither commits if the load faults.

A non-immediate MOV or a dword register operation (ADD, SUB, AND,
OR, XOR, INC or DEC) can issue with a following register update. The
first displacement or literal must fit 12 signed bits. Slot two accepts
dword register ADD, SUB and XOR, ADD with a sign-extended byte, INC,
DEC and low-byte DEC. Both read the old register values. Writing any
part of a register read or written by slot two prevents pairing.
The second update supplies the final flags, preserving the first
instruction's carry for INC and DEC. A fault or final posted swap
suppresses the update.

Two dword MOV loads from adjacent addresses can share the data
cache read port. They must use the same base with no index and
different destinations. The first cannot change the base. Both
retire together only on an aligned hit within one 32-byte RAM line
outside the timer line. Otherwise the first load runs alone and,
on success, fetch restarts at the second instruction's own PC.
The decode bank widths are unchanged and the instruction counter
includes both retirements.

A two-way 64 KiB write-back cache fetches aligned 32-byte lines through the HPS
window. The two ways share a replacement bit per set. On a dirty miss
the controller reconstructs the original address from the victim tag
and folded set number before writing back the full line.
It reads the requested line first and saves the dirty victim in a
one-line write buffer when the read completes. Hits can proceed during
write-back. The next miss, status read or BAR write waits for the write
response. The CPU bus wait counter only charges those blocked cycles
and foreground reads.

Eight spare bits in each 20-bit tag record which aligned 32-bit words
have a normal single-precision exponent. Refills and partial writes
classify the complete new line. A forwarded line carries the same
classification. An x87 load or arithmetic instruction can expand such
a word by rebiasing its exponent and padding its significand on the
cache return cycle. A busy x87 lane retries from the registered data.
Integer sources, unaligned reads, zero, subnormal and special values
use the usual conversion path.

After setup the [window controller](fes_sst1_dma.sv) reuses the 512-byte
command buffer for guest reads. A miss fetches up to four lines within
one 4 KiB page. The CPU gets its line first, then the remaining beats
fill the buffer. The two 128-bit halves share a registered address.
A hit returns on the next machine clock. Setup DMA primes that address
after each burst and can then issue a record on every clock.
A write-back invalidates the matching entry. A new
launch, a hold or a bus fault invalidates all entries. Header reads
and dirty write-backs still use exactly two 128-bit beats.

The CPU uses a free read port cycle to look up the next operand.
Each instruction bank adds two terms in parallel with its tag check.
The terms can be a base register, a scaled index or a displacement.
The matching bank selects the proposed address. A load can consume a hit
at issue if the address is still valid and all bytes lie in one RAM
line.

Before the tag checks finish, the CPU supplies all four banks with
one predicted register. Each bank tests for a match while reading
its register operands, so a forwarded value skips the register file
read mux. Either the base or the scaled index, or both,
can use it. Sources include a dword MOV, a low byte from
a load (sign-extended for MOVSX and zero-extended otherwise), a dword
register ADD or SUB with a register or immediate source,
and the implicit stack adjustment. A load uses the aligned cache lane
without waiting for a hit. Issue checks all 32 bits of the predicted
register against the committed value, even if the register did not
change. Other address registers must remain unchanged. A mismatch
forces a checked lookup.

Consecutive MOVS instructions and REP iterations preview the next source using the
previous transfer width and check the address against ESI. Aligned
byte, word and dword MOV stores, register or immediate pushes and CALL
return addresses can update a hit at
issue after checking that the destination is writable. The probe
checks the address early. The store takes its value from the register
file at issue, including the preceding instruction's result, or from
the immediate operand. The stack probe
accounts for pushes, pops, RET argument cleanup and ADD ESP with
an immediate, including a paired ADD. Issue checks ESP before use.
A write forwards the merged data to the next
access to that line. A base plus scaled index with a nonzero displacement
uses the normal checked path. A conflicting tag in the same set, a
stale address, a split access, the timer, the BAR or a cache miss also
uses that path.

Aligned dword hits feed ADD and SUB with a register destination and
CMP or TEST with a memory operand at issue. A fixed-width ALU reads
the selected dword of the cache line in parallel with the tag check.
Byte CMP and TEST also compute flags in parallel with the tag check,
using the addressed byte and the decoded immediate or byte register.
A stale preview or a miss can also use these ALUs when the checked
RAM read completes. The cache keeps the requested lane through refill.
The timer and BAR never drive this bypass.

A dword MOV load with a signed 12-bit displacement can share its slot
with a two-byte register ADD or SUB that updates the loaded register,
a CMP against a different register in either order, or a TEST of the
loaded register against itself. The pair uses the existing 12-bit
literal field. Both operations retire together. Aligned RAM loads can use the
same path on refill. Unaligned and device loads use the registered
return. A fault suppresses both operations.

An aligned single-precision x87 store looks up the destination while the
FPU rounds the value. The checked write uses that result on the following
clock and holds it through a miss or a stalled post. Unaligned and wider
stores wait for the full result before the first lookup.
Speculative reads cannot start a refill, dirty a line or
change replacement state.

The [clock crossing](ia32/fes_ia32_link.sv) holds each cache transaction
until acknowledged. [1,024 entries](ia32/fes_ia32_fifo.sv) cross from the CPU
to the 188/3 MHz renderer. Both 11-bit Gray pointers must meet the same
7 ns inter-clock delay bound as the other CPU link signals. The CPU reads status at
`0xd0000000` and issues aligned dword writes in the 16 MiB BAR.

On Linux and FesOS use the same generation-bound `sst1-receive` described
below. Bit 11 at offset 16 advertises the CPU. Bits 12–15 indicate
application mode, launch, final swap committed and trap, respectively.
The `FES4` wire header carries a little-endian uint32 setup count, followed
by that many FD3 triples, a 128-byte register header and exactly 32 MiB
of RAM. The receiver packs the setup commands at 64 MiB in the HPS
window. The header occupies the 128 bytes immediately below 96 MiB and
RAM occupies 96–128 MiB. The CPU can only write its RAM and post BAR
writes. The launch register carries a count and a mode bit.

The application CPU reads status through the existing request and
reply handshake. A read samples the live card without draining older
posted writes. The request carries the cumulative guest write and swap
counts in its unused data field. The card clock domain counts the
matching deliveries at the SST-1 input, excluding setup and markers.
Both counts and card status are sampled on the same side of each
acceptance edge.

For guest reads, status bit 9 includes outstanding posts. Bits 30–28
include both undelivered swaps and swaps already held by the card,
saturating at seven. Bits 27–12 report a 65,535-entry logical memory
FIFO, subtracting one credit per undelivered write and saturating at
zero. This is a conservative view of the larger spill ring. The physical
queues still apply backpressure independently. The 19-bit write distance
covers the ring and all local queues, even across a counter wrap.
Other bits retain their live values. Direct replay status is unchanged.
Managed presentation still requires a retrace-synchronized swap.

The [posting queue](ia32/fes_ia32_ring.sv) uses 128–130 MiB of the
granted window only when the renderer falls behind. Neither the guest
nor the receiver addresses this area. The queue allows full blocks to
spill to DDR for the first nine draws. A draw using at least 1,171,874
CPU clocks (nine sixteenths of one refresh, rounded down) allows spill
for the next eight draws. This excludes time blocked on a full queue.
Otherwise the queue stops one record before spilling. A full
block packs 64 entries including marker bits into a 32-beat
burst. The 4,096 blocks are reused in order after the last read beat.
Capture and guest memory take priority between bursts. A stalled or
partly transferred burst must drain even on hold. Errors stop playback.

The ring normally admits two pending swaps. It counts a swap from
accepting the record until the downstream FIFO accepts it. After
524,288 machine clocks (8.37 ms) without a handoff, the ring can accept
a third pending swap. This gives the CPU a head start on a run of
expensive draws. Every handoff restarts the timer. The counter
saturates during long stalls, and a hold clears it along with the queue.

The same limit applies to local forwarding and DDR. The crossing FIFO
and the 2,048-entry command FIFO can hold more work on either side.
A handoff can precede presentation by several milliseconds.
Use the normal timer to measure game pacing. The two-tick throughput
test measures rendering capacity and can build up substantial latency.

For private measurements, instrument a fresh checkout of the pinned
DOSBox-X revision with `dosbox_sst1.py --application` before building it.
Use `core=normal`, 32 MiB of RAM and the software Voodoo. Select a swap
where the game is already running. The FD4 hook snapshots the following
instruction boundary. FD3 can continue for a separate reference. Keep
both files and the packed image private, including on build hosts.

```bash
umask 077
FES_SST1_FD3=1 FES_SST1_CHECKPOINT="$SWAP" "$DBX/src/dosbox-x" \
    -conf guest.conf 3>guest.bar 4>start.xcp
python3 sst1_guest.py guest.bar start.xcp guest.fes4 \
    --text "$TEXT_BEGIN" "$TEXT_END" --timer "$TICK_WORD" --frames 281
```

Use the executable bounds and aligned timer address for the specific
binary. `sst1_guest.py` retains configuration and texture uploads through
the selected swap and renders the last two setup frames. Before those
two frames it drops superseded vertex and gradient writes, retaining
the last write to each address for each register layout in stream order.
The complete setup must fit below the 128-byte header in the 32 MiB
setup window. The CPU produces every subsequent draw. Use a fresh
session for each run. After acquiring a DE25 lease and starting the
matching package and receiver, collect a binary receipt and process it
on a Linux host with the `cmd/sst1-bench` tool from FesOS.

```bash
ssh -T "$KIT" "$RECEIVER" "$GENERATION" <guest.fes4 >receipt.bin
sst1-bench guest <receipt.bin >timing.json
```

To verify a run, allow FD3 recording to continue past the checkpoint
through all guest swaps. On the host, feed the same swap number and
original recording to the offline report tool.

```bash
sst1-bench guest guest.bar "$SWAP" <receipt.bin >checked.json
```

This checks the count and both signatures of every guest swap, including
warm-up. A short reference or mismatch stops the report. The output
field `reference_checked` distinguishes a matching reference from a
timing-only run. Keep the recording and checkpoint on the private LAN.

The packer prints the timer mode. Keep it with the benchmark result.
Default timing supplies 60 ticks per wall-clock second. A game waiting
two ticks per frame will target 30 frames/s. For a separate throughput
run pack a new file with `--throughput`. This supplies two ticks at
entry and each time the CPU posts a swap. Rendering 60 frames per
second then advances game time by two seconds per real second. The
card still measures elapsed time and presents frames at the real
display refresh rate.

For a checkpoint taken one tick into the game's two-tick wait, add
`--throughput-phase 1` to `--throughput`. This advances one tick on
entry and two at every subsequent CPU swap. Only the initial clock
seed in the header changes. The executable and saved RAM stay intact.
The default phase is zero. Determine the phase from the captured
timer and an earlier known frame boundary in the same run. For
example, 100 ticks at that boundary and 121 ticks ten draws later
means one tick has already elapsed. Verify the first draw as well as
the timed draws against the recording. Adding an extra tick
can skip a game update and invalidate every later comparison.

The [timer bench](sim/timer.cpp) in the CPU simulation runs a small
IA-32 program in both modes. It stalls a swap across two wall-clock
ticks and checks the guest reads, counter wrap, FIFO order and the
cycle on which the CPU submits each swap. It needs no game files.

The reply contains one 35-word bank per setup and guest swap, then the
decimal number of delivered writes and a newline. Words 0–22 are the
card counters below. The CPU adds a tagged sample immediately ahead of
each swap in the posted FIFO. The card publishes both banks together
when that swap commits.

| Word | Meaning |
|---|---|
| 23–27 | Guest swaps, CPU clocks, retired instructions, decode misses and L1 misses |
| 28–31 | x87 wait, memory request and blocked post clocks, cumulative BAR writes |
| 32–34 | Two per-frame write checksums and the swap instruction EIP |

The report keeps the first guest swap in `guest_markers` for checking
the write count and both checksums. Timing begins after that warm-up
swap. `fps` uses the full card interval including retrace. `dma_work`
subtracts only retrace waits, keeping FIFO starvation. `interval_cycles`
counts presentation intervals by duration in card clocks. At 60 Hz
the two single-refresh values are 1,044,444 and 1,044,445. Check this
distribution for missed refreshes even when the average looks right.

CPU intervals include waiting for posting space. `cpu_without_post_wait`
subtracts just those blocked cycles. It still includes game timer polls,
floating-point dependencies and memory stalls. `steady_instructions`
counts instructions across the timed swaps.

`post_to_swap_estimate` reports the mean and largest time in milliseconds
between submitting a swap and presenting it, plus the first one-based
timed draw at that maximum. It subtracts cumulative CPU time from
cumulative card time starting at the last setup swap. Both sums include
warm-up to preserve any lead. Only timed draws enter the statistics.
The estimate includes CPU startup and possible clock drift. It excludes
input sampling, scanout and panel latency.

The two pipelines overlap,
so their durations do not add. Check raw images separately. Matching
write checksums alone cannot establish pixel correctness.

### Hardware counters

On Linux and FesOS, FES2 count `0xfffffffe` waits for drain and returns
23 little-endian uint32 words. The receiver checks the hardware version
and session before returning a sample. Reading a snapshot leaves the
address/data staging registers alone. Counters start after publication,
reset on hold and wrap after about 68 seconds at 188/3 MHz. Subtract
successive snapshots modulo 2³² over intervals shorter than that.

| Word | Meaning |
|---|---|
| 0 | Machine clocks |
| 1–5 | Outside raster, in priority order, upload or memory tail, empty command FIFO, retrace wait, front access wait, other command work including FIFO refill |
| 6–8 | Raster clear, drain, setup |
| 9–13 | Scan in priority order, writer blocked or pending Z write, Z miss, fast filter backpressure, remaining sample wait, advancing |
| 14–19 | Texture read admissions, clocks with unfinished writes, request stalled clocks, admitted write beats, admitted read beats, clocks with a reserved read slot |
| 20–22 | Card read address blocked by display ownership in clocks, FIFO deliveries, committed swaps |

Words 1–13 partition word 0. First blocker wins, so a Z miss can hide a
filter stall. Words 14–22 overlap the partition. Pending writes and reads
can overlap useful raster work. Empty FIFO time includes any host pause
between snapshots. Span preparation without an active scan counts
as setup. Scan advancement counts covered pixels including those rejected
by depth or colour tests. Admitted write beats count individual card
requests, even when the adapter combines several into one AXI burst.

Build the [on-kit timer](../../../../../platform/embedded/fesos/cmd/sst1-bench/main.go)
alongside the receiver from `platform/embedded/fesos` with
`GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build ./cmd/sst1-bench`.
On a leased development kit with the correct package already running,
pipe a private BAR capture ending on a swap to
`sst1-bench /path/to/sst1-receive GENERATION`. The timer reads at most
96 MiB into RAM, warms up through the preceding swap, then measures
40 continuous swaps. After a fresh boot scene, append `profile` for one
snapshot per swap. This adds a drain and host round trip per frame.
For a single prebuffered transfer use `sst1-bench /path/to/sst1-receive
GENERATION dma [FRAMES]`. The timer defaults to the last 40 swaps. Include
at least one preceding swap. Setup, validation, staging and that first
swap are outside the timed interval. The timer checks the cycle sum,
record count, swap count and final receipt in all modes. Verify a raw
capture separately. At 188/3 MHz, consecutive 60 Hz retraces are about
1,044,444 machine clocks apart. Check every interval for missed retraces.
The DMA report's `dma_work` gives the first one-based peak frame, its
cycles and milliseconds, and the number of frames taking at least 16 ms.
This subtracts only retrace wait. FIFO starvation counts against the
budget. The strict limit at this clock is 1,002,666 cycles.
A mean calculated after subtracting idle counters cannot prove cadence.

For DMA on either OS, send ASCII `FES3`, one little-endian uint32 record
count, then that many complete address, data and mask triples. There is
no terminating count. End on a synchronised swap, with at most 4,096
swaps in the capture. The receiver validates the entire stream before
staging or starting the card. Linux uses the local runtime's
[`sst1_stage`](../../../../libmister-runtime/ARCHITECTURE.md) operation.
FesOS copies to the checked program window outside the MMIO batch. The
reply contains one 23-word little-endian bank per swap followed by the
decimal receipt and newline. Drain replies as they arrive. A skipped
snapshot, stale session or incorrect command count fails the run.
Prebuffering measures replay throughput with commands already in DDR.
It excludes live PCI reads, game CPU time and trace transport.

### Live DOSBox-X PCI bridge

The host adapter can mirror writes or return FPGA status to DOSBox-X.
Use it only on an exclusively leased board with the matching receiver.
Both modes use a dedicated non-PTY SSH exec session. The guest still
uses the software card for PCI configuration, non-status register reads
and LFB reads. Keep the software card enabled.

For live status, instrument the guest as below, then run this launcher
from the Voodoo directory instead of redirecting FD 3. Replace the
transport with the authorized SSH wrapper for the leased kit.

```sh
python3 sst1_live.py --poll-us 250 ssh -T host sst1-receive 7 -- "$DBX/src/dosbox-x" -conf guest.conf
```

The example assumes generation 7. Use the actual generation of the
running session. A private socket connects the guest to the launcher.
The receiver accepts FES2 with the same batches as FES1. Count
`0xffffffff` requests one little-endian 32-bit card status word at
offset 28 after all earlier writes have entered the FIFO. It can still
report a busy raster. A zero count requests the final drain receipt.
The launcher reports physical queries and software reads separately.
By default every status read goes to hardware. Optional `--poll-us`
permits reuse for 1 to 1000 microseconds until the next write.
`--swaps N` exits the guest after the Nth swap command. Use it with
a disposable guest directory. `--capture PATH` saves the raw writes
to a new private file. Never publish traces or game media.

1. In a separate scratch checkout of DOSBox-X at
   `468fb44ad41c7a7a93b1ecac0ca826d992a20eef`, apply the tap before building.
   From this directory, with `DBX` set to the absolute checkout path, run

   ```sh
   python3 dosbox_sst1.py "$DBX"
   (cd "$DBX" && ./autogen.sh && ./configure --enable-sdl2 --disable-opengl && make -j4)
   ```

   Use `enable pci bus=true` under `[dosbox]`, and `voodoo_card=software`,
   `voodoo_maxmem=false`, `glide=false` under `[voodoo]`. The tap is off
   unless `FES_SST1_FD3` is set. Use a private DOS directory and media.
   To inspect a workload such as the DOS 3DFX Tomb Raider executable,
   start with a local capture. Redirect descriptor 3 separately from logs.

   ```sh
   umask 077
   FES_SST1_FD3=1 "$DBX/src/dosbox-x" -conf guest.conf 3>guest.bar
   python3 sst1_send.py --inspect <guest.bar
   ```

   The raw file contains ordered little-endian uint32 triples of BAR byte
   offset, value and mask. Writes can contain private texture data. Keep
   the file local. Inspection reports zero-based write indices and counts,
   without exercising the hardware. The modes table groups LFB writes by
   lfbMode and TMU0 uploads and texture-enabled draws by format number.
   It tracks chip selects and treats missing or partial mode writes as
   unknown. Perspective counts reflect the enable bit alone. These counts
   describe submitted commands, including those after a renderer fault.

   A Tomb Raider startup capture reached six packed depth writes
   (lfbMode 0x8f) before its first triangle. One pair starts at (798,599),
   within the 13-tile depth layout. The first triangle (record 227)
   selects Color1 with fbzColorPath 0x2 and targets the front surface.
   Later draws used formats 3 and 1
   (intensity and YIQ) with perspective enabled. See the [SST-1
   specification](https://vgamuseum.info/images/doc/3dfx/voodoo_graphics.pdf),
   pages 47 and 65, and the [Glide initialization probes](https://sources.debian.org/src/glide/2002.04.10ds1-12/glide2x/sst1/init/initvg/info.c).
   DOSBox-X supplies guest reads during capture. A write replay cannot
   establish boot or gameplay with the FPGA as the only card.

   The Linux and FesOS receivers pin the same managed development image
   in `receive.go`. It supports paired writes and burst DMA. Both receivers
   require bit 6 before sending protected colour batches and bit 7 before
   depth writes. Front triangles also require bit 8. Update the package
   and build identities only after a new managed build passes timing
   and seal checks.

   To find the first unsupported write in the card RTL, use the queue
   on the machine holding the private capture. From `sources/misteross`
   run the following command with an absolute capture path and a prefix
   length no larger than the number of complete records in the file.

   ```sh
   python3 scripts/verilator_jobs.py run --stay --jobs 2 --cap-minutes 65 --label sst1-bar -- \
       python3 boards/de25nano/voodoo/run.py --bar /private/guest.bar --records 2048
   ```

   Raw replay reads only the requested prefix (1 to 8,388,608 writes).
   The bench rejects a bad address, partial mask or short read and
   preserves zero-based record numbers. Both normal and stalled runs
   compare colour, auxiliary and texture storage against the C++ model
   at every swap and at final drain. The 100-million-cycle watchdog
   applies between checks with an overall 1.5-billion-cycle ceiling
   per run and a one-hour wall limit. It produces no cartridge or
   image. This tests the card directly. The live bridge also enforces
   scanout safety and session ownership. Keep failure logs private.

   The per-swap `interval` counts clocks since the previous check.
   Exclude the setup swaps and final drain when measuring frame intervals.
   At 188/3 MHz a frame must use at most 1,002,666 clocks to finish
   in under 16 ms. The direct bench pulses
   vblank every 8,192 clocks to measure work without a full display
   wait. The managed board honours the real retrace interval.

2. For a supported DOS smoke test place a generated `triangle.sst` in a
   private work folder as `scene.sst`. With `VOODOO` pointing to this
   source directory, assemble the diagnostic in the work folder.

   ```sh
   as --32 -o pci.o "$VOODOO/sst1_pci.S"
   ld -m elf_i386 -Ttext 0x100 --oformat binary -o pci.com pci.o
   ```

   Run only in DOSBox-X with `core=normal`, XMS and EMS off and a fresh
   real-mode DOS environment. Put `pci.com` then `exit` in the autoexec
   section after mounting the folder and switching to its drive.
   It checks the emulated PCI ID and default BAR, then posts the records.
   This diagnostic accepts up to 7,500 records.

3. Start the development package with the built-in triangle. Obtain the
   active generation from the program session. Both receivers require
   the exact package and build in [receive.go](../../../../../platform/embedded/fesos/computer/sst1/receive.go).
   Linux uses the private helper built from `platform/embedded/fesos`
   with `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build ./cmd/sst1-receive`.
   Stage it temporarily on the leased kit. It requires the development
   runtime socket and permission to map the fixed device page. Use its
   absolute path in the SSH command. FesOS includes `sst1-receive` in
   the DE25 developer SSH shell with the native program service.
   The Linux helper takes an exclusive lock on `/run/fes-sst1.lock`
   before reading runtime status. It requires the runtime's `sst1_status`
   acknowledgement, maps the device once and checks the runtime identity
   again at completion. The runtime rejects stop and replacement while
   leased. A queued hardware fault waits for the receiver to exit. Terminate
   a disconnected receiver before attempting recovery. FesOS reserves
   the same generation through the program service, mapping each MMIO
   burst separately so network waits never hold the programming mutex.
   Both receivers check credits in paired mode and final admission and
   retirement counts in DMA mode.

   ```bash
   set -o pipefail
   FES_SST1_FD3=1 "$DBX/src/dosbox-x" -conf guest.conf 3>&1 1>&2 |
     python3 sst1_send.py ssh -T "$KIT" "$RECEIVER" "$GENERATION"
   ```

   Use the authorized kit SSH wrapper where required. For a captured
   stream replace the emulator pipeline with `<guest.bar` on the sender.
   The wire begins with ASCII `FES1`. Each little-endian uint32 count
   (1 to 2048) precedes that many raw triples. A zero count requests
   a drain and receipt. Truncation, partial writes, missing capabilities,
   immediate swaps and unsupported LFB writes fail the stream. Other unsupported
   rendering state can still fault the card after submission. Restart
   the core between streams and after any failure. A drain receipt proves
   retirement only. Check native captures to verify the final image.

## Standalone DE25 fit

For a pushed commit use the automatic Quartus Pro queue for the card.
The second example adds a locally generated ROM. It uses a local lease,
the pinned Quartus Pro installation, `QUARTUS_ROOTDIR` and a fresh output
directory.

```sh
python3 scripts/quartus_jobs.py remote --host auto --edition pro --cap-minutes 30 --label sst1-fit -- \
    python3 boards/de25nano/voodoo/fit.py --output '{run}/project'

python3 scripts/quartus_jobs.py run --edition pro --stay --cap-minutes 30 --label sst1-rom -- \
    python3 boards/de25nano/voodoo/fit.py --output /path/to/fresh-rom-project \
        --rom build/sim/de25-voodoo/triangle.hex
```

The first recipe copies and hashes the seven card RTL files. The second
adds the sequencer, player, ROM wrapper and selected local ROM. Both use one 100 MHz
clock, fit virtual data pins on the DE25 device and check multicorner setup,
hold, pulse width and constraint coverage. The clock pin is fitter-selected.
Board reset release, the LPDDR4 controller, scanout and host integration
are outside this measurement. Both recipes stop before assembly and cannot
program a kit.
