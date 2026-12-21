# Composable application I/O 1.0

`fes.application` ABI 1.0, live tag 3, is approved on `fes-gp-v1`.
[The YAML](../packages/abi/fes_application.yaml) owns constants, emitted as
`FesApplication*` and `FES_APPLICATION_*` Verilog macros.
This additive ABI leaves simple-game tag 1, simple-computer tag 2, package
format 2 and their existing packages unchanged. These definitions and synthetic
fixtures do not establish consumer or hardware acceptance.

## Admission

| Interface 1.0 | Capability bit | Meaning |
| --- | --- | --- |
| fes.gamepad | 0 | One normalized eight-button controller |
| fes.video.fixed-720p60 | 1 | Existing fixed 720p60 output contract |
| fes.media.blob | 2 | Sequential bounded media upload |
| fes.media.blob-stream | 3 | Chunked CRC32 upload; requires blob |
| fes.audio.pcm-s16-stereo-48k | 4 | Fixed 48 kHz stereo signed 16-bit PCM output |
| fes.gamepad.ports | 5 | Two independently addressed eight-button controllers |
| fes.keypad.ports | 6 | Twelve numeric keypad keys on each controller port |
| Reserved | 7 | Retired firmware mailbox |
| fes.memory.hps-ddr | 8 | FPGA-owned HPS DDR3 window through the fpga2sdram ports |
| fes.video.menu-display | 9 | Idle MENU firmware display; see below |
| fes.video.menu-blitter | 10 | Idle MENU blitter, 1.1; see below |
| fes.video.session-display | 11 | A running machine's display plane; see [session-display.md](session-display.md) |

V1 runtime admission requires video. Gamepad and media are independently
composable: a video-only autonomous demo is valid, as is video with gamepad
and media. Every implemented registered interface must be declared by the
manifest and advertised in live identity; live capabilities must agree with
the declared registered set. Unknown required interfaces and unsupported
versions fail admission; an unknown optional interface does not grant support.
For this contract every recognized, supported operational interface must be
declared required=true; composition is by omission. Recognized supported optional
declarations are rejected, while unknown or unsupported optional declarations
are ignored. Stream requires a required blob declaration. Library
launch with blob requires selected media; development may load held and upload
later. `fes.gamepad.ports` and the legacy one-player `fes.gamepad` are mutually
exclusive. `fes.keypad.ports` requires `fes.gamepad.ports`. No general keyboard,
analog input, persistence or save-layout contract is defined here. A familiar
package name is not evidence of any of these capabilities.

## Mailbox framing and discovery

GPO bit 31 is a request toggle; bits 30:24 opcode, 23:16 index, 15:0 argument.
First write fields with the old toggle, then write the same fields with the
toggle inverted. Wait for GPI ACK bit 23 to equal the new toggle before issuing
another request. GPI bits 31:24 are signature 0xf5, bit 22 is error, bits 21:16
are zero, and bits 15:0 are response. This is the existing FES GP transport;
it does not introduce MMIO addresses or programming recipes.

Discovery starts with Identity (opcode 1), index zero, argument zero. Read
all 16 identity words: 0/1 magic 0x4546/0x3153; 2/3 transport 1/0; 4 ABI tag 3;
5/6 ABI 1/0; 7 capabilities; 8..15 build ID. Each build ID word contains the
next two bytes with the first byte low. Compare identity against the exact
manifest before release or media/input delivery. Stop/reprogram establishes
a fresh identity and clears application state.

## Execution and gamepad

Execution opcode 2 uses index zero: argument zero holds execution reset and
neutralizes buttons; argument one releases execution. Programming starts held,
buttons neutral and media not ready. Hold preserves transfer staging and
readiness; it is not an implicit abort. Release requires no partial transfer
and, if blob is advertised, a successfully committed image. A video-only demo
can release immediately after identity validation. Successful mutations return
zero. Runtime owns programming, containment, timeout recovery and Stop to idle.

Buttons opcode 3 requires gamepad capability, index zero, and an unsigned
eight-bit mask: Up/Down/Left/Right/A/B/Select/Start are bits 0..7. Both press and
release send the full current mask. Writes are valid while held or released.
Higher bits are invalid arguments. These bits have no core-specific keyboard
translation. Missing gamepad means no neutral input transaction is needed.

## Controller ports and keypads

