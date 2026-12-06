# DE25 pc386 VBE on Kit D25 (#2217, PR #2599), 3 December 2026

Verdict: **PASS for the named packages only.** Both the banked window (4F05h) and the linear framebuffer
worked on hardware through Fractint and Duke Nukem 3D. This run does not qualify reviewed PR head
`f9b66ca5`.

## What ran

| Item | Value |
| --- | --- |
| Packages, sealed and admitted at `df9197d7` | `fes.pc386-486sx` `3a7b8d8d…` (sha256 `4494b363…`, admitted `4af483d1…`); `fes.pc386-486dx` `67082a14…` (sha256 `e3b9854c…`, admitted `b7317d75…`) |
| Kit | Kit D25 (`de25-j8g`, TRWU8J8G), claimed and released through its ledger |
| Runner | `scripts/powerboat/hil-de25-core.sh` at `df9197d7` plus the operator hold in [kit/hil-vbe.diff](kit/hil-vbe.diff) |
| Hold | [kit/vbe_hold.py](kit/vbe_hold.py), run per package by [kit/vbe-hold.sh](kit/vbe-hold.sh) after the package smoke |
| Drive | `vbe` game drive `fa02bcf6…` (260/16/63), built by `build_pc386_game_drive.py` at `ff5bd6a0` |

The packages and runner are from `df9197d7`. Reviewed head `f9b66ca5` also includes the later compiled pc386
inputs from #2592: `pc386_at_core.sv` changed and `pc386_dma2_registers.sv` moved into the core source closure.
Those inputs were not in the sealed packages tested here, so run-12 remains hardware evidence for the named
`df9197d7` artifacts only. Exact-head package acceptance remains pending a package build and Kit D25 run from
`f9b66ca5`.

## Results (run-12)

Each package's normal smoke passed first: FreeDOS, its save and relaunch, and Doom E1M1 on both, and the
Quake timedemo (12.4 fps) on the 486DX.
Then the hold, from FreeDOS on the vbe drive:

| Check | 486SX | 486DX |
| --- | --- | --- |
| Fractint `video=sf6`: Mandelbrot drawn and still | 12.5 s, 64% colourful | 12.4 s, 64% colourful |
| Tab status screen (text mode) | `Video: 800x600x256 SuperVGA/VESA Autodetect` | same |
| Esc back to graphics, picture restored through the banked window | delta 0.0 | delta 0.0 |
| Esc, Esc, `Exit from Fractint (y/n)?`, y | `C:\>` | `C:\>` |
| Duke Nukem 3D (VESA 2.0 at 640×480): 8 grabs over ~58 s | 7 of 8 above 15% colourful, 5 of 7 deltas above 0.01, no VESA error, no DOS prompt | 7 of 8 above 15% colourful, 5 of 7 deltas above 0.01, no VESA error, no DOS prompt |

[results/](results/) has both hold records and the attempt log with the ledger's claim and release lines.
The frames stay on Powerboat under `/data/claude-vbe-seal/run/run-12`. None enter the repository.

Duke drew its loading screen, then its in-game attract demo; the hold's Enter presses open the episode menu over
it. HDMI capture comes through the DE25 scaler at 1080p, so the capture does not show the mode's resolution. The
640×480 comes from the drive's `DUKE3D.CFG` (ScreenMode 1, VESA 2.0). Build stops with an error at the DOS prompt
when it cannot set that mode, and it did not.

## How the run got there

- **Attempt 4**: the runner claimed the kit, then exited with rc 255 when an SSH read of the API token timed out
  during the banner exchange. That was before any install, so the kit was unchanged. The claim was left standing
  because `set -e` exited ahead of the restore path. It was released with a ledger line that says so, and the
  hold's runner copy now retries that read (in `hil-vbe.diff`). `hil-de25-core.sh` itself has the same exposure.
- **Attempts 9 and 10**: Fractint 20.04p17's zip has no `FRACTINT.CFG`, so Fractint stopped at its "missing or
  invalid" notice waiting for a key. The drive now adds the stock `fractint.cfg` from Fractint's own SVN as a
  sidecar (SHA-256 `92878ad3…`; its SF6 line is dotmode 27, 800×600×256). The builder gained `add = true` for
  config files a source lacks.
- **Attempt 11**: Fractint passed every VBE check on both models, but the hold left Fractint wrongly. Esc from
  the picture opens the main menu, where `y` is the Extended Options hotkey. The hold now presses Esc twice and
  waits to read the exit prompt before `y`.
- Attempts 1–3 and 5–8 found the kit in use by others and waited.

Every attempt that claimed the kit ended with the ledger FREE (baseline verified): the runner's restore for
9–12, and the unmutated release line for 4.
