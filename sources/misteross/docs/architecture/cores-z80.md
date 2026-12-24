# Z80, Pong, and Sinclair Family Build Architecture

Part of [Current build architecture](../architecture.md).

## FES ColecoVision first slice

`cores/fes-coleco` is the next FES emulator bring-up after Pong and ZX81. It
uses the [MiSTer ColecoVision core](https://github.com/MiSTer-devel/ColecoVision_MiSTer)
as a system reference, but is a reduced Verilog-first adapter around the
shared `fes.application` 1.0 ABI. The factory recipe selects the v2 native-video
producer and seals a format-4 package with an exact 8 KiB `coleco-bios` and
16 KiB `coleco-cart` in one ROM map. It does not advertise blob-media,
blob-stream interfaces; native video parts are required,
and the Coleco expansion bus is optional. The RTL and mailbox simulations also
retain the older media path described below. A/B map to Fire 1/2;
the twelve keypad bits represent 0..9, *, #. Each active-high full-state write
addresses port 0 or 1. HOLD neutralizes both controllers. The machine contains
a TV80 Z80-compatible CPU, Coleco reset/cartridge/RAM map, shared TMS9918-style
renderer for Graphics I, Graphics II, Text and Multicolor on the fixed
256×192 logical raster, two active-low controller views and the FES video path.
In mailbox diagnostics, a raw 1–32 KiB cartridge image uses the fixed
`0x8000–0xffff` aperture. Images up to 16 KiB preserve the prior C000 mirror;
larger images use all fifteen address bits and return FF beyond committed length.
The shared stream endpoint validates ordered chunks and complete CRC before
publishing the console-owned 32 KiB staging RAM. The registered cartridge copy
holds CPU/VDP reset through its final write. Legacy blob stays bounded to 16 KiB.
Audio is the shared SN76489 path under [Shared application audio](identity-and-lanes.md#shared-application-audio).
The shared 32-bit fractional raster enable emits 4,024,320 logical samples per
second from each core's configured system clock; 256 samples × 262 lines gives
a nominal 60 Hz frame cadence independent of CPU and HDMI pixel clocks. This
models frame/line pacing, not composite sync, half-lines or cycle-perfect raster
effects. The factory v2 Coleco shell includes the optional
`fes.expansion.coleco-bus` interface and masks expansion read claims to
`0x2000–0x5fff`. The separate v1 expansion diagnostic retains an inactive
vacant response and, behind `FES_COLECO_EXPANSION_DEV`, claims reads below
`0x8000` (`0x0000–0x7fff`) or unclaimed I/O. Its development producer
authenticates `toolchain.lock` and seals a timed shell with a reserved
`24 1 28 11` placement region containing only pinned boundary FFs. The
diagnostic module uses the frozen shell and restores the system PLL's second
output from exact routed metadata. The integrated shell/cart has no outside
CRAM changes. Its producer permits only the two fixed response-stub changes declared by
`fes.coleco.response-boundary/4` if a route needs them, alongside the CPU-bus
rectangle; the linker rejects every other outside change. External bus
mastering, video/audio takeover, bank switching and retail-cartridge
compatibility remain outside this slice.

Graphics I groups color entries by eight character patterns. Graphics II uses
screen-third pattern/color addressing and the register masks for table mirroring.
Text renders 40×24 six-pixel glyphs with eight-pixel side margins and suppresses
sprites. Multicolor selects four 4×4 color blocks per character and keeps
sprites active. Unsupported mode selectors render the R7 backdrop. All four
modes retain the four-bit palette path and color-zero backdrop behavior; display
disable suppresses the playfield. The sprite renderer covers normal 8x8/16x16
sprites, magnification, early-clock positioning, signed/clipped X coordinates,
transparency/priority, four visible sprites per line, collision and
fifth-sprite status. The VDP uses four coherent
VRAM copies with broadcast CPU writes, registered read-ahead and a serial SAT /
pattern walker. Two alternating framebuffer line banks use packed 6-bit M10K
entries for pixel and visibility metadata; publication is interlocked with the
registered raster coordinate.
Every sprite column and magnified repeat has a separate line-bank read before
its write decision. Priority and collision use that pixel's metadata rather
than the previous address or a same-port read-during-write result.

The tracked reset image used by host simulations is an open `JP 0x8000` shim,
not a Coleco BIOS. The factory format-4 package instead seals a ROM map with an
exact 8192-byte `coleco-bios` source at `0x0000–0x1fff` and an exact 16384-byte
`coleco-cart` source mapped to `0x8000–0xbfff` and mirrored at
`0xc000–0xffff`; the target links both before download.
The package removes the media-mailbox interfaces. The OSS
producer's explicit `--bios PATH` option remains a separate private build-time
path using a read-only binary/HEX snapshot in ignored build output. Identity v2
binds both digests and the BIOS mode, and the producer rechecks the snapshot
before and after compilation and before export. This variant declares
`fes.coleco.private-bios` and exports only to `build/private-packages`, separate
from the selected factory package. BIOS boot does not establish general
retail-game compatibility; rendering and input require per-game validation.

The serial renderer, replicated VRAM, registered request/wait schedule, packed
line banks, sequential clear and publication interlock are deliberate RTL
scaling accommodations shared by both compiler lanes. The original procedural
sprite loop expanded to roughly 42K mapped combinational cells; the registered
one-column/repeat schedule fits the fixed system-clock budget. The Coleco OSS
recipe uses its core-local lock: Yosys `a4f4f071`, nextpnr-mistral `bec82e36`
with `--router gpu`, and Mistral `8fcc4cb4`. Its factory native-video
first-pass search follows the configured seed order 3, 4, 5, 1, 2, 6, 7, 8,
9 and 10 at HeAP timing weights 2000 then 1000, with criticality exponent 5
and `--timing-allow-fail`; the CPU-only socket target uses weight 2000. The
producer records the selected seed and weight in route evidence. The timing
allowance permits route completion, while the recipe's structured final
`clk_sys` and `pixel_clk` evidence still has to meet the requested constraints.
The Quartus wrapper retains the literal
`altsyncram` mode `NEW_DATA_NO_NBE_READ`; OSS preserves the registered
semantic schedule rather than that vendor literal. No missing nextpnr BEL or
pack feature is implied.

The open diagnostics and focused simulations exercise CPU-driven VDP writes,
controller modes, sprite status and the exact 720p frame in both conditional
lanes. The Quartus oracle seals a format-2 package. `make build-fes-coleco`
seals a format-4 package with the CPU-only socket; the factory format-4 shell
is sealed by `make build-fes-coleco-native-video`. These targets
require a clean checkout and do not program hardware. Parent selection and
exact-kit acceptance are recorded in the FES validation documents.

### OSS/Yosys/nextpnr workarounds

These are the portability accommodations to hand to the Yosys/nextpnr/Mistral
owner. The RTL scheduling choices are shared by both compiler lanes; entries
marked as path-specific are not requirements of the other lane.

| Boundary | Current accommodation and ownership |
| --- | --- |
| Toolchain selection | Apple II and C64 use nextpnr `5fe55f3d` (#276), Spectrum uses nextpnr main `bd7a1c0d` (#276 merged), and Coleco v2 pins nextpnr `bec82e36` (#296, #299; retains #289, #290 and #292); every lock pins Yosys `a4f4f071`. Each validates its matching F0/F1 boundary `$ROUTETHRU` map. The Coleco development shell uses the repository-level nextpnr `9128800f` and its C/D map. SMS and SG-1000 match the repository-level pins (Yosys `a4f4f071`, nextpnr `9128800f`, Mistral `8fcc4cb4`). Quartus needs neither lock. |
| Verilog/VHDL frontend | OSS uses Verilog TV80/T80pa with `TV80_REFRESH=1`; Quartus may retain its VHDL T80pa path. This is an OSS frontend choice, not a nextpnr gap. |
| Machine RAM | Both lanes use registered-address RAM semantics. OSS selects `coleco_dpram` with registered `ram_style="m10k_tdp"`; Quartus uses `altsyncram`. Default simulation alone keeps asynchronous reads. |
| Registered media bridge | Both lanes prime the mailbox result, delay the cartridge write address, flush the final byte, and re-arm on `media_ready` falling or reset rising. This is required by the registered memory schedule in both lanes. |
| VDP multi-read VRAM | A single VRAM with one CPU port and three combinational raster reads fails OSS mapping and leaves Quartus with an oversized direct-memory implementation. Both lanes use four coherent copies, broadcast CPU writes, and pipelined name-to-pattern/color reads; the fourth copy feeds the serial sprite walker. |
| Sprite line banks | Both lanes use alternating 256-entry packed 6-bit M10K entries, registered renderer read/write phases, a sequential clear and a raster-coordinate publication interlock. This keeps the renderer inside the system-clock budget and avoids publishing a line into the preceding framebuffer row. |
| Read-during-write mode | Quartus 17.0.2 rejects `OLD_DATA` for the bidirectional packed sprite shape, so the Quartus primitive uses `NEW_DATA_NO_NBE_READ`. The renderer consumes `q_a` one phase later; OSS preserves that schedule without depending on the Quartus literal. |
| Sprite rendering | The procedural 16x2 loop expanded to about 42K mapped combinational cells and stalled routing. Registered column/repeat counters issue one source-pixel read/write pair per system clock and pack pixel, occupied and visible metadata, reducing the measured fabric to about 3.1K ALUT cells. This source-level scaling is shared by both lanes. |
| Bulk initialization | `initial` loops over 16 KiB VRAM, cartridge RAM or the 49,152-entry framebuffer create large memory initialization structures. The bring-up initializes scalar state only and clears active line storage sequentially. |
| Reset image | OSS consumes tracked byte-per-line `coleco_reset_rom.hex`; Quartus `altsyncram` consumes tracked range-form `coleco_reset_rom.mif`. This is a file-format split, not a different reset image. |
| PLL and I²C | Both retain the two existing `altera_pll` wrappers. Quartus uses tri-state HDMI I²C; OSS uses `MISTRAL_IO` open-drain pads and the HPS I²C BEL `cyclonev_hps_interface_peripheral_i2c.52.60.0`. |
| Constraints | OSS uses only its accepted pin QSF and 50 MHz `clocks-oss.sdc`; nextpnr derives PLL clocks. Quartus retains `HPS_LOCATION`, clock groups and the full SDC. |
| Route pressure | The OSS reproduction is `5CSEBA6U23I7`, nextpnr `bec82e36`, `--router gpu`, seed order 3, 4, 5, 1, 2, 6, 7, 8, 9, 10, HeAP timing weights 2000 then 1000 for the factory native-video shell (2000 for the CPU-only socket), criticality exponent 5, `--timing-allow-fail`, no `--tmg-ripup`, at 74.25 MHz. The route evidence records the selected seed and weight. The allowance permits route completion; final structured `clk_sys` and `pixel_clk` timing must still pass. The sealed producer requires its authenticated live GPU backend and rejects CPU-reference fallback; no missing BEL or pack feature was identified. |

The concrete build entry points are `make build-fes-coleco-quartus`,
`make build-fes-coleco` and `make build-fes-coleco-native-video`. The Quartus
oracle seals format 2; the v2 OSS target seals a format-4 CPU-only socket
package, while the native-video target seals the factory format-4 package.
These targets require a clean source checkout and never program hardware.
Exact-artifact kit acceptance remains a separate FES integration step.

The Opcode SGM candidate uses a separate development shell with a 31-bit
request and 28-bit registered response. The response carries direct data,
claim, WAIT, INT, a shell-RAM claim and signed PCM. The shell owns a dormant
32 KiB M10K RAM and saturated SN+AY audio path; the separately synthesized SGM
owns the window-enable and AY register decode. The registered v2 shell
authenticates `cores/fes-coleco/toolchain.lock`. The former
`toolchains/coleco-sgm.lock` pin is retired.
The v2-only socket reserves `24 1 28 19` placement and
`(1769,32,2806,1800)` CRAM; v1 retains its smaller rectangle. The v2
build scripts keep the v1 diagnostic's socket and archive contract untouched.
The frozen v2 shell also pins a clock-only FF at `MISTRAL_FF.24.4.56` and
validates its row 4 global-clock route. The compiler serializes boundary FF
data buffers as separate cells. Shell validation admits only a buffer at the
FF's paired COMB/MLAB site, with the expected pin map and an exclusive connection
to that FF's data input. Request and response buffers remain frozen during
composition. Clock anchors, their paired buffers and all serialized routes
also remain frozen: removing their cells alone leaves occupied constant-input
wires at sites the cart placer would otherwise reuse. Their LABs stay reserved
when placing a part; the part must fit the remaining capacity and pass the
unchanged clock and CRAM containment gates. Video preparation preserves the
complete CPU boundary outside the video fence.
The v2 linker admits
only an exact optional Coleco bus 2.0 shell and map `/2` archive, with no
outside-rectangle CRAM exception. The enlarged development shell and SGM cart
have separate diagnostic routes meeting all three timing gates, and the cart's
CRAM diff is contained. The sealed shell and SGM cart from FES commit
`8dfcc60f` passed an exact-artifact [kit diagnostic](../../../../docs/validation/2026-09-25-coleco-sgm-v2-hil.md)
with the original BIOS-free SGM probe. Factory selection still uses the v1
Coleco package for the recorded run; the current FES factory recipe now selects
the v2 producer and requires fresh selection and image evidence.

## FES SG-1000 Quartus oracle and OSS recipe

`cores/fes-sg1000` is the Coleco sibling bring-up for package `fes.sg1000`.
It selects the first-party original NMOS Z80 and the shared TMS9918-style VDP,
which renders Graphics
I, Graphics II, Text and Multicolor on a fixed 256×192 logical raster. Text
suppresses sprites, Multicolor keeps them active, and unsupported selectors
render the backdrop. Its 256×262 logical raster shares Coleco's nominal 60 Hz
fractional enable. It also reuses the dual-port RAM wrappers,
the `fes.simple-computer` mailbox, system/video PLLs and the 720p HDMI shell.
The SG-1000-specific RTL is the memory map (cartridge at `0x0000–0x3fff`, 1 KiB
RAM at `0xc000`), the 8255 joystick ports `0xdc`/`0xdd`, and PSG write decode at
`0x40–0x7f`. Coleco's SN76489-compatible PSG is driven by a fractional
3,579,545 Hz enable. Its signed mono sample feeds both channels of the shared
PCM-to-I2S output. Coleco's two-output PLL supplies 52.224 MHz system and
12.288 MHz audio from one board PLL; video uses the other. There is no BIOS shim.
The VDP asserts the Z80's maskable INT input; NMI is inactive.
`make sim-fes-z80-timing` checks both CPU half-cycle enables over a full second;
each machine's simulation includes it.

`make sim-fes-sg1000` is the diagnostic Verilator machine check
(behavioral memory). `make sim-fes-sg1000-oss` compiles the same
machine with `-DFES_SG1000_OSS=1 -DFES_COLECO_OSS=1` so registered media,
`coleco_dpram` M10K TDP, and the registered four-copy VDP are the shapes
Yosys maps. `FES_SG1000_OSS` alone does not select those Coleco wrappers.
`make sim-fes-sg1000-rom-link` tests the product shape with an exact 16 KiB
diagnostic cartridge and no media handshake.

`make build-fes-sg1000-quartus` is the Quartus Prime Lite 17.0.2 oracle recipe.
It requires a clean committed tree to seal a format-2 package and never
programs hardware. `--compile-only` writes `build/fes-sg1000-quartus/core.rbf`
and timing evidence without sealing.

`make build-fes-sg1000` is the OSS producer
(`scripts/build_fes_sg1000_oss.py`). It uses `cores/fes-sg1000/toolchain.lock`
(nextpnr `9128800f`, Mistral `8fcc4cb4`, Yosys `a4f4f071`), `constraints-oss.qsf`, and `clocks-oss.sdc`.
Yosys defines `FES_SG1000_OSS=1`, `FES_SG1000_ROM_LINK=1`, and
`FES_COLECO_OSS=1`. The cartridge bank-mux output is registered in the system
domain; its extra system-clock latency fits the native CPU read windows. Both
fractional CPU half-cycle enables are captured on the rising system edge before
the CPU and VDP consume them, preserving cadence while giving control paths a
full system-clock period. The product RBF contains a
blank 16-lane M10K cartridge, and the format-3 package carries a validated
`rom-map.json`, exact 16 KiB `cartridge-rom` requirement and required
`fes.audio.pcm-s16-stereo-48k` 1.0. The ROM-linked build reports GP mask
`0x13` (keyboard, video, audio), with no media-blob bit. The producer checks
two PLLs, four routed 3.3 V I2S outputs and passing system, pixel and audio
timing domains before sealing version 1.3.0. Reset is not held for an
application media upload. The open `sound-16k.rom` diagnostic alternates tone
and white noise alongside the Graphics I display for a later leased kit check.
`--synth-only` runs Yosys without a clean tree and does not seal. The HIP
first-pass search tries seeds 2, 3, 4, 1, 5–10 at weight 2000, then weight
1000, with at most 20 candidates and 1800 seconds per route. It must meet the structured 52.224 MHz system, 74.25 MHz
pixel and 12.288 MHz audio timing rows on the exact sealed BUILD_ID.
`fes.sg1000` is outside the first-party catalog. A historical launch/Stop record does not accept the current bitstream.

## FES Master System Quartus oracle and OSS recipe

`cores/fes-sms` is the Coleco / SG-1000 sibling bring-up for package `fes.sms`
(FogCast `protocol.SystemSMS = "sms"`). Do not use `fes.mastersystem`. It
reuses Coleco TV80 and the shared legacy TMS9918-style VDP. Graphics I, Graphics
II, Text and Multicolor use its fixed 256×192 logical raster; Text suppresses
sprites, Multicolor keeps them active, and unsupported selectors render the
backdrop. Dual-port RAM wrappers, the `fes.simple-computer` mailbox and both
PLL wrappers are also shared. The SMS-specific RTL is
the Mode 4 VDP and six-bit 720p video shell plus the memory map (32 KiB fixed
cartridge at `0x0000–0x7fff`,
unmapped `0x8000–0xbfff`, 8 KiB RAM at `0xc000` mirrored at `0xe000`), the 8255
joystick ports `0xdc`/`0xdd`, VDP IRQ on Z80 INT rather than NMI, the SN76489
on ports `0x7E`/`0x7F`, FPGA→ADV7513 I2S, and the
`fes.simple-computer` mailbox. The TMS fallback uses the shared nominal 60 Hz,
262-line fractional raster enable. SMS Mode 4 retains its prior `/16` enable
(about 49 frames/s), because its serial scanline builder exceeds the 60 Hz
line budget; optimizing that renderer is separate work. This timing model
covers logical frame pacing only, not composite sync, half-lines, PAL timing or
cycle-perfect raster effects. The OSS package uses 32 fixed blank M10K
cartridge lanes. Each lane is a synchronous read (`CFG_ASYNC_READ=0`, live
`CLK1`, `A1EN` and `B1EN` held high): the address and bank select
`address[14:10]` register on the system clock, the lane mux is combinational,
and the output register is the second stage. The CPU sees the byte
two system clocks after the address. `T80pa` samples `DI` at T3,
several half-cycles later, so that byte is stable. Synthesis and the routed netlist
reject every asynchronous M10K, and the ROM map requires
`expected_async_read=0`. The format-3 ROM map authenticates those lanes; the
target links an exact 32 KiB `cartridge-rom` before download. Shorter
fixed-map ROMs must be explicitly padded with `0xff`. The Quartus oracle and default mailbox
simulation remain format-2 media-transport diagnostics. There is no BIOS shim. Mode 4 implements
16 KiB VRAM, 32-entry six-bit CRAM, tile attributes and scrolling, 8×8/8×16
zoomable sprites with collision/eight-sprite overflow, line interrupts and
VBlank interrupts on the fixed 256×192 logical raster. The PSG mix is a signed
16-bit sample. The shared coherent crossing produces 48 kHz stereo I2S0;
Hold and PLL loss mute it. The required `fes.audio.pcm-s16-stereo-48k` 1.0
interface makes the runtime program ADV7513 (N=6144, CTS=74250) after live
identity. There is no host audio-stream mailbox. Mappers,
banked/48 KiB retail images, 224/240-line modes and PAL timing remain outside
this slice.

`make sms-diagnostic` emits a 32 KiB-capable Mode 4 cartridge that jumps
from `0x0000` to code at `0x4000` and programs an SN76489 square wave. The sim
image HALTs after the RAM signature; the HIL image (`--interactive`) keeps the
controller poll loop with the tone running.
`make sim-fes-sms` is the default Verilator check (`-DTV80_REFRESH=1` only):
the mailbox consumes `cores/fes-sms/generated/stream-exchanges.json`, the VDP
unit covers legacy Text/Multicolor colors, Mode 4 VRAM buffering, CRAM color,
tile priority/palette, sprite collision,
line IRQ and VBlank IRQ, the PSG unit covers ports `0x7E`/`0x7F` and the tone-0
square wave, zero-period behavior and fixed/tone-driven Sega noise dividers,
shared HDMI I2S covers 16-bit 48 kHz frames and Hold/clock-loss
mute, and the machine covers the
32 KiB map, long-then-short `0xff` tails, and CPU execution of that diagnostic
(not reset-only peeks).
`make sim-fes-sms-oss` is the linked-ROM OSS-conditional check
(`-DFES_SMS_OSS=1 -DFES_SMS_ROM_LINK=1 -DFES_COLECO_OSS=1`). Both are host
simulation, not hardware acceptance. The OSS format-3 ROM-link mailbox omits
the legacy blob capability and rejects blob commands. Its package declares
keyboard, fixed-video and required PCM audio alongside its required ROM.

`make build-fes-sms-quartus` is the Quartus Prime Lite 17.0.2 oracle recipe.
It requires a clean committed tree to seal a format-2 package and never
programs hardware. `--compile-only` writes `build/fes-sms-quartus/core.rbf`
and timing evidence without sealing.

`make build-fes-sms` is the OSS producer
(`scripts/build_fes_sms_oss.py`). It uses `cores/fes-sms/toolchain.lock`
(nextpnr `9128800f` with Mistral `8fcc4cb4` and Yosys `a4f4f071`), SMS `constraints-oss.qsf` (Coleco
video/I2C pins plus ADV7513 I2S), and Coleco `clocks-oss.sdc`. Yosys defines
`TV80_REFRESH=1`, `FES_SMS_OSS=1`, `FES_SMS_ROM_LINK=1`, and `FES_COLECO_OSS=1`. `--synth-only` runs
Yosys without a clean tree and does not seal. The producer uses `--router gpu`
and a first-pass HIP seed/weight search (starts at seed 3 / HeAP 1000,
then the remaining `PLACER_SEEDS` and weight 300). Final structured `clk_sys` and
`pixel_clk` and audio rows must meet 52.224, 74.25 and 12.288 MHz; four routed
I2S pads and the shared system/audio PLL must match. `fes.sms` is outside the
first-party catalog. Historical parent pins and launch/Stop records do not accept HDMI audio on a later bitstream.
Dated notes, not current instructions:
`docs/validation/2026-09-17-sms-oss-gap-ladder.md`,
`docs/validation/2026-09-17-sms-32k-fixed-map.md`, and
`docs/validation/2026-09-17-sms-32k-p2-diagnostic.md`.

## Standalone Pong game

`cores/pong/rtl/pong_game.sv` implements a deterministic 320x240 game module.
It is not a programmable MiSTer core: board timing, the HPS interface, HDMI
and audio transport require a separate compatible wrapper.

One player moves the left paddle with Up/Down (opposing inputs cancel), against
an opponent moving at most one pixel per frame. Paddle impact position determines
upward/downward return, with slower center shots and faster edge shots. Start
begins a rally on a fresh press; a point returns the ball to its center serve position and waits for
another press. Decimal scores wrap after nine. Reset clears scores and restores
the same positions and initial left/down trajectory every time.

The synchronous interface takes `clk`, `reset`, `frame_tick`, `up`, `down`,
`start`, `freeze`, 2-bit `paddle_speed` and 10-bit `pixel_x`/`pixel_y`. A one-clock `frame_tick` advances game
state; raster coordinates select RGB pixels independently. Outputs are 8-bit
`red`/`green`/`blue`, `tone`, `playing`, integer top-left positions
`ball_x`/`ball_y`/`player_y`/`ai_y`, and 4-bit decimal scores
`player_score`/`ai_score`, plus single-clock `player_return` and `point` event
pulses. Speed enums 0/1/2 select 2/4/6 pixels per frame; movement saturates at
0 and 208 for all three speeds. Freeze holds positions, scores, serve/start
state and tone counters; raster generation remains independent. The original
MiSTer wrapper ties freeze low and selects normal speed (enum 1).
Paddles are 4x32 at x=12 and x=304; the ball is 4x4.
Out-of-range raster coordinates produce black. Seven-segment score glyphs
appear above the playfield. `CLOCK_HZ` sets a 1 kHz square-wave collision/score
tone lasting approximately 100 ms; set it to the wrapper's actual game clock
(at least 2 kHz). The tone is a logic signal, not an audio device interface.

Run `make sim-pong VERILATOR=/absolute/path/to/existing/verilator` (or omit
the override when Verilator is on PATH). This uses the installed compiler,
never bootstraps a toolchain, and writes `build/sim/pong/` and
`build/sim/pong-video/`. Its real RTL harness checks reset, input bounds,
frame gating, start/restart, wall and paddle
bounces, both scoring sides, pixels and tone expiry. The test uses an 8 kHz
clock parameter to exercise sound cheaply. The same target tests the separate
`pong_video.sv` raster: 320x240 active pixels, 424x262 totals, and a pixel enable
every three cycles of a 20 MHz clock (approximately 60.01 Hz). That module
supplies coordinates, syncs, active-video indication and one frame tick. Neither
module includes the board/HPS wrapper. Simulation is not hardware evidence.

## FES GP and fixed 720p Pong shell

`cores/fes-pong/rtl/fes_gp.v` implements `fes.simple-game` 1.0 on the Cyclone V
HPS general-purpose port. Its clock is the 74.25 MHz pixel domain. Ports include
32-bit HPS `gpo`, fixed 128-bit `build_id`, 32-bit FPGA `gpi`, gameplay
`game_reset`, `game_frozen`, `buttons[7:0]`, and `paddle_speed[1:0]`, plus
`player_return`/`point` inputs from the shared game. FPGA configuration state starts with a
stable `0xF5` signature, ACK zero, gameplay held in reset and neutral input.
The request toggle crosses two `async_reg` stages. The state machine consumes
the held payload only when that synchronized toggle differs from the retained
ACK, updates response and ACK together, and never changes ACK for gameplay
reset. Invalid opcode, index and argument responses have no gameplay effect.

The checked-in `cores/fes-pong/generated/fes_gp.vh` is the unedited Verilog
emitter output from `mister-packages/packages/abi/fes_simple_game.yaml`.
`cores/fes-pong/generated/persistence-exchanges.json` is the unedited shared
persistence fixture. It declares request toggle zero, synthetic build ID
`00112233445566778899aabbccddeeff`, and all four live capability bits (15).
The retained `exchanges.json` remains the original volatile fixture with bits
0/1 only; the persistent core runs the newer sequence. `make sim-fes-pong`
verifies exact GPI words, varied host-to-FPGA edge placement, field holding,
one effect per toggle and error isolation.

## FES ZX81 mailbox

The sealed shell is `fes.computer` 1.0. `top.v` instantiates
`fes_computer_mailbox_core` in `cores/fes-common/rtl/fes_computer_mailbox.v`
with the ZX81 tape unit and the session-display plane.
Shells that leave the plane off keep the `fes_computer_mailbox` port list in
that same file; that wrapper ties the plane response inputs idle.
Atari ST instantiates `fes_computer_mailbox_direct` from
`fes_computer_mailbox_direct.v` in that directory. The accepting edge assigns
`acknowledged_toggle` from the synchronized request and does not elaborate
the display-wait hold. The command payload is registered beside that request
synchronizer. Only the request toggle is an `async_reg` synchronizer; the
payload registers are kept so the HPS GP port ends at a flip-flop and are not
placed as a 31-bit synchronizer. Reflected CRC-32 is a parallel XOR of the
accepted media word on the following clock, and the wide begin-size, alignment,
bytes-remaining and commit compares are registered results. The next command
cannot consume those results early: the host holds GPO until ACK, and the new
request toggle crosses two synchronizer stages. Relative mouse samples and the
write-data word stay on the live GPO. `make sim-fes-atari-st-mailbox-direct` replays the shared
mailbox vectors and the commands ST uses, including a completed snapshot
read, against both endpoints and fails if they diverge. Other shells keep
`fes_computer_mailbox` or the core.
The core is `fes.computer` 1.0 unless a shell enables a 1.1 interface:
`ENABLE_ATA_DISK`, `ENABLE_PERSISTENCE`, `ENABLE_WALL_CLOCK`,
`ENABLE_PC386_MACHINE` and `ENABLE_PCXT_FLOPPY` expose capability bits 16..20
respectively and make it minor 1, answering identity word 16. `fes.pc386`
uses bits 16..19; `fes.pcxt-dos` uses bit 20. `pc386_system` hands its storage
opcodes to `fes_computer_storage` (`rtl/fes_computer_storage.v`) and holds each
until the reply, as it does menu opcodes for the display plane. That endpoint
owns the ATA disk's unit
state, staged geometry, fence, dirty flag and epoch, the 72 words of the
`fes.pc386.machine` record with its Freeze snapshot and restore staging, and
the wall clock; the shell owns the image in the DDR window, the CRC pass and
the dirty map. Its storage suite
(`scripts/sim_fes_pc386.py --suite storage`) replays every scenario of the
1.1 golden exchanges, `cores/fes-common/generated/computer-exchanges-1.1.json`,
compiled with that scenario's interfaces; the bench plays the machine's side.
`cores/fes-zx81/rtl/fes_computer_gp.v` remains the session-harness mailbox on
the older `fes.simple-computer` 1.0 transport. It holds execution in reset, keeps eight active-low
keyboard rows at `0x1f`, and accepts a 1..16384-byte media blob through
begin/data/commit. Hold reset clears in-flight media and the keyboard; a
committed blob stays. Media begin with eject index and argument 0 clears
readiness so the next empty `LOAD ""` reports `0/0`. Control-index begin with
argument 0 remains invalid argument. While `media_busy` is high (the ZX81
tape-loader is copying), begin and eject reject with invalid-state instead of
aborting the copy. Begin/data/commit do not require `exec_reset` held; that
hold is launch-time runtime policy. A media byte is written on the clock
after the command is accepted, and a pair uses the next clock for its high
byte. Response and ACK are published together with that write. The loader
reads the other RAM port at `media_addr`, which keeps the pointer compare
off that data path. The checked-in
`cores/fes-zx81/generated/fes_simple_computer.vh`
and `exchanges.json` are unedited mister-packages outputs. `make sim-fes-zx81`
plays that fixture and checks keyboard/media side effects. Its optional session
hook admits display opcodes 18–21 only in the ZX81 board shell and declares
HPS DDR plus `fes.video.session-display`. A held command/response crosses
52.224/74.25 MHz with `fes_display_cdc` toggle handshakes and stable payload
registers. Execution hold rejects while the session plane is not quiesced;
normal show/return does not use execution hold. The GP command crosses
52.224/74.25 MHz in the shared `fes_display_cdc`.

## FES ZX81 machine simulation

`cores/fes-zx81/rtl/zx81_machine.sv` is the first-slice ZX81 extracted from
MiSTer-devel/ZX81_MiSTer `ZX81.sv` at Release 20260603: 16 KB RAM, PAL, no
CHROMA/QS/YM2149/joystick. Keyboard rows and `.p` tape bytes come from the GP
mailbox. ZX81-family firmware is user-supplied, so no ROM bytes are committed.
`scripts/zx81_rom.py` checks the 8 KiB edition 3 BASIC ROM named by
`FES_ZX81_ROM` and writes the simulation hex or Quartus MIF under `build/`;
the BASIC benches skip without it. `make sim-fes-zx81-smoke` includes the
ROM-independent `sim-fes-zx81-variants` probes, so pull-request simulation still
compiles and exercises the machine without user firmware. The CPU is the shared
first-party `fes_z80_nmos`, driven by positive and negative phase enables from
the rational machine clock scheduler at an average
3.25 MHz. The machine passes WAIT, INT and NMI to that CPU and uses its native
refresh bus cycle. The Zon X firmware diagnostic uses the same NMOS CPU and
expansion socket as the machine and expansion simulations.

`make sim-fes-zx81-openrom` builds the generated C++ model and support code
with `OPT_FAST=-O3 OPT_GLOBAL=-O3`. Verilator's own `-O3` controls model
generation; the separate Make flags select the C++ optimization. The
`build/sim/fes-zx81-openrom-cxx-o3` directory separates these objects from
earlier size-optimized builds. The model is an input of the machine, so one
build runs the 1 KiB, 16 KiB and TS1000 machines. The target retains all three full
machine checks and both starter-tape loads when those tapes are available.
It takes over an hour, so it is not part of `make sim-fes-zx81`: CI runs it when
a ZX81 change lands on main (`scripts/long_simulations.py`).

`make sim-fes-zx81` also runs `Vzx81_machine`, which waits until NEW has built
a display file at `D_FILE` starting with `0x76`, the CPU has HALTed for slow
display, and the ULA has emitted visible pixels. It then types `LOAD ""` on
the 40-key matrix (J, SHIFT+P, SHIFT+P, ENTER) and checks that the `$0347`
tape-loader patch consumes a 16-byte `.p`. `LOAD ""` always hits that
patch: a committed mailbox blob is copied into RAM; with no blob the
patch sets carry immediately so BASIC reports `0/0` instead of hanging
in the original cassette waiter with the display off. A 720p raster module
`zx81_video_720p.v` integer-scales the 6.5 MHz capture into 1650×750 timing.
This is simulation, not a Quartus RBF or kit result.

`make sim-fes-zx81-diagnostic` needs no ROM, so it is the CI smoke bench
(`sim-fes-zx81-smoke`; the BASIC benches there skip without `FES_ZX81_ROM`).
`cores/fes-zx81/diagnostic/firmware.py` writes an 8 KiB first-party image
under `build/diagnostics/fes-zx81/`. Its own display driver runs a 24-row
display file through the ULA (IM 1 line interrupt from R, 207 T lines,
glyphs at `$1E00`) in the same 310-line frame and position as BASIC. It scans
the eight keyboard rows in VSYNC, probes RAMTOP, and uses the `$0347` LOAD and
`$02FB`/`$0313`/`$031E`/`$0207` SAVE hooks the machine patches. The bench
passes it through the ROM port, then `diagnostic_tb.cpp` on `zx81_machine`
checks RAMTOP `$8000`, each key row, three captured frames pixel for pixel
against the display file and glyphs, LOAD with and without a tape, and SAVE
of the loaded `.p`. On `expansion_machine` it checks RAMTOP `$4400` (vacant
socket) and `$8000` (16 KiB pack) plus the same keys, frames and LOAD.

`make sim-fes-zx81-session` combines the real Z80, machine RAM, capture,
mailbox, shared DDR guards and scanout with unrelated system/pixel clocks.
A diagnostic firmware retains a RAM marker and continuously updates another
RAM cell while the test opens, replaces frames, closes and reopens the UI.
The test verifies frame-completion ACK, shared HDMI timing, both slots, neutral
keys, live cassette begin/commit/eject, busy rejection, stalled-response drain,
hidden-underrun recovery and display-fault return without execution reset.
Hard-fault close and execution hold remain blocked while controller responses
or queued guard commands are stalled; both succeed only after physical drain.
The existing BASIC and expansion simulations remain part of `make sim-fes-zx81`.

## FES ZX81 Quartus package

`make build-fes-zx81-quartus MODEL=zx81|zx80|ts1000|ts1500` runs
`scripts/build_fes_zx81_quartus.py`, the Quartus Prime Lite 17.0.2 producer for
the ZX81 family (design and decisions D1-D6: archive DeanoC/fes#1873). It
authenticates `quartus_sh` against `cores/fes-zx81/quartus.lock` and Quartus's
own front end reads the RTL; no Yosys or nextpnr is involved. The board shell is
the same `cores/fes-zx81/rtl/top.v` (`QUARTUS=1`: HPS I2C at
`HPSINTERFACEPERIPHERALI2C_X52_Y60_N111` with assign-to-Z pads, two
`altera_pll` cells for the 52.224/12.288 MHz system and audio clocks and the
74.25 MHz pixel clock). It is built without the expansion socket; the carts
move into the shell separately (archive DeanoC/fes#1875).

The ROM lanes come from `cores/fes-zx81/quartus/zx81_rom_link.v` instead of
`rtl/zx81_rom_link.v`: the same 1024x10 lanes and two-stage read, as blank
`altsyncram` ROMs placed on `M10K_X5_Y73_N0` and up, the blocks the OSS shell
uses. The package is format 3 with the same `m10k-1024x10-v1` `rom-map.json`,
so the kit links the user's ROM exactly as it does for the OSS package.

Every seed in the core's `[recipes.quartus].seeds` in
`config/core-recipes.toml` must pass the complete TimeQuest gate, and an
independent rebuild of the first seed must reproduce its RBF. The producer
also checks the PLL output frequencies, the ROM lane placement and blank
init files, no MLAB, the three display-plane DSP blocks and the audio pins. A
post-fit netlist (`quartus_eda`) feeds the shared HPS DDR layout and
session-display checks (`scripts/quartus_vo_evidence.py`). A ROM self-test
re-assembles the fitted design with a test pattern and requires the map to
describe exactly the CRAM bits that change. The record is functional format 2
with `"toolchain": "quartus"`. The command never programs hardware.

## FES ZX81 OSS package

The HIP bus diagnostic writes disposable cart outputs to
`build/zx81-bus-validation-cart-diagnostic/`. Sealed validation-cart archives
live separately under `build/zx81-bus-validation-cart/<recipe-sha>/` and survive
diagnostic cleanup.

`make build-fes-zx81` is the Yosys/nextpnr-mistral recipe for the same
`fes.zx81` 1.7.0 package. `make build-fes-zx80`, `make build-fes-ts1000` and
`make build-fes-ts1500` pass `--model` to that producer for the experimental
package-only shells. They share `cores/fes-zx81/toolchain.lock`. The producer authenticates that lock.
`make build-fes-zx81` writes `build/fes-zx81-oss/build-inputs.json` before synthesis.
The sibling models write `build/fes-zx80-oss`, `build/fes-ts1000-oss` and
`build/fes-ts1500-oss`. Each build embeds that
record's 128-bit id as `BUILD_ID`. Synthesis is `synth_intel_alm` with
M10K allowed and MLAB forbidden. The only DSP cells are exactly three unsigned
`MISTRAL_MUL9X9` display-plane products; wider multipliers are forbidden. The issue-236 candidate profile uses setup-relative private LUT input assignment
(`--arrival-pin-assignment`), seeds 1, 3 and 10 in that order, and starts at
timing weight 300 with criticality exponent 5. Other search weights remain
available. A new compiler or profile requires a fresh producer build and exact
artifact qualification; retained-netlist timing is not a package seal.
The machine ROM is `zx81_rom_link`:
eight empty BEL-locked 1024×10 lanes at `MISTRAL_M10K.5.73.0` through
`MISTRAL_M10K.5.80.0` in the default compile. `ZX81_ROM_4K` (the ZX80) omits
the upper four lanes and keeps rows 73–76. Each lane has a synchronous read (`CFG_ASYNC_READ=0`,
live `CLK1`, `B1EN` held high). The bank select is registered on that same
edge, the lane mux is combinational, and the output register is the second
stage, so the CPU-facing byte is two system clocks behind the address.
No ROM is a package input; launch splices the user's 8 KiB BASIC image with
`link_static_rbf.py init --machine`, and the ROM map requires
`expected_async_read=0`. The 1 KiB shell RAM and the 16 KB media blob use
`zx81_dpram`'s registered one-cycle read, which Yosys maps to synchronous
M10K. The 16 KB pack and the QS character board instantiate synchronous TDP
M10K (`CFG_ASYNC_READ=0`) and delay the bank select, or ROMCS and DSEL, with
that read so one response word describes one request. The shell producer
rejects every async M10K in `synth.json` and `routed.json`. The
validation-cart and QS producers reject every async M10K in `cart.json` and
`cart-routed.json`. The 720p capture buffer is a dual-clock M10K SDP with
its read registered on `pixel_clk`. The Z80 is `fes_z80_nmos`.
HDMI I2C uses Pong-style `MISTRAL_IO` open-drain pads at BEL X52/Y60
(`QUARTUS` is not defined). Place-and-route uses `constraints-oss.qsf` and `clocks-oss.sdc`.

The ZX81 HDMI output passes through the shared
`cores/fes-common/rtl/fes_display_plane.v`, the `fes.video.session-display`
plane described under [display plane](identity-and-lanes.md#display-plane). It reuses
`fes_menu_control`, `fes_menu_reader` and `fes_hps_ddr`. `fes_menu_video`
selects its optional external-raster and complete-frame mode: ZX81 remains the
only 1650×750 raster owner, and a submission completes only after every pixel
of one frame arrived on time. The plane keeps the first launcher frame hidden,
then blends it from the next frame boundary. Closing waits for issued DDR responses to
drain and returns machine RGB at a frame boundary before acknowledging. A
visible underflow contains the display and restores machine pixels; it never
reprograms the FPGA or resets CPU/RAM/ROM, expansion, capture or audio. Unexpected
PLL holds contain the DDR guard and disable further presentation for that
load. Faulted close requires synchronized guard hold plus a physical port-drain
proof covering queued commands, unfinished writes, owed reads and response
pipeline registers. The reader cannot restart after its responses were hidden.
If the pixel clock stops permanently, this proof and the close handshake cannot
advance; software cannot safely acknowledge or automatically reprogram that
load. Existing idle-menu scanout retains its original defaults.

The locked ZX81 Yosys library predates the FPGA-to-HPS DDR atom declaration.
The producer reads `fes_hps_ddr_atom.v` with `read_verilog -lib`; this complete
port declaration is a tracked, pinned functional input, with its upstream
source recorded in the file. The original compiler/socket/ROM pins remain.
Both synthesized and routed graphs must match the boot DDR layout, tie all
writes and unused ports low, and retain synchronous M10K reads for the DDR
FIFO. A new sealed shell and matching expansion archives require fresh
three-clock timing and exact-artifact kit qualification.
The QSF omits Quartus `HPS_LOCATION`; the SDC constrains only the 50 MHz
reference and nextpnr derives the PLL outputs. The Quartus files keep
`HPS_LOCATION`, `derive_pll_clocks` and asynchronous clock groups.
The independent ZX81 cart producer reloads an already routed shell with
`--no-pack`, so it writes a separate generated SDC that explicitly constrains
`clk_sys` to 52.224 MHz, `display.control.clk` to 74.25 MHz and `audio_clk`
to 12.288 MHz. Nextpnr names each clock after its net, and the session display
keeps that 74.25 MHz pixel clock as `display.control.clk`.
Its recipe records those requirements and the SDC digest. Publication requires all three clocks to meet
their nominal and reported constraints, with only the existing picosecond
quantization tolerance when identifying the reported frequencies. This does
not change the sealed base shell or infer requirements from achieved Fmax.
For frozen replay, the cart producer makes an authenticated copy of the routed
shell. Legacy JSON omits the system PLL's second output; the scaffold restores
that output to its audio clock net and drops the obsolete scalar `outclk[0]`
pin-map alias. Shared-pin JSON already exposes physical C6/C7 outputs; the
scaffold validates and preserves those connections and their pin map. The sealed
routed shell bytes remain unchanged.
Socketed shells export bus 2.0 (46-bit request, 20-bit response): CPU clock
and /RESET append to the original packing. Map `fes.zx81-bus.socket/2` has
unchanged CRAM bounds. Linker/host/runtime preserve matching historical v1
assets and admit current v2 only against its exact compatible shell. Vacant response FFs hold 0, so ROMCS/WAIT/DSEL/RAM_PRESENT are
active-high from the cart. CPU writes on that edge use TDP `A1WE` like the
validation cart; mixed-width `A1EN`/`A1BE` decoded but did not hold `POKE`/`OUT`.
Cart M10K keep a distinct top clock port (`FPGA_CLK1_50`) so
`--fes-slot-clock clk_sys` can splice the inferred IB onto the shell 52.224 MHz
net; naming that port `clk_sys` leaves M10K on the pad output. During `/RFSH` the shell presents the ULA character-ROM address as the QS
`8400–87FF` window so the same 1 KiB cell supplies glyphs. The cell starts
empty and holds no ROM bytes. QS claims those fetches only after the first
CPU write to the window, which is the real board's character switch; until
then, and again after CPU reset, the shell shows its own ROM glyphs. The shifter loads a
registered `rfsh_chr` hold that keeps the first ROMCS byte; `/RFSH` is
not muxed into `cpu_din` (that loop stopped the FES GP mailbox). The validation
cart is the first consumer on that edge; Zon X and QS Character Board RTL share
the plugs. The cart producer accepts `--cart zonx` to seal the original write-only
AY8912 board under `build/zx81-zonx-cart/<recipe-sha>/`; QS is not a library asset.
`zonx.v` handles physical decode/clock/reset and one event per CPU write;
`zonx_ay.v` supplies three full tones, noise, envelope shapes/restarts and
masked registers. Its unsigned 8-bit summed sample on `peek_d` feeds shared
PCM/I2S, duplicated into stereo when `RAM_PRESENT` is 0. The nominal 3 dB DAC
is quantized to 85 units per channel. It does not model the analog card.
`zx81_machine_clock.v` schedules exact average 6.5 MHz ULA / 3.25 MHz CPU
rates from the existing 52.224 MHz transport with phase error below one cycle.
The oscillator schedule continues during reset. The cart halves the edge CPU
clock to 1.625 MHz. Hold/PLL loss mute shared output; edge reset clears the AY.
Sources and fidelity limits are in FES [ZX81 expansion bus](../../../../docs/zx81-expansion-bus.md).
Diagnostic 904–907 remains an HPS bench and does not seal
`fes.zx81`. The cart route also receives the fixed `fes.zx81-bus.socket/2` CRAM rectangle
`1769,32,2806,7024` (exclusive upper bounds). The scoped compiler queries Mistral
for each routing mux's physical configuration bits; nominal wire/tile locations
do not determine those bits for long wires. Existing shell pip selections remain
fixed, and new muxes must fit the rectangle, including shared-net branches.
Outside-rectangle frozen muxes and their upstream paths also survive orphan
cleanup after vacant response inputs are detached. The compiler retains their
original net ownership and rejects missing or changed protected selections
before emitting the RBF; unused in-socket branches can still be removed.
Surviving cart constant inputs use local slot LUT drivers after control folding,
so they do not depend on extending distant shell constant trees. Publication
still compares the complete emitted header and CRAM against the original sealed
shell and refuses any non-CRC change outside the fixed rectangle.
The shared Go linker validates canonical frames directly in their encoded
column order, including all padding, first/last markers, EDCRC and outer CRC16.
The fixed socket spans every payload row (32 through 7023), so linking can copy
whole validated columns without repeatedly transposing the full CRAM bit matrix.
Outside columns must match except for the existing named CRC companion strips;
those strips retain the base shell's bytes. CRC16 uses a table checked against
the original bitwise algorithm. Golden Python output, a reference bit overlay,
malformed frames and compressed/uncompressed input ownership tests preserve the
previous byte and admission contracts.

On the designated ARM kit, the exact sealed shell and validation cart measured about
59.7 seconds for staging and 60.2 seconds for restart adoption with the original
transposing implementation. Direct frame validation reduced those measurements
to 7.9 and 7.4 seconds, with identical linked bytes and composition identity.
This is a host/target validation benchmark, not FPGA hardware acceptance; it
does not extend request deadlines or bypass target recomposition.
The system/audio PLL derives 52.224 and 12.288 MHz from the 50 MHz reference.
Place-and-route uses the deterministic seed order
10, 5, 12, 2, 7, 1, 3, 4, 6, 8, 9, 11, 13, 34. A flip-flop with no async
clear must not stay on a LAB clear another flop uses; nextpnr `c2bb4363`
assigns the unused ACLR slot and the dedicated inactive clear when a frozen
LAB snapshot is reloaded. A user-BEL socket flip-flop on a fresh route gets
LUT pin reassignment and a data route-through. A scaffold reload locks that
LAB and leaves the restored pin map in place. For each seed it tries heap
timing weights 300 then 1000, then sweeps the same seeds at weights 2000, 100
and 10 if needed (at most 70 attempts). It stops at the first route that meets
timing and leaves every plug_addr request flip-flop's fabric exit free. A
timing-passing route is rejected when a socket flip-flop is missing or is not a
`MISTRAL_FF` at its pinned BEL, when a `$ROUTETHRU` is not a `MISTRAL_COMB`,
`MISTRAL_MCOMB`, or `MISTRAL_BUF` on that flip-flop's paired half, when any
other shell cell sits in the socket, or when another net occupies that
column-24 GIN. The search continues.
The shell QSF keeps the cart interior `25 1 27 32` as the unnamed `cart`
region. Cart merge targets that region, and the CRAM fence stays
`1769,32,2806,7024`. The request and response flip-flops sit on columns 24
and 28, which that interior does not cover. The same QSF reserves
`plug_addr 24 1 24 32` and `plug_rdata 28 1 28 32` as separate regions, the
column span used by the sealed C64 and Spectrum sockets. Unconstrained shell
cells cannot share those LABs, so their LUT outputs do not take the only
column-24 GIN a request flip-flop can drive. BEL-locked socket flip-flops
still place. Cart cells stay in the interior.
The build record seals
the effective weight order and budget. This fallback handles placement-sensitive
netlists without changing the clock requirements. The recipe uses
criticality exponent 5 and `--router gpu`, nextpnr's connection-based
router with a pure-delay timing-repair phase (merged PR #66; the
repository toolchain builds it without a GPU and its host backend
produces the same routing a GPU would). `--timing-allow-fail` permits an early
estimate to miss while the recipe checks final signoff and records the first
passing seed. `make build-fes-zx81 BEST_FMAX=1 GPU_DEVICES=1` keeps that synthesis and
searches weights 10/100/300/1000/2000 plus remaining seeds for the best
Fmax; the selected seed and weight go into route evidence. This keeps
synchronous M10K address paths within the 52.224 MHz system constraint. The recipe
requires two `altera_pll` cells (combined system/audio and 74.25 MHz pixel).
Also required: the HPS GP mailbox, the I2C bridge, and at least one M10K.
It seals the format-3 package with its ROM map only when system, pixel and
audio clocks meet their constraints. The command never programs hardware.

The repaired 1.3.0 package passed the
[2026-09-30 exact-package kit 1 diagnostic](../../../../docs/validation/2026-09-30-zx81-shared-audio-hil.md):
ROM-backed library launch, GP/package identity, video, vacant-socket audio
silence and Stop. Its matching RAM validation cart passed all three clock
constraints and changed zero CRAM bits outside the socket. Factory-image
acceptance and audible Zon X qualification remain separate work.

A sealed OSS package has been used for a **hardware diagnostic** on the
designated kit (BASIC, sofa keyboard, empty `LOAD ""` → `0/0`, committed
`.p` → `10 PRINT "OK"`). That is not exact-artifact hardware acceptance
and does not inherit the Quartus bring-up result (the diagnostic used TV80
and the former registered-M10K workaround). A GPU-routed package of that
same registered-M10K recipe base (nextpnr 9c751533, misteross 9ad19189)
also booted to the ZX81 editor on the kit on 2026-09-12 and answered
`PRINT` + NEWLINE with `0/0` through the host keyboard route. The native
async-M10K recipe that followed, since replaced by synchronous reads, failed
to boot on the kit: its sealed packages
`74ef917a` (`--router gpu`, seed 2) and `247e2af4` (unchanged `router1`
control, seed 6, same toolchain) both load, pass signoff and show only a
black 720p frame for 40 s, while the older package re-loaded afterwards
shows the editor within 5 s. Evidence: FES `out/gpu-router-kit-diagnostic/`.
The regression is in the recipe or toolchain, not the router choice.
FogCast library install/launch of that package
is a host concern; this recipe only seals the `.fcore`.

### ZX81 OSS toolchain gaps

These are the Yosys/nextpnr-mistral/Mistral limits the ZX81 recipe currently
works around. A toolchain change that removes a gap should delete the
matching workaround rather than keep both.

| Gap | Observed failure | Current ZX81 workaround |
| --- | --- | --- |
| Combo-read block RAM | `assign q = ram[addr]` with `synth_intel_alm -nolutram` previously became LUT RAM. ABC ran 25+ minutes on an 8 MB XAIG / 23 MB symbol file and did not finish. Yosys maps that combinational read to an illegal `CFG_ASYNC_READ=1` M10K. | `zx81_dpram` registers the read (`ramstyle="M10K"`, one clock of latency). ROM lanes, the 16 KB pack and the QS character cell instantiate synchronous M10K (`CFG_ASYNC_READ=0`). Shell and cart producers reject every async M10K. Quartus `altsyncram` registers the address and leaves the output unregistered. |
| SDC subset | `ERROR: Unsupported SDC command 'get_clocks'` on the Quartus `set_clock_groups` / `derive_pll_clocks` file. | `clocks-oss.sdc` is only `create_clock` on `FPGA_CLK1_50`. nextpnr derives PLL outputs. |
| QSF `HPS_LOCATION` | Internal HPS I2C previously ignored the Quartus instance assignment. | nextpnr now converts `HPSINTERFACEPERIPHERALI2C_X52_Y60_N111` to `cyclonev_hps_interface_peripheral_i2c.52.60.0`. ZX81 OSS still also sets the RTL `BEL`. |

What already works in this design, so a toolchain fix should not regress it: two independent `altera_pll` cells on PIN_V11; 8-bit 16 K `m10k_tdp` infers 16 `MISTRAL_M10K_TDP` cells in under a second; Pong-style `MISTRAL_IO` HDMI I2C at X52/Y60.

The registered Quartus shell and the advisory OSS shell both instantiate `fes_z80_nmos` from `zx81_machine.sv`. That selection is not a nextpnr packing gap, and neither build has a separate VHDL T80pa CPU.

The format-2 package is `fes.pong` version 1.1.0 and requires
`fes.persistence.words` 1.0 and `fes.pong.progress` 1.0 in addition to gamepad
and fixed video. Base ABI and transport remain 1.0. Data-info opcode 7 reports
[2,1,1,0] for word count, layout tag, major and minor. Persistent words are the
speed enum (default 1) and best rally (default 0). Gameplay reset clears the
current rally but never the restored words. Player-return events increase the
current rally and immediately update best, both saturating at 65535; either
point event clears current. Display scores remain independent and wrap at 9.

Data-control opcode 4 selects freeze/begin/commit/resume with arguments 0–3.
Freeze first holds the game, drains its registered event pulse, then latches
both snapshot words and acknowledges; reads (opcode 5) are available only
while frozen. Repeated freeze retains the original snapshot. Resume releases
freeze without resetting gameplay. Begin requires held gameplay reset and
clears the staging bitmap. Writes (opcode 6) populate two staging words; commit
requires both words and a valid speed before atomically publishing either.
Invalid-speed validation occurs at commit, allowing a corrected staging write.
Commit closes staging and leaves reset held for ordinary gameplay release.
Invalid opcode/index/argument/state leaves live data and control unchanged.
Gameplay hold-reset or release discards unfinished staging; reset also ends
freeze. Volatile launches may release defaults without restoring.

The simulation covers restore [2,17], failed/partial commits, fresh staging,
invalid controls/indexes, reset preservation, speed saturation, and defaults.
The production board-top harness drives actual collision logic at directed
positions to test final-edge freeze draining, immediate unfinished records,
65535 saturation, both point events and unchanged decimal score wrap. These
are digital host checks, not timing or physical acceptance.

`cores/fes-common/rtl/fes_video_720p.v` advances one pixel on every supplied pixel
clock: 1280 active, 110 front porch, 40 positive-sync clocks and 220 back porch
for a 1650-clock line; 720 active, 5 front-porch, 5 positive-sync and 20
back-porch lines for a 750-line frame. It maps a 320x240 game image at 3x scale
into horizontal pixels 160 through 1119, emits black in both 160-pixel side
bars, drives RGB888 plus data enable, and keeps its counters independent of
gameplay reset. `fes_pong_core` connects the existing `pong_game` directly to
that pixel domain with `CLOCK_HZ=74250000` and one frame tick per raster frame.

`cores/fes-pong/rtl/top.v` exports `FPGA_CLK1_50`, `HDMI_TX_CLK`,
`HDMI_TX_D[23:0]`, `HDMI_TX_DE`, `HDMI_TX_HS`, `HDMI_TX_VS` and the
bidirectional `HDMI_I2C_SCL`/`HDMI_I2C_SDA` pins. It instantiates
the HPS GP primitive without fabric SDRAM and clocks the mailbox, gameplay and
raster from the same pixel clock. The GP request toggle remains the only
asynchronous HPS signal synchronized into that domain; accepted reset and button
state therefore reaches the game as one registered vector without an internal
multi-bit clock crossing. If the pixel clock is absent, the initial signature,
ACK-zero, reset and neutral-button state remains visible, but new requests do
not ACK. Activation consequently fails instead of accepting a core whose video
clock is stopped.

The HDMI control path uses `cyclonev_hps_interface_peripheral_i2c` at the
explicit `BEL` site `cyclonev_hps_interface_peripheral_i2c.52.60.0`, connecting
Linux's existing HPS I2C controller to SCL U10 and SDA AA4. Each explicit
`MISTRAL_IO` has constant-zero data, the matching HPS low-enable on OE, and
pad feedback returned to the HPS. This preserves low-or-release behavior
through OSS synthesis; neither line may actively drive high. The source `BEL`
attribute still places the internal hard block. nextpnr also honors QSF
`HPS_LOCATION` for this I2C cell (experiment `850_hps_location`).
Simulation covers all combinations of HPS and external-device low enables,
with digital pull-ups and observable drive intent; it does not model analog
bus timing or replace hardware validation.

Top has the synthesis parameter `BUILD_ID[127:0]`. The standalone build recipe
overrides that parameter with the 32 hexadecimal digits of the build-record ID; identity
indices 8 through 15 expose successive source-order byte pairs with the low byte
first. The all-zero default identifies an unset simulation/build integration
value rather than an accepted artifact.

The test target uses the pinned external Verilator when supplied through
`VERILATOR=...`. Its controllable `board_models.v` drives reference and pixel
clocks with independent phases and exposes the HPS GP boundary so `board_tb.cpp`
can test the production top. It verifies that reference-only clocks cannot
advance the pixel-domain mailbox, then commits multi-bit buttons and a
reset/button-clear vector immediately around frame tick. This model does not
model 74.25 MHz, PLL lock, or hardware. Production `pixel_pll.v` uses the same
checked 50→74.25 MHz single-output fractional-N declaration as
`610_pll_frac_7425`: direct operation, zero phase, 50% duty and
`fractional_vco_multiplier="true"`. Integer mode is not accepted for this
rate. `constraints.qsf` assigns the DE10-Nano 50 MHz input and the ADV7513
RGB888, DE, sync, pixel-clock and I2C pins.

`scripts/build_fes_pong.py`, invoked by `make build-fes-pong`, is the sole
standalone recipe. Its source set is `pixel_pll.v`, `top.v`, `fes_gp.v`,
the shared `fes_video_720p.v` and existing `pong_game.sv`, with the generated ABI include
directory. Yosys receives the build-record-derived 128-bit `BUILD_ID` and
forbids BRAM, LUTRAM and DSP inference. nextpnr targets `5CSEBA6U23I7` with
the first passing seed from 1 through 8, `--router gpu`, the task-local QSF, the 50 MHz board SDC and an
explicit 74.25 MHz target; all outputs stay under `build/fes-pong/`. The route
log must prove a live HIP backend.

Before synthesis, the recipe requires a clean source checkout, checks every
recipe/source/constraint/ABI/lock input is tracked and non-symlinked,
authenticates Yosys, Mistral and nextpnr-mistral against the recipe's expected
commits and `cores/fes-pong/toolchain.lock` through their canonical cache stamps and executable
digests, then writes canonical `build-inputs.json`.
The record uses `scripts/build_fes_pong.py` as its recipe,
`cores/fes-pong/generated/fes_gp.vh` as its tracked ABI definition, and an empty
dependency map because the build is self-contained in this checkout.

Export remains unreachable until the routed JSON contains top, synthesis and
utilization each show exactly one `altera_pll`, one HPS GP primitive and one
HPS I2C primitive, no
forbidden memory/DSP synthesis cell or utilization resource is used, the known
`cyclonev_oscillator` utilization row is present with zero use, and the route
log proves normal completion. Synthesized and routed evidence must preserve the
I2C low-or-release topology and pad feedback; routed evidence must use the exact
HPS site and U10/AA4 pads. Newly reported utilization resources are retained
when their counts are valid and use is zero; unrecognized resources in use are
rejected. Known required and forbidden resource checks remain exact. The single
sequential timing domain must meet its
74.25 MHz pixel constraint. The 50 MHz reference has no sequential Fmax row;
the recipe instead requires the tracked SDC's exact 20.000 ns constraint, its
application in the route log, and identical fixed fractional PLL parameters in
the synthesized and routed designs.

The single-PLL Pong producer also enables `raw_fractional_video` in
`scripts/fes_de10nano_evidence.py`. The route log must contain exactly two
`Info: PLL 'video_clock.pll':` records in the pinned nextpnr format: one
fractional-N request for output 0 with requested/achieved frequency in Hz and
error in ppm, and one packed reference/VCO record with M/N/K coefficients,
counter C6 and BEL `altera_pll.0.14.0`. Missing, duplicate, additional or
mixed-format video PLL records reject the build before package export.

The validator requires finite numeric values, a 74,250,000 Hz request, a
50 MHz reference, M=8, N=1 and an unsigned 32-bit K. It recomputes
`VCO = reference_Hz * (M + K / 2**32) / N` and `output = VCO / 6`.
The achieved output must be within 1 Hz of the request and 0.01 Hz of the
computed output; the reported VCO must agree within 1 Hz, and the reported
ppm error must agree with `(achieved / requested - 1) * 1e6` within
`1e-8` ppm. These checks bind the reported frequency to the packed PLL
coefficients in addition to the existing SDC, parameter and pixel-Fmax checks.
The build summary records the reference, requested/achieved Hz, error ppm,
M/N/K, counter and BEL under `timing.reference.fractional_pll`.
This raw transcript gate applies to the normal single-PLL Pong lane; callers
using the optional audio/multi-PLL validation retain their existing checks.

After creating the deterministic manifest, the recipe reauthenticates tools
and the clean source before calling the Task-3 exporter. A failed
build retains the pre-synthesis input record and diagnostic reports but removes
the RBF, manifest and passing summary so they cannot be mistaken for an
exportable result. The recipe checkpoint itself has no FES Pong RBF, physical
video result or hardware-support claim.

## FES ZX Spectrum

`cores/fes-spectrum` builds four described cores from one shell on the
`fes.computer` 1.0 mailbox: `fes.spectrum` 0.6.0 (48K), `fes.spectrum128`
0.4.0 (128K/+2), `fes.spectrum-plus3` 0.5.0 (+2A/+3 with its uPD765A disk
drive) and `fes.pentagon` 0.5.0 (Pentagon 128 with a Beta 128 TR-DOS drive).
Each loads tapes in turbo, about three times faster. The `SPECTRUM_MODEL_*` define selects the
model; [its README](../../cores/fes-spectrum/README.md) lists each model's
memory map, timing and firmware. The machine runs `fes_z80_nmos` on clock
enables from `spectrum_ula.sv`, which owns the model's T-state rate, frame
interrupt, contention, screen fetch, floating bus and rendering. Contention
stretches the CPU clock: `spectrum_contention.sv` classifies the presented
bus cycle, and the ULA holds `ce_n` and the following `ce_p` for the delay
decided where the CPU first asks. The NMOS core exports its presented cycle
kind and T state for this; it exposes no other new state.

The ULA renders each 8-pixel chunk (bitmap byte, ink, paper) in the system
domain into one of three 320x240 frame banks; `spectrum_video.v` shows the
newest complete bank 3x3 in 720p60 through the shared session-display plane.
The 128K-class models add
paged 128 KiB RAM and the `zonx_ay` AY-3-8912. The timing model matches Fuse
1.6.0: the Fuse Z80 core tests' contention points, model boot traces and
fetch-point race sweeps are recorded in the README; they are simulations.

Firmware is 16, 32 or 64 blank synchronous 1024x10 M10K lanes (column 5 rows
32-55 and 73-80, column 14 rows 32-63) on the live system clock, with reads
enabled and active-low writes disabled. The lane selector is registered with
the M10K read address and the final data register supplies stage two. The
ROM-map producer requires `CFG_ASYNC_READ=0`, and every lane of the model must
share a live `CLK1`, hold `B1EN` and active-low `A1EN` high, and keep clears
inactive without secondary-clock or byte-enable connections; no lane beyond
the model's may exist. The optional `sim-fes-spectrum-rom` target exercises
the production branch with the selected Yosys `mem_sim.v`.

`make build-fes-spectrum` and its model siblings (`scripts/build_fes_spectrum_oss.py
--model`, `cores/fes-spectrum/toolchain.lock`, `make toolchain-fes-spectrum`)
are the format-3 seals. Each model has its own FES recipe row; the shared
producer names the core it builds in its record, so each P&R recipe digest
enters that core's identity. Synthesis must keep exact block counts, three
unsigned display-plane DSP products and the read-only plane DDR port, and the
52.224, 74.25 and 12.288 MHz domains must pass. The shell reserves the one
`FES_RESERVED_RECT` region from `scripts/spectrum_slots.py`
(`fes.spectrum-bus.sockets/2`, its one socket). Socket validation admits a
compiler-inserted `MISTRAL_BUF` only as the verified `$ROUTETHRU` companion of
an already pinned boundary flip-flop. The shared `coleco_expansion` check
requires the paired COMB/MCOMB half, exact physical pin map and ports, and a
dedicated buffer output connected only to that flip-flop's data input.
Clock-coverage outputs must remain unused, and each effective boundary data
input must have exactly one driver or a direct defined constant. Every other
shell cell inside a socket is rejected.

The cassette player selects its pilot length from flag bit 7 and prefetches
the next byte so each encoded half-pulse keeps its standard ROM width.
Simulation is `make sim-fes-spectrum`: every model's machine with the open
diagnostic firmware, the frame-bank video, the board mailbox and the tape
decoder. `make sim-fes-spectrum-contention` replays the pinned Fuse Z80 tests.
The previous TV80 shell seal is recorded in
`docs/validation/2026-09-28-spectrum-pathfinder-seal.md` and a kit link of the
48K BASIC ROM in `docs/validation/2026-09-28-spectrum-basic-kit.md`; neither
accepts these models.
