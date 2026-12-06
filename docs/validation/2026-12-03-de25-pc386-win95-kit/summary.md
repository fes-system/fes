# pc386: Windows 95 OSR2.5 on Kit D25's 486SX, 3 December 2026

Step 3 of [#2548](https://github.com/DeanoC/fes/issues/2548), Windows 95 on
the DE25 486SX (tracker [#1962](https://github.com/DeanoC/fes/issues/1962)).
It boots the `win95-osr2` drive from the
[oracle record](../2026-12-01-pc386-win95-oracle/summary.md) and the
[RTL record](../2026-12-02-pc386-win95-rtl/summary.md) on Kit D25, with the
`fes.pc386@486sx` package sealed from main. It changes no RTL.

**Result.**
- **Windows 95 reaches the desktop on the kit.** From the drive's MS-DOS 7.1
  `C:\>`, `win` runs Setup's per-boot configuration update and loads Windows.
  The teal desktop shows 12.1 s after `win`. Ten seconds later, OCR reads all
  five desktop icon labels (My Computer, Network Neighborhood, Inbox, Recycle
  Bin, The Internet), with the taskbar's Start button and clock.
- **The Start menu works.** Ctrl+Esc opens it. OCR reads "Programs",
  "Settings", "Run" and "Shut Down", and 9.6% of the frame changes. Esc closes
  it, after which the frame is within 0.09% of the desktop before it opened.
- **The package's own smoke passes on the same claim**: FreeDOS, relaunch,
  the protected-mode fixture disk, Doom E1M1 with HDMI audio, and a save read
  back after relaunch.
- **The kit was restored.** The runner put back the baseline bundle and
  MENU, verified all 21 restore checks, and released Kit D25 FREE in its
  ledger.

The kit runs the 486SX at speed, so this takes about a minute, where the RTL
simulation took 7 h 20 min of wall time for 16 simulated seconds.

## The package

The 486SX package already accepted on Kit D25 was no longer on Powerboat, so
this seals a new one from main `1e159339e`, through main's
`scripts/powerboat/de25-seal-auto.sh`, with Quartus Pro 26.3.0 Build 114,
under the Quartus Pro lease and Powerboat's Pro lock
([`kit/claude_w95_seal486sx.sh`](kit/claude_w95_seal486sx.sh)). The seal ran
from 23:59 to 00:19 (+02:00) and exited 0.

| | |
| --- | --- |
| Package | `fes.pc386-486sx`, `4738cf7f7a19bbbef43d37d4d452f5851b5213b1720105dcbd00124e3a86fa1f` |
| `.fcore` SHA-256 | `2d962aa39b8f19c916904b7998afdc2ba55e6a024b4be5fb00f207b27cc0b5b0` |
| Design identity | `03440390c533796c49c729dd1300a88e3430fad4eb4466e1e8537eeb91f03f2c` |
| Record identity | `83636fe5c005bb8bf905108d52670151529f09900c5b53480ac85dafe4be85e9` |
| Toolchain identity | `a4af66ae919d62a4a1f62abb6a402de18f31091d76d1164b324ca111dedfab69` |

Every slack in the signoff `golden_top.sta.summary` is positive. The tightest:

| Check | Clock | Slack (ns) |
| --- | --- | ---: |
| Hold | `fes_machine_pll` outclk0 | +0.001 |
| Hold | video `iopll_0` outclk0 | +0.005 |
| Setup | video `iopll_0` outclk0 | +0.065 |
| Setup | `fes_machine_pll` outclk0 | +0.377 |
| Removal | `adv7513_config` | +0.094 |

## The run

Main's `scripts/powerboat/hil-de25-core.sh`, copied as `hil-w95.sh` with an
operator hold after its smoke loop
([`kit/hil-w95.diff`](kit/hil-w95.diff)); the kit procedure is
[`docs/de25-kit-hil.md`](../../de25-kit-hil.md). The runner claims Kit D25 in
`de25-TRWU8J8G-STATUS.md` and takes both locks itself, installs the kit
software built from `1e159339e`, installs the package, runs the smoke, then
the hold, then restores. [`kit/claude_w95_hil.sh`](kit/claude_w95_hil.sh)
waited for the seal and for the ledger to read FREE before starting it.

The hold ([`kit/w95-hold.sh`](kit/w95-hold.sh) running
[`kit/win95_hold.py`](kit/win95_hold.py)) uses the smoke's own helpers:

1. Checks the drive's size and SHA-256 (`4365ef01…`), imports it with
   `core-hard-disk-install` (the media ID must equal that SHA), makes a pc386
   entry on the claimed package and sets its geometry to 260/16/63.
2. Launches it and checks that the session runs that entry on that package
   on Kit D25's target.
3. Waits for OCR of "Windows 95" and `C:\>`, types `win`, and grabs HDMI until
   at least 35% of the frame is the desktop's teal in two grabs in a row.
4. Waits 10 s and grabs the settled desktop.
5. Sends Ctrl+Esc. It passes if OCR reads the Start menu's items, or if the
   frame changes and Esc puts it back.
6. Stops the session. The runner then stops it again and restores.

| Claim | Ledger | Smoke | Hold | Restore |
| --- | --- | --- | --- | --- |
| run 1 | 00:24:49 to 00:33:12 | pass | fail: the desktop check timed out (below) | pass, FREE |
| run 2 | 04:26:55 to 04:31:21 | pass | **pass** | pass, FREE |

**Run 1.** Windows 95 reached the desktop, about 10 s after `win`, and stayed
on it. The check failed anyway: Kit D25's HDMI capture reads the desktop teal
as RGB 62,203,198, and the hold's band allowed green and blue only up to 200
(it was set from the bench's VGA DAC reading, 85,170,170). The band now allows
up to 240. Tested on run 1's own grabs, the desktop frames read 69–75% teal
and the DOS frames 0.5–0.6%. Run 2 is the same package, kit software and
drive with only that change.

**Run 2** (`win95.json`, frames kept on Powerboat):

| Check | Result |
| --- | --- |
| Drive | `4365ef01…`, imported with that media ID, 260/16/63 |
| `C:\>` | OCR'd 16.0 s after launch |
| Desktop | 12.1 s after `win`, 74.8% teal |
| Settled desktop | 69.1% teal; OCR reads Recycle, Computer, Network, Inbox, Internet |
| Start menu | OCR reads Shut Down, Programs, Settings, Run; frame change 9.64% |
| After Esc | frame within 0.09% of the desktop |
| Session stop | idle |

The grabs show the BIOS's `ata0 master: FES pc386 ATA disk ATA-4 Hard-Disk
(127 MBytes)`, "Starting Windows 95...", `C:\>win`, "Please wait while Setup
updates your configuration files", "Completed updating files, continuing to
load Windows...", then the desktop at 640×480 in the capture's 1920×1080
frame, and the open Start menu with its "Windows 95" banner. In both runs,
Setup's update runs, so each import starts from the drive's pinned bytes
rather than a disk an earlier run wrote to.

No frames are kept here. As the
[corpus page](../../../sources/misteross/docs/pc386-windows-corpus.md#windows-95)
says for this drive, no Windows bytes, frames or files enter the repository.

## What this does not cover

- **Beyond the Start menu.** No program was opened and nothing was saved to
  the disk; the WfW [kit acceptance](../../../sources/misteross/docs/pc386-windows-corpus.md#kit-acceptance)
  goals (a DOS window, a Notepad save read back) have no Windows 95 version
  yet.
- **The follow-ups of step 4**: higher resolutions through VBE
  ([#2217](https://github.com/DeanoC/fes/issues/2217)) and removable media
  ([#1694](https://github.com/DeanoC/fes/issues/1694)).
- **Sound and the 32-bit disk driver**, as in the oracle record: the drive
  has no Sound Blaster driver, and whether `ESDI_506.PDR` took the disk is
  unknown.
