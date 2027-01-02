# 0009. Release Channels and Cadence

- **Status:** Accepted; experimental cores amended by [ADR 0017](0017-experimental-cores-feed.md), channel quality bars defined by [ADR 0021](0021-channel-quality-bars.md)
- **Date:** 2026-12-04
- **Links:** [Core catalog design: channels](../design/core-catalog-and-game-ui.md#channels-multi-source-trust-and-offline-installs), [Forward plan: shell releases](../plans/forward-plan.md#shell-releases), [ADR 0007](0007-core-release-is-a-signed-catalog-entry.md), [ADR 0010](0010-signing-key-hierarchy.md)

## Context

Catalog v2 defines `nightly`, `experimental` and `stable` channels but no promotion rules or cadence. Cores, kit software, OS images and shells change at very different rates and must not wait for each other.

## Decision

| Unit | Nightly | Experimental | Stable |
| --- | --- | --- | --- |
| Each core, per board cell | every passing farm build | any time, after seal and conformance corpus | any time, after HIL on the exact bytes |
| Kit software, per OS platform | every merge to `main` | weekly train | every 4 weeks, from a soaked experimental build |
| Rooms and themes | none | on merge to `catalog` | on review |
| Base OS image | every kit-tested image from `main` ([ADR 0012](0012-os-images-follow-update-channels.md)) | as needed | by promotion of an exact nightly image |
| Board shell | none | planned shell release | with one farm run that reseals every cell |

- Seal, timing and tier rules apply unchanged; promotion never relaxes them.
- Order across units: kit software before cores that need it, and bundles before images (as kit software releases already require).
- A per-core queue is the scheduling view: one row per core with its current version per channel, owner lane and next target, kept as a GitHub Project in the new organization.

## Consequences

- Cores release asynchronously; only an ABI or OS contract major forces coordination.
- The farm needs a publish step to the catalog origin and the nightly key ([ADR 0010](0010-signing-key-hierarchy.md)).
- The public origin is a static HTTPS server with content-addressed blobs, as in the core catalog design, behind a CDN; builds, the remote cache and signing keys stay off it.
