# Architecture Decision Records (ADRs)

This directory records lasting architectural and project-structure decisions for FES so rationale and trade-offs live outside chat threads, PR descriptions, and monolithic design docs.

## Format and lifecycle

- Copy [0000-template.md](0000-template.md) to `NNNN-short-kebab-title.md`.
- Status values: **Proposed** -> **Accepted** -> **Superseded** (by `ADR-XXXX`) or **Deprecated**.
- Keep ADRs short, concrete, and dated; link to the implementing PRs or canonical architecture docs rather than duplicating specs.

## Index

| ADR | Title | Status |
| --- | --- | --- |
| [0000](0000-template.md) | ADR Template | Reference |
| [0001](0001-architecture-decision-records.md) | Use Architecture Decision Records in `docs/adr/` | Accepted |
| [0002](0002-validation-payload-archival-off-repo.md) | Archive Bulk Validation Payloads Off-Repo on Wizball | Accepted |
| [0003](0003-tenfoot-sole-interactive-ui.md) | Standardize on Tenfoot as the Sole Interactive UI | Accepted |
| [0004](0004-de25-fesos-primary-linux-backup.md) | Treat Bare-Metal FesOS as Primary DE25 OS Path with Linux Backup | Superseded by 0018 |
| [0005](0005-new-org-fresh-repositories.md) | Publish FES from Fresh Repositories in a New GitHub Organization | Accepted |
| [0006](0006-platform-monorepo-and-satellite-repositories.md) | Keep One Platform Monorepo; Split Only Catalog, Website and Toolchain Forks | Accepted; native cores superseded by 0013 |
| [0007](0007-core-release-is-a-signed-catalog-entry.md) | A Release Is a Signed Catalog Entry with a Readable Version | Accepted |
| [0008](0008-core-type-abi-lock.md) | Lock Core-Type ABIs: Additive Within a Major, Two Majors Supported | Accepted; §1 superseded in part by 0016 |
| [0009](0009-release-channels-and-cadence.md) | Release Channels and Cadence | Accepted; amended by 0017 and 0021 |
| [0010](0010-signing-key-hierarchy.md) | Signing Key Hierarchy | Accepted; experimental cores key by 0017 |
| [0011](0011-mister-ports-as-forks.md) | MiSTer Ports Are Pinned Forks Built Against One DE25 MiSTer Shell | Accepted; pins move by 0015 |
| [0012](0012-os-images-follow-update-channels.md) | OS Images Follow Update Channels | Accepted |
| [0013](0013-native-cores-in-family-repositories.md) | Native Cores Move to Per-Family Repositories Pinned Like Ports | Accepted; pins move to the distribution repository by 0015 |
| [0014](0014-firmware-from-the-catalog.md) | Firmware and Disks Come From the Catalog | Accepted |
| [0015](0015-fes-is-a-leaf-distribution-repository.md) | fes Is a Leaf; a Distribution Repository Lists What Ships | Accepted |
| [0016](0016-unified-core-abi-and-declarative-slots.md) | Unified Native Core ABI (`fes.core` 2.0) and Declarative `.fcore` Format 6 Slots | Accepted |
| [0017](0017-experimental-cores-feed.md) | Experimental Cores Have Their Own Feed, Updated per Core | Accepted |
| [0018](0018-de25-dual-os-parity.md) | Maintain Dual-OS Parity on DE25-Nano (FesOS and Linux) | Accepted |
| [0019](0019-shared-go-de25-runtime-and-flows.md) | Unify DE25 Runtime and Flows in Shared Pure Go | Accepted |
| [0020](0020-de25-appcore-hybrid-execution.md) | Core-Allocatable DE25 App Cores and Tight-Coupled Hybrid Execution (`fes.appcore.v1`) | Accepted |
| [0021](0021-channel-quality-bars.md) | Define Stable, Nightly, and Experimental by Machine Fidelity and Living-Room Polish Rather Than Fixed Release Lists | Accepted |
