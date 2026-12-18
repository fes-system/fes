# 0006. Keep One Platform Monorepo; Split Only Catalog, Website and Toolchain Forks

- **Status:** Accepted; the per-core repository rule is superseded for native cores by [ADR 0013](0013-native-cores-in-family-repositories.md)
- **Date:** 2026-12-04
- **Links:** [Component boundaries](../component-boundaries.md), [Core catalog design](../design/core-catalog-and-game-ui.md#github-organisation-layout), [ADR 0005](0005-new-org-fresh-repositories.md)

## Context

About 28 PRs merged a day between 14 November and 4 December 2026, many crossing modules. Go modules link through `replace` directives to sibling paths (`platform/embedded/tamago/go.mod` replaces `../../../sources/FogCast`), and in-tree versions such as `FogCast/appliance v0.0.0` mean nothing outside one commit. Core RTL still depends on unversioned `fes-common` modules and per-board tops; the core port and shell versions in forward plan contract 2 do not exist yet.

Independent core releases are wanted. Repository boundaries do not provide them; versioned contracts and the catalog do ([ADR 0007](0007-core-release-is-a-signed-catalog-entry.md)).

## Decision

- The new `fes` repository holds the platform: base OS images, runtime, FogCast and Tenfoot, misteross, mister-packages, first-party cores and TamaGo.
- Separate repositories only where audience or cadence differs:
  - `catalog`: signed channel indexes, MiSTer RBF recipes, room and theme registrations, publish CI;
  - `website`: quickstart, flashing guide, downloads, generated support matrix;
  - the yosys, mistral and nextpnr forks, each with a short "what we changed" README.
- No per-core repositories until core port v1 and shell versions exist and `fes-common` is published as a versioned package. Third-party and community cores may live in their own repositories from the start and register through `catalog`.
- The TamaGo OS and the target agent are extracted only when an outside consumer needs them, as component boundaries already say.

## Consequences

- Cross-module changes stay one PR.
- Revisit when more than about a fifth of PRs touch two modules that release separately, or when core port v1 is frozen.
- A later core extraction needs no kit change, because kits consume catalog entries, not repositories.
