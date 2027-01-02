# Embedded FES Architecture (`platform/embedded`)

This guide explains how the Linux-free DE25-Nano stack is constructed today:
its boot chain, privilege boundaries, Go package delegation, core launch/return
lifecycle, and QEMU vs DE25-Nano board split.

---

## 1. Boot Chain and Privilege Levels

On DE25-Nano, no Linux kernel, libc, or dynamic loader runs on the target.
Four components hand off control down the ARMv8 exception levels until a single
static AArch64 FesOS ELF owns EL1 while contained TF-A (BL31) owns EL3
hardware containment:

```mermaid
flowchart TD
  Contracts["sources/mister-packages\n(YAML contracts -> make generate)"]
  QSPI["HPS-first SOF + SPL\n(nano/hps_boot.py, spl_cold.c)"]
  UBOOT["Dedicated U-Boot\n(fesboot, uboot.c, --native-autoboot)"]
  ENTRY["AArch64 Entry Stub at EL2\n(entry/: 22-page ID map, gzip ELF decode -> EL1)"]
  EL1["FesOS Static ELF at EL1\n(cmd/fpgaload on DE25-Nano | cmd/tenfoot on QEMU)"]
  EL3["Contained TF-A BL31 at EL3\n(firmware/: SDM, bridges, SD/USB/MAC/tape SMCs)"]
  FPGA["Agilex 5 FPGA Fabric\n(MENU scanout shell <-> Core shell)"]

  Contracts -. "C headers & Go constants" .-> EL3
  Contracts -. "Go constants" .-> EL1
  QSPI -->|"Verifies FIT digest\n(FES/UPLOAD.BIN)"| UBOOT
  UBOOT -->|"Verifies bridge snapshot\nbooti at EL2"| ENTRY
  ENTRY -->|"Cleans caches, drops EL2->EL1\njumps to ELF entry"| EL1
  EL1 <-->|"Synchronous SMC #0\n0xc2000300..0xc2000305\n+ 0xc200003c"| EL3
  EL3 -->|"SDM config, bridge/reset\n& master drain"| FPGA
  EL1 -->|"Avalon GP mailbox & DDR\nscanout (while open)"| FPGA
```

**Why this split exists:**
- **EL3 (`firmware/`) is the hardware containment authority.** EL1 Go code never
  mutates bridge resets, SMMU rules, SDM mailboxes, or peripheral clock/reset
  grants directly. Every transition crosses a synchronous SMC boundary.
- **EL2 (`entry/`) is a disposable, allocation-free loader.** It checks EL2
  preconditions, inflates the gzip-compressed FesOS ELF into verified Go RAM,
  restores EL2 controls, and enters EL1 with MMU off and caches clean.
- **EL1 (`fesos/`) runs the entire appliance runtime in one Go binary** on a
  single core with cooperative scheduling, ARM GICv3 interrupts, and `WFI` idle.

---

## 2. Runtime Architecture and Delegation

The Tenfoot UI (`sources/FogCast/ui/tenfoot` + `ui/gfx.Software`) is the **exact
same Go UI** used on Linux. Rather than talking over sockets to a separate agent
daemon, `cmd/fpgaload` (DE25-Nano) and `cmd/tenfoot` (QEMU) plug into Tenfoot's
two clean injection seams:
1. **`http.RoundTripper`** (`nativefabric.ProgramBackend` on Nano,
   `modelbackend.Backend` on QEMU) — serves catalog, launch, stop, and install
   API calls in-process.
2. **`tenfoot.Platform`** (layered decorators in `cmd/fpgaload/tenfoot.go`) —
   supplies frame presentation (`ProgramMenuPlatform`), USB/Bluetooth input
   (`ProgramInputPlatform` / `ProgramGamepadPlatform` /
   `ProgramMultiInputPlatform`, wiring `input/usbhub`, `input/controllers`
   family glyphs, per-pad Settings › Controllers profiles & P1–P4 player-port
   reassignment/swap with physical LED sync, and `bt/`), and
   serial control/exit (`ProgramSerialPlatform`).

