# 0011. MiSTer Ports Are Pinned Forks Built Against One DE25 MiSTer Shell

- **Status:** Accepted; pins and per-port tables move to the distribution repository by [ADR 0015](0015-fes-is-a-leaf-distribution-repository.md)
- **Date:** 2026-12-11
- **Links:** [ADR 0006](0006-platform-monorepo-and-satellite-repositories.md), [ADR 0007](0007-core-release-is-a-signed-catalog-entry.md), [ADR 0008](0008-core-type-abi-lock.md), [ADR 0009](0009-release-channels-and-cadence.md), [Core catalog design](../design/core-catalog-and-game-ui.md), [Nightly qualification](../nightly-qualification.md), plan doc "Plan: scaling to many cores and MiSTer ports" (2026-12-11)

## Context

Deano plans GitHub forks of MiSTer cores for the DE25-Nano, each under its original licence, reaching tens of cores quickly. The UI must tell FES native cores from MiSTer ports.

Today every built core's source lives under `sources/misteross`: recipes (`config/core-recipes.toml`), ownership (`config/core-ownership.toml`) and the publish spec (`config/catalog-v2/official.toml`, 1,266 lines for 34 entries) all assume it. No DE25 programming profile runs a core that expects MiSTer's `sys_top` and the Main_MiSTer `hps_io` protocol; DE10 runs three unmodified upstream RBFs through per-core profiles only. Many MiSTer-devel repositories have no root licence file (MegaDrive, Gameboy, TurboGrafx16, SMS, C64, ZX-Spectrum, Saturn, AtariST and the arcade repos checked on 2026-12-11), so their licence is the per-file headers.

ADR 0006 already lets third-party cores live in their own repositories, and ADR 0007's gate is that a new core reaches the catalog with no FogCast change.

## Decision

1. **One DE25 MiSTer shell (D1).** A port keeps its upstream `emu` module and `hps_io`. The build replaces upstream `sys/` with an FES DE25 MiSTer shell kept in this repository (GPL-3.0-or-later, never copied into forks). The runtime gains one generic `hps_io` driver that reads each core's `CONF_STR` for media, options and status bits. The shell is a versioned interface, `fes.mister-shell` major.minor, declared by every port, so ADR 0008 decides rebuilds: a minor bump rebuilds nothing, a major rebuilds every port. If the persistent DE25 HDMI shell with partial-reconfiguration personas becomes the board shell, the MiSTer shell is a persona adapter inside it. Adapting a core to `fes.application` instead remains possible; such a core is native work, not a port.
2. **Forks (D2).** Forks live in the `fes-system` organization under their upstream names (for example `fes-system/NES_MiSTer`), with topics `mister-port` and `de25`. Upstream's default branch stays a pure mirror. Port work is on a protected `fes` branch, the fork's default, which is never force-pushed. Port files live under `fes/` in the fork; edits to upstream files are minimal and marked `FES:`.
3. **Ids and origin (D3).** Port core ids are `mister.<name>`, the lineage id also used for an upstream binary recipe on DE10. Catalog `CoreV2.origin` gains `mister-port`. `CoreV2` gains an optional `source` object (`repo`, `commit`, `upstream_repo`, `upstream_commit`) and an optional `credits` list; `homepage` names the fork. Launchers badge native vs port from `origin` only, never from the core id. Kit software ships the reader for these before any port entry is published, because `DecodeIndexV2` rejects unknown values.
4. **Registry (D4).** `config/ports.toml` in this repository lists each port's fork URL, pinned commit, boards and release scope. A pin moves only by a reviewed PR. Per-core catalog metadata (system, family, label, class, presentation, media hints, licence, credits, declared interfaces) lives in the fork's `fes/port.toml`, read at the pinned commit by the publish tool. A port owns its pin: a moved pin, or a major bump of an interface it declares (including `fes.mister-shell`), makes its cell stale. One generic DE25 port producer serves every port.
5. **Upstream sync (D5).** A weekly workflow in each fork fast-forwards the mirror branch and opens a merge PR into `fes` (merge, not rebase). Green, conflict-free merges go to Lander; a merged `fes` opens the pin PR here.
6. **Licence gate (D6).** Port CI scans every compiled file's licence at fork time and on every upstream merge, writing `fes/licenses.json` and an SPDX expression. A port is published only when every compiled file has a known licence and none carries non-commercial or no-redistribution terms or mixes GPL-2.0-only with GPL-3.0 code. Its `.fcore` carries all licence texts, required notices and a corresponding-source notice naming the fork URL and exact commit; the catalog `license` is the port's expression AND GPL-3.0-or-later. Forks named by a published entry are never deleted, and the farm keeps a source archive of each published commit beside its blob.
7. **Testing and capacity (D7, D8).** Port smokes use only freely redistributable test ROMs and homebrew, check a frame hash read back from the framebuffer rather than HDMI capture where the shell allows, and run batched per kit lease. Pilots, in order: Template_MiSTer, NES, Game Boy.

Out of scope: per-core repositories for native cores (ADR 0006 stands), upstream binary recipes on DE25, and the Home UI design.

## Consequences

- Ports reach nightly and stable through the existing farm, nightly key and root-signed promotion, with no FogCast change per core.
- Fork CI (GitHub-hosted, free on public repositories) carries port PR cost; main CI sees only pin PRs.
- A `fes.mister-shell` major bump rebuilds every port in one burst; such bumps are rare and announced, and bursts use the cloud Quartus host.
- Ports with unclear licences can be developed but stay unpublished until the author licenses them.
- DE25 kit time remains the throughput limit; more DE25 kits dedicated to the farm were accepted on 2026-12-11.
- Follow-up work: the shell and `hps_io` driver, a DE25 programming profile for it, the `CoreV2` fields and kit reader, `config/ports.toml` with producer and ownership support, the publish tool reading `fes/port.toml`, reusable port CI and sync workflows, and a `make port-init` scaffold.
