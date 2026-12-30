# Native contained-fabric orchestrator (`nativefabric/`)

`nativefabric` is the EL1 Go orchestrator for the DE25-Nano bare-metal stack.
It sits between `FogCast/ui/tenfoot` and the hardware/EL3 layers, coordinating
package retention, SD containment, SDM FPGA configuration, bridge/master drain,
paired MENU ↔ core sessions, FAT32 catalog installation, and session-bound USB
input.

For the full system boot chain and launch/return sequence, see
[../../ARCHITECTURE.md](../../ARCHITECTURE.md). For SD launcher build steps,
see [../../nano/launcher.md](../../nano/launcher.md).

## Native cartridge launch

A format-6 `fes.core` launch may include a unit-0 cartridge. Both the
launch deadline and transfer use `computer.CoreMediaTransferBudget`.
The descriptor and live unit must each accept the image. FesOS holds
execution through the transfer, CRC check and ready acknowledgement.
An optional empty slot starts without a transfer.

## Native capture with FPGA scanout

A `de25-core-v2` package may declare `fes.capture.de25-native` 1.0
alongside its HPS window. FesOS clears the three capture slots under
execution hold at launch. When the FPGA drives HDMI, the frame API
reads the newest committed slot for `raw` and `auto`. The service checks
the current package, generation and grant and holds the operation lock
across one copy. The reader selects the latest slot again after allocation,
copies just the packed rows, then checks the format, dimensions and commit
sequence before expanding the owned bytes to RGB24. A busy response
distinguishes a contended operation or missing grant from an unpublished
frame or a slot that changed during the read. This path leaves the display
plane alone and does not offer the scaled `display` source.

## Dreamcast on DE25

Use the DE25 standard-core launcher with shared SD storage and the normal
FESDATA3 core library. Select the CPU HDMI version of `fes.dreamcast`
(`de25-linux-dreamcast-v1`, format 2, GD-ROM at `0x20010440`). The launcher
checks the CPU HDMI and HPS window declarations, scanout build ID, DCG1 and
DCB1 identities before loading the guest. The PR-shell firmware takes
per-load endpoint selector 6 with the standard scanout ABI. It checks the
Dreamcast mailbox, idle drive and held, drained capture window at bridge
open and close. The loader's claim persists through Stop. Network access
stays with MENU.

On the shared FESDATA3 volume, supply your own files.

| Path from the volume root | Contents |
| --- | --- |
| `firmware/dc/dc_boot.bin` | Required 2 MiB BIOS |
| `firmware/dc/dc_flash.bin` | Optional 128 KiB flash seed. Missing flash starts erased. Changes last for the session. |
| `games/dc/<title>/disc.gdi` | One GDI and its named tracks together in this folder. GDI files directly in `games/dc` also work. |

Select the game in Tenfoot to play or select the core alone for an empty
drive. The launcher checks the tracks before leaving MENU and reopens them
for random access after SD isolation ends. It writes and reads back the BIOS
and flash, then grants the HPS capture window. FV24 frames use the CPU HDMI
scaler. The FPGA supplies AICA sound. On this loader CD audio commands
advance the drive clock silently because writes to the CD-DA FIFO addresses
select the loader. See the [drive implementation](../dreamcast/).

Use player one's pad for the d-pad, left stick, Start and A/B/X/Y.
The MENU network pauses during play. With the multi-input launcher, a
single local UART digit taps a button for 300 ms. Keys `1 2 3 4 5` map to
Start, A, B, X and Y. Keys `6 7 8 9` map to up, down, left and right.
`0` releases the tap immediately. The UART record
`FES_NATIVE_DREAMCAST_PAD` confirms submission to the pad register.
It also reports the last completed drive batch and CPU HDMI counters.
Compare `polls`, `transactions`, `dma` (consumed 32-bit words), `fad`
(disc frame address), `errors` (failed sector reads), `source` and
`presented` across taps. During a sustained read, each batch handles up
to 4,096 polls and yields at the first poll boundary after 8 ms.
`work_us` includes track reads (`reads` and `read_us`). `between_us`
includes time yielded to other workers (`yield_us`) and the cost of
acquiring and checking the aperture. These counters accumulate across
batches. `races` counts frames discarded when a capture slot changed
during use and `scale_us` accumulates scaling time for presented frames.
The displayed scene may stay the same even if
the presenter is running. Verify guest response on the display.
Use Tenfoot Stop or serial `s` to
join the drive worker, neutralize input, confirm the guest is held and
return to MENU.

## Delegation diagram

```mermaid
flowchart LR
  Tenfoot["FogCast tenfoot.App"]
  MenuPlat["ProgramMenuPlatform"]
  InputPlat["ProgramInputPlatform /\nProgramGamepadPlatform"]
  SerialPlat["ProgramSerialPlatform"]
  Backend["ProgramBackend\n(http.RoundTripper)"]
  Service["ProgramService\n(lifecycle state machine)"]
  Loader["ProgramLoader +\nHPSContextVerifier"]
  Transfer["ConfigurationTransfer +\nConfigurationArena"]
  Bridges["CPUHooks +\nFirmwareBridges"]
  Store["packagestore.Store\n(SD lease & FAT32)"]
  Comp["computer\n(GP mailbox)"]
  Scan["scanout\n(2-slot DDR menu)"]
  USB["usbcontrol\n(DWC2 keyboard/pad)"]
  EL3["EL3 BL31 SMCs\n(0xc2000301 / 0304)"]

  Tenfoot -->|"HTTP"| Backend --> Service
  Tenfoot -->|"Platform"| MenuPlat --> InputPlat --> SerialPlat
  MenuPlat --> Service
  InputPlat --> Backend
  InputPlat --> USB
  Service --> Loader --> Bridges --> EL3
  Service --> Transfer --> Bridges
  Service --> Store
  Service --> Comp
  Service --> Scan
```