```mermaid
flowchart LR
  subgraph UI["FogCast UI (in-process)"]
    Tenfoot["tenfoot.App +\ngfx.Software (1280x720)"]
  end

  subgraph Decorators["Platform Decorators (cmd/fpgaload)"]
    MenuPlat["ProgramMenuPlatform\n(frame present)"]
    InputPlat["ProgramInputPlatform /\nProgramMultiInputPlatform\n(USB + BT + pad profiles)"]
    SerialPlat["ProgramSerialPlatform\n(UART + Quit -> Stop)"]
  end

  subgraph Control["nativefabric (Nano Orchestrator)"]
    Backend["ProgramBackend\n(http.RoundTripper)"]
    Service["ProgramService\n(state machine & locks)"]
    Loader["ProgramLoader +\nHPSContextVerifier"]
    Config["ConfigurationTransfer +\nConfigurationArena"]
    Bridges["CPUHooks +\nFirmwareBridges"]
  end

  subgraph Storage["Storage, Packages & OTA"]
    PkgStore["packagestore.Store\n(retain, link, install, prefs)"]
    OTA["ota.Manager\n(opt-in A/B slots,\nFES/OTA/*)"]
    FS["storagepolicy / fat.Volume\n(FAT32 + CoW ReplaceFile,\nRemoveFile, swappable SD)"]
    Cache["block.Cache\n(LRU write-through)"]
    SDCtrl["sdcontrol.Session\n(EL3 SD lease)"]
    SDHCI["sdhci.Device\n(Cadence SDHCI)"]
  end

  subgraph Peripherals["I/O, Display & Network"]
    USBCtrl["usbcontrol.Client/Source\n(EL3 USB lease)"]
    DWC2["dwc2 Host / MultiHost\n(16-ch PIO USB2)"]
    HID["input/usbhub + controllers\n+ bt (HCI/L2CAP/HIDP)"]
    Comp["computer\n(fes.computer GP mailbox)"]
    Scan["scanout\n(8 MiB 2-slot DDR menu)"]
    HDMI["i2c + adv7513\n(opt-in HDMIController,\nEDID + 500ms HPD poll)"]
    Agent["agentapi.Service + mdns\n(opt-in targethttp, /v1/ota*,\n/v1/diagnostics, FATPackageStore)"]
    Net["network.Interface\n(lneto + DHCP/DNS +\nperiodic SNTPSyncer)"]
    XGMAC["xgmac.Device\n(opt-in / dormant on Nano)"]
  end

  subgraph Platform["Board & Core Services (board/de25nano)"]
    Board["arm64map | gic (WFI)\ndmaops | fpgairq | serial\nwdt | rtc | psci"]
  end

  EL3["EL3 BL31 SMCs\n(firmware/)"]

  Tenfoot -->|"HTTP"| Backend
  Tenfoot -->|"Next / Present"| MenuPlat
  MenuPlat --> InputPlat --> SerialPlat
  MenuPlat --> Service
  InputPlat --> Backend
  Backend --> Service

  Service --> Loader
  Service --> Config
  Service --> PkgStore
  Service --> Comp
  Service --> Scan
  Service -. "opt-in" .-> Net

  Loader --> Bridges
  Config --> Bridges
  Bridges -->|"0xc2000301"| EL3

  PkgStore --> FS --> Cache --> SDCtrl --> SDHCI
  OTA -. "opt-in writable plan" .-> FS
  SDCtrl -->|"0xc2000302"| EL3

  InputPlat --> USBCtrl --> DWC2
  DWC2 --> HID
  USBCtrl -->|"0xc2000303"| EL3

  Agent -. "opt-in\n(network profile)" .-> Net
  Agent -. "opt-in\n(writable plan)" .-> OTA
  Agent -. "opt-in\n(writable plan)" .-> FS
  Agent -. "opt-in diagnostics\n(hdmi_i2c)" .-> HDMI
  Net --> XGMAC
  XGMAC -->|"0xc2000305"| EL3

  Board -. "IRQ, DMA pool, MMU verify, watchdog" .-> Control
  Board -. "IRQ & DMA pool" .-> Storage
  Board -. "IRQ & DMA pool" .-> Peripherals
```

