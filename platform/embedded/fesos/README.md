# Native Go embedded base (`fesos/`)

This module (`github.com/fes-system/fes/platform/embedded/fesos`) contains the
bare-metal AArch64 FesOS sources (FesOS is built on the TamaGo
framework), board BSPs (`qemuvirt` and `de25nano`),
device drivers, Tenfoot launcher wiring, and QEMU regression harnesses.

- **System architecture, boot chain & delegation diagrams:**
  [../ARCHITECTURE.md](../ARCHITECTURE.md)
- **DE25-Nano SD launcher workflow:** [../nano/launcher.md](../nano/launcher.md)
- **Board selection & schema-8 handoff:** [board/README.md](board/README.md)
- **DE25 Dreamcast discs, video and controls** are covered in the
  [native launcher guide](nativefabric/README.md#dreamcast-on-de25).

The DE25 HDMI+PR shell can start the PC286 with a staged, per-game ATA disk.
The guest stays held while the disk service prepares the saved or base boot
sector and commits the disk, and the service is
flushed after accepted HPS requests drain and before the shell releases its
HPS window. The switch request and
current hardware qualification are described in [DE25 PR-shell personas](../../../docs/de25-pr-shell-personas.md).

## Toolchain setup

The TamaGo framework and its modified Go compiler are pinned to **1.26.5** in
[toolchain.lock.toml](toolchain.lock.toml) (stock Go cannot build
`GOOS=tamago`). Extract the verified archive under
`out/embedded-base-tools/tamago`, download modules, and build the host fixture:

```sh
cd platform/embedded/fesos
GOTOOLCHAIN=local \
GOMODCACHE="$PWD/../../../out/embedded-base-tools/tamago/mod" \
../../../out/embedded-base-tools/tamago/usr/local/tamago-go/bin/go mod download
cd ../../..
(cd sources/FogCast && GOWORK=off go build \
  -o ../../out/embedded-base-tools/fogcast-host ./cmd/fogcast-embedded-host)
```

`run.py` requires Python 3, `qemu-system-aarch64` with `ramfb`, and `mtools`.
It writes only under a fresh `out/` directory and builds with `GOPROXY=off`,
`GOSUMDB=off`, `GOTOOLCHAIN=local`, and `-mod=readonly`.

## Entrypoints and suites (`run.py`)

| Target | Board(s) | What it exercises |
| --- | --- | --- |
| `probe` | `qemu`, `de25-nano` | Minimal EL1 CPU, timer, and GC sanity check |
| `mapcheck` | `qemu` | EL1 page-table / `arm64map` verification |
| `fabric` | `qemu` | `fabricmodel` + `sdm.ConfigModel` lifecycle checks |
| `keyboard` | `qemu` | xHCI + shared HID keyboard decoder |
| `display` | `qemu` | `ramfb` + `gfx.Software` framebuffer output |
| `storage` | `qemu`, `de25-nano` | FAT32 mount, CoW `ReplaceFile`, and owned SD storage |
| `packages` | `qemu` | Format-2/3/4 archive validation (`corepackage.RetainArchive`) on FAT32 |
| `admission` | `qemu` | `runtimeadmission` Go parity against host C++14 `libmister-runtime` oracle + ROM linking |
| `network` (`--dhcp`) | `qemu` | VirtIO-net + `lneto` static/DHCPv4/DNSv4/SNTP + HTTP catalog |
| `tenfoot` | `qemu` | Two-boot Tenfoot UI + `ramfb` + USB keyboard + FAT32 prefs + FogCast host |
| `play` | `qemu` | Tenfoot Play/Return over `modelbackend` (ROMs, parts, errors, saves) |
| `programfetch` | `qemu` (manual) | `nativefabric.ProgramSource.Fetch` over VirtIO/`lneto` HTTP (not in default CI set) |
| `fpgaload` | `de25-nano` | Full DE25-Nano Tenfoot launcher image (paired MENU, USB, FAT32, EL3 SMCs) |

Every `fpgaload` Tenfoot build, UART-only (`de25tenfootserial`) included, opens the Home room (`example.home`). Its `FES_NATIVE_TENFOOT_STATE` line lists the catalog titles, with focus on the program the open room publishes.

### Example: Tenfoot two-boot QEMU regression

```sh
python3 platform/embedded/fesos/run.py tenfoot \
  --compiler out/embedded-base-tools/tamago/usr/local/tamago-go/bin/go \
  --qemu /path/to/qemu-system-aarch64 \
  --output out/native-go-system
```

`cmd/tenfoot` opens the built-in Home (`example.home`). The run waits for
Home to show the host's catalog, moves its GAMES shelf with Right, widens the
safe area with `=` (or narrows it with `-` at the 20% limit), and checks that
the saved safe area is on FAT32 and shown again after the second boot. Add
`--interactive --display sdl --disk out/my-boot.img` for interactive use
(`--input uart` selects serial input instead of USB).

## Runtime admission of verified packages

`run.py admission` connects retained archives to the software fabric lifecycle
and checks pure-Go [runtimeadmission](../../de25runtime/runtimeadmission/README.md) against the
host C++14 oracle
([../runtime/admission_oracle.cpp](../runtime/admission_oracle.cpp)) built from
`libmister-runtime`'s `OpenCorePackage` and `CheckCoreCompatibility`:

```sh
python3 platform/embedded/fesos/run.py admission \
  --compiler out/embedded-base-tools/tamago/usr/local/tamago-go/bin/go \
  --qemu /path/to/qemu-system-aarch64 \
  --output out/native-runtime-admission

FES_ADMISSION_FIXTURES="$PWD/out/native-runtime-admission/package-fixtures" \
  GOWORK=off go -C platform/de25runtime test -race \
  ./runtimeadmission ./fabricmodel
FES_ADMISSION_FIXTURES="$PWD/out/native-runtime-admission/package-fixtures" \
  GOWORK=off go -C platform/embedded/fesos test -race \
  ./admissioncheck
```

### Retained ROM linking and activation receipts

`run.py admission` also links format-3 firmware/cartridge and format-4
BIOS+cartridge synthetic Mistral RBF vectors in RAM via `Archive.LinkROMs` and
activates them through `LoadLinkedModel` with an opaque content-bound
`LinkedArchive` receipt (binding source digests/roles, sealed map, package, and
programmed digest). Post-retention FAT32 source mutations reject under the
original receipt.

## Tenfoot Play and return through the model

```sh
python3 platform/embedded/fesos/run.py play \
  --compiler out/embedded-base-tools/tamago/usr/local/tamago-go/bin/go \
  --qemu /path/to/qemu-system-aarch64 \
  --output out/native-tenfoot-play
```

Drives Play and Back from Home's GAMES shelf in `cmd/tenfoot` over QEMU USB
keyboard against [modelbackend](modelbackend/README.md) (normal launch/return, wrong ROM/receipt,
canceled preparation, identity recovery, failed save retry, and CPU/video parts
cases) without physical FPGA output. `play_support.py` finds each model title
on the shelf (two rows of five covers at 1280x720), presses Enter to play it,
and dismisses a refused launch with Escape.

### CPU/video parts in retained activation

`Archive.LinkROMs(ctx, sources, parts...)` accepts `PartInput` archives,
records `PartsComposition` and the pre-ROM overlay digest in the activation
receipt, and is exercised by `run.py play`. For the Nano held-ROM profile,
`fpgaload --selected-programs` requires `--firmware-rom IMAGE --rom-host-go
HOST_GO` to derive content-bound ROM receipts and export `FIRMWARE.BIN`,
`rom-selection.json`, `PROGRAM.JSN`, and `CORESEL.JSN`.

## Runtime contract and CI

- **Cooperative execution + GICv3 IRQs:** Single-core cooperative Go with
  bounded driver deadlines (renderer yields every 4 rows / 32 KiB copies).
  `cmd/tenfoot` and DE25-Nano `cmd/fpgaload` enable [gic](gic/README.md) GICv3
  + `WFI` idle (PPI 30) and device SPI wakeups.
- **DMA & storage:** DMA buffers come from uncached [dmaops](dmaops/README.md)
  or boot-pinned arenas (never the Go heap). [block](block/README.md) provides
  a lease-invalidating LRU write-through cache; [fat](fat/README.md) coalesces
  up to 64 KiB and updates `FES/PREFS.JSON` via copy-on-write `ReplaceFile`.
- **CI lane:** `scripts/ci_tamago.sh` and `scripts/fesos_ci.py` run host
  `go vet` + `-race` tests, dual-board cross-builds (`qemu` and `de25-nano`),
  and the 12 `DEFAULT_QEMU_PROGRAMS` runs (`probe`, `mapcheck`, `fabric`,
  `keyboard`, `display`, `packages`, `admission`, `network`, `network-dhcp`,
  `tenfoot`, `storage`, `play`; `programfetch` is manual/targeted).

## Package index

| Area | Packages |
| --- | --- |
| Nano orchestrator & FPGA | [nativefabric](nativefabric/README.md), [computer](../../de25runtime/computer/README.md), [scanout](scanout/README.md), [sdm](sdm/README.md), [fpgairq](fpgairq/README.md) |
| QEMU / host software model | [modelbackend](modelbackend/README.md), [fabricmodel](../../de25runtime/fabricmodel/README.md), [runtimeadmission](../../de25runtime/runtimeadmission/README.md) |
| Storage & packages | [packagestore](packagestore/README.md), [storagepolicy](storagepolicy/README.md), [osimage](osimage/README.md), [ota](ota/README.md), [fat](fat/README.md), [fatcheck](fatcheck/README.md), [block](block/README.md), [sdcontrol](sdcontrol/README.md), [sdhci](sdhci/README.md) |
| Input & USB | [input](input/README.md), [usb](usb/README.md), [usbcontrol](usbcontrol/README.md), [dwc2](dwc2/README.md), [cmd/usbcheck](cmd/usbcheck/README.md) |
| Networking | [network](network/README.md), [xgmac](xgmac/README.md), [maccontrol](maccontrol/README.md) |
| Board & core services | [board](board/README.md), [board/arm64map](board/arm64map/README.md), [gic](gic/README.md), [dmaops](dmaops/README.md), [display](display/README.md), [i2c](i2c/README.md), [adv7513](../../de25runtime/adv7513/README.md), [psci](psci/README.md), [rtc](rtc/README.md), [wdt](wdt/README.md) |


### DE25 MiSTer cartridges

Tenfoot reads the live cartridge flag from the current shell session. A
completed FileIO transfer sets it. An empty core launch leaves it clear.
The Mega Drive, Nintendo 64 and Neo Geo AES surrounds use this flag for
the cartridge icon. The artwork does not select a BIOS.

The N64 package declares `fes.gamepad.analog` 1.0. Its left stick uses
the N64 octagon, and its right stick follows the core's joystick labels.
Neo Geo takes the host's `FESNEO1` container. Library-bound streams
can carry up to 160 MiB including BIOS and audio, matching Linux. Anonymous
streams retain the 32 MiB limit. Large uploads also check free heap space
before staging. FesOS returns a cache-full error when the live heap and
cartridge would exceed 160 MiB together. The shell checks its BIOS,
section sizes and SDRAM capacity before starting the indexed downloads.
The container selects AES or MVS. Large transfers service the watchdog
after each completed chunk and keep a separate overall deadline.
