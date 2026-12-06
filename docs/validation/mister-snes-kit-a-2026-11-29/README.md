# MiSTer SNES on DE10 Kit A

The initial hardware pass used source `1230c41f84e1507fa05cef1b82bb7cf08978f9de`
and the [same unmodified SNES_20260823 RBF](https://github.com/MiSTer-devel/SNES_MiSTer/blob/93d359e6f23c734ae3928984e88bed1d9b53cbac/releases/SNES_20260823.rbf)
for both 32 KiB NTSC LoROM diagnostics. The [combined result](result.json)
records the exact bundle, image, package and ROM identities.

- Tenfoot launched the plain LoROM. HDMI showed red, green and blue bands.
  Both recorded audio channels carried a 500 Hz tone at about −24.6 dBFS.
  [Video and audio](snes-video-audio.mp4) · [Capture measurements](snes-capture-analysis.json) · [Launch receipt](snes-receipt.json)
- All twelve buttons lit and cleared their own tiles through the session
  controller interface. [Neutral](snes-neutral.jpg) · [Up, Left, A, B, X and L](snes-buttons-top-held.jpg) · [Down, Right, Select, Start, Y and R](snes-buttons-bottom-held.jpg) · [Released](snes-buttons-released.jpg)
- Stop restored [native MENU](native-menu.jpg), then Tenfoot launched
  [native Pong](native-pong.jpg) on the same bundle. [Pong receipt](pong-receipt.json)
- A fresh battery LoROM started without a record. A wrote the four-byte
  signature. After Stop to MENU and a fresh Tenfoot launch, B alone read
  the signature from SRAM. Stop left the complete 8 KiB payload unchanged.
  [Write](sram-written.jpg) · [Load](sram-loaded.jpg) · [Battery record](sram-record.bin) · [Capture measurements](sram-capture-analysis.json) · [SRAM receipt](sram-receipt.json)

Both trials returned Kit A to the baseline image and bundle on the same boot.
The kit was idle and lease-free after restore.
