# 0016. Unified Native Core ABI (`fes.core` 2.0) and Declarative `.fcore` Format 6 Slots

- **Status:** Accepted (supersedes [ADR 0008](0008-core-type-abi-lock.md) §1's two-ABI split; keeps ADR 0008's additive-within-major, two-majors-supported, and zero-core-id-coupling rules)
- **Date:** 2026-12-24
- **Links:** [ADR 0008](0008-core-type-abi-lock.md), [ADR 0011](0011-mister-ports-as-forks.md), [ADR 0014](0014-firmware-from-the-catalog.md), [`.fcore` schema](../../sources/mister-packages/docs/schema.md), issues [#724](https://github.com/fes-system/fes/issues/724), [#743](https://github.com/fes-system/fes/issues/743)

## Context

`fes.application` 1.0 (tag 3) and `fes.computer` 1.1 (tag 4) speak the same 32-bit GP mailbox framing yet split opcodes and capability bits along a machine-category boundary that FES cores no longer follow:

- Consoles, handhelds, arcade boards, and computers routinely combine cartridges/ROM sets with removable media, battery saves/NVRAM, BIOS files, rotation, non-60 Hz video, and mixed inputs (pointer/spinner, keypad, keyboard, gamepad).
- `fes.computer` 1.1 has already consumed 26 of 32 capability bits, largely for per-machine media names (`apple2-floppy`, `c64-disk`, `zx81-tape`, `pcxt-floppy`, etc.) and machine-specific config layouts (`pc386.machine`, `pcxt.machine`).
- Core media and firmware rules were split across `[rom]`/`[[roms]]`, hardcoded `misterBootROMs` and `misterTypedFiles` tables in `fogcast/mister_boot.go` (whose `FESBOOT1` prefix also pushed 32 MiB GBA ROMs over the 32 MiB stream cap), and the Neo Geo-specific `neogeo_bios` config path and scanner in `catalog/neogeo.go`.
- `fes.mister-shell` 1.x fills its 64-byte MMIO register block at minor 1.10.

Meanwhile, `.fcore` **format 5** is already allocated to `static_expansion` (`persona.rbf` + `[static_expansion]`, domain `FES-CORE-PACKAGE-5\n`).

## Decision

1. **Freeze `fes.application` 1.x and `fes.computer` 1.x.** No new opcodes or capability bits are added to either ABI. One exception, accepted 2026-12-24: capability bit 26 of `fes.computer` 1.1, `fes.machine.model` 1.0, lets one core be every model of a computer family. Its tagged words move to `persist.state` unchanged. Existing sealed packages continue to run under ADR 0008 §3 until rebuilt and migrated. Machine category (`computer | console | handheld | arcade | utility`) belongs strictly in catalog `core_class`, never in a wire ABI name.
2. **Unified native ABI `fes.core` 2.0 (Phase 2).** One composable native mailbox/MMIO ABI replaces both `fes.application` and `fes.computer` using generic OS primitives:
   - Lifecycle and extensible capability words (not capped at 32 bits).
   - Native scanout/capture video with core-driven aspect, rotation, and refresh rate, plus an optional overlay surface (unifying `session-display`, `menu-display`, and `menu-blitter`).
   - Fixed 48 kHz stereo PCM audio.
   - Composable inputs: `gamepad`, `keypad`, `keyboard` (unified HID + event queue), and `pointer` (mouse, spinner, trackball, lightgun).
   - Four generic storage/persistence transports replacing machine-named media interfaces: `rom-load`, `removable`, `block`, and `persist.state` + `rtc.wall-clock`.
3. **Keep `fes.mister-shell` as the MiSTer port bridge (ADR 0011).** Leave `fes.mister-shell` 2.0 deferred until a hardware feature requires MMIO registers beyond `0x3c` (filled at 1.10).
4. **`.fcore` Format 6 (`FES-CORE-PACKAGE-6\n`) declarative slots (Phase 1).** Format 6 keeps the closed two-member archive (`manifest.toml`, `core.rbf`) and adds optional `[media]` (`[[media.slots]]`) and `[firmware]` (`[[firmware.slots]]`) tables shared by both `fes.core` and `fes.mister-shell` (and emitted from `fes/port.toml` / `fes/core.toml`). Format 5 stays exclusively `static_expansion`.
   - `[[media.slots]]` declares `id`, `kind` (`cartridge | disk | floppy | hard_disk | disc | cassette | romset`), `transport` (`rom-load | removable | block | mister-ioctl | mister-sd`), `target_index`, `required`, `hot_swap`, `writable`, optional `extensions`, `min_bytes`, `max_bytes`, optional `format`, and optional string `icon` key. This lets a core declare a cartridge slot alongside a disk or cassette slot (#743).
   - `[[firmware.slots]]` declares `id`, `required`, `delivery` (`rom-link | rom-load | mister-ioctl | mister-neogeo-pack | mister-snes-chip | mister-snes-chip-optional`), optional `when_extensions`, optional `region_keyed`, and `[[firmware.slots.files]]` (`role`, `target_index`, ordered `candidates` with preferred name first, accepted `sizes`). This covers single-file ROMs, extension-gated ROMs (FDS), multi-file folders with fallback names and multiple sizes (Neo Geo), and future region-keyed BIOS sets (#724).
   - `FESBOOT1` boot-ROM overhead (`MaxMisterBootOverheadBytes = 4 MiB`) is budgeted separately from the 32 MiB game stream limit so a 32 MiB GBA ROM plus its BIOS launches cleanly.
5. **Core visual resources stay out of `.fcore`.** Default disk icons, bezels, and background overlays do not live in the sealed `.fcore` archive (which would force reseals and exact-artifact HIL for art edits, duplicate assets across boards, and bloat staging). They belong in a future board-independent companion resource pack (`CoreV2.Resources *BlobRef`, matching `CoreV2.Icon` and [ADR 0014](0014-firmware-from-the-catalog.md)). Format 6 `[[media.slots]]` carries only semantic `kind` and an optional string `icon` key as the lookup hook.

## Rollout

- **Phase 1 (Format 6 + #724 + #743 descriptor foundation):** Format 6 schema/validation/encoding across Go (`corepackage`), C++ (`libmister-runtime`), and Python (`misteross` / `mister_port.py`); FogCast declarative `[firmware.mister]` and `mister-neogeo-pack` resolution; 32 MiB GBA + BIOS overhead fix across FogCast and FesOS; `MediaSlot` supporting `cartridge`, `disc`, and `romset`. Legacy `misterBootROMs`, `misterTypedFiles`, and `neogeo_bios` fallbacks remain only for pre-format-6 sealed packages and are deleted once the pinned port forks migrate.
- **Phase 2 (`fes.core` 2.0):** Wire contract in `mister-packages`, runtime/FesOS/FogCast support, pilot on a multi-media core and `fes.menu`.
- **Phase 3:** Opportunistic migration of native cores under D12, then deletion of `fes.application` 1.x and `fes.computer` 1.x.
