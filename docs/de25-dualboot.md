# DE25-Nano dual-boot (FesOS primary, Linux backup)

Bare-metal FesOS is the intended primary OS on DE25-Nano
([ADR 0004](adr/0004-de25-fesos-primary-linux-backup.md)). DE25 Linux stays
as the backup and recovery path until FesOS meets the OS-contract exit gate
in that ADR. Both OSes can live on one SD card. The stock Linux HPS-first
QSPI (`linux-boot.hps.jic`) stays in place; switching OSes does not reflash
QSPI or need JTAG.

FesOS lives in [platform/embedded](../platform/embedded/README.md). Linux
is described in [DE25-Nano Linux](de25-linux.md). The architecture overview
is [DE25 embedded OS](design/de25-embedded-os.md).

## Build interlock

FesOS and dual-boot images still go through a **build interlock**, not a
product-status flag. `platform/embedded/experiment.py` refuses the build
unless `FES_EXPERIMENTAL_DE25_EMBEDDED=1` is set. The Makefile targets
`de25-embedded-image`, `verify-de25-embedded-image`, `de25-dualboot-image`
and `verify-de25-dualboot-image` call that check. Host tests and CI suites
need no opt-in and open no physical devices.

The assembler default for `/FES/BOOT.CFG` is `--default-os linux`
(`platform/embedded/nano/dualboot_image.py`). That is the image-assembly
default, not a statement that Linux is the primary DE25 OS. Pass
`--default-os fesos` when the card should boot FesOS unless overridden.

## Architecture

The existing Linux HPS-first QSPI (`SPL`) always authenticates and loads
`/u-boot.itb` from FAT32 partition 1. Dual-boot keeps that QSPI binary and
replaces `/u-boot.itb` with a PIO-only Dual-Boot Selector FIT:

```mermaid
flowchart TD
    QSPI["Existing Linux HPS-first QSPI SPL\n(untouched)"] --> SelFIT["/u-boot.itb\n(EL3 Trampoline + Selector U-Boot FIT)"]
    SelFIT --> UART["2s UART1 Abort Check\n('l'=Linux, 'f'=FesOS)"]
    SelFIT --> CFG["Read /FES/BOOT.CFG\n(format=1, default=linux|fesos, next=...)"]
    UART --> Decide["Decision + Safety Checks"]
    CFG --> Decide
    Decide -->|"cold_ready==1 AND target==fesos\nAND valid /FES/UPLOAD.BIN"| FesOS["Trampoline in OCRAM 0x40000..0x4A000\n-> FesOS BL31 + U-Boot + fes-entry (/FES/UPLOAD.BIN)"]
    Decide -->|"default / cold_ready==0 /\nmissing or invalid UPLOAD.BIN"| Linux["Vendor Linux FIT (/FES/LINUX.ITB)\n-> Kernel + /dev/mmcblk0p2"]
```

### Key components

| Layer | Location | Responsibility |
| --- | --- | --- |
| **EL3 Dual-Boot Trampoline** | [trampoline](../platform/embedded/dualboot/trampoline/build.py) | Position-independent/static non-PIE AArch64 EL3 relocator living strictly in OCRAM `0x40000..0x4C000`. Preserves TF-A `bl31_params` (`x0`) on first entry and boots either Linux or FesOS without touching DDR targets (`0x80000000` / `0x80200000`). |
| **PIO Selector U-Boot** | [uboot selector](../platform/embedded/dualboot/uboot/selector.c) | Stripped U-Boot (`env nowhere`, `FAT write`/`QSPI`/`DMA`/`NET` disabled) packaged into `/u-boot.itb`. Evaluates `BOOT.CFG` plus a 2s `UART1` (`ttyS0`, `0x10c02100`, 115200 8N1) override, verifies `cold_ready == 1` (`L4WD`/cold reset checks) and `/FES/UPLOAD.BIN` headers/`fes,*` metadata, then invokes `fesdualboot`. |
| **Linux Switcher** | [fes-os-select](../platform/cmd/fes-os-select/main.go) | Built for `aarch64` into `/usr/sbin/fes-os-select` on managed DE25 images. Validates target FITs before atomically rewriting `/FES/BOOT.CFG`; `S31fes-dualboot` runs `fes-os-select ack` on startup to consume `next=linux`. |
| **FesOS Switcher & Policy** | [bootconfig](../platform/embedded/fesos/bootconfig/bootconfig.go), [DualBootAppliancePolicy](../platform/embedded/fesos/storagepolicy/policy.go) | Swappable-card FAT32 write access blocking writes/renames/deletes to boot FITs, `/splash.rbf`, Linux assets, and `/fogcast/*` while clearing one-shot `next=fesos` on startup and switching back to Linux via `Ctrl-B` (`0x02` on UART1) or `GET`/`POST /v1/boot/os` (`agentapi`). |
| **SD Image Assembler** | [dualboot_image.py](../platform/embedded/nano/dualboot_image.py) | Converts a regular Linux SD card image into a verified dual-boot card image while proving MBR and non-FAT ext4 partitions (`0x83`) remain bit-identical. |