`fes.gamepad.ports` 1.0 declares exactly two logical ports, numbered 0 and 1.
It does not change `fes.gamepad` 1.0, opcode 3 or the application ABI version.
Old runtimes reject the new required interface before programming. A core
declares either controller interface, never both. These are logical endpoints;
physical device selection and stable assignment belong to FogCast.

ControllerButtons opcode 13 uses the index as port and the argument as the
complete eight-bit active-high button mask. Bit meanings are the existing
Up/Down/Left/Right/A/B/Select/Start order. Each write replaces only the selected
port. ControllerKeypad opcode 14 similarly replaces a twelve-bit active-high
key mask: bits 0 through 9 are digits 0 through 9, bit 10 is star, and bit 11
is hash. It requires `fes.keypad.ports` 1.0. A zero mask releases every control
of that kind on that port. Multiple keys may be held simultaneously; any
hardware-specific key priority or electrical encoding belongs in the core
adapter, not the host or shared endpoint.

Both commands acknowledge success with zero and are valid while held or
released. An absent capability returns invalid opcode; an index outside 0..1
returns invalid index; reserved argument bits return invalid argument. Rejected
requests must not alter either port. Initial reset and Execution Hold clear
both button masks and both keypad masks. The new ports-only core rejects old
Buttons opcode 3 because the old gamepad capability is absent.

Runtime serializes controller delivery with lifecycle operations, validates
the entire submitted state before a write, and binds it to the active package
and generation. A controller snapshot containing both masks entails two ordered
GP transactions (buttons then keypad); it is not an atomic cross-command
hardware update. An ambiguous transport failure is contained through the
existing runtime lifecycle, never blindly replayed. Stop, input detach and
lost input ownership neutralize both ports. Physical disconnect releases only
that device's assigned port; surviving devices are not renumbered. A new
assignment starts neutral and must not inherit held controls from its previous
owner. Reconnect snapshots retain the logical port of each state.

The Coleco adapter maps A/B to its two fire buttons, ignores Select/Start, and
encodes keypad masks in priority order 0..9,star,hash. Its CPU/controller
electrical model remains core-owned. These definitions do not imply spinner,
analog, general keyboard or more-than-two-player support.

## Media

Blob opcodes 4/5/6 require blob capability and execution held. Begin uses
index zero and byte length 1..16384, opens a transfer and clears readiness;
it rejects another open transfer. Data index zero supplies a low-byte-first
pair; index one supplies the last odd byte with zero high byte. No data may
overrun the declared length. Commit uses index/argument zero and requires
exactly the declared byte count; success closes staging, sets readiness and
leaves reset held. Invalid requests do not modify state. A replacement Begin
invalidates readiness; failed replacement never makes the old image runnable.
The endpoint owns media interpretation; this byte transport promises no ROM
format, mapper, asset layout or persistence.

Stream opcodes 7..12 and all sequencing, limits, interlocks, CRC32, Abort,
error behavior and timeout rules are exactly the generic contract in
[media-stream.md](media-stream.md), using the FesApplication constant prefix.
Its SMS fixed-map tail subsection is specific to SMS and is not required of
generic applications. Stream is not inferred from blob or payload size.

Opcodes 15–17 are reserved for the retired firmware mailbox.

Errors are invalid opcode=1, index=2, argument=3, state=4. Opcodes whose
capability is absent return invalid opcode. All invalid requests acknowledge
the toggle without changing application state. Lifecycle failures must not
release execution; ambiguous mutating requests must not be retried blindly.

## HPS DDR

`fes.memory.hps-ddr` 1.0 is capability bit 8 and must be declared required.
It has no GP opcode: memory traffic stays inside the FPGA. The core owns the
`FesApplicationHpsDdrWindowBytes` HPS DDR3 bytes from
`FesApplicationHpsDdrWindowBase`: 0x30000000 to 0x3fffffff, the MiSTer core
DDRAM window. Linux boots with `mem=511M memmap=513M$511M` and never
allocates the SoC `FPGA_CORE_MEMORY` reservation (0x20000000 to 0x3fffffff),
but the lower half is not free: the MiSTer kernel's `MiSTer_fb` node claims
`KERNEL_FRAMEBUFFER` (0x22000000, 8 MiB) and fbcon draws its console there.
The ports reach all of DDR, so a command outside the window is a core defect
that can corrupt the kernel or Linux.

