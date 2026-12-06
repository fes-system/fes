# Game Boy MBC1 battery saves on Kit A

The captures are from runtime, agent, and host revision
`af46dab13d78d40a40faa78071bce947547559a4`, bundle
`b8dae0dd010ef722340b4bca499e67488d24f9011b603ebad539841fc94f4cb8`.
The Game Boy package contains the byte-identical upstream Gameboy_20260603 RBF
with SHA-256 `b282728c2bb6f21c49fb39e3cc1c78966a8c1b06fc5ca0ec343eb10e7a4f5bbe`.

1. Tenfoot launched the original 64 KiB monochrome MBC1+RAM+battery diagnostic with 8 KiB RAM. The battery record was absent, and Load showed the [no-save indicator](no-save.jpg).
2. A wrote a four-byte signature in the first and last RAM sectors. The [save indicator](save-written.jpg) filled. Stop returned to [native MENU](native-menu.jpg) and published the [battery record](battery-record.bin).
3. [A fresh Tenfoot launch](relaunch.jpg) showed both indicators clear. B alone filled the [load indicator](save-loaded.jpg), proving the diagnostic read the previous signature without rewriting it. The second Stop left the record byte-identical. The payload SHA-256 is `0bd20011ec575ad83374c646baf38df93955c7eeb005d1116cd24dc06f158578`. [HDMI video and audio after reload](save-loaded.mp4)
4. Tenfoot launched [native FES Pong](native-pong.jpg) on the same bundle and lease. [Game Boy receipt](gameboy-receipt.json) · [MENU status](menu-status.json) · [Pong receipt](pong-receipt.json)

Kit A was restored to the designated baseline image and bundle on the same
boot. The restore check verified idle, a free lease, and no pending activation.
