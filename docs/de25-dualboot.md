# DE25-Nano Zero-QSPI Dual-Boot (Linux + TamaGo)

The Zero-QSPI Dual-Boot system allows bare-metal TamaGo ([platform/embedded](../platform/embedded/README.md)) and AArch64 Linux ([DE25-Nano Linux](de25-linux.md)) to coexist on a single DE25-Nano SD card using the stock Linux HPS-first QSPI (`linux-boot.hps.jic`), without QSPI re-flashing or JTAG intervention when switching OSes.

> [!NOTE]
> **Qualification status:** All components (EL3 trampoline, PIO selector U-Boot, `FES/BOOT.CFG` parsers, TamaGo storage/network/serial switchers, Linux `fes-os-select`, and dual-boot SD image assembly/verification) pass off-board host, C UB-sanitizer, AArch64 static binary, and Go `-race` verification. Physical DE25-Nano hardware dual-boot cycling and Kit D25 Linux HIL remain pending.

## Architecture

Because the existing Linux HPS-first QSPI (`SPL`) always authenticates and loads `/u-boot.itb` from FAT32 partition 1, dual-boot keeps the QSPI binary unchanged and replaces `/u-boot.itb` on partition 1 with a minimal PIO-only Dual-Boot Selector FIT:

```mermaid
flowchart TD
    QSPI["Existing Linux HPS-first QSPI SPL\n(untouched)"] --> SelFIT["/u-boot.itb\n(EL3 Trampoline + Selector U-Boot FIT)"]
    SelFIT --> UART["2s UART1 Abort Check\n('l'=Linux, 't'=TamaGo)"]
    SelFIT --> CFG["Read /FES/BOOT.CFG\n(format=1, default=linux|tamago, next=...)"]
    UART --> Decide["Decision + Safety Checks"]
    CFG --> Decide
    Decide -->|"cold_ready==1 AND target==tamago\nAND valid /FES/UPLOAD.BIN"| Tamago["Trampoline in OCRAM 0x40000..0x4A000\n-> TamaGo BL31 + U-Boot + fes-entry (/FES/UPLOAD.BIN)"]
    Decide -->|"default / cold_ready==0 /\nmissing or invalid UPLOAD.BIN"| Linux["Vendor Linux FIT (/FES/LINUX.ITB)\n-> Kernel + /dev/mmcblk0p2"]
```

### Key Components

| Layer | Location | Responsibility |
| --- | --- | --- |
| **EL3 Dual-Boot Trampoline** | [trampoline](../platform/embedded/dualboot/trampoline/build.py) | Position-independent/static non-PIE AArch64 EL3 relocator living strictly in OCRAM `0x40000..0x4C000`. Preserves TF-A `bl31_params` (`x0`) on first entry and cleanly boots either Linux or TamaGo without touching DDR targets (`0x80000000` / `0x80200000`). |
| **PIO Selector U-Boot** | [uboot selector](../platform/embedded/dualboot/uboot/selector.c) | Stripped U-Boot (`env nowhere`, `FAT write`/`QSPI`/`DMA`/`NET` disabled) packaged into `/u-boot.itb`. Evaluates `BOOT.CFG` + 2s `UART1` (`ttyS0`, `0x10c02100`, 115200 8N1) override, verifies `cold_ready == 1` (`L4WD`/cold reset checks) and `/FES/UPLOAD.BIN` headers/`fes,*` metadata, then invokes `fesdualboot`. |
| **Linux Switcher** | [fes-os-select](../platform/cmd/fes-os-select/main.go) | Built for `aarch64` into `/usr/sbin/fes-os-select` on managed DE25 images. Validates target FITs before atomically rewriting `/FES/BOOT.CFG`; `S31fes-dualboot` runs `fes-os-select ack` on startup to consume `next=linux`. |
| **TamaGo Switcher & Policy** | [bootconfig](../platform/embedded/tamago/bootconfig/bootconfig.go), [DualBootAppliancePolicy](../platform/embedded/tamago/storagepolicy/policy.go) | Swappable-card FAT32 write access blocking writes/renames/deletes to boot FITs, Linux assets, and `/fogcast/*` while clearing one-shot `next=tamago` on startup and switching back to Linux via `Ctrl-B` (`0x02` on UART1) or `GET`/`POST /v1/boot/os` (`agentapi`). |
| **SD Image Assembler** | [dualboot_image.py](../platform/embedded/nano/dualboot_image.py) | Converts a regular Linux SD card image into a verified dual-boot card image while proving MBR and non-FAT ext4 partitions (`0x83`) remain bit-identical. |

