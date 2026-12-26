# Application I/O

The additive `fes.application` 1.0 ABI uses identity tag 3 and the existing
`fes-gp-v1` programming profile and transport. The authoritative assignments
are generated from mister-packages `packages/abi/fes_application.yaml`.
Existing `fes.simple-game` and `fes.simple-computer` packages retain their
existing requirements, wire identities and startup behavior.

Every admitted application declares required `fes.video.fixed-720p60` 1.0.
It may additionally declare `fes.audio.pcm-s16-stereo-48k`, `fes.gamepad`,
`fes.gamepad.ports`, `fes.keypad.ports`, `fes.media.blob`,
`fes.media.blob-stream` and `fes.memory.hps-ddr` 1.0. Stream requires
blob. Supported operational declarations must be required; optionality for
those interfaces is expressed by omission. Unknown or unsupported-version optional declarations are ignored.
Required unknown interfaces, keyboard and persistence are rejected before
programming.

Identity, ABI and build identity are verified before input or execution
commands. Registered live capability bits must exactly match supported declared
interfaces; an undeclared live media endpoint cannot silently change startup.
Capability bits 0 through 3 are gamepad,
video, blob and stream; bit 4 is stereo PCM audio, bit 5 is controller ports,
bit 6 is keypad ports, and bit 8 is HPS DDR; bit 7 is reserved. Opcodes 1/2/3 are
identity/execution/buttons; 4 through 6 use the existing blob codec and 7 through
12 use the existing stream codec. Opcodes 15 through 17 are reserved. This map is
distinct from the older game ABI's persistence opcodes.

Video-only activation configures HDMI and releases reset without opening input
or sending keyboard/button words. A declared gamepad uses the existing single
generation-bound input worker. Any admitted application media declaration
keeps execution reset-held at activation, including legacy-size blob-only
applications. Media commit succeeds before release; failures never release a
partial transfer. Legacy computer startup is unchanged.

Application endpoints must accept button updates independently of media
staging, including while reset is held. Identity and buttons must not change
the staged payload. HOLD neutralizes buttons and preserves media staging and
committed readiness; explicit stream Abort provides cancellation. The GP
transport serializes each request across input and media workers. It does not
hold a lock across a complete media transaction, so no long transfer blocks an
input delivery deadline. This interleaving contract is mandatory for endpoints
advertising both gamepad and media.

Existing `load_media` admits up to 16 KiB and remains the launch-time
hold-reset primary bind. Protocol-2 `replace_live_media` fills the same
blob mailbox on an active `fes.simple-computer` generation without
Quiesce/hold-reset; `clear_media` ejects readiness so the next empty
`LOAD ""` is `0/0`. Both require package/generation binding. Tape-loader
busy (GP error 4) maps to retryable `busy`. A bitstream that rejects
`MediaEjectIndex` with GP error 2 is cleared with the older control-index
begin of argument 0. GP error 3 on that word is invalid argument: sealed
golden cores reject argument 0 and have no loader-busy sample. Clear waits
until the runtime clock advances across the longest `$0347` copy, treating a
repeated millisecond as the same sample, then a minimum-length begin drops
readiness without a commit. A flat clock or a deadline that cannot cover
that wait returns busy and does not issue the begin. Invalid state on the
earlier attempts is the same
busy. `load_media_stream` retains exact
package/generation binding, observed capacity, bounded snapshots, CRC and
poisoned-mailbox recovery semantics. See [stream media](media-stream.md).
Method names retaining `Computer` are compatibility API names; admission and
verified interfaces determine availability, not a display name or core ID.

Host tests cover admission, tag/capability discovery, no-keyboard startup,
video-only load/Stop/reload without input, media readiness and shared stream
transfer boundaries. No new physical support is claimed. Variable video
timings, keyboard/mouse and persistence layouts are outside this
application ABI slice.

## Logical controller ports

`fes.gamepad.ports` 1.0 supplies exactly two digital ports, numbered 0 and 1,
with the existing eight gamepad bits. It excludes `fes.gamepad` 1.0.
`fes.keypad.ports` 1.0 requires controller ports and adds twelve bits per port:
bits 0–9 are digits 0–9, bit 10 is star and bit 11 is hash. Each interface is
required when present. GP opcode 13 writes a complete digital mask; opcode 14
writes a complete keypad mask. Both use the port as index and acknowledge zero.

The local protocol-2 operation is:

```json
{"protocol":2,"operation":"set_controller","package_id":"<64 lowercase hex>","expected_generation":1,"port":0,"buttons":0,"keypad":0}
```

Every field is required. Masks are bounded to twelve bits each; a
`fes.gamepad.ports` core refuses buttons beyond its eight. The entire
request is validated before its first exchange. A zero keypad is permitted for
digital-only ports; a nonzero keypad requires the declared live interface.
The existing lifecycle busy boundary serializes each snapshot against media,
Stop and replacement. Package and generation must match the active session.
The two GP writes are sequential, not atomic, and partial delivery failure uses
the ordinary one-shot input-fault cleanup. No retry or separate input lifecycle
is introduced. These packages do not open the legacy virtual-gamepad evdev
worker. FogCast owns physical source assignment and sends neutral snapshots on
disconnect/release. The runtime neutralizes both ports before Start and after
holding execution during Stop/replacement. Existing one-gamepad packages retain
their worker and wire commands unchanged, except a MiSTer port: behind
`fes.mister-shell` the same operation carries `fes.gamepad` 1.0 for both ports.
Bits 8 to 11 are X, Y, L and R, and the shell driver sends ports 0 and 1 to the
core as its joysticks 0 and 1. Opposite directions held together are dropped.

