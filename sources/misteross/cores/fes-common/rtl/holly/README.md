# Dreamcast Holly renderer

The opaque tile backend is the first part of a custom renderer for the
DE25-Nano. It stores one 32×32 tile in synchronous M20K RAM, with a 16-bit
RGB565 color and 32-bit unsigned reciprocal depth per pixel. Two registered
DSP multipliers evaluate the depth plane at a covered pixel. Coordinates
are tile-local integers from 0 through 31. The calculation is
`clamp(depth + x * dx + y * dy, 0, 0xffffffff)` with signed 32-bit gradients.
A greater depth replaces the stored pixel. The command can also select
greater-or-equal depth testing.

The managed City Escape profile uses the Agilex 5 floating-point DSPs for
depth. Triangle setup reads the original binary32 screen X, Y and reciprocal W
from the TA parameter stream. The rasterizer rounds X and Y to the nearest
1/256 pixel, with halfway values rounded to even. Triangles outside the
normal guard band then discard two low bits on both axes for a 1/64-pixel
grid. This keeps projected coordinates up to about 524,288 pixels in
range without widening the edge multipliers. Depth setup uses the original
vertex words independently of this rounding. Two lanes interpolate the reciprocal-depth
plane at covered pixel centers. The tile stores one nonnegative binary32 word
per pixel in its existing M20Ks. The visibility, punch-through, translucent
and modifier passes compare that word directly. Fog and projected mip selection
convert it to Q8.24 at their inputs. Clipped modifier fans use the clipper’s
screen-space vertices, and uniform backgrounds retain the programmed depth.
Setup holds the plane origin and both gradients until both sampling lanes
drain. A request for the next plane waits for the last accepted pixel,
including one transferred on the same clock as the request. The
`test-fp32_depth` simulation holds both results under backpressure while
requesting a replacement plane.

Commands use a ready/valid handshake. Operation 0 clears all pixels to the
given color and depth in 1,024 clocks. Issue a clear after reset before
using the tile. Operation 1 submits a covered fragment with constant color
and a depth plane. It uses one RAM read and takes four clocks between
accepted commands. Operation 2 reads a pixel. The read result stays valid
until accepted. The backend accepts one command at a time.

The opaque top accepts three screen-space vertices in signed 12.14 format,
unsigned Q8.24 reciprocal depth, and one RGB565 color. It uses DSP products
to set up three edge equations and a depth plane. Coverage samples pixel
centers, uses a top-left edge rule, accepts either winding, and clips to the
tile. Textured polygons and untextured opaque and translucent strips can
cull either winding. The TA carries strip parity across parameter blocks.
The region walker uses the original triangle index even when tile masks
or sorting change the draw order.
The rasterizer tests the signed area before normalizing the edges.
Depth setup uses a shared iterative divider with 12 fractional bits.
Equal vertex depths bypass division and load the exact constant plane.
This keeps coplanar overlays at the same depth across different triangles.
The walker adds the edge and depth increments per sample and waits for
the tile buffer before issuing another covered fragment.

Visibility walks the covered span of each tile row, depth-tests its fragments, and stores the winning parameter-block
address, vertex stride and triangle index in a 1,024-entry M20K tag buffer.
The edge scan stops at the last possible row and feeds completed row bounds
to the walker while later rows are still being scanned. Rows with the same
first column reuse the edge and depth offsets. For a new column the offset
calculation begins at its most significant set bit, with the same integer
arithmetic and depth rounding. Once the depth-floor scrub finishes, a row
with a retained offset or a new first column of 0 or 1 can enter the walker
directly without a separate accumulator-load cycle.
The Dreamcast frame can issue two aligned covered pixels from the same
opaque visibility row in one clock. Depth and placeholder color use
separate banks for even and odd pixels. The existing four-way owner
store preserves tag scan order. Unpaired, uncovered, and nonvisibility
work stays scalar, as do the standalone opaque and tile configurations.
For a walk starting on tile row zero, the clipped interval certifies
coverage of the second pixel. Simulation checks this against the edge
equations, while synthesis does not need a second set of coverage adders.
The `test-visibility_pair` target compares scalar and paired depth and
owner updates, including ties, stalls, guard-band coordinates and cancellation.
Once visibility has visited a complete row, it retains a conservative lower
bound for that row's stored depth. Later spans skip the per-pixel test when
their maximum depth is strictly below that bound. The bound is reset between
tiles and when leaving the visibility pass. An opaque textured strip or
sprite with ALWAYS depth also clears the bounds before it draws. Both
visibility lanes store the new depth, which can lower the bound even on
a partially covered row.
Opaque resolve reads the tags in tile-row order. The Dreamcast frame reads
four adjacent tags from separate owner RAM banks and still emits at most one
span per clock. If a group closes more than one span, the walker resumes at
the first unconsumed tag without reading the next group. Each contiguous run
of matching valid tags becomes a shading span. A tile holds at most 1,024 of
these runs, one per pixel in the worst case. Holly groups them into 32 buckets by
primitive tag. Because visibility has already selected one winner per pixel,
opaque spans can shade in this order before the punch-through and translucent
passes. Consecutive spans with the same resident primitive can start while
earlier textured pixels finish. On DE25, a direct-mapped region cache holds
4,096 entries of 16 bytes each. A refill takes the selected bank from
a 32-byte VRAM line. Binner, SH-4, loader and framebuffer writes
invalidate the affected line. The walker reads vertex words through the
same cache as the headers and pointers, so it observes writes even within
a repeated batch.

