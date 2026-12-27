# BASIC Lab

BASIC Lab starts with a menu. Meet `INPUT` by typing your name, change the
border color with `POKE`, plot a wave with `SIN`, or press **4** to open
[Field Notes 64](../../../../../docs/bundled-firmware.md#field-notes-64).
Each program is a numbered BASIC listing that you can edit.

## Make the disk

Run this from the FES root with Python 3.11 or later. The builder creates
a new 35-track disk. Choose a fresh filename so you keep any saved pages.

```sh
python3 sources/misteross/scripts/c64_basic_media.py --lab basic-lab.d64
```

Open a copy of the disk in drive 8. At `READY.` hold Shift and press
Escape (RUN/STOP). You can also type `LOAD"*",8` and then `RUN`.
Press **Q** to return to BASIC.

## Keep a note

Start the lab on a writable disk and press **4**. At the notebook, press
**1**, type a line and press Return. Press **W**, then **1**. Wait for
`SAVED FES NOTE 1.` before you stop. Open the same disk again, choose
**4** and press **R**, then **1**. Each page holds eight lines of up to
32 characters. To keep a revision, write it to an unused slot from 1 to 8.

Press **DEL** to erase the last character while editing a line. If you see
`FILE EXISTS`, your edits are still on screen. Press **W** again and pick
another slot. **X** cancels the slot choice. **C** clears the page on
screen and **Q** returns to BASIC. When asked to drop unsaved edits,
press **N** to keep editing. Previously saved pages stay on disk.

For a disk that opens directly in the notebook, choose **Your disks**
and **New Field Notes 64 notebook** on a channel with the starter disk.
Each personal copy has its own pages. Stop normally and reopen the same
disk on the same kit to pick up where you left off.

## Try changing a program

At the BASIC prompt, enter one command per line. This short version of
the wave example fits on one screen.

```basic
LOAD"WAVES",8
LIST
RUN
```

Replace line 30 with `30 Y=12+INT(9*SIN(X/2))` and type `RUN` again.
The 9 controls the height. Dividing by 2 packs more waves across the screen.
Save your edit under a new name with `SAVE"MY WAVE",8` on a writable disk.

To build a disk from your own listings, pass one to eight files in the
order you want them on disk. Shift+Escape starts the first one.

```sh
d=sources/misteross/firmware/c64/examples
python3 sources/misteross/scripts/c64_basic_media.py mine.d64 "$d/HELLO.bas" "$d/PALETTE.bas"
```

The listings and builder are copyright 2026 FES contributors and
licensed under [GPL-3.0-or-later](../../../../../LICENSE).
