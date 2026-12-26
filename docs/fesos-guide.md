# FesOS on DE25-Nano

Practical user and developer guide for FesOS, the bare-metal FES OS on
DE25-Nano. FesOS is written in Go on the
[TamaGo](https://github.com/usbarmory/tamago) framework; `tamago` in build
tags, `GOOS` and the compiler name refers to that framework. Architecture, boot-chain wiring and the OS-contract exit gate
live in [DE25 embedded OS](design/de25-embedded-os.md). Dual-boot with
Linux is [de25-dualboot.md](de25-dualboot.md). The SD launcher build is
[platform/embedded/nano/launcher.md](../platform/embedded/nano/launcher.md).
The System Shell command list is
[platform/embedded/fesos/shell/README.md](../platform/embedded/fesos/shell/README.md).

FesOS is the intended primary DE25 OS
([ADR 0004](adr/0004-de25-fesos-primary-linux-backup.md)). DE25 Linux
stays the backup and recovery path.

## Build interlock

`platform/embedded/experiment.py` refuses a Linux-free DE25 build unless
`FES_EXPERIMENTAL_DE25_EMBEDDED` is exactly `1`. Host `go test` runs need
no opt-in and open no hardware.

These Makefile targets call that check:

| Target | Interlock |
| --- | --- |
| `make embedded` | `experiment.py`, then `platform/embedded/fesos/run.py` |
| `make de25-embedded-image` | `experiment.py`, then `launcher_image.py` |
| `make de25-dualboot-image` | `experiment.py`, then `dualboot_image.py` |
| `make verify-de25-dualboot-image` | `dualboot_image_verify.py` calls `require_experiment` |

`make verify-de25-embedded-image` runs `launcher_image_verify.py` only.
That verifier does not call `experiment.py`. `run.py` still refuses a
QEMU or Nano build without the same environment value.

```sh
FES_EXPERIMENTAL_DE25_EMBEDDED=1 make embedded EMBEDDED_ARGS="--help"
```

## Building and booting

Toolchain setup (TamaGo Go 1.26.5, modules, FogCast embedded host) is in
[platform/embedded/fesos/README.md](../platform/embedded/fesos/README.md).
`run.py` requires Python 3, `qemu-system-aarch64` with `ramfb`, and
`mtools`. It writes only under a fresh `out/` directory.

### SD launcher image

Stage launcher files, then assemble and verify the SD image. From the
repository root, with mtools on `PATH`:

```sh
export DE25_EMBEDDED_ARGS="--uboot-build /absolute/native-uboot \
  --entry-build /absolute/native-entry --native-build /absolute/native-sdk \
  --recovery-kit /absolute/recovery-kit --launcher-staging /absolute/new-launcher-staging"
FES_EXPERIMENTAL_DE25_EMBEDDED=1 make de25-embedded-image
make verify-de25-embedded-image
```

`launcher_image.py` requires `--uboot-build`, `--entry-build`,
`--native-build`, `--recovery-kit`, `--launcher-staging` and `--output`.
The Makefile supplies `--output` from `DE25_EMBEDDED_OUTPUT` (default
`out/de25-nano-embedded`). Assembly writes `native-launcher-sd.img` and
`result.json`. Staging, pairing with FogCast, USB input modes and
verification details are in
[launcher.md](../platform/embedded/nano/launcher.md).

### Dual-boot card

One SD card can hold FesOS and DE25 Linux. The stock Linux HPS-first
QSPI stays in place. Switching OS does not reflash QSPI. Build and
selector behaviour are in [de25-dualboot.md](de25-dualboot.md).

`--de25-parity-profile` on a Nano `fpgaload` build with `--menu-project`
and owned SD expands dual-boot parity defaults, including `--pr-shell`
when the profile's SD control is `fes-owned-sd-pio-v1`. Shared USB then
defaults to `multi` unless `--c64-disk-swap` is set, in which case it
defaults to `boot-keyboard`. `--pr-shell` alone opts in to the persistent
HDMI+PR shell (`de25-hdmi-pr-shell-v1`). Persona switching is
[DE25 PR-shell personas](de25-pr-shell-personas.md). `--display-modes` offers
the experimental 50 Hz output setting in Tenfoot. It cannot be
combined with `--hdmi-bus`, whose driver announces 60 Hz.

SD boot trials need no separate human approval. Flash, JTAG and QSPI
writes still need the owner's direct message. Exact-head DE25 kit HIL
for `platform/embedded/` changes claims a kit through
`de25_pool.py --wait --run` ([DE25 kit HIL](de25-kit-hil.md)).
Card build, dual-boot slot update and kit registration:
[kit provisioning](ops/kit-provisioning.md).

## Local UART and HDMI System Shell

The kit UART is 115200 8N1. Periodic `FES_NATIVE_MENU_STATE` telemetry
prints on that console while Tenfoot runs.

- **UART System Shell.** Press `Ctrl-]` (`0x1d`) in Tenfoot. Telemetry
  is muted until `exit`. `Ctrl-B` keeps the dual-boot switch-to-Linux
  shortcut.
- **HDMI System Shell.** Launch **System Shell** from **Home → Systems →
  Utilities**, **Settings → About → Diagnostics → System shell**, or
  `Ctrl-Alt-T` on an attached USB or Bluetooth keyboard. Type `exit`,
  `Ctrl-D`, `Escape` or `Ctrl-]` to close. Gamepad `B` closes; `Up`/`Down`
  scrolls.
- **Rescue fallback.** On a startup, network or runtime panic, a
  non-auto-reboot build drops into the UART rescue shell (`dmesg`,
  `boot`, `net`, `reboot`). Auto-reboot builds (`--panic-reboot`, and
  `--de25-parity-profile`) pause 5 seconds waiting for `Ctrl-]` before
  resetting.

Useful shell commands include `status` (`diag`), `dmesg`, `net`, `ntp`,
`usb`, `hdmi`, `core`, `packages`, `boot`, `screenshot` and `reboot`.
The full command list is in the
[shell README](../platform/embedded/fesos/shell/README.md).

## Kit lease, diagnostics and dual-boot HTTP

A paired launcher serves FogCast's target HTTP API. Unauthenticated
callers are refused on authenticated routes. `GET /v1/health` is
unauthenticated. FogCast discovers `_fogcast._tcp.local.`, authenticates
health, matches the target UUID, then reads `GET /v1/kit/lease` and
`GET /v1/status`. The local launcher reports owner `native-tenfoot`.

Kit control routes on FesOS (`platform/embedded/fesos/agentapi/`):

| Route | Effect |
| --- | --- |
| `GET /v1/kit/lease` | Current lease |
| `POST /v1/kit/claim` | Claim the kit |
| `POST /v1/kit/renew` | Renew the lease |
| `POST /v1/kit/release` | Release the lease |
| `POST /v1/kit/takeover` | Take over the lease |
| `GET /v1/kit/maintenance` | Maintenance reservation |
| `POST /v1/kit/maintenance/start` | Start maintenance |
| `POST /v1/kit/maintenance/end` | End maintenance |
| `POST /v1/kit/maintenance/resume` | Resume after maintenance |
| `POST /v1/kit/reboot` | Reboot the kit |

There is no `/v1/kit/stop`. Stopping a running session is `POST /v1/stop`.

Diagnostics and related reads:

| Route | Effect |
| --- | --- |
| `GET /v1/health` | Unauthenticated health |
| `GET /v1/status` | Session and target status |
| `GET /v1/diagnostics` | Structured controller, HTTP, mDNS and driver snapshot |
| `GET /v1/logs` | Console log ring |
| `GET /v1/kit/debug/events` | Flight-recorder events, when that recorder is wired |

Dual-boot selector:

| Route | Effect |
| --- | --- |
| `GET /v1/boot/os` | Active, default and next OS |
| `POST /v1/boot/os` | Select `linux` or `fesos` (`target`, `persist`, `reboot`) |
| `POST /v1/boot/upload` | A/B upload trial, when that path is wired |

HDMI+PR shell and CPU-HDMI routes are listed in
[DE25 PR-shell personas](de25-pr-shell-personas.md). Durable package
install is [kit core library](kit-core-library.md)
(`GET`/`POST /v1/core-packages`, `PUT /v1/core-selections/{core_id}`).

## Catalog client

FesOS runs an in-process Catalog v2 client
(`platform/embedded/fesos/nativecatalog`). On a networked `fpgaload`
boot it starts with the official source
`https://catalog.fes-system.org/v2/{channel}` (`stable`, `nightly` or
`experimental`). Extra sources persist on writable FESDATA3 as
`fesos/catalog-sources.json`. Installed rooms live under `rooms/`;
themes under `themes/`.

The client refuses to fetch until the wall clock is synchronized
(`wall clock not synchronized yet`). Tenfoot installs a core through
`InstallCore`. Catalog firmware and disks
([ADR 0014](adr/0014-firmware-from-the-catalog.md)) are not stored by
FesOS yet; the kit keeps its bundled firmware files until that store
exists.

`stage-installer --catalog-index` / `--catalog-signature` can write
`FES/COREINFO.JSN` from a signed catalog index so Tenfoot shows names,
families and release scope. Without that file, Tenfoot lists installed
cores with no catalog copy. A core the index does not list shows only
under **Show all cores**.

## V2 content cache

When appliance storage is available, `fpgaload` attaches a V2 content
cache on FESDATA3 (`cmd/fpgaload/content_mesh.go`). Defaults:

| Constant | Value |
| --- | --- |
| Root | `fogcast/cache` (Linux path `/media/fat/fogcast/cache`) |
| Max cached ROM size | 2 GiB |
| Free-space reserve | 32 MiB |

Authenticated routes:

| Route | Effect |
| --- | --- |
| `GET /v2/cache` | Cache index |
| `GET /v2/cache/{system}/{sha256}` | Probe one object |
| `PUT /v2/cache/{system}/{sha256}` | Store one `application/octet-stream` object |
| `GET /v2/hostless/identity/{game_id}` | Hostless identity for a game |

Mesh content routes (`/v1/mesh/content/*`) attach on the same storage
when a target ID is present.

## USB-fault headless behaviour

Shared USB is required on selected Tenfoot builds
(`owned-shared-usb-pio-v1`). Input mode is `--shared-usb-input`
`boot-keyboard`, `gamepad` or `multi`.

On `input=multi` only, three startup failures fall back to headless
input and keep booting:

| Serial marker | Meaning |
| --- | --- |
| `FES_NATIVE_SHARED_USB UNAVAILABLE input=multi reason=controller-absent fallback=headless` | USB controller not ready at acquire |
| `FES_NATIVE_SHARED_USB UNAVAILABLE input=multi reason=driver-error fallback=headless` | Driver start failed |
| `FES_NATIVE_SHARED_USB UNAVAILABLE input=multi reason=no-vbus fallback=headless` | No VBUS |

`boot-keyboard` and `gamepad` still fail the boot on those errors.
`--tenfoot-uart-only` leaves USB unclaimed and uses UART input.
A successful claim prints `FES_NATIVE_SHARED_USB READY`.

CBL (`TRWU8CBL`) has had a USB fault since 2026-12-15, so its HDMI
capture is unusable. Non-video DE25 jobs prefer CBL; video jobs default
to J8G ([DE25 kit HIL](de25-kit-hil.md)).

## Where to go next

| You want to… | Read |
| --- | --- |
| Architecture and OS-contract gate | [DE25 embedded OS](design/de25-embedded-os.md) |
| Contract 5 OS-conformance verification (`score.contract5`) | [de25-dualboot.md](de25-dualboot.md) (`scripts/powerboat/verify_fesos_2b.py`) |
| Dual-boot selector and `BOOT.CFG` | [de25-dualboot.md](de25-dualboot.md) |
| Stage and assemble the SD launcher | [launcher.md](../platform/embedded/nano/launcher.md) |
| HDMI+PR personas and CPU-HDMI | [DE25 PR-shell personas](de25-pr-shell-personas.md) |
| Kit claim, restore and HIL | [DE25 kit HIL](de25-kit-hil.md) |
