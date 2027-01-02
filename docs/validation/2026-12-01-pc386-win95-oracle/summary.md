# pc386: Windows 95 OSR2.5 on the oracle at the 486 level, 1 December 2026

Step 1 of [#2548](https://github.com/DeanoC/fes/issues/2548), Windows 95 on
the DE25 486SX (tracker [#1962](https://github.com/DeanoC/fes/issues/1962)).
It builds an installed Windows 95 drive and boots it on pc386's machine with
the Bochs oracle as the CPU at level 4 (the 486). It changes no RTL.

**Result.**
- **Windows 95 reaches the desktop on the oracle.** The oracle boots
  Windows 95's own MS-DOS 7.1 from the drive to `C:\>` at 4.45 simulated
  seconds, and the bench types `win` at 5.4 s. The desktop is on screen at
  11.0 s, 5.6 s after `win`. Its icons and taskbar settle by 13.5 s, and
  every frame from 13.5 s to the 30 s limit is the same idle desktop, with
  no dialog or error box.
- **pc386's machine is enough for Windows 95 with a Bochs CPU.** It got there
  with the Bochs BIOS, the LGPL VGABios, standard VGA (640×480, 16 colours),
  the ATA disk and the PS/2 mouse. There were no CPU resets and no panics,
  and the bench recorded no failures.
- **Windows 95 updates its configuration on every boot from this drive.**
  After `win` it prints "Please wait while Setup updates your configuration
  files", then continues. The bench never writes the drive back, so each run
  starts from the drive as QEMU's SETUP left it. That pass is in the 5.6 s
  above.
- **The drive is commercial and stays on scratch.** The repository holds only
  its SHA-256, its manifest entry, the recipe
  ([`pc386-windows-corpus.md`, "Windows 95"](../../../sources/misteross/docs/pc386-windows-corpus.md#windows-95))
  and this record. No Windows bytes, frames or files are committed.

## The drive

`win95-osr2`, SHA-256
`4365ef010f2a13e1f4f4fbf73eb50f8ff96904b9b47849364c95c0231a835c55`,
134,184,960 bytes (260/16/63). It holds Windows 95 OSR2.5 (4.00.950 C), a
compact install from the user-supplied OEM CD, using about 77 MB with 56 MB
free. MSDOS.SYS has `BootGUI=0` and `Logo=0`. It was installed in QEMU 10.0.13
(`-M isapc -cpu 486 -m 16`, ISA only), following the recipe on the corpus
page.

Two things in the install differ from the WfW drive's recipe:
- SETUP's own space check asks for 146.3 MB, more than the 128 MiB disk;
  `/id` skips it, and the install fits with room to spare.
- From the first restart, QEMU needs `-icount shift=5`. Without it, Windows 95
  stops at "While initializing device IOS: Windows protection error". That is
  Windows 95's timing-loop fault on fast host CPUs. It is not a pc386
  question: pc386 runs at a 486's speed.

The manifest entry is `[drives.win95-osr2]` in
[`game-drives.toml`](https://github.com/fes-system/fes-pc/blob/main/cores/fes-pc386/sim/game-drives.toml),
with one title, `win95`, launched with `win|`. It was imported into a private
store with `build_pc386_game_drive.py --import`.

## The run

At main `81e7a63aa` on chip-30x0-ai-dev, in the background under `nice`, with
`FES_PC386_DRIVES` set to the private store:

```sh
python3 scripts/sim_fes_pc386.py --suite game --game win95 --drive win95-osr2 \
  --cpu oracle --cpu-level 4 --frame-every 0.5 --download
```

It took 76 minutes of wall time for 30 simulated seconds (693.8M steps).
[`report.json`](report.json) is the bench's report, trimmed: the screen text
and the frame paths are removed, and the BIOS debug lines are kept as counts.
The suite's own verdict is `PASS game`, which says only that the launch made
progress. The desktop was judged from the frames, which stay on scratch:
- from 11.0 s, 92% of the frame is the desktop's teal;
- from 13.5 s, every frame matches the 30 s frame to within 0.1% of sampled
  pixels.

| Time (simulated) | Screen |
| ---: | --- |
| 4.45 s | `C:\>` (MS-DOS 7.1, no logo) |
| 5.4 s | `win` typed |
| 5.4–11.0 s | Setup's configuration-file update, then Windows' load |
| 11.0 s | the desktop |
| 13.5–30 s | the idle desktop, with its icons and taskbar |

What the BIOS logged ([`report.json`](report.json), `debug_counts`):
- one `IDE time out` during POST: the BIOS waiting on the absent slave after
  the reset, as in every pc386 boot
  ([M1 record](../2026-10-26-pc386-m1-freedos-boot/summary.md));
- APM (`INT 15h AX=5300h`) is not supported, so Windows 95 runs without power
  management;
- `AX=F963h` is a vendor probe with no answer;
- 16 `EISA BIOS not present` lines, from Windows 95's bus enumeration.

None of them stopped the boot.

## What this does not cover

- **The RTL.** Here the whole run is on Bochs. Step 2 of #2548 runs it on
  the RTL at `I486 = 1`, from reset:
  [2026-12-02 Windows 95 RTL record](../2026-12-02-pc386-win95-rtl/summary.md).
- **The kit.** Step 3 runs it on Kit D25 with the `486sx` package.
- **Sound.** QEMU's SETUP saw no sound card, so the drive has no Sound Blaster
  driver. Adding pc386's SB 2.0 and OPL2 through Add New Hardware is left for
  the kit step.
- **The 32-bit disk driver.** This run does not show whether `ESDI_506.PDR`
  took the ATA disk or Windows fell back to MS-DOS compatibility mode. The
  bench does not write the drive back, so `BOOTLOG.TXT` is lost. A kit run, or
  a bench run that keeps the delta, can read it.