## Boot selection contract (`/FES/BOOT.CFG`)

`/FES/BOOT.CFG` lives on FAT32 partition 1 with a strict 256-byte cap, plain
ASCII `key=value` lines (ignoring blank and `#` comment lines, rejecting
control/non-ASCII/duplicate/unknown keys):

```ini
format=1
default=linux
next=
```

- `format`: required, must be `1`.
- `default`: required, `linux` or `fesos`.
- `next`: optional (one-shot override), empty, `linux`, or `fesos`.
- **Automatic fail-safe to Linux:** Missing or malformed `/FES/BOOT.CFG`,
  non-cold resets (`cold_ready == 0`), or missing/invalid `/FES/UPLOAD.BIN`
  always fall back to booting Linux from `/FES/LINUX.ITB`. When `fpgaload`
  is built with `--panic-reboot` (or `--de25-parity-profile`, which also
  enables `--fesdata3-writable` and a 20s 100 MHz L4WD0 watchdog), an
  unhandled panic in `main` prints `panic:` plus its stack trace and
  `FES_NATIVE_PANIC_REBOOT target=reset` before issuing a PSCI reset
  (`de25nano.Reset()`). The dual-boot selector then falls back to Linux.
- **Startup clearing:** Both OSes clear their own one-shot `next=<os>`
  override on startup while leaving persistent `default` intact. FesOS
  clears `next=fesos` after reading startup config (when writable appliance
  storage is enabled). DE25 Linux runs `/etc/init.d/S31fes-dualboot` ->
  `/usr/sbin/fes-os-select ack --boot-dir /media/fat` to clear `next=linux`
  (staying inert when `/media/fat/FES/BOOT.CFG` is absent).
- **Shared `FESDATA3` user library, saves, and preferences:** When a
  dual-boot `FESDATA3` ext4 partition is attached
  (`--appliance-writable-storage`), FesOS merges Linux-selected core
  packages (`fesdata3/core-library/selections.json`) and user media under
  `fesdata3/games/<system>/` (plus `fesdata3/disk-images/` for `pc386`) into
  the Tenfoot catalog alongside `/api/v1/platforms`. When
  `--fesdata3-writable` (or `--de25-parity-profile`) is enabled, FesOS
  persists core saves/ATA deltas under `fesdata3/saves/` (with read fallback
  to `FES/SAVES/`) and Tenfoot preferences under `fesdata3/fesos/prefs.json`
  (seeding from `FES/PREFS.JSON` or Linux `fogcast/state/FogCast/tenfoot.json`
  when absent).

## Switching OSes

- **Serial console override at boot (2s window):** During the 2-second
  autoboot countdown on UART1 (`ttyS0`, `0x10c02100`, 115200 8N1), press `l`
  for Linux or `f` for FesOS (one-shot, overriding `BOOT.CFG` for that boot).
- **From DE25 Linux:**
  ```sh
  fes-os-select status
  fes-os-select select fesos --reboot          # one-shot next boot into FesOS
  fes-os-select select fesos --persist --reboot # persistent default
  fes-os-select ack                              # consume next=linux manually (automatic via S31fes-dualboot)
  ```
- **From FesOS:**
  - **UART1 serial (`ttyS0`):** Press `Ctrl-B` (`0x02`) to stop any running
    core, park MENU, write `next=linux`, quiesce SD, and issue a PSCI system
    reset. `Ctrl-]` (`0x1d`) opens the UART System Shell instead; see
    [DE25 embedded OS](design/de25-embedded-os.md).
  - **HTTP `agentapi` (opt-in network profile):** `GET /v1/boot/os` returns
    `{active, default, next, source}` (bearer-token authenticated);
    `POST /v1/boot/os` accepts
    `{"target":"linux"|"fesos","persist":bool,"reboot":bool}`.

## Build and verify the dual-boot SD image

Requires `FES_EXPERIMENTAL_DE25_EMBEDDED=1`, `mtools` (`mcopy`, `mmd`,
`mdir`), and `dosfstools` (`fsck.fat`):

1. Build the EL3 trampoline (`platform/embedded/dualboot/trampoline/build.py`):
   ```sh
   FES_EXPERIMENTAL_DE25_EMBEDDED=1 python3 platform/embedded/dualboot/trampoline/build.py --output out/trampoline
   ```