### Who delegates to whom (summary)

| Layer | Owner package | Calls down to | Called by |
| --- | --- | --- | --- |
| UI & software renderer | `FogCast/ui/tenfoot`, `ui/gfx` | `http.RoundTripper`, `tenfoot.Platform`, `PreferenceStore` | `cmd/fpgaload`, `cmd/tenfoot` |
| Platform decorators | `nativefabric` (`ProgramMenuPlatform`, `ProgramInputPlatform`, `ProgramMultiInputPlatform`, `ProgramSerialPlatform`) | `ProgramService`, `ProgramBackend`, `usbcontrol`, `input/usbhub`, `input/controllers`, `serial`, `scanout` | `tenfoot.RunPlatform` |
| Session actor & API | `nativefabric` (`ProgramBackend`, `ProgramService`, `ProgramLoader`) | `packagestore.Store`, `ConfigurationTransfer`, `FirmwareBridges`, `computer`, `scanout`, `network` | `tenfoot.Client`, `Program*Platform` |
| Package, media & OTA store | `packagestore`, `ota`, `agentapi.OpenFATPackageStore` | `FogCast/corepackage`, `storagepolicy`, `fat.Volume`, `sdcontrol.Session` | `nativefabric` (`ProgramService`, `ReadProgramStartup`), `agentapi` (opt-in in `cmd/tenfoot` and `cmd/fpgaload` with explicit writable storage plan) |
| FAT32 & block stack | `storagepolicy` (incl. swappable SD appliance mode) → `fat` → `block` → `sdcontrol` → `sdhci` | `dmaops` (ADMA2), `gic`, EL3 SMC `0xc2000302` | `packagestore`, `ota`, `agentapi`, `cmd/fpgaload` |
| FPGA config & bridges | `nativefabric` (`ConfigurationTransfer`, `FirmwareBridges`, `CPUHooks`) | `board/arm64map`, EL3 SMC `0xc2000301` | `ProgramService`, `ProgramLoader` |
| Core mailbox & display | `computer`, `scanout` | `CPUHooks` (Avalon CSRs), `dmaops` / pinned DDR menu slots | `ProgramService`, `MenuSession` |
| HDMI TX & I2C | `adv7513` (HDMI TX, 720p60/audio bring-up, EDID 1.4/CEA-861, hotplug `HDMIController`) → `i2c` (`DW_apb_i2c`) | Agilex 5 HPS I2C MMIO (`0x10c02800..0x10c02c00`), `PER1MODRST` reset release | `board/de25nano.OpenI2C`/`OpenHDMI`, `board.OpenHDMI`, `agentapi` `/v1/diagnostics`, opt-in `cmd/tenfoot`, `cmd/fpgaload`, `cmd/display` |
| USB & Bluetooth input | `usbcontrol` → `dwc2` (Nano) / `usb` (QEMU) → `input/usbhub` + `input/controllers` (DualSense, DS4, XInput, Xbox GIP, Switch Pro, generic HID) + `bt` (`hci`/`l2cap`/`hidp`, e.g. RTL8761BU) | `gic`, EL3 SMC `0xc2000303` | `cmd/fpgaload`, `ProgramInputPlatform`, `ProgramMultiInputPlatform`, `ProgramKeyboard` |
| Networking & target API | `agentapi` (`FogCast/targethttp`, `/v1/ota*`, `FATPackageStore`, `/v1/diagnostics` telemetry for `block.Metrics`/`wdt.Supervisor`/`rtc.Clock`/`gic.Controller`/`adv7513`, plus `SNTPSyncer` on `cmd/fpgaload`) + `shell`/`sshd` (opt-in SSH server, simple shell, SCP & SFTP v3, `FES/SSH.JSON`, hardware RNG required on Nano) + `mdns` (RFC 6762/6763 `_fogcast._tcp`) + `network` (`lneto`, `HTTPServer`/`HTTPClient`, DHCPv4/DNSv4, periodic `SNTPSyncer`) → `xgmac` (Nano) / VirtIO (QEMU) | `dmaops`, `gic`, EL3 SMC `0xc2000305`, `ota.Manager` | `cmd/tenfoot` (QEMU opt-in `agent_port`/`agent_mdns`/`agent_ota`/`ssh_port`), `cmd/network`, opt-in `cmd/fpgaload` (dormant on shipped SD profiles) |
| Board & core services | `board` (`de25nano` / `qemuvirt`), `arm64map`, `gic`, `dmaops`, `fpgairq`, `wdt`, `rtc`, `psci`, `serial` | ARMv8 sysregs, GIC-600/GICv3, MMIO, EL3 PSCI/SMCs | All packages above |

