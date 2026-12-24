# Unified Core I/O (`fes.core` 2.0)

`fes.core` ABI 2.0, live tag 6, implements [ADR 0016](../../../docs/adr/0016-unified-core-abi-and-declarative-slots.md)
Phase 2. [The YAML](../packages/abi/fes_core.yaml) owns all constants, emitted
as `FesCore*` (Go / C++14) and `FES_CORE_*` (C / Verilog) symbols. It supersedes
the split between `fes.application` 1.x (tag 3) and `fes.computer` 1.x (tag 4);
both v1 ABIs remain frozen for existing sealed packages.

Machine category (`computer | console | handheld | arcade | utility`) belongs
in catalog metadata, never in the wire ABI name or in machine-specific
interface IDs. Cores pair `fes.core` 2.0 with `.fcore` **format 6** declarative
`[[media.slots]]` and `[[firmware.slots]]`.

## Capabilities (extensible 64-bit+)

| Interface 1.0 | Capability bit | Word | Meaning |
| --- | --- | --- | --- |
| `fes.video.scanout` | 0 | 0 | Required. Core-driven video scanout geometry, aspect, rotation, and refresh rate (`VideoInfo`). |
| `fes.video.overlay` | 1 | 0 | Host-owned overlay plane (unifies idle menu and in-session display plane). |
| `fes.video.blitter` | 2 | 0 | Command-list blitter targeting overlay slots. Requires `fes.video.overlay`. |
| `fes.memory.hps-ddr` | 3 | 0 | Shared HPS DDR window (DE10 reserved window or DE25 `fes.fabric.de25-hps-window`). |
| `fes.audio.pcm-s16-stereo-48k` | 8 | 0 | Fixed 48 kHz signed 16-bit interleaved stereo PCM output. |
| `fes.audio.host-pcm` | 9 | 0 | Host-pushed PCM FIFO (menu/UI audio). Requires `fes.audio.pcm-s16-stereo-48k`. |
| `fes.input.gamepad` | 12 | 0 | Up to 4 ports of 16-bit digital buttons and optional analog axes. |
| `fes.input.keypad` | 13 | 0 | Up to 4 ports of 16-bit matrix keypads. |
| `fes.input.keyboard` | 14 | 0 | Unified USB HID keyboard (9-row state and/or press/release event queue). |
| `fes.input.pointer` | 15 | 0 | Up to 2 ports of relative mouse/spinner/trackball and/or absolute lightgun/touch. |
| `fes.storage.rom-load` | 16 | 1 | Held-reset-only ROM/cartridge/BIOS media units (`MediaInfo` flag bit 0 set). |
| `fes.storage.removable` | 17 | 1 | Hot-swappable removable media units (`MediaInfo` flag bit 1 set; optional writable flag bit 2). |
| `fes.storage.block` | 18 | 1 | Demand-paged/shared-DDR block storage units (`Block*` opcodes). Requires `fes.memory.hps-ddr`. |
| `fes.persist.state` | 19 | 1 | Durable tagged state words (settings, CMOS, progress). |
| `fes.rtc.wall-clock` | 20 | 1 | Local wall-clock seed staged while execution is held. |

Bits 0..63 are emitted as 64-bit masks in Go/C++/Verilog; the identity response
supports up to 16 capability words (`256` bits) without another major bump.

## Mailbox framing and self-describing identity

Framing is the existing FES GP 32-bit mailbox transport: GPO bit 31 request
toggle, bits 30:24 opcode, bits 23:16 index, bits 15:0 argument; GPI bits 31:24
signature `0xf5`, bit 23 ACK toggle, bit 22 error, bits 15:0 response.

Identity (`opcode 1`) is self-describing:

| Word index | Content |
| --- | --- |
| `0`, `1` | Magic `0x4546`, `0x3153` |
| `2`, `3` | Transport major `1`, minor `0` |
| `4` | ABI tag `6` |
| `5`, `6` | ABI major `2`, minor `0` |
| `7` | Capability word count `N` (`1..16`; `4` in `fes.core` 2.0) |
| `8..15` | 128-bit Build ID, two bytes per word, low byte first |
| `16..16+N-1` | Capability words `0..N-1` (bits `16*k..16*k+15` in word `16+k`) |

Hosts read words `0..15`, validate `1 <= word[7] <= 16`, then read `word[7]`
capability words starting at index `16`. Any capability word beyond the
declared 64-bit set must be zero.

## Error codes

`InvalidOpcode = 1`, `InvalidIndex = 2`, `InvalidArgument = 3`, `InvalidState = 4`.
Requests targeting absent capabilities return `InvalidOpcode`. Rejected commands
acknowledge the toggle and leave state unchanged.

## Opcodes

