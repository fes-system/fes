# DE25 `fes.pcxt-dos` sealed smoke (2026-11-30)

This receipt moves the sealed `fes.pcxt-dos` package under `de25_tier1` in
[support-matrix.json](../../support-matrix.json) to the first PC/XT compile
under the ADV7513 Rev. B HDMI timing of #2481
([seal record](../../../sources/misteross/docs/validation/2026-11-30-de25-pcxt-hdmi-reseal/README.md)).
It replaces the [29 November package](../2026-11-29-de25-pcxt-sealed/summary.md),
whose fit missed the HDMI hold by 0.155 ns.
It ran on Kit D25 (`de25-j8g`, serial `TRWU8J8G`).

| | |
| --- | --- |
| Source | main `3f0965afa5a8b4b8900fcee31f2432c316982d00` |
| Tested head (runner and kit software) | `2601daba3a85bac099914341c36e5619f19a15e8` |
| Build ID | `6f5bb323f5ab59efa3710e34550be9d8` |
| Package ID | `3c9dc0b2fe8dcdada8358e47743c2ec8e15e0535bfa2850c83afe65d33a213d1` |
| `.fcore` SHA-256 | `9bdd51815d305748f2699443b835290ea530320eb6047a7ffa11757da414c32a` |
| `core.rbf` SHA-256 | `64b53ff553b383b28d2d2ab059308d1ba909d425c828aaa0d5726bc0033e4526` |

## Run

`scripts/powerboat/hil-de25-core.sh D25 2509 2601daba… <evidence>` from the
tested head, with `C_CONFORMANCE_TOOL=scripts/de25_conformance.py`. A local
copy of the runner added an operator hold after the conformance, before the
restore (see [HDMI black frames](#hdmi-black-frames)). The
runner took the J8G lease and logged it in the kit ledger at
2026-11-30T17:14:38+02:00. It built kit software at the tested head and
activated it as bundle `40932c61…`. The kit image stayed
`a1c51ac3…` with boot ID `7fe4f294…`.

1. The host was ready and the home screen rendered.
2. The package installed and launched with its uploaded firmware selected.
   The session came up active with `fes.pcxt-dos` and the keyboard attached.
3. Two core frames show GLaBIOS's POST (640 KB, 8088, CGA, one floppy) and
   FreeDOS loading from the library disk
   ([frame](frames/smoke-cold-boot.png)). The 1080p output was stable across
   both frames.
4. The FreeDOS conformance steps ran in the same session and all 7 passed.
5. Stop returned the kit to idle and the home screen.

## HDMI black frames

#2453 was black frames on the HDMI output. During the hold, the driver took
62 grabs and two 60 s captures (MS2109, 960×540, 30 fps). A frame counts
as black if its mean luma is under 4 of 255.

| Capture | Frames | Black |
| --- | --- | --- |
| Runner smoke frames | 4 | 0 |
| Hold grabs (FreeDOS, Paratrooper, Rogue) | 62 | 0 |
| Paratrooper gameplay, 60 s | 1800 | 0 |
| FreeDOS with `DIR` typed every 7 s, 60 s | 1797 | 23 |

All 23 dark frames in the FreeDOS capture fall in eight bursts, one per
`DIR` scroll. They are the guest's blanking, not HDMI dropouts:

- The BIOS's CGA scroll clears the video-enable bit (mode register bit 3) while it
  moves the text, as on a real CGA, to avoid snow.
- The core blanks the picture while that bit is clear
  (`cores/fes-pcxt/expansions/pcxt_display_card.sv`).
- One of the dark frames is blank at the top and drawn at the bottom, so the
  picture changed partway through a frame. An HDMI link dropout loses whole
  frames.
- Paratrooper, which doesn't scroll text, has none in 1800 frames.

So the package shows no HDMI dropout. The 23 frames are expected black
frames the guest asked for, not the #2453 fault.

## Restore

The runner reactivated baseline bundle
`cbf468031a31e6af75f385ced40b03f7d255bdf580c44353fb5518bf9736a1f6` on the
same image and boot. `restore-verification.json` passed 21 of 21 checks
(bundle, image, boot ID, serial, target ID, lease free, runtime idle, native
state unchanged), and the menu rendered
([frame](frames/menu-after-restore.png)). The ledger shows J8G FREE
(baseline verified) at 2026-11-30T17:30:49+02:00.

## What this does not show

- A different compile of this build ID. The fitter does not repeat this
  design's RBF (#2182), so this receipt covers only the SHA-256 above.
- The game corpus, and the board SDRAM at 100 MHz under sustained load
  (#2068).