### Local BIOS files

Tenfoot also needs the BIOS of consoles that require game media. At startup
and after a package change, the native backend checks the selected MiSTer
packages in the FAT32 store and the FESDATA3 library. The manifest must match
the selected core ID and the DE25 shell contract. A matching FAT32 selection
takes precedence. These packages appear in the local inventory with their
original `mister.*` IDs. They have no standalone launch entry. Only the normal
loader can admit a package for execution.

On DE25, `cmd/fpgaload` connects Tenfoot's `NativeBIOSStore` to
`contentpage.BIOSStore` when FESDATA3 is writable. The picker can browse
`games`, `BIOS` and `firmware` on that partition. It snapshots directory
entries and reads the selected file under the SD lease, then releases the
lease before matching or writing. FogCast's shared picker checks the file
against the installed packages. The store writes each matching part to a
temporary file in the system's BIOS folder and publishes it under the same
lock as a games page upload. It then refreshes the backend's BIOS inventory.
Local selection works without a network or a running games page.

---

## 3. Core Launch, Play, and Return Flow

The DE25 [core options](../../docs/core-options.md) adapter resolves a
preference snapshot against the selected package and title. PC machine
overrides apply at restore and are removed from the Stop capture. MiSTer
controls come from the live menu and are scoped by the visibility mask after
media load. Volatile development launches bypass this path.

On DE25-Nano, **SD storage and an active FPGA core are mutually exclusive**
under the default closed-bridge containment model: SD is open while reading
packages or checkpointing settings, then closed before SDM reconfiguration and
reopened only after verified FPGA master drain and return. (An opt-in shared
concurrent SD, FPGA, and Ethernet lease mode also exists in EL3 `nano_sd.c` /
`nano_mac.c` and `nativefabric`, `#2374`.)

