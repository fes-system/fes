# DE25 embedded OS (FesOS)

Bare-metal FesOS and DE25 Linux are co-equal first-class OSes on DE25-Nano
([ADR 0018](../adr/0018-de25-dual-os-parity.md), superseding
[ADR 0004](../adr/0004-de25-fesos-primary-linux-backup.md)). The implementation lives in
[`platform/embedded/fesos/`](../../platform/embedded/fesos/README.md).
Boot-chain wiring is in
[ARCHITECTURE.md](../../platform/embedded/ARCHITECTURE.md). Dual-boot with
Linux is [de25-dualboot.md](../de25-dualboot.md). Day-to-day build,
boot, UART and HDMI System Shell, kit lease, catalog, content cache and
USB-fault behaviour are in [FesOS on DE25-Nano](../fesos-guide.md).

Native Go, CPU entry, BL31, SPL/U-Boot, and image builds run directly with no
experimental environment opt-in (Contract 5 and automated DE25 HIL are live on Powerboat).
Host `go test` runs touch no hardware.

The October 2026 feasibility study that preceded this stack is retained as
history in the [29 October 2026 validation record](../validation/2026-10-29-de25-embedded-os/README.md)
and the [13 November 2026 opt-in publication record](../validation/2026-11-13-de25-embedded-opt-in/README.md).
Those records describe the experiment at those dates. This page describes
the current FesOS appliance.

## Runtime

On DE25-Nano, no Linux kernel, libc or dynamic loader runs on the target.
HPS-first SPL loads U-Boot, an EL2 entry stub inflates the FesOS ELF, and
one static AArch64 Go binary owns EL1 while contained TF-A (BL31) owns EL3
hardware containment.

| Binary | Board | Role |
| --- | --- | --- |
| `cmd/fpgaload` | DE25-Nano | Tenfoot launcher, FPGA lifecycle, SD, USB, network |
| `cmd/tenfoot` | QEMU `virt` | Same UI against the model backend |

Tenfoot (`sources/FogCast/ui/tenfoot` + `ui/gfx.Software`) is the same Go UI
as on Linux ([ADR 0003](../adr/0003-tenfoot-sole-interactive-ui.md)).
`cmd/fpgaload` injects it through an in-process `http.RoundTripper`
(`nativefabric.ProgramBackend`) and layered `tenfoot.Platform` decorators
for scanout, USB/Bluetooth input and serial control.

EL3 never lets EL1 mutate bridge resets, SMMU rules, SDM mailboxes or
peripheral grants. Every transition crosses a synchronous SMC.

## Shell and recovery

The System Shell (`platform/embedded/fesos/shell/`) is a transport-independent
command shell with filesystem, network, capture and recovery tools. It has
no pipes, subshells or scripting.

- **UART:** Press `Ctrl-]` (`0x1d`) in Tenfoot to enter the local shell on
  UART1. `Ctrl-B` (`0x02`) keeps the dual-boot switch-to-Linux shortcut.
- **HDMI:** Launch **System Shell** from **Home → Systems → Utilities**,
  **Settings → About → Diagnostics → System shell**, or `Ctrl-Alt-T` on an
  attached keyboard. `exit`, `Ctrl-D`, `Escape`, `Ctrl-]` or gamepad `B`
  closes it.
- **Rescue fallback:** On startup, network or runtime panics, non-auto-reboot
  builds drop into the UART rescue shell (`dmesg`, `boot`, `net`, `reboot`).
  Auto-reboot builds (`panic_reboot`) pause 5 seconds waiting for `Ctrl-]`
  before resetting. Dual-boot panic-reboot then falls back to Linux; see
  [de25-dualboot.md](../de25-dualboot.md).

SSH (`sshd/`) runs whenever a login is saved in `FES/SSH.JSON`, with developer
mode on or off. `ssh password <new-password>` in the System Shell saves one for
user `fes` and starts SSH at once. There is no default password. SSH requires a
hardware RNG on DE25-Nano.

## Kit lease and diagnostics

The target agent (`agentapi`) serves the FogCast `targethttp` surface on
the opt-in network profile.

- `GET /v1/kit/lease` reports kit ownership. Claim, stop and reboot routes
  sit beside it in `agentapi/kit_control_http.go`.
