# Installed FPGA packages in the library

A library launch selects one installed package, optional media and expansion,
and, for format-3 packages, an explicitly selected named ROM binary. Legacy
firmware slots remain separate. The first ZX81 mid-session tape design lock is
[ZX81 tape media](../../../docs/zx81-tape-media.md).

FogCast keeps installed `.fcore` archives on the host, independently of the
kit's temporary activation staging and immutable appliance image. Installation
does not program the FPGA. A library entry selects an exact installed package
ID; importing another version leaves that selection unchanged.

Entries can be package-only or select immutable imported media. Selection is
data, not compiled code: changing an installed package or media needs no host
rebuild, image rewrite, or service restart. Host import/storage accepts
1..33,554,432 bytes (32 MiB), using bounded-memory streaming. That is a host
storage policy, not a claim about any core's cartridge size.
The target media role is `blob`: legacy delivery accepts 1..16384 bytes with
`fes.simple-computer` 1.0 and `fes.media.blob` 1.0. Packages declaring both
required blob 1.0 and required `fes.media.blob-stream` 1.0 have an offline safe
guarantee of 1..32768 bytes (32 KiB), except that the pinned
`mister-megadrive-v1` programming profile declares 1..4194304 bytes (4 MiB)
for linear cartridges. Launch also requires the runtime's actual observed
endpoint limits and matching package generation, and uses the smaller of the
declared guarantee and the observed maximum.
Transport is never inferred from a core ID or descriptive system field.
Beyond that guarantee, larger media and new roles need additional support; this is not a retail-media
compatibility claim. Original catalog Pong and standalone FES Pong remain separate.

## Tenfoot and API management

Use **Manage FPGA library** under Tenfoot (**Settings → Systems**) or the
operator CLI (`fogcast`) / HTTP `/api/v1/*` endpoints. Import a sealed `.fcore`
archive, select an installed version, and check its target compatibility.
Installed inventory is not proof of compatibility; an offline or busy target
remains unknown. Creating a title and replacing its package still require the
existing host's authoritative compatibility checks.

For a media-backed title, select or upload a ROM/media file explicitly via
Tenfoot's pickers or the CLI/API. The host's 32 MiB import policy is separate
from the core's supported media size. No file extension, core name or successful
upload proves a ROM will run.

Create a title with the selected package and optional media, or select an
existing title to change its package or select/clear its media. These
operations affect the next launch, not the running session. A conflicting
selection must be refreshed and explicitly selected again; mutations never retry
silently with stale `expected_package_id` or `expected_media_id` values.

The title appears in the ordinary **FPGA cores** catalog. The Kit's existing
catalog refresh (normally every 30 seconds while connected and not busy)
discovers it, and its normal launch/Stop controls use the same host session
API. Library management endpoints do not launch or stop a core, expose target
credentials, or add management routes to the paired Kit listener. New runtime
capabilities remain a separate software change.

## Operator commands

Run the host normally, then use its existing API origin:

```sh
fogcast --api http://127.0.0.1:8787 --json core-install /absolute/path/core.fcore
fogcast --api http://127.0.0.1:8787 --json core-list
fogcast --api http://127.0.0.1:8787 --json core-check PACKAGE_ID
fogcast --api http://127.0.0.1:8787 --json core-media-capabilities PACKAGE_ID
fogcast --api http://127.0.0.1:8787 --json core-entry 'Standalone FES Pong' PACKAGE_ID
fogcast --api http://127.0.0.1:8787 --json core-entry 'ZX81' PACKAGE_ID
```

`core-entry` returns the stable `game_id`. The entry appears under **FPGA cores**
in the normal library, where the existing launcher can launch it. The standard
session launch API takes that game ID. Held Select+Start uses the existing
package session lifecycle.

Browse package-backed titles through the ordinary library query, including
the existing library-user favorites overlay (use the host's configured access
credentials when required):

```sh
curl 'http://127.0.0.1:8787/api/v1/games?platform=fpga&sort=title&limit=50'
curl 'http://127.0.0.1:8787/api/v1/games?platform=fpga&collection=favorites&limit=50'
```

These queries return library game IDs, not package digests. Use
`GET /api/v1/library/core-entries/{game_id}` for the selected package/media;
favorites and play history remain tied to the stable game ID.

Standalone FES ZX81 is a ROM-less `fes.simple-computer` 1.0 package
(`fes.zx81` 1.0.0). Required interfaces are `fes.keyboard`,
`fes.media.blob` and `fes.video.fixed-720p60`. It has no `fes.gamepad` and
no persistence layout, so library launches are volatile and there is no
paddle-speed settings API. Remote input attaches on `fes.keyboard`; the
target agent posts the 40-bit matrix through runtime `set_keyboard`. A
package-only library launch starts BASIC (empty `LOAD ""` reports `0/0`).
A selected bounded `.p` blob is delivered through the existing runtime
`load_media` path as part of the host session launch.
`core-load` remains the development loader and does not create this entry.

Our own ColecoVision package (`fes.coleco`, removed) was also ROM-less. Entries
from that time migrate once to an ordinary selected 2,299-byte controller
diagnostic, generated by the MIT-licensed misteross emitter at revision
`1308f94d62061d308a756d5f197d14e81cb4cf5c`.

The exact media SHA-256 is
`ef9443c2787cd02b6d78d233d015b0bbf3fb21d53d1a5890497cdbb7897f053c`.
The embedded bytes and license are retained under
`catalog/seeds/coleco-controllers.{hex,LICENSE}` for migration. The diagnostic
continuously displays both players' joystick and keypad bytes, making
directions, Fire 1, and Fire 2 visible through the controller ports.
It is a controls diagnostic, not a retail-game compatibility claim. The
explicit `core-media` operation remains available for development uploads.
No default ZX81 tape is selected.

Import bytes, then create an entry or change an existing entry:

```sh
fogcast --api http://127.0.0.1:8787 --json core-media-install /absolute/path/controller.rom
fogcast --api http://127.0.0.1:8787 --json core-entry 'Coleco controls' PACKAGE_ID blob MEDIA_ID
fogcast --api http://127.0.0.1:8787 --json core-media-select GAME_ID PACKAGE_ID none MEDIA_ID
fogcast --api http://127.0.0.1:8787 --json core-media-select GAME_ID PACKAGE_ID OLD_MEDIA_ID NEW_MEDIA_ID
fogcast --api http://127.0.0.1:8787 --json core-media-select GAME_ID PACKAGE_ID OLD_MEDIA_ID none
```

`core-media-install` returns `media_id` (SHA-256) and `size`. It streams a
bounded regular file into a private snapshot; changing that file later does not
change stored bytes. CLI upload and catalog storage use bounded buffers rather
than loading the whole file into memory.
Import a changed file to get its new ID, then select it explicitly. `none`
means no media in the checked CLI selection. Media selection validates the
installed descriptor and stored bytes locally, including while the target is
offline. Launch revalidates the target's actual active interfaces and sends the
selected snapshot. Selection never rewrites an active session.
An optional blob declaration is eligible for selection, not a promise that
every target activates it; missing active support fails launch with cleanup.

Import keeps bytes only, not the file's name. A MiSTer port takes the file's
type from its name, so give the name for any file that is not the core's first
type; without it the NES core loads an `.fds` or `.nsf` as a `.nes`:

```sh
fogcast --api http://127.0.0.1:8787 --json core-entry 'NES tune' PACKAGE_ID blob MEDIA_ID=tune.nsf
fogcast --api http://127.0.0.1:8787 --json core-media-name GAME_ID PACKAGE_ID MEDIA_ID tune.nsf
```

Selecting a different file clears the name; set it again with `core-media-name`.

Coleco BIOS and cartridge bytes are imported into the core-media store and
selected separately for each title against the package's named ROM requirements.
The current two-ROM packages require an exact 8192-byte BIOS and an exact-size
cartridge. Importing bytes alone does not select them or affect another title.
To create a title with its cartridge already bound, use
`fogcast core-entry TITLE PACKAGE_ID cartridge MEDIA_ID`. The title and named
cartridge selection are committed together; a two-ROM package still requires
its separately selected BIOS. The `cartridge` role is for entry creation, not
the live-media selection endpoint.
The private `--bios` producer is a separate build-time path.

`core-media-capabilities PACKAGE_ID` works offline and returns:

```json
{
  "package_id": "<selected package digest>",
  "source": "declared-contract",
  "compatibility": "unknown",
  "import_max_bytes": 33554432,
  "media": [{
    "role": "blob",
    "format": "raw",
    "min_bytes": 1,
    "max_bytes": 16384,
    "interface": {"id": "fes.media.blob", "major": 1, "minor": 0},
    "transport": "fes-simple-computer-mailbox-v1"
  }]
}
```

The response describes the host's supported interpretation of the installed
package declaration, not negotiated or measured hardware capacity. A package
with no supported media contract returns `media:[]`. No name-based core
allowlist or mapper inference is used.

A 512 KiB ROM can be imported and retained, but selecting it for an existing
16 KiB core fails before activation and preserves the current selection.
Larger core delivery needs a separately implemented, versioned transport and
an advertised capacity; increasing host storage policy does not enable it.

For a package declaring both required blob interfaces, the offline capability
query instead reports `max_bytes:32768` (`max_bytes:4194304` for the pinned
`mister-megadrive-v1` profile), interface
`{"id":"fes.media.blob-stream","major":1,"minor":0}` and transport
`fes-simple-computer-mailbox-stream-v1`. `compatibility` remains `unknown`:
this is the declared safe guarantee, not a live endpoint query or mapper promise.
For example, import a permitted 32 KiB image and bind it explicitly:

```sh
fogcast --api http://127.0.0.1:8787 --json core-media-capabilities PACKAGE_ID
fogcast --api http://127.0.0.1:8787 --json core-media-install /absolute/path/image.sms
fogcast --api http://127.0.0.1:8787 --json core-entry 'SMS test title' PACKAGE_ID blob MEDIA_ID
```

Use the returned `game_id` with the normal session launch API. The host selects
the explicit target `/v1/development/media-stream` operation, not a widened
legacy endpoint. The runtime observation must report min=1, max in
32768..33554432, and chunk=512; missing support rejects launch with cleanup.
Host delivery remains capped at 32768 even when the endpoint advertises more,
except for the pinned `mister-megadrive-v1` profile, which is capped at
4194304 bytes (4 MiB) or the endpoint's observed maximum, whichever is smaller.
The raw development command `core-media PATH` still accepts only 1..16384
bytes; use `core-media-install` and a library entry for stream delivery.
Software tests and serializer fixtures do not establish SMS hardware acceptance.