```mermaid
sequenceDiagram
  autonumber
  participant UI as Tenfoot App
  participant BE as ProgramBackend / ProgramService
  participant SD as packagestore + sdcontrol
  participant USB as usbcontrol + dwc2
  participant EL3 as BL31 EL3 (SMC)
  participant FPGA as FPGA Core / MENU

  Note over UI,FPGA: Startup (while SD is open and bridges are closed)
  BE->>SD: ReadProgramStartup (bootstrap, installed, menu, PREFS.JSON)
  SD-->>BE: Retained menu bytes + catalogue + preferences
  BE->>SD: Contain() (quiesce SDHCI, EL3 SD stop)
  BE->>EL3: PrepareConfiguration + SDM stream (MENU .fcore)
  EL3->>FPGA: Configure MENU scanout shell
  BE->>UI: Present 1280x720 MENU frames via scanout (2 DDR slots)

  Note over UI,FPGA: Launch selected core (Play)
  UI->>BE: POST launch (via ProgramBackend RoundTripper)
  BE->>EL3: Close MENU (drain scanout reader + bridges)
  BE->>SD: ResumeAfterReturn() + Retain(package, ROM, tape)
  SD-->>BE: Private RAM bytes (verified digests & ROM receipt)
  BE->>SD: Checkpoint pending PREFS.JSON (CoW ReplaceFile) + Contain()
  BE->>USB: PausePolling() (drain pending USB transactions)
  BE->>EL3: PrepareConfiguration + SDM stream (Core .fcore)
  EL3->>FPGA: Configure core shell, open control bridge
  BE->>FPGA: computer.Open() -> Hold -> LoadInitialFirmware / LoadTape -> Run
  BE->>USB: ResumePolling() + BindKeyboard (neutral all-keys-up fence)

  Note over UI,FPGA: Play & Return (Ctrl+Alt+Escape or Quit)
  USB-->>FPGA: Batched HID rows (decoupled gameplay fast path)
  USB-->>BE: Ctrl+Alt+Escape (neutral-fenced)
  BE->>USB: Revoke binding + PausePolling()
  BE->>FPGA: computer.Hold()
  BE->>EL3: Master stop, drain proof & bridge close
  BE->>SD: ResumeAfterReturn() (reopen SD while FPGA contained)
  BE->>SD: Checkpoint pending PREFS.JSON (CoW ReplaceFile) + Retain(MENU) + Contain()
  BE->>EL3: PrepareConfiguration + SDM stream (MENU .fcore)
  EL3->>FPGA: Reconfigure MENU scanout shell
  BE->>USB: ResumePolling() for Tenfoot navigation
  BE-->>UI: Ready (MENU restored)
```

Standard DE25 mailbox cores upload firmware while held. The transfer gets
one control interval per 16 KiB of ROM, rounded up. Each acknowledgement
still has its own single-interval and poll limits. The enclosing launch
deadline covers all phases. The fetch observation records ROM bytes, limit
and elapsed time separately so the remaining controls share their original
interval even with a multi-bank ROM.

### In-play keyboard and display ownership

On DE25 with paired MENU and multi-input, Guide, F12 or a one-second hold of
Select alone opens the play menu over a session with a session display, and
over ZX81 with CPU HDMI running. Its Keyboard row needs a HID keyboard. Tenfoot draws the layout on the same
1280×720 plane that shows the surround during play. A short Select still goes
to the guest. Home and the configured Stop chord retain their gameplay roles.

For cores with `fes.machine.model`, Tenfoot gets the running model through
`ProgramService.RunningMachineModel`. The service remembers the model the
core accepted under reset after title and media overrides. A fresh launch
without a restore starts at model zero. The lookup checks the running core,
package and generation against the cached session view. It reads no settings
and sends no mailbox commands during gameplay.

While Tenfoot has focus, the input poller neutralizes the guest and routes
physical keyboard and gamepad events to the UI. The local
[`TapGuestKey`](fesos/nativefabric/program_guest_key.go) callback can then
send one deliberate HID tap. It verifies the active package, generation,
keyboard interface and focus under the same locks that serialize physical
input, display changes and core replacement. A chord asserts modifiers first.
After a 50 ms press, or sooner on cancellation, it sends all keys up.
An uncertain transfer goes through the input fault path.

For Programming mode, open the keyboard (X if the media picker appears)
and press **F** on USB or **Y** on a pad. Use the same controls for **Full
screen**. Tenfoot remembers each machine separately. During play, the HID
poller mirrors successful guest keyboard writes before any controller
mappings. The keyboard shows held chords, a short pulse for taps and the
last key with its shifted legend. The mirror clears on focus and generation
changes. Device disconnects follow the hub's merged keyboard report, so
unplugging one device preserves the keys still held on the others.

