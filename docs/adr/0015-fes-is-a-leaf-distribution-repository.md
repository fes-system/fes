# 0015. fes Is a Leaf; a Distribution Repository Lists What Ships

- **Status:** Accepted
- **Date:** 2026-12-20
- **Links:** [ADR 0011](0011-mister-ports-as-forks.md), [ADR 0013](0013-native-cores-in-family-repositories.md), [Native core family repositories](../native-core-repos.md), [Nightly qualification](../nightly-qualification.md)

## Context

ADR 0013 moves native core families into their own repositories and pins them in `config/cores.toml` in fes, as ADR 0011 pins MiSTer ports. Each family pins the fes commit it builds against (`fes_ref`), so families depend on fes.

Before the Spectrum pilot, the Spectrum family was deleted from a scratch copy of fes to see what still needs it. 52 tests failed. fes code names cores in its own tables: signoff bases (`scanout/machine_findings.py`), input-review producers (`scanout/async_inputs.py`), toolchain hints (`fes_build_common.py`), source closures (`scripts/source_closures.json`), ownership (`config/core-ownership.toml`), change routing (`scripts/affected.py`), the seal plan, the support matrix and status pages. The HDMI+PR shell builds every persona in one project. `config/cores.toml` and the nightly farm built from it make fes the list of which cores ship. The per-port tables in `config/port-signoff`, `config/port-sdc` and `config/port-sdram` do the same for ports.

Deano, 2026-12-20: once the split is done, fes should not depend on cores; anything else is a dependency inversion. He chose a new distribution repository over keeping the pins in fes, or splitting the family tooling into its own SDK repository as well.

## Decision

1. **fes is a leaf.** fes holds the platform: OS images, runtime, kit software, shells and their interfaces, `fes-common`, the producer framework, toolchains, and the cores it uses to test itself (MENU, splash, RAM test, Pong and the DE25 reference computer). No fes code, table, test or document names a core it does not hold.
2. **A distribution repository lists what ships.** `fes-system/fes-distribution` pins a fes commit, every native family and every MiSTer port. It holds `config/cores.toml`, the per-port signoff, SDC and SDRAM tables, the catalog spec, the nightly farm that builds from the pins, and catalog staging and publishing. It depends on fes and on every core; nothing depends on it.
3. **Family and port tooling stays in fes.** `scripts/native_core.py`, the `fes/core.toml` format and the reusable `core-ci.yml` (tags `core-workflows-vN`) stay in fes, as do `port-ci.yml` and the shell checks. Families and forks already depend on fes, so this is the right direction. Pin workflows open their PRs in the distribution repository.
4. **Per-core facts come from the core.** What fes needs to know about a core while building or checking it comes from that core's own data (its `fes/core.toml`, or a fork's `fes/port.toml`) or from the interfaces it declares, never from a fes table keyed by core id. fes tests use fixture families, not real cores.
5. **Status comes from the distribution.** The support matrix and core status pages are built in the distribution repository from the pins and the farm's results.
6. **HDMI+PR personas.** fes publishes the persistent shell's sealed static region and a persona contract, and each family builds its own persona against a released shell. This reverses the 2026-12-19 choice to build every persona in one project, so it waits for a working proof and Deano's word. Until then the shell keeps building the personas fes holds.

## Consequences

- A core change never needs a fes PR, unless it needs a new platform interface.
- Moving a fes pin in the distribution repository is how kit software, OS images and fes-built cores reach the catalog.
- The nightly workflow, the farm scripts and the catalog spec move once, with Lander's merge list gaining the distribution repository.
- Phase 1 of ADR 0013 grows by two steps: move the per-core tables and tests out of fes code, then create the distribution repository and move the pins, farm and catalog spec into it. The Spectrum repository is created after that.
