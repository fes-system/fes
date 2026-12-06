# fes_sdram area band: method, fixed before measurement

Deano, 29 November 2026: re-take the S1 area baseline with the producer's
locked Yosys, set the band from repeated runs with the spread recorded, and
judge changes against it. This file was committed before any of the
measurements it governs.

**Why.** The S1 ceilings are one measurement plus 5%, taken with a different
build of Yosys. With the locked Yosys `d273c1cb`, edits that change no logic
(comment lines) move the mapped LUT count by about 10, as large as that 5%
margin.

**Tool.** The `fes.ramtest` lock's Yosys `d273c1cb`, `synth_intel_alm -family
cyclonev`, the module alone, out of context. The five S1 configurations and
their parameter sets are in `area.json`.

**Spread.** Each source is measured as ten variants: the file with k blank
comment lines inserted before the module header, k = 0..9. This changes only
source line numbers, which is what moved the counts.

**Band.** For each configuration, the ceiling is the largest count over main's
ten variants, plus 5%, rounded up, for LUTs and FFs separately.

**Judging a change.** A change passes a configuration when its median over
the same ten variants is at or under that ceiling, for LUTs and FFs. Growth
fails, shrinkage passes. Every variant's counts are recorded.

## Results (measured after the method above was committed, d7d58e232)

`area_band.py` with Yosys `d273c1cb` (`area-main.json`, `area-pipeline.json`):

| Configuration | Main (all 10 variants) | Ceiling | Pipeline (median) | Result |
| --- | ---: | ---: | ---: | --- |
| DE10, two chips, open-row, BL1 | 693 / 383 | 728 / 403 | 705 / 385 | pass |
| DE10, two chips, open-row, BL4 | 801 / 637 | 842 / 669 | 784 / 639 | pass |
| DE10, two chips, close-page, BL1 | 552 / 279 | 580 / 293 | 568 / 281 | pass |
| DE25, two chips, open-row, BL1 | 645 / 375 | 678 / 394 | 686 / 377 | **fail** (+8 LUTs) |
| One chip, close-page, BL1 | 385 / 241 | 405 / 254 | 391 / 242 | pass |

Counts are LUTs / FFs. On main, all ten line-shift variants gave identical
counts, so the measured spread is zero and the band is main plus 5%.

**The variants do not capture the real spread.** Adding comment lines does
not move Yosys's result, but the source file's path does. The pipeline
source, unchanged, gives 686 LUTs (DE10 open-row BL1) and 695 (DE25 open-row
BL1) when read from its repository path, against 705 and 686 from the
method's temporary copies. Main gives the same counts from both paths. This
is the path dependence of DeanoC/yosys#80. The method above stands as
committed; it is not revised after this failure without Deano.