2. Build the Dual-Boot Selector U-Boot FIT
   (`platform/embedded/firmware/build_terasic_uboot.py --dualboot-selector --trampoline-build out/trampoline ...`).
3. Assemble and verify the dual-boot SD image (`--linux-image`,
   `--selector-uboot-build`, `--fesos-uboot-build`, optional
   `--fesos-staging`, optional `--boot-splash <path>` override or
   `--no-boot-splash` opt-out, `--default-os linux|fesos`):
   ```sh
   FES_EXPERIMENTAL_DE25_EMBEDDED=1 make de25-dualboot-image \
     DE25_DUALBOOT_ARGS="--linux-image /abs/linux.img --selector-uboot-build /abs/selector --fesos-uboot-build /abs/tamago --fesos-staging /abs/staging"
   FES_EXPERIMENTAL_DE25_EMBEDDED=1 make verify-de25-dualboot-image \
     DE25_DUALBOOT_ARGS="--linux-image /abs/linux.img --selector-uboot-build /abs/selector --fesos-uboot-build /abs/tamago --fesos-staging /abs/staging"
   ```
   Output lands in `out/de25-nano-dualboot/` (`de25-nano-dualboot.img` +
   `dualboot-image.json`) unless overridden via `DE25_DUALBOOT_OUTPUT`. When
   the input Linux card lacks `/splash.rbf`, assembly stages
   [`sources/misteross/sealed/fes-de25-splash.core.rbf`](../sources/misteross/sealed/fes-de25-splash.core.rbf)
   by default (unless `--no-boot-splash` is passed); when the Linux card
   already carries `/splash.rbf`, default assembly preserves it unchanged.
   Selector U-Boot loads `/splash.rbf` through EL3 `FES_DUALBOOT_SMC_SPLASH`
   before the 2-second boot prompt so both FesOS and Linux display the
   720p60 HDMI loading screen early without changing QSPI or FesOS BL31
   containment.

## Physical hardware qualification

Bare-metal FesOS needs exact-head HIL on a DE25 kit (J8G `TRWU8J8G` or CBL
`TRWU8CBL`), the same as Linux. A flaky result is investigated and rerun,
not waived. Claim the kit through `de25_pool.py --wait --run`. Restore
follows that kit's serial-bound record
(`~/fes-hil/baselines/current-restore-de25-<SERIAL>.json`; J8G still accepts
the legacy `current-restore-de25.json` name). See
[DE25 kit HIL](de25-kit-hil.md).

Card build, slot update (`FES/UPLOAD.BIN` / `UPLOAD.BAK`) and kit claim:
[kit provisioning](ops/kit-provisioning.md).

The first dual-boot qualification on J8G (`de25-j8g`, serial `TRWU8J8G`,
2026-12-07..08) used the untouched Linux HPS-first QSPI
(`linux-boot.hps.jic`) and a verified dual-boot SD bench image
(`de25-nano-dualboot.img` SHA-256
`8c595b50f55f9a1dd1a75d9f09660a8523dfab2f28902db2bf4387a93d948f67`, selector
FIT `/u-boot.itb` SHA-256
`2b30f2f4aa77c4987c80c14c3711ae72123b506f25db6b4fa439707ed8e60c01`, Tenfoot
`FES/UPLOAD.BIN` SHA-256
`ee539c789041714ee69b1d601c7134c1f4ca70fa520a611069031cf3de004ff1`):

- **Cold-boot selector & Linux fallback:** Cold reset booted `/u-boot.itb`,
  checked `FES/BOOT.CFG` (`default=linux`, `next=`), and fell back cleanly
  to `/FES/LINUX.ITB`; on Linux return from `Ctrl-B` (`next=linux`),
  `S31fes-dualboot` cleared the one-shot override (`next=""`).
- **Tenfoot/MENU round-trip (`Ctrl-B`):**
  `fes-os-select select tamago --reboot` booted `FES/UPLOAD.BIN`, cleared
  `next=tamago` (`FES_NATIVE_BOOT_CFG_CLEARED next=tamago`), configured the
  FPGA with `MENU.FCP`, started Tenfoot (`FES_NATIVE_TENFOOT_BEGIN`), and
  responded to UART `Ctrl-B` (`0x02`) via `ParkMenuWithStorage` ->
  `FES_NATIVE_BOOT_SWITCH_REBOOT target=linux` -> clean Linux boot with
  `next=""`.
