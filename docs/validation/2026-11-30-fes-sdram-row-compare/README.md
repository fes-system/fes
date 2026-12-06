# fes_sdram: take the open-row compare out of the decision, 30 November 2026

Tracker: [#2451](https://github.com/DeanoC/fes/issues/2451). Follow-up to
the decide/apply pipeline (#2503): with `OPEN_ROW=1` the controller missed
100 MHz on Cyclone V (Quartus 17.0.2 Fmax 82.9 to 86.7 MHz) because the row
lookup (`open_row[q0_bi] == q0_row`) sat inside the decision. Deano chose
this slice next (30 November 2026).

## The change

The branch keeps design 3 of the three measured below. The decision keeps
the one-bit open lookup `open_v[q0_bi]` and replaces the row compare with
a selected register bit, `q0_eq[q0_bi]`. `q0_eq` has one bit per bank.
Every clock, each bit `b` is written with "the next head's row equals bank
`b`'s next open row":

- the next head's row, `q0_row_n`, is q1's row when a column command pops
  q0 and q1 is valid; the client's request row when q0 is popped with q1
  empty or q0 is empty; otherwise q0's own row;
- the next row table, `row_n`, is `open_row` with an ACT's apply clock
  already applied.

Comparing against the next values every clock keeps the bit exact without
special cases for an ACT or a queue move, and the bank address is not on
the compare path. Row hits keep one column command per two clocks.
`OPEN_ROW=0` does not use `q0_eq`, and its logic is proven unchanged (gate
3 below).

The gates below were written for design 1, a single `q0_same` bit reloaded
when q0 loads and forced to 1 on an ACT. They stay as written; the results
section says how each applied to design 3.

## Gates (written before any measurement of the change)

1. **Simulation.** `make -C sources/misteross sim-fes-sdram` passes every
   case. A negative control, a copy of the controller whose `q0_same` is not
   reloaded when q0 takes q1, must fail with a data mismatch, so the bench
   is shown to reach the stale-compare hazard.
2. **Throughput.** Every open-row case's `seq_read`, `seq_write` and
   `random_read` from `sim_fes_sdram` equal main's.
3. **Close-page unchanged.** The two close-page area configurations give the
   same LUT and FF counts as main, read from the same path.
4. **Area.** The committed band and `area_band.py` from
   [the pipeline record](../2026-11-29-fes-sdram-pipeline/area-method.md),
   unchanged. DE25 open-row BL1 is already over its ceiling (accepted by
   Deano on 30 November); a result over the ceiling is reported, not trimmed
   and not re-banded.
5. **Timing (Quartus only).** The S2 RAM tester with `OPEN_ROW=1` (a check
   build, not committed) on Quartus Lite 17.0.2 at 100 MHz, under the
   Quartus lease: non-negative setup and hold at all four corners. This says
   nothing about open-row on nextpnr.
6. **Consumer.** `fes_sdram.v` is in `fes.ramtest`'s source closure, so this
   change moves its `BUILD_ID`. Once #2504 is on main, `make
   build-fes-ramtest-100` reseals it: first-pass over its 8 seeds, passes if
   one seed meets every clock at signoff; if all 8 miss, that is a fail and
   is reported, not re-rolled. The sealed package then needs the byte
   preflight, the full scan with zero errors and HPS DDR ports 0-2 passing on
   Kits A and B.

## Design iterations

The gates above were written for the first design. Three designs were
measured; the branch keeps the third. Every design passed gates 1 and 2.

1. **One registered bit, two compares** (`f0ce56368`). `q0_same` loaded from
   q1 or the client's request, each picking its row out of the table and
   comparing. Quartus check: worst memory setup **−0.627 ns**; every failing
   path ended at `q0_same`, from the tester's request address or `q1_a`
   through the table select and compare. Area: up to +110 LUTs (DE10
   open-row BL4).
2. **One registered bit, one shared compare** (`e1d4569da`). The same with
   one compare on `q1_v ? q1_a : req_addr`. Area only (it adds a select in
   front of the path that failed, so it was not built on Quartus).
3. **One bit per bank** (`a50404701`, kept). Each clock compares the next
   head's row against every bank's next row and registers `q0_eq[NB]`; the
   decision selects `q0_eq[q0_bi]` as it selects `open_v[q0_bi]`. The bank
   address leaves the compare path, and comparing against the next row
   table keeps it exact with no special cases.

The negative controls changed with the design: each now takes the wrong row
for the next head, on a pop from q1 (577 mismatches) and on a fill of the
empty head (21 mismatches over 40000 operations; that case is rare in the
traffic). Both are in `sim_fes_sdram.py`.

## Results (design 3)

| Gate | Result |
| --- | --- |
| 1. Simulation | **pass**: 63 cases before main was merged in, 67 after; both design-3 negative controls (the next head's row, not `q0_same`) caught |
| 2. Throughput | **pass**: all 61 non-checker cases equal main's `seq_read`, `seq_write` and `random_read` |
| 3. Close-page area identical | **fail**, accepted: see below |
| 4. Area band | **fail**, accepted: DE10 open-row BL4 and DE25 open-row BL1 over the ceiling |
| 5. Quartus timing | **pass**: worst memory setup +0.043 ns, hold +0.121 ns |
| 6. Consumer reseal and kits | **pass**: see below |

### Area (LUTs, `area_band.py`, Yosys `d273c1cb`)

| Configuration | Main | Design 1 | Design 2 | Design 3 | Ceiling |
| --- | ---: | ---: | ---: | ---: | ---: |
| DE10, two chips, open-row, BL1 | 705 | 730 | 701 | 721 | 728 |
| DE10, two chips, open-row, BL4 | 784 | 894 | 843 | **850** | 842 |
| DE10, two chips, close-page, BL1 | 568 | 554 | 565 | 558 | 580 |
| DE25, two chips, open-row, BL1 | 686 | 726 | 697 | **774** | 678 |
| One chip, close-page, BL1 | 391 | 391 | 391 | 399 | 405 |

FFs move by at most one in every configuration (design 3 adds the `NB`-bit
vector and drops `q0_same`). All ten line-shift variants agree in every
cell, as on main. Main was re-measured in this session with the same script
and gave the pipeline record's counts. JSON: `area-main.json`,
`area-two-compares.json`, `area-shared-compare.json`,
`area-per-bank-compare.json`.

Gate 3 fails as written: the close-page counts moved (568 to 558, 391 to
399). Yosys proves both close-page configurations sequentially equivalent
to main (`equiv_close.sh`, 423 and 382 `$equiv` cells, all proven:
`equiv-*.txt`), so the logic is unchanged and the counts moved in mapping.
The gate stays failed; the proof says why.

Gate 4: DE10 open-row BL4 is 8 LUTs over and DE25 open-row BL1 is 96 over
(88 more than main). The per-bank compares are what design 3 adds; design
1's single compare missed timing.

**Accepted (Deano, 30 November 2026).** Gates 3 and 4 are accepted as
measured. The gates and the band stay as committed and record these
results as failures; no ceiling moves. The reasons:

- Gate 3: the close-page logic is proven sequentially equivalent to main in
  both close-page configurations, so the moved counts are mapping, not
  logic.
- Gate 4: the per-bank compares are what moves the row compare out of the
  decision. The single compare (design 1) cost less area and missed 100 MHz
  on Quartus by 0.627 ns; design 3 meets it, with throughput unchanged.

### Quartus Lite 17.0.2, the S2 tester with `OPEN_ROW=1`, 100 MHz

Check branches, not for merge: S2 (`deano/fes-sdram-s2`) with the tester's
`OPEN_ROW(0)` set to 1, with and without this change.

| Build | Worst memory setup | Worst memory hold | Memory Fmax (slow 100C / -40C) |
| --- | ---: | ---: | --- |
| Control, main's controller | −2.550 ns | — | build stops at the first failing corner |
| Design 1 | −0.627 ns | — | build stops at the first failing corner |
| Design 3 | **+0.043 ns** | +0.121 ns | 104.21 / 100.43 MHz |

All four corners pass for design 3 (`quartus-*-slacks.txt`). Its worst
paths (`worst_paths.tcl`, slow 100C) run from `iss_bi` through the next
row table into `q0_eq`, the ACT-apply side of the compare. The pixel clock
keeps +3.305 ns. This is Quartus only; it does not establish open-row on
nextpnr.

### Gate 6: `fes.ramtest` reseal and Kits A/B

After #2504 merged, main was merged in (`df81b8c2f`); `make sim-fes-sdram`
(67 cases) and `make sim-fes-ramtest` pass there. `make
build-fes-ramtest-100` at `df81b8c2f` sealed on its first seed:

| seed | memory | pixel | capture | result |
|---|---|---|---|---|
| 2 | **102.16** | **81.20** | **267.09** | **pass, sealed** |

BUILD_ID `98a3cdb2f223e5a060c5ce090126b7a3`, package
`f85abf29edd757b858b21232723c3e54335ea0a7d83c606b7a2a21e8fcd67ef2`,
synth.json `972a7dd6…`, core.rbf `fe61aa92…`, fcore `3404fdb6…`.

On Kits A and B, as development cores at the same time: byte preflight 128
cases / 512 reads, full scan six patterns through halfword `03ffffff` with
zero errors, HPS DDR ports 0-2 PASS ([Kit A](kitA-f85abf29-pass.png),
[Kit B](kitB-f85abf29-pass.png)). SDRAM read latency 12 clocks first word,
222 for the line's last, as before this change. Both kits restored: same
boot, baseline image 179affbb and bundle, idle, lease free; Kit B's
usb-storage quirk present before and after. Receipts: Powerboat
`~/fes-hil/fes-sdram-s2-hil/ramtest-kit{A,B}-20261130T165208Z/`.

The tester runs close-page, so this run checks that the change leaves the
shipped consumer working; it does not exercise open-row on a kit.
