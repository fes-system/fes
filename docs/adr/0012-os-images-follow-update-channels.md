# 0012. OS Images Follow Update Channels

- **Status:** Accepted
- **Date:** 2026-12-15
- **Links:** [ADR 0009](0009-release-channels-and-cadence.md), [ADR 0010](0010-signing-key-hierarchy.md), [Appliance releases](../appliance-releases.md#publish-to-an-update-channel), [Dual-boot chainloader](../../platform/embedded/dualboot/README.md)

## Context

Kits follow their update channel for cores and, on Linux, for kit software. The base OS image does not: Linux images reach a kit only through `fes-update` from an operator machine, and FesOS images only through `deploy.py`. Both OSes already apply an image safely: the Linux bootstrap trial-boots a staged release under a watchdog and falls back to known-good, previous, then factory; the DE25 selector trial-boots `FES/UPLOAD.BIN` and rolls back to `FES/UPLOAD.BAK`. Catalog v2 has had an unused `os_images` list since it was designed, but every kit decodes the index strictly, so new fields on those entries would make every kit already deployed refuse the whole index.

ADR 0009 gives base OS images no nightly. Deano asked on 2026-12-15 for channel-based updates of the images built from main, for Linux and FesOS.

## Decision

- Each channel's `os_images` lists images per platform, named `<board>.<os>`: `de10-nano.linux`, `de25-nano.linux`, `de25-nano.fesos`.
- An entry's URL names an `fes.os-image` descriptor blob, not the image. The descriptor carries the payload (kind, URL, SHA-256, size), what must already be on the card (`requires`: Linux bootstrap ABI and kernel; FesOS dual-boot selector ABI) and, for Linux, the release manifest and the image's software base record. Its `format_version` is `major.minor`; a reader ignores optional fields of a higher minor and passes over an unknown major. The index schema does not change.
- Nightly lists an image built from main once it has trial-booted, confirmed and passed kit smoke on a kit of that board. Stable lists an exact nightly image when Deano promotes it. This replaces ADR 0009's base OS image row; the experimental channel is unchanged.
- A kit applies an image only through its OS's existing trial path. It downloads in the background and applies after 15 minutes with no use and no game running, or when the user chooses Restart to update (Deano, 2026-12-15).
- An update never goes backwards on its own (2026-12-27). A card's factory image and factory software record when their source was committed. An image or software release published before that is not offered, and a software bundle whose own source is not newer is refused after download. A card that does not record the time waits for a person.
- Each OS updates only its own image. U-Boot, the Linux bootstrap and kernel, and the DE25 selector are never channel updates.

## Consequences

- Channels can list images before kits read them: older kits accept the index and ignore `os_images`.
- The kit planners (Linux in Tenfoot through the kit host, FesOS in its own build), the farm's image publishing step and kit acceptance of the round trip are follow-up work.
- A change to what a descriptor must carry is a format minor (optional fields) or major (kits pass the entry over until they update by another route).
