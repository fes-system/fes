# `platform/de25runtime/pc386serial`

Pure-Go implementation of `fes.fabric.pc386-serial` 1.0 (COM1 NS16550A UART over HPS DDR window `0x02580000..0x0258FFFF`), matching `sources/libmister-runtime/src/native/pc386_serial.{hpp,cpp}` and `pc386_serial_service.{hpp,cpp}`.

## Components

- `Window` — lock-free 64-bit ring/control-page protocol view over the 64 KiB DDR region.
- `HayesModem` — pure state machine supporting `ATD[T|P|I]`, `ATA`, `ATH`, `ATO`, `ATZ`, `ATE/Q/V/I`, `ATS0..15`, `AT&F/&C/&D`, `A/`, `+++` guard-time escape, `S0` auto-answer, `RING` cadence, and DTR drop modes.
- `Service` — background TCP bridge connecting `Window` to `HayesModem` (`modem`) or raw TCP (`tcp_client` / `tcp_listen`) over an injectable `Transport` (defaulting to pure stdlib `net`).
