# ZX81 family resealed after the HDMI fix, Kit D25, 30 November 2026

Kit acceptance follows the exact package bytes. [#2481](https://github.com/DeanoC/fes/pull/2481)
moved the DE25 HDMI clock to the centre of the data eye and enforces the
ADV7513 Rev. B input timing in the shared `boards/de25nano/scanout/` files.
That changed every DE25 package, including the four ZX81-family models
added by [#2433](https://github.com/DeanoC/fes/pull/2433). Before the fix, one
ZX81 boot frame came out black on Kit D25 (#2453).

This record covers three steps:

1. Reseal the ZX81, ZX80, TS1000 and TS1500 at main `ca42c480`, which has
   both #2481 and #2433.
2. Run the lifecycle smoke and the conformance steps of
   [#2459](https://github.com/DeanoC/fes/pull/2459) on those packages on
   Kit D25 (`de25-j8g`, serial `TRWU8J8G`), at main `13eff0c0`.
3. Count black frames against #2453.

**Result.** All four packages pass the smoke and conformance in one claim:

- The ZX81, TS1000 and TS1500 load a `.p` tape, SAVE a BASIC program to the
  shelf, keep it through Stop, and load and list it after a relaunch.
- The ZX80 loads a `.o` tape selected as the entry's cassette, and loads it
  again after Stop and relaunch.

Every boot screen passes, and the restore is verified. No captured still is
black: 0 of 121.

## Packages

All four were sealed from main `ca42c48070686b4580ff59ee743b0348b3f2417e`.
The seal used main's `scripts/powerboat/de25-seal-auto.sh`, through a
byte-identical copy with SHA-256 `81bda9d5…`
([`kit/zx81fam-seal-hdmi.sh`](kit/zx81fam-seal-hdmi.sh)). The selection was
`de25:fes.zx81`, which builds every model the producer offers, and the
producer held the Quartus Pro lease. Each package's own summary records
`package_timing_admission: true`.

| Model | Package | `.fcore` SHA-256 | BUILD_ID |
| --- | --- | --- | --- |
| `fes.zx81` | `eb2c14361155b1cf…` | `c663984731e56e025dc01a0ad408716341287c13c5103e5320ae07b180e82de9` | `a91e4f357ea89aaf306eb99bc8c8b417` |
| `fes.zx80` | `954cc1ddca27cbd1…` | `7d006b67595ea7fcfd990b7074c6aef55f026619c7bcd6b652b2f56258673f17` | `dc0e82e31ccd85c779eacc8c309994ee` |
| `fes.ts1000` | `507877601e87a654…` | `93806b63b7f2fb9f8f1ed59f7ebc5ed81633e366df226b2ee4823b4308448ef7` | `eedd1a651a880c227f35498a163ac8c9` |
| `fes.ts1500` | `15d45871373f41ee…` | `3174846011c557a13034d2f438e768a696a54e83ff6a5f3e011c4cb2007cfee4` | `9b5b3caf332d31eb68222fe4691b42c5` |

`scripts/de25_seal_plan.py --select auto` at main `db93fd68` and `13eff0c0`,
against `ca42c480`, selects only MENU. So no ZX81-family design identity
moved between the seal and the claims.

**Timing.** The figures below are the worst slack over the corners in each
package's signoff `golden_top.sta.summary`, in ns:

| Clock | ZX81 | ZX80 | TS1000 | TS1500 |
| --- | --- | --- | --- | --- |
| `HDMI_TX_CLK` setup (data outputs) | 0.803 | 0.729 | 0.919 | 0.917 |
| `HDMI_TX_CLK` hold | 6.133 | 6.117 | 6.097 | 6.173 |
| machine clock setup | 1.638 | 1.704 | 1.817 | 2.041 |
| machine clock hold | 0.000 | 0.000 | 0.000 | 0.000 |
| video pixel clock setup | 3.203 | 3.329 | 3.420 | 3.438 |
| `adv7513_config` setup | 16.581 | 17.918 | 16.482 | 18.072 |

## Claims

Each claim used main's `scripts/powerboat/hil-de25-core.sh` at its exact
head, unchanged, on the four packages
([`kit/zx81fam-kit-h3.sh`](kit/zx81fam-kit-h3.sh)). Neither claim changed the
image or rebooted the kit: boot ID `7fe4f294…` and image `a1c51ac3…` are the
same before and after. Each claim activated the exact-head kit software
bundle, then reactivated the baseline bundle `cbf46803…`.

| Claim | Head | Kit D25 IN USE | FREE (baseline verified) | Result |
| --- | --- | --- | --- | --- |
| `H2` | `db93fd68` (#2505) | 16:37:55 EET | 16:46:01 | Smoke PASS for all four; ZX81 conformance PASS. The others had no conformance steps on main yet. 0 black of 43 stills. |
| `H3` | `13eff0c0` (#2459) | 16:53:42 | 17:09:38 | Smoke and conformance PASS for all four; 0 black of 121 stills |

The receipts record `H3`, one per core:

- [`smoke-receipt-zx81.json`](smoke-receipt-zx81.json)
- [`smoke-receipt-zx80.json`](smoke-receipt-zx80.json)
- [`smoke-receipt-ts1000.json`](smoke-receipt-ts1000.json)
- [`smoke-receipt-ts1500.json`](smoke-receipt-ts1500.json)

The ZX81, TS1000 and TS1500 receipts carry 23 checks each, and the ZX80's
carries 22. [`kit/zx81fam-collect.py`](kit/zx81fam-collect.py) collected them
from the claim directory and the seal's build summaries.

An earlier claim, `H1`, at #2459's `79619bd5`, never started. That head's
runner no longer matched the Lander's smoke driver; #2505 fixed the runner.

## Black frames (#2453)

A still is black when its peak luma (ffmpeg `signalstats` YMAX) is 40 or
less. A still that ffmpeg cannot decode in full fails the count instead of
counting as not black.

The MS2109 capture is limited range, so a black frame reads 16, not 0. The
black ZX81 frame of `G2` read exactly 16, which is why the Atari ST
re-acceptance's limit of 7 is not used here: it would pass that frame.
Every still in `H2` and `H3` reads 235 or 255, so no limit between 16 and 235
changes the counts.

| Model | Stills | Black | Boot frames' peak luma |
| --- | --- | --- | --- |
| `fes.zx81` | 31 | 0 | 235, 235 |
| `fes.zx80` | 28 | 0 | 235, 235 |
| `fes.ts1000` | 31 | 0 | 235, 235 |
| `fes.ts1500` | 31 | 0 | 235, 235 |

Before #2481, the second ZX81 boot frame of #2459's claim `G2` was black. After the fix, every
ZX81-family boot frame in `H2` and `H3` has a picture.

## Support matrix

The four DE25 cells move from `builds` to `sealed`, each naming its package
and smoke receipt. `kit-accepted` still needs the ZX81 game corpus with
EightyOne as the reference ([`docs/plans/zx81-game-corpus.md`](../../plans/zx81-game-corpus.md)).
