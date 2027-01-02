# FES v1 first release: first boot and setup

This page records the 1 November 2026 v1 decisions and the first-run flow
that Tenfoot ships today. The live setup steps are in
`sources/FogCast/ui/tenfoot/setup.go` and the `setup-*` rooms under
`sources/FogCast/ui/rooms/examples/`.

Related: [GTM plan](de10-first-release-gtm.md),
[support matrix](../support-matrix.md),
[bundled firmware](../bundled-firmware.md),
[ADR 0014](../adr/0014-firmware-from-the-catalog.md).

## v1 first-release decisions

Deano chose an initial DE10-only v1 scope on 1 November 2026 (four home-computer
families). On 26 December 2026 the primary board changed to the DE25-Nano with
the DE10-Nano as the lite option, and on 2 January 2027 Deano replaced fixed
per-release core lists with evergreen channel quality bars
([ADR 0021](../adr/0021-channel-quality-bars.md) and the
[v1 roadmap in the forward plan](forward-plan.md#v1-de25-nano-first-de10-nano-as-the-lite-option)):

- **`Stable`:** Works ~98% like the real machine across a wide range of games and
  applications (feels very much like the real thing) *and* includes finished
  living-room polish: proper icons, clean BIOS/media prompts, working in-play
  Menu/loading/surround overlays, and consistent button maps & pad-matched
  legends (no guessing Coin, Start or Pause).
- **`Nightly`:** Works like the real machine on a sampling of games and
  applications, while broader testing or full `Stable` UX/control polish is still
  in progress.
- **`Experimental`:** No promises — work in progress.

The Tenfoot UX, controller, folder, and firmware first-run decisions below still
stand; the historical 1 November core bullets below are preserved only as provenance
for the [firmware licensing record](v1-firmware-licensing.md).

The [firmware licensing record](v1-firmware-licensing.md) links here as the
v1 first-release decisions.

**Decisions in brief (Deano, 1 Nov 2026):**

- v1 cores: ZX81 family, Spectrum family, Atari ST, C64. PC/XT (pcxt) and
  pc386 are v2.
- Home shows a family as one tile; once two or more of its models are
  installed, each has its own (changed 30 December 2026).
- The user chooses the games folders; FES suggests but imposes no layout.
- Ship legally redistributable firmware where possible; show firmware info
  on first use of each system.
- Aim for broad controller support (GameControllerDB); test a short list
  well and mark those Tested.

| # | Question | Decision (Deano, 1 Nov) |
| --- | --- | --- |
| 1 | What Home shows | Family tiles plus a Recent/Continue row. No Library destination in v1. |
| 2 | Games folder layout | The user picks the folders. The picker suggests likely folders (e.g. existing `games/<System>` dirs) but no FES layout is imposed. |
| 3 | Firmware/ROMs | Ship redistributable firmware where permitted and show firmware info on first use of each system. See the [firmware licensing record](v1-firmware-licensing.md). |
| 4 | Controllers | Aim to support any pad (GameControllerDB); test a short list well and mark those as Tested. |
| 5 | Model tiles on Home | One tile per family, or one per installed model once there are two or more (changed 30 December 2026; was families only). |

The original November scope table named ZX81, Spectrum, Atari ST and C64 as
v1, with PC/XT and pc386 as v2. Later registered cores stay on the
[support matrix](../support-matrix.md). Held-back cores are hidden from the
release catalog, not deleted.

## First-run setup as shipped

With no first-run marker in `tenfoot.json`, starting Home opens setup
instead (`App.SetFirstRun`). The kit enables that gate for a rooms Home.
Skip setup goes to Home, which then offers to finish the skipped steps.
An unfinished first run reopens at the saved step after a restart.

The steps, in order:

| Step | Room | What happens |
| --- | --- | --- |
| Controllers | `setup-controllers` | Find the player's pad, try its buttons, swap A and B if needed. A keyboard works everywhere. A Bluetooth pad pairs when its pairing button is held. Skip setup is available here. |
| Network | `setup-network` | Shown only when the kit has no wired address. Continue appears once DHCP gives an address. Continue offline skips Update. When the host can set a static address, the step also offers **Set a static address**. |
| Update | `setup-update` | Shown only with a network. Setup grows the data partition to fill the card, then updates kit software, the system image, and installed cores on the chosen lane (Stable, Nightly, Experimental). |
| Start | `setup-start` | **Get me playing** walks the guided steps. **Set up myself** goes straight to Ready. |
| Pick your systems | `setup-systems` | Guided path, and only with a network. Lists catalog machines a family at a time. Each row says what it needs: nothing, a free system file the catalog brings, or the owner's own ROM files. Ticked rows install together with their starter games. |
| Games folders | `setup-folders` | Guided path. Choose or confirm a games folder for each computer family, then scan. FES only reads chosen folders; it never moves, renames or creates files. |
| Ready | `setup-ready` | Summary of games, machines ready to start, machines that still need firmware files, and games per machine. Finish writes the first-run marker and opens Home. |

Network is optional for play: Continue offline keeps Home working with what
is on the card. Catalog systems need a network, so an offline kit skips
**Pick your systems**.

### Bluetooth pairing

While a setup room shows, setup keeps a Bluetooth pairing window open
(`setupPairingWindow`, 2 minutes, renewed below 1 minute remaining). A pad,
keyboard or mouse in pairing mode appears without a separate pairing step.
Settings over setup owns Bluetooth: its Pair and Stop stay as the person
left them.

### Static IP

Settings › Network sets a static address as a trial the kit host undoes
unless Keep comes in time (`settings_network.go`). The first-run Network
step offers the same action when the host can set a static address, and
hides it when the host cannot.

### Starter games

[`scripts/starter_games.py`](../../scripts/starter_games.py) stages the
catalog's starter games: Thwaite 0.03 and Concentration Room 0.02 for the
NES, both by Damian Yerrick under GPL-3.0-or-later. Publish them with
`[[starter_games]] dir = "..."`. **Pick your systems** installs a ticked
row together with its starter games when the catalog lists them.
`config/catalog-v2/official.toml` currently has no `[[starter_games]]`
entries.

### Firmware and the catalog

Kit software still stages the bundled firmware and the PC/XT FreeDOS disk
([bundled firmware](../bundled-firmware.md)). [ADR 0014](../adr/0014-firmware-from-the-catalog.md)
moves those objects to the catalog so a kit fetches a core's firmware with
the core. Catalog v2 can list `firmware` entries; the index writes the
list only when it is not empty. `config/catalog-v2/official.toml` currently
has no `[[firmware]]` entries. No catalog may list firmware until the kits
that follow it run a reader, and publishing the first entries needs
Deano's OK.

On a Linux kit, Tenfoot's catalog manager installs a core's firmware
entries with the core through
`PUT /api/v1/library/firmware/catalog/{id}`. A catalog object wins over a
bundled one for the same core and ROM. FesOS still has no catalog
firmware store (ADR 0014) and keeps its bundled files until it does.

The first-use firmware card still shows once per family. See
[bundled firmware](../bundled-firmware.md#the-first-use-card).

## Settings after first run

Setup does not replace Settings. After Ready, the person uses Settings for
controllers, games folders, firmware, display, network (including static
IP), updates, and **Run setup again**. Get More and Systems cover machines
that **Set up myself** left for later.
