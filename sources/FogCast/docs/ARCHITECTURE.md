# FogCast architecture

## Overview and delegation

FogCast owns the user interfaces, game library, launch composition, network
APIs, and target agent on Linux kits (and supplies the portable `ui/tenfoot`
and `corepackage` packages reused by the Linux-free FesOS base under
`platform/embedded/`). Physical FPGA transitions stay in `libmister-runtime`.

```mermaid
flowchart LR
  subgraph Clients["Clients (Loopback on Kit or LAN Desktop)"]
    TF["fogcast-tenfoot\n(ui/tenfoot + ui/gfx)"]
    CLI["fogcast CLI / HTTP API\n(cmd/fogcast)"]
  end

  subgraph Host["FogCast Host (fogcast-api / fogcast-kit host)"]
    HAPI["internal/hostapi\n(loopback API + authenticated\nLAN launcher listener)"]
    Svc["fogcast\n(service, catalog, launch\ncomposition, media & leases)"]
    Pkg["corepackage +\nbundledfirmware"]
  end

  subgraph Target["Kit Target (mister-agent)"]
    TAPI["internal/httpapi\n(0.0.0.0:8182 — LAN target\nor 127.0.0.1 from kit host)"]
    Agent["internal/agent\n(leases, staging, recovery)"]
    Input["internal/input\n(TargetController,\nlocal-input.sock)"]
    RClient["internal/misterruntime\n(protocol 2 client)"]
  end

  RT["mister-runtime\n(local Unix socket -> FPGA)"]
  Source["Read-only LAN Library Source\n(/api/v1/library/core-entries,\n/api/v1/mesh/content/*)"]

  TF <-->|"HTTP"| HAPI
  TF -->|"ui/localfeed\n(/run/fogcast/local-input.sock)"| Input
  CLI <-->|"HTTP"| HAPI
  HAPI --> Svc
  Svc --> Pkg
  Svc -->|"Index & fetch"| Source
  Svc <-->|"HTTP (LAN or kit loopback)"| TAPI
  TAPI --> Agent --> RClient
  RClient <-->|"Protocol 2"| RT
```

| Area | Primary packages | Responsibility |
| --- | --- | --- |
| Entrypoints | `cmd/fogcast-api`, `cmd/fogcast-tenfoot`, `cmd/mister-agent`, `cmd/fogcast`, `cmd/fes-catalog-publish`, `cmd/fes-update`, `cmd/fes-software`, `cmd/fes-kit-bundle` | Host server, 10-foot UI, target agent, operator CLI, Catalog v2 publisher & Ed25519 signing CLI, appliance/software update tools, and bundle packer. |
| Tenfoot UI & renderer | `ui/tenfoot`, `ui/rooms`, `ui/gfx`, `ui/localfeed`, `ui/controller` | Portable `RunPlatform` UI loop, Home/Systems/Settings views, `ThumbnailCache` & game-folder onboarding, target core deselect/delete/prune, software/SDL3/linuxfb renderers, and local pad/keyboard input. |
| Host API & service | `internal/hostapi`, `fogcast`, `catalog`, `internal/catalogmanager`, `internal/catalogpublish`, `internal/discovery`, `protocol`, `targethttp` | HTTP/launcher/source listeners, Catalog v2 core/theme distribution & library indexing, LAN & native DE25 target discovery, launch composition, remote library sources, and session coordination. |
| Core packages & media | `corepackage`, `bundledfirmware`, `internal/chd`, `internal/mediasession`, `zx81tapes`, `spectrumdisks`, `spectrumtapes` | Format-2/3/4/5 archive validation, spooled ROM/part staging, firmware bundling, native CHD v5 CD decoding, live media conversion/delivery (including PC Engine CD ISO, CUE and CHD disc streaming and upstream MiSTer core launch/save support). |
| Target agent & runtime client | `internal/httpapi`, `internal/agent`, `internal/input`, `internal/misterruntime`, `internal/kitlease`, `internal/kitpackages` | Target HTTP API, execution lease & grace-window ownership, local/remote input delivery, staged package/media storage, and local protocol-2 RPC to `mister-runtime`. |
| Updates & appliance store | `appliance`, `internal/applianceupdate`, `internal/softwareagent` | Immutable kit-software bundle verification/activation (`fes-kit-software`) and OS appliance release/rollback metadata. |

## Core package formats and static composition

The corepackage reader also recognizes format5's three closed members:
`manifest.toml`, the full `core.rbf` base and default empty `persona.rbf`.
Archive, directory, streamed listing and private staging paths bind both images
to the same domain-separated package ID. The descriptor carries the expected
controller ID and frozen root/interface/clock-reset/POF0 identities; the persona
is opaque vendor data, never a CycloneV CRAM patch. Unknown members, mixed ROM
tables, wrong targets, changed bytes and invalid default identities are refused.
This is structural support. The static programming profile remains unregistered;
normal activation still refuses it before hardware access. Package production,
the bounded physical backend and physical qualification remain required.

`ComposeStaticArchive` and `ReadStaticCompositionBundle` verify the format5
package with an optional format2 partial expansion. The closed transport carries
canonical `static-composition.json` first, then `package.tar` and optional
`expansion.tar`. This distinct first member selects the existing composed-upload
route without guessing from opaque payload bytes.
Every consumer recomputes the selection against the retained sealed package and
asset; default selection uses the package's empty persona. Changed, missing or
substituted inputs and changed receipts are refused. The bundle owns its input
bytes and writes no combined RBF. Normal library launches prepare this transport
for both the default empty persona and a saved selected partial. Expansion import,
selection and setup readiness require the declared optional ZX81 bus 2.0 and the
exact sealed package/root identities. Selection changes affect the next launch;
an active static core requires ordinary Stop first. The static programming
profile remains unavailable.

Format5 firmware is sealed into the base. Library launch bypasses the DE10
machine-ROM linker, rejects a setup requiring a later household firmware upload,
and never substitutes another static package to provide a media selector. The
existing composed-load operation carries the two-image selection. The host
requires the exact returned static receipt and rejects mixed ROM, parts or
full-chip receipts; an unexpected persona uses the existing rejected-load Stop.

`StageStaticComposition` verifies that transport before publishing the sealed
base package, optional closed expansion directory and a separate canonical
receipt. `Staged` retains distinct base/persona paths and the static composition
identity; it uses the existing companion ownership and cleanup. Restart adoption
independently verifies the package and selected partial, recomputes the receipt,
and refuses a missing receipt, changed inputs or mixed full-chip/slot/ROM
companions. Even the empty selection retains a receipt and both package images.
The existing composed target upload dispatches this shape to static staging
and issues `load_composed_core` with the static tuple and optional expansion
path. It supplies no linked payload path. The runtime's serialized lifecycle
requires idle/Stop before a static load. Its normal status carries that exact
two-image receipt; lost-load reconciliation and restart adoption match every
field before retaining the active package. The coordinator, public target
client and copied host status preserve it as `static_composition`. Ordinary
uncomposed launches refuse an unexpected static reply. No hot-persona command
is exposed, and the unregistered
profile plus the explicit unavailable-backend guard still refuse physical loads.

The corepackage reader recognizes format 4's two ordered ROM requirements and
sealed map. Launch and target activation of that format require the separate
two-source transport and linked-load path before it becomes selectable.
Two-source staging retains its parsed sealed map only within that operation,
reusing it for receipt verification and linking. Publication and restart adoption
independently validate their retained package bytes.
Native-video shells also require a matching video part admitted against the
exact shell in the host's own catalog. The default profile is Direct. If no
preferred or Direct part is available, launch stops before core-load dispatch
and reports the missing part as an admission error. Library compositions report
`video_required` and `video_ready` for selectable-video shells. Readiness uses
the current profile and its Direct fallback, verifies the selected stored part
against the exact shell, and checks each part once per listing without composing
the shell. Built-in Direct remains the final fallback for raster shells; an
installed selected part that fails verification is not silently bypassed. Tenfoot
blocks Play with the same missing-video reason. When the shell
cannot be inspected, its requirements are unknown, so the row instead blocks
Play with a missing-package reason. This is host
catalog readiness, not proof of target readiness or of compatibility with every
selected CPU/slot combination; launch still performs full admission. The
`availability=ready` list filter selects available, online sources and can
therefore return a repairable but launch-ineligible entry with these flags.

This is the canonical description of the working system.

## Embedded launcher boundary

`ui/tenfoot.RunPlatform` runs the existing App, command handling and renderer
with an injected frame clock, input source and presenter. The caller supplies
the graphics device and the Client's HTTP transport; the loop does not open an
SDL window, Linux framebuffer or runtime socket. It starts/stops the App and
releases its own presentation resources without taking ownership of the
caller's device. Native entry points continue to use their existing backends.

Local catalog/database startup is kept in the native platform implementation,
outside the portable App. Pure edition-key normalization lives in `protocol`
so the room destination model does not import the database implementation.
When embedded builds call `App.EnableNativeLocalCores()`, Tenfoot reads
installed local-core inventory from the injected backend's
`GET /api/v1/kit/local-cores` route instead of connecting Linux's local Unix
input socket. Calling `App.SetNativeSessionDisplay(true, pictureFn)` enables
kit session-display transitions (`POST /api/v1/session/display` for TV Surround
and the focused play menu and its screens) without a Linux
`*gfx.MenuDisplay`: on DE25 FesOS, `ProgramBackend` delegates
`POST /api/v1/session/display` to `ProgramService.SetSessionDisplay`, which
either drives the FPGA `SessionDisplay` + `OpenSessionScanout` plane directly
(reporting the runtime's native picture bounds) or, when a `CpuHdmiWorker` is
active, keeps the worker running and submits the completed overlay through
`PresentSessionDisplay`. The usual picture is 960×720 at `(160, 0)`.
Unimplemented Unix-socket and host-managed operations remain explicitly
rejected without substituting weaker artifact checks.

The in-game controller guide uses launcher input focus. Tenfoot combines
the local controller profile with optional `CorePackage.PadActions` from the
current session. Linux obtains these labels from protocol 2 capabilities
and refreshes them on arcade media changes. FesOS publishes the same logical
keys from its shell binding table. Physical button highlights stay local.

On DE25, `SetRunningMachineModel` supplies the model used by the running
package and generation after launch overrides. Tenfoot draws the ZX80,
ZX81, Timex Sinclair 1000 or 1500 case, the Spectrum +3 with its built-in
disk drive, or the cream C64C with a matching 1541-II for inserted disks.
The visible disk edge and cassette indicate mounted media. The normal
family artwork applies when there is no model-specific case. Changing
a preference for the next launch leaves the current case alone. Artwork
does not enable input, media controls or Programming mode.

The play menu (`play_menu.go`) is the one short list over a running machine,
the same on every core. Guide (PS, Home) and F12 open it and close it again
from any of its screens; a pad without a Guide button holds the button mapped
to Select alone for one second. Its rows are Back to game, Change disk, tape,
CD or cartridge, Put in the next disk of the set, Keyboard, Controls (the
controller guide), Core settings and Stop game, and a row is listed only when it works on the running machine. The
cursor starts on the media row when there is one. Back leaves a row's own
screen for the menu and the menu for the game; a completed media change also
returns to the game. The Amiga surround
shows the first player's mapped fire buttons. On an Amiga session with a
mouse interface, player one's mapped left and right shoulders hold the left
and right mouse buttons. Tenfoot combines those holds with physical mouse
buttons so releasing either device preserves the other's held buttons.
In the focused guest keyboard, Tab goes to the media picker when the machine
has one and Esc goes back to the picker or menu. X is a guest key during
play. Ctrl+Alt+F12 toggles the dock while playing when a programming picture
is available. Plain F12 opens the menu. Linux evdev, SDL and FesOS route the
chord, with the normal F12 action when the compositor lacks the dock.

On DE25 FesOS, `SetProgrammingKeyboard` connects the active CPU-HDMI viewport
and a local snapshot of accepted keyboard reports. The focused keyboard
offers **Programming** with F or gamepad Y when both services and HID are
available. Returning to play leaves the session plane shown with machine
focus, even with TV surround off. The picture, keyboard, and last chord
share a single overlay revision bound to the active package and generation.
Held keys follow input, and presses between frames get a short visible pulse.
The dock uses the same running model as the gameplay surround. The ZX80
shows its 4K BASIC keywords and Shift graphics. The ZX81 and Timex Sinclair
1000 and 1500 share the same switches, with ENTER and DELETE on the Timex
machines. The Spectrum +3 shows its built-in drive and 58 keycaps. Its extra
keys light alongside the corresponding two-switch chords. The C64C uses
cream keys and grey function keys. These layouts leave the USB mapping,
the focused keyboard controls and the per-core preference unchanged.
On C64, Alt acts as the Commodore key. Hold it or Ctrl for color legends.
The two Shift keys light independently. Left, Up and the even function
keys light the same two switches the C64 core uses. RESTORE and SHIFT
LOCK are dimmed because neither has a USB binding in this layout.
Only the per-core opt-in goes into Tenfoot preferences. No keyboard reports
are saved or sent to the host.

The injected loop delegates physical ownership to its platform backend. An
embedded presenter must keep its software framebuffer separate from live DMA
grants and use the backend's generation-bound pause/drain handoff before
publishing frames across core transitions. The DE25 native backend now exercises
package launch and return; that experiment remains opt-in and incomplete.

Spectrum launch media uses the same Go cassette converter in FogCast and the
native DE25 backend. Both prepare the core's PZX stream from the original tape
file. The native backend retains and verifies the selected file on FAT32 before
closing SD access, then sends PZX to board SDRAM through the core's existing
media mailbox while execution is held. The converter and core media contract
are independent of the launcher OS. File access and hardware ownership stay
with each delivery backend.

This boundary supports the experimental
[Linux-free base](../../../platform/embedded/README.md). Its native QEMU image
uses real VirtIO networking to a private FogCast host, FAT32 preferences, live
USB boot-keyboard input and ramfb scanout. `cmd/fogcast-embedded-host` boots
the current `fogcast.Open`/`Service.Scan` and HTTP handlers on a private loopback
listener. It owns its listener and
service cleanup, and does not depend on the removed local-kit server helpers.
The separate DE25 native implementation supplies board USB input, FPGA scanout
and physical lifecycle controls. Bounded hardware diagnostics have run ZX81 and
returned to the launcher, but the latest secure source-retirement candidate
fails on return after tape loading. It is not a complete standalone appliance.
The whole secure-system investigation remains open in
archive DeanoC/fes#1867; current evidence and limits
are recorded in the embedded base guide. The existing Linux launch path and
package/session contracts are unchanged.

`App.SetPreferenceStore` optionally loads settings (including setup state,
update channel, theme selection when resolvable, all-cores toggle, seen
firmware cards, kit name, and controller profiles) from an explicit JSON store
before App startup, and `factoryResetLocked` clears them back to defaults via
the same store (preserving only `kit_name` and treating `ErrPreferencesPending`
as queued) without touching OS config files or `drives.json`. The embedding
platform owns its durability contract; a successful write must include any
required flushes. Existing native callers continue to use file paths. Settings
are normalized through the same encoder and decoder in both paths. The QEMU
adapter updates a preallocated FAT32 file; its guarantee is clean-restart
persistence, not power-loss atomicity.

A queued platform returns `ErrPreferencesPending`, serves the latest cached
settings and exposes optional cached `PreferenceStatus`. Settings shows
"Settings waiting to save" until a checkpoint completes, or "Settings not
saved" after an asynchronous failure. Rendering never asks that status interface
to perform IO. The Nano adapter loads its settings before menu startup and
currently keeps changes volatile because its board profile is read-only. Its
explicit persistent mode writes only during owned SD handoff windows on launch,
return or final menu shutdown; both a displayed menu and a running core keep SD
contained. Model and FAT restart tests cover that lifecycle; physical writes
remain unqualified.

`App.SetBluetooth` attaches an optional local `BluetoothController` before
startup, surfacing a Settings › Bluetooth section only on platforms that provide
one: the bare-metal DE25-Nano multi-input USB/Bluetooth hub and Linux kits
talking to the base-image `fes-bluetooth` daemon over `/run/fes-bluetooth.sock`.
`App.SetPlayerPortController` similarly attaches an optional local
`PlayerPortController` before startup, surfacing a **Player** selector in **Settings › Controllers** so players can
swap or reassign attached pads (updating physical player LEDs on the backend;
implementations must never call back into `App`). FesOS offers Player 1..4. A
Linux kit offers Player 1 and 2 and keeps the choice in `tenfoot.json`
`pad_players`, keyed by the pad's own serial number or Bluetooth address, or by
its GUID where it reports neither
([how a kit places pads](kit-launcher.md#kit-host-and-play)).
Rendering reads a nonblocking cached `BluetoothStatus` snapshot; selecting
`Pair a device` requires confirmation before opening a bounded pairing
window, one minute on Linux kits and 30 seconds on DE25-Nano (SSP on DE25-Nano; BlueZ discovery and input-policy pairing in
`fes-bluetooth` on Linux kits, where bonded devices still connect by
themselves when their button is pressed). The window stays open after a device
has paired, so a keyboard and a mouse can pair in one go. Settings names each
device on its status line as it pairs (`fes-bluetooth` reports it as
`paired_address`), or says at the end that none paired. On both DE25-Nano
(`usbhub` -> `nativefabric`) and Linux kits (`fes-bluetooth`, registered with
BlueZ as `DisplayOnly` and handling `DisplayPasskey` / `DisplayPinCode` into
`pairing_passkey` on `/run/fes-bluetooth.sock`), active pairing passkeys
populate `BluetoothStatus.PairingPasskey`, so Settings › Bluetooth displays
`Type <passkey> + Enter` in the section summary and `Pair a device` row and
`Type <passkey> and press Enter on the keyboard` on the status line (taking
precedence over an earlier paired-device message while the window stays open,
and restoring the pairing prompt if cleared before a device pairs). While a first-run setup room shows, Tenfoot also keeps a window open on
Linux kits: off the frame it asks `fes-bluetooth` to extend the window
(`POST /pairing/start` with `extend`, which moves an open window's end later
without restarting discovery or clearing forgotten devices, and stays open for the
next device after one has paired) whenever under a
minute is left, and stops the window once no setup room shows. The DE25-Nano
adapter admits controllers and keyboards; `fes-bluetooth` admits gamepads,
joysticks, keyboards and mice (by Class of Device or LE appearance), plus
low-energy devices that offer the HID service without naming their kind, and nothing
else, and pairs new ones only inside a window. Paired devices
use a two-press Forget confirmation (removing BlueZ bonds and suppressing re-pair
during the active window in `fes-bluetooth`, or updating `FES/BTBONDS.JSON` with
bond-save state surfaced in the Settings footer on DE25-Nano). On Linux kits,
`fes-bluetooth` also handles Switch 2 Pro Controllers (`057e:2069`) directly via
BlueZ `0x0553` `ManufacturerData` discovery, raw L2CAP ATT (`BT_SECURITY_LOW`)
OOB bonding persisted in `/var/lib/bluetooth/fes-switch2.json`, and a
`BUS_BLUETOOTH` `/dev/uinput` gamepad because Switch 2 pads disconnect if standard
SMP pairing is attempted.

A kit host (`fogcast-kit host`) also owns the kit's wired address
(`internal/kitnetwork`). The image starts eth0 on DHCP; a static IPv4
address the person types in **Settings › Network** (or from setup's Network
step, which opens it) is kept in `/run/fogcast/fesdata3/network/wired.json`
because the root filesystem is read-only. `PUT /api/v1/kit/network` applies
DHCP at once, or a static address as a two-minute trial: the host stops the
image's `udhcpc` (`/run/udhcpc.pid`), sets the address, default route and
`# eth0` name-server lines in the tmpfs `resolv.conf`, and goes back to DHCP
(restarting `S20mister-network` in its own session, outside the kit software
process group) unless `POST /api/v1/kit/network/confirm` keeps it. At start
the host reapplies a kept address and reverts a trial left by a restart or an
unreadable file. The routes are mounted only on a kit host's loopback
listener. Settings › Network shows Address (Automatic or Static), IP
address, Gateway and DNS server rows typed on the on-screen keyboard, Use
this address, and Keep with the trial's countdown.

A kit also has a developer mode (`internal/kitdev`), off without its file
`/media/fat/fogcast/dev-mode.json`. The kit host's loopback listener serves
`GET` and `PUT /api/v1/kit/dev-mode` with `enabled`, `hold` and, read only,
`user`: the test job named in `/run/fogcast/dev-user`. The file is read on every
request because the pool writes the second one. A hold needs developer mode and
ends with it. Tenfoot asks every five seconds, shows the setting in Settings →
About, and gives rooms `room.dev_mode()` and the `kit_hold` action, which Home
uses for Hold kit. Turning the mode on or off runs the image's
`/etc/init.d/S50dropbear restart`; that script starts SSH only while the file
says `"enabled": true`. A kit host without the route shows none of this.

While a performance test has the kit, `/run/fogcast/quiet` (`internal/kitquiet`)
holds the kit uptime at which quiet mode ends, at most 120 seconds ahead, and
the job's name. The test's side keeps moving that end, so quiet mode ends by
itself when the job stops, crashes or loses the kit, and after a restart. While
it lasts, the target agent (which leaves its process number in
`/run/fogcast/quiet-ready`, so a test can tell it from older software that
ignores quiet mode) refuses `/v1/display/stream` and `/v1/audio/stream`
with 503 `KIT_QUIET`, ends the ones already open within a second, and names the
job in `/v1/status` as `quiet_job`. The host passes both on, and the live
monitor page shows "Paused for a performance test" and resumes by itself.
Single frames (`/v1/display/frame`) keep working because tests take their
pictures with them. On the kit, the folder watch, the search for other kits and
the hourly kit software and OS image checks wait until quiet mode ends; a scan
or download that is already running is not interrupted. A person's own choices
in Settings are not held back. FesOS does not have quiet mode.

The agent also refuses both streams, with 503 `KIT_STARTING`, while the kit's
software starts (`internal/kitstarting`): until the launcher has been ready for
eight seconds in one piece, or for 200 seconds when it never is. The supervisor
accepts a start after ten such seconds and gives up after 180, so an open
monitor page cannot make a start or an install fail. The page shows "Waiting for
the kit's software to start" and connects by itself. Single frames keep working,
to see what a kit that does not start shows.

`corepackage.RetainArchive` validates an exact-length reader using the existing
canonical archive, manifest, payload and ROM-map rules. It retains private
bytes and exposes copied inspection metadata and a copying payload reader.
The OS-backed `Stage`/`StageBytes` paths share the canonical decoder with the
retaining reader before their existing rooted private publication. No separate embedded validator,
package identity domain, ABI allowlist or hardware admission is introduced.
The native `packages` diagnostic reads shared conformance archives from FAT32;
inspection does not authorize a Cyclone V package on an Agilex board. The
physical runtime remains responsible for compatibility and linked-load receipts.
The reader also recognizes format-2 `de25_nano` / `A5EB013BB23BE4SCS`
archives for retained inspection. Their target contributes to package identity.
This does not register an Agilex programming profile, ABI or physical driver.
Format 3 also recognizes Nano's `cpu-csr-v1` held-ROM delivery map. It declares
one 4/8 KiB firmware source and required `fes.embedded.rom` 1.0; the map binds
the unchanged payload hash and source size without addresses or CRAM locations.
`LinkROMs` retains that source privately and derives the same content-bound
activation receipt while preserving the exact FPGA payload. Cyclone V staging,
part composition, cartridge roles and format 4 are unavailable for this Nano
delivery path. The Linux runtime's target checks and model/native admission
policies remain independent; inspection or retention grants no hardware access.

A Nano package that instead requires `fes.fabric.firmware-upload` 1.0 seals the
`gp-firmware-upload-v1` map, and its ROM source travels to the kit. The ROM
input envelope admits it for any `de25-linux-computer-v1` package at a
`fes.computer` 1.x this host supports (a minor bump is compatible) whose image
is exactly the ROM `source_size` the sealed package declares, the size its
producer built the endpoint for; no table names machines or sizes. It carries
no expansion, slot card or part; an ST launch may carry its library disk. A
machine that declares `fes.media.ata-disk` (an Amiga) or `fes.media.atapi-cd` (a
CD32) instead has its hard disk, floppies and CD staged by digest and bound to the
game, as an AT does, and the agent sends them as `ata_disk`, `floppies` and
`cd_image` in the same request. For a core with a save memory
(`fes.fabric.de25-save-memory`) the agent adds the media-data root to
`cd_image`, where the runtime keeps one record per game and disc. The
kit stages the source as `firmware.rom` in place of `programmed.rbf`, with a
receipt whose programmed digest and size are the package payload's, and sends
`load_rom_core` or `load_rom_library_core` with `firmware_path`. The runtime
needs no `rom_linking` for it: its `fes.computer` ABI must list the upload
interface. A linker without that interface, a linked bitstream for such a
package, and a restart publication holding both files are refused. Host
software coverage only; no DE25 Spectrum or Atari ST package is produced yet.

`Archive.LinkROMs` derives format-3 single-source and format-4 BIOS/cartridge
programming bytes using the existing target linker and the retained package's
sealed map. It validates source IDs, roles, order and sizes before copying them.
The opaque `LinkedArchive` owns the package, sources and linked output in RAM;
copying readers and deep-copied receipts cannot mutate that state. Its content
receipt binds the exact package, map, source identities and programmed digest.
A domain-separated SHA256 identifies that receipt. The embedded model requires
both the expected package ID and receipt hash, and checks programmed bytes before
starting a transition. This is volatile ownership and software-model evidence,
not a durable install, authenticated token or physical admission.

`LinkROMs` also accepts selected CPU/video part archives. It retains private
archive copies, validates each exact asset ID, and uses existing parts admission
and ROM-input composition. `corepackage.PartsShell` picks the shell kind from
the CPU bus socket the package declares (the ST cartridge bus on an ST firmware
package, the Coleco CPU bus on a Coleco application package), never from its
core ID. A sealed parts shell requires its selected video
part; malformed, duplicate, missing and incompatible selections do not publish
a linked object. The receipt includes the canonical parts tuple and pre-ROM
overlay identity separately from the final ROM-linked digest. Part archives and
overlay readers cannot mutate retained state; copied receipt selections cannot
change it either. This does not change filesystem staging, native package
formats, physical runtime admission or initial-media delivery.

On FesOS, the software renderer yields between groups of four raster rows
and splits whole-frame copies into 32 KiB chunks. The ramfb presenter also
yields every four scanout rows. These cooperative checkpoints let network and
timer goroutines progress during rendering; they do not change pixel
calculations or promise a frame deadline. Other Go targets retain their normal
preemptive behavior.

### On-screen FesOS Workbench desktop & local shell (Tenfoot)

Tenfoot exposes an Amiga Workbench 2.0-inspired local desktop OS view
(`ui/tenfoot/desktop_types.go`, `desktop.go`, `desktop_input.go`,
`desktop_draw.go`, `console.go`, `console_draw.go`) replacing the plain modal
shell overlay for mouse + keyboard on-kit use (UART `Ctrl-]` remains plain text):

- **Registration & gating:** Platforms register `LocalShell` via
  `App.SetLocalShell` and optional filesystem/command callbacks via
  `App.SetDesktopServices(DesktopServices)` (`Exec`, `Writable`, `ReadDir`,
  `ReadFile`, `WriteFile`, `Mkdir`, `Remove`, `CopyFile`, `StatMounts`).
  When `LocalShell` is unset, no UI entry point is shown. Opening is refused
  while a game/core session is active (`sessionStopOfferedLocked`).
- **Entry points:** `rooms.Options.LocalShell` sets `room.has_local_shell`, which
  adds the allowlisted `local_shell` launcher action both as a bottom-pinned
  **Workbench** entry in the **Home → GAMES** filter rail (below **Computers**,
  **Consoles**, **Handhelds**, and **Arcade**) and as the **FesOS Workbench**
  (`>_`) tile under **Home → Systems → Utilities**. **Settings → About →
  Diagnostics** also exposes a **FesOS Workbench** row when registered. On
  DE25-Nano multi-input keyboards, `Ctrl-Alt-T` opens the desktop outside active
  gameplay.
- **Window manager & applets:** Desktop icons (`FES:`, `FESDATA3:`, `Shell`,
  `Prefs`, `Packages`, `Logs`, `System`, `Hardware`, `DiskCheck`), wrapping
  cleanly to a second column on shorter displays; top menu bar (`Workbench`,
  `Window`, `Tools`, open-window switcher pills, `RW`/`RO` badge, and `Exit`
  button); z-ordered bevelled windows with close, zoom, depth (send-to-back),
  titlebar drag, bottom-right resize corner (`320×180` minimum), and
  mouse-wheel scrolling (`App.PointerWheel`, SDL3 `SDL_EVENT_MOUSE_WHEEL`):
  - **Shell Terminal:** opens by default running the live `LocalShell` session
    over the 74×30 VT100-subset `termScreen` with quick toolbar buttons
    (including `Type...`, which opens the inline command prompt with OSK).
  - **File Manager:** async directory browser with navigation, name/size sort,
    `Find` (opens results in the Logs/Find viewer), `Shell`, `New` file,
    `Dir`, `Ren` (uses `DesktopServices.Rename` or quoted `mv` fallback),
    `Copy` (for recognized media extensions under `/usb0/`, defaults into the
    corresponding scanned `/fesdata3/games/<system>/` directory and runs
    `packages refresh` after copying into `/fesdata3/games/` or
    `/fesdata3/disk-images/`), confirmation-gated `Del`, `Unzip`, and
    confirmation-gated `Install` (plus double-clicking `.fcore` files when
    writable) running `packages install --select "<path>"` and refreshing any
    open Packages window.
  - **Text / Config Viewer & Editor:** loads up to 64 KiB, auto-detects binary
    files as read-only hex, gates editing/saving on successful load, and
    serializes saves with `EditRev` tracking.
  - **PNG Image Viewer:** opens `.png` files up to 2 MiB (pre-checked via
    `png.DecodeConfig` with a 2048×2048 cap), uploads textures via
    `syncDesktopTextures` under `wb-img:<winID>` with automatic eviction on
    window/desktop close, and supports `Fit`, `1:1`, `Reload`, and `Open Hex`.
  - **Prefs & Control Panel:** tabbed management for Network (`net`), SSH
    (`ssh`, with live `ssh <user>@<ip>` hint), Boot (`boot` / reboot /
    poweroff), and Clock/NTP (`date`, `ntp`), quoting user arguments safely and
    gating destructive actions behind confirmation-only requesters.
  - **Packages & Cores:** parses `packages list` alongside `core status`, with
    `Select`, confirmation-gated `Remove`, confirmation-gated `Stop Core`,
    `Install...` (prompts for a `.fcore` path pre-filled with `/usb0/` and
    chains to confirmation-gated `packages install --select "<path>"`), and
    `Rescan` (`packages refresh`). Async Workbench requests and quick tools use
    a 90-second timeout to accommodate USB BOT archive reads.
  - **Logs (`dmesg`) & Find Viewer:** scrollable ring-buffer viewer with
    substring filtering (`/`), `Tail`, and `Save` to `/FES/DMESG.LOG` (or
    `/FES/FIND.TXT`); in `Find` mode, Enter/double-click opens matching paths.
  - **Hardware (BT / HDMI / Audio / USB & Input Tester):** tabbed management
    for Bluetooth (`bt status`, `bt pair 30`, `bt stop`, quoted `bt forget`),
    HDMI (`hdmi status`, 8-bar/grayscale display Test Pattern,
    confirmation-gated `hdmi reinit`), Audio (`audio status` reporting HDMI
    48 kHz and PR-shell `0x4d41` FIFO state, plus `Test Left`, `Test Right`,
    `Test Both`, and `L/R Sweep` running `audio test <mode>`), and USB/Input
    (live cursor, mouse button, last gamepad command, attached pad list, and
    gamepad control legend alongside `usb`).
  - **System & Diagnostics** and **Disk Check (`fsck`):** read-only tabs
    (`System`, `Storage`, `BIOS`, `Network`, `Hardware`, `Boot/SSH`) with
    `Refresh`, `Sync`, and `Screenshot` (`Storage` runs `df` and
    `storage status`, plus confirmation-gated `Expand` (`storage expand`) and
    `Cleanup` (`storage cleanup`) when writable; `BIOS` runs `bios status` with
    `Scan`, `Verify`, and writable `Import...` for path-loaded firmware
    (`dc_boot.bin` / `dc_flash.bin` into `/fesdata3/firmware/dc/` from `/usb0`
    or `/smb0`; receipt-linked `/FES/*.ROM` images are check/verify only), also
    accessible from `Tools -> BIOS / Firmware Check`), plus FAT32/ext4 checks,
    confirmation-gated FAT32 repair (`fsck -y fat`), and confirmation-gated
    offline boot repair (`fsck schedule fat --reboot`) with `Status`, `Log`,
    and `Cancel`.
- **Mouse & keyboard routing:** While `App.ConsoleOpen()` is true, SDL
  (`sdl_events.go`), Tenfoot (`pointer.go`), and FesOS `ProgramMultiInputPlatform`
  route USB/BT relative mouse deltas (`FeedDesktopMouseDelta`), absolute clicks
  and drags (`PointerMoveFrom`, `PointerButtonFrom`), and keyboard input
  (`FeedConsoleBytes`) directly to the active Workbench focus target (inline
  prompt → Text Editor → File Manager → Shell `consoleIO`). `Alt+Tab` cycles
  windows (`CycleDesktopWindow`), `Escape` dismisses menus/prompts before closing
  (`HandleDesktopEscape`), and `Ctrl-]` exits immediately. When only a
  controller is attached, `handleDesktopCommandLocked` provides Gamepad Pointer
  Mode (D-pad/stick moves the cursor with repeat acceleration, `A` clicks, `B`
  backs out of prompts/menus/Workbench, `RB`/`LB` cycle windows, `X` toggles
  zoom, and `Y` toggles the `Workbench` menu). All inline text prompts
  (including Shell `Type...`) embed an interactive On-Screen Keyboard
  navigable by gamepad (`D-pad` focus, `A` type key, `X` backspace, `LB`/`RB`
  letters/symbols page, `Y` confirm, `B` cancel) and mouse click;
  confirmation-only prompts accept gamepad `A` to confirm and `B` to cancel.
  `Prefs -> SSH` notes that SSH starts when Developer Mode is enabled in
  **Settings → Developer Mode** whenever SSH is configured but not running, and
  exposes live `Dev On`/`Dev Off` controls (`devmode on`/`off`). `Prefs -> Boot`
  adds a confirmation-gated `Rollback` button (`boot rollback --reboot`) for
  `FES/UPLOAD.BAK` → `FES/UPLOAD.BIN`. The `Tools` menu includes
  `Backup User Data` (`backup`) and confirmation-gated `Restore Backup...`
  (`restore "<path>"`). Hotplugged FAT32 USB Mass Storage drives appear at
  `/usb0` (`USB0:` desktop icon and `Windows -> Files: USB0:`) and can be
  safely unmounted from `Hardware -> USB/Input` via `Eject USB0` (`usb eject`).
  SMB2/SMB3 NAS shares mount at `/smb0` (`SMB0:` desktop icon and
  `Windows -> Files: SMB0:`, redirecting to `Prefs -> SMB/NAS` when unmounted)
  via the `smb` shell command and optional `FES/SMB.JSON` persistence, with
  `Copy` from `/usb0/` or `/smb0/` supporting both single files (pre-filling
  scanned `/fesdata3/games/<system>/` paths) and recursive folder copies (`cp -r`
  / `shell.CopyTree`, pre-filling `/fesdata3/games/<folder>`).
- **Session lifecycle:** Closing the Shell window (or typing `exit`) closes the
  Workbench automatically when no other windows remain open; closing the
  Workbench cancels the shell goroutine and restores Tenfoot navigation.

## Normal FPGA game launch

```text
Tenfoot (`fogcast-tenfoot`), kit launcher, or `fogcast launch|status|stop`
  -> GET /api/v1/session, POST /api/v1/session/launch, POST /api/v1/session/stop
  -> host session service
  -> target described-package library endpoints
  -> mister-agent session/transfer coordination
  -> /run/mister-runtime.sock, protocol 2
  -> libmister-runtime physical lifecycle
  -> FPGA package and declared media/input contracts
```

The entry points are `internal/hostapi`, `fogcast`, `internal/agent`,
`internal/httpapi`, and `internal/misterruntime`. `systems/table.go`
retains library platform metadata; it does not describe raw-core launch recipes.

For a `dc` library, a GDI or GD-ROM CHD selects the single installed Dreamcast
CPU HDMI package. A package entry boots the BIOS with the drive empty.
`catalog.OpenDreamcast` resolves regular sibling files for a GDI or opens
a single CHD under the library root. For v5 CHGD tracks, `dreamcast.OpenCHD`
keeps the gap after each track in the disc address space and excludes it
from the staged bytes. Four-frame alignment applies only inside the CHD.
The host validates the density break and streams the same `FESGDI1` image
for either representation, including firmware. The kit keeps that image in the
same store, found by the same kind of source key, as a [PlayStation disc](core-package-library.md#playstation-discs):
the host unpacks a disc once, and the kit's own menu has it copied, with its
progress on screen, before it hands over the display.
Only its digest and the game ID cross in the binding. The agent rechecks
the cached bytes, resolves the local path and sends `load_dreamcast_core`
to the idle daemon. See the [runtime image layout](../../libmister-runtime/ARCHITECTURE.md#de25-dreamcast-disc-transport).

For a `pcecd` library, the scanner lists CUE, CHD and ISO images as raw
catalog games. A CUE's BIN or IMG files stay with the sheet. Tenfoot sends
the disc's game ID through the ordinary session launch API. The host resolves
a transient library entry for the bound kit. DE10 uses `mister.pce` for CUE
and CHD. DE25 uses `mister.fes-pce` for all three formats. When both packages
are installed, the kit's programming profile selects both the core ID and the
package ID. The entry retains the scanned game's ID and uses the installed
package's normal compatibility and launch checks.

`catalog.OpenPceCD` opens the disc within the configured library root.
For standalone version 5 CD CHDs on any platform, `internal/chd` decodes hunks
directly in pure Go (`zlib`, `lzma`, `huff`, `flac`, `cdlz`, `cdzl`, `cdfl`,
plus `SELF` and uncompressed hunks) from `CHT2`/`CHTR` track metadata with no
external `chdman`/`prlimit` subprocess and no temporary extracted BIN file.
CUE sheets use the CUE track parser. Both paths combine the track table with
the configured Japanese System Card into one stream. The host copies it to the
kit once, before the core loads, as it does a
[PlayStation disc](core-package-library.md#playstation-discs), and the launch
names that copy by the game ID and media digest. The DE10 target checks the
active profile. The runtime verifies the digest
and retains the staged file while its drive worker serves data and audio.

On DE25, CUE and CHD use the same `FESPCD2` stream with the private media
extension `pcd`. Its digest covers the track table, System Card and sectors.
For a DE25 PC Engine CUE with audio FLAGS PRE or INDEX 02 and later,
the low byte of the little-endian count at offset 8 holds the track count.
The next byte counts eight-byte position records after the last track
and before the card. Their first word stores the binary index, one-based
track, and PRE in bits 7:0, 15:8, and 16. The second word is the absolute
sector. INDEX 00 comes from the existing gap field. The mixed-disc
directory holds at most 28 transitions including gaps. The digest includes
the records. Earlier readers reject this extended count. Ordinary streams
stay byte-for-byte identical. The DE10, Mega CD and PSX readers keep their
existing cue restrictions.

For a single data track, `catalog.OpenPceISO` reads whole 2048-byte sectors.
The host sends the System Card to slot 0 as a `FESBOOT1` prefix before the
ISO and sets the extension to `iso`. As for a cartridge with boot firmware,
the binding digest covers the ISO alone. Both transports require the kit's
`media_extension` capability and the active port's 900 MiB stream limit,
including on small discs. This prevents older software from mounting the
disc as a writable save. The DE25 drive is read-only.

See the [library and System Card setup](core-package-library.md#pc-engine-cd).

The `segacd` library shares disc preparation and the copy on the kit. It
resolves the installed `mister.megacd` package and combines its disc with the
configured `firmware.mega_cd_bios`.
A launch can see one `mister-megacd-v1` package for DE10 and one
`de25-mister-shell-v1` package for DE25 Linux or FesOS (shell ABI 1.6 or
newer). The launch snapshot keeps the installed IDs. With both packages
present, FogCast queries the kit bound after placement and requires one
matching programming profile. On either board, and on DE25 FesOS via
`platform/de25runtime/mistershell` (`LoadMegaCd`, `mister.megacd.bram`),
the runtime binds the `FESMCD1` stream to the game and selects its Mega-CD
drive and internal backup protocol. An unbound stream is rejected.

A format-6 DE25 shell package can declare the optional `sega32x` firmware
slot. Setting `firmware.mister.sega32x` to a local folder, or putting the
files in a BIOS folder those systems read, enables the
expansion for the slot's matching disc extensions. The folder supplies
`32x_m_bios.bin` (2 KiB) and `32x_s_bios.bin` (1 KiB). Both files must
resolve in that order. FogCast places them in a two-entry `FESBOOT1`
prefix ahead of the disc. The complete transfer stays within the CD
stream limit. The digest of the original `FESMCD1` stream still selects
the 8 KiB save, and names the kit's copy (`protocol.DiscHash`). The source key
covers the prefix, so a changed ROM makes a new copy. Leaving the setting unset sends only the disc, as do
DE10 and packages without the slot.

The `32x` library can use a DE25 `mister.megacd` package that also
declares the `sega32xcart` slot. Set `firmware.mister.sega32xcart` to
a directory containing both SH-2 ROMs and `32x_g_bios.bin` (256 bytes), or
put them in a BIOS folder the 32X reads.
This setting only applies to `.32x`. Raw, big-endian cartridges must
have a `SEGA 32X` header and an even size from 1 KiB to 4 MiB. FogCast
sends the three ROMs in one `FESBOOT1` prefix followed by the linear
cartridge. The game digest covers only the cartridge bytes. The kit
must accept media extensions so the runtime can select the cartridge
bus. This mode needs no CD BIOS and has no cartridge saves.

The `psx` library does the same for the `mister.psx` port behind the DE25
MiSTer shell (`de25-mister-shell-v1`) on both DE25 Linux and DE25 FesOS
(`platform/de25runtime/mistershell.Driver.LoadPsxDisc`,
`mister.psx.memcard`), with the configured `firmware.psx_bios`.
The runtime mounts the disc, BIOS and the game's memory card for the PSX core.
A PSX, Mega CD or PC Engine CD disc is unpacked only once. The host asks the
kit for it by a source key made from the disc's files and BIOS, and streams it
to the kit's `disk-images` store only when the kit has none; that store keeps
the four most recently used images. The launch then activates the stored image
by digest and size, without a body (`X-FogCast-Staged-Media`). On DE25 FesOS,
`nativefabric` serves `/v1/library/disc-images/probe` and
`/v1/library/disc-images` through `packagestore` and publishes the active
mounted optical or 32X platform (`psx`, `segacd`, or `32x`) in the session
status JSON as `media_system` while keeping `media_units` empty.
`hostclient.DecodeSession` decodes `media_system` (allowing only `""`, `psx`,
`segacd`, and `32x`) into `SessionResult.MediaSystem`, and Tenfoot's
`directSystemLocked()` prefers `SessionResult.MediaSystem` after any local
direct-media binding so mounted `CD-ROM` and `MEGA-CD` badges appear while
`32x` stays on the generic case. The kit's own menu requests this copy with
`POST /api/v1/session/disc` and shows its progress before it hands the display
to the launch; other launches make the copy themselves. See
[PlayStation discs](core-package-library.md#playstation-discs).

The same call copies the hard disk and the CD of a core entry, each under its
own digest, so the menu shows progress for them too. The launch checks the kit
for both and sends only what is missing.

A disc in an `amiga-cd32` games folder is copied to the same store in the same
way, as a plain ISO or as the FESCD01 image of a CUE. Its title is a kit host
entry without media: the catalog keeps the scanned disc's id beside the entry
(`core_entry_folder_discs`), also after an edit, and the launch binds the kit's
copy to the machine's CD drive (`folderDisc`). The other Amigas
have no CD drive in their packages, so `systems.Played` gives them no CD32 discs,
and gives the CD32 no floppies.

The `neogeo` library launches `.neo` cartridges and MAME Neo Geo set zips
the same way, on the installed `mister.neogeo` package (DE25 MiSTer shell).
The scanner lists a zip named after a set in MAME's `neogeo.cpp` (for
example `mslug.zip`) as a raw game titled with MAME's description, and marks
it invalid when the set table already shows the launch would refuse it. At
launch `catalog/neogeo_set.go` reads the zip (and, for a split clone, its
parent's zip beside it), finds each ROM by CRC and then by name, and has
`third_party/mameneogeo` lay the ROMs out into MAME's cartridge regions and
decrypt CMC42/CMC50 sprites and fix layer, CMC50 M1, NEO-PCM2 V ROMs and SMA
or PVC programs in memory, as MAME's cartridge devices do. The result is the
same bytes a `.neo` holds; nothing is written to disk. Bootleg,
KOF2002-family and KOF98 sets are refused. The set table is generated from
the pinned MAME `neogeo.cpp` (`third_party/mameneogeo/upstream.json`). The
host joins the cartridge with the user's own BIOS into one FESNEO1 stream
(`catalog/neogeo.go`); the runtime loads it through Main_MiSTer's `.neo` ioctl
order. Format-6 packages declare that BIOS slot in `[[firmware.slots]]`
(`delivery = "mister-neogeo-pack"`, e.g. `neogeo_bios` with candidate filenames
and sizes) and resolve it from `[firmware.mister]`; otherwise the BIOS folder comes
from `firmware.neogeo_bios`, or a BIOS folder the Neo Geo reads. The BIOS stays on the user's host. The
launch binds the stream to its library game (`protocol.MisterShellActive`),
as every MiSTer port's does; here that only lets the container pass the unbound
stream's 32 MiB. The runtime advertises 128 MiB for `mister.neogeo` and keeps no
save, and it still refuses a cartridge whose P and sprites do not fit the shell's
SDRAM: 128 MiB on a shell 1.7 image that drives the second chip, 64 MiB on
an older one. The host refuses a `.neo` past 128 MiB before sending it
(`NeoGeoCartridgeFits`); every MAME set it knows fits.

Model 3 loads a complete game image before play and has no removable
media unit. For a live session display transition, FogCast checks the
active DE25 computer profile, Model 3 loader, HPS DDR, HPS window and
display plane alongside the normal session display and binding checks.

Sega Model 3 Step 1.0 and Step 1.5 sets follow the same MAME zip pattern under the
`model3` catalog platform (`protocol.Model3Platform`, `catalog/model3.go`).
`model3` (`sources/FogCast/model3`) holds the Step 1.0 set table (`vf3`,
`vf3a`, `vf3c`, `vf3tb`, `bassdx`, `getbass`, `getbassdx`, `getbassur`), the
Step 1.5 *Virtua Striker 2* (`vs215`, `vs215o`, `vs29815`, `vs29915`),
*Scud Race* / *Scud Race Plus* (`scud`, `scudau`, `scuddx`, `scuddxo`,
`scudplus`, `scudplusa`), *Le Mans 24* (`lemans24`), and *The Lost World:
Jurassic Park* (`lostwsga`, `lostwsgp`) sets, Step 2.0 (`vs2`, encrypted `vs298`),
and Step 2.1 (encrypted `vs2v991`, `vs299`, `vs299a`, `vs299j`) sets, plus the
non-MPEG 64 MiB-VROM Step 2.0 / 2.1 titles (*Fighting Vipers 2* `fvipers2`/`fvipers2o`,
*The Ocean Hunter* `oceanhun`/`oceanhuna` with 128 MiB banked CROM,
*L.A. Machineguns* `lamachin`, *Emergency Call Ambulance* `eca`/`ecaj`/`ecau`/`ecap`,
*Harley-Davidson and L.A. Riders* `harley`/`harleya`, *Virtual-On Oratorio Tangram*
`von2`/`von2a`/`von2o`/`von254g`, *Ski Champ* `skichamp` with simulated `CSkiBoard`,
*Magical Truck Adventure* `magtruck`, and *Dirt Devils*
`dirtdvls`/`dirtdvlsu`/`dirtdvlsau`/`dirtdvlsj`/`dirtdvlsg`), and
encodes/parses the 4096-byte `FESM3R1\0` Bank B staging stream header (input
mode `0..12`, stepping at offset `36..40` where `0` is Step 1.0, `1` is Step 1.5,
`2` is Step 2.0, and `3` is Step 2.1, optional 32-bit `315-5881` encryption key
at offset `40..44`, initial `M3L1` input/ADC registers, and 4-byte-aligned
non-overlapping region descriptors with optional mirror offsets and optional
upper 32 MiB VROM window at `0x20000000..0x21FFFFFF`). `Set.BuildFromZIPs` also supports
explicit sparse/half/32 MiB CROM bank offsets (`BankedCromAt` up to 128 MiB),
16 MiB unmirrored SCSP sample banks (`SoundSamplesHi` — including 3-chip 12 MiB
layouts where `SoundSamplesHi[0]` is populated and `SoundSamplesHi[1]` is omitted
and zero-padded in the fourth 4 MiB slot, used by *Dirt Devils*, with `allROMs()`
skipping zero-size slots), and
optional 32-bit big-endian fixed-CROM patches (`CromPatch`, applied at
`fixed[fixedBase + Offset]` for both 2 MiB and 8 MiB fixed CROMs, used for Twin
*Scud Race* `LINK ID = SINGLE` defaults, *Le Mans 24* `SetCROMBank` `cmpw` /
standalone comm-mode / `8251` `RxE` IRQ-mask / loop-increment / NetBoard-probe /
93C46 busy-poll / JTAG ID-check fixes, and *Dirt Devils* `cmp L=1` → `cmpw` fixes
at `0x000830` and `0x700A28`) and zero-pads sound program ROMs smaller than
`512 KiB` (used by `scuddx`/`scuddxo`). All six *Scud Race* / *Scud Race Plus* sets
(`scud`, `scudau`, `scuddx`, `scuddxo`, `scudplus`, `scudplusa`) also require the
DSB1 Z80 program ROM (`epr-19612.2`, 128 KiB, staged raw at `0x06280000`) and four
MPEG Layer II music ROMs (`mpr-19603.57`–`mpr-19606.60`, 4 × 2 MiB = 8 MiB total,
staged raw at `0x22000000`), producing 7 regions instead of 5. At scan time `scanner.go` recognizes
supported `.zip` sets as raw games titled from the set table, and also emits
merged clone entries (`<parent>.zip#<clone>`) when a parent archive's directory
metadata contains every ROM required by a clone (including unsupported
merged containers such as MPEG-board titles like `daytona2.zip` if clones exist, without
listing the unsupported parent itself, and suppressing duplicates if a
standalone `<clone>.zip` is present in the same directory). A scan of an arcade
folder does the same (`HoldsModel3`), because a MAME collection keeps the
Model 3 sets among its other zips and a folder belongs to one system: those
games have the system `model3` in the arcade library, so code that needs a
game's system reads the game's, not its library's. `RemoveScannedGame`
returns `ErrScannedGameShared` for merged clone rows and parent archives that own
merged clones. `catalog.OpenModel3` accepts both standalone `.zip` paths and
`<parent>.zip#<clone>` selectors (`SplitModel3Path`), resolves ROMs by
CRC32+size then basename+size (with split parent `.zip` fallback) into a
content-addressed `FESM3R1\0` stream.
On launch, FogCast (`PlatformLaunchable`, `directCDEntry`, `readModel3` in
`fogcast/direct_cd.go`, `fogcast/core_packages_launch.go`, and
`hostclient/session_client.go` with a 5-minute launch timeout) requires a
DE25 package with a non-empty core ID declaring `fes.fabric.de25-model3-loader` `1.x`
(`protocol.DeclaresModel3`, dispatched by interface rather than literal core ID), stages the `FESM3R1\0` image to the kit disk-image
store (`stageDiskImage`), and sends `LibraryMachineBinding.Model3Image` via
`X-FogCast-Model3-Image` alongside the game ID. On the target, `mister-agent`
verifies the staged file digest (`internal/misterruntime/model3.go`,
`runtime_core_load.go`) and dispatches protocol-2 `load_model3_core` to
`mister-runtime`. `ProductionHardware::PrepareModel3` forwards to
`NativeHardware::PrepareModel3`, which opens the `FESM3R1\0` image and
validates persistence files under `/media/fat/fogcast/core-data/fes.model3/<game_id>/`.
After `QuiesceForReplacement` saves any outgoing guest (retaining and retrying
captured state if writing fails), `NativeHardware::LoadCore` refreshes incoming
persistence, runs `De25Model3Loader::LoadImage` while `guest_hold` is asserted
(programming `M3L1` `CFG` `0xA8` bit 0 for Step 1.5, bit 1 for Step 2.0, bit 2 for Step 2.1, bit 3 for 64 MiB VROM, bit 4 for `CSkiBoard`, bit 5 for DSB MPEG audio (DSB1 Z80 when combined with Step 1.5 bit 0, DSB2 68000 on Step 2.x), and bit 6 for 32 MiB DSB2 MPEG ROM, programming `SEC_KEY` `0xAC` and zeroing the 128 KiB Security RAM window at `0x01020000` for encrypted titles, and failing admission if
readback does not latch), calls `StartGuest` with saved EEPROM preload after
`exec_hold` releases, drives live `EncodeModel3Input` updates (VF3, Soccer
`InputModeSoccer` with active-low Short Pass/Shoot/Long Pass, Racing
`InputModeVehicleShift4` with analog steering/throttle/brake, `VR1..VR4`, and
sticky 4-speed shifting, Racing `InputModeVehicleShiftUpDown` with momentary
sequential shifting, Bass Deluxe/Standard with active-high Cast/Select from
`0x01FFCFFF`, and Bass Upright `getbassur` via `InputModeBassUpright` with
active-low Cast/Select from `0x01FFFFFF`, idle ADC `0x00008080`,
Supermodel-matched Rod Y/X ch0/ch1, Tension ch2, Reel ch3, Stick Y/X ch4/ch5,
and D-pad fallback when the analog stick is centered), and executes
`StopAndSave` (EEPROM read while running, `STOP`, and 128 KiB Backup RAM
write) on stop or replacement. Current OS/hardware status: both Linux
(`sources/libmister-runtime/src/native/de25_model3_loader.cpp`) and FesOS
(`platform/de25runtime/model3loader`) have full parity for Step 1.0–2.1,
all 13 input modes (`0..12`), 64 MiB VROM (`CFG` bit 3), `CSkiBoard`
(`CFG` bit 4), DSB1/DSB2 MPEG audio (`CFG` bit 5, plus bit 6 for 32 MiB DSB2
ROMs), and `315-5881` security board setup (`SEC_KEY` readback plus 128 KiB
Security RAM zeroing at `0x01020000`). DE25-Nano kit HIL verified native FogCast launch,
`source=raw` video progression, live 48 kHz stereo PCM2 audio (including *Scud Race*
DSB1 MPEG music with `fes-model3#103`), live controller input, and
EEPROM/Backup-RAM persistence for Step 1.0 (`vf3`, `vf3tb`, `bassdx`, `getbass`,
`getbassur`) and Step 1.5 (`vs215`, `scud`, `scudplus`, `lemans24`) on DE25-Nano.

For a local Nintendo DS library, select a raw card explicitly with
`fogcast launch <game-id> --nds <package-id> <card-sha256> <save-bytes>`.
The CLI rejects an invalid digest or unsupported capacity locally with
`BAD_REQUEST` in the `nds-launch` phase. Its error omits the input values.
The existing `POST /api/v1/session/launch` accepts this selection in
`nds` as `package_id`, `card_sha256` and `save_bytes`. The session
coordinator forwards the game, selection and target to
`fogcast.Service.LaunchNDS` through the package lifecycle. The catalog
has no DS backup-size metadata. Choose 512, 8192, 65536, 262144, 524288
or 1048576 bytes for the card. Generic launches remain disabled.

The `nds` platform maps to the `Nintendo DS` share folder. Suggestions
also match `NDS`. The usual folder watcher rescans configured roots,
including raw cards added beside an indexed archive. Installation
returns the player to card selection on Home. DS packages cannot
create title-only library entries through generic core setup. Their
launch identity comes from a scanned card and its explicit selection.
The kit reports this package as unsupported for a standalone launch.
Its core screen directs the player to the paired launcher. That launcher
checks the installed package against the target before offering it.

The [paired SDL launcher](launcher-host.md#ds-play-in-the-paired-sdl-launcher)
offers explicit selection on the Details screen of an online raw card.
Rooms carry the catalog's `kind` as `source_kind` on each game match.
For a grouped DS release, paired Home and Game info also read the
preferred edition's ordinary game detail. They include eligible raw
siblings by ID, even when a ZIP is preferred. In paired Recents and
Continue, an available raw DS card matching the filters keeps its
played ID. A higher-ranked edition can have a different save. Grouping
and core readiness for other systems stay unchanged.
An archive or unknown source kind cannot start DS setup.
Only the explicit setup action requests `GET /api/v1/games/{id}?nds_card=1` from the
paired host. The server reads one raw file for the exact ID and returns
`nds_card_sha256` in a non-cacheable response. Ordinary browsing does
no extra file hashing. The launcher filters installed packages by the
paired DE25's profile and advertised ABI and interfaces. It binds the
chosen package, card digest and save size to the same stamped session
request as the CLI. This operation creates no saved core entry.
Closing Details cancels the lookup. Retry reads the same edition afresh
and requires a new confirmation. After the host confirms an active game
and the selected DS package, the paired launcher keeps up to 1024 recent
card SHA-256 and capacity pairs in `tenfoot.json` under `nds_saves`.
These local hints only set the initial highlight. The runtime still
checks the actual save length on every launch.

The service reopens the raw `.nds` under its catalog root, checks its scan
fingerprint and hashes the same open file it streams. The usual target
selection, lifecycle and lease checks apply. The authenticated image upload
accepts a byte-granular 512-byte to 512-MiB DS card with
`X-FogCast-Image-Role: nds`. The library machine load binds the game
and package IDs to `X-FogCast-NDS-Card`. Its colon-separated fields are
the card SHA-256 and decimal backup size. When the host configures
system media, it appends the three digests in BIOS7, BIOS9 and firmware
order. No launcher field selects a system image or file path.

Direct boot uses the built-in profile by default. To supply private system
data, set `nds_system_dir` in the host's `[firmware]` table to a clean absolute
directory with `bios7.bin` (16 KiB), `bios9.bin` (4 KiB) and `firmware.bin`
(256 KiB). Configure this only for trusted kits. An explicit launch
stages these three files and the selected card in the kit's image cache.
The files can remain there until eviction. The kit tracks recent uses to
break ties between FAT timestamps. Missing files and wrong sizes stop the
launch before upload. The package and catalog contain none of this data.

The agent reserves space for a second copy of the selected images and
the usual save headroom. It verifies sizes and digests while copying to
private read-only snapshots, resolves all paths locally, and passes those
paths, `CoreDataRoot` and game ID to protocol-2 `load_nds_core`. It removes
the snapshots after dispatch. The runtime owns the backup under
`fes.nds/<game-data-digest>/<card-sha256>.bin`. The directory comes from
`GameDataNamespace("fes.nds", game_id)` and the filename from the entire
card. Both digests are lowercase hex for case-insensitive filesystems
and long game IDs. Replacing the card at the same library path gives
the new card an independent save. An untouched first boot leaves no
file. Once a save exists, select its exact capacity to reload it.
Launch, touch, preview, frame binding, and shutdown matching across FogCast
and `libmister-runtime` identify DS packages by declared
`fes.fabric.de25-nds-loader` `1.x` plus DE25 capture/memory interfaces
(`protocol.DeclaresNDS` / `protocol.NDSActive` / `DeclaresDe25NdsLoader`) with
any non-empty core ID, while keeping `fes.nds` as the on-disk backup directory
namespace.

Stop gives a persistent DS session the same 135-second target budget
and 150-second HTTP budget as a bound disk. The runtime reads the backup
through the loader, publishes and verifies the file and returns to MENU.
The cartridge uses no removable media unit. Volatile DS sessions keep the
ordinary Stop deadline.

Success requires a fresh generation in the original runtime instance and
persistent mode on the exact DS package. Status cannot identify the card,
so a lost reply cannot confirm a launch. The host includes the observed
runtime instance, package and generation as `nds_touch` on the private
input attachment. The agent checks that identity against the active DS
interfaces before admitting the lease.

A launcher that owns the existing authenticated input stream can send
player 0, device 3 (`DeviceNDSTouch`), kind 5 (`KindNDSTouch`), absolute
action 2. For contact, use code 1 and pack physical 1280×720 HDMI pixels
as `x | (y << 16)`. Release with code and value zero. The bridge frame
carries the generation in `ServerMonoNS`. The target sends
`set_nds_touch` only for the attached identity, releases on launcher focus
or source loss, and never replays contact on reconnect. A lost bridge
connection ends the DS launcher's claim, even when the previous report
was confirmed. The host drops the held buttons and any remaining drag
samples. A new claim can reconnect and start a fresh gesture.

The [paired DS stylus command](launcher-host.md#ds-stylus) sends one
complete gesture to a running DS session. It converts native lower-screen
pixels to the current stacked HDMI presentation and waits for a bridge
receipt for every report, including release. The monitor remains read-only.

Only the paired launcher exposes `GET /api/v1/launcher/nds-frame`.
It uses the same paired target client to read one frame and then verify
the runtime instance, package and generation. The host checks the input
attachment before and after the read without acquiring an input source.
The target request uses `source=auto&format=raw` so the runtime stacks the
native LCD samples in display order. Only unscaled 256×384 RGB24 frames
from raw FV56 capture qualify. The launcher rejects display fallback.

[External SDL play](launcher-host.md#ds-play-in-the-paired-sdl-launcher)
keeps one frame read in flight at a time. The FV56 sequence must advance
to refresh the one-second input window. Older slots stay stale across
reconnects. The sequence wraps from 0xffffffff to 1 and starts afresh
when the runtime identity or target changes. A successful presentation of
that frame binds the lower-screen mouse rectangle. The client discards
input on a change of window geometry, lease, play or attachment. It sends
the pen and player-one digital controls on one acknowledged input stream
and releases the claim after idle. Games may sample inputs once per
VBlank. The queue keeps 20 ms between confirmed changes on the same
button and after a confirmed lift before a new contact. A stroke remains
down for at least 50 ms after its last position unless canceled. Drag
motion can replace pending motion, while presses and lifts keep their
order. The kit's local controls stay on their existing socket.

The `n64` library launches `.z64`, `.n64` and `.v64` cartridges the same way,
on the installed `mister.n64` package. `catalog/n64.go` puts the dump in the
console's byte order and joins it with the user's own console boot ROMs from
`firmware.n64_boot` into one FESBOOT1 stream. The runtime loads both and sets
the lockout chip, region, save type, RAM size and paks from MiSTer's N64 ROM
database (`src/native/mister_n64.cpp`).

The `arcade` library lists MiSTer `.mra` files and the MAME set zips that a
built-in MRA reads (`catalog/arcademra`, the MRAs of the FES arcade ports).
Such a zip launches with that MRA; an `.mra` of the same name in the library
replaces it. A library can hold sets of several MAME versions: a ROM that the
listed zip lacks is taken, by CRC, from any zip of the same name in the library,
and when none has it the launch says that the zip is from another MAME version. The scanner skips every other zip, and the games page says so when
one is uploaded. A `core_ids` window over arcade games matches the core an MRA
names (`fogcast/arcade_games.go`), so each arcade core has its own SYSTEMS tile
and game list although all share the `arcade` platform. A launch resolves the installed `mister.<rbf>` package from
the core name in the MRA. `catalog/mra.go` then assembles the core's downloads
in memory as Main_MiSTer's `mra_loader.cpp` does: parts by CRC and then by
name from the zips, inline hex, offset, length and repeat, interleave maps,
patches, md5 checks with the fallback to a second index 0 ROM, and the default
DIP switches last (index 254). When none of the zips an MRA names is in the
library, the launch answers with their file names for the player to add
(`fogcast/arcade_zip_missing.go`); only plain names show. The result is one FESMRA1 stream, with the
MRA's own button names and defaults and its NVRAM index and size, which the
runtime sends to the core while holding it in reset. For the JT cores
`catalog/arcade_buttons.go` first turns the defaults into FES's places: fighting
games with three punches and three kicks get left, top, L over bottom, right, R,
and a layout the MRA chose for a Super Nintendo pad keeps its places. When the selected package
declares `fes.arcade.rotation` 1.0, the stream's header also carries the turn in
the MRA's `rotation` tag, which the runtime uses in place of the core's own
rotation. For any other core that word is zero. DIP switches keep the MRA's
defaults. A core with NVRAM receives its saved bytes after those defaults.

The JTFRAME ports (`mister.jtcps1`, `mister.jtcps15`, `mister.jtcps2`, `mister.jts16`, `mister.jts16b`, `mister.jts18`, `mister.jtoutrun`, `mister.jtharier` and `mister.jtshanon`)
can receive ROM index 0 over file I/O even when their MRA requests the MiSTer
DDR staging address `0x30000000`. FogCast verifies the selected core against
the MRA and requires a nonempty index 0 ROM. It prefers a CRC match across
the listed zips before matching by name, checks a supplied `asm_md5` on the
interleaved bytes, then applies patches within the ROM. `qsound.zip`, which
many games share, may be anywhere in the library or in an arcade BIOS folder
(`Service.arcadeBIOSFolders`); one of another MAME version is passed over. It sends no address
to the kit. Other direct DDR loads are refused.
A bound CPS-2 library game can carry 64 MiB in total, including the FESMRA1
header and all downloads. Other arcade streams retain the 32 MiB limit.

Format-6 `.fcore` packages declare their media and firmware slots directly in
the manifest (`[[media.slots]]` and `[[firmware.slots]]`, ADR 0016). A MiSTer
port's library launch resolves user-supplied boot ROMs from `[firmware.mister]`
by any valid slot identifier declared by the package, accepting either a single
file or a folder searched using the slot's `candidates` and `sizes` metadata and
gated by `when_extensions`. `readCoreEntrySlot` puts matching `mister-ioctl`
boot ROMs ahead of the streamed file as one `FESBOOT1` stream, and the
runtime's `MisterBootPlan` sends each to its download index before the file, as
Main_MiSTer sends a core's `boot.rom`. Without a configured ROM the stream is
the file alone and the core keeps its built-in firmware. A `mister-snes-chip`
slot is one of the SNES's NEC DSP chips: `fogcast/snes_chip.go` reads the
cartridge's header, sends the file only with a game that has the chip, and
refuses that game without it. A `mister-snes-chip-optional` slot does the
same when the user supplies a file, but lets the game launch with no prefix
so the core runs its built-in clean replacement when no file is present. The user reads why: the refusal is made of the
host's own fixed text and marked `APIError.ForUser`, so `SafeTargetDiagnostic`
(launch) and `writeCoreLibraryError` (library) pass it instead of the general
wording, and `fogcastcli` prints an admission refusal's message as the host
sent it. The mark is left out of the JSON in both directions, so an error
decoded from a target never has it and its text stays hidden. Boot ROM overhead is
budgeted separately from the 32 MiB game stream limit
(`MaxMisterBootOverheadBytes`, 4 MiB, mirrored by `kMisterBootOverheadBytes` in
`libmister-runtime`), so a 32 MiB cartridge such as GBA launches alongside its
BIOS while raw non-`FESBOOT1` streams and game payloads past 32 MiB are still
refused. For pre-format-6 sealed packages without `[[firmware.slots]]`,
`fogcast/mister_boot.go` retains legacy `misterBootROMs` defaults
(`mister.gba`: `gba_bios`; `mister.nes`: `nes_fds_bios` for `.fds`;
`mister.svi328`: `svi328_basic` and `svi328_sv806_font`). See [your own boot
ROM](core-package-library.md#your-own-boot-rom-for-a-mister-port).

A MiSTer core takes a file as the type its extension names (the NES core:
`.nes`, `.fds` or `.nsf`), so a port's file keeps the name it was imported
under, and the launch sends its extension with the stream
(`X-FogCast-Media-Extension`). Format-6 `[[media.slots]]` declare those
extensions directly (projected to `CoreMediaCapability` roles including
`cartridge`, `cd`, `hard-disk`, and `romset`); pre-format-6 packages fall back
to `misterTypedFiles`. A port may declare a slot for each of its core's menu
entries. They share the one stream, and slots that differ only in the types
they take are one selection. A scanned cartridge goes in the slot that lists
its type. A scanned cassette goes in the computer's tape unit, and a scanned
disk in its first removable disk drive (`protocol.FolderMediaFor`; not a hard
disk, CD or PC 386 floppy), within the unit's size bounds and under its file
name, which also picks the model that loads it (a ZX80 `.o`). A zip with several
disk images of one type (`.adf`, `.ipf`, `.st` or `.d64`, at most 16) is one game: it starts
from the disk whose name says so (`protocol.CompareDiskNames`), and the entry
keeps the others as its set (`catalog.ZIPDisks`, `romsource.Preparer.Disks`). An
IPF disk of an Amiga needs a package with `fes.media.pc-floppy-tracks`; an older one
refuses it with a message that says so. An IPF disk of an Atari ST becomes the
`.st` image of its sectors (`amigatracks/atarist.go`) when every track has the
plain format. A copy-protected one, or one with a track shorter than a drive
writes, becomes an image of raw tracks for a package with
`fes.media.atari-st-floppy-tracks`. Another package refuses the protected one
with a message. Games can write to a `.st` but not to raw tracks, so a disk that
a `.st` holds stays one. A
zip with several files of any other type is not used. A zip with no file its
system reads (a manual, a game for a hard disk) keeps its catalog row, so that
the next scan need not open it, but is not listed; a system page whose folders
hold files and no game says so. A disk image of a size the drive does not read
is refused with both sizes in the message. A package whose machine
needs firmware takes it from the BIOS
folder of the game's system (the first plain file of the firmware's exact size,
where the games page puts it). Most Amiga Kickstarts have one size, so there a
known image goes by its SHA-1 to the model it starts, and is never taken for
another model (`fogcast/amiga_kickstart.go`). The host takes such an image also
from a zip, from a zip of the machine's two ROM chips, and from a file that
holds a 256 KiB image twice. A CD32's firmware is two files, its Kickstart and
its extended ROM, which the host joins; they may lie in a BIOS
folder of the CD32 or of the other Amigas. An Amiga with a hard disk and Kickstart 2.0 or
newer also starts WHDLoad packages from its games folder: a `.lha`, a zip with
one, or a zip of the game's files (one with a `.slave` in it). A package may be
up to 128 MiB (`romsource.MaxPackageBytes`), not the 32 MiB of ordinary files. For these the
host makes a small bootable hard disk image with the game, WHDLoad and the one
Kickstart the game's slave names (`whdload`, `fogcast/whdload.go`).
A game with more than 1,000 files in one folder takes minutes to start, so its
image gives AmigaDOS enough buffers for that folder and says on the screen that
it is loading.
On the A4000 with FES's fast 680x0 (`fes.amiga-4000-fast`) the image first runs a
program of our own, `GuardRAM`. WHDLoad reads past the end of the RAM there, and
a 68040 without Commodore's `68040.library` ends it for that.
WHDLoad and the Kickstart's `.RTB` table are the user's own and come from the
BIOS folder, loose or in their archives (`WHDLoad_usr.lha`, `skick346.lha`). The
same files always give the same image, so a game keeps its entry and its saves;
another WHDLoad version makes a new one. Firmware chosen for such an entry, there or in
the launch box, keeps it the kit host's (`SelectCoreEntryFirmware`), so the
game's next start reuses it instead of making a second entry. The menu sees
the same files: `GET /api/v1/library/hardware` sends `bios_sizes` (each
system's BIOS folder file sizes, `SystemBIOSFileSizes`) and the kit inventory
each package's `firmware_size`, so a system page, Y Menu › Firmware, Home and setup's Ready say the
firmware comes from the BIOS folder instead of asking for it. The same answer
has `missing_bios` (`CoresMissingBIOS`): the cores whose games can't start
because a required file of their system's BIOS (`protocol.SystemBIOSes`) is
neither set nor found, so a system page and Home say it needs its BIOS instead
of Ready. PC Engine CD is left out, as its cores also play HuCards, and so is
Mega CD where a 32X games folder is set up, as its core plays those too. The
list is empty while a network share isn't connected or hasn't been read once.
The BIOS folders on shares are read in the background in two parts: every
system but the Amiga first, then the Amiga's files, which are read whole
(`readInParts`), so the others don't wait for those.
FesOS does not send `missing_bios` yet (issue 1941). Tenfoot records the name when a file is picked, and the
kit host when it prepares a scanned game (a ZIP's with its member's extension);
from the command line, `core-entry` takes `MEDIA_ID=NAME` and `core-media-name`
names a selected file. A file without a known name goes as the core's first
type. Kit software that reads the extension reports `media_extension` in
`GET /v1/capabilities`; before a launch of a typed slot (or a type listed in
`misterTypedFiles`), the host checks it and refuses a kit without it, since that
kit would load the file as the core's first type.

Writable PC/XT library floppy launches (any package requiring
`fes.media.pcxt-floppy` and `fes.media.pcxt-floppy-write` 1.0; the core ID is
not checked) send the exact immutable 360 KiB start disk with the package: a format-2 package on its own, or a format-3 package
(the DE25 PC/XT) as a firmware upload with the start disk alongside the linked
firmware ROM in the same ROM input. The start disk is the entry's selected disk
or, without one, the FreeDOS boot disk the host bundles. The target seals and validates both
before asking the runtime to restore the bound revision and load the disk while
the CPU is held. It accepts launch only after the runtime reports the requested ready,
persistent game and base identity. Raw development inserts are volatile.

Tenfoot, the kit launcher, and the CLI send a game ID to the same
persistent host session. `hostclient` owns the UI-independent GET
`/api/v1/session` response model and decoder, and catalog launch
eligibility (`Game.LaunchEligible`) so `ListGames` variant selection and
sofa and kit catalog admission share one predicate, matched against the Go rule by
`hostclient/testdata/launch-eligibility.json`. Available state and explicit
`launchable` and `root_online` true are required; missing flags do not grant
eligibility. Catalog eligibility does not replace session or target readiness
gates, nor the host's authoritative launch validation. Tenfoot maps those block codes to
sofa copy. Artwork handles use `hostclient.NormalizeHandle` so host
transport, kit disk cache, and UI retain share one 64-hex rule.
Tenfoot resolves required title options before enabling Play.

Shared session decoding and Kit capability checks use
`hostclient.SessionCoreInterface.IsKeyboard` for exact `fes.keyboard` 1.0
recognition. Unsupported versions remain ineligible; input readiness,
generation and session ownership checks still apply separately.
Tenfoot and the kit launcher consume `hostclient` for session
polling against `hostclient/testdata/session-contract.json` (`fogcast-api` `/`
serves only a minimal zero-JS status HTML page; the browser SPA has been retired).
In paired tenfoot
mode, launch and kit mutations require a known, non-foreign scoped kit lease;
an unavailable status is shown as `Can't tell if this machine is free.` while room browsing
continues. Launch, stop,
and input attach/detach stay on their existing endpoints. Explicit input attach
returns the existing stream when it is attached, ready, and bound to the same
observed package, generation, core and input capabilities. It does not rotate
that stream or accept an old binding after a package change. The host resolves installed package entries and explicitly binds library
persistence. The runtime validates the package and declared interfaces before
programming. Bare legacy game records remain browseable but unlaunchable.
For a Tenfoot Mega Drive library launch, the host sends the library game ID
and the cartridge digest with the stream. The target agent forwards both to
the runtime, which verifies the uploaded bytes and binds matching parallel SRAM
to that library entry and cartridge. A new launch restores the bound SRAM.
Stop captures and publishes it before the core returns to MENU. Anonymous
development uploads omit the library binding.
Installed FPGA `core_package` rows, and any row on the `fpga` catalog
platform, stay `launchable` even when a cartridge platform such as Coleco
has no host-emulator mapping. Rooms treat those titles as Ready once
composition flags such as `firmware_ready` pass; raw Coleco library carts
remain browse-only.
The experimental MiSTer Master System profile accepts a pinned upstream RBF
and routes raw SMS cartridges through the same generation-bound library stream.
The runtime uses the upstream byte-wide file port and maps Fire 1, Fire 2 and
Pause to A, B and Start.
The experimental MiSTer Game Boy package accepts monochrome 64 KiB MBC1
battery cartridges or 32 KiB DMG and CGB-only ROM-only cartridges through
the library stream.
It uses the upstream core’s bundled boot ROM.
The kit host uses an agent-held local grant, available only to authenticated
loopback requests. The agent gives that grant a ten-minute expiry window, so
the game survives a host restart while the agent remains running. A restarted
host resumes the same grant before discovery, reads the running session, and
reconstructs its input binding. From the first session read, kit mode uses its
local target's coordinator so the session ID and input owner stay stable across
reattachment. Host shutdown detaches its local resources
without stopping the target or releasing this grant; an explicit Stop still
stops the session and releases it. A local grant that is not resumed or renewed
within the window expires and follows the normal agent cleanup path. It renews
under the same rules as every [host kit lease](#host-kit-lease). Remote hosts
cannot resume the local grant.
The host tries the resume before each target observation until the agent
answers 403 `KIT_LEASE_REQUIRED`, which means it holds no local grant to
recover. The host then stops sending resume requests and records the lease
generation it observes next. It resumes again, once, only when ownership shows
a grant held by `fogcast@kit` under a different generation, or after the host
drops a grant it held. A host restart starts with resume enabled. Any other 403,
such as the plain-text loopback refusal, does not stop the attempts. A 503
`BUSY` from the software activation fence stays retryable. Neither refusal
blocks status observation.
A locally expired or lost kit lease remains `KIT_LEASE_DENIED` through host
service normalization, session reads, input reconciliation, Launch and Stop.
The host API returns HTTP 403 for this ownership refusal. An ordinary claim
refused by a foreign holder remains HTTP 409 `KIT_LEASE_BUSY`, including during
input reconciliation after endpoint adoption. Neither becomes a disconnected
target or failed input bridge. Unclassified transport and
bridge failures retain their unavailable responses. A refusal does not establish
whether an earlier operation completed; clients must inspect current ownership
before issuing a new operation. Remote authenticated endpoint reconciliation
uses read-only ownership/status observations to discard stale local authority;
it never stops or releases the replacement owner's session. A subsequent
explicit launch uses an ordinary claim, which still refuses a foreign holder.
While an active connection is refreshed, public connection reads retain its
last completed observation. Starting an authenticated health, ownership, or
status probe does not publish `connecting`. A newly observed boot or loss of
the host's grant invalidates that active observation before session/input
reconciliation; first connections and changed configured identities still
start as `connecting`. Completed observations and failures publish their actual
connection state.
Input reconnect stops immediately on an explicit lease-denied or busy response.
A CONNECT `/v1/input/stream` refusal of 403 `KIT_LEASE_REQUIRED` — the kit has
already revoked, expired, or superseded the grant — is read from a bounded
response and mapped to the same sanitized `KIT_LEASE_DENIED` before reconnect
sees it. The host does not redial that stale handle for the network reconnect
grace period. This releases the input lock for ownership reconciliation.
The initial `CONNECT /v1/input/stream` dial during attach
(`RemoteInput.connectInitialLocked`) retries up to four times with bounded
backoff (`150ms`, `300ms`, `600ms`) on transient `ErrRemoteInputNoStream` so a
kit draining stale post-load connections does not trigger a spurious rollback;
lease/ownership refusals and context cancellation fail immediately. If attach
still fails and the rollback stop or media stop also fails,
`stopAfterFailedAttach` keeps the rollback error code (`TARGET_UNAVAILABLE` for
non-API errors, or the rollback API error's code) and `stop_stage`, while
setting `phase: "input"` and a user-facing message that preserves the remote
input cause.
Heartbeat and event-driven reconnect both record `lease_lost` rather than a
network reconnect timeout, and event delivery keeps the sanitized refusal.
Transient stream failures retain the bounded reconnect grace. No mutation is
automatically retried after lease loss.

Native FPGA Stop uses the
mutation (`upload_timeout_seconds`) deadline, not the short status request
timeout; programming idle can exceed a 5s health poll.

CLI launch and Stop preserve the caller context deadline without imposing an
additional HTTP timeout that could undercut the host's configured mutation
deadline. Interrupting the CLI cancels the request; it does not replay it or
prove that a target operation was undone. Status reads retain a two-minute
HTTP bound. CLI JSON includes the public input binding (`session_id`, `source`)
and complete typed metrics from `host.RemoteInputStatus`.

`POST /api/v1/session/launch` may include `target` to bind a live FPGA session
to a configured target without rewriting `selected_target`. Omitted `target`
uses the selected configured target and keeps the ordinary placement choice.
Unscoped session events follow the foreground session coordinator, like status
and Stop.
A second configured target may be
launched while the first is still playing; `GET /api/v1/sessions` lists those
live plays. `GET /api/v1/session` is the foreground session (the last launch)
and is what sofa and kit attach to for input. Stop of the foreground session
leaves the other target playing. One primary host input remains on the
foreground session; a second kit uses its local pad until surfaces attach by
session id. The kit lease remains the target-side ownership authority.
Each target coordinator scopes its service calls, including live-media
replace/eject and development-media delivery, to that target. Placement
handoff admits the destination coordinator before recording a package play;
failed admission or old-resource cleanup stops the newly placed play on that
destination and preserves the coordinator's prior ownership state.

The host keeps the household display preference and the last play
DisplaySink in process memory (`internal/meshpref`). Both values are
node ids. Empty means unset. Open seeds the preference from
`[mesh] display_preference`. A library FPGA launch on a bound target
records that target's node id (`target_id`) as the last DisplaySink
once the whole launch has succeeded, including its firmware and media
delivery. A launch whose media fails leaves the remembered sink alone.
Development loads, status reads, and stops leave that memory unchanged. The
last sink is not written to config. `PlaceOptions` copies the two ids into
`meshplace.Options`.

Production placement is off unless the host config sets
`[mesh] placement = true`. `fogcast-api` and the `fogcast` CLI call
`EnableMeshPlacement` after open, next to `EnableMeshContent`. The
switch does not turn `[mesh] ensure` on. With it on, each launch and
each games read builds the placement ask from the node inventory
(`GET /api/v1/mesh/nodes`): node id, mesh major, Execute kinds,
DisplaySink, and InputSource per advertisement. An `fpga_native` row
carries the `abis` from that node's `GET /v1/mesh/content/node`, read
with the agent token of the enabled configured target whose
`target_id` is that node id (`kitcontent.ReadNode`). The read dials one
endpoint: the node's discovered inventory address when the current
browse window saw that node at exactly one origin; otherwise the origin
the kit's target client verified and adopted (`AdoptEndpoint`) when it
differs from the configured address; otherwise the configured address.
A node id that discovery saw at more than one address is ambiguous
(`address_conflict` on its inventory row, with no `address`); the read
then uses the adopted or configured endpoint and sends the agent token
to neither advertised contender. Rows kept from an earlier window after
a browse error are not a current address, so an adopted endpoint wins
over them. The read does not rewrite the configured target, the config
file, or the target client. The document must
name the same node id. A failed read, another node id, a disabled
target, and a node this host has not configured give no `abis`, which
is not eligibility. A read is reused for ten seconds, a failure is
remembered for five, and one read is bounded at two seconds. The read
is not a kit-lease mutation. An empty inventory is not a placement
decision: the launch keeps today's bind and the games rows carry no
`placement`. `[mesh] placement_override` is the advanced override
node id; it selects that node only when that node can already run the
title. Among several eligible FPGA kits, Place takes the display
preference, then the last play DisplaySink, then the first kit whose
mesh major matches. Candidates follow the inventory's node-id order, so
with two kits and no preference the first play after a host start may go to a kit other than the selected
target, and the last sink then keeps later placements there. An
override that names no eligible node is the only unresolved result.
A launch that names `target` is the caller's executor choice,
so placement does not run for it. Sofa rooms, tenfoot, and the CLI launch without `target`.

Production placement does not need the ensure seam. When no mesh
session is installed, the host projects the title itself
(`meshCatalogEntry`), so Launch can run Place and the games list can
write `placement`. Those rows omit `ready_here`: composition Ready
stays the Ready signal, and `hostclient` `LaunchBlock` still blocks
`placement_unresolved` and `placement_fail_closed`. A title the
projection does not name, including firmware-missing rows, carries no
`placement`. A test that installs an ask with
`SetMeshPlacementAsk` uses that ask as it is, and a seam-off view with
no projection ignores it.

When a launch asks for placement, `LaunchOn` calls `meshplace.Place`
with those options, the ask's candidates, and an optional override
node id. If Place selects the executor this session is already bound
to, the session records that Execute node and its local DisplaySink
and InputSource. Launch and Ensure keep that bind and do not claim
again. If Place selects a different FPGA kit, the host claims that
kit with the existing kit lease and rebinds the session to it. A
conflict rejects and does not steal. Confirm uses that same claim.
Generation takeover stays on the kit lease API. Launch and Ensure
then use the new bind. The rebind stores that kit's name, address,
TargetID, and client on the launch snapshot and notifies the
selected-target origin hook with that kit's lease, so bind and media
routing stay on that kit when `selectedTarget` later moves.
Target session invalidation and origin changes call local input and bridge
hooks after releasing the target registry lock. Remote input attach may read
the kit lease while holding its own input lock; this lock order keeps monitor
reconciliation and input attach able to finish concurrently. A fresh grant
claimed by this host remains its session even when its generation differs
from the last monitor snapshot. The host verifies that kit's identity
before the claim. A stale configured address is
adopted from discovery when that TargetID has one endpoint, and a
different reported identity is not claimed. Bind still rejects a
replaced client or a changed address or TargetID. When Ensure needs to
dial a content executor, it uses the verified endpoint adopted by the
claimed client. A lease this launch claimed is released when execution
does not start and no other in-flight launch still holds it. A launch
that starts execution keeps the grant and the new session bind. It then
releases the grant the session still held on the kit the rebind left:
after the new bind has started execution and claim cleanup has run,
`LaunchOn` posts `POST /v1/kit/release` with that grant on the left
kit's client (`releaseLeftPlacementLease`), never an idle Stop, which
would reprogram a menu kit. The release runs synchronously before
`LaunchOn` returns, with no Service lock held and its own 5-second
deadline, independent of the caller's context. It is skipped when the
session is back on the left kit, when the left kit is the same client,
grant, or kit (node id or TargetID) as the new bind, when the session
does not hold a grant there, when that kit still has a live play, and
when another launch holds or is releasing that grant; a skipped
release leaves the grant as it was. A kit answer that the grant is
already gone (404, 409, or `KIT_LEASE_REQUIRED`) counts as released
and forgets the local grant. Any other failure is logged (target name
and node id, never the token) and does not undo the rebind or change
the launch result. The grant stays with the client, which resumes
renewing it while the lease is open, and is kept in the stopped-lease
list so a later explicit Stop retries the release. When the left kit
is unreachable, renewal fails, the client drops the grant, and the
kit's lease ends by its TTL (90 seconds in production). A launch
that does not start execution restores the previous selected target,
mesh bind, and origin hook, unless a later launch has already moved that
field, and leaves the previous kit's lease untouched. A failed launch does not release a grant another launch adopted. A release
that fails leaves the claim unsettled so it can be retried. A grant
the session already held stays held. Ensure runs on that executor only when
`[mesh] ensure` is already on. An unset key or `ensure = false`
keeps Ensure off after the rebind and still binds the claimed kit,
so the launch streams its package and media to that kit on the
existing path. Picture and the pad stay on that kit. A menu-host preview is not the
DisplaySink. An unresolved or fail-closed result names no node, so
that launch keeps its bind; rooms do not offer it. A launch that is not asking for placement keeps the
Phase 0 and Phase 1 bind. The games list reads that same ask when it
builds Ready. That read does not record the decision and does not
claim a lease. When the selected kit is one this host already sees
in use, Ready is the lease-held block, so Confirm does not launch.
`meshplace` applies Decision 7 as Deano locked it, with the
first-candidate tie-breaks.
`[mesh] ensure` and `[mesh] placement` stay off unless the operator
set them.

When placement starts a play on another kit, the host admits that kit's
session coordinator before adopting the play. It rechecks the target-scoped
status after admission, then keeps the admission through old resource cleanup,
state transfer and new input/media attachment. Stop waits for an adoption in
progress; if Stop ended the placed play while launch was waiting, the host
installs no resources.

## Process ownership

The host owns the catalog, UI, user intent, content selection, and host-side
media. The target agent owns its HTTP API, transfers and session requests.
libmister-runtime owns FPGA programming, media/input delivery and recovery.

On embedded targets, FogCast's portable `targethttp` handler can expose a
read-only service. A paired host reads the stable target ID and the current
boot ID from `GET /v1/health`, then calls `GET /v1/kit/lease` with the same
bearer to read the target's ownership state. The target supplies that state.
A missing ownership provider returns HTTP 503. The read-only service omits
the stop, launch, package upload and package selection routes.

The target agent also exposes an authenticated, read-mostly diagnostic surface
on the existing kit listener: `GET /v1/kit/debug/events` returns the bounded
target event ring, and the lease-admitted
`POST /v1/kit/debug/snapshot-before-reboot` writes a diagnostic evidence
directory before an intentional reboot. The latter records the ring window and
bounded evidence for the journal, owner, `/tmp/CORENAME`, FPGA-manager state,
the native `/run/mister-runtime.events.json` dump when present, and a FAT-side
note. The native adapter drains that dump into the same ring; it does not invent
`flight_id`, `lease_gen`, or `run_id`. It reuses the current kit lease and does not create a
third process or bypass the existing runtime path. `flight_id` is the optional
canonical host UUID v4 from #205 and is retained only when a caller already has
one; `lease_gen` and `run_id` remain opaque join strings. The target never
invents host event schema or joins through the launcher listener.

These are simple process boundaries on a local, disposable development kit;
they are not a distributed ownership, failover, or recovery protocol.

### Source ownership

The native target-image selector copies a closed core package into its private
cache and explicitly seals each copied member as `0444` before publication.
The caller's private `077` umask does not change those final artifact modes;
image assembly still requires exact `0555` directories and `0444` members.

Appliance release manifests and immutable image storage form the independent
Go module `github.com/fes-system/fes/sources/software/appliance` in `appliance/`. The store lives
in `appliance/store`; both boot selection and target update handling consume
that single implementation. Format 1 is manifest format `1.0`. A manifest may
omit `manifest_format`; readers treat that as `1.0`. `manifest_format` is
`major.minor`. A release with the same major and a higher minor may include
unknown optional fields. The update path ignores those fields and logs their
names, in both mister-agent `POST /v1/update/stage` and `fes-update` when it
reads `release.json`. Ignored fields are not stored or uploaded. An unknown
major, a malformed `manifest_format`, a duplicate field, or a missing or
malformed required field is rejected. Optional `image_passes`, when present,
is a positive integer and remains in the manifest bytes that are uploaded and
stored. New releases omit `manifest_format` and `image_passes`. `release.json`
keeps the field set the already deployed agent accepts (`format`, `board`,
`boot_abi`, `version`, `kernel_sha256`, `image_sha256`, `image_size`,
`fes_revision`, `fogcast_revision`, `runtime_revision`), so the bridge update
can still stage the image. The pass count stays in release evidence. The module uses the standard library and the
existing `golang.org/x/sys/unix` dependency for filesystem operations.
The root module selects it through a checked-in relative replacement.
`make test` and `make vet` explicitly check both modules because root
`go test ./...` and `go vet ./...` do not traverse nested modules.
Target update admission remains in the root module; the fixed bootstrap and its
Linux boot implementation are owned by the FES appliance.

FogCast keeps the host applications, host services, and target agent in one Go
module, but the source tree names their ownership explicitly. The ten-foot sofa
app lives under `ui/tenfoot`; it is also the kit UI. Shared drawing, input,
theme, and library helpers live under `ui/shared`, `ui/gfx`, `ui/controller`,
`ui/inputmap`, `ui/localfeed`, `ui/menudisplay`, and `ui/theme`;
`launcherconfig` reads the kit's `launcher.json`. `host` and
`internal/hostapi` own host catalog/config/library services and host-owned
remote-input bridges. `targetclient` owns the authenticated host-to-target
HTTP/cache/core/development transport and endpoint reconciliation. UI packages
may consume host, target-client, and public protocol contracts, but do not own
target handlers, runtime lifecycle, image assembly, or FPGA builds. The FES
parent selects the FogCast revision and owns image integration and release
evidence.

On a kit's own display (`-gfx menu-display` or `linuxfb`), `fogcast-tenfoot`
binds its main thread, which runs the UI loop and draws, to the fast CPU cores
before the UI starts (`cmd/fogcast-tenfoot/fastcpu.go`). It takes the cores
that `/proc/cpuinfo` does not list as Cortex-A55, so on a DE25 the two
Cortex-A76; with one kind of core, as on a DE10, it binds nothing. All other
threads may run on every core.

The host API and catalog CLI share `fogcast.PathsForConfig` when given an
explicit `--config`, so scans and API reads use the same selected index,
staging area, media stores, and core-package directory. Relative config paths
resolve from the process working directory. The canonical user config at
`~/.config/fogcast/config.toml` keeps the process's default storage roots even
when a service overrides `HOME`; the explicit config path is still used to
load settings. Other explicit configs use their declared state and staging
paths or writable storage beside the config, subject to the existing
read-only storage fallbacks.

Tenfoot applies the paired kit-lease state to installed-core destinations as
well as FPGA titles. On a paired kit, a foreign lease displays the shared
in-use copy and refuses Confirm; unavailable lease status fails closed. Core
cartridge and firmware blocks retain priority, and the destination returns to
Ready when the lease state becomes free. A health update also clears refusal-owned
status and library launch messages when a foreign lease ends, while preserving
newer errors. Unpaired host connection state does not mark installed-core tiles in use.

During setup, a blocked action keeps its busy-session explanation in the
footer while background library responses arrive; it clears when the session
becomes idle. Library refreshes still update the shelf and its error state.

The dependency direction is host/UI/`catalog`/`internal/hostapi` -> public
contracts and `targetclient`; the target executable -> target implementation
plus those same public contracts; the runtime remains the physical owner.
`protocol` is the wire schema. `corepackage` owns core-package descriptors.
`kitlease` owns kit-lease wire types. Those public contract packages do not
import FogCast `internal/` packages. `internal/agent`, `internal/httpapi`,
`internal/mister`, `internal/misterruntime`, `internal/input`,
`internal/targetcache`, `internal/applianceupdate`, and `internal/flightdiag`
remain target-owned implementation. Host, UI, `targetclient`, `catalog`, and
`internal/hostapi` must not import those packages. A later target module or
repository split is deferred until the measured target closure excludes
host/UI-only packages.

Target `GET /v1/health` may include an `artifacts` object: the SHA-256 of the
installed `/usr/share/mister-runtime/build-inputs` record, the runtime commit,
agent revision (stamped at `make build-agent`), agent and kit digests from that record, idle and catalog core digests, the
optional sealed package ID, and on an appliance boot the bootstrap ticket
`image_sha256`. The agent does not hash live binaries on each poll. Missing
fields mean there is no sealed record (for example an unsealed diagnostic image), not
that identity was rewritten. Host `GET /api/v1/health` adds a `host` identity
(`version`, `revision`, `os`, `arch`) and forwards `target.artifacts` and
`target.api_version` when the target is reachable. Concurrent `Service.Health`
observations and `Service.Status` target refreshes coalesce onto one in-flight
target probe per target, and `Service.Status` reuses the target status observed
by its connection refresh rather than issuing a duplicate `GET /v1/status`.
Authenticated target health
also reports managed software independently of that sealed base-image record.
Target health carries only `software.active_bundle`, `base_identity`,
`selected` and `generation`, and the host forwards them as `target.software`.
The operation journal, requester labels and diagnostic error strings are not on
the health path: they come only from the target's `GET /v1/kit/software`, which
the host forwards whole as `GET /api/v1/kit/software`. Before exposing a selection, the agent
checks that the complete bounded supervisor response has an unambiguous,
well-formed status envelope and no storage error. If it cannot do so, health
retains only the active bundle and base identity supplied at launch. The
supervisor validates its repository and journal invariants; the agent does not
rebuild the receipt map or independently attest those invariants on each poll.
This is an agent-side check: hosts remain wire-compatible with older agents,
which do not gain the check until their kit software is updated.
Unmanaged targets omit `target.software`, and
failed health does not retain a previous identity. Public unauthenticated target
health never exposes software status.

`GET /api/v1/kit/software/releases` reads the selected target's immutable release
inventory through the authenticated target client, without acquiring a lease or
changing selection. The response is an array of `{id, manifest}` records with
verified manifest IDs. Paired launcher requests read their authenticated kit,
not another host-selected target. Diagnostics can match `active_bundle` to a
manifest and inspect its declared interface contracts; inventory is not fetched
on the health polling path. Activation and runtime readiness remain independent
requirements. The base record's runtime commit does not identify a running
replacement bundle. Source revisions describe provenance, not runtime
compatibility. FES retains exact component pins, native input locks, hashes and
release receipts for reproducibility and exact-artifact acceptance.

The host also forwards kit software control. `GET /api/v1/kit/software` returns
the supervisor status. `POST /api/v1/kit/software/releases` takes one bounded
`application/octet-stream` bundle and the release ID it must have in
`X-FES-Kit-Software-ID`; it installs the bundle without selecting it.
`POST /api/v1/kit/software/activate` takes `{candidate, requester}`; the host
reads the current generation, sends one activation with a fresh operation ID,
and the supervisor switches at its next idle boundary. Neither route claims a
lease.

On a kit whose launcher the supervisor manages (`FES_SOFTWARE_MANAGED=1`),
Tenfoot follows the kit software of its update channel through these routes.
`catalogmanager.PlanKitSoftware` takes the board, base contract and
architecture from the running release (the active bundle, which after an
image change is the new image's factory release while the old selection is
held back) and picks the newest `kit_software` entry for that board from
enabled official sources. Entries that name another `base_contract`, and
bundles already found to be built for another base, are passed over. The
manager downloads the blob into its staging directory, checks its size and
SHA-256, inspects the bundle against the entry and the running base, installs
it and queues activation. Two minutes after start and then hourly, Tenfoot
does this on its own when the kit runs its factory release or an older
release of the same channel (requester `catalog-updater-auto`), at most once
per entry per process. A factory release records when its source was committed
(`fogcast_committed` in its manifest's provenance). A channel entry published
no later than that is older software: the offer reads as current and is not
downloaded, on its own or from Settings. A factory release without the time
is of unknown age, so its update is offered in Settings but not automatic.
After an automatic download the bundle's own commit time is checked the same way before
it is queued. It never retries a release whose switch was recovered
or cancelled. Settings > Updates > FES software shows the offer and installs
it on request (requester `catalog-updater`).

While Settings or setup's Update step is on screen and an update runs or
waits, Tenfoot asks the catalog and the kit again every two seconds
(`tickUpdatesLocked`). Update all, FES software and System image each show the
download, then what a switch waits for (the kit going idle, a game ending or
a restart), then the result or the reason it failed. A switch restarts
Tenfoot, so it stores the bundle and base image it last ran on in
`tenfoot.json` (`last_software`, `last_image`) and says at the next start that
the update went in.

The host forwards the kit's appliance release store the same way, so a Linux
kit can follow its channel's OS image ([ADR 0012](../../../docs/adr/0012-os-images-follow-update-channels.md)).
`GET /api/v1/kit/image` returns the boot status and stored images.
`POST /api/v1/kit/image/stage` takes the raw image as
`application/octet-stream` with its `release.json` base64-encoded in
`X-FES-Release-Manifest`; the body length must be the manifest's
`image_size`, and the host checks the board, a stable release store and
release capacity before the target stages it. `POST /api/v1/kit/image/activate`
takes `{image_sha256}`, takes the kit lease and reboots into a trial of that
image (202). `POST /api/v1/kit/image/confirm` confirms this boot's trial once
the agent reports raw idle. The agent hashes the whole stored image before it
records the confirmation (tens of seconds for a DE10 image), so the host
waits up to 150 s (`ApplianceConfirmTimeout`) and hostclient 160 s, inside the
bootstrap's 180 s trial deadline; an ordinary 12 s timeout cancelled every
attempt and restarted the hash.

Tenfoot drives these routes on the same managed kits.
`catalogmanager.PlanOSImage` compares the store with the newest
`<board>.linux` entry of the enabled official sources, whose descriptor it
downloads and checks against the entry. An image is automatic when the kit
boots its factory image or an older image of the same channel. The age of a
factory image is that of its factory release, which the supervisor names in
its status (`factory_bundle`): an entry published no later reads as current,
and with no known age the image is offered but not automatic. An image the
kit applied and fell back from (`os-images/tried.json` beside the catalog
cache) is offered but not automatic; an image whose required interfaces the
running kit software does not accept waits for kit software first. Two minutes
after start and then hourly, Tenfoot streams an automatic image from the
catalog straight into the kit's release store
(`corecatalog.RemoteClient.OpenOSImagePayload`, which fails the final read
on a SHA-256 mismatch); nothing is copied to the prefs partition, which on
DE10 has no room for an image. The kit checks its release capacity first and
answers 507 `UPDATE_NO_SPACE` with the sizes when it is short. Staging and
confirming release the kit lease they claimed, so the kit is not left owned.
The release runs under lifecycle admission and is skipped while any play is
recorded, so a game launched during the upload keeps the grant it adopted.
A staged automatic image is applied once the kit has had no real input
(`App.userInputAt`; attract's empty-playlist reset of `lastInput` does not
count) and no game for 15 minutes. Activation has its own bound
(`fogcast.ApplianceActivateTimeout`, 3 min): the agent takes about 22 s on a
DE10 before it answers. After the reboot, the new image's Tenfoot confirms its own trial;
an image whose Tenfoot does not come up is not confirmed and the bootstrap
falls back. Settings > System image downloads an image, or restarts into a
staged one, on request.

On a DE25 FesOS kit there is no kit host or catalog manager. The kit
firmware (`platform/embedded/fesos/osimage`, started by `cmd/fpgaload`)
sets its own `OSImageService` with `App.SetOSImageService`, reads the
channel with `App.UpdateChannel` (restored from the saved preferences by
`App.SetPreferenceStore`, as `run.go` does on Linux) and applies the same idle rule through
`App.IdleFor`. It reads the official catalog with
`corecatalog.RemoteClient.FetchIndex`, `FetchOSImageDescriptor` and
`FetchOSImagePayload` (the FIT is held in memory) and installs through the
kit's `FES/UPLOAD.BIN` trial. Opening Settings > Updates refreshes the
System image row whether or not a catalog service is set, so the row also
works on FesOS.

Connection compatibility uses the target's existing `api_version` contract:
the host supports exactly `v1`. Missing, malformed or unsupported versions
fail closed before target mutation; different agent or runtime Git revisions
alone do not block the connection. Target identity, authentication, readiness,
lease ownership and recovery checks remain separate requirements.

API compatibility is not a promise that every operation is available. The
native adapter negotiates its versioned runtime protocol; package inspection
checks the runtime's ABI registry before activation. The registry lists each
supported ABI version separately, so one ABI ID may appear more than once when
the major/minor versions differ. Entries are ordered by ID, major and minor;
an exact duplicate version is invalid. Media, input and
persistence retain their operation-specific interface versions, limits and
package/generation checks. Unsupported operations remain rejected rather than
being inferred from a Git revision or silently retried through another path.
Breaking API semantics require a new supported contract, not an arbitrary
source revision comparison. Configuration is not rewritten to hide failures.

The agent's local `/status` admission response also carries a read-only
`execution_lease` snapshot (`state`, `generation`, and optional owner/purpose)
for the root `fes-kit-software` supervisor. The supervisor uses it only to
gate its allowlisted named-service restart; the snapshot does not carry a
lease token and is not part of the bearer-authenticated software proxy.

## Agent runtime

The opt-in DE25 Dreamcast launcher can run directly on the kit while the
agent still reports idle. A bounded runtime observation on `GET /v1/status`
checks for a memory fault even in that case. The agent discards observations
that span a control transition. It maps the validated loader fault to
`DREAMCAST_MEMORY_FAULT` with state `stopping` while the runtime returns to
MENU, `idle` once it is ready, or `failed` if recovery requires a reboot.
The host exposes the code on `/api/v1/status` and as an optional `notice_code`
on `/api/v1/session`. Tenfoot reads the notice on its next session poll.
When the display is available, rooms including setup and Home show the
recovery instructions across the footer. The kit pauses MENU presentation
during Stop. The notice clears on a clean session and carries no private
media paths or input authority. After recovery, Play starts a fresh session.

The runtime retains the loader diagnostic after a successful return to
MENU. The input observer accepts this as evidence of retirement only for a
validated Protocol 2 idle response with a runtime instance, no generation,
no package, no active interfaces and the exact memory-fault or lost-RUN
markers. This lets the keyboard release an unbound source and the kit free
its lease while the notice is still visible. A lost RUN indication alone
does not produce the memory-fault notice.

The agent uses only local runtime protocol 2 through `/run/mister-runtime.sock`.
Its closed response validation requires capability ABI identities in ascending
order. A status fixture emitted by the production C++ DE25 MENU lifecycle test
passes through the actual Unix client, so a running display cannot conceal an
unreadable capability reply. Decoder rejection keeps native readiness false.
Active-package validation accepts the declared DE25 BRAM computer, standard
`de25-linux-computer-v1` computer and MENU profiles
with the exact DE25 target, ABI family and observed build/ABI identity. A
machine may run any `fes.computer` 1.x the host supports
(`corepackage.SupportedComputerABI`); the PC/XT and pc386 are built at 1.1 for
their floppy, ATA disk, machine words and wall clock. A DE25 pc386
session is then checked as the DE10 one is: its ATA disk unit, library disk
binding and persistent media are board-neutral. A native
computer status fixture exercises the actual Unix client after FPGA Start;
unknown profiles, crossed targets and missing observed identity remain rejected.
The live ZX81 tape limit is checked against that selected target. DE25's BRAM
window accepts exactly 16,375 bytes; the shared definition generates the Go and
C++ values. The standard DE25 profile and other targets retain the 16,384-byte
computer window. Library media
admission reports the same selected-target limit before launch.
There is no backend selector, Main process probing, MGL dispatch or protocol-1
fallback. Normal FPGA launches require described FES packages; bare catalog
records and old raw-core profiles are rejected before stopping an active package.
Contained raw-RBF loads remain an explicit diagnostic with no media/input ABI.
Their generation and state are reconciled without replay; Stop restores idle.

The target HTTP request logger records successful GET/HEAD reads at debug level.
Default logs retain mutations and failed reads, including their route, status and
duration. This keeps routine health, status and lease polling from filling the
appliance's RAM-backed log filesystem; query strings, credentials and bodies
remain excluded from request logs.

A `fes.simple-computer`
package with `fes.keyboard` attaches remote input without `fes.gamepad`.
Host keyboard events map through the agent onto the runtime 40-bit ZX81
matrix (`set_keyboard`); Select+Start remains the software Stop chord. The
exact `fes.coleco` package with `fes.keyboard` 1.0 maps D-pad/left-stick
Up/Right/Down/Left to keyboard bits 0..3 and A/B to P1 Fire1 bit 4/Fire2
bit 10.
The exact `fes.sms` core with verified `fes.keyboard` 1.0 reuses this
mapping for P1 Up/Right/Down/Left and A/Fire1 (bits 0..4). SMS Fire2 is
unsupported: B remains an unmapped gamepad event and does not assert keyboard
Q/bit 10. Coleco's B mapping is unchanged.
The shared state-diff path joins keyboard, D-pad and axis holds, releases on
button-up or axis neutral, replays mapped state on transport reconnect, and
clears state on source close or Stop. Other core IDs and absent/unsupported
keyboard interfaces do not enable this mapping. This is software coverage,
not physical USB/controller or SMS hardware acceptance.
A host library entry for `fes.zx81` uses `load_library_core` like other
ROM-less FPGA cores; development `core-load` stays a separate volatile
activation and does not create that entry. The DE10-Nano sealed shell's machine ROM
is empty. Its launch requires `[zx81_machine_rom]` with `script`, `image`, and
`mistral_cv`, each a clean absolute path, and refuses the launch when that
section is absent. The host splices the 8 KiB BASIC image after package
identity is fixed, keeps that package id, and records `image_sha256` on the
launch status after firmware and media binding. A selected cart is composed
first and stays on the launch source, so the activated composition matches
the selection. The ROM splice is last. The DE25-Nano package contains its BASIC
ROM in the sealed RBF. Its catalog launch and Home readiness use that package
without invoking the Cyclone V ROM linker, even when a DE10 linker is configured.
The package's declared target selects this behavior; its core name alone does not.
A selected `.p` tape on the current `fes.computer` ZX81 package is role
`cassette` (`fes.media.zx81-tape` 1.0, 1..16384 bytes, unit 0) and is
inserted after Start. A setup saved earlier with role `blob` still launches
on that unit. An installed `fes.simple-computer` package keeps the mailbox
blob path. Mid-session `.p` select/load while the core stays running is a
separate product path from the ROM splice; see the FES design lock
[ZX81 tape media](../../../docs/zx81-tape-media.md).
The separate `native-dev`
image packages this composition. Its idle, visible Sonic 2 launch, one-player
input, Stop, and immediate relaunch paths are hardware-tested on the designated
kit. Native development loading is hardware-tested only for the existing
MiSTer-compatible load/Stop lifecycle and subsequent game regression; exact
two-cycle evidence is in
[native-development-rbf-baseline.md](hardware/native-development-rbf-baseline.md).
Raw development uploads still have no generic video or input guarantee.
After an explicit native session Stop has released the kit lease, a later raw
development load confirms that the target remains exactly idle and does not
submit another Stop; replacing an active native game still stops it to exact
idle before reading and uploading the development RBF.

The native agent creates one `FogCast Virtual Gamepad` during startup before
runtime reconciliation. Its Linux identity is `BUS_VIRTUAL`, vendor `0x0000`,
product `0x0001`, version `0x0001`; its capabilities are the one-player D-pad,
A/B/C/X/Y/L/R/Select/Start, signed X/Y axes, and synchronized event reports consumed by the
native runtime. Authenticated input leases only gate delivery to that retained
device: detach releases held state without destroying it, and agent shutdown
destroys it once. Package interface and generation checks gate delivery.
When the runtime observer is configured, a remote input attachment also
requires an active core; if the runtime identifies its core, that identity
must match the requested one. A failed load therefore cannot create or confirm
an input attachment while the runtime is idle. Lease cleanup still neutralizes
input and reports any failure instead of assuming it is safe.
Exact-artifact hardware acceptance remains a separate integration gate.

Remote input retains Select wire code 107 and MD C code 108; X/Y/L/R append
codes 109/110/111/112. Linux events use BTN_X 307, BTN_Y 308, BTN_TL 310,
BTN_TR 311, and BTN_SELECT 314. Optional masks in the active runtime profile
determine which controls the core consumes. The same retained device spans
MD and SNES leases; no per-game virtual-device churn or input coordinator is
introduced. The host API exposes lease attach/detach/status; gamepad event
producers continue using the existing host RemoteInput event interface.

## Native Stop response loss

If the runtime Stop reply is lost while the operation context remains live,
`internal/misterruntime/runtime.go` makes one read-only Status request, bounded
by the existing health timeout and remaining operation lifetime. It never
replays Stop. A clean valid idle response confirms cleanup, allowing the agent
to clear active content and a later launch to proceed. Running, malformed or
retained-error idle responses do not prove successful Stop and remain unavailable.
An explicit retryable SNES save failure retains its mapped error; an explicit
reboot-required result retains the existing recovery marker. Normal Stop replies
and the existing game/development recovery policies are unchanged. Cancellation
of the operation owner also cancels observation.

This behavior has adapter, real Unix-socket dropped-response and coordinator
Stop/relaunch regression coverage. Dated diagnostic hardware validation is in
[the session recovery report](testing/session-recovery-2026-09-07.md).

## Failed native launch recovery

A failed native launch is observed once under the coordinator's exclusive
transition. A valid native idle status (including a retained launch error, but
excluding `save_failed`) permits clearing the durable active-content record.
Only successful cleanup publishes idle. The launch still returns its original
error, also retained in `last_error`; a subsequent successful launch clears it.
This observation uses the existing health timeout and operation-owner context.
It does not replay launch or issue an automatic Stop.

An unresolved native failed state remains unready, including failure to clear
the content record. Both game and development launch admission use coordinator
readiness, so callers cannot bypass that block. Explicit Stop can retry cleanup
and restore readiness. Legacy runtimes do not opt into native idle observation.

When the existing development recovery gate requests an OS reboot after idle
recovery fails, the target composition starts the configured command with the
same watchdog and shutdown fallback used for managed updates. The native adapter
receives that guarded starter; it has no separate unguarded command path.
Missing or nonexecutable commands and requests canceled before admission do not
arm a backstop. Once armed, the command is independent of caller cancellation,
and one owned waiter reaps it. Start failure or a normal nonzero command exit
cancels that request's backstop. A successful or signaled command retains it:
init can signal a child during committed shutdown. This
changes neither the development-only admission gate nor ordinary Stop or
failed-library-load policy, and does not establish physical stalled-upload
recovery on DE25.

`POST /v1/development/reboot` uses that same board-aware backstop on DE10: the
agent prepares the SoCFPGA watchdog reset registers, arms the 180-second
watchdog, then executes the configured reboot command. The watchdog remains the
fallback if shutdown signals the command before it can complete.

`POST /v1/kit/reboot` provides a separate lease-gated reboot route for an idle
kit (distinct from Path B recovery's `POST /v1/development/reboot`, which
remains strictly gated on a failed development stop). It requires an empty POST
body, non-hostless kit lease ownership, no active appliance-update exclusion,
and coordinator state `idle`, flushing `202 Accepted` (`{"rebooting":true}`)
before running the guarded reboot command. `targetclient.Client.RebootKit`
automatically acquires the kit lease when the kit is idle and refuses if
another session holds the lease. `POST /v1/kit/shutdown` is the same route for
`/sbin/poweroff` and answers `{"shutting_down":true}`. It arms no reboot
backstop, because the watchdog would start the kit again, and runs the command
five seconds after the answer, so the menu can say when the power may go off.
Neither board can switch off its own power: a kit that shut down stays halted until its power is
switched off and on. A host on the kit offers both to its own menu
(Settings > Power) as `POST /api/v1/kit/power` with `{"action":"restart"}` or
`{"action":"shutdown"}`. It refuses while another host holds the lease, then
stops the running game the way Stop does, so saves are written; when that stop
fails the kit keeps running. Bare-metal FesOS kits do not run SSH or the
full native agent; OS-switch reboots there use `POST /v1/boot/os`.

## FPGA product admission

Only installed described FES packages are FPGA products. Historical bare Pong,
SNES, NES and Mega Drive records do not grant launch eligibility. Existing
catalog rows, ROM caches and old saves are preserved; the host does not seed a
raw Pong product. Package persistence uses the described-core records below.

## Core package inspection and staging

`corepackage` is the shared, hardware-independent format-2/3/4/5/6 reader. It
inspects closed directories or restricted uncompressed ustar archives,
validates the closed typed manifest and payload bytes, and computes package
identity from the original manifest and payload. Unknown but well-formed ABIs
remain inspectable; hardware compatibility belongs to the native runtime.
Target validation accepts the exact DE10-Nano/Cyclone V and
DE25-Nano/Agilex 5 SCS platform/device pairs. Crossed pairs and other devices
remain invalid. Catalog import establishes archive validity; native profile,
interface and hardware admission still run before launch.
`corepackage.InspectPackage` returns the package ID and closed `Descriptor`
from the same pinned read for identity-reporting consumers such as
`core-inspect`; the smaller `Inspect` wrapper returns only the descriptor.

In `corepackage.Store`, `readOpened` verifies that an installed archive's
computed `packageIdentity` matches its content-addressed filename before
decoding the manifest. Decode failures on intact, identity-matching archives
(for example, a newer manifest field after a software downgrade) wrap
`corepackage.ErrUnsupportedManifest`. `Store.List` omits those entries so the
remaining installed cores stay usable, while `Store.ListWithUnsupported` returns
both the usable inspections and `[]UnsupportedPackage{PackageID, Reason}` for
diagnostics. `Store.Inspect` and `Store.Read` still return the wrapped
`ErrUnsupportedManifest` error, and `Store.Remove` continues to remove
unsupported archives. Damaged archives, wrong identities, bad permissions,
symlinks, and unexpected store entries keep failing closed.

`corepackage.Stage` accepts a caller-bounded archive stream and publishes only
validated `manifest.toml`, `core.rbf` and format-specific members (`rom-map.json`
for format 3 or 4, `persona.rbf` for format 5, and `appcore.elf` for format 6
when `[cpu.binary]` is declared) into a distinct sealed directory beneath an
absolute private root. Cancellation or validation failure removes
the incomplete directory, including cancellation observed after rename and
before ownership handoff. The caller owns the returned directory lifetime and
must release it with `Staged.Cleanup`, which reopens and verifies the retained
root and publication identities before removing the sealed directory.

DE25 format-6 packages (`corepackage.BuildFormat6AppCoreArchive`,
`corepackage.ResealFormat6AppCore`) pair the sealed FPGA payload with an
optional third member `appcore.elf` containing position-independent AArch64
`ET_DYN` routines declared under `[cpu]`, validated by `sources/FogCast/appcore`
(`PT_INTERP`, `DT_NEEDED`, `SHN_UNDEF`, writable-executable segments, and
non-`R_AARCH64_RELATIVE` relocations are rejected; all referenced `custom:<name>`
exports must exist in `.fes_appcore_exports`). Decoupled resealing updates
`appcore.elf` and `[cpu.binary]` digests without changing `core.rbf`, and
retained archives expose the verified ELF bytes via `Archive.AppCoreELF()` for
sandboxed execution on the target (`EL0t` Stage-1 sandbox with a 2 ms timer fuse
and 5 ms GICv3 SGI 1 force-park on bare-metal FesOS; isolated
`mister-runtime --appcore-host` `seccomp-bpf` worker on DE25 Linux). Opt-in
dynarec (`jit_bytes > 0`) enforces strict `W^X` dual-alias mapping (`jit_rw`
`RW/NX` + `jit_rx` `RO/X` mapped only into `jit_exec_slots`, which must run a
`custom:` routine) and zeroes backing pages (with `IC IALLUIS` on FesOS) on
session teardown. Custom `perf1` presenters (`scanout_role = "presenter"`,
mutually exclusive with `fes.routine.hdmi_scanout`/`hdmi_helper`) revoke guest
access to presented front slots, disable `crop_960` and composite Tenfoot
`OverlayView` frames on the host while overlays are active, and isolate
`/v1/display/frame?source=raw` (capture slot or uncomposited staging) from
`source=display` (host-owned front scanout slot). Tier B L3-coherent
FPGA↔CPU arenas (`fes.fabric.de25-coherent-arena` 1.0, SMMU StreamID `14`,
LWH2F `0x10800`, `256 KiB..2 MiB` power-of-two naturally aligned Normal-WB ISH
memory) require `custom:`/`[cpu.binary]` whenever `coherent_bytes > 0` and
expose `fes_coherent_arm_monitor32()`/`fes_coherent_wait_change32()` for
`LDAXR`+`WFE` doorbell waits without cache flushes.

Format-3 ROM staging reads one owned envelope buffer bounded by its declared
size. Package payload and map bytes borrow that immutable buffer during the
operation; receipt decoding and map validation honor the admission context.
One parsed, sealed map is reused for receipt verification and independent ROM
linking within that operation. Final private publication is revalidated, and
all framing, digest and initial-media binding checks remain required. Published
files own independent bytes after return. Restart adoption independently
validates and relinks the retained source bytes.

The target package lifecycle uses runtime protocol 2. A read-only
`inspect_package` exchange negotiates the exact ABI registry and programming
profiles before mutation. The ABI registry may include multiple versions of
one ID; each row describes one exact version and its interfaces. A package
matches the row of its exact ABI version, with two ranges. A `fes.computer`
package matches a supported row of the same or a later minor. A
`fes.mister-shell` package declaring 1.3 or later matches the runtime's shell
row of the same or a later minor (`protocol.MisterShellABIServes`), because
each port carries its own shell image and the runtime drives every minor from
1.3 up to its own. The catalog's readiness check uses the same rule. Required
interfaces are still checked against the matched row. Protocol 1 is
rejected without mutation; there is no negotiation fallback.
The strict status decoder accepts the runtime's optional `menu_display`
evidence, including a failed menu, so physical idle can still be confirmed
for appliance maintenance. A `menu_display` field it does not define is
rejected. `underflows` on that object and on a frame completion
is the runtime's per-present delta. The kit painter and the Linux menu
client accept a delta of at most one 720p scanline and refuse a larger one.
The decoder also defines the optional `menu_display.live`: the runtime's
periodic re-read of the idle display, with `enabled`, `faulted`, `quiesced`,
`displayed_sequence`, `scanout_frame`, `underflows_total` and
`recovery_abandoned`, plus a
nested `transmitter` object carrying `hot_plug`, `rx_sense`, `pll_lock` and
`vic`. `displayed_sequence` is a sample for logs and diagnostics, taken when
the check ran and so one behind the committed frame after every present; a
client does not compare it with the sequence its own present returned.
`scanout_frame` is that comparison, made by the runtime where both numbers
are read together: `"matching"`, `"mismatched"`, or `"unknown"` when no
measurement describes the frame now on the wire, which a present makes true
until the next check. It reports that comparison alone: a display that is
disabled, faulted or quiesced says so in those members, and a transmitter
fault is still scanning out the committed frame, so neither shows up here.
Only `"mismatched"` is a loss. It is optional, so a
runtime older than the verdict decodes as having said nothing, and any
string passes the shape check because a name this client does not know must
cost a probe interval rather than manufacture a loss.
`recovery_abandoned` is the runtime's verdict rather than a read: it
says this loss gets no further reactivation, so a client neither presents to
force recovery nor withdraws managed readiness over it. It is optional, so a
runtime that does not send it decodes as willing to reactivate. The ADV7513
reads succeed or fail together, so `transmitter` is one all-or-nothing object
rather than four optional members that a re-encode could split. Unlike the
sibling `underflows`, `live.underflows_total` is the absolute hardware
counter since the display was programmed, and the one-scanline per-present
cap does not apply to it. An absent `live` means the runtime measured
nothing, which is not the same as a healthy display.
The runtime and this agent must ship in the same image because decoding is
strict; capability-gated emission and tolerant decoding are not implemented.
`load_core` carries a rooted staged directory and package ID. The target retains
active and in-flight `Staged` ownership, reconciles a lost mutation reply by
observing identity plus a new generation, and retries failed cleanup only at a
safe lifecycle boundary. After staging, the adapter performs a read-only runtime
inspection and checks the exact package and descriptor before it enters the
target input replacement barrier. That barrier closes the old producer, waits
for in-flight sink writes, neutralizes the retained uinput device, and prevents
new streams or attachments until the mutation and any lost-reply observation
finish. Success or an ambiguous attempted mutation retires the old lease. A
proven pre-mutation failure reconstructs the same logical lease; failure to
pause or reconstruct it is a recovery failure and leaves input gated. Startup
adopts every still-valid publication through the same opened trusted root,
selecting only the package that exactly matches the active runtime status.
The host accepts a successful core-load reply only while it still holds the
same kit grant used for dispatch. The token match and unexpired local monotonic
deadline are checked together under the lease mutex; a retained token alone
does not authorize success. A reply received after local lease loss is a
recovery failure, even if a subsequent read observes the new active package.
The host does not replay the load or claim another grant; target expiry cleanup
still waits for the admitted operation to finish before normal Stop. A clean
idle observation confirms cleanup and retires the previous play while retaining
the launch failure. Lease renewal timing and expiry remain unchanged.
A validated explicit `reboot_required` load reply with a retained active owner
also retains the attempted package, linked ROM and initial disk sources until
a confirmed clean Stop. An identity mismatch remains ambiguous and cannot
justify deleting those sources; it does not permit adoption or a successful
activation. Failed Stop preserves the retained publications.
After an attempted activation failure, the target publishes idle only when the
runtime confirms exact operational idle and retains the structured failure in
that status. The host returns the original failure only when the observed idle
status has matching code, phase, expected, and observed evidence; any mismatch
or ambiguous transport result remains an unavailable recovery result. Confirmed
idle failure retires the old service execution, input, and media ownership.

The authenticated target route `POST /v1/development/core` accepts one bounded
`application/octet-stream` archive under the normal kit lease and update
exclusion. The host route `POST /api/v1/session/development-core` passes the
same mutation through the service and session coordinator. Rejected admission
leaves the prior media and input session intact. After confirmed activation,
the coordinator retires prior input and publishes the package ID, ABI, build
ID, active interfaces, generation, and derived gamepad capability in
`GET /api/v1/session`. Status reconstruction after a host restart attaches
input only for native games or active custom packages with `fes.gamepad` or
the exact `fes.keyboard` 1.0 interface; raw development RBF sessions remain
input-disabled. Manual input attachment uses the same predicate. The shared
gamepad-to-keyboard mapping is selected only for exact `fes.coleco` or
`fes.sms` together with that verified keyboard interface; SMS consumes only
the P1 directions and Fire1 subset described above.

The kit launcher opens a stream only for a nonempty input session that is ready
or reconnecting and is native or a capable custom development package. A
same-session reconnect keeps the stream identity and re-establishes the target
transport before accepting another source; capability, session, execution, or
generation changes close the old stream before another event can be sent.
`fogcast core-inspect PATH` validates locally without opening the FogCast
service. `fogcast core-load PATH` validates and streams an archive through the
running host-owned session and reports package/build identity or the public
failure phase. Its API origin precedence is `--api`, `FOGCAST_API`, then
`http://127.0.0.1:8787`. Inspection and upload derive from one bounded immutable
archive snapshot, and the command never opens or closes a target-owning
`Service`. It accepts success only when the returned active package has the
same package, ABI, and build identities, a positive generation, and a valid
descriptor-consistent active-interface set.

`fogcast launch <game-id>`, `fogcast status`, and `fogcast stop` use that same
running host session API rather than constructing a short-lived `Service`.
Launch is `POST /api/v1/session/launch` with `{"game_id":"..."}`; status is
`GET /api/v1/session`; stop is `POST /api/v1/session/stop`. Origin precedence
matches `core-load`. JSON output is the public host session object (`id`,
`game_id`, `state`, `execution`, `core_package`, `input`, and the other public
session fields). That replaces the earlier CLI launch `{status,content}`
cached-launch envelope. A failed request does not open a new service or repeat
the mutation. `fogcast health` and catalog commands (`scan`, `games`, `search`,
`favorite`, `unfavorite`, and `recents`) call the running host API when `--api`
is passed (or when `FOGCAST_API` is set without `--config`), without opening a
local `Service`. `scan` posts to `/api/v1/library/scan` and polls until
finished; `games`, `search`, and `recents` read `/api/v1/games` with `grouped=0`
(cursor paginated for `games` and `search`, limit 50 for `recents`); `favorite`
and `unfavorite` send `PUT`/`DELETE /api/v1/library/favorites/{id}`; `health`
reads `/api/v1/health` and exits non-zero if the target is unreachable or
unready. Without `--api` or `FOGCAST_API`, or when `--config` is passed without
`--api`, those commands open the injected local host service. Combining `--api`
with `--config` fails with `BAD_REQUEST`, and local-only commands
(`core-inspect`, `media-scan`, `facets-sync`) refuse `--api` with
`UNSUPPORTED_OPERATION`. Agent health is not session readiness. The host service
activates installed packages through the target described-package library
endpoints.

### Development media upload

`fogcast [--api ORIGIN] core-media PATH` snapshots one regular local file of
1..16384 bytes. It reads `GET /api/v1/session` from the running host and sends
the exact bytes to `POST /api/v1/session/development-media`. Like `core-load`,
API origin precedence is `--api`, `FOGCAST_API`, then `http://127.0.0.1:8787`.
The CLI never opens a target-owning service. File extensions do not select
behavior; the bytes are opaque to FogCast. No library association or durable
media record is created.

For a stream-capable core the host also accepts an explicit
`POST /api/v1/session/development-media-stream` with the same identity and
content headers. It forwards a fixed-length body through the existing target
stream transport, bounded by both `MaxMediaStreamBytes` and the active
package limit. The small-file route never selects streaming by size.

Both the small-file host POST and target `POST /v1/development/media` require a fixed
`Content-Length` in that range, `Content-Type: application/octet-stream`,
`X-FogCast-Package-ID` (the current 64-character lowercase package digest), and
`X-FogCast-Core-Generation` (the current positive decimal generation). The host
also requires `X-FogCast-Session-ID`, copied from the current host session's
`id`, and `X-FogCast-Target`, copied from its `target` name. When the session
reports `target_id`, send that exact value as `X-FogCast-Target-ID` too.
The service checks both target name and target ID under lifecycle admission
and the target lock: switching targets cannot reuse a colliding package and
target-local generation. Generation values remain uint64 throughout, including in the CLI.
Chunked, empty, oversized, truncated and excess bodies are rejected. A host
restart, package replacement or generation change requires a fresh session read.

The service reuses lifecycle admission and the session's bound target. It
checks artifact compatibility and active package identity before upload. The
target requires the existing kit lease, rejects the hostless owner, and uses
the existing update exclusion and lifecycle serialization. This operation
never claims a new lease. Admission requires an active, error-free described
`fes.simple-computer` 1.0 package with active `fes.media.blob` 1.0; raw RBFs,
inactive cores, recovery states and stale identities are refused before
dispatch. Rejected admission preserves existing input and session ownership.

`internal/misterruntime/development_media.go` rechecks runtime identity before
staging and immediately before mutation. It creates a unique private directory
(0700), writes a regular `media.bin` (0600), and sends exactly
`{"protocol":2,"operation":"load_media","path":"<absolute staged file>"}`
over the existing local socket. The file is removed when the operation returns;
cleanup failure is reported. No network caller supplies a target filesystem
path. The target keeps its lifecycle admission and operation owner for the
bounded runtime call (15 seconds to accommodate the runtime's 10-second
deadline), even if the uploading connection disappears after admission.

Success preserves package and generation, input and host session identity.
The native adapter serializes keyboard posts with media transfer. Posts wait
while media is in flight, preventing runtime `BUSY` from closing the keyboard
stream. After successful media delivery on a keyboard-capable core, it restores
the last held-key matrix cleared by the hold/reset sequence before admitting
queued input events. That cache is bound to the package and generation in the
last successful keyboard response. A different generation or package restores
neutral, including after failed replacement neutralization. A transfer failure does not attempt keyboard restoration
through a potentially poisoned transport.
There is no automatic retry or replay: an unchanged package status cannot
prove media delivery after a lost reply. The coordinator observes runtime
state after a transfer failure. A failed transport can leave reset held and
report `reboot_required`; the leased recovery path programs idle again
(`recover_idle`) and reboots the board when that LoadIdle fails or the
runtime rejects `recover_idle` as an unknown operation. If recovery fails
closed without arming a reboot, Stop returns that error instead of waiting
for a new boot id.
Stop cannot bypass a poisoned GP transport by merely quiescing it. Physical
hold/reset, byte transfer and recovery remain runtime responsibilities.

For a separately started diagnostic host on port 8797, the operator sequence
is `fogcast --api http://127.0.0.1:8797 core-load PACKAGE.fcore`, then
`fogcast --api http://127.0.0.1:8797 core-media MEDIA.rom`. Starting that host,
deploying its matching agent/runtime, and hardware validation are separate
integration operations. FES selects the runtime revision and generates the concrete assembly lock;
live compatibility is determined by protocol and operation contracts.

Focused tests cover admission, existing leases, update exclusion, lifecycle
serialization, staging permissions and exact bytes, generation changes,
cross-target package/generation collisions, keyboard events during transfer,
recovery status, Unix request shape and no replay. The end-to-end test runs
CLI → real host API/service → real target client/lease/HTTP/controller → native
adapter and Unix socket, with only the hardware daemon simulated. This is
host-only evidence, not Coleco hardware acceptance.

### Session live media (ZX81 change-tape)

Mid-session tape arming does not hold reset. On an active `fes.computer`
generation that reports `fes.media.zx81-tape`, `change-tape` inserts the `.p`
into unit 0 and `eject-tape` ejects that unit. An active `fes.simple-computer`
generation with `fes.media.blob` still uses `replace_live_media` /
`clear_media`. Live-media capability is that active tape interface or the
legacy blob interface. A host transition-guard rejection reports no change
because it occurs before dispatch. The captured session and package binding
remain unchanged; the host never replays an issued media mutation.
The host session projection keeps those active
interfaces and media units, so the tape picker and `change-tape` form a
binding for either generation. On a menu-display kit, both that tape unit
and a legacy blob session offer the media selector only
when the running package reports `fes.video.session-display` 1.0 with
`fes.memory.hps-ddr` 1.0, or a `fes.computer` session reports that display
interface with both `fes.fabric.de25-scanout` 1.3 and
`fes.fabric.video.display-plane` 1.0. When the selected ZX81-socket package
cannot open the selector, the hardware projection offers another installed
package of the same core on the same target that declares the rear ZX81 socket, the session
display, HPS DDR and a ZX81 tape unit, and takes the same `machine-rom`
firmware (id, role and size); no core id is named.
Opening the play menu posts `visible: true`, the runtime makes menu
presentation available, and `BindSession` authorizes the launcher frames.
The menu's **Change disk** or **Change tape** row opens **Change media** over the running
machine, with transparent pixels outside the opaque picker. The launch room
is not drawn behind it. The picker offers insert and eject for the observed
unit-0 format: ZX81 `.p`, Spectrum `.tap`, Apple II `.dsk`/`.do`, C64 `.d64`
or Atari ST `.st`. Spectrum `.z80`, `.sna` and `.szx` appear only when the
active package reports `fes.media.spectrum-snapshot` 1.0, and TR-DOS `.trd` and
`.scl` and +3 `.dsk` only while a unit-1 `fes.media.spectrum-disk` is active
(without it, a `.dsk` is an Apple II disk); the host refuses a disk written
for the other drive. The runtime
reports the matching optional snapshot metadata as active; model-specific
snapshot checks remain in the host converter. It applies the active
interface and reported size limits before import; the host and runtime
validate the object again. ZX81 also
shows the existing starter-tape shelf only when its game entry's package
reads ZX81 `.p` programs; saved programs remain scoped to that game. Files come from the launcher machine
(home, mounted media and accessible library roots); saved FogCast host drives are browsed through drive-relative storage APIs. Import, insert and eject retain the session captured when
the selector opened. Session-display admission checks the captured generation,
observed memory and display interfaces, and a supported observed unit 0 for disk
or Spectrum media. The host, target agent and runtime adapter share that
admission predicate; the native runtime already admits the observed display
interface independently of media type. Insert and eject use a bounded
450-second transport without the normal polling timeout and are never replayed
after a lost response. Starter import uses the ordinary bounded HTTP client:
it copies at most 16 KiB of embedded host bytes into the host media store,
without fetching the attribution URL or contacting the FPGA. Only the later
insert needs the physical-operation budget.
Successful insert/eject returns directly to play; Back at the picker roots
returns to the play menu.
A failed display return retains the binding and Back retries that return.
Back posts `visible: false`, which quiesces the plane and restores the
machine's HDMI pixels. Library play is
native, and `change-tape` accepts that execution. Both paths are distinct from
launch-time `POST /api/v1/session/development-media` (`load_media`). See the FES lock
[ZX81 tape media](../../../docs/zx81-tape-media.md).

### Cartridge swap

Creating a title with `media_role: "cartridge"` and an imported media digest
binds that exact-size binary to the package's named cartridge ROM in the same
catalog transaction as the title. Format-4 titles still need their separately
selected BIOS; cartridge ROMs are not live media units.

On a `fes.application` machine whose cartridge is linked into its bitstream,
the play menu's **Change cartridge** row opens **Change media** as a cartridge
picker. The cartridge is the
single format-3 `rom_link` whose role is `cartridge`, or the second format-4
`rom_links` source whose role is `cartridge` after the linked BIOS. A swap
replaces only that cartridge source. On a machine with keypad ports Select
stays the machine's keypad `*` while the machine owns input; when a picker has
focus, Select confirms its focused row and is not forwarded to the machine. The
picker admits `.col`, `.rom` or `.bin` files of exactly the running cartridge's
size, with no eject or live insert. Choosing one imports it and posts
`POST /api/v1/session/cartridge {media_id, name}` with the captured session and
package-generation binding. The host relaunches the same title on the same kit
with that cartridge for this one launch. The title's own cartridge binding is
unchanged, so its next ordinary launch uses its own cartridge again. The reply
is the new generation; it retires the old plane and its focus, the picker closes,
and play continues on the new load. The host separately revalidates the saved
package, firmware and cartridge snapshot, then checks the load against the
explicit replacement ID; the temporary choice does not weaken those checks.
No core in this repository links a cartridge today; our removed ColecoVision
core did.

The target publishes the activated descriptor's `core.id` in cached
`/v1/status`; host polling keeps that identity with the matching package
generation and can restore it from the saved launch record when an older target
omits it.

Operator/diagnostics CLI:

```text
fogcast --api http://127.0.0.1:8787 --json change-tape MEDIA_ID_OR_.p_PATH
fogcast --api http://127.0.0.1:8787 --json eject-tape
```

`change-tape` arms a household core-media object into the active session. A
`.p` / `.P` path is imported through `POST /api/v1/core-media` first; a 64-hex
media id uses the already stored object. Admission requires 1..16384 bytes and
a `.p` / `.P` name. The host call is `POST /api/v1/session/live-media` with JSON
`{"media_id","name"}` and the same session/package/generation/target binding
headers as development media. The displayed filename is scoped to that launch
flight as well as its target, package and generation, so a relaunch that reuses
a package generation starts without the previous flight's name. `eject-tape` posts
`POST /api/v1/session/live-media/clear` so the next empty `LOAD ""` is `0/0`.
The CLI reads the session with a 30-second client. `change-tape` and
`eject-tape` post through the mutation client, which does not impose that
timeout, so an insert can finish inside the host's 150-second budget. A lost
response is not replayed.
The target agent uses `POST /v1/development/live-media` and
`POST /v1/development/clear-media`. A confirmed loader rejection during eject
maps to retryable `BUSY` with `no_change:true`. Numeric GP rejections during
insert are treated as uncertain because `MediaBegin` may have succeeded and
cleared readiness before a later data or commit rejection. An ambiguous or
unstable GP handshake after eject dispatch maps to retryable `BUSY` without
`no_change`, because the core may already have ejected the medium. A hard MMIO
failure or an invalid clear acknowledgement stays `MISTER_UNAVAILABLE`, even
when the runtime phase is `input`. The host retries phase-`input` busy and
does not relabel that hard failure as loader contention. Unavailable eject
does not replace the active session. The host does not inject BASIC `LOAD ""`
keys; the user types that on the ZX81 keyboard after the tape is armed. Sofa
tenfoot Load-tape chrome (Y / north while the session is active and live-media
capable) opens a local `.p` picker, imports via `POST /api/v1/core-media` when
needed, then arms with `POST /api/v1/session/live-media`. The same overlay can
eject through `POST /api/v1/session/live-media/clear`. It retries loader `BUSY`
and leaves the session active when eject reports unavailable.

Every browsed folder keeps its parent action and offers Eject and Type a path,
including folders without matching media. Directories remain visible; files
are listed only when their extension and size match the active unit. Local
mount roots are added only when they exist on the launcher device. FogCast host
drives are browsed through the host storage API, so host-only paths are never
treated as kit paths.

### Removable disks (fes.computer media units)

A `fes.computer` package projects media role `disk`
(`protocol.DeclaredCoreMediaCapabilities`) on transport
`fes-computer-media-unit-v1`, unit 0. `fes.media.apple2-floppy` 1.0 is format
`apple2-dos-order`, exactly 143,360 bytes, names `.dsk`/`.do`.
`fes.media.c64-disk` 1.0 is format `c64-d64`, exactly 174,848 bytes, name
`.d64`. When the package also declares `fes.media.c64-disk-write`, a library
launch carries the D64 with the ROM, bound to the same game as the
`fes.machine.model` setting. The unit stays empty when no disk is selected.
`fes.media.c64-tape` adds unit 1, role `cassette`, format `c64-tap`. Validate
the C64 header and pulse stream before changing the drive. The unit identity
distinguishes it from a Spectrum TAP, which follows the PZX conversion path.

`fes.media.atari-st-floppy` 1.0 is format `atari-st-floppy`, exactly
737,280 bytes, name `.st`; the required geometry extension admits the bounded
layouts described under [raw floppy geometry](#atari-st-raw-floppy-geometry).
`fes.media.pcxt-floppy` 1.0 requires `fes.computer` 1.1 and exposes a read-only
360 KiB raw PC/XT image as `pcxt-floppy`, with `.img` and `.ima` names. Its
live insert and eject use the same generation-bound unit-0 path and leave the
running session active. The interface does not itself provide a bootable PC/XT
package or establish hardware acceptance. `fes.media.spectrum-tape` 2.0 is role `cassette`, format
`spectrum-tape`, names `.tzx`, `.tap`, `.pzx` and `.csw` up to 32 MiB, on the
same unit 0. The library keeps the image as imported; at insertion
`spectrumtapes` converts it to the unit's 10..16,777,216-byte PZX
stream, which plays as libspectrum 1.5 (Fuse 1.6.0) plays the original. A
package that declares `fes.media.spectrum-snapshot` 1.0 (with `-128` and
`-plus3` 1.0 for 128K and +2A/+3 snapshots) also lists `.z80`, `.sna` and
`.szx`; a live insert's tape or snapshot name says which it is. Library media
and inserts by digest have no name. TZX, PZX and CSW signatures keep those
images on the tape path before snapshot probing; TAP has no signature, so the
host takes a valid snapshot as one unless every TAP block also passes the ROM
loader's checksum. Any `ZXST` signature routes through snapshot conversion
even when invalid so its snapshot error is preserved. The host converts a
snapshot by `spectrumsnapshots` to the core's restore stream and
refuses a snapshot of a machine the package does not run. A shell
declares one unit-0 medium. A Spectrum shell that also declares
`fes.media.spectrum-disk` 1.0 and the optional `fes.media.spectrum-disk-trdos`
1.0 (the Pentagon's Beta 128) has role `disk`, format `spectrum-disk-trdos`,
names `.trd` and `.scl` up to 1 MiB, on unit 1 beside the cassette; with
`fes.media.spectrum-disk-plus3` 1.0 (the +3's uPD765A), format
`spectrum-disk-plus3` names `.dsk` up to 1 MiB. `fes.spectrum` declares both,
and its model decides which drive the machine has. `spectrumdisks`
converts the disk at insertion to the unit's raw track image, built as Fuse
1.6.0's `disk.c` builds the disk, and refuses one for the other drive. A
launch sets the image's boot flag, so the core resets and boots it (into
TR-DOS, or through the +3 menu's Loader), and gives a TR-DOS disk without a
`boot` program Fuse's autoload loader; a live insert does neither. A live
`.dsk` goes to the Spectrum disk when the active package has one. Library selection
(`PUT …/core-entries/{game_id}/media` with `media_role:"disk"`, catalog schema
13) validates the size and source offline. Writable ST initial disks are
restored and inserted before CPU release; other home computers program the
package and then insert their selected medium into unit 0. A failed insertion
is a failed launch and follows existing library-slot Stop/recovery. A `fes.computer` package projects media slots keyed by `(unit, role)`
(`protocol.MediaSlot` and `protocol.DeclaredMediaSlots`, derived from
`protocol.DeclaredCoreMediaCapabilities`). PC floppy support (`fes.media.pc-floppy`
1.0) declares two explicit `floppy` slots, unit 1 (A:) and unit 2 (B:). With
`fes.media.pc-floppy-adf` 1.0 beside it (DE25 only) the same two slots are an
Amiga's DF0: and DF1:, and both take an ADF of exactly 901,120 bytes and no PC
disk: selection, launch, live insertion and their messages all follow the
declaration. Since either drive reads any ADF, one disk cannot be writable in both.
The optional `fes.media.pc-floppy-tracks` 1.0 admits a second size, an image of
raw tracks, which `amigatracks` makes from an `.ipf` during import.
`POST /api/v1/session/live-media` requires `{"unit": <n>, "media_id": "<sha256>", "name": "..."}`
and `POST /api/v1/session/live-media/clear` requires `{"unit": <n>}`. Unit
dispatch is driven solely by the runtime's observed interface for that unit (or
legacy unit 0 `fes.media.blob`); extension-based cross-unit routing and the
fixed eject order are removed, so file extensions only select the admitted
format or converter within the addressed unit's interface. `live-media/clear`
ejects that explicit unit (including Spectrum disk unit 1 and pc386 floppies
A:/B:), and refuses fixed ATA hard disks (unit 0) with `no_change:true`. The
CLI `fogcast eject-disk` targets unit 1 on a Spectrum with a disk drive and
unit 0 on single-disk home computers.
`sessionCoordinator` tracks confirmed live media filenames per unit so
inserting or ejecting unit 1 does not overwrite or clear unit 0's `media_name`.

The CLI equivalents are `fogcast change-disk MEDIA_ID_OR_DISK_PATH` and
`fogcast eject-disk` for a disk, and `fogcast change-cassette` and
`fogcast eject-cassette` for a Spectrum tape. `fogcast change-disk` also
inserts a Spectrum `.trd`, `.scl` or `.dsk` image of up to 1 MiB into the
unit-1 disk, which the host converts for the package's drive. A stored
media ID is named `disk.dsk`, `disk.d64`, `disk.st` or `disk.img` from the active unit,
so the host checks the declared disk size or discrete ST geometry against that generation;
on a Spectrum it is `disk.dsk` for a +3 drive and `disk.trd` for a TR-DOS drive. A path is imported
through `POST /api/v1/core-media` and keeps its basename.

`fogcast/media_units.go` binds each request to the package, generation, target
and unit (`protocol.MediaUnitBinding`) and admits only the observed unit's
limits from `core_package.media_units`. `targetclient/media_units.go` streams
the exact bytes to authenticated target `POST /v1/development/insert-media`
(fixed `Content-Length`, `application/octet-stream`) or
`POST /v1/development/eject-media`, with the package/generation/target headers
plus `X-FogCast-Media-Unit`, under the existing kit lease and update
exclusion. `internal/agent/media_units.go` rechecks the binding, and
`internal/misterruntime/computer.go` stages the bytes in a private 0700
directory (0600 file), rechecks identity immediately before the single
`insert_media` call (bounded to 135 s), requires the unit to report `ready`
(`empty` after `eject_media`), removes the staging, and never replays a lost
reply. The runtime never holds reset for these transfers and ejects the unit
once on failure; the agent then republishes the live unit state from a fresh
status read instead of replacing the session. Keyboard posts do not wait
behind a disk transfer.
ABI 1.1 retains visibility of active media units that use earlier interface
versions; the ATA unit alone requires the 1.1 identity capability.

A shell pairing `fes.media.atari-st-floppy-write` 1.0 with the Atari ST base
interface supports writable disk RAM and versioned snapshots. Library launch
uses explicit game/base-image identity in the initial ROM envelope or target
`POST /v1/library/media/insert`; development `insert-media` and `change-disk`
remain volatile. Imported catalog blobs remain immutable. Durable records live
under the runtime's `/media/fat/fogcast/core-data/media` root, within the existing
appliance data bind. This storage survives firmware/video package changes and
is isolated by core ID, game ID, unit and immutable base digest.

The target library insert route has the existing package/generation/target/unit
headers plus `X-FogCast-Media-Game` and `X-FogCast-Media-Base`; it requires one
exact admitted raw-ST octet stream, with non-720 KiB geometry requiring the
active extension. `POST /v1/library/media/save` has the unit
binding and an empty body. Both retain the existing kit lease and update
exclusion. The agent chooses the storage root; callers never send target paths.
Live status exposes optional unit `persistence` with `mode:"persistent"`,
`game_id`, `base_media_id`, and `revision` (`absent` before the first publication
or the full-record SHA-256). A unit may also report `saveable:false` when it has
a durable binding but does not support an explicit in-session checkpoint;
callers must preserve the binding identity while refusing the Save operation.
Writable Atari ST packages use persistent mode only while a disk binding exists.
A saved record can also be reached when its package is not loaded. `POST
/v1/library/media/record` takes `{core_id, game_id, base_media_id, unit}` and
returns `{state, revision, bytes, changed}` with state `absent`, `present` or
`corrupt`. `changed` is true when a present record's image differs from the
imported disk; a disk saved at Stop without a write is present and unchanged. `POST /v1/library/media/records` takes up to 256 identities as
`{records:[...]}` and answers them in order. `POST
/v1/library/media/record/export` adds `expected_revision` and returns the
saved disk image as an octet stream. `POST /v1/library/media/record/discard`
takes the same body, needs the kit lease, and removes the record so the next
launch reads the imported disk again; the runtime refuses it while a core is
running. A discard may borrow the caller's kit lease, but retains it after a
`BUSY` response because another concurrent discard may still be using that
shared grant. Inspect and export change nothing and need no lease. They use the
coordinator's read-only hold rather than the launch/stop transition slot: reads
serialize briefly against one another to respect `libmister-runtime`'s `busy_`
guard, yield immediately with `BUSY` whenever a transition is active or waiting,
and transitions reserve admission first and wait up to 2 s (bounded by caller
context) for any single in-flight read to finish so shelf polling does not
reject a concurrent Stop or Launch with `BUSY`.

The `fes.computer` 1.1 pc386 `fes.media.ata-disk` unit is a fixed unit with
65,536-byte chunks and always reports `saveable:false`: 1..128 MiB in DDR on
DE10, or 1..2048 MiB (2 GiB) on DE25 cores that also declare
`fes.fabric.de25-ata-paged` 1.0, or up to 128 GiB less one sector with
`fes.fabric.de25-ata-paged-large` 1.0 beside it (served on demand over an 8 KiB shared window
region, with optional BIOS CMOS `39h` LBA/LARGE/RECHS translation carried in
`DiskGeometry.Translation` and `X-FogCast-Disk-Geometry`). Its package
remains persistent when the unit is empty, and a loaded disk keeps its
game/base/revision binding in status. FogCast validates that binding and gives
Stop the persistent-data deadline, while keeping the unit outside the Atari ST
in-session Save and insert/eject paths; libmister-runtime checkpoints its dirty
chunks during Stop or fault cleanup. ST parts/ROM composition does not change its
binding identity or weaken composition validation.

The host routes `POST /api/v1/session/disk/insert` and `…/disk/save` retain the
captured session ID and package/generation/target/unit binding. Insert takes
JSON `{game_id,base_media_id}`, with an optional `media_name` for the drive's
label, and verifies the selected library entry and base;
Save has an empty body. Successful active-session responses for disk, live-media,
display and input operations retain the coordinator's execution classification,
as does session status, even when the target reports a recognized library
package as a development load. CLI `insert-library-disk GAME_ID BASE_MEDIA_ID`
restores that explicit library disk into the running ST, and `save-disk` publishes a
checkpoint. `eject-disk`, Stop and replacement automatically save a bound disk.
Failure keeps the disk/session binding available for recovery; a lost mutation
reply is never replayed. One explicit Save may retry a retained `SAVE_FAILED`
in phase `save` only for the same active package/generation/target, with no
recovery state and the same ready, writable persistent ST game/base binding.
A confirmed successful checkpoint publishes a valid revision digest and clears
that retained error. Other errors and insert/eject/input retain their strict admission guards;
there is no automatic Save replay. There is no durable binding inferred from
filenames or raw development loads. Close files before a checkpoint/Stop: sector-atomic
writes do not make an application's multi-sector FAT update atomic.

Save-backed Eject/Stop own 135-second target operation budgets and 150-second
HTTP envelopes. Explicit Stop selects its HTTP save deadline from completed
session responses without a preflight poll; discovery Stop reuses its admission
Status observation. Replacing an already bound disk allows 405 seconds locally and
450 seconds on the host, including a possible third capture that confirms an
ambiguous failure retained the original image. Ordinary unbound operation
budgets remain in force. These calls never replay a destructive command.

`mister-runtime` answers every input request with its full status, up to 12 KB
for a computer core. The agent checks and decodes a status or input reply only
if its bytes differ from the last one it decoded. Every request still checks
the package and generation in its reply.

A confirmed input Busy rejection retains only the latest absolute mouse button
state for zero-motion reconciliation, bounded to 450 seconds and the same
generation. Unbind, source closure or an ambiguous transport failure cancels
it; relative motion is discarded. Once no core runs, or another one does, the
runtime answers `invalid_request` instead of Busy. The agent then counts that
core's mouse as released, so an unconfirmed report cannot keep lease cleanup
from finishing.
A bound-disk input fault captures and publishes before idle retirement; if that
fails, the runtime retains RAM and ownership in recovery instead of replacing
it with idle firmware.

## Other modes

Host-emulator execution, remote input, capture, and host-to-target media are
existing optional modes. They share the host session UI but do not replace or
precede the direct FPGA launch path. Local session preview on Linux uses the
configured absolute V4L2 device path and the installed FFmpeg command to
produce H.264 frames for the existing MJPEG preview endpoint. macOS keeps its
native AVFoundation capture adapter; other platforms report capture as
unavailable.

A kit-only host runs `fogcast-api` with `--launcher-config` and does not open
the SDL sofa window. Pass `--headless` so that process does not compose local
capture or the MJPEG preview pipeline; kit catalog, attract, session, and
input stay on the launcher listener. A kit without a sofa host boots the same
FogCast service on the existing config and catalog paths.
The supervised kit host scans its configured library roots. An empty library says `No games in
this library yet.` A content root that cannot be found, with no saved rows,
says `The game files for this library can't be found.` Saved rows whose files
are offline say `Offline, showing your saved list`. An unfiltered
`GET /api/v1/games` includes that sentence as `notice`. Folder-watch still polls
configured library roots every thirty seconds, but it only re-opens a source when size or
mtime changed. Unchanged rows bump `seen_generation` and do not rebuild the
search index. A long scan waits a full interval before the next poll, so the
watcher cannot run back-to-back.

`platform` on `GET /api/v1/games` and `GET /api/v1/games/window` may be given
more than once and keeps the games of any system named.

The `core_ids` catalog filter resolves installed entries through their
`core_entries` identities. Recents and continue apply it to play-history
candidates and grouped editions before selecting a representative; recents
also applies it before the page limit. Scanned folder games have no core
entry, so a `core_system` beside `core_id` (`core_systems` in a room's
`library.window`) also keeps the games of those systems: Home's Computers,
Consoles and Handhelds filters send the systems their cores play. Arcade
sends none; its games go by the core their MRA names.

Each library row carries two grouping keys (catalog schema 30). `group_key`
is per system: the regions and revisions of one release. `game_key` spans
systems: the title with bracketed tags removed, case and accents folded, a
trailing `, The` moved to the front and punctuation dropped, so Elite on the
Spectrum and Elite on the C64 share one key. A row whose title leaves no key
gets one unique to it. Year is not part of the key, because metadata fills
year after the scan and the grouping would move under the player.

A system may have games folders in several places, such as the card and a
network share, and they are one library. Of a group's releases one that can
start comes before any that can't (its share or drive is off, or the file is
gone), then the preferred region, a clean dump and the latest revision decide,
and of two copies of one release the one on the kit comes before the one on a
share (`catalog/place.go`), so a game kept in both places is listed once.

A favourite on a network share is also copied to the card, so it starts at
card speed and while the share is off (`fogcast/favorite_copies.go`). The copy
is not a second game: the catalog row stays the share's, with its saves and
history, and the host reads the copy in its place. A copy is
`/media/fat/games/.favorites/<game id>/` with every file the game needs (a
cue sheet's tracks, an arcade game's ZIPs), kept at the paths they have on the
share; the scan skips the folder. The `local_copies` table (schema 34) records
the name, size and time of every file each copy was made from, so a changed
file on the share makes the copy stale: the game starts from the share until
it is copied again. A scan finds a change to the game's own file at once; the
other files are looked at when the copies are checked. Copies are made one at
a time in the background, after a favourite changes, after each scan and every
five minutes for those that failed, and leave 1 GiB free on the card, so that
a software update still has room for its download and its copy of the catalog.
A game that doesn't fit reports `no_space` and keeps starting from the share.
Taking the favourite off removes the copy;
nothing on a share is ever changed. `GET` and `PUT {"enabled": bool}
/api/v1/library/favorite-copies` read and set whether copies are made (on by
default, Settings › Storage › Copy favourites); off keeps the copies there
are. A single game's row carries `favorite_copy` (`ready`, `copying` with
`favorite_copy_percent`, `waiting`, `no_space` or `failed`). A host that
can't open network shares, FesOS included, answers 501.

`grouped=game` on `GET /api/v1/games` and `GET /api/v1/games/window` returns
one row per `game_key` (with `game_key` set; `variant_count` counts every file
of the game). `GET /api/v1/library/releases?game_key=` lists that game's
releases: the preferred variant of each `group_key`, ordered by system, bare
machine core entries left out. It is a paired library read like
`GET /api/v1/games`. FPGA titles keep `system` `fpga` and carry `core_id`;
the kit maps that core to its catalog `system` when it lists where a game can
run.

Local game IDs combine the system, a title slug capped at 48 ASCII characters,
and a digest of the source identity. A separator at the truncation boundary is
removed so the appended digest keeps the ID valid; existing valid IDs are
unchanged.

`DELETE /api/v1/library/core-entries/{game_id}` removes one core title and
clears its recents, favorite, collection memberships and edition choices while
retaining core data, media bytes, and saved-tape names and timestamps. Recreating
the same local title and core restores its saved tapes. An explicit refresh can
reimport a remote title with the same ID; its package, media and ROM selections
must then be made again.

Removal never stops a running core. Each configured enabled kit must respond
idle or positively identify a different active title; an unavailable kit gives
503, while the matching title, an unidentified session or recovery gives 409. Connect the kits
or stop play / finish recovery before retrying. Checks and lifecycle admission
cover this host's configured targets; exclusion across separate hosts with
different target configurations is not established. A cleanup failure can hide
the title before reporting an error, and the same ID can be retried. The CLI
exposes `fogcast core-remove GAME_ID`; tenfoot Details asks for confirmation
bound to the title shown. A response cannot close another title's Details.

`DELETE /api/v1/games/{id}` deletes a scanned game (a raw or ZIP file in a
configured library folder) on a kit host only; a desktop host's folders belong
to the person's computer or share, and it answers 400. Under lifecycle
admission and the root's scan lease it rechecks that the file is still the
regular file the last scan recorded (size and modification time; otherwise
409, rescan first), deletes it, then its catalog row, recents, favorite,
collection memberships and edition choices. A cue or gdi sheet takes the
companion files it names with it, unless another sheet anywhere in that
library folder names one of them (400). A game that a kit is playing gives 409
as for titles. A file that is already gone only loses its row. An id with no
game left answers 200 after clearing any user state still held for it, so a
removal whose user-state commit failed finishes on retry. Tenfoot on the kit offers this
from Details for a game without a package (paired launchers do not), with a
confirmation that says the file is deleted. On a kit, `/media/fat/games` is
FESDATA3's game tree; if FESDATA3 later falls back to FAT, the FAT copy the
one-time migration left can bring a deleted file back.

The kit reconnects with the existing `launcher.json` API URL on that launcher
listener. See [the host connection contract](launcher-host.md).

The launcher listener serves one or more paired kits. `launcher-host.json`
holds either the single-kit `token`/`target_id` pair or a `pairings` list of
them (the single pair, when present, counts as the first pairing). Each
request's bearer is matched in constant time against every pairing token,
and `X-FogCast-Target-ID` must be that token's kit. A bearer identifies
exactly one kit: startup refuses a configuration in which one token is
paired with more than one `target_id` (the error names the fix, mint a
per-kit bearer), so multi-kit use requires a separate bearer per kit. A
launcher bearer must also differ from the host-to-agent token of every
target in `config.toml`, enabled or not, not only the selected one. The
single-kit form (one top-level token for one target) is unchanged.

Each enabled paired kit has its own foreground session, input binding, media
handle, and scoped `POST /api/v1/session/stop`. Kit-menu launches replace only
that kit's play; its launcher input stream claims that kit's per-target input
bridge. Scoped Stop does not move the host foreground, and unscoped
Stop continues to use the active target, then the selected target. Paired
session and status reads are target-scoped.
On the paired listener, health, `rom_cached`, and `/api/v1/library/cache`
describe the authenticated requesting kit. Paired health probes that kit
without foreground lifecycle admission, so another kit's launch does not
stall its menu poll. The host listener keeps selected-target health and cache
semantics. Cache snapshots are isolated per target.

The launcher allowlist also admits `GET /api/v1/games/{id}` for strict game
IDs so uncached room selections can load their detail row. Setup-room Add game
admits `POST /api/v1/library/core-entries` for one installed package and title.
The listener forwards that body unchanged and pins the session target to the
requesting kit so compatibility uses that kit. Other methods on that collection
stay denied. For named ROM selection it admits
`GET /api/v1/library/core-entries/{game_id}`,
`GET /api/v1/library/core-entries/{game_id}/rom?rom_id={rom_id}`, and
`PUT /api/v1/library/core-entries/{game_id}/rom` for a strict game ID. It admits
`DELETE /api/v1/library/core-entries/{game_id}` for the same strict ID after
the paired-target checks; the host checks each configured enabled kit before
removing the title.
It also
admits `PUT /api/v1/library/core-entries/{game_id}/expansion` for the existing
single-entry expansion selection. Selection bodies are forwarded unchanged
after paired-target checks; none of these writes replaces the foreground
target. Slot writes, presentation edits, other library PUTs and settings stay denied.
It does not expose full `/api/v1/library/settings`, which contains host
filesystem roots. Tenfoot uses `GET /api/v1/launcher/kit-lease` for an authenticated,
target-ID-scoped status projection. It returns only that enabled kit's lease
state, owner, purpose, generation, expiry, reachability, and readiness.
Paired-kit lease and launch guards use this projection; selected-target host
health remains available for host-mode clients. If the projection is
unavailable, the paired kit's lease is unknown and input fails closed. The
endpoint exposes no host paths. On the paired listener the settings overlay
does not request host settings. It leaves the host rows out, and local
preferences still apply.

## Native 10-foot launcher

[Core options](../../../docs/core-options.md) enter Tenfoot as a snapshot
of available targets from the backend. The shared `coreoptions` package
owns the ordered schema and sparse core, disk and game selection rules.
The launcher edits choice IDs in its preference store. Hardware bindings
remain in the native machine and MiSTer drivers.

The embedded **Sinclair workbench** (`example.hardware`) reads host-owned hardware
setups through `GET /api/v1/library/hardware`. Its title, missing-setup notices
and setup action follow the selected machine.
The setup action lists installed packages for that model. A failed package
inspection is skipped with a notice while
usable sibling packages remain selectable; inventory and connection failures
still fail the refresh. Optional rear-socket bus 1.0 and
2.0 are supported; expansion readiness uses the same exact-package/version
admission as library selection and launch. The projection validates each
expansion against its exact installed shell, and includes ordinary session
status separately. The empty expansion shelf and import action follow the
selected package's socket support; a package without a socket shows expansions
as unavailable. `expansion_selection` on that response says whether this
listener accepts the single-entry next-start PUT. Fit/remove use the existing
compare-and-swap expansion selection API, including from a paired kit when
the flag is true. An older paired host omits the flag and the kit stays
inspect-only. Catalogue schema 14 adds optional household expansion labels
and descriptions; these never influence admission. The session receipt's
composition identifies running hardware independently of the saved setup.
Static base/persona receipts survive the launcher projection: their identity
is recomputed and bound to the active package, independently of the saved
next-start selection. Mixed, missing or mismatched receipts remain unknown. Bound Stop checks
the active package under the existing service lifecycle admission before
coordinator input/media cleanup, and holds that admission through physical
Stop. A rejected changed-session action triggers a refresh; a subsequent
explicit Stop uses the refreshed identity. Returning to a reused room calls
its resume hook immediately, retaining navigation focus while refreshing the
host snapshot. Failed saves and lost Stop responses retain their existing
retry behavior. It draws in the retro look on stdlib retro's integer grid
(`destination_panel = "none"`, its own FES header and A Choose / B Back
legend). Before its first full picture, the workbench prewarms its standard
description wrapping and dry-runs its upper half once, so the first presented
upper half measures no text.
See [hardware rooms](../../../docs/hardware-rooms.md) for the complete scope.

When an entry has no selected expansion and its package lacks session display,
the hardware projection may offer another installed ZX81 package only when it
targets the same board, supports the rear socket and live media, and declares
session display plus HPS DDR. Start compares the entry's old package before
saving that package selection and then uses the ordinary launch path. Package,
firmware, media and persistence checks remain on the host; an exact-package
expansion keeps the existing package selected.

Paired package selection scopes compatibility and persistence checks to the kit
making the request, even while another kit remains foreground. If the selection
reply is ambiguous, Tenfoot reads the saved entry: the requested package
confirms the selection, the old package keeps retry available, and a different
package reports a conflict without overwriting it.

ZX81-family expansions and cassettes are set up in `example.hardware`, opened
from the system view.

The **system view** (`example.core`, `widgets.core_screen`) is what Home's
SYSTEMS wall opens for every family, ColecoVision included (its cartridges
are its games). A core with no
presentation gets the same view: the view adds it as a bare row
(`systems.add_bare`), named by `room.core_name`. It draws in the theme's tokens and faces on
stdlib retro's whole-pixel grid. The header names the family; its model row
lists the family's models and then other installed cores of a `system` the
family's models play from other families, ports after native cores. A model that is
not FES's own is tagged with the project it comes from. The machine card on
the left has the mark, label, a badge naming that project (FES, MiSTer,
JTCORES; `corecatalog.OriginName` reads it from the entry's `source`), the readiness word and at most five facts, with
its buttons at the foot: Turn on for a computer, Set up or Games folders for a
model with no games, Return to play and Stop while it runs. A game starts from
its row, so the card has no button for it. The right column has the games for
the selected model. While a machine with removable media runs, **In the drive
now** stands over them, whichever row has the cursor. Each model launches
its own library entries. The view reads every model's machine entry
once (`library.query` with `core_entry_kind = "machine"`) and lists it first
as the computer on its own. The model's titles come from `library.window`
(`core_entry_kind = "title"`, `editions = true`, title order; a model that
starts folder games adds `core_systems`, so the entries set up for it and its
folder games are one list), 50 rows a window, read as the list scrolls; at most six windows are kept, around the
focus. The count is the window's total, so a model with any number of titles
lists and counts all of them. X jumps the list to the next letter that has
titles, from the window's `letter_offsets`. A search (the field over a list
longer than the screen, or Search games in the Y menu) reads the same windows
with `q`, so it covers every title, not only the rows read. While its results
show, the room holds `room.modal`, so B clears the search, except over a
running game. `stdlib/search_keys.lua` holds the on-screen keys' layout and
edits for Home and this view. The list reopens on the place
and game last chosen for the model. A row's second line is worked out
when the row is first drawn. Home opens the view with that
machine entry's `game_id`, which is not a request for a game, so the view
returns to the model and game last browsed and otherwise starts on the first
title. A tile for one model (`destination.set{model = true}`, seen by the view as
`room.initial_model`) opens on that model, whichever was browsed last. To open
on a game (a title asked for, the one last chosen, or the result under the
cursor when a search is cleared) it reads the window that holds it with
`around`, so its place in the list does not matter. Each edition of
a title is its own row and Confirm on a row launches that exact entry, or
returns to it when it is the running game; it does not start over another
running game. Confirm on the drive row uses `session.open_tape` with the
observed session. What a library entry has in its drives at the next start is
chosen in the Y menu, through `hardware.open_media` with the entry's package
and media identity. A folder game has no entry to keep a chosen disk in, so its
menu offers none. While a disk set runs,
Next disk changes to the set's next disk. A computer whose core
the host can start with nothing in its drive has **Turn on** (**Turn on with no disk** for a machine with a hard disk, which shows
**Choose a hard disk** until one is set up), with or without games in the list: the package starts alone, the
host holds its firmware (`families.host_starts`), or a BIOS folder does. It calls
`session.launch_core`, and the host makes the entry with
`Service.KitHostMachine`, which takes BIOS-folder firmware by the core's system.
A family core's models (the `fes.machine.model` option of its catalog entry,
`machine_models` in `room.core_presentations()`) are tabs beside the title, and
the room keeps the last one chosen. Turn on and a folder game start on that
model: the host makes one entry per model, named after it, with its own saves,
and saves the model on the kit. A file that needs a model (a disk, a snapshot,
a ZX80 program) gets that one whatever the tab. An entry made in setup keeps its
own model, changed in Settings › Core settings. The view's menu offers Core
settings for such a core only on an entry: a folder game has nothing to set.
An empty model offers `hardware.setup` when its core waits for the user's
firmware file, which setup is where to choose. LB/RB step the model. Y opens the view's menu: About (the
model's facts, origin, and from `catalog.snapshot` its version, licence,
source, upstream and credits), Firmware, Expansions for the ZX81 family
(`example.hardware`), Your disks for a family with a disk shelf whose drive
writes, Choose a disk or tape for the next start, and Add a disk or tape to the focused game. While the menu is open the
room calls `room.modal(true)`, so the launcher delivers Back and Y to it
(`rooms.Instance.Modal`) and they close the menu in place; Y on a
selection with nothing to confirm is offered to the room as `details` first. The
view has no launcher footer (`destination_panel = "none"`) and draws its own
button legend. It keeps the standing first-use firmware request, its
stale-query generations and its staged paint (one part rebuilt per draw), and
stores the last model per family and the last game per model.

On an FES, a core
that lacks only firmware the host supplies skips setup: **Start** calls
`session.launch_core`, and the kit host makes the package's library entry with
that firmware (`KitHostEntry`), reuses it later, and launches it.
The `hard-disk` role uses the existing ATA import and purpose-specific storage
read APIs for sector-aligned images of 1 MiB to under 128 GiB, including launcher files and
saved local/host drives. Its transfer budget covers reading and uploading the
disk; ordinary media retain their 32 MiB limit and existing timeout.
A zip picked for a floppy, disk or tape unit is unpacked by the launcher, which
imports each image in it that fits the unit and saves them as the game's set of
at most 16, the disk that starts the game first (`ui/tenfoot/disk_zip.go`). The
picker of a running machine takes a zip with one image.
`roomFooterStatus` gives the system view and the hardware room
`hardwareRoomStatus` (session, health, lease and media feedback such as Tape
armed).

When a room has no footer status of its own, the right of the bar tells what
FES does behind the menu (`ui/tenfoot/background_work.go`): four blocks that a
light runs along, and one line such as "Reading games: 412 files" or
"Downloading Amiga: 45%". In Settings it takes the place of the kit name.
Tenfoot asks the catalog jobs and then the library scan status every 1.5 s
while a menu shows, and shows only work that lasts longer than a second.
The files read are added up over the scan's folders (`scanFilesRead`): the
host counts each folder from 0, so one folder's count would fall back each
time the scan moved on to the next system.

Every press on a room runs through `pressRoomLocked` (`room_answer.go`): the
reason it leaves in the status line is shown above the footer of a room
without the destination panel, so a refusal is never only in the status line.
A Confirm on an item still being checked is held there and carried out by
`tickHeldConfirmLocked`. While the kit prepares a game (`kitHostPreparing`)
input waits and the launch box says "Getting ready".

Live media, Stop and Return to play use the captured active session. A failed
hardware refresh disables live controls until a later read succeeds. The kit
opens a supported live picker directly; for other playing setups (including
adopted sessions and externally initiated focused session-display transitions),
a host window resolves the active system's core ID in order: first
from the captured launch identity, next from the live session's
`CorePackage.CoreID` metadata (so controls open even when another host owns the
package and it is absent from the kit host's local library), and finally by
falling back to an exact-package read (`GET /api/v1/core-packages/{id}`) only
when `CorePackage.CoreID` is empty, independently of the visible library shelf.
A late package read can open controls only for the same session, target and
package generation. Active package interfaces determine which live media and
display controls are available. These host/UI paths do not rebuild or accept
core artifacts on hardware.

Rooms access this projection through optional typed `rooms.HardwareServices`
and `hostclient`, without arbitrary Lua networking. A room visited while
playing changes presentation only: it releases held computer keys, keeps the
session/lease, and opens the existing tape picker. That overlay is drawn and
hit-tested on both room and parked now-playing screens. Stop, failures and
return still use the ordinary session lifecycle. Per-room state preserves
focus and selection, not hardware configuration or running RAM.

`TestHomeCallbackWorkCeiling` holds each callback kind of the GAMES / SYSTEMS
Home (`example.home`) under ceilings of Lua instructions and recorded draw ops,
counted by the engine's test-only work meter (a context whose `Done`
gopher-lua checks once per instruction), so the guard does not depend on the
machine. Its tour covers both tabs, the header routes, pointer focus, a resize,
a resume and a reopen. The meter does not establish whether callbacks meet the
12 ms frame or 8 ms input budgets on a kit. Draw, input and lifecycle counts
are exact; `update` and asynchronous counts vary within a bound with the order
the family answers arrive in.
`TestHomeAtScale` and `TestSystemViewAtScale` hold the same callbacks under
ceilings with 150 installed cores and 5,000 titles at both kit screen sizes,
and allow at most three draws in a row over the eight-core Home's worst.

Lua room callbacks run on the launcher thread under per-callback soft budgets.
A slow update, or a slow draw that did not finish a `gfx.paint`, keeps the
previous frame and counts toward eight consecutive frame overruns. A finished
`gfx.paint` or `gfx.extend` that misses only the soft budget is presented, so
the next unchanged draw can call `gfx.reuse` and keep that frame. `gfx.extend`
appends to the presented frame, after any drawing already recorded in that
draw. A clear recorded before the extend replaces the presented clear. The
ZX81 workshop's first picture is spread over several draws: a short opening
frame, cached text metrics, then the upper and lower halves. A change to
focus, size, status or selection after the upper half paints that half again
before the lower half is appended. When artwork finishes decoding after that
picture, its replacement is prepared over two draws while the last complete
picture and its controls stay usable; a changed scene discards the staged
replacement. Eight consecutive slow paints still retire
the room. Slow input, pointer, lifecycle, and asynchronous result callbacks
count in their own group, so successful frames do not hide repeated input
overruns. Eight overruns in either group retire the
room. Each callback still has a 4x hard deadline for runaway scripts. PCall
paths restore their Lua stack after errors and return-valued callbacks also
restore it after success or soft overrun.

`cmd/fogcast-tenfoot` is a host-side 10-foot launcher with SDL3 and explicit Linux framebuffer shells (cover grid, shelf,
and list). Both input shells share **Settings › Controllers** (`tenfoot.json`
`swap-ab` presets and per-button remapping, family button glyphs, live button
highlights, and player LEDs): Linux evdev assigns the two local controller
ports (`P1..P2`, menu-only above two) and syncs sysfs LED nodes on port
attach/detach/yield while supporting step-by-step raw mapping, and desktop SDL3
tracks open `SDL_Gamepad` handles (`P1..P4`) with SDL player index/LED updates
and release-gated profile reloads (hiding raw step-by-step learning); both
expose a per-pad **Settings** (`Select+Start` / `Guide`) option in **Settings ›
Controllers** that defaults to `Select+Start` in menus on pads with no Guide
button (`SELECT+START settings` footer hints). When the evdev loop reads a mapped pad or a mouse so late that the
kernel drops events (`SYN_DROPPED`), it keeps the device open and goes on from
the keys and axes the kernel reports now (`resyncPad`); a keyboard or a pad
without a mapping is closed and found again by the next scan. The launcher is
another client of the public host API, not a second launch path:

```text
Native SDL3 UI
  -> GET /api/v1/platforms
  -> GET /api/v1/library/collections
  -> GET /api/v1/library/facets for genre and year lists
  -> GET /api/v1/games (grouped=1, availability=ready, optional collection/platform/core_ids/sort/q/genre/year/region/hide_prerelease/hide_hacks)
  -> PUT or DELETE /api/v1/library/favorites/{id} for the focused title
  -> PUT or DELETE /api/v1/library/collections/{id}/{gameId} for custom-shelf membership
  -> PUT /api/v1/library/collections/{id}?name=... and DELETE /api/v1/library/collections/{id} for custom shelves
  -> GET /api/v1/library/edition-preferences and PUT /api/v1/library/edition-preferences for household room edition choice
  -> GET /api/v1/presentation/artwork/{handle} from catalog cover handles
    and focused-title screenshot handles
  -> GET /api/v1/presentation/games/{id} for the focused title (studio,
    players, summary, screenshot_ids, video_id, year, genre, attribution)
  -> GET /api/v1/library/attract (idle video then stills; artwork via the same presentation artwork GET)
  -> GET /api/v1/library/settings and PATCH /api/v1/library/settings (idle seconds, preferred regions, selected target, full-list `libraries` with `expected_libraries_revision` CAS against `libraries_revision`, or atomic `add_library` root registration)
  -> POST /api/v1/session/launch (optional client_ts_utc / client_mono_ms JSON or X-FogCast-Client-* headers)
  -> POST /api/v1/session/development-rbf (raw octet-stream from a local path OSK)
  -> GET /api/v1/session (poll; now-playing or DIAGNOSTIC development chrome; additive flight_id)
  -> GET /api/v1/session/events?after= (poll; sofa event list; additive flight_id plus host/client clocks)
  -> POST /api/v1/debug/ui-events and GET /api/v1/debug/ui-events?after= (sofa/tenfoot focus/nav/launch/stop stamps, plus launcher-action rejection and home-room fallback; not a kit mutation)
  -> GET /api/v1/session/preview (optional MJPEG; 404/503/inactive is unavailable)
  -> POST /api/v1/session/stop (empty body releases the kit lease; optional client stamp JSON; retain_lease true keeps it; release_idle drops idle grants without stopping a surviving play; X-FogCast-Client-* headers)
  -> GET /api/v1/health (poll; kit chrome)
  -> GET /api/v1/status (503 TARGET_UNAVAILABLE treated as kit-down)
  -> GET /v1/kit/lease on the selected target address (status-only lease strip)
  -> POST /api/v1/session/input/attach and /detach (empty body; FPGA-native now-playing)
  -> POST /api/v1/session/input/event (play-session HID; fail-closed on a foreign kit lease)
  -> POST /api/v1/session/input/tap (one serialized HID key tap bound to the current input session)
  -> host session service
  -> existing FPGA launch path
```

The input tap endpoint accepts `session_id` from the current input status and
one HID keyboard press `event` only for an active session with a negotiated
`fes.keyboard.hid` 1.0 or `fes.keyboard.events` 1.0 interface. Native gamepad and legacy matrix sessions
are rejected instead of silently dropping or remapping physical keys. It
also accepts an optional `modifiers` bitmask, where bits 0..7 denote HID
usages `0xe0..0xe7`. A nonzero mask requires a non-modifier key. The target
negotiates chord support separately, applies key and modifier contributions in
one HID state, and removes only those contributions together. Unrelated
kit-local holds are retained. The key and modifiers share the tap's ownership
token; overlapping taps cannot claim the same modifier. A focus transition
retires the tap along with other held inputs. A remote disconnect retires the
remote contributions while preserving kit-local holds.
Unsupported targets fail before chord dispatch.
The host checks the selected kit's connection and lease and input attachment after
waiting for the input lock. It rejects missing, incompatible, or unknown target
observations. On an explicit tap, the host probes the bridge for target-timed
tap support, then sends one generation-bound operation. The target waits at
most 500 ms for a concurrent kit-local input operation to leave the lifecycle
fence, then observes the active generation again; cancellation, a longer
transition, a changed lease or generation, or a focus handoff during that wait
rejects the tap without a press: the bridge replies with
`InputFlagReceiptRefused`, keeps the input stream open, and the host returns
HTTP 409 `INPUT_REFUSED`. An admitted bridge follows the target execution
lease lifetime, so revocation cancels a pending tap even before ownership
cleanup has drained the CONNECT request. Ordinary stream disconnects do not
end that lease. The target
applies the press and release 60 ms apart using its local
clock; unrelated held keys from other sources remain held. The tap fails if
the same key is held locally before the tap or becomes held before its release. A cancellation or
uncertain press triggers a release attempt; an unconfirmed operation closes
the bridge and clears host held input without replay. Its correlated receipt
confirms accepted target sink posts, not guest consumption or a hardware timing
bound. The response's `host_duration_ms` measures the host operation only.
Legacy bridges attach normally, but decline or close on the optional probe and
receive no tap input. Taps require neutral remote controls so a legacy disconnect or an
unconfirmed tap cannot release another remote hold. Separate `/event`
requests still have transport jitter.

`GET /api/v1/session/events` keeps the existing protocol 1 event object.
The host also sets an optional `flight_id` UUID on those events: one new id
per session launch, development-RBF or described-package load, and per
orphaned stop. Related events in that flight (launch through active through
stop of that session) repeat the same id. User stop of an active session
reuses the launch id. A failed launch leaves the previous id in place. The
field is omitted until a flight has been allocated. Every event also carries
host `ts_utc` and `mono_ms`. When tenfoot stamps a launch/stop, the matching event repeats `client_ts_utc` and `client_mono_ms`.
Invalid client clocks are ignored and do not fail the mutation. The current
`flight_id` is also additive on `GET /api/v1/session` and on launch/stop
responses. Focus and nav stamps, plus a copy of launch/stop actions, go to
`POST /api/v1/debug/ui-events` (`layer=ui`, kinds `ui.launch` / `ui.stop` /
`ui.focus` / `ui.nav` / `ui.launcher_action` / `ui.home_room_fallback` /
`ui.home_room_reopen`); fog-flight joins those rows to host and target events
by `flight_id` when it is present. Token-like detail keys are dropped.
`ui.home_room_fallback` carries `room` and `reason` for a `home_room` that
could not be opened. `ui.home_room_reopen` carries `room`, `attempt` and
`error` for an automatic reopen of a root Home room or setup step that failed
on its time budget. `ui.launcher_action` records an id the allowlist rejected. None is a
kit mutation.

TV overscan insets, the local attract on/off gate, reduced motion, the look
name, the optional debug HUD, and Home (optional `home_room` id) are local to
the tenfoot process (CLI `-safe-area` / `-no-attract` / `-theme` /
`-debug-hud` / `-home-room` and optional `tenfoot.json` prefs). Every screen
is a room; Tenfoot has no Library grid, so an old `tenfoot.json` `layout` is
ignored. Start and Home open
`home_room` as the root; if it is unset or cannot open, the built-in Home
(`example.home`) opens. There is no room picker. The old `tenfoot.json`
`home` choice is not read, and `-home` accepts only `rooms`, which older kit
images still pass. On FesOS, `cmd/fpgaload`'s paired build opens the saved
`home_room` or `example.home` (`ProgramPreferences.NativeHomeRoom`); a saved
`"home":"library"` opens `example.home` too.

On a kit, Tenfoot waits for the local host to report an idle or failed
session before opening the initial room. An unavailable host or a running
game keeps the menu hidden and consumes none of the room's retry window.
During the first five seconds from opening the initial Home or the
first-run setup step it opens at, Tenfoot can retry a room that fails with `rooms.ErrBudget`. The
watchdog stays active and logs each failure. While a retry is pending the
launcher displays “Starting FES…” in the Home and setup theme and ignores
Confirm. The next three attempts use fresh instances after waits of 250 ms,
500 ms and 1 s. The original deadline includes time inside callbacks.
A retry waits for Settings or the picker to close and expires at that same
deadline. Room input, leaving the room or starting play ends this grace
period. A timeout with no remaining startup attempt shows the usual error
panel. Script errors take the normal error path immediately
(`ui/tenfoot/room_startup.go`).

Outside startup, a root Home that fails on its time budget shows the error
panel and retries after 2 s, 10 s and 30 s (`ui/tenfoot/home_recover.go`).
The open first-run setup step takes Home's place until setup ends, so it
follows the same policy; its retry waits until no session is running,
launching or stopping, and reopens the same step and pack revision. Opening
Home while setup is pending (Back, or the end of a session) also replaces a
failed setup step with a fresh one. Home and setup share one limit of three
automatic reopens per launcher process across both schedules. The count resets
after ten minutes of healthy operation.
An installed Home or initial setup step that misses its trial deadline keeps its
selected revision. Retries open that pack directly without triggering an
update or rollback. Back or Confirm on a failed Home panel reopens Home
without spending an automatic retry. On any other failed room Back returns
to the parent room or, at the root, opens the picker.

A library or recents read that fails in the network
stack shows the temporary unreachable copy and retries with the presentation
backoff, from 400 ms up to 8 s, until the host answers or the load is replaced.
A host API error is not retried. An empty catalog stays the empty-library copy.
The retry does not launch a title. On `menu-display`, a rooms home with no room
selected by flag, saved preferences or `FOGCAST_HOME_ROOM` defaults to the
GAMES / SYSTEMS Home (`example.home`, see `docs/rooms.md`), which draws
everything itself (`destination_panel = "none"`); Back at its root keeps it
open in every scope, and a kit inventory change refreshes it in place
(`builtinHomeRoom`). Settings (and Get More with a catalog) are its header
routes; Show all cores adds the remaining families.
Home reuses the presented frame and its pointer targets until navigation,
library or inventory results, visible artwork, cursor phase, kit name or
screen size changes. The header and filter rail can also reuse their drawing
commands when another part of the screen changes.
Home retries each failed family read at most three times, after 1, 2 and 4
active-room seconds, for transient network errors and temporary host responses.
Permanent errors stay terminal. Other families retain their successful data;
an unavailable family's game count stays unknown. Hardware admission and the
independent kit shelf still determine readiness; library retries cannot replace
that admission. Closing the room cancels its reads; reloading cancels older reads and
discards their retry schedule and callbacks.
Changing Home from
Library to Rooms in Settings applies that default for the rest of the session.
The implicit room stays out of `tenfoot.json`. An already selected room stays
selected. Library home is unchanged.

On Linux, `menu-display` with a rooms Home starts preparing the embedded
font metrics alongside launcher initialization. Before the first script
runs, `rooms.New` waits for that work or does it once itself, so font
parsing stays outside the draw deadline. Catalog icons and pack artwork load
asynchronously; a room draws a family's mark until its icon is ready.

Rooms reuse immutable compiled Lua code for embedded standard library
modules. Each VM creates its own functions and module tables. Pack files
are read from the selected snapshot on every open. Dithered gradients
calculate one four-pixel Bayer period per row and repeat it with row copies.
The setup rooms measure their step tabs and buttons on load and on resize
(the `setup` stdlib remembers wrapped paragraphs, `retro.measure` remembers
measurements). The room builds its
display list before the renderer draws it. The DE25 Linux MENU runtime
accepts pixel frames only. Tenfoot rasterizes them on the CPU and the FPGA
scans them out. Runtimes that offer a blitter can accept drawing commands.

Every room callback error names its callback: the main chunk (`main.lua chunk`), `load`, `unload`, `update`, `draw`, `on_input`, `on_hover`, `on_activate`, `on_resume`, `on_resize`, and asynchronous results with the API that produced them (`async library.query callback`, `async kit.cores callback`); the name wraps the underlying error, so `errors.Is` still reaches it. An `unload` error, which does not fail the closing room, is logged. Deadline-expiry errors also report elapsed wall time and, on Linux, the script run's wall time with, over that run, the callback thread's own CPU time, its voluntary/involuntary context switches and its major/minor page faults and KiB read from storage (`ru_inblock`, 512-byte units; faults and reads only when non-zero). Those come from one `clock_gettime` and one `getrusage` before and after the script, with extra thread clock checks for long-running built-in callbacks. A reported overrun (past its soft budget or deadline) adds a second, labelled window: from a baseline read before elapsed starts (once per Step and shared by its callbacks, or before a callback outside a Step) to a read taken after elapsed is measured, only for that overrun. It gives that window's thread CPU and run-queue wait from `/proc/thread-self/schedstat` where the kernel has it (the locked DE10-Nano 5.15 kernel has `CONFIG_SCHED_INFO`), the process-wide Go GC cycles and GC stop-the-world time (a close estimate: `/cpu/classes/gc/pause` divided by GOMAXPROCS, which understates the runtime's unscaled stopping phase), the longest sampled Go scheduler wait of any goroutine (from `runtime/metrics`, read without stopping the world; from 1ms), and the window's unaccounted rest (wall time minus that thread CPU and run-queue wait; GC stop-the-world is shown beside it, not subtracted, because a process-wide pause can overlap the thread's own time), or `thread changed` without the per-thread fields when the callback ran on another OS thread than the baseline. So a kit report separates slow script work from waiting for a CPU, waiting for storage and waiting for the Go runtime, and states what none of those explain, without the costly reads counting against any budget (`ui/rooms/thread_usage.go`, `docs/rooms.md`). A hard deadline miss, at the context deadline or found after a Go call returned late, also appends what else wanted a CPU (`ui/rooms/contention.go`): on Linux the room error gains `/proc/loadavg`, system CPU busy over the window and the three busiest processes by CPU, and the launcher log gets the busiest eight with pids and CPU time. A process is matched across the two reads by pid and start time (`/proc/<pid>/stat` field 22), never by name, because a kernel worker renames itself for each workqueue it runs and pids are reused; a process absent from the baseline counts all its CPU only if it started after the baseline read (by `/proc/uptime`), and is otherwise skipped rather than charged its lifetime CPU. Room steps request a background `/proc` baseline at most once a second, read at normal priority (a niced thread could hold a Go P while starved and stall garbage collection); the miss reads `/proc` again with its own reader, so it never waits on a background read, and diffs against a baseline whose read finished before the callback started, preferring one at least 0.5 s old because process CPU is counted in 10 ms ticks, so the window covers the callback and the second or so before it. Other platforms add nothing. Elapsed covers the whole callback, including pinning and sampling its OS thread and the cleanup after the script; wall deadlines start with it. A room retired after consecutive soft overruns gives the process-wide Go GC cycles completed during that streak (context beside the times that follow; GC inside one callback is in its own usage) and the most images the launcher had already been asked to fetch, then lists each overrun's elapsed time with that script-run usage and window (the short context leads because the room error panel shows a bounded number of wrapped lines), so a kit report can correlate GC or decode contention with the script's own work (`ui/rooms/overrun_streak.go`). Linux uses pinned thread CPU for recurring callbacks from embedded packs. The VM checks every 256 instructions once enough wall time has passed to consume the remaining CPU budget, and the engine checks again on return. A wall stall past the hard target is logged even when CPU stayed within budget. Load, installed packs, loose packs and callbacks without CPU measurements retain wall deadlines. Installed-core listing retries transient startup socket/time-out and catalog-warming failures for up to 60 seconds; leaving the room cancels those reads. Back from a nested room resumes its parent; Back from another root room opens Home, and Home stays open. No room opens the Library. Library Details shows the focused title's readiness pill, block headline and the launcher's own reason (`classifyLibraryGame` with the snapshot's `KitPlay`: `libraryPlayDestination` plus the paired kit's unknown status or foreign lease, checked in the same order as Confirm; in a room, a chosen edition is classified itself). The Library header's readiness word, list rows and cover cells use the same classifier. A Ready title on a paired client also says "Plays on this TV", because a paired launch targets that kit, the creator beside the title, and offers A only for what Confirm will do (play, or import the Coleco BIOS). A blocked Confirm opens Details for the title that was refused. Favorite, pointer confirm, and presentation for that Details follow the same title. When a paired kit cannot report its status, the headline is that unknown status. Cancelling the BIOS picker returns to that Details. Library cells that cannot play carry a labelled tag from that classifier, keeping a catalog reason such as Needs BIOS, and missing art names the platform. Other backends keep their existing defaults. A room may publish an allowlisted `settings` action; Confirm opens Settings when the launcher can, and otherwise shows a short status. There is no host
safe-area or layout API. Host attract idle, preferred regions, selected target, library roots, and
targets use the existing public library settings endpoints. Tenfoot can add,
edit, and remove targets from the sofa settings overlay. Agent secrets are
write-only: GET exposes `agent_configured` only, the sofa never echoes a
stored agent, and PATCH sends `agent` only when the operator edited or
cleared it.

Cycling platforms in the bare library clears any core filter before
reloading it.

Attract starts after the host's idle time on Home, which is the configured
Home room at the root of the room stack, and never over another room, a room
nested on Home, an overlay or a session. The press that dismisses it does not
reach the room. Attract prefers a playlist `video` handle when present. Darwin CGO builds
decode with AVFoundation (`ui/tenfoot/attractvideo`) after streaming
`Accept: video/*` to a temp file (128 MiB cap). Linux uses the same download
when `ffmpeg` is on PATH and decodes with the ffmpeg CLI; otherwise it skips
the download and falls back to stills. Non-CGO Darwin builds also skip video.
Short clips play through, then the
playlist advances or a single-item playlist restarts from the local file
without re-fetching; clips longer than 60s are capped at 60s. Missing, failed,
or unsupported video uses backdrop, else cover, else marquee. The gfx device re-uploads
the stage texture only when `FrameSeq` changes. Hide, dismiss, park, and
process stop tear down the decoder and close any player still queued.

While a host session is `active`, tenfoot may open `GET /api/v1/session/preview`
and CPU-decode JPEG parts from `multipart/x-mixed-replace; boundary=fogcast-frame`.
The sofa labels that surface **Preview**; it is not a living-room HDMI mirror.
404 (route absent), 503 `"session preview is inactive"`, kit/decoder down, and
transport errors are graceful misses and never block Launch or Stop. Park,
unpark, Stop, app close, attract entry, and GPU-using overlays cancel the HTTP
stream, close the reader, and drop the preview texture so no background
goroutine holds the stream.

Source entry points are `ui/tenfoot/` and `cmd/fogcast-tenfoot`. UI draw
helpers use `ui/gfx.Device` (begin/clear/present, RGBA8 textures,
textured quads, fill rects, CGO-free `DrawText` / `DrawTextWeight` with
embedded Go Regular and Go Bold, `DrawMask` for text coverage, and
`DebugText` for the 8×8 HUD / FC2D opcode). Two more embedded faces are
`gfx.WeightPixel` (Press Start 2P) and `gfx.WeightTerminal` (VT323), both
under the SIL Open Font License beside their TTFs in `ui/gfx/fonts/`. They
draw without anti-aliasing (coverage rounds to ink or none) and fall back to
Go Regular for runes they lack; at a whole multiple of `gfx.PixelGrid` every
design pixel is a whole block of screen pixels. Rooms pick a face with
`gfx.text`'s `face`, and themes name them for the title and body roles
(`title_face`, `body_face`). The `retro` built-in theme uses them with a
dithered gradient background (`image.gradient`), bevelled panels
(`gfx.bevel`) and the stdlib `retro` module, which lays out on a 2× logical
grid. Those rooms draw the same layout in every theme, so each text colour
goes through `room.ink` (`ui/rooms/theme_ink.go`): it stays when it reaches
WCAG contrast 4.5 (3 for secondary text) on the surface under it, else the
theme's own colour that reads there takes its place. The built-in first-run
setup rooms (`example.setup-controllers`, `example.setup-network`,
`example.setup-update`, `example.setup-start`, `example.setup-systems`,
`example.setup-folders`, `example.setup-ready`) also inherit the active
theme, draw on the same `retro` grid through the stdlib `setup` module, and route their text through `room.ink`. Tenfoot moves between them on the `setup_*` actions (`ui/tenfoot/setup.go`), which the room dispatch (`runLauncherActionForDestinationLocked` in `ui/tenfoot/room_destination.go`) hands to `runSetupActionLocked`; the Network step's `setup_static` opens Settings › Network there: Controls, Network only without a wired address, Update, Start, the guided steps (Games folders, then Pick your systems unless offline), Ready. Pick your systems lists the catalog's ready cores a family a row from `catalog.snapshot`, saying for each whether it needs no system file, brings a free one from the catalog (`firmware`, named with its licence) or needs the owner's ROM files (`firmware_file`, with where FES reads them: a BIOS folder on the games' share or drive (one outside the share FES mounted is out of reach), unticked, unless `firmware_on_kit` says the kit already holds a ROM for that core, as its kit software does for the Spectrum); it reads `library.scan_status` `by_system` game counts (again every 2 s while the scan runs and every 5 s otherwise, since a scan can start after the page opened, until the person changes a tick), shows each row's count, lists the rows with games first and, when any games were found, ticks only those rows, including one that needs the owner's ROM files (they are often in the BIOS folder FES reads beside the games); ticked rows queue `catalog.install_core` for each core and `catalog.install_starter_game` for the family's systems' starter games, then show each row's job progress; the step is done only when every queued job has ended, and a row with a failed job shows Failed only then. A failure names its row and reason on the screen (and in the room log) and offers Try again, which queues the failed rows once more. While one is open, `Tick` publishes `room.setup_status()` (`ui/tenfoot/setup_status.go`) every 500 ms and grows the data partition once through the host's storage expand, before any update blocks it; the Update step's `setup_update` runs kit software, then the system image, then the installed cores' updates. An unfinished first run saves its step in `tenfoot.json` so a restart reopens it ([kit-launcher.md](kit-launcher.md)). The built-in `example.home` room is the GAMES / SYSTEMS Home drawn
that way (games grouped across systems by `game_key`; Confirm on a game
with several releases opens the nested `example.game-info` Play-on list; X
(`sort`) on GAMES jumps the shelf to the next letter that has games, from the
`letter_offsets` every `library.window` page returns; the shelf reads
`library.window` in blocks of 60 games, one at a time, holds the rows around
the page shown and reads ahead three pages the way the player turns, so a page
turn draws from the rows held, and a game not read yet is a blank tile
published as unresolved. A block that no longer holds the page shown is
cancelled for one that does, a failed one is asked again after 2 s, and one
that reports another total rereads the shelf. `library.releases` for the page
shown is asked once the player has stopped turning for 0.25 s; Search on GAMES reads
`library.window{q = text}`, and Game info's X sets a favourite through
`library.set_favorite`). Room text entry: while a room has called
`room.text_input(true)`, `App.textEntryOpenLocked` is true (unless a launcher
overlay is above the room), so every keyboard path (SDL text events,
`linuxfb` keys and the delegated native keyboard in
`native_keyboard_ui_dispatch_linux.go`) treats keys as text, as for the
launcher's own fields: characters go to the room's `on_text`, Backspace to
`on_input("backspace")` and Enter to `on_input("text_done")`. The room draws
its own field and on-screen keys. Its header
routes are Settings (an `action` destination) and Get More (`room`
`example.catalog`) with `room.has_catalog`. While `room.setup.unfinished`,
its Finish setup banner publishes the `setup_resume` action. Text is laid out as coverage
masks, one byte a pixel (`gfx.LayoutText`). The glyph cache copies OpenType
alpha rows before the face reuses them. Line layout copies non-overlapping
glyphs directly and composites overlapping coverage. A mask draws in any
colour with alpha `A·m/255`. Room text, labels and `DrawText` share that path.
On Linux ARM64 with NEON, the software renderer blends opaque ink eight
mask pixels at a time with the same integer rounding as the scalar loop.
Short tails, translucent ink and race builds use the scalar loop.
Window creation lives
in `ui/tenfoot/sdl.go`, while events, gamepad, mouse, key mapping, and smoke helpers
are split across `ui/tenfoot/sdl_events.go`, `ui/tenfoot/sdl_keys.go`, and
`ui/tenfoot/sdl_smoke.go` (sharing `ui/tenfoot/sdl_cgo.h`). USB keyboard is first-class browse/nav on that
path (`CommandFromKey` in `ui/tenfoot/keyboard.go`): arrows, Enter, Esc, and
Tab drive Home and its rooms without a gamepad. USB mouse/pointer is
first-class on the same path (`PointerMove` / `PointerClick` in
`ui/tenfoot/pointer.go`): hover moves focus, primary click activates
Confirm in rooms, and it coexists with
keyboard nav. Hints and focus ownership follow the last-used keyboard, mouse,
or gamepad (`ui/tenfoot/affinity.go`). SDL keyboard, mouse, and gamepad
add/remove events claim affinity on plug without restarting the process, and
unplug restores a remaining device. Letter shortcuts already
patterned stay (`/` or `f` search, `o` settings, `g` filters, `l` layout). While
an attached play session is live (`ForwardsPlayHID`), USB keyboard events go to
`POST /api/v1/session/input/event` instead of the sofa focus graph and do not
steal browse or ZX81/session affinity; pointer browse stays off that session.
Escape stays in play after returning from a room, while Backspace remains session-stop chrome. Letter `s` stays a core key.
A `fes.computer` or `fes.mister-shell` session with `fes.keyboard.hid` 1.0 or
`fes.keyboard.events` 1.0 (`CoreKeyboardHID`) is the exception: `HandlePlayHIDScancode` forwards every SDL scancode that is a
HID Keyboard/Keypad usage, including Esc, Backspace and `/`, with no chrome
keys; Stop stays on the session chrome and the controller Select+Start chord.
A `fes.keyboard` core maps those keys onto the ZX81 matrix. For exact
`fes.coleco`, D-pad/left-stick and A/B events are mapped onto the Coleco P1
keyboard bits while overlapping keyboard, D-pad, and axis holds remain joined.
Exact `fes.sms` and `fes.sg1000` reuse that path for directions and A/Fire1
only; B does not provide Fire2.
Native SNES/MD
encode USB keys as gamepad buttons (codes 100–112) so the target mux does not
route them to `set_keyboard` and reconnect replay does not treat matrix codes
as axes. Foreign kit leases and `recovery-required` connections fail closed
for generic HID. A kit-host launcher sends physical HID keyboard edges to an
active machine through the generation-bound local route described below. On the kit,
USB keyboards join the play-session input stream with gamepads; `fes.keyboard`
packages are eligible without `fes.gamepad`. `TENFOOT_GFX` / `Options.GFX` / `-gfx` may select
`software`, `fpga`, or `fpga-stub` for tests; the production sofa path stays SDL3.
Explicit `-gfx linuxfb` dispatches to `ui/tenfoot/linuxfb_linux.go` before
SDL initialization, including in CGO-free builds. Explicit `-gfx menu-display`
dispatches to `ui/tenfoot/menudisplay_linux.go` the same way: it reuses that
app, evdev input, and smoke loop, forces 1280×720, and submits through the
runtime menu socket with change-driven presents. The direct CPU loop records
complete scenes through `gfx.FrameCache`: identical draw commands and unchanged
textures skip rasterization. Labels are keyed by slot, width and font
size; unchanged source strings bypass fitting, and source changes reuse the
mask when the fitted visible text is identical. A clipped lease countdown
therefore cannot invalidate a scene whose visible header has not changed.
Texture mutations preserve draw order and invalidate
reuse. Settings marks a backdrop checkpoint after dimming and painting its
fixed panel border, background and title. When two complete scenes differ
only by the insertion or removal of one mask, such as a blinking
cursor, the cache can also place a checkpoint immediately before that mask.
An explicit checkpoint takes precedence. CPU devices retain one RGBA
framebuffer copy (3.52 MiB at 1280×720). When only the panel changes, the cache
restores the bounding rectangle touched by the previous overlay commands and
draws the rows, status and later overlays. Fill and texture bounds use the
rasterizer's clipping; text and other operations without certain bounds fall
back to restoring the full framebuffer. Prefix command changes, framebuffer
geometry changes and updates/destruction of textures used by the prefix rebuild
the checkpoint. Changing panel-only textures preserves it. Drawing a changed
frame without a checkpoint invalidates reuse. Identical whole frames keep
the last overlay damage and still do no pixel copies. Other devices
replay their normal commands; the Device and runtime wire contracts are
unchanged.
The tenfoot CPU kit backends (`menu-display` / `linuxfb`) default
to a 96 MiB soft Go memory limit; the target agent defaults to 64 MiB. An
explicit `GOMEMLIMIT` overrides either default. These limits make Go collect
and scavenge temporary decode heaps sooner; they are not hard RSS caps. Desktop
SDL retains the normal runtime policy. Frame construction follows the paint
gate. Input polling, App updates, scripted rooms and snapshots continue at 30 Hz.
While a machine has the controls, evdev input is also read every 4 ms
(`playInputInterval`). A mouse's reports from one read go out as one as long as
its buttons stay the same. When the kernel drops a mouse's events, the launcher
keeps the mouse open and reads its buttons again; the lost motion stays lost.
The runtime menu backend is selected as `menu-display` or `menudisplay`.
Its kit frame trace records the duration and outcome of actual `FrameCache`
scene-command comparisons separately from whole-render and worker-present timings; see
[frame trace](frame-trace.md).
Rendered-frame revisions skip framebuffer comparison in `MenuDisplay`; ordinary
callers retain byte-identical change detection. An unchanged submission that has
not failed or been dropped is skipped. Once a second after a successful present, that skip
still reads menu status. A new menu generation is submitted in full; the
same generation presents nothing.
That skip acknowledges the unchanged frame only while the status reports
`live.enabled`, not `live.faulted`, not `live.quiesced`, and a
`live.scanout_frame` that is not `"mismatched"`; against a runtime that
measures the display but publishes no verdict it falls back to
`live.displayed_sequence`, and against one that reports no `live` at all to
the cached `displayed_sequence`. Anything else sends a complete frame rather
than acknowledging one. The first frame is submitted because nothing has been queued yet. Status
errors, scanout underflow, and present failures wait 250ms, doubling up to
5s. An unavailable menu uses that schedule but never waits longer than the
1s probe, so a Stop redraws within about a second. A generation mismatch
does not start a new wait. The next present after a wait is submitted. The
menu-display backend takes no kit lease and only talks to the runtime menu
socket; the tenfoot
app keeps its existing host session client and existing status reads (for
example the kit-lease status read). The SDL, linuxfb and
menu-display shells all use `configuredApp` and the shared App, rendering,
catalog and session API paths.
The software rasterizer classifies opacity at texture upload/update. For
mixed-alpha sprites it skips transparent pixels, copies opaque pixels
directly and blends only partial coverage. Opaque
unscaled sprites copy clipped rows; scaled sprites precompute exact float32 sample
columns and cache repeated source/destination resizes within an 8 MiB/64-entry
budget. Cached bitmaps cover only visible raster bounds, preserving fractional
position and sampling. First-use and continuously updated textures use the
general sampler to avoid creating a resize bitmap every video frame. Texture update/destroy invalidates those entries. Large constant-color
alpha fills use an ARMv7 NEON kernel when the OS advertises NEON and at least
eight pixels fit in a row. The kernel blends eight RGBA pixels at a time with
exact integer division by 255; scalar tails preserve clipping and destination
alpha. Other CPUs, narrow rows and small fills retain scalar arithmetic or
channel lookup tables. Opaque fills repeat one painted row using Go's copy;
pixel copies retain Go's implementation. The path remains CGO-free. Text blits borrow their bitmap for
the synchronous draw. Menu submission buffers return to a bounded pool only when
neither a queued/in-flight frame nor the remembered submission references them;
status probes share immutable bytes. The runtime frame protocol is unchanged.
`fogcast-tenfoot -cpu-profile PATH -heap-profile PATH` writes optional local
profiles. On exit, CPU sampling stops before heap GC and serialization.
Benchmark recipes and measurement limits are in
[native CPU rendering](native-tenfoot-launcher/CPU.md).

The framebuffer shell reads native-width evdev records for US keyboard text
and gamepad buttons plus range-normalized stick/hat axes, merges held commands across devices,
and applies each pad's saved profile and the shared hold gate. `nativeInputs.poll` takes those
axes from `ui/controller.Mapper`. Before dispatching each event, `nativeInputs.poll` refreshes
whether the selected pad is in step-by-step learning. A mapping started while draining therefore
changes the route for that pad's next queued event. A held D-pad hat owns each shared
left axis: stick reports on that axis are dropped until the hat returns to
centre, which restores the stick's latest position. Automatic discovery filters keyboard
capabilities and physical gamepad identity, excluding virtual-bus devices and
the FogCast virtual gamepad, and seeds startup affinity. Zero supported devices is not
fatal: the UI paints, and automatic mode rescans evdev about once a second
with the same classifier so a hotplugged keyboard or gamepad is opened
without a restart. The display loop closes unsupported nodes and remembers
completed probes by device, inode and change time. It checks those identities
on each scan to avoid reopening unchanged nodes. A replacement at the same
path gets a fresh probe. Open and capability failures retry on the next scan.
Unplugging a device drops it without turning held buttons
into synthetic click actions; it releases that device's held input and leaves the UI running. Explicit input paths remain
strict. It restores the mapped display bytes on normal exit. Pointer input is
outside this development-testing slice. The framebuffer smoke
uses no physical input and only verifies that Home (or first-run setup)
opened, read the library and rendered; it is separate from the broader SDL
smoke, which drives Home with keyboard, mouse and a virtual gamepad and then
launches a title with Confirm.

| Backend | Construction | Role |
| --- | --- | --- |
| SDL3 | `gfx.WrapSDLRenderer` (`ui/gfx/sdl3.go`, build tag `sdl3`) | Default production path: wraps the process `SDL_Renderer` with letterbox logical presentation and VSync. |
| Software | `gfx.NewSoftware` (`ui/gfx/software.go`) | CGO-free RGBA8 rasterizer with portable Go and an optional ARM NEON alpha-fill kernel (no SDL). Nearest blit, `Snapshot` for golden pixels. Cover/screenshot/still downscale is Catmull–Rom at decode. |
| FPGA | `gfx.NewFPGA` (`ui/gfx/fpga_device.go`) | Records the versioned FC2D command stream (`ui/gfx/fpga_protocol.md`) and rasters through Software. `BackendName` is `fpga`. `IsStub` is true until a programmed 2D core exists; this slice has no mailbox/RBF and is not HDMI FPGA UI. |
| FPGA stub | `gfx.NewFPGAStub` (`ui/gfx/fpga.go`) | Thin Software wrapper without a command stream, kept as `fpga-stub`. `IsStub` is true. Does not talk to kit, runtime, or RBF. |
| linuxfb | `gfx.OpenLinuxFB` / `gfx.NewLinuxFB` (`ui/gfx/linuxfb.go`) | Software rasterizer whose `Present` blits RGBA8 to a 32bpp Linux framebuffer (`/dev/fb0`) with destination stride and BGRX byte order. Used by `fogcast-tenfoot -gfx linuxfb`. Look tokens live in `ui/theme` and are consumed by the sofa `Clear` sites. Chrome uses typography roles `title_px` / `body_px` / `caption_px` / `status_px` through `Theme.TitlePx` and siblings; when a role is unset, `header_scale` / `label_scale` / `status_scale` still map to pixel size `8*scale`. Title and chrome header use Go Bold when `title_bold` / `header_bold` are set (built-ins default true); body, caption, and status stay Regular. `title_face` (title and header) and `body_face` (body, caption, status) name a face instead, as the `retro` theme does with `pixel` and `terminal`. `DebugText` stays the FPGA/debug path. |
| menu-display | `gfx.NewMenuDisplay` (`ui/gfx/menu_display.go`) | Software rasterizer that submits full 1280×720 frames on the runtime menu socket. `fogcast-tenfoot` settings dims only the backdrop outside its opaque panel, avoiding hidden alpha overdraw. `fogcast-tenfoot -gfx menu-display` uses `FrameCache`, rendered revisions and `SetChangeDriven(true)`: an unchanged rendered revision that has not failed or been dropped is skipped. Callers without revisions compare framebuffer bytes. Once a second after a successful present, that skip still reads menu status, and acknowledges the unchanged frame only while that status reports `live.enabled`, not `live.faulted`, not `live.quiesced` and a `live.scanout_frame` that is not `"mismatched"` (falling back to the sampled `live.displayed_sequence` against a runtime that publishes no verdict, and to the cached `displayed_sequence` against one that reports no `live`); otherwise it sends a complete frame. A new menu generation is submitted in full; the same generation presents nothing. The first frame is submitted because nothing has been queued yet. Status errors, scanout underflow, and present failures wait 250ms, doubling up to 5s. An unavailable menu uses that schedule but never waits longer than the 1s probe, so a Stop redraws within about a second. A generation mismatch does not start a new wait. The next present after a wait is submitted. The menu-display backend takes no kit lease and only talks to the runtime menu socket; the tenfoot app keeps its existing host session client and existing status reads (for example the kit-lease status read). The base-image supervisor starts `fogcast-tenfoot` on this socket. On this backend tenfoot submits one room launch overlay frame with
phase and elapsed time. Dispatch waits until that frame has been presented,
then pauses presents and dispatches the host session launch. A completed pause
also releases the menu client's grant mapping after its last frame transaction
has finished. This permits a kernel-owned allocation to retire when the runtime
revokes it, rather than leaving the paused UI's VMA holding the device lease.
An unmap error or cancelled drain refuses launch; a concurrent Resume prevents
the old pause from releasing a new mapping. Resume after a rejected launch
can remap the same generation without clearing its pixels. This uses the
existing menu client/socket and changes no programming authority. A failed or
unpresented frame aborts dispatch. A status probe acknowledges only the
submission sequence that was presented, so a healthy status for an older frame
does not accept a newer frame that never reached the display. An observed host
session already owning HDMI submits no overlay: it drains outstanding menu work
and pauses, and an older failure does not block that pause. On the HPS framebuffer
the overlay keeps animating and shows elapsed time. A loading Select+Start chord
stops after the runtime reports `running`.
The configured FogCast service still supplies library/setup operations and
the host session path still launches games. Cached offline titles remain
browse-only. This option does not install or select menu firmware in an image.

The built-in room set contains Home, Systems, System setup and Sinclair setup.
The last two are internal templates opened with an exact model/entry, excluded
from default-home selection. Home (GAMES / SYSTEMS)
presents the game shelf with a Continue row and the machine wall; opening a
family enters its system view, while Confirm on a game
plays it. Settings is its header route; Show all cores adds the remaining
families. Back at Home's root keeps Home open, and Back from any other root
room opens Home. The old Lobby, Amiga Workbench, Mario, SNES,
TMS and Coleco demo rooms and redundant C64 wrapper are removed; the
installed-room framework and public widgets stay. Systems rereads its
playable shelf on resume after nested setup and ignores callbacks from earlier
refreshes. Sinclair setup queues a refresh requested during a read and
performs it after the current snapshot arrives.
Missing saved-home IDs use the existing fallback without replacement aliases.

A core's display name is its saved catalog label (`coreinfo.Store.Name`),
else the package's own name, else the core id; Tenfoot passes the same lookup
to rooms as `Options.CoreName`. Library titles are shown as stored: there is no
projection of old generated setup titles. Installed-version rows retain actual
version/hash detail.

Tenfoot's shared Library and Details chrome uses the warm FES paper, ink and
forest-green action roles, proportional Go faces, opaque title plates and a
focus outline separate from readiness. The native Library header reserves
116 px for identity, metadata and readable hints. Its footer reserves space for
the selected title and visible actions. Default/Night Library backgrounds use
warm paper; Arcade and custom resolved backgrounds keep their look. Authored
rooms retain their own palettes, with larger label plates and footer-safe
content. Workshop secondary and disabled actions use neutral surfaces; Start
(or Set up for an empty system) is the dominant action. Running and saved
next-start setup remain distinct.

`ui/tenfoot/browse_actions.go` owns the Library's launcher-local action focus.
Direct Confirm on a Ready item still launches. Down from Library's bottom
visible row enters Play/Details; Left/Right selects an action, Up/Back returns
to the same item. `Snapshot.BrowseActions` feeds paint and contextual hints.
The captured title, readiness intent, client and session generation must still
match before activation. Opening Details preserves the browse selection and
position. Rooms draw their own actions: a room publishes the selected
destination (strip or no FES panel, `destination_panel`), and on Home, Up from
the top row reaches the header routes; Back keeps release Home at the root.
Home family destinations use the public `kind = "family"` schema (`room_id`,
`core_id`, `game_id`, `availability`, `status`, `explain`, `models`, `needs`,
and `details`). The shared Lounge palette, text lines, buttons and readiness
pills are in `ui/tenfoot/lounge_draw.go`.

Tenfoot looks are data-driven. `ui/theme` loads colour, spacing,
typography roles, cover-chrome, vignette, bezel, and cabinet tokens from a built-in name (`default`,
`arcade`, `night`) or a JSON/TOML file. Roles are explicit pixel sizes
(`title_px`, `body_px`, `caption_px`, `status_px`). Paint calls `TitlePx`,
`BodyPx`, `CaptionPx`, and `StatusPx` so fallback math stays in the theme
package: an unset role uses `gfx.ScalePx` of `header_scale` / `label_scale` /
`status_scale` (the former 8× DebugText hierarchy). Built-in `default` and
`night` use 20/13/12/14 on a 640×480 grid; `arcade` uses 22/13/12/15.
`default` still preserves the sofa/attract clear colours. Built-in themes
mark `title_bold` (and chrome `header_bold`) true so grid headers and detail
titles raster with embedded Go Bold; body/caption/status stay Regular unless
the matching `*_bold` token is set. Incomplete files inherit those defaults.
`fogcast-tenfoot` resolves its look with `theme.Resolve` (`-theme`, then
`tenfoot.json` `theme`, then `FOGCAST_THEME`, else `retro`, the late-90s
look; the warm cover-grid look stays in Settings as `default`). There is no scripted theme VM
or font-family picker; derived colours stay in Go.

Tenfoot is the sole interactive UI (`fogcast-api` `/` serves only a minimal
zero-JS status HTML page). Mac is the primary sofa target; Linux builds
with the same `make build-fogcast-tenfoot` target (`CGO_ENABLED=1` and
pkg-config `sdl3`). Build and run notes are in
[native-tenfoot-launcher/README.md](native-tenfoot-launcher/README.md).

Tenfoot can load a development RBF from a gamepad path OSK (type or paste a
local file path; no browser file picker and no host file-list API). That POST
is the same public `application/octet-stream` session endpoint. Sofa chrome
labels the result DIAGNOSTIC: HDMI and input may be down, and it is not a
playable game session. Stop uses the ordinary session Stop-to-idle path.
Coleco BIOS import is a title-specific overlay: rooms/library Confirm on a
missing firmware requirement opens a local file picker, imports the media and
binds it to the title's named ROM requirement. This does not claim the kit.
The picker's footer follows the focused row: a folder says "open" (A and the
details button both open it), the parent row "up a folder", and only a file
row offers "import" and "info".
Mid-session ZX81 Load-tape is another overlay: while an
active session can take a `.p` tape (`fes.media.zx81-tape` on `fes.computer`,
or `fes.media.blob` on `fes.simple-computer`), Y opens a `.p` picker that
arms or ejects through the session live-media API without relaunch or
hold-reset `load_media`.

### Loading the medium in the drive

Some computers start at a prompt and wait for a command to read the tape or
disk in the drive. With `"load": true`, `POST /api/v1/session/launch` has the
host type it. The menu sends the field; the CLI and test tools do not, so a
tool that types its own commands is undisturbed.

`Service.LoadKeys` picks the keys from the title's media, its package and the
model saved on the kit:

| Computer | Medium | Keys |
| --- | --- | --- |
| ZX81, TS1000, TS1500 | `.p` | `LOAD ""` |
| ZX80 | `.o` | `LOAD`, then `RUN` |
| Spectrum 48K | tape | `LOAD ""` |
| Spectrum 128K/+2, +2A/+3, Pentagon | tape | Enter, on the menu's first line |
| C64 | disk | `LOAD"*",8,1:` and Shift+RUN/STOP |
| C64 | tape | `LOAD:` and Shift+RUN/STOP |

Spectrum snapshots and disks, the Atari ST and the PCs start by themselves,
so nothing is typed for them. The launch answers at once. The keys follow as
input taps 3 s later, when the computer is at its prompt. They stop when the
session ends, when a tap is refused, or when a key press arrives through
`/api/v1/session/input/event`. The kit's own host has no `[remote_input]`, so
it attaches an input bridge for the load alone (`hostapi.WithLoadInput`) and
detaches it after the last key. Keys from a keyboard on the kit go straight to
the agent, so there the host doesn't see them and types on. A failed load is
logged and leaves the computer at its prompt. A tape or disk changed while the computer runs is loaded by
the player.

## FES appliance releases

The release codec and store accept DE25 only through explicit selected-board
entry points (`ValidateForBoard`, `DecodeManifestForBoard`, `CompatibleForBoard`
and `store.NewForBoard`). The selection comes from the caller, not the uploaded
manifest. Factory, staged and retained manifests must match that board and
kernel; foreign uploads are refused before their body is read or storage is
changed. Default entry points remain DE10-only. FES's Python release exporter
also takes an explicit board for caller-verified images. With a bootstrap
factory present, the target agent and storage gate select from the immutable
image's `/etc/fes-board` and require the matching ARM/ARM64 CPU target. Older
ARM DE10 images may lack that file; AArch64 requires exactly `de25-nano`.
The API reports its store's board and validates upload headers against that
selection before reading image bodies. `fes-update --board de25-nano` selects
DE25 explicitly, requires the authenticated target to report DE25 before an
upload and checks the image's AArch64 software base. A status without a board
is accepted only by the DE10 client path. The base storage helper builds with
`make build-fes-kit-data FES_KIT_DATA_ARCH=aarch64`; its default stays ARMv7.
Bootstrap/media assembly is still DE10-specific. These software paths do not
establish DE25 managed boot, watchdog recovery or hardware acceptance.

FES owns compatible source selection, release/media assembly, and the fixed
bootstrap. FogCast supplies the public appliance module, target update API, and
`cmd/fes-update`. Before uploading, `fes-update` reads the image's
`/etc/fes/software-base.json` with `internal/ext4image` and refuses an image
whose menu interfaces the kit's selected software bundle does not accept. A
bundle built for another base contract cannot go first, so it only reports
that the image will hold that bundle back. It also requests an authenticated,
read-only capacity estimate for the image size and hash before uploading. The
agent reports current release-volume space, estimated unprotected image bytes
(including a previous image that `Stage` may give up)
and whether an independent FESDATA3 spill is available. It refuses early when
the image cannot fit directly and either no spill or no prunable image exists.
On FAT, it also refuses if an intentionally generous upper bound for all
prunable images and sidecars is still too small. Neither the ordinary estimate
nor the upper bound guarantees that pruning will recover those bytes. A
previously published image follows its existing verification path. The report
is a snapshot, not a reservation: Stage repeats admission and remains
authoritative. The selected kit software must support the capacity route.
Online releases replace
only a content-addressed read-only ext4 system image. The locked kernel, U-Boot,
and fixed `/linux/linux.img` bootstrap stay outside that operation. Configurations,
target identity, ROM cache, launcher catalog/cover cache, and SNES saves remain
on FAT outside every rootfs. Replacing the system image does not wipe
`/media/fat/fogcast/cache` or `/media/fat/fogcast/launcher-cache`.

When leftover card capacity has already been formatted as partition 3 with
label `FESDATA3`, agent startup bind-mounts that ext4 volume over
`/media/fat/fogcast/{cache,saves,core-data,launcher-cache,evidence,disk-images,soundfonts}`
and `/media/fat/games`. Existing FAT files in these trees are copied onto p3 only
when the p3 destination is absent; each copied file is published only after a
complete same-directory temporary has been written and closed, and existing
p3 files are preserved. The game library is imported once, with a completion
marker on p3 outside the bound game tree, published only after the destination
game directories are synced, so a crash cannot leave the marker ahead of the
game entries. Deleting a migrated game from p3 does not restore it from the FAT
copy at a later startup. A failed initial game copy or directory sync does not
write the completion marker, so startup can retry the incomplete migration.
Before copying into or binding the p3 game tree, startup rejects symlinked
destination paths without following them. If the completion marker exists but
the p3 game directory is missing, startup records and syncs a fallback marker
before restoring it; an interrupted restore retries missing-file
reconciliation across startups. Startup also checks that an existing
`/media/fat/games` bind still refers to the current p3 game directory. If that
source was removed or replaced, it records and syncs a fallback marker before
unbinding a target on the FESDATA3 device, including when a marker from an
earlier failed directory sync is already visible. It then restores missing
files from the still-visible FAT tree, syncs p3, and binds the live directory
again. The marker remains until the bind succeeds, so a failed repair, target
preparation, or bind retries missing-file reconciliation at the next startup.
A failed p3 mount also records the marker while FAT remains usable.
When p3 is absent or its bind is gated, startup records a hidden fallback marker
beside `/media/fat/games`. If the FAT filesystem cannot create hard links, the
marker is published with a same-directory rename. On the next successful p3
bind it copies missing game files added during the FAT-only interval, syncs p3,
and clears the marker. This one-time reconciliation does not overwrite an
existing p3 file or repeat on normal startup. Without p3, all these paths
continue to use FAT. Startup preparation (`fes-kit-data prepare` /
`appliancedata.Prepare`) never automatically creates, grows, or formats
partitions and does not run from the fixed bootstrap. The one automatic case is
`fes-kit-data provision`, which the base image's `S22fes-provision` runs before
kit software starts: on a card with no `agent.toml` it creates a missing p3
through `ExpandDataPartition`, then checks `FES/AGENT.JSN` beside `fogcast/`
for a valid regular-file FesOS provisioning record (canonical UUID `target_id`,
valid bearer `token`, and non-zero `port`, bounded to 8 KiB). When present and
valid, it adopts that `token` and atomically writes `fogcast/target-id` (if
absent) before atomically writing `fogcast/agent.toml`, keeping `agent.toml`
last so a power loss before the final commit retries cleanly on the next boot.
If `FES/AGENT.JSN` is missing, unreadable, oversized, or invalid, it falls back
to generating a random token and writing `agent.toml`. An existing `agent.toml`
ends it without a write, with one exception: a regular file of exactly 0 bytes,
which a power loss during an earlier first start can leave on FAT, counts as
missing. That kit gets a credential again, so a host paired with it before must
pair again. On-demand partition
expansion or creation (`fes-kit-data expand`, and Tenfoot Settings → Storage via
`POST /api/v1/library/storage/expand` in kit mode) runs `ext4part` and
`appliancedata.ExpandDataPartition` under the same update-gate check (`GET
/v1/update` must not be trial, pending, or corrupt) plus an exclusive disk flock:
when p3 exists with at least 64 MiB of trailing unallocated space (or unexpanded
ext4 space inside p3), it writes MBR slot 3, updates the kernel partition table
with `BLKPG_RESIZE_PARTITION`, mounts p3 if needed, and grows ext4 online via
`EXT4_IOC_RESIZE_FS`; when p3 is absent, it formats a new `FESDATA3` ext4 volume
in trailing space with `ext4part.FormatExt4`, writes MBR slot 3, notifies the
kernel with `BLKPG_ADD_PARTITION`, runs `Prepare`, and sets `reboot_required`
when the running catalog index is not yet on `/run/fogcast/fesdata3/`. Both
bind and partition mutation are refused while `GET /v1/update` shows trial,
pending, or corrupt; the agent still starts and keeps those trees on FAT.

A p3 that the kernel cannot read (a failed ext4 checksum, a broken structure, an
I/O error, or a refused mount) makes `fes-kit-data mount` and `prepare` exit with
code 5. After three such starts in a row the supervisor runs `fes-kit-data
detach`: it writes `/run/fogcast/fesdata3.damaged`, removes the binds and
unmounts p3. While that tmpfs marker exists, `Mount`, `Prepare` and
`ExpandDataPartition` refuse p3, so nothing writes to it and the kit uses FAT.
The next start of the kit tries p3 again. Nothing repairs or formats it. See
"Damaged data partition" in `docs/kit-software-releases.md`.

Small settings files on the kit's FAT partition (key, `target-id`, launcher
pairing, developer mode, network settings, start picture, launch map) are
replaced through `internal/atomicwrite`. FAT keeps a file's size and first
cluster in its directory entry, and Linux writes them there after a rename only
when the file itself is synced. So `WriteFile` syncs the temporary, renames it,
and syncs the same open file again; without that, a power loss in the next
minute leaves an empty file. If the second sync fails, `WriteFile` returns the
error although the new content is already visible under the final name: callers
report the write as failed and may repeat it.

While that gate is closed, the helper leaves `/run/fogcast/fesdata3` unmounted;
the path is on `/run` tmpfs, so persistent-store checks correctly reject it and
kit-host mode may use its tmpfs fallback. After confirmation clears the gate,
the base software supervisor mounts and verifies p3, then reconciles the
selected software bundle. That reconciliation can restart the managed service
group once. Health sampling for an old bundle must begin after the selected
bundle is active and the p3 mount is verified, not during this trial handoff.
Whenever the mountpoint is already mounted, the helper verifies writable ext4,
device identity and the exact mountinfo entry before treating it as FESDATA3.

`FormatExt4` gives the volume an internal journal. Without one, a power cut can
leave a directory whose first block was never written, and the software store
then fails at every start. The journal follows the `mke2fs` sizes up to 64 MiB
and stops there, because every journal block is zeroed during a new card's first
start; the zeros keep older contents of the card from being replayed. Linux
replays the journal at the next mount. The journal protects the file system's
structure, not file contents that were never synced, and does not repair a
volume that is already damaged. Volumes formatted earlier keep what they have:
nothing adds a journal to them. FesOS writes to the volume without using the
journal, so a power cut during a FesOS write is not covered. It refuses a
writable mount while the journal needs recovery; after a power cut under Linux,
Linux must mount the volume once before FesOS can write to it again.

The release store replaces its files on FAT (state, boot records, manifests and
images) in one order: sync the new file, rename it into place, sync the file
again, then sync the directory. The second file sync is needed because a FAT
rename over an existing file records the new start cluster only in the file's
inode, and a directory sync does not write that. Without it a power cut leaves
an entry that points to a freed cluster, and the next start mounts the card
read-only.

Confirmed appliance releases retain the current image plus one verified
fallback on FAT, and always protect the factory image as a final recovery
anchor. Superseded non-factory releases are pruned. A staged candidate may be
present there while an update is pending or on trial. The bootstrap keeps
`boot.json` on its stable `boot_id`, `image_sha256`, and `trial` schema so older
target agents continue to accept it. A separate `boot-fallback.json` record,
bound to that boot ID and image hash, stores the fallback so recovery can still
select it if the release state file is corrupt. An unreadable optional sidecar
does not invalidate a valid `boot.json` ticket; a fallback hash present in the
ticket remains available. Authenticated `GET /v1/update`
reports that digest as `fallback_image_sha256`; if the optional sidecar is
missing on a later normal boot, it recovers the value from durable Good and
Previous when the ticket names Good. Confirming a trial clears the trial flag
without dropping its sidecar fallback. Moving
previous, pending and trial image files to FESDATA3, with a read-only p3 mount
in the bootstrap and a FAT known-good fallback when that mount fails, is the
next appliance update step.

Kit UI state stays on that FAT tree at `/media/fat/fogcast/state`. The software
supervisor creates the directory when `/media/fat/fogcast` is already present
and sets `XDG_CONFIG_HOME` and `XDG_STATE_HOME` to it for the runtime, agent
and launcher. Tenfoot writes `FogCast/tenfoot.json` and
`FogCast/rooms/<room-id>.state.json` there. Home saves its tab
(`home.tab`, `GAMES` or `SYSTEMS`) in `FogCast/rooms/example.home.state.json`
and reopens on it.

Hints name a button by the control FES acts on (`A Play`, `LB/RB Tab`), and
`gfx.PromptHint` draws that word as the glyph on the pad in use, through its
saved profile (`tenfoot.PadPrompts`). Tenfoot's own hints use it through
`Snapshot.padHint` or `App.padHintLocked`. A room gets the same glyphs from
`room.hint(text)`, which `retro.footer` applies; `rooms.Instance.SetPrompts`
makes the room paint again when the player picks up another pad. Rooms name
pad buttons whatever was used last, so the glyphs stay those of the last pad
used while a keyboard or mouse owns the hints or every pad is asleep.

The kit's name follows one path: Settings › About › Kit name (on-screen
keyboard) writes `tenfoot.json` `kit_name`; tenfoot loads it with the other
preferences, publishes it (or, when unset, `Kit ` and the last four hex digits
of the Ethernet MAC) to an atomic value, and every room reads it through
`rooms.Options.KitName` as `room.kit_name()`. On Linux kits `tenfoot` reads the
wire status and MAC from Linux network state; bare-metal FesOS
(`platform/embedded/fesos/cmd/fpgaload`) supplies them through Tenfoot's
runtime-injected `SetKitDisplay`, `SetKitWiredStatus`, and `SetKitDefaultName`
hooks backed by the active FesOS network interface. `stdlib/families.lua`'s header
draws it after the screen name, so Home and the setup screens show it.
Factory reset deletes `tenfoot.json` and then writes `kit_name` back, because
the name identifies the board rather than its setup. Off a kit's own display
the name is empty and nothing is drawn. The directory is
not a FESDATA3 bind mount. Tenfoot keeps the user config directory
(`XDG_CONFIG_HOME`, otherwise `$HOME/.config`) when that directory is
writable, when a missing path can be created because its nearest existing
ancestor is writable, or when it already contains readable settings, room
state, or a room pack (`FogCast/rooms/<id>/room.toml`). A read-only
directory with those files is still loaded, so the default room search path
stays beside them. The FAT directory is used when the user directory cannot
be read and cannot be created, including `HOME=/` on the read-only root and
a read-only directory that has no saved state and no room pack. A save that
cannot be written is logged once and the menu keeps running. Factory reset
removes `tenfoot.json` and the adjacent `drives.json`, and drops the local
manager's in-memory SMB credentials; room packs, room state and files on the
remembered drives remain untouched.

The kernel loop-mounts the bootstrap as before. Its PID 1 verifies the selected
image, consumes a pending trial durably, attaches another read-only loop, and uses
`pivot_root` followed by exec of the selected `/sbin/init`. The old bootstrap
remains at `/.fes-bootstrap`. An ordinary boot selects verified Good; if Good
fails verification, it selects verified Previous before factory. If a selected
image fails preparation, PID 1 tries the next verified fallback, with Previous
before factory. A successfully prepared fallback becomes the recorded Good image,
and the failed current image is dropped as a rollback target. Failures after
starting root switching require reboot. No trial is repeated on a later boot
without another explicit activation.

For a trial, an independent bootstrap process first verifies the ARM DE10-nano
device tree and prepares Cyclone V warm reset: it marks the completed preloader
valid and disables the retained-OCRAM boot enabled by the locked U-Boot. Ordered
32-bit SYSMGR writes and matching readback are required before opening the
watchdog, so a reset reloads the same valid SD preloader instead of retained RAM
or the next preloader copy. This does not confirm the appliance trial. The process
then opens the DesignWare hardware watchdog and acknowledges arming before
candidate init executes. Its separate
mount namespace retains the bootstrap and FAT views through pivot. Its deadline
is 180 seconds. Only a durably synced confirmation matching the actual boot ID
and selected image permits magic-close. The agent records that confirmation
only after the image's splash is on FAT, so a failed splash publish leaves the
watchdog armed. Failure, deadline, or process death
leaves reset armed. Known-good boots do not require the host to be online.

The agent's existing managed-update reboot backstop selects its board before
opening a watchdog. Exact ARM DE10 identity uses the Cyclone V reset preparation;
exact AArch64 DE25 identity selects `/dev/watchdog0` and the stock `snps,dw-wdt`
resource at `0x10d00200`, without reset-register writes. DE25 resource, driver
and character-device identity must match sysfs, and the opened descriptor must
retain that device identity. Stable-boot stale disarm shares board/device
validation without writing DE10 reset registers; those writes remain confined
to reset arming.
Unknown/crossed boards do not open the timer. Existing fallback, timeout and
cancellation policy stays shared. This does not arm a timer around FPGA uploads
or qualify recovery from a blocked secure call. The separate
[healthy-system native expiry](../../../docs/validation/2026-11-08-de25-ordinary-dev-kit/stock-watchdog-reset.json)
establishes the stock reset path; changed-agent hardware acceptance is separate.

`appliance/store` owns bounded raw-image admission, immutable publication,
cross-process locking, checksummed state, consumed-trial selection, and
removal of unreferenced images after an upload has been verified. When the
release volume is short, the upload is verified on the mounted FESDATA3
volume, or a directory bind-mounted from it, before any image is deleted.
tmpfs and ramfs are not used. Factory, known-good, previous, pending, trial,
confirmed, the `boot.json` image and its fallback sidecar, images pinned in the
checksummed `kept.json` sidecar, and loop-backed images in the release store stay;
`POST /v1/update/delete` only removes unprotected stored images. A
volume that is still too small, or that has nowhere outside itself to verify
the upload, fails the stage with HTTP 507 `UPDATE_NO_SPACE`
(`insufficient release storage`). Without a qualifying spill no images are
deleted; after a verified spill, unprotected images may already have been
pruned before a remaining shortage is detected. Protected images stay intact,
with one exception. When pruning is not enough, `Stage` gives up the previous
image, which confirming the new image would drop anyway. It does so only when
that makes enough room, the known-good and factory images both verify, no
update, trial or rollback is pending, and the image is neither pinned nor
loop-backed. The boot fallback is first rewritten to the factory image, then
`state.json` stops naming the image, and only then is it deleted, so an
interruption leaves a bootable selection and a retry can finish the release.
Until the new image is confirmed, known-good and factory are the way back.
`internal/appliancedata` owns the optional FESDATA3 bind at agent startup.
The FES bootstrap owns fallback ordering, Linux mounts, loops, and the
watchdog. The bootstrap records its selected image in
`/media/fat/fogcast/releases/boot.json`; the native agent accepts that ticket only
for the current kernel boot ID and retained factory manifest. The adjacent
`boot-fallback.json` sidecar carries recovery metadata without extending the
three-field ticket schema consumed by older agents.

`internal/applianceupdate` uses the existing kit lease and coordinator transition.
Activation drains launch/development/input requests, stops the runtime so
battery saves persist, neutralizes peripherals, records pending selection, flushes
the HTTP response and requests reboot. During an unconfirmed trial these normal
operations are blocked; status, Stop, lease management and confirmation remain
available. A failed response/reboot leaves pending visible and releases admission
on the current known-good image. Confirmation requires actual native idle.
`internal/appliancesplash` checks the running image's idle core against
`idle_sha256` in its build-inputs and stages it under the release store.
Release admission keeps a 1 MiB margin plus room for that splash: an idle core
up to 8 MiB, its sidecar, and a same-directory temporary of the core, so an
accepted release can be confirmed. Confirmation first promotes the trial to
known-good in the release store without telling the watchdog, then atomically
replaces FAT `/idle.rbf`, and only then records the confirmation the watchdog
reads and clears the `boot.json` trial flag. A failed or cancelled publish
leaves the watchdog armed. A boot-ticket rewrite failure after the release
record is durable does not undo confirmation: admission opens, the error is
logged, and the rewrite is retried once on a later idle status read. A failed
splash publish can be retried by the same boot. If release pruning fails after
durable confirmation and boot-ticket handling, the error is logged but
admission still opens; another confirm retry safely retries pruning. A later
boot of that image, including one that is no longer a trial, republishes from
the running image's verified idle core even when the staged copy was removed.
An unconfirmed trial does not modify FAT, so watchdog fallback still programs
the previous splash. Factory fallback records the selected image and does not
itself write FAT; the agent publishes that image's splash when the non-trial
boot starts. U-Boot programs whatever is on FAT at the following boot.
Confirming a rollback writes the restored image's splash. Prune removes the
staged splash with the image. Status reports `fat_idle_sha256` and
`idle_sha256`. A non-trial splash repair failure is logged and returned in
`splash_warning` without hiding that status. On a normal boot
the software supervisor's admission question reads only the release state, not
the splash; it is asked several times a second during a software switch. A trial stays unconfirmed until
the publish succeeds.

The host uploads once and activates once. It resolves response loss by reading
authenticated boot/image identity, rediscovers a changed address using the existing
target ID, waits for startup lease cleanup, obtains a new lease and confirms only
the expected trial. The operator client does not add a UI or take over another
owner. The [operator guide](appliance-updates.md) describes routes and commands.

Host tests and a real isolated ext4-to-ext4 root-switch test cover this composition.
They do not establish physical watchdog reset or exact-image kit acceptance.

## Target image

Native Buildroot and rootfs assembly live in the FES `image/` recipe.
FogCast supplies the agent, kit, package selector (`cmd/target-image-lock`,
`internal/targetimage`) while FES owns external-artifact policy in
`image/build/native-inputs.toml`. FES adds its selected runtime revision to a
disposable assembly copy;
FogCast has no expected-runtime SHA constant. The explicit hardware diagnostic accepts
that concrete copy through `NATIVE_RUNTIME_INPUT_LOCK`.
FES produces:

- `image/build/output/target-image/native-dev/linux.img`: the reproducible native
  runtime candidate image.

The only image variant is `native-dev`. Its base-image software supervisor
starts the selected immutable runtime, agent and kit launcher group. It installs the locked splash/idle artifact
and the closed FES package set selected by
[the default profile](../../../profiles/native-integration-dev.toml): `fes.menu`,
`fes.pong`, `fes.zx81`, `fes.spectrum`,
`fes.ramtest`, `fes.atari-st`. ST retains its sealed firmware ROM map; firmware
is separately selected at launch. The selector also admits `fes.c64`, which has a frozen HIP
seal but stays out of the factory image until it has image acceptance. The menu package is idle firmware,
not a playable library entry. Image inclusion and selector admission do not
establish playability; [core status](../../../docs/core-status.md) records the
exact-artifact kit evidence.
The image selector validates and copies the closed `manifest.toml` and
`core.rbf` set, including `rom-map.json` for formats 3 and 4, beneath exact
package IDs. It separately retains factory video assets beneath
`/usr/share/mister-runtime/core-video-parts`. Its canonical `index.json` binds
each marked shell to one direct and one scanlines archive by profile, exact part
ID, relative path, size and digest. The selected `FES_VIDEO_PARTS_DIR` tree has
0555 directories and 0444 files. The selector rejects unlisted members,
symlinks, mutable objects and missing coverage of a selected video-marked shell,
then independently composes every indexed part against the exact shell before
copying its original producer archive bytes. Canonical core package members
and identities stay unchanged. Older unmarked package-only selections need no
video tree. A video-marked package must match the same exact shell profile as
the FES catalog and core-dev admission rules; unsupported markers fail closed.
The external `fes-core-video-parts.json` is byte-identical to the
installed index; both reproducible image passes retain and compare that record.
The installed selection copy and canonical build-input record bind the index
digest, each selected shell/profile/part/archive identity and its install path.
Image verification reconstructs the same projection from the closed installed
tree and the external selected index.
The selector
retains the external producer/package selections beside the image,
has no Main startup or legacy Menu-configuration helper, has no
`/dev/MiSTer_cmd` wait, and retains the same read-only root with volatile
`/run`, `/tmp`, and `/var/log`. Its build-input record identifies the runtime
commit, agent binary and idle RBF provenance. For each format-2, format-3, or
format-4 package selected, the record identifies the exact selection digest,
package and payload IDs, producer/schema revisions, and install path.
The verifier reconstructs that projection from the installed package and
external selection; it does not infer selection from cache or image contents.
The per-filesystem Buildroot copy retains the installed 0555 package directory
and 0444 member modes through image creation, then an external rootfs hook makes
only the copied directories removable when the fakeroot command exits. Before
reusing a retained Buildroot output, the image builder applies that same bounded
directory-only cleanup to its exact `target` copy. Image verification preserves
the sealed modes while checking them, then inode-binds its disposable extraction
root, rejects symlinked or mismatched package entries, makes only extracted
directories writable, and removes the tree without hiding verification or
cleanup failures.
Its QEMU
smoke proves only root filesystem and init packaging; it does not emulate FPGA
programming, prove target readiness, or establish game or development-RBF
support. Package playability is recorded per exact artifact in
[core status](../../../docs/core-status.md); the earlier Mega Drive
launch/input/Stop/relaunch gates belong to the retired raw-RBF lane. The image contains no development RBF at either production
path and relies on volatile `/tmp` staging for an admitted upload. Native
development-RBF loading is hardware-tested for the existing MiSTer-compatible
lifecycle. Exact hashes and dated physical observations are in
[native-development-rbf-baseline.md](hardware/native-development-rbf-baseline.md);
the retired lane's game baseline remains in
[native-megadrive-baseline.md](hardware/native-megadrive-baseline.md).

## Contained development RBF diagnostic

`POST /api/v1/session/development-rbf` sends one bounded raw upload through the
agent to protocol-2 `load_development_rbf` with `development-contained-v1`.
The runtime contains the FPGA, programs once and publishes a generation with
no core/system/package identity. It supplies no package ABI, media, video or
input guarantee. Stop restores the locked idle artifact. Ambiguous mutations
are observed once and never replayed. An actual recovery failure retains
`reboot_required`; a separately requested reboot is verified by changed boot
identity and fresh idle. On the native agent that marker is HTTP 200
`state=stopping`, `development=true`, and `recovery=reboot_required`, and only
when the session was already development and runtime Stop returned
`reboot_required`. A Stop reply that is still `starting`, or a lost Stop,
stays `failed` with `development` set and no `recovery`, and does not arm
`POST /v1/development/reboot`. The decision table is the FES
[soft-restart Path B](../../../docs/soft-restart-path-b.md) note. Development uploads remain volatile.

### Target kit ownership

The production target agent enforces a renewable kit lease across game and
native development sessions. Authenticated clients read `GET /v1/kit/lease`,
claim with `POST /v1/kit/claim` (`request_id`, `owner`, `purpose`), and carry the
returned secret in `X-FogCast-Kit-Lease` on every hardware mutation and input
CONNECT. Mesh content pull and link are hardware mutations on that list.
Node, slot, and source reads are not. Request IDs are random hexadecimal strings of at least 32 characters;
retries reuse the same ID. Cache transfer, status inspection, and
`GET /v2/hostless/identity/{game_id}` do not reserve the kit. A Stop
ends the current runtime session but retains ownership for another launch.
The host session service owns lifecycle mutations; the kit launcher never
creates a second hostless owner when the configured host is unavailable.

Renew and release use empty POST bodies at `/v1/kit/renew` and
`/v1/kit/release`. `POST /v1/kit/release` acknowledges revocation while cleanup
runs asynchronously (`revoking`). `POST /v1/kit/claim` and
`POST /v1/kit/local/claim` wait up to 2 seconds (bounded by the request
context) when the lease is transiently `revoking` and retry once after cleanup
settles to `free`, while still rejecting a `held` lease immediately with
`409 KIT_LEASE_BUSY`. The production lease lasts 90 seconds; active clients renew
before expiry. Expiry closes input streams and interrupts incomplete uploads,
then waits for admitted operations and invokes input neutralization and
runtime Stop. When `Stop` returns `BUSY` because another brief transition
(such as unleased `InspectCore`) holds the coordinator lock, lease cleanup
retries until the lock clears or the cleanup deadline expires rather than
blocking the lease, and `InspectCore` waits up to 2 seconds for a brief
in-flight transition to finish before returning `BUSY`. If initial peripheral neutralization fails before Stop and Stop
then reaches idle, lease cleanup retries peripheral neutralization once against
that idle state before blocking the lease; unconfirmed input or unrecovered
close failures still block. Ownership becomes available only after successful
cleanup; failed recovery leaves it blocked. Agent startup performs the same
cleanup.
The retained uinput device survives lease release. Its event records follow the
target's native `input_event` (16 bytes on ARMv7, 24 on AArch64): a refused write
keeps the button tracked as pressed, and then blocks this cleanup.

Signal cancellation stops agent serving before deferred lease cleanup. The
Coordinator operation lifetime remains live until lease Close has drained
admitted requests and performed its owned Stop, then is canceled before the
remaining runtime dependencies are destroyed. Shutdown Stop retains its existing
five-second deadline and lease Close its existing thirty-second bound. Signal
cancellation cannot pre-cancel that cleanup operation; request and lease
cancellation still fence admission, and ordinary operation deadlines remain.

An operator using the configured bearer credential may explicitly request
`POST /v1/kit/takeover` with `request_id`, `owner`, `purpose`,
`expected_generation`, and a nonempty `reason`. Takeover revokes the previous
lease through the same cleanup path; it never aborts FPGA programming halfway
through a transition. Clients retry a busy takeover using the same request ID.
Old lease credentials cannot stop or send input to the replacement owner.
This protects agent API operations; direct root SSH or runtime socket access
remains outside agent admission.

### Target maintenance ownership

`GET /v1/kit/maintenance` reports a public boot-scoped operation. An authenticated
`POST /v1/kit/maintenance/start` carries an owned ordinary kit grant and
`request_id`/`purpose`. The existing lease manager drains admitted operations,
neutralizes peripherals and stops through its existing runtime cleanup. It
persists the reservation before changing admission; only `ready` authorizes a
software transaction. Runtime-unreachable cleanup is a maintenance failure.

The private `/run/fogcast/kit-maintenance.json` retains the operation, generation,
boot ID and reservation credential across agent replacement on the same boot.
Public responses omit stored credentials. Ordinary claim, takeover, renewal and
mutation cannot bypass maintenance; kit-local launches share the same manager.
The host connection reports maintenance as busy with its owner and a maintenance
message, and blocked reservations as recovery-required, even while runtime idle
health is ready. Endpoint adoption accepts those lease states without granting
ownership and drops a stale local grant, so the kit stays busy or
recovery-required instead of looking disconnected.
Maintenance status returns unavailable until its persisted marker loads; it
never reports absent ownership during startup. A surviving active marker is
fenced before replacement-agent startup cleanup,
so startup never temporarily reopens execution. When `mister-agent` is started
by the base software supervisor for a planned bundle replacement
(`FES_SOFTWARE_REQUEST` matching the active same-boot `ready` marker's
operation, owner, purpose, and start credential), startup moves the on-disk
marker to `preparing` while keeping the lease in `maintenance`, and returns it
to `ready` once idle cleanup succeeds; any mismatch, non-`ready` marker,
unexpected restart, or cleanup failure still fences the marker to `blocked`
(`recovery-required`). When the supervisor exhausts activation recovery and
transitions an operation to `blocked`, it explicitly calls `POST /block`
(`BlockMaintenance`) on the local admission socket (retrying on subsequent
ticks if transient) to fence the reservation to `blocked` / `recovery-required`.
Failed/corrupt state remains blocked rather than granting an automatic takeover.

`POST /v1/kit/maintenance/resume` and `/v1/kit/maintenance/end` carry the reservation
credential plus `operation_id`/`expected_generation`. Resume explicitly rechecks
idle before marking the same reservation ready. End rechecks idle before opening
ordinary admission. A completed private receipt supports lost-response
reconciliation; stale credentials cannot end a newer reservation.

Diagnostics use private hosts and immutable software bundles; returning to a
prior bundle requires explicit generation-checked activation.

Marker transitions take `/run/fogcast/kit-maintenance.lock`. The replacement
agent loads its marker asynchronously while ordinary admission stays revoking,
allowing process health to respond without claiming the kit. The agent's
`--print-maintenance-contract` flag exits without initialization and prints
`fes-kit-maintenance-v1`.

## Host kit lease

The production service owns a renewable target kit lease, shared explicitly
with its game/development client and target input bridge (including CONNECT).
The first hardware mutation claims ownership. A core-package launch whose
target claim is refused with `KIT_LEASE_BUSY` is returned as HTTP 409 with
that code and a fixed ownership message.
Mesh content pull is one of
those acquiring mutations, so a fresh session's first FPGA mesh launch on a
free kit claims before Ensure. Mesh content link requires the grant already
held. Renewal runs every 20 seconds
against the target's 90-second timeout. A renewal without an answer within
5 seconds, or with a retryable server error, is repeated 3 seconds later while
the last confirmed local expiry has not passed, because a kit that is storing a
large game can stay silent for tens of seconds. A failed attempt never extends
that expiry. A denial, a malformed reply, or a changed token or generation
invalidates the grant at once. Client expiry uses the returned
remaining duration and local monotonic time, so a kit without an RTC works;
request round-trip time counts against that duration. Status and cache transfers do not claim
hardware. Discovery's initial grant snapshot and local status grant resumption
honor the request context while another lease operation holds the lock.
Cancellation there does not alter the grant or mark an active connection
disconnected. After an ownership reply, reconciliation finishes even if the
request is canceled so a changed generation cannot leave stale authority.
Stop, input detach and reboot require an existing grant and never
claim someone else's active session. Replacement operations retain the grant.
Explicit public Stop (empty body, or `retain_lease` false) releases its grant
after input/media/hardware cleanup. Sofa Soft-stop sets `retain_lease` true on
that same route and keeps the grant after idle cleanup. An idle selected-target
change may drop that client; the retained grant stays reachable for a later
explicit Stop. An already-idle explicit Stop still attempts that release when
the newly selected target's probe or Stop fails. A Soft-stopped legacy
non-package fpga_native session keeps its execution label and is still
already idle for that release. Soft-stop `retain_lease` still keeps the grants.
Invalidating one target removes only that client's retained grant. A release
that fails leaves that grant retained so the next explicit Stop can retry it. Replacement Stop retains ownership for the next launch.
Explicit release leaves a retained grant held when that lease still backs a
remaining play, so Soft-stop, relaunch, and an explicit stop of another target
do not revoke the live session. A failed explicit Stop of that surviving play
still releases the other idle grants. The tenfoot shell's rooms Soft-stop (now-playing B, Esc, Backspace, or s) is
the retain request and keeps the grant while the shell stays up. Kit Select+Start
is the library session's completed exit on that same route: `retain_lease` false
with the captured play. A package play sends its session and target identities,
package ID and generation, even when the restarted agent reports no game ID.
Stop rejects a changed generation before input teardown. If an unidentified
package has a pending ZX81 SAVE, Stop keeps the machine running because the
captured bytes have no durable game binding. A play without a package sends the session id, launch flight, game, and target; a
missing flight is not posted as an empty body, because an unbound stop would
release whatever play is foreground at admission. Idle cleanup releases that
play's grant. A bound stop releases only its target, so a grant retained by
an earlier Soft-stop of another target stays tracked until shell exit or
Release kit. A Select+Start queued while input is in flight keeps the play captured at chord time and does not
stop a replacement observed before the reply. A release that fails after the
play is already idle retries the idle-grant release; a failure that leaves the
original play running retries the bound stop. Unpaired sofa Soft-stop
still retains. Guide settings
includes **Release kit**. Confirm posts that same idle release and leaves the
menu open, so the host stops renewal and does not claim the kit again while
the menu remains up. The shell does not start a game while that release is
still in flight, including after settings closes. A running game keeps settings closed, so that row does
not release during play. Start, Q, or
closing the window waits for an in-flight Soft-stop, then releases that idle
grant. A confirmed idle service gets an empty-body Stop. When a play still
survives, the shell posts `release_idle` so idle grants drop without stopping
that play. A failed release is retried before the shell exits.
Application shutdown releases its grants after input/session cleanup.

When the kit host stops, it first cancels its scans, fails the reads under way
on network shares and detaches every share (`Service.StopReading`). It reads
the folders that it serves through FUSE itself, and a thread left waiting for
its own answer would keep the ended process from going away.

Tenfoot shows foreign lease ownership from the
paired host's `/api/v1/health` target connection (`busy` plus owner). Tenfoot
uses this paired response with the launcher bearer; it does not query the
target agent's `/v1/kit/lease`, which requires the separate agent token.
Shutdown cleanup first checks local ownership: it invokes Service.Stop only for
a foreground target with a held grant. Clean
idle after explicit Stop and never-owned idle skip the target Stop, while a
lost or foreign target grant fails closed. Once admitted, shutdown uses the
existing Stop timeout, retry, recovery, and error-propagation behavior.

A renewal error or expired grant invalidates local ownership and stops renewal.
The host does not automatically take over or fall back to an unguarded target
when lease endpoints are unavailable. An operator must inspect ownership and
start a fresh application session after lease loss. The target owns timeout,
revocation and serialized physical cleanup; host lease tokens stay in memory.

## Target identity and reconnection

Each named host target may have a persistent `target_id`, a lowercase UUID copied
into the target's private agent configuration during media provisioning. Legacy
`base_url`/`token` configurations may also carry a top-level `target_id`. Target
settings expose the ID without exposing the bearer credential. An explicit
`PATCH /api/v1/library/settings` with `{"prepare_target":"dev"}` creates and
atomically saves an ID only when that named target has none. Normal settings
updates and target renames preserve it. Preparing an ID requires a writable
private canonical config via `PATCH /api/v1/library/settings` (`prepare_target`).

The agent uses the configured identity, or persists one in
`/media/fat/fogcast/target-id` when no identity is configured. A regular file
of exactly 0 bytes, which a power loss soon after the first start can leave on
FAT, counts as missing and gets a new ID. Any other invalid content stays as it
is and turns discovery off. Authenticated
health reports it; anonymous health omits it. Advertisement runs independently
of HTTP startup, waits for an addressed multicast interface, and recreates its
listeners when interfaces or addresses change. Failed setup retries with capped
backoff. This handles the kit starting its agent before Ethernet is ready.
DNS-SD TXT keeps `protocol` and `target_id`. It also carries `node_id` (the
same stable id; the agent does not mint a second one), `mesh` (`major.minor`,
currently `1.0`), and `cap` (a capability bag). The kit bag advertises Execute
`fpga_native` and DisplaySink, plus InputSource for the kit's local pad path.
ABI or package-family suffixes are included only when the advertiser knows
them; the agent omits them because it does not inventory packages before
announcing, and an empty list is not a claim that any RBF runs. Encode
refuses a `cap` value longer than 251 octets, and parse marks that bag
unusable, so `cap=` stays inside one DNS TXT character-string of 255 octets.
DisplaySink
means the node can present. It is not HDMI or ADV liveness, and a host preview
is not this capability. Catalog, Content, Shell, and Coordinator are omitted.
The advertisement carries no credentials, title list, or lease secret. A `ttl`
key is parsed when a peer sends one and is not emitted here; the protocol
strawman leaves the seconds unsigned. Parsed TTL silence is absence for a
future placement choice only and does not release the kit lease. Phase 0
announcements that omit `mesh` stay directly bindable. The host collects those
announcements into an in-memory node inventory (`node_id`, mesh version, and
the `cap` bag) and serves it at `GET /api/v1/mesh/nodes`. The inventory has
one row per node id. Instances of one node at one address (the same kit
seen on two host interfaces) are one row; when the browse window's
instances of a node id name more than one address, the row carries
`address_conflict: true` and no `address`, and uniqueness is checked on
every instance before the rows are collapsed. The monitor observes these
advertisements even when the selected target has no Phase 0 binding. It scans
on the first health tick and then at most once every 10 seconds, independently
of the one-second health retry cadence. A browse error keeps the previous rows. The inventory does
not adopt an endpoint, claim a lease, or make a title Ready. A later browse
that no longer sees a node, including a node that omitted `ttl`, drops that
row only. A mesh major other than 1 does not remove that direct bind; a
session that needs the mesh contract fails closed on that major. A random service instance and hostname distinguish
cloned identities on the same link; the persistent TXT identity remains stable
across reboots.

The host's selected-target monitor probes authenticated health, adopts the
advertised endpoint, reads kit lease ownership, then reads status before it
publishes `ready`. A kernel `boot_id` alone cannot identify a restarted agent
process. If a previously observed or locally held lease disappears or changes
generation, the host drops that target's cached play record and reconciles
against the returned status. This also covers a launch after an idle monitor
snapshot, followed by an agent restart before the next probe. A fresh host
follows the same bounded admission path without assuming
the agent's old process state.

Host-side content identity lives in `internal/meshcontent`.
`fogcast.ProjectMeshLibrary` projects the host library already stored
into that catalog shape: described package id and ABI, the household
firmware digest when that slot is required, the selected primary-media
digest, and named expansion digests. Stored SHA-256 strings pass
through `FromSHA256`. Primary media uses `PrimarySourceID`: the
format-3 source `MediaID`, which the executor records as
`SourceSHA256`. That id is not the post-link `ProgrammedSHA256`.
`MeshExpansion.Digest` is the slot-bytes digest, SHA-256 of the
expansion slot's own bytes (`expansion.Manifest.CartSHA256`). It is
not `Asset.ID`, not the archive `media_id`, and not
`ProgrammedSHA256`. `ExpansionSlotBytesID` names that digest. The
projection does not hash files again and does not link expansion bytes.
A package-backed title browses under its core id without the namespace
(`fes.coleco` is `coleco`, `fes.riscv` is `riscv`, a `community.foo.bar`
core is `foo-bar`) while its catalog storage platform remains `fpga`; no core
is listed by name. A ROM-less entry needs only the package/ABI slot.
A title that cannot be named is skipped. A catalog entry names the
title id (a catalog game id: lowercase ASCII slug), one execute kind,
and the required slots. A launchable `fpga_native` entry requires a
package/ABI slot. BIOS and expansion content-ids are optional. A
content-id is the unsigned strawman `sha256:` plus 64
lowercase hex of that slot's bytes. Deano has not locked the algorithm.
The package/ABI slot is the described package id and ABI, not a
content-id of an RBF. `PackageABI.Major` is that ABI's major, not the
mesh protocol major. `ReadyHere` requires that package id and an
eligible ABI id and major before it reports Ready. Package id alone is
not eligibility.

`Service.MeshBackendLibrary` reads the existing local catalog and projects
package titles through the same helper as placement.
`ProjectMeshBackendLibrary` groups entries by catalog game id,
deduplicates repeated content ids, and annotates observed node candidates.
The library projection reads package and ABI facts from the configured
`[[targets]]` address, the enrolled origin as written in config. That
read is cached on the library path and times out with the placement
node-document deadline. `GET /api/v1/library/titles` does not send the
agent token to a discovered or reconciled address. The library client
does not follow redirects, so a 3xx is a failed read and does not
forward that token. Hostname and IP-literal reads each use their own
direct transport, so `HTTP_PROXY` does not receive the bearer. A configured hostname is resolved once per process
and later library reads dial only that pinned IP, keeping the configured
Host header. That lookup and the document read share one placement
node-document deadline. If a later lookup drops that IP, no bearer is sent and the
node is unavailable with `node moved; re-pair or confirm the new address`.
The pin is not persisted (#396). An IP literal is dialed as written. A failed or missing
read leaves the FPGA candidate unavailable (`package unavailable on node`). A missing, retained, conflicting, or mesh-major-incompatible
advertisement is unavailable. An option carries an explicit reason when no
inventory node can run it (`no advertised executor in inventory` or `no compatible
executor in inventory`); each node candidate carries its own reason.
`GET /api/v1/library/titles` serves `MeshLibraryTitles` of that
projection. The route does not select a backend or assert composition
Ready. `content_sources[].node_ids` stays empty until #396; the
projection does not read node-document `content_ids`. If `FromSHA256` rejects
a stored digest, the title is skipped with `<slot> digest is not a stored
sha256`. A built
id that is not canonical `sha256:` text skips it with `<slot> content
id is malformed`. The title is not dropped without a reason. When the
local catalog cannot be read the route returns 500 and does not answer
an empty title list.

`meshcontent.Ensure` is the host ensure step. It takes one projected
entry and the executor the session is already bound to. Each required
content-id comes back Present, Checking (mid-pull), or Missing. A
required id that is missing and has no source is
`ErrContentMissingNoSource`. A Checking slot is not pulled again. A
pull that finishes Missing is `ErrContentPullFailed`.
`Result.Execute` stays false while any required slot is Checking or
the executor's ABI id and major are not eligible, and Launch returns
before the existing execute path. Expansion content-ids stay separate
and are linked by `Executor.LinkExpansion` only when every required
sibling is Present and the package ABI is eligible. A sibling that is
Checking or Missing is not linked. The same expansion name and
content-id may be linked again; that call is a no-op. Ensure does not
roll back a link that already succeeded. The host does not pre-link
them and does not program the FPGA. Ensure does not choose a node,
does not pull onto a node the session did not bind, and does not
release or change a lease. It also does not pull unless the caller
reports an owned binding that is not in use (`ErrLeaseNotFree`).

`LaunchOn` admits the request first, with the seam on or off. A
canceled context or a malformed game id returns before the core-entry
lookup, so that request does not pull and does not read the catalog
for the launch. When a mesh session is installed, it then takes one
launch snapshot: target name, TargetID, address, enabled state, the
captured client, the bound
node id, and the catalog row Ensure will check (package, ABI, media,
firmware, ROM, and expansion slots). Ensure runs against that snapshot.
Two-ROM source snapshots (`captureTwoROMSources`) select packages by inspecting
the installed descriptor for `Format == 4` with two ROMs rather than matching a
literal core ID.
When that launch asked for placement, `meshplace.Place` runs after the
snapshot and before Ensure. A selection of the bound executor is
recorded on the session. A selection of another FPGA kit claims that
kit's lease and rebinds the session, then Ensure and bind use that
kit. A conflict returns before the rebind. A launch that did not
ask does not call Place, and a launch that names a target does not ask.
A known target that is already disabled is refused before Ensure. An
implicit target with an empty TargetID is the bound node only when its
name is that node. Otherwise Ensure returns `ErrUnboundNode` and does
not pull. When mesh ensure is on, an explicit FPGA `LaunchOn` whose kit is not the
executor already installed dials that kit and Ensures there. Before
Ensure, the snapshot stores that kit's client. Open creates a client
only for the selected target, so an explicit sibling that does not yet
have one is opened with the target client factory and captured on the
snapshot. The lease claim uses that client. A factory that cannot open
it returns before Ensure and does not pull. Readiness
keeps the selected-target session. That snapshot's executor is the
dial, so a later change of the selected session does not by itself
fail revalidation; the named kit's address, TargetID, and enabled flag
still do. A dial that does not return that kit's node leaves the
installed executor in the snapshot, and Ensure returns `ErrUnboundNode`
without pulling on it. A launchable FPGA entry that the foreign-kit
check would deny is rejected
before Ensure. For an FPGA entry, LeaseFree is the session-owned kit
grant and its generation. InUse is the Phase 1 busy connection: another
session holds that kit. A fresh session does not yet hold a grant.
Content pull is the lease-acquiring mutation: when that kit is free,
Launch claims the session grant before Ensure, and Ensure then sees
LeaseFree. A grant claimed in that call is released when Ensure does
not start execution. A grant the session already held stays held. A
held or denied claim is `KIT_LEASE_DENIED`. A held grant whose observed
generation differs fails closed before any pull, and that observation
is the selected connection only when the launch executes on that kit.

Ready for rooms and `GET /api/v1/games` uses that same grant when a mesh
session is installed. An unleased kit is free only when the bound
node's client can claim the pull. A lost or closed grant is not free.
A client for a different kit is not used. A foreign holder is not
Ready. Ensure's own LeaseFree is unchanged: a free kit is not owned
until the content pull claims it. Slot and source reads for that view
are one batch per request (`GET /v1/mesh/content/slots`), with a one
second snapshot on the host client. Each read has a deadline. A
transport failure is `CONTENT_UNREACHABLE`, not missing content.

Immediately before execute, and while lifecycle admission is held,
`revalidateLaunchSnapshot` compares that snapshot with live state. Any
difference — target disabled or removed, address or TargetID changed,
selection changed on an implicit launch, bound node changed, catalog
composition changed, or a different live client at the same address
and TargetID — returns `ErrLaunchSnapshot` and does not install a
client. A match binds the captured client. Launch does not overwrite
a different live client. With the seam off, a launch that did not rebind leaves
the target live: bind resolves the selected target under the target
lock at bind time. A placement rebind keeps the claimed kit pinned
through that bind.

A Checking slot waits up to the service checking timeout, which
defaults to 30 seconds and is clamped at two minutes
(`SetMeshCheckingTimeout`). The caller's cancel returns immediately.
The timeout returns `ErrCheckingTimeout`. Session launch maps
missing-with-no-source and a slot that ends Missing to
`CONTENT_MISSING` (422), a failed pull to `CONTENT_PULL_FAILED` (422),
a failed link to `CONTENT_LINK_FAILED` (422), a slot read that does not
complete to `CONTENT_UNREACHABLE` (503), an ABI the executor cannot run
to `ABI_INELIGIBLE` (409), a checking timeout to
`CONTENT_CHECKING_TIMEOUT` (504), and an unowned or denied lease to
`KIT_LEASE_DENIED` (403). `CONTENT_CHECKING` (409) remains the mapping
for Ensure's in-progress block. Launch always waits with a positive
timeout, so that 409 is not produced by
`POST /api/v1/session/launch`; the timeout wins. Ensure with a zero
checking timeout can still return the block.

The executor on the kit is `kitcontent.Store` in the target agent.
It holds one content-id per object, pulls bytes from a content source
on that kit, and links expansion slot-bytes there without folding them
into primary media or a programmed image. Pull honors the caller's
context and deletes a partial file on cancel or failure, so that file
is not Present. The agent serves that store at `/v1/mesh/content/*`
for the node's id. Opening the store does not create directories under
the media root; the first pull or link does. A partial file left by a
crashed pull is removed when the store opens. A pull refuses to start
when free space is under 32 MiB or the object store is already at 2 GiB.
Pull and link require the current kit lease. A link failure is
`CONTENT_LINK_FAILED`. A kit lease rejection of pull or link is
`KIT_LEASE_DENIED` on the host, not a failed copy. A canceled pull is
logged on the kit. Node, slot, slots, and source reads remain available
to other clients. The host authorizes pull as a lease-acquiring
mutation and link as a mutation that needs the grant already held,
including when the remote base URL has a path prefix. When a session
installs a remote executor, the authorizer is the client for the bound
node. Those routes drive the kit store.
They are not an Ensure-result document. The host installs the executor
only when `SetMeshExecuteSession` is called, so Phase 0 and Phase 1
launch stay on the existing path. The store does not program the FPGA.
Production `fogcast-api` and the `fogcast` CLI call `EnableMeshContent`
after open. `[mesh] ensure` defaults off, so that call leaves the seam
off until the operator sets `ensure = true`. The default stays off
until #177 (legacy fallback when the source does not advertise) and
#172 (kit home host) land. The agent installs a
launcher-backed content source unless `mesh_content = false`, which
restores a nil source and an empty ABI list. An empty ABI list also
makes that kit ineligible for production placement. With the switch on, the
node document's ABIs and package ids are read from installed package
manifests when that document is served. A directory named with the
64-hex package id, or with a Stage publication
`<package-id>-<token>`, contributes that package id. A package staged
after the agent starts is included on the next read, and a removed
stage is left out. The host re-reads that document when it asks the
bound executor for package ids or eligible ABIs, and keeps the previous
lists when the read fails. An empty ABI list
is not eligibility. A nil content source advertises nothing. When the
source is the launcher credential, the kit sends its own target id on
`GET /api/v1/mesh/content/source` and `GET /api/v1/mesh/content/object`.
The host admits those two GETs for any enabled configured kit that
presents a valid launcher bearer. They do not require that kit to be
paired to the presented bearer or to be the foreground selected target.
Other launcher operations require the requesting kit to be the bearer's
paired kit; session ownership, not selection, then gates stop, status,
and input (see the kit-only host description above).
A pull still caps each write at `min(quota-used, free-reserve)`, re-reads free
space while copying, and counts `partial/` bytes toward the 2 GiB
quota. A failed dial leaves the host seam off, so Phase 0 and Phase 1
launch continue. When the selected target's name, address, agent token,
node id, or enabled flag no longer matches the dial that installed the
executor, that session is dropped and the new endpoint is dialed.
Until that dial succeeds, readiness stays on the Phase 0 and Phase 1
path instead of the previous kit.

The projection is not a host route. JSON tags stay on the host catalog
shape. Ensure results have no JSON tags. `GET /api/v1/mesh/nodes` does
not call `ReadyHere` or `Ensure`. `POST /api/v1/session/launch` calls
Ensure only when `SetMeshExecuteSession` installed a session; otherwise
Phase 0 and Phase 1 launch are unchanged.

When that session is installed, `GET /api/v1/games` calls `ReadyHere`
through `discovery.ReadyForBoundExecutor`. Rooms Ready and Play follow
that result. A title is Ready here only when this shell has an Execute
binding, every required slot is Present on that executor, the lease is
free for this session, and the mesh-protocol major is compatible.
Bytes that exist only on a distant node are not Ready. The games row
then carries `ready_here`
false, `ready_block` (the ReadyHere block), and `next_action`. A true
`ready_here` still applies the catalog gates (`source_offline`,
missing firmware, ROM, or expansion, and the rest), so Play is not
offered when the source root is offline.

When a placement ask is installed, or production placement builds
one, that same games read runs
`meshplace.Place` for each projected title and writes `placement`
(`selected`, `unresolved`, or `fail_closed`). The read uses the
candidates on the ask. Building the production ask may read a kit's
content node document; the read does not record the decision, does
not claim a lease, and does not launch. `selected` leaves this Ready result in
place, so Play stays the existing launch and does not ask which
machine. When that selection names a kit this host already sees in
use, Ready is cleared to `lease_held` so Confirm does not launch and
does not take the lease. `unresolved` and `fail_closed` clear Ready
when the row would otherwise be Ready here. The block is `placement_unresolved` or
`placement_fail_closed`, and `next_action` is `unavailable`. Rooms
Confirm does not launch and does not pick a node. Those two blocks
are codes, not a new sofa sentence. Edition Needs a choice, version
skew, and in use keep their own blocks when those already explain the
row. An Execute advertisement does not grant Ready. A capture preview
is not a DisplaySink on this read. No ask leaves Phase 2 Ready
unchanged.

| `next_action` | `ready_block` |
| --- | --- |
| `wait` | `ensure_in_progress` |
| `supply_content` | `content_missing` |
| `fetch_here` | `distant` |
| `wait_for_lease` | `lease_held` |
| `resolve_version` | `version_skew` |
| `bind_executor` | `no_capable_executor` |
| `browse` | `browse_only` |
| `unavailable` | `invalid`, `placement_unresolved`, `placement_fail_closed`, and any other block |

A slot mid-pull is Checking (`ready_block` `ensure_in_progress`,
`next_action` `wait`). Rooms show that as Unavailable or Checking and
do not Play.
`launchable` stays the platform and package gate from
`enrichLaunchable`, so a firmware-ready Coleco or ZX81 package is not
reclassified as browse-only.

When the session is not installed, `ready_here`, `ready_block`, and
`next_action` are omitted. `placement` is omitted too, unless
production placement is on and the host projects that title: then the
row carries `placement` alone.
Phase 0 and Phase 1 Ready stays composition against the bound executor:
Coleco and ZX81 packages stay Ready and launch as they do now. A neighbor
Execute advertisement still does not grant Ready.

The host authenticates health at its configured or last validated endpoint. A
legacy address-only target can bind a discovery-capable agent's existing ID
through the same private write path. A bound target may resolve matching
`_fogcast._tcp.local.` DNS-SD announcements after a read-only connection failure.
Health must confirm the expected ID and API version before endpoint adoption;
HTTP redirects are rejected. One DNS-SD instance may publish multiple addresses,
but multiple distinct matching instances/endpoints are ambiguous and are not
chosen automatically. Discovered DHCP addresses stay in memory.

The service's existing lifecycle admission serializes validation with launch,
Stop and development operations. A one-second host monitor provides retry
opportunities; failed lookups back off for 1, 2, 4, 8 and then 15 seconds.
Individual health probes and multicast browse windows are bounded and cancellable.
If the initial 750 ms health probe times out and the one-second browse either
times out or completes with no candidates, the host checks the same endpoint
once more. This read
uses the existing 750 ms probe limit within the caller's deadline. It lets
a kit respond just after FPGA programming while preserving target identity,
API version, ownership and status checks. Ambiguous results never trigger it.
Browse is stopped with cancel when its deadline expires, so the DNS-SD packet readers exit.
Settings changes cancel an in-progress lookup, and shutdown cancels and joins the
monitor before releasing leases. Development recovery first programs idle on
the current boot. It starts a board reboot only when that idle program fails,
then uses the same read-only validation while retaining its existing lifecycle
admission. A soft reboot after FPGA or HPS activity can leave the kit
unreachable; if idle recovery still reports `reboot_required`, use a hard
power cycle.

Endpoint adoption reads public lease ownership and runtime status before reporting
ready. `maintenance` and `recovery-required` are accepted lease states. Adoption
does not grant ownership for them, and it invalidates a stale local grant.
The shared host lease object moves game requests, lease renewal, input
attach and input CONNECT to the validated endpoint. On an unchanged boot, a
locally held grant is retained only when its live generation still matches the
agent. An address change closes that target's old local input stream without
replaying held input; the user can attach input again through the existing
session action. On a changed boot or lost grant the host forgets that target's
old grant and session and closes its local input handle without remote Stop,
release, or input cleanup. Sibling target input attachments stay intact. A new user
launch may claim a free lease; discovery never claims or takes over a kit, and
never replays a launch, upload, Stop, reboot, or input operation.

The existing public health response includes `target.connection`; status responses
include `connection`, including unavailable responses. Its states are
`disconnected`, `connecting`, `ready`, `active`, `busy`, `version_mismatch`
and `recovery-required`,
separate from runtime/game state. Busy responses include the public owner label.
Named session reads, launches, Stops and lease checks resolve the configured
target by name. Each configured target keeps its own client, connection
observation and lookup backoff. An unavailable target reports its own configured
address and target ID; it never reuses another target's observation.
Settings edits clear the affected target's cached connection and lookup backoff
when its name, identity, enabled state, address or credential changes. An
explicit named Stop runs the same identity-checked discovery and ownership
admission for a sibling target, ignoring only the retry backoff; it does not
retry the Stop mutation.
Busy means another session holds the kit lease, or the kit is reserved for
software maintenance. Tenfoot rooms show a Ready
FPGA title aimed at that kit as Unavailable, with the copy "In use" /
"Someone else is playing on this machine. You can play when they're done."
Confirm explains and does not launch. Library and detail Confirm
apply that gate only after catalog blocks: a title missing Coleco BIOS still
opens the title firmware picker, and any other catalog block keeps its
own copy. Firmware import posts host library endpoints and does not claim
the kit. Rooms leave those destinations unchanged because a foreign lease
applies only to a Ready FPGA title. `POST /api/v1/session/launch` returns the
existing lease denial, without claiming, when that launch would use the busy
kit. A launch aimed at a different target can still proceed. That named target
is the client used for the load. The shell that holds the grant,
including after Soft-stop, stays ready and keeps Phase 0 Play. Generation
takeover remains `POST /v1/kit/takeover`.
Tenfoot target views show this state. Manual addresses remain
usable where multicast is unavailable. This path has host/fake-peer regression
coverage; physical reboot and DHCP acceptance belongs to the selected FES image.

## Native kit launcher

The kit UI is `fogcast-tenfoot -gfx menu-display`. The base-image
supervisor starts it after the runtime and agent, and starts the kit host during
activation so the launcher can check for an existing session before its first
frame. `ui/launcherconfig` reads the
provisioned `launcher.json` (`api`, `token`, `target_id`) and ignores keys left
by the removed grid launcher. The bundle's `bin/fogcast-kit` is
`cmd/fogcast-api` built under the kit's name: `fogcast-kit host` is the kit's
FogCast host ([kit mode](#kit-mode)), and `--print-kit-ui` still prints
`tenfoot` for bases whose supervisor probes it before starting the launcher.

The DE10-Nano has two CPUs, and room callbacks run against a wall-clock
budget. Room covers use their own workers.

`POST /v1/launcher/pairing` updates the fixed
`/media/fat/fogcast/launcher.json` through the authenticated target agent. It
requires the current kit lease, software and image admission, a ready idle
runtime and no kit-local core. The shared `launcherconfig` validator checks the
host origin, distinct launcher bearer and unchanged target UUID. The handler
serializes writes, checks any existing private regular file's identity, and
uses `atomicwrite` to sync and replace it. Its response contains the saved
digest and `restart_required`, never credentials. A normal reboot applies the
pairing; the handler does not restart processes or alter a running session.
FES `scripts/prepare_launcher.py --apply` uses the existing lease client to
perform setup, with `--host-port` available for a dedicated host listener.

A paired, authenticated host listener serves a restricted set of existing
library, artwork, and session operations. On bundles advertising `kit-host`,
the supervisor passes `-api http://127.0.0.1:8787 -kit-host` to tenfoot. This
client uses the unpaired loopback API without saved paired credentials and does
not serve an embedded catalog. Its installed-core shelf reads the host package
inventory. When target health first becomes ready or recovers, tenfoot refreshes
its installed-core cache and the visible Home room's kit and library data. A
successful empty startup inventory does not remain cached after that transition;
unchanged ready health does not poll inventory. Suspended Home rooms refresh
both sources when resumed, preserving their instance and selection. Core and
local cartridge selections are resolved into host
catalog entries through `POST /api/v1/library/local-core-entry`, then use the
host session launch and Stop paths. Every request names the installed packages
to try (`package_ids`), best first. The host uses the first that takes the
game's file (`Service.KitHostEntryFrom`): a WHDLoad game skips an Amiga with
Kickstart 1.3, for example. Play offers every installed core of the game's
system, with the one highlighted in Game Info's Play on list first; a system
page offers only its chosen model. Play also sends `any_copy`, because the player
chose a game and not a file: the host tries every copy of it in the system's
games folders on the first core before the next one (`Service.gameCopies`,
WHDLoad packages last), and one that can't be prepared gives way to the next
copy, then to the next core. A copy on a core where it is hidden (see
"Windowed game queries") is tried after all others. A system page starts the
file the player chose.
A refusal shows in the launch box; for a WHDLoad game it names an installed
Amiga that can start it, or else the one to install.
For a scanned folder game (any system, including starter games), tenfoot picks
the installed core whose package boots one cartridge image or loads a
tape or disk (the kit inventory's `cartridge` flag: `corepackage.TakesCartridge`,
or `protocol.FolderMedia`, a computer's cassette unit such as the ZX81's `.p`
and `.o` or the Spectrum's tapes and snapshots, and its first disk drive, such
as the Atari ST's `.st` or the C64's `.d64`, or a disc: `protocol.StartsFromCD`
and `protocol.DeclaresDreamcast`) and which plays the game's system, preferring FES-native cores, then core id. A core plays its catalog `system`, and also a system whose row in
`systems` names that one in `PlayedBy` when the core's catalog
`media_profile.extensions` cover the row's file types (`systems.Played`): a `gb`
core that takes `.gbc` files plays the Game Boy Color folder too. A disc that
the host streams (`protocol.IsDirectCDPlatform`) needs no file type there: a
`pce` core plays the PC Engine CD folder. Rooms read the same list as `systems`
in `room.core_presentations()` and in the core rows of `catalog.snapshot`, by
which the setup steps match the games found to a core. When no installed core matches, tenfoot refreshes its inventory at most
every 30 seconds before reporting that the system is missing. Library rows carry
`kit_cartridge` for scanned games a kit host can prepare this way, and the
Play-on list counts such a game as ready on an installed core with the
`cartridge` flag (read from `kit.cores` at most every 30 seconds). While Home is
open it asks `library.releases` for the page shown again when the catalog
entries change (`systems.generation`; they can be saved after the menu starts)
or when that `kit.cores` read finds other cores (`play_on.update`), and the old
words stay up until the answer. Home reads both afresh on resume. The system
view of such a core lists the scanned games of the systems it plays (library
rows by `system`, not core entries) and starts the focused one on the chosen model
with `session.launch_cartridge(game_id, core_id)`, which prepares the entry with
that core's package. If tenfoot does not know that core yet (it was installed
after tenfoot last read its inventory), that Start reads the inventory again
and then starts the game. A refusal shows in the launch box with the host's
reason, where retry prepares the same game from the same core packages again;
with no room open it shows in the status line. A
`STALE_REVISION` answer (the core's package changed since the inventory was
read, as after a Get More update) makes tenfoot read the kit inventory and
prepare the entry once more, in the same press, with the package that core
has selected now. Only when that read fails or names no new package does it
reread the inventory in the background and ask for Play again. Tape,
disk and format-4 (BIOS plus cartridge list) packages are not prepared this
way. The host refuses
a package that takes no cartridge (no `cartridge` ROM role and no required
`fes.media.blob` 1) and core-package rows, and
resolves a cartridge by catalog identity, imports its content, and reuses its
own generated entry without changing an independently configured entry. These
helper entries are omitted from ordinary library and core-entry lists, while
exact-ID detail, launch and removal remain available. A player may add an entry under a
helper's title: the helper then takes the next free number. Editing a helper's package, media,
ROM, expansion or settings turns it into a visible user entry; a later local
launch creates a separate helper. Cartridge plays are recorded against their
scanned source title for recents. Bare-core helpers have no source title and
do not create a recent library row. The launcher waits for
session status and keeps menu presents
parked while a running core owns the display, including after a restart.

A gamepad or USB keyboard on the kit
writes input frames to `/run/fogcast/local-input.sock` through
`ui/localfeed` while a runtime core is bound, and does not post those events to
the host. A kit-host session with a local feed does not require a host
remote-input attachment to forward its keyboard when it owns the execution lease.
A private remote host explicitly admits the physical HID keyboard with the same
execution token used to attach input. For an active externally owned game, the
kit host observes the local agent's held lease without claiming it, publishes
the observed session with its own input bridge detached, and does not attempt
remote input reconciliation. Lease observation failure and recovery remain
fail-closed. Display transitions and launcher controls still suppress input. A pad on
another machine is delivered on the host-to-kit input stream
for the session that owns the play. A missing stream is an error to that
caller. The kit pad does not fall back onto the host route.

Native input admits devices through `ui/controller` and maps them with
`controller.Mapper`. The mapper identifies a pad by its evdev bus, vendor,
product, version and name CRC, and reads it through the matching embedded SDL
GameControllerDB Linux entry. If the DB does not list the pad, it uses the
Linux gamepad-API codes plus a generic `BTN_TRIGGER`-range layout. Left stick
and D-pad share `left-x`/`left-y`, and a held D-pad hat or D-pad axis owns
that axis until it returns to centre. The mapper also reads the triggers
(`l2`, `r2`), the stick clicks (`l3`, `r3`) and the right stick (`right-x`,
`right-y`); only a core that takes a pad with its sticks gets them, and no
menu reads them. Logical codes are then remapped with the
profile `tenfoot.json` saves under the pad's GUID (`ui/inputmap`).

See [kit launcher](kit-launcher.md) and [host connection contract](launcher-host.md)
for setup, controls, exact routes, timeouts and ownership. The loopback API
listener (`:8787`) continues to serve `/api/v1/*` for Tenfoot and CLI callers.

## Remote library sources

A kit can index ZX81 cassettes from a statically configured FogCast source.
Each source entry may contain a private shared bearer token of 32–256
characters when the source listener requires one; `fogcast-api` always requires
a valid `library_source_token` to enable that listener. The source
starts `fogcast-api --config /absolute/source.toml --headless
--source-listen 0.0.0.0:8790`; startup refuses this listener when
`library_source_token` is missing or invalid. Bind a non-loopback listener only
on a trusted LAN: this HTTP listener sends the bearer token without transport
encryption. Its general API remains on loopback. Every source request requires
`Authorization: Bearer <token>`. The separate source listener serves only
`GET /api/v1/library/core-entries` and the existing
`GET /api/v1/mesh/content/source` and `/object` content reads. Its core-entry
document contains locally owned cassette entries whose installed package
reads ZX81 `.p` programs (`protocol.ReadsZX81ProgramTapes`), with stored media of
1–16,384 bytes and no expansion selection. It omits firmware bindings and
imported source entries. Content reads expose only those exported cassettes;
the source cannot launch, configure, or own the receiving kit.

The kit's canonical configuration preserves static sources across restarts:

```toml
[[library_sources]]
id = "powerboat"
url = "http://powerboat:8790"
token = "replace-with-a-private-random-token-of-at-least-32-characters"
```

Set `library_source_token` to the same value in the source host's private
configuration. Keep both configuration files private. Source settings APIs
accept tokens on writes and omit them from reads and write responses. On PUT,
omitting a token for an existing source ID keeps its stored token, even if its
URL changes; a new source may omit the token.

The loopback API exposes `GET` and `PUT /api/v1/library/sources`; PUT takes
`{"sources":[{"id":"powerboat","url":"http://powerboat:8790","token":"<shared-token>"}]}`. The per-source token is optional. An empty
array removes the configuration without deleting saved titles or cached media.
`POST /api/v1/library/sources/powerboat/refresh` reads the remote core-entry
document and reports its indexed entries and skipped count. Refresh is explicit;
it does not run on every library read or block host startup. These management
operations are unavailable on the paired launcher and source listeners.

Refresh creates ordinary visible library entries without downloading their
cassettes. The receiving host must already have the source entry's exact sealed
package installed, for the same core id, with a cassette unit that reads ZX81
`.p` programs; other packages and media roles are skipped. No core id is
named: a community ZX81 core shares tapes the same way. Firmware
is selected on the kit through the existing machine setup. A durable mapping
of source ID and source game ID gives each imported title a stable local game
ID, including when titles have identical names. Refresh keeps that first
content snapshot and all subsequent local user choices. Imported rows and
their provenance survive a host restart.

The first normal Play fetches at most 16 KiB, verifies the content digest before
import, and atomically binds the cassette only while its original pending
selection still holds. A user selection made during a download wins. Fetch and
admission finish before a running core can be stopped or replaced, and before
mesh Ensure projects the new composition. Later plays use the existing local
media path without contacting the source. A failed refresh preserves the saved
rows; an unavailable source cannot supply an uncached cassette. No firmware,
package or expansion transfer, discovery, or mounted SMB/NFS root is part of
this first source path.

The loopback host API can inspect and explicitly reclaim unused remote-only
cassette content. `GET /api/v1/library/sources/cache` returns tracked and
reclaimable object/byte counts and a page of eligible content IDs and sizes.
Pass `after` from `next_after` to continue, and optionally `limit` (1–200;
default 100). `POST /api/v1/library/sources/cache/cleanup` accepts
`{"media_ids":["<digest>"]}` for up to 200 distinct IDs from that preview.
It rechecks references transactionally and returns deleted objects, skipped IDs,
and logical bytes removed; a concurrent selection or import wins. These routes
are not exposed by the paired-launcher or source listeners. There is no quota
or automatic deletion. Retained titles, saved cassettes, local imports, firmware,
ROMs and expansion/video assets stay protected. Explicit adoption by a local
title or one of those assets also keeps the content protected after unbinding.
Older media with unknown
provenance stays protected rather than being inferred to be remote-only.
Cleanup frees catalog database pages for SQLite to reuse; it does not compact
the database or promise additional filesystem free space.

### Library storage

`GET /api/v1/library/storage` reports the catalog's stored media (objects and
bytes), the unused share, the catalog file's size and free pages, the free
and total bytes of the volume holding the catalog (FESDATA3 on a kit; zero
where the platform cannot read it), and (on kit hosts) `data_partition`
expansion/creation eligibility from `appliancedata.InspectDataPartition` (`expand`,
`create`, `none`, or update-gate block reason). `POST
/api/v1/library/storage/expand` is registered only when a kit data-partition
expander is attached, acquires the service's lifecycle admission, and expands or
creates `FESDATA3` to fill trailing SD capacity (`reboot_required: true` when
newly created while the active catalog stays off `/run/fogcast/fesdata3/`). `POST
/api/v1/library/storage/unused-media/cleanup` removes, in one writer
transaction, every object that no title, named ROM, expansion, video part,
disk-set member, saved ZX81 program or remote origin references, whatever its
provenance, except objects imported in the last 15 minutes. It holds the
service's lifecycle admission, so it does not interleave with launch
preparation or title edits in the same host. Removing a title keeps its bytes;
this is what then frees them. Like remote-cache cleanup, freed pages are reused
by later imports. When the removal leaves 32 MiB or more of free pages and at
most 64 MiB in use, the file is then shrunk, because each change of kit software
copies the whole file within a fixed time; if that fails, the removal stands and
the next cleanup tries again. Tenfoot's Settings → Storage
calls these routes. `DELETE /api/v1/library/storage/unused-media/{id}` removes
one object by its media ID (the SHA-256 of its bytes) under the same rule: an
object in use or imported in the last 15 minutes is refused as `BUSY` (409),
an unknown one as `ROM_NOT_FOUND` (404). FesOS doesn't serve it.
`GET /api/v1/library/storage/zx81-saves` lists every program a ZX81 SAVE kept
(`zx81_saves`), newest first, with its machine's title, and `DELETE
/api/v1/library/storage/zx81-saves/{game_id}/{media_id}` forgets one under the
same lifecycle admission: the row goes, and its bytes go in the same
transaction when nothing else references them and they are past the 15-minute
import grace (otherwise they stay for unused-media cleanup). An unknown save is
`ROM_NOT_FOUND` (404). Settings › Storage shows one row per saved program
(machine and size); A asks once more on the row and only the second A deletes
it. None of them are exposed by the paired-launcher or source
listeners.

### Kit games page

A Linux kit host (`fogcast-kit host`, which adds `-content-listen :8080`) and
the bare-metal DE25 FesOS runtime (`platform/embedded/fesos/contentpage`,
wired in `cmd/fpgaload/tenfoot.go`) serve the same web page on the LAN for
adding, replacing and deleting games on the card from a browser
(`sources/FogCast/contentpage` holds the shared pure-Go HTML page
`content_page.html`, constants, PIN/session/CSRF `Auth` (`auth.go`), HTTP
router (`router.go`, registering optional routes only when non-nil),
maintenance handlers (`maintenance.go`), and BIOS needs, `fs.FS` part
matching, and plain/ZIP upload validation & unpacking (`bios.go`, including
`MisterBootROMParts`), shared by both DE25 Linux
`internal/hostapi/content_page*.go` and DE25 FesOS
`platform/embedded/fesos/contentpage/` under ADR 0019. OS-specific adapters
retain only storage/library operations, share handlers on Linux, and on-kit
maintenance callbacks, `network.HTTPServer` binding, and FESDATA3 `ext4` BIOS
storage (`bios.go`, wired to `GET /api/state` `bios`, `PUT /api/bios`,
`GET /api/v1/library/hardware` `bios_sizes`, and `GET /api/v1/kit/local-cores`
`firmware_size` via `romfiles.FindFS`/`FromZIP`, `systems.SortBIOSFolderFS`,
and `corepackage.ReadArchiveDescriptor`) on FesOS).
On Linux, `-content-listen` is refused outside kit mode; if the port cannot be
bound the host runs on without the page. The page is for a game console on a
home network, so its protection is proportionate: a six-digit PIN from
`crypto/rand`, held in memory, opens a 12-hour HttpOnly `SameSite=Strict`
session cookie, and every API call must also carry the `X-FES-Content: 1`
header, which a cross-site form or link cannot send. Wrong PINs are answered
after a one-second delay, one at a time, and ten wrong PINs replace the PIN.
There is no TLS and no account. On Linux, the kit's screen reads the PIN and
port from loopback `GET /api/v1/content-page`; on bare-metal FesOS, in-process
Tenfoot reads `ProgramBackend`'s `GET /api/v1/content-page` and external tools
with the bearer token can query the target agent's authenticated
`GET /v1/content-page` on `:8182`. Paired-launcher and source listeners do not
expose the PIN.

On Linux the person can turn the PIN off in Settings › Storage ("Games page
PIN"): Tenfoot sends loopback `PUT /api/v1/content-page`
`{"pin_required": false}` and the host saves the choice in
`/media/fat/fogcast/content-page.json`. With the PIN off, the page's API asks
only for the `X-FES-Content` header, so anyone on the network can open it, and
`GET /api/state` reports `pin_off` so the page shows no Sign out. Turning the
PIN back on ends every session. A missing or unreadable file asks for the PIN.
`GET /api/v1/content-page` reports `pin_required`; Tenfoot offers the switch
only where it is present (FesOS doesn't have it yet). First-run setup's games
folder step names the page's address, and its PIN while it has one
(`room.setup_status()` `games_page` / `games_page_pin`).

On Linux the page offers games only for the systems the kit's installed
cores play. A package names no system (its catalog entry does), so Tenfoot
works the list out from its installed cores' catalog entries (each core's
`system` plus what its file types also play, `systems.Played`) and sends it
with loopback `PUT /api/v1/content-page` `{"systems": [...]}` whenever it
changes and every five minutes, in case the host restarted. The host keeps
the list in memory, drops systems the library can't scan, and both
`GET /api/state` and `PUT /api/upload` use it. Until Tenfoot has sent a list,
the page offers the systems that already have a games folder. Cores without a
catalog entry (sideloaded) add no system.

The page also has a BIOS part. Tenfoot's list carries `core_systems` (core id
to catalog system), and the host joins it with the installed packages' firmware
ROMs (`[rom]` and `[[roms]]` with role `firmware`): for each core on an offered
system, `GET /api/state` `bios` lists the sizes the core takes
(`protocol.ROMFileSizes`), the fitting files already in the system's
`<games folder>/BIOS/` folder (`romfiles`, exported under ADR 0019 with `FindFS`/`ReadFS` alongside `systems`'s `SortBIOSFolderFS`/`IndexFS` so DE25 Linux and DE25 FesOS share one pure-Go implementation over `fs.FS`; also accepts a ZIP
holding exactly one fitting file), and the free firmware FES uses instead when
there is one (`BundledFirmware` `fits_installed`). `PUT /api/bios`
(`core`, `rom`, `name`, optional `replace=1`) writes one file there. A plain
file must be a size the core takes, and a ZIP is checked after the upload,
before it is kept. The library scanner skips a root's top-level `BIOS` folder
(any case, `catalog.BIOSFolder`), so a BIOS is never listed as a game. An
uploaded file is only offered: the person still chooses it in the system's
Set up on the TV.

Neo Geo, N64, PlayStation, Mega CD, PC Engine CD, Dreamcast and Nintendo DS
games are opened by the host itself, which reads their BIOS from the same
`BIOS` folder (`fogcast/system_bios.go`, `protocol.SystemBIOSes`) wherever the
`[firmware]` setting for that system is empty, as it is on every kit. Neo Geo,
N64 and DS parts must have their usual names (`sp-s2.sp1` or `neo-epo.sp1`,
`000-lo.lo`, `sfix.sfix`; `boot.rom` or `pif.ntsc.rom`, `boot1.rom` or
`pif.pal.rom`; `bios7.bin`, `bios9.bin`, `firmware.bin`); the others are any
plain file of the BIOS's size. MiSTer port boot ROMs (the packages'
`mister-ioctl` firmware slots, such as the GBA BIOS, the Famicom Disk System
BIOS and the 32X SH-2 ROMs) work the same way where `[firmware.mister]` has
no entry for the slot (`misterBootFiles`): the BIOS folders of the launched
game's system and the port's systems are searched first, then any other
BIOS folder for a file the slot names, or the only file there of its size.
Such a system is launchable once it has a games folder (or its setting is
set), with or without a BIOS folder: Play then always reaches the host, whose
launch says which file is missing and where to put it (`SafeTargetDiagnostic`
lets exactly these host-built texts through to the launch answer), and reads the folder
again at each launch, so a file uploaded since needs no restart. Before, a
system without a BIOS folder was browse-only, and the kit fell back to
starting its scanned games as plain cartridges, without the BIOS and
without a word. The page lists each part, and
each port boot ROM, as its own row marked `auto` (nothing to choose on the
TV). A core the host opens this way gets no row for its package's own firmware
ROM, which that launch never reads. `PUT /api/bios` for one takes a plain file under one of its names, or
unpacks a ZIP: every file in it that is a part of that system's BIOS is kept
under the name the host looks for, so MAME's `neogeo.zip` fills all three
Neo Geo parts.

A BIOS folder shared by all systems works without any setting
(`fogcast/shared_bios.go`). The host looks for a folder named `BIOS` (any
case) beside every games folder and beside each folder above it, up to three
folders up and never past the top of its share or drive (`Games/Sony/PSX`
finds `BIOS` beside `Games`), at the top of each mounted network share and
USB games drive (a share itself named BIOS counts), and on a kit in
`/media/fat` and `/media/fat/games`. A BIOS folder anywhere else is one the
player picks (`fogcast/bios_folders.go`): the picks are saved beside the games
places in a file of their own (`folders` in `games-places/bios.json`, since
older software rewrites `places.json` with only the fields it knows) and read
as shared BIOS folders at once. A folder named BIOS picked as games becomes such a pick, and
a games place named BIOS from before is moved there when FES starts, with the
games folders FES added from it taken out. `GET /api/v1/library/bios/folders`
(host-local) lists the shared BIOS folders with their state (`read`,
`reading`, `offline`) and whether the player picked them; with `?offers=1`
it also lists the other shares of the open shares' servers, asked with the
saved account: one named BIOS, or (`look`) any other, whose top may hold
one. `POST`/`DELETE` there keeps or drops a pick, and `POST
/api/v1/library/bios/shares {from, share}` opens such a share with the
account of the open share `from`, keeping one not named BIOS only when a
`BIOS` folder is at its top. The games screen's BIOS screen
(`example.setup-folders`, "BIOS files" on its Found screen, or alone when
`room.setup_status().pick` is `bios`) uses them through `library.bios`,
`choose_bios`, `forget_bios` and `use_bios_share`. Settings › Firmware › BIOS
folders opens that screen alone, names the folder or says how many there are,
and shows when one is being read or can't be read now. Each folder in it belongs to the system it is named for,
matched as games folders are (`systems.SortBIOSFolder`); a folder with a
maker's name (`Sinclair/ZX81`) is looked into, and the folders inside a
system's own (`C64/C64 Forever`) count as well. It serves that system wherever
its games are, so games on the card start with a BIOS on a share. The Mega
CD and 32X also read the Mega Drive's folder, and the PC Engine CD the PC
Engine's. `SystemBIOSFolders` gives each system's folders: the card and USB
drives before shares, and in each the games folders' own `BIOS` before shared
ones. A file lying directly in a shared folder counts only when a slot names
it or its contents are a known PlayStation, Mega CD, Dreamcast or System Card
image. The
folders on shares are listed in the background and that list is used for 30 s.
A menu waits at most 5 s for it, then goes on with the card's own files. A game
that still lacks its firmware waits for the same read until 30 s after it
began, and then takes the firmware last chosen for that core (`catalog.CoreFirmware`). The
launch box asks for a file only when neither has one.
Games the host opens itself (Neo Geo, N64, PlayStation, Mega CD, PC Engine CD,
Dreamcast, Nintendo DS, 32X) and MiSTer ports with a required boot ROM wait for
that read too before a launch says that the BIOS is missing
(`awaitSystemBIOS`, `awaitMisterBootFiles`). Optional parts are not waited for.

When several files fit, the host looks inside them (`fogcast/bios_choice.go`).
A PlayStation or Mega CD game gets the BIOS of its disc's region
(`catalog.DiscRegion`: the licence text or the security code), else of the
region in its file name, else the American one; a file in the games folder's
own `BIOS` that FES does not recognise is used as it is. PC Engine CD games
get System Card 3 before 2 and 1. A Dreamcast BIOS or flash may be in a ZIP,
and the BIOS that starts Japanese discs only comes last, as the host gives the
flash the disc's region. The BIOS is part of a Mega CD disc's
identity, so another BIOS means another set of saves. `GET
/api/v1/library/bios-folders?system=` (host-local) lists a system's folders;
`GET /api/v1/library/bios` lists the BIOS files the installed cores take with
the ones found, and `reading` while shares are still being listed; `PUT
/api/v1/library/bios?core=&name=` keeps a file the player picked on the TV as
the part it is, by name, then size, then what is missing;
the firmware picker searches them too, ZIPs included, and the games page
shows what they hold where the system's own folder has nothing.
The loopback picker matches installed packages to `protocol.SystemBIOSes`
by core ID. It can therefore list and accept a system BIOS before the
launcher sends the games page its next list of playable systems, even
when the package omits its system. The LAN page keeps its offered-system
filter.

On Linux, the page's API exposes `GET /api/state` (storage as in Library storage, the systems
a file can be added for with their file types and folder, and the scanned
games in library folders with their file sizes), `PUT /api/upload`
(`system` and `name`, optional `replace=1`; or `game` and `name` to replace
that game's file in place, same extension, so its id, favourite and play
history stay), `DELETE /api/games/{id}` (the scanned-game removal above) and
`POST /api/cleanup` (unused-media cleanup). On a kit host, which mounts
network shares itself, `GET /api/state` also carries `network_shares`
(`supported` and the remembered shares, as `GET /api/v1/library/network-shares`),
which shows the page's **Network share** tab, and the page drives the same host
calls (`internal/hostapi/content_page_shares.go`): `GET /api/shares/servers`
(servers found on the network), `POST /api/shares/list` (a server's shares for a
name and password, not kept), `POST /api/shares` (mount and remember, password
included) and `DELETE /api/shares/{id}`. They answer 501 on a host without
shares. The tab reads `\\server\share`, `smb://server/share` or a bare server
name (then lists its shares); the folder inside a share is chosen on the TV. With
`supported: false` (a DE25 card made before FUSE was built in) the tab says a
newer card is needed. On bare-metal FesOS with a
writable `FESDATA3` ext4 volume, the same API routes stream uploads in 256 KiB
chunks through the SD storage lease into `fesdata3/games/<system>/` (and
`fesdata3/disk-images/`), refuse replacing or deleting media held by the active
core session (`409 BUSY`), report abandoned `.fes-upload-*.part` files via
`storage.unused_objects` / `unused_bytes`, and remove them through
`POST /api/cleanup`. On bare-metal FesOS, `GET /api/state` may also report
`maintenance` capability booleans (`screenshot`, `dmesg`, `backup`, `restore`),
enabling the **Maintenance** tab in `content_page.html` (hidden on Linux
FogCast where `maintenance` is omitted). All four endpoints are served by the shared `contentpage.MaintenanceHandler`
behind `contentpage.Auth` (requiring the same PIN session cookie and
`X-FES-Content: 1` header; FesOS always mounts the handler so unconfigured
callbacks answer `501 NOT_IMPLEMENTED`, while Linux omits it):
`GET /api/maintenance/screenshot` (`image/png`, `nosniff`, fetched as a `blob:`
URL preview), `GET /api/maintenance/dmesg` (`text/plain`, optional `?lines=N`
default 200 capped at `contentpage.MaxDmesgLines` = 2000),
`GET /api/maintenance/backup` (`application/zip` built by
`shell.BuildBackupArchive`), and `POST /api/maintenance/restore` (optional
`?dry_run=1`, verified by `shell.RestoreBackupArchive` up to
`contentpage.MaxBackupArchiveSize`). An upload needs a
`Content-Length` that leaves 64 MiB free on the card, a plain file name with
one of the system's extensions (or ZIP, or a disc track type for cue/gdi
systems), and goes to the system's first library folder, made if it is
missing and inside `/media/fat/games` (a missing folder elsewhere answers
409); a system with none gets `/media/fat/games/<system>` and a
`<system>-main` library entry. The body
is written to a hidden `.part` file beside the target, synced, then renamed
into place; without `replace=1` an existing name is refused, checked and
renamed under one page-wide lock, since FAT (the fallback games store) has no
hard links. The same lock makes adding a system's library one
read-modify-write. A library scan follows; uploads during a scan queue one
more scan.

## Persistent kit software releases

The FES base-image `fes-kit-software` supervisor owns the agent, native runtime
and selected kit launcher as one userspace group. Immutable bundles declare the
board, architecture, base-system contract, interfaces and executable/asset
digests. Their interfaces include `menu.<interface>` versions the runtime admits.
The base image records the interfaces its sealed menu declares as `requires` in
`/etc/fes/software-base.json`. Install and activation refuse a bundle that does
not accept them or fits another base contract. At boot and in recovery the
supervisor holds such a selection back and runs the image's factory software in
its place; status reports `held_back`. Installation and selection live on verified FESDATA3 independently of
core packages and the base appliance image. The existing service scripts are
replaced by one supervisor entrypoint; physical transitions remain runtime-owned.

That supervisor checkpoints the stopped kit host's main catalog at a changed-bundle
activation. Its existing operation ID, generation, prior/candidate bundle IDs
and actual running source bundle, together with persistent-storage identity,
bind the snapshot. An authenticated helper from the repaired image's retained
factory release handles SQLite integrity, committed WAL contents and durable
publication without invoking catalog migrations. A return to a known bundle with
an older catalog schema retains the newer live catalog before restoring the prior
one. Candidate failure restores the checkpoint of that exact operation, including
failure while returning to an older bundle. Missing required or conflicting
records leave maintenance held. Same-format changes preserve current data; ordinary host,
launcher and group restarts do not restore snapshots.

The checkpoint covers `state/library.sqlite3`, including core entries and embedded
firmware/media. It does not roll back separate settings, favorites/history,
configuration, package files, media-cache or `library.sqlite3.media` (hard-disk
images over 32 MiB; a restored catalog reports one that is gone, and importing
the image again brings it back). The supervisor keeps at least the
three newest catalog transitions by journal sequence, the pending operation and
unreleased completion, and bounded rollback/readability records for the current
and previous selections. A selection maps to `Source`, the bundle that ran
before the transition, because `Apply` chooses a target snapshot by matching
that field. `Request.Candidate` is the bundle moved to and would not identify
the snapshot `Apply` needs when returning to the previous selection. Kept
records also retain transitions named by their rollback `Target`; old receipt
IDs alone do not pin snapshots.

For those two selection sources, pruning keeps the newest usable record for
`Apply` and the schema Pareto evidence `recoveryReadable` may need to prove that
an unknown legacy recovery bundle can reopen a checkpoint. Evidence for other
sources is dropped; a known helper reports its supported schema directly.
Other operation directories, including their retained rollback and recovery
catalogs, are retired only after an atomic move outside `catalog-transitions/`.
Prune errors are logged without failing activation. Existing kit snapshots,
including CBL, become eligible only after the next successful catalog
transition with this supervisor installed. Retained catalogs are not
automatically merged. The image-owned supervisor is required: updating the
userspace bundle alone cannot retrofit the hook. Software activation additionally
checks that the exact supervised host serves its recorded revision, without
requiring target readiness before software maintenance has been released.
The trial factory host's saved launch arguments keep it on tmpfs through
independent restarts until the queued durable selection takes over.

The lease manager's idle queue gives a caller-persisted software intent priority
after the current execution owner naturally releases. Queueing preserves that
owner's renewal and operations. Only a settled free kit can atomically become a
maintenance reservation. A private caller credential binds reservation recovery;
public operation fields cannot recover a diagnostic owner's token. Cancelling a
queued intent removes priority only after the durable cancellation is stored.
The supervisor closes an execution fence first; if that durable write fails, it
restores the queue before opening the fence, and leaves the fence closed when
the restore fails. Active maintenance retains its existing resume/end checks.
Trial reconciliation installs the persisted queue while the boot maintenance
reservation is still held, and only then ends that reservation. A cancelled
trial-restore receipt ends that reservation instead of retrying the same
operation ID. The stable
supervisor persists queue and activation state across reboot; the lease manager
does not persist its pending queue.

The supervisor waits up to 30 seconds for `/media/fat/fogcast/agent.toml` before
starting the agent, and bounds the launcher selection probe. That startup also
publishes `/media/fat/fogcast/state` as `XDG_CONFIG_HOME` and `XDG_STATE_HOME`
for the service group. A process that
exits before the readiness window is accepted is restarted within that startup
deadline. After acceptance, a launcher exit is restarted on its own while the
runtime and agent stay up. An accepted agent or runtime exit stops the whole
group, confirms every process group is gone, and starts it again, backing off
from one second to thirty seconds when the replacement dies quickly. The
replacement agent closes new execution claims before it listens. The supervisor
confirms that fence before probing the launcher and opens it only after the
group is accepted. A core that has reached `running_development` is accepted
once the fence is confirmed. A finished session whose fence cannot be closed
stays running with claims closed, and the next tick retries the fence. A load
still in `starting`, and an idle sample whose fence was not confirmed, stay on
the readiness budget. The supervisor verifies process exit before replacement, pins every service to
one bundle, checks startup and finishes the exact maintenance generation.
Accepted bundles remain selected. Failed startup permits one durably recorded
prior-bundle recovery attempt. If that prior is incompatible with this image,
recovery runs the verified compatible factory group while preserving durable
`Selected`, `Previous` and `Generation`; the incompatible selection remains
held back and is reported as `held_back`. A blocked recovery can be cancelled
only after the exact maintenance reservation and an idle, healthy factory group
are proved; the supervisor keeps the reservation in its durable release journal
until it ends it with the original grant. Failed recovery remains blocked.
Appliance trials run factory software, then reconcile persistent storage and
queued work after confirmation. Confirmation records the durable release, then
rewrites that boot's ticket to `trial:false` without changing its boot id or image, so
bundle operations are not refused until another reboot. When the rewrite
fails, the durable record still confirms the release and admission opens.
The storage gate accepts the leftover `trial:true` ticket for that boot and
image. The agent logs the failure and retries the rewrite once on a later
idle status read. Further status reads leave the ticket in place. The next
agent start tries the rewrite again. A base-image update blocks activation and
software installation. When software maintenance is `blocked`, `fes-update`
checks that exact status and does not claim a new execution lease. The agent
admits rollback through both fences only when the lease is `recovery-required`
and its maintenance record is `blocked`; the updater then stops the runtime,
confirms idle and coordinates reboot. Ordinary rollback still requires a kit
lease. Other fenced mutations return a JSON `BUSY` API error that clients can
distinguish from a lost response.

`WithKitSoftware` proxies the five bearer-authenticated `/v1/kit/software`
routes to the fixed root-only supervisor socket. Upload is bounded by the bundle
contract and joins appliance-operation draining. Queue/cancel remain visible
while activation is deferred. Software proxy routes bypass the replaceable
agent's software drain so supervisor calls back into admission cannot deadlock;
the stable supervisor serializes installation and activation independently.
Authenticated health reports `software` separately from sealed image artifacts.
`targetclient` mutations have no implicit replay; `cmd/fes-software` records the
operation ID and expected generation for later status reconciliation. That
client dials with a 10 second connect timeout. Health, status, and list retry
transient network failures, including truncated response bodies, up to three
times; each probe is bounded by 30 seconds. TLS certificate verification
failures return immediately with a certificate error. Install, activate, and
cancel are not retried. `--timeout` remains the whole-operation deadline. After
a request body is written, the client waits
at most five minutes for response headers.
See [kit software releases](../../../docs/kit-software-releases.md) for commands,
recovery boundaries and evidence limits.

## Durable target core packages

`internal/kitpackages` retains canonical archives and sealed package members on
the mounted ext4 FESDATA3 volume at `/run/fogcast/fesdata3/core-library`.
Production opening verifies that volume against the block device
`appliancedata.Prepare` selects: `/dev/disk/by-label/FESDATA3` when the label
is present, including a labelled USB partition, otherwise labelled
`/dev/mmcblk0p3`. It also requires writable ext4 and exact mount identity
before mkdir. Before any of those paths open a block device, and before a
catalog scan or tape/firmware listing states a mount, `appliance/blockprobe`
reads only sysfs `size`, `device/type`, `device/state` and
`device/access_state`. Optical nodes (`sr*` or SCSI type 5) are skipped. Any
other device whose size is missing, unreadable or zero, or whose SCSI state
is not ready, is skipped as no-media and is never classified ok. A USB stick
with a readable size above zero and the SD card, including FESDATA3, stay
eligible. An open that is still required is bounded by a short
timeout. Subsequent operations recheck the mount and pinned store
directories. An absent FESDATA3 volume, a preparation error, a skipped
appliance update gate, or a failed open after successful preparation leaves
storage unavailable. That failure blocks kit-local inventory and withholds
factory selections. The kit-local socket `GET /v1/local/cores` returns HTTP 200
with an empty list and does not read factory package bytes.
Bearer `GET /v1/core-packages` reports the same unavailable store as HTTP 503
`CORE_PACKAGE_STORE_UNAVAILABLE`. Shared flock, file and directory fsync, immutable
identity and selection CAS coordinate independent agents. Reopening completes
verified interrupted unselected publications; selected corruption remains blocked.

Bearer `GET/POST /v1/core-packages` and `GET /v1/core-selections`,
`PUT /v1/core-selections/{core_id}` expose inventory, bounded archive installation
and checked future selection. Installation does not select or inspect hardware.
Selection compares `expected_package_id`, checks descriptor/core identity and
queries the native runtime's read-only compatibility authority before commit.
These storage operations acquire no execution lease; appliance update admission
excludes mutations during trial or image transitions. The target client does not
replay lost mutations. No delete, restart, activation or implicit rollback exists.

Kit-local inventory overlays explicit durable selections by core ID on factory
selections. Listing reads each factory manifest, streams the payload digest,
and streams the ROM-map digest, including the package id. Format 3 and format 4
maps are structurally validated while they stream, including binding to the
payload digest, and a map full inspection would reject is omitted. Only the
manifest and the running hashes are kept. Checking one map holds a fixed CRAM
destination bitmap for that package and does not retain the encoded map or its
decoded blocks. A finished factory catalog is cached until its stat fingerprint changes:
selection and member size, mtime, inode, and directory entries, plus the
size, mtime, and inode of `unavailable-cores.json` beside the selections
directory (or the line `unavailable absent`). Opening a
selection file does not change that key, so a durable selection read does not
start another factory scan. An optional core recorded in that manifest is
listed with block `Hardware unavailable` and a synthetic package id, and a
launch of that id is refused. It is not installed: Home does not open on it,
the shelf count excludes it, and Details does not show that package id. An installed package for the same core id stays
the listed row. A malformed manifest is ignored. After the durable store opens, the agent warms
that factory cache and the durable verification cache on a background goroutine.
The warm returns before the control socket and the bearer listener accept
requests, so it does not delay agent readiness. Durable verification runs, then
the factory scan, so only one payload is in flight. `GET /v1/local/cores` waits
at most 200ms for an in-progress warm. If the warm is still running it returns
HTTP 503 `{"error":"warming"}` and does not start a second scan or read package
bytes for that request. The kit-local client surfaces that as `warming` without
waiting out its 3s timeout. Tenfoot keeps the checking state and retries until
a list succeeds; the installed-cores room does the same. A successful list is
the finished catalog, not a partial one. The local-control socket is inventory
only; the kit host prepares the selected entry and launches it through the
normal host session path, which retains its own lease and readiness checks.
The list handler waits on the request context, so a client disconnect ends
that wait and leaves the warm running. One catalog scan runs at a time. A
fingerprint change while that scan is in progress waits for it to finish, then
scans once more when the tree still differs. Durable listing
reuses the byte verification recorded at install, reopen, warm-up, or the last
fingerprint miss while the sealed archive and member fingerprint (size,
mtime, ctime, device, inode, mode, and directory entries) still matches, and
does not read those payloads again. On Linux, ctime and device come from the
file stat. A same-size rewrite that restores mtime updates ctime, so the next
list verifies the bytes and withholds a package that fails authentication.
Select, path lookup, and launch reread the selected package with full
inspection before programming. Reopening the store verifies every installed
package before it serves. Corruption that leaves every stat field unchanged
waits for one of those byte reads. Manifest requirements block unsupported local media,
firmware, multi-ROM and native video-part paths.
`Launchable` describes local inputs, not hardware acceptance; native inspection
checks the exact canonical bytes before programming. Plain local loads use the
existing archive staging path, preserving native trusted roots. Durable mesh
inventory advertises a package only when that byte verification is current
for the same fingerprint, and omits the durable library when verification
fails. It uses those verified store objects instead of scanning only ABI
metadata.
Local launches also enter the appliance update drain before claiming execution.
The existing local execution mode remains volatile for settings/progress.

See [durable kit library](../../../docs/kit-core-library.md) for the operator
workflow and explicit storage/recovery boundaries.

### Kit mode

`fogcast-api -kit` is a kit host (#863 slice 4): it runs on the kit, owns it,
and drives only the kit's own agent. It takes no `-config`; `internal/kithost`
writes one before the service opens, in this order:

1. It reads the agent's `/media/fat/fogcast/agent.toml` (`-kit-agent-config`).
   A missing or invalid file stops the host: there is no token to drive the
   agent with. The agent's `listen_address` gives the address. A wildcard host
   maps to `127.0.0.1` and a loopback host is kept as given; an agent bound to
   any other address is refused, because the host never dials its agent over
   the LAN.
2. It waits up to 30 s for the agent's authenticated `/v1/health`, which
   reports the target ID only to a caller with the bearer. An agent that
   answers without one has refused the token, so the wait ends there. If no
   valid ID arrives, the host keeps the ID its config already has, or learns
   it from the first health later. It never guesses one. An `agent.toml`
   `target_id` that disagrees with the agent stops the host.
3. It checks the state root, `/run/fogcast/fesdata3/fogcast-host`
   (`-kit-state`), and the exact `state` and `staging` paths beneath it with
   `appliancedata.CheckPersistent` before creating or rewriting the config:
   FESDATA3 must be the writable ext4 mount of the selected device, with no
   symlink or nested mount on the way. Checking each path catches an existing
   child mount on another filesystem. The check follows the wait because
   mister-agent prepares FESDATA3. Otherwise the host logs it and uses tmpfs
   `/run/fogcast/kit-host`, which a restart loses; the kit still runs, as the
   supervisor does without FESDATA3.
4. It renders `config.toml` in the state root (`fogcast.KitHostConfig`, mode
   0600). A first start begins from the image's catalog config,
   `/usr/share/fogcast/config.toml` (`-kit-template`), which is never written.
   A restart begins from the existing file, so libraries and settings changed
   through the API survive; a file this host cannot read, perhaps written by a
   newer bundle, is kept beside it as `config.toml.unreadable-<time>` and the
   host starts from the template. Every start rewrites the keys kit mode owns:
   the one loopback `[[targets]]` row named `kit` (agent address, token, target
   ID), `selected_target`, `state` and `staging` beside the config,
   `[core_packages] kit = true`, the `[firmware]` directory and request
   timeout from the template, a 300 s upload timeout (titling an ST package
   takes 29–48 s on a kit), and `[library] folder_watch_seconds = 0`.

The host then serves and scans the library once in the background. It does
not poll: on any host, `[library] folder_watch_seconds` is the folder-watch
interval, omitted means the 30 s default, and 0 turns the watch off. While
running, a kit host never looks its agent up by mDNS: a slow loopback health
must not move it onto the agent's LAN address. The settings API refuses edits
to its target and selection; libraries and library settings still change.

### The kit host's packages

A host whose config sets `[core_packages] kit = true` is a kit host (#863
slice 3). Its installed packages are `kitpackages.View`, not the state
directory's `core-packages` store. The view opens the durable store with the
agent's storage checks (`OpenPersistentForHost` on
`/run/fogcast/fesdata3/core-library`) and reads the image's factory packages under
`/usr/share/mister-runtime/core-packages`. Imports go to the durable store.
List, inspect and read look in the durable store first, then in the factory
packages. A package in both is the same bytes and is listed once.

A factory package is an unpacked directory named by its package ID. It hashes
to the same ID as its canonical archive, so the host reads it as that archive
(`corepackage.ReadPackage`). A directory that does not hash to its name is
omitted from the list and refused by ID. As in kit-local inventory, the menu
package is left out of the list; it can still be read by ID. The factory reader
is independent of the selection files: catalog entries name package IDs, so
the host needs the packages, not the per-core selections.

The host and `mister-agent` open the durable store as two processes, coordinated
by its flock. The agent recovers interrupted installations and verifies packages
when opening. It validates each canonical archive, then independently reads and
compares every installed member byte against that validated archive; identical
ROM maps need no second structural parse. The host skips recovery and verifies durable inventory and
selections on access before serving either durable or factory packages. The
first access verifies selected packages under the lock; a list also verifies
the other durable packages. Later reads reuse valid stat-fingerprint caches.
The host view opens in the background; calls made meanwhile get the unavailable
error at once instead of waiting. Closing the host cancels the background
open and prevents retries or publication into the closed view; filesystem
calls already in progress must return before they can observe cancellation.
The lock waits until the caller's context
ends, so a list, inspect or read without a deadline is bounded to one minute. An import
reads and validates its bounded archive in private memory before taking the
shared lock; one import per process is admitted through publication so slow
uploads cannot accumulate unbounded retained archives. Waiting admission is
cancellable. It rechecks selected packages and publishes under the shared lock
with the caller's context. An imported factory package is also retained durably,
so it stays available if a later image omits that factory package. Durable and factory inspections are cached by stat
fingerprint, as above. A factory cache stores only its fingerprint and
inspection; later reads with a matching fingerprint rebuild the canonical
archive from the package directory without hashing members or decoding a ROM
map again. A durable read for the host trusts that fingerprint too
(`Store.ReadCached`) and rereads the archive from disk without hashing the
unpacked members or decoding a ROM map again; mister-agent verifies those bytes
before programming, and its own select and launch paths keep the full `Read`. If
the durable store cannot be opened, the host follows
the agent: it withholds the factory packages too and reports HTTP 503
`CORE_PACKAGE_STORE_UNAVAILABLE` for list, inspect, read and import. The
public response has a generic message; the host logs an open failure. The same
store-unavailable response applies if a durable operation fails after opening,
while invalid package input and a missing package retain their own errors.
The host retries a failed open at most every five seconds, so a host that
starts before FESDATA3 is ready recovers without a restart.

## Installed core packages and library entries

Coleco firmware and optional ZX81/Coleco CPU expansion-bus modules use the
normal library launch path. Format-4 Coleco titles bind their BIOS and cartridge
independently by manifest ROM name. Readiness and launch require both exact-size
objects, and the target links them before programming. Schema 23 preserves
existing named ROM selections and media, removes the household BIOS pointer,
and requires titles that used it to select the BIOS again. Current format-4
Coleco packages link the BIOS as a named ROM. Expansion selection
binds an independently linked pack to the exact shell package. See
[removable disks](#removable-disks-fescomputer-media-units).

Library list, detail and variant responses report expansion selection and
readiness independently of firmware requirements, including firmware-free ZX81
shells. Coleco's bus belongs to `fes.application` 1.0 and admits optional bus
1.0 or 2.0; ZX81's belongs to `fes.simple-computer` 1.0 and admits bus 1.0.
Package composition carries the declared bus major to the linker. Each package
may declare exactly one optional bus,
and the selected module must bind that bus, map, package, BUILD_ID and payload.
The target agent validates the runtime's composed status against that ABI and
optional bus pair before confirming a launch or reconciling a running session.
Expansion admission distinguishes missing/invalid packs from catalog
failures: missing titles retain not-found responses, concurrent choices retain
conflict responses, and unexpected storage failures remain internal errors.
Malformed archives or incompatible compositions are rejected as admission
errors.

### FES Home families

Home's SYSTEMS wall (`example.home`) is built on `stdlib/families.lua`, which
reads admitted host machines from the existing
`hardware.computers` projection and uses `kit.cores` for the independent local
shelf. Selecting a cassette does not remove a host machine from Home. Host
package, ABI, firmware, media and composition checks remain in that projection;
library titles do not establish machine readiness. Separate per-family library
queries count titles without changing the machine or its selected media. The
hardware refreshes requested while a previous read is pending coalesce into
one fresh read after its callback. Home discards the superseded response and
clears old host admission if the fresh read fails. The
default scope shows the ZX81 and Spectrum families, Atari ST, C64, PC/XT and
PC 386. Both open the system view and retain
each package's disk and launch checks. The Games step and the setup-completion summary list whatever is installed instead of a fixed set.
PC 386 has quality tier 1 on DE10 with documented gameplay timing exceptions;
release-plan scopes and board-specific acceptance are independent of this
visibility.
The systems wall leaves out a family with no model installed: a removed core
keeps its catalog entry, and its games stay in the library, but its tile goes.
A shelf read that fails, or finds no core at all (FES is still starting),
leaves the wall as it was.
**Show all cores**, available through Settings, `tenfoot.json` `all_cores`, or
`FOGCAST_TENFOOT_ALL_CORES=1`, adds the remaining families in catalog
presentation order. A held-back core that is installed is listed
without it. The host Library remains complete in either scope.

The families and their per-core copy (mark, model, media hints, drive,
facts) come from each installed core's saved catalog entry: Tenfoot passes
`coreinfo.Store.Presented` as `rooms.Options.CorePresentations`, Lua reads it
as `room.core_presentations()`, and `stdlib/systems.lua` groups the rows by
`family_id`. A core whose entry has no `presentation` (or a kit with no
catalog store) gets no family row; Home still lists it from `kit.cores`, and
`systems.row`/`systems.family` give rooms a bare row named by
`room.core_name`. A family's icon is its catalog icon (see above), from the
official catalog's `config/catalog-v2/icons`; `stdlib/families.lua` holds
only marks and grounds keyed by family id, and a family without a stored
icon (a kit with no catalog store, or before the download) draws its mark.
A presentation without a `mark` (MiSTer ports have none yet) gets the core
id's short name, upper-cased and at most four letters (`mister.nes` reads NES),
as `families.extra_cores` already does. The system view repaints its machine panel when that icon arrives.

A family has one tile until two or more of its models are installed; then each
installed model has its own, with or without games, named by its catalog label
and opening the system view on that model (`families.installed_models`, read
from the `kit.cores` shelf). Such a tile counts the games its own page lists:
both ask `library.window` with `families.games_query`, so a title set up for
another model, or hidden on this one, is not in the number. A reload keeps the tiles until the shelf has answered.

A family tile summarizes its models and readiness. Its Open action enters the
system view (`example.core`); a catalog `presentation.room` is not read. It opens with a machine entry's
`game_id` and `core_id`; it never
launches a core directly. When a family needs firmware, Open enters that same
view, where setup and firmware controls are available. Details groups the models by state and shows the library
count.
Each family read first asks the host for its machine entries, then for its
titles, within the room's 2,000-row query budget. The host filters before
pagination and returns a filter marker; if it cannot confirm that filter, Home
rejects the unfiltered title-count read. Model readiness comes separately
from the host hardware projection, never from library rows. Pending remote titles
remain titles before their cassette is cached. A family's game count uses the
actual next cursor to show `+` only when additional titles remain. The filtered
page resolves only its returned entry IDs in one bounded batch; a missing
identity fails the read instead of guessing. If machine entries alone exceed
the budget, Home blocks that family instead of choosing an incomplete machine
list while reporting its machine-admission state. A family with an installed kit
core that boots a cartridge image also counts the scanned games of the systems
that core plays, as its system view lists them: the total of one
`library.window` read, sent once `kit.cores` has answered. Each edition of a
title counts in both, as the system view lists it as its own row. The count stays
unknown until then and after a failed read, and no family says "No games yet"
before the kit's cores are known. Initial `families.load` dispatches
the first eight families' `library.query` reads during `load` and queues the
rest. On `on_resume`,
`families.reload` synchronously cancels any in-flight prior family queries,
starts fresh `kit.cores` and `hardware.read` refreshes, publishes Checking, and
queues every per-family `library.query` read rather than starting any
inside `on_resume`. `families.update` dispatches up to eight queued queries
per frame and checks scheduled retries once the queue drains.
`families.generation` changes when the family list or the cores
`extra_cores` lists change, so Home rebuilds its wall only then and reads
readiness and counts when it draws. A family without embedded art gets its
ground colour from a hash of its id when it is first drawn.
Home and setup request `count_only`. The query worker counts matching titles
and their editions without passing games or editions to Lua or the game cache. At most four
counts reach Lua per Step. Family queries requesting rows still convert at
most 128 rows or editions per Step.
Machine admission remains independent in `hardware.computers`; catalog rows,
cache refreshes and editions never establish that readiness. A core with no
library entry yet falls back to its kit row; while the host answers the
hardware read, a `fes.computer` kit row blocked only by "Needs host media
delivery" (such as the DE25 ZX81's writable tape) counts as ready, since the
host delivers that media once the system view sets up its entry. A kit row that needs firmware
counts as ready when `GET /api/v1/library/hardware` lists the core under
`built_in_firmware` (bundled or catalog firmware that fits its installed
package, from the host's bundled-firmware list), as on a new kit straight after
setup installs it. The kit inventory marks only the DE10 format-2 ZX81 package
as needing its machine ROM; the DE25 one carries it in the bitstream, as the
host's `zx81FirmwareReady` already assumed. The setup Ready step's games total is Home's by-game library
window total less its saved bare machines (`core_entry_kind = "machine"`), so
folder games such as starter games count too; family counts
still list games by machine. A refresh discards
unfinished batches from the prior read. On refresh, prior library and kit results give way
to Checking until fresh reads finish. Once the host machine and library reads
have answered, an admitted ready host machine can be opened while kit inventory
is still warming. A family without a ready host machine stays Checking until
that inventory answers, so it is not falsely labelled missing. A failed kit inventory says it cannot be
checked rather than claiming a model is not installed, and hides the installed
count while it is unknown.
A Home instance is reused only when its release scope matches the
current setting. Changing Show all cores stays in Settings until it closes,
then returns Home with an instance built for the new scope.

### Home-computer packages and slot cards

`fes.computer` 1.0 (the Apple II pathfinder, `fes.apple2`) is a recognized
play ABI. Its package declares required fixed video, `fes.keyboard.hid`,
`fes.gamepad.ports`, stereo audio and `fes.media.apple2-floppy`, and may be
format 3 with one `firmware` ROM linked at download. The optional
`fes.expansion.apple2-bus` 1.0 is a multi-socket bus (`fes.apple2-bus.slots/1`,
physical slots 2, 4, 5 and 7), not a capability bit.

Atari ST (`fes.atari-st`) uses the same home-computer launch and media paths
with required `fes.media.atari-st-floppy` 1.0 and optional selected raw disk.
The base disk is exactly 720 KiB; the required geometry extension admits
80..82-track, 1..2-head, 9..10-sector layouts.
Optional `fes.expansion.atari-st-bus` 1.0 uses shared map
`fes.atari-st-bus.socket/1`, with one card in socket 1 through the same
slot-composition transport and independently checked shared linker. `.msa`,
`.stx` and compressed images require conversion to the admitted `.st` bytes
before upload; the host itself converts an `.ipf` of unprotected tracks. These new paths have host coverage; hardware acceptance is
pending.

`catalog/core_slot_expansions.go` stores one card per `(game_id, slot)` (schema
12); `fogcast/core_slot_expansions.go` validates import against the installed
shell (`corepackage.ValidateSlotCards`: shell binding, physical socket and one
trial link), exposes compare-and-swap selection and reports per-card readiness
in library `slot_expansions`. Launch reads every selected card before target
contact; a missing or incompatible card is an admission error, so no Stop or
programming follows.

Launch links on the host first. Format 3 uses `corepackage.PrepareROMInput`
to assemble the selected ROM and any selected composition inputs from their
raw assets. Selected video-part assets enter `ROMInput.Parts`; one preparation
pass links the video parts and ROM together through `expansion.ComposePartsROM`
and records the parts composition and programmed digest in the `rom-link.json`
receipt. Slot cards use `expansion.ComposeSlotsROM` and record the v2
composition and programmed digest beside ascending `slot-N.tar` members.
`romLaunchSource` does not build a standalone parts archive for a successful
launch. If preparation fails with selected slot cards, launch reports the slot
expansion as unavailable. If selected video assets are present, it checks
`ComposePartsArchive` only to classify the failure: a failed check reports the
video part as unavailable, while a successful check leaves the preparation
failure classified as a ROM admission error. `SafeTargetDiagnostic` allowlists
`romAdmissionMessage` (`CodeBadRequest` with phase `"request"` or
`"admission"`) and exposes the fixed host-owned wording `"Select a matching
firmware or ROM file for this core package before launch."` with phase
`"admission"` through `writeSessionError`. A ROM-less shell sends
`corepackage.SlotCompositionBundle` (`slot-composition.json`, `package.tar`,
`slot-N.tar`, `linked.rbf`) through the existing compose route. The target agent
streams each bounded launch body once into a private file in the core-package
staging root and reads it through a read-only mapping.
`corepackage.StageROMInputSpooled` and
`corepackage.StageROMInputV2Spooled` independently relink ROM input and publish
the original envelope as `input.tar`; PC/XT library launch uses
`corepackage.StagePcxtInitialInputSpooled`, and the compose route uses
`corepackage.StageCompositionBytes`. After staging, the agent closes the mapping
before the runtime load; the published `input.tar` remains available for
restart adoption.
Publishing ROM and PC/XT input requires hard-link support in the staging-root
filesystem. The kit staging root uses tmpfs; FAT does not support the required
links, so admission fails if the root cannot create one. The ROM stagers refuse
differing link evidence, and the composition stager independently verifies its
linked payload. They publish the shell, one
`slot-N-<publication>` directory per card (exactly `manifest.json` and
`cart.rbf`) and `composition-<publication>/linked.rbf`. Restart adoption
relinks those retained members. `internal/misterruntime/slots.go`
sends the runtime v2 form of `load_rom_composed_core` / `load_composed_core`
(also `load_initialized_composed_core`, which no producer uses yet):

```json
{"protocol":2,"operation":"load_rom_composed_core","package_path":"…","package_id":"…",
 "expansions":[{"slot":2,"path":"…/slot-2-…"},{"slot":7,"path":"…/slot-7-…"}],
 "payload_path":"…/composition-…/linked.rbf",
 "composition":{"composition_id":"…","package_id":"…","expansions":[{"slot":2,"expansion_id":"…"},{"slot":7,"expansion_id":"…"}],
  "shell_sha256":"…","payload_sha256":"…","payload_size":N},
 "programmed_path":"…/rom-link-…/programmed.rbf","rom_link":{…}}
```

The runtime reports the same v2 object under `active_package.composition`;
`Protocol2ActivePackage` decodes it into `SlotComposition` and the agent
publishes it as `core_package.slot_composition`. The v2 tuple is valid only
for a supported `fes.computer` shell with the optional bus, every slot a
physical socket and a recomputed `fes-composition-v2` identity. A linked
ROM with a 1.1 machine model record keeps the library game's `data_root`
and `game_id` on the slotted load. Its optional initial disk uses the
same game ID and a separate media store. With no card selected the load is the ordinary
`load_rom_library_core`. Single-socket ZX81 and Coleco v1 tuples are unchanged.
ZX81 single-socket composition admits optional `fes.expansion.zx81-bus`
1.0 or 2.0 on `fes.simple-computer` 1.0 and `fes.computer` 1.0, bound to
`fes.zx81-bus.socket/1` or `/2` respectively. The
v2 bus carries CPU clock and active-low reset within the same physical
socket. Import, staging, adoption and runtime status checks retain exact
shell and cart version binding; tuple identity domains are unchanged.

`internal/misterruntime/computer.go` is the protocol-2 client for the other
`fes.computer` operations. Keyboard requests carry the exact runtime instance,
active package and generation observed at input admission; replies must report
the same binding. Other operations retain their specified package and generation
bindings:

```json
{"protocol":2,"operation":"set_keyboard_hid","runtime_instance":"…","package_id":"…","expected_generation":N,"rows":[r0,r1,r2,r3,r4,r5,r6,r7,r8]}
{"protocol":2,"operation":"insert_media","path":"…/media.bin","expected_package_id":"…","expected_generation":N,"unit":0,"size":143360}
{"protocol":2,"operation":"eject_media","expected_package_id":"…","expected_generation":N,"unit":0}
```

Rows are nine 16-bit values; row 0 bits 0..3 and row 8 bits 8..15 must be
zero. `set_controller` is unchanged and carries `keypad:0` for these packages.
Status and keyboard writes use the matching runtime and agent bundle contract;
an older runtime without the instance field cannot be mixed with this agent.
Status may report `capabilities.media_units`
(`[{"unit":0,"interface":{"id":"fes.media.apple2-floppy","major":1,"minor":0},"min_bytes":143360,"max_bytes":143360,"chunk_bytes":512,"state":"empty|loading|ready"}]`);
the decoder accepts it only for an active `fes.computer` generation whose
interface is active, ascending and unique by unit, and exact for the known
floppy interface. The agent publishes it as `core_package.media_units`.

`fes.application` 1.0 packages compose fixed 720p60 video with optional presence
of normalized gamepad and raw blob/stream media interfaces. Each implemented
operational interface is declared required; omitting input creates an autonomous
demo. The runtime remains the compatibility authority through its negotiated ABI
registry. Host session input attachment follows observed gamepad/keyboard
capabilities, so an application without input does not attach a controller and
an application gamepad does not pass through legacy Coleco/SMS keyboard mapping.
The host recognizes the application media transport by ABI and interface version,
never core ID. Library launches requiring application blob media reject a missing
selection before package activation; entry creation and development package load
remain possible before choosing/uploading media. Development loads with media
remain held until commit. Existing simple-game/computer behavior is unchanged.
These software contracts do not establish exact-image hardware acceptance or
general keyboard/mouse support. Shared controller ports are described below.

### Keyboard HID for home computers

An active `fes.computer` 1.0 or 1.1 generation with `fes.keyboard.hid` 1.0
or `fes.keyboard.events` 1.0 takes USB HID key state, not a machine-shaped
matrix. A core declares one of the two, and pc386 declares
`fes.keyboard.events`. FogCast treats them alike (`KeyboardHIDCapable`): the
path below, up to and including `set_keyboard_hid`, is the same for both, and
what differs is inside libmister-runtime (see the end of this section). A
MiSTer port (`fes.mister-shell` 1.x, `KeyboardHIDABI`) that declares
`fes.keyboard.hid` 1.0 takes the same path, and the runtime turns the key state
into the core's PS/2 keyboard. A port that does not declare it keeps the
keyboard as a pad: its keys arrive as gamepad buttons. Clients send physical keys as keyboard
events whose code is `0x1000 + usage` (`internal/hidkeys`; usages 0x04..0x7f and
the modifiers 0xe0..0xe7): tenfoot uses
SDL scancodes, and the kit maps evdev `KEY_*`. There is no per-core character
map; the core owns characters, shifted symbols, repeat and reset chords. The host
attaches input for these sessions even without controller ports and passes the
events through `POST /api/v1/session/input/event` and the host stream unchanged.
On the kit, the linuxfb evdev loop reads `EV_KEY` records, maps Linux key codes
through `internal/hidkeys.FromLinuxKey`, and passes the resulting usage through
Tenfoot's source-aware play-key handling and ordered `SendPlayHID` path. SDL uses
its keyboard instance ID and linuxfb uses its evdev fd as the physical source.
Tenfoot tracks each physical keyboard's held and suppressed keys by source and
HID usage in all sessions, including the name-mapped keyboard path. Suppression
follows that keyboard until it releases the key. A contribution records an input
admitted to the ordered queue, not proof that the guest consumed it. If multiple physical
keys, on one keyboard or across keyboards, contribute the same core key, a
release clears that key's hold and modifier state immediately; the core release
is queued once no other unsuppressed admitted key contributes it. Disconnect
discards the lost device's holds and suppression on both SDL and evdev, and
releases only keys no surviving admitted physical key still holds.
During a same-session surround transition that keeps machine focus, an
already-admitted key can still send its neutral release; new presses stay fenced.
The 1.1 ABI retains its 1.0 keyboard and relative-mouse capabilities; an active
`fes.mouse.relative` 1.0 interface receives the same supported-generation
binding.

mister-agent observes `CoreObservation.KeyboardHID` (package and generation) and
routes keyboard frames to `internal/input/keyboard_hid.go`. Host-stream and
kit-local holds are kept per source and posted as their union; posts are ordered
and do not hold the controller-port lock. Each change posts all nine rows with
`set_keyboard_hid` for the observed generation. If the runtime does not know the
prior core state, it clears all nine rows first. It applies releases before
makes, so a mixed row can be written twice. A failed post leaves the
state unconfirmed, so a repeated press or release
posts it again rather than reporting success. A probe that does not confirm
the core keeps that HID binding and its held keys. The kit-local release that
meets that probe, and a later release while that generation stays bound, still
posts the neutral rows. A press waits until a probe confirms the generation is
active. If the release post failed, the next confirmed observation of that
same generation posts it before the new frame. That replay stays unconfirmed
until `set_keyboard_hid` succeeds. A later kit-local frame posts it again under
the input lifecycle lock, including a gamepad frame while controller ports stay
bound and skip observation. Confirmed idle, or a confirmed different
generation, drops the retained binding and does not replay those keys.
Source release posts the remaining holds; lease expiry, core replacement
and Stop neutralize best-effort, and the runtime itself neutralizes on Hold and
Stop. Controller frames of the same session still use `set_controller` ports 0/1
with `keypad:0`.

For a `fes.keyboard.events` generation the nine rows of `set_keyboard_hid` are
the keys that are down, and the runtime does not write them to the core. It
keeps them as the desired key set and its keyboard thread sends the core one
`KeyboardEvent` (key press or release) per changed key until the keys the core
has accepted match. A core that refuses an event (scanning off, a command reply
in progress) is retried, and an event the guest's keyboard clear dropped is
sent again. So `set_keyboard_hid` succeeding means the runtime holds the state,
not that the guest has read the keys, which is the same "admitted, not
consumed" rule as above. mister-packages `docs/computer-io.md` ("Key events")
is the contract.

### Shared controller ports

Tenfoot forwards physical keyboards on player 0 without reserving a gamepad
port. Only physical gamepads occupy the two stable controller slots: the first
two pads opened take ports 1 and 2 (pads present at startup in `/dev/input`
order, later ones as they are plugged in, each taking the lowest free port) and
keep them until unplugged. The kits' `081f:e401` fixture pad is the
exception: when an arriving non-fixture would otherwise get a higher port or
none, the fixture releases its old port and takes the next free port, if any.
Held hat and stick directions already reaching the core follow it, except
suppressed input and directions remapped to Select or Start. A menu-only
fixture does not reclaim a subsequently freed port. A later pad that finds
both taken never reaches a machine: it drives the menu where a pad with a port would, and its Guide button still stops
a kit-local core. A `-input` node the classifier cannot place also takes a
port. Keyboard
connection or removal does not shift either controller. Keyboard disconnect
releases its held keys independently.

On a keypad session, a portless pad's Select reaches the focused launcher while
its controls own input, including the cartridge picker. During play the
portless pad cannot send Select to the machine or use it as a menu command.

If an HDMI control transition leaves display ownership uncertain, a portless
pad's B uses the same guarded return-to-play operation as a ported pad. Other
menu commands stay blocked until display ownership is known.

An observed `fes.gamepad.ports` 1.0 interface (under `fes.application` 1.0 or
`fes.computer` 1.0) attaches the ordinary host session
input stream and reports `core_package.gamepad: true`. It has two digital ports;
optional `fes.keypad.ports` 1.0 adds a twelve-key mask on each port. Attachment
uses exact observed interface versions, not a core-ID allowlist. A migrated
Coleco package omits `fes.keyboard`, so its pad does not pass through the old
controller-to-ZX81-matrix translation. Packages that still declare
`fes.keyboard` retain that translation.

A MiSTer port (`fes.mister-shell`) declares `fes.gamepad` 1.0 and takes the same
two ports: port 0 is the core's joystick 0 and port 1 its joystick 1. Its pads
have twelve buttons, including X, Y, L and R. The DE25 Dreamcast library
package uses `fes.gamepad.ports` 1.0. With that interface active and the
descriptor verified by `protocol.DeclaresDreamcast`, the agent also accepts X
and Y on the Maple pad and sends them in snapshot bits 8 and 9.

The DE25 Nintendo DS package requires both active `fes.gamepad.ports` 1.0
and a descriptor matching `protocol.DeclaresNDS` (any non-empty core ID with
the DS loader, memory, and native capture interfaces) for twelve-button input.
On each port the agent sends Up, Down, Left, Right, A, B, Select, Start,
X, Y, L and R in bits 0 through 11 of the `set_controller` snapshot.
The runtime puts each DS button where a real DS has it: a pad's bottom, right,
left and top buttons (A, B, X and Y) press the DS's B, A, Y and X.
Other ports cores reject X, Y, L and R. Only the MiSTer shell can bind
the additional sticks and buttons from `fes.gamepad.analog`.

`remoteinput.Event.Player` and the existing binary frame's `Player` carry port
0 or 1. Omitting the JSON field preserves port 0. The public
`POST /api/v1/session/input/event` and paired launcher's existing NDJSON stream
carry the same event. For example, this presses player 2 Right; changing
`Action` to 0 releases it:

```json
{"event":{"Player":1,"Device":1,"Kind":1,"Action":1,"Code":103,"Value":0}}
```

Gamepad codes 100–107 remain Up, Down, Left, Right, A, B, Start, Select.
Keypad codes 120–129 mean digits 0–9; 130 means `*` and 131 means `#`.
These are semantic gamepad-button events, independent of a keyboard layout.
A kit pad's saved profile can bind its spare buttons to `keypad-0` through
`keypad-9`, `keypad-star`, and `keypad-hash`. Keypad events require the observed
keypad interface. For packages advertising `fes.keypad.ports`, gamepad Start
also asserts keypad `1` (the common one-player game-select key), and Select also
asserts keypad `*` (the common replay key); both ordinary gamepad bits remain
set. Explicit keypad events combine with these aliases in the same keypad mask.
Host snapshots and reconnect replay retain each player's buttons and axes
separately. Axis directions use an 8000 deadzone and combine with held digital
directions, so centering a stick cannot release a held D-pad.

On the local socket each player index is its own claim. When a pad is
unplugged, tenfoot sends the releases for that pad's held buttons and then a
departure event, which releases that player's claim without closing the shared
feed or releasing the surviving pad. The departure marker is a gamepad button
release with code and value zero; it is consumed only on the local route and
rejected by the host stream. At most two pads contribute.
The kit keeps Select+Start stop chords separate per controller: tenfoot tracks
held and sent buttons per pad, and a chord needs both buttons on one pad. If
the pad that started the one-second hold lets go while the other pad still
holds its pair, the hold counts from when that other pad completed it. When the
active core has only the legacy single-pad contract, the kit retains the prior
merged port-0 behavior, including input from a surviving second physical pad:
the agent's pad merge keeps each kit pad's holds separately and unions them, so
one pad's release leaves the other's holds in place. A departure changes
nothing there, because a keyboard shaped onto player 0 may still hold
controls. SDL physical-device assignment is unchanged; clients can submit explicit
players through the shared API without room or renderer changes.

The native target controller selects `controllerPortsSink` from a fresh runtime
capability observation under its existing input lifecycle lock. For ports cores
it bypasses uinput and sends the local protocol-2 `set_controller` full snapshot:
`package_id`, `expected_generation`, `port`, `buttons`, and `keypad`. Digital
bits are Up, Down, Left, Right, A, B, Select, Start, then X, Y, L, R for a
MiSTer port only; keypad bits are 0–9, `*`, `#`.
For a MiSTer port whose active interfaces include `fes.gamepad.analog` 1.0 the
snapshot also carries `axes` (left X, left Y, right X, right Y) and the bits
L2, R2, L3 and R3 (codes 113 to 116; the right stick is axes 202 and 203), and
the left stick is no longer folded into the direction bits. For every other
core the agent refuses those codes, so the host API and Tenfoot do not send
them: Tenfoot keeps pressing the D-pad from the left stick, and sends a
machine that takes sticks each stick's whole travel outside a small rest zone
(`stickTravel`), at most once a pad per input poll.
The runtime validates the complete request and owns the physical GP writes.
The kit-local feed is a unix socket at `/run/fogcast/local-input.sock` (mode 0600),
not another network endpoint, and there is no additional virtual-device discovery rule.
The agent serializes its local socket binds when temporarily changing the
process umask, so concurrent input, control and software socket startup cannot
restore another listener's temporary mask as the agent's permanent mask.
For an active package that declares the optional
`fes.joystick.keyboard-matrix` 1.x interface (today the Master System) with active
`fes.keyboard` 1.0, the agent maps kit-local pad directions and left stick to
Shift/Z/X/C and A to V on that keyboard matrix. The declaration, read from the
package descriptor, decides this; the core id does not. Other buttons stay
on the pad. Each physical pad retains its own buttons and axes;
their desired matrix keys combine by OR, including opposing stick directions.
A matrix post that fails stays unconfirmed. The next local pad frame first
neutralizes that exact uncertain source while preserving confirmed remote
contributors; held local mappings remain suppressed until their physical
contributors release. A proven pre-dispatch failure can instead retry the
current desired state.
Source detach or disconnect skips an unbound, empty matrix sink when no
`fes.keyboard` capability, matrix binding, or pending matrix neutral is active,
so non-matrix HID cores without controller ports (such as `fes.pc386`) can
detach without issuing an unbound matrix write. For a fresh, unbound matrix
sink, lifecycle cleanup may omit the matrix write only after a fresh explicit
observation with a valid runtime instance confirming either idle or an active
packaged core without `fes.keyboard` (raw development RBFs and active matrix
cores remain rejected).
That proof applies to the current guarded cleanup only: it cannot authorize an
unbound press or hide an unrelated cleanup failure.
Synthetic pad keys, the physical local keyboard and the remote keyboard retain
separate contributions, so one release cannot clear another device's hold.
Per-player pad controls survive a core transition for release bookkeeping,
including aliases and mappings absent from the new core. If a reader disconnects
with controls held, its affected matrix keys remain quarantined: a new raw
reader has no source identity or physical snapshot that could prove their
release. This quarantine lasts for the agent lifetime; an agent restart clears
the bookkeeping but does not prove the physical controls were released or
prevent a still-held control from being presented again. Unrelated mappings and
disconnects with no held controls remain usable. A same-reader departure that
still has ambiguous contributors quarantines only their mapped keys and retains
unrelated player contributions.
Local pad frames do not also enter the virtual gamepad. Other cores retain the
single virtual gamepad and keyboard sink.
Installed-core inventory uses a separate root-only HTTP socket at
`/run/fogcast/local-control.sock` (mode 0600, no bearer). Its
`GET /v1/local/cores` route lists installed packages and descriptor-derived
setup readiness. The host library remains authoritative for game launch
readiness; inventory does not itself launch or stop a core. The rooms engine
can list installed cores through the injected `kit.cores` client. A listed
core names `keyboard` when its package requires `fes.keyboard.hid` or
`fes.keyboard.events`, or plain
`fes.keyboard` 1.0 with `fes.video.session-display` 1.0 and no cartridge ROM.
The Master System reuses that matrix as a joystick
(`fes.joystick.keyboard-matrix`), so it is not a keyboard requirement.

A pad or USB keyboard on the kit writes input frames to
`/run/fogcast/local-input.sock`; keyboard frames carry the key's USB HID usage
(`internal/hidkeys`, from evdev `KEY_*`). mister-agent
shapes them with `playhid.StreamEvent` from the runtime's controller-port and keyboard
capabilities, then applies the same keypad Start/Select aliases as the host stream.
HID sessions keep the usages; `fes.keyboard` and native cores first map a usage to the
ZX81 matrix or arrow code the kit sent before HID, so those cores see the same keys.
The managed kit bundle enables acknowledged local-keyboard recovery in both
the agent and kit-host launcher. The target arms its recovery fence before
serving input; the native launcher requires a fresh physical snapshot. An
authority generation change triggers a new all-device snapshot even when no
device has changed or reported a fault since the previous snapshot. An
unmanaged target defaults off and can opt in with `FOGCAST_LOCAL_KEYBOARD_V2=1`;
an invalid value fails agent startup. Optional SDL kit-host mode reports the
physical keyboard unavailable, while paired-host SDL remains available.
The feed is not an HTTP route. For kit-host HID keyboard events, each frame
has a record carrying the observed lease generation, exact HID package/core
generation and launcher queue epoch. The target agent accepts records only on its root-only socket and admits each edge
against that execution generation, re-observes the HID binding under the
lifecycle lock, and holds the admission until the write ends. The owning host
requests keyboard admission against the attached input session and its exact
runtime instance, package and core generation using the execution lease token.
The instance is carried from the attachment offer; a later runtime cannot
inherit an admission even if its package and generation match. For a kit-local
host lease (which has no remote input attachment), v2 `BEGIN` admits the local
lease directly and binds the observed HID generation on the target unless an
uncertain local HID contribution is still awaiting retirement; non-local hosts
still require `/v1/input/attach` and `/v1/input/local-keyboard` to bind and
admit the HID sink. The host retries
that idempotent request within a bounded interval and reports `local_keyboard`
as `ready` or `unavailable` in input status. Admission survives remote input
disconnect or detach for the same execution lease and core; Stop, replacement
and lease loss end it. Revocation
cancels and drains admitted writes before neutralization; a queued event never
advances to a replacement. Raw pad and mouse events share the connection and
retain their state across keyboard binding changes. They keep that connection
also while no keyboard is plugged in, or one whose capabilities fail the
snapshot check: the launcher then gives the snapshot permit back
(`declineNativeKeyboardSnapshot`), leaves the guest keyboard quarantined and
connects again only when a keyboard comes, goes or resynchronises. A keyboard
that also reports media keys on its event node (evdev codes of 256 and above)
passes the check: the snapshot and the gate use its codes 1 to 255 and drop the
others. A device with key code 0, or with no code below 256, fails it. The
launcher shows the physical keyboard as unavailable for a quarantined guest
keyboard only while the machine has the display. The agent
adds up mouse reports that arrived while an earlier one was on its way to the
core and have the same buttons (`mergeWaitingMouse`), so a slow runtime reply
does not make them queue. A keyboard reset retires
only the local keyboard contribution; failed neutral posts are reported and
retried on the original binding until confirmed, replaced or revoked. Focus
and Stop fences still apply. Frames are delivered only
while a runtime core is bound. A kit-local HID release is the exception: when a
probe fails, a release for the generation that probe kept is still posted. If
that post does not land, a later local frame retries it under the same lock,
including when controller ports are bound. The release stays unconfirmed until
the post succeeds. Delivery takes the same input lifecycle lock as host
attach and core replacement. While replacement holds that lock, from ReleaseAll
until the finish callback, an arriving frame is dropped before observation, binding,
or writing. The status read that binds a local frame, and the set_keyboard or
set_controller post that follows it, are each limited to 250ms while the lock
is held, so a stalled runtime reply drops the frame and releases the lock.
Idle observations and active observations without a controller-port binding
are cached for 250ms, then refreshed. An unavailable observation retires local
pad holds with a bounded neutral post. A failed post remains pending and keeps
the observation cache invalid; the next frame refreshes status and retries before
accepting input. Failed socket-disconnect cleanup preserves that pending neutral
too, including physical keyboard releases. Confirmed idle, a different core or a
changed runtime generation
discards the old contribution without posting its release into the new core.
Local frame drops, including idle,
replacement and delivery refusals, are counted by `LocalInputDrops()`.
The agent logs the cumulative drop count at most once per second when it grows.
The local listener serves one writer synchronously; that writer must close
before its successor can deliver frames.
Host attach and the host stream keep their own deadlines.
The host stream does not hold the controller-port mutex across
set_controller, so a slow remote post cannot block kit-local delivery.
The host stream and the local socket keep separate
button and axis state. On one player they combine by OR for buttons and keypad bits
and by the larger stick deflection for axes, so a release or a centred stick from
one source leaves the other source's hold in place. Local pads occupy P1 and P2
first; a remote pad uses the next free port, and Coleco's two-port limit rejects
a player that does not fit. Claiming local P1 immediately moves an already connected
remote P1 to P2; remote players without a free port still retire released buttons
and centered axes from retained state. Releasing the local claim therefore cannot
replay controls the remote player has already released.
Closing the local socket releases the local source
only. Tenfoot writes physical pad and USB keyboard events to this socket
through `ui/localfeed` while a kit-local core it launched is running. That feed does not use the host
session's input.ready, launcher.json reachability, or which host holds the
lease. The controller Start button never exits a kit-host launcher, including
while session ownership is unavailable or changing; a supervised launcher
would otherwise immediately restart during somebody else's play. Desktop
launchers keep their existing Start-to-quit behavior. Select+Start held for
one second posts an explicit `POST /api/v1/session/stop`
for this host's active or failed session: `retain_lease` false with the captured
play. On a kit host the stop chord and roomless Guide, F12, and Ctrl+Home
shortcuts require matching owned-lease and session observations from the preceding
five seconds; a foreign, missing, future-dated or stale observation is consumed
without posting Stop or interrupting local play. Package plays send that generation. Package-free plays send the session
id, launch flight, game, and target, and are not posted unbound. A queued chord
keeps the play from chord time. Idle cleanup releases that play's grant and
renewal of that grant stops; grants retained on other targets stay until shell
exit or Release kit. A release that fails after idle retries the idle-grant
release rather than the captured play. Rooms B/Back stays the retain
request. Kit-host launches and stops use the host session API; the local-control
socket exposes core inventory but no launch or stop route. A busy foreign lease
keeps the existing local pad and play-HID fence, and this launcher cannot stop
it; delegated physical-keyboard input follows its separate authority checks. Stop and kit
menu actions stay on the kit. If the
socket is not listening, play input reports
the failure, waits one second before dialing again, and does not post the pad
to the host. Remote pads go from the host to the kit on that session's input
stream (`POST /api/v1/launcher/input` for a pad on another machine, and
`POST /api/v1/session/input/event`). The host reuses an attached, ready
stream only while the core, package, generation, keyboard, gamepad-port,
keypad, and relative-mouse capabilities still match. Status reconciliation
replaces the stream when any of those change. An explicit attach of a
stream that no longer matches is refused and leaves the existing stream
in place. When the host has observed that the stream is unavailable and cannot
reconnect, a new launcher input POST or event POST returns 503
`INPUT_UNAVAILABLE` (`no live input stream`). A host whose configuration does
not enable `[remote_input]` has no input bridge for the session: attach,
detach, tap and event return 503 `INPUT_UNAVAILABLE` (`remote input is not
enabled in this host's configuration`). When `[remote_input]` is enabled but
the per-target bridge for that target could not be built, the same routes
instead return 503 `INPUT_BRIDGE_FAILED`, naming the target and the build
error, so a bridge failure never reads as a configuration problem. Both checks
come before the kit-lease and connection checks, so a disconnected or
foreign-leased target gives the same answer. An already-open launcher stream
ends when a subsequent event encounters the loss or its read timeout expires;
its initial ready response does not acknowledge individual events. Launcher
clients can request sequenced event receipts; the original stream has no
per-event response. Single-event POSTs and launcher events wait for a
correlated bridge receipt that the sink accepted the emitted frames under its
current focus policy. Mappings may emit no frames, and acceptance can include
intentional no-ops; neither proves guest consumption. An uncertain write,
rejected input or missing receipt returns 503 `INPUT_UNCONFIRMED` for a
single-event POST, or an `unconfirmed` launcher receipt followed by closure:
the event may have applied. The host closes its connection
without replay, clears its held-input snapshot and attempts to stop the bridge;
the error does not confirm remote release. This adds a bridge round trip to each
event. A timed key tap separately probes its capability and waits for a
completion receipt; a pre-post refusal returns `InputFlagReceiptRefused` and
HTTP 409 `INPUT_REFUSED` while leaving the stream open, whereas post-press or
unconfirmed failures close the stream and return 503 `INPUT_UNCONFIRMED`. Receipt capability is
probed before the first confirmed event on each connection; an older kit bridge
still attaches but cannot accept confirmed remote input. Kit-local pads stay on the unix socket
and do not silently fall back to the host.

Disconnect of the host stream releases the remote source. Lease expiry, core
replacement and Stop neutralize every source on both dirty ports. A failed
write remains dirty because delivery may have happened. Cleanup attempts both
ports and propagates failures. A reconnect cannot publish its replay until the
old stream finishes releasing input. Core replacement uses the existing input
barrier; every cleanup retains its original package and generation. A failed
zero request may retire old local state only after a fresh runtime observation
proves clean idle or a different active generation. Same-generation failures,
unavailable observations and reboot-required states remain errors; cleanup never
zeros a replacement core. New generations begin with empty host and target state.

The host package store validates and atomically publishes immutable archives by
package ID. Serialized publication checks request cancellation after acquiring
its lock and before linking an archive. Catalog schema v8 associates each
stable game entry with an explicit package ID and optional media role/digest.
Multiple titles can use the same core. Importing a package or media object does
not select or activate it.
The `fpga` browse platform is not a cartridge/runtime system. Library scans
exclude its logical root. See [package library API and operations](core-package-library.md).

`fogcast/core_packages.go` owns installation, inspection and checked selection.
`internal/hostapi/core_packages.go` exposes those operations. Read-only target
`POST /v1/development/core/inspect` stages and invokes native `inspect_core`
without acquiring a physical lease or replacing input. The target runtime
remains the compatibility authority. Target transitions can report busy;
failed inspection cleanup cannot report compatibility success.

Package-backed `session/launch` uses the confirmed-package transition with
explicit library context, before ordinary game launch detaches prior input/media.
The service resolves selected immutable bytes under lifecycle admission, then
records the library identity only for the exact confirmed package generation.
Changing the selection affects future launches. Runtime status stays truthful;
the host adds its explicit library association and does not infer one after a
restart. Existing ordinary cartridge launch and Stop paths remain in place.
Replacing a recognized-ABI native package session with a cartridge title stops
the package-load target and clears package ownership first. True diagnostic sessions still require an explicit Stop.

Library titles whose installed package has a recognized play ABI
(`fes.simple-computer` 1.0, `fes.simple-game` 1.0, or `fes.application` 1.0)
resolve to `execution: fpga_native`. `fpga_development` remains the no-ABI
fallback and the explicit LoadDevelopmentRBF / development-core path. Target
status may still report `development: true` for the package-load transport;
the host session and catalog labels follow the ABI policy, not that flag.
A library launch on the DE25 MiSTer shell (`de25-mister-shell-v1` with
`fes.mister-shell` 1.x) keeps its game ID and system under the selected
target, package ID and generation. FileIO replies and later status reads can
then identify the same title for per-game options and Stop. Removing or replacing
the package drops that association. Shell sessions keep
`fpga_development` execution.

After a host restart, an in-progress recognized-ABI package session is
reconstructed as `fpga_native` from that CorePackage ABI. A raw development
RBF or unknown ABI still reconstructs as `fpga_development`.
A failed development observation keeps that execution and the kit's package
and recovery evidence. The host drops the reported game and system from the
retained play and from the status it returns. `GET /api/v1/status` for a
named target and for a paired kit copies that returned status, so the
response omits the game the kit was recovering from.

Media objects are immutable SHA-256-addressed bytes in the existing catalog
database. Ordinary host media imports accept 1 byte through 256 MiB
(`protocol.MaxStreamContentBytes`) independently of target media capacity;
allocating in-RAM helpers and the `fes.simple-computer` media-stream contract
remain at 32 MiB, and hard disks use their own 1 MiB to under 128 GiB route.
Imports stream to a private temporary snapshot before taking a database writer
transaction; SHA identity, declared length and cancellation are checked before
atomic metadata/chunk publication. Schema 8 stores new objects in 64 KiB chunks,
retaining schema 7 inline objects. Reads verify contiguous chunk order, size and
digest; launch receives a verified private snapshot, never a live database
cursor. A snapshot of up to 64 MiB is a file in the temporary directory, which
is in RAM on a kit. A larger one (a hard disk or CD image) is a file in
`<catalog>.media`, beside the database, so importing or launching such an image
needs that directory to be writable and the image's size free on its disk for
as long as the snapshot is open. A hard disk image over 32 MiB stays there as
a file (`catalog/media_files.go`) and is opened in place, without a snapshot. Making the image of a WHDLoad game takes the
same again beside the database. Failed imports and closed snapshots remove
temporary files. Those outside the temporary directory lose their name as soon
as they are open, where the system allows it, so a crash leaves none. Backups
still cover a single catalog database, not a second persistent asset directory.
Interrupted import reads preserve cancellation and deadline errors through the
service boundary rather than classifying them as invalid media.

`protocol/core_media.go` projects supported transport semantics from exact
package ABI/interface declarations. When a shared unit has machine-specific
source images, its capability also reports that format. A ZX81 family
package (`fes.machine.model` with the ZX81 tape) takes `.p` and ZX80 `.o` files
for next-start setup; an installed one-model `fes.zx80` package takes `.o` only.
The offline
`core-media-capabilities` API/CLI separates `import_max_bytes` storage policy
from each role's `min_bytes`/`max_bytes`, format and transport. It explicitly
reports `source:declared-contract` and `compatibility:unknown`: this is not
a live target observation. Unknown versions expose no supported roles, and
optional interfaces still require active runtime support at launch.

Legacy target delivery accepts role `blob`, 1..16384 bytes, for declared
`fes.simple-computer` 1.0 or `fes.application` 1.0 and `fes.media.blob` 1.0
capabilities. Application controller ports and keypads compose with either
media transport; they do not change the selected transport or its size limit.
A package with `fes.mister-shell` 1.x (any minor) and required
`fes.media.blob` 1.0 declares `fes-mister-shell-file-io-v1` transport.
A package with
both required `fes.media.blob` 1.0 and required `fes.media.blob-stream` 1.0
uses the explicit stream transport; for the MiSTer shell this is
`fes-mister-shell-file-io-stream-v1`. The `de25-mister-shell-v1` profile
allows unbound streams up to `MaxMediaStreamBytes` (33554432 bytes, or
32 MiB). A bound library game can use the active port's larger advertised
limit.
The default library range is 1..32768
bytes. The pinned MiSTer profiles declare 1..4194304 bytes for Mega Drive,
1..524288 bytes for Master System, 32768..65536 bytes for Game Boy,
32768..4194304 bytes for SNES, 24592..40976 bytes for NES, and
8192..1048576 bytes for PC Engine HuCards. Game Boy Advance streams accept
an unbound 32 KiB diagnostic, an 8 MiB library cartridge with SRAM, or an
8 or 16 MiB library cartridge with 128 KiB Flash or EEPROM. The runtime
also admits 16 MiB Flash-plus-RTC cartridges in the Pokémon Ruby, Sapphire,
and Emerald families. Tenfoot uses the same launch and Stop path.
Streamed library launches bind the ROM digest and game ID for persistent
cartridge or console backup memory for the DE10 upstream-binary programming
profiles `mister-megadrive-v1`, `mister-gameboy-v1`, `mister-snes-v1`,
`mister-nes-v1`, `mister-pce-v1`, and `mister-megacd-v1`, and for
`mister-gba-v1` at the 8 MiB retail or 16 MiB flash size. For these DE10
profiles, the runtime checks the exact cartridge header and ROM length.
Every MiSTer port on `de25-mister-shell-v1` gets the same binding
(`protocol.MisterShellActive`), decided by the profile and not the core ID. The
runtime mounts the game's save on the core's SD slot 0 at the end of the
download, when the core's own configuration string offers "Save Backup RAM", and
a PSX disc gets its memory card. Stop collects the save before the core is
unloaded, so the agent allows every MiSTer port at least 15 seconds to stop. A save
that cannot be collected or stored is a reported failure, never a silent loss.
A core that never finishes reading the save it was given has not run the game,
so there is none to collect: Stop ends it and that save stays as it was.
Nothing is written during play: a power loss loses progress since the last
Stop. The record layout is `mister.save.image` in
`sources/mister-packages/docs/media-data.md`. Unknown
stream versions do not widen legacy delivery. The raw `core-media PATH`
CLI and its host development endpoint retain their original 16 KiB limit.

Stream delivery uses authenticated target `POST /v1/development/media-stream`
with fixed `Content-Length`, `application/octet-stream`, package/generation
headers and the existing kit lease. It shares lifecycle and update exclusion
with legacy `/v1/development/media`; it does not add a host management route
to the paired launcher listener. The adapter stages through a bounded buffer,
honors request/lease cancellation during staging, then rechecks identity and
observed limits before the single protocol-2 `load_media_stream` request:
`path`, `expected_package_id`, `expected_generation`, and `size`.
Legacy `load_media` is unchanged. No network caller supplies the staged path.

Runtime `capabilities.media_stream` and target `core_package.media_stream`
carry the exact interface version and observed `min_bytes`, `max_bytes`, and
`chunk_bytes`, associated with the active package and generation. Admission
uses the coordinator's retained copy of that observation from normal package
activation. Status snapshots deep-copy it so callers cannot mutate retained
media admission through a returned capability pointer. Admission
requires min=1, max=32768..33554432, chunk=512 and both active interfaces;
missing or invalid observation fails closed. FogCast still caps selection and
delivery at the profile maximum even if an endpoint reports more. The
effective limit is the smaller of the declared profile limit and the
endpoint's observed maximum.
The runtime owns the actual endpoint query and physical transaction. Generated
constants live in `protocol/internal/generated/fes_simple_computer.go`, retaining
the shared emitter's `generated` package. The runtime serializer fixture at
`internal/misterruntime/testdata/protocol-v2-media-stream-responses.jsonl`
tests the C++ JSON/Go decoder boundary, not physical hardware behavior.

`fogcast/core_media.go` rejects assets outside the selected capability's size
range before opening a verified snapshot or activating hardware. Library
storage/import and target delivery deliberately have different limits.
It validates selection and snapshots bytes before package
activation. One lifecycle admission spans package activation, media delivery,
and any Stop/recovery cleanup. Delivery binds the confirmed package ID,
generation, target and target ID; failure is not a usable launch. Kit, tenfoot,
and CLI use the same session launch path, with no core-ID media registry.
Launch target binding occurs only after lifecycle admission. After activation,
media failure receives a separate bounded cleanup deadline, including when the
launch caller canceled or timed out.
Snapshot close failure after delivery enters that same Stop/recovery branch;
it cannot turn a running launch into an error without attempting cleanup.
For stream delivery the host uses `max(UploadTimeout, 150s)`, still bounded by
the caller's deadline/cancellation. The target retains its operation owner for
a bounded 135s call covering the runtime worker's 120s budget after staging.
Legacy delivery retains its configured host timeout and existing 15s adapter
budget. Ambiguous mutation replies are never replayed. These tests and limits
make no SMS execution, mapper, or hardware-acceptance claim.

Schema 7 seeds the historical Coleco diagnostic and binds existing Coleco
entries once, preserving game IDs and history. The licensed source remains in
`catalog/seeds` for migration only. New entries select media explicitly;
cleared selections are not restored on restart. Package/media selection affects
the next launch, not the active session. The raw `core-media` development
operation remains available. This transport is not a retail compatibility
claim or support for arbitrary new media roles.

A confirmed package activation commits its host-side ownership only after the
previous host executor stops successfully. If that cleanup fails, the service
retains the host owner and a package recovery marker, reports the observed
FPGA package with the recovery error, and blocks input attachment. Stop or a
subsequent package launch retries target recovery and host cleanup before
clearing either pending owner.

Runtime reconciliation may report `State=idle` with a retained runtime error,
such as a failed native core load. Coordinator Stop fast-paths only clean idle;
it retries runtime Stop for idle-with-error and clears the error only after a
confirmed clean idle response. A failed Stop keeps the recovery error visible.

Protocol-2 inspection and core-data replies include runtime status alongside
the operation result. Their `ok` field reports whether that request succeeded;
an idle MENU fault can remain in the status `error` after MENU has recovered.
For these operations, an `ok:true` result with valid inspected identity or
core-data payload is success even when the same reply retains that MENU fault
in status. The adapter preserves the diagnostic in status without mistaking it
for a new operation failure. Status reads still expose it. `ok:false`, invalid
descriptors/data and physical load or recovery failures retain their existing
refusal paths.

An idle menu therefore does not by itself establish launch readiness. A new
explicit library launch can clear a retained idle legacy-launch error through
one leased Stop request before its single activation. If reboot discarded the
session's grant, the recovery path reads current kit ownership even for
address-only and target-scoped launches. It claims only after the kit reports
free; a held kit remains with its owner and a foreign grant is never taken over.
Source/media validation and API admission still apply. Cleanup must confirm
clean idle; active sessions, save failures, attributed package failures and
reboot-required states are not silently cleared. Cleanup failure blocks
activation and remains visible. This does not replay the earlier failed launch
or automatically reboot. Other recovery states still require explicit Stop or
operator attention. Kit launch diagnostics record the submitted game ID and
bounded result code, separately from the currently displayed selection, without
logging credentials or raw response bodies.

Stop errors additionally expose an allowlisted `stop_stage`, independently of
the target protocol `phase`. Admission health, ownership, status and lookup
backoff are distinguished from `target_stop` and later recovery. `target_stop`
means the client call began, not proof that the remote mutation executed. Stage
reporting preserves cancellation and protocol error identity. Explicit Stop
ignores the background lookup backoff timer, but still performs fresh bounded
health/version, identity, ownership and status admission. Polling retains its
backoff; Stop does not bypass those checks or replay a mutation. This fixes the
host-side backoff refusal, not every possible Stop failure, and is not itself a
hardware acceptance claim.


## Library video preferences

The household `[library].video_profile` setting accepts `direct` or `scanlines`
and defaults to `direct`. The existing library settings API and Tenfoot Settings
save it through the atomic `library-settings.json` overlay. Changing it affects
the next library launch; the running machine retains its selected parts and
composition identity. **Manage FPGA library** imports a video-part archive for
an explicitly chosen profile and shows each entry's resolved output and
available choices. Installing a published core also installs its declared
video companions through the same immutable inventory; those parts need no
separate manual import.

`catalog/core_video_parts.go` stores video archives in the existing immutable
chunk store. Schema 17 adds a separate inventory with one part per exact
`(shell_package_id, profile)`. Reimporting the same part/profile is idempotent;
a different part at that mapping conflicts rather than replacing it. The
profile is household metadata outside the immutable part manifest. Imports
accept archives up to 32 MiB in total, require the `fes.fabric.video.raster-rgb888`
socket 1.0 and its Atari ST map,
validate archive identities, and fully compose against the installed sealed
shell before storage. Reads recheck the archive, part identity and shell
binding. Video imports do not enter CPU expansion inventory.

| Host operation | Endpoint |
| --- | --- |
| List imported video parts | `GET /api/v1/library/video-parts` |
| Import a bounded binary archive for a profile | `POST /api/v1/library/video-parts/{profile}` |
| Inspect the next launch for an entry | `GET /api/v1/library/core-entries/{game_id}/video` |

`fogcast video-part-install direct|scanlines PATH` is the CLI for that import.
It snapshots a regular `.fexp` within the same byte bound before opening HTTP.
The local check accepts only `fes.fabric.video.raster-rgb888`; any other
socket returns `BAD_REQUEST` and is not uploaded. The accepted bytes are posted as `application/octet-stream`
to `POST /api/v1/library/video-parts/{profile}`.
`fogcast.ImportCoreVideoPart` reads the body again, requires that socket, loads the installed sealed shell named by the archive, and composes
the part against that shell before `catalog.ImportCoreVideoPart` stores it.
Storage still requires socket 1.0 and the Atari ST map. A lost response is not replayed. Success requires the returned part
identity, shell package and profile to match the snapshot.

`fogcast/core_video.go` considers only parts for the entry's exact installed
package and declared video socket. The closed shell contract is the Atari ST's:
format 3, `fes.computer`, a firmware ROM, the ST bus and one raster marker.
Repeated markers and unsupported versions are rejected even without installed
parts.
If the preferred Scanlines profile is absent, selection uses an installed Direct
part for that same shell. A valid selected Scanlines part works without
Direct installed. The shell's built-in Direct is the final missing-part fallback;
a core without a video socket uses its built-in output. An installed part selected by
either preference or fallback must pass integrity and composition checks with
the entry's selected CPU expansion; failure blocks launch before a target
mutation. The read-only resolution reports preferred and effective profiles,
part identity, built-in output, fallback reason and availability for each
choice. Absence of an installed part means unavailable, without asserting that
the core has insufficient LUTs or routing capacity. Successful composition
checks the part's actual changes against the exact frozen shell and its reserved
region.

Library launch uses the existing lifecycle admission and fully links the video
part and optional CPU expansion before dispatch. The agent receives the parts
beside the package and its firmware in the ROM-linked core load, recomposes them
independently and sends local protocol-2 `load_rom_composed_core`. The host
binds the complete parts tuple, programmed digest and generation to the library
session. The shell package, BUILD_ID, fixed video and audio/input contracts
remain those of the sealed base.

## Described-core persistent data

`fogcast/core_data.go` resolves a selected immutable library package under the
existing lifecycle admission, binds each data result to that package and the
current target, and exposes settings/progress APIs documented in
[the package library guide](core-package-library.md#persistent-settings-and-progress).
Host code consumes the runtime's `persistence_layout` metadata without a second
ABI registry. Selection rejects persistent-to-missing/different-layout changes,
including when no record has yet been written, and checks durable target data.

`targetclient/core_data_client.go` sends bounded archives and expected package IDs to
`internal/httpapi/core_data.go`; writes and library loads use the existing kit
lease. Read-only data inspection (`InspectCoreData`, `InspectGameCoreData`,
`InspectMediaRecord`, `ExportMediaRecord`) does not claim hardware or take the
launch/stop transition slot: the target coordinator serializes reads against one
another under a separate read hold without bumping `transitionEpoch` (so
`StatusWithRuntimeInput` stays live), returns `BUSY` immediately to new reads
once any transition is active or waiting, and lets transitions reserve admission
first and wait up to 2 s (bounded by caller context) for any single in-flight
read to release the runtime before proceeding. `internal/misterruntime/core_data.go`
privately stages/admit-checks exact bytes, supplies the fixed trusted
`/media/fat/fogcast/core-data` root, and calls protocol-2 `inspect_core_data`,
`update_core_settings`, or `load_library_core`. No network caller supplies a
filesystem path. Failed cleanup remains owned, and an ambiguous settings write
is never replayed. A successful settings-only write or definite admission/revision rejection
releases only the grant acquired for that operation; an existing session grant
stays held. Described-package Stop uses protocol 2 so retained unsafe
persistence recovery cannot trigger the legacy development autoreboot path.
Leftover staging from a failed inspect or settings cleanup does not divert a
later native-game Stop onto that protocol-2 path. Explicit library loads and
described-package Stop retain the same diagnostic dispatch events and native
event-dump import as the other runtime operations.

The runtime owns bounded record validation, revision CAS, settings/progress
semantics, atomic publication, and physical restore/capture. It refreshes a
same-core incoming record after outgoing flush, before activating the next
generation. Development `load_core` remains volatile. Active package status
reports persistence mode separately from its historical development execution
label and host library association. A safely resumed save failure preserves
its exact generation and can restore host input; unsafe persistence recovery
retains package/generation attribution in failed status and blocks input.
Existing post-activation HostOnly cleanup recovery remains unchanged.


## AT hard disk and pc386 machine record

The fixed-profile PC286 uses the ATA path below. The library sends a
game ID with a staged disk to bind its changes to that entry. Core data
stays volatile, so the agent inspects it without a game ID. A diskless
286 launch sends neither a game binding nor a machine record.

`fes.computer` 1.1 adds identity word 16 and the pc386 interfaces; FogCast
admits 1.0 and 1.1, and the agent accepts the runtime advertising one ABI at
several minors (unique by id and version). A pc386 library entry binds a raw
hard-disk image (`hard-disk` role, its own import route; images over 32 MiB
are files beside the catalog) and an
optional CHS override; otherwise the host infers geometry from the image's MBR.
Operators import the image with `fogcast core-hard-disk-install` or the web
library panel, both posting to `POST /api/v1/core-media/hard-disk`, which
returns the inferred geometry. They set or clear the override with
`fogcast core-disk-geometry` or the panel's geometry controls, both through
`PUT /api/v1/library/core-entries/{game_id}/disk-geometry` with the expected
package and media IDs.
Launch stages the image on the kit by digest (probe, then upload only when
missing), then sends the library load with the game, image digest and geometry.
The agent resolves the staged file and sends `load_library_core` with `game_id`
and `ata_disk`; the runtime writes the image into the DDR window before release.
Machine settings are a per-game record on the kit, read and written with the
library game ([package library](core-package-library.md#pc386-hard-disk-entries)).
The fixed disk takes no live media operations; Stop saves its delta.

## PC/XT per-game machine record

A `fes.pcxt-dos` package declaring `fes.computer` 1.1 with required
`fes.persistence.words` and `fes.pcxt.machine` uses a per-game machine settings
record on the kit (`video_card`: `0` CGA, `1` MDA, `2` Hercules; `mono_tint`:
`0` white, `1` green, `2` amber), keyed by the library entry's `game_id` under
`core-data/games/`. `GET` and `PUT /api/v1/library/core-entries/{game_id}/settings`
inspect and update `pcxt_machine` for those entries (the host binds the record to
`{game_id}` and rejects invalid values or conflicting setting shapes). To the
target agent, inspect sends `X-FogCast-Library-Game` and update sends
`X-FogCast-Library-Game` with `X-FogCast-PCXT-Machine-Settings`
(`video_card,mono_tint`). Launching a library entry declaring `fes.pcxt.machine`
attaches its `LibraryMachineBinding` for format-2 DE10 packages, format-2 DE10
wrapped initial-media envelopes (`LoadLibraryMachineCore`), and format-3 DE25
firmware-upload ROM loads, passing `X-FogCast-Library-Game` so the agent sends
`game_id` on `load_library_core` or `load_rom_library_core` (requiring any
`initial_media.game_id` to match `game_id`). The runtime restores the settings
words before CPU release and captures the record on `Stop`
([package library](core-package-library.md)).

For a pc386 package that declares `fes.media.pc-floppy`, a library entry with
the `floppy` role selects disk 1 as its boot image. Catalog selection and Home
readiness require an image readable by drive A:. Launch checks again before
staging an existing entry, then uploads the image by digest and binds it to
A: in the library load with the ATA disk empty. The BIOS tries A: then C:.
B:-only images can be imported and inserted into B: during a running session.
The live media path checks the geometry against the requested drive.
These floppy paths follow the declared `fes.media.pc-floppy`, not the core ID.
A disk's saved record uses namespace unit 1 for any core ID (`MediaRecordIdentity`),
and a live A:/B: insert checks only the entry's package, because the units exist
only on an active package that declares the drive. The runtime keeps its own
check of both, so a renamed pc386 machine works once its runtime picks these
by interface too.

## Initial Atari ST library disk

A writable format-3 ST library launch may omit the disk and boot to GEM with
an empty drive A. Required floppy interfaces declare hardware support, not a
requirement to insert media. The library can also format a blank FAT12 `.st`
(`POST /api/v1/library/atari-st-disks`) and bind it as that title's drive A.
Binding requires a format-3 firmware package with `fes.computer` 1.0 and
required `fes.media.atari-st-floppy` and `fes.media.atari-st-floppy-write` 1.0.
The launch path selects on those interfaces, not on the core ID, and so do
the disk shelves below. Store-only creation does not inspect
or require a package.
The disk shelves (`/api/v1/library/disk-shelves/{core_id}`), one per core
whose installed package declares a writable ST or PC/XT floppy, list the
disks made on the kit and the game disks with saved changes, and make, copy,
revert, rename and delete them. `shelfFamilyFor` in `fogcast/disk_shelf.go`
reads the core's installed packages (in package-ID order) and picks the
drive from the first that declares one; the response's `drive` tells
Tenfoot and the client what disks the shelf takes. A drive table names each
drive's unit and how it makes a new disk: a blank ST disk (`atarist`), or a blank or FreeDOS
PC/XT disk (`pcdisk`, the FreeDOS one copied from the core's bundled disk). A disk
made here is a library entry with a `shelf_disks` row in the catalog (schema
25), removed with its entry. Its saved changes are the kit's record for that
entry, read through the kit agent's saved-record routes; every shelf change
takes lifecycle admission, asks the kit first, and refuses the disk in the
drive. A new shelf disk has a random boot-sector serial, so each is its own
content-addressed medium. See the [package library guide](core-package-library.md#disk-shelves).

The host stores the formatted bytes in the content-addressed media store; later
GEMDOS writes stay on the existing durable drive-A record. When a disk is selected, the launch includes its
exact admitted raw-ST source and explicit game/base-media binding in the closed ROM envelope. The
host snapshots and hashes those immutable bytes before target mutation. The
agent rejects initial disks on development routes, stages them privately and
passes the fixed durable-media root to the runtime with the linked ROM load.
The runtime validates the source and saved record before replacement, refreshes
the record after outgoing save, uploads the chosen base or saved bytes while
execution remains held, binds the ready drive and then releases the CPU. A disk
failure cannot report a successful running launch. Every format-3 ROM-linked ST
library activation uses `max(UploadTimeout, 300s)`, including plain firmware,
cartridge-only, video-only and combined parts, with either an empty drive or an
initial disk. The validated launch source selects this budget; earlier caller
deadlines and cancellation still apply. Other cores retain their configured
upload budget. Existing live insertion/ejection keeps the running machine intact.
Launch confirmation checks both ROM/parts identities and the ready persistent
disk's game/base binding; an initial disk is a startup input, not an immutable
identity imposed on later live media changes.

## C64 Field Notes shelf

A C64 package with `fes.media.c64-disk-write` exposes a 35-track disk
shelf. When the verified `field-notes-64` catalog disk is installed,
Tenfoot offers a new notebook in addition to a blank disk. The shelf service
checks the selected package and the signed template's disk layout, copies it
into a fresh library media object with its own label and disk ID, and leaves
the template unchanged. Import happens only after kit compatibility checks.
Starting the resulting library entry launches the C64 with that personal disk;
normal saved-media handling keeps changes for that entry. A notebook disk is
not a C64 boot ROM, so setup still requires an available ROM unless the kit
already holds one.

## ROM-bearing package inspection

`corepackage` accepts closed format-2, format-3, and format-4 packages. Formats
3 and 4 carry exactly `manifest.toml`, `core.rbf`, and `rom-map.json`. The
format-3 `rom` manifest table names one ROM requirement (id, firmware/cartridge
role and exact binary source size) and binds the map's length and SHA256.
Format-3 identity uses its own domain and hashes all three exact members.
Format 4 binds its map and two ordered ROM requirements in the `rom_map` and
`roms` manifest fields; format-4 identity also hashes all three exact members
under its own domain. The maximum archive/import size is 65 MiB; format-2
payload limits and identities remain unchanged.

Import, private staging, inspection and restart adoption validate and preserve
the map. The Go reader checks its closed JSON shape, unique destinations and
source ranges, device/encoding, and binding to the manifest's payload digest
and source size through `expansion.ParseROMMap`. It does not trust a map
supplied separately by a media upload. Expansion composition retains the whole
sealed shell package, including the map, and its package identity.

ROM-map inspection streams closed objects and fixed 40-destination words rather
than retaining JSON copies of the whole map and every block. After the JSON
decoder checks a word's syntax, its 40 unsigned or null destinations are read
in one forward pass. It bounds maps to
32 MiB, blocks and words per block to 256, and unconsumed decoder input to 4 KiB
so oversized JSON values cannot grow the decoder buffer. Private staging reads
the declared upload into one bounded allocation, clones its small manifest and
borrows payload/map slices until publishing independent sealed files; other
archive readers retain independent member ownership.
Staging cancellation reaches map decoding and is checked between words as well
as during decoder reads, before any publication or hardware transition.

Format-3 library entries select one exact-size binary through the named ROM
selection API. The host sends a source-only `rom-link.json` envelope containing
the sealed package, ROM bytes and optional expansion asset. It does not run
Python or build the programmed RBF. The target negotiates `rom_linking: 1`,
validates the package/map/source bindings, composes any expansion, then applies
the ROM map using the Go linker before entering the input replacement barrier.

The runtime accepts `load_rom_core`, `load_rom_library_core`, and
`load_rom_composed_core` with the retained programmed artifact and a `rom_link`
identity binding the named ROM, map digest, source digest/size, and programmed
digest/size. It validates and rechecks the artifact before hardware mutation.
Bare format-3 and old initialized format-3 loads are rejected. Active status,
lost-reply reconciliation and restart adoption retain this tuple; adoption
relinks retained source inputs and compares the programmed bytes and identity.
Two ROM selections on the same core package are distinct active instances.

Production ZX81 exports use format 3. Existing format-2 packages retain their
launch behavior, including the older ZX81 Python prototype during transition.
The image selector preserves all three sealed format-3 members. Host-side tests
do not establish hardware acceptance or kit performance; those remain evidence
for the exact tested package and software.

### Local core publication

The systems catalog reports a package as installed only when its declared video
companion mappings also match. A previously imported base shell with missing
companions remains available for the ordinary Install action, which imports the
pair without programming the target. Conflicting mappings still require repair;
install does not replace them. Complete cached installs remain installed when
the original publication archive becomes unavailable.

FES publishes the ROM-less `fes.ramtest` utility in the standard catalog and
selects its OSS 100 MHz package for the factory image. The image selector
admits it through the same sealed package path; the kit-local installed-core
inventory marks it launchable without firmware or media, like Pong.

The optional `[core_catalog] path`, with a stable per-library `library_source_id`, selects a FES-published version-1 index.
`corecatalog` reads a bounded closed schema and verifies the canonical index
digest, contained relative archive paths, file size and SHA-256. FogCast stages
canonical package bytes and checks package/core identities before importing to
its existing core-package store. An entry may include `video_parts` references
with profile, part ID, contained archive path, archive size and SHA-256; the
entry's exact package ID binds every companion to its shell. The catalog digest
covers these references. `InstallAvailableCore` snapshots the canonical shell
and all declared companions, and admits each through the shared
`corepackage.AdmitFactoryVideoPart` real linker before any package or video
mapping is published. It then imports the shell and profile mappings through
the existing stores. Identical installs are idempotent; a different existing
profile mapping conflicts and remains intact. Package-only catalog entries
keep their existing behavior. This does not add video parts to mesh inventory
or change the kit-local cartridge launch path.
Available systems and manifest-derived setup
requirements are exposed under `/api/v1/core-catalog`; existing manual APIs remain
available when publication is disabled. Guided title setup writes the existing
catalog and ROM selections locally; target compatibility remains a launch gate.
It never acquires a kit grant, changes placement or binds a live session.
Publication namespaces are stable across generations. Serving-library identities
are configured separately, so identical local game ids from two hosts remain
distinct. Both identities are independent of executor identities. No second mesh catalog, coordinator or lease is introduced.

A successful catalog refresh retains online catalog state when the selected
package changes or is not yet installed. Changed references and their setup
choices are cleared; setup is fetched only for an installed selection. Setup
request failures do not masquerade as a failed catalog fetch.
Mesh projection preserves explicitly selected primary blob/disk content. Linked
ROM content supplies the primary slot only when no such media is selected.
Incomplete ROM selections retain their package-backed browse row; normal launch
validation still enforces required ROM inputs.

The tenfoot `core_library.go` overlay consumes `hostclient` catalog/setup
methods, reached through Settings → Systems. It keeps publication
and serving-library references intact without changing session placement. Existing
file enumeration, OSK, overlay geometry and renderer are reused; selected file
bytes stream to core-media after regular-file and descriptor size checks. BIOS
selection remains a separate explicit host API action. Asynchronous operations
lock overlay mutation and use bounded contexts; failed refresh retains cached
rows with setup disabled. App/renderer snapshots copy row data and pointer hit
routing gives the systems overlay priority over room/catalog widgets.

The system view reuses that overlay for installed-package setup,
sealed ROM selection and prelaunch media; catalogue setup also exposes declared
cassette roles. Required linked cartridge ROMs satisfy their package's startup
media requirement. The media picker checks declared format/size limits, and
launch retains the ordinary conversion and package admission checks. Setup
retains existing package, ROM and media choices on retry; it does not overwrite
a conflicting saved entry.

The Sinclair ZX81 room retains its local package/ROM setup, specialist expansion
import and prelaunch cassette selection. Its Library action browses the `fpga`
platform with the selected model's core ID, including local and imported source
titles across package versions. The picker saves a `.p`
selection as the role that package declares: `cassette` for `fes.media.zx81-tape`,
and `blob` for a legacy `fes.media.blob` package. Installed setup uses existing
package/library/ROM endpoints independently of publication. Media selection
retains the captured package and previous media ID for compare-and-swap; expansion
import does not fit the asset. Catalogue schema 16 adds optional `in_progress`
presentation, without changing immutable admission or shared wire definitions.
The hardware projection carries each setup's core ID through the tenfoot action;
bundled starter cassettes appear only where the entry's installed package
declares a `fes.media.zx81-tape` cassette unit taking `.p` programs
(`protocol.ReadsZX81ProgramTapes`), so an installed one-model
`fes.zx80` package gets none. ZX81 next-start setup imports `.p` programs and raw
ZX80 `.o` programs. The name of the selected tape picks the machine:
`SetCoreEntryMediaName` sets the title's model to ZX80 for a `.o` file and takes
it back to ZX81 for a `.p` file (`fogcast/family_core.go`). The same file moves a
title of a retired one-model core to the installed `fes.zx81` family package when
it is launched, with its model, ROM, media and saves; if the move fails, the
title starts on its old package. The Spectrum works the same way: a title of
`fes.spectrum128`, `fes.spectrum-plus3`, `fes.pentagon` or an older
`fes.spectrum` package moves to the installed family package, a `.dsk` picks the
+2A/+3, a `.trd` or `.scl` the Pentagon, and a snapshot a model that can run it.
`LaunchOn` does this once the kit is known, because each kit keeps its own
models. The C64 is one core too: titles of the five other C64 and C64C packages
move to `fes.c64` with their model. A launch is refused when the title's model has no ROM in its firmware
image (`launchModelROM`). The live-media selector continues to admit `.p` only. Machine-bound
tape-shelf reads apply the same starter filter, including the live picker.
After a successful ZX81 or ZX80 cassette import and media selection, tenfoot
records the picked basename with the strict `PUT /api/v1/library/core-entries/{game_id}/media-name`
route. The request includes the expected package and selected media ID. Schema
20 stores the name on the core entry and accepts it only while that package and
media remain selected. Changing or clearing media removes it. The paired launcher admits this strict single-slug
route so the kit request reaches the host catalog.
The workbench may suggest a same-target ZX81 package with required
session-display, HPS DDR and ABI-specific media interfaces when the selected
package lacks them. Optional declarations count only when the exact package is
confirmed active on the target; prelaunch candidates are not active, so their
optional interfaces do not enable the selector. It checks each candidate's ABI,
firmware and saved-media admission in package-ID order, continuing after an
incompatible candidate. For format-3 packages, candidates must share the
`machine-rom` firmware ID, role and source size; their sealed ROM-map digests may
differ. A package-inventory error omits that optional suggestion;
the selected package is inspected separately so an unrelated bad archive does not
hide the saved setup. The optional package inventory is read before lifecycle
admission so a slow inventory does not block live-session observations. The
saved entry, selected expansion and their readiness remain one admitted snapshot.
A format-3 title whose firmware ROM has no selection gets the host's
[bundled firmware](../../../docs/bundled-firmware.md) for that core, ROM ID and
exact size, when the host loaded one from its `[firmware] bundled_dir`. The
host derives that default for reads and launches without saving it as a user
selection, so a later bundle update changes the effective default. A saved
selection is preserved. Older setups may have saved the then-bundled ZX81 ROM
as their selection; if that media still exists, they keep it and may remain
ready after the host default is removed.
Catalog setup also leaves a selected bundled default
unsaved. `GET /api/v1/library/core-entries/{game_id}/rom?rom_id={rom_id}` returns an empty
`media_id` for that unsaved default, with its digest in `bundled_media_id` and
`bundled_default: true`. PUT responses use the same separation. Installed setup can use that digest as the
compare-and-swap expectation when replacing it. Library readiness uses the
validated bundled-object metadata rather than rehashing the image for every
title; launch still verifies the stored bytes. ZX81-family firmware is not
bundled.
When a title switches between format-3 packages that declare the same 8 KiB
`machine-rom` firmware (matched by ROM id and size, not core id), or a title on bundled
firmware switches to a package naming the same ROM ID and size, the host
rebinds the existing saved media ID to the selected package with the media-ID
compare-and-swap API. This preserves a user-selected ZX81 image; a selection
whose ROM ID or size differs remains stale and blocks launch until explicitly
replaced. If stored bytes fail integrity checks during rebind, readiness stays
false while the old media ID remains available as the firmware picker's
compare-and-swap value, so the selection can be replaced.
The attributed `zx81tapes` assets enter the existing media store only
after explicit selection. A menu-display kit enables live routes for a legacy
`fes.simple-computer` package only when that package advertises
`fes.video.session-display` 1.0 and `fes.memory.hps-ddr` 1.0. Home/Select first
requests `POST /api/v1/session/display` with `visible: true`, the captured
session ID and existing target/package/core-generation headers. `visible`
composites the plane over the machine picture, and `focus` says whether the
launcher or the machine receives input. An omitted focus is the one
visibility implies: launcher when shown, machine when closed. Requests name
it only otherwise, so a host and a kit that ship separately still agree on
opening and closing the room. A null or empty focus is refused, not
defaulted. A shown plane with `focus: "machine"` keeps machine input, as a
surround around the picture needs, and a peer that predates focus refuses
it. A closed plane requires machine focus. Moving focus on a shown plane
keeps its display generation. The same display route accepts a running
`fes.application` machine, such as the Coleco native shell, when its active
FPGA identity reports those two interfaces. Application machines have no
removable-media unit, so this path needs no media-unit identity or selection;
the computer path retains its existing media-unit checks. The agent's input
fence holds delivery during each transition, but only a launcher-focus request
retires held keys and neutralizes the mouse. HID keyboard holds and keys pressed
while focused are suppressed per source until release; delayed frames cannot
cross a focus cycle. A refused transition reconciles a pending neutral before
resuming machine input, and an unconfirmed neutral remains retryable.
Every agent reply that returns session status (`GET /v1/status`, session
display, live and unit media, development loads, Stop) carries the same
fresh, validated `input_agent_instance`; the controller's own value is never
passed on. Tenfoot applies each reply as a session observation and treats a
different input agent instance as a different play, so a reply without it
would retire the keyboard and close the room it had just opened.
Controller-port releases received
while the launcher has focus clear their retained source snapshot without
being sent to the core, so released buttons cannot replay when focus returns.
The agent-authorized launcher display callback accepts the kit-local host’s
matching busy projection for another FogCast host’s active lease. The launcher
may send physical HID keyboard edges through the generation-bound local route
while that same machine has focus; generic HID and unrelated kit operations
remain fenced under the foreign lease. Package, generation, target identity and
transition fences still apply.
The agent holds the launcher publication guard through the runtime display
transition and its prepare/finish exchange, so a replacement launcher cannot
adopt the previous plane while that transition is still in flight.
The runtime also neutralizes the single `fes.gamepad` interface and gates its
worker's nonzero snapshots during launcher focus. The fence ends focused when
the runtime confirms launcher focus. After a refusal it follows the focus that
the session's reply reports, and after an unconfirmed failure it stays focused.
The paired listener admits only
that kit's captured session, hardware/starter reads, exact starter imports,
media imports up to `MaxRemovableMediaBytes` (32 MiB, covering tapes, PC
floppies, and home-computer disks), dedicated `/api/v1/core-media/hard-disk`
and `/api/v1/core-media/cd` imports, and paired live
replace/clear/display, `/api/v1/session/disk/{insert,eject}`, and
`/api/v1/session/cd/{insert,eject}` operations. The unit still checks its exact format and
size on insert. These do not change the library's next-start media selection.
The Change media selector lists each observed removable media unit as a slot
on multi-unit cores (for example Spectrum +3 cassette and disk, or pc386 floppy
A:, floppy B:, and CD-ROM), showing each slot's label and observed state/name.
Opening a slot filters filesystem and saved-drive rows strictly by that slot's
interface and limits, loads that slot's own disk set from `entry.Slot(unit)`,
and preserves per-slot navigation state while switching between slots. A set
disk chosen there, or with the core screen's Next disk, goes in by media ID:
through `/api/v1/session/disk/insert` for a `fes.media.pc-floppy` drive (PC and
Amiga), which binds the game's saved changes to that disk, and through the live
media replace for every other unit. Both record the disk's file name. The
picker and the core screen find the set disk in a floppy drive by the unit's
observed `persistence.base_media_id`, and by `media_names[unit]` elsewhere. On
single-unit cores it opens directly into that slot. The selector header shows
`media_names[unit]` (with legacy unit-0 fallback to `media_name`) from the last
confirmed live-media insert, retained by the target's session coordinator for
that package generation. Eject, library disk insertion, and development-media
loading clear only the mutated unit's confirmed name because they can replace
that unit without providing a live-media filename; disk save preserves it.
Preflight failures and explicit no-change rejections retain the confirmed
name; an uncertain reply after dispatch clears only the target unit's cached
name (and unit 0's prior confirmed-eject marker) rather than reporting old
media state as current. Status clears the cached names and binding after it
observes an inactive or changed session, preventing a restarted runtime from
reviving a filename when it reuses a package generation. Existing launch
selections and adopted sessions have no recorded original filename and display
that the name is unavailable. A confirmed eject also carries `media_ejected` in
the session projection for legacy `fes.simple-computer` media, so tenfoot can
show no media without treating an unknown launch filename as an empty unit.
Empty and loading units show their observed state. Core setup and next-start
media selection likewise address each slot by `(unit, role)` so selecting or
clearing one slot leaves all other slots intact. Numeric GP rejections from a
dispatched insert do not retain the prior filename: the runtime cannot
distinguish a `MediaBegin` rejection from a later data or commit rejection.
Completed busy rejections from media-unit insert or eject retain the prior
filename; a confirmed eject clears it.
The name is presentation only; admission continues to use the captured session, target,
package and generation.

It also admits the core-entry list, exact single-entry reads, and exact
package, ROM, expansion, media and media-name selection routes used by setup.
Core-entry routes require one validated game ID and the expected path suffix.
The media-name write is forwarded unchanged after bearer and paired-target
checks. Installed
core-package inventory and exact descriptor/media-capability reads are
available; package import and compatibility mutation remain outside the paired
listener.
Public and paired display/live-media mutations compare the captured target name
and ID with the coordinator's current target before service dispatch. Rebinding
a configured name to another kit rejects the old binding even if that kit has
the same package and core generation.

Paired session reads use the current foreground fields for that kit immediately
after launch, or its retained target record while another kit is foreground.
For described cores, enrichment requires the observed package and core generation
to match the record. This keeps the captured game identity consistent between
session reads and display replies.

MENU generations that advertise `frame_mapping` on Linux DE25 require a fresh
mapping for each frame and exclude the blitter. Tenfoot reads that flag from
display status and skips the separate blitter probe. A queued command list
from a previous generation is rasterized on the CPU when resubmitted.
The client still opts in when requesting the write grant, checks the returned
generation and lifetime, closes the received fd and unmaps before commit.
This lets runtime recovery finish without a peer mapping pinning the storage.
The next frame remaps the same allocation and keeps the damage history.
DE10 uses a persistent mapping and inspects its grant for blitter support.
The target agent also accepts this optional boolean in strict runtime status
validation; nonbooleans and unrelated unknown fields remain errors.

The runtime opens a separate display generation. The asynchronous presenter pins
package, core and display generations instead of following a replacement;
idle presenters cannot acquire an active session plane. ZX81 selects launcher
pixels only after a full completed frame on its shared 720p raster. CPU, RAM,
audio and the expansion socket continue. Back/Return closes and drains the plane
before input resumes, unless the TV surround keeps it shown.

With the **TV surround** setting on (`surround` in `tenfoot.json`, the
default), tenfoot opens a capable session's plane with machine focus as soon as
the session is active. The parked frame becomes `drawSurround`:

- a machine case or the generic cabinet with title, system and room hint;
- a clear window over the runtime's `menu_display.picture`, which
  `gfx.MenuDisplay.SessionPicture` reports, with shaded edges.

While `menu_display.paused` names a button, an arcade game stands in its own
pause and `drawSurround` adds "Paused, press L1 to continue" over the picture,
with the button as the pad in use names it. With the surround off there is no
plane and no message.

Until the picture is known, the frame is fully clear. The C64 and Spectrum
profiles in `machine_overlay.go` use the active media interfaces or the
catalog family and share case art between play and focused controls.
For a variant, set `family_id` to `fes.c64` or `spectrum` and supply the
core's `label`, `presentation.model` and optional `presentation.drive`
in its catalog entry. The keyboard uses the model and the picker shows
the machine label and drive. This requires no new package resources.
The surround badge follows ready media units. FesOS can also report its
mounted formats separately in top-level `media_units`. Those observations
only supply artwork. Live swaps still require the existing package contracts.
The focused picker uses the selected slot's interface to choose its illustration.

The Atari 520ST, Amiga 500, 500+, 600 and 1200, and PC XT, 286, 386 and
P5 have model badges and removable drive icons. The specific core ID takes
precedence over the catalog family for these cases. Amiga and PC share a
floppy interface. The Amiga shows two 3½-inch drives as DF0: and DF1:,
while the PC shows A: and B: with 3½-inch and 5¼-inch media respectively.
The XT has one 5¼-inch drive. An inserted PC CD-ROM has its own icon.
CD-i and CD32 each show their own disc on a ready ATAPI drive.
PlayStation and Mega-CD use the active library game's system prefix
(`psx-` or `segacd-`) retained by the host for direct disc launches.
When another host launches the game, the kit agent sends the system of
the successful media stream to Tenfoot over the local display socket.
The hint applies only to that package and load generation.
The shared Sega core also runs 32X cartridges, which keep the generic
cabinet. A bare core launch has no disc badge.
Dreamcast shows a GD-ROM only when FesOS has bound GDI tracks at launch.
Its VMU is case artwork and
does not indicate save status or offer a media operation.
Empty drives lose their surround icons and keep their picker illustrations.
These cases do not enable a guest keyboard or Programming mode.

The machine surround names the play menu's controls below the left badge while
playing with the menu available: F12, and the Guide button of the pad in hand
or Select with its one-second hold. A core without case art shows the same
plate beside its picture. On a capable native display the media
picker shows the sequence X Keyboard → F Programming (X then Y on a pad).
With Programming enabled the same shortcut returns to full screen.
In the media picker, Esc goes back through folders and slots to the play menu.
S stops the running machine and returns to Tenfoot.
The X shortcut switches between media and the machine keyboard within
one focused plane. The picker retains its unit and navigation state.
`guest_keyboard.go` describes physical keys, USB usages, geometry and
modifiers. A focused `fes.computer` HID keyboard can send taps through
`SetGuestKeyTap` on DE25 FesOS multi-input, and the play menu then has a
**Keyboard** row. Other kits show the layout as a reference in the picker.
Taps join the play input queue and carry the bound package and generation.
A focus handoff or Stop waits for release. No guest key stays pressed between
taps. The C64 RESTORE switch has no HID mapping and is disabled.

While the play menu holds launcher focus on that plane, its windows are drawn
on a clear frame, so the machine stays visible around them. `gfx.Color` is straight
alpha, and `Software.Clear` and replacing fills store the premultiplied form
that the plane blends. Home/Select and Back move
focus on that shown plane without pausing or rebinding the presenter. Input
handoff (releasing held keys and closing the local feed) happens only when
focus moves. A refused surround closes the plane, and the setting stays off
for that session. UI navigation is suppressed at both launcher and target;
held keys and controller buttons require release and a fresh press, including B
when Stop fails. Button releases still clear suppression while Stop is pending
or retryable. Stop queues neutralization of tracked holds after admitted input
and waits up to five seconds for that queue before posting Stop. A refused Stop
keeps the ordered queue available for physical releases. During Stop and
retry-Stop, gameplay delivery admits only key and button releases, zero axes,
and mouse reports with no motion or newly held buttons. Physical release
cleanup retains the active route and foreign-lease checks while bypassing
launcher-focus and capture gates. SDL releases relative mouse capture, so new
pointer input can reach launcher controls. Keyboard recovery keys still reach
normal navigation, so Escape and Backspace can return the captured display or
retry Stop. Rejected mouse input does not accumulate motion or buttons for a
later replay. Failed close retains
focus for an explicit retry. Stop retains the display binding and pending display
reply until idle or a replacement session is confirmed. If Stop fails, Back,
controller B and shell exit can return the captured plane; a late open does not
reopen the room or implicitly close the plane. Display faults cannot invoke MENU
reload or Stop.

F12 opens the play menu during an active session. If the kit's session-display
plane is required and launcher focus is not active, tenfoot focuses the plane
first, then opens the menu after that transition succeeds. The core keeps
running, and the evdev F12 route consumes the key instead of forwarding it as
HID. On a host display the menu opens in the host window without a kit
session-display transition. When a kit-local core owns input, F12 requests
local Stop instead. F12 on the idle menu does nothing.

Shift+F12 during play puts in the next disk of the running title's set and
leaves the machine on screen (`nextSessionDiskLocked`): the first live drive
whose title has a set takes the disk after the one in it, after the last one
the first again. It uses the media picker's own change (`putSetDisk`). On
the open menu the key does what the next-disk row does. With
the surround shown, a notice over the machine picture names the disk for four
seconds; with it off the change is silent. A title without a set opens the
menu as F12 does. Neither key reaches the core. FesOS, which reads the keyboard
itself, sends the same `CmdNextDisk`.

For an active host session the menu cannot be shown over, F12
stops the session and releases the kit lease. Ctrl+Home takes the same Stop
route; plain Home is forwarded to the core. A pad's Guide button also requests
this roomless Stop.

Media delivery can briefly reject a concurrent launcher frame as busy. A healthy
probe clears that presentation error and its retry delay; the room removes the
temporary HDMI notice while retaining the cassette operation's status.
A running `fes.computer` generation that reports `fes.media.zx81-tape` 1.0 uses
that same `POST /api/v1/session/display` when it also reports
`fes.video.session-display` 1.0 and either `fes.memory.hps-ddr` 1.0 or the
DE25 allocation pair, `fes.fabric.de25-scanout` 1.3 plus
`fes.fabric.video.display-plane` 1.0. All three DE25 interfaces must be
observed on the active `fes.computer` generation. The plane
composites launcher frames over ZX81 video; closing it restores those pixels
without reprogramming the core. A tape unit without the plane does not open
the kit routes. Older packages keep prelaunch controls and the separate
host renderer keeps its live routes. The shared wire layout is in
[mister-packages session display](../../mister-packages/docs/session-display.md).

Admission (`protocol.DevelopmentMediaBinding.MatchesSessionDisplay`, used by
the target agent and the host) also admits a `fes.computer` generation whose
observed unit 0 is the Apple II floppy, C64 disk, Atari ST floppy, PC/XT
floppy, Spectrum tape or the pc386 `fes.media.ata-disk` 1.0, with the same
plane requirements. The ATA disk is admitted only on `fes.computer` 1.1 and
only at the size ceiling its active interfaces imply: 128 MiB on DE10, or
2 GiB when `fes.fabric.de25-ata-paged` 1.0 is active (also with
`fes.fabric.de25-ata-paged-large` 1.0, whose core still reports 2 GiB). On DE25 the runtime
keeps the plane shown while an HPS-window machine such as pc386 runs and
answers a close (`visible: false`) with `busy`. A pc386 session can return
input to the machine through the shown surround; with the surround off,
tenfoot's close is refused and the plane stays uncertain until Stop.
End-to-end kit evidence for the pc386 overlay is tracked in #104.

The session service records every kit's game, development load, package
rejection, and recovery state in `plays[target]`. That per-kit record is the
authority for kit status and lifecycle admission. Scoped Stop and status use
the corresponding kit record. Library firmware and media bindings, including
post-Start delivery, use the selected kit's play context.

An active `de25-linux-computer-v1` package on `fes.computer` 1.0/1.1 (reporting
`fes.capture.pc386-native` 1.0 or `fes.capture.de25-native` 1.0) or an active
`de25-mister-shell-v1` package on `fes.mister-shell` 1.3+ (reporting
`fes.capture.de25-native` 1.0) that also declares `fes.video.session-display` 1.0
and `fes.fabric.de25-scanout` 1.3 (`protocol.CpuHdmiCapable`) exposes DE25
CPU-driven HDMI capture control across `POST /v1/session/cpu-hdmi` (target agent
under kit-lease and maintenance guards) and `POST /api/v1/session/cpu-hdmi`
(host API bound by captured target, package identity, generation, and
`X-FogCast-Session-Id`), backed by Protocol 2 `cpu_hdmi_start`,
`cpu_hdmi_status`, and `cpu_hdmi_stop`. For `fes.mister-shell` 1.3+, CPU-HDMI
capture requires `fes.fabric.de25-hps-window` 1.0 and `fes.memory.hps-ddr` 1.0 on
the DE25 runtime so `fes.capture.de25-native` 1.0 is offered into
`active_interfaces`.

## Unified native core ABI (`fes.core` 2.0, `de25-core-v2`, ADR 0016 Phase 2)

Format-6 packages targeting `fes.core` 2.0 (`de25-core-v2` on DE25 or `fes-gp-v1`
on DE10) declare generic operational interfaces (`fes.video.scanout`,
`fes.video.overlay`, `fes.video.blitter`, `fes.audio.pcm-s16-stereo-48k`,
`fes.audio.host-pcm`, `fes.input.gamepad`/`keypad`/`keyboard`/`pointer`,
`fes.storage.rom-load`/`removable`/`block`, `fes.persist.state`,
`fes.rtc.wall-clock`, `fes.memory.hps-ddr`) and `[[media.slots]]` /
`[[firmware.slots]]` tables with non-colliding `target_index` values.

- **Validation & projection:** `corepackage.SupportedCoreV2ABI` accepts `fes.core`
  2.0; `corepackage.ValidateDescriptor` rejects colliding `target_index` values
  across `media.slots` and `rom-load` `firmware.slots`. `protocol.DeclaredCoreMediaCapabilities`
  maps `rom-load` -> `fes.storage.rom-load` (`cartridge`), `removable` ->
  `fes.storage.removable` (`disk`), and `block` -> `fes.storage.block` (`hard_disk`)
  so simultaneous cartridge and removable units coexist (#743).
- **Host execution path:** `fogcast.RecognizedPlayABI` admits `fes.core` 2.0 on
  the normal play path; `protocol.SessionDisplayCapable` checks `fes.video.overlay`
  plus HPS DDR or `de25-scanout` 1.3 + `display-plane`; `protocol.CartridgeSwapCapable`
  recognizes active `fes.storage.rom-load` units; `protocol.ControllerPorts`,
  `protocol.KeyboardHIDCapable`, `protocol.MouseRelativeCapable`, `targetclient`,
  and `cmd/mister-agent` accept the generic `fes.input.*` 1.0 interfaces.
- **Hardware qualification status:** Host, Verilator (`sim-fes-core-mailbox`,
  `sim-fes-de25-core-pilot`), and FesOS/runtime unit coverage are complete.
  PR #1080 merged the foundation (`de25-core-v2` capabilities/inspect smoke).
  The pure-BRAM DE25 Format-6 pilot core `fes.core-pilot`
  (`boards/de25nano/core_pilot/`, unit-0 `rom-load` cartridge + unit-1
  `removable` hot-swap disk, `fes.video.overlay`, `fes.input.gamepad`, 48 kHz
  PCM) is sealed with Quartus Pro 26.3 (package
  `260c49a54b38c7c8ea69e943214117a92d7d5a88fe5ed941b0952d48436689cd`, build
  `2e8d8557a0d249b50ff12cf325b55e77`, `all_reported_timing_pass: true`,
  `unreviewed_failed_rules: 0`, `package_timing_admission: true`). Exact-head
  DE25 Linux and bare-metal FesOS HIL provenance is recorded on the pilot PR.

An active `de25-mister-shell-v1` package (`protocol.MisterShellActive`) exposes
the settings of the core's own menu across `POST /v1/session/core-options`
(target agent under kit-lease and maintenance guards) and `POST
/api/v1/session/core-options` (host API, bound as for CPU HDMI and open to the
paired launcher listener). `{}` reads them; `{"set":{"id":70,"value":1}}` makes
one choice first. Both answer with every setting the core shows now, because one
choice can show, hide or grey others. They are backed by Protocol 2
`core_options` and `set_core_option`. The agent stores core choices by page, label and
value in `options/<core_id>.json` under the kit's core-data root. A
confirmed library stream also enables `options/<core_id>/<sha256(game_id)>.json`.
The response carries `game_id` and optional `core_value` and `game_value`
indices, including explicit zero. A write with `game_id` must match the
current stream, package, generation and runtime instance. Omit it for core
defaults. Send `{"set":{"id":70,"value":0},"game_id":"demo","reset":true}`
to clear only that game's pin. Only the effective value reaches the daemon.
For a streamed file on such a package
it sets them before `load_media_stream` and again after it, for settings the core
shows only once a game is loaded. The driver refuses a setting while the core
greys it out, and the replay skips one until another choice or the game enables
it. One marked `next_launch` (the region of a
core that retunes its memory clock for it: NES, SNES, Neo Geo, Mega Drive) is kept and
reported, but reaches the core only before the next launch's file, because a
game does not survive the change. A setting that is gone, refused or unreadable
is recorded in diagnostics and never fails the launch. Tenfoot lists them in
**Settings › Core settings** during a Linux port session.

A port's settings come from the core itself, so the agent keeps the menu it
showed last in `options/<core_id>/menu.json`, bound to the package, each time a
game has loaded. `POST /v1/library/core/options/inspect` and
`POST /v1/library/core/options` (agent, the second under the kit lease) and
`POST /api/v1/library/core-options` (host and paired launcher) read and change
the core's and a title's choices from that list while the port is stopped:
`{"core_id":"mister.pce","game_id":"demo","set_game":true,"set":{"id":70,"value":1}}`.
The list is empty until the port has run once. A core page's **Core settings**
menu row (`hardware.core_settings`) opens this for a port.

While no game runs, the same section edits the `fes.machine.model` record of a family core's titles
(`ui/tenfoot/settings_machine.go`): it reads and writes
`/api/v1/library/core-entries/{game_id}/settings`, which the launcher listener
admits for the paired kit. DE25 FesOS uses
the [same section](../../../docs/core-options.md) for local launch profiles.

Read-only network frame capture and streaming share the same DE25 capture path
without requiring physical HDMI capture, a kit lease, or the coordinator
transition lock:
- **Runtime IPC (`internal/misterruntime`)**: `Client.CaptureFrame` sends
  Protocol 2 `capture_frame` (`source`: `auto`, `raw`, or `display`; for a
  running core `auto` is the raw frame, turned the way up it is shown), receives
  a sealed `memfd` (`F_SEAL_SEAL | F_SEAL_SHRINK | F_SEAL_GROW | F_SEAL_WRITE`)
  over `SCM_RIGHTS` plus `frame_capture` metadata, verifies seals and byte
  count, and reads RGB24 bytes from offset 0 (`io.NewSectionReader`).
  `protocol_v2_validate.go` accepts the `"capture"` error phase emitted by
  `libmister-runtime` capture endpoints.
- **Target agent (`internal/agent`, `internal/httpapi`)**:
  `GET /v1/display/frame?source=auto|raw|display&format=png|jpeg|raw&quality=N`
  and `GET /v1/display/stream?source=auto|raw|display&format=mjpeg|raw&fps=N&quality=N`
  are Bearer-authenticated and intentionally outside `guardKitLease` and
  `Coordinator.beginContext`. Single frames return `image/png` (`png.BestSpeed`),
  `image/jpeg`, or raw RGB24 with `X-FES-Frame-*` headers. Streams cap at 4
  concurrent clients per handler, override `mister-agent`'s global
  `WriteTimeout` with a per-frame `SetWriteDeadline(10s)`, and emit either
  `multipart/x-mixed-replace; boundary=fes-frame` JPEG parts or raw frames
  prefixed by the 32-byte little-endian `FESF` header (`protocol/display_frame.go`).
- **Host & CLI (`targetclient`, `fogcast`, `internal/hostapi`, `internal/fogcastcli`)**:
  `targetclient.Client.CaptureFrame` / `OpenDisplayStream` (no kit lease,
  `Timeout: 0` for streams) back `fogcast.Service.CaptureFrame` /
  `OpenDisplayStream` (no lifecycle lock), proxied at
  `GET /api/v1/session/frame` and `GET /api/v1/session/stream` (loopback-guarded
  by `hostapi` with per-write deadline and flushing) and exposed by
  `fogcast --api <origin> screenshot [--target NAME] [--source auto|raw|display] [--format png|jpeg|raw] [--quality N] [OUTPUT]`.
  Host unit/race tests cover this path; live DE25 kit HIL remains pending.
- **Network audio stream**: `Client.CaptureAudio` sends Protocol 2
  `capture_audio` (`after_seq`), which returns every contiguous block after
  that sequence up to 1 s, and receives a sealed `memfd` over
  `SCM_RIGHTS` plus `audio_capture` metadata, and reads 48 kHz stereo
  `s16le` bytes. `GET /v1/audio/stream?format=pcm|wav|raw|fesa` is
  Bearer-authenticated, outside `guardKitLease`, capped at 4 concurrent
  streams, and uses a per-chunk `SetWriteDeadline(10s)`. Default `pcm`
  and `raw` are headerless samples; `wav` prepends a streaming PCM WAV
  header; `fesa` prefixes each chunk with a 32-byte little-endian header
  carrying the payload's `first_sequence` and `sequence` (a break between
  payloads is lost sound, `RawAudioStreamHeader.Follows`) and
  whose capture-time `CLOCK_MONOTONIC` `mono_ns` matches `FESF`
  (`monotonic_ns` from runtime `capture_frame`/`capture_audio`, with a
  `CLOCK_MONOTONIC` fallback when unset). `PCM1` (legacy mono upmixed to
  stereo, `source=pcm1`) and `PCM2` (128-frame interleaved stereo,
  `channels=2`, `source=pcm2`, written by `fes_de25_pcm_capture.v` on
  standalone DE25 Spectrum family, C64, Atari ST, and PC/XT cores;
  host/Verilator-verified, kit HIL pending core rebuilds) are fenced and
  CRC-checked before publish; core retirement unmaps the tap. When no
  `PCM1`/`PCM2` ring is mapped, `AudioTap` drains the DE25 `0x4143` FPGA
  audio capture FIFO (`source=fpga_fifo`) if present. Idle or unmapped
  PCM emits timed silence.
  `targetclient.Client.OpenAudioStream` backs
  `fogcast.Service.OpenAudioStream` and
  `GET /api/v1/session/audio/stream`.
- **Multiplexed live A/V stream**: `GET /api/v1/session/av/stream?target=NAME&source=auto|raw|display&format=mkv&fps=N&quality=N`
  (`internal/hostapi/av_stream.go`, `internal/avmux`) opens raw `FESF` video
  and `FESA` audio upstream on the host (keeping the kit lightweight), reads
  both initial packets before committing HTTP 200, and multiplexes them into a
  live-streaming Matroska (`video/x-matroska`) stream with `V_MJPEG` video and
  `A_PCM/INT/LIT` 16-bit PCM audio aligned to millisecond presentation
  timestamps derived from the shared `mono_ns` origin. Unknown-size `Segment`
  and `Cluster` elements rotate at least every 1 s on video frames, and each
  handler caps concurrency at 4 streams with 10 s startup and per-block write
  timeouts.
- **Multi-kit monitoring & stream recording CLI**:
  `fogcast.Service.ConfiguredTargets` returns cloned configured targets with
  credentials stripped, exposed at `GET /api/v1/targets` (returning only
  `name`, `target_id`, `enabled`, and `selected` — never `address` or agent
  tokens). `hostapi.StreamHub` (`internal/hostapi/stream_hub.go`) multiplexes
  live display (`FESF`/`MJPEG`) and audio (`FESA`/`WAV`/`PCM`) streams on the
  host keyed by `(target, options)` with frame/packet boundary reassembly,
  last-frame/WAV-preamble delivery for late joiners, oldest-frame dropping for
  slow subscribers, and immediate upstream cancellation when the last viewer
  leaves so multiple browsers share one stream per kit. `hostapi.MonitorHandler`
  (mounted at `GET /monitor` and `GET /monitor/` by `fogcast-api`, linked from
  `/` and protected by loopback `Host` validation, `no-store`, `nosniff`,
  `X-Frame-Options: DENY`, and CSP) serves the embedded dependency-free web app
  (`internal/hostapi/monitorassets/*`): a WebGL2 `FESF` raw RGB24 viewer (Canvas
  2D fallback) with `MJPEG` mode toggle, `auto`/`raw`/`display` source, FPS,
  aspect/filter/layout, click-to-focus view, PNG snapshot and MKV record links,
  and opt-in `FESA` stereo audio via `AudioWorklet` (with scheduled
  `AudioBufferSourceNode` fallback on non-secure HTTP LAN origins), L/R peak VU
  meters, `STEREO`/`MONO`/`SILENT` badges, drop counters, and `mono_ns` A/V
  offset. When a kit returns `UNSUPPORTED_OPERATION` (HTTP `400`/`422`/`501`) on
  a display or audio stream (for example DE10 targets without network frame
  capture), the client latches a static unsupported state (`Capture unsupported
  on this kit` / `N/A` audio badge) instead of retry-flashing: `fesf_stream.js`
  and `fesa_audio.js` inspect non-OK JSON error bodies directly, and on MJPEG
  `<img>` errors `monitor.js` runs one generation-bound snapshot probe against
  `/api/v1/session/frame` (discarded if mode, source, pause state, or stream
  generation changes before it resolves). An unsupported video latch clears on
  any observed `state|core` change (even while paused, deferring reconnect until
  resume), when the user switches `Mode` or `Source`, or on `Refresh Targets`.
  `monitor.js` also polls `GET /api/v1/targets` (`cache: "no-store"`) every
  10 seconds (`TARGETS_POLL_INTERVAL_MS`) without overlapping in-flight fetches
  or manual `Refresh Targets` clicks: when the set of enabled target names is
  unchanged it performs a no-op, transient errors leave active tiles running,
  and additions, removals, disables, or renames reconcile server tiles in place
  while preserving unchanged tiles, saved tile preferences, and direct-kit
  tiles (`pagehide` stops polling and cleans up resources).
  Each tile header includes Reduce (`−`, moving the kit to the compact `#dock`
  status bar with live status polling and zero media streams) and Hide (`×`,
  removing it from the grid and stopping both streams and status polling); kits
  without an explicit saved preference auto-reduce when `UNSUPPORTED_OPERATION`
  is observed. Visibility preferences persist in `localStorage` under
  `fogcast.monitor.tilePrefs.v1`, and the topbar `Show All` button restores all
  reduced or hidden kits to the grid. Topbar settings (`Mode`, `Source`, `FPS`,
  `Aspect`, `Filter`, `Layout`, `Volume`, `Meters All`) persist under
  `fogcast.monitor.settings.v1`, and per-tile aspect overrides and
  `0°`/`90°`/`270°` rotation toggles (WebGL2 `uRot` shader, Canvas 2D fallback,
  and transformed MJPEG `<img>`) persist under `fogcast.monitor.tileDisplay.v1`.
  `Aspect` defaults to `auto` (`monitorassets/aspect.js`), resolving composited
  `menu`/`display` frames to square pixels, DOS/PC non-square VGA/EGA/CGA raw
  modes such as `320x400` and `720x400` to `4:3`, handheld LCDs such as Game Boy
  (`160x144` → `10:9`), GBA (`240x160` → `3:2`) and `fes.nds` (paired
  `512x192` → `8:3`, stacked `256x384` → `2:3`), vertical arcade portrait raw
  frames to `3:4`, and other retro raw frames to `4:3`. Media elements use
  `object-fit: fill` sized to the resolved display aspect ratio inside `.screen`
  (`syncDisplayGeometry` + `ResizeObserver`) so non-square pixel buffers stretch
  cleanly across grid, focused, fullscreen, and rotated views.
  Each tile header and `#dock` pill displays kit lease/busy state from
  `GET /api/v1/status` `connection` (`busy`, `held`, `leased`, `recovery`).
  Tiles support fullscreen mode (double-click screen, `FS` button, or `F` when
  a tile is focused or the sole visible tile) and timestamped PNG snapshot
  downloads (`<target>[-<core>]-<YYYYMMDD-HHMMSS>.png`).
  Passing `--monitor-listen ADDR` (for example `0.0.0.0:8788`) starts
  `hostapi.NewMonitorServerHandler`, a read-only LAN listener sharing the same
  `StreamHub` and exposing only `/monitor`, `/monitor/assets/*`,
  `GET /api/v1/targets`, `GET /api/v1/status`, and the read-only
  frame/stream/audio/av endpoints (rejecting non-`GET`/`HEAD` requests with 405
  and leaving control, launch, stop, and library routes on loopback only).
  Operators may also add optional **direct browser-to-kit** tiles (**+ Direct Kit**)
  that bypass the host proxy and `StreamHub` fan-out. Entries
  (`{ id, name, baseUrl, token }`) are stored only in browser `localStorage`
  (`fogcast.monitor.directKits.v1`) and talk directly to a kit's four read-only
  endpoints (`GET /v1/status`, `GET /v1/display/frame`,
  `GET /v1/display/stream`, and `GET /v1/audio/stream`), where Linux
  `mister-agent` (`internal/httpapi`), `targethttp`, and FesOS `agentapi` enable
  CORS preflight and explicit `X-FES-*` `Access-Control-Expose-Headers` via
  `protocol.WrapReadOnlyMonitorCORS` / `protocol.WrapMonitorCORSPaths` without
  wrapping `http.ResponseWriter` or exposing mutating routes. The monitor CSP
  adds `http: https:` only to `connect-src` and `img-src`. Tokenized direct
  tiles stay on `raw` (FESF) video and Blob-based PNG snapshots so `fetch()`
  can attach `Authorization: Bearer <token>`; host-only MKV recording links are
  hidden on direct tiles. Unlike `StreamHub` fan-out (the default Option 1
  workflow), each browser tab opens its own streams directly to each kit (capped
  at four concurrent streams per kit).
  `fogcast --api <origin> stream-record [--target NAME] [--source auto|raw|display] [--format mkv] [--fps N] [--quality N] [--duration D] [OUTPUT]`
  streams `GET /api/v1/session/av/stream` to a file or stdout (`-`) with
  clean duration/interrupt termination.
Tenfoot presents Settings as a full-screen vintage Control Panel (`settings_control_panel_draw.go`, `settings_icons.go`) in the active theme's 2× pixel-grid look, grouping overridable Hardware & Picture icons (`Display`, `Screen FX`, `Controllers`, `Bluetooth`) above kit-wide Library & System icons (`Games folders`, `Firmware`, `Storage`, `Network`, `Updates`, `About & help`, and `Library & rooms` when `Show all cores` is on). The persistent DE25 CPU HDMI controls (`Picture filter`, `Scaling`, `Latency`, defaulting to `"none"`, `"bilinear"`, and `"beam"`, with mode cycling `"beam"` / `"stripe"` / `"frame"` and legacy `"off"` normalizing to `"beam"`) live in **Settings › Screen FX**. Both `syncCpuHdmiLocked` (`POST /api/v1/session/cpu-hdmi`) and `surroundOfferedLocked` (`POST /api/v1/session/display`) resolve `tenfoot.json` `overrides` (`systems` and `games`) through `activeSessionEffectiveSettingsLocked` using one canonical system key (`canonicalOverrideSystemKey`, mapping e.g. `fes.pc386` and `fpga-pc386` to `pc386`) so per-system and per-game Screen FX and TV surround overrides apply live to the active session. The 50/60 Hz output rate in **Settings › Display** goes straight to the local platform (`display_refresh.go`: the runtime's protocol-2 `display_refresh` on Linux, `scanout.HDMIOutput` on FesOS), which remembers it for later cores. Outside a session, Settings also polls the TV's EDID every 5 seconds (`pollDisplayEDIDLocked`: the runtime's `display_edid` on Linux, `scanout.OutputRefresh.EDID` on FesOS, both parsed by the `edid` package). When a valid EDID lacks 720p50, the row does not offer 50 Hz and the output stays at 60 Hz, while a saved 50 Hz choice stays in `tenfoot.json`; with no readable EDID both rates are offered. The row is hidden without `FOGCAST_TENFOOT_EXPERIMENTAL_DISPLAY_MODES=1` (or a FesOS `--display-modes` build) until sealed cores carry the modes. The output size is fixed at 1280×720, so Settings shows no Resolution row. On a kit, Settings shows the rows only some cores need while an installed core needs them (the local core inventory's `video_parts`, `cpu_picture` and `midi`, from the package's video part socket, `fes.capture.pc386-native` / `fes.capture.de25-native`, and the pc386 machine): **Video preference**, **Screen FX** and **PC MIDI synth**; Screen FX also shows while the running core draws through the CPU, and before the first inventory every such row shows. Kit targets (Network) never show on the kit itself, the versions show once (in Updates), and Diagnostics and Catalog sources show on a kit only in developer mode (and on a kit without developer mode). CPU HDMI auto-starts on DE25 `pc386` core load (`stripes=8` for `beam`/`stripe`) with in-place reconfiguration on `cpu_hdmi_start`, and stays active across TV surround and focused launcher overlays, compositing the runtime menu window overlay directly on the CPU so surround and launcher focus transitions do not tear down or restart `CpuHdmi`. When opening TV surround or starting CPU-HDMI, Tenfoot retries transient `409 BUSY` responses up to a bounded limit so concurrent media uploads during session startup do not permanently latch either feature failed.

On Stop of a running library ZX81 package that requires
`fes.media.zx81-tape-write` 1.0, FogCast captures a completed BASIC SAVE for the
captured game and package generation, imports its `.p` bytes into core media,
and inserts the idempotent game/media catalog row before acknowledging the
snapshot. Capture keeps the FPGA snapshot frozen and dirty until that
generation-bound acknowledgement succeeds. Capture, import, catalog, or
acknowledgement failure returns `save_failed` and leaves the play active so Stop
can be retried; the runtime independently refuses Stop while an unacknowledged
SAVE remains. The capture directory is set to owner-only mode 0700 before it is
passed to the runtime, even under a restrictive process umask. Whether a package
saves is read from its installed descriptor, not its core id: a package that
does not declare `fes.media.zx81-tape-write` (a one-model ZX80 package, or any non-ZX81 core)
skips this bookkeeping. The launched play keeps its package id, so that check
needs no catalog read.
For a bound ZX81 play, status, package, generation, or required tape-write
capability mismatches return `save_failed` with structured expected and observed
values in the host log. An empty capture means no SAVE is pending. When the
active package or game binding is unidentified, catalog and status lookup
failures are logged; Stop proceeds unless an active writable package yields
captured bytes that cannot be attached to a game. The runtime still refuses to
retire an unacknowledged SAVE. The running cassette picker adds that game's
saved programs alongside the attributed starters. A
saved row already names durable core media, so selecting it arms the existing
media ID without importing the bytes again. This is software coverage; exact
artifact hardware acceptance remains separate.

### Atari ST raw floppy geometry

The original `fes.media.atari-st-floppy` and writable extension keep their
737,280-byte raw ST admission. A package must require
`fes.media.atari-st-floppy-geometry` 1.0 to admit the twelve layouts formed by
80..82 tracks, 1..2 heads and 9..10 sectors of 512 bytes. Length uniquely
identifies geometry; other sizes and compressed MSA/STX streams are refused.
The boot sector may hold anything: games that load by themselves often have no
BPB, or one that names another layout. With the optional
`fes.media.atari-st-floppy-tracks` 1.0 the drive also takes an image of raw
tracks (`corepackage.AdmitsAtariStDisk`), which has no saved record. The target independently
stages and checks immutable sources before runtime insertion. Durable mutable
snapshots retain their admitted length even if guest writes alter the BPB.

The existing initial-ROM envelope carries the exact disk length through its
receipt and immutable publication. No disk remains a valid GEM launch. Live
unit 0 retains the base floppy interface and advertises 368,640..839,680 bytes
only when the required geometry extension is also active; admission checks
the discrete supported lengths rather than accepting every value in that
range. Disk replacement, save and restore use the existing library binding
and package-generation checks. A blank disk from the library uses one of these
twelve layouts, defaulting to 80 tracks, 2 heads and 9 sectors.


### Independently installed rooms

`fogcast-tenfoot room-install [--rooms DIRECTORY] PACK_DIRECTORY_OR_ARCHIVE`
snapshots a room's `room.toml`, Lua and artwork into the local launcher's room
directory. It accepts either a source directory or a portable ZIP. The default
resolves `tenfoot.json` `rooms_dir` before `FOGCAST_ROOMS`, then uses the
persistent config location shared with the launcher. Use `--rooms` when the
running launcher uses a custom room directory. A loose pack inside the rooms
directory can be installed directly; a directory source that contains the
installation directory is rejected. Installation uses POSIX file locking on
Linux/macOS. This is local installation, not a host-to-kit transfer API.

`fogcast-tenfoot room-export --output FILE PACK_DIRECTORY` validates a source
directory and atomically publishes a portable ZIP. The ZIP stores the pack
files at its root. Import extracts and validates the archive privately before
the ordinary installer changes the selected snapshot; no source checkout is
needed on the launcher's machine.

Installation checks the manifest, main script, icon presence and syntax of all
Lua files before atomically selecting the snapshot. Packs are limited to 64 MiB,
2048 entries and 16 MiB per file (Lua sources retain the 2 MiB engine limit);
symlinks and nonregular files are rejected, hidden entries are ignored. Managed
snapshots live below `.installed`, separate from loose development packs and
`<room-id>.state.json`. Each running instance reads its original snapshot, so an
update cannot mix old Lua with new artwork. The previous selection is retained.

Reopen **Rooms** and select the room again to load the selected version without
restarting the launcher or rebuilding Go, the OS or any core. The launcher trials
load and the first update/draw before replacing the working instance. If either
fails, it preserves the working instance and restores the previous selection;
a failed first installation is deselected, allowing the embedded room of that ID
to remain available. A concurrent newer install is not undone by an older
failure. Home and Rooms navigation refresh the index from embedded defaults and
the current rooms directory. Home trials a changed installed selection before
replacing an open instance. A startup trial for the selected root Home that
fails specifically on `rooms.ErrBudget` keeps that selection and failed room
for the normal automatic reopen path; other startup trial failures still use
the rollback and fallback behavior. Room replacement is refused while a game
is running or launching, including when the selected pack is loose.
Nested rooms retain their parents and persistent state stays outside the pack.

Errors in later callbacks retain the normal room error handling. Explicit
`fogcast-tenfoot room-rollback [--rooms DIRECTORY] ROOM_ID` selects the previous
installed snapshot; when there is no earlier installed snapshot, it deselects the
pack and restores the loose/embedded default (or removes that room from the
list). Reopen Rooms and select it to apply. Snapshot files are
retained; no installed versions or user state are garbage-collected. These
commands require a launcher containing the installer once; subsequent Lua/art
updates use that same executable. Embedded rooms remain the offline defaults.
To replace an embedded example, use its launcher ID (for example
`example.home`) in the external pack's manifest.

A development loop on the client is:

```sh
fogcast-tenfoot room-install --rooms /path/to/rooms /path/to/my-room
# Reopen Rooms and select the room; then edit the source Lua/artwork.
fogcast-tenfoot room-install --rooms /path/to/rooms /path/to/my-room
# To recover an update that fails only during a later interaction:
fogcast-tenfoot room-rollback --rooms /path/to/rooms my.room
```

## BIOS and media drives

**Settings → BIOS & media drives** (Games folders, on a computer; not on a
kit's own screen) in tenfoot selects either **This device**
(the kit or computer running tenfoot) or **FogCast host** (the API server).
Both locations can discover USB filesystems, remember a drive by filesystem
UUID, and add an SMB share as `//server/share` (also `smb://server/share`).
SMB accepts an optional username, domain and password; an empty username uses
Guest. A nonstandard SMB port can be included as `//server:port/share`.
Connections and separate BIOS/media start folders are saved on the machine
that owns the drive. They survive launcher and host restarts. The kit keeps
local SMB passwords in memory because its `drives.json` is on FAT; after
tenfoot restarts, enter those passwords again. Host-side SMB passwords remain
in the host's private configuration directory. Disconnected saved drives
remain listed; opening them again reconnects or reports an error.

Host drives are configured via `/api/v1/storage/drives` and Tenfoot Settings. **From host drive** in
FPGA library setup and media import browses those same host drives (use the kit's tenfoot settings for the kit's locally attached USB devices). Tenfoot's BIOS, Systems ROM/media, expansion, next-start
cassette and live tape/disk selectors all include saved local and host drives.
USB discovery and mounting use Linux block-device tools and are available on
Linux kits and hosts. Other Tenfoot platforms can use SMB shares but do not
discover or mount local USB volumes. Import continues through the existing
media store and explicit BIOS/media selection APIs. Selecting a drive or
folder never changes a running core. Drive inventory refreshes can arrive while
a root picker is open; they preserve the highlighted row so a pending Select
cannot be redirected to another action. The pickers' "Library" places are the host's
games folders: Tenfoot's copy of them is read when Settings opens, and folders
added elsewhere (setup's games screen, Add games, the phone page) go straight
to the host. So listing a picker's places also reads the host's games folders
in the background (`refreshPickerLibrariesLocked`, at most every 5 s, not on a
paired client or while Settings is open, where Settings owns the copy); when
they changed, each open picker still on its places is listed again the same
way, keeping the highlighted row.

`storage` owns connection settings, USB discovery, rooted enumeration and
bounded regular-file reads. SMB2/3 is read directly with the Go SMB client;
it needs neither a kernel mount nor root privileges. Each operation owns its
connection, and cancellation closes the socket. USB discovery filters sysfs
through `appliance/blockprobe` before querying only usable USB devices with
`lsblk`; internal SD/system disks and optical or not-ready devices are excluded.
An existing USB mount is reused only when its current block-device identity
matches the discovered volume. A stale kit mount is unmounted before the
reconnected volume is mounted read-only with `nosuid,nodev,noexec`; desktop
users use `udisksctl` without interactive authorization. FAT, exFAT and ext4
use the kit kernel; NTFS uses `ntfs-3g`. FAT mounts with `utf8`, since the
kernel otherwise turns its names into iso8859-1. A format the kit can't read
(NTFS without `/dev/fuse` and `ntfs-3g`, or a format still missing from
`/proc/filesystems` after the mount, such as exFAT on DE25 cards so far) fails
with a message that a newer SD card adds it, because kit software updates never
change the kernel. Desktop Linux hosts need `lsblk` and
an existing mount or desktop device permission.

The host composes `storage.Manager` with `host-drives.json` beside its canonical
configuration; tenfoot keeps its local `drives.json` beside `tenfoot.json` in
its existing persistent configuration directory. Host drives are household
resources shared by loopback host API callers and authenticated paired launchers; they
are not private to one kit. Every paired operation still requires the
configured bearer and matching target identity. The host atomically replaces a
0600 file that includes credentials; inventory and save responses expose only
`password_set`. Blank password plus `password_set:true` preserves a stored
password only while the SMB destination and account stay unchanged; clearing
it is explicit. Tenfoot writes local drive metadata without passwords and holds
local SMB passwords only for its process lifetime. When it reads an older
`drives.json` containing a password, it removes that field atomically and keeps
the value only in memory until tenfoot exits. This protects the secret from
plain FAT file access but requires re-entry after a restart. The local and host
stores remain independent of library settings and target selection.

The paired launcher admits only the explicit `/api/v1/storage/drives` CRUD,
drive-relative `entries`/`file` operations, and named title ROM selection. A
paired launcher may manage and browse these household host drives by design;
it cannot address another kit's private local storage. API
reads cannot address arbitrary host paths: USB reads use `os.Root`, reject
escaping paths and nonregular files, and ordinary reads are limited to 32 MiB.
Expansion archive reads use their declared archive bound. SMB reads stay
relative to the selected share. Hard-disk pickers request the
explicit `purpose=hard-disk` file route: it admits only raw images of
1 MiB to under 128 GiB in whole 512-byte sectors, with the bounded hard-disk transfer budget. That
purpose cannot be combined with the caller-selected expansion-archive limit;
ordinary reads keep their 32 MiB bound. Directory and connection work runs outside the
tenfoot app lock. Existing game/session/package admission and captured
live-media identity checks remain in force after import.
To transfer a pack as one file, export it on the source machine and install the
archive on the launcher's machine:

```sh
fogcast-tenfoot room-export --output my-room.room.zip /path/to/my-room
fogcast-tenfoot room-install --rooms /path/to/rooms my-room.room.zip
```


Cold opening the durable kit package store validates each intact archive/member
pair once, using at most two verification workers on the kit CPUs. The open
waits for every worker, and a failed check cancels its peers. Selected packages
are validated before recovery and their exact
size/mtime/ctime/device/inode/mode/member fingerprints may be reused within that
open. An incomplete archive/member inventory takes the existing interrupted
installation recovery path; selected missing or corrupt data is never repaired
silently. Launch still performs fresh payload inspection. This avoids duplicate
cold-start hashing before the agent can serve its health endpoint.

The agent overlaps that recovery with independent boot-image byte verification.
It joins recovery before exposing HTTP admission or serving any request, and
joins it on every early startup failure as well. This uses the same integrity
checks and does not advertise readiness ahead of verification.

## Core Catalog v2, Target Package Removal, Themes, and Windowed Game Rooms

### Target package deselect, remove, and prune
`internal/kitpackages` adds `Store.Deselect`, `Store.Remove`, and
`Store.PruneUnreferenced` under the durable store lock. `Deselect` clears a
core's selected `package_id` only when its expected digest matches (CAS) and no
session holds it active; `Remove` deletes an unselected package by SHA-256
digest; `PruneUnreferenced` reclaims unreferenced packages not selected or
running. `internal/httpapi` exposes these target agent endpoints as
`POST /v1/core-packages/deselect`, `DELETE /v1/core-packages/{package_id}`,
and `POST /v1/core-packages/prune`, with typed wrappers on
`targetclient.Client` (`DeselectCorePackage`, `RemoveCorePackage`,
`PruneCorePackages`).

### Catalog v2, MiSTer RBF wrapping, and Tenfoot wiring
`corecatalog` defines the signed Catalog v2 manifest (`IndexV2`, `CoreV2`,
`RoomV2`, `ThemeV2`, `SoftwareV2`) verified by Ed25519 signature
(`VerifyIndexV2`). `CoreV2.ReleaseScope` (`release_scope`: `v1`, `v2`,
`held-back`, or empty for held back) carries release scope as catalog data;
publish specs set it per core, and Tenfoot reads it from the saved entry
(below). `RemoteClient` enforces `idx.Channel == src.Channel`,
isolates cached manifests per `sources/<source_id>/<channel>`, and checks
`CoreV2` metadata (`PackageID`, core ID, version, platform, programming
profile, ABI, required interfaces, and `system` when present in the archive;
when a sealed `.fcore` omits `core.system` per runtime admission, Catalog v2
supplies `system` and `RemoteClient` enforces `d.Core.System == entry.System`
only if non-empty) on downloaded `.fcore` archives alongside SHA-256 and
byte-size checks on every blob. `WrapMiSTerRBF`
and `MatchLocalRBF` wrap verified MiSTer `.rbf` files into Format-2 `.fcore`
archives for install into the durable package store. Tenfoot presents catalog
origin and standing claims only when their configured source is marked
official; other signed publishers cannot assign themselves FES provenance.

`internal/catalogmanager` coordinates source refreshes and bounded background
installs (`Core`, `Room`, `Theme`) and exposes `RoomsAdapter` for
`rooms.CatalogService`. Downloads use a stable staging directory keyed by
source, item and digest, retaining partial bytes across failed or canceled
jobs so HTTPS retries can resume; successful installs remove their staging
files.

Tenfoot fetches HTTPS catalog sources with Go's TLS verification and the host
trust store. Kit images carry no CA roots, so `cmd/fogcast-tenfoot` links
`golang.org/x/crypto/x509roots/fallback`. It is a bundled copy of the public
web roots, and Go uses it only when the system has none. Only the Tenfoot
binary links it, and it reaches kits in the kit software bundle, not the
image. A signed index is still checked against its source's pinned key
whatever roots verified the connection.

After a core installs and is selected from a catalog (a downloaded `.fcore`
or a local `.rbf` matched to a catalog recipe), `catalogmanager` records the
verified `CoreV2` entry in `internal/coreinfo`: one JSON file per core id
under `core-info/` beside Tenfoot's preferences, written atomically. When the
catalog room refreshes its sources, `RecordInstalledCores` also records the
entry of each installed core (factory cores, cores installed before entries
were kept) that a loaded index names. Where an index lists a core for several
platforms, the entry naming the installed package wins, then the single entry
for the target's platform; an ambiguous match records nothing. An entry from
one source is only refreshed from that same source. Tenfoot also records them
in the background at startup: a kit host from its own inventory (matching by
package id), a paired launcher from the target's packages and platform.
The matching rule is `corecatalog.InstalledEntry`.

Whenever it records an entry that names an `icon` blob, `catalogmanager` also
downloads that blob with `RemoteClient.DownloadBlob` to `<core id>.icon`
beside the entry, bounded by the caller's context and a 30-second timeout. A
failed or stalled download is ignored and retried on the next record; a file
that already matches is kept. `coreinfo.Store.Icon` returns the bytes only
when their size and SHA-256 match the recorded entry. Tenfoot passes it as
`rooms.Options.CoreIcon`: `room.core_presentations()` rows set `icon` to the
blob digest, `image.core_icon(core_id, digest)` decodes the stored file (a
handle per digest; a missing file is retried after 5 seconds), and
`stdlib/families.lua` draws a family's first catalog icon, falling back to
its embedded art and then its mark. FesOS has no catalog client, so it has
no icons and draws embedded art or marks.

FesOS has no catalog client. Its host stages the entries instead:
`stage-installer --catalog-index --catalog-signature` verifies the official
index, applies a `core-options.json` beside it, and writes the matched entries
of the offered cores
(`corecatalog.CoreRecord`, encoded by `corecatalog.EncodeCoreRecords`, at
most 64 KiB) to `FES/COREINFO.JSN` beside them. The launcher reads that file
at startup and hands it to `App.SetCoreRecords`, which keeps a read-only
`coreinfo.FromRecords` store, so a FesOS Home presents those cores exactly
as a Linux kit does. A core with no record, including one installed later,
is held back like a sideloaded one. stage-installer writes no file when the
index names none of the offered cores, so that card keeps listing every core.

Home, recents, the core library and rooms opened without Show all cores ask
these entries which cores to list (`coreinfo.Store.Listed`): a core whose saved
entry says `v1` or `v2` (`Released`), and a held-back core that is installed, whose entry
has `installed` set. An install sets it, `RecordInstalledCores` sets it for
every installed core that has an entry, and removing the core clears it.
Install, removal and refresh each change an entry in one step
(`Store.Update`), and a refresh leaves an entry alone when an install or
removal wrote it meanwhile. FesOS keeps the same rule in `nativecatalog`. A
core with no entry is held back. A Tenfoot with no catalog store (no preferences directory, or a FesOS
card staged with no core records) lists every core.

Names come from the same entries (see above). So does the ZX81 setup family
picker: `coreinfo.Store.Family("zx81")` lists the installed cores whose entry
has `family_id` `zx81`, best standing first, each with its `description` as
the detail line, and a package's standing in that room is its entry's
`standing`. With no entries (nothing installed from a catalog, or a FesOS
card with no core records) the picker lists no models; there is no core-id
fallback. The host's hardware room lists a machine whose installed package
declares `fes.media.zx81-tape` 1.x or the ZX81 rear expansion socket, whatever
its core id, and starter tapes go to a package that reads ZX81 `.p` programs.
A running package returns to the hardware room when its session reports an
active `fes.media.zx81-tape`, or the `fes.media.blob` cassette of an older
`fes.simple-computer` package whose catalog entry has `family_id` `zx81` (the
blob alone is not a ZX81 tape: the SMS package declares the same ABI and blob);
any other core, or one with no catalog entry, uses the system room. The firmware card's "needs a
... ROM" copy is the entry's `media_profile.firmware_file`
(`coreinfo.Store.FirmwareFile`), dropped on a kit whose inventory, read when
the card opens, lists the core's installed package as needing no firmware (the
DE25 ZX81 carries its ROM in the bitstream). Whether a model's firmware is built in comes
from the host: `GET /api/v1/library/firmware/bundled` marks each image
`fits_installed` when an installed package of its core names its ROM id at its
exact size (the match a launch makes), and the card and Settings › Firmware
claim built-in firmware only for those. The card's setup button name follows
the workbench's: "Set up <mark>" for a `zx81`-family model, otherwise "Set up
system". Settings ›
Firmware lists one row per family from the same entries
(`settingsFirmwareFamiliesLocked`): every saved core whose entry has a
`presentation` block and a
`media_profile.firmware_file`, grouped by `family_id` and labelled with its
`presentation.family_label`, in presentation order, filtered by release scope
like Home unless Show all cores is on. A console whose games use a system
BIOS has its own row instead. Its package can have no firmware slot even
when the host needs a BIOS to start a game.

`internal/catalogpublish` and `cmd/fes-catalog-publish` (`keygen`, `os-image`,
`publish`, `verify`) provide standalone host tooling (with exclusive no-replace `keygen`
file creation unless `--force` is set) to inspect and validate `.fcore`
archives (accepting `.fcore` manifests that omit `core.system` when the
publisher spec declares `system`) plus companion `video_parts`
(`AdmitFactoryVideoPart`), verify
`mister-rbf-recipe` `.rbf` hashes via `WrapMiSTerRBF`, export/validate room
packs (`rooms.Export`/`rooms.InstallExpected`), decode themes (`theme.Decode`,
preserving `.toml`/`.json` extensions), snapshot and validate/inspect room
archives (`rooms.InstallExpected`), streamed `fes-kit-bundle` archives
(`software.InspectBundle`), and OS images in a single pass before signing,
where `os-image` writes an `fes.os-image` descriptor (`corecatalog.OSImageDescriptor`,
ADR 0012) from a Linux release directory or a FesOS dual-boot FIT and
`publish` stages its payload blob, fills the payload URL and lists the
descriptor blob in `os_images`, maintain a shared append-only `blobs/sha256/<ab>/<hash>`
pool across generations, and serialize atomic generation-directory symlink
swaps so readers always see matching canonical `index.json`, Ed25519
`index.json.sig` (`corecatalog.SignIndexV2`/`VerifyIndexV2`), and
prior-generation blobs.
Core settings: a kit decodes the index strictly and refuses all of it over one
unknown field, so `publish` moves the settings its spec rows name with
`options_file` out of the index into `core-options.json`
(`corecatalog.SplitCoreOptions`). `core-options.json.sig` signs its exact bytes
with the index key under a separate domain. Each entry names a core and its
exact package id. `RemoteClient.FetchIndex` reads the file after it has verified
the index, and `corecatalog.ApplyCoreOptions` sets `CoreV2.Options` on the
matching cores. If the file is missing or refused, the last cached copy that
verifies is used. Otherwise the cores show no settings, and the index still
loads. Unknown fields in this file are ignored.
Catalog firmware (ADR 0014): a spec's `[[firmware]] dir = "..."` rows name
bundled-firmware object directories (`bundledfirmware.LoadDir`);
`publish` packs each into a deterministic tar (`bundledfirmware.Archive`:
manifest, image, licence), stages it as a blob and lists it in the index's
optional `firmware` array (`corecatalog.FirmwareV2`: id, kind `firmware` or
`disk`, core_id, rom_id, licence, url, sha256, size; omitted when empty so
older kits keep decoding the index). `verify` checks each firmware blob's digest
and size and, for local blobs, unpacks it with `bundledfirmware.Extract` and
checks the manifest matches the entry (`Manifest.MatchesEntry`). Starter
games publish the same way from `[[starter_games]] dir = "..."` rows into the
optional `starter_games` array (`corecatalog.StarterGameV2`: id, name, version,
system, author, licence, url, sha256, size), packed by `internal/startergame`
(which, like bundled firmware, uses `internal/objectarchive` for the tar); a
starter game must ship its licence text, NonCommercial licences are refused,
and GPL-family games must name their source archives. On managed
Linux kits, `internal/catalogmanager` installs a core's firmware entries (those
naming its core_id) right after the core, and catches up already installed
cores in `RecordInstalledCores`: it fetches the archive
(`corecatalog.FetchFirmwareArchive`), checks digest and size, unpacks it to a
temporary directory to check its manifest matches the signed entry
(`Manifest.MatchesEntry`, so an object listed for one core or ROM never
replaces another's default), and uploads it with
`hostclient.InstallCatalogFirmware` to `PUT /api/v1/library/firmware/catalog/{id}`
(`application/x-tar`, launcher-admitted). The host
(`fogcast.InstallCatalogFirmware`) extracts it under `[firmware] catalog_dir`
(kit: `/run/fogcast/fesdata3/firmware`), swaps it in atomically in place of the
same id and of any other object for the same kind, core and ROM, and reloads;
if the reload does not import it, the store goes back to what it held, is
reloaded again under a fresh deadline, and the install fails;
catalog objects win over bundled objects with the same kind, core and ROM, and
listings mark them `catalog: true`. A core job whose firmware fails is failed.
In native builds (`!wasip1 && !tamago`),
`ui/tenfoot`'s `configuredApp` wires `App.SetCatalogService` from optional
`catalog-sources.json` (or `Options.CatalogSourcesPath`, seeding `org.fes.official`),
wires `corecatalog.ThumbnailCache` (bounded by a 24h TTL alongside LRU size pruning)
via `App.SetThumbCache` into the cover, screenshot, and room-cover loaders
(`ui/tenfoot/app_work.go` and `ui/tenfoot/room_actions.go` via `fetchDecodedArtwork`)
under `<CatalogCacheDir>/thumbnails`,
uploading core archives and optional video parts to the host via
`POST /api/v1/core-packages` / `POST /api/v1/core-packages/with-video-parts`,
reading live target capabilities, installed packages, and selections
(`GET /api/v1/target/capabilities`, `GET /api/v1/target/core-packages`,
`GET /api/v1/target/core-selections`; a core install reads capabilities again
after 1, 2 and 4 seconds while the read fails, since the target answers 503 for
a few seconds after a restart), selecting/deselecting/deleting/pruning
target core packages (`PUT/DELETE /api/v1/target/core-selections/{core_id}`,
`DELETE /api/v1/target/core-packages/{package_id}`,
`POST /api/v1/target/core-packages/prune`) with paired launcher requests scoped
to the paired target, managing installed themes through
`ui/theme` with `tenfoot.json` persistence (armed with a 10-second live revert
timer in `App.Tick` until confirmed with `Select`), and updating source
channels live when **Settings › Updates › Update channel** switches between
Stable and Nightly (Experimental holds test images only and is not offered;
`update_channel` in `tenfoot.json` still accepts it). Setup's Update step
switches it with its Lane button, which names the new lane itself, so that press
leaves no status line (one would cover the step's buttons). **Experimental cores** on
the same page turns the built-in `org.fes.experimental` source on or off. That
source lists untested builds of single cores, ignores the update channel, and
can't be removed; an installed core is updated only from the source it came
from ([ADR 0017](../../../docs/adr/0017-experimental-cores-feed.md)). Kit software
and the OS image follow the channel by themselves (`launcherKitSoftware` and
`launcherOSImage`, a check soon after start and then hourly). While
`/media/fat/fogcast/pool-updates` exists (`kitdev.PoolUpdates`), neither checks,
because only the test pool updates that kit; installing from Settings still works,
and an OS image trial is still confirmed. **Settings ›
Updates** fetches live catalog update counts asynchronously, supports queueing all
ready compatible core, room, and theme updates via **Update all compatible**
(with nothing queued yet it checks first, and the status line ends on what the
check found or why it failed; its description says that it leaves out FES software and
the system image, and names whichever of them has an update),
and exposes **Settings › Updates › Catalog sources** (`CatalogSourcesService`
over `catalogmanager.Manager`) to add (three-step OSK for name, URL/path, and
64-hex Ed25519 key), toggle, and remove custom feeds persisted atomically to
`catalog-sources.json` (protecting `org.fes.official` and
`org.fes.experimental`). For host-backed sessions (`!client.paired`),
`RoomsAdapter` also implements `rooms.CatalogFolderOnboarding` (`catalog.detect_folders`
and `catalog.add_folder`) for `example.catalog` (`Get More`) when a newly installed core
transitions to `ready`. On a kit the folders are the ones the host matched in its games
places (`placedCoreFolders`), elsewhere `systems.MatchSuggestedFolders` scans local search
roots. The room says which of them the library has already, and prompts for another, such
as one the player took out, to register it atomically via `PATCH /api/v1/library/settings`
(`add_library`). Both Tenfoot folder onboarding (`addSuggestedCoreFolder`) and the
kit LAN content page (`ContentPage.systemFolder`) use `add_library` serialized under
`fogcast.Service`'s library-settings lock instead of read-modify-writing the full
`libraries` slice, while full-list `libraries` rewrites from Settings carry the
content-derived `libraries_revision` digest in `expected_libraries_revision` so stale
rewrites fail with `409 STALE_REVISION` (including across host restarts).
The page's uploads go to a system's folder on the card, and it makes one when
the system has folders only on network shares or USB games drives, which are
mounted read-only.
`catalog.snapshot` core rows carry `family_label` (the catalog's name for the
core's family, left out when it names none, so the games step calls the ZX81
family "Sinclair ZX81" before any of its cores is installed), `firmware_file`
(the file a person brings) and `firmware` (the catalog's firmware entries for that core), and the snapshot
lists the catalog's `starter_games` where the kit installs them
(`can_install_starter_games`, managed kits only). Its opening refresh also
installs catalog firmware listed after a system's core was installed, and each
firmware item then says whether this kit holds it. `RoomsAdapter` implements
`rooms.CatalogStarterGames` (`catalog.install_starter_game(source_id, id, cb)`):
a `starter-game` job fetches the archive (`corecatalog.FetchStarterGameArchive`,
digest-checked), unpacks a copy to check its manifest against the signed
entry (`startergame.Manifest.MatchesEntry`: id, name, version, system,
author, licence), so a game listed for one system never lands in another's
folder, and uploads it with `hostclient.InstallStarterGame` to the kit
host's loopback-only `PUT /api/v1/library/starter-games/{id}`
(`ContentPage.StarterGameHandler`). The host unpacks it
(`internal/startergame.Extract`: manifest, game file, licence text), refuses
unknown systems and file kinds, writes the manifest and licence to
`<system folder>/Starter games/.licences/<id>/` (hidden from the scanner),
then the game to `<system folder>/Starter games/`, and rescans. The same
game again is a no-op; a different file under its name is `409 EXISTS`.
Starter games install only when asked, so one a person deletes stays gone.
Embedded
`wasip1 || tamago` builds keep a no-op catalog wiring stub so `corecatalog`, SQLite,
`kitpackages`, and `catalogmanager` stay excluded from bare-metal images.

### Computer-family games folders, unrecognised scan counts, and async scan
`systems` registers the six computer families (`zx81`, `spectrum`,
`atari-st`, `c64`, `amiga`, `pcxt`) as browse/scan platforms (`LaunchSystem: ""`,
`FolderAlias: ""`) with canonical MiSTer/FES aliases in `extraFolderAliases` and
`systems.ComputerFamilies`. `catalog.Scanner.ScanWithProgress` streams
`ScanProgress` events during root traversal, holding SQLite write locks only for
short saves,
and `catalog.RootReport.Unrecognised` counts non-hidden, non-symlink regular
files whose extensions match neither `.zip`, the configured system's extensions,
nor companion files referenced by `.cue`/`.gdi` sheets. `fogcast.Service`
exposes `StartLibraryScan`, `LibraryScanStatus` (canceling any active async scan
on `Service.Close`), and `SuggestLibraryFolders` (the six computer families first, then every other system with file extensions, from `systems.SuggestionSystems`), wired to the host-local
endpoints `POST /api/v1/library/scan`, `GET /api/v1/library/scan`, and
`GET /api/v1/library/suggestions` (`internal/hostapi/library_scan.go`, excluded
from the paired-launcher allowlist) and typed `hostclient` wrappers
(`StartLibraryScan`, `LibraryScanStatus`, `LibrarySuggestions`). The scan
status carries `library_revision`, which moves whenever a scan adds or updates
games or a root's count of missing games changes (a game gone since an earlier
scan counts once), and when a scanned game is removed; a scan that finds the
library as it was leaves it. Home reads it through `library.scan_status` before issuing its initial
Continue and shelf reads (starting them anyway if the status read fails or
omits `library_revision`), then every 3 s while open, and rereads its lists
when it moves, so games arriving right after Home opens or uploaded from the
games page appear without leaving Home.

A host with a very large library can answer Home's reads too late. A shelf or
Continue read that fails for the moment (a timeout, a busy host) is asked again
after 2, 5, 10 and then every 30 s. A reread that fails leaves the games already
shown, with the selected one still selected.

The scan status has `listing` and `listing_files` while a games place is listed for
the first time. Folders may still turn up there, so Home and the system view say
that FES is looking for games, not `No games yet`.

The scanner saves a folder's new and changed games while it reads it
(`catalog/scanner_save.go`): first after about a second, then at intervals that
double up to 15 s, and once more when a scan is stopped or fails, so the next
one does not open those files again. Such a save only adds and updates; games a
folder no longer has are marked missing once it is read to the end. Each save
moves `library_revision`. Arcade and Model 3 folders are saved whole at the
end, because which of their files are games is only known then. A file that
could not be read is tried again at every scan; other reasons for leaving a
file out hold until the file changes. While folders are read, Home reads its
games list again and counts again only the systems the scan found games for;
the core screen and setup's last page say that FES is looking, with the files
read so far, instead of `No games yet`, and an empty core screen lists the first
games as they are saved and all of them when its folders are done.

Library settings and scans have separate admissions, so saving settings never
waits for a scan (`fogcast/library_scan_scope.go`). A save that changes the
games folders scans only the folders that were added, moved or given another
system; games of a removed folder go at the start of that scan. `POST
/api/v1/library/scan?root_id=<id>` (`StartLibraryRootScan`) scans one folder.
Both go ahead of a scan that is running: it stops, the folder is read, and the
folders the stopped scan had not finished are read after it, in the same scan
generation. The folder-watch poll gives way the same way and reads its folders
at its next poll. Until one scan has succeeded, every folder is still owed a
scan. The report and status keep the last result of folders a scan leaves out.

A share or drive that goes away while it is read ends the scan of its folders:
they are `offline`, or in error when only part of a folder failed, and keep the
games found so far. The host then goes on by itself
(`fogcast/library_scan_retry.go`). After 5 s, then at doubling intervals up to a
minute, it looks whether an offline folder can be listed again, and scans it as
soon as it can. A folder that answers but failed, or that has files which could not
be read, is scanned again at doubling intervals up to 10 minutes, at most eight
times, because a damaged file stays unreadable. Neither is done for a folder FES
has no permission to read.
A share's folder listing carries every file's size and date, so the mount
answers for those files from it for 30 s (`internal/sharemount/listing_cache.go`);
it asks the server about a file no listing names, or one opened since.
The scanner lists a folder by names and types only (`catalog/scanner_listing.go`)
and looks up just the files it takes: `os.Root` listings look up every entry,
one round trip a file on a network share.
On a network share it opens eight files at once (`catalog/scanner_ahead.go`),
in no fixed order, so the games saved while a folder is read come in the order
they were settled. There it doesn't open a game file that is not an archive: its
name and size are all a scan keeps, and starting the game opens and checks it.

It also lists folders before the walk reaches them, eight at a time and up to 64
ahead (`catalog/scanner_folders_ahead.go`), since a disc library has a folder for
each game. Such a library is walked twice; the listings of the first walk, up to
50,000 entries, serve the second.

Games places (`fogcast/games_places.go`) are folders the player gives FES once: a
drive, a share, or a folder on one, with any number of systems in it. On a kit the
card's games folder is always one. The API host lists every place at start, when a
share or drive is mounted, and at each `POST /api/v1/library/scan`, and keeps
the library's games folders in step: a matched folder is added under an id made
from its system and path, and one that FES added and that holds no more games goes.
A folder's name counts in any case and spelling, with a maker in front, with words
such as `ROMs` or `(USA)` around it, or made of several names of one system
(`Sega Genesis (Mega Drive)`); the names are in `systems/suggest.go`.
Folders the player added stay, and ones the player took out of the library are not
added again. While a place is being listed, folders matched by name are added after
a second and then at doubling intervals up to 15 s. Only a place read to the end
takes folders away; one that fails, or is empty where it held folders before, is
`offline`, keeps its games, and is tried again after 10 s, then at doubling
intervals up to half an hour, and as soon as a games folder that was away answers. Listing waits while a performance test has the kit.
The places, the folders FES added and those left out are in `places.json`, and the
last whole listing of each place in `index.json`, both in
`/run/fogcast/fesdata3/games-places` on a kit and `games-places` beside the catalog
elsewhere. A `places.json` or `bios.json` that FES reads but can't make sense of
is renamed `<name>.unreadable-<UTC time>`, logged with its path, and FES starts
without it, so the next scan finds the folders again instead of the host failing
to start. At start that listing is matched first, so a new version of FES that
knows another system or file type adds its folders before the place is read, or
while it is away. On a kit without a place of the player's own, each folder that
holds several of its games folders becomes one, once (`adopted` in `places.json`):
it was set up before there were places.
`GET /api/v1/library/places` gives each place's state, files,
matched systems, the folders left (`left`, with their commonest file types) and
those of systems without a core (`no_core`), and in `offers` the folders that hold
several of the player's own games folders; `POST {path}` adds a place and
`DELETE ?path=` removes one with the folders FES added from it (host-local;
`hostclient.GamesPlaces`, `AddGamesPlace`, `RemoveGamesPlace`).

The player overrides that per system or folder. `PUT
/api/v1/library/places/systems/{system}` `{automatic: false}` makes a system's
folders the player's own to pick: the ones FES added stay, none are added, and the
system is in the answer's `chosen`; `true` adds what the places hold again, also
folders taken out before. `POST /api/v1/library/places/ignore` `{path}` leaves a
folder out for every system, and `POST /api/v1/library/places/scan` `{path}` lists
one place again and scans the games folders in it. All three answer with the places
(`hostclient.SetGamesFoldersAutomatic`, `IgnoreGamesFolder`, `ScanGamesPlace`). A
folder the player ignored or gave a system is no longer in `left`.

A place is listed eight folders at a time into a `systems.FolderIndex`, the number
of files of each type per folder (`systems/folder_index.go`); hidden
folders, links, BIOS, Manuals, Saves and folders of systems without a core are not
entered. `FileSorter.MatchFolders` (`systems/match.go`) sorts it. A folder
named for a system at any depth is that system's, with all below it; a folder
further down named for another system is that one's only when it holds files that
only the inner system reads, or lies directly inside with zips and a name longer
than three letters, since titles and initials often equal a system's name. Outside
those, a type only one system reads (`.nes`) matches the lowest folder that holds all
such files, unless the scan of it would also read zips or shared types there. A
scan leaves the other games folders inside a folder out, and hidden folders.
When newer software knows more file types, a folder that FES itself added for one
system can be another's by name (an Atari ST folder of `.ipf` files, once an
Amiga type alone): FES then moves it to the named system at its next start.

File servers for network-share games folders: `GET /api/v1/library/shares` (`internal/hostapi/library_shares.go`, host-local) listens for about two seconds for `_smb._tcp` mDNS answers and NetBIOS node status answers to a broadcast for `*` (`smbdiscover`), merged by IPv4 address with the name each gave; `POST /api/v1/library/shares/list` `{address, username, password, domain}` lists a server's folder shares (not names ending in `$`, printers or pipes) for that account, an empty username being the guest account, and keeps no password (`hostclient.FindShareServers`, `ListShares`). Network-share games folders (`internal/sharemount`, `fogcast/network_shares.go`): a kit host mounts each remembered SMB share read-only through FUSE at `/run/fogcast/shares/<id>`, so scanning and game starts read ordinary files. It calls mount(2) itself on `/dev/fuse` (no fusermount, no kernel SMB client), keeps one SMB session per share and opens a new one when it breaks, mounts without READDIRPLUS (otherwise the kernel looks up every file a listing names, one SMB call each), and makes the folder only while mounted, so a scan of an unmounted share marks its roots offline instead of finding them empty. The shares and their passwords live in `/run/fogcast/fesdata3/network-shares/shares.json` (0600, FESDATA3 keeps permissions); these are kit-mode facts, not config keys, so an older host still reads the config. At start and every minute after, the host mounts the remembered shares that are not mounted and rescans after each. DE25 cards made before the kernel had FUSE built in have no `/dev/fuse`; kit software updates never change the kernel, so `GET /api/v1/library/network-shares` reports `supported: false` there and adding a share answers 501 `NETWORK_SHARES_UNSUPPORTED`. Host-local routes: `GET /api/v1/library/network-shares`, `POST` `{server, share, username, password, domain}` (mounts first, remembers only on success: 201, 403 `SHARE_LOGIN_FAILED`, 502 `SOURCE_UNAVAILABLE`), `DELETE /api/v1/library/network-shares/{id}` (games folders inside stay and show offline). `hostclient.ListNetworkShares`, `AddNetworkShare`, `RemoveNetworkShare`. USB games drives (`internal/usbgames`, `fogcast/usb_games.go`): a kit host remembers the USB volumes (by UUID) chosen for games in `/run/fogcast/fesdata3/usb-games/drives.json` and, looking every 5 s with the storage package's `lsblk` discovery, mounts each read-only at `/run/fogcast/usb/<uuid>` while it is plugged in (a volume the BIOS & media browser already mounted is bound there too, so games folders keep one path); a drive pulled out is unmounted lazily and its folder removed, so a scan marks its roots offline, and one plugged back in is mounted again and the library rescans. Host-local routes: `GET /api/v1/library/usb-drives` (plugged-in drives and games drives), `POST /api/v1/library/usb-drives/{id}` (mount and remember, 201; 404 when not plugged in), `DELETE /api/v1/library/usb-drives/{id}`, and `GET /api/v1/library/browse?path=<folder>`, which lists a folder's folders with how many folders each holds directly and how many files it and all folders below it hold (hidden entries and `BIOS` folders left out; `no_core` names a well-known system FES has no core for, such as a PlayStation 3 folder, which is not counted below its own level and has nothing `usable`; `usable` is how many of the files FES can sort into a system: a type some system reads, or a zip in a folder named for a system, itself or above it) so the TV can walk to a games folder with a pad; it lists eight folders at a time (`fogcast/browse_counts.go`), all the shown ones first: those not listed within 20 s are `uncounted`, and after 3 s it goes no deeper and marks a folder it has not counted whole with `more`, so its counts are the least it holds (a share answers each listing a few round trips later), and `hostclient.BrowseGamesFolder` waits up to the launch timeout (60 s); it answers only inside the card's games folder, the share and USB mount folders and `/run/fogcast/drives` (400 elsewhere, links included). All answer 501 on a host that is not a kit. `hostclient.USBGameDrives`, `UseUSBGameDrive`, `ForgetUSBGameDrive`, `BrowseGamesFolder`. In `ui/rooms`,
optional `rooms.FolderScanServices` powers `library.folders_state`,
`library.save_folders`, `library.start_scan`, and `library.scan_status`, used by
the built-in first-run room `example.setup-folders` (the guided path's Games
step in `ui/tenfoot/setup.go` `setupSteps`, after `start` and before
`systems`). Optional `rooms.GamesPlaceServices` (`ui/rooms/api_games_places.go`,
implemented by Tenfoot's `roomServices` over the host-local routes above)
adds `library.network_shares`, `library.find_servers`, `library.list_shares`
(a server that refuses the account answers `{login_needed = true}` rather
than an error), `library.usb_drives`, `library.browse` and `library.places`, and the writes
`library.add_share`, `library.use_usb` and `library.add_place`, accepted only
from that same built-in room. A place is `ready` only once the folders found
in it are in the library and their scan has started, so the room follows
`library.places` and then `library.scan_status` until neither has work left.
`library.save_folders` saves with `scan_in_background` on
`PATCH /api/v1/library/settings`, so the host answers once saved;
suggestions never search above a games folder on a network share.
`room.qr(text)` (`ui/rooms/api_qr.go`, `rsc.io/qr`) returns a QR code's
modules as rows of `0`/`1` for the room to draw. The room shows three cards
(the games page with its QR code, address, PIN and the games found so far;
the found file servers and added shares; the USB drives), a folder picker
that makes the picked folder a games place (a system's folder picked for
Change folder is saved as it is; one on a remembered share or drive that is
away is kept and read once it is back), a button for the first folder in `offers`,
on-screen keys for a share's address or login, a screen with the files seen
and games found so far (Continue and B both leave FES to it), and a Found screen of games per
system marked Ready or Needs the core, with what FES could not use and why;
its focus starts on the button that goes on.
Its "Not now" runs the `setup_skip_systems` launcher action, which goes on
past Pick your systems. Setup's last page (`example.setup-ready`) asks
`library.scan_status` every 2 s: while the host lists or scans the folders it
shows the games and files so far as the scan reports them, and it counts the
library only when that ends: one count at a time, tried again after a failure
that passes, with the scan's own number on screen until then. The
`library.save_folders` write is accepted only from that compiled-in example
pack, identified by loader-set embedded provenance plus its room ID; a disk
pack cannot gain that provenance from its ID, source string, or empty revision.
Folder reads remain shared, and Tenfoot Settings › Games folders saves through
its own host settings path. The allowlisted `"games_folders"` launcher action
(`ui/rooms/destination.go`,
`ui/tenfoot/room_destination.go`) opens Tenfoot **Settings › Games folders**
(`ui/tenfoot/settings_folders.go`) over the room and resumes the room with
`on_resume()` on close. Opened for a system (`openRoomGamesFoldersLocked`), from
the Found screen's row or with `library.games_folders(systems)` from the system
view's menu and its empty games list, it shows that system alone: who picks its
folders (Automatic, or only the player), its folders, the ones FES found but does
not use, and **Add a folder**, which opens the games screen with only
`replace_system` set. Settings › Games folders opens on **Add games**,
which opens the same `example.setup-folders` room over Home outside setup
(`room.setup.id` empty, so the header names the screen instead of the setup
tabs and `room.setup_status()` is kept fresh for the games page address and
PIN). Outside setup its Skip and Continue buttons become **Done**, the
allowlisted `"games_places_done"` launcher action, and Found screen rows
publish no destination; Done and B both close the room and reopen Settings ›
Games folders on Add games. Below Add games come the games places
(`ui/tenfoot/settings_places.go`), each with its systems and files and the choices
Rescan and Remove, a row for each folder in `offers`, and up to eight folders FES
could not sort, most files first, to give a system or ignore. The page reads the
places every second while one is being listed, otherwise every five, and reads the
games folders again when FES changed them. Then one row per folder FES reads,
named by its place (this FES's card under `/media/fat/games`, a network share
under `/run/fogcast/shares`, a USB drive under `/run/fogcast/usb`) with the
scan's word on that folder (matched by root id). A on a folder shows its
choices under it: **Change folder** opens the same room with
`room.setup_status()` naming the folder (`replace_id`, `replace_system`,
`replace_root`); its drive card then offers this FES's card too, Use this
folder saves the picked folder in that folder's place for the same system
with no plan, and Cancel or B leave it as it was. **System** takes
Left/Right then A to file it under another system, **Scan** reads that folder
alone, and **Remove** (or `X` on the folder) stops reading it at once. Then `Rescan all
folders` with `Tick` polling while a scan runs (left out on paired kit
launchers where `client.paired` is true). Each folder row's words, shown
in the left pane, name its place and, for a system in `protocol.SystemBIOSes`,
the BIOS files that go in its `BIOS` folder. On a kit's own screen there is no
**BIOS & media drives** row: Add games reaches USB drives and shares, and those
BIOS files go in the games folder. Typing a folder path on the pad and the
per-family suggestion rows are gone.

Settings › Firmware lists, after the catalog families, each system in
`protocol.SystemBIOSes` whose core is installed (`system-bios-<system>`), with
the files the host reads from its games folder's `BIOS` folder and the games
page's address when available. On a kit, this row and the console's **Y Menu ›
Firmware / BIOS** open the same card. The Firmware tile shows **Add BIOS**
when one or more systems need files, and **Ready** once all have them.
**Add a file** starts focused when a required file is missing. For example, choose a 512 KiB PlayStation BIOS
or a single `neogeo.zip` holding the three Neo Geo ROMs. The picker names a
network share `Games on 192.168.10.5` and a USB games drive by its label
(`gamesMountNames`), not by the folder it is mounted at. The card refreshes
after the import. On an exact system BIOS refusal from the host, **Y Add
BIOS** (keyboard **I**, or click the button) opens the card over the failed
launch. Back returns to the same game's retry. Other launch errors have
no such action. The host chooses among available regional images at launch.

On Linux the picker sends the chosen file to the loopback host. On DE25 FesOS, `NativeBIOSStore` reads the SD card's data partition even
offline, and when the local `ProgramBackend` client is attached, Settings ›
Firmware shows the same **BIOS folders** row (`hasBIOSFoldersLocked` /
`refreshBIOSFilesLocked`) backed by `/api/v1/library/bios/folders` and
`FES/BIOSDIRS.JSON` (`program_backend_bios_folders.go`, `BIOSStore.SetExtraBIOSRoots`).
A read-only or missing partition gives a Storage hint. Both paths use
`contentpage.ReadBIOSPick` and `MatchBIOSPick` to check sizes and names and
select the matching parts from a ZIP. The native store publishes those
parts through the same staging path used by the games page.

Settings › Storage names its rows by what they hold (Card
space, Files FES keeps, Files nothing uses, one row per saved ZX81 program,
Data partition, Games page, Games page PIN), each with its own words. A row's own description, where it has one,
replaces the section's in the left pane.

`example.catalog` (**Get More**) draws in the retro look with
`destination_panel = "none"` and publishes no destination (`destination.clear`),
so Confirm (install, apply or cancel) and Y (remove an installed core, or
cancel its job) reach the room instead of the launcher's destination and
details card. Up from the list reaches the core filters and then the tabs,
where Left/Right pick one. X (`sort`)
refreshes the snapshot, and tabs, core filters and list rows are pointer hit
regions (`tab:N`, `filter:N`, `row:N`; a click on the focused row acts).

**Top bar.** GAMES, SYSTEMS, Get More (with a catalog) and Settings are the
launcher's places, and LB/RB (`filter_prev`/`filter_next`) step through them,
wrapping, from each one (`ui/tenfoot/top_bar.go`). `example.home` and
`example.catalog` draw the bar with stdlib `retro.top_bar` and ask for another
place with `rooms.place(id)`; Settings draws the same bar on its Control Panel.
Get More and Settings always open over Home, so Back returns there, and Home
shows the GAMES or SYSTEMS tab it is given in `on_place`. Tabs inside a place
(Get More's, and the Settings scope) are reached by moving up to them, then
Left/Right. A page opened from a place (a Settings section, a system view, the
Controllers page) shows its own title instead of the bar and may use LB/RB for
its own tabs. Nothing moves while setup is unfinished or a game has the screen.

### Unified themes and built-in game-core rooms
`ui/theme` unifies built-in palettes (`default`, `paper`, `arcade`, `night`)
with installed `.toml`/`.json` theme packs in `themes_dir` or RAM-preloaded
slices registered via `App.SetInstalledThemes` (`ui/tenfoot`), exposed in Tenfoot
via **Settings › Display › Theme** and **Settings › Updates › Themes**
as well as the `example.catalog` (`Get More`) room. `listInstalledThemesLocked`
and `resolveThemeLocked` check installed packs on `themes_dir` first, then
`installedThemes`, and finally built-in themes before loading preferences via
`SetPreferenceStore` or cycling themes in Settings, so bare-metal targets without
a kernel VFS mount resolve persisted custom theme IDs identically.

`ui/rooms` adds `rooms.LoadFS(fsys, sourcePrefix)` (sharing `loadFromFS` /
`.installed/selected.json` selection rules with `rooms.LoadDir`) alongside scalable
the built-in rooms (`example.home` and the system view `example.core`, which
every core on SYSTEMS opens). On bare-metal DE25 FesOS, `nativefabric.ReadProgramStartup`
preloads bounded shared-SD assets into RAM while the card is owned:

- **Rooms** (`ReadStartupRooms`): loads `fesdata3/rooms` overridden by `fogcast/state/FogCast/rooms` (loose packs and `.installed/selected.json`) via `rooms.LoadFS`, merged onto `rooms.Examples()` via `App.SetRooms`.
- **Themes** (`ReadStartupThemes`): loads `fesdata3/themes` overridden by `fogcast/state/FogCast/themes` via `theme.ListInstalledFS`, passed to `App.SetInstalledThemes` before `App.SetPreferenceStore`.
- **Artwork & Thumbnails** (`ReadStartupArtwork`, `LoadStartupThumbCache`, `ProgramThumbCache`): discovers bounded sidecar covers under `fesdata3/games/...` and `fesdata3/artwork/...` served by `ProgramBackend` (`GET /api/v1/presentation/games/{id}` and `GET /api/v1/presentation/artwork/{handle}`), and preloads cached `<handle>_<W>x<H>.png` covers from `fesdata3/catalog-cache/thumbnails` and `fogcast/state/FogCast/catalog-cache/thumbnails` into a bounded RAM LRU `ArtworkThumbCache` (`App.SetThumbCache`).

`systems/suggest.go` maps core extensions to library folder suggestions.

### Windowed game queries
Large game-core libraries paginate server-side rather than fetching full lists
into Lua memory:

```text
ui/rooms (library.window)
  -> ui/tenfoot roomServices.QueryWindow (rooms.WindowedServices)
  -> hostclient.Client.ListGamesWindow (GET /api/v1/games/window)
  -> internal/hostapi handleGamesWindow
  -> fogcast.Service.QueryWindow
  -> catalog.Store.QueryWindow
```

Each response returns the bounded game slice, total matching row count, and
A–Z `letter_offsets` (bucketed purely by title without requiring SQLite in
`ui/rooms`). `around=<game id>` answers with the `limit`-sized page that holds
that game, or the page asked for when the list does not have it. The offsets
allow jump-bar and shelf navigation beyond 2,000 rows without changing the
`tamago` build boundary.

The system view asks with `hidden_on=<core id>`, and both Linux and FesOS
leave out the games that don't work on that core using the shared pure-Go
`hiddengames` package (`sources/FogCast/hiddengames`):

- WHDLoad games on an Amiga that can't run them (`hiddengames.WHDLoadFailsOn`,
  the rule `fogcast/whdload.go` also uses to refuse the launch);
- files that were tested and failed there (`hiddengames.KnownFailures`). An
  entry names one exact copy, never a title, because another copy may work: a
  file in a ZIP by size and CRC-32, a loose one by size and name;
- games the player hid on that core from the Y menu.

The response's `hidden` counts them, and `show_hidden=1` lists them with
`hidden_why`. `PUT /api/v1/library/hidden-games/{id}` takes the player's word
(`{"core_id", "hidden"}`); `hidden: false` lists a game whatever FES knows of
it. On Linux (`fogcast/hidden_games.go`), choices are stored in the user
library's `hidden_game` table. On FesOS
(`platform/embedded/fesos/nativefabric/program_backend_hidden.go`, wired by
`cmd/fpgaload/tenfoot.go`), choices are stored in `FES/HIDDEN.JSON` on the boot
FAT volume, serialized across concurrent PUTs, and rolled back on save error;
`GET /api/v1/games/window` filters individual entries before `grouped=game`
variant grouping and inspects `.zip` central-directory CRC-32s without
decompression. Other lists (Home, search, collections) are not filtered.

`library.window{by_game = true}` asks for `grouped=game`: one row per
`game_key` across systems. `library.releases(game_key, fn)` follows the same
path through `rooms.ReleaseServices`, `hostclient.Client.GameReleases` and
`GET /api/v1/library/releases`. `catalog.Store.GameReleases` returns
non-machine title releases when any exist for `game_key`, and falls back to
bare-machine core entries only when no non-machine releases match (matching
FesOS's `ProgramBackend.handleGameReleases`), so a launchable bare-machine row
returned by `library.window{by_game = true}` still resolves as Ready in Home
and Game Info. The `play_on` stdlib module pairs each
release with the installed cores that run it (a core-package release's own
`core_id`; an arcade game's `arcade_core`, the core its MRA names as the host
last read it (`fogcast.Service.ArcadeCoreOf`, no file read per request), so
each arcade set offers only its own core; else every core whose catalog
`system` is the release's system) and remembers the core last picked per
system in the room's store. Files of one
system with the same `game_key` ("3D_Pool.adf", "3D Pool (Europe).zip") are one
release, so Play on has one row per machine; arcade sets and DS cards keep
theirs. The system's own list still shows every file.

### Managed native pc386 recordings

The host opts in by setting `FOGCAST_RECORDING_DIR` to an existing absolute output directory and `FOGCAST_RECORDING_ENCODER` to the absolute path of FES's `scripts/pc386_native_capture.py`. Python 3 and FFmpeg run on the host. The host can record one active native game session at a time under its existing target lease. The loaded DE10 pc386 package must declare the optional `fes.capture.pc386-native` 1.0 interface, and the runtime must report that interface active for the bound package and generation. Eligibility is that active interface on `fes.computer` 1.1, not the core ID: the runtime reports it only for a machine that declares `fes.pc386.machine`, so a renamed pc386 machine records too. The CLI leaves this check to the service and the agent.

`POST /api/v1/session/recording` accepts `{"action":"start"}`, `{"action":"status"}`, and `{"action":"stop","capture_id":"…"}`. Use the same session, target, optional target ID, package and generation headers as the session display endpoint. Status can also bind a capture ID. The paired listener requires its existing launcher bearer and matching target ID. Stop may return while the host is still receiving or encoding. Poll status until it reports `complete` with a filename or `failed` with an error.

The host creates a private IPv4 LAN listener, verifies the kit's address and a single-use random ticket, and buffers up to 256 MiB between the socket and a temporary capture file. The reader limits capture to 30 minutes. A successful target receipt and a complete FVC2 stream with PCM, a matching count footer, per-frame CRCs, and exact source cadence are required before the host atomically publishes the lossless MKV. Temporary data lives under the configured directory and is removed after each attempt. An abrupt host process exit can leave a hidden temporary directory.

Use the capture ID to correlate the host's structured `native recording spool`
log with the reader's `pc386-capture-v1` supervisor profile on the kit. The
host measures authenticated socket reads, file writes and buffer waits and
logs the totals, longest intervals and queue peaks at the end of the transfer.
The reader profile covers source acquisition and transmission, including queue
pressure and a fixed terminal failure reason. The host can report recognized
target failures through recording status. The capture ticket stays out of the
logs. These diagnostics do not change the stream, the recording checks or the
FPGA HDMI path.

### DE25 persistent HDMI+PR shell packaging, trust policy, and session control

On DE25-Nano (`de25-hdmi-pr-shell-v1`), opt-in persistent HDMI+PR shell
sessions keep a single 720p60 scanout pipeline live across partial
reconfiguration slot swaps:

```text
hostclient / UI / CLI
  -> internal/hostapi (/api/v1/session/hdmi-pr-shells*, /api/v1/session/hdmi-pr-shell)
  -> fogcast.Service -> targetclient.Client
  -> internal/httpapi (/v1/hdmi-pr-shells*, /v1/session/hdmi-pr-shell)
  -> agent.Coordinator + internal/hdmiprshell.Store
  -> internal/misterruntime.Client -> mister-runtime (OpenDe25HdmiPrShellBundle)
```

`internal/hdmiprshell.Store` verifies deterministic `.fhshell` uncompressed
USTAR tar archives (canonical `build-inputs.json` `design-v1` + `manifest.json`
`package_id` SHA-256 digests, read-only member modes, timing sign-off, and
optional or mandatory Ed25519 signatures over `signing_payload(package_id,
build_inputs_sha256, timing_signoff_sha256)`) and installs verified bundles under
`/run/fogcast/fesdata3/hdmi-pr-shells/<package_id>` (when FESDATA3 is bound) or
`/tmp/fogcast-development/hdmi-pr-shells/<package_id>`, alongside read-only
factory bundles under `/usr/share/mister-runtime/hdmi-pr-shells`.

Bundle verification requires `manifest.json` `format` 2. Format 1 HDMI+PR
bundles are rejected ("manifest format 1 is no longer accepted"); the
`de25-hdmi-pr-shell-v1` contract name is unchanged. Format 2 derives
`control_build_id` from the static shell identity: it is the first 32 hex digits of SHA-256("fes-de25-hdmi-pr-static-control-v1" || 0x00 || canonical_json(static_shell)), where `static_shell` records the static shell inputs, Quartus tool identities and static build parameters, and leaves out persona-only files, persona tooling, the revision and the persona selection. The store checks `static_shell` against `build-inputs.json` and
refuses a `control_build_id` that does not match it. Bundles sealed in format 1
must be rebuilt with the current producer and re-signed, and a previously
selected format 1 bundle will not resolve. FesOS `prshell` and libmister-runtime
`OpenDe25HdmiPrShellBundle` apply the same rule.

Target configuration (`agent.toml`) configures `hdmi_pr_shell_trust_keys`
(Ed25519 raw/SPKI public keys) and `hdmi_pr_shell_require_signature`. When
trusted keys are present or `hdmi_pr_shell_require_signature = true`, `POST
/v1/hdmi-pr-shells`, `PUT /v1/hdmi-pr-shells/selection`, `Store.List`,
`Store.Resolve`, and `Coordinator.HdmiPrShell` (`start`) enforce Ed25519
signature admission fail closed before dispatching `mister-runtime`.
`mister-agent` computes the `hdmiprshell.VerifyOptions` policy independently of
opening the on-disk store and attaches both to `Coordinator`, so an explicit
`bundle_path` start still verifies Ed25519 signatures (and refuses unverified
starts) even if store open failed.

`POST /v1/session/hdmi-pr-shell` (`action="start"`) supports explicit
`bundle_path`, `package_id` resolution, or empty arguments (resolving the
persisted `selection.json` entry), and requires a held kit lease and
maintenance admission guard; bundle management routes (`GET /v1/hdmi-pr-shells`,
`POST /v1/hdmi-pr-shells`, `PUT /v1/hdmi-pr-shells/selection`, `DELETE
/v1/hdmi-pr-shells/{package_id}`) acquire no kit lease, respect maintenance
admission on mutations, and reject deletion with `409 Conflict`
(`HDMI_PR_SHELL_SELECTED` / `HDMI_PR_SHELL_IN_USE`) while selected or active.
Downstream in C++, `mister-runtime` enforces trusted-root `O_NOFOLLOW`
component traversal across `/usr/share/mister-runtime/hdmi-pr-shells`,
`/run/fogcast/fesdata3/hdmi-pr-shells`, and
`/tmp/fogcast-development/hdmi-pr-shells`, binds `package_id` if provided, and
verifies `signature.json` structure and SHA-256 bindings before loading PR
bitstreams.

When a non-idle PR persona (`zx81`, `486sx`, `pong`, `riscv`, `spectrum`, `c64`, `pcxt`, `atari_st`, `apple2`, `pc286`, `sg1000`, `coleco`, `sms`) is active,
`De25HdmiPrShellSession` binds `FesGpCoreDriver`, constructs the live persona's
`CoreDescriptor` (`de25-hdmi-pr-shell-v1`, including `fes.fabric.de25-hps-window`
and `fes.fabric.de25-ata-paged` for `486sx` and `pc286` 2048 MiB paged ATA discovery,
`fes.fabric.firmware-upload` `1.0` plus `fes.media.spectrum-tape` and
`fes.media.spectrum-snapshot` on the 128 KiB M20K dual-bank store for `spectrum`
(`fes.spectrum`), `fes.fabric.firmware-upload` `1.0` plus `fes.media.c64-disk`
on the 174,848-byte M20K dual-bank store for `c64` (`fes.c64`), `pcxt`
(`0xc0030008`, `fes.pcxt-dos`) with `fes.fabric.firmware-upload` `1.0` and
`fes.fabric.de25-hps-window`,
`fes.fabric.firmware-upload` `1.0` plus `fes.fabric.de25-hps-window` (`fes.memory.hps-ddr`)
and writable `fes.media.atari-st-floppy` for `atari_st` (`fes.atari-st`),
`fes.fabric.firmware-upload` `1.0` plus `fes.media.apple2-disk` on the 143,360-byte
M20K dual-bank Disk II store for `apple2` (`fes.apple2`), built-in 96 KiB M20K
VGA+AT BIOS ROM with `fes.computer` `1.1` (`fes.keyboard.events`, `fes.media.ata-disk`,
`fes.fabric.de25-ata-paged`, `fes.fabric.de25-hps-window`) for `pc286` (`fes.pc286`),
and media-staged `sg1000` (`0xc003000c`, `fes.sg1000`, `fes.application` `1.0` `caps=0x0036`),
`coleco` (`0xc003000d`, `fes.coleco`, `fes.application` `1.0` `caps=0x007e`), and
`sms` (`0xc003000e`, `fes.sms`, `fes.simple-computer` `1.0` `caps=0x001f`) with
deferred `ExecutionRelease` until cartridge commit, while withholding
`fes.video.session-display` until the
persistent shell wires session menu state), and publishes Protocol 2
`active_package` and `media_units`. A bound PC286 disk reports persistent;
an unbound persona reports volatile. `Runtime::HdmiPrShell`
flushes any unsaved media/save state (`FlushSave()`) before switching away from
or shutting down a running persona. On the Go side, `agent.Coordinator.HdmiPrShell`
permits transitions while a shell persona is active, and `internal/misterruntime`
(`validActivePackage` and `reconcileActiveCore`) validates and adopts the
`de25-hdmi-pr-shell-v1` descriptor directly from Protocol 2 status without requiring
`corepackage.Adopt` against an installed `.fcore` package root.

Switch requests (`POST /v1/session/hdmi-pr-shell` with `action="switch"`,
Protocol 2 `hdmi_pr_shell_switch`, and `misterruntime` `HdmiPrShellSwitch`) accept
an optional `firmware_path` string carrying a target-local absolute filesystem path
to the persona's firmware binary. Upfront pre-validation (`PrevalidateDe25PrPersonaFirmware`) opens, bounds-checks, and reads that file on the
target host before detaching any active core driver or freezing the PR slot: `spectrum`
and `apple2` each require an exact 16 KiB firmware image, `c64` requires an exact 36 KiB firmware image,
`pcxt` requires an exact 72 KiB (73,728-byte) firmware image, and `atari_st` requires an
exact 192 KiB firmware image uploaded via
`fes.fabric.firmware-upload` `1.0` while held under reset, so a missing,
non-absolute, unreadable, or wrong-size firmware file
is rejected upfront as `invalid_request` without poisoning or disturbing the
running persona; if a persona without `firmware_path` upload unexpectedly rejects a supplied
`firmware_path` after probing live capabilities, the detached shell returns
cleanly to idle without poisoning.

For the PC286 persona, the same switch request accepts `game_id` and an
`ata_disk` naming an already staged image, its size and its CHS geometry.
The Linux agent (`internal/misterruntime/hdmi_pr_shell.go`) resolves and forwards
the staged image and per-game save root without hardcoding a `pc286` persona
check, leaving persona ATA-disk admission to `mister-runtime`; FesOS resolves
the same request in its package store. Both start the paged ATA service and
commit the disk while the 286 is held. Linux freezes and publishes the delta
before replacement and retains the server until the guest is held; FesOS holds
the guest and flushes before it
releases the HPS window. A failed save prevents the switch. Kit tests are still
needed to qualify boot and persistence on both environments.

Native image package selection (`internal/targetimage/core_package_selection.go`,
`packageCoreName`) accepts any valid `fes.<slug>` core ID (lowercase alphanumeric
and internal hyphens) rather than a fixed allowlist.

### PC386 ATAPI CD-ROM media (unit 3)

Cores declaring `fes.computer` `1.1` with `fes.media.atapi-cd` `1.0` expose
a read-only secondary-IDE ATAPI CD-ROM unit (`unit 3`, capability bit `25`)
for `.iso` and `.cue` disc images (with `.bin`, `.iso` or `.wav` files) from 2048 B to 900 MiB (`943,718,400` B):

```text
hostclient / fogcast CLI (core-cd-install builds canonical FESCD01 streams from a .cue and its files)
  -> internal/hostapi (POST /api/v1/core-media/cd, PUT /api/v1/library/core-entries/{game_id}/media,
       POST /api/v1/session/cd/{insert,eject})
  -> fogcast.Service -> targetclient (X-FogCast-CD-Image on launch,
       POST /v1/development/insert-media & /v1/development/eject-media for live swaps)
  -> internal/httpapi + internal/misterruntime (stages immutable .iso or FESCD01 container in diskImageRoot
       under Gate D6 Statfs free-space check: avail >= size + 16 MiB)
  -> mister-runtime (AtapiCdService worker over FES_WINDOW_GRANT_RW_NC DDR window
       [0x02000000, 0x02500000), CD-DA 44.1 kHz ring producer, + unit-3 fes_computer_mailbox Prepare/Commit/Eject)
```

An audio track of a CUE sheet may come from a `WAVE` (or `WAV`) file. `protocol.PlanCueDisc`
finds the samples in it, and the FESCD01 stream carries only those, with zeros up to the end of
the last 2352-byte sector, so kits see the same container as for a `.bin`. The file has to be PCM
(plain, or extensible with the PCM subformat), 44.1 kHz, stereo and 16 bits. `CATALOG`,
`CDTEXTFILE`, `ISRC`, `PERFORMER`, `SONGWRITER` and `TITLE` lines are skipped; `POSTGAP` is refused.

Catalog schema v31 adds the read-only `cd` role (`media_role = 'cd'`) alongside
the existing single-image `core_media` store and multi-disc `core_entry_media_set`
entries; migration from prior schemas disables foreign-key cascades around the
`core_entries` rebuild and checks `PRAGMA foreign_key_check` before commit.

Catalog schema v32 replaces the single-slot `media_role`, `media_id`, and
`media_name` columns on `core_entries` with `core_entry_media` keyed by
`(game_id, unit)` and unit-scoped `core_entry_media_set` keyed by
`(game_id, unit, position)`. Existing single-slot rows migrate once to their
explicit unit (`cd -> 3`, `floppy -> 1`, Spectrum `disk -> 1`, others `-> 0`).
`CoreEntry.Media []SlotMedia` carries all filled slots ordered by unit;
`POST /api/v1/library/core-entries` accepts `media` (or `cartridge_media_id`),
and `PUT .../media`, `PUT .../media-name`, and `PUT .../media-set` require an
explicit `unit` (`0..7`). Multi-slot launches stage every filled pc386/AT slot
(HDD unit 0, floppy A: unit 1, floppy B: unit 2, CD unit 3) into
`LibraryMachineBinding`, and deliver non-machine slots in ascending unit order.
The `pc386` runtime service runs the MMC-1 packet responder and CD-DA ring producer on an uncached RW
grant (`FES_WINDOW_GRANT_RW_NC`) fenced with ARM `dsb sy` barriers and checks
guest medium-removal locks (`PREVENT/ALLOW MEDIUM REMOVAL`) inside the serialized
worker (after quiescing any active CD-DA stream) before altering mailbox media state.
`.iso` images and canonical `FESCD01` containers built from single- or multi-file
`.cue`/`.bin` sheets are admitted uniformly across CLI import, catalog validation,
launch staging, and live disc swaps.

### PC386 MPU-401 General MIDI synthesizer

`pc386` cores declaring `fes.pc386.machine` `1.0` pair the MPU-401 hardware
transport with a software General MIDI synthesizer (`TsfMpu401Sink`, backed by
vendored MIT-licensed TinySoundFont) inside `mister-runtime`:

```text
tenfoot Settings ("PC MIDI synth", persisted as pc_midi_synth in tenfoot.json, default On)
  -> hostclient / internal/hostapi (GET/PUT /api/v1/settings/midi, serialized async updates)
  -> fogcast.Service ([midi] soundfont, enabled=true default in fogcast.toml; mtime+size+SHA-256 cache)
  -> targetclient (X-FogCast-Midi-Enabled, X-FogCast-SoundFont headers on launch;
       POST /v1/library/soundfonts/probe & /v1/library/soundfonts)
  -> internal/httpapi + internal/misterruntime (stages RIFF/sfbk <sha256>.sf2 into /media/fat/fogcast/soundfonts,
       bound from FESDATA3 ext4 p3 via appliancedata.DefaultBindNames; LRU cap of 4 host-staged digests,
       never evicting default.sf2 or user-placed .sf2 files)
  -> mister-runtime (load_library_core optional "midi" object -> PreparePc386Midi validates/loads explicit
       SoundFont during admission before core replacement -> TsfMpu401Sink renders 48 kHz stereo -3 dB PCM,
       32-voice cap, ch 10 drum bank 128, GM/GS/XG SysEx resets)
```

No SoundFont binary is committed to the repository or OS rootfs image. When
`[midi]` `soundfont` is empty and MIDI is enabled, FogCast stages the
bundled/catalog free `TimGM6mb.sf2` SoundFont (`GPL-2.0-only`, Debian main,
`kind = "soundfont"` under ADR 0014) before launch using `bundledSoundFontFor(coreID)`,
which matches the launching core's `CoreID` first and falls back to the sole bundled SoundFont
when only one is bundled (a catalog SoundFont overrides a bundled copy). If the host has no bundled/catalog
SoundFont, `mister-runtime` falls back to auto-discovering
`/media/fat/fogcast/soundfonts/default.sf2` (or the first lexicographical
`*.sf2`); if no SoundFont is present or an auto-discovered file fails to parse,
it logs the error and falls back silently to a no-audio sink. An explicitly
configured `[midi].soundfont` overrides bundled/catalog objects and fails closed
during `PreparePc386Midi` admission before quiescing or reprogramming any
running core. Hardware validation status:
unit-tested across `libmister-runtime` and FogCast; exact-head DE10/DE25
software HIL runs on top of the PR #692 MPU-401 `.fcore` packages (and
`DefaultBindNames` `"soundfonts"` takes effect in the next rootfs image build).

### DE25 PC386 paravirtualized Ethernet frame ring

DE25 `fes.pc386` packages declaring optional `fes.fabric.pc386-net` `1.0` expose
a paravirtualized Ethernet frame ring (`0x300`–`0x30F`, IRQ 10, HPS DDR window
`0x025A0000`–`0x025BFFFF`, 16-slot TX/RX rings, paired with the Crynwr DOS
packet driver `FESPKT.COM`):

```text
hostclient / internal/hostapi (GET/PUT /api/v1/settings/net)
  -> fogcast.Service ([net] mode/remote/listen_port/mac in fogcast.toml)
  -> LibraryMachineBinding.Net -> X-FogCast-Net-* launch headers
  -> misterruntime (gated on protocol.DeclaresPc386Net)
  -> mister-runtime Pc386NetService (off | nat | ipx_client | ipx_server | udp_l2)
```

Supported modes:
- `off`: NIC disabled (`0x300` reads `0xFF`, zero DDR writes).
- `nat`: User-mode Ethernet/ARP/DHCP (`10.0.2.15/24`, router `10.0.2.2`, DNS
  `10.0.2.3` forwarded to `/etc/resolv.conf` or `1.1.1.1`), local ICMP echo on
  `10.0.2.2`/`10.0.2.3` (plus unprivileged `SOCK_DGRAM` `IPPROTO_ICMP` with
  graceful fallback), and non-blocking UDP/TCP NAT flows.
- `ipx_client`: Wire-compatible DOSBox `IPXNET` UDP client translating Ethernet
  II (`0x8137`), raw Novell 802.3, and 802.2 LLC IPX frames with automatic MAC ↔
  assigned node rewriting.
- `ipx_server`: Wire-compatible DOSBox `IPXNET` UDP hub serving up to 16 remote
  peers plus the local guest simultaneously.
- `udp_l2`: Raw Ethernet frames tunneled directly over UDP between two peers.
### PC386 COM1 serial bridge, virtual Hayes modem, and TCP null-modem

DE25 `fes.pc386` packages declaring the optional `fes.fabric.pc386-serial` `1.0`
interface bridge COM1 (`0x3F8`, NS16550A) through a 64 KiB persistent DDR window
(`0x02580000..0x0258FFFF`, magic `"SER1"`) to `mister-runtime`:

```text
fogcast.toml ([serial] mode, remote, listen_port, turbo_baud; default mode="off")
  -> internal/hostapi (GET/PUT /api/v1/settings/serial; next-launch semantics)
  -> hostclient / fogcast.Service (validates mode, host:port, and listen port)
  -> internal/misterruntime (rejects active serial modes if package lacks fes.fabric.pc386-serial)
  -> mister-runtime (load_library_core optional "serial" object -> PreparePc386Serial
       -> Pc386SerialService worker + Pc386SerialWindow + HayesModem)
```

Supported modes are `off` (bridge inactive, zero window writes), `modem` (virtual
Hayes AT modem with `ATDT`/`ATDP`/`ATDI`, `ATA`, `ATH`, `ATO`, `ATZ`, `S0`/`S12`,
guard-time `+++` escape, incomplete-escape flush, and optional incoming TCP
listener with pending-call disconnect handling), `tcp_client` (raw TCP null-modem
client with reconnect backoff), and `tcp_listen` (raw TCP null-modem listener).
Configuration changes persist in `[serial]` and take effect on the next core
launch. Non-numeric hostnames resolve asynchronously off the service mutex so
`Stop()` and core replacement cannot block on DNS. Validation status: host unit
and ASan/UBSan tests pass across FogCast and `libmister-runtime`, and DE25
`core+sw` smoke HIL passed on `724dd0565`; live COM1 `COM1TEST.COM` end-to-end
modem/TCP hardware acceptance remains pending.
