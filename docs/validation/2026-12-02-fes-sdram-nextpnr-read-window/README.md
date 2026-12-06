# fes_sdram: can nextpnr gate the DE10 SDRAM pin window? 2 December 2026

Tracker: [#2451](https://github.com/DeanoC/fes/issues/2451), slice 4 of
[the capture plan](../2026-11-30-fes-sdram-io-window/capture-plan.md):
"After slice 2, the producer applies the same input and output delays and
fails a seed that misses them." Slice 2 (DeanoC/nextpnr#339) landed as
DeanoC/nextpnr#340 at `4087c767`, a 1840 ps early bound on the AD20
`SDRAM_CLK` forwarder.

This is the feasibility check before any lock move or producer change:
whether the sealed package would pass that gate. **It would not.** Nothing
here changes a producer input; the slice stops here for Deano's decision.

## Method

`replay_window.py` replays the sealed fes.ramtest checkpoint (package
`6e0ba931`, `core.rbf` `afca463c`, routed with nextpnr `bec82e36`) with no
pack, place or route, once with the seal's own nextpnr and once with
`4087c767` (built against the tester's Mistral `8fcc4cb4` and Yosys
`d273c1cb`). It adds the fork's registered-pad profile
(`QUARTUS_17_0_2_RAMTEST`, 30 pF) to the forwarder and all 38 SDRAM pads
(16 `MISTRAL_SDRIO`, 22 `MISTRAL_SDROUT`), measures the forwarded clock at
its pad (probe run), and folds it into the Quartus check build's window
(`scripts/ramtest_board_timing.tcl`): tAC 6.0, tOH 2.5, tIS 1.5, tIH 0.8 ns;
each flight C, D, R 0.1 to 0.7 ns as declared in slice 1, and zero flight
for reference. CPU replays: diagnostic, not seal evidence.

## Results

Every endpoint is checked for setup and hold in both runs (16 reads, 34
write data and enable endpoints on 18 cells, 20 command endpoints).

| nextpnr | Clock at pad | Flight | Read setup | Read hold | Write setup | Write hold | Command setup | Command hold |
|---|---|---|---|---|---|---|---|---|
| `bec82e36` (seal) | 1.244 to 6.790 | zero | +0.691 | −1.596 | −2.178 | −1.376 | −2.029 | −1.489 |
| `bec82e36` (seal) | | declared | −0.709 | −1.396 | −2.778 | −1.975 | −2.629 | −2.088 |
| `4087c767` | 3.084 to 6.790 | zero | +0.691 | **+0.244** | −0.338 | −1.376 | −0.189 | −1.489 |
| `4087c767` | | declared | **−0.709** | **+0.444** | **−0.938** | **−1.975** | **−0.789** | **−2.088** |

(ns; worst over each group.) The `bec82e36` read figures reproduce the
slice 1 replay of `4087a26f` exactly.

- **#340 does what it was for:** read hold is now checkable and passes,
  +0.444 ns at the declared flights.
- **The full window fails.** At the declared flights, read setup misses by
  0.709 ns, write and command setup by up to 0.938 ns, and write and command
  hold by up to 2.088 ns. Quartus passes the same window at all four corners
  on its own fit (slice 1: worst read setup +0.027, read hold +0.051 ns).
- **Why.** nextpnr's pad model is an uncorrelated envelope. The forwarded
  clock spans 3.084 to 6.790 ns at the pad (fast-corner early bound, slow
  30 pF late bound). The data and command outputs keep a zero early bound
  (docs/mistral-io-delay.md: "Every supported load uses the conservative
  30pF late bound and a zero early bound"). Write and command hold set the
  latest clock against the earliest data, which no single corner does;
  setup sets the earliest clock against the latest data.
- **`4087c767` writes different bits for the same routed checkpoint** (the
  baseline replay's `core.rbf` differs from the seal's), so a lock move
  needs its own reseal and kit runs, whatever the gate.

## For Deano

The plan's slice 4 gate cannot pass on this model at the declared flights.
Choices, none taken:

1. **Fork work first.** Nonzero early bounds for the registered SDRAM output
   pads (as #340 did for the forwarder) would lift write and command hold;
   setup on all three groups needs corner-correlated clock and data bounds.
   Then slice 4 as planned.
2. **Gate nextpnr on read hold only**, the check #339 was filed for, and keep
   the full window on the Quartus check build. That is a narrower gate than
   the plan wrote, so it is your call.
3. **Park slice 4** with the window gated on Quartus only, as now.

## Fork work (Deano chose option 1)

Filed as DeanoC/nextpnr#341.

- **Early bounds on registered outputs: DeanoC/nextpnr#342.** At the declared flights, write hold goes from −1.975 to −0.195 ns and command hold from −2.088 to −0.308 ns. The bitstream is the same as `4087c767`'s replay. Setup is unchanged.
- **Per-corner check against the forwarded clock: built, but it fails its acceptance** (nextpnr branch `fix/issue-341-correlated-sdram-pads`, `replay_window.py --reference-pin`). At the declared flights it is more optimistic than Quartus's window on its own fit:
  - write setup +1.912 (30 pF) / +2.362 (0 pF) against Quartus +1.337 ns;
  - command setup +2.061 / +2.461 against +1.571 ns.

  Decomposing `quartus_write_detail.tcl`'s worst path (DQ5 OE, slow −40C) puts the cause in the global clock network. Quartus's routes to the DQ5 register and to the AD20 mux differ by 1.127 ns; nextpnr's by about 0.26 ns. Clock uncertainty is 0.240 ns. Correlating only the pad arcs exposes that gap.
- **Read setup** is slow corner against slow corner, so no correlation helps it. It needs the declared clock load below 30 pF (#339 item 4).

## Slice 4 as narrowed: a read-hold gate (Deano, 2 December 2026)

Deano chose "gate read hold only": nextpnr gates the one check it can now
make soundly, read hold against the forwarded clock's early bound (#340), and
the Quartus check build keeps the full window. Written before any build:

S1. **Lock.** `cores/fes-ramtest/toolchain.lock` moves nextpnr from
    `bec82e36` to `4087c767` (Mistral `8fcc4cb4` and Yosys `d273c1cb`
    unchanged). A lock-only producer run comes first, so any timing change is
    attributable to the lock alone.
S2. **Seal timing.** The producer's existing gates pass over its 8 seeds
    (memory and pixel clocks, packing, HPS DDR), unchanged.
S3. **Read hold in the producer.** After routing, the producer replays the
    winning checkpoint (no pack, place or route) with the registered-pad
    profile on the AD20 forwarder and the 16 DQ pads. It measures the
    forwarded clock at its pad, then applies the read window at the declared
    flights (C, R 0.1 to 0.7 ns; tAC 6.0, tOH 2.5 ns). It fails the build
    unless all 16 reads report `hold_checked` with hold slack >= 0, and the
    replay emits the sealed `core.rbf` byte for byte. Read setup is recorded,
    not gated: it pairs the 30 pF late bound with slow-corner capture, and the
    Quartus check build gates it.
S4. **Negative controls.** Unit tests: a negative hold, an unchecked read, a
    missing read and a changed bitstream each fail the gate. On the seal: the
    same gate with the return flight's minimum lowered until hold must go
    negative fails.
S5. **Kits A and B.** Byte preflight, full scan with `ERR 00000000`, HPS DDR
    ports 0-2, and the usual restore.

### Results

| Gate | Verdict |
|---|---|
| S1. Lock | **pass.** First the producer refused 4087c767's CLI: it adds 27 opt-in options. `pnr_recipe.py` now classifies the 134-option set with each option's source default; nothing changes a producer argv. The lock-only build (`12eee9a8…`, seed 2) closed at memory 100.41 and pixel 77.10 MHz. |
| S2. Seal timing | **pass.** `make build-fes-ramtest-100` at `ac56f1a1`, HIP, seed 2: memory **104.62**, pixel **81.31**, capture 177.24 MHz. BUILD_ID `1786a4953529a0e72f9bc60eeac8e47c`, package `9ac0f618f743f518d554a013fd33349417dffb866517ff465ac59aa3e9d43f68`, `core.rbf` `bec534e083124ea8d1107370c0df968f66df0a77750b5a62a175ae8ff6e4d0c0` (`seal.log`, `seal-build-summary.json`). It supersedes `6e0ba931`. The first seal of this slice, `344d7d1d` at `74be307e` (memory 104.28, pixel 79.88 MHz, Kits A and B pass), is superseded: Codex found that the gate accepted a NaN or infinite slack, and the fix is in the tester's source closure (`superseded-344d7d1d-*`). |
| S3. Read hold in the producer | **pass**, inside both seals (`seal-build-summary.json` `sdram_read_hold`). All 16 reads are hold-checked, worst read hold **+0.444 ns**, and the replay's bitstream equals the routed one. The forwarded clock reaches the pad 3.084 to 6.790 ns after the memory clock's fall. Read setup is −0.709 ns and not gated; the Quartus check build gates it. |
| S4. Negative controls | **pass.** `tests/test_ramtest_sdram_window.py` fails a negative hold, an unchecked read, a NaN, infinite or boolean slack, a missing read and a changed bitstream, and the producer turns a failed gate into a build error. On `344d7d1d`, each leg's minimum flight is lowered to −0.25 ns, so C and R together go from +0.2 to −0.5 ns, an input minimum 0.700 ns earlier. That fails with read hold −0.256 ns (`gate-negative-control.json`). |
| S5. Kits A and B | **pass** on `9ac0f618`, on both kits: byte preflight 0x80/0x80 cases and 0x200/0x200 reads, full scan of six patterns through `03ffffff` with `ERR 00000000`, HPS DDR ports 0-2 PASS, SDRAM latency 12 clocks first word and 222 for the line's last ([Kit A](kitA-9ac0f618-pass.png), [Kit B](kitB-9ac0f618-pass.png)). Core-only development load of `.fcore` `c38721df…`, no install. Both restored: same boot, bundles `77d3133f` (A) and `30e7be32` (B) active before and after, idle and lease-free. Receipts: `~/fes-hil/fes-sdram-s2-hil/ramtest-kitA-20261202T143524Z/` and `ramtest-kitB-20261202T144041Z/`. The superseded `344d7d1d` passed both kits the same way ([A](superseded-kitA-344d7d1d-pass.png), [B](superseded-kitB-344d7d1d-pass.png)); Kit B's first attempt there stopped before claiming the kit (a busy lease lock) and was rerun. |
