# 0010. Signing Key Hierarchy

- **Status:** Accepted; experimental cores amended by [ADR 0017](0017-experimental-cores-feed.md)
- **Date:** 2026-12-04
- **Links:** archive DeanoC/fes#2530, [Core catalog design](../design/core-catalog-and-game-ui.md#signed-index-format), [Forward plan: decisions](../plans/forward-plan.md#decisions)

## Context

The catalog v2 publisher and Ed25519 signing CLI exist (#2530). The forward plan left the signing approach for v1 open, with the rule that the key stays off the build hosts.

## Decision

- One offline root key, held by Deano and never on a build host, the farm or the public origin. Kits pin the root public key.
- The root signs channel keys. Stable and experimental indexes are signed on Deano's machine, with a hardware key where available.
- A separate online key, signed by the root, is used by the farm for the nightly channel only. Kits accept it for nightly and nothing else.
- Images, kit software bundles and packages are covered through the signed index that names their hashes.
- The root public key fingerprint is published on the website.

## Consequences

- A leaked nightly key cannot ship to stable or experimental; rotating it needs only a new root-signed channel key.
- Promoting to stable needs Deano's machine, by design.
- Key ceremony, backup of the root and rotation steps are written up before the first stable release.
