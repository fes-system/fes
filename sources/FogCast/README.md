# FogCast

Development lives only in the [FES repository](https://github.com/fes-system/fes),
under `sources/FogCast/`. The former standalone repository is archived.
Use a FES worktree and open PRs against FES; do not clone or update the old repository.

FogCast is a host application and MiSTer target agent for browsing and
launching a large multi-system game library. The host owns the UI, catalog,
and content selection; the MiSTer is a small, directly controlled target.

## What works now

- Experimental DE25 format5 library packages keep the sealed base and default
  or selected partial persona separate. Existing expansion import, saved
  next-launch selection and composed loading bind the exact package and persona;
  changing a running selection requires Stop. Firmware stays sealed in the base.
  The physical programming profile remains unavailable pending its bounded
  backend, package production and hardware qualification. These host paths have
  software tests, not physical partial-reconfiguration acceptance.

- DE25 format6 packages support `[cpu]` slot declarations and an optional
  3-member `appcore.elf` (`sources/FogCast/appcore`, `corepackage`) carrying
  position-independent AArch64 `ET_DYN` app-core routines validated before
  staging and executed inside an `EL0t` Stage-1 sandbox (bare-metal FesOS) or
  an isolated `mister-runtime --appcore-host` `seccomp-bpf` worker (DE25 Linux),
  including opt-in strict-`W^X` dual-alias dynarec (`jit_bytes` /
  `jit_exec_slots` with teardown zeroing and `IC IALLUIS`) and custom `perf1`
  scanout presenters (`scanout_role = "presenter"`) with unspoofable front-slot
  write revocation, host-composited `OverlayView` rendering, and
  `source=raw|display` frame capture isolation, and Tier B L3-coherent
  FPGA↔CPU arenas (`fes.fabric.de25-coherent-arena` 1.0, SMMU StreamID `14`,
  LWH2F `0x10800`, `256 KiB..2 MiB` power-of-two naturally aligned Normal-WB
  ISH memory with `fes_coherent_arm_monitor32`/`fes_coherent_wait_change32`
  `LDAXR`+`WFE` doorbell helpers).

- A kit can index ZX81 cassettes from a configured read-only FogCast source.
  Titles are saved in its own library; first Play verifies and caches the
  cassette, and later plays work with the source offline. The exact sealed
  package must already be installed and firmware is selected on the kit.
  The local API can inspect and explicitly remove unused remote-only cached
  cassettes while retaining selected and locally imported media.
  See [remote library sources](docs/ARCHITECTURE.md#remote-library-sources).
- Tenfoot's existing model and renderer can run through an injected platform
  loop, without SDL or Linux display/input devices. The experimental
  [embedded base](../../platform/embedded/README.md) uses this boundary for
  Linux-free execution. Native backends keep their existing behavior; this
  does not make the embedded target a complete FogCast host or FPGA runtime.
  The shared core-package reader also retains format-3/4 ROM sources and linked
  bytes and selected CPU/video part archives in RAM with content-bound activation
  receipts for the embedded model;
  physical runtime admission remains separate.

- **Settings → BIOS & media drives** (on a computer) remembers USB volumes and SMB shares on
  either the kit/launcher device or the FogCast host, with separate BIOS and
  media folders. Saved drives appear in BIOS, core setup and live-media
  pickers and reconnect when opened. Tenfoot Settings manages drives, and
  **From host drive** imports their files in FPGA library setup. See
  [BIOS and media drives](docs/ARCHITECTURE.md#bios-and-media-drives). USB
  discovery and mounting require Linux; non-Linux Tenfoot builds can still use
  SMB shares.

- Household video preference selects **Direct** or **Scanlines** for the next
  library launch. Tenfoot Settings (via the library settings API) saves the preference; **Manage FPGA library** (Tenfoot Settings → Systems)
  imports video parts and shows the resolved choice for the exact package.
  `fogcast video-part-install direct|scanlines PATH` snapshots a
  `fes.fabric.video.raster-rgb888` `.fexp` and posts it to that same host
  import; the host composes the archive against the installed sealed shell
  before storage.
  A missing Scanlines part falls back to a matching Direct part, then to the
  shell's built-in Direct. An installed selected part that fails admission
  requires repair. Only the Atari ST has video parts: its shell links one video
  part with an optional CPU expansion, retaining the shell identity and fixed
  720p output. The target independently links the selected bytes. See
  [library video preferences](docs/ARCHITECTURE.md#library-video-preferences).

- Tenfoot ships the GAMES / SYSTEMS **Home**, **Game info** and the
  **system view** (`example.core`) for navigation, plus internal **System
  setup** and **Sinclair setup** templates. The old demo rooms, the separate
  C64 wrapper and the old Systems, Console and Arcade rooms are removed; every
  machine on SYSTEMS, including a core with no catalog presentation, opens the
  system view. Machine names are plain model names. New setups default to
  those names; package versions/hashes and generated HIL labels do not become
  headings. Custom game/setup names and exact launch/media identities are
  preserved.

  Home includes the ZX81 and Spectrum families, Atari ST, Commodore 64, PC/XT
  and PC 386; first-run setup lists whatever machines the kit has installed.
  Both PCs use the shared system workbench for installed packages and saved
  disk selections. A writable PC/XT title
  starts from its own 360 KiB disk or, without one, the FreeDOS boot disk the
  host bundles; a format-2 package carries its BIOS in the bitstream, and the
  DE25 format-3 package is a firmware upload that sends the start disk
  alongside the firmware ROM. PC 386 has quality tier 1
  on DE10 with documented gameplay timing exceptions; launcher visibility
  does not change its release scope or establish acceptance on other boards.
  An installed core is listed even when it is held back; **Show all cores**
  adds the other held-back families. Release-plan classifications
  stay separate from launcher visibility.

- The shared **System setup** groups related
  models into one family; the installed cores of a family share a **Variant**
  selector. The ZX81, Spectrum and C64 are one core each, and their **Model** setting
  picks the machine for each title. **Next system**
  changes families; title editions remain a separate choice. It chooses
  installed package versions and sealed ROMs, saves declared media for the next
  start, and imports/selects expansion cards using the package's real sockets.
  Installed-package setup needs no published catalogue. On a PC
  launcher, **Settings → Systems** and **Browse published systems** also install
  and set up published packages; an FES installs its cores from
  **Settings → Updates → Get More** instead.
  Gamepad, keyboard and pointer use the existing file picker and on-screen
  keyboard; BIOS replacement is explicit. ZX81 keeps its specialist expansion
  shelf and starter cassettes. Live media controls follow the active package's
  capabilities and preserve the running session. These software paths do not
  establish hardware acceptance. See [system workbenches](../../docs/hardware-rooms.md)
  and [guided core setup](docs/core-package-library.md#tenfoot-guided-core-setup).

- Library `fes.computer` 1.0 and 1.1 packages (`fes.apple2`, `fes.c64`,
  `fes.spectrum` and `fes.atari-st`) launch as ordinary `fpga_native` sessions. A format-3
  package links its selected `firmware` ROM at download. An Apple II shell
  with optional `fes.expansion.apple2-bus` selects one card per physical slot;
  a Commodore 64 shell with optional `fes.expansion.c64-bus` selects socket 1
  (ROM) and socket 2 (I/O); a ZX Spectrum 48K shell with optional
  `fes.expansion.spectrum-bus` selects one card per edge socket. Atari ST
  uses optional `fes.expansion.atari-st-bus` with one card in socket 1. Selection is
  `GET`/`PUT /api/v1/library/core-entries/{game_id}/expansions[/{slot}]`;
  launch links the ROM and cards on the host, the target relinks them
  independently and calls the runtime's multi-slot load. See
  [Apple II slot cards](docs/core-package-library.md#apple-ii-slot-cards).
  Writable ST and C64 library disks are restored on unit 0 before
  CPU release. Other removable media is inserted after Start.
  Apple II uses exact 143,360-byte `.dsk`/`.do` images. Commodore 64 uses
  exact 174,848-byte `.d64` images. C64 packages advertising the two
  [media extensions](docs/core-package-library.md#writable-c64-disks-and-cassettes)
  can save a disk and play a C64 `.tap` on unit 1.
  Atari ST uses raw `.st` disks (legacy 737,280 bytes;
  packages requiring `fes.media.atari-st-floppy-geometry` also admit
  80..82 tracks, 1..2 heads and 9..10 sectors of 512 bytes, and from a games
  folder the `.ipf` of an original disk, copy-protected where the package has
  `fes.media.atari-st-floppy-tracks`), and
  the ZX Spectrum models take a `.tzx`, `.tap`, `.pzx` or `.csw` tape of up to
  32 MiB, which the host converts to the unit's PZX stream.
  `POST /api/v1/session/live-media` swaps or ejects that unit while the
  machine runs. Apple II, Commodore 64 and Atari ST use `fogcast change-disk` and
  `fogcast eject-disk`. The ZX Spectrum models use `fogcast change-cassette` and
  `fogcast eject-cassette`; the +3 and Pentagon also take a `.dsk` or a
  `.trd`/`.scl` disk through `fogcast change-disk`, which the host converts
  for their drive (`eject-disk` does not eject it). A stored media ID follows
  the active unit's size. See
  [removable disks](docs/ARCHITECTURE.md#removable-disks-fescomputer-media-units).
  Its keyboard is `fes.keyboard.hid`:
  tenfoot and the kit forward physical keys as USB HID usages through
  `set_keyboard_hid`, including Esc and Backspace; controllers use
  `set_controller` ports 0/1. See
  [keyboard HID](docs/ARCHITECTURE.md#keyboard-hid-for-home-computers).
  Atari ST media and socket paths have host tests; hardware acceptance is pending.

- Described `fes.application` packages may negotiate `fes.gamepad.ports` 1.0
  for two independent digital controllers and optional `fes.keypad.ports` 1.0
  for two twelve-key keypads. The existing session input event accepts
  zero-based `Player` (default 0). On the kit, tenfoot gives the first two
  pads it opens ports 1 and 2, releases only an unplugged pad, and keeps the
  surviving pad's port. Stop releases both. These interfaces use full snapshots
  bound to the active package generation through the native runtime; legacy
  single-pad cores retain their existing uinput path. See
  [shared controller ports](docs/ARCHITECTURE.md#shared-controller-ports).

- [Dreamcast GDI and GD-ROM CHD](docs/core-package-library.md#dreamcast-gdi) on DE25-Nano
  uses the package library, private firmware, CPU HDMI and a read-only disc.
  A standalone entry boots the BIOS with an empty drive.

- [Installed FPGA core packages](docs/core-package-library.md) with explicit
  version and immutable media selection in the normal library, with multiple
  titles per core. Tenfoot's **Manage FPGA library** view (Settings → Systems) and the CLI import packages
  and media, create titles, and explicitly change their selections through
  the same host API. Package/media changes need no rebuild or host restart. Import and
  selection do not replace a running core. Library media imports stream into
  bounded storage up to the host's 256 MiB streaming policy
  (`protocol.MaxStreamContentBytes`; allocating in-RAM helpers and the
  `fes.simple-computer` core media-stream ABI contract stay at 32 MiB); package
  capability queries
  report the separately enforced declared core limit: 16 KiB for legacy blob
  1.0, or a safe 32 KiB guarantee for required `fes.media.blob-stream` 1.0
  alongside required blob 1.0. The `mister-megadrive-v1` profile allows up to
  4 MiB. Stream launch caps each upload at the smaller of that profile limit
  and the runtime's observed endpoint maximum, and binds it to the package
  generation. Importing a larger asset
  does not make it runnable; these software paths do not establish SMS hardware
  or mapper compatibility.
  Library FES Pong packages with the
  persistence interfaces retain paddle speed and best rally on the target;
  [settings/progress APIs and CLI](docs/core-package-library.md#persistent-settings-and-progress)
  expose durable data. Library FES ZX81 is a volatile `fes.computer` 1.0
  entry (`fes.keyboard.hid`, `fes.media.zx81-tape`). A selected `.p` uses the
  role that package declares: `cassette` on the tape unit, inserted into unit 0
  after Start, or `blob` on an installed `fes.simple-computer` package. On a
  menu-display kit, Home, or Select/View held for a second, opens **Change media** over the running
  machine through `fes.video.session-display`. The selector inserts or ejects
  the active core's supported tape or disk format and returns directly to play.
  The emulator picture remains visible outside the picker. A setup
  saved earlier as `blob` still launches on the tape unit when the current
  package declares only cassette. `POST /api/v1/session/launch` with its
  `game_id` programs the package and attaches keyboard input. Library FES
  cores with a recognized play ABI (including ZX81 `fes.computer` 1.0) are ordinary `fpga_native` play sessions, not
  Diagnostic `fpga_development`. That development label is the no-ABI
  fallback and the explicit LoadDevelopmentRBF path. Development package
  loads remain volatile.

- Development media upload for an active described `fes.simple-computer` package
  with `fes.media.blob`: `fogcast --api http://127.0.0.1:8797 core-media PATH`
  sends 1..16384 raw bytes through that running host's existing session and kit
  lease. See [development media](docs/ARCHITECTURE.md#development-media-upload)
  for admission, identity binding and failure handling. This is a development
  operation; Coleco hardware acceptance is separate. A ZX81 upload resets
  execution, so wait for the BASIC prompt before entering `LOAD`.


- Thousands of catalogued games across the systems in
  `systems/table.go`.
- Real FPGA game launches on the designated MiSTer Pi.
- Target `GET /v1/health` reports sealed `artifacts` from the installed
  `build-inputs` record (and appliance boot ticket when present). Host
  `GET /api/v1/health` includes `host` OS/arch/version identity and forwards
  those target artifacts as provenance. Connection compatibility uses the
  advertised target API contract (`v1`), not Git revision equality. Missing or
  unsupported API versions refuse launch; package ABI, media, input and
  persistence support are checked by the corresponding operation. Different
  host, agent or runtime revisions alone do not require an image update.
- Target-side content caching, input, stop, and active-core observation.
- Native targets advertise installed legacy-core availability. The shared host
  marks unavailable legacy platforms browse-only and rejects direct launch
  requests before dispatch; described FPGA `core_package` entries stay
  launchable (including Coleco titles with `firmware_ready`) and retain their
  own compatibility checks. Raw Coleco library carts remain browse-only. Missing core files are also rejected by the agent
  before runtime mutation. A new valid package-library launch can recover a
  narrowly recognized retained idle launch error with one leased Stop, then
  activate once. Save failures, foreign ownership and reboot-required states
  remain explicit recovery failures; launches are never silently replayed.
  Kit footer text wraps recovery instructions and the selected title instead
  of cutting off the action the operator needs.
- Stable target identity and local DNS-SD reconnection after reboot/address
  changes. `GET /api/v1/session` reports the host session `id` and the bound
  FPGA `target`. `POST /api/v1/session/launch` may set `target` to bind that
  session without rewriting `selected_target`. A second configured target may
  play at the same time; `GET /api/v1/sessions` lists live plays. `GET
  /api/v1/session` is the foreground session. `selected_target` is the default
  session binding, not a process identity: it can change while idle even when
  remote input or media is enabled. To prepare a target identity
  before assembling new media, the existing settings API accepts
  `PATCH /api/v1/library/settings` with `{"prepare_target":"dev"}`. An already
  running agent can bind its identity through authenticated health at the
  configured address. Tenfoot distinguishes connection state
  from game state. See [target reconnection](docs/ARCHITECTURE.md#target-identity-and-reconnection).
- Opt-in mesh placement (`[mesh] placement = true`) can claim another
  configured FPGA kit with the existing kit lease and rebind the session to
  it. Once that launch starts execution, the host releases the lease it held
  on the kit it left with `POST /v1/kit/release` (bounded at 5 seconds before
  the launch returns; never an idle Stop). A failed release is logged and does
  not undo the rebind; the grant is kept for a later explicit Stop, or ends by
  the kit's lease TTL when that kit is unreachable. See
  [placement](docs/ARCHITECTURE.md#normal-fpga-game-launch) in the architecture.
- Explicit contained development-RBF diagnostics. Recovery programs idle
  again (`recover_idle`) before any board reboot. `/sbin/reboot` runs when
  that idle program fails, and when an older runtime rejects `recover_idle`
  as an unknown operation. Stop returns a recovery error immediately when
  no reboot was started. Managed software updates wait for a released kit lease
  and restart through the base supervisor; successful releases remain installed.
  See [kit software releases](../../docs/kit-software-releases.md).
- Minimal zero-JS host API status page at `/` (Tenfoot is the sole interactive UI); optional local media previews via FFmpeg (`media.capture_device` on Linux hosts).
- Native SDL3 10-foot launcher (`cmd/fogcast-tenfoot`) with cover-grid, shelf,
  and list layouts plus scriptable [rooms](docs/rooms.md) (sandboxed Lua
  menu screens: overworld maps, single-console rooms, tag-driven
  cross-system views), that calls the same public host API, including a
  DIAGNOSTIC development-RBF path OSK (local file path, no browser picker).
  A kit-only host is `fogcast-api --headless --launcher-config`: catalog and
  session stay up without local capture or an SDL window, and kit tenfoot
  reconnects to the launcher listener. That listener can pair several kits
  (`pairings` in `launcher-host.json`), each with its own bearer; a bearer
  shared by two kits, or equal to any target's agent token, is refused at
  startup. Every paired kit browses the catalogue and launches on itself; the
  host keeps per-kit play sessions. Launcher requests are scoped to the paired
  kit; unscoped Stop, status, and input follow the active kit, then the
  selected kit. Launches without a target preserve FogCast placement selection.
  USB keyboard is first-class browse/nav (arrows/Enter/Esc/Tab; no gamepad
  required); USB mouse/pointer hover moves focus and primary click activates
  (select/launch/confirm) without a controller; on-screen hints and focus
  follow the last-used keyboard, mouse, or gamepad, a newly plugged device
  claims affinity without restart, and unplug returns to a remaining device;
  an attached play session forwards USB keyboard HID to the core/session path
  instead of the sofa graph (ZX81 still uses the matrix; native SNES/MD encode
  as gamepad buttons; Backspace stops and Esc stays in play, except in `fes.keyboard.hid`
  sessions, which receive every key as a USB HID usage); pointer browse does
  not steal that session, and a foreign or recovery-required kit lease fails closed. Mac is the primary sofa target;
  Linux uses the same Makefile target with
  system SDL3 (`pkg-config sdl3`). Draw goes through `gfx.Device`: SDL3 is
  the production backend; Software is a CGO-free rasterizer with portable Go and an optional ARM NEON alpha-fill kernel;
  FPGA records a versioned FC2D command stream and rasters through Software
  (`-gfx fpga` / `TENFOOT_GFX=fpga`; `IsStub` true until a programmed 2D
  core exists — not HDMI FPGA UI); FPGA stub remains the thin Software
  wrapper without a stream (`fpga-stub`). `fogcast-tenfoot -gfx linuxfb`
  runs the full shared app without SDL on a 32bpp Linux framebuffer,
  with native evdev keyboard and digital gamepad input. Button, hat and
  mapped stick direction edges are applied as they arrive, including when a
  press and return to centre share one poll; d-pad input reaches a running
  local core while the menu is suppressed. Automatic gamepad discovery requires
  a readable physical bus and device name; it rejects unknown and virtual
  gamepad identities. A paired Bluetooth HID or HoG pad is an evdev node on
  that bus: the base-image `fes-bluetooth` daemon lets bonded pads connect
  when their button is pressed, never calls one that is merely disconnected (it
  may be in use on another console), and serves `/run/fes-bluetooth.sock` so `fogcast-tenfoot` Settings › Bluetooth can
  open a bounded 30-second discovery/pairing window and forget paired devices
  while the adapter stays non-pairable and non-discoverable when idle. Switch 2
  Pro Controllers (`057e:2069`) are also recognized via BlueZ Nintendo
  `0x0553` `ManufacturerData`, paired over a raw L2CAP ATT (`BT_SECURITY_LOW`)
  pseudo-OOB exchange while pausing active discovery, bonded in
  `/var/lib/bluetooth/fes-switch2.json` so wake-from-sleep reconnects without
  re-entering pairing mode, and exposed to evdev as a `BUS_BLUETOOTH` `/dev/uinput`
  gamepad.
  BlueZ link keys live on the FESDATA3 ext4 partition at
  `/run/fogcast/fesdata3/bluetooth`, not on FAT. Build using
  `CGO_ENABLED=0 go build ./cmd/fogcast-tenfoot`; see the
  [Linux framebuffer guide](docs/native-tenfoot-launcher/LINUX.md#framebuffer-without-sdl).
  `fogcast-tenfoot -gfx menu-display` runs that same app and evdev input through
  the runtime menu socket (`-menu-socket`, default `/run/mister-runtime.sock`).
  The direct CPU shells cache complete draw commands and textures, skipping identical raster work while updates and input continue at 30 Hz. While a machine has the controls, its mouse and pads are read every 4 ms. Opaque sprites use row copies and bounded cached resizing; menu submissions use rendered revisions and reusable immutable buffers. Profiling flags and benchmark recipes are in [CPU rendering](docs/native-tenfoot-launcher/CPU.md). Presents are change-driven: an unchanged rendered revision that has not failed or been dropped is skipped. Callers without revisions compare framebuffer bytes. Once a
  second after a successful present, that skip still reads menu status. A new
  menu generation is submitted in full; the same generation presents nothing.
  The first frame is submitted because nothing has been queued yet. Status
  errors, scanout underflow, and present failures wait 250ms, doubling up to
  5s. An unavailable menu uses that schedule but never waits longer than the
  1s probe, so a Stop redraws within about a second. A generation mismatch
  does not start a new wait. The next present after a wait is submitted. The menu-display backend takes no kit lease and only
  talks to the runtime menu socket; the tenfoot app keeps its existing host
  session client and existing status reads (for example the kit-lease status
  read). With an active package that supports session display and removable
  media, Home, or Select held for a second, opens the live media picker on the same HDMI output.
  A host window opens the active system's workbench. An unchanged workbench
  reuses the last presented frame; its first picture is built over several
  frames to keep cold draws bounded. Supported live media replace/eject keeps
  the core generation and RAM. Packages without the required active interfaces
  retain prelaunch controls. Opening/closing is a leased host session
  operation; frame submission stays on the local runtime socket. Host tests cover the backend. This renderer is the only kit UI: the
  base-image supervisor starts it with `-config` naming `launcher.json`, from
  which tenfoot reads the kit API URL, launcher bearer, and target ID.
  Explicit `-api`, `-token`, and `-target-id` flags override matching
  environment variables, which override launcher configuration. On this
  backend tenfoot shows "Starting {title}…" and pauses presents after that
  loading frame is presented so the core owns HDMI. A frame that is refused or
  not presented is sent again; if none is taken within two seconds, the
  host-session launch is given up. A session already owning the display
  keeps presents parked; they resume after Stop.
  See
  [docs/native-tenfoot-launcher/README.md](docs/native-tenfoot-launcher/README.md).
  Optional Tenfoot menu UI sounds (`tenfoot.MenuAudioPlayer`,
  `App.SetMenuAudio`, pre-synthesized 48 kHz stereo signed 16-bit PCM blips for
  `move`, `confirm`, and `back`) are controlled by the default-off
  `menu_sounds` preference (`Settings › Display › Menu sounds`). Command-triggered
  sounds are queued under `App.mu` across both `HandleCommand` and Linux
  delegated native keyboard UI dispatch (`handleNativeKeyboardUIOnly`) and
  invoked after releasing `App.mu`. On Linux `menu-display` (`runDirectDisplay`),
  Tenfoot installs a non-blocking, latest-wins background player that forwards
  PCM bursts via `menudisplay.Client.PlayMenuAudio` (`menu_audio` protocol-2
  RPC on `/run/mister-runtime.sock`) into `libmister-runtime`. The runtime
  plays those bursts on the DE25 HDMI PR-shell `0x1030c` / `0x10308` 48 kHz
  stereo PCM FIFO (`FesGpTransport::de25_pr_bridge`, magic `0x4d41`, allowing
  idle and in-session overlay contexts without poisoning the mailbox or
  mutating `status_.error`); DE10 `fes-menu` / `FesGpTransport::de10_gp`
  playback remains unsupported until the DE10 PCM FIFO lands (#211).
- A reproducible target image toolchain with a development image containing
  SSH and curl.
- A separate reproducible `native-dev` image that packages the native runtime,
  native agent backend, one locked idle RBF and a selected set of validated
  format-2, format-3, or format-4 packages (`fes.menu`, `fes.pong`,
  `fes.zx81`, `fes.spectrum`, and
  `fes.ramtest`, `fes.atari-st`) through the closed package selection described
  in [the development guide](docs/DEVELOPMENT.md). The earlier Mega Drive image lane
  is retired; its dated hardware record is the
  [native Mega Drive baseline](docs/hardware/native-megadrive-baseline.md).

The native FES appliance also has a release/update client and a fixed bootstrap
with watchdog-bounded trial boots. These require FES bootstrap media; ordinary
direct-root images do not expose the update API. A card with leftover capacity
already formatted as `FESDATA3` bind-mounts cache, saves, core-data,
launcher-cache, evidence and disk-images from that partition at agent startup
unless `GET /v1/update` shows trial, pending, or corrupt. Releases stay on the
1 GiB
FAT. Confirmation promotes a trial to known-good, atomically publishes that
image's sealed idle core to FAT `/idle.rbf`, and only then lets the watchdog
disarm. A non-trial boot, including factory fallback, republishes the running
image's splash when FAT does not already match. The assembler still ships the
fixed 1 GiB image; expanding leftover card capacity is an explicit live-card
mutation (`fes-kit-data expand`, Tenfoot Settings → Storage → Data partition via
`POST /api/v1/library/storage/expand`, or on bare-metal DE25 FesOS
`POST /v1/storage/data-partition/expand` and `POST /api/v1/library/storage/expand`)
gated on the update gate. At boot it runs only once, to create the partition on
a new card that has no `agent.toml` yet (`fes-kit-data provision`). Build the operator
client with `make build-fes-update`, then use `bin/fes-update --action status`
with the existing private host configuration. See [appliance updates](docs/appliance-updates.md).
Hardware acceptance of this new boot path is tracked separately from game tests.

The normal FPGA launch path is:

1. Tenfoot or the CLI (`fogcast launch`) sends a game ID to `POST /api/v1/session/launch`.
2. The host resolves an installed described FES package and its library context.
3. The target agent coordinates transfer and the active session.
4. libmister-runtime validates and programs the package through local protocol 2.
5. Stop captures declared persistent data and restores the locked idle artifact.

## Opt-in pc386 LAN recording

On the host process, set `FOGCAST_RECORDING_DIR` to an absolute output
directory and `FOGCAST_RECORDING_ENCODER` to the absolute path of FES's
`scripts/pc386_native_capture.py`. The host needs Python 3 and FFmpeg. Use
the kit software bundle that includes the native capture reader and a
DE10 pc386 or DE25 `486sx`, `486dx`, or `fes.pcp5` package that declares the
optional `fes.capture.pc386-native` 1.0 interface. The runtime must report it
active (reporting the model-specific capture source clock on DE25). Other
programming profiles do not offer this mode. Start the game through FogCast normally,
then run these commands against that host while the game stays active.

```sh
fogcast recording start
fogcast recording status
fogcast recording stop CAPTURE_ID
fogcast recording status CAPTURE_ID
```

Start reports the capture ID to pass to Stop. Stop stops the **recording**,
not the game or HDMI output. Status reports when encoding has finished and
gives the MKV filename, or reports why no file was published. The pilot is
limited to 320×400 native VGA at 70.0863 Hz with 48 kHz mono PCM over the
private kit LAN. It writes the raw stream at about 36 MB/s while capturing,
with a 30-minute cap. The host checks a complete strict capture before
publishing any file.

## Source boundaries

FogCast keeps its host applications and target agent in one Go module, with
the ownership visible in the source tree. The ten-foot sofa app is under
`ui/tenfoot` and it is also the kit UI. Shared drawing, input, theme, and
library helpers live under `ui/shared`, `ui/gfx`, `ui/controller`,
`ui/inputmap`, `ui/localfeed`, `ui/menudisplay` and `ui/theme`;
`ui/launcherconfig` reads the kit's `launcher.json`. Host catalog/config/library and
host-owned input bridges live in `host` and `internal/hostapi`;
`targetclient` owns host-to-target HTTP/cache/core/development transport,
endpoint reconciliation, and kit leases; target-side HTTP/cache coordination
lives in `internal/agent`; and local MiSTer integration lives in
`internal/mister`. The UI consumes host and target-client contracts but does
not own target handlers, runtime lifecycle, image assembly, or FPGA builds. The
FES parent selects this component revision and owns image integration and
release evidence.

## Target diagnostic evidence

The target agent keeps a bounded, in-memory diagnostic ring in the same process
that owns `/v1/kit/*`; it does not add a second daemon or a second ownership
control plane. An authenticated read of
`GET http://mister.lan:8182/v1/kit/debug/events?limit=10000` returns
`{"events":[...]}` using the event shape `{ts_utc, mono_ms, flight_id?,
lease_gen?, run_id?, layer, kind, severity, detail}`. `flight_id`, when present,
is the canonical host UUID v4 from #205; lease generations and run IDs remain
opaque join strings. The ring includes lease lifecycle events and the target/runtime
hooks that can be observed locally (FIFO dispatch, descriptor open,
runtime transitions and ownership/program/recovery fences). The native
adapter also drains `/run/mister-runtime.events.json` from mister-runtime into
the same ring when that dump is present. Unavailable runtime or `fpga_manager`
observations are left absent rather than fabricated.

Before an intentional reboot, while holding the current kit lease, persist the
window with the authenticated target-agent call:

```sh
curl -H "Authorization: Bearer $KIT_TOKEN" \
  -H 'X-FogCast-Kit-Lease: <lease-token>' \
  -H 'Content-Type: application/json' \
  -d '{"run_id":"<run-id>","lease_gen":"<current-generation>","flight_id":"<host-flight-id-if-present>"}' \
  http://mister.lan:8182/v1/kit/debug/snapshot-before-reboot
```

The response points at a durable `/media/fat/fogcast/evidence/` directory with
`evidence_class: "diagnostic"`, the ring window, and bounded copies/metadata
for the journal, owner, `/tmp/CORENAME`, `fpga_manager`, and FAT-note paths.
Only after that snapshot should the existing leased development-reboot path be
called. The snapshot request requires the current opaque `lease_gen` and never
claims or mutates the kit by itself.

The fog-flight page polls the authenticated kit dump beside its
existing `/v1/health`, `/v1/kit/lease`, and `/v1/status` polls, render the
events by `layer`/`severity`, and join to host session events only when a
`flight_id` is actually present. It should preserve `run_id` and `lease_gen`
as opaque join fields, label vault results diagnostic, and continue to use the
host events endpoint at `:8787` when available; launcher `:8789` is not a
target-event join source. Tenfoot stamps launch, stop,
focus, and nav with client wall + monotonic clocks. Host session events repeat
those client clocks next to host `ts_utc`/`mono_ms`; focus/nav, a rejected
launcher action, and a home-room fallback also land on
`GET /api/v1/debug/ui-events`. fog-flight builds a per-flight latency
waterfall from client → host → target when both ends are present and leaves
missing layers labelled missing.

## On-kit launcher

The kit UI is `fogcast-tenfoot -gfx menu-display`, started by the base-image
supervisor. It uses an explicitly paired host listener and the existing
session/input ownership path through the supervised local host. Select + Start held for one
second requests Stop. Each kit pad applies the profile `tenfoot.json` saves
under its GUID (`ui/inputmap`: the `swap-ab` preset, single-control bindings,
and step-by-step `mapping` configured through **Settings › Controllers** or the
first-run Controllers step). On the Linux kit, evdev gamepads allocate the two
local controller ports (`P1..P2`, leaving additional pads menu-only; **Settings
› Controllers › Player** chooses which pad is which and is remembered) and
synchronize kernel sysfs player LEDs (`:player-1..5`, `:rgb:indicator`,
`:red/:green/:blue`, and `xpad<N>`) with their assigned port (off when
unassigned) across attach, detach, and yielding-fixture handoffs; desktop SDL3
launches assign `P1..P4` slots, set SDL player index and LED color, publish
controller family glyphs and live button highlights into **Settings ›
Controllers** (with step-by-step raw learning hidden because `SDL_Gamepad` uses
SDL mappings), and reload saved `tenfoot.json` profiles once held buttons are
released. Pads with no dedicated Guide button (such as the wired `081f:e401`
fixture) default the per-pad **Settings** option in **Settings › Controllers** to
`Select+Start` in menus (reflected in footer prompts as `SELECT+START settings`)
while reserving `Select+Start` for Stop during active play; players can toggle
that shortcut back to `Guide`-only per pad in `tenfoot.json`. Hardware-verified
pads display a `Tested` badge
from `ui/controller/tested.go` (currently the wired `081f:e401` USB pad pending
#1348), while other GameControllerDB and mapped pads work without the badge.
The bundle's `bin/fogcast-kit` is `cmd/fogcast-api` built under
the kit's name: `fogcast-kit host` is the kit's FogCast host, and
`--print-kit-ui` still answers `tenfoot` for bases whose supervisor probes it.
See [kit launcher](docs/kit-launcher.md). Exact image and hardware evidence
belong to FES.

## FPGA packages and diagnostics

FPGA products require installed described FES packages. Bare Pong, SNES, NES
and Mega Drive game records no longer launch raw cores. Existing library rows,
ROM caches and saves remain on disk. Non-FPGA host execution remains available.

`POST /api/v1/session/development-rbf` is an explicit contained hardware
diagnostic. It stages a bounded upload in `/tmp/fogcast-development/core.rbf`
and programs it once through runtime protocol 2. It has no package ABI or
media/video/input guarantee. Stop restores the locked idle artifact; actual
recovery failure requires a separately requested reboot. Raw uploads remain
volatile and are not image products.

Format-2 `.fcore` development packages use
`POST /api/v1/session/development-core` with a bounded
`application/octet-stream` body. FogCast negotiates runtime protocol 2,
validates package compatibility before mutation, and reports the active package
identity, ABI, build ID, interfaces, capability flags, and generation in the
session response. Input is enabled only when the active verified package
provides `fes.gamepad`; raw development RBF input stays disabled. The command
line provides `fogcast core-inspect PATH` for local inspection without a kit
connection and `fogcast core-load PATH` for a mutation owned by the running
host session. Ordinary `fogcast launch`, `status`, and `stop` use the same
persistent `/api/v1/session/*` API and origin precedence; they no longer open a
short-lived service or emit the old `{status,content}` launch envelope.
`core-load` calls the host API selected by `--api`, then
`FOGCAST_API`, then `http://127.0.0.1:8787`; it does not open an independent
target service. The archive inspection and upload use the same bounded byte
snapshot. Success requires the returned package ID, ABI, build ID, positive
generation, and required active interfaces to match that inspected package.
There is no browser file picker. Tenfoot types or pastes a local path with
the gamepad OSK and POSTs the file bytes.

A sealed manifest may carry one optional `[source]` table (ADR 0011): the
package's SPDX `license`, its source `repository` and `revision`, an optional
`upstream_repository`/`upstream_revision` pair, and a plain-text `notice` of
at most 16 KiB once JSON-escaped (copyright lines per licence). The reader admits only those
keys, validates them like the other manifest fields, and copies them into the
inspection; being manifest bytes, they are part of the package identity.
Licence texts themselves ship with the kit software, keyed by SPDX id.

## Repository boundaries

These are modules in the FES repository. The product route builds each core
with its registered producer: Quartus Lite 17.0.2 for the ZX81
(`fes.zx81`) and PC/XT, HIP/nextpnr
for the other cores. Other Quartus recipes remain explicit oracle checks, and
the ZX81's nextpnr build is advisory.

| Module | Owns |
| --- | --- |
| FES | Component selection, compatibility, orchestration, image assembly (`image/`), and integration evidence |
| FogCast | UI, game library, host services, and the network-facing target agent |
| libmister-runtime | FPGA programming, physical lifecycle, media and input delivery, and hardware recovery |
| misteross | FPGA source builds, RBF provenance, simulations, and compiler recipes |
| mister-packages | Shared board, protocol, and source definitions, and their schema and emitter |
| `Main_MiSTer` | Comparison reference; not a production dependency |

Native image assembly lives in the FES `image/` recipe. FogCast keeps the
agent, kit, package selector and native-runtime lock as inputs. Git
history is the archive for superseded experiments.

The `native-dev` image installs only the sealed FES core packages selected by
the FES profile; [core status](../../docs/core-status.md) records which packages
have exact-artifact kit acceptance. Its MiSTer-compatible development-RBF path
is hardware-tested for the narrow load/Stop lifecycle. The earlier Mega Drive
image slice and its one-player hardware results are dated evidence for a
retired lane ([baseline](docs/hardware/native-megadrive-baseline.md)), not a
current image capability.

## Build and test

The independent `appliance/` Go module owns release manifests and image storage.
The root module uses its local source through `go.mod`; no extra checkout is
required. Use `make test` and `make vet` to check both modules. Direct root
`go test ./...` excludes the nested module; check it with
`(cd appliance && go test -race -timeout 30m ./...)` when running Go commands manually
(the explicit per-package limit matches CI; see #482).

```sh
make build
make test
make vet
git diff --check
```

For the target image, fixture details, deployment, and live launch checks,
read [docs/DEVELOPMENT.md](docs/DEVELOPMENT.md). The current process
boundaries and source entry points are in
[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).
Coleco BIOS and cartridge selection is documented in
[the core package library](docs/core-package-library.md), alongside ZX81/Coleco
expansions, Apple II slot cards and the Apple II removable disk.

The [Sinclair ZX81 workbench](../../docs/hardware-rooms.md) adds local installed-package
setup for the ZX81 (which runs as a ZX80, TS1000 or TS1500 by its Model setting), compatible expansion import with progress labels, and cassettes selected
before Start. Its three starter programs retain their source and licences in
[`zx81tapes`](zx81tapes/README.md). The kit's single HDMI menu
uses MENU while idle. A display-capable ZX81 shell also offers visible live
replace/eject on that HDMI output; older packages keep prelaunch selection.
CPU execution and RAM continue while those controls are open.

Native image assembly lives in the FES `image/` recipe. FogCast supplies the
agent, kit launcher, package selector (`cmd/target-image-lock`) while FES owns external-artifact policy in
`image/build/native-inputs.toml`. FES alone
selects the runtime source revision and generates its assembly lock. The legacy
smoke runner requires that concrete lock via `NATIVE_RUNTIME_INPUT_LOCK`.
`TARGET_IMAGE_LOCK_BIN` remains an
explicit verifier override.

The Atari ST interaction path supports relative mouse from SDL
and local evdev, with per-source button merging and no motion replay.
Writable disks use explicit library bindings and runtime-owned complete-image
saves. Format-3 Play can select firmware, an ST Direct/Scanlines video archive
and the optional slot-1 CPU expansion together; every part binds the exact
shell package. These extensions do not add Atari ST to the factory image.

### Independent room updates

First-party room directories use their public `example.*` identities directly.
The existing `fogcast-tenfoot room-install PACK_DIRECTORY` command installs Lua,
metadata and artwork under the same identity as the built-in room. Reopen Rooms
and select it to trial the update in the running launcher, without rebuilding
Go or restarting the agent. `room-rollback example.home` restores the
previous selection; a first-install rollback reveals the built-in default.
See [room delivery](docs/rooms.md#installing-and-opening-rooms). The binary's
embedded snapshots remain offline recovery defaults, rather than a required
route for delivering ordinary room updates.

Portable room files use the same installer and rollback path:
`fogcast-tenfoot room-export --output home.room.zip PACK_DIRECTORY`, then
`fogcast-tenfoot room-install home.room.zip` on the launcher's machine. Export
validates before publishing; import checks the bounded archive privately before
changing the selected snapshot. No source checkout is needed to install it.
See [room installation](docs/rooms.md#installing-and-opening-rooms).

Tenfoot synchronizes held-direction repeat state between frame-loop input and
asynchronous session-display handoffs. A failed surround transition can clear
pending repeats without racing the frame tick; repeat delay and cadence are
unchanged. The input helper releases its lock before command dispatch.

### PC386 MPU-401 General MIDI

`pc386` launches support General MIDI synthesis via TinySoundFont using `.sf2`
SoundFonts stored on the `FESDATA3` data partition
(`/media/fat/fogcast/soundfonts`, bound via `appliancedata.DefaultBindNames`).
When `[midi].soundfont` is empty, FogCast stages the bundled/catalog free
`TimGM6mb.sf2` SoundFont (`GPL-2.0-only`, Debian main) automatically before
launch. Configure `[midi]` (`soundfont`, `enabled`, default `true`) in
`fogcast.toml` to override with a user-supplied `.sf2`, or toggle
**PC MIDI synth** in tenfoot Settings (`GET`/`PUT /api/v1/settings/midi`).
See [PC386 MPU-401 General MIDI synthesizer](docs/ARCHITECTURE.md#pc386-mpu-401-general-midi-synthesizer)
for staging, auto-discovery (`default.sf2`), silent fallback, and admission
behavior. This software path is unit-tested; exact-head DE10/DE25 HIL tracks
separately from the merged PR #692 MPU-401 hardware.
