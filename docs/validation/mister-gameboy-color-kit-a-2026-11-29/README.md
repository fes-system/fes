# Game Boy Color on DE10 Kit A

The captures and receipts are from source revision
`c1c6afe75dcc54fee42dacffca993ffdd69897ff`, bundle
`41d21913999d8730bb2f7a596a7ef07cd1f1968c40f72008f7284043c29ff043`.
The Game Boy package contains the byte-identical upstream Gameboy_20260603 RBF
with SHA-256 `b282728c2bb6f21c49fb39e3cc1c78966a8c1b06fc5ca0ec343eb10e7a4f5bbe`.

- Tenfoot launched the original 32 KiB CGB-only diagnostic. HDMI showed red, green, and blue and carried a stereo tone with a peak around 440 Hz. [HDMI clip](color-video-audio.mp4), [measurements](color-capture-analysis.json)
- The button cells responded and cleared on release. [Neutral](color-neutral.jpg), [Up, Left, A, and B](color-buttons-held.jpg), [Down, Right, Select, and Start](color-other-buttons-held.jpg), [released](color-buttons-released.jpg)
- Stop showed [native MENU](native-menu.jpg), then Tenfoot launched [native FES Pong](native-pong.jpg) on the same bundle and lease. [Game Boy Color receipt](cgb-receipt.json), [Pong receipt](pong-receipt.json)
- The monochrome MBC1 diagnostic [wrote a signature](mbc1-save-written.jpg) and Stop published the 8 KiB save. A fresh launch [read the signature with B alone](mbc1-save-loaded.jpg). The record was byte-identical after the second Stop. [MBC1 receipt](mbc1-receipt.json), [battery record](mbc1-record.bin)

Kit A was restored to its designated baseline image and bundle on the same
boot. The restore verified idle, a free lease, and no pending activation.
