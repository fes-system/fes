# `platform/de25runtime`

Shared pure-Go DE25 runtime module ([ADR 0019](../../docs/adr/0019-shared-go-de25-runtime-and-flows.md), [#1858](https://github.com/fes-system/fes/issues/1858)).

Packages here are consumed by bare-metal DE25 FesOS (`platform/embedded/fesos`) and will be consumed by the DE25 Linux Go driver shim (`platform/linux/de25`) behind thin OS-driver interfaces.

## Invariants

Enforced by `imports_test.go`:

- No `github.com/usbarmory/tamago` imports
- No `github.com/fes-system/fes/platform/embedded/fesos` imports
- No `modernc.org/sqlite` imports
- No `syscall` or `golang.org/x/sys/unix` imports
- No `cgo` (`import "C"`)
