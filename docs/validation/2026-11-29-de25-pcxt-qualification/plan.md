# PC/XT qualification on Kit D25: plan

Tracker [#2329](https://github.com/DeanoC/fes/issues/2329), PC/XT. This plan is
committed before any of these runs. It repeats the DE10 qualification
([7 November](../2026-11-07-pcxt-qualification/summary.md),
[8–10 November reruns](../2026-11-08-pcxt-qualification-reruns/summary.md))
on Kit D25 (`de25-j8g`, serial `TRWU8J8G`), on the sealed DE25 package.

## Package and kit

- **Package.** `fes.pcxt-dos` `0f30e763…`, `.fcore` SHA-256
  `c1c1c5849ac6bf929247abe2e0331ce97ee366e0e8a50dfa0d858df584ac29d6`. Its
  [smoke receipt](../2026-11-29-de25-pcxt-sealed/smoke-receipt.json) and
  [conformance receipt](../2026-11-29-de25-pcxt-conformance/conformance-receipt.json)
  are on the same bytes. No other package's results carry over.
- **Run.** One exact-head `scripts/powerboat/hil-de25-core.sh` run at this
  branch's head claims J8G in the ledger and installs the exact-head kit
  software. It then runs the smoke and conformance. With the session
  stopped, it holds the claim for an operator driver that runs the cases
  below, up to a cap. Afterwards it restores the baseline bundle and
  verifies the restore before it logs J8G FREE. The hold is a local patch
  of that runner and isn't committed.
- **Input and capture.** Keys go through the host's session input as HID
  codes. HDMI and audio come from the kit's MS2109 capture at 1920×1080 and
  48 kHz. Text is read from grabbed frames with tesseract and checked by
  eye.

## Disks

These are the DE10 disks, rebuilt the same way. The COM disk is
`pcxt_acceptance_media.py com` from this head: the bundled FreeDOS 1.4 XT
image plus `FESCOM.COM`. Each game disk is that COM disk plus one game's
files, copied to the root with `mcopy`. The game files come from Deano's
eXoDOS 6.04 zips:

| Key | Title | File on the disk |
| --- | --- | --- |
| `para` | Paratrooper (1982) | `TROOPER.COM` (16 400 B) |
| `cat` | Alley Cat (1984) | `CAT.EXE` (55 067 B), the CGA build |
| `rogue` | Rogue (1983 PC release) | `ROGUE.EXE` (99 584 B) |

Nothing from the games is committed. Their hashes aren't recorded here.
Every launch uses a fresh library entry bound to one disk, with the
package's firmware selected.

## Cases and pass rules

The pass rules are the DE10 record's:

1. **COM/DOS baseline.** `FESCOM` shows `FES COM READY (PRESS K)`, `K`
   gives `FES COM PASS`, and `DIR` lists the disk.
2. **Library Save, Stop, relaunch, readback.** Write `SAVED.TXT`, then
   `save-disk`, Stop and relaunch. `TYPE SAVED.TXT` prints the marker.
3. **Unsaved write, then Stop and relaunch.** Write `UNSAVED.TXT`, with no
   Save, then Stop and relaunch. The result is recorded against the
   documented policy, which is that Stop saves a bound disk.
4. **Ctrl+Alt+Del** at `A:\>`. The machine finishes a warm POST, and DOS
   answers `DIR`. The next library launch cold-boots.
5. **Paratrooper, 2 × 10 minutes.** The turret swings both ways and fires,
   the score rises, and a game over is followed by a new game (space every
   20 s).
6. **Alley Cat, 2 × 10 minutes.** The cat moves and jumps, and a life is
   lost and play resumes. The window objective is **INCONCLUSIVE** unless
   the play enters a window.
7. **Rogue, 2 play runs.** The map draws, and the player moves in all eight
   directions. The stairs objective (level 2) passes only if a run reaches
   it. A run that doesn't find the stairs is **INCONCLUSIVE**, not a fail:
   the dungeon is random and the input is scripted.
8. **Rogue game save and restore across a relaunch.** `Shift+S`, then
   `ROGUE.SAV` and `save-disk`, Stop and relaunch. `ROGUE ROGUE.SAV` prints
   "Welcome back".
9. **Speed and speaker pitch against MAME `ibm5150`.** These are compared
   with the MAME figures in the DE10 record. MAME is not run again.
   - Paratrooper's helicopter speed from a 60 s clip. MAME gave 72.84 and
     72.83 CGA px/s.
   - Paratrooper's main speaker tones. MAME gave 920.63, 1380.82, 329.61
     and 439.98 Hz.
   - Alley Cat's tone bins (2316, 4631, 1158 Hz).

   A pass is within 1% on speed and 5 cents on tone.

## Not in this plan

- **Raw (unbound) insert.** This kit's host flow binds every library
  disk.
- **Repeated relaunch from the TV menu.** The DE25 menu path is
  tenfoot-on-kit work outside this core's qualification.
- **Power loss and cold power cycle.** These need Deano at the kit.
- **The board SDRAM at 100 MHz under sustained load** (#2068). The game
  runs exercise the SDRAM but aren't a stress test.
