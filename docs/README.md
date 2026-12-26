# FES documentation

Start here. The rest of `docs/` is either a procedure for that job or a dated
record. A dated record is not the schedule.

FES today is a two-board platform. **DE25-Nano** is the primary board.
Bare-metal FesOS is the intended primary DE25 OS
([ADR 0004](adr/0004-de25-fesos-primary-linux-backup.md)); DE25 Linux stays
the backup for recovery and hardware validation until FesOS passes the
OS-contract exit gate. **DE10-Nano** remains supported. The parent `make`
default is still the DE10 `native-integration-dev` package-only image.

The live repository is [fes-system/fes](https://github.com/fes-system/fes).
The product README is [../README.md](../README.md). Accepted decisions live in
[ADRs](adr/README.md). The single roadmap is the
[forward plan](plans/forward-plan.md).

## Start here

| You want to… | Read |
| --- | --- |
| Set up a checkout, choose a board, and run the host | [Getting started](getting-started.md) |
| See what FES is today: DE25 + FesOS, Linux backup, HDMI+PR personas, MiSTer ports, native families, catalog firmware, PCP5/pc386, FogCast | [What FES is today](what-fes-is-today.md), [Product README](../README.md), [forward plan](plans/forward-plan.md) |
| Follow catalog v2, starter games, firmware from the catalog, and Tenfoot first-run | [Catalog and first-run](catalog-and-first-run.md) |
| See which module owns a change | [Project map](project-map.md), [component boundaries](component-boundaries.md) |
| Change code: worktree, builds, handoff | [Development](development.md), then [agent workflow](agent-workflow.md) |
| See which cores exist, their ABI, interfaces and standing | [Core status](core-status.md) |
| See which boards and toolchains each core supports, and its support tier | [Core support matrix](support-matrix.md) |
| Choose or change a DE25 core's clocks | [PLL rules](../sources/misteross/cores/fes-common/rtl/clock/README.md#pll-rules-for-de25-cores) |
| Port a MiSTer core to the DE25 MiSTer shell | [MiSTer ports](mister-ports.md), pins in [config/cores.toml](../config/cores.toml) |
| Build a native core family from its own repository | [Native core repositories](native-core-repos.md) ([ADR 0013](adr/0013-native-cores-in-family-repositories.md)) |
| Install playable cores, firmware and disks from the catalog | [Catalog and first-run](catalog-and-first-run.md), [Core packages](core-packages.md), [kit core library](kit-core-library.md), [catalog design](design/core-catalog-and-game-ui.md), [ADR 0014](adr/0014-firmware-from-the-catalog.md) |
| Build, provision or verify a flashable disk or appliance release | [Kit provisioning](ops/kit-provisioning.md), [Bootable media](bootable-media.md), [appliance releases](appliance-releases.md) |
| Develop DE25 FesOS, the primary DE25 OS path | [FesOS on DE25-Nano](fesos-guide.md), [Embedded base](../platform/embedded/README.md), [architecture](../platform/embedded/ARCHITECTURE.md), [FesOS runtime](../platform/embedded/fesos/README.md), [launcher SD image](../platform/embedded/nano/launcher.md) |
| Develop DE25 Linux, the backup OS path | [DE25 Linux platform](design/de25-linux-platform.md), [DE25-Nano Linux](de25-linux.md), [DE25 video tiers](design/de25-video-tiers.md), [DE25 board shells](../sources/misteross/boards/de25nano/README.md), [HDMI+PR shell](../sources/misteross/boards/de25nano/hdmi_pr_shell/README.md), [DMA ownership](../image/kernel/de25-dma/README.md) |
| Switch DE25 HDMI+PR personas on Linux or FesOS | [DE25 PR-shell personas](de25-pr-shell-personas.md), [HDMI+PR shell](../sources/misteross/boards/de25nano/hdmi_pr_shell/README.md) |
| Build the Zero-QSPI Linux + FesOS dual-boot card | [DE25 dual-boot](de25-dualboot.md) |
| Coordinate PR lanes, review, merge gate and HIL | [Agent workflow](agent-workflow.md#github-delivery-workflow), [AGENTS.md](../AGENTS.md#pr-workflow-lanes-merge-gate-review-stacks-hil-ops), [HIL plan](hil-plan.md), [DE25 kit HIL](de25-kit-hil.md), [kit sharing](kit-sharing.md) |
| Run shared kits, GPUs, Quartus leases or timing recovery | [Ops runbooks](ops/README.md), [kit provisioning](ops/kit-provisioning.md), [shared kits and Powerboat](ops/shared-kits-and-powerboat.md), [shared GPUs](ops/shared-gpus.md), [Quartus hosts](design/quartus-hosts.md) |
| Work in misteross | [misteross README](../sources/misteross/README.md): OSS place-and-route experiments, or a described core |

The default image contains the locked idle RBF and `fes.menu` display firmware.
Playable cores install separately from the catalog, so their builds do not hold
up OS or software work. See [modular updates](modular-updates.md) and
[core status](core-status.md).

Shell examples in the parent guides start at the FES repository root.
A component Makefile is a different command set. `make` inside
`sources/misteross` is not parent `make`.

## Current product map

These pages describe what the live tree actually has. Verify a claim against
`config/cores.toml`, `config/core-recipes.toml`, the Spectrum
[family file](../sources/misteross/cores/fes-spectrum/fes/core.toml) and the
ADRs before treating older prose as current.

| Topic | Current standing | Read |
| --- | --- | --- |
| DE25 OS | FesOS is primary; Linux is backup. Image builds still require `FES_EXPERIMENTAL_DE25_EMBEDDED=1`. | [FesOS on DE25-Nano](fesos-guide.md), [ADR 0004](adr/0004-de25-fesos-primary-linux-backup.md), [embedded base](../platform/embedded/README.md) |
| DE25 HDMI+PR | `de25-hdmi-pr-shell-v1` keeps a persistent HDMI shell and hot-swaps personas: idle/MENU, ZX81, 486SX/`fes.pc386`, Pong, RISC-V, Spectrum, C64, PC/XT, Atari ST, Apple II, PC/286, SG-1000, Coleco and SMS. | [DE25 PR-shell personas](de25-pr-shell-personas.md), [HDMI+PR shell](../sources/misteross/boards/de25nano/hdmi_pr_shell/README.md) |
| MiSTer ports | Pinned forks on the DE25 MiSTer shell. `config/cores.toml` currently pins Template, NES, SNES and GBA. Runtime and FogCast also launch PSX discs on that shell. | [MiSTer ports](mister-ports.md), [ADR 0011](adr/0011-mister-ports-as-forks.md) |
| Native families | Spectrum already reads recipes from its in-tree family file. Families move to `fes-system/fes-<family>`. No family repository is pinned yet. After the split, fes is a leaf. | [Native core repositories](native-core-repos.md), [ADR 0013](adr/0013-native-cores-in-family-repositories.md), [ADR 0015](adr/0015-fes-is-a-leaf-distribution-repository.md) |
| Catalog and firmware | Default images carry OS, kit software and MENU. Playable cores install from the catalog. Free firmware and disks move onto catalog entries; kit software still stages the current bundled set until every channel can read those entries. | [Catalog and first-run](catalog-and-first-run.md), [ADR 0007](adr/0007-core-release-is-a-signed-catalog-entry.md), [ADR 0014](adr/0014-firmware-from-the-catalog.md), [bundled firmware](bundled-firmware.md) |
| x86 cores | `fes.pcxt-dos`, `fes.pc286`, `fes.pc386` and DE25 `fes.pcp5` are registered. HDMI+PR personas include 486SX and PC/286. | [Core status](core-status.md), [support matrix](support-matrix.md) |
| FogCast | Browser and Tenfoot UI, game library, host services and the network-facing target agent. Tenfoot on the kit is the sole interactive UI. | [FogCast README](../sources/FogCast/README.md), [ADR 0003](adr/0003-tenfoot-sole-interactive-ui.md) |
| Lander / ops | Lander merges only PRs labelled `lane:lander`. Kit claims, restore, provisioning, Quartus leases and GPU evidence follow the ops runbooks. | [AGENTS.md](../AGENTS.md), [ops](ops/README.md), [kit provisioning](ops/kit-provisioning.md) |

## Procedures

Use these when the start-here page names the job and you need the steps.

| Job | Guide |
| --- | --- |
| Install and select a described package | [Core packages](core-packages.md) |
| Install core versions durably on an existing kit volume | [Durable kit core library](kit-core-library.md) |
| Prepare one core without an image rebuild | [Core developer workflow](core-development.md) |
| Audit or refresh core-package cache keys | [Core-key narrowing](core-key-narrowing.md) |
| Run an isolated package lifecycle check | [Package acceptance](package-acceptance.md) |
| Independent host, kit software and core updates | [Modular updates](modular-updates.md) |
| Build, install and activate persistent kit-software bundles | [Kit software releases](kit-software-releases.md), [kit software acceptance](kit-software-acceptance.md) |
| Stage and serve bundled firmware (Spectrum ROMs, EmuTOS, FreeDOS disk) | [Bundled firmware](bundled-firmware.md) |
| Core settings, progress and writable ST disks | [Core persistence](core-persistence.md) |
| Blob versus blob-stream capacity | [Media capacity](core-media-evolution.md) |
| Use or test the SoC DDR3 from a core | [HPS DDR](hps-ddr.md) |
| Prepare DE25 DDR, scanout and bring-up diagnostics | [DE25 DDR](../sources/mister-packages/docs/de25-ddr.md), [DE25 scanout](../sources/mister-packages/docs/de25-scanout.md), [combined diagnostic](../sources/misteross/boards/de25nano/combined/README.md), [scanout diagnostic](../sources/misteross/boards/de25nano/scanout/README.md), [DE25 ZX81](../sources/misteross/boards/de25nano/zx81/README.md), [HPS-controlled ZX81](../sources/misteross/boards/de25nano/zx81-hps/README.md) |
| Show launcher overlays or a surround over a running core | [Display pipeline](display-pipeline.md) |
| ZX81 package, expansion cart, tape design | [FES ZX81](fes-zx81.md), [expansion bus](zx81-expansion-bus.md), [tape media](zx81-tape-media.md) |
| Freeze-scaffold cartridge experiments | [FPGA expansion](fpga-expansion.md) |
| Who assembles `linux.img` and prebuilt image inputs | [Image assembly](image-assembly.md), [image artifacts](image-artifacts.md) |
| Which outputs are versioned | [Artifact identities](artifacts.md) |
| Read source, CI, build and hardware evidence | [Status](status.md) |
| Run only the tests a change affects (including the FesOS CI lane) | [Focused tests](test-changed.md) |
| Provision, flash, re-image or update a kit | [Kit provisioning](ops/kit-provisioning.md) |
| Build, boot and use FesOS on DE25-Nano | [FesOS on DE25-Nano](fesos-guide.md) |
| Switch HDMI+PR personas and follow CPU-HDMI capture | [DE25 PR-shell personas](de25-pr-shell-personas.md) |
| Rooms / Stop-idle target design lock | [Idle MENU → rooms](idle-menu-rooms.md). Current idle install paths are [image assembly](image-assembly.md) and `image/build/native-inputs.toml`. |
| The kit as its own host: topology, remote sources and LAN security | [Mesh under kit-as-host](mesh-kit-host.md) |
| Read the accepted Quartus policy, front-end lanes, identity policies, host leases and GCP burst setup | [Quartus-built cores](design/quartus-cores.md), [RTL front-end lanes](design/rtl-frontend-lanes.md), [Quartus hosts and leases](design/quartus-hosts.md), [GCP burst host](gcp-burst-host.md), [rented build host](hetzner-build-host.md) |
| See whether cores match current FPGA choices, and the retirement order | [Core alignment](core-alignment.md) |
| See the plan for shared SDRAM/LPDDR4 controllers and RAM testers | [Shared memory controllers](plans/shared-memory-controllers.md) |
| See v1 release scope, first-boot setup and firmware licensing | [Catalog and first-run](catalog-and-first-run.md), [v1 first-boot and setup](plans/v1-first-release-first-boot-setup.md), [v1 firmware licensing](plans/v1-firmware-licensing.md) |
| See the project licence, third-party notices and what shipped artifacts still lack | [Licensing and third-party notices](licensing/README.md) |
| Design or implement the FES user experience | [FES UX design](ux/README.md), [native references and Library target](ux/references/README.md), [concepts](ux/concepts/README.md), [acceptance](ux/acceptance.md) |
| See who may drive a running session's input | [Session input rules](design/session-input-rules.md) |
| Read how native cores will keep game saves on the DE25 (proposal) | [Save memory](design/save-memory.md) |
| Plan core catalog, MiSTer RBF distribution, themes/rooms and game-core UI | [Core catalog and game UI](design/core-catalog-and-game-ui.md) |
| Use the DE25-Nano board SDRAM | [DE25 board SDRAM](de25-sdram.md) |
| See when nightly qualification rebuilds a core | [Nightly qualification](nightly-qualification.md) |

## Not current instructions

- **[validation/](validation/)** records what a named artifact did on a named
  day. Dated validation records accept only the exact artifact they name;
  current core standing and active evidence links live in
  [core status](core-status.md), [core support matrix](support-matrix.md) and
  [DE25 Linux platform](design/de25-linux-platform.md).
- Accepted decisions live in [ADRs](adr/README.md). Git history holds
  superseded September–October 2026 mesh drafts, idle-rooms execution briefs
  and the former `docs/superpowers/` plans.
- [`superpowers/plans/2026-09-27-apple2-next-iterations.md`](superpowers/plans/2026-09-27-apple2-next-iterations.md)
  stays because a dated Apple II validation record still links it. It is not
  a current instruction.
- [`plans/de10-first-release-gtm.md`](plans/de10-first-release-gtm.md) stays
  because [v1 first-boot and setup](plans/v1-first-release-first-boot-setup.md)
  still links it. That GTM note is DE10-era planning, not the current product
  map.
- [`soft-restart-path-b.md`](soft-restart-path-b.md) stays because FogCast and
  runtime architecture pages still link it. The kit check in that note is on
  hold.
