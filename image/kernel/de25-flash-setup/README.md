# DE25-Nano flash setup

A new DE25-Nano starts from Terasic's factory flash, which loads the FPGA first.
In that mode Linux can't load FPGA cores. FES needs the flash contents that start
the processor first. This setup changes them once, from the SD card. It can also
replace contents that it doesn't know, such as another project's, if the user asks.

Proven on two real boards on 2026-12-24: a new one changed itself from the setup page,
and another started from the second firmware copy with the first one's first block blank.
Replacing unknown contents has run only in tests so far, not on a board.

| Part | Where |
| --- | --- |
| Driver, `/dev/fes-flash-setup` | `fes_flash_setup.c` |
| Block table and manifest | `scripts/de25_flash_table.py` |
| Check, backup, change, setup page, light | `platform/internal/flashsetup` |
| Program | `platform/cmd/fes-flash-setup` |
| Start script | `image/de25-nano/managed-init/S39fes-flash-setup` |
| Input for the image builder | `image/de25-nano/flash_setup.py` |

## Rules

- The driver writes a 4 KiB block only if the data has the SHA-256 of the factory's or
  our contents for that block, or of what the driver itself read there right before it
  first changed the block. It forgets the last kind when it is removed. It erases,
  writes, reads back and compares. It has no other erase, no reset and no restart.
  The first block of a firmware copy may also be left blank.
- The order is: new main image, copy 1, copies 2 to 4. Copy 1's first block is made
  blank first and written last, so after a cut copy 1 is whole or plainly unusable.
  Contents without the factory's FPGA design erase its place at 2 MiB last, when
  nothing on the flash names it any more. The user's copy on the card still has it.
- The installer accepts the known factory contents, read twice, or a change of its own
  that was cut off. That must look as our order of writing leaves it: new blocks, at
  most one damaged one, then old ones. Without a new block it needs the note in
  `FLASH-SETUP.TXT` too. Anything else is unknown,
  and it is replaced only after a yes to exactly that: a yes for a new board doesn't count.
- It saves all 16 MiB on the card and reads them back before the first write: the factory
  contents as `fes/factory-flash.bin`, unknown ones as `fes/flash-<SHA-256>.bin`. A
  copy never replaces a copy of other contents.
- A write that fails three times brings the old contents back. If the flash stops
  answering, nothing more is sent until the next power-on.
- A change that was cut off goes on by itself at the next start. The user allowed it
  before, and finishing is safer than leaving it. Contents that are still whole always
  need a yes, also if a change was cut off before it changed anything. A cut change of
  unknown contents is known by the note in `FLASH-SETUP.TXT` and the copy on the card:
  every block must be from the copy or ours, except one. Without them it is unknown again.
- Nothing is written while a hardware watchdog runs, or if that can't be told: right
  before the first write the program reads the watchdogs' registers through the
  kernel's debug files.
- It never restarts the board. The user must switch the power off and on: a restart
  of Linux does not load the new flash contents.

## Replacing unknown contents

Unknown contents can differ from ours in any block, so the whole flash gets ours. The
order is: our main image and everything above it, copy 1, copies 2 to 4, and last what is
below our main image, where the old main image usually is. If the old contents have
their main image there and need nothing above it, the board can start at every moment, as
with the factory's. If not, a power cut before copy 1 is written can leave a board that
needs its USB cable, and the page says so before the button.

If a write fails for good, the unknown contents are put back, as the factory's are. That
works only until the next restart, because then the driver no longer knows them. After a
restart the change can only go forward: a write that keeps failing then ends as "broken",
and the installer leaves everything as it is.

This needs a board that starts our card. If the flash starts something else, or nothing,
only the USB cable helps.

## The user's side