A MiSTer port that declares `fes.gamepad.analog` 1.0 (required) also takes
the pad's sticks. The request then carries one more field:

```json
{"protocol":2,"operation":"set_controller","package_id":"<64 lowercase hex>","expected_generation":1,"port":0,"buttons":4112,"keypad":0,"axes":[-32767,0,0,12000]}
```

`axes` is the left stick across and down, then the right stick across and
down, each from -32767 to 32767 with right and down positive. With `axes`,
`buttons` may hold four more bits (12 to 15: L2, R2, L3 and R3) and `keypad`
is zero. A request with `axes` for any other package is
`unsupported_interface` and reaches no hardware; one without `axes` is the
twelve-button snapshot as before and rests both sticks. The shell driver sends
the left stick as user I/O 0x1a and the right as 0x3d, each as signed bytes
and only when it has changed. While the launcher has the display, a snapshot
that holds anything is dropped as for the buttons.

## HPS DDR

`fes.memory.hps-ddr` 1.0 is required when present and has no GP opcode. The
core owns the mister-packages HPS DDR3 window through the fpga2sdram ports and
drives the `FesApplicationHpsDdrCfg*` layout on their `cfg_*` inputs.

Every program leaves `FPGAPORTRST` at 0. After identity proves capability bit
8 and before execution release, the FPGA manager reads `CPORTWIDTH`,
`CPORTWMAP`, `CPORTRMAP`, `RFIFOCMAP`, `WFIFOCMAP`, `CPORTRDWR` and `PORTCFG`,
masks each FPGA field and compares it with the layout. Only an exact match
writes `FPGAPORTRST` `0x3fff`. The first mismatch fails activation as
`core_mismatch`, phase `identity`, naming the register with its observed and
expected values; an MMIO failure or expired deadline is `program_failed`,
phase `programming`. Either leaves the ports in reset and takes the ordinary
one-shot idle recovery. The `hps_ddr.ports` diagnostic (layer `fpga`) records
the observed fields. Packages without the interface never release the ports.

The mirrors show the loaded core's inputs, not the layout the controller
latched. U-Boot's `bridge enable` latches the layout of the core U-Boot
loaded, and the runtime cannot rewrite it. A card whose boot core lacks the
layout refuses every DDR command, for example an old splash kept by a
network update. So before its first program in a boot, the FPGA manager
reads the same mirrors from the still-loaded boot core. It records the
verdict in `/run/mister-runtime-boot-hps-ddr`: `latched` or `absent`. A
runtime restarted in the same boot reuses that record, and any other
content counts as absent. The `hps_ddr.boot` diagnostic reports the
verdict. Without `latched`, the protocol registry omits the interface.
Admission and inspection then report `unsupported_interface`, and port
release refuses before it reads the mirrors.

Host tests cover the boot capture, admission, identity, register order and
failures. The FES kit diagnostic of 2026-09-27 exercised the port release
with DDR traffic. The boot capture has no hardware check yet.

## Shared HDMI audio

`fes.simple-computer` also admits this same required-when-present audio
interface at capability bit 4. Its known live capability bits must match the
manifest exactly; silent simple computers keep audio packets disabled. This
adds no GP command or host PCM stream. SG-1000 hardware audio acceptance is
separate from these runtime software checks.

The required-when-present audio interface adds signed 16-bit stereo samples at
48 kHz. It uses standard I2S with a one-bit delay and 32-bit slots, continuous
3.072 MHz BCLK and 12.288 MHz MCLK. Execution hold emits zero samples by the
next stereo frame after the hold reaches the audio clock domain, retaining
clocks. It requires no additional GP command, host audio stream or mixer.

After verified identity, the runtime disables audio packets before waking or
configuring the ADV7513. It selects I2S0, external 256*Fs MCLK, automatic CTS,
N=6144, PCM channel status and stereo InfoFrame mapping. Only successful link
verification enables audio packets; the core is still held until the ordinary
Start/media-commit release. Setup/link failures never release execution. Stop
powers down the transmitter, then holds the outgoing core; both steps precede
FPGA replacement.
Silent applications explicitly leave audio packets disabled. Legacy launches
restore packet enables and their existing I2S configuration, so launching a
silent application does not suppress subsequent legacy audio.

Register meanings follow the [ADV7513 Programming Guide Rev B](https://www.analog.com/media/en/technical-documentation/user-guides/ADV7513_Programming_Guide.pdf),
sections 4.4.1–4.4.4. The existing 0x4A bit7 is automatic checksum enable;
audio InfoFrame updates use bit5. Software tests cover capability admission,
identity mismatch, silent/audio/legacy transitions, bounded setup failures and
hold/release. Audible HDMI output remains pending exact-artifact kit capture.
