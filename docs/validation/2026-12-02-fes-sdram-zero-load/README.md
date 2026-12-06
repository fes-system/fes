# fes_sdram: the DE10 SDRAM addon declared at 0 pF, 2 December 2026

Tracker: [#2451](https://github.com/DeanoC/fes/issues/2451). Follows
[slice 4](../2026-12-02-fes-sdram-nextpnr-read-window/README.md), where
nextpnr gates read hold only and reports read setup ungated (−0.709 ns),
because the registered-pad profile used the 30 pF late bound at every
declared load (DeanoC/nextpnr#339 item 4).

## Declaration

Deano, 2 December 2026: "Declare the addon at 0 pF like Quartus." The
Quartus check build puts no `BOARD_MODEL_FAR_C` on any tester pin, so it
times the unloaded pin. The nextpnr declaration follows it. Like the declared
flights, this is a declaration, not a measurement: a zero-load reference
cannot bound a real board's output delay (the fork's gpio-timing README says
the same).

## Fork change

The registered-pad profile's late bounds become load-selected (nextpnr
DeanoC/nextpnr#343, merged as `219c260e` after #342 as `7bafcdf8`). At a
declared 0 pF they come from the 0 pF slow-corner maxima, rounded up to
10 ps; at any other load in (0, 30] pF, from the 30 pF ones, as before:

| Arc | 0 pF maximum | 0 pF bound | 30 pF bound |
|---|---|---|---|
| AD20 forwarder, rising launch | 4170 ps | 4170 ps | 5400 ps |
| AD20 forwarder, falling launch | 4151 ps | 4160 ps | 5380 ps |
| Registered data | 4143 ps | 4150 ps | 5280 ps |
| Registered OE | 4235 ps | 4240 ps | 5420 ps |

Early bounds are unchanged. The forwarder's 0 pF maxima come from
`ramtest-pad-reference0.json` (varying data, 12 observations) and a new
constant-forwarder fit at 0 pF, `clock-forward-reference0.json` (both
polarities, 16 observations, Quartus 17.0.2 under the lease). The two agree
exactly: late maxima 4170 / 4151 ps and early minima 2049 / 2045 ps.

The tester's forwarder launches on the falling edge (`DDR_HIGH=0`), so its
late bound drops from 5380 to 4160 ps, 1.22 ns.

## Gates (written before the replays)

Z1. **Fork bounds.** `IoDelayTest` checks each load's late bounds against
    that load's references (0 pF: `ramtest-pad-reference0.json` and
    `clock-forward-reference0.json`; 30 pF: as before), that a load as small
    as 1e-15 F takes the 30 pF bounds, and that a raised 0 pF maximum or the
    30 pF reference rejects the 0 pF bounds.
Z2. **30P is unchanged.** Replaying seal `9ac0f618` (`core.rbf` `bec534e0…`)
    through the slice 4 gate code at 30P with the fork build gives the seal's
    gate result: read hold +0.444 ns, read setup −0.709 ns, the same
    bitstream.
Z3. **0P read hold.** The same replay at 0P gives the same bitstream and
    read hold +0.444 ns (the early bound did not move).
Z4. **Can nextpnr gate read setup at 0P?** Only if, at the declared flights,
    its worst read setup is >= 0 **and** no more optimistic than Quartus's
    window on its own fit, +0.027 ns at slow 100C (the pad-capture record,
    B3). This is the criterion the per-corner check failed in
    DeanoC/nextpnr#341. If it fails, read setup stays reported and ungated,
    the Quartus check build keeps gating it, and the result goes to Deano.
    No allowance.

Expected before running: the 1.22 ns drop moves read setup from −0.709 to
about +0.51 ns, roughly 0.48 ns more optimistic than Quartus, so Z4 is
expected to fail. Known contributors from #341: Quartus subtracts 0.240 ns
of clock uncertainty, and nextpnr understates clock-network skew between
the IO edges.

## Results