- `GET /v1/diagnostics` returns HTTP, agent, mDNS and driver telemetry.
- `GET`/`POST /v1/boot/os` reads and writes dual-boot selection.

Unauthenticated callers are refused on the authenticated routes.

## Catalog client

`nativecatalog` is an in-memory Catalog v2 client, verifier and job manager
for FesOS (`platform/embedded/fesos/nativecatalog/`). `cmd/fpgaload`
wires it in `catalog.go`: it reads the official catalog over the kit
network, installs and selects cores, and keeps rooms and themes on writable
FESDATA3 (`fesos/catalog-sources.json`, `rooms/`, `themes/`). The wall
clock must be synchronized before a fetch.

[ADR 0014](../adr/0014-firmware-from-the-catalog.md) still records that
FesOS has no catalog firmware store. Firmware and disk objects on FesOS
stay the bundled files until that store exists. Linux kits already install
catalog firmware through the host
(`PUT /api/v1/library/firmware/catalog/{id}`).

OS-image catalog reads for channel updates live in
`cmd/fpgaload/os_image.go` ([ADR 0012](../adr/0012-os-images-follow-update-channels.md)).

## V2 content cache

`agentapi.ContentCache` serves the FogCast V2 ROM cache
(`/v2/cache` and `/v2/hostless/identity/{game_id}`) on FESDATA3 at
`fogcast/cache` (`DefaultContentCacheRoot`). Linux uses the same relative
path under `/media/fat/fogcast/cache`. `cmd/fpgaload/content_mesh.go`
attaches the cache, and the mesh content store when a target ID is present,
once appliance storage is available. The cache is bounded
(`DefaultContentCacheMaxBytes`, 2 GiB) and keeps a free-space reserve.

## PR-shell input and CPU-HDMI capture

DE25 HDMI+PR personas run through `prshell/` and
`nativefabric/program_pr_shell.go`. `ProgramService.PRShellInputState`
returns a non-blocking snapshot of the active persona (generation, ABI,
capabilities). `ProgramMultiInputPlatform` and `ProgramBackend` use that
snapshot so pad and keyboard input follow the running persona.

FesOS and the Linux Go runtime share the [CPU-HDMI presenter](../../platform/de25runtime/cpuhdmi/worker.go).
The capture window uses three 2 MiB slots, a trailer and BGRX, RGB565 or
index8 pixels. The presenter reconstructs interlaced fields before rotation,
scaling and CRT filtering. The status counters `deinterlaced_even` and
`deinterlaced_odd` count presented fields and exclude overlay redraws.
FesOS dispatches the shared kernels through `smp/kernels_cpuhdmi.go`.

## Input fallback

USB uses the DWC2 PIO host, hub and controller decoders, plus Classic
Bluetooth over USB dongles. When the USB controller is absent or faulted,
`cmd/fpgaload/shared_usb.go` falls back to headless input (#665) and logs
`FES_NATIVE_SHARED_USB UNAVAILABLE ... fallback=headless`. Tenfoot stays
usable from UART and the network path.

## Storage, network and FPGA lifecycle

Storage is owned SDHCI, FAT32 with copy-on-write replace, optional writable
FESDATA3, and the package store. Closed-bridge mutual exclusion (SD paused
while a core runs) remains the default.

Network is `lneto` TCP/IP, DHCPv4, DNS and SNTP over XGMAC, with mDNS
`_fogcast._tcp`. The default Nano SD boot profile can leave the MAC dormant
until an opt-in network build.

FPGA lifecycle stays in EL3: SDM configuration, master stop, bridge
closure, and the bounded HPS DDR window. `nativefabric` admits verified
packages, programs the fabric, and restores MENU on Stop.

## Verification

- Host `go vet` and `-race` tests, dual-board cross-builds, and QEMU
  regression suites run in the `fesos` CI lane (`scripts/ci_tamago.sh`).
- Exact-head DE25 kit HIL is required for `platform/embedded/` changes.
  Claim through `de25_pool.py --wait --run`. See
  [DE25 kit HIL](../de25-kit-hil.md).
- SD boot trials need no separate human approval. Flash, JTAG and QSPI
  writes still need the owner's direct message.
