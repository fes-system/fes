# 0013. Native Cores Move to Per-Family Repositories Pinned Like Ports

- **Status:** Accepted; decision 2 (pins in fes) amended by [ADR 0015](0015-fes-is-a-leaf-distribution-repository.md)
- **Date:** 2026-12-18
- **Links:** [ADR 0006](0006-platform-monorepo-and-satellite-repositories.md), [ADR 0008](0008-core-type-abi-lock.md), [ADR 0011](0011-mister-ports-as-forks.md), plan doc "Plan: move native cores out of the fes repo" (2026-12-18), Phase 0 PRs #542 and #543

## Context

Native cores, their simulations and their producers live under `sources/misteross` next to the OS, runtime and kit software, so a change to one can fail another's checks. On 2026-12-18 a pc386 PR (#531) and three others failed on the DE25 ZX81 combined-proof receipt, which pinned every runtime header. Between 11 and 18 December, 63 of 256 merged PRs touched core-owned paths. Of those, 12 also changed kit software and 14 changed DE25 scanout, machine or shared RTL. Churn is uneven: fes-pc386 and fes-pcp5 had 31 commits in two weeks, while fes-zx81, fes-spectrum, fes-c64 and fes-atari-st had 2 each.

MiSTer ports (ADR 0011) already live in their own repositories and are pinned into fes by commit. Cores release as signed catalog entries (ADR 0007), and core rebuilds follow declared interfaces (ADR 0008), so kits do not care where a core's source lives. ADR 0006 kept native cores here "until core port v1".

## Decision

1. **One repository per core family.** A family is the set of core ids that already share an owned directory in `config/core-ownership.toml` (for example fes.zx81, zx80, ts1000 and ts1500). Each moves to a public `fes-system/fes-<family>` repository together with its RTL, simulations, tests, producer, locks, signoff and SDC tables, recipe and catalog metadata.
2. **Pinned like ports.** `config/ports.toml` becomes `config/cores.toml` with an `origin` per row (`native` or `mister-port`). Moving a pin is a reviewed fes PR. The nightly farm builds a core when its pin moves or an interface it declares changes major.
3. **Shared parts by `fes_ref`.** A core repository names the fes commit it builds against. From that commit it takes `fes-common`, the board shell and its interface, the producer framework, the toolchain lock and the ABI definitions. Moving `fes_ref` is a reviewed PR in the core repository. Shared fixes reach a core when it is next built.
4. **Host code stays in fes for now.** Kit software is one binary per platform. Host behaviour a core needs sits behind a declared, versioned service (or catalog data, or a named machine profile with its own service id), never behind the core id. This keeps open the later goal (Deano, 2026-12-18) that an `.fcore` supplies its own host code.
5. **fes tests contracts.** fes keeps MENU, splash, RAM test and Pong, plus a DE25 reference computer that replaces the ZX81 combined proof as the runtime contract test. Every core repository's smoke sims also run nightly against fes main.
6. **Major bumps are a release train.** The fes PR bumps the interface. Draft pin PRs follow in each affected core repository. One nightly generation then publishes the new kit software together with the rebuilt cores.
7. **Order.** Phase 0: CI fixes (#542, #543). Phase 1: prepare fes (`config/cores.toml`, tagged core workflows, external checkouts in the producer framework, reference computer). Phase 2: Spectrum pilot. Phase 3: the quiet families, then ZX81 once core-id decoupling ends. Phase 4: the PC family (pcxt, pc286, pc386 and pcp5 as one repository), once its host services settle. Each repository is created only with Deano's word.

This supersedes ADR 0006's "no per-core repositories until core port v1" for native cores. The rest of ADR 0006 stands.

## Consequences

- A pull request that changes one family no longer runs or can be failed by another family's checks.
- A change that crosses into kit software or shared RTL becomes a fes PR followed by a pin bump. Agents working on such a change need both repositories attached.
- Lander's merge list gains the family repositories.
