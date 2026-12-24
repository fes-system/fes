# 0008. Lock Core-Type ABIs: Additive Within a Major, Two Majors Supported

- **Status:** Accepted; §1 two-ABI split superseded in part by [ADR 0016](0016-unified-core-abi-and-declarative-slots.md)
- **Date:** 2026-12-04
- **Links:** `sources/mister-packages/packages/abi/`, archive DeanoC/fes#988, [Kit software releases](../kit-software-releases.md), [ADR 0007](0007-core-release-is-a-signed-catalog-entry.md)

## Context

`fes.application` and `fes.computer` already carry major and minor versions and capability words in mister-packages, and kit software admits menu interfaces by same major and at least the required minor. Two older ABIs, `fes.simple-computer` and `fes.simple-game`, are still live. Per-machine host code such as `sources/FogCast/protocol/pc386.go`, `pcxt.go` and `pc_floppy.go` ties FogCast to individual cores.

## Decision

1. Two core-type ABIs: `fes.application` and `fes.computer`. `fes.simple-computer` and `fes.simple-game` are retired on the #988 list.
2. Within a major, ABI and interface changes are additive only. CI diffs each ABI and interface definition against its last released version and fails on a non-additive change that keeps the major.
3. Kit software supports the current and the previous ABI major for at least one stable cycle. A major is dropped only when no stable core requires it, and the drop is announced one stable cycle ahead.
4. Tenfoot and the host know core types, never core ids. Machine-specific host behaviour is either a versioned interface the core declares (for example `fes.keyboard.events`, `fes.media.pcxt-floppy-write`) or it is removed.
5. Kit software ships support for a new ABI minor or interface before any core that needs it reaches the same channel.

## Consequences

- A core change that stays inside its declared ABI and interfaces never needs a kit software release.
- A core that still needs bespoke host code is not releasable on its own schedule until that code becomes an interface.
- The ABI diff check is new CI work in mister-packages.
