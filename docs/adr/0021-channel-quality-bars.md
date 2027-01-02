# 0021. Define Stable, Nightly, and Experimental by Machine Fidelity and Living-Room Polish Rather Than Fixed Release Lists

- **Status:** Accepted
- **Date:** 2027-01-02
- **Links:** [ADR 0003](0003-tenfoot-sole-interactive-ui.md), [ADR 0007](0007-core-release-is-a-signed-catalog-entry.md), [ADR 0009](0009-release-channels-and-cadence.md), [ADR 0015](0015-fes-is-a-leaf-distribution-repository.md), [ADR 0017](0017-experimental-cores-feed.md), [Forward plan](../plans/forward-plan.md), [What FES is today](../what-fes-is-today.md)

## Context

Earlier release planning maintained fixed per-release core lists (`v1` vs `v2`) alongside a separate quality-tier table and [ADR 0009](0009-release-channels-and-cadence.md)'s CI promotion mechanics ("passing farm build" vs "HIL on exact bytes"). Fixed core lists in roadmap documents go out of date as cores mature at different speeds or new native families and MiSTer ports arrive. At the same time, CI mechanics and raw FPGA accuracy alone do not guarantee a finished living-room experience — an otherwise accurate core or port still feels unfinished if it lacks an icon, shows broken or missing overlays, or forces players to mash buttons at random to discover which button inserts a coin, starts a game, or pauses.

## Decision

1. **Three user-facing channel bars (evaluated per `(core, board)` cell):**
   - **`Stable` (`catalog.fes-system.org/v2/stable`, default channel):** **Works ~98% like the real machine AND feels like a finished living-room system.**
     - *Machine fidelity:* A wide range of games and applications work across real sessions (multi-title, multi-feature, peripheral, and declared save/persistence coverage), with no major differences — it feels very much like the real thing.
     - *Living-room UX & control polish ("all the nice"):*
       - **Consistent, intentional button maps:** Controls are mapped to natural physical positions and consistent FES conventions across controllers (`GameControllerDB`, port `jn` / MRA definitions reviewed and verified on a real pad) — never inconsistent per-core surprises where players have to guess whether `Select` is Insert Coin or `L1` is Pause.
       - **Accurate in-play overlays, surrounds & button legends:** The Tenfoot in-play **Menu**, loading overlay, gameplay surround (where applicable), and mapped-control guide open and render cleanly on the target OSes, showing the core's actual actions using the attached pad's own button symbols.
       - **Finished catalog & Tenfoot presentation:** Proper system icon, clean human labels and hardware facts (`[cores.presentation]`), clear BIOS/firmware and media prompts, and verified `tested.toml` records — no placeholder art, raw core IDs, or leftover MiSTer OSD friction.
     - *Verification:* Sealed product build, conformance, broad `tested.toml` coverage, UX/control-map signoff, and exact-byte kit HIL; regressions in fidelity or UX polish block updating that cell on `Stable`.
   - **`Nightly` (`catalog.fes-system.org/v2/nightly`):** **Works like the real machine, with narrower coverage or polish still in flight.** A sampling of games and applications work on hardware (`tested.toml` plus kit smoke/conformance), while some titles, edge cases, or full `Stable` presentation/button-map polish still need testing or fixes.
   - **`Experimental` (`catalog.fes-system.org/v2/experimental-cores`, opt-in under `Settings › Updates › Experimental cores` per [ADR 0017](0017-experimental-cores-feed.md)):** **No promises — work in progress.** Enters per core when a commit on its published branch builds and passes producer timing and seal checks.

2. **No fixed core lists in release plans.**
   Platform milestones (including the DE25-led `v1` public release) define platform, UX, display, reliability, and legal exit gates — never a frozen list of cores. Any native core (`fes.*`) or MiSTer port (`mister.*`) enters `Experimental`, `Nightly`, or `Stable` independently whenever that `(core, board)` cell earns the channel's bar, before or after `v1`. Live channel membership lives solely in the signed catalogs (`fes-system/fes-distribution` and `catalog.fes-system.org`), rendered on `fes-system.org/cores/` and summarized in [What FES is today](../what-fes-is-today.md).

3. **`Stable` audit before `v1`.**
   Before cutting the `v1` public release, every cell in `v2/stable` is audited against **both** halves of the `Stable` bar (~98% wide-library fidelity *and* complete icons, overlays/surrounds, normalized button maps, and control legends). Cells missing either half stay in `Nightly` until those gaps close.

4. **Legacy `release_scope` wire field.**
   Until Catalog v2 retires `release_scope`, `v1` and `v2` both denote default catalog visibility within a channel, while `held-back` hides utilities, diagnostics, or held-back variants behind **Show all cores**.

This amends the core promotion criteria in [ADR 0009](0009-release-channels-and-cadence.md) while keeping [ADR 0017](0017-experimental-cores-feed.md)'s per-core experimental feed mechanics intact.

## Consequences

- Roadmap documents stay accurate without routine edits whenever a core is ported, improved, or promoted.
- `Stable` becomes a genuine product guarantee rather than just an emulation check: if a machine is on `Stable`, its icon, overlays, surrounds, BIOS prompts, and controller layout feel cohesive and predictable from the sofa.
- Newly working ports and native cores can land quickly on `Nightly` while their icons, surrounds, and normalized button maps are finished for `Stable`.
