# Core catalog, MiSTer RBF distribution, themes/rooms and game-core UI

**Status:** proposed design specification (29 November 2026, written against `main` `2d871d656`).

FES now boots directly into Tenfoot on `FESDATA3` with only `fes.menu` and the idle RBF in the base image, installs immutable `.fcore` archives through [kit-core-library](../kit-core-library.md), hot-reloads Lua room packs with automatic rollback ([room_install.go](../../sources/FogCast/ui/tenfoot/room_install.go)), and supports running unmodified upstream MiSTer binary `.rbf` cores on DE10-Nano (`mister-megadrive-v1`, `mister-sms-v1`, `mister-gameboy-v1`). What is missing is the remote distribution layer above those local installers and a Tenfoot browsing model that scales beyond the six Tier-1 computer families.

## Foundations and current gaps

This design builds directly on the existing contracts rather than introducing parallel installers or runtimes:

| Area | Existing foundation | Current gap |
| --- | --- | --- |
| Durable core storage | [`kitpackages`](../../sources/FogCast/internal/kitpackages/store.go) and [`kit-core-library.md`](../kit-core-library.md) store immutable `.fcore` archives on `FESDATA3` | No deselect, uninstall, or unreferenced-archive prune API |
| Update boundaries | [`modular-updates.md`](../modular-updates.md) and [`forward-plan.md`](../plans/forward-plan.md) define OS, kit software, core, and room boundaries | `Settings > Updates` (`#1350`) is still a placeholder; no remote catalog fetch or bundle index |
| Published catalog | [`corecatalog/catalog.go`](../../sources/FogCast/corecatalog/catalog.go) loads and verifies a canonical-JSON local `catalog.json` | Local-only; hard-requires `^fes\.` core IDs (rejects `mister.*`), lacks `core_class`, compatibility filters, or Ed25519 signatures |
| MiSTer binary cores | [`package_mister_gameboy.py`](../../sources/misteross/scripts/package_mister_gameboy.py) and [`de10_nano.yaml`](../../sources/mister-packages/packages/programming/de10_nano.yaml) wrap upstream `.rbf` binaries as format-2 `.fcore` | No client-side recipe wrap or local `.rbf` import on the kit |
| Themes & rooms | [`ui/theme/theme.go`](../../sources/FogCast/ui/theme/theme.go) styles Go overlays and injects `room.theme`; [`rooms.md`](../../sources/FogCast/docs/rooms.md) handles `.zip` install and rollback | `ui/theme` still defaults to the legacy dark `fbgrid` palette while `families.lua` hard-codes the warm-paper palette (`#F4F0E8` / `#235A46`); no remote room/theme catalog |
| Home & system screens | [`ux/README.md`](../ux/README.md), [`core-screens/README.md`](../ux/references/core-screens/README.md), [`systems.lua`](../../sources/FogCast/ui/rooms/stdlib/systems.lua) (rows from each core's catalog `presentation`) | Built around 6 computer families and machine-first workbenches (`example.core`); no game-first console UI or pagination for 1,000+ ROM libraries |

---

## Hosting and distribution architecture

Kit downloads use **static HTTPS + Ed25519-signed JSON catalogs + SHA-256 content-addressed blobs**. There is no custom dynamic backend, database, or user-account requirement, and the exact same catalog and blob layout works over HTTPS, a CDN, a LAN HTTP mirror, or an offline USB/SMB drive.

```mermaid
flowchart LR
  subgraph Org["FES GitHub Org (Source and Governance)"]
    FES["fes (OS, runtime, FogCast, 1st-party cores)"]
    CAT["catalog (Signed manifests, MiSTer recipes, publish CI)"]
    WEB["website (Quickstart, flashing, generated support matrix)"]
  end

  subgraph VPS["Static VPS Origin (Caddy HTTPS + Range)"]
    IDX["catalog/v2/{stable,experimental,nightly}/index.json + .sig"]
    BLOBS["blobs/sha256/ab/hash (.fcore, bundles, rooms, themes, icons)"]
  end

  subgraph Upstream["Upstream MiSTer"]
    MISTER["MiSTer-devel/Distribution_MiSTer (Pinned raw .rbf binaries)"]
  end

  subgraph Kit["DE10 / DE25 Kit (FogCast)"]
    CLIENT["Catalog Client (Ed25519 verify, board/ABI filter, RBF wrap)"]
    STORE["Local Installers (kitpackages, rooms, themes, applianceupdate)"]
  end

  FES -->|"Release artifacts"| VPS
  CAT -->|"CI / nightly publish"| VPS
  CAT -.->|"Drives matrix"| WEB
  VPS -->|"Signed index and immutable blobs"| CLIENT
  MISTER -.->|"Raw .rbf fetch + SHA-256 verify"| CLIENT
  CLIENT --> STORE
```

### GitHub organisation layout

Moving out of personal repositories should stay minimal — three purposeful repositories in the FES organisation, plus external community repositories linked by URL and digest:

| Repository | Ownership & contents | Why keep it separate |
| --- | --- | --- |
| **`fes`** | Live repository `fes-system/fes`, seeded as a fresh history ([ADR 0005](../adr/0005-new-org-fresh-repositories.md)). The private archive `DeanoC/fes` is not this tree, and its issue numbers do not map here. Contents: OS, kernel, `libmister-runtime`, `FogCast`, `misteross`, `mister-packages`, and first-party `fes.*` cores | Fresh public history without the archive's ROM bytes; current agent workflows live in this repository |
| **`catalog`** | Declarative TOML/YAML definitions for official cores, MiSTer RBF recipes, first-party/featured rooms and themes, schema validation CI, and the release signing/publishing tool | Gives contributors a small, friendly front door to submit tested themes, rooms, or MiSTer recipes without cloning or building the FPGA monorepo |
| **`website`** | End-user quickstart, flashing guide, release downloads, and a hardware/core matrix generated automatically from `docs/support-matrix.json` and `catalog` | Separates consumer onboarding from developer/HIL docs (`#1356`) |

Third-party room or theme authors keep their own repositories and register a release URL + SHA-256 in `catalog` (or publish their own self-signed third-party catalog URL).

### Static VPS origin

The VPS acts as a boring, immutable static file server (for example **Caddy** with automatic TLS, optionally fronted by Cloudflare Free):

- **Catalog endpoints:**
  - `/catalog/v2/stable/index.json` and `/catalog/v2/stable/index.json.sig`
  - `/catalog/v2/experimental/index.json` and `.sig`
  - `/catalog/v2/nightly/index.json` and `.sig`
- **Content-addressed blobs:**
  - `/blobs/sha256/<first-2-hex>/<sha256>` for `.fcore` packages, kit-software bundles, OS images, room `.zip` packs, theme packs, and pre-scaled icon thumbnails.
- **Atomic publish order:** CI or Powerboat uploads all new immutable blobs first, waits for availability, and only then atomically swaps `index.json` and `index.json.sig`.
- **Operational advantages:**
  - Permanent URLs decoupled from GitHub repository renames or multi-hop release redirects.
  - Immune to GitHub's 60 req/hr unauthenticated API limit on home kits.
  - Native HTTP `Range` support for resumable downloads on flaky Wi-Fi.
  - Hosts nightly-qualified builds and thumbnails without cluttering GitHub Releases.

### Channels, multi-source trust and offline installs

- **Default configuration:** Kits ship with the official FES catalog pinned to the built-in FES Ed25519 public key on the `stable` channel. Users can opt into `experimental` or `nightly` per kit in `Settings > Updates`.
- **Custom catalogs:** Users can add third-party catalog URLs (HTTPS or local path) with explicit Ed25519 key pinning. Every entry displays a clear provenance badge (`FES Official`, `MiSTer Verified`, or `Community`) — never silently merging unverified sources under official badges.
- **Offline equivalence:** Copying `index.json`, `index.json.sig`, and referenced blobs (or raw `.rbf` / `.fcore` / `.zip` files) onto a USB stick or SMB share uses the exact same verification and install path.

---

## Three-tier core sourcing and system-bound persistence

FES supports three complementary ways for a core package to reach `FESDATA3/core-library`, all landing as the same verified immutable `.fcore` archive:

1. **First-party FES cores (`fes.*`) — sealed `.fcore` archives.**
   Built from source in `fes` (including future FES source forks of open-source MiSTer cores when adding session display, DE25 Agilex 5 shells, or open-toolchain builds). Distributed as pre-sealed `.fcore` archives on GitHub Releases and mirrored on the VPS.
2. **Upstream MiSTer binary RBFs (`mister.*`) — signed recipes wrapped on the kit.**
   For unmodified upstream MiSTer binaries, the FES catalog publishes **only a signed wrapper recipe** — upstream `.rbf` URL (such as `MiSTer-devel/Distribution_MiSTer`), exact `rbf_sha256` and `rbf_size`, `programming_profile` (for example `mister-gameboy-v1`), `abi`, `interfaces`, media extensions, save behavior, and upstream license metadata. On install, FogCast fetches the raw `.rbf` directly from upstream (or picks it up from a local USB/SMB drive offline), checks exact byte length and SHA-256, generates the format-2 `manifest.json`, writes the `.fcore` locally, and installs it via `POST /v1/core-packages`.
   - *Why recipes instead of re-hosting third-party `.rbf` files:* eliminates third-party binary redistribution and GPL source-mirroring friction on the VPS, saves storage/bandwidth, and guarantees exact upstream binary provenance.
3. **Local / sideloaded cores (USB or SMB) — offline & custom RBFs.**
   Users can browse a drive for `.fcore` or raw `.rbf` files:
   - If a raw `.rbf`'s SHA-256 matches a known recipe in the cached catalog, FogCast wraps it automatically offline with full metadata, icons, and folder defaults.
   - For unknown/custom `.rbf` files (such as developer test builds or closed-source betas), an **Advanced > Import local RBF** flow requires choosing a runtime-admitted `programming_profile` (or refuses cleanly if no safe profile matches) and marks the entry `Local / Unverified`.

### System-bound persistence rule

> **Contract:** Games folders, library metadata, favorites, play history, per-game settings, and battery SRAM / disk saves **must bind to the logical `system` ID** (for example `gb`, `sms`, `megadrive`, `c64`), **never to `core_id`** (`mister.gameboy` vs a future `fes.gameboy`).

Binding user data to `system` guarantees that when a user switches implementations — for example upgrading from an upstream `mister.gameboy` RBF to a source-built `fes.gameboy` core with session display — every ROM, cover, favorite, and MBC1 battery save works immediately without migration.

---

## Catalog v2 contract and local storage lifecycle

`sources/FogCast/corecatalog/catalog.go` is upgraded from a local-only `fes.*` reader into a versioned `catalog.v2` package covering cores, rooms, themes, kit software, and OS images.

### Signed index format

`index.json` uses the same deterministic canonical JSON encoding already implemented in [`corecatalog/catalog.go`](../../sources/FogCast/corecatalog/catalog.go#L150-L160) (sorted keys, compact UTF-8, no HTML escaping), paired with a detached base64 Ed25519 signature in `index.json.sig` computed over the canonical bytes of `index.json` (with any top-level signature field excluded, or detached over the exact file bytes).

```json
{
  "schema_version": 2,
  "publisher_id": "org.fes.official",
  "channel": "stable",
  "published_at": "2026-11-29T22:00:00Z",
  "cores": [
    {
      "core_id": "mister.gameboy",
      "system": "gb",
      "family_id": "gb",
      "label": "Game Boy",
      "core_class": "handheld",
      "system_group": "",
      "origin": "mister-rbf",
      "standing": "supported",
      "version": "2026.6.3",
      "license": "GPL-2.0-or-later",
      "homepage": "https://github.com/MiSTer-devel/Gameboy_MiSTer",
      "release_notes": "Upstream binary wrapped for DE10-Nano with MBC1 SRAM persistence.",
      "icon": { "url": "blobs/sha256/ab/ab12...", "sha256": "ab12...", "size": 4120 },
      "compatibility": {
        "platform": "de10_nano",
        "programming_profile": "mister-gameboy-v1",
        "abi": { "id": "fes.application", "major": 1, "minor": 0 },
        "required_interfaces": [
          { "id": "fes.audio.pcm-s16-stereo-48k", "major": 1, "minor": 0 },
          { "id": "fes.gamepad", "major": 1, "minor": 0 },
          { "id": "fes.media.blob", "major": 1, "minor": 0 },
          { "id": "fes.media.blob-stream", "major": 1, "minor": 0 },
          { "id": "fes.video.fixed-720p60", "major": 1, "minor": 0 }
        ]
      },
      "media_profile": {
        "extensions": [".gb", ".gbc"],
        "requires_media": true,
        "system_menu_label": "",
        "supports_saves": true,
        "firmware_required": [],
        "suggested_folders": ["games/Gameboy", "games/gb"]
      },
      "artifact": {
        "kind": "mister-rbf-recipe",
        "upstream_url": "https://raw.githubusercontent.com/MiSTer-devel/Distribution_MiSTer/.../Gameboy_20260603.rbf",
        "rbf_sha256": "b282728c2bb6f21c49fb39e3cc1c78966a8c1b06fc5ca0ec343eb10e7a4f5bbe",
        "rbf_size": 3782524,
        "target_device": "5CSEBA6U23I7"
      }
    }
  ],
  "rooms": [],
  "themes": [],
  "kit_software": [],
  "os_images": []
}
```

Key schema changes from catalog v1:

- **Namespaced IDs:** Lift the `^fes\.` regex restriction in `corecatalog` to admit `fes.*`, `mister.*`, and `community.*` core IDs while retaining strict lowercase `[a-z0-9.-]` validation and size caps.
- **Dual artifact union:** `artifact.kind` is either `"fcore"` (`url`, `sha256`, `size`, `package_id`, optional `video_parts[]`) or `"mister-rbf-recipe"` (`upstream_url`, `rbf_sha256`, `rbf_size`, `target_device`, optional `mirror_urls[]`).
- **UI classification:** `core_class` (`computer` | `console` | `handheld` | `arcade` | `utility`) and `system_group` (e.g. `"arcade"` for future multi-RBF grouping) drive UI presentation without hard-coding core IDs in Lua or Go.
- **Release scope:** optional `release_scope` (`v1` | `v2` | `held-back`) is a core's place in the release plan (decided 2026-12-05: catalog data looked up by core id, not the sealed descriptor). Launchers list `v1` and `v2` cores by default and the rest only under Show all cores; an entry without it is held back. Kits ship the reader before the official catalog sets it, because `DecodeIndexV2` rejects unknown fields. Tenfoot reads it from each installed core's saved entry; a core with no entry is held back (Deano, 2026-12-06).
- **Origin and source (ADR 0011):** `origin` is `fes-native` | `mister-rbf` | `mister-port` | `community`; launchers badge native vs port from `origin` only, never from the core id. Optional `source` names where the core was built from: `repo` and `commit` (40-hex, the corresponding source) and, together or not at all, `upstream_repo` and `upstream_commit` (the upstream commit last merged). A `mister-port` must carry `source` with its upstream. Optional `credits` is a list of up to 32 short author lines. `homepage` names the fork for a port. Kits ship the reader before the official catalog sets any of these, because `DecodeIndexV2` rejects unknown fields and values; the room API exposes them on each catalog core row as `homepage`, `source_repo`, `source_commit`, `upstream_repo`, `upstream_commit` and `credits`.
- **Firmware (ADR 0014):** optional `firmware[]` lists free firmware and disks for cores. Each entry is one bundled-firmware object (`id`, `kind` `firmware` | `disk`, `name`, `version`, `core_id`, `rom_id` for firmware only, `licence`, `licence_name`) whose `url`/`sha256`/`size` blob is a plain tar of the object's `manifest.json`, image and licence text. One image per core and ROM and one disk per core. The publisher builds entries from staged object directories (`[[firmware]] dir = ...`) and leaves the field out when there are none, because kits that predate it refuse an index that names it.
- **Rooms & themes entries:** Include `id`, `title`, `author`, `version`, `min_ui_api`, `description`, `preview_images[]`, `url`, `sha256`, and `size`.

### Runtime compatibility filtering

The catalog client filters every entry against the kit's live capabilities read from the runtime and agent:

1. **Board match (`platform`):** Entries for other boards (for example `de25_nano` when running on `de10_nano`) are hidden by default.
2. **Profile & ABI admission (`programming_profile`, `abi`, `required_interfaces`):**
   - If the installed runtime admits the profile, ABI, and interfaces, the core is installable immediately.
   - If the catalog also advertises a newer `kit_software` bundle that adds the required profile (such as a newly supported MiSTer bridge profile), the UI keeps the entry visible but marks it **`Requires kit software update`** with a direct action to open Updates — never letting a user download a core the kit cannot boot.

### `FESDATA3` storage and download lifecycle

| Asset | Storage path on `FESDATA3` | Lifecycle additions needed |
| --- | --- | --- |
| Cores | `/run/fogcast/fesdata3/core-library` | Add safe `DELETE` / deselect / prune endpoints to `kitpackages`: never remove factory packages or the currently running package; retain rollback versions unless explicitly pruned |
| Rooms | Configured `rooms_dir` on `FESDATA3` | Reuse `rooms.Install` + atomic trial-open and rollback ([`room_install.go`](../../sources/FogCast/ui/tenfoot/room_install.go)) |
| Themes | `/run/fogcast/fesdata3/themes` | New bounded store for `.toml`/`.json` theme files (or `.zip` packs containing theme tokens + custom system icons) |
| Catalog & art cache | `/run/fogcast/fesdata3/catalog-cache` | Bounded LRU cache for verified `index.json`, core icons, and pre-scaled cover thumbnails |

Downloads run in a **non-blocking background queue** inside the kit agent/host:

- Atomic temp-file write + HTTP `Range` resume + exact SHA-256 verification before moving into `core-library`, `rooms`, or `themes`.
- Byte-accurate progress events exposed to Tenfoot (`downloading`, `verifying`, `wrapping`, `ready`, `failed`).
- Safe during active gameplay: core/room/theme downloads never restart services or touch the FPGA.

---

## Unifying themes and rooms

Today visual styling is split across two mechanisms that evolved separately:

- [`ui/theme/theme.go`](../../sources/FogCast/ui/theme/theme.go) stores global color, spacing, bezel, and typography tokens (still defaulting to the legacy dark-blue/yellow `fbgrid` look) and passes `room.theme.*` into Lua via [`api_room.go`](../../sources/FogCast/ui/rooms/api_room.go#L70-L88).
- [`families.lua`](../../sources/FogCast/ui/rooms/stdlib/families.lua#L20-L30) defines the newer warm-paper FES look (`#F4F0E8` background, `#235A46` accent) inline in Lua (the cover Home that also carried it in TOML is removed).

### Target contract

1. **Theme = global visual skin (data-only tokens, zero code).**
   - Expand `ui/theme.Theme` with the semantic palette used across all modern FES rooms and Go overlays: `background`, `surface`, `raised`, `text`, `secondary`, `divider`, `accent`, `on_accent`, `highlight`, plus the existing typography, safe-area, and bezel tokens.
   - Promote the warm-paper FES palette to `theme.Default()` so Go overlays (Settings, Launch overlay, pickers) and Lua rooms share one baseline automatically.
   - Standard rooms (`fes-cores`, `core`, `console`, `catalog`, `computers`, `system`) read `room.theme.*` instead of hard-coded hex tables.
   - Built-in and downloadable themes (for example *Paper Light*, *Dark Lounge*, *CRT Amber*, *High Contrast*) live as small `.toml`/`.json` packs (or `.zip` packs with optional system icons) with **instant live apply and 10-second revert confirmation**.
2. **Room = layout & experience (Lua + assets `.zip` pack).**
   - Rooms are for distinct browsing experiences and tools: the default *Home*, *ZX81 Workshop*, *Homebrew Club*, *Coleco Arcade*, or community-authored alternate Home layouts.
   - By default, a room inherits the user's active global **Theme**.
   - An authored set-piece room (such as *Coleco Arcade* or a themed *Homebrew Club* showcase) may declare `[theme]` overrides in `room.toml` when its artwork requires a fixed signature palette.

**Where users find them:**

- **Settings > Display & Appearance** (and **Get More > Themes**) for Themes: *"Change colors and look"*.
- **Get More > Rooms** (and Home room pinning/picker) for Rooms: *"Add layouts, workshops and curated spaces"*.

---

## Tenfoot UI architecture: computers vs. game cores

Mixing general-purpose computers with cartridge/handheld game consoles exposes a fundamental UX split. Booting a bare ZX81 or Atari ST into BASIC/GEM and formatting blank floppy disks makes complete sense for a computer; showing a "Drives / New disk / Start bare" panel for a Game Boy core with 800 ROMs does not.

### Archetype split driven by `core_class`

| Dimension | `computer` (`fes.zx81`, `fes.spectrum`, `fes.c64`, `fes.atari-st`, `fes.pcxt-dos`, `fes.pc386`) | `console` / `handheld` (`mister.megadrive`, `mister.sms`, `mister.gameboy`, future NES/SNES/PCE) | `arcade` (future MiSTer arcade RBFs) |
| --- | --- | --- | --- |
| **Mental model** | **Machine-first**: pick a model/expansion, manage drives/disks, boot bare or load software | **Game-first**: pick a game and play immediately | **Game-first**: one unified Arcade shelf across many single-game RBFs |
| **Primary room** | **`example.core`** (existing [core screen](../ux/references/core-screens/README.md)): Model switcher, fixed facts, Drives & Disk Shelf, Expansions, Software list | **`example.console`** (new Lua room): fast cover grid or dense list, Hero metadata (box art, save badge, pad badge, Play), quick filters | **Virtual Arcade shelf** (Phase 4): single shelf listing titles; each game binds to its RBF ID and offers one-click RBF install if missing |
| **Bare boot** | Prominent **Start** button | Optional (BIOS / system UI appears as a normal launchable entry when supported, e.g. Saturn / PSX CD player & memory manager) | None |
| **Persistence UX** | Explicit writable disk shelf (`Your disks`), disk sets, cassettes | Automatic per-game battery SRAM (such as Game Boy MBC1) shown as a subtle **Saved** badge | High-score / NVRAM badge |
| **Media onboarding** | Firmware status + per-drive picker + optional games folder | Auto-detected games folder on install + one-click background scan | Auto-detected MRA/ROM folder |

Later CD/BIOS-era consoles (such as Saturn, PlayStation, or Mega-CD) and consoles with built-in software can boot without a game disc or cartridge into their internal system menu (CD player, memory card manager, clock/BIOS setup). Rather than adding a computer-style bare Start panel to `example.console`, cores with `requires_media: false` and a non-empty `system_menu_label` (for example `"Saturn System Menu"`) expose that internal UI as a normal launchable entry right alongside games in the shelf once required BIOS firmware is present.

### Scalable Home (`example.fes-cores`)

Home replaces its hard-coded 6-family list with manifest- and inventory-driven shelves that **hide empty rows**. On a stock v1 kit with only the four computer families installed, Home looks essentially identical to today; as game cores are installed, shelves appear naturally without crowding:

1. **Continue / Recently Played** — unified across computer software and console/handheld games (hidden until a title has been played).
2. **Favorites** — starred titles across all systems (hidden until at least one title is favorited).
3. **Computers** — installed `computer` families (`example.core` / `example.hardware`).
4. **Consoles & Handhelds** — installed `console` and `handheld` systems (`example.console`), horizontally scrollable with `L1`/`R1` group jump when many systems are installed.
5. **Arcade** — single entry tile, shown only when arcade cores or titles exist (Phase 4).

Top header navigation stays calm and consistent: `Home` · `Games` *(unified cross-system Library, shown once games exist)* · `Get More` *(Catalog)* · `Settings`.

### Coping with huge game libraries (1,000–10,000+ ROMs) on DE10-Nano

DE10-Nano uses a dual-core ARM Cortex-A9 with CPU-rastered Tenfoot frames. Handling thousands of ROMs cleanly requires keeping heavy data work in Go and rendering only the visible window in Lua:

1. **Windowed / virtualized Go queries:**
   Lua rooms never load full system ROM lists into Lua tables. A small Go query bridge (backed by the indexed library store) performs sorting, filtering, text matching, and letter-bucket offsets, returning only the visible page window (for example 24–40 rows) plus total count and A–Z index offsets.
2. **Fast D-pad ergonomics in `example.console`:**
   - **`L1` / `R1` letter jump:** Steps directly between `# A B C … Z` buckets with a crisp centered letter overlay.
   - **`Y` Search:** Incremental filter via the existing on-screen keyboard (or direct typing when a USB keyboard is attached).
   - **Quick filter chips:** `All` · `Favorites` · `Played` · `Has Save` · `Folders` (preserves user subfolder structure such as `Homebrew`, `Japan`, `Translated`).
   - **Optional edition collapsing:** Collapse multi-region/revision filenames such as `Game (USA)` / `Game (Europe)` / `Game (Rev A)` into one catalog entry and reuse FES's existing **`Needs a choice`** picker ([`ux/README.md`](../ux/README.md#understand-readiness)) to choose a region/revision.
3. **Smooth post-install onboarding:**
   Immediately after installing a game core (for example `mister.gameboy`), FogCast checks connected USB/SD/SMB roots against `media_profile.suggested_folders` and [`internal/systems/table.go`](../../sources/FogCast/internal/systems/table.go) aliases (`games/Gameboy`, `games/gb`, `games/Genesis`, `games/SMS`) and prompts: *"Found 142 games in `games/Gameboy` — Scan now?"*
4. **Lazy, pre-scaled cover thumbnails:**
   Titles render immediately with system-colored fallback cards. A bounded background worker fetches/downscales cover art to exact display size into `FESDATA3/catalog-cache` so full-resolution PNG decoding never stalls frame pacing or moves focus under the user.

### `Get More` (`example.catalog`) and `Settings > Updates` (`#1350`)

- **`Get More` (`example.catalog` Lua room):**
  - Tabs: **Featured** · **Cores** *(filterable by `All`, `Computers`, `Consoles & Handhelds`, `Arcade`, `Experimental`)* · **Rooms** · **Themes**.
  - Core detail sheet shows: origin badge (`FES Official` / `MiSTer RBF` / `Community`), standing (`Tier 1` / `Supported` / `Experimental`), firmware status (built-in vs user-supplied), battery-save support, download size, and actions (**Install**, **Update**, **Versions / Rollback**, **Remove**).
  - Room cards show screenshots + **Install & Try** (using existing rollback on error).
  - Theme cards show live color swatches + **Install & Apply** (instant preview + Revert).
- **`Settings > Updates` (completes `#1350`):**
  - One unified screen listing **OS Image**, **Kit Software**, **Installed Cores**, **Installed Rooms**, and **Installed Themes**.
  - Includes **Update all compatible**, channel selector (`Stable` / `Experimental` / `Nightly`), custom catalog sources, **Install from USB / folder**, and per-item version rollback.

---

## Phased implementation roadmap

Each phase is shippable independently without blocking ongoing v1 DE10 release work:

1. **Phase 1 — Catalog v2, signing and core manager backend**
   - Define `catalog.v2` JSON schema and Ed25519 signature verification; stand up the `catalog` repo and static VPS origin layout.
   - Generalize `sources/FogCast/corecatalog` for HTTPS fetch with `Range`, bounded cache on `FESDATA3`, namespaced `mister.*` / `community.*` IDs, `core_class`, board/profile filtering, and **client-side MiSTer RBF recipe wrapping**.
   - Add safe deselect/uninstall/prune to `kitpackages` and remote fetch adapters for rooms and themes.
2. **Phase 2 — Unified updates, `Get More` and theme unification**
   - Implement `Settings > Updates` (`#1350`) and the `example.catalog` Lua room (plus offline USB/SMB `.fcore`/`.rbf`/`.zip` import).
   - Expand `ui/theme` semantic tokens with the warm-paper default and migrate standard Lua rooms to read `room.theme.*`, plus live theme switching in `Settings > Display & Appearance`.
3. **Phase 3 — Game-core archetype and scalable Home**
   - Drive Home (`example.fes-cores`) from installed core manifests/inventory (`Computers`, `Consoles & Handhelds`, hidden empty shelves) instead of hard-coded 6-core visibility.
   - Bind folders, favorites, and battery saves to `system` rather than `core_id`.
   - Build `example.console` with windowed Go pagination, `L1`/`R1` A–Z jump, search, filter chips, battery-save badges, and post-install folder auto-detection.
4. **Phase 4 — Large-library polish, artwork and Arcade**
   - Add bounded pre-scaled cover thumbnail caching on `FESDATA3`, optional region/revision edition collapsing, and the single virtual **Arcade** shelf with on-demand per-game `.rbf` installation.
