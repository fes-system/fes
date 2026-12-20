# 0004. Treat Bare-Metal FesOS as Primary DE25 OS Path with Linux Backup

- **Status:** Accepted
- **Date:** 2026-12-02 (accepted 2026-12-04)
- **Links:** [Embedded Architecture](../../platform/embedded/ARCHITECTURE.md), [DE25 Kit HIL](../de25-kit-hil.md)

## Context

DE25-Nano currently supports two OS execution paths in parallel: an embedded Buildroot Linux image (`platform/` + Kit D25) and a bare-metal Go unikernel built on the TamaGo framework (now named FesOS) (`platform/embedded/tamago/`). Carrying full dual-OS parity across networking, USB HID, storage, bitstream admission, and Kit HIL multiplies maintenance and verification cost.

## Decision

Adopt bare-metal FesOS as the intended primary OS path for DE25, keeping DE25 Linux as a narrower backup path until FesOS meets full production parity and physical HIL readiness.

DE25 Linux remains supported during transition for fallback recovery and hardware validation on Kit D25 (`de25-j8g`), and may be narrowed rather than expanded with speculative dual-path features.

## Consequences

- New DE25 runtime capabilities prioritize `platform/embedded/tamago/` once host/hardware prerequisites exist.
- Retiring or reducing the DE25 Linux image path requires explicit parity verification (networking/control API, HDMI/audio scanout, HID input, core admission, and automated kit HIL).
- Until that exit gate passes, both paths stay clearly labeled so contributors know which host and kit targets apply.
- Accepted on 4 December 2026 with an explicit exit gate: once FesOS passes the OS contract conformance test ([forward plan contract 5](../plans/forward-plan.md#contract-5-the-os-contract)) and automated Kit D25 HIL, DE25 Linux narrows to a recovery and hardware-validation path and gets no new product features. The target date for that gate is set on its milestone. In steady state FES then has two OS platforms per release: DE10 Linux and DE25 FesOS.
