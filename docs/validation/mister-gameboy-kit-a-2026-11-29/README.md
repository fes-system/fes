# MiSTer Game Boy on DE10 Kit A

The captures and receipts are from runtime, agent, and host revision
`a0a68076b41dd9db88e4cb74fe07d355b2f0c043` and bundle
`5eed886736243f42c4027cd6a1068daa864eee657c57a4688d75c87a41447f1f`.
The package contains the byte-identical upstream Gameboy_20260603 RBF with
SHA-256 `b282728c2bb6f21c49fb39e3cc1c78966a8c1b06fc5ca0ec343eb10e7a4f5bbe`.

- Tenfoot launched the 32 KiB monochrome ROM-only diagnostic. The [HDMI clip](gameboy-video-audio.mp4) shows the picture and carries the stereo tone. The 48 kHz capture measured 439–441 Hz and −33.32 dBFS RMS on both channels.
- The screenshots show [neutral](gameboy-neutral.jpg), [Up, Left, A, and B](gameboy-direction-and-face-buttons.jpg), [Down, Right, Select, and Start](gameboy-direction-and-system-buttons.jpg), and [release](gameboy-buttons-released.jpg). The thresholded release frames matched neutral. [Measurements](capture-measurements.json)
- Stop showed [native MENU](native-menu.jpg). Tenfoot then launched [native FES Pong](native-pong.jpg) under the same lease and bundle. [Game Boy receipt](gameboy-receipt.json), [MENU status](menu-status.json), [Pong receipt](pong-receipt.json)

Kit A returned to the designated baseline image and bundle on the same boot.
The restore check verified idle state, a free lease, and no pending activation.
