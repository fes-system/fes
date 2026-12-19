# DE25 standard PC/XT: reseal under the ADV7513 Rev. B HDMI timing

2026-11-29, Powerboat, Quartus Prime Pro 26.3.0 Build 114. The compile ran
under the Pro lease (`quartus_jobs.py remote --edition pro`, run
`3f0965afa5a8-20261129T215018Z-pcxt-hdmi-reseal-c594ad`). Evidence class:
host-only. The kit run of these exact bytes has its own receipts
([smoke](../../../../../docs/validation/2026-11-30-de25-pcxt-sealed/summary.md),
[conformance](../../../../../docs/validation/2026-11-30-de25-pcxt-conformance/summary.md)).

This is the first PC/XT compile after #2481 (closing #2453). That change:

- forwards `HDMI_TX_CLK` at 180°;
- constrains the ADV7513 Rev. B video inputs to setup tVSU ≥ 1.8 ns and
  hold tVHLD ≥ 1.3 ns
  (`set_output_delay -max 1.800` / `-min -1.300` in
  `boards/de25nano/scanout/clocks.sdc`, since retired in favor of
  [`clocks_min.sdc`](../../../boards/de25nano/scanout/clocks_min.sdc)).

The previous package's fit (`0f30e763…`,
[record](../2026-11-29-de25-pcxt-reseal/README.md)) missed that hold by
0.155 ns. No PC/XT source changed for this record.

The run is the registered producer at main `3f0965afa`, from a clean
checkout:

```sh
python3 -m boards.de25nano.producers.build_pcxt_package \
  --vendor-archive /data/fes-de25-1297-9b36e4729/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip \
  --license-file /home/deano/.altera.quartus/quartus2_lic.dat \
  --output '{run}/src/sources/misteross/build/pcxt' --package-output '{run}/package'
```

## Result

The producer admitted and exported the package: exit 0, and
`package_timing_admission: true` in [`build-summary.json`](build-summary.json).

- The design fits.
- All 133 reported timing analyses have non-negative slack
  ([`golden_top.sta.summary`](golden_top.sta.summary),
  [`signoff-timing.json`](signoff-timing.json)).
- The asynchronous-input and audio-clock reviews ran and passed.
- Design Assistant passed 82 of 85 enabled rules. The three that fail
  (RDC-50003, TMC-20011, TMC-20012) are the reviewed ones. No unreviewed rule
  fails (`unreviewed_failed_rules: 0`).

| | |
| --- | --- |
| Source | main `3f0965afa5a8b4b8900fcee31f2432c316982d00` |
| Build ID | `6f5bb323f5ab59efa3710e34550be9d8` |
| Package | `3c9dc0b2fe8dcdada8358e47743c2ec8e15e0535bfa2850c83afe65d33a213d1.fcore` |
| Package SHA-256 | `9bdd51815d305748f2699443b835290ea530320eb6047a7ffa11757da414c32a` |
| `core.rbf` SHA-256 | `64b53ff553b383b28d2d2ab059308d1ba909d425c828aaa0d5726bc0033e4526` |
| Logic (ALMs) | 13,050 / 46,800 (28%) ([`golden_top.fit.summary`](golden_top.fit.summary)) |
| Registers | 16,674 |
| RAM blocks (M20K) | 205 / 358 (57%) |
| Peak resident memory | 23.87 GiB (every process of the job) |

| Clock | Worst setup slack | Worst hold slack |
| --- | --- | --- |
| **HDMI video outputs (`HDMI_TX_CLK`)** | **0.807 ns** | **6.144 ns** |
| Machine, 100 MHz (`outclk0`) | 3.158 ns | 0.036 ns |
| SDRAM pins (`DRAM_CLK`) | 1.913 ns | 0.372 ns |
| DQ capture (`outclk4`, +1.5 ns) | 0.292 ns | 0.556 ns |
| CAS-3 handoff (`outclk3`, +9.25 ns) | 6.753 ns | 0.623 ns |
| Pixel, 74.25 MHz | 3.632 ns | 0.005 ns |
| Peripheral, 100 MHz | 5.504 ns | 0.001 ns |
| Audio master (`outclk1`) | 8.759 ns | 0.038 ns |

The HDMI outputs now meet both ADV7513 Rev. B limits. Setup is worst at
Slow 100C, and hold at Fast 0C. With the clock forwarded at 180°, the data
sits mid-period, so the hold margin is large and setup is the tighter side.

The DQ capture setup (0.292 ns) is 0.055 ns below the previous fit's 0.347 ns.
It is still positive, and inside the run-to-run variation seen in #2182.

## What this does not show

- **Reproducibility.** The fitter's run-to-run variation (#2182,
  [record](../2026-11-27-de25-pcxt-fit-repeat/README.md)) is unchanged. A
  second compile of this BUILD_ID may give a different RBF. Hardware
  acceptance follows the exact bytes above, so a different RBF needs its own
  kit run.
- **SDRAM under load.** The board SDRAM at 100 MHz under sustained load is
  still open (#2068, F6).