The CPU-HDMI worker scales the complete guest raster above the keyboard
to 640×480 on Spectrum, 720×540 on ZX81 or 768×544 on C64. This doubles
the C64 PAL raster in both directions. The NTSC raster uses the same
viewport and vertical filter. Raw capture stays at the source resolution.
Each changed overlay and its picture rectangle are published together.
The worker snapshots the pixels once per revision so a subsequent
keypress cannot change a frame halfway through scanout. Fixed scanout
and other machines keep their ordinary display controls.

The standard DE25 ZX81 board echoes its CPU-HDMI mode (1 for full width,
3 for packed 960, 0 for release). FesOS selects that encoding from the
bound ZX81 package and requires the exact echo. Spectrum uses 3, 7 and 0
with a zero acknowledgement. Neither path retries a failed command.

A running HDMI+PR persona reports a Tenfoot session ID that includes the boot
owner and persona generation. A switch invalidates the previous display,
keyboard and Stop bindings even if the package ID stays the same.

---

## 4. Dual-Board Split: QEMU `virt` vs DE25-Nano

Build tags select the target platform at compile time—no QEMU addresses or
drivers are linked into a DE25-Nano binary (`-tags de25nano`), and FAT data
cannot switch boards.

```mermaid
flowchart LR
  subgraph Shared["Shared Go Code (host-tested with go test -race)"]
    S1["FogCast Tenfoot UI & gfx.Software"]
    S2["FogCast corepackage validator & ROM linker"]
    S3["fat | block | ota | input/usbhub + controllers | bt | network (lneto) | agentapi | mdns | gic | dmaops | runtimeadmission"]
  end

  subgraph QEMU["QEMU virt (default build, off-board CI)"]
    Q1["cmd/tenfoot (+ opt-in agentapi/mdns/ota), cmd/fabric, cmd/packages, cmd/admission, cmd/network..."]
    Q2["modelbackend + fabricmodel + sdm.ConfigModel"]
    Q3["VirtIO block/net | xHCI USB | ramfb display | PL011 UART | PL031 RTC"]
  end

  subgraph Nano["DE25-Nano (-tags de25nano + schema-8 JSON profile)"]
    N1["cmd/fpgaload (+ de25tenfootserial), cmd/usbcheck, cmd/sdfile, cmd/sdwrite"]
    N2["nativefabric + computer + scanout"]
    N3["Cadence SDHCI | DWC2 PIO USB2 | XGMAC 2.10 | DW APB I2C + ADV7513 | 16550 UART | L4WD | BL31 SMCs"]
  end

  Shared --> QEMU
  Shared --> Nano
```

