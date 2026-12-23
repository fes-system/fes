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
| Sealed | FES `2b5371d237dfc8ba8fc324813a42d16ffafa4b6d` (Issue #878; `TRWU8J8G` verified across U-Boot reset with/without reload, Linux panic reboot, and clean restore) |
| sha256 | `4e3da9d89f11a0f472d7616ee50884223a0b6ec897aaaead7c9feeeef04e4f52` |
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