| Opcode | Name | Index | Argument / Response |
| --- | --- | --- | --- |
| `1` | `Identity` | `0..15+N` | `0`; returns identity word |
| `2` | `Execution` | `0` | `0` hold reset (neutralizes inputs), `1` release |
| `3` | `VideoInfo` | `0..7` | `0`; width, height, aspect_num, aspect_den, rotation (`1:0`), refresh_mhz lo/hi, status flags (`bit0` ready, `bit1` interlaced) |
| `4` | `GamepadButtons` | port `0..3` | 16-bit button mask (`0..7` Up/Down/Left/Right/A/B/Select/Start, `8..15` X/Y/L/R/L2/R2/C/Z) |
| `5` | `GamepadAnalog` | `port*4+axis` | signed 16-bit axis sample |
| `6` | `KeypadState` | port `0..3` | 16-bit keypad mask |
| `7` | `KeyboardHid` | row `0..8` | 16-bit HID row (`fes.computer` layout; row 0 bits `3:0` reserved 0, row 8 bits `15:8` reserved 0) |
| `8` | `KeyboardEvent` | HID usage | `0` release, `1` press; returns status word |
| `9` | `KeyboardStatus` | `0` queue, `1` mode | `0`; mode bit0=HID rows, bit1=event queue |
| `10` | `PointerRelative` | `(port<<4)\|buttons` | signed `dx` low byte, `dy` high byte |
| `11` | `PointerAbsolute` | `port*4+field` | `0` X, `1` Y, `2` commit with button mask |
| `18..21` | `Overlay*` | same as menu/session | `OverlayConfigure` layout `0` fullscreen, `1` alpha-blend; `OverlayControl` `0` quiesce, `1` enable, `2` hide |
| `22` | `BlitControl` | `0..4` | same as `MenuBlit` 1.1 (`END`, `FILL`, `FILL_BLEND`, `COPY`, `BLEND`, `EXPAND`) |
| `23` | `HostAudio` | `0..5` | same as `MenuAudio` (`magic 0x4d41`, depth `2048`) |
| `32` | `MediaInfo` | `unit*8+field` | `0`; fields `0..7`: min lo/hi, max lo/hi, chunk_max (`512`), state, flags, epoch |
| `33` | `MediaBegin` | `unit*4+word` | total lo/hi, crc32 lo/hi |
| `34` | `MediaChunk` | `unit*4+word` | offset lo/hi, length (`1..512`) |
| `35` | `MediaData` | word `0..255` | byte pair, low byte first (odd tail high byte must be `0`) |
| `36` | `MediaCommit` | `unit` | `0`; verifies CRC-32 and transitions unit to `Ready` |
| `37` | `MediaEject` | `unit` | `0`; clears unit back to `Empty` |
| `38..41` | `MediaSnapshot*` | `unit*...` | writable removable snapshot capture (`Freeze`/`Resume`/`Saved`) |
| `48..51` | `Block*` | `unit*...` | shared-DDR block storage lifecycle, commit geometry/CRC, and dirty map |
| `56..59` | `Persist*` | `0..N` | tagged durable words (`Freeze`/`Begin`/`Commit`/`Resume`, max 256 words) |
| `60` | `WallClock` | `0..3` | binary year, month/day, hour/minute, second/weekday (`1980..2099`) |

## Simultaneous cartridge + removable units (#743)

Units `0..7` share the single `Media*` opcode family (`32..37`). Each unit
advertises its exact transport behavior in `MediaInfo` field `6` (`flags`):

- **Bit 0 (`RomLoadOnly`):** requires `fes.storage.rom-load`; `MediaBegin`,
  `MediaChunk`, `MediaData`, `MediaCommit`, and `MediaEject` are admitted **only
  while execution is held** (`InvalidState` while running). Used for cartridges
  and runtime-uploaded firmware.
- **Bit 1 (`HotSwap`):** requires `fes.storage.removable`; `Media*` transfers
  and ejects succeed both while held and while execution is running.
- **Bit 2 (`Writable`):** unit supports `MediaSnapshot*` capture.

A core can therefore expose unit 0 as a held-reset-only `cartridge`
(`rom-load`) alongside unit 1 as a hot-swappable `disk` or `cassette`
(`removable`) with zero ABI conflict. Format 6 packages must assign distinct
`target_index` values across `[[media.slots]]` and `[[firmware.slots]]`
`rom-load` entries.

## Admission rules

- `fes.video.scanout` 1.0 is required.
- `fes.video.overlay` 1.0 requires `fes.fabric.video.display-plane` 1.0 and
  either `fes.fabric.de25-scanout` 1.3 (on `de25-core-v2`) or
  `fes.memory.hps-ddr` 1.0 (on `fes-gp-v1`).
- `fes.video.blitter` 1.0 requires `fes.video.overlay` 1.0.
- `fes.audio.host-pcm` 1.0 requires `fes.audio.pcm-s16-stereo-48k` 1.0.
- `fes.storage.block` 1.0 requires `fes.memory.hps-ddr` 1.0.
- On `de25-core-v2`, `fes.memory.hps-ddr` 1.0 and `fes.fabric.de25-hps-window`
  1.0 must be declared together.
