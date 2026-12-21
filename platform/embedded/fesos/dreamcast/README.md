# Dreamcast GD-ROM service

The native fabric session owns a single drive for the lifetime of the
Dreamcast core. It supplies tracks checked by the shared
[`ParseGDI`](../../../../sources/FogCast/dreamcast/gdi.go), read-only track
handles and access to the GD-ROM mailbox. The drive reads one sector at a
time. Track offsets allow several tracks to share a file. With an empty tray
the BIOS can still read drive status and request the no-medium sense data.

Call `Poll` serially with elapsed time in 200 MHz ticks and offsets relative
to the mailbox. Each poll services one guest transaction or stages at most
one 32-bit DMA word. The next poll reads status before the consumed
count. Only a count increment advances the read position. A pending
word remains in place. If a PIO request preempted the DMA offer the
drive replies first and retries the same word.
The FesOS track reader shares a 32 KiB read-ahead buffer across the disc.
Only sequential reads can trigger read-ahead. If the read-ahead fails,
the exact requested sector is checked independently. `Progress` takes
a snapshot between polls without touching the mailbox.
A task-file reset or NOP discards a pending word. A mailbox access error
retires the drive because an attempted write may have reached the FPGA.
The session must stop polling before closing its files or releasing the bus.

The drive handles PIO, DMA, the offline modem's boot tests and an empty G2
expansion port. It requires the FPGA's native AICA. PLAY, pause, resume,
repeat and Q subcode use the 75 Hz disc clock. On this HPS boot profile
the [loader](../../../../sources/misteross/boards/de25nano/dreamcast/fes_dreamcast_hps_boot.sv)
owns writes at offsets `0x34` and `0x38` during play, even when GD status
advertises a PCM FIFO. CD audio tracks are silent. FPGA AICA synthesis is
independent of this limitation.

From `platform/embedded/fesos`, run `GOWORK=off go test ./dreamcast` for
host-only protocol tests with synthetic media. They exercise the same
mailbox interface as the [Linux drive](../../../../sources/libmister-runtime/src/native/dreamcast/gdrom_host.h).