The core instantiates `cyclonev_hps_interface_fpga2sdram` and drives its
`cfg_*` inputs with the `FesApplicationHpsDdrCfg*` constants. They are the
MiSTer sysmem layout, re-derived by a test from Quartus's port allocation:

| Port | Width | Command port | Read/write data FIFOs | Word address |
| --- | --- | --- | --- | --- |
| 0 | 128-bit Avalon-MM | 0 | 0 and 1 | byte address / 16 |
| 1 | 64-bit Avalon-MM | 1 | 2 | byte address / 8 |
| 2 | 64-bit Avalon-MM | 2 | 3 | byte address / 8 |

The SDR controller does not follow those inputs live. It uses the layout that
`staticcfg.applycfg` latched when U-Boot enabled the bridges at boot, with the
boot splash loaded. The FES splash drives the same constants. A boot bitstream
without an fpga2sdram cell latches unusable values: the designated kit then
accepted no command at all. The SDR registers `CPORTWIDTH` through `PORTCFG`
mirror the loaded core's `cfg_*` inputs, not the latched layout.

Traffic follows Avalon-MM: a command holds until waitrequest is low, a burst is
1 through `FesApplicationHpsDdrMaxBurst` (128) beats, byte enables select the
bytes written, and read data returns in order with readdatavalid. While
execution reset is held the core issues no new command; a burst the controller
has already accepted completes.

Every programming contains the FPGA ports. The runtime releases `FPGAPORTRST`
only after identity proves this capability and the SDR mirror registers equal
the constants. Every other package keeps the ports in reset: a core without the
cell does not drive its command inputs, and its unconnected `cfg_*` inputs read
as one.

## Audio

`fes.audio.pcm-s16-stereo-48k` 1.0 is required when present and absent for silent
applications and simple computers. It leaves the owning ABI version and existing
capabilities unchanged: older runtimes reject its required interface before
programming; silent packages remain usable. On `fes.simple-computer` it uses
capability bit 4. Declared and observed audio capability must agree, just like
input and media. There is no new GP opcode and no audio data upload or streaming
API.

Applications produce two signed 16-bit two's-complement samples at 48,000 stereo
frames per second. The shared RTL latches the pair atomically in its audio-clock
domain. The board transport is standard I2S: left while LRCLK is low, right
while high, MSB first, a one-bit delay after each LRCLK transition, and 32-bit
channel slots containing 16 sample bits followed by zero padding. Data changes
on the falling BCLK edge and is sampled on the rising edge. BCLK is 3.072 MHz;
the DE10-Nano implementation supplies 12.288 MHz MCLK (256 times the sample rate).
Sample ports are numeric values; their contract has no memory byte order.

Execution Hold, initial reset and loss of a valid audio clock require silence.
With a running audio clock, Hold outputs zero samples while clocks continue;
transition to silence completes by the next stereo frame boundary after the
synchronized hold is observed. Release can start samples only after normal
identity, interface, media readiness and transmitter setup. Stop holds the core
and disables audio transmission before reprogramming. This interface defines
neither a mixer, volume API, alternate rate nor persistence.

Runtime owns ADV7513 setup and audio packet enable/disable. Shared RTL owns the
serializer and clock-domain handling; the application owns sample synthesis.
Audio settings must be explicit on each launch, including disabling packets for
silent applications and restoring the intended policy for legacy cores.