| Subsystem | QEMU `virt` (default) | DE25-Nano (`-tags de25nano`) |
| --- | --- | --- |
| Primary app | `cmd/tenfoot` | `cmd/fpgaload` (with `-tags de25tenfootserial`) |
| Boot memory map | Fixed `virt` layout (`0x40000000` Go RAM, `0x50000000` DMA) | Generated from schema-8 JSON profile (disjoint Go RAM + reserved regions) |
| Storage & OTA | VirtIO block + `fat` + opt-in `ota.Manager` (`FES/OTA/*`) | Owned Cadence SDHCI (`0x10808000`) + `sdcontrol` + `block.Cache` + `storagepolicy` (incl. swappable SD mode) + `fat` (`ReadAt`/`Seek`) + `packagestore` (dual-unit `Tape`/`Disk`, writable saves & machine words) + `atapaged` over `hpswindow` + opt-in `ota.Manager` & `FATPackageStore` |
| USB & BT input | xHCI (`usb/`) | Owned DWC2 PIO (`0x10b00000`) via `usbcontrol` + `dwc2` (single or 16-ch `MultiHost`) + `input/usbhub` + `input/controllers` + `bt/`; `fes.keyboard.events`, relative mouse, and `F12`/`Ctrl+Alt+M` in-play media picker |
| Display & HDMI TX | `ramfb` framebuffer | 8 MiB two-slot DDR `scanout` (`fes.video.session-display`) through paired MENU FPGA shell; opt-in `de25nano.OpenHDMI` (`i2c` + `adv7513.HDMIController`, gated on `hdmi_i2c` profile) |
| FPGA lifecycle | `modelbackend` + `fabricmodel` (software model) | `nativefabric` (`de25-native-*` profiles + `WithDE25StandardCores()` for all 13 DE25 standard cores, live `/api/v1/session/media/{swap,eject,save}`) + `computer` (1.0/1.1 opcodes, `fes.persistence.words`) + `hpswindow` (`board/de25nano/hps_window.go`) + EL3 BL31 SMCs (`firmware/`, incl. `nano_hps_window.{h,c}`) |
| Network & target API | VirtIO-net + `network` (`lneto`, `HTTPServer`, DHCPv4/DNSv4/SNTP) + opt-in `agentapi` (`targethttp`, `/v1/ota*`) & `mdns` | `xgmac` + `network` (periodic `SNTPSyncer`) + opt-in `agentapi` (`NewTargetService` & controllable `NewControllableTargetService`) / `mdns` in `cmd/fpgaload` |
| Watchdog / RTC | PL031 RTC (`rtc/`) | DesignWare APB `L4WD0`/`L4WD1` (`wdt/`), optional SNTP wall clock (`fes.rtc.wall-clock`) |

---

## 5. EL1 ↔ EL3 SMC Contract Surface

All EL1-to-EL3 hardware ownership calls live under `0xc2000300..0xc2000305`,
generated from `sources/mister-packages/packages/fabric/fes_fabric_embedded_*.yaml`
into both `firmware/generated/` (C) and `fesos/embeddedcontrol/generated/` (Go):

| SMC Function ID | Contract | EL1 Client | EL3 Handler (`firmware/`) | Responsibility |
| --- | --- | --- | --- | --- |
| `0xc2000300` | `embedded-control` | `nativefabric` | `socfpga_sip_svc.c` | Contained firmware magic/version/feature capability query |
| `0xc2000301` | `embedded-bridges` | `nativefabric.FirmwareBridges` | `nano_bridge_sip.c`, `nano_bridges.c`, `nano_configuration.c`, `nano_fabric_stop.c` | Bridge snapshot/close/control/release, cold context & HPS-IO readback, SDM config prepare/rearm/retire, reader/master drain & source release |
| `0xc2000302` | `embedded-sd` | `sdcontrol.Session` | `nano_sd.c`, `nano_sd_platform.c` | Closed-bridge SDHCI/ComboPHY lease query, acquire, PHY clock prep, stop, and post-return resume |
| `0xc2000303` | `embedded-usb` | `usbcontrol.Client` | `nano_usb_service.c`, `nano_usb_platform.c`, `nano_usb_board.c` | USB0 PIO lease (`ClosedOnly` / `SharedPio`), PER0 reset binding, confirm, and stop |
| `0xc2000304` | `embedded-tape` | `nativefabric` | `nano_tape.c` | Contained initial tape arena publication and ownership |
| `0xc2000305` | `embedded-mac` | `maccontrol` / `xgmac` | `nano_mac.c` | Owned XGMAC/PHY lease query, acquire, confirm, and stop (unbound/dormant in current Nano boot profile) |
| `0xc200003c` | Intel SiP mailbox | `sdm.Client` | TF-A `INTEL_SIP_SMC_MBOX_SEND_CMD` | Read-only SDM `CONFIG_STATUS` and `GET_IDCODE` discovery |

---

## 6. Interrupt & Idle Model

