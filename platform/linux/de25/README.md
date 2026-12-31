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
- `mmio` — `/dev/mem` page-aligned lazy MMIO mapper and bounded resource-relative adapters implementing `computer.IO` and `hpswindow.IO` plus Model 3, NDS, PR bridge, and PR control CSR windows.
- `i2cdev` — `/dev/i2c-*` (`I2C_RDWR`) register adapter implementing `adv7513.Bus`.
- `evdev` — Non-blocking `/dev/input/event*` reader and gamepad event translator matching `native/linux/input.cpp`.

## Verification

```sh
cd platform/linux/de25
GOWORK=off go test -race -count=1 ./...
GOWORK=off GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build ./...
GOWORK=off GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build ./...
```

Stage 2a is scaffolding only; wiring into `mister-agent` behind a feature flag and DE25 Linux HIL follow in Stage 2b.
