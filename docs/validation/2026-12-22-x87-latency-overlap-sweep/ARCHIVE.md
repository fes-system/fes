# Validation Archive: `2026-12-22-x87-latency-overlap-sweep`

Bulk validation payloads (images, captures, logs, and large dumps) are stored on Wizball rather than committed to `main`.

- **Location:** `wizball:/beast/archive/fes-validation/2026-12-22-x87-latency-overlap-sweep`
- **Files archived:** 133
- **Total bytes:** 20,222,748
- **ARCHIVE_SHA256SUMS digest:** `5c7d766df9f9b46d00f08fdc2715407e2cc07c67e0b850f4cdd3a8fc09062133`

## Archived files

- `logs/lat_bench_all.txt` (9,160 bytes)
- `logs/narrow24_quartus_price.log` (1,837 bytes)
- `logs/narrow24_testfloat.log` (456 bytes)
- `logs/narrow24_testfloat_counts.json` (1,156 bytes)
- `logs/narrow24_testfloat_report.json` (62,748 bytes)
- `logs/narrow24_unit.log` (154 bytes)
- `logs/quake_15arms_sweep.log` (2,525 bytes)
- `logs/quake_inv_sweep.log` (356 bytes)
- `logs/screamer_7arms_sweep.log` (1,201 bytes)
- `logs/sweep_analysis.json` (36,839 bytes)
- `logs/unit_m2_3_3.log` (566,164 bytes)
- `logs/unit_m2_5_5.log` (566,164 bytes)
- `logs/unit_m2_9_9.log` (566,164 bytes)
- `logs/unit_m3_3_3_ren1.log` (566,164 bytes)
- `logs/unit_m3_5_3_ren0.log` (566,164 bytes)
- `logs/unit_m3_5_3_ren1.log` (566,164 bytes)
- `logs/unit_m3_9_9_ren1.log` (566,164 bytes)
- `logs/unit_m3_n24_hyb.log` (566,164 bytes)
- `patches/cpu_profile_vlt.patch` (1,793 bytes)
- `patches/machine_tb_trace.patch` (22,156 bytes)
- `patches/narrow24_fmul.patch` (4,313 bytes)
- `patches/x87_sweep_harness.patch` (38,817 bytes)
- `probes/qrtl_na0/quake-trace.txt` (292 bytes)
- `probes/qrtl_na0/stdout.log` (7,598 bytes)
- `probes/qrtl_na1/quake-trace.txt` (292 bytes)
- `probes/qrtl_na1/stdout.log` (7,586 bytes)
- `quartus_price/clocks.sdc` (329 bytes)
- `quartus_price/fit.log` (9,152 bytes)
- `quartus_price/fmul_narrow24_price.qpf` (66 bytes)
- `quartus_price/fmul_narrow24_price.qsf` (1,108 bytes)
- `quartus_price/fmul_narrow24_price.sv` (3,655 bytes)
- `quartus_price/output_files/fmax.rpt` (1,192 bytes)
- `quartus_price/output_files/fmul_narrow24_price.fit.summary` (612 bytes)
- `quartus_price/output_files/fmul_narrow24_price.flow.rpt` (5,493 bytes)
- `quartus_price/output_files/fmul_narrow24_price.syn.summary` (383 bytes)
- `quartus_price/output_files/setup.rpt` (27,079 bytes)
- `quartus_price/sta.log` (2,676 bytes)
- `quartus_price/sta.tcl` (254 bytes)
- `quartus_price/syn.log` (4,434 bytes)
- `runs/quake_15arms/A0_legacy_13/cpu-profile.txt` (612,561 bytes)
- `runs/quake_15arms/A0_legacy_13/machine.log` (7,359 bytes)
- `runs/quake_15arms/A0_legacy_13/quake-trace.txt` (910 bytes)
- `runs/quake_15arms/A0_legacy_13/result.json` (1,655 bytes)
- `runs/quake_15arms/A10_ovl_9_9_ren/cpu-profile.txt` (611,268 bytes)
- `runs/quake_15arms/A10_ovl_9_9_ren/machine.log` (7,630 bytes)
- `runs/quake_15arms/A10_ovl_9_9_ren/quake-trace.txt` (910 bytes)
- `runs/quake_15arms/A10_ovl_9_9_ren/result.json` (2,068 bytes)
- `runs/quake_15arms/A11_ovl_5_3_ren/cpu-profile.txt` (609,332 bytes)
- `runs/quake_15arms/A11_ovl_5_3_ren/machine.log` (7,628 bytes)
- `runs/quake_15arms/A11_ovl_5_3_ren/quake-trace.txt` (910 bytes)
- ...and 83 more files listed in remote `ARCHIVE_SHA256SUMS`

Retrieve with:

```sh
rsync -av wizball:/beast/archive/fes-validation/2026-12-22-x87-latency-overlap-sweep/ ./out/validation/2026-12-22-x87-latency-overlap-sweep/
```
