# USB Mass Storage (`usbstorage/`)

Pure-Go USB Mass Storage Bulk-Only Transport (Class `0x08`, SubClass `0x06`,
Protocol `0x50`) and SCSI Transparent Command Set driver over `usb.BusHost`.

- **Supported endpoints:** High-Speed (`512 B` MPS) and Full-Speed (`64 B` MPS)
  Bulk-IN + Bulk-OUT pairs on alternate setting `0`, `512`-byte logical sectors,
  LUN `0`.
- **SCSI commands:** `INQUIRY`, `TEST UNIT READY` (with `UNIT ATTENTION` and
  `NOT READY` retries), `REQUEST SENSE`, `READ CAPACITY (10)`, `READ (10)` and
  `WRITE (10)` (chunked to 16 sectors / 8 KiB per command), and
  `SYNCHRONIZE CACHE (10)` (tolerating `ILLEGAL REQUEST`).
- **Recovery:** Retries transient `usbcontrol.ErrBusy` lease contention; clears
  endpoint halts and reopens pipes on `usb.ErrStall`; issues Bulk-Only Mass
  Storage Reset (`0x21, 0xFF`) on phase errors or malformed CSWs; switches to
  read-only on `DATA PROTECT` (`sense 0x07`).
- **Hotplug lifecycle:** `Manager` exposes up to one FAT32 drive at `/usb0`
  through a bounded 64-sector `block.Cache`. `HandleBusEvent` is non-blocking so
  it is safe inside `usbhub.Hub.Service()`. `Eject` flushes, unmounts, and
  ignores the device until physically detached and re-attached.

## Verification

```sh
GOWORK=off go -C platform/embedded/fesos test -race -count=1 ./usbstorage/...
```