For an interlaced draw with unrestricted colour range the walker can omit
rows that the output field discards. Before clearing a tile it reads the
next descriptor and retains its flags and coordinates. If that descriptor
can reuse the tile, both parities must survive. The last region, retained
tiles and no-writeout passes also keep all rows. In type-one mode the
initial presorted no-writeout header can select a six-word stride without
changing the global sort mode.

The walker sets up edge weights at the first pixel center of each span and
stops at its last pixel. The City Escape profile searches for the first
row's edge crossings in steps of eight, then backs up one pixel at a time
to the exact boundary. Subsequent rows start at the previous crossing.
Resolve preserves the depth from visibility.
The resolved color and depth remain in the tile for translucent blending
before framebuffer writeout.

Depth setup keeps full signed edge gradients for the narrow coordinate
path and scales the depth dot product after summation. Truncating each edge
first can reverse nearly coplanar opaque depths. The wide path, stored depth
format and coverage test are unchanged. The setup is still a fixed-point
subset of PowerVR. Other setup precision, depth modes and tile lists remain
incomplete. Native FP32 DSPs are suitable for setup operations where their
result matches PowerVR behavior.
The combined SH-4 diagnostic attaches the TA ingress and frame renderer to
the SH-4 store queues, channel-2 and Sort-DMA streams. The TA writes ISP/TSP instructions and vertex strips to the
32-bit VRAM aperture at TA_ISP_BASE. For each intersecting tile it appends
a strip pointer and six-bit triangle mask to the programmed list's object
pointer block. A full block links to an additional block allocated from
TA_NEXT_OPB. If an ascending allocation would exceed a 32-byte-aligned
TA_OL_LIMIT above the initial blocks and outside the ISP allocation, the
TA places an end marker at the limit and links the full tile to it. Later
strips skip that saturated tile and continue binning other tiles. This
models the object-list memory behavior in Dreamcast System Architecture
§3.7.3.4.3. It does not generate an overflow interrupt.

Mars Matrix configures descending allocation with the limit inside the
initial blocks. The tutorial fills a tile before it can allocate even
one extra block. A shared marker would overwrite a live tile in this
layout. Keep the existing end word in the full block and continue with
the next tile. The allocator does not advance. Address wrap and other
unhandled limit layouts still fault.

