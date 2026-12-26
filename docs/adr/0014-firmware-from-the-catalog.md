# 0014. Firmware and Disks Come From the Catalog

- **Status:** Accepted
- **Date:** 2026-12-18
- **Links:** [First-run flow plan](https://claude.ai/artifact/Qxq1CWtUrjecUFmsATFPgp), [Bundled firmware](../bundled-firmware.md), [ADR 0012](0012-os-images-follow-update-channels.md)

## Context

Kit software ships the free firmware and disks FES may redistribute (Amstrad's Spectrum ROMs, EmuTOS, the PC/XT FreeDOS boot disk) beside the host, staged by `scripts/bundled_firmware.py`. Every kit gets every one of them, whether or not it has the core, and a user cannot remove them. Deano decided on 2026-12-18, for the first-run flow, that the image carries the OS and kit software only: cores and every system file, the free ones included, come from the catalog at first run so a user can choose, swap and remove them. Every kit decodes the catalog index strictly, so a new index field makes a kit that does not know it refuse the whole index.

## Decision

- Catalog v2 gains an optional `firmware` list. Each entry is one object in the bundled-firmware format: a core's named ROM (`kind = "firmware"`, with `rom_id`), a disk for a core (`kind = "disk"`), or a General MIDI SoundFont for a core (`kind = "soundfont"`). Its blob is a plain tar of the object's directory (`manifest.json`, the image and any licence text), so a kit unpacks it into the same layout a bundle ships and reads it with the same checks. The entry repeats the id, kind, name, version, `core_id`, `rom_id` and licence for display; a kit refuses an archive whose manifest disagrees.
- An entry names its core; a core does not list its firmware. One image per core and ROM, one disk per core, and one SoundFont per core, as in a bundle.
- The index writes `firmware` only when it is not empty, so channels publish as before until entries exist.
- Kits install a core's catalog firmware with the core and keep it in their own store on the data partition. Bundled objects stay in kit software until kits on every channel read the catalog's, then go (first-run plan stage 4).
- Free system files people bring themselves stay their own media; catalog firmware is only a default.

## Consequences

- No catalog may list firmware until the kits that follow it run a reader. Publishing the first entries needs Deano's OK.
- FesOS has no catalog store (issue 165) and keeps its bundled files until it does.
- The publisher builds an entry from a staged bundled-firmware directory, so the pinned sources and licence checks in `scripts/bundled_firmware.py` stay the one place an image is vetted.