## Key types and files

| Area | Primary files / types | Responsibility |
| --- | --- | --- |
| Session actor & HTTP adapter | `program_backend.go`, `program_service.go`, `program_execution.go`, `program_preferences.go` | `ProgramBackend` (`http.RoundTripper`), `ProgramService` state machine (`Ready` / `Running` / `Parked` / `RebootRequired`), and `sd-checkpoint` preference flushes. |
| Platform decorators | `program_menu_platform.go`, `program_input.go`, `program_gamepad.go`, `program_serial.go`, `program_keyboard.go` | Layered `tenfoot.Platform` wrappers for DDR menu presentation, low-latency USB keyboard/gamepad delivery with neutral-report fences (`Ctrl+Alt+Escape` return), and UART/Quit handling. |
| Boot & bridge ownership | `hpscontext.go`, `cpuhooks.go`, `bridges.go`, `firmware_bridges.go` | `HPSContextVerifier`, `CPUHooks`, and `FirmwareBridges` over the generated [embedded-bridges contract](../../../../sources/mister-packages/docs/embedded-bridges.md) (`0xc2000301`). |
| Configuration transfer | `transfer.go`, `configuration_arena.go`, `prepare_configuration.go`, `retire_configuration.go`, `source_reservation.go` | Shared `START`/`WRITE`/`COMPLETED_WRITE`/`ISDONE` engine (`ConfigurationTransfer`), single-use pinned `ConfigurationArena` leases, 640-byte per-load descriptor publication, and fail-closed retirement. |
| Program & menu loaders | `selected_program.go`, `selected_menu.go`, `selected_spectrum48.go`, `selected_upload.go`, `menusession.go` | `ProgramLoader` (separates immutable boot/platform record from retained `.fcore`/ROM/tape selections), shared-core-shell support (Spectrum 48K, C64), and MENU ↔ core transitions. |
| Startup, staging & installer | `program_startup.go`, `program_staging.go`, `program_staged_catalog.go`, `program_install.go`, `program_download.go` | `ReadProgramStartup` common startup reader, verified RAM-to-FAT32 installation (catalogue published last), and installed-record discovery. |
| ROM & tape publication | `rom.go`, `initial_tape_arena.go`, `initial_tape_publication.go`, `computer.go` | Content-bound ROM linking, separate tape arena publication (`0xc2000304`), and Avalon/GP computer session management. |

## Core invariants

- **Pinned DMA arenas:** `ConfigurationArena` stays pinned until reboot and
  grants a fresh lease only after the prior transfer verifies every completion,
  final digest, and `Release`. Live EL1 mappings are verified via
  [board/arm64map](../board/arm64map/README.md).
- **Bridge & master containment:** `CPUHooks` enforces explicit `BridgeServices`
  snapshots (bridge/control masks, hardware-drain mask, monotonic boot-scoped
  owner/generation). Active closures stop producers and require hardware drain
  before any reconfiguration SMC; data release requires an explicit nonzero
  mask and live build-ID verification.
- **Storage mutual exclusion vs shared concurrency:** `PreflightStoredConfiguration`
  validates retained archives while SD is open so bad selections leave storage
  usable. In default closed-bridge mode, `Store.Contain` closes SD before
  `ConfigurationTransfer` reserves DMA and `ResumeStorageAfterReturn` reopens SD
  only after a verified same-owner return. When backed by a `Shared()`
  `packagestore.Store` (opt-in concurrent mode), `ProgramService` pauses SD
  only across SDM bitstream reconfiguration, keeps SD and Ethernet live together
  during MENU display, live `Install` writes, and active Computer sessions, and
  cleanly quiesces SD on `Park` / `ParkMenu`.
- **EL3 trust boundary:** `FirmwareBridges` calls the
  [controlled C Nano service](../../firmware/README.md#controlled-nano-bridge-service)
  via synchronous SMCs. Unsigned package metadata never authorizes physical
  addresses, data masks, or live boot proofs.
- **Input fences:** `ProgramBackend.BindKeyboard` neutralizes all nine HID rows
  and requires an all-keys-up neutral report before forwarding keys into a
  loaded core or honoring `Ctrl+Alt+Escape`.

## Verification

```sh
# Full C TF-A + Verilator RTL + Go -race check (omitting --reference fetches pinned TF-A)
python3 platform/embedded/fesos/nativefabric/verify.py \
  --reference out/reference/socfpga_sip_svc.c \
  --output out/native-fabric-check

# Focused Go launcher, startup, and preference tests
GOWORK=off go -C platform/embedded/fesos test -race -count=1 -timeout=120s \
  ./nativefabric -run 'TestProgramLauncher|TestProgramStartup|TestProgramPreferences'
```
