# DE25 standard PC/XT: reseal after the DQ capture/hold fix

2026-11-29, Powerboat, Quartus Prime Pro 26.3.0 Build 114, under the Pro lease
(`quartus_jobs.py remote --edition pro`, run
`e40c41731512-20261128T222557Z-pcxt-t1-reseal-00a267`). Evidence class:
host-only. These exact bytes then passed the Kit D25 smoke
([receipt](../../../../../docs/validation/2026-11-29-de25-pcxt-sealed/summary.md)).

This is the first compile of the source after `3393cd822`: DQ captured at
+1.5 ns, and its hold checked at the capture edge the CAS-3 handoff consumes
([why](../2026-11-22-de25-pcxt-compile/README.md#the-dq-capture-hold)). It
also carries #2240 (MDA, Hercules and the 73,728-byte firmware image), which
merged after the last compile. No PC/XT source or SDC changed for this record.

The run is the registered producer at main `e40c41731`, from a clean checkout:

```sh
python3 -m boards.de25nano.producers.build_pcxt_package \
  --vendor-archive /data/fes-de25-1297-9b36e4729/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip \
  --license-file /home/deano/.altera.quartus/quartus2_lic.dat \
  --output '{run}/src/sources/misteross/build/pcxt' --package-output '{run}/package'
```

## Result

The producer admitted and exported the package (exit 0,
`package_timing_admission: true` in [`build-summary.json`](build-summary.json)). The design fits, and all 133 reported
timing analyses have non-negative slack
([`golden_top.sta.summary`](golden_top.sta.summary),
[`signoff-timing.json`](signoff-timing.json)). The asynchronous-input and
audio-clock reviews ran and passed. Design Assistant passed 82 of 85 enabled
rules. The three that fail (RDC-50003, TMC-20011, TMC-20012) are the
reviewed ones, and no unreviewed rule fails (`unreviewed_failed_rules: 0`).

| | |
| --- | --- |
| Source | main `e40c41731512a08fd66264c78bd3123b6be9e942` |
| Build ID | `97e290ca57365fa47249ad66e1978f15` |
| Package | `0f30e76382a4ca9c052b75f6d2ff271147e9270b530f1651b34d4aba4c65a8cf.fcore` |
| Package SHA-256 | `c1c1c5849ac6bf929247abe2e0331ce97ee366e0e8a50dfa0d858df584ac29d6` |
| `core.rbf` SHA-256 | `68011c686b1726c41876bde414e579cb6127161ff7c79348f7a3de0d9a5c8893` |
| Logic (ALMs) | 13,031 / 46,800 (28%) ([`golden_top.fit.summary`](golden_top.fit.summary)) |
| Registers | 16,692 |
| RAM blocks (M20K) | 205 / 358 (57%) |
| Peak resident memory | 25.2 GiB (every process of the job) |

The ALMs and RAM blocks are above the `cef5ef7e9` package's (12,632 and 145).
That is #2240's MDA card, Hercules modes and writable MDA font, not this fix.

| Clock | Worst setup slack | Worst hold slack |
| --- | --- | --- |
| Machine, 100 MHz (`outclk0`) | 3.210 ns | 0.006 ns |
| SDRAM pins (`DRAM_CLK`) | 1.895 ns | 0.326 ns |
| DQ capture (`outclk4`, +1.5 ns) | **0.347 ns** | **0.550 ns, at the consumed edge** |
| CAS-3 handoff (`outclk3`, +9.25 ns) | 6.678 ns | 0.596 ns |
| Pixel, 74.25 MHz | 3.629 ns | 0.001 ns |
| Peripheral, 100 MHz | 5.460 ns | 0.000 ns |
| Audio master (`outclk1`) | 8.754 ns | 0.038 ns |

## The DQ capture at +1.5 ns

The PLL report gives the achieved phases: forwarded-clock source 1250 ps,
handoff 9250 ps, capture 1500 ps. These are the requested phases.

In the worst DQ paths (`DRAM_DQ[*]` launched by `DRAM_CLK`, latched by
`outclk4`), the chip's launch edge is at 6.25 ns.

- **Setup** latches at 21.5 ns, under the setup multicycle of 2. That is
  15.25 ns after the launch: the second capture edge, the one the handoff
  consumes.
- **Hold** latches at 11.5 ns against the same launch. That is the next chip
  edge's word (16.25 ns) against the consumed edge, moved one period back. So
  the hold is checked at the consumed edge, not 10 ns before it as in
  `cef5ef7e9`.

The two compiles at other phases predicted 0.369 to 0.496 ns of setup and 0.5
to 0.528 ns of hold. This compile gives 0.347 ns and 0.550 ns. Both are
positive, and both are within about 0.03 ns of the predicted range. The
predicted range came from different fits of a design that has since grown.

## What this does not show

- **Reproducibility.** The fitter's run-to-run variation (#2182,
  [record](../2026-11-27-de25-pcxt-fit-repeat/README.md)) is unchanged. A
  second compile of this BUILD_ID may give a different RBF. Hardware
  acceptance follows the exact bytes above, so a different RBF needs its own
  kit run.
- **SDRAM under load.** The board SDRAM at 100 MHz under sustained load is
  still open (#2068, F6). So is the mobile SDRAM's extended mode register,
  which the DE10 controller doesn't program.
