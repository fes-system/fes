# Sealed board-firmware artifacts

Tracked copies of sealed RBFs that FES image assembly copies from this
in-tree path. Build outputs under `build/` stay gitignored; do **not** pin
`build/fes-splash/core.rbf` from git. Do **not** fetch these bytes from
standalone `https://github.com/DeanoC/misteross` — that repository is
retired for day-to-day work. FES `sources/misteross` is the source of truth.

## `fes-splash.rbf`

| Field | Value |
| --- | --- |
| Source recipe | `make build-fes-splash` (PLL lock-gate HDMI after reconfig; idle fpga2sdram cell with the `fes.memory.hps-ddr` layout U-Boot latches at boot) |
| Sealed | FES `22749b1c67cd0ac4a24d0ad110a0a2f9a736fac3` |
| sha256 | `64f1f16daedba4ed19179bd5d7c6f3eb3058a688d15441c8c8d89e113060f182` |
| size | 1963321 |
| Provenance | `sealed/fes-splash.build-summary.json` |
| Lane | OSS Yosys/nextpnr, `gpu-router=OFF` |

FES pins this path as `[splash_rbf]` and `[idle_rbf]`, with the same bytes:
U-Boot loads it as FAT `/idle.rbf` (`core=idle.rbf`), and Stop idle loads it
from the rootfs. IdleRecipe must omit Probe (`0x0014`) and HPS framebuffer
(`0x002f`).

Rebuild with `make build-fes-splash`, then replace these files and update
digests here and in the FES pin.

## `fes-de25-splash.core.rbf`

| Field | Value |
| --- | --- |
| Source recipe | `python3 sources/misteross/boards/de25nano/splash/build.py build --vendor-archive <zip> --output <dir>` (`de25-hps-first-pure-fpga-splash-v1`, 720p60 ADV7513 HDMI, idle clocked 256-bit SMMU `f2sdram` terminated by `fes_de25_f2sdram_idle` for `#878`) |
| Sealed | FES `907c48045a31b7d13a241bd5c9d98a0606c660b9` (Issue #879; its reports pass [`timing_signoff.py`](../boards/de25nano/splash/timing_signoff.py); on `TRWU8J8G`, 2026-12-30, U-Boot loaded it from FAT and the board then started Linux and its Menu in each case of #878: a normal start, a U-Boot reset with the splash loaded again, the same reset without loading it again, and a Linux panic with its automatic restart, one run each; the splash was on HDMI every time it was loaded) |
| sha256 | `4ae003a2ced0e61e15b51dcbd40b59d9ae26aa533f15e3ce65b87353d156a636` |
| size | 1073152 |
| Provenance | `sealed/fes-de25-splash.build-summary.json` |
| Lane | Quartus Prime Pro 26.3 (`A5EB013BB23BE4SCS`, `hps/linux-boot.core.rbf`) |

DE25 managed appliance media (`scripts/de25_appliance.py` / `scripts/appliance_media.py`)
and Dual-Boot SD image assembly (`platform/embedded/nano/dualboot_image.py`) stage this
core as `/splash.rbf` on FAT partition 1 by default so U-Boot (`boot.scr.uimg` or
Dual-Boot Selector `FES_DUALBOOT_SMC_SPLASH`) displays early HDMI before Linux or
FesOS takes over. Rebuild with `sources/misteross/boards/de25nano/splash/build.py`,
then copy `hps/linux-boot.core.rbf` here and update `fes-de25-splash.build-summary.json`
and this table.