The page is `http://fes-setup.local/`. It opens before the full check and says "Checking
the board" until the check ends; only then can it have a button. The button works only
for a request from the page itself (same origin, the board's own name or address) with a
token that works once and for 15 minutes. Anyone on the same network can open the page
and press it. Without a network, the user sets `INSTALL = yes` in `FLASH-SETUP.TXT` on
the card, or `REPLACE = yes` for unknown contents. The board writes that file at its first start. The user finds all this in
`image/de25-nano/START-HERE.txt`, which is on the card and in the download's README.

The program answers multicast DNS for that name itself (`name.go`). If a question asks
for a direct answer, it gets one: some Wi-Fi networks don't pass on what a cabled device
sends to everyone, and then a Mac or phone never sees the other kind. Each answer also
says that the name has no IPv6 address, which saves the asker a wait of about two
seconds. The name is announced when the network comes up and when the address changes,
and withdrawn when the page closes. A device that still doesn't find the name needs the
board's address from the router's list, so the instructions keep that way.

The light, marked `HPS_LED`: slow blinking, waiting for the user; fast, writing, do
not switch off; steady, done; three short flashes, a problem. The factory design blinks
the green LED7 beside it about three times a second all the time. That design does not
use HDMI and gives Linux no way to it, so nothing can be shown on the screen before the
change.

## At each start

The start script runs before the normal software and waits for one word from the
program. A few block reads decide:

| Flash | What happens |
| --- | --- |
| Ours | Normal start |
| Ours, but the FPGA still started first | Normal start, and the page says to switch the power off and on |
| Factory, or a change of ours that was cut off | The setup page opens, full check, then the button or the rest of the change; the normal software waits |
| Anything else, processor first | Normal start, and a line in `/run/fes-flash-setup.log`. With `REPLACE = yes` on the card: the setup page, full check, then the change |
| Anything else, FPGA first | The setup page opens, full check, then the button "Replace this flash"; the normal software waits, because it can't load cores |

Unknown contents that start the processor first may work well, so nothing holds such a
board up or asks there. The answer on the card counts once: whatever comes of it, the
start after that is normal again.

The full double read (over a minute) happens only if the quick look suggests the factory
row or the last one, if the card asks for a replacement or says that a change did not
end, and again before any write. If the full check then finds that the board needs no
setup, the page and its name close before the normal software starts. Every other board
goes on after the quick look and opens
nothing. "FPGA first" comes from the main image's first section, `IO` or `HPIO`. The
second row comes from the device tree: U-Boot's start script switches off the FPGA
manager if the FPGA started first (`image/de25-nano/start-script-test/README.md`). So
the same card works before and after the change.

The normal software also starts if the driver does not load, the program is missing,
fails, crashes, or says nothing for 20 seconds. The script then removes the driver.

## Never during a trial start

The first start of an image that came as an update, and of a rollback, is a trial: the
bootstrap starts a watchdog that resets the board after 180 seconds unless the image is
confirmed. The setup would hold back the software that confirms it, and the reset could
come during a write. So the start script goes on without the setup unless
`fogcast/releases/boot.json` has the ID of this very start and says that it is no trial.
A card that starts its own factory image is never a trial.

A board with the factory flash can't confirm an update, because that needs a loaded
core. It falls back to its earlier image, so such a board gets the setup from a new card,
not from an update.

Nothing else starts a watchdog before the setup is done: U-Boot leaves all five off
(`WDT: Not starting` in its output), and the agent's own, for a reboot that hangs, comes
later. One that is left on anyway is fed by the kernel, but the setup still refuses.

## When our flash contents change

The setup knows two contents: Terasic's factory flash and the one target it was built
with. It recognises no older or newer FES contents by name: they are "anything else",
start normally and are written only if the user asks for it on the card. That holds for the contents of today's
FES boards, and for every board that this setup has changed once a later image brings
another target.

So a new target in an image changes only what new boards get, and boards whose user
asks for a replacement. No image updates the others by itself.

## Into an image

`flash_setup.py` checks that the driver is for the image's kernel and allows exactly
the manifest's blocks, and makes a directory. `build.py managed-factory --flash-setup
DIR` puts it into the image. Without that option an image has no part of the setup:
the flash contents are not in this repository.

`--design` is the `build.json` of the FPGA design that the contents were made from.
`bundle.json` keeps its FES commit, and `scripts/de25_sources_archive.py` packs FES at
that commit too. Both refuse a directory that names none.

All FES kernels have the same version name, so Linux would load this driver into any
of them. `Kbuild` therefore puts the build ID of the kernel it builds against (the hash
of `/sys/kernel/notes`) into the driver. That needs the full build tree of the image's
kernel, with its `vmlinux`: `make modules_prepare` alone isn't enough. `scripts/de25_kernel_platform.py`
leaves that tree in its docker volume `fes-de25-owner-kernel-...`. `flash_setup.py`
refuses a driver with another build ID than the image's kernel, or with none, and
records the ID. The start script compares it with the running kernel before it loads
the driver. If they differ, or one can't be read, it
logs the reason and starts normally; a new board then gets no setup page.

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
every write of a small layout. With `FES_FLASH_CONTENTS` it also reads saved contents of
real boards. `test/run.py` builds the driver and runs it with the real program, start
script and image shell in virtual machines, with refusals, unknown contents, wrong read-back, lost
replies, broken parts, a page that must close before the normal start, trial starts, a
running watchdog (the kernel's driver for the board's kind, on plain memory) and cuts of
the machine's power. It needs the kernel's full build tree, the image's `rootfs.tar`,
the factory and new contents as raw 16 MiB files, QEMU, `mkfs.vfat` and mtools.
`tests/test_de25_flash_setup.py` tests the start script and the image input.
