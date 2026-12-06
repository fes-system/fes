# DE25 `fes.pcxt-dos` FreeDOS conformance (2026-11-30)

FreeDOS reaches `A:\>` on the sealed package resealed under the ADV7513 Rev. B HDMI timing on Kit D25
(`de25-j8g`, serial `TRWU8J8G`). It takes a typed `md fes`, and the floppy
write is saved and kept. Every `fes.pcxt-dos` step in
[`config/de25-conformance.json`](../../../config/de25-conformance.json)
passed ([receipt](conformance-receipt.json)).

The package is `3c9dc0b2…` (`.fcore` SHA-256
`9bdd51815d305748f2699443b835290ea530320eb6047a7ffa11757da414c32a`), the
one its [smoke receipt](../2026-11-30-de25-pcxt-sealed/smoke-receipt.json)
seals. The steps ran in that smoke's session, at head `2601daba`, through
`scripts/de25_conformance.py`. The runner restored the kit's baseline and
verified it (21/21) afterwards.

| Step | Covers | Result |
| --- | --- | --- |
| `input_attached` | | HID keyboard session attached |
| `freedos_disk_made` | | `shelf-new` made a FreeDOS disk for this package ([frame](frames/f00-freedos_disk_made.png)) |
| `floppy_mounts` | `fes.media.pcxt-floppy` | `insert-library-disk` rc 0, unit ready |
| `freedos_boots` | `fes.keyboard.hid`, `fes.audio.pcm-s16-stereo-48k` | Ctrl+Alt+Del over HID rebooted into FreeDOS (OCR). The warm POST went through FreeDOS to `A:\>` ([OCR input frame](frames/f02-freedos_boots-ocr-input.png), [OCR text](f02-freedos_boots.ocr.txt); [frame at the reset](frames/f02-freedos_boots.png)). The POST beep reached HDMI audio at RMS 4122, against a minimum of 300 |
| `dos_writes` | | `md fes` then Enter; a fresh `A:\>` prompt follows ([frame](frames/f03-dos_writes.png)) |
| `floppy_saves` | `fes.media.pcxt-floppy-write` | `save-disk` rc 0 with the session active |
| `save_kept` | `fes.media.pcxt-floppy-write` | the shelf kept the disk's changes as a new revision |

The `dos_writes` frame shows the GLaBIOS warm-boot banner, the FreeDOS
kernel, FreeCOM 0.86, `A:\>md fes`, and the next `A:\>` with no error. So the
directory write reached the emulated floppy without DOS reporting a fault.

## What this does not show

- That the saved directory is still there after a relaunch. `save_kept`
  checks that the shelf kept a new revision, not its contents.
- The game corpus (`docs/validation/2026-11-07-pcxt-qualification/`), and
  the board SDRAM at 100 MHz under sustained load (#2068).
- `kit-accepted`. That state also needs the corpus, so the cell stays
  `sealed`.
