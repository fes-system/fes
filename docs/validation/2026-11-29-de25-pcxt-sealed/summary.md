# DE25 `fes.pcxt-dos` sealed smoke (2026-11-29)

This receipt moves `fes.pcxt-dos` under `de25_tier1` in
[support-matrix.json](../../support-matrix.json) from `builds` to `sealed`. The
package is the first compile of the +1.5 ns DQ capture
([seal record](../../../sources/misteross/docs/validation/2026-11-29-de25-pcxt-reseal/README.md)).
It ran on Kit D25 (`de25-j8g`, serial `TRWU8J8G`).

| | |
| --- | --- |
| Source | main `e40c41731512a08fd66264c78bd3123b6be9e942` |
| Tested head (runner and kit software) | `b93780b4939a333dc371456a6a5f5916d46f980d` |
| Build ID | `97e290ca57365fa47249ad66e1978f15` |
| Package ID | `0f30e76382a4ca9c052b75f6d2ff271147e9270b530f1651b34d4aba4c65a8cf` |
| `.fcore` SHA-256 | `c1c1c5849ac6bf929247abe2e0331ce97ee366e0e8a50dfa0d858df584ac29d6` |
| `core.rbf` SHA-256 | `68011c686b1726c41876bde414e579cb6127161ff7c79348f7a3de0d9a5c8893` |

## Run

`scripts/powerboat/hil-de25-core.sh D25 2436 b93780b4… <evidence>` from the
tested head, with `C_CONFORMANCE_TOOL=scripts/de25_conformance.py`. The
runner took the J8G lease and logged it in the kit ledger at
2026-11-29T03:24:05+02:00. It built kit software at the tested head and
activated it as bundle `66661795…`. The kit image stayed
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

## Restore

The runner reactivated baseline bundle
`cbf468031a31e6af75f385ced40b03f7d255bdf580c44353fb5518bf9736a1f6` on the
same image and boot. `restore-verification.json` passed 21 of 21 checks
(bundle, image, boot ID, serial, target ID, lease free, runtime idle, native
state unchanged), and the menu rendered
([frame](frames/menu-after-restore.png)). The ledger shows J8G FREE
(baseline verified) at 2026-11-29T03:28:31+02:00.

## What this does not show

- A different compile of this build ID. The fitter does not repeat this
  design's RBF (#2182), so this receipt covers only the SHA-256 above.
- The game corpus, and the board SDRAM at 100 MHz under sustained load
  (#2068).