To select another installed version or return to a retained version:

```sh
fogcast --api http://127.0.0.1:8787 --json core-select GAME_ID CURRENT_PACKAGE_ID NEXT_PACKAGE_ID
```

This is a checked update: the expected current ID must still match, and the
replacement must belong to the same core and pass target compatibility
inspection. It changes the next launch, not the currently running FPGA.
The game ID, favorites and play history remain stable. Multiple titles may use
one core/package; the same core/title pair returns a conflict. Package changes
preserve selected media and must support its role.

`core-inspect PATH` remains a local inspection command; `core-load PATH` remains
the explicit development loader. Neither creates a library entry.

## API for clients

All operations use the ordinary host API access controls. Target inspection
uses the paired target credential internally. JSON requests reject unknown
fields. No API response exposes the archive's private filesystem location.

| Request | Body / result |
| --- | --- |
| `POST /api/v1/core-packages` | Bounded `application/octet-stream` archive; returns `{package_id,descriptor}` (201 new, 200 already installed) |
| `GET /api/v1/core-packages` | `{packages:[{package_id,descriptor,entries,compatibility:"unknown"}]}` |
| `GET /api/v1/core-packages/{id}` | Validated `{package_id,descriptor}` |
| `POST /api/v1/core-media` | Bounded `application/octet-stream` bytes; `{media_id,size}` (201 new, 200 already stored) |
| `GET /api/v1/core-media/{id}` | Verified `{media_id,size}`, no path or bytes |
| `POST /api/v1/core-packages/{id}/compatibility` | Empty body; `{package_id,descriptor,compatible,compatibility_error,target,target_id,state}` |
| `GET /api/v1/core-packages/{id}/media-capabilities` | Offline declared-contract projection with separate host import policy and supported role limits |
| `POST /api/v1/library/core-entries` | `{"title":"Standalone FES Pong","package_id":"..."}`, optionally `media:[{"unit":0,"role":"blob","media_id":"..."}]` (or `cartridge_media_id:"..."`); returns entry |
| `GET /api/v1/library/core-entries` | `{entries:[...]}` |
| `GET /api/v1/library/core-entries/{game_id}` | `{game_id,title,core_id,package_id}`, plus `media:[{unit,role,media_id,name?,more?}]` ordered by unit for filled slots ([disk sets](#disk-sets) live under each slot's `more`) |
| `PUT /api/v1/library/core-entries/{game_id}` | `{"package_id":"...","expected_package_id":"..."}`; returns entry |
| `PUT /api/v1/library/core-entries/{game_id}/media` | `{"unit":0,"expected_package_id":"...","expected_media_id":"","media_role":"blob","media_id":"..."}`; `unit` (`0..7`) and both expected fields required; empty new role/ID clears only that unit |
| `PUT /api/v1/library/core-entries/{game_id}/media-name` | `{"unit":0,"expected_package_id":"...","media_id":"...","media_name":"GAME.P"}`; records the basename for that unit while that package and media are still selected; any change to that unit clears it |
| `PUT /api/v1/library/core-entries/{game_id}/media-set` | `{"unit":0,"expected_package_id":"...","expected_media_id":"DISK_1","expected_more_media":["ID",...],"more_media":[{"media_id":"ID","media_name":"GAME2.D64"},...]}`; replaces disks 2 to N of that unit's [disk set](#disk-sets); all five fields required; `[]` makes that slot a single disk again |
| `GET /api/v1/library/core-entries/{game_id}/expansions` | Multi-socket shell slot cards: `{game_id,package_id,bus,map,sockets,expansions:[{slot,expansion_id,ready}],ready}` |
| `PUT /api/v1/library/core-entries/{game_id}/expansions/{slot}` | `{"package_id":"...","expected_expansion_id":"","expansion_id":"..."}`; compare-and-swap on one physical slot; empty `expansion_id` clears |
| `POST /api/v1/session/disc` | `{"game_id":"..."}`; copies a [PlayStation disc](#playstation-discs), or a Mega CD, PC Engine CD, Dreamcast or CD32 disc, of the games folder, or the hard disk and CD of a core entry, to the kit ahead of its launch, without touching the running core; 204 when the kit has it |
| `GET /api/v1/session/disc` | `{game_id,done_bytes,total_bytes}` of the copy that is running; an empty `game_id` when none is |
| `POST /api/v1/session/launch` | Existing `{"game_id":"..."}` request |
| `POST /api/v1/session/stop` | Existing Stop operation |

Inventory is local and works offline. Its compatibility is deliberately
`unknown`: use explicit inspection to obtain a current target-specific result.
A valid incompatible inspection returns HTTP 200 with `compatible:false`,
`state:"incompatible"` and a structured compatibility error. An unreachable
or busy target is an observation error, not a compatible result. Entry creation
and package selection require a successful compatible observation. Actual launch
revalidates admission because the runtime may change afterward.

Selection conflicts return HTTP 409. Missing packages/entries return 404.
Malformed input and unsupported selections use the existing canonical error
envelope. Package admission errors preserve the prior active input/media
session; a failure after hardware mutation follows the existing runtime
recovery and truthful session status rules.

## Storage and recovery

The default archive root is `~/.local/share/fogcast/core-packages/`. Embedded
host compositions can set `fogcast.Paths.CorePackages` to an isolated absolute
root. Archives are content-addressed, validated before atomic publication and
revalidated from the same bytes sent for activation. Partial imports never
become inventory entries. An installed ID is never silently overwritten.

A kit host sets `[core_packages] kit = true`. It then ignores that root and
uses the kit's own packages: the durable store on FESDATA3, which takes
imports, and the image's factory packages. A factory package can be titled and
launched without uploading it. See
[the kit host's packages](ARCHITECTURE.md#the-kit-hosts-packages).

Selections and media bytes live in the existing catalog database. Schema 13
admits the `disk` media role beside `blob`; it rebuilds `core_entries` with
foreign keys held off for the migration and checks every child selection
before commit. Schema 12
records each imported card's `slot_index` (0 for single-socket expansions) and
adds per-title slot selections keyed by `(game_id, slot)`; existing expansion
rows and single-expansion selections are unchanged. Schema 23 keys ROM
selections by title and ROM name and removes the former household firmware
pointer. Existing ROM bindings and media objects are retained; a title that
used the household BIOS must select that BIOS again for its named requirement.
Schema 8 already added 64 KiB chunk rows for new imports while retaining
existing inline objects, digests, entries and history. The migration does not
rewrite package archives.
Every media read rechecks its size and digest; corrupt objects are refused,
never silently replaced. Upload staging and verified read snapshots are private
temporary files, removed on failure or close; they are not a second persistent
store. Reserved package libraries
are excluded from ROM-library retirement and scans. Back up both the catalog
and the package directory. Appliance image updates do not change these host
files. This milestone retains all installed versions; removal and automatic
update policies are separate work.

A running package's status retains the package ID and generation actually
loaded even if its library selection changes. After a host restart, an already
running package remains visible and stoppable, but its originating library
entry is unknown until a new explicit library launch. A matching package ID
alone cannot prove whether it was started through the library or development
API.

## Persistent settings and progress

Library launches carry an explicit library context through the authenticated
agent to `load_library_core`. The runtime resolves the core namespace and layout
from the admitted package. Development `core-load` and raw RBF loads remain
volatile, including when a development package declares the same core ID.
`core_package.persistence_mode` reports `persistent` or `volatile`; the package
ID and generation continue to identify the actual running artifact.

Standalone FES Pong's `fes.persistence.words` 1.0 and `fes.pong.progress` 1.0
interfaces store a paddle-speed enum and a best rally. Speed is numeric: 0 slow
(2 pixels/frame), 1 normal (4), 2 fast (6). Best rally counts player paddle
returns and saturates at 65535. Defaults are speed 1 and best rally 0. This is
small game data: a new launch starts a fresh match, rather than restoring ball
position or game scores.

```sh
fogcast --api http://127.0.0.1:8787 --json core-settings GAME_ID
fogcast --api http://127.0.0.1:8787 --json core-progress GAME_ID
fogcast --api http://127.0.0.1:8787 --json core-settings-set GAME_ID PACKAGE_ID REVISION 2
```

| Request | Body / result |
| --- | --- |
| `GET /api/v1/library/core-entries/{game_id}/settings` | Empty body; durable core data |
| `GET /api/v1/library/core-entries/{game_id}/progress` | Empty body; durable core data |
| `PUT /api/v1/library/core-entries/{game_id}/settings` | `{"expected_package_id":"<64 lowercase hex>","expected_revision":"absent or record digest","paddle_speed":2}`; updated durable core data |

Both reads return the same complete data observation, including the exact
admitted descriptor:

```json
{
  "target": "dev",
  "target_id": "<target identity>",
  "package_id": "<selected package ID>",
  "core_id": "fes.pong",
  "descriptor": { "...": "complete admitted package descriptor" },
  "layout": { "id": "fes.pong.progress", "major": 1, "minor": 0 },
  "mode": "persistent",
  "revision": "absent",
  "paddle_speed": 1,
  "best_rally": 0
}
```

Persistence remains core-scoped, not title-scoped: entries using the same core
share its settings/progress namespace. Media selection does not create separate
save slots.

These are durable values, not a live score feed. A missing record reports
`revision:"absent"`; a published record reports lowercase SHA-256 of the whole
canonical record. PUT requires both the selected package ID and that revision.
It changes only the setting, preserves progress, and applies on the next launch.
A stale selection or revision must be refreshed before retrying. Updates to an
active namespace and updates while recovery is pending are refused. A settings
write uses the existing kit lease; a successful settings-only operation or a
definite admission/revision rejection releases its new grant. Existing session
grants and ambiguous writes retain ownership.
Read-only inspection never claims the kit.

Every inactive data request sends the exact selected archive through bounded
private target staging. The target accepts no storage paths. Its three bounded
binary POST routes are `/v1/library/core/load`,
`/v1/library/core/data/inspect`, and `/v1/library/core/settings`. Each requires
`X-FogCast-Package-ID`; settings also requires `X-FogCast-Expected-Revision` and
`X-FogCast-Paddle-Speed`. Load and settings require the current kit lease.
Staging is cleaned after inspection/write; a cleanup failure is an error even
if the data write completed. A lost mutation response is never replayed.

Selection checks the current target's record and active namespace and compares
runtime-advertised `persistence_layout` metadata. A volatile version can upgrade
to a persistent version; a persistent version cannot select a different or
missing layout, even before its first save. Identical layouts permit upgrades
and rollbacks. Offline state remains unknown. Launch repeats these checks and
refreshes incoming data after flushing the outgoing generation, including a
same-core replacement.

Data lives on the kit under `/media/fat/fogcast/core-data/`, in
`<SHA-256(core.id)>/record.bin`. The production agent creates this fixed root;
the runtime validates filesystem access and owns canonical record decoding and
atomic publication. Package staging, package-version changes, and appliance
image replacement do not remove it. SNES cartridge saves retain their existing
namespace and format. There is no reset, migration, deletion, import, periodic
checkpoint, host synchronization, or backup API in this slice.

A pc386 package (`fes.computer` 1.1 with `fes.persistence.words` and
`fes.pc386.machine`) keeps one record per library game instead: the reads add
`game_id` and a `machine` object, and its Pong fields read zero. PUT sends
`machine` in place of `paddle_speed`:

```json
{"expected_package_id":"<64 lowercase hex>","expected_revision":"absent",
 "machine":{"preset":3,"frequency":0,"code_profile":0,"turbo":0,"sb_base":544,"sb_irq":7,"sb_dma":1}}
```

`preset` is 0 `max`, 1 286-12, 2 386SX-16, 3 386DX-25, 4 386DX-33, 5 386DX-40,
6 486DX-33 or 7 486DX2-66; `frequency` is 0 or 10..1000 in 100 kHz units, and 0
under `max`; `code_profile` 0 `coherent` or 1 `queue16`; `turbo` 0 (the preset)
or 1 (`max`); `sb_base` 544 (220h) or 576 (240h); `sb_irq` 2, 3, 5 or 7;
`sb_dma` 1. The host refuses any other value. The entry's game names the
record; the request cannot choose another. To the kit the settings travel as
`X-FogCast-Library-Game` and `X-FogCast-Machine-Settings` (the seven values,
comma-separated, in that order) instead of `X-FogCast-Paddle-Speed`; inspect
adds `X-FogCast-Library-Game` for a pc386 package. Records live under the
runtime's per-game namespace (`core-data/games/`).

A `fes.pcxt-dos` package declaring `fes.pcxt.machine` uses the same per-game
`core-data/games/` record keyed by the library entry's `game_id`, with
`pcxt_machine` carrying `video_card` (`0` CGA, `1` MDA, `2` Hercules) and
`mono_tint` (`0` white, `1` green, `2` amber). To the target agent, inspect sends
`X-FogCast-Library-Game`, update sends `X-FogCast-Library-Game` with
`X-FogCast-PCXT-Machine-Settings` (`video_card,mono_tint`), and library launches
send `X-FogCast-Library-Game` alongside format-2 packages, format-2 initial-media
envelopes, or format-3 firmware-upload ROM loads.

| Error | Meaning / next action |
| --- | --- |
| `UNSUPPORTED_OPERATION` (400) | Selected core/runtime has no supported persistence contract |
| `MISTER_UNAVAILABLE` (503) | Target data state is unknown; reconnect and inspect |
| `BUSY` (409) | Another owner/transition, active namespace, or pending recovery; finish the existing session |
| `STALE_REVISION` (409) | Selected package or durable revision changed; GET before a new explicit PUT |
| `INCOMPATIBLE_DATA` (409) | Stored/active/selected layout conflicts; no automatic migration |
| `CORRUPT_DATA` (409) | Record failed bounded validation; it is never replaced with defaults |
| `SAVE_FAILED` (500) | Publication failed; Stop did not succeed; inspect status and explicitly retry |
| `INTERNAL` with recovery phase (500) | Staging or lease cleanup failed; do not assume the operation fully completed |

A successful Stop or replacement is the durability boundary. A save failure
keeps the same generation active only after the runtime resumes gameplay and
restores its native input. The host reattaches input only for that exact prior
package and generation. Unsafe recovery retains the package and generation in
failed status, with input blocked and ownership retained. Sudden power loss can
lose progress since the last successful boundary, while preserving a complete
previous record.


Format-3 ROM-bearing packages preserve their sealed ROM map through import and
inspection. Launch requires the explicit binary selection described below and a
target supporting ROM linking. Package uploads are bounded to 65 MiB; individual
FPGA payloads remain bounded to 32 MiB.

## Two-source packages

Format-4 packages link a firmware and a cartridge through one map. They require
two selections. Import an exact-size private firmware and an exact-size
cartridge, then select each for the title by its manifest ROM ID against that
package ID. Library responses report `firmware_required` / `firmware_ready` and
`rom_required` / `rom_ready` independently; the launch control blocks either
missing input. The host sends both original bytes in a versioned source-only
archive. The target links them before download and returns `rom_links` with both
source digests, the map digest and final RBF digest. A firmware or cartridge
selection changed after launch capture is rejected before target load. No
current core uses this format.

## Named ROM selection
Format-3 packages declare one required ROM (`rom.id`, role `firmware` or
`cartridge`, and exact `source_size`). Import its binary through the existing
`POST /api/v1/core-media` endpoint, then bind the returned immutable digest to a
library title:

```http
PUT /api/v1/library/core-entries/GAME_ID/rom
Content-Type: application/json

{"package_id":"PACKAGE_ID","rom_id":"machine-rom","expected_media_id":"","media_id":"IMPORTED_SHA256"}
```

`GET /api/v1/library/core-entries/GAME_ID/rom?rom_id=ROM_ID` returns the named selection. When no explicit selection is
saved and the package matches bundled firmware, it returns `media_id: ""`,
reports the effective default in `bundled_media_id`, and marks the response
`bundled_default: true` without storing it. Installed setup may send that
digest as `expected_media_id` when saving a user-provided ROM; the host accepts
it only while the stored choice is still empty and that digest is still the
current default. Catalog setup also leaves a selected bundled default unsaved.
To replace or clear an explicit selection,
supply its current digest as `expected_media_id`; an empty `media_id` clears it.
Selection verifies the binary's digest and exact declared source size. It
binds the package ID and ROM name; replacing a title's package normally
requires an explicit new ROM selection. The host rebinds a saved media ID
after a package switch only when the saved ROM ID and exact source size match
the new firmware requirement and the requirement is an 8 KiB `machine-rom`
(the machine's own BASIC ROM, whatever the core id) or the title is still on [bundled firmware](../../../docs/bundled-firmware.md), using the
media ID as the compare-and-swap value. Other mismatched selections remain
stale and block launch. A firmware-role title with no saved selection gets the
current bundled image for its core, ROM ID and size, when the host has one.
that default is recalculated after a bundle update; explicit selections stay
unchanged. Import alone does not select content. These endpoints
use the existing host API and catalog, alongside Tenfoot's library controls for
managing ordinary media separately.

Library responses expose `rom_required`, `rom_ready`, `rom_id`, `rom_role`,
`rom_source_size`, and `rom_media_id`. Missing, damaged, or contract-mismatched
selections block launch before core activation; the same-contract rebind above
can repair a stale package binding. Cartridge selections report
`rom_required` / `rom_ready`; firmware-role selections report
`firmware_required` / `firmware_ready` and open the package-firmware picker.
That picker binds the selected binary to the title's ROM requirement. Guided
setup also takes a zip holding exactly one file of an accepted size, and imports
that file. This
per-title firmware is independent of ordinary tape/media selection. Cartridge ROM bytes are consumed by
linking and are never streamed a second time as media. Linked cartridge
exports must omit `fes.media.blob-stream` 1.0 and, under `fes.application`
1.x, `fes.media.blob` 1.0, including optional declarations.
These startup endpoints wait for a separate media upload and
would leave the linked cartridge in reset. The host reports such combinations
as not ready and rejects launch before contacting the target. Selecting a
firmware-role ROM through the API or tenfoot picker refreshes the same
`firmware_ready` field; launch requires `rom_ready` whenever `rom_required` is
true.

The host sends a canonical `rom-link.json` source envelope containing the exact
sealed package, selected ROM binary and optional selected expansion. It does
not invoke the Python ZX81 initializer or compose an expansion for format 3.
The target agent links those sources and returns the ROM and programmed image
identities. The host checks the returned ROM ID, source digest, map digest,
size and optional expansion against the selection before accepting the normal
library session. Format-2 ZX81 initialization retains its existing prototype
path. This software support does not change the production package producers
or establish hardware acceptance.

A DE25 Spectrum or Atari ST package uses the same selection, readiness and
envelope, but nothing is linked: it requires `fes.fabric.firmware-upload` 1.0,
the kit stages the selected ROM itself, and the runtime uploads it while the
machine is held. The returned receipt names the package's unchanged payload as
the programmed image. When the package also declares `fes.media.ata-disk` or
`fes.media.atapi-cd`, the entry's hard disk, floppies and CD launch with the ROM. A
package with a linked ROM and a hard disk or CD drive is refused.

Format-3 selection is not tied to one machine. A `fes.computer` 1.0 package
such as `fes.apple2` declares one `firmware` ROM (`apple2-firmware`, 16 KiB)
and uses the same `PUT /api/v1/library/core-entries/GAME_ID/rom` binding. The
firmware ROM is linked at download time. The entry's media selection uses
role `disk` for these packages (`fes.media.apple2-floppy` 1.0: exactly 143,360
bytes, DOS 3.3 order `.dsk`/`.do`, media unit 0). Selection validates the size
offline; launch inserts the disk into unit 0 after Start, and the session
live-media API swaps or ejects it while the machine runs:

```sh
fogcast --api http://127.0.0.1:8787 --json core-media-install /absolute/path/dos33.dsk
fogcast --api http://127.0.0.1:8787 --json core-entry 'Apple II' PACKAGE_ID disk MEDIA_ID
fogcast --api http://127.0.0.1:8787 --json core-media-select GAME_ID PACKAGE_ID none MEDIA_ID disk
fogcast --api http://127.0.0.1:8787 --json change-disk /absolute/path/other.dsk
fogcast --api http://127.0.0.1:8787 --json eject-disk
```

`change-disk` and `eject-disk` accept the native play session of a library
launch as well as a development load. The mutation is not bounded by the CLI's
30-second status timeout: the host allows the transfer at least 150 s.
`core-media-capabilities` reports the disk role with `unit` and `extensions`.
ProDOS-order `.po` and nibble `.nib` images are different formats and are not
accepted. `fes.c64` uses the same firmware binding for `c64-firmware` (36 KiB in
package version 0.4.0: BASIC 8 KiB, KERNAL 8 KiB, character ROM 4 KiB, then
1541 drive ROM 16 KiB; versions 0.2.0/0.3.0 declare 20 KiB and 0.1.0 declares
16 KiB). The selected package declares the exact required size
and role `disk` for `fes.media.c64-disk` 1.0: exactly 174,848 bytes, `.d64`,
media unit 0. [Writable C64 disks and cassettes](#writable-c64-disks-and-cassettes)
require the corresponding interfaces. `fes.spectrum` binds the 160 KiB `spectrum-firmware`
(48K, 128K, +3, then Pentagon ROMs; one model's file on its own fills its part),
and role `cassette`
for `fes.media.spectrum-tape` 2.0: a `.tzx`, `.tap`, `.pzx` or `.csw` image of
up to 32 MiB, media unit 0, converted to the unit's PZX stream when it is
inserted. Role `disk` is `fes.media.spectrum-disk` 1.0, media unit 1, converted
to the unit's raw track image and at most 1 MiB. The two controllers the package
declares name the formats: `fes.media.spectrum-disk-trdos` a `.trd` or `.scl`,
which makes the title a Pentagon and boots through TR-DOS, and
`fes.media.spectrum-disk-plus3` a standard or extended `.dsk`, which makes it a
+3 and boots through the menu's Loader. The earlier one-model packages
(`fes.spectrum128`, `fes.spectrum-plus3`, `fes.pentagon`) bind their own firmware
and declare at most one controller. `fes.zx81` on `fes.computer` uses the same
role `cassette` for `fes.media.zx81-tape` 1.0: 1..16,384 bytes, `.p`, media
unit 0. A previously saved `blob` selection for that package still launches.
Persist a Spectrum or ZX81 selection with role `cassette`:

```sh
fogcast --api http://127.0.0.1:8787 --json core-media-select GAME_ID PACKAGE_ID none MEDIA_ID cassette
```

Swap or eject the running cassette with `fogcast change-cassette` and
`fogcast eject-cassette`.

Atari ST packages use role `disk`, format `atari-st-floppy`, and required
`fes.media.atari-st-floppy` 1.0: exactly 737,280 bytes (720 KiB), `.st`, unit
0. Without the geometry extension, offline selection rejects every other size.
Writable packages carry selected initial disks with the linked ROM and insert
them before CPU release; diskless GEM launch is valid. `fogcast change-disk` and
`fogcast eject-disk` replace or empty the drive while execution continues.
The CLI accepts a `.st` file with the active package's admitted geometry or a stored media ID, naming the latter
`disk.st` from the active unit. Optional `fes.expansion.atari-st-bus` 1.0
uses the existing slot-card selection with map `fes.atari-st-bus.socket/1`
and socket 1 only. These paths have host tests; hardware acceptance is pending.

## Apple II slot cards

A `fes.computer` 1.0 shell that declares optional `fes.expansion.apple2-bus`
1.0 has several physical sockets (`fes.apple2-bus.slots/1`: slots 2, 4, 5 and
7). A library title selects at most one independently built card per socket;
any combination is valid. This is separate from the single ZX81/Coleco
expansion selection, whose rows and `…/expansion` API are unchanged.

Import a card archive through the existing endpoint. The archive's manifest
carries `slot_index`; import requires the exact installed shell (package ID,
BUILD_ID and payload digest), a physical socket, and one trial link that keeps
the card inside its own socket rectangle. `GET /api/v1/core-expansions`
reports `slot` for slot cards.

```sh
curl -X POST -H 'Content-Type: application/octet-stream' \
  --data-binary @card.tar http://127.0.0.1:8787/api/v1/core-expansions
curl http://127.0.0.1:8787/api/v1/library/core-entries/GAME_ID/expansions
curl -X PUT -H 'Content-Type: application/json' \
  -d '{"package_id":"PACKAGE_ID","expected_expansion_id":"","expansion_id":"CARD_ID"}' \
  http://127.0.0.1:8787/api/v1/library/core-entries/GAME_ID/expansions/4
```

`GET …/expansions` returns `{game_id,package_id,bus,map,sockets,expansions,ready}`;
each `expansions` row is `{slot,expansion_id,ready}`. `PUT …/expansions/{slot}`
is compare-and-swap on that slot: `expected_expansion_id` must equal the
slot's current card (empty when vacant) and an empty `expansion_id` clears it.
The card must be imported for the entry's package and built for that slot.
All three fields are required; a changed selection returns 409.

Library list and detail responses report `slot_expansions` (`{slot,
expansion_id,ready}`). A missing, damaged or incompatible selected card blocks
launch before any Stop or programming, and `hostclient.Game.LaunchBlock`
reports `missing_expansion`. Changing the title's package leaves the old
cards selected but not ready until they are replaced or cleared.

Launch links the selected firmware ROM and cards with `ComposeSlotsROM`
(ROM-less shells use `ComposeSlotsContext`). A multi-socket shell always links
through `ComposeSlotsROM`, which also refuses a ROM destination inside any
socket. With no card selected the transport is the plain ROM envelope and
the runtime receives `load_rom_library_core`. With cards the `rom-link.json`
envelope appends one `slot-N.tar` member per card in ascending slot order, and
its receipt adds `slot_expansions`, the host's v2 composition tuple and
programmed digest. The target relinks independently, refuses different
evidence, stages one directory per card, and calls the runtime v2
`load_rom_composed_core` (or `load_composed_core` for a ROM-less shell). The
session reports `core_package.slot_composition` with the v2 tuple; the host
accepts the launch only when it equals the composition it linked.
On a C64, selecting a card preserves the game's model and memory settings.
The linked ROM, cards and any startup disk launch together. The startup
disk must belong to that game.

## Published systems and guided setup

An optional local publication lets operators discover systems before creating
any games. In the host's private `config.toml`, add:

```toml
[core_catalog]
path = "/absolute/publication/catalog.json"
library_source_id = "powerboat-library"
```

Choose a stable `library_source_id` unique to this serving library and retain it
across restarts and publication updates. Another host library must use another id.
The published `source_id` remains the package-provider namespace; it is not the
host library identity.

FES creates this directory with `make core-catalog`; only candidates with verified
prepared receipts become installable. Package installation reuses the existing
immutable store and does not change titles, ROM choices, firmware or sessions.
Without this setting, manual package import remains available. Registered cores
without packages show **unproduced**; missing archives show **unavailable**.
Apple II is experimental: its linked firmware, slot cards and disks have passed
a kit diagnostic, while appliance acceptance remains separate.

Open **FPGA library**, choose **Sinclair ZX81** under **Systems and guided setup**,
and use **Install core** when a package is available. The installed manifest
supplies each named ROM requirement. Choose an exact 8192-byte ZX81 firmware
file, or enter the digest of previously imported media and choose it explicitly.
Enter a title below and use **Add game**. The resulting title uses the ordinary library,
readiness, mesh placement and launch paths. Creating it does not start a game.
A package's standing is not a compatibility result; launch checks the executor.

Coleco two-ROM packages show the BIOS and cartridge separately. Choose each
input for the title; no selection changes another title. The existing expansion
selection APIs continue to apply to the new game identity. Blob/disk media still
uses the declared limits and the panel's media controls.

A lost add-game response can be retried with the same exact title, package and
selections. It returns the same identity and can finish an empty ROM selection.
A different existing selection returns a conflict; explicit editing is required.
Entry creation and named ROM saving are separate durable writes, so a failed
later save may leave a Missing entry. It must not be treated as Ready.

Clients (including Tenfoot) keep catalog availability grounded in live source reads;
when a source becomes unavailable, install and setup are disabled rather than serving
stale offline state. Core references include the publication `source_id`, `library_source_id` and
`core_id`/`package_id`. Created game references use the library id as `source_id`
with `game_id`; the response also retains `publication_source_id`. Requests stay with the serving
source and never switch the active coordinator or select an executor. This local
publication is not catalog federation. The reusable host-client API can also be
consumed by a future native menu; this change supplies no HDMI menu display.

## Tenfoot guided core setup

Open **Settings → Systems** in `fogcast-tenfoot`. The serving host needs the
optional `[core_catalog]` configuration described above. The system list includes
published systems before any games exist, with package availability and standing.
Select an available system, then **Install core**. An installed system opens setup
immediately. Requirements come from its package descriptor, including exact ROM
sizes and optional declared blob/disk inputs.

Choose each ROM using the local file picker (Home, configured library roots and
mounted-media roots) or **Type a path…**. Paths refer to the machine running
`fogcast-tenfoot`; only the selected file bytes are uploaded to the serving host.
This does not browse a remote host's filesystem. Incorrect sizes and nonregular
files are rejected before upload. Select each named ROM for this title,
including the Coleco BIOS and cartridge when the package requires both.

Select **Title** to enter the game name with the existing on-screen keyboard, then
**Add game to library**. The game belongs to the serving library; package publication
source and executor remain separate. Creation refreshes ordinary library browsing
and does not launch or alter the current session. Repeating the same explicit
selection uses the host's idempotent setup behavior. Back returns from file selection
to setup, from setup to systems, then closes the overlay.

Refresh systems revalidates the host catalog and clears the setup selection. If
refresh fails, previous system rows remain visible but install/setup is disabled.
This tenfoot flow does not implement kit HDMI output or catalog federation.

Pending tenfoot Systems requests keep selection locked to prevent duplicate
submission. Back dismisses the overlay and cancels its request context; stale
responses are ignored. Dismissing a request does not undo a host operation
that has already completed.

### Writable C64 disks and cassettes

With `fes.media.c64-disk-write`, create a blank C64 disk on the disk
shelf or select a standard 35-track D64 in the library. It has 664 free
blocks when blank. The original image stays unchanged. Each game keeps
its own modifications on the target, tied to the exact original image.
The 1541 is device 8, media unit 0.

When [Field Notes 64](../../../docs/bundled-firmware.md#field-notes-64)
is installed, **Your disks** also offers **New Field Notes 64 notebook**.
Choose **Make the notebook**, then **Start the computer with this disk**.
Press Shift+Escape at READY.
Press 1 to edit a line, Return to finish it, W then 1 to write the first
page, and R then 1 to read it. Each notebook has eight slots. New copies
get their own titles and saved changes. The starter disk stays unchanged.

To try a short program on a blank disk, enter

    10 PRINT "SAVED ON DISK"
    SAVE"HELLO",8
    NEW
    LOAD"HELLO",8
    RUN

Wait for READY before keeping changes or stopping the session. A library
disk saves on normal Stop. The shelf can copy a disk with the changes or
revert it to the original. Use a copy when experimenting. A loose file
inserted with `change-disk` has no library binding.

With `fes.media.c64-tape`, insert a C64 TAP v0/v1 in the cassette slot.
The cassette is device 1, media unit 1. Mounting it presses PLAY. A tape or
disk that is in the drive at the start loads and runs by itself. For one
inserted later, type `LOAD`, wait for READY and type `RUN`. Eject and reinsert to rewind.
Tape playback leaves the disk in place. Recording is unavailable on
these packages. C64 and Spectrum both use the extension `.tap` but the
C64 expects a `C64-TAPE-RAW` header and a stream of pulse lengths.

The CLI can perform the same operations on the running session. Supply
the library disk's game ID and original media digest.

```sh
fogcast insert-library-disk GAME_ID BASE_MEDIA_ID
fogcast save-disk
fogcast change-cassette HELLO.tap
fogcast eject-cassette
```

### Writable Atari ST library disks

The base `fes.media.atari-st-floppy` 1.0 image remains exactly 737,280 bytes.
A package additionally requiring `fes.media.atari-st-floppy-geometry` 1.0 admits
80..82 tracks, 1..2 heads and 9..10 sectors of 512 bytes. The raw image
length uniquely identifies the shape; the boot sector's BPB need not match. Compressed MSA streams require offline conversion. Durable records
retain the admitted length even if guest writes change the BPB.
Its additive `fes.media.atari-st-floppy-write` 1.0 extension permits ordinary
WD1772 Write Sector operations. Format/write-track and deleted-data writes are
unsupported. Library Play explicitly binds the selected entry and imported
base digest, restores the latest compatible runtime record, and saves it before
Stop, eject or replacement. Package, ROM and video profile changes preserve
that disk identity. The catalog's imported `.st` blob is never overwritten.
Raw `change-disk` or development insertion is writable but volatile.

For a captured ST session, `POST /api/v1/session/disk/insert` takes
`{game_id,base_media_id}` (and optionally `media_name`, the disk's file name,
which the session then shows for that drive) with the
session/package/generation/target/unit headers; both IDs must match a selected library entry. `POST
/api/v1/session/disk/save` uses the same binding with an empty body. The target
routes are `/v1/library/media/insert` (exact-sized octet stream and explicit
game/base headers) and `/v1/library/media/save` (empty body), under the current
kit lease. The agent supplies `/media/fat/fogcast/core-data/media`; host callers
cannot choose a storage path. Unit status reports the durable game/base binding
and record revision; an absent revision means no checkpoint has been published.
The optional unit field `saveable:false` means that a persistent binding does
not support an explicit in-session checkpoint.

Create a blank formatted disk in the host library and bind it as the title's
next drive A. The name is the volume label (1–11 letters, digits, spaces or
hyphens). Omitted geometry is the 720 KiB disk. Tracks, heads and sectors, when
set, must be one of the twelve admitted layouts. `expected-media` is `none`
when the title has no disk yet. The same name and geometry store one
content-addressed image; repeating the request binds that image again.

```sh
fogcast --api http://127.0.0.1:8787 --json create-blank-st-disk WORK
fogcast --api http://127.0.0.1:8787 --json create-blank-st-disk WORK 80 2 9 bind GAME_ID PACKAGE_ID none
curl -X POST -H 'Content-Type: application/json' \
  -d '{"name":"WORK","tracks":80,"heads":2,"sectors":9,"bind":true,"game_id":"GAME_ID","expected_package_id":"PACKAGE_ID","expected_media_id":""}' \
  http://127.0.0.1:8787/api/v1/library/atari-st-disks
```

`GET /api/v1/library/atari-st-disks` lists those layouts and their byte sizes.
Tenfoot creates blank disks directly on the Atari ST disk shelf instead,
below.
GEMDOS writes then follow the durable drive-A path below; the stored base image
is not overwritten.

### Disk shelves

A shelf is one computer's disks a person made on the kit, plus its game disks
that have saved changes. A game disk that was only played is not on it.
There is one shelf per computer, named by its core ID, so a disk is never
offered to another computer. A core has a shelf when one of its installed
packages declares a writable floppy the host can make disks for: the ST
floppy (`fes.media.atari-st-floppy` with `-write`, on a format-3 firmware
package) or the PC/XT floppy (`fes.media.pcxt-floppy` with `-write`). The
core ID itself is not checked, so a new core that declares one of these gets
a shelf without a host change. Any other core answers
`UNSUPPORTED_OPERATION`. Saved changes live on a kit,
not in the host library, so a shelf is read for one kit: the session's
target, or the selected one.

`GET /api/v1/library/disk-shelves/{core_id}` returns `drive`
(`atari-st-floppy` or `pcxt-floppy`, the floppy those packages declare),
`target`, `target_id`, `kept_known` and `disks`. Each disk has `game_id`, `title`, `package_id`,
`media_id`, `size`, `made`, `kept`, `kept_revision` and `in_drive`.

- `made` is true for a new disk or a copy.
- `kept` is `none`, `changes`, `damaged` or `unknown`. `damaged` is a saved
  record the kit cannot read.
- `kept_revision` names what the kit has saved for the disk. Send it back
  as `expected_revision` when changing that disk, or an empty string when
  the disk has none. The kit saves a disk at Stop whether or not it was
  written to, so a disk can have a `kept_revision` while `kept` is `none`:
  its saved image is still its original.
- `in_drive` is true for the disk the kit is running.

When the kit cannot be asked (it is away, busy, or runs software older than
these routes) `kept_known` is false, every disk has `kept` `unknown`, and
only the disks made here are listed.

| Request | Body | Does |
| --- | --- | --- |
| `POST /api/v1/library/disk-shelves/{core_id}` | `title`, `package_id`; for an ST-floppy shelf optional `tracks`, `heads`, `sectors`; for a PC/XT-floppy shelf `contents` | Makes a new disk under that name for an installed package of that core. Answers 201. |
| `POST .../disk-shelves/{core_id}/{game_id}/copy` | `title` | Makes a new disk from the disk as it stands: its saved changes when it has any, otherwise its image. Answers 201. |
| `POST .../disk-shelves/{core_id}/{game_id}/revert` | `expected_revision` | Discards the saved changes, so the disk is again the image it was imported or made as. |
| `POST .../disk-shelves/{core_id}/{game_id}/rename` | `expected_revision`, `title` | Renames a disk made here. |
| `POST .../disk-shelves/{core_id}/{game_id}/delete` | `expected_revision` | Deletes a disk made here and its saved changes. Answers `{game_id}`. |

A disk of another computer is `BAD_REQUEST` on this shelf.

**Atari ST.** A new disk is blank, at the geometry asked or 720 KiB. It needs
a format-3 writable ST package, as above; `contents` `freedos` is
`BAD_REQUEST`.

**PC/XT.** A new disk is 360 KiB and takes no geometry. `contents` is
`blank` (the default when left out) or `freedos`:

- `blank` is formatted and empty. Its boot sector says the disk does not
  start the computer and retries the boot on a key, as DOS's own non-system
  disks do.
- `freedos` copies the [bundled FreeDOS boot disk](../../../docs/bundled-firmware.md#the-pcxt-freedos-disk)
  under the new disk's own volume label and serial number; its files are
  unchanged. A host with no bundled disk answers `UNSUPPORTED_OPERATION`.

A PC/XT disk needs a format-2 `fes.pcxt-dos` package with the required base
and writable floppy interfaces. A PC/XT title with no disk starts from the
bundled FreeDOS disk when the host has one ([PC/XT FreeDOS
default](#pcxt-freedos-default)).

Rules that hold for every change:

- The kit is asked first. If it cannot answer, the request fails and nothing
  changes; unknown is never treated as "no saved changes".
- A disk in the drive is refused with `BUSY`. Its saved record is older than
  what the running computer holds. Stop the computer first. A library disk
  inserted into another game's session is in the drive too.
- Revert, delete and rename need an idle kit and are refused with `BUSY`
  while any core runs, before anything is copied or removed. The kit will
  not discard a saved record while a core runs, and the library does not
  remove a title while a kit is active.
- The list waits its turn behind a launch or stop for the request timeout;
  past that it answers as if the kit could not be asked.
- `expected_revision` must match what the kit holds, or the answer is
  `STALE_REVISION`.
- A name another title of the same computer already has is refused with
  `BAD_REQUEST`.
- Rename and delete are for disks made here. For a game disk they answer
  `UNSUPPORTED_OPERATION`: revert it, or remove the game from the library.

The name is the library title. The volume label, GEMDOS or DOS, is taken
from it: its letters, digits, spaces and hyphens in upper case, at most
eleven, or `DISK` when none remain. Each new disk gets its own boot-sector
serial number, so two new disks are two library media and never share saved
changes.

A library title's identity follows its name, and the kit keeps saved changes
under that identity. Rename therefore copies the disk under the new name and
deletes the old one; the renamed disk has a new `game_id`, and what was
saved changes becomes its image. If deletion fails before saved changes are
cleared, the copy is taken back, so the old disk remains alone under its old
name. If changes were cleared but the final removal check fails, both entries
remain and the renamed copy keeps the saved image.

Delete and revert reach the saved changes on the kit asked. Changes the same
disk saved on another kit stay there.

Tenfoot opens the shelf from "Your disks" on the core screen. The kit's
launcher listener admits exactly these routes and runs them against the
paired kit. It still admits `POST /api/v1/library/atari-st-disks` for kits
on an older bundle, whose Add game makes its blank disk there. These routes
replaced `/api/v1/library/atari-st-shelf` when the PC/XT got a shelf (core
screens slice 5); host and tenfoot ship in one kit bundle. Against a host
from before the shelf, tenfoot says the host needs updating.

```sh
fogcast --api http://127.0.0.1:8787 --json shelf fes.atari-st
fogcast --api http://127.0.0.1:8787 --json shelf-new fes.c64 "Field notes" PACKAGE_ID field-notes-64
fogcast --api http://127.0.0.1:8787 --json shelf-new fes.c64 "BASIC work" PACKAGE_ID blank
fogcast --api http://127.0.0.1:8787 --json shelf-new fes.atari-st "Work disk 2" PACKAGE_ID
fogcast --api http://127.0.0.1:8787 --json shelf-new fes.atari-st "Side A" PACKAGE_ID 80 1 9
fogcast --api http://127.0.0.1:8787 --json shelf-new fes.pcxt-dos "FreeDOS boot disk" PACKAGE_ID freedos
fogcast --api http://127.0.0.1:8787 --json shelf-new fes.pcxt-dos "Work disk" PACKAGE_ID blank
fogcast --api http://127.0.0.1:8787 --json shelf-copy fes.atari-st GAME_ID "Dungeon save"
fogcast --api http://127.0.0.1:8787 --json shelf-revert fes.atari-st GAME_ID KEPT_REVISION
fogcast --api http://127.0.0.1:8787 --json shelf-rename fes.pcxt-dos GAME_ID none "Letters"
fogcast --api http://127.0.0.1:8787 --json shelf-delete fes.pcxt-dos GAME_ID KEPT_REVISION
```

### PC/XT FreeDOS default

With an empty drive the PC/XT BIOS has nothing to start. So when a PC/XT
title has no disk and the host bundles the FreeDOS boot disk, the launch
puts that disk in drive A as the title's initial disk. The default is
derived at each launch, like bundled firmware, and never saved as the
title's choice. What the computer writes to it is kept for that title
against the bundled image's digest. Once it has changes, the PC/XT shelf
lists the title as a game disk with that image (Deano, 21 November 2026):
its `game_id` and title are the title's, `made` is false, and it can be
copied to a disk of its own or taken back to the original, but not renamed
or deleted. A bundle with a different FreeDOS image starts that title from a
fresh copy; changes kept against the old image stay on the kit, and the
shelf no longer finds them, so copy work worth keeping to a disk of its own
first.

```sh
fogcast --api http://127.0.0.1:8787 --json insert-library-disk GAME_ID BASE_MEDIA_ID
fogcast --api http://127.0.0.1:8787 --json save-disk
fogcast --api http://127.0.0.1:8787 --json eject-disk
```

Every destructive transition freezes and drains sector writes before full
capture, even when the previous dirty flag was clear. Only a published record
can authorize removal. Publication failure keeps the existing disk and session;
an unconfirmed resume retains ownership for recovery. Corrupt or incompatible
records fail instead of silently resetting. Save files in EmuTOS and close them
before Stop: sectors commit atomically, while a FAT/directory update may span
several sectors. Power loss before a checkpoint can lose volatile changes.
A failed destructive request is reobserved without replay. A confirmed empty
unit retires its binding; a retained image resumes only after ownership is
confirmed. Different or unresolved replacement bytes remain in recovery.
Save/eject/Stop allow a full bounded capture; replacement also allows bounded
verification capture after an ambiguous failure. Bound-disk input faults save
before idle retirement or retain the machine and its binding in recovery.

Current validation is host software and RTL simulation; hardware evidence is
recorded separately.

## Your own boot ROM for a MiSTer port

Some MiSTer ports read a boot ROM before the game, as Main_MiSTer sends a
core's `boot.rom`. FES never ships or downloads one: a core either has its
own open replacement, which it uses until you name yours, or cannot start
without yours. Name the file under `[firmware.mister]`, by the id its port
declares:

```toml
[firmware.mister]
gba_bios = "/path/to/gba_bios.bin"
```

| Port | Id | Size | Without it |
| --- | --- | --- | --- |
| `mister.gba` (DE25-Nano) | `gba_bios` | 16 KiB | Normmatt's open BIOS, built into the core |
| `mister.nes` (DE25-Nano) | `nes_fds_bios` | 8 KiB | nothing: a Famicom disk (`.fds`) does not launch; other files don't use it |
| `mister.colecovision` (DE25-Nano) | `coleco_bios` | 8 KiB | nothing: a ColecoVision cartridge does not launch; an SG-1000 one (`.sg`) needs none |
| `mister.svi328` (DE25-Nano) | `svi328_basic` | 32 KiB | nothing: no file launches |
| `mister.svi328` (DE25-Nano) | `svi328_sv806_font` | 4 KiB | the SV-806 80-column card is left out |
| `mister.snes` (DE25-Nano) | `snes_dsp1`, `snes_dsp1b`, `snes_dsp2`, `snes_dsp3`, `snes_dsp4`, `snes_st010` | see [SNES chips](#snes-chips) | DSP-1/1B use a built-in clean program if omitted; other chips are required for games that use them |

At launch FogCast puts the file ahead of the game as one FESBOOT1 stream
(`fogcast/mister_boot.go`) and the runtime sends it to the core's boot ROM
download index first. A file of another size is refused at launch. The file
stays on your host. The boot ROM shares the 32 MiB media stream with the game,
so a 32 MiB GBA cartridge launches only without `gba_bios`.

### SNES chips

Some SNES cartridges carry an NEC DSP chip with a program of its own. For
DSP-1 and DSP-1B, the core includes a clean open-source replacement program
and runs games with no user file; putting your own `dsp1b.rom` or `dsp1.rom`
in the `BIOS` folder overrides it. For the other chips (DSP-2, DSP-3, DSP-4,
ST010), FES never ships those programs: a game that has the chip needs your
own file of it, and Play names the file when it is missing. Put the files in
the `BIOS` folder of your SNES games folder; the games page can upload them.

| File | Bytes | Games |
| --- | --- | --- |
| `dsp1b.rom` or `dsp1.rom` (optional override) | 8192 or 10240 | Super Mario Kart, Pilotwings and others. Built-in clean program is used when omitted |
| `dsp2.rom` | 8192 or 10240 | Dungeon Master |
| `dsp3.rom` | 8192 or 10240 | SD Gundam GX |
| `dsp4.rom` | 8192 or 10240 | Top Gear 3000 |
| `st010.rom` | 53248 or 69632 | F1 ROC II (Exhaust Heat II) |

The names can also end in `.bin`. The file holds the program and then the data
table, in either byte order; the larger sizes are MAME's files. FogCast checks
what is in the file, so one of another chip is refused by name. Other chips
(Super FX, SA-1, Cx4, S-DD1, SPC7110, OBC1) need no file. The ST011 is not
supported.

## Neo Geo cartridges

On DE25-Nano, install the `mister.neogeo` package. Point a FogCast library
at your `.neo` cartridges or MAME Neo Geo set zips, and at the folder holding your own Neo Geo BIOS
files, named as MiSTer names them: `sp-s2.sp1` (MVS) or `neo-epo.sp1`
(AES), `000-lo.lo` and `sfix.sfix` (or `sfix.sfx`). The BIOS files in a MAME
`neogeo.zip` serve, unpacked into one folder. On a kit, put them in the `BIOS`
folder of your Neo Geo games folder; the games page's BIOS part takes
`neogeo.zip` as it is and unpacks them there. Elsewhere, name the folder:

```toml
[[libraries]]
id = "neogeo"
system = "neogeo"
root = "/path/to/NeoGeo"

[firmware]
neogeo_bios = "/path/to/NeoGeo BIOS"
```

A MAME set zip keeps its MAME name (`mslug.zip`, `kof99.zip`). Non-merged
and merged zips work on their own; a split clone zip needs its parent's zip
in the same folder. FogCast decrypts encrypted sets (CMC graphics, NEO-PCM2
sound, SMA and PVC programs) in memory at launch and never writes the
result to disk. Bootleg, KOF2002-family and KOF98 sets are listed but
refused, as is any set missing a ROM (the error names it).

The game runs as an MVS when the folder has `sp-s2.sp1`, otherwise as an
AES. The cartridge's P and sprite ROMs load into the Neo Geo core's SDRAM:
both 64 MiB chips on a DE25 image whose shell drives the second one (1.7 or
later), which every MAME set fits, among them KOF '99 to 2003, Garou,
Metal Slug 3 and 5 and SNK vs. Capcom. An older image has one chip and
refuses a larger cartridge at launch. FES never ships or uploads the
BIOS.

## Nintendo 64 cartridges

On DE25-Nano, install the `mister.n64` package. Point a FogCast library at
your `.z64`, `.n64` or `.v64` dumps, and at the folder holding your own console
boot ROMs: `boot.rom` (NTSC) and `boot1.rom` (PAL), or `pif.ntsc.rom` and
`pif.pal.rom`. A game needs the boot ROM of its region:

```toml
[[libraries]]
id = "n64"
system = "n64"
root = "/path/to/N64"

[firmware]
n64_boot = "/path/to/N64 boot ROMs"
```

Cartridges up to 64 MiB load. FogCast puts the boot ROMs ahead of the game as
one FESBOOT1 stream, and the runtime picks the game's lockout chip, save type
and paks from MiSTer's N64 ROM database. The boot ROMs stay on your host.

## Arcade games (MRA)

On DE25-Nano, install the MiSTer port of the arcade board, for example
`mister.pacman`. Point a FogCast library at a folder laid out as on a MiSTer
SD card: the `.mra` files, in any subfolders, and your own MAME set zips in a
`mame` folder (and `hbmame` for MRAs that ask for it) beside them or in a
folder above them, inside the library:

```toml
[[libraries]]
id = "arcade"
system = "arcade"
root = "/path/to/Arcade"
```

Each `.mra` is one game, and its `rbf` name picks the core: `pacman` runs on
`mister.pacman`. FogCast assembles the ROMs in memory at launch and checks the
MRA's md5. A missing zip, a missing ROM or a set from another MAME version is
refused with its name. FES never ships ROMs. The game starts with the MRA's
default DIP switches.

For the games of the FES arcade ports the zip alone is enough: FES carries
their `.mra` files ([the list](../catalog/arcademra/README.md)). Keep the MAME
set's own file name, such as `arkanoid.zip`. With sets of several MAME versions
in the library, FES uses the ones that hold the game's ROMs. Any other game needs its `.mra`
in the library.

For the experimental JTFRAME CPS-1, CPS-1.5, CPS-2, Sega System 16A, 16B, 18, OutRun, Space Harrier and Super Hang-On ports,
an MRA of your own must name `jtcps1`, `jtcps15`, `jtcps2`, `jts16`, `jts16b`, `jts18`, `jtoutrun`, `jtharier` or `jtshanon` respectively. Original Hang-On uses `jtharier`. Keep the original MRA,
including its MiSTer staging address. FogCast assembles it into a file
transfer for the kit. Include any additional local zip the MRA names,
such as `qsound.zip`, which every CPS-1.5 and CPS-2 game needs: anywhere
in the library, or in a shared BIOS folder (`BIOS/MAME` or `BIOS/MAME devices`). CPS-1.5 uses EEPROM for game settings. Its two-button
games typically map Attack to A and Jump to B. The standard six-button
mapping uses A, B, X, Y, L and R. Select inserts a coin and Start begins play.
CPS-2 streams above 32 MiB need mounted FESDATA3 storage on the kit.

The core says how its picture is turned. A port that declares
`fes.arcade.rotation` leaves that to the MRA's `rotation` tag instead:
`horizontal`, `vertical (cw)`, `vertical (ccw)` or `horizontal (180)`. Any other
text, or no tag, leaves it to the core.

## PC Engine CD

On DE25-Nano Linux, install one CD-capable `mister.fes-pce` package and
kit software with the read-only PC Engine drive. DE10-Nano uses
`mister.pce`. If both are installed, FogCast selects the one for the kit.
Point a FogCast library at the disc directory and configure your own
256 KiB Japanese System Card.

```toml
[[libraries]]
id = "pce-discs"
system = "pcecd"
root = "/path/to/PC Engine CD"

[firmware]
pce_cd_system_card = "/path/to/syscard3.pce"
```

Restart the host after editing the config and scan the library. In Tenfoot,
open **PC Engine CD**, select the disc and press **Play**. The CUE sheet
or standalone version 5 CD CHD is the game. Keep a CUE's raw 2352-byte
BIN or IMG track files alongside it or in subdirectories under the sheet.
The DE25 port also accepts a single data track as a flat `.iso` with
2048-byte sectors. Launch discs from this scanned library so the System Card
travels with them. Use the cartridge importer for `.pce` and `.sgx` only.
DE25 disc launches do not export saves.

CHD images are decoded directly in Go (no `chdman`, `prlimit`, or temporary extracted
BIN file required) across all host platforms, supporting uncompressed hunks as
well as `zlib`, `lzma`, `huff`, `flac`, `cdlz`, `cdzl`, and `cdfl` codecs.
Play stages the disc on the kit and boots the System Card. Press Run at
its prompt. The adapter supports raw 2352-byte
Mode 1 data tracks, 2048-byte Mode 1 tracks (CHD), and stereo CD audio tracks.
The first start of a disc copies it to the kit's FESDATA3 storage, with a
percentage in the menu. Later starts use that copy while the kit keeps it
([how](#playstation-discs)).

## Dreamcast GDI

On DE25-Nano, install one sealed `fes.dreamcast` CPU HDMI package with
`core-install` as above. Configure the host with your own 2 MiB boot ROM.
The 128 KiB flash dump is optional. Without one, a disc starts with a plain
flash of its own region. On a kit, both files go in the Dreamcast BIOS folder
instead. Either may be inside a ZIP there.

A Dreamcast starts only discs of its own region. The host reads a disc's areas
from its boot sector, not its file name, and sets a matching region in the
flash it sends with the disc (`dreamcast.FitRegion`). Your flash file stays
as it is. BIOS 1.01d follows that region. BIOS 1.004 starts Japanese discs
only, so the host uses it only when there is no other, and the launch of a disc
from elsewhere then says which BIOS to add.

```toml
[[libraries]]
id = "dc-discs"
system = "dc"
root = "/path/to/Dreamcast"

[firmware]
dreamcast_bios = "/path/to/dc_boot.bin"
dreamcast_flash = "/path/to/dc_flash.bin"
```

Restart the host after editing its configuration, scan the library, then
choose a GDI or a standalone v5 GD-ROM CHD in **Dreamcast** and press
**Play**. Keep each GDI beside its track files. For CHD, the host reads
the compressed disc directly. No external extractor or expanded host copy
is needed. The supported layout uses CHGD metadata, raw Mode 1 data and
audio, with the first high-density track at LBA 45000. A BIOS-only entry under **FPGA cores** can be created with
`fogcast --api http://127.0.0.1:8787 --json core-entry 'Dreamcast BIOS' PACKAGE_ID`.
Use **Stop** before switching games. The first launch transfers a private
copy of the firmware and disc, about 1 GB, to the kit's FESDATA3 disk cache,
and the menu shows how far the copy is. Subsequent launches reuse it, as for
[PlayStation discs](#playstation-discs). The combined image must fit in 2 GiB.

This is a work in progress. Start with one pad on port 1 and use the D-pad,
A, B and Start. The session is volatile. Changes to flash or game progress
are lost on Stop. Ordinary CD CHDs, parent-dependent CHDs and CDI images
can appear in the catalog but cannot launch. Direct SD card launches in
FesOS still require GDI. The HPS boot profile advances the CD audio position without playing
CD audio tracks. Game compatibility and rendering speed vary.

## PlayStation BIN/CUE and CHD

On DE25-Nano, install one `mister.psx` package built for the
`de25-mister-shell-v1` profile. Point a FogCast library at the disc directory
and configure your own 512 KiB PlayStation BIOS. FogCast never supplies one.

```toml
[[libraries]]
id = "psx-discs"
system = "psx"
root = "/path/to/PSX"

[firmware]
psx_bios = "/path/to/your-psx-bios.bin"
```

A CUE or a standalone CD CHD launches, prepared as for PC Engine CD. The
adapter takes raw 2352-byte Mode 2 data tracks and CD audio tracks. Other
PlayStation formats in the library (ISO, IMG, PBP) list but do not launch.
The PSX core reads the disc from the kit's FESDATA3 storage, and its memory
card 1 is saved per game on the kit and written back when the game stops.

## Disk sets

A title whose game comes on several disks or tapes holds them as a per-unit set.
Each slot in `media` holds its primary medium (`media_id`), optional `name`, and
`more` listing disks 2 to N in order, each with the basename it was imported
under. All members go in that unit's drive, so every one takes that slot's role
(`disk`, `cassette`, `floppy`, or `cd`) and must fit that drive as the installed package
declares it: the same size and format checks as disk 1. The name must be a disk
name for a disk drive and a tape name for a cassette deck, because a live change
picks its path from the name; a floppy drive takes the names its package reads,
`.adf` for an Amiga (and `.ipf` when it plays raw tracks) and `.img`, `.ima` or
`.vfd` for a PC. A set holds at most 16 media and no medium twice.

```sh
fogcast --api http://127.0.0.1:8787 --json core-disk-set GAME_ID PACKAGE_ID DISK_1_ID none DISK_2_ID=GAME2.D64,DISK_3_ID=GAME3.D64 0
fogcast --api http://127.0.0.1:8787 --json core-disk-set GAME_ID PACKAGE_ID DISK_1_ID DISK_2_ID,DISK_3_ID none 0
```

The fourth argument is the media IDs of the set as last read, and a stale one
is refused with `STALE_REVISION`. The fifth is the new set; `none` is an empty
list. The optional sixth argument selects the unit (`0..7`, default `0`). Disk
1's name is the slot's `name`, set through `PUT .../media-name` with an explicit
`unit`.

The launcher's pickers make the set from what is chosen: a file named
`(Disk 1 of 3)` brings the others from its folder, and a zip brings every image
in it that fits the drive. In a zip, a disk whose last bracket says boot,
startup, program, main, master, system or game comes first, then numbered or
lettered disks, then the rest, such as `(Data Disk)`. A running machine takes a
zip with one image; for a zip with several, choose it in the stopped game's
setup.

- Launch starts from each slot's disk 1 (pc386/AT stages HDD, A:, B:, and CD
  together; other cores deliver filled slots in ascending unit order). The
  other disks go into the drive during play. A read-only drive takes any library
  medium through `POST /api/v1/session/live-media` with an explicit `"unit"`
  (`{"unit": <n>, "media_id": "<sha256>", "name": "..."}`);
  `POST /api/v1/session/live-media/clear` likewise requires `{"unit": <n>}`.
  A writable drive takes a disk of the title's set through
  `POST /api/v1/session/disk/insert`, which refuses a disk that is not disk 1
  or in that unit's `more`.
- Each disk keeps its own saved changes on the kit: the saved-record key is the
  game, the drive and the disk's own source image.
- Any change to a unit's disk 1 ends only that unit's set (catalog schema 32
  scopes `core_entry_media_set` and its triggers to `(game_id, unit)`).
  Selecting the same disk 1 again keeps it. Removing the title removes all of
  its slots and sets.
- A package change checks every disk of the set against the new package's
  drive, as it does disk 1.
- A disk made on the Atari ST shelf never holds a set: its rename is a copy and
  a delete that moves disk 1's saved record only.
- A set member is a library reference like disk 1: it is not offered for
  remote-cache cleanup, and editing a set turns a generated kit-host entry
  into an ordinary title.
- Not yet: a set is not carried by a remote library source, and the Atari ST
  disk shelf lists disk 1's saved changes only.

## pc386 hard-disk entries

The experimental PC286 follows these same hard-disk commands. Its fixed
12 MHz profile needs no machine settings. Use Stop to save disk changes
and reopen the same game with the same base disk to restore them.

A pc386 library entry binds one immutable raw hard-disk image (`.img`) in
whole 512-byte sectors, with the `hard-disk` media role: 1 to 128 MiB on DE10,
up to 2 GiB on DE25 cores with `fes.fabric.de25-ata-paged` 1.0, and under
128 GiB on those that also declare `fes.fabric.de25-ata-paged-large` 1.0. An
Amiga entry follows the same commands. Import an image through its own route,
the only one besides the CD route that stores media above 32 MiB:

```sh
curl -sS -X POST -H 'Content-Type: application/octet-stream' \
  --data-binary @freedos.img http://127.0.0.1:8787/api/v1/core-media/hard-disk
```

or with the CLI, which checks the file is a whole number of sectors within the
limit, hashes it, uploads it from where it is, and waits the host's hard-disk
import budget. It fails if the host stored other bytes than it hashed.

The import takes any size some core takes; selection and launch check the
package's limit. The host stores an image of more than 32 MiB as a file in the
directory `<catalog>.media` beside the catalog database, not in the database,
so allow for its full size there. It checks the digest at import. After that it
checks only that the file is there with the right size, and opens it in place
at launch; the kit checks the digest again when it receives the image. If the
file is missing or damaged, for example after a catalog was copied or restored
without its `.media` directory, import the same image again. Removing unused
media deletes the files of images that no entry uses.

```sh
fogcast --api http://127.0.0.1:8787 --json core-hard-disk-install /absolute/path/freedos.img
fogcast --api http://127.0.0.1:8787 --json core-entry 'FreeDOS' PACKAGE_ID hard-disk MEDIA_ID
fogcast --api http://127.0.0.1:8787 --json core-media-select GAME_ID PACKAGE_ID OLD_MEDIA_ID MEDIA_ID hard-disk
fogcast --api http://127.0.0.1:8787 --json core-disk-geometry GAME_ID PACKAGE_ID MEDIA_ID 512/8/32
fogcast --api http://127.0.0.1:8787 --json core-disk-geometry GAME_ID PACKAGE_ID MEDIA_ID infer
```

`core-disk-geometry` takes cylinders/heads/sectors per track, or `infer` to
restore the partition table's geometry, and fails unless the host answers
with exactly that entry, image and geometry.

The response is the stored media (`media_id`, `size`) plus the `geometry` the
host infers from its partition table, which the library panel also shows.
Every filled start or end CHS of a filled partition entry must decode to that
entry's LBA (start, or start + count − 1) under the geometry, so a partition
that does not end on a cylinder still names the heads and sectors per track it
was written with. When several geometries fit, the first entry's end CHS read
as the last head and sector of a cylinder picks one. A table with no filled
CHS takes 16 heads and 63 sectors. Cylinders follow from the size, capped at
16383, or at 65535 for a core that takes large images. An override goes up to
16383 cylinders. An Amiga's disk, one with a rigid disk block (`RDSK`) in its first 16
sectors, gets the heads and sectors that cover every sector of the image, or as many as
they can: Kickstart 3.1's driver reaches whole cylinders only. A table that fits no geometry, fits only geometries with more than 16
heads (util-linux fdisk writes 255/63), or fits several without that pick is
still stored: the response carries `geometry_error` in place of `geometry`,
naming the table's geometry when it implies one, and the entry's launch is
refused with that message until it has an override. After the import the
kit's setup page says to set the geometry in the web library. Select the image with the
usual `PUT .../core-entries/{game_id}/media` and `media_role:"hard-disk"`, then
override the geometry for the next launch, here for a 64 MiB image written
with 8 heads and 32 sectors per track:

```json
PUT /api/v1/library/core-entries/{game_id}/disk-geometry
{"expected_package_id":"<package>","expected_media_id":"<image>",
 "geometry":{"cylinders":512,"heads":8,"sectors_per_track":32}}
```

`geometry: null` restores inference. Selecting other media clears the override,
and selecting the same image again keeps it. Cylinders × heads × sectors must
fit the image.

In the web library panel, choosing an image for a package with the hard disk
imports it through this route, and the media label shows the route's limit.
Once a hard-disk image is selected for the entry, the Hard-disk geometry
fields show the entry's override or, for an image imported in this panel
visit, the geometry its partition table implies (the host keeps no inferred
geometry on the entry). For an entry without an override whose image was not
imported in this visit, the panel says the geometry is unchecked: launch
infers it and refuses an image whose partition table implies none. Override
disk geometry saves the fields; Use partition table geometry sends
`geometry: null`.

At launch the host stages the image on the kit by SHA-256 (`POST
/v1/library/disk-images/probe` and, only when the kit lacks it,
`POST /v1/library/disk-images` with the octets; both carry
`X-FogCast-Disk-Image`, and the upload needs the kit lease). The kit verifies
the digest, keeps the four most recently launched images under
`/media/fat/fogcast/disk-images/`, and reuses a staged copy, so relaunching
does not move the image again. Beside each image it writes the
[chunk list](../../mister-packages/docs/media-data.md#staged-image-chunk-list)
that lets the runtime check a DE25 disk as it is read. Before writing an
upload it removes unfinished uploads, all but the three most recent other
images, and more of those, oldest first, while the upload does not fit; a card
that is still full answers `CACHE_FULL`. A staged copy that no longer matches its digest
fails the runtime's base check at launch (`corrupt_data`, phase `identity`);
the kit then removes it, so the next launch stages it again. A CRC mismatch
reported by the core (phase `input`) leaves the staged copy alone, since the
file can be right while the DDR window is not. The library load then carries
`X-FogCast-Library-Game`, `X-FogCast-Disk-Image` and `X-FogCast-Disk-Geometry`
(`C/H/S`); the agent passes the staged path, geometry, game and media-data root
to the runtime's `load_library_core`, which writes the image into the DDR window
before release. The launch has a 300 s activation budget. An entry with no
image launches with the drive empty. When a disk is bound, a kit whose agent
predates these routes answers the probe with 404, which the host reports as
`UNSUPPORTED_OPERATION`. With no disk there is no probe: an older agent
ignores `X-FogCast-Library-Game`, and its runtime's own refusal of the
package comes back instead.

The kit's own menu copies the hard disk and the CD of an entry with
`POST /api/v1/session/disc` before the launch, as it does for a
[disc](#playstation-discs), and shows the progress. A launch without that call
makes the copies itself.

### PlayStation discs

Unpacking a CHD takes far longer than the rest of a PlayStation launch, so the
host does it once and the kit keeps the result: the raw stream of track table,
BIOS and 2352-byte sectors. It lies in the same store as the hard-disk images
and counts towards the same four. Mega CD and PC Engine CD discs go the same way.

Hashing the whole stream would mean unpacking it again, so the host asks for a
disc by a source key (`POST /v1/library/disc-images/probe` with
`X-FogCast-Disc-Source`). The key covers the track table, the BIOS and each disc
file's name, size, modification time and first 64 KiB. When the kit has no disc
under that key, `POST /v1/library/disc-images` sends the stream. The kit names
the file by the digest of what it wrote, writes the key beside it as
`<sha256>.img.source`, and answers with the digest, which must match the digest
of what the host sent. That digest is also the disc's save identity. Boot ROMs
sent in front of a disc (the 32X pair, or the System Card before an ISO) are part
of the source key and of the copy, but not of the digest.

The launch then posts `/v1/development/media-stream` without a body:
`X-FogCast-Staged-Media` carries the size and the base media digest names the
disc. The copy was checked while it was written and got its name only when it
was complete, so a launch checks its size and structure and does not read all
of it again. A copy that a launch refuses because it changed on the card is
removed, so the next launch makes a new one.

The kit's own menu calls `POST /api/v1/session/disc` first and starts the launch
when it returns, so it can show the copy's progress before the core takes the
screen. A launch without that call makes the copy itself.

The disk is fixed: there is no live insert, eject or save for it. Stop saves
the guest's changes as the runtime's per-game chunk delta, and the base image
stays immutable.

## pc386 floppy entries

A pc386 package with `fes.media.pc-floppy` has drive A: (3.5" 1.44M) and B:
(5.25" 1.2M). A raw floppy image (`.img`, `.ima` or `.vfd`) is named by its
exact size: A: reads 720K, 1.44M and 1.68M DMF images, B: reads 160K, 180K,
320K, 360K and 1.2M images, and a 2.88M image fits neither. An entry with the
`floppy` media role holds disk 1 and, as a disk set, disks 2 to N. Disk 1 must
fit drive A: because the machine boots from A: then C:. Launch stages disk 1
on the kit by digest and inserts it in A: with the hard disk empty. B:-only
images remain available for insertion during play. The load carries
`X-FogCast-Floppy-Image` as `UNIT:SHA256` (or
`UNIT:SHA256:wp`). An older kit agent ignores that header and starts the
machine with the drive empty; the host sees the empty drive in the result,
stops the machine and reports that the kit needs updating.

While the machine runs, any floppy image in the library goes into A: or B:,
whatever the entry's own media, so a hard-disk title can boot install
floppies and install to C:; `eject-floppy` empties a drive, and the next
reboot boots C:. A drive refuses a size it cannot read, naming the drive that
reads it. A writable disk keeps its saved image under the
game and its own base image, whichever drive holds it; the runtime saves it
before a swap or eject and at Stop. A write-protected disk binds no saved
image.

A package that also declares `fes.media.pc-floppy-adf` has an Amiga's drives,
DF0: and DF1: on the same units. Both take an `.adf` of exactly 901,120 bytes
and no PC image, and a PC's drives take no ADF.

With the optional `fes.media.pc-floppy-tracks` they take an `.ipf` too, the
format of copy-protected originals. The host converts the file to an
[image of raw tracks](../../mister-packages/docs/computer-io.md#images-of-raw-tracks-fesmediapc-floppy-tracks-10)
as it is imported, and the library holds that image: its digest is the medium's
ID, and the name keeps `.ipf`. An IPF of another computer's disk is refused (from an
Atari ST's games folder, the host takes an unprotected one as its `.st` sectors). Such
a disk is always write-protected. A package without the interface, or a kit
whose software doesn't know it, takes ADFs alone.

```sh
fogcast --api http://127.0.0.1:8787 --json core-entry 'MS-DOS 6.22 setup' PACKAGE_ID floppy DISK1_MEDIA_ID
fogcast --api http://127.0.0.1:8787 --json insert-floppy A GAME_ID BASE_MEDIA_ID
fogcast --api http://127.0.0.1:8787 --json insert-floppy B GAME_ID BASE_MEDIA_ID write-protected
fogcast --api http://127.0.0.1:8787 --json eject-floppy A
```

Catalog schema 27 admits the `floppy` role. Catalog schema 28 adds
`disk_translation` (`0` none, `1` LBA, `2` LARGE, `3` R-ECHS) on `core_entries`
for DE25 paged ATA hard disks up to 2 GiB (`fes.fabric.de25-ata-paged` 1.0).
A core with `fes.fabric.de25-ata-paged-large` 1.0 takes images under 128 GiB.