A 2,048-entry on-chip table records the end position for a
tile and list only after VRAM acknowledges the marker write. On a tag hit the
TA rechecks ownership of the 1 MiB page on the next clock. If the page is
still trusted, the TA uses that marker locally and appends or links a new
block without issuing a read. Misses walk from the list head in VRAM.
A competing write anywhere on the page can change an earlier link. A
write detected as late as the local read clock cancels reuse and restarts
the walk at the head.
Continuation, parameter writes to that page and unsafe allocations also
disable reuse until a fresh initialization.
STARTRENDER walks the BIOS region array and fetches the
referenced strips using PARAM_BASE. The current strip is buffered on chip.
A list initialization or continuation clears the partial strip and retains
the strip length set by the last polygon header with Group_En enabled.
A TA reset restores the one-triangle limit.
An explicit end-of-strip after one or two vertices produces no triangle.
The TA clears those vertices and retains the polygon header for the next strip.
An unsupported plain packed polygon can be discarded when every vertex
is finite and above and left of the viewport. The TA checks each vertex
through end-of-strip and faults if the strip leaves that quadrant.
The TA's User Tile Clip control packet sets an inclusive rectangle in tile
coordinates. A polygon header selects clipping off, keep inside, or keep
outside. Clipping filters the object pointer lists. As with other offscreen
strips, the current binner still stores the ISP parameters for fully clipped
strips.
Non-finite vertices mask only the triangles that reference them, including
across strip splits. Large finite coordinates saturate to the tile guard
band rather than faulting. This is not full clipping of triangles that cross
that guard band. While writing the ISP parameters, the binner accumulates a
tile rectangle from the finite vertices. It visits only that rectangle in
screen order, retaining the per-triangle pixel-center and user-clip tests
and the full screen stride for object pointer blocks.
Single-volume textured floating-color vertices arrive in two 32-byte
parts. The TA retains position, UV and end-of-strip from the first
part, then reads the base and offset ARGB floats from the second. It
emits the vertex only after both parts arrive. This supports both
32-bit and 16-bit UVs within the existing textured material modes.
Type 2 intensity headers set the face color and optionally the face offset.
For a single-volume textured header with Offset set, the TA consumes the
second packet even when the material cannot draw. This keeps the face
colors of empty strips from changing the user clip in Outtrigger.
Type 3 textured intensity headers reuse those values across intervening
packed, floating-color and sprite headers. Both reset to white on TA
initialization. `test-ta_float` checks both UV widths, base and offset colors,
face reuse, input stalls, backpressure on strip output, and a reset or new
list during the second part.
Flat untextured sprite headers supply packed ARGB and a 64-byte
vertex parameter per quad. UV_16 and Offset do not add fields to untextured
sprites. Packed untextured Gouraud strips also keep their single color
word when Offset is set. Flat sprites using ONE/ZERO replace the destination
on either list. For a translucent flat sprite the TA supplies full source alpha
to the source-alpha blend, even when the header alpha is zero.
SRCALPHA/INVSRCALPHA blends the flat color on the translucent list.
On the opaque list that mode requires full face alpha. The TA emits
a two-triangle strip and derives the fourth reciprocal depth from the other
three vertices when they differ. Depth-never sprites consume both halves
without emitting a strip. Textured sprites can also use direct, VQ,
indexed or YUV422 images in the supported opaque and translucent modes.
For a packed textured sprite with Offset, the TA repeats header word 5
after the base color on all four vertices. Translucent point and bilinear
sprites without mipmaps can request SupSample. The sampler uses the
requested filter once per pixel, so edge quality can differ from hardware.
The translucent path supports source alpha, additive blending,
ZERO/INVSRCCOLOR and ZERO/SRCCOLOR. The last mode multiplies each
destination channel by the corresponding shaded source channel.
ONE/ONE works with MODULATE and MODULATE_ALPHA, including the translucent
sprites and strips in Spawn. The tile adds each channel at full strength.
This preserves the summed alpha for later destination reads even when
UseAlpha is set. For source-alpha blends, clearing UseAlpha still leaves
texture alpha active.
Untextured packed and floating-color strips support ZERO/INVSRCCOLOR,
ZERO/ZERO, ONE/ONE and ZERO/ONE. ZERO/ZERO clears the covered color.
For ZERO/ONE the region walker sets vertex alpha to zero before
Gouraud interpolation so the blend preserves the destination color.
Presorted translucent polygons write depth unless
the ISP sets ZWriteDis. They still test depth when writes are disabled.
They also support ONE/SRCALPHA when vertex fog has no offset color to
apply. The tile adds the source to the destination scaled by source alpha.
For an untextured XYZ+ARGB background strip, the region walker fetches the three
packed colors through the ISP background tag at the start of the render.
Each cleared region draws the background at the programmed reciprocal depth
before traversing its object lists. The BIOS menu uses Gouraud shading to
interpolate between the light top edge and the blue bottom edge.

Textured frames use two on-chip 32×32 color banks. The rasterizer seals a
completed tile with its screen position, then a separate read port streams
its pixels to the framebuffer packer. The next clear can immediately
select the other color bank and reuse the single reciprocal-depth and
visibility-tag stores. A no-clear region waits if it needs the bank
that is still draining. Render completion waits for the last tile to drain,
and the framebuffer interrupt still waits for the last accepted VRAM write.

SOFTRESET bit 1 aborts the current ISP/TSP render and clears a queued
STARTRENDER. The TA can continue submitting parameters. Issued scene reads,
texture reads and complete framebuffer rows drain before a new render begins.
The framebuffer packer discards its unfinished row and the aborted render
produces no completion interrupt.

