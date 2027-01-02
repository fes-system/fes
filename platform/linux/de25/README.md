# platform/linux/de25

Thin pure-Go Linux OS-driver adapters for DE25-Nano under [ADR 0019](../../../docs/adr/0019-shared-go-de25-runtime-and-flows.md).

## Dependency DAG

```text
platform/linux/de25  -->  platform/de25runtime  -->  sources/FogCast
```

This module uses `golang.org/x/sys/unix` directly with zero `cgo`, zero TamaGo, zero FesOS, and zero SQLite imports (`imports_test.go` enforces this invariant).

## Packages

- `fpgamgr` — DE25 `fpga_manager` configfs/sysfs RBF staging, overlay construction (FDT v17 matching `de25_fpga_manager.cpp`), board model check, and exclusive `flock` maintenance lease.
- `scanout` — `/dev/fes-de25-scanout` owner, scanout DMA grant, and HPS DDR window grant UAPI (`image/kernel/de25-dma/de25_dma.h`, ABI v3 / window v2). `WindowGrant` implements `hpswindow.Memory`.
- `mmio` — `/dev/mem` page-aligned lazy MMIO mapper and bounded resource-relative adapters implementing `computer.IO`, `hpswindow.IO`, and `mistershell.IO` (`NewMisterShellIO`) plus Model 3, NDS, PR bridge, and PR control CSR windows.
- `i2cdev` — `/dev/i2c-*` (`I2C_RDWR`) register adapter implementing `adv7513.Bus`.
- `evdev` — Non-blocking `/dev/input/event*` reader and gamepad event translator matching `native/linux/input.cpp`.
- `de25engine` — Socket-independent Protocol-2 runtime state machine and Unix-socket server wiring `fpgamgr`, `mmio`, `i2cdev`/`adv7513`, and `mistershell` (`status`, `stop`, `load_development_rbf`, `inspect_core`, `load_core`, `load_media_stream`, `core_options`, `set_core_option`, `set_controller`).
- `cmd/mister-runtime-de25` — Feature-flagged (`FES_DE25_GO_RUNTIME=1`) Protocol-2 runtime daemon over `/run/mister-runtime.sock` for Stage 2b DE25 Linux HIL qualification.

## Verification

```sh
cd platform/linux/de25
GOWORK=off go test -race -count=1 ./...
GOWORK=off GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build ./...
GOWORK=off GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build ./...
```

Stage 2b Milestone 1 wires the feature-flagged runtime engine and Unix-socket wrapper behind `FES_DE25_GO_RUNTIME=1` while preserving the acyclic DAG; Stage 3 embeds `de25engine.Engine` in-process and deletes DE25-only C++.

## DE25 arcade scanout

The ARM64 Go daemon starts the shared CPU-HDMI worker after an arcade
stream has supplied its display turn. The Linux scanout adapter owns the
capture window and DMA grants, reads the live raster rate and submits the
output slots. The worker rotates the captured game before scaling and CRT
filtering. Protocol-2 session overlays are composited in HDMI coordinates.
The UI maps a staging window with two slots. Each commit snapshots its
slot before presentation so the UI can safely reuse its buffers.

This path is part of the feature-flagged Go runtime. The production Linux
cutover still requires the Stage 2 qualifications in ADR 0019.