## Boot Selection Contract (`/FES/BOOT.CFG`)

`/FES/BOOT.CFG` lives on FAT32 partition 1 with a strict 256-byte cap, plain ASCII `key=value` lines (ignoring blank and `#` comment lines, rejecting control/non-ASCII/duplicate/unknown keys):

```ini
format=1
default=linux
next=
```

- `format`: required, must be `1`.
- `default`: required, `linux` or `tamago`.
- `next`: optional (one-shot override), empty, `linux`, or `tamago`.
- **Automatic fail-safe to Linux:** Missing or malformed `/FES/BOOT.CFG`, non-cold resets (`cold_ready == 0`), or missing/invalid `/FES/UPLOAD.BIN` always fall back to booting Linux from `/FES/LINUX.ITB`.
- **Startup clearing:** Both OSes clear their own one-shot `next=<os>` override on startup while leaving persistent `default` intact: TamaGo clears `next=tamago` after reading startup config (when writable appliance storage is enabled), and DE25 Linux runs `/etc/init.d/S31fes-dualboot` -> `/usr/sbin/fes-os-select ack --boot-dir /media/fat` to clear `next=linux` (staying inert when `/media/fat/FES/BOOT.CFG` is absent).

## Switching OSes

- **Serial console override at boot (2s window):** During the 2-second autoboot countdown on UART1 (`ttyS0`, `0x10c02100`, 115200 8N1), press `l` for Linux or `t` for TamaGo (one-shot, overriding `BOOT.CFG` for that boot).
- **From DE25 Linux:**
  ```sh
  fes-os-select status
  fes-os-select select tamago --reboot          # one-shot next boot into TamaGo
  fes-os-select select tamago --persist --reboot # persistent default
  fes-os-select ack                              # consume next=linux manually (automatic via S31fes-dualboot)
  ```
- **From TamaGo:**
  - **UART1 serial (`ttyS0`):** Press `Ctrl-B` (`0x02`) to cleanly stop any running core, park MENU, write `next=linux`, quiesce SD, and issue a PSCI system reset.
  - **HTTP `agentapi` (opt-in network profile):** `GET /v1/boot/os` returns `{active, default, next, source}` (bearer-token authenticated); `POST /v1/boot/os` accepts `{"target":"linux"|"tamago","persist":bool,"reboot":bool}`.

## Build and Verify the Dual-Boot SD Image

Requires `FES_EXPERIMENTAL_DE25_EMBEDDED=1`, `mtools` (`mcopy`, `mmd`, `mdir`), and `dosfstools` (`fsck.fat`):

1. Build the EL3 trampoline (`platform/embedded/dualboot/trampoline/build.py`):
   ```sh
   FES_EXPERIMENTAL_DE25_EMBEDDED=1 python3 platform/embedded/dualboot/trampoline/build.py --output out/trampoline
   ```
2. Build the Dual-Boot Selector U-Boot FIT (`platform/embedded/firmware/build_terasic_uboot.py --dualboot-selector --trampoline-build out/trampoline ...`).
3. Assemble and verify the dual-boot SD image (`--linux-image`, `--selector-uboot-build`, `--tamago-uboot-build`, optional `--tamago-staging`, `--default-os linux|tamago`):
   ```sh
   FES_EXPERIMENTAL_DE25_EMBEDDED=1 make de25-dualboot-image \
     DE25_DUALBOOT_ARGS="--linux-image /abs/linux.img --selector-uboot-build /abs/selector --tamago-uboot-build /abs/tamago --tamago-staging /abs/staging"
   FES_EXPERIMENTAL_DE25_EMBEDDED=1 make verify-de25-dualboot-image \
     DE25_DUALBOOT_ARGS="--linux-image /abs/linux.img --selector-uboot-build /abs/selector --tamago-uboot-build /abs/tamago --tamago-staging /abs/staging"
   ```
   Output lands in `out/de25-nano-dualboot/` (`de25-nano-dualboot.img` + `dualboot-image.json`) unless overridden via `DE25_DUALBOOT_OUTPUT`.

See also: [DE25-Nano Linux platform](de25-linux.md) and [Native SD launcher guide](../platform/embedded/nano/launcher.md).