The tile store retains eight bits per channel through opaque shading and translucent blending.
FB_W_CTRL modes 1 and 3 write RGB565 and ARGB1555. Bit 3 enables 4×4
ordered dithering at the selected channel widths. Mode 3 sets the high
bit when the stored alpha meets or exceeds the threshold in bits 23–16.
FB_W_CTRL mode 4 writes packed B, G, R bytes from the full tile color.
STARTRENDER latches the write mode and palette format for the frame. The TA accepts packed and
intensity color for the supported opaque and translucent polygons, including
packed 16-bit UVs and two-packet base/offset intensity headers. It expands
packed UVs before writing the vertex words. The sampler supports twiddled or
linear ARGB1555, RGB565 and ARGB4444 textures with power-of-two dimensions
and point or bilinear filtering.
MODULATE and MODULATE_ALPHA multiply texture RGB by vertex RGB. MODULATE
uses texture alpha alone. MODULATE_ALPHA multiplies it by vertex alpha
when UseAlpha is set. For opaque replacement and translucent source-alpha
blends, DECAL selects the sampled color and DECAL_ALPHA mixes vertex RGB
toward texture RGB by the filtered texture alpha. The latter uses the
vertex alpha for blending, or one when UseAlpha is clear. The sampler
uses the same multiplier for modulation and the signed interpolation
delta, then adds any offset color. IgnoreTexA substitutes one for texture
alpha. Punch-through accepts MODULATE with table fog or disabled fog and
tests texture alpha before applying fog.
The sampler also accepts uncompressed twiddled PAL4 and PAL8 images,
including mipmaps, and non-mipmapped twiddled or linear YUV422. Indexed
levels use the direct layout in texels, packed four or two per halfword.
The 1×1 level occupies texel 3. Indexed lookups select a bank
of 16 or 256 entries from the mirrored 1,024-word palette. PAL_RAM_CTRL
selects ARGB1555, RGB565, ARGB4444 or ARGB8888. YUV422 takes luma from
each pixel and shares chroma across horizontal pairs. Both paths expand
each tap to ARGB before filtering.
For linear ARGB1555, RGB565, ARGB4444 and YUV422 with StrideSel set,
STARTRENDER captures TEXT_CONTROL[4:0] as the row pitch in units of 32
texels. A zero value or a clear StrideSel
uses the natural width. UV scaling, wrapping and clamping still use the
texture dimensions. Virtua Tennis uses 640-pixel RGB565 rows within a
nominal 1024-pixel texture. Movies can use 320-pixel YUV422 rows within
a nominal 512-pixel texture. On indexed textures the same TCW bits select the palette.

For twiddled VQ textures it reads the index then the selected codebook
halfword through the same coherent cache. Bilinear taps within one wrapped
2×2 block share the index lookup and gather all four codebook lanes at once.
The most recent index halfword can supply either adjacent index byte.
A direct-mapped 64-entry M20K cache keeps decoded 2×2 blocks by absolute
index-byte address and codebook base. Folding address bits into the cache index
lets blocks 64 bytes apart occupy different entries. For constant-color
bilinear samples, the first lookup starts as soon as the sampler accepts the
wrapped coordinates. A bilinear sample that needs the same four texels as the
previous VQ sample reuses them with its own interpolation weights and shading.
In the City Escape profile this also works for direct textures. The four
raw taps can be reused across changes in format, fractions and shading.
The base address, VQ or direct layout, mip addressing, level dimensions,
wrap mode and unwrapped integer origin must match. A VRAM write or cache
invalidation cancels even a pending hit.
For taps in different VQ blocks, the cache can read the next decoded slot
while the current tap returns. A write to that same slot keeps the normal
read bubble. VRAM writes and texture-cache
invalidation discard the decoded blocks and prevent outstanding fills
from restoring stale samples.
Mipmapped textured polygons choose the nearest level from the affine U/V
gradients and the projected triangle area. The tile can reuse that level across
visible spans of the same primitive. Opaque, punch-through and translucent
lists use the same direct, indexed and VQ mip layouts and TSP D adjust, down to 1×1.
Relative to neutral D=4, the affine selector chooses four levels finer for
D=1 and one level finer for D=3 before clamping. Both offsets follow
Flycast's approximation. Other D settings keep the existing scale.
Texture interpolation remains perspective-correct. The City Escape profile
refines the affine mip estimate with a projected footprint for selected
bilinear materials at D=4. Supported direct textures include square 32- and
64-texel opaque RGB565 and 128-texel sorted ARGB4444. Sorted 128-texel
VQ ARGB1555 uses the same calculation. The 64-texel opaque RGB565
path accepts centered direct and VQ coordinates with up to three bits of
common shift, including one axis stored in Q13. The sampled UVs remain
unchanged. Sorted 128-texel materials require unshifted Q14 coordinates.
At D=4, opaque 128×128 VQ RGB565 accepts both narrow and wide screen
coordinates. The projected setup retains the full Q8.24 input and the
triangle area even when the vertex coordinates fit the narrow range.
It recenters Q14 UVs only if they exceed the original range. D=1 uses
this path for centering shifts of two or three bits. The voter applies
the four-level bias before clamping. Other D=1 samples use the affine
estimate. For a positive shift of up to three bits, the voter scales
the neighbor's reciprocal depth down by the same power of two as the UV
gradients. The ten implicit fractional zeroes make the division exact.
This avoids overflowing the 22-bit gradient magnitudes. For opaque
128-wide textures with a positive shift of two or three, the voter can
use a 20-bit normalized reciprocal depth. The extra bit travels in a
quad position field used only by the sorted pass. The FIFO remains 30
bits wide and both passes retain the sample parity. Invalid signed
depths or ratios outside the supported range keep the affine result.
Opaque samples use the winning depth. Sorted samples use the fragment
depth and share the covered even/even sample's selected mip across its
2×2 quad. That choice includes the affine fallback when the projected
vote is inconclusive. If the anchor is absent each pixel uses its own
vote or affine fallback. This approximates the footprint near triangle
edges. Trilinear filtering remains unimplemented.
Texture setup runs in parallel and waits only before the first address that
needs the level.
The sampler computes perspective UVs
from raster edge weights and reciprocal depth. Registered normalization and
DSP stages prepare successive fragments in parallel. Direct and VQ bilinear
samples with constant shade share the radix-four divider with point samples.
The first six quotient digits reuse three two-cycle stages and accept a new
U/V pair every two clocks. Point sampling preserves the exact texel coordinate,
including negative values. A two-entry address queue
keeps cache and VRAM snoop backpressure out of the divider's enable path.
The sampler reserves output slots before issuing reads. A 16-entry raster
queue keeps tile positions in order while samples are in flight. For
constant-shade bilinear samples, two more radix-four stages deliver the full
signed coordinates. Repeating bilinear axes can use Q13 instead of Q14
when a whole-triangle translation cannot fit the axis in Q14. The sampler
and mip estimator restore that axis's scale before selecting texels or
computing the footprint. This leaves clamped axes and the point path unchanged.
Before handing the sample to the cache sequencer, the perspective stream
scales UVs, wraps the first tap and prepares its index and quad offsets.
The sequencer still wraps and addresses the remaining
taps for quads that cross a cache line. Varying Gouraud samples use the
iterative divide to compute UV, color and offset together.
The divider skips a leading UV digit when the vertex bounds guarantee it
is zero. It can skip a second digit when the UV bounds allow it and each
varying color or offset lane has the same top bit at all three vertices.
Zero denominators and samples outside these bounds keep the normal steps.
A 16 KiB direct-mapped M20K cache holds 512 aligned 32-byte lines
from the 64-bit VRAM aperture. Each miss brings in all 16 halfwords of one
LPDDR4 beat. The sampler gathers all four bilinear taps from one cache response when an
aligned twiddled sample fits within a 4×4 block. The next sample can start a
lookup during the previous sample's last horizontal multiply if its
rows have space to advance to the vertical filter. Separate backpressured
stages blend the rows and apply
shade and offset without changing the horizontal or vertical rounding.
Point samples and bilinear samples that straddle a cache line use individual
texel lookups. Cache hits and refills share four tap selectors. The cache
checks tags and concurrent writes as it returns a registered hit, and can
accept the next lookup on that same edge. Consecutive hits can return one
per clock. A refill captures the selected halfwords when the beat arrives
and checks for invalidation again before returning them.