The shared DE10-Nano board description records I2S data T13, LRCLK T11, MCLK
U11 and SCLK T12 at 3.3-V LVTTL, matching the pinned
[Template_MiSTer board assignments](https://github.com/MiSTer-devel/Template_MiSTer/blob/3ea1134cf05d62c2b1db30362277a823d739ced2/sys/sys.tcl).
Transmitter implementation follows the
[ADV7513 Programming Guide](https://www.analog.com/media/en/technical-documentation/user-guides/ADV7513_Programming_Guide.pdf),
sections 4.4.1–4.4.4. Register recipes remain runtime-owned.

## Evidence and ownership

[Golden exchanges](../testdata/fes-application-v1/exchanges.json) describe two
independent synthetic sessions: video-only and gamepad+video+blob. They are
never-deployed wire examples, not RBFs. Tests check framing, identities, errors
and lifecycle. Existing generic emitters generate C++14, Go and Verilog.
Consumers own their implementations and focused tests; FES selects reviewed
component revisions before integration or exact-artifact hardware acceptance.

[Controller exchanges](../testdata/fes-application-v1/controllers.json) add exact
wire and post-ack state vectors for port isolation, keypad masks, invalid
requests and Hold clearing. They are also synthetic, never-deployed fixtures.

## Menu display 1.0

`fes.video.menu-display` 1.0 is application capability bit 9 (`0x200`). A
menu firmware declares it required alongside fixed 720p video and HPS DDR.
It is idle display firmware, not a playable system. ABI and transport stay
1.0; compatibility is determined by the required interface, not the name.

The fixed layout is two 4 MiB slots at offsets 0 and `0x00400000` within the
shared HPS DDR window. A frame is 1280×720 XRGB8888, stride 5120, exactly
3,686,400 bytes. Little-endian pixel bytes are B,G,R,unused. A client never
supplies a physical address. Runtime verifies the geometry, selects layout
1 while disabled/drained, and owns copying and slot reuse.

| Opcode | Index / argument | Reply and state |
| --- | --- | --- |
| MenuInfo 18 | Argument 0; indices below | Read immutable geometry or coherent status |
| MenuConfigure 19 | Index 0, argument 1 | Configure both fixed slots while disabled/drained; otherwise error 4 |
| MenuControl 20 | Index 0, argument 0 | Stop submissions, disable scanout and ACK only after reads drain |
| MenuControl 20 | Index 0, argument 1 | Enable only when configured, execution released and nonfaulted |
| MenuSubmit 21 | Index 0 low sequence, then index 1 high sequence | Stage one ordered 32-bit sequence |
| MenuSubmit 21 | Index 2, argument slot 0 or 1 | Accept one pending switch; ACK does not mean displayed |

MenuInfo indices: 0 width, 1 height, 2 stride, 3/4 frame bytes low/high,
5/6 slot bytes low/high, 7 format (1=XRGB8888), 8 slot count, 9 state,
10/11 displayed sequence low/high, 12/13 underflows low/high. Each mutable
low-word read snapshots its high word; a high read without its low returns
error 4 and a successful high read consumes the snapshot. State bits are
configured=1, enabled=2, pending=4, quiesced=8, faulted=16.

Reset leaves execution held, no configuration, disabled scanout, drained
reads and sequence 0. Runtime establishes identity/build/layout, releases
DDR through the existing admission path, zeros both frame regions,
configures, releases execution and enables the safe black initial slot 0.
Direct execution hold while not quiesced returns error 4. Quiesce completes
before an execution hold can hide responses needed by the reader.

Submit requires enabled/nonfaulted scanout, no pending switch, ordered
low/high/commit fields, and a nonzero sequence strictly greater than the
last accepted sequence. Sequences never wrap; exhausted sessions require
reactivation. Invalid opcode/index/argument/state use existing errors
1/2/3/4 and do not change live slot or configuration. Invalid requests do
not discard valid staged fields. Successful commit clears staging; quiesce
cancels staging and any pending switch while draining outstanding reads.

The displayed-sequence change at a frame boundary releases the previous
slot. Runtime must wait for that change before reusing it; an acceptance
ACK is insufficient. Underflow pixels are black and the counter is readable.
Unexpected hold/fault fails closed until reprogramming. These definitions
and `testdata/menu-display-v1/exchanges.json` establish the wire contract;
consumer support and exact-artifact hardware acceptance remain separate.

## Menu blitter 1.1

`fes.video.menu-blitter` 1.1 is application capability bit 10 (`0x400`). A
menu firmware that declares it also declares the menu display, fixed video and
HPS DDR. The blitter draws a frame into a menu slot from a command list, so
the CPU never writes pixels; the display then presents that slot as before.

The window holds, at fixed offsets: the two slots, the list region at
`0x00800000` (1 MiB, 32768 commands of 32 bytes) and the texture heap at
`0x01000000` (64 MiB). The client writes lists and textures; the runtime makes
them visible to the fabric before a run. Textures are B,G,R,A bytes with
straight alpha; coverage is one byte a pixel.

A command is four little-endian 64-bit words:

| Word | Bits | Field |
| --- | --- | --- |
| 0 | 7:0 | op |
| 0 | 63:32 | colour `0xAARRGGBB` |
| 1 | 15:0, 31:16, 47:32, 63:48 | destination x, y, w, h, clipped to the frame |
| 2 | 31:0 | source window offset of the first pixel: 4-byte aligned for a texture, any byte for coverage |
| 2 | 47:32 | source stride in bytes: 4-byte aligned and at least 4·w for a texture, at least w for coverage |

Every other bit is zero. Ops: 0 END stops the run; 1 FILL replaces with the
colour; 2 FILL_BLEND draws the colour source-over; 3 COPY replaces with the
texture; 4 BLEND draws the texture source-over; 5 EXPAND draws the colour
source-over with its alpha A scaled by the coverage byte m to `A·m / 255`,
using integer division. END has no colour, rectangle or source, so those bits
are reserved too and an END is all zero. Fills ignore word 2, and copies and
blends ignore the colour. Source-over is `(s·a + d·(255−a)) / 255` per
channel with integer division, keeping the destination at a=0 and taking the
source at a=255, byte for byte as tenfoot's software raster. Every pixel the
blitter writes has its unused byte 0. Minor 1 adds EXPAND; a 1.0 blitter
faults it with code 2.

| Opcode | Index / argument | Reply and state |
| --- | --- | --- |
| MenuBlit 22 | Index 0, first command 0..32767 | Stage the list start |
| MenuBlit 22 | Index 1, command count | Stage the count; first + count must stay within the region |
| MenuBlit 22 | Index 2, argument slot 0 or 1 | Start the run; ACK means started, not finished |
| MenuBlit 22 | Index 3, argument 0 | State: busy=1, faulted=2, fault code in bits 8–10 |
| MenuBlit 22 | Index 4, argument 0 | Completed run count, 16 bits, wrapping |

Staging follows MenuSubmit: indices 0, 1, 2 in order, only while the menu is
enabled and the blitter is idle and unfaulted, otherwise error 4. An invalid
index, argument or state request keeps staged fields; a run or a quiesce
clears them. Commands run in list order, and a command reads what the
commands before it wrote. A run finishes at its count or at END; once every
write it issued has reached the SDRAM controller, the completed count
advances and busy clears.

A command whose rectangle is empty or leaves the frame, whose source leaves
the heap, whose op is unknown or whose reserved bits are set faults the
blitter with code 3, 4, 2 or 5; a list outside the region faults with code 1.
The faulting command writes nothing, and the blitter writes nothing outside
the target slot's rectangles. A fault holds until execution reset. Quiesce
stops a run at the next row without counting it and ACKs once the blitter's
ports drain. A quiesce during a run's last row or at its END stops nothing:
every write was issued, so the run finishes and counts.
The blitter never chooses slots: the runtime runs into the slot scanout is
not showing, waits for completion, then submits it.

These definitions and `testdata/menu-blitter-v1/exchanges.json` establish the
wire contract; consumer support and exact-artifact hardware acceptance remain
separate.

## Menu audio

An idle menu firmware that declares both `fes.video.menu-display` and
`fes.audio.pcm-s16-stereo-48k` (existing capability bit 4, `0x10`) accepts
`MenuAudio` (opcode 23) to feed a 2048-frame signed 16-bit stereo 48 kHz PCM
FIFO for short UI sound effects.

| Opcode | Index / argument | Reply and state |
| --- | --- | --- |
| MenuAudio 23 | Index 0, argument 0 | Info probe; always returns magic `0x4d41` even while disabled |
| MenuAudio 23 | Index 1, argument 0 | Clear FIFO and staged left sample; returns `0` |
| MenuAudio 23 | Index 2, signed 16-bit sample | Push mono frame `{sample, sample}`; returns `0` |
| MenuAudio 23 | Index 3, signed 16-bit left | Stage left sample for the next stereo push; returns `0` |
| MenuAudio 23 | Index 4, signed 16-bit right | Push stereo frame `{staged_left, right}`; returns `0` |
| MenuAudio 23 | Index 5, argument 0 | Commit buffered burst and start draining at 48 kHz; returns `0` |

Indices 1–5 require an enabled, non-quiesced, non-faulted menu; otherwise they
reject with error 4 (`INVALID_STATE`). The FIFO stays silent and holds all
buffered frames between `Clear` (1) and `Commit` (5), so stereo uploads cannot
underrun during slow GP bursts. Quiesce, disable, or reset clears the FIFO and
staged left sample and holds the I2S output silent. Unknown opcodes (when audio
is absent), indices outside 0–5, and nonzero arguments on indices 0, 1, or 5
reject with existing errors 1/2/3 respectively.
