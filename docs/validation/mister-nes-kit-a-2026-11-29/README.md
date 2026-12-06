# MiSTer NES on DE10-Nano Kit A

The November 29 hardware pass used source `b548c0ca5362f65586151f5bf712a959d3ceda89`
and the same unmodified upstream NES_20260823 RBF for the NTSC mapper-0
and NES 2.0 MMC1 diagnostics. The [result](result.json) records the exact
package, ROMs, image and software bundle. [Upstream RBF](https://github.com/MiSTer-devel/NES_MiSTer/blob/9a63821173b6da4d6e95dcbe2e2a322ec8171144/releases/NES_20260823.rbf).

- Tenfoot launched the mapper-0 diagnostic from Library. HDMI showed red,
  green and blue bands and both 48 kHz audio channels carried a 499 Hz tone
  at about −27.2 dBFS. [HDMI clip](nes-video-audio.mp4) · [Launch receipt](diagnostic-receipt.json)
- Production session input lit and cleared the eight button indicators.
  [Neutral](nes-neutral.jpg) · [Up, Left, A and B](nes-buttons-top-held.jpg) ·
  [Down, Right, Select and Start](nes-buttons-bottom-held.jpg) · [Released](nes-buttons-released.jpg)
- Stop returned to [native MENU](native-menu.jpg), then Tenfoot launched
  [native FES Pong](native-pong.jpg) on the same software bundle. [Pong receipt](pong-receipt.json)
- A fresh MMC1 game began without a save. A wrote the test signature
  and Stop persisted all 8 KiB of SRAM before returning to MENU.
  On a fresh Tenfoot launch, B displayed the saved signature before any
  new write. The two Stop records matched byte for byte.
  [Write](sram-written.jpg) · [Load](sram-loaded.jpg) · [SRAM record](sram-record.bin) · [Launch receipt](battery-receipt.json)

The original baseline bundle and image were verified on the same boot, and
Kit A was released idle with no software activation pending.