CPU replays of seal `9ac0f618` (`routed.json` and `core.rbf` `bec534e0…`)
with `replay_load.py`, which runs the producer's gate code
(`scripts/ramtest_sdram_window.run_gate`) with its `LOAD` replaced. nextpnr
`d58836ae` (DeanoC/nextpnr#343), built against Mistral `5e31152`, not the
tester's `8fcc4cb4`. Z2 is what shows this build fits: at 30P it reproduces
the seal's own gate numbers and bitstream exactly. Diagnostic, not seal
evidence.

| Load | Bitstream | Clock at pad | Read hold | Read setup |
|---|---|---|---|---|
| 30P | same as the seal | 3.084 to 6.790 ns | +0.444 | −0.709 |
| 0P | same as the seal | 3.084 to **5.570** ns | +0.444 | **+0.511** |

(ns; worst of 16 reads, declared flights.)

| Gate | Verdict |
|---|---|
| Z1. Fork bounds | **pass.** `IoDelayTest` 41/41 on DeanoC/nextpnr#343. The constant-forwarder fit at 0 pF (`clock-forward0/`, Quartus 17.0.2 under the lease, `check_pad_summary.py` PASS) matches the varying-data reference exactly. |
| Z2. 30P is unchanged | **pass** (`replay-30P/`): +0.444 / −0.709 ns, the seal's own gate result, same bitstream. |
| Z3. 0P read hold | **pass** (`replay-0P/`): +0.444 ns, same bitstream. |
| Z4. nextpnr gates read setup at 0P | **fail.** Read setup is +0.511 ns, so it is >= 0, but it is 0.484 ns more optimistic than Quartus's +0.027 ns. As written, read setup stays reported and ungated, and the Quartus check build keeps gating it. |

Where the 0.484 ns goes, roughly: nextpnr puts the forwarded clock's late
arrival at the pad at 5.570 ns. #339 quotes 5.47 ns for a Quartus fit with
no board load; that is an earlier fit, not measured here. If it holds,
nextpnr's clock is 0.10 ns later, so the capture side is about 0.58 ns more
optimistic. Of that, 0.240 ns is the clock uncertainty Quartus subtracts
(`derive_clock_uncertainty`) and nextpnr does not model. The rest is not
decomposed here; the #341 decomposition found nextpnr understating
clock-network skew between the IO edges.

## For Deano

Written before the lock move; the tester's producer had not changed. Options:

1. **Record only.** When #342 and #343 land, move the tester's lock and set
   the gate's load to 0P. Read hold stays gated (unchanged at +0.444 ns), and
   read setup is reported at 0 pF (+0.511 ns) but not gated. This needs a
   reseal and Kits A and B for a reporting change.
2. **Gate read setup at 0P anyway,** knowing it is 0.48 ns looser than the
   Quartus check build, which keeps gating it. Same reseal and kits.
3. **Fork only.** Land #343 and leave the tester at 30P until a lock move is
   needed for something else.

## Record only (Deano, 2 December 2026)

Deano chose option 1 and approved the 0 pF bounds in the fork ("Yes, keep
#343"). #342 merged as `7bafcdf8` and #343 as `219c260e`. The tester's lock
moves nextpnr from `4087c767` to `219c260e` (Yosys `d273c1cb` and Mistral
`8fcc4cb4` unchanged; no new CLI options), and the gate's `LOAD` becomes
`"0P"`. Written before the build:

R1. **Lock.** The toolchain builds at `219c260e`, and the producer accepts
    its CLI under the existing 134-option recipe schema.
R2. **Seal timing.** `make build-fes-ramtest-100` (HIP) passes the
    producer's existing gates over its seeds (memory and pixel clocks,
    packing, HPS DDR), unchanged.
R3. **Read hold in the producer.** `seal-build-summary.json`
    `sdram_read_hold` passes: all 16 reads hold-checked with hold slack
    >= 0, and the replay's bitstream equals the sealed one. Read setup is
    recorded, not gated.
R4. **Kits A and B.** Byte preflight, full scan with `ERR 00000000`, HPS
    DDR ports 0-2, and the usual restore, as slice 4's S5.

Expected, not gated: the forwarded clock's late arrival at the pad near
5.57 ns and read setup near +0.5 ns at the declared flights, as in the 0P
replay; the winning seed's own fit may move both.

### Results

| Gate | Verdict |
|---|---|
| R1. Lock | **pass.** The toolchain built at `219c260e` (`nextpnr-mistral` `31ba536c…`, HIP for gfx1100 and gfx1201), and the producer accepted its CLI. |
| R2. Seal timing | **pass.** `make build-fes-ramtest-100` at `c29a98ba`, HIP under a `gpu-run` lease, seed 2: memory **100.74**, pixel **82.73** (74.25 constraint), capture 228.83 MHz. BUILD_ID `8ab1b672334d4f80c8235799e8422520`, package `473c7315e5ecf4846fdfb4cc5cdfe023ac18d85c2169a29db733de4acf4cfde3`, `core.rbf` `b1a8c0f479ce1c3ee7c61aa41b486f5becc1df2f13c98a4524ef1ddd617aaad5` (`seal.log`, `seal-build-summary.json`). |
| R3. Read hold in the producer | **pass** (`seal-build-summary.json` `sdram_read_hold`, declared load `0P`). All 16 reads are hold-checked, worst read hold **+0.444 ns**, and the replay's bitstream equals the sealed one. The forwarded clock reaches the pad 3.084 to **5.570** ns after the memory clock's fall (6.790 ns at 30 pF). Read setup is **+0.510 ns**, not gated; the Quartus check build gates it. |
| R4. Kits A and B | **pass** on `473c7315`, on both kits: byte preflight 0x80/0x80 cases and 0x200/0x200 reads, full scan of six patterns through `03ffffff` with `ERR 00000000`, HPS DDR ports 0-2 PASS, SDRAM latency 12 clocks first word and 222 for the line's last ([Kit A](kitA-473c7315-pass.png), [Kit B](kitB-473c7315-pass.png)). Core-only development load of `.fcore` `d66b4ca3…`, no install. Both restored: same boot and image, bundle `fac7c392` active before and after, idle and lease-free. Receipts: `~/fes-hil/fes-sdram-s2-hil/ramtest-kitA-20261202T221756Z/` and `ramtest-kitB-20261202T222314Z/`. |

The expected figures held: the clock's late arrival and read setup match the
0P replay of `9ac0f618` exactly, on a different fit. Memory closes at 100.74
MHz against `9ac0f618`'s 104.62; both pass the 100 MHz gate.

This seal supersedes `9ac0f618` and also covers `06ae2909` ("Preserve RAM
Tester delay precision"), the last commit of #2579, which changed the gate's
source after `9ac0f618`. A seal of that commit, `fdf7314b`, was captured on
both kits on 2 December (`ramtest-kitA-20261202T204945Z/`,
`ramtest-kitB-20261202T205502Z/`) but is not recorded on main; it is
superseded here too.

Tests: `tests.test_ramtest_sdram_window`, `tests.test_pnr_recipes` and
`tests.test_fes_ramtest` pass, and the 56 test modules that touch the tester,
recipes, locks or source closures pass (952 tests, 15 skipped).