- **Fresh `ZX81` SD install + launch + in-core `Ctrl-B`:** Starting from an
  empty library (`/media/fat/FES/{INSTALLED,CONTENT}` absent), UART
  navigation (`Settings -> Updates -> Systems -> ZX81 -> Install`) persisted
  `ZX81` to SD, launched `ZX81` (`generation=2`, `CoreID=fes.zx81`,
  `ABI=fes.computer` `1.0`), verified live silicon Z80 execution
  (`FES_NATIVE_CORE_FETCH`, `Cycles: 9542`, `Address: 975`), and exited on
  in-core `Ctrl-B` (`action=stop state=running` -> SDM MENU restore ->
  `action=quit state=ready` -> `ParkMenuWithStorage` -> Linux return) with
  `/media/fat/FES/INSTALLED/*.JSN` and `/media/fat/FES/CONTENT/*.BIN` intact.
- **Paired-Ethernet `agentapi` `GET`/`POST /v1/boot/os` round-trip:** Using
  the paired-MENU Ethernet build (`de25-nano-dualboot.img` SHA-256
  `3b062ef5a275b9fe10f66778caf87b1d9e1c1e7c92f44b4117c1a8949e7abf8e`,
  `FES/UPLOAD.BIN` SHA-256
  `7238455d9070148f3d1060a76f8a4d20e282b34fdb35b86595058299b16d8482`)
  provisioned with `FES/AGENT.JSN` and `FES/BOOTSEED.BIN`
  (`stage-installer --agent-config`) on a 1000BASE-T link: FesOS rotated
  `FES/BOOTSEED.BIN`, acquired the EL3 MAC grant
  (`FES_NANO_MENU_MAC_ACQUIRE`), obtained a DHCPv4 lease
  (`FES_NATIVE_NETWORK_DHCP`), served anonymous/authenticated
  `GET /v1/health`, authenticated `GET /v1/kit/lease`, rejected
  unauthenticated `GET /v1/boot/os` (`401`), persisted a non-reboot
  `POST /v1/boot/os` (`RunWithStorage` MAC pause -> MENU close ->
  `FES/BOOT.CFG` write -> MENU restore -> MAC/DHCP resume, read back via
  `GET /v1/boot/os`), and executed
  `POST /v1/boot/os {"target":"linux","persist":false,"reboot":true}`
  (`FES_NATIVE_BOOT_SWITCH_HTTP_REBOOT` -> `FES_NANO_MENU_MAC_STOP` ->
  `ParkMenuWithStorage` -> clean Linux return with `next=""`).
- **Hardware issues resolved during that qualification:** RC28 sticky
  `debugrst | csdaprst` cold-cause bits (`#46`), `hps_context.py`
  `fes_de25_computer` `1.0`/`1.1` ABI minor support (`#57`),
  `ParkMenuWithStorage` SD resume across closed-bridge `Ctrl-B` (`#61`),
  and unclaimed shared USB allowance in ROM/tape step guards under
  `--tenfoot-uart-only` (`#68`).
- **One-shot `FES/BOOT.CFG` clear paths (`#380`, `#514`):** Modern selector
  U-Boot (`platform/embedded/dualboot/uboot/cmd_fesdualboot.c`) clears
  one-shot `next=fesos` before jumping to FesOS and logs
  `FES dual-boot: cleared one-shot next in FES/BOOT.CFG`; older selectors
  leave `ClearNextIfTarget` in
  `platform/embedded/fesos/cmd/fpgaload/tenfoot.go` to log
  `FES_NATIVE_BOOT_CFG_CLEARED next=fesos`. The tracked 2B HTTP/UART smoke
  ([scripts/powerboat/verify_fesos_2b.py](../scripts/powerboat/verify_fesos_2b.py))
  accepts either marker and verifies `next=""` via both `GET /v1/boot/os`
  and live `FES/BOOT.CFG` after boot.
- **ADR 0004 Contract 5 OS-conformance checks:**
  `scripts/powerboat/verify_fesos_2b.py` checks all 8 OS-contract surfaces
  ([forward plan contract 5](plans/forward-plan.md#contract-5-the-os-contract))
  and records `score.contract5` in `verdict.json`: `load_bitstream`,
  `map_granted_memory`, `scan_out_frame` (`GET /v1/display/frame`),
  `read_input` (`GET/POST /v1/development/input*`), `mount_data`
  (`GET /v1/storage/data-partition`), `select_boot_slot`, `kick_watchdog`
  (advancing `/v1/diagnostics` kick count across core load/stop), and
  `bring_up_network`.

OS images for both paths follow update channels
([ADR 0012](adr/0012-os-images-follow-update-channels.md)):
`de25-nano.linux` and `de25-nano.fesos`.

See also: [DE25-Nano Linux platform](de25-linux.md),
[Native SD launcher guide](../platform/embedded/nano/launcher.md), and
[Embedded architecture](../platform/embedded/ARCHITECTURE.md).
