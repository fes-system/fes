# DE25-Nano HPS-first U-Boot boot splash

This Quartus Prime Pro 26.3 lane builds the **HPS-first** pure-FPGA U-Boot
loading screen (`hps/linux-boot.core.rbf`, targeting `A5EB013BB23BE4SCS`) for
the DE25-Nano Linux boot path. Stock U-Boot loads `/splash.rbf` into the FPGA
fabric via `fpga load` from `/boot.scr.uimg` before Linux boots, giving early
720p60 HDMI splash output without changing QSPI (`linux-boot.hps.jic`), SPL,
TF-A BL31, `u-boot.itb`, the Linux kernel/DTB, or `mister-runtime`.

It is distinct from:

- **DE10 `fes-splash`**, which targets Cyclone V and serves as the DE10 idle
  splash,
- **Standalone DE25 [`display/`](../display/README.md) and
  [`combined/`](../combined/README.md) diagnostics**, which compile JTAG `.sof`
  diagnostics rather than an HPS-first Linux `.core.rbf` payload, and
- **`/idle.rbf`**, which stays untouched for `fes.menu` once Linux boots and
  `fpga_manager` reconfigures the fabric.

## Hardware and Qsys configuration

`build.py` combines Terasic's pinned revision-B GHRD (`hps/`) with the portable
`fes_splash_core` (720p60 RGB888 at `1280x720`), Terasic's 74.25 MHz Agilex
pixel PLL, the Reset Release IP, and our own ADV7513 setup block
(`../scanout/fes_de25_scanout_hdmi_config.v`) on `CLOCK0_50`. `fes_de25_splash_board.v` outputs `HDMI_TX_CLK = ~pixel_clk`, and
`clocks.sdc` constrains ADV7513 output setup/hold against that inverted pixel
clock.

Because this fabric runs during early U-Boot before Linux owns `fpga_manager`,
`build.py` sets `f2s_data_width=0`, `H2F_Width=0`, `f2sdram_SMMU=true`, and
`Rst_hps_warm_en=true` on `hps_subsys/ip/hps_subsys/agilex_hps.ip` while
retaining `f2sdram_data_width=256` with `f2sdram_clk`/`f2sdram_rst` connected
to `clk_100`/`rst_in`, and retires the unused DDR probe, debug, OCM,
translator, and F2SDRAM adapter instances, replacing the F2SDRAM adapter with
`fes_de25_f2sdram_idle` — a permanently idle 256-bit AXI4 terminator whose
request/ready outputs (`arvalid`, `awvalid`, `wvalid`, `bready`, `rready`) are
hardwired to `0` and whose response/data inputs fold into `(* noprune *)`
registers so zero fabric-to-HPS bus transactions can ever be issued while
`agilex_hps.f2sdram` remains legally connected for Quartus Prime Pro 26.3 and
HPS warm reset remains enabled. Keeping F2SDRAM enabled, SMMU-aware, clocked,
and idle-terminated matches QSPI/MENU across HPS cold resets and prevents the
`#878` F2SDRAM grant poll error (`0x51`/`0x44`) on the next Linux MENU load. The resulting project is checked for
`HPS_INITIALIZATION = "HPS FIRST"` and verified to keep original HPS/EMIF/PLL
parameters unchanged.

## Required inputs

- **Pinned Terasic DE25-Nano rev. B archive** (`DE25-Nano_revB_v.1.0.0_ResourcePackage.zip`),
  SHA-256 verified against both [`../hps/vendor.lock.toml`](../hps/vendor.lock.toml)
  and [`../display/vendor.lock.toml`](../display/vendor.lock.toml).
- **Clean committed FES Git revision** for `generate` and `build` (`project`
  allows inspecting a working copy without a clean commit).
- **Explicit Quartus Prime 26.3.0 Pro Edition** installation passed via
  `--quartus-root` or `QUARTUS_ROOTDIR`.

## Test and build invocations

From the FES repository root:

```sh
python3 -m unittest discover -s sources/misteross/boards/de25nano/splash -p 'test_*.py' -v
python3 sources/misteross/boards/de25nano/splash/sim.py

python3 sources/misteross/boards/de25nano/splash/build.py project \
  --vendor-archive /absolute/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip \
  --output /absolute/new-splash-output

python3 sources/misteross/boards/de25nano/splash/build.py generate \
  --vendor-archive /absolute/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip \
  --quartus-root /absolute/altera_pro/26.3/quartus \
  --output /absolute/new-splash-output

python3 sources/misteross/boards/de25nano/splash/build.py build \
  --vendor-archive /absolute/DE25-Nano_revB_v.1.0.0_ResourcePackage.zip \
  --quartus-root /absolute/altera_pro/26.3/quartus \
  --output /absolute/new-splash-output
```

`--output` must name a new directory (existing outputs are refused; when
omitted, `build.py` creates a fresh directory under
`sources/misteross/build/diagnostic/de25nano-splash/`). Each run keeps
`vendor.zip` as a read-only hardlink of the content-hash cache of the locked
archive. No command programs a device or writes QSPI flash.

## Output artifacts

Under `<output>/hps/`:

- `linux-boot.core.rbf`: primary HPS-first Linux boot splash fabric bitstream
  (the artifact consumed as `/splash.rbf`).
- `linux-complete.sof` and `linux-boot.hps.jic`: companion Quartus `quartus_pfg`
  phase candidates (generated offline; never flashed to QSPI).
- `inputs.json`, `vendor-inputs.json`, `hps-emif-parameter-review.json`,
  `generation.json`, `phase-artifacts.json`, and `build.json`: source closure,
  vendor hash, parameter review, and compile/phase digests.
- `timing-signoff.json`: every timing check with its slack, and the reviewed
  Design Assistant findings. `build` stops before it writes a `.core.rbf` when a
  timing check fails or a finding other than the four in
  [`timing_signoff.py`](timing_signoff.py) appears.

## Connection to `--boot-splash` and Linux boot media

Passing `<output>/hps/linux-boot.core.rbf` via `--boot-splash <path>` to
[`scripts/de25_owner_image.py`](../../../../../scripts/de25_owner_image.py) or
[`scripts/appliance_media.py`](../../../../../scripts/appliance_media.py) (or
setting `APPLIANCE_BOOT_SPLASH=/path/to/linux-boot.core.rbf` with `make
appliance-media`) opts the DE25-Nano Linux card into the early loading screen:

- Media assembly stages `/splash.rbf` on the FAT boot partition alongside a
  deterministic FDT FIT image `/boot.scr.uimg` built by
  [`scripts/de25_boot_script.py`](../../../../../scripts/de25_boot_script.py),
  which invokes `fpga load 0 ${kernel_addr_r} ${filesize}` before Linux boots.
- When `--boot-splash` / `APPLIANCE_BOOT_SPLASH` is omitted, neither `/splash.rbf`
  nor `/boot.scr.uimg` is staged, non-splash images stay byte-identical, and
  [`scripts/de25_boot_contract.py`](../../../../../scripts/de25_boot_contract.py)
  keeps `allow_boot_splash=False`.
- `/idle.rbf`, QSPI flash, SPL, TF-A BL31, `u-boot.itb`, kernel, DTB, and
  `mister-runtime` remain unchanged.
