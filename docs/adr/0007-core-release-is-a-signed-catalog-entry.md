# 0007. A Release Is a Signed Catalog Entry with a Readable Version

- **Status:** Accepted
- **Date:** 2026-12-04
- **Links:** [Core catalog design](../design/core-catalog-and-game-ui.md), archive DeanoC/fes#2490, archive DeanoC/fes#2530, [Forward plan: release cadence](../plans/forward-plan.md#release-cadence-for-software-and-cores)

## Context

Cores are sealed `.fcore` packages identified by BUILD_ID and package hash, installed into the kit core library and described by catalog v2 with Ed25519 signatures. None of them carries a version a person can read or order, and FogCast still names core ids in code (`internal/release/release.go` decides which ids are v1, v2 or held back). A core change can therefore need a kit software release.

## Decision

Every releasable unit has a readable version and a declared contract. The kit computes compatibility from declarations.

| Unit | Version | Requires |
| --- | --- | --- |
| Core, per core id | semver | one core-type ABI major and minimum minor, listed interfaces, a shell version range |
| Kit software (agent, runtime, Tenfoot), per OS platform | calendar version, `YYYY.MM.N` | a base OS contract version |
| Base OS image, per OS platform | `major.minor` of the OS contract it provides | a board package |
| Board shell, per board | `major.minor` of the core port it provides | a board package |
| Rooms and themes | semver | `min_ui_api` |

- A release of any unit is a signed catalog entry naming exact published hashes. Promotion never rebuilds; BUILD_ID and package hash remain the identity.
- A core's major version changes when its saves or per-game settings stop loading, or when its ABI major changes.
- Release scope, display names, `core_class`, `system`, media profile and firmware requirements move from FogCast code into the package manifest (`core.toml`) and the catalog entry. `internal/release` and the core-id tables in `corenames` and Tenfoot are deleted once that lands.
- User data binds to `system`, never `core_id`.

## Consequences

- Cores ship asynchronously from this repository now, and from other repositories later without kit changes.
- Gate for this ADR's implementation: a new core reaches the catalog with no FogCast change.
- Release channels and promotion follow [ADR 0009](0009-release-channels-and-cadence.md).