FesOS runs single-core cooperative Go with no asynchronous goroutine
preemption. Programs can run polled, or call `GIC().Init()` + `EnableIdle()`
to sleep in `WFI` between timer ticks (EL1 physical timer PPI 30) and device
SPI wakeups. Both `cmd/tenfoot` and DE25-Nano `cmd/fpgaload` enable GICv3 +
`WFI` idle at startup.

| Interrupt | DE25-Nano GIC-600 INTID | QEMU `virt` GICv3 INTID | Consumer |
| --- | --- | --- | --- |
| EL1 virtual / physical timer | `27` (PPI 11) / `30` (PPI 14) | `27` / `30` | `gic` `WFI` idle governor |
| FPGA-to-HPS doorbells (64 lines) | `48..111` (SPI 16..79) | — | `fpgairq` / `de25nano.EnableFPGAIRQ` |
| DWC2 USB0 | `125` (SPI 93) | — | `dwc2.EnableIRQ` → `usbcontrol` → `ProgramInputPlatform` |
| Cadence SDHCI | `128` (SPI 96) | — | `sdhci.EnableIRQ` → `sdcontrol.Session` |
| UART0 / UART1 | `140` / `141` (SPI 108 / 109) | `33` (PL011) | `serial.EnableIRQ` → `ProgramSerialPlatform` |
| PL031 RTC | — | `34` (SPI 2) | `rtc` |
| Watchdog `L4WD0` / `L4WD1` | `149` / `150` (SPI 117 / 118) | — | `wdt.Supervisor` |
| XGMAC `MAC0` / `MAC1` / `MAC2` | `222` / `239` / `256` | — | `xgmac.EnableIRQ` → `network.Link` |

---

## 7. Core Design Invariants

Every subsystem in `platform/embedded/` obeys four consistent rules:

1. **Fail-closed retirement, never silent retry.** An uncertain DMA completion,
   SMC reply, SD write, USB drain, or bridge readback permanently retires that
   handle (`ErrRetired` / `ProgramRebootRequired`) and keeps its buffers pinned
   until reboot.
2. **No Go heap pointers in hardware DMA.** All DMA descriptors and transfer
   buffers come from dedicated Normal-noncacheable arenas via `dmaops.Pool` or
   boot-pinned reservations (`ConfigurationArena`, `scanout`), checked against
   live EL1 page tables by `board/arm64map`.
3. **Unsigned SD files never grant hardware authority.** Package manifests,
   catalogue records, and staging files are validated in RAM before storage
   containment; physical addresses, writable card identity (`WriteCard`), and
   bridge masks come only from compiled build profiles and EL3 cold ownership.
4. **Shared contracts are single-source.** Wire layouts live in
   `sources/mister-packages/` (`make generate` updates C and Go bindings); core
   archive validation reuses `sources/FogCast/corepackage`; runtime admission
   parity is checked against `sources/libmister-runtime` via
   `platform/embedded/runtime/admission_oracle.cpp`.

---

## 8. Directory Map

| Path | Owns | Start here |
| --- | --- | --- |
| `platform/embedded/entry/` | Freestanding AArch64 EL2→EL1 gzip ELF loader | [entry/README.md](entry/README.md) |
| `platform/embedded/firmware/` | Contained EL3 TF-A BL31 patches, SiP services, master stop/drain, C/RTL verifiers | [firmware/README.md](firmware/README.md) |
| `platform/embedded/nano/` | Host-side matched boot-chain builders, SD/QSPI image assemblers, recovery, JTAG gate & trace observers | [nano/README.md](nano/README.md), [nano/launcher.md](nano/launcher.md) |
| `platform/embedded/runtime/` | Host C++14 compatibility oracle (`libmister-runtime` parity) | [de25runtime/runtimeadmission/README.md](../de25runtime/runtimeadmission/README.md) |
| `platform/embedded/fesos/` | FesOS Go module: `cmd/*` entrypoints, board BSPs, drivers, `nativefabric`, `modelbackend`, QEMU `run.py` | [fesos/README.md](fesos/README.md) |