The cache keeps a validity mask in RAM for each group of eight neighbouring
lines. The cache snoops writes through both VRAM apertures. A framebuffer
row write covers up to five consecutive lines and can touch at most two
groups, including across the end of VRAM. A write clears the groups it
touches. A single word write to the requested line during lookup forces
a miss and preserves the other valid lines. Writes that interrupt a refill
still clear the group, so a retry cannot restore an older mask. Raw TA
uploads invalidate all groups in one clock and force any outstanding
read to retry.

Opaque untextured polygons also support packed RGB Gouraud shading. The native parameters retain each vertex’s float coordinates, optional UVs and packed ARGB. For each
covered pixel, the rasterizer interpolates the channels with the edge weights
before RGB565 conversion. Opaque untextured Gouraud intensity strips also use
this path. The TA scales face RGB by each vertex intensity and keeps face
alpha, then writes packed ARGB. TSP table fog interpolates the programmed
128-entry table using density-scaled reciprocal depth. Opaque resolve uses
the depth left by visibility and accepts one fragment per clock. The
table-fog color or replacement alpha is applied before destination blending.
Translucent flat untextured strips blend the last vertex’s
packed ARGB for each triangle. Translucent untextured packed Gouraud strips
interpolate vertex alpha. Both accept table fog or disabled fog.
For textured Gouraud polygons, the sampler uses
the normalized reciprocal-depth weights to interpolate ARGB during UV division,
then shades the filtered texel. For packed offset-color header `0x828c000e`,
the TA writes a seventh word per vertex in VRAM. The sampler interpolates its
RGB channels, adds them to the modulated RGB with saturation, and blends the
result into the tile using the selected alpha. In vertex fog mode the
sampler also interpolates offset alpha. It mixes the shaded RGB toward
FOG_COL_VERT, captured at STARTRENDER, before destination blending.
The fragment retains its original alpha. Presorted translucent regions
follow submission order. Ready 2 Rumble Boxing submits textured translucent
polygons with depth comparison NEVER. The TA keeps these strips because
the region selects the depth rule. Presorted regions skip them without
touching color or depth. Autosorted regions
draw triangles back to front by their minimum vertex reciprocal depth, with
submission order breaking ties. The autosorted pass compares reciprocal depth
with greater-or-equal and keeps the opaque depth through blending. The walker
keeps 16 entries per batch and
rescans the region’s VRAM list when another batch is needed. Intersecting
translucent triangles can still require per-pixel ordering. The translucent
pass supports source-alpha/inverse-source-alpha and saturating
source-alpha/one blending. It can also replace untextured color directly,
combine a textured source with the destination scaled by source or destination
alpha, and weight each color by the inverse of the other. MODULATE with
IgnoreTexA gives a source alpha of one. Single-level MODULATE passes with
fog disabled can load or add to a second ARGB accumulator per pixel, then
blend that accumulator over the primary color by its own alpha. Only the
primary color drains to the framebuffer. The secondary store uses a four-bit
valid mask per group of four adjacent pixels. A tile clear resets each mask.
A blend can write one pixel and read another in the same group on the same
clock. The read then sees the updated mask. A repeat at the same address
waits until the write completes. Shadow operations use the primary color.
In type-one mode the walker normally uses five words per region. A first
header with PreSort and NoWriteout set and LastRegion and KeepZ clear
selects a six-word stride for the whole array, as seen in Bust-A-Move 4.
Type-one sorting still follows ISP_FEED_CFG. Type two uses each tile's
PreSort bit.
Six-word regions visit the punch-through list after opaque resolve and before
translucency. Packed, directly textured punch-through polygons use the same
sampler. Indexed DECAL with source-alpha blending and fog disabled also
uses palette alpha, including when the polygon requests ALWAYS and
disables depth writes. `PT_ALPHA_REF` is latched at STARTRENDER. Fragments below the threshold
change neither color nor depth. Accepted fragments are opaque and write depth
using a greater-or-equal test. The TA bins modifier-volume triangles into
their own lists and reports list completion. The region walker skips those
lists until modifier-volume shadow rendering is implemented. STARTRENDER
captures the RGB bounds in FOG_CLAMP_MIN and FOG_CLAMP_MAX for the whole frame. When
TSP ColorClamp is set, the raster limits each shaded channel before fog
and blending. The enable travels with the retiring polygon when two
textures overlap in the sampler. An inverted channel range or an alpha
range other than 0 through 255 faults on a polygon requesting ColorClamp.
Background fog and other blend modes
remain outside this subset.
The framebuffer writer snapshots the window, stride, format, selected base
and scaler mode at STARTRENDER. Type B 2:1 interlace stores one field per
render. SCALER_CTL 0x20800 selects even raster lines at FB_W_SOF1 and
0x60800 selects odd lines at FB_W_SOF2. Both use the raster row divided
by two, rounded down, after clipping in raster coordinates. Other modes
keep the linear layout. This implements field addressing only. The three-line
filter described in the [Dreamcast System Architecture, section 3.4.12.2](https://segaretro.org/images/7/78/DreamcastDevBoxSystemArchitecture.pdf#page=131)
is unimplemented.
For 16-bit render targets with FB_W_SOF1 bit 24 set, the base and pitch
address texture memory. Successive 32-bit words alternate between linear
VRAM banks. The writer holds both halves of a tile row in the same slot and
issues one clipped request per occupied bank. Virtua Tennis renders the
court this way before blending it over the next camera angle. RGB888 keeps
the linear display layout.

The writer shares the external PVR memory port with texture reads and CPU
and DMA traffic. The host diagnostic backs
the shared port with 8 MiB of VRAM.

```sh
make -C sources/misteross/cores/fes-common/rtl/holly test
make -C sources/misteross/cores/fes-common/rtl/holly fit
```

The default fit covers the opaque top. Set `TOP=fes_holly_tile` to
measure only the tile store. The host-only `ta-replay-model` builds a
diagnostic for captured, opaque, flat, untextured polygons with packed or
floating-point color and depth writes. It reads eight hex words per packet
on standard input and prints the 32×32 RGB565 tile. Optional arguments select
the tile's screen-space origin and the small-triangle cull threshold.
The diagnostic uses the decoded fixed-point vertices for culling. A capture
may end at STARTRENDER with an incomplete strip. The tool reports those
vertices and rasterizes the completed strips.

`frame-replay-model` builds a separate capture replay. It feeds raw 32-bit
TA words and packet boundaries to the RTL ingress and captures the native
frame stream as raw 16-bit words (ARGB1555 for FB_W_CTRL mode 3, RGB565
otherwise). No decoded triangle attributes travel across its
host interface. For textured captures, pass a second argument containing
the 8 MiB VRAM image in 64-bit aperture order. The replay reports render
cycles and accepted external texture read beats. After the VRAM path, seven
optional integer arguments select the captured register layout in this order:
TA_ISP_BASE, REGION_BASE, TA_OL_BASE, TA_OL_LIMIT, TA_ISP_LIMIT,
TA_NEXT_OPB_INIT and TA_ALLOC_CTRL. An eighth argument supplies FB_W_CTRL to reproduce guest framebuffer packing and dithering. Without those arguments the replay sets
up a 20×15 region array in VRAM for a standalone packet fixture. It uses the reset setting
for the bilinear half-texel offset, and an optional ninth argument sets the
punch-through alpha reference for packet captures.

The fit uses the shared Quartus Pro lease and targets 200 MHz on
`A5EB013BB23BE4SCS`. The clock is the physical pin in the diagnostic. See
`out/holly/fit/output_files` for utilization and internal timing.

To isolate a fault during a partially submitted scene, run the combined BIOS
probe with `BIOS_SCENE_OUT=scene`. Each TA_LIST_INIT replaces `scene.vram64`
and `scene.events` with the initial VRAM and a new journal. The journal
records the initial register settings and subsequent PVR register writes and
accepted TA words with their SH-4 cycle numbers. External VRAM writes after
list initialization are outside the journal. After the probe exits, replay
the surviving submission using `Vfes_holly_frame --scene scene` from the
`frame-replay-model` build. Add an RGB565 output filename to require the
journal's renders to finish and write the last complete 640×480 frame.
Exit code 2 and the Holly fault trace identify a
reproduced renderer failure. Compare the fault flags, state and packet words
with the original BIOS run.

For a single-context Flycast STARTRENDER capture, save the raw TA packet
buffer as `capture.ta-<context>` using the hexadecimal TA_OL_BASE of the
submitted list. Save the PVR register image as
`capture.pvr_regs` (include the fog table at 0x200–0x3fc and the palette
at 0x1000–0x1ffc for indexed textures),
and the 8 MiB VRAM in 64-bit aperture order as
`capture.vram64`.

Games such as MDK2 can set up the next TA list before rendering the
current one. At TA_LIST_INIT save the first 0x200 bytes of the PVR
registers by TA_OL_BASE. At STARTRENDER write the matching list's image
to `capture.ta_regs`. The converter takes the list and parameter bounds,
tile clip, allocation control and initial overflow pointer from that file.
All render state still comes from `capture.pvr_regs`. A single snapshot
suffices when the list configuration has stayed unchanged. The converter
rejects a TA_OL_BASE that disagrees with the packet filename.

Run `python3 scene_from_flycast.py capture scene` and
`Vfes_holly_frame --scene scene frame.rgb565`. This reconstructs the TA
lists from the raw packets against the captured guest VRAM and restores
the fog table and any captured palette before submitting them. If the guest
background overlaps the replay's ISP allocation, the converter advances the
replay ISP cursor past that block to preserve the original background.

Use `frame_replay --snapshot capture-prefix output.rgb565` to render the region lists already stored in a captured VRAM image with its saved PVR registers.

### City Escape scene replay

Run these commands from this directory. The input prefix names a matching
`scene.events` and `scene.vram64` pair. Run the resulting binaries in the
`city` directory so they read the staged reciprocal, Gouraud and viewport ROMs.

```sh
out="$PWD/../../../../../../out/holly"
capture=/absolute/path/to/scene
make test
make city-frame-replay-model city-frame-replay-fixed
cd "$out/city"
./city-frame-replay-model/Vfes_holly_frame --scene "$capture" city.rgb565
./city-frame-replay-fixed/Vfes_holly_frame --scene "$capture" fixed.rgb565
```

The first executable uses the City FP32 depth pipeline. The second keeps
the same City sampler, modifier volumes, caption path and projected mip
selection, changing only the depth pipeline to fixed point. The simulation
uses host single-precision arithmetic for the FPGA add and multiply atoms.
A complete capture produces a 640×480 RGB565 frame. Checking pixel equality
between builds requires replaying the same input pair.

`make test` runs all 26 benches. It stages the checked sampler for
the frame, raster and associated tests and retains the stock sampler's
stream regression. The standalone FP32 raster test and the replay share
the same simulation atoms.

### Mixed-scene diagnostic

`mixed_scene.c` is a KallistiOS payload with three 120-frame phases: a bilinear
floor, overlapping point-filtered translucent panes, and both together. The
panes put more than 16 translucent triangles in one tile to force another
sort batch. `-DHOLLY_FOLIAGE=1` enables a fourth phase with alpha-tested foliage
in front of the same panes. Colored pass markers and a moving white stripe
let `mixed_scene_video.py` verify the switch sequence in HDMI captures.

With a configured KallistiOS SDK, use `kos-cc -o mixed.elf mixed_scene.c` and
`sh-elf-objcopy -O binary mixed.elf mixed.bin`. `mixed_scene_gdi.py` wraps the
binary with the existing SH-4 diagnostic bootstrap and a caller-supplied
compatible retail BIOS. It does not include BIOS bytes in the source tree.
Use the kit's frame-profile CSV with `mixed_scene_profile.py` for phase-level
render time and actual scanout flips. Sort and bin busy times come separately
from `frame-walk-profile` replay and are not kit counters.

### Holly store-queue staging profile

For a short Verilator replay, append [ta_stage_profile.sv](ta_stage_profile.sv)
to the source list for `fes_de25_dreamcast_system`. The monitor binds only to
the simulation. It emits a `TAQ` row at each 100 MHz rising edge with an
incoming offer, a partial or committed packet, or a busy binner. Its tick
counter advances across quiet periods and restarts at machine reset.

The columns after `TAQ` are tick, committed packet count, write slot and
lane, read slot and lane, input offer, push, pop, consumer state, binner
state, memory phase, binner write, VRAM state, VRAM cache hit, resumed
walk, safe to resume and end marker. Binner and VRAM state numbers follow
the enums in `fes_holly_bin` and `fes_dreamcast_vram_axi`. Interpret cache
hits during an owned read address phase and end markers on completed
`WALK` reads. A resumed `WALK` in the `LOCAL` phase with safe-to-resume
set uses the saved marker. If the snoop clears safe-to-resume, the next
request reads the head. The memory phase tracks binner work independently
of the consumer state.

Use the pre-edge counts. A partial packet occupies the write slot but can
still take its remaining words. A push on lane seven commits the packet.
A pop on lane seven releases it. Push and pop can occur together. For
example, count full ticks, blocked input ticks while full and releases
from a single reset interval with this command.

```sh
awk '$1 == "TAQ" {
    if ($3 == 2) { full++; blocked += ($8 && !$9) }
    if ($10 && $7 == 7) released++
} END { print full+0, blocked+0, released+0 }' replay.log
```

These counts describe the staging slots. To measure SH-4 stalls, correlate
the trace with CPU execution on both 200 MHz edges. Separate list
initialization from strip work when comparing independent replays.

### Cube tile-walk profile

Build `make frame-walk-profile BUILD_DIR=/tmp/holly-profile` in this directory.
The resulting frame replay takes the usual packet and VRAM inputs. For these
640×480 captures the seven layout arguments were `0x300000 0x3e0000 0x380000
0x3dffff 0x37ffff 0x3a0000 0x303`, followed by RGB565 write control `9`.
Phases 0, 1 and 2 are visibility, opaque resolve and forward rendering.
The monitor counts a walker advance once even if the sampler backpressures
the fragment. The bounding box includes pixel centers at the vertex extrema.

The triangle-order baseline at `ec3e19ec4` measured the following.

| Captured pose | Tiles with resolve work | Positions per pass | Inside box per pass | Covered per pass | Winners shaded | RGB565 pixels differing from Flycast llvmpipe |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 110 | 538,624 | 345,616 | 168,200 | 84,100 | 0 |
| 2 | 110 | 500,736 | 348,741 | 167,884 | 83,942 | 3 |
| 120 | 169 | 782,336 | 622,256 | 175,700 | 87,850 | 4 |

The same 120 Flycast cube packet streams replayed through both RTL versions
produced byte-identical 640×480 RGB565 images. Total frame-replay cycles fell
from 420,914,240 to 366,143,360 (13.01%). These cycles include the replay
driver's synthetic memory backpressure. For poses 1, 2 and 120, tile-order
resolve read 112,640, 112,640 and 173,056 tags and shaded 84,100, 83,942 and
87,850 winning pixels. All three poses hit in the tile-local parameter cache throughout resolve.
With scene memory accepting one word every 64 clocks, pose 120 took 3,368,117
cycles versus 3,973,750 on the triangle-order baseline. A synthetic tile with
64 small triangles forced 1,344 external resolve reads and matched the baseline
frame byte for byte.

On Powerboat, Flycast booted the kit cube GDI with the retail BIOS and software
OpenGL. After the payload signature appeared at guest address 0x8c010000,
we sampled FB_R_SOF1 and FB_R_SOF2 once per emulated vblank. During steady
cube rendering, the first-field base alternated between 0x0f6280 and 0x4f6280
on every one of 302 consecutive transitions. The second-field base stayed
0x500 bytes above the first. Scanout was enabled and interlaced throughout.
Flycast reported 3,336,375 emulated SH-4 clocks per field, or 59.95 flips/s
at 200 MHz. This measures emulator guest cadence. Each flip supplies a new
buffer for one field of interlaced video.
