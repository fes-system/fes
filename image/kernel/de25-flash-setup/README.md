# DE25-Nano flash setup

A new DE25-Nano starts from Terasic's factory flash, which loads the FPGA first.
In that mode Linux can't load FPGA cores. FES needs the flash contents that start
the processor first. This setup changes them once, from the SD card.

**Not in any image yet.** The flash layout must be chosen first, and the start
from the second firmware copy must be proven on a board. It has never written to
real hardware.

| Part | Where |
| --- | --- |
| Driver, `/dev/fes-flash-setup` | `fes_flash_setup.c` |
| Block table and manifest | `scripts/de25_flash_table.py` |
| Check, backup, change, setup page, light | `platform/internal/flashsetup` |
| Program | `platform/cmd/fes-flash-setup` |

## Rules

- The driver writes a 4 KiB block only if the built-in table lists it and the data
  has the SHA-256 of the factory's or our contents for that block. It erases,
  writes, reads back and compares. It has no other erase, no reset and no restart.
- The installer accepts only the known factory contents, read twice, or a change of
  its own that was cut off. At most one block may be damaged then.
- It saves the factory contents to `fes/factory-flash.bin` on the card and reads
  them back before the first write.
- A write that fails three times brings the old contents back. If the flash stops
  answering, nothing more is sent until the next power-on.
- It never restarts the board. The user must switch the power off and on: a restart
  of Linux does not load the new flash contents.

## The user's side

The page is `http://fes-setup.local/`. The button works only for a request from the
page itself (same origin, the board's own name or address) with a token that works
once and for 15 minutes. Anyone on the same network can open the page and press it.
Without a network, the user sets `INSTALL = yes` in `FLASH-SETUP.TXT` on the card.

The light: slow blinking, waiting for the user; fast, writing, do not switch off;
steady, done; three short flashes, a problem.

`fes-flash-setup` exits with 0 at once if the flash is already ours, so an init script
can run it before the normal software. Otherwise it stays and waits.

## Why the driver calls the firmware itself

In the FES kernel, service buffers are vmalloc addresses, but
`stratix10_svc_async_send()` turns them into a physical address with
`virt_to_phys()`. The firmware would then use the wrong memory. The driver makes the
same calls with a page from the linear map, and holds the service layer's `rsu`
channel, which nothing else in this kernel uses. The firmware runs with its MMU off,
so the driver cleans the cache before each command and drops it after each reply.
Virtual machines have no such caches: only a board can test that part.

## Tests

`go test ./internal/flashsetup` in `platform/` cuts the power at four points inside
every write of a small layout. `test/run.py` builds the driver and runs it with the
real program in virtual machines, with refusals, wrong read-back, lost replies and
cuts of the machine's power. It needs a configured kernel tree, the factory and new
contents as raw 16 MiB files, QEMU, `mkfs.vfat` and mtools.
