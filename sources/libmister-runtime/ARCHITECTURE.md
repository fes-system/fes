# Architecture

## Overview and board delegation

`mister-runtime` is the C++14 local daemon that owns physical FPGA
programming, reset/quiescence, input/media delivery, display planes, and
recovery behind local Unix-socket protocol 2. `CreateProductionHardware`
identifies the board once at startup and wires the board-specific adapters
under one shared `NativeHardware` lifecycle.

```mermaid
flowchart TD
  Factory["CreateProductionHardware\n(startup board/CPU identity gate ->\nProductionHardware)"]
  Agent["FogCast mister-agent\n(local Unix socket, protocol 2)"]
  RT["Runtime\n(serialized lifecycle, random instance ID,\ngeneration-bound fault worker)"]
  NH["NativeHardware\n(src/native/hardware.cpp:\nadmission, staging, LoadIdle, Play, Stop)"]

  subgraph DE10["DE10-Nano (ARMv7 Cyclone V)"]
    D10Mgr["Cyclone V FPGA Manager\n& Splash / MENU idle"]
    D10Drv["FesGpCoreDriver (fes-gp-v1)\n& fixed DDR fes-window"]
    D10Vid["Linux I2C / ADV7513\n& menu_display"]
  end

  subgraph DE25["DE25-Nano (AArch64 Agilex 5)"]
    D25Mgr["ConfigFS Worker + /run/fes-de25-computer.lock\n(permanent-owner kernel, matched receipt)"]
    D25Drv["De25ComputerCoreDriver (BRAM),\nDe25MenuCoreDriver (MENU) & FesGpCoreDriver (standard)\nover DE25 Avalon (0x20010300, de25_core_contract.hpp)"]
    D25Mem["de25-dma ABI 3 (8 MiB 2-slot scanout)\n+ De25HpsWindow ABI 2 (window machines)"]
  end

  Factory -. "constructs & wires" .-> NH
  Factory -. "Cyclone V" .-> DE10
  Factory -. "Agilex 5 DE25-Nano" .-> DE25
  Agent <-->|"Protocol 2"| RT --> NH
  NH -->|"selected board adapters"| DE10
  NH -->|"selected board adapters"| DE25
```

| Area | Primary files (`src/native/`) | Responsibility |
| --- | --- | --- |
| Lifecycle & admission | `hardware.cpp`, `core_package.cpp`, `core_composition.cpp`, `menu_admission.hpp` | Format-2/3/4/5 package verification, static/ROM/part composition, `.fes_menu_interfaces` export, and serialized load/stop/recovery. |
| Shared GP & media drivers | `fes_gp.cpp`, `core_driver.cpp`, `input.cpp`, `media_data.cpp`, `ata_disk.cpp`, `de25_ata_paged.cpp`, `core_data.cpp` | `fes.computer` / `fes.application` / `fes.simple-*` mailbox transport, HID/controller matrix, tape/disk/ATA media (including DE25 demand-paged ATA), and persistence. |
| Display & video | `menu_display.cpp`, `video.cpp`, `video_recipe.cpp`, `adv7513.hpp`, `menu_underflow.hpp` | Idle MENU scanout, in-session display planes, video recipes, and DE10 ADV7513 control. |
| DE25-Nano adapters | `de25_computer.cpp`, `de25_core_driver.cpp`, `de25_core_contract.hpp`, `de25_hps_window.cpp`, `de25_pr_control.cpp` | Resource-relative Avalon MMIO (`0x20010300`), per-core DE25 contracts, kernel-owned HPS DDR window (`WINDOW_REVOKE`), and PR diagnostics. |
| Generated contracts | `generated/` | C++14 headers generated from `sources/mister-packages/` via `make generate`. |

## Ownership and production construction

`Runtime` owns one serialized lifecycle and generation-bound fault worker.
`mister-runtime` exposes protocol 2 over the local Unix socket. FogCast owns
network sessions and library context; the runtime owns physical transitions.

Each Runtime authority creates a nonzero random instance identity. Status
reports it and keyboard matrix and HID writes must match it along with the
originating package and generation. Failure to create the identity leaves
keyboard writes unavailable. This prevents an old queued write from acquiring
a reused generation after a runtime reconstruction; it does not by itself prove
that hardware was reset.

`CreateProductionHardware` identifies the exact board/CPU before physical
preparation. DE10 uses the ARMv7 Cyclone V identity and its existing window,
manager, GP, I2C and fixed/splash video adapters. DE25 uses AArch64, raw model
`SoCFPGA Agilex5 Terasic DE25-Nano\0`, and compatible list
`intel,socfpga-agilex5-socdk\0intel,socfpga-agilex5\0`. Its manager acquires the
existing `/run/fes-de25-computer.lock`; matched kernel notes/receipt, root-only
owner and DMA ABI3 are required before capabilities are exposed. Unknown or
malformed properties fail before preparation. The test-only factory overload
checks the same ordering and is absent from production archives.

The Linux DE25 SST-1 diagnostic receiver holds an exclusive advisory lock
on `/run/fes-sst1.lock` from before its status request until after unmap.
The protocol 2 `sst1_status` request succeeds only for an
admissible running Voodoo generation. Stop and replacement probe the lock
under the lifecycle mutex before setting busy. A later receiver cannot
obtain an admissible snapshot during the mutation. The runtime defers
fault retirement until the lock closes and checks for surviving writers
before DE25 startup. Neither the hardware maintenance lease nor FIFO
credit checks are replaced by this lock.

For buffered replay the receiver validates all writes and checks the
fresh feeder before staging. Protocol 2 `sst1_stage` carries
`runtime_instance`, `package_id` and `expected_generation`. One message
passes two descriptors in order via SCM_RIGHTS. The first is a duplicate
of the exclusive writer's open lock file description. The second is a
regular file sealed against growth, shrinkage and writes, containing 1 to
8,388,608 pairs of 32-bit words. The runtime verifies seals before size,
checks the active development session and lock under the lifecycle mutex
and copies the pairs into a short page-rounded range at offset 64 MiB in
the HPS window. Revoking the range completes the DDR barrier. The receiver
rechecks readiness and writes the record count to the private peripheral.
Only the runtime maps the grant. The socket response carries ordinary
status with no descriptors. FesOS uses the same range and barrier under
its program session lease.

One production wrapper owns the selected board's adapters and one NativeHardware.
DE25 constructs no Cyclone V manager, fixed DDR window, GP client or Linux I2C.
A window machine's guest memory is instead a kernel-owner window
(`De25HpsWindow` over `De25KernelWindowOwner`): the owner allocates and
publishes the grant, ranges are shared maps of the window fd at an offset that
end with a barrier and their unmap, and the window ends with `WINDOW_REVOKE`
followed by `OWNER_WINDOW_REAP` (requiring the matching kernel owner ABI with
no older-kernel fallback) so only the revoked window retires while live
persistent HDMI scanout stays intact across PR hot-swaps. The machine's configuration carries the owner's window profile child, and a
fault refuses its disk save.
A running window machine keeps its session display until it stops: the owner's
REAP retires a scanout allocation and retires the live window first, so closing
the plane is refused as busy, a session-display presentation failure marks the
plane unavailable without revoking or quiescing the scanout. Stop quiesces the
machine and waits for the same grant to report held and drained before
releasing the window and revoking the menu. A timeout keeps the FPGA
configuration and kernel allocation pinned for recovery.
Restart recovery adopts only the plain allocated profile: a window machine lost
with its daemon is refused in place with its own error, before the guard, the
owner or any removal, because its window may still be mastering memory and its
disk is unsaved (#2245). A power cycle retires it.
Its two selected drivers are the BRAM computer and allocated MENU. The FPGA
owns its transmitter, and the video backend observes the selected driver's
readiness. Missing/failed preparation uses the existing unavailable adapter and
protocol with no programming capabilities. Compilation/model checks do not
establish native factory or MENU support.

The DE25 computer's protocol offsets are relative to its resource. Production
construction supplies `De25ComputerMmio` over the existing lazy `LinuxMmio`,
translating to CPU base `0x20010300` with a seven-register read allowlist and
only the GPO write offset. The maintenance client shares this address translation.
Construction performs no device access. Reads and writes use ordering barriers;
an out-of-range, unaligned or null-output request fails before opening `/dev/mem`.
The client uses the common protocol-2 `transport`/`request` error phases, keeping
recovered idle failures visible through the strict agent decoder.

`Runtime::Start` accepts an optional sealed MENU directory/package ID and loads
it as the first idle image. The daemon passes `--menu-package` directly to that
start. Without a selected package it keeps the existing splash recipe; DE25
refuses that recipe before programming. If the selected MENU fails, Start logs
that failure and tries the board's splash recipe once. A successful DE10 splash
keeps the daemon idle without a MENU display; if splash is unsupported or also
fails, startup ends in reboot-required. DE25 never programs a Cyclone V splash.
The production startup recovery contract depends on that successful MENU or
splash programming before idle is published; a failed startup is unavailable.
Code using a changed runtime instance as evidence of old input retirement must
also rely on that production hardware lifecycle, not on the identity alone.

## DE25 kernel programmer

Format5 package parsing retains `core.rbf` and the default empty `persona.rbf`
independently. A third member, strict static metadata and a separate
`FES-CORE-PACKAGE-5` identity domain bind the manifest and both opaque images.
Recheck hashes both retained descriptors again, including persona size and file
type. Shared fixtures cover cross-reader identity and refusal, while default builds keep static-computer admission disabled. The shared
registry declares the pair; `ENABLE_DE25_STATIC=1` enables its qualification
path. Parsing alone does not select a driver or call `ProgramStatic`. Qualified
static package production and physical qualification remain required.
The static computer contract contains the nine ordinary required interfaces
plus exactly one optional `fes.expansion.zx81-bus` 2.0 interface. Ordinary
format2 packages retain their nine-interface contract. Static socket capability
discovery uses the same enabled, cold-start-capable programmer gate as the
static programming profile.

`OpenCoreStaticComposition` independently recomputes the format5 default or
format2 selected-persona receipt. A selected asset must use the canonical
DE25 partial manifest, bind the exact package/build/base, and match its
controller, root QDB, interface, clock/reset and POF0 identities. Closed,
no-follow directory opening retains its manifest and partial image. Recheck
hashes the base package (including its default persona) and selected retained
files, then verifies the receipt again. The persona accessor returns the
retained default or selected artifact; neither image is edited. Shared
Python/Go vectors exercise both choices and reject tampering and path aliases.
The full-chip composition path refuses format5. This structural function adds
no command, device access or profile registration.
Protocol-2 package inspection includes the complete `static_expansion` object
for format5, including when compatibility is refused. Other package formats
retain their existing response bytes.

The existing `load_composed_core` request also accepts the static two-image
`composition` shape: package/base/persona identities and sizes, controller build
and hardware ID, plus an optional expansion ID/path pair. It rejects linked
payload paths and mixed composition/ROM forms. The shared runtime lifecycle
admits this only from idle; an active core requires Stop first. The admitted
receipt is retained in active status and cleared by ordinary Stop. Native
admission verifies the selected files independently. The profile is default-off. An enabled build uses the same shared standard
computer driver and requires the programmer to report its matched cold-start
kernel contract. Plain format5, mixed monolithic/ROM composition, missing
backend and changed retained images fail before input/quiesce/programming.
`LoadCoreInternal` passes the verified base and selected persona to the virtual
`FpgaManager::ProgramStatic`, then follows normal identity/display/Start ordering.
The DE25 implementation delegates to its owned per-base mapping path. Other
platforms and programmers refuse the operation by default.

The programmer's internal cold-start entry point owns its CSR mapping, rather
than borrowing the process-wide computer mapping. It constructs a fresh
`LinuxMmio` and the allowlisted `De25PrMmio` only after successfully applying the
full base. The mapping spans the containing OS page; only the eleven declared
PR reads and two command writes are reachable. Each access revalidates the
maintenance lease, absolute deadline, exclusive overlay directory and exact
applied base bytes/status. Once the initial persona is known, its overlay is
checked too. No guarded access can continue after its first error.

The serialized programmer owns that mapping until startup completes or fails.
It explicitly closes it before returning and checks the deadline afterward.
`LinuxMmio::Close` ends access permanently, unmaps/closes once, and retains any
cleanup error; destruction does not retry it. An uncertain cleanup poisons the
programmer and retains both images, just like a programming/control failure.
The borrowed-CSR overload and syscall injection are test-only and absent from
the production archive. This supplies resource lifetime and software bounds,
without qualifying physical clocks/bridges. The explicit build flag and matched
kernel gate control dispatch to this backend.

`LinuxDe25FpgaManager` implements `FpgaManager` for the selected
`de25_hps_first_v1` computer and `de25_linux_menu_v1` application profiles.
The shared registry pairs these only with the DE25 platform. Cyclone V refuses that enum before its
first register/boot-layout access; the DE25 adapter refuses Cyclone V profiles.
This supplies the programming transport for the existing lifecycle, not another
runtime, daemon, profile table or network API.

The caller serializes physical transitions, quiesces its previous core and
retains the existing DE25 maintenance lock. A duplicate descriptor holds that
same lease. The adapter requires the FES owner board/kernel, root-only owner
node and an initially empty firmware search override. The image assembler certifies the
exact retained-programming source patch and extracts the linked kernel notes;
the runtime verifies the actual running note digest against that receipt.
An older kernel with the same release string cannot satisfy this contract.

The fixed overlay targets `/fpga-region` and carries only the fixed firmware
name and completion timeout. It creates no device, DMA grant, bridge list,
clock or topology override. Firmware is copied from the retained descriptor
using bounded-memory reads, synced, made read-only and closed before the kernel
opens it. A private overlay name and exclusive staging file refuse other
loaders and symlink/pre-existing staging collisions. The pinned configfs binary
attribute buffers writes and invokes programming on release. An owned worker
writes and closes it once; only completed submission permits the caller's
deadline, `applied` and `operating` checks. The worker owns copied overlay bytes,
the descriptor and a duplicate of the existing physical flock. It captures no
manager state. A timed-out caller poisons its context, retains staging/search
state and returns without waiting for a blocked write or close. Destruction of
that manager cannot release the worker's lease or invalidate its input. The
worker retains the lease until the syscall actually retires; it performs no
retry, reset, cleanup or core publication. Completion waits use short steady
clock intervals bounded by the original deadline, avoiding an overflowing
steady-to-realtime conversion in the target C++ library for distant deadlines.

The staging directory is `/run/fes-de25-firmware`, owned by root with mode0700;
no factory-root write is required. After closing the retained firmware copy,
the adapter sets and verifies the kernel firmware search override to this
directory, ahead of the standard `/lib/firmware` locations. Checks during
submission require this context's exact override. A successful completion or
failure before submission restores and verifies the empty value. Failed
override restoration poisons the context; uncertain submission retains the
override and file so a late firmware request can still resolve its bytes.
Destruction does not clear that retained lookup. Foreign overrides and
unverified inherited overlay/staging files remain inadmissible to a new context.
The adapter also refuses the fixed RBF name in all four standard firmware
search locations, so an error opening the private copy cannot select a stale
fallback. Search-parameter checks accept only the exact value and its single
sysfs display newline; a newline stored in the path is not normalized away.

Within a successful context, replacement verifies the retained outgoing overlay
bytes/status before removing it, independently of the incoming profile. Any uncertainty after removal or submission
permanently poisons the context and retains files/configuration. No retry,
rollback program, destructor unload or close-as-drain operation exists. Diagnostic
contexts refuse old overlays. Production restart recovery is described below. An explicit idle shutdown is separate from
destruction: it verifies the retained overlay, applied/operating state and the
staged firmware's size, permissions and SHA256 before removing either. Removal
failure poisons the context without a retry. The submission deadline bounds the
caller; it cannot cancel a stalled kernel callback, secure call, shared-service
mutex or SoC-wide failure. Lease retention is within the living process, not a
claim of protection after process death. Physical failed-upload containment and
allocated-DMA qualification remain separate open gates.

Production construction supplies the existing allocation adapter and the same
trusted package roots to the programmer. A fresh programming context may abandon
an inherited allocated MENU or standard ZX81 configuration only when its exact
overlay is applied, the manager is operating, and the root-owned read-only staged
RBF matches a fully opened, hash-checked compatible package in those roots. The
scan recognizes factory package IDs and the agent's existing ID plus 32-character
hex staging suffix; both still require the manifest/content-derived package ID,
payload digest, no-symlink admission and exact board contract. Malformed publication
names and mismatched content remain refused. The outgoing package supplies the
expected build identity; the incoming MENU may be
different. Firmware-only profiles, missing packages, foreign overrides, changed
bytes and incomplete submissions remain refused. No restart ownership database
is introduced.

Before retiring a retained standard computer, production uses its existing
shared driver's `EnsureRetainedZx81TapeSaved` to identify the outgoing package
live and apply the same snapshot check as `EnsureZx81TapeSaved`. Fresh-start
discovery still requires empty media; this abandonment guard permits the retained
cassette to remain loaded without discovering or adopting an active session.
An unknown mailbox or dirty SAVE snapshot refuses recovery
before allocation retirement or programming; the existing snapshot remains
unacknowledged. Missing SAVE admission is also rejecting. A successful query
allows abandonment of the lost session, not restoration of its ownership.

The allocation adapter first checks ABI3 and cached owner identity, geometry and
health. A retained grant must have REVOKED set and only known state bits, so old
peers cannot publish again. File release may leave EXPOSED, UNCERTAIN or PENDING
while its first STOP snapshot still has outstanding traffic. The adapter asks
the same kernel owner to finish its serialized STOP/drain/CLEAR; EAGAIN waits
within the existing retirement deadline. The kernel independently rechecks the
old epoch, identity and hardware drain before releasing exposure. A real error,
late completion, clock fault, underflow or identity mismatch remains a sticky
recovery failure. Cached flags never authorize programming. OWNER_IDLE must still pass
within the existing retirement bound; absence of a grant still requires
OWNER_IDLE and never authorizes REAP of an unidentified allocation. The bound
cannot exceed ordinary allocation retirement. No old frame is acknowledged,
allocation retirement issues no new allocation or GP command, and peer references cannot be
dismissed by userspace closure. Failure remains sticky in that context.

After this independent retirement proof, the programmer rechecks the outgoing
package and uses its existing verified configuration release, including another
staged-byte hash and exact overlay/status check. It then makes the incoming
programming attempt through the ordinary path. A post-retirement failure poisons
the context and retains the remaining artifacts without replay. Recovery discards
the lost process and guest session; it does not resume or adopt that session.
Software regressions exercise these boundaries. The
[native source-7688e7301 proof](../../docs/validation/2026-11-04-de25-standard-zx81/README.md#native-lost-process-recovery)
records idle/active runtime exit recovery and independently checked recovery
after one agent exit. All stay in the same boot and finish with a fresh ZX81
session and normal Stop/MENU. Its failed initial agent recorder is retained;
this does not qualify uncertain hardware, dirty SAVE loss or session resumption.

The [2026-10-31 physical programmer diagnostic](../../docs/validation/2026-10-31-de25-runtime-programmer/README.md)
records two known-core loads and BASIC7 at the selected C++/kernel bytes. It
does not admit the production factory or qualify failure/DMA recovery.


The MENU programming profile selects `De25OverlayProfile::allocated_scanout`;
the computer profile selects firmware-only. This choice comes from the checked
package/profile, rather than a constructor option or inferred RBF contents. It adds only a `scanout` child
with compatible `fes,de25-linux-dma-scanout` to the existing region overlay;
the permanent owner's POST_APPLY notifier validates the control guard and
claims the epoch before allowing allocation. The computer firmware-only overlay
is unchanged. This option supplies no address, DMA grant, supplier or topology
property and does not request owner REAP or grant normal runtime admission.
Unknown selections are refused before any staging/mount/programming mutation.
Exact selected-overlay replacement checks, inherited-overlay refusal and sticky
uncertainty apply to both selections. The [initial allocated-scanout trial](../../docs/validation/2026-11-01-de25-allocated-scanout/README.md)
retains the AXI response failure and guarded recovery. The later
[exact-artifact DMA display diagnostic](../../docs/validation/2026-11-01-de25-read-ahead/README.md)
corrects raw HPS stream/security wiring and read concurrency. It displays three
kernel-allocated frames with matching captured patterns, then repeats after an
ordinary software reboot and fresh Linux FPGA load, without pulling power.
The trace verifies full allocation unmap and cleanup. This demonstrates the
named diagnostic and recovery after known quiescence; broader security/reset,
production MENU integration and timing acceptance remain open.

## DE25 persistent HDMI+PR shell runtime

`OpenDe25HdmiPrShellBundle` (`src/native/de25_hdmi_pr_shell.cpp`) owns raw
directory and descriptor opening for sealed `de25-hdmi-pr-shell-v1` bundles
(read-only, `O_NOFOLLOW`, SHA-256 `Recheck()`, STA timing admission, POF0
validation, optional `signature.json` Ed25519 metadata/digest validation, and
trusted-root confinement + `expected_package_id` enforcement when called via the
daemon `ProductionHardware` overload across
`/usr/share/mister-runtime/hdmi-pr-shells`,
`/run/fogcast/fesdata3/hdmi-pr-shells`, and
`/tmp/fogcast-development/hdmi-pr-shells`).

Bundle admission requires `manifest.json` `format` 2, the bundle schema version.
The `de25-hdmi-pr-shell-v1` contract name is separate and unchanged. This is a
breaking change: format 1 manifests are refused unconditionally with
"bundle manifest format 1 is no longer accepted". Format 2 derives
`control_build_id` from the static shell identity: it is the first 32 hex digits of SHA-256("fes-de25-hdmi-pr-static-control-v1" || 0x00 || canonical_json(static_shell)), where `static_shell` records the static shell inputs, Quartus tool identities and static build parameters, and leaves out persona-only files, persona tooling, the revision and the persona selection. Format 1 derived `control_build_id` from the full `build_id`, so a
format 2 bundle is also refused when its `control_build_id` does not match its
`static_shell`. The reader also checks that `static_shell` is a projection of
`build-inputs.json`. Existing sealed format 1 bundles, including any format 1
bundles cited as kit evidence in the support matrix, must be rebuilt with the
current producer and re-signed before this runtime admits them. There is no
migration or compatibility path for format 1. FogCast `internal/hdmiprshell` and
FesOS `prshell` apply the same rule. See
`sources/misteross/boards/de25nano/hdmi_pr_shell/README.md` for the schema.

`De25HdmiPrShellSession`
(`src/native/de25_hdmi_pr_shell_session.cpp`) holds no raw file or MMIO
descriptors and orchestrates:

1. `Start`: programs `shell.core.rbf` and `persona_idle.rbf` (`0xc0030001`) via
   `FpgaManager::ProgramTwoTierSlot`, then binds/activates/configures/enables
   persistent 720p60 scanout through `De25ShellScanout` (`LinuxDe25MenuShellScanout`).
2. `SwitchPersona` / `StopToIdle`: quiesces any running guest core via
   `FesGp` (`FesGpTransport::de25_pr_bridge` over `De25PrBridgeMmio` at
   `0x20010300`, reading `old_ack` from `0x04` and checking `!pr_frozen_q` at
   `0x08`), freezes `fes_pr_control` and calls `De25HpsWindow::ReleaseAfterQuiesce`
   if an HPS DDR window is open, then hot-swaps the PR slot through
   `ProgramTwoTierSlot`—invoking `before_resume` (`De25HpsWindow::Open`) while
   `fes_pr_control` is verified frozen before `PR_RESUME`—without revoking
   live HDMI scanout on healthy transitions. If persistent scanout hit a
   recoverable transient underflow while the outgoing persona was running
   (`De25ShellScanout::NeedsRecovery()`, backed by
   `LinuxDe25Menu::CanRecoverTransientUnderflow()`), `SwitchPersona` (and
   therefore `StopToIdle`) retires and replaces the scanout allocation
   (`Revoke` -> `Bind` -> `Activate(true, false)` -> `Configure` -> `Enable`)
   strictly after the outgoing HPS DDR window is released (so kernel
   `OWNER_REAP` never revokes a live window) and before the PR swap / new
   window open, incrementing `scanout_recovery_count`. Any failed recovery
   clears `scanout_active` and poisons the session.
3. `Shutdown`: quiesces the active core, freezes/releases any HPS DDR window,
   freezes the PR slot, revokes persistent HDMI scanout, and releases FPGA
   configuration (`ReleaseConfiguration`).

`ProductionHardware` instantiates `De25PrBridgeMmio`, `FesGp(de25_pr_bridge)`,
`LinuxDe25MenuShellScanout`, and `De25HdmiPrShellSession` on DE25 and exposes
`GetHdmiPrShellStatus`, `StartHdmiPrShell`, `SwitchHdmiPrShellPersona`,
`StopHdmiPrShellToIdle`, and `ShutdownHdmiPrShell` through `Runtime::HdmiPrShell`
and the protocol-2 daemon operations (`hdmi_pr_shell_status`, `hdmi_pr_shell_start`,
`hdmi_pr_shell_switch` with optional `firmware_path` for `fes.fabric.firmware-upload` personas such as `spectrum` (16 KiB), `c64` (36 KiB), `pcxt` (73,728 B), `atari_st` (192 KiB), and `apple2` (16 KiB), built-in M20K ROM personas such as `486sx` and `pc286`, plus media-staged Z80 console personas `sg1000` (`0xc003000c`, `fes.application` `1.0` `caps=0x0036`), `coleco` (`0xc003000d`, `fes.application` `1.0` `caps=0x007e`), and `sms` (`0xc003000e`, `fes.simple-computer` `1.0` `caps=0x001f`) which defer `ExecutionRelease` until cartridge commit via `fes.media.blob`/`fes.media.blob-stream`, `hdmi_pr_shell_stop_to_idle`, `hdmi_pr_shell_shutdown`).

The persistent shell consumes the same controller snapshot as a loaded core.
For the `pc286` persona, a switch may also supply a staged ATA image and game
binding. The existing paged ATA server verifies the base, loads its per-game
delta and commits the geometry before execution release. Before replacing the
persona, `FlushSave` freezes and publishes the delta; the server stays alive
until the guest is held and its HPS requests have drained, then stops before
the HPS grant is revoked. A failed
save or uncertain release does not authorize discarding the active disk.
GP personas receive the button bits. The Dreamcast driver also consumes the
stick coordinates. Detach sends neutral input before retiring the writer.
A callback retained from a detached persona cannot write to its driver.
Before `StartHdmiPrShell` programs the persistent shell,
`NativeHardware::QuiesceIdleForPersistentShell` retires active DE25 MENU
scanout/configuration while preserving the configured MENU identity so
`Shutdown` and `Stop` restore idle MENU via `LoadIdle`. Any Tier-2 transition
(`LoadCore`, `LoadContainedDevelopmentRBF`, `ConfigureMenuPackage`, `Stop`,
`RecoverIdle`) tears down an active persistent shell automatically first.

## DE25 computer driver integration

`De25ComputerCoreDriver` consumes the existing atomic client through the shared
CoreDriver lifecycle. It requires exactly computer ABI1.0, the three required
video/HID/ZX81-tape1.0 interfaces and the selected nonzero build identity before
control. Context core/build changes refuse lifecycle calls. BeginSession clears
selection only; it cannot reset sticky protocol uncertainty. Start records that
an uncertain release may have executed. Launch tape binding holds execution;
live replacement never sends an execution/reset command.

CoreDriver has optional rejecting HID/basic-media operations. FesGp overrides
preserve its implementation, and NativeHardware routes these calls through the
active driver. CoreDriver also owns optional unit-media observation/insert/eject operations;
NativeHardware consults the active driver before snapshotting or ejecting a
unit. The DE25 implementation exposes only the live limits/state proven during
identity. The DE25 capabilities branch publishes that selected driver's live media units
before returning, so the agent can bind unit 0 after Start. An idle or MENU
driver exposes no computer units. Its bounded BRAM-tape snapshot is read under
the operation deadline; insertion never resets execution. Successful completion records ready/empty,
while transport uncertainty records loading and permits no cleanup/replay.
The BRAM contract has no tape-write bit, so its unit is not saveable. FesGp
retains its existing unit transfer/recovery behavior through overrides.

The DE25 driver now has separate de25_core_driver source/header files, leaving
the pure protocol consumer independently linkable by RTL proofs and maintenance
CLI. The production archive requires the driver object. The metadata checker and driver registry require explicit `NativePlatform::de25_nano`
selection and the generated DE25 profile/device row. The default stays DE10;
foreign profiles, including contained development, do not resolve on DE25.
One contract validator is shared by preflight and live Identify; it requires
format2, ABI1.0, selected nonzero128-bit build, and exactly the required
video/HID/tape interfaces.

`NativeHardware` retains an explicitly selected platform and passes it to each
package compatibility and registry check, including activation rechecks. DE25
capabilities contain the BRAM computer and allocated MENU application
profiles/interfaces when their drivers/adapters are supplied, with no ROM
linking, boot-latched DDR or contained-development claims. Core video uses the
`CoreVideoBringup` interface: the fixed Linux I2C recipe supports DE10, while
`De25VideoBringup` asks the selected core driver for observed readiness without
transmitter writes. MENU never probes the computer endpoint. A backend/platform mismatch is refused during admission
and before replacement quiesce. Both managed profiles reach video setup and
selected-driver Start; unsafe Identify failures retire the active identity.
DE25 video quiesce has no separate hardware mutation; the selected driver's
HOLD fences the CPU. It does not claim to blank the transmitter. The current
Cyclone V splash recipe is refused on DE25 before any input, video or FPGA
mutation. The selected MENU package supplies idle startup; safe restart adoption and
native factory/MENU acceptance remain open. Scripted-register and selected-driver
regressions are software evidence. The [2026-11-01 shared-lifecycle diagnostic](../../docs/validation/2026-11-01-de25-shared-lifecycle/README.md) runs this actual driver/video backend through two NativeHardware package loads, BASIC7 and software reboot; that earlier result does not accept the new factory or normal idle/MENU path.

### Nintendo DS image preparation

The DS simulation and host share the [direct entry image](src/native/de25_nds_image.hpp)
and [streaming uploader](src/native/de25_nds_stream.hpp). These headers have no
device or filesystem ownership. The caller supplies an immutable, bounded
file, a clock and the register resource. The uploader checks the loader version
and both stopped ports before sending LOAD. It transfers and reads back the
card in 16 KiB chunks and checks each region, including BIOS slots, before
returning. It never issues RUN or STOP. A failed transfer leaves execution held.
The caller owns the grant, the deadline and any save transaction.

The four boot ID words use the [DS header capacity](https://mgba-emu.github.io/gbatek/#ds-cartridge-header)
at offset `0x14`. A trimmed card can report its full capacity. If the
declaration is outside 8 to 512 MiB or the file is larger, the host uses
the smallest power of two in that range that fits the file. Only the
[chip size byte](https://mgba-emu.github.io/gbatek/#ds-cartridge-protocol)
changes. The loader still transfers the original bytes and exact length.

The host checks both [firmware settings records](https://mgba-emu.github.io/gbatek/#ds-firmware-user-settings)
before copying either to boot RAM. A valid record has a matching CRC16
over its first 112 bytes and a 16-bit counter in the range 0–127. With
two valid records the second wins only if its counter follows the first
modulo 128. A single valid record wins regardless of its counter. If
neither passes, direct entry sets the bad-settings word at `0x027ff864`
and supplies the built-in profile. The SPI flash stays byte-for-byte intact.

The host snapshots the two calibration points when it loads the user
profile. Both supplied firmware and the built-in SPI profile count
screen coordinates from (1,1). The host subtracts one from each
coordinate before interpolating over zero-based LCD pixels. The native
loader builds its two ADC tables from that snapshot. The simulator uses
the same points even if the guest reuses its settings area in main RAM.

The [ARM entry stubs](src/native/de25_nds_bootstrap.S) are original source.
With ARM bare-metal binutils on PATH, run `python3 tools/de25_nds_bootstrap.py`
from this directory to compare the assembled bytes to the header. Use
`--write` to regenerate the header after editing the assembly. The runtime
build needs no assembler. The DS family checks the stubs when building its
homebrew diagnostics.

### Nintendo DS launch and persistence

A local Protocol 2 `load_nds_core` request supplies an admitted package
(`package_path`, `package_id`), an absolute `image_path` and an explicit
`save_bytes` capacity. Valid sizes are 512, 8192, 65536, 262144, 524288
and 1048576 bytes. Callers may supply `firmware_path` and a matched
`bios7_path`, `bios9_path` pair. They must provide their own files.
The host validates the direct-entry image before retiring a running
session. A generic launch cannot supply a DS cartridge.

The required `fes.fabric.de25-nds-loader` 1.0 register block at offset
`0x10800` from the peripheral base has a dedicated MMIO owner. The GP
mailbox owns identity and execution release. After identity and window
grant, [De25NdsLoader](src/native/de25_nds_loader.cpp) uploads while
execution is held. Only after GP start does the loader issue RUN and
verify the session. Guest RAM and media reside in FPGA LPDDR4 Bank B.
The HPS DDR window serves frame and audio capture. The package must declare
the optional native capture interface to present the two panels.

For a DS session with required `fes.gamepad.ports` 1.0, `NativeHardware`
routes each `set_controller` snapshot to [De25NdsLoader](src/native/de25_nds_loader.cpp).
The loader holds one snapshot per port for this guest. It combines both
with the diagnostic keys, keeps the lid and pause bits and writes only
the Keys register at offset `0x20`. Keyboard HID remains on GP and the
board combines it with the loader input. Taking launcher focus releases
both pads and lifts the pen. A new guest starts with neutral controls.

Omit both `data_root` and `game_id` for volatile play. For a persistent
session the caller supplies an existing absolute data root and the library
game identity. During admission the runtime opens the root without following
links, creates `<data_root>/fes.nds/<game-data-digest>/` when needed
and syncs each parent. The 64 lowercase hexadecimal characters from
`GameDataNamespace("fes.nds", game_id)` fit on VFAT even for a 256-byte
game ID. During admission the runtime hashes the entire open card in
bounded reads. Within the game directory each card has its own raw
`<card-sha256>.bin` file, using the lowercase SHA-256 of exactly the
card bytes. Replacing a card at the same library path leaves the original
save available when those bytes return. Package and system image changes
do not select a different save.

The runtime retains the title directory descriptor through staging.
It locks that directory before rechecking the file length and loading
the latest bytes, and holds the lock through publication. A different
capacity for a saved card is rejected. An erased first boot leaves no
file, so the capacity can still be corrected. Erasing an existing save
publishes the erased bytes at the original capacity.
On stop or replacement the loader stops the guest, waits for drain and
reads the backup. It checks for changes to the previous save and syncs
a complete replacement before rename. It then verifies and syncs the
published file at its new VFAT directory entry before syncing the directory.
A retry in the same process reuses the captured bytes. A pending save blocks quiesce and window withdrawal.
Orderly DE25 daemon shutdown asks the running DS session to stop after
the socket workers have exited. A failed stop is reported. Unexpected
process death or power loss can lose progress since the last stop.

## DE25 PR-control diagnostic

`De25PrControl` is a separate internal diagnostic protocol consumer. Its caller
owns bounded, ordered full-word register I/O and a validated persona
configuration callback. The controller verifies the selected 128-bit base,
uses strictly increasing command sequences, waits for positive freeze/drain
completion, and validates the base again before an identity-probed resume.
No callback runs before confirmed freeze. Read/write/configuration ambiguity,
unexpected state/sequence or deadline failure prevents further commands and
requires a fresh external recovery/identification epoch. This path is not
constructed by the production factory or exposed by the runtime daemon.

`De25ProgrammingOverlay` defines separate static-startup base and initial-persona
formats for the default-off kernel candidate. The base targets `/fpga-region`,
declares the deferred-owner marker and adds an empty `fes-expansion` FPGA region.
The persona targets only that child, declares `partial-fpga-config` and names
`fes-runtime-persona.rbf`; the base retains `fes-runtime-core.rbf`. Both keep the
ordinary fixed completion budget. The existing firmware-only and allocated
overlay bytes remain unchanged. These format values are internal preparation;
the current programming-profile dispatch still selects only its existing full
loads. `LinuxDe25FpgaManager::ProgramStatic` adds the cold two-load lifecycle in
that same physical owner. Its selection must come from an admitted descriptor;
it validates both digests and fixed identities before programming. It closes
the staged persona writer, loads a new full base and verifies its selected
control build, cold frozen state, zero completed sequence and empty persona.
The existing logical PR client then freezes, invokes the configfs child-load
callback and verifies the selected persona before resume. A fresh logical
controller is constructed for each full base epoch. The caller must keep guest
execution held and defer display allocation/ordinary Start until success.

Successful contexts retain both exact overlays and immutable payload hashes.
Every subsequent selection performs a full release and new base load. Release
checks both identities before any removal; it removes child then parent and
checks the deadline between those opaque operations. The permanent kernel
owner still vetoes removal while client mappings or uncertain DMA remain.
Partial writes, close/status/search errors, control ambiguity, late completion
or removal failures poison the same context, retain images and forbid retry or
cleanup that assumes a drain. An unknown inherited pair is never adopted.
The file staging and root/child verification share the ordinary programmer's
helpers; there is no new daemon, programming profile or userspace DMA API.

Package admission, a matching flag-enabled kernel, production construction of
the protected ordered/bounded PR backend and exact-artifact physical acceptance
remain required before production selection or a hardware claim.

`De25PrMmio` is the narrow address/permission adapter for that borrowed backend.
It adds the generated peripheral offset to the shared architectural lightweight
base (`0x20010700` on DE25), brackets accesses with ordering barriers and admits
only eleven protocol identity/status reads and ARGUMENT/COMMAND writes.
Misalignment, unrelated/absolute/wrapping offsets and null output pointers fail
before the underlying mapper is called. It opens no device at construction and
does not make a blocked physical access interruptible. Runtime construction
and the clock/bridge lifetime proof remain separate requirements.

Static startup also requires `de25-cold-persona-retained-v1` from the same
root-owned receipt whose notes match the running kernel. Missing, malformed,
duplicate or different contracts refuse before image or PR-register effects.
The opt-in kernel producer and image constructor bind this declaration to the
actual embedded kernel configuration. Ordinary kernel receipts omit it; the
existing full-load path remains available without a static declaration.

For the two-tier persistent HDMI+PR shell (`de25-hdmi-pr-shell-v1`),
`LinuxDe25FpgaManager::ProgramTwoTierSlot` (status observable via
`TwoTierStatus()`) requires `hdmi_pr_shell_contract` == `de25-hdmi-pr-shell-v1`
in `/usr/share/fes/kernel-modules.json`, emitted by `scripts/de25_kernel_platform.py`
and `scripts/de25_owner_image.py` when static-expansion is built in. On cold
entry or base change, it stages `fes-runtime-persona.rbf`, releases any prior
full/partial configuration, loads the base with `De25OverlayProfile::persistent_hdmi_pr_base`
(`fes,de25-linux-hdmi-pr-shell` plus empty `fes-expansion`), verifies the
untouched frozen `De25PrControl(..., allow_core_personas=true)` identity, and
applies the initial child persona. Subsequent cores sharing the same admitted
`base_sha256` and `control_build_id` hot-swap `fes-runtime-persona` in place
under `De25PrControl::Reconfigure` without releasing `fes-runtime` or tearing
down live persistent HDMI scanout, while the kernel blocks both PR swap when an
HPS DDR window is leased and new window acquisition throughout `PRE_APPLY`..`POST_APPLY`.
Full-FPGA exceptions (such as `de25-linux-dreamcast-v1`) tear down child-then-base
via `ReleaseConfiguration` once HDMI drains and reload cleanly through
`Program`; production `NativeHardware` package/daemon dispatch remains separate
and closed pending managed Kit D25 exact-artifact qualification.

## Dreamcast GD-ROM command aborts

The guest can stop G1 DMA before a sector finishes and write ATA NOP
(`0x00`) to the command register at `0x005f709c`. The drive leaves its data
phase immediately. The mailbox completion then discards a staged word
that G1 has not accepted. The consumed count still includes every word
that crossed the interface before the command.

After the normal command delay, the drive sets ABRT and CHECK and requests
an interrupt. A primary status read acknowledges it. Alternate status
leaves it pending. The disc stays mounted and a new packet starts a fresh
transfer. Software reset and device reset take precedence over NOP.
Opcode zero inside a packet still means TEST UNIT READY.

## Dreamcast memory fault recovery

The DE25 Dreamcast disc worker samples the loader status at a 5 ms interval
between GD-ROM polls, including while the drive is idle. Each sample selects
the status address under the register lock. Some development images also
use this cursor for framebuffer readback. The runtime owns the cursor
throughout play. An independent reader can interleave with a status sample.
The worker releases the register lock before reporting one fault for its
generation and exiting.
Protocol 2 exposes the fault during MENU programming and retains it at idle
as `io_failed` in phase `transport`, with expected `dreamcast_memory_ok`
and observed `dreamcast_memory_fault`. Failed recovery keeps the same markers
on `idle_failed` in phase `recovery` and blocks launch. A lost RUN indication
has its own `dreamcast_running` and `dreamcast_status_lost` markers so that
FogCast can confirm input retirement after a successful return to idle
without diagnosing a memory fault.

The loader's memory error stays latched across STOP. Only a STOP receipt
can accept ready and held with that bit set (5) as well as clean held (1).
Running (3 or 7), lost readiness, invalid reads and timeouts cannot authorize
replacement. The ordinary fault worker retires the core, drains the display
and reprograms MENU. A fresh explicit launch reopens the media, programs the
core, clears WRAM and wave RAM, verifies the firmware and checks clean loader
status before RUN. Each installation permits at most one start attempt.

## Dreamcast framebuffer diagnostics

The local protocol 2 operation `dreamcast_framebuffer` requires
`runtime_instance`, `package_id` and `expected_generation` from current
status. Only a running `fes.dreamcast` development session can queue a copy.
The runtime releases its lifecycle lock while waiting and checks the same
identity again before returning the image. Success includes one sealed
memfd with a binary P6 PPM in RGB byte order. Failure returns no descriptor.
The request has no address, output path or write operation.

The driver accepts one outstanding field. The disc worker checks status at
both ends of the copy, selects FBR1 at cursor 28, and reads control, size
and source from 12, 16 and 20. The first read latches one field's metadata.
Only an enabled, aligned RGB565, packed RGB888 or XRGB8888 layout wholly
within 8 MiB of VRAM is accepted. Between disc polls the worker selects the
next address again and reads up to 96 words under its register lock. Stop
and faults discard unfinished copies. A copy has a three-second deadline.
A field is a live read, so its contents can tear. Pausing through the
controller can help with stills. The reader competes for bank B bandwidth.

The separate `menu` diagnostic is usable after restoring the baseline
runtime. It obtains the existing per-frame MENU grant, checks the kernel's
displayed slot and completed sequence, copies that slot with a read-only
mapping, and releases it before returning the image. Two initial black
publications precede presenter sequence one. The client never reserves a
back slot or commits a frame. Both paths are local diagnostics.

## DE25 diagnostic register client

`De25Computer` is a separately instantiated protocol consumer for the generated
`fes.fabric.de25-computer` register map. It reuses the abstract `Mmio` and
`Clock` interfaces with resource-relative offsets. The client owns no Linux device opener or independent daemon operation;
its selected driver and production binding supply MMIO/lifecycle ownership.
Its software proofs include scripted-register tests and the native/AArch64
DE25 ZX81 co-simulation in `misteross/boards/de25nano/zx81/hps/client_proof.py`.
That test connects the actual client to the endpoint/machine RTL, with explicit
simulation-time advances and separately labeled observation/transport faults.
The production factory binds the same client only after the explicit DE25
board/lease/kernel/owner checks above; it does not expose a second control API.

The client requires an explicit nonzero 128-bit build ID, bridge identity and
version, exact `fes.computer` identity/capabilities, and live ZX81 tape limits
before controls are available. This diagnostic advertises fixed video, HID
keyboard and read-only ZX81 tape delivery; extra capabilities are refused.
Unlike the Cyclone V GP transport's old-toggle preload followed by a toggle,
each DE25 exchange performs exactly one ordered full-word GPO write. It checks
ready/fault and idle request/ACK consistency before writing, verifies the held
payload, polls coherent full-word GPI, then checks busy, held payload and fault
again before accepting completion.

Calls serialize on one client mutex. The caller must exclusively own and keep
the register backend alive; no resource lifetime or board qualification is
inferred from a successful identity. An ACK has at most 100 ms, bounded by the
caller's absolute clock deadline and a monotonic wall deadline. The complete
operation mirrors the caller's remaining deadline into wall time with a
120-second cap, so a stopped injected clock cannot extend it indefinitely.
Backward clocks, late ACKs, malformed GPI, a changed held payload, MMIO failure
or transport fault poison the client permanently. It exposes no clear/realign
or retry operation. A backend that blocks inside a bus access cannot be
interrupted by these software deadlines; bounded hardware access is a future
binding requirement. Known acknowledged command rejection remains a healthy
link, with invalid-state reported as busy, and is not retried automatically.

Hold/run return only after a zero-data success acknowledgement. HID snapshots
write all nine validated rows, including neutral state, then allow two wall
milliseconds for the keyboard mapper's nominal settling interval within the
operation deadline. Tape delivery uses generated CRC32 constants, bounded
1..512-byte chunks, little-endian packed words with zero odd-byte padding, and
requires MediaInfo ready after commit. Eject requires empty state afterward.
The caller owns stable payload bytes for the duration of the call. A failed
transfer is reported without automatic commit/eject/replay or execution release.
These checks establish software protocol behavior, not firmware/MMIO/reset or
physical keyboard/tape/display acceptance.

The separately invoked `de25-computer` maintenance CLI wraps `LinuxMmio` with
resource-relative access checks and ordered barriers. Before any register
access it requires AArch64 Linux, root, the FES DE25 rootfs/model, the exact
selected boot UUID and an explicit CPU resource base. It acquires a cooperating
exclusive lock, checks endpoint ID/version, and uses `De25Computer` for control.
The probe operation makes no control writes. This utility does not construct
production hardware or establish programming, reset fencing or package support.
Its MMIO mapping cannot interrupt a stalled bus access, so it is confined to
an exclusively owned, externally verified configured diagnostic epoch.

## Dreamcast GD-ROM command aborts

The guest can stop G1 DMA before a sector finishes and write ATA NOP
(`0x00`) to the command register at `0x005f709c`. The drive leaves its data
phase immediately. The mailbox completion then discards a staged word
that G1 has not accepted. The consumed count still includes every word
that crossed the interface before the command.

After the normal command delay, the drive sets ABRT and CHECK and requests
an interrupt. A primary status read acknowledges it. Alternate status
leaves it pending. The disc stays mounted and a new packet starts a fresh
transfer. Software reset and device reset take precedence over NOP.
Opcode zero inside a packet still means TEST UNIT READY.

## Package lifecycle

## DE25 PR-control diagnostic

`De25PrControl` is a separate internal diagnostic protocol consumer. Its caller
owns bounded, ordered full-word register I/O and a validated persona
configuration callback. The controller verifies the selected 128-bit base,
uses strictly increasing command sequences, waits for positive freeze/drain
completion, and validates the base again before an identity-probed resume.
No callback runs before confirmed freeze. Read/write/configuration ambiguity,
unexpected state/sequence or deadline failure prevents further commands and
requires a fresh external recovery/identification epoch. This path is not
constructed by the production factory or exposed by the runtime daemon.

## DE25 diagnostic register client

`De25Computer` is a separately instantiated protocol consumer for the generated
`fes.fabric.de25-computer` register map. It reuses the abstract `Mmio` and
`Clock` interfaces with resource-relative offsets. There is no Linux MMIO
constructor, physical base, daemon operation or platform/profile admission for
this client. Its callers are scripted-register unit tests and the native/AArch64
DE25 ZX81 co-simulation in `misteross/boards/de25nano/zx81/hps/client_proof.py`.
That test connects the actual client to the endpoint/machine RTL, with explicit
simulation-time advances and separately labeled observation/transport faults.
The production factory and its exact ARMv7/DE10 guard above are unchanged.

The client requires an explicit nonzero 128-bit build ID, bridge identity and
version, exact `fes.computer` identity/capabilities, and live ZX81 tape limits
before controls are available. This diagnostic advertises fixed video, HID
keyboard and read-only ZX81 tape delivery; extra capabilities are refused.
Unlike the Cyclone V GP transport's old-toggle preload followed by a toggle,
each DE25 exchange performs exactly one ordered full-word GPO write. It checks
ready/fault and idle request/ACK consistency before writing, verifies the held
payload, polls coherent full-word GPI, then checks busy, held payload and fault
again before accepting completion.

Calls serialize on one client mutex. The caller must exclusively own and keep
the register backend alive; no resource lifetime or board qualification is
inferred from a successful identity. An ACK has at most 100 ms, bounded by the
caller's absolute clock deadline and a monotonic wall deadline. The complete
operation mirrors the caller's remaining deadline into wall time with a
120-second cap, so a stopped injected clock cannot extend it indefinitely.
Backward clocks, late ACKs, malformed GPI, a changed held payload, MMIO failure
or transport fault poison the client permanently. It exposes no clear/realign
or retry operation. A backend that blocks inside a bus access cannot be
interrupted by these software deadlines; bounded hardware access is a future
binding requirement. Known acknowledged command rejection remains a healthy
link, with invalid-state reported as busy, and is not retried automatically.

Hold/run return only after a zero-data success acknowledgement. HID snapshots
write all nine validated rows, including neutral state, then allow two wall
milliseconds for the keyboard mapper's nominal settling interval within the
operation deadline. Tape delivery uses generated CRC32 constants, bounded
1..512-byte chunks, little-endian packed words with zero odd-byte padding, and
requires MediaInfo ready after commit. Eject requires empty state afterward.
The caller owns stable payload bytes for the duration of the call. A failed
transfer is reported without automatic commit/eject/replay or execution release.
These checks establish software protocol behavior, not firmware/MMIO/reset or
physical keyboard/tape/display acceptance.

The separately invoked `de25-computer` maintenance CLI wraps `LinuxMmio` with
resource-relative access checks and ordered barriers. Before any register
access it requires AArch64 Linux, root, the FES DE25 rootfs/model, the exact
selected boot UUID and an explicit CPU resource base. It acquires a cooperating
exclusive lock, checks endpoint ID/version, and uses `De25Computer` for control.
The probe operation makes no control writes. This utility does not construct
production hardware or establish programming, reset fencing or package support.
Its MMIO mapping cannot interrupt a stalled bus access, so it is confined to
an exclusively owned, externally verified configured diagnostic epoch.

## Package lifecycle

The package inspector reads format 4's two named ROM sources and sealed map
with its separate identity domain. Physical admission still requires a linked
load before that format can be activated.
The production adapter forwards both single-source and two-source bitstream
attachment to `NativeHardware`, which validates the receipt and retains the
programmed file before any physical transition.

Package activation admission checks the exact sealed descriptor, digest,
board, programming profile, ABI and required interfaces before programming.
Owned descriptors and retained file descriptors cross the mutation boundary;
payload and composition identities are rechecked immediately before use.
Only `fes-gp-v1` packages activate. The contained profile is diagnostic-only.

Replacement stops and neutralizes old input, quiesces HDMI and the outgoing
driver, then programs once. Ambiguous quiesce is not repeated. FPGA-manager
containment and control readback remain bounded. Every program contains the
bridges and resets the SDR FPGA ports (`FPGAPORTRST` `0`) before configuration.
After user-mode readback, `fes-gp-v1` releases only the bridge reset (`0`) and
L3 remap (`0x19`). `development-contained-v1` stays contained, including
splash, idle, and raw development RBFs. The ports leave reset only for a
package that requires `fes.memory.hps-ddr` 1.0 on a boot whose U-Boot core
latched the shared layout. The FPGA manager learns that from the SDR mirrors
before its first program in a boot and records it under `/run`, and the
interface is advertised and admitted only then. After identity proves
capability bit 8 and before execution release, the FPGA manager reads the SDR
mirrors `CPORTWIDTH` through `PORTCFG` and writes `FPGAPORTRST` `0x3fff` only
when every FPGA field equals the shared layout. A mismatch fails activation as
`core_mismatch` (phase `identity`), naming the register with observed and
expected values; an MMIO failure or expired deadline is `program_failed`
(phase `programming`). Both leave the ports in reset. A programming/activation
fault receives at most one defined-idle recovery. `Stop` does not program again from
`reboot_required`. `recover_idle` is the explicit second `LoadIdle`; if that
also fails, the state stays `reboot_required` and a board reboot is the
remaining recovery. A soft board reboot after FPGA or HPS activity can wedge
the HPS network; hard power is the recovery when `recover_idle` still fails.
The agent requests that board reboot only after a development session is
already `stopping` with `reboot_required`. A readable non-empty idle file is
programmed; only an open failure returns before HDMI quiesce and FPGA
program. See FES [soft-restart Path B](../../docs/soft-restart-path-b.md).

Identity precedes video, input enablement and gameplay release. FES media
interfaces control reset-held startup and release after a successful commit;
`fes.computer` media units permit empty-drive startup unless a writable ST
ROM load explicitly requests initial library media; its complete prepared disk
transfer and ready confirmation then precede the first release.

On a format-6 `fes.core` package, protocol 2 `load_core` and
`load_library_core` can carry the read-only form of `initial_media`.
It contains only `path`, `size`, `unit` (0) and `base_media_id` (SHA-256).
The library's outer `data_root` continues to select core data. This
medium has no game ID or writable disk root. Admission snapshots the file
and checks its digest and slot bounds before programming. After identity,
the GP driver commits the image and verifies ready while execution is held.
The active package keeps its existing persistence policy.

The shared GP response sampler holds the original request after observing its
ACK, waits one microsecond using the monotonic wall clock, then requires two
identical complete GPI samples. A changing response/error payload may settle
within the original exchange deadline (at most 100 ms); sampling never writes
GPO again. Invalid signature/reserved bits, ACK reversion, MMIO failure or
continued instability past the bound poison the exchange. Re-alignment uses
the same read-only sampler and drops poison only on success. A separate wall
bound prevents a stalled runtime clock from extending response sampling.
This software sampling policy does not establish the cause of a physical
failure or qualify a package, runtime image or appliance.

`FesGpTransport::de25_computer` selects the atomic register bridge through the
existing injected Mmio interface. The DE10 default keeps its settling preload;
DE25 sends exactly one toggled word. Each exchange validates the bridge ID and
version, ready/idle state, fault word, initial request/ACK agreement, retained
submission and final idle/fault state. It uses the shared stable response sampler,
with runtime and wall-clock bounds and no command replay. Known acknowledged
rejections preserve the link; uncertainty remains poisoned across BeginSession
and Realign. The ordinary FesGpCoreDriver supplies identity, input, cassette and
SAVE semantics. Production construction selects that same driver for
`de25-linux-computer-v1`, whose standard contract requires allocated
scanout1.1 and the shared session plane in place of reserved HPS DDR. The driver
observes the existing DE25 bridge's idle health and FPGA video-ready bit before
Start. The declared/live PCM capability identifies FPGA-owned audio; Linux does
not run a Cyclone V clock or transmitter recipe. This software path establishes
no standard DE25 hardware acceptance.

The standard contract is the machine a package declares, not its core id, so
a new machine built from served interfaces needs no runtime change. Every
machine declares the shell (video, a keyboard, PCM, session display, the
display plane and scanout1.3, and optionally the controller ports); the
keyboard is HID, or `fes.keyboard.events` in its place. Beside the shell it
may declare any machine interface in `kDe25MachineInterfaces`
(`src/native/de25_core_contract.hpp`), each at exactly its registered version
and required flag, together with the interfaces it extends: cassette SAVE
needs the ZX81 cassette, the snapshot classes follow the Spectrum cassette
and one another (`spectrum-snapshot`, then `-128`, then `-plus3`; all
optional, as on DE10), the Atari ST floppy write and geometry need its
floppy, the PC/XT floppy write needs its floppy, and the HPS DDR window,
memory, ATA disk and paged ATA come together. A Spectrum disk unit needs
exactly one of its optional format controllers. An unknown optional
interface is ignored, as on DE10; an unknown required one is refused. A
machine that declares `fes.fabric.firmware-upload` 1.0 is format 3 with a
sealed firmware requirement. Admission takes whatever image size the package
declares, up to the upload limit; at launch the runtime requires the
endpoint's reported FirmwareInfo size to equal it. A package may declare any
supported `fes.computer` minor from the lowest one its interfaces need (1.1
for capability bits 16..31, such as the PC/XT and pc386 ones), so a compatible
minor rebuild needs no runtime change. The static profile needs the optional
`fes.expansion.zx81-bus` 2.0 and the ZX81 cassette, native PC recording
(`fes.capture.pc386-native`, optional) needs `fes.pc386.machine`, and DE25
native capture (`fes.capture.de25-native` 1.0, optional; permitted on
`fes.computer` 1.0 and 1.1) needs `fes.fabric.de25-hps-window` 1.0.
`NativeHardware::capabilities()` lists the shell and every machine interface
(the window ones only where a window backend exists). Lost-process recovery
picks a retained machine's guard from what it declares: the ZX81 SAVE check
for cassette SAVE, the same unit-0 snapshot check for a writable floppy (a
dirty disk blocks retirement, as a dirty SAVE does), refusal for retained
disk-backed window machines (`fes.pc386.ata-disk` 1.0 or `fes.pc386.machine`),
or identity alone for read-only and capture-only window machines such as DE25
`fes.spectrum`.

`fes.simple-computer` also accepts mid-session `replace_live_media` /
`clear_media` on an active generation without holding execution reset. Tape
loader busy is GP error 4 (invalid state) and rejects with retryable busy.
Clear sends media begin at `MediaEjectIndex`. GP error 2 is invalid index:
cores sealed before that index answer it before they look at `media_busy`.
Clear then repeats control-index begin with argument 0, the eject those
cores added before the eject index. GP error 3 on that command is invalid
argument, not busy: the sealed golden mailbox rejects argument 0 because it
is below the minimum blob length, and it has no `media_busy` input. The busy
guard was added with argument-0 eject, so this core cannot reject a later
begin as invalid state. A legal begin drops `media_ready` and `media_size`
immediately. Clear waits until the runtime clock advances across the longest
`$0347` copy (one byte per CPU enable, at most 16384 bytes, 8 ms) and only
then issues control-index begin of `MediaMinBytes`, without a commit.
`SteadyClock` reports whole milliseconds, so a repeated sample is the same
millisecond and the wait continues. A clock that stays flat for that bound,
or a deadline that cannot cover it, leaves the mailbox unchanged and returns
retryable busy. The wait is not a `media_busy` sample: this bitstream does
not return one, and clear does not hold reset because that restarts the CPU.
Invalid state (GP error 4) on the eject-index or argument-0 attempt is
retryable busy and does not reach that begin. If clear starts with a poisoned
GP link from earlier keyboard traffic, it realigns from the live ACK and
re-identifies before sending an eject; a failed preflight remains busy because
this clear has not sent a media command. Once either eject command is sent, an
ambiguous or unstable GP response remains `io_failed` after best-effort
realignment because the core may already have accepted the eject. A hard MMIO
failure, or an invalid acknowledgement after these eject shapes, also stays
`io_failed`. Re-identify does not run for a completed rejection.
See FES
[`docs/zx81-tape-media.md`](../../docs/zx81-tape-media.md).
`NativeInputSession` requires a generation-bound driver callback and never
falls back to SPI. It batches buttons and stick state at each input sync.
The Dreamcast recipe forwards signed stick bytes alongside digital buttons
in one HPS write. Other recipes retain the stick-to-D-pad mapping. While
menu focus suppresses guest input, a held stick axis must cross neutral
before it can deliver a new nonzero value to the guest.
Splash has no core probe or HPS framebuffer; splash and
fixed-video bring-up use ADV7513 only (power-up `0xD6`/`0x41` before fixed/packet writes, with required `0xF9 = 0x00`).

Explicit `load_development_rbf` accepts the contained diagnostic profile while
idle. Package loads and raw diagnostics publish `running_development`; package
identity and persistence mode distinguish library/development context. Status,
inspection and failures always serialize protocol 2, including rejection of
retired protocol versions. Existing diagnostic event labels remain the shared
observability contract; they do not start Main processes.

The pinned DE10 MiSTer GBA cartridge driver stages ROM data through reserved
HPS DDR. A library-bound cartridge identifies its admitted save hardware from
the ROM bytes. SRAM, 128 KiB Flash, EEPROM, and Flash with RTC use
distinct, digest-bound record layouts. EEPROM persists the stock core's
8 KiB backup window. The driver restores the full stock-core request range
before release and reads the selected save size on Stop.

The production archive contains only the sources in the Makefile manifest.
Archive regeneration removes obsolete members; archive and active-tree guards
verify construction and reject old mutation authority.

## Native PC capture

A sealed DE10-Nano `fes.pc386` package declares the optional interface
`fes.capture.pc386-native` 1.0 to identify its native capture buffer format.
The runtime offers the capture to a machine that also declares
`fes.pc386.machine` 1.x (required), whatever its core ID.
On 32-bit ARM Linux the `fes-gp-v1` session reports this interface in its
active capabilities. The runtime checks this capability, runtime instance,
exact active package ID and core generation on every capture call.
The runtime starts one sibling `pc386-native-capture-reader` beside its running
executable. The reader streams strict 320×400 BGRX video and 48 kHz mono PCM
to the trusted agent's private IPv4 receiver for up to 1,800 seconds. The
receiver authenticates the connection using a single-use ticket. The worker
inherits neither hardware handles nor client sockets.

The four operations are `native_capture_start`, `native_capture_status`,
`native_capture_stop` and `native_capture_abort`. Each takes `capture_id`,
`package_id`, `runtime_instance` and `core_generation`. Start additionally takes `address`,
`port` and `ticket`. The capture ID, package ID and ticket are 64 lowercase hexadecimal digits.
The 32-digit runtime instance comes from the existing local status.
Successful operations add `capture_id` and `capture_state` to the standard
reply. A failed worker includes a `capture_error` string. Managed reader
exits distinguish video publication, integrity and geometry failures, PCM
continuity, video or audio queue overflow, and transport connection, send or
timeout failures. The reader writes a single terminal `pc386-capture-v1`
profile to the runtime supervisor log with the capture ID, acquisition and
transmission counters, and stage timing. The managed sender has a bounded
128-frame queue (62.5 MiB at 320 by 400) and a 384-block PCM queue for transient
backpressure. Acquisition still fails closed rather than waiting on the socket.
Per-second peak depths and completed sends are retained in a bounded in-memory
timeline and logged after the sender joins. TCP profiles distinguish writes from
waiting for a writable socket and report sender CPU time, retransmissions, and
the socket's window and send-buffer pressure. The record carries no connection
ticket. A graceful stop may initially report `running` while queued records
drain. Poll the same capture until it reports `complete` or `failed`. Only a
clean worker exit reports `complete`. The host verifies the stream before
publishing the encoded file.

The lifecycle mutex binds worker creation to the current generation. Explicit
abort, generation retirement, hardware fault recovery and runtime shutdown
reap the worker before the framebuffer can be reused. A dedicated thread
parents and waits for the worker. Linux parent-death signalling terminates
it if the daemon dies abruptly.

## Menu presentation primitives

`LinuxDe25Menu` supplies both interfaces for one allocated Linux grant. Its
constructor performs no physical access. Bind checks owner ABI3 before ALLOC,
then requires the expected build identity, geometry and empty drained state.
Activation keeps that same kernel-cleared allocation. Configure waits for
DisplayReady and observes two complete black frames (hardware sequences1/2,
slots1/0), establishing logical sequence0/front0. Later submissions add2 with
checked exhaustion. ReadInfo reports observed running/pending/completion state;
there is no synthetic enable register or frame acknowledgement.

A failed POLL preserves its original error. If its deadline still permits,
INFO reads the kernel's cached grant tuple without MMIO and appends the health
counters only for the same ABI, generation and build. These values are labelled
cached; they do not replace a failed snapshot or become accepted runtime state.
Missing or mismatched diagnostic metadata leaves the original error intact.
The allocation still faults immediately, with no publication, retry or recovery
authorized by the diagnostic read itself. Separately, for non-session-controlled
persistent shell allocations, `LinuxDe25Menu` records
`recoverable_underflow_` (`CanRecoverTransientUnderflow()`) solely for a
strictly fail-closed underflow-only fault: authenticated `version`,
`generation`, `build_id`, geometry, known state bits only
(`EXPOSED|UNCERTAIN|PENDING`), `FAULT=1`, `CLOCK_FAULT=0`, `DISPLAY_READY=1`,
`hardware_errors == FesDe25ScanoutErrorUnderflow`, and `underflows > 0`
(excluding deadline expiry, `info_error`, combined/non-underflow errors, or
session-controlled allocations). Live calls (`ReadInfo`, `PollScanout`, `Share`,
`Submit`) continue to fail until an explicit `Revoke()` and fresh `Bind()`
run; `Fault()`, `BindLocked()`, and `Retire()` clear the flag. Only
`De25HdmiPrShellSession::SwitchPersona` (including `StopToIdle`) consumes this
classification to retire and rebind scanout after releasing the outgoing HPS DDR
window.

Its memory clean validates the back slot and rectangles; coherent CPU writes
are ordered by kernel PUBLISH, without runtime mmap, PL310 calls or copies.
Clients require the per-frame mapping agreement. Retirement polls only the
kernel's EAGAIN drain observation, without reset; other errors stop it. After
successful REAP it closes its grant and waits for OWNER_IDLE, including peer
FD/VMA references. A failed retirement stays sticky and refuses another bind.
The kernel retains uncertain exposure after local descriptors close. Synchronous
ioctl completion is checked against the deadline but cannot be aborted by a
userspace clock check. The selected driver and factory bind this adapter; it
never adopts an inherited configuration or authorizes replacement from closure.

`NativeHardware` consumes the `MenuDisplay` presentation and `MenuMemory`
grant interfaces. `MenuDisplayDriver` and `MenuWindow` are the DE10 adapters;
board-independent lifecycle code does not require their concrete transports.
A failed revoke is retained by both the window and lifecycle: no later grant,
splash load or core replacement can erase that uncertainty. Session-plane
failure may still request display quiescence, but cannot report revocation
success or proceed to programming. A new process is not proof that a retained
kernel owner is safe. DE25 MENU and standard session profiles bind the same
kernel allocation adapter; sealed standard package and native acceptance remain
separate gates.

The required `fes.video.menu-display` 1.0 application capability (bit 9)
is admitted only alongside fixed video and HPS DDR. The only other interface a
menu package may declare is `fes.video.menu-blitter` 1.0 or 1.1 (bit 10), which
requires the menu display. The runtime grants the blitter window only when the
declared minor is 1 or later; a minor 0 declaration gets the ordinary slot-only
grant, so no socket peer can opt a shared grant into list-only commits. Live
identity must match the declared capabilities exactly. `MenuDisplayDriver`
validates fixed geometry, reads coherent counters, stages ordered submissions,
and waits for drained quiescence. `ConfigureMenuPackage` explicitly selects a described `fes.menu` package while
idle. Image startup may pass a sealed menu package selection to the daemon;
without one, startup remains splash. The interfaces `CheckMenu` admits are
listed in `src/native/menu_admission.hpp` and carried in the binary's
`.fes_menu_interfaces` section, where kit software packing reads them. Menu activation reuses ordinary package
programming, identity and DDR-port admission: zero both slots, configure,
release execution, then enable. Menu display never creates a playable active
package, gameplay generation or input worker. The existing local socket provides a bounded two-phase frame exchange; see
[menu presentation](docs/menu-display.md).

The client draws each frame straight into a slot; the runtime copies no
pixels. Before constructing production hardware, the runtime loads the
[fes-window driver](../../image/kernel/fes-window/README.md) that its software
release carries in `share/fes-window/`, beside `bin/mister-runtime`, with the
generated window base and size (`native/linux/window_driver.cpp`). A loaded
copy is kept only when its `version` and window parameters match; otherwise
the runtime unloads it, and a copy still in use is reported busy. A load
failure is logged; menu activation then fails to grant and the idle path
falls back to splash.

`MenuWindow` (`native/linux/menu_window.cpp`) owns one grant of both 4 MiB
slots at `0x30000000` per menu or session-plane activation. A menu with the
blitter's grant also covers its command lists and texture heap, 80 MiB in all.
Activation revokes any earlier grant and fills both frames black through a
separate slots-only grant, which it revokes before granting the client's.
That revoke writes back and invalidates every slot line, where a clean would
leave valid lines in the PL310. No stale slot line is then cached for a CPU
write to carry over what the blitter drew. A re-shown session plane is
granted again without clearing, so its pixels survive. `ShareMenuWindow` hands
any socket peer the grant's descriptor; `MenuBackSlot` names the slot scanout
is not showing. `PresentMenuSlot` refuses the displayed slot, writes back the
regions the client wrote (`FES_WINDOW_CLEAN`, L1 by address then the PL310)
and only then submits the slot, because fpga2sdram reads DDR past the caches.
A blitter grant takes CPU frames until the client's first list frame. From
then on only the blitter draws its slots and a CPU frame is refused, as a list
is on a grant without a blitter. A CPU frame's write-back leaves its lines
valid in the PL310; once the blitter has drawn over them, a CPU write could
make such a stale line dirty and evict it over the blitter's pixels. The next
activation's grant takes CPU frames again. For a list frame the runtime writes
back the list's commands and the heap bytes the client uploaded, checks the
blitter idle, runs it into the back slot and polls its completed count before
submitting. The completed count and busy state are separate GP reads; if the
count is still old when the state is idle, the runtime confirms the sample
again within the same deadline before rejecting a stable mismatch. A blitter
fault fails the present like any other completion fault.
Revoke ends every process's mapping and writes back and invalidates the
grant's lines. It runs before any lifecycle operation quiesces menu firmware
or programs another core, when a session plane is hidden, and on any failed
present, so nothing writes the window, and no dirty line is evicted into it,
once a core owns it. The grant does not isolate peers from one another: any
peer can already present, launch or Stop, so the slot rules bind only
cooperating clients. The runtime never reads the slots, so a write out of
turn changes only the picture. Host tests inject the driver calls and cannot
establish DDR visibility on hardware.

Menu status carries its own nonzero generation, geometry and completion
counters. `BeginMenuFrame` permits one preparation, naming the back slot,
without retaining the lifecycle lock while its caller draws. Both the
generation and runtime-created preparation identity bind `PresentMenuFrame`.
Presentation holds the existing busy fence through write-back, submission and
displayed-sequence polling. ACK alone never releases the previous slot. Only
one submission is pending. Launch, core-data, Stop, contained development
load, idle recovery, session-plane hiding and menu configure share one named
two-second wait (`kMenuFrameMutationWait`) while a frame is being drawn or
presented: from begin, whose expiry is polled because an abandoned
preparation does not notify, to the end of its commit. While any of them
waits, new menu frames cannot enter. After the frame fence drops, the
operation applies its existing busy checks and either claims the fence or
returns busy. It then revokes the window before it quiesces or programs, so a
client still drawing past the bound faults instead of writing a core's
memory. A same-thread re-entry still returns busy after the bound, because the
frame cannot finish until the caller returns. Stop reactivates an explicitly
configured menu with a fresh generation, including Stop from menu idle; that
reprograms the FPGA and blips HDMI. Splash Stop stays idempotent. If both
the menu reload and the splash reload fail, Stop ends in `reboot_required`.
A rejected pre-mutation game admission preserves the menu and its
preparation. Replacement and contained diagnostics revoke the old generation.

Menu quiesce proves drained state before execution hold. The hardware
underflow counter is cumulative and is not cleared by a GP command. It
resets when the bitstream is programmed and when port reset is asserted.
Each present records the counter before the submit and judges only the delta
during that present. A delta of at most one scanline (1280 pixels) is
displayed. Three consecutive presents with any positive delta, or one delta
above that cap, fails the present. The failure keeps the configured package
and the existing idle path reprograms it, at most twice per ten minutes.
The next failure in that window drops the package, sets `menu_display.error`,
and the same idle path loads splash. A successful `configure_menu` clears
the streak and the reactivation budget. The published `underflows` value is
that per-present delta, not the cumulative counter. Activation still
requires a zero counter because programming reset it. A missing completion
or uncertain drain uses the same bounded reactivation before splash.
`menu_unsafe_` still skips a second GP quiesce on the splash path. Failed
containment leaves reboot-required. The grant remains owned by the
production hardware adapter; a new one is made after the new image is
programmed. Menu activation failures report unavailable with the error on
`menu_display` even when splash recovery succeeds. A later idle status does
not copy that menu error into top-level `status.error`; the operation that
failed assigns `status.error` itself. The runtime and the FogCast agent
decode this nested status strictly and must ship in the same image.
Capability-gated emission and tolerant decoding are not implemented. Host
tests do not establish physical scanout acceptance.

## In-session simple-computer presentation

Simple-computer `fes.video.session-display` 1.0 reuses the menu driver and
reserved DDR slots, with required `fes.memory.hps-ddr` 1.0 and its shared plane
`fes.fabric.video.display-plane` 1.0. The plane reports
pixel format 2, premultiplied RGBA, and the machine picture rectangle; the
client writes each pixel's alpha as the slot word's top byte, and status
publishes the rectangle as `menu_display.picture`. Its bit 9 and the
DDR bit 8 are included in exact declared/live identity checks; the plane
grants no bit. Admission advertises this interface and the plane only when boot
DDR layout and presentation adapters are available. Activation initializes
black slots and configures the disabled
plane once, then publishes active machine status with `session: true`, its
package and `core_generation`, but `available: false`.

`SetSessionDisplay` binds the active package/generation and serializes with the
same busy fence and bounded frame wait. It sets visibility and launcher focus
separately. Open enables the reader and grants a distinct display generation;
FPGA scanout waits for a complete submitted frame before switching HDMI pixels.
Taking launcher focus neutralizes the keyboard first. Moving focus on a shown
plane keeps its generation, grant and preparation. Close drains the plane
without execution hold and revokes the display generation and preparation.
Navigation key snapshots are suppressed while the launcher holds focus. For a
single gamepad, button snapshots are muted as well; controls observed while the
launcher has focus stay suppressed until they are released, so a later full
snapshot cannot restore them. The native adapter owns that gate: a close or
failure that cannot prove the plane drained keeps launcher focus, and status
reports it as `menu_display.focus`.
Stop/replacement drain the display before their existing execution hold.

A failed session frame never enters `FinishLaunchFailure` or calls `LoadIdle`.
The native adapter disables the plane, re-identifying the same core after an
ambiguous GP toggle when necessary. It retains the error and active package,
CPU and media ownership; a disabled, drained session plane may retain a sticky
reader fault. A close whose drain is uncertain keeps input suppressed until
a successful close or ordinary lifecycle replacement. None of these paths
spends the idle menu reactivation budget. These behaviors have host software
coverage; the combined ZX81 display needs fresh exact-artifact kit acceptance.

## Composable application ABI

`fes.application` 1.0 uses the existing `fes-gp-v1` lifecycle and GP transport,
with identity tag 3 and independent video, gamepad and media capabilities.
Admission requires fixed-720p60 video; known operational declarations must be
required, while absent interfaces impose no requirement. Unknown optional
interfaces are ignored. Blob-stream requires blob. `fes.memory.hps-ddr` 1.0
(capability bit 8) adds no GP command; it only gates the SDR port release
above. See [application I/O](docs/application-io.md) for the complete runtime
contract.

The existing `FesGpCoreDriver` verifies application identity and capabilities,
reuses the shared button/media codecs, and never issues keyboard commands to
an application. Video-only loads do not open the input session. Media-bearing
applications remain reset-held until successful media commit; other
applications release immediately. Firmware is linked as a named ROM before
programming. Existing ABI startup and persistence remain unchanged. Application stereo 48 kHz PCM audio is
software-supported through the shared ADV7513 path; physical audio acceptance
remains pending.

Two logical controller ports use required `fes.gamepad.ports` 1.0; optional
`fes.keypad.ports` 1.0 adds twelve keys per port. The former excludes the old
single-gamepad interface, and the latter requires controller ports. These
applications never open the evdev worker. Protocol-2 `set_controller` carries
`package_id`, `expected_generation`, `port` (0 or 1), `buttons` (8 bits), and
`keypad` (12 bits). Complete snapshots are validated before hardware access;
nonzero keypad state requires the declared keypad interface. The existing busy
boundary serializes delivery and rejects stale session identity. Digital and
keypad commands are sequential, not an atomic fabric update. An exchange failure
retires the generation through the existing input-fault cleanup. Start clears
both ports before release; Quiesce holds execution then explicitly clears both
ports before replacement. FogCast owns source assignment and disconnect release.
Physical controller acceptance remains pending.

## Home-computer ABI

`fes.computer` 1.0 uses the same lifecycle and GP transport with identity
tag 4. Admission requires fixed video; `fes.keyboard.hid`, `fes.gamepad.ports`,
`fes.audio.pcm-s16-stereo-48k` and the Apple II, C64, Spectrum, ZX81 tape and
Atari ST media interfaces are independent and must be required when declared.

Under `fes.computer` 1.1, the C64's fixed 174,848-byte D64 drive
can advertise two more capabilities. Both require the base disk.
`fes.media.c64-disk-write` adds per-game writable media on unit 0. A
library launch stages the exact disk alongside its game and ROM. The
runtime restores a matching save before it starts the CPU. Snapshot tag 5
identifies a complete 35-track D64. Copy all 341 full chunks and the
256-byte tail, then acknowledge only the saved epoch. Neither the ST boot
sector geometry check nor the PC/XT disk layout applies.
`fes.media.c64-tape` plays a validated C64 TAP v0/v1 on unit 1.
Mounting or ejecting tape preserves unit 0 and its save binding. A disk-only
package stays write-protected and cannot accept a cassette.

`fes.media.zx81-tape-write` 1.0 is admitted only with the base ZX81 tape
interface. Its snapshot capture leaves a completed SAVE frozen and dirty until
the host has durably stored the `.p` and issues a package/generation-bound
acknowledgement. The common media-unit admission path for insertion, ejection,
library insertion, explicit save, capture and acknowledgement uses the existing
two-second menu frame fence. New frames cannot enter while a media operation
waits; after the transfer completes, the runtime rechecks the captured package,
generation and unit before its single hardware call. A transfer still marked
busy at the bound is rejected; no issued media mutation is replayed.
Before freezing, the runtime reads the snapshot flags: an
all-clear word means that no SAVE completed, so capture returns empty and Stop
does not issue the Freeze command that requires `save_ready`. Stop and other
save-flushing transitions fail closed while a dirty snapshot remains. Host
coverage does not establish exact-artifact hardware acceptance.
Required `fes.memory.hps-ddr` 1.0 is admitted and advertised whenever the boot
core latched the port layout, including a kit without presentation adapters.
Required `fes.video.session-display` 1.0 is the in-core launcher plane: it is
rejected without DDR or without required `fes.fabric.video.display-plane` 1.0,
which is rejected without it, and a kit admits and advertises both only when
that layout and both presentation adapters are present. A shell declares at
most one
unit-0 medium. Recognized expansion buses must be
optional, unknown optional declarations are ignored and `core.system`
is rejected. Format 2 and format 3 firmware ROM packages are admitted; linked
cartridges and format 4 are not, because nothing holds execution for them.

Identity requires the registered live capability mask, including HPS DDR and session display, to equal the declared set,
then discovery reads MediaInfo for each declared unit, which must be present
and empty. Audio packets follow the declaration as for applications. Start
only releases execution: there is no media gate, no neutral write and no evdev
worker. A ROM-linked writable ST may explicitly request an initial library
floppy; native activation inserts and confirms that disk before Start. Stop holds execution first; the hold neutralizes keys and ports in the
core. `set_keyboard_hid` sends a nine-row USB HID snapshot. Since rows update
independently, the driver sends key releases, modifier releases, modifier
presses, then key presses; it neutralizes all nine first when its cache is
unknown. A slow multi-row update can still expose intermediate states; this is
not an atomic snapshot. The GP path for `set_controller` uses
opcode 4 with a zero keypad. `insert_media` transfers into one declared unit
while the machine keeps running and confirms MediaInfo ready; any failure after
its first exchange ejects that unit once, realigning and re-identifying an
ambiguous mailbox without repeating the ambiguous request, and leaves the
generation active. Status reports `capabilities.media_units` from the latest
live exchanges. The shared golden exchanges are replayed through the driver
against an independent reference endpoint. See
[home-computer I/O](docs/computer-io.md) for the exact protocol shapes. This
path has host software coverage only.

The capability registry advertises `fes.computer` 1.0 and 1.1 as separate
version entries, ordered by ID, major and minor. A package's exact version
selects its matching entry. `fes.computer` 1.1 adds identity word 16,
the 17th identity word, compared like word 7 against the registered bits
16..31. Its `fes.persistence.words` registry has one layout,
`fes.pc386.machine` 1.0: the driver moves its 72 words on opcodes 24..27 with
the `fes.simple-game` freeze, begin and commit rules, and the record is keyed
by core and library game under `<data_root>/games/`. `fes.rtc.wall-clock` 1.0
takes the kit's local time from the hardware clock while held, after the
record restore and before Start; an unsynced kit clock (before 2026) sends the
record's last valid clock or noon on 2026-01-01. A `fes.pc386.machine` launch with
`fes.memory.hps-ddr` zeroes guest RAM and VRAM in the window before the record
restore. `fes.media.ata-disk` 1.0 on DE10 is written into
the DDR window through short fes-window grants (`DiskWindow`) from the staged
base image and the game's `fes.ata-disk.delta` chunks, committed with the CRC
the core recomputes, and saved at Stop as content-addressed dirty chunks under
a merged manifest. On DE25 cores that also declare `fes.fabric.de25-ata-paged`
1.0, `De25PagedAtaServer` maps the 8 KiB shared control and sector region at
window offset `0x08000000` and serves single-sector READ/WRITE RPCs on demand
against the staged base image (up to 2 GiB, or 128 GiB less one sector with
`fes.fabric.de25-ata-paged-large` 1.0) and a bounded in-memory 64 KiB
copy-on-write chunk overlay. Older dirty chunks spill to content-addressed
staging files until Stop freezes the guest and publishes the merged manifest;
when a pending spill is replaced, its old file is removed once no pending or
committed chunk references its content hash. A per-digest shared staging lease
keeps an unpublished spill alive across concurrent manifest collection; a
successful publication or explicit removal releases the writer's lease.
Before granting the window the server loads the base image's chunk list
(`<image>.chunks`), or without a valid one hashes the whole image against its
media identity and writes the list; it then checks each base chunk as it reads
it. It passes optional BIOS CMOS `39h` translation mode in
`DiskCommit` word 7; execution hold stops the server and revokes its 8 KiB
range before releasing the HPS DDR window. Host coverage only.

Compatibility admission requires `fes.persistence.words` to pair with exactly
one registered layout before programming, including volatile developer loads
that omit a data root.

For a fixed-profile AT with `fes.media.ata-disk` and no settings layout,
the game ID on a disk load belongs to the disk delta alone. The runtime
inspects the core's volatile namespace without that ID. A bound disk
makes the running session persistent until Stop saves its changes.
A diskless launch of that package has no game ID.

An empty ATA unit does not remove the pc386 package's persistent core-data
mode. Rejected insert/eject operations for that fixed unit leave the package's
persistence mode unchanged.

`fes.media.pc-floppy` 1.0 uses units 1 and 2 on pc386. Live replacement checks
the incoming image and saved record before saving and ejecting the old disk.
After eject, the runtime reads the incoming record again to pick up a save
from a same-image replacement. An error in this second read reports a
`media_data` failure so FogCast can reconcile the now-empty drive.

`fes.media.atapi-cd` 1.0 is pc386's and pcp5's CD-ROM on unit 3. DE25
admission takes it on `fes.computer` 1.1 only with the HPS window
(`fes.fabric.de25-hps-window`), the same terms as `fes.media.pc-floppy`, and
refuses it optional or at another version.

`fes.fabric.de25-save-memory` 1.0 is a CD core's save memory, as in the Amiga
CD32. It has no unit and no capability bit. The image is restored before release
and saved at Stop and replacement, in the record of the launched game and disc
([computer I/O](docs/computer-io.md#save-memory)).

`fes.media.atari-st-floppy` 1.0 uses capability bit 7 and unit 0. Discovery
and every insertion without the geometry extension require live minimum and maximum sizes of 737,280 bytes,
with 512-byte chunks. A changed limit is rejected before MediaBegin. The same
transfer, ready confirmation and failure-eject path handles the full disk
while the machine runs.

`fes.computer` 1.1 extends identity with a high capability word. The runtime
reads it only for a 1.1 package and requires its complete value to match the
required declarations. `fes.media.pcxt-floppy` 1.0 uses bit 20 for unit 0;
discovery and every insertion require exact 368,640-byte live limits and
512-byte chunks. The existing ordered, CRC-checked transfer and ready
confirmation support read-only insertion and eject without changing execution
state. No writeback or hardware acceptance is implied. Legacy 1.0 identity
continues to use exactly the original sixteen words.

The additive `fes.media.atari-st-floppy-write` 1.0 contract (capability 9)
requires the base floppy contract. WD1772 Write Sector gathers one aligned
512-byte DMA sector into staging before committing it to disk RAM. A cancelled
gather changes no disk bytes; a started commit drains through reset, drive
removal and force interrupt. DMA cursor/count changes only after the complete
sector commits. Deleted-data writes and format/write-track remain unsupported.
This gives sector atomicity, not a transaction across FAT/directory sectors.

`insert_library_media` explicitly binds unit 0 to a game ID and the SHA-256
of the immutable admitted raw ST base image. The runtime validates that source
before altering the unit, restores an existing compatible disk record, and
reports `persistence:{mode,game_id,base_media_id,revision}` on the live unit.
Raw `insert_media` remains volatile. A saved record cannot silently downgrade
to a shell lacking the write contract.

`inspect_media_data`, `discard_media_data` and `export_media_data` name one
whole-image record by `core_id`, `game_id`, `base_media_id` and `unit`, with
no package loaded. Inspect answers `media_data:{state,revision,bytes,changed}`; `changed` is
true when a present record's image differs from its base image.
Export writes the saved image to a new file at `path` when the record has
`expected_revision`. Discard removes a record with `expected_revision` and
is refused unless the runtime is idle. See
[media data](../mister-packages/docs/media-data.md).

ROM operations accept an optional closed `initial_media` object with `path`,
`size`, `unit`, `data_root`, `game_id` and `base_media_id`. It requires a format-3
firmware package for `fes.atari-st`, the writable ST floppy contract, unit 0
and exactly 737,280 bytes. This object explicitly supplies library intent;
FogCast rejects it on developer requests. Its media root is independent of
any core-scoped data root. Absence preserves the existing empty-drive launch.

`PrepareInitialComputerMedia` snapshots and hashes the immutable source and
opens/checks its no-follow durable namespace and record during admission,
before outgoing save, quiescence or programming. After outgoing `FlushSave`,
`RefreshInitialComputerMedia` rereads the record and prepares its restore
snapshot, so replacement of the same namespace uses newly saved bytes.
Refresh failure restores the outgoing ownership through the existing save
failure path. The production hardware facade forwards both methods.
After programming and identity discovery, activation uploads retained bytes
and confirms the complete disk ready while execution is still held. Only then
is durable media metadata bound, and only the later Start releases execution.
Computer controller ports use `fes.gamepad.ports`, not the legacy
`fes.gamepad` input worker. Computer admission rejects required `fes.gamepad`,
so its fallible `input_.Start` path cannot run after ST execution release.
Failed upload never calls Start or replays the ambiguous media command; normal
launch failure cleanup applies. A failed Start with a bound disk is ambiguous:
the guest may already have run. Native hardware marks that result for fault-save
before idle cleanup. Runtime retains the selected package, ROM, generation and
persistent media projection privately while saving; public status keeps the
ordinary empty starting projection until either idle or retained recovery is
confirmed. Existing mailbox realignment and
identity checks precede a frozen full-disk capture; the release is never replayed.
Successful save permits idle cleanup and returns the original launch error.
Failed capture or publication leaves the FPGA and binding owned in recovery,
with Stop, replacement and generic idle recovery unable to discard them. Successful status reports the ready persistent
unit and active persistent mode. Tests compare the entire restored image and
cover preflight failures, same-namespace refresh, failed outgoing save and
failed upload. These are host software checks, with physical acceptance pending.

`native/media_data` retains a no-follow namespace below the fixed agent root
`/media/fat/fogcast/core-data/media`. The namespace combines core ID, game ID,
unit and base-image digest; firmware/video package revisions do not rename it.
The versioned record contains identity hashes, exact layout and payload,
checksum and full-record revision. Opening the namespace takes the same
exclusive lock and removes leftover `.record-<pid>-<sequence>` and
`.probe-<pid>-<sequence>` files before the record is read. A live save holds
that lock for the whole temporary, so only a crash or a failed cleanup leaves
a file to remove. Publication uses the existing lock, private file, file sync,
atomic rename and directory sync policy. Corrupt, incompatible
or concurrently changed records block replacement rather than resetting data.
If directory sync fails after rename, an exact visible copy of the captured
image retains its own revision for an explicit retry; the failure still reports
uncertain durability and does not authorize removal.
The shared `media-data-v1` fixture checks independent header, checksum,
revision and namespace bytes.

Stop and fault cleanup Freeze/drain the fixed ATA disk before capture, including
when initial dirty flags are clear. Ordered snapshot chunks read committed disk
RAM while CPU/video keep running. Publication precedes Saved; a failed capture
keeps the disk frozen until the existing save-failure recovery resumes it.
Publication rechecks each named chunk's length and content digest under the
namespace lock before replacing the manifest.
Insert, eject and explicit `save_media` reject the ATA unit while the computer
runs. Status retains the disk's durable binding but reports `saveable:false`,
so callers do not treat Stop-time persistence as a live checkpoint operation.
Periodic checkpoints remain future work. Writable Atari ST media retains its
separate eject/replacement and explicit checkpoint behavior.

Successful FPGA programming retires the former disk binding, captured bytes
and durable revision from memory. This includes Stop to the configured menu
or splash, core replacement and contained programming. The published record
stays intact. Without explicit initial library media, a new ST core reports
an empty volatile drive until library insertion binds and restores that record. Failed capture/publication
continues to retain the current disk and generation. Successful-transition
retirement follows programming, rather than the transition request. Partial
programming failures keep the existing invalidation of unsafe active-core
metadata.

Bound-disk input faults revoke asynchronous input and capture/publish before
idle programming. A persistent `fes.computer` machine record (the pc386) is
also captured on input fault, with its ATA unit bound, empty or undeclared;
Pong progress keeps Stop as its only boundary. The fault save first realigns
a mailbox the fault poisoned and reidentifies the core, as live media
operations do. A failed capture or publication retains RAM, package,
generation and binding in reboot-required recovery; it cannot program idle or
replay the fault. `recover_idle` also refuses to destroy retained bound disk
RAM, but a retained machine record does not block it: after a diskless pc386
fault whose record publish failed, `recover_idle` idles and the unsaved record
is lost, as after a failed Stop. Startup and failed activation do not save the
machine record; an ambiguous release with a bound disk still fault-saves that
disk. Volatile fault cleanup publishes nothing.
These paths have host test coverage;
physical acceptance remains separate.

## Described-core persistence

The `CreateProductionHardware` facade forwards preparation, refresh, inspection,
settings updates, and programmed-bitstream attachment to its owned
`NativeHardware`, alongside the existing admission and lifecycle methods. A host
regression enters through this factory and validates durable data operations
and bitstream attachment without starting hardware; direct `NativeHardware`
tests alone do not verify production API forwarding.

`native/core_data` owns the bounded canonical record codec and retained
no-follow namespace directories for described-package persistence. `CoreDataFile::Read` reopens `record.bin` on every
read. Publication validates the current record and exact revision while holding
a namespace file lock, writes private complete bytes, syncs, renames and syncs
the directory. Library admission probes writable storage before input
retirement; read-only inspection skips this probe. Generated shared fixtures
under `tests/fixtures/core-persistence-v1` define exact record and GP bytes.

The existing Runtime busy boundary now also serializes inactive inspection and
settings compare-and-swap with lifecycle operations. `PrepareCoreData` binds
trusted library context to an admitted package; ordinary `LoadCore` has no such
binding. Following outgoing `FlushSave`, `RefreshCoreData` rereads the incoming
record before activation. Native hardware restores after the driver verifies
identity and data-info, before Start/input. Core driver methods `CaptureData`,
`RestoreData` and `ResumeData` remain bounded by the same GP exchange deadlines.
The persistence interfaces keep base ABI and transport version 1.0 unchanged.

`FlushSave` retains a complete host snapshot through publication failure.
`RestoreInput` resumes every flushed ATA disk and machine-data snapshot before
reopening the same generation's host input. Persistent computer packages with
no host input recipe still resume their machine-data snapshot. Snapshots are
invalidated only after restoration succeeds. Unsafe resume
retains persistent package/generation metadata in `reboot_required` and leaves
the complete snapshot owned by native hardware. Successful Stop remains the
normal durability boundary; a post-start input fault also saves a bound disk
or a `fes.computer` machine record before idling. Startup and failed
activation do not save the machine record; an ambiguous release with a bound
disk still fault-saves that disk.
Legacy cartridge `SaveFile`, SNES SRAM transport and `.srm` launch handling
have been retired. Existing user save files are not deleted or migrated by
this cleanup; described packages use their explicit persistence contracts.

See [the complete local protocol and error contract](docs/core-persistence.md)
for derived layout metadata, persistence modes, downgrade rejection, CAS,
volatile development behavior and recovery envelopes. This implementation has
software coverage only; no physical support claim is added.

### Static composition admission

`NativeHardware::AdmitCoreComposition` first performs normal sealed base-package
admission, then opens expansion companions with descriptor-relative, no-follow
traversal beneath the package roots. `core_composition.cpp` accepts the fixed
canonical ZX81 and Coleco CPU-bus manifest grammar. ZX81 requires
`fes.simple-computer` 1.0 and admits optional `fes.expansion.zx81-bus`
1.0 with `fes.zx81-bus.socket/1`, or 2.0 with `fes.zx81-bus.socket/2`.
Version 2 adds CPU clock and active-low reset; its physical socket rectangle
is unchanged. A cart and shell must declare the same bus version. Coleco
requires `fes.application` 1.0. The matching
optional slot and map are checked together with the manifest-derived expansion
ID, exact base package/BUILD_ID/payload binding, cart digest and linked payload
size/digest. The composition ID uses the shared `fes-composition-v1` domain and
base/expansion/payload identities. Descriptor and GP identity remain the base's;
only the FPGA programming artifact comes from the admitted composition.
Coleco manifests may carry the canonical `fes.coleco.response-boundary/4`
patch before the cart fields. Runtime admission accepts only its two fixed
coordinates and binary values; ZX81 manifests cannot carry that patch.

A `fes.computer` shell declaring optional `fes.expansion.apple2-bus` 1.0 is
composed per slot instead: the composed operations carry an `expansions` array
of `{slot, path}` and a multi-slot tuple listing `{slot, expansion_id}` in
ascending slot order. Each card manifest adds `slot_index` (between `slot` and
`slot_major`) equal to its request slot, uses map `fes.apple2-bus.slots/1` and
binds the same frozen shell; every slot 1..7 is admitted until the shell's
physical socket set is sealed. The composition ID uses the separate
`fes-composition-v2` domain over the package, each `slot:expansion` pair and
the payload. Every card is retained and rechecked before programming, and
status reports the same multi-slot tuple. The two request shapes never compose
each other's bus; single-socket ZX81 and Coleco behavior is unchanged.

Optional `fes.expansion.atari-st-bus` 1.0 uses the slot-composition tuple with
map `fes.atari-st-bus.socket/1`, exactly one physical socket (slot 1), and at
most one card. The shared linker owns its CRAM rectangle and wide bus
boundary; runtime admission validates the map, socket and frozen shell
binding and retains every input through programming.

The network-facing target agent owns deterministic CRAM recomposition using the
shared misteross implementation. Runtime admission verifies that agent-owned
result and retains its open FD, rehashing it and the expansion files immediately
before entering the existing physical transition. It does not implement a second
linker, download paths, or reopen checked pathnames during programming. Failed
admission leaves the current generation untouched. Successful activation carries
the composition tuple in active status, and the ordinary retirement/recovery
paths clear it together with package identity.

### Presentation parts admission

Protocol-2 `inspect_parts_core` and `load_parts_core` accept a closed role list
(`video`, plus optional `expansion`) and a separate typed parts composition.
Parts admission accepts a Coleco application shell in format 2 or the factory
format-4 layout with exact 8 KiB firmware and 16 KiB cartridge ROMs, provided it
declares optional `fes.fabric.video.raster-rgb888` 1.0 or
`fes.fabric.video.native-pixels` 1.0, and optional Coleco bus 2.0. Duplicate or
simultaneous video markers are rejected. Fabric markers have no GP capability
and do not enter the runtime interface registry. The raster marker selects
layout `fes.coleco-video.parts/1` and map `fes.coleco-video.socket/1`. The native marker selects the separate
`fes.coleco-native-video.parts/1` layout and `fes.coleco-native-video.socket/1`
map; version 1.0 fixes a 256 by 192 indexed source with four-bit TMS9918 palette
values. Parts from the two layouts cannot be interchanged. A CPU part uses
`fes.coleco-bus.socket/2` in either layout.
The shell is picked by the CPU bus it declares, not by its core ID: a format-3
`fes.computer` shell declaring optional `fes.expansion.atari-st-bus` 1.0 takes
the Atari ST layouts (`fes.atari-st-video.parts/1`, raster only), and any other
shell must declare the Coleco bus to be a Coleco application shell.

Native admission checks the exact shell package, payload, BUILD_ID, canonical
part manifests, role ordering, part IDs, composed digest and the
`fes-parts-composition-v1` identity. Every file is retained and rehashed before
physical mutation. The FogCast agent owns independent CRAM recomposition.
Inspection admits those companions without programming. Load uses the existing
physical lifecycle, drivers and fixed ADV7513 recipe; live GP capability and
BUILD_ID checks remain those of the sealed base package. Active status carries
layout and role identities under `active_package.composition`.

The separate `load_parts_library_core` operation requires an absolute
`data_root` and uses the same sealed admission and replacement lifecycle.
It prepares the base core's data namespace before programming, even though
this format-2 Coleco layout has no persistence contract and remains volatile.
An existing durable namespace rejects the candidate with `incompatible_data`;
selecting video cannot silently discard a previous persistence requirement.
FogCast fixes the root locally and supplies explicit library identity.
Its preceding `inspect_core_data` operation validates the sealed base package
and namespace without requiring a video composition or changing hardware.
This metadata admission also accepts native shells; it grants no activation
permission and preserves package compatibility and persistence checks.

Developer inspect/load operations have no data-root field and remain
explicitly volatile. A native shell may be inspected, but ordinary package
loads and CPU-only compositions reject it before quiescing or programming:
its video part is mandatory. Both native and raster video use the explicit
developer and normal library parts paths. Existing CPU composition operations
reject the parts request shape.
Admission has host software coverage. The earlier
[native Kit 2 diagnostic](../../docs/validation/2026-10-03-native-video-parts-kit2.md)
uses temporary diagnostic executables. The subsequent
[factory Kit 2 record](../../docs/validation/2026-10-03-native-video-factory-kit2.md)
accepts the exact `6ed1dad4` appliance image through normal library Play with
Direct/Scanlines, optional SGM, open media, captured audio and Stop/relaunch.
It does not qualify alternate timing, DDR presentation, ROM-linked parts or
general cartridge compatibility.

### Initialized bitstream

`load_initialized_core`, `load_initialized_library_core`, and
`load_initialized_composed_core` admit the sealed package first. The composed
operation also admits the recomputed cart. Each then opens a separate
programmed bitstream, hashes it, and requires the host receipt digest.
`CreateProductionHardware` forwards `AttachProgrammedBitstream` into that
check, so a library RomInit reaches native admission on the production daemon.
`LoadCore` hashes that file again immediately before programming and programs
those bytes. The sealed payload, and any linked cart payload, remain the
identity artifacts. A digest mismatch rejects admission and leaves the current
generation untouched. This path is software-covered and has no exact-artifact
hardware acceptance.

Format-3 package inspection validates the closed manifest/RBF/ROM-map file set,
retains the map descriptor, and binds all three files to the package identity.
The required ROM slot metadata is exposed in inspection. Map semantics and CRAM
linking belong to the target agent; C++ does not implement another linker.
Format-3 activation uses `load_rom_core`, `load_rom_library_core`, or
`load_rom_composed_core`. Each carries `programmed_path` and a closed `rom_link`
receipt: `rom_id`, `map_sha256`, `source_sha256`, `source_size`,
`programmed_sha256`, and `programmed_size`. The runtime binds the receipt to the
sealed ROM descriptor, retains the programmed FD, and rechecks its bytes and
size before retiring input or quiescing hardware. The local agent owns linking
and source-ROM validation. Ordinary and initialized operations reject format 3;
ROM operations reject format 2. Native capabilities advertise `rom_linking: 1`.
Active status retains the receipt until retirement; library ROM loads preserve
core-scoped persistence. This path has host software coverage only and adds no
hardware acceptance claim.

A DE25 firmware-upload package is format 3 without a linker: `load_rom_core`
and `load_rom_library_core` take `firmware_path`, the ROM source file, in place
of `programmed_path`, with the same closed `rom_link`. Its programmed digest
and size must be the package payload's, because nothing is patched. The runtime
checks the sealed five-key `gp-firmware-upload-v1` map, snapshots the file,
requires the sealed source size and the receipt's source SHA-256, and programs
the package's own payload. After identity and while execution is still held it
reads FirmwareInfo, requires the endpoint's image size to equal the source,
and sends Begin, every byte pair once and Commit; an image already ready is
left alone. Only then are an initial disk and the release sent. The driver
refuses to release a machine whose firmware it has not seen ready, and a failed
transfer is never replayed. `fes.fabric.firmware-upload` 1.0 in the DE25
`fes.computer` capability list tells a host the runtime does this;
`rom_linking` stays 0 there. A linked bitstream for such a package, a source
for a package that does not declare the interface, a composition and a
two-source link are refused. Host software coverage only.

Linked cartridge ROM packages cannot declare media blob-stream 1.0, firmware
blob 1.0 (required or optional, for any ABI), or application 1.0 with media
blob 1.0. Stream/application-media startup and firmware delivery hold reset
until a later media commit, while a linked cartridge has already arrived in
CRAM and skips that commit.
Compatibility rejects that combination before mutation; firmware ROM packages
retain normal later cartridge/tape/disk delivery semantics. A format-3
`fes.simple-computer` cartridge may omit `fes.media.blob` when it has no later
media mailbox; format-2 and firmware-ROM computer packages still require it.

Required `fes.media.atari-st-floppy-geometry` 1.0 permits the 12 uniquely sized
raw ST layouts with 80–82 tracks, one/two heads, nine/ten sectors and 512-byte
sectors (368640–839680 bytes). Discovery proves capability bit 10 and exact
extended live limits. Nonlegacy immutable bases require matching BPBs; saved
records use minor 1, retain guest BPB edits, and must match the base length
before restore. Legacy 737280-byte behavior and minor-0 bytes are unchanged.
This extension has software coverage; no new hardware acceptance is claimed.

The existing JSON parser is built once into the runtime archive because the
DE25 programmer validates the kernel receipt through it. The daemon links that
same object from the archive; no second parser or policy path is introduced.
The production-hardware test links the complete library objects, including the
parser, on AArch64 as well as native hosts. The archive audit requires exactly
29 members and explicitly names the DE25 programmer and MENU adapter as file-I/O owners.

DE25 computer fabric1.1 adds read-only video status at offset24. The board
qualifies vendor HDMI initialization with PLL/reset and its complete-line gate;
only that one-bit result crosses to the MMIO clock. Managed Start polls it
within the existing absolute deadline before Run. Readiness errors report no
execution release; a late/failed Run retains its existing uncertainty semantics.
The resource remains32 bytes and the maintenance read allowlist expands to
seven registers. Exact version matching rejects older images before control.
This does not establish native factory or physical display acceptance.

## DE25 Dreamcast disc transport

The agent sends a single `image_path` to `load_dreamcast_core` for library
Play. This is exclusive with the separate local firmware and GDI paths.
The CPU HDMI profile requires its HPS window. Before programming, the
driver checks the file and keeps one read-only handle for sector service.

The first 4096 bytes start with `FESGDI1` followed by NUL, a little-endian
32-bit track count, then a zero word. Each track record contains four
little-endian 32-bit words for first FAD, exclusive end FAD, control and
sector byte size. The unused header bytes are zero. The 2 MiB BIOS,
128 KiB initial flash and track bytes in record order follow. The host
pads the result to 512 bytes. Zero tracks means an empty drive. Stop
discards the running session and any in-memory writes.

The HPS boot loader owns offsets 0x34 and 0x38. This path keeps CD-DA
on the drive clock even when the shared status advertises a PCM FIFO.

The WIP driver and the standalone HPS client poll the same read-only GD-ROM
task file. The local launch option `--no-disc` leaves media unmounted while
the WIP driver continues to service that task file. Generation-checked local
controller snapshots route digital buttons to the Dreamcast Maple driver on
port zero and respect the existing session-display focus gate. A data transfer advances
the reported head only after its last
word has been accepted. GET SCD format 1 returns that head as track-relative
and absolute frame addresses, with INDEX 01 for GDI tracks. Format 0
returns a four-byte header and 96 raw symbols, capped by the requested
length. The Linux worker synthesizes position Q in bit 6 from the same head,
using BCD track and time fields and the complemented Q CRC. P and R-W
are zero because GDI supplies no recorded subchannels. A paused read
leaves the playback position and queued samples intact. CD PLAY accepts
an exclusive-end FAD range of audio tracks and a repeat count. CD SEEK mode
4 pauses it and CD PLAY mode 7 resumes it. Headless profiles advance at
75 sectors per second on the drive clock, retaining fractional sectors.

On the standalone PCM path, the HPS reads the selected GDI audio track at
its declared file offset. Each 2,352-byte sector supplies 588 signed
little-endian stereo pairs. The service fills a 512-pair FIFO in bursts
of at most eight writes per mailbox poll. Only pairs taken by AICA advance
the reported position. Pause holds the prefetched tail. A new play, data
read or reset discards it. Missing a refill produces silence and leaves
the cursor on the next pair. A file read failure stops the service with
a transport error. See the [mailbox layout](../misteross/boards/de25nano/dreamcast/README.md#cd-audio).

Malformed ranges and unsupported modes of these commands return guest
sense data. An unmodeled opcode or an unsupported bus access still fails
the service and reports the operation to the runtime.

## DE25 allocated MENU lifecycle

The DE25 capability list orders the application ABI before the computer ABI.
The protocol-2 agent requires ascending identities, independently of driver
construction order. The production serializer on the native MENU test fixture
supplies the Go client's idle-status fixture; both ends preserve this contract.

The exact format2 `fes.menu` application1.0 package declares fixed video1.0,
menu-display1.0 and `fes.fabric.de25-scanout`1.3, with a selected nonzero build ID.
It does not declare the Cyclone V boot-latched DDR contract. The selected MENU
driver checks this before binding ABI3 storage. Configure performs both observed
black frames on that same allocation. Selected video readiness and Start observe
the completed allocation; they issue no computer-mailbox or execution command.
Normal LoadCore/Stop then use the existing serialized lifecycle to retire MENU,
program/identify/start the computer, and reload MENU with a fresh generation.

Scanout1.2 retains three first-underflow words through STOP and drain. The kernel
samples and authenticates them against the allocation generation and selected
build identity before a failed poll can mark the grant uncertain. The separate
48-byte version1 DIAGNOSTICS ioctl copies that cache without touching MMIO;
the ABI3 INFO/POLL/PUBLISH layouts remain unchanged. After a poll error and
verified cached INFO, the runtime may append the validated raw and decoded
record within the same deadline. Unavailable, malformed, late or foreign
diagnostics preserve the original error and retirement gates. They never
complete a failed presentation. Producer, kernel and runtime changes require
fresh artifact qualification; this path is not a repair or a physical root-cause
claim for the intermittent MENU underflow.

Scanout1.3 separates transmitter configuration visibility from transport
readiness. A running exact grant can wait invisibly, but only a complete fresh
visible frame acknowledges its publication. A configuration deadline may drop
an unacknowledged submission only after the owned grant's96-byte version1
cached pre-CLEAR retirement receipt authenticates the exact generation, build,
geometry and fault-free/drained tuple. Existing REAP/close/OWNER_IDLE and GP
cold confirmation remain mandatory. The completed sequence never advances for
a canceled frame; reopening allocates fresh storage/display generation without
programming or resetting the core. Missing receipt, GP error, real hardware
fault or uncertain retirement blocks continuation. This does not clear or
weaken failed-SDM-transfer quarantine. Exact1.3 hardware needs the matching
rebuilt kernel; old1.2 packages are refused, not adapted. The DE25 software
base ABI also binds scanout1.3; packing and supervisor checks require exact
scanout minors. Older immutable supervisors reject its distinct base identity
before their additive interface rule could accept a newer-only runtime. DE10
base identity and additive interface semantics stay unchanged.

Idle MENU presentation failures retain their failed request and log, but a
successful cleanup to an available fresh MENU keeps that presentation error in
`menu_display.error`, rather than replacing the independent lifecycle error.
Preparing or sharing the new grant does not clear the error; only a successfully
completed new frame clears it. A previous lifecycle failure remains global even
after that redraw. Unavailable MENU, failed cleanup and reboot-required recovery
retain the existing global failure behavior. No grant, drain, programming or
hardware-fault predicate changes. Native hardware acceptance of this reporting
change remains pending after the 2026-11-11 switcher trial exposed the stale
global HDMI-readiness error.

MenuMemory retirement precedes any replacement. OWNER_REAP must prove drain;
OWNER_IDLE must subsequently show the last peer FD/VMA gone. A failed retirement
remains sticky, including after the peer eventually closes. The kernel's file
release may also attempt guarded revocation, but closure itself proves neither
drain nor storage reuse. The DE25 daemon blocks TERM/INT before starting runtime
workers and consumes them on a normal waiter thread. Server stop joins socket
workers before Runtime destruction; explicit NativeHardware shutdown then
requires idle MENU and uses the same retirement and quiesce boundary as core
replacement. Only after successful REAP and OWNER_IDLE does it request verified
configuration release. The existing exclusive lease stays held throughout.
No hardware or allocator work runs in a signal handler. DE10 signal behavior
is unchanged. A production restart can abandon only the independently verified
allocated configuration described above. Closure alone never authorizes reuse;
unknown or uncertain inherited configurations remain blocked.

ELF menu-interface records describe the union of the two board-specific
contracts, not one package containing all interfaces. Package target/profile
admission still separates those contracts. The dated
[2026-11-04 managed diagnostic](../../docs/validation/2026-11-04-de25-normal-zx81/README.md)
records MENU/catalog behavior on its named ABI3 image and bring-up ZX81 package;
it does not accept later standard-core artifacts.

The existing LinuxDe25Menu allocation adapter can bind a separate GP display
control for the standard session plane. GP owns Configure/Enable/Quiesce and
observations; kernel PUBLISH remains the sole frame submission path. No GP
SUBMIT or physical-address window is used. Before retiring a healthy session,
the adapter confirms every submitted frame through kernel POLL. Revoke proves kernel STOP/drain and
all peer references gone before GP quiescence can authorize a fresh allocation.
OWNER_REAP performs CLEAR after drain; GP quiescence must observe physical
sequence0, while the adapter retains only the pre-retirement confirmed count.
Unconfirmed publications and nonzero retired counters prevent reopening.
The existing log records a session present error before cleanup, and failed
show/close requests before status can be overwritten by a later request.
Reopen refusals report the grant/bootstrap/quiescence/fault flags; retired
counter refusals report physical observation, submitted/completed counts and
logical base. These observations authorize neither reuse nor a repeated command.
OWNER_ALLOC also starts with cleared physical sequence/slot state. The adapter offsets that new
physical sequence by the last completed logical sequence; runtime back-slot
ownership starts at1 again. Per-frame mapping is negotiated for session grants
as well as idle MENU. The machine stays running throughout visibility changes.
NativeHardware binds the session allocation after the selected shared driver
proves identity, before Configure or execution release. The production factory
supplies the GP display control and the standard computer profile selects the
allocated overlay. The nine required interfaces admit only the current format2
ZX81 base, including cassette SAVE, controllers and fixed PCM; reserved-window,
foreign-core and incomplete contracts are refused before programming. Canonical
sealed package production and native standard-core acceptance remain unfinished.

The DE25 `fes.ramtest` descriptor uses the ordinary computer shell and its
existing allocation and lifecycle. It adds no HPS memory or window authority;
its scoped SDRAM result is displayed by the package rather than a new runtime
ABI. A descriptor match does not establish hardware acceptance.

### DE10-Nano MiSTer Mega Drive cartridge trial

The explicit `mister-megadrive-v1` profile selects one SHA-256-pinned upstream
RBF and presents an application driver to protocol 2. After programming, the
driver checks the single-SDRAM MiSTer signature and configuration name, holds
the guest in reset and sends the scaler timing. Port release still requires
the boot-latched layout and matching live SDR controller mirrors. Package
status reports the descriptor and observed core name. The upstream core has
no FES ABI or build-ID registers. The driver serializes controller and
cartridge transactions and releases reset after the slot-1 file transfer ends.
The shared MiSTer cartridge driver authorizes bounded reset after verifying the
configuration identity, even if later video or audio setup fails. Normal input
and start operations remain unavailable until the complete setup succeeds; an
unverified identity never authorizes a quiesce command.

Tenfoot library cartridge streams can carry the library game ID and immutable
ROM digest. The runtime verifies the digest against the uploaded bytes. A
cartridge with the RA F8 20 parallel SRAM header binds a target media record
under that game, ROM digest and core. During upload the driver mounts the
core's virtual backup disk and services 128 sector requests before CPU release.
An absent record starts with erased RAM. Stop reads the same 64 KiB bank
through the core's save command before replacement with MENU. Publication uses
the media store's revision check and atomic rename. Input-fault cleanup also
captures a bound cartridge before returning to MENU. If a directory sync fails
after rename, Stop reports the error and remembers the matching published
revision so a retry can make the save durable.

### DE10-Nano MiSTer Master System cartridge trial

The experimental `mister-sms-v1` profile pins MiSTer's SMS_20260823 RBF.
Its driver checks the SMS configuration signature, initializes the scaler
and audio, and holds reset through the slot-1 byte-wide SMS upload. The
application package supports one controller and raw SMS cartridges up to
512 KiB. Stop quiesces the core and restores the native MENU package.

### DE10-Nano MiSTer Game Boy cartridge trial

The `mister-gameboy-v1` profile pins the upstream Gameboy_20260603 RBF.
The shared MiSTer cartridge driver checks the GAMEBOY identity and holds
reset while sending the cartridge to the word-wide Game Boy file slot.
Admission accepts 32 KiB DMG and CGB-only ROMs and the 64 KiB DMG MBC1
battery cartridge. The cartridge header selects the MiSTer GBC or DMG
file index. The bundled boot ROM uses fast boot. The MBC1 path binds 8 KiB of cartridge RAM to the library
game and ROM digest. It mounts a writable virtual image while downloading,
restores RAM before releasing reset, and captures it on Stop before returning
to MENU. The Game Boy save trigger is separate from the Mega Drive trigger.
The driver maps A, B, Select, Start and the D-pad. Stop restores native MENU.

### DE10-Nano MiSTer SNES cartridge trial

The `mister-snes-v1` profile pins MiSTer's SNES_20260823 RBF. The
application driver sends a 512-byte MiSTer metadata block and the cartridge
on the word-wide file port while the core is held in reset. It accepts
headerless, power-of-two NTSC LoROM images from 32 KiB to 4 MiB with plain
ROM or 8 KiB of battery RAM. One controller supplies the D-pad, face and
shoulder buttons, Select and Start.

Battery-backed cartridges require a Tenfoot library binding. The runtime
mounts the 8 KiB virtual disk during upload and serves the core's load
requests after its RAM clear. Stop uses the SNES backup command and
publishes the complete ROM-bound SRAM record before replacing the core
with MENU.

### DE10-Nano MiSTer NES cartridge trial

The `mister-nes-v1` profile pins MiSTer's NES_20260823 RBF. The application
driver keeps reset asserted during byte-wide slot `0x40` delivery and maps one
controller. It admits NTSC iNES NROM with 16 or 32 KiB PRG and 8 KiB CHR, and
the 32 KiB PRG, 8 KiB CHR NES 2.0 MMC1 cartridge with 8 KiB battery NVRAM.

The MMC1 cartridge requires a Tenfoot library binding. The NES 2.0 NVRAM
field makes the core issue sixteen byte-wide sector requests during restore
and backup. Stop requests backup before replacing the core with MENU. The
runtime publishes the SRAM under the library game and ROM digest.

### DE10-Nano MiSTer PC Engine

The `mister-pce-v1` profile pins the upstream TurboGrafx16_20260603 RBF.
The driver advertises zero external SDRAM and selects the core's DDR3
setting while reset is held. It checks the TGFX16 identity, sends a
headerless HuCard in multiples of 8 KiB up to 1 MiB through the first
word-wide cartridge slot, and maps one standard two-button controller.
For bound library launches, the runtime mounts an image bound to the selected
game and the ROM or disc stream digest. A new 2 KiB image has a formatted
header and a zero-length first directory entry for the System Card.
The stock core requests internal BRAM and Memory Base 128 on load, so the
runtime supplies the 2 KiB BRAM followed by an erased extension. Memory
Base 128 is disabled. On Stop the core exports only the four internal
BRAM sectors. The runtime publishes that record before reloading MENU.

Bound library launches also accept a raw `FESPCD2` disc stream up to
900 MiB, including its track table and local headerless 256 KiB Japanese
System Card. The host builds that stream from the CUE and its BIN files.
The runtime checks the track bounds and media digest, retains the staged
file, selects external SDRAM for the raw-disc session, loads the System
Card through the word-wide download slot and signals disc presence.

The session worker answers the stock shell's CD requests, including directory,
sense and subchannel queries. READ(6) extracts the 2048-byte payload from
2352-byte Mode 1 sectors. The worker sends raw-disc data one sector at a
time and waits for FIFO drain with a bounded final wait. Play and pause
commands drive stereo CDDA and subcode delivery at 75 sectors per second.
The driver requests low-priority real-time scheduling for raw discs and
sets the worker's CPU affinity away from the DE10 device interrupts. The
stock HDMI I²S settings feed the transmitter.

The cooked `FESPCD1` diagnostic stream uses the same profile with onboard
DDR3. Its envelope contains the local System Card and a single 2048-byte
Mode 1 track within the 1 MiB limit. It uses up to two-sector bursts.
Cartridge, pad, backup and CD traffic serialize on the same port. Stop
joins the drive worker and releases the retained file before FPGA
reconfiguration to MENU.

### DE25 Linux PC Engine CD

The `mister.fes-pce` package runs its own drive in RTL. Its MiSTer shell
advertises up to 900 MiB for a bound library disc, including firmware
and metadata. A normal cartridge keeps the shell's ordinary size checks.
The runtime accepts two disc extensions from FogCast.

* `iso` contains one `FESBOOT1` download of a 256 KiB System Card on index
  0 followed by complete 2048-byte Mode 1 sectors. The digest covers only
  those sectors, as with other shell boot ROMs.
* `pcd` is the internal stream type for a BIN/CUE or CHD launch. The
  `FESPCD2` table, 256 KiB System Card and all raw sectors share the same
  digest and validation as on DE10. At least one data track is required.

The runtime checks the staged file and the core's wide PCE identity, file
slot 0 and matching SD slot 0 before sending the card. Only a drive listing
`PCD` on that slot accepts the raw stream. The shell keeps the console in
reset during the card download and read-only mount. Its normal SD worker
serves bursts from the verified descriptor even after the agent unlinks
the staged path. Stop joins the worker and closes the file. Replacing a
disc during a session also pulses the shell reset to discard any pending SD
request before the new media takes over. No save record is created.

An ISO maps directly to 512-byte SD blocks. For mixed discs, block 0 holds
little-endian 32-bit words. Word 0 stores the track count in the high byte
and sector count in the low 24 bits. Words 1 through N store each track's
index-1 LBA and set bit 31 for data tracks. Sector L starts at block
`1 + 8 * L`. The drive reads four blocks for a Mode 1 payload (2048 bytes
from raw offset 16) or five for audio (2352 PCM bytes and 208 zero bytes).
Pregaps and the rest of each 4096-byte stride read as zeros. The worker
rejects unreadable sectors and requests that cross a stride or lead-out.

### MiSTer Sega CD on DE10 and DE25 Linux

The `mister-megacd-v1` profile pins the upstream MegaCD_20260603 RBF. A
bound `FESMCD1` stream supplies a local 128 KiB BIOS, a raw Mode 1 boot
track and optional CD audio. The shared raw-disc reader verifies and
retains the staged file. The Mega-CD worker answers the core's drive
commands and sends data and CDDA through its two file slots. It shares the
cartridge driver's SPI lock with input and backup transfers.

On DE25 the same media identity selects the same drive on the active
MiSTer shell. The core must identify itself as wide MegaCD with file bursts
(shell 1.6 or newer). The shell driver owns reset and serializes drive
polls, controller traffic and saves with its existing mutex. It uses file
index 0 for the BIOS, 2 for data sectors and 4 for CD audio. The worker
waits for the core's audio FIFO before priming two sectors. Region changes
apply to the next load because they can retune the SDRAM clock.

A format-6 DE25 shell package with the paired `sega32x` firmware slot
also accepts a `FESBOOT1` prefix. Its only allowed entries are the
2 KiB master and 1 KiB slave ROMs in that order, both for index 6.
The raw disc reader verifies the header and reads both ROMs from the
same open file as the disc. It checks the digest over the complete
`FESMCD1` part, so adding the pair leaves disc identity and saves intact.
The shell driver clears RUN and verifies readback for an expansion launch.
The adapter checks emu.RESET, which the console's status bit 0 cannot assert.
The drive sends the pair as one wide file after loading the CD BIOS and
backup RAM. The driver restores RUN before releasing console reset.
A transfer failure leaves reset asserted and requires a fresh session.
A bare disc leaves RUN unchanged and skips file 6.

On DE25 a bound `32x` stream selects the separate cartridge bus when
the package also declares the required `sega32xcart` slot. The runtime
requires an additional 256-byte vector ROM after the master and slave,
checks the linear image header and hashes only the cartridge bytes.
With RUN low, FileIO 64 loads the game first and selects cartridge
mode. FileIO 6 then sends the three ROMs as one 3,328-byte transfer.
Failure requires a fresh session. The cartridge path opens no drive
or backup file and starts no CD polling worker.

The core mounts a 16-sector virtual backup disk through file slot 5. The
runtime restores internal backup RAM before releasing reset and reads it
back on Stop. The persistent record binds the exact media digest to the
library game. Stop joins the drive worker before native MENU replaces the
core.

### DE10-Nano MiSTer Game Boy Advance

The experimental `mister-gba-v1` profile admits the pinned upstream
`GBA_20260530.rbf`, unbound 32 KiB diagnostics, and supported library
cartridges with a valid GBA header checksum. The stock core's cartridge
slot reads from the reserved HPS DDR
window at physical address `0x300c0000`. After MENU is retired, the runtime
stages the exact ROM with a short window grant and revokes it to write back
the CPU caches. Only then does the driver end the file transfer and release
reset. One pad supplies the ten GBA inputs. The built-in BIOS is used.
For bound cartridges, the runtime checks the ROM digest and restores the save
through stock virtual SD commands while reset is held. The core requests its
entire 257-sector range, so shorter records are padded with erased bytes. On
Stop, the runtime publishes the cartridge's selected save size under the same
game and ROM identity before replacing the core with MENU.

The admitted SRAM profile uses a 32 KiB save and publishes 64 SRAM sectors.
External BIOS, Flash, EEPROM and RTC cartridges are outside this SRAM profile.

Separately, for admitted 16 MiB Pokémon Ruby, Sapphire and Emerald cartridges
with 128 KiB Flash and the RTC signature, the Flash record includes the stock
core's final 512-byte RTC sector. The runtime samples the kit wall clock before
release and seeds the BCD calendar on a new save. It rejects a clock before the
shared 2026-01-01 synchronization floor, including positive epoch timestamps
from an unsynchronized kit. On relaunch it supplies a new UTC timestamp while
restoring the previous sector, so the core advances the saved calendar by
elapsed seconds. The RTC layout is not interchangeable with a Flash-only
record. Other RTC cartridge combinations and external BIOS are outside this
profile.

## Native pc386 recording

The active package can negotiate the optional `fes.capture.pc386-native` 1.0
interface. On DE25 this covers the standard Linux `486sx`, `486dx`, and
`fes.pcp5` packages, passing the model-specific PLL source clock (`de25-486sx`,
`de25-486dx`, or `de25-pcp5`) to `pc386-native-capture-reader` and failing
closed if a DE25 package does not map to a known clock. Start binds to the
current runtime instance, package and core generation. The DE25 worker gets
one temporary duplicate of the kernel owner's checked window descriptor. It
maps only the three VGA slots and PCM ring as shared, read-only views. It
closes the descriptor and seals the mapping permissions before opening the
network stream. It does not open physical memory or drive HDMI.

Recording Stop reaps the reader and releases its views without stopping the
core. Core Stop, fault or replacement retires the reader before releasing the
owner's grant under the existing held/drained window rule. The kernel revokes
the released window and the next launch allocates a different grant.

## DE25 CPU HDMI capture-to-scanout

For an active DE25 session declaring `fes.video.session-display` 1.0 plus
either `fes.capture.pc386-native` 1.0 (`fes.pc386` `486sx`/`486dx`, `fes.pcp5`)
or `fes.capture.de25-native` 1.0 (standalone Linux `fes.spectrum` models
`48`, `128`, `plus3`, and `pentagon` at `320x240`, and standalone Linux `fes.c64`
`pal` at `384x272`, on `fes.computer` 1.0 +
`fes.fabric.de25-hps-window` 1.0 + `fes.memory.hps-ddr` 1.0, where
`fes_de25_raw_capture` + `fes_de25_hps_window_capture` write compact
`FVI1` (`INDEX8`) frames to the shared HPS DDR ring and
`fes_de25_min_scanout` scans out the 3-slot buffer), `Runtime::CpuHdmi`
manages an
in-process `CpuHdmiWorker` (`src/linux/cpu_hdmi.cpp`) that auto-starts at
core load (`beam`, `bilinear`, `none`, `stripes=8`; non-fatal fallback if
start fails) and is controlled over protocol 2
(`cpu_hdmi_start` — idempotent when unchanged and atomic in-place reconfigure
when settings differ — `cpu_hdmi_status`, `cpu_hdmi_stop`) and the `mister-runtime`
CLI (`cpu-hdmi-start`, `cpu-hdmi-status`, `cpu-hdmi-stop`). On start, it ensures
the session display plane is shown while preserving the current launcher focus
flag (`visible=true, launcher_focus=...`) so `CpuHdmiWorker` can start even while
Tenfoot holds focus. When `cpu < 0` (the default), it inspects sysfs `midr_el1`
(`implementer 0x41`, `part 0xD0B`) across CPUs in `sched_getaffinity`: if
`crt != none` (`scanlines`, `grille`, `shadow_mask`, or `crt_full`) and two or
more Cortex-A76 cores are available, it pins the primary worker to the highest
Cortex-A76 core (`cpu3` on DE25) and spawns a companion `CpuHdmiBandHelper`
thread (executing `WindowWriteFence()` / `dsb sy` after each band) pinned to the
second-highest Cortex-A76 core (`cpu2` on DE25), both requesting `SCHED_FIFO`
priority `50` when `realtime` is enabled (falling back cleanly on `EPERM`); for
`none` (or when only one Cortex-A76 core is available) it pins only the single
primary worker to the highest Cortex-A76 core, and with zero Cortex-A76 cores
it falls back to the highest CPU in process affinity. Passing an explicit
`cpu >= 0` pins a single worker thread to that core with no helper thread even
when a CRT preset is active. It opens the capture and scanout shared `mmap`
views while closing both descriptors immediately, clears scanout pillarboxes
once per slot when no overlay is active (`WritePillarboxesRow`), requests
compact `FVI1` (`INDEX8`) capture via `MENU_CONTROL(index=1, arg=3)` (or `arg=7`
with active-box `crop_960` packed `960x720` scanout when no Tenfoot overlay is
active, cutting scanout DDR traffic by 25% while FPGA `fes_menu_video` emits
black `alpha=0xFF` pillarboxes, and falling back atomically to `arg=3` /
`1280x720` when overlays open or on older bitstreams), and
scales newest valid `FVC1` (`BGRX8888`, 3,200 B/row), `FV56` (`RGB565`, 1,600
B/row), or `FVI1` (`INDEX8`, 800 B/row + 1 KiB `BGRX8888` palette at `+0x1FF800`
and `TRAILER+5` early format word) slots (nearest or bilinear, optional CRT
presets, opaque alpha `0xFF`, packed `960x720` or `960x720` inside `1280x720`;
for a MiSTer port, `CpuHdmiPictureShape` reads the core's `VIDEO_ARX`/`VIDEO_ARY`
from `fes.mister-shell` 1.8 every 100 ms and the picture is that wide on 720
lines, uncropped when it is wider than 960; from 1.9 it also reads the rotation,
which an arcade game's MRA replaces for a port that declares `fes.arcade.rotation`,
and a turned picture is made a whole frame at a time in every delivery mode)
directly into `de25-dma` back
slots via Cortex-A76-tuned ARMv8.0-A NEON assembly kernels
(`src/linux/cpu_hdmi_aarch64_asm.hpp` with `stnp` non-temporal stores and
contiguous-stripe row reuse via `ScaleBandEx`). Scanout completion uses
`Hardware::PresentMenuSlotPaced` and `LinuxDe25Menu::PollScanout`, which polls
only kernel `FES_DE25_DMA_POLL` without GP `ReadInfo` transactions. While
`CpuHdmi` is active, it stays running across Tenfoot surround
(`visible=true, launcher_focus=false`) and focused launcher overlay
(`visible=true, launcher_focus=true`) transitions while forwarding
`SetSessionDisplay(true, launcher_focus)` to keep the kernel scanout plane
live; `ShareMenuWindow`, `BeginMenuFrame`, and `PresentMenuFrame` route
through `CpuHdmiWorker`'s 8 MiB 2-slot `memfd` (`fes-cpu-hdmi-overlay`,
reporting `blitter=false` and `frame_mapping=false`) and 3-buffer staging queue.
`CpuHdmiWorker` composites premultiplied `ARGB8888` overlay pixels over scaled
or CRT-processed game frames (bit-exact with `fes_display_compositor`:
`machine_weight = 256 - a - (a >> 7)`, `out_c = min(255, ov_c + ((game_c * machine_weight) >> 8))`),
handles left/right pillarbox UI separately from the center picture, composites
over opaque black before the first capture frame arrives, clears scanout back to
black if hidden before capture starts, and refreshes scanout immediately when
the overlay updates even while game capture is paused. Core `Stop`, faults,
explicit `cpu_hdmi_stop`, or worker failures synchronously stop both threads,
zero scanout slots before closing presenter suppression, and unmap both views
before releasing kernel grants.

### DS panels on standalone DE25 Linux

For an admitted DE25 package with a non-empty core ID declaring required `fes.fabric.de25-nds-loader`
1.0, the worker takes complete `512x192` FV56 captures. The upper
LCD occupies the left half of every row. The presenter stacks the two
`256x192` panels into a reusable `256x384` frame and scales each LCD to
`480x360`. Nearest filtering keeps the boundary between the LCDs sharp.
Automatic and explicit starts both use frame delivery, nearest sampling
and no CRT effects. Changing only those settings leaves the presenter running.

The reported picture is `{400, 0, 480, 720}` in physical HDMI coordinates,
including when scanout packs the middle 960 columns. Only the bottom panel
accepts touch. `De25NdsTouchPixel` maps its physical coordinates back to the
sampled pixel before calibration. The worker also implements side-by-side
presentation at `{160, 180, 960, 360}` internally. The runtime currently
selects stacked. Raw captures preserve the original side-by-side pixels,
auto captures follow the layout at native resolution, and display captures
include scaling and any overlay. Host tests exercise this path with a mock
capture and scanout backend. DE25 hardware validation remains open.

Protocol 2 operation `set_nds_touch` carries a complete pen snapshot.
Always send the current `runtime_instance`, `package_id` and
`expected_generation`, integer `x` from 0 to 1279, integer `y` from 0 to 719
and boolean `down`. Map the input device to the physical HDMI image before
sending. The same coordinates apply in packed and full-width scanout.

While the presenter runs, `down: true` over the lower LCD samples the pixel
under the pointer. The loader applies that game's firmware calibration and
writes only the touch register. Dragging outside the LCD lifts the pen.
Send `x: 0, y: 0, down: false` on release or disconnect. Releases remain valid
when CPU HDMI is off. Taking launcher focus and explicitly stopping the
presenter also lift the pen. A busy response means the client should send
the latest state again only while the original session still owns input.
Ordinary GP gamepad and keyboard reports leave the pen unchanged.

### Persistent HDMI+PR shell (`de25-hdmi-pr-shell-v1`) CPU-HDMI path

Sealed `.fhshell` bundles may declare an optional per-persona `"capture"` string
field in `manifest.json` (`personas[]`): `""` (or omitted) keeps the legacy
fabric-video behavior, `"de25-native"` enables raw-capture CPU-HDMI for any
supported PR ABI (`fes.computer` `1.0`/`1.1`, `fes.application` `1.0`,
`fes.simple-computer` `1.0`, or `fes.simple-game` `1.0`), and `"pc386-native"`
enables pc386 capture (requiring `fes.computer` `1.1` and `fes.pc386.machine`).
Non-string values, unknown strings, and any non-empty value on `"idle"`
(`0xc0030001`) fail closed during bundle admission.

When `De25HdmiPrShellSession::SwitchPersona` targets a capture-enabled persona:
- It automatically opens the 256 MiB HPS DDR window before `PR_RESUME` even when
  `requires_hps_window` is `false` (and rejects non-`fes.simple-game` capture
  personas whose GP capability word lacks `fes.memory.hps-ddr`).
- `DiscoverDe25PrPersonaDescriptor` emits `fes.fabric.de25-hps-window` `1.0`,
  `fes.memory.hps-ddr` `1.0` (synthesized for `fes.simple-game`, which has no
  HPS DDR GP capability bit), `fes.fabric.de25-scanout` `1.3`,
  `fes.video.session-display` `1.0`, and the declared `fes.capture.*` `1.0`
  interface. `FesGp::Identify()`/`Start()` receive a copy (`gp_desc`) with
  `fes.video.session-display` stripped when the persona's own GP capability word
  lacks that bit (because the static shell owns scanout), while the returned
  active descriptor retains `fes.video.session-display` for capture personas
  (legacy non-capture personas still have it stripped).
- `NativeHardware::AttachPersistentShellDriver` reads the live persistent
  scanout (`MenuDisplayInfo::displayed_slot`, `displayed_sequence`) into
  `menu_status_`/`menu_slot_`, initializes `menu_status_.picture` (falling back
  to the scanout geometry when the live read reports none), and rolls back on
  failure. `HasSessionDisplay` permits `fes.simple-game` only on
  `de25-hdmi-pr-shell-v1`. Because `De25HdmiPrShellSession` owns the scanout allocation until `Shutdown`
  (or an underflow-only recovery replacement inside `SwitchPersona`/`StopToIdle`
  after the outgoing HPS DDR window is closed), `SetSessionDisplay(false, false)`,
  `DetachPersistentShellDriver`, and `FailMenuPresent` do not revoke or quiesce
  it.
- `NativeHardware::capabilities()` merges required PR persona interfaces across
  all four ABIs (including `fes.simple-computer` and bumping `target->minor`
  when needed) and keeps `programming_profiles` sorted. `Runtime::HdmiPrShell`
  refreshes `status_.capabilities` before `NegotiateActiveInterfaces`, admits
  `de25-hdmi-pr-shell-v1` in `IsDe25PC386CaptureTarget` and
  `IsDe25NativeCaptureTarget` (deduplicating already-advertised capture
  interfaces so `fes.application` never emits duplicate entries), stops any
  active `CpuHdmiWorker` on switch/stop/shutdown even when
  `!prev_persona_running`, auto-starts CPU-HDMI on switch without pre-setting
  `status_.menu_display.available`, reports the running CPU-HDMI picture
  rectangle (`{160, 0, 960, 720}` at 4:3) as `menu_display.picture`, and
  restores CPU-HDMI after a failed precheck switch (`!mutation_attempted &&
  prev_persona_running`). `AppendMenuDisplay` omits `"picture"` whenever width
  or height is zero so session status never emits an invalid `[0,0,0,0]`
  rectangle.
- On ZX81 `fes.media.zx81-tape-write`, `CaptureZx81Tape` and
  `CheckZx81SnapshotSaved` treat `!save_ready && !save_busy` as no completed
  SAVE snapshot to freeze (even when stale `dirty`/`frozen` bits are set on PR
  wake-up or after an overflowed SAVE) while still failing closed when
  `save_busy` or `save_ready && dirty`. During PR-shell `SwitchPersona`, a
  tape-write-capable persona that wakes with `media_frozen` set while
  `!save_ready && !save_busy` receives `FesComputerMediaSnapshotResume` before
  execution release.

*Evidence boundary*: this Linux runtime + FogCast path is currently host
unit-tested only (`de25_hdmi_pr_shell_test`, `native_hardware_test`,
`runtime_test`, and FogCast Go tests). Bare-metal FesOS PR-shell CPU-HDMI,
capture-enabled `.fhshell` persona builds/seals, and live DE25 kit HIL remain
pending.

### Network frame capture (`Runtime::CaptureFrame` / `capture_frame`)

`Runtime::CaptureFrame(FrameCaptureSource, CapturedFrame*)` provides a unified
read-only RGB24 frame capture path for `auto`, `raw` (zero scaling, CRT, or
overlay overhead for `FVC1`, `FV56`, `FVI1`, and `FV24` capture buffers), and
`display` (presented `960x720`/`1280x720` scanout slot or idle/active `MENU`
display slot via `Hardware::CaptureMenuFrame`). `CpuHdmiWorker::QueueFrameCapture`
coalesces concurrent waiters (up to 16), serves static screens directly from
`last_frame` when its trailer sequence still matches, and falls back from
`auto` to `display` on repeated capture races. Daemon Protocol 2 operation
`capture_frame` writes the RGB24 pixels into a sealed `memfd`
(`F_SEAL_WRITE | F_SEAL_GROW | F_SEAL_SHRINK | F_SEAL_SEAL`) and returns it via
`SCM_RIGHTS` with `"frame_capture"` metadata (including capture-time
`CLOCK_MONOTONIC` `monotonic_ns`, matching `capture_audio`) for `mister-agent`'s
`/v1/display/frame` and `/v1/display/stream` endpoints.

On `de25-core-v2` with active `fes.capture.de25-native` 1.0, the FPGA
can own HDMI. In the absence of a CPU presenter, `raw` and `auto` take
one snapshot of the newest committed HPS slot. The runtime keeps the
grant live during the copy, maps only the three capture slots read-only
and rechecks sequence and format before returning. A missing or unstable
frame yields busy. The daemon checks the package and generation again
before attaching metadata. No display slot is mapped, presenter suppressed
or HDMI configuration changed. `display` is unavailable in this mode.

Idle DE25 MENU also exposes its validated, all-black initial scanout at logical
sequence `0`; the adapter's two physical bootstrap frames are intentionally
hidden from the logical sequence. Capture verifies scanout health and returns
the corresponding black RGB24 image before the first presenter frame.

### Network audio capture (`Runtime::CaptureAudio` / `capture_audio`)

`Runtime::CaptureAudio(after_seq, CapturedAudioChunk*)` copies every
contiguous 48 kHz stereo `s16le` block of one source after `after_seq` from
`AudioTap` (only the newest block when `after_seq` is 0). The tap is a bounded
non-blocking ring holding 1 s whatever the block size: the producer never
waits for HTTP or IPC consumers, and a full ring drops the oldest block.
Blocks are numbered consecutively, and a number is skipped where the tap lost
samples or restarted, so a capture whose `first_sequence` is not the previous
`sequence + 1` follows a gap. Overflow inside the FPGA capture FIFO itself is
not reported. Live samples are read from the HPS window audio ring at offset
`0x01005000` (64 slots × 1024 B + 4 KiB head page) when mapped, accepting either:

- **`PCM1`** (magic `0x314d4350`, `source="pcm1"`): legacy pc386/pcp5 ring
  carrying 256 signed-16 LE mono samples upmixed to dual-mono stereo.
- **`PCM2`** (magic `0x324d4350`, `source="pcm2"`): stereo ring written by
  the shared 128-bit `fes_de25_pcm_capture.v` on standalone DE25
  raw-capture cores (Spectrum family, C64, Atari ST, and PC/XT;
  host/Verilator-verified, physical DE25 kit HIL pending next core
  rebuilds), carrying 128 interleaved signed-16 LE stereo pairs (512 B,
  `channels == 2`).

Each `PCM1`/`PCM2` block is accepted only after publication fences,
`sample_rate == 48000` (plus `channels == 2` for `PCM2`), and a matching
IEEE CRC-32 of the 512-byte payload. Intentional producer sequence skips
(e.g. a dropped `PCM2` block under DDR backpressure) advance forward to the
next valid published slot up to `head` and mark the gap in `first_sequence`;
changing magic resets sequence tracking cleanly. When no `PCM1`/`PCM2` ring is available and the DE25
persistent HDMI+PR shell exposes the `0x4143` stereo capture FIFO
(`fes_pr_bridge.computer` offsets `0x28`/`0x2c`, `source="fpga_fifo"`),
the tap drains LRCLK-paced stereo frames from it without blocking
lifecycle operations (clearing stale samples on attach). Core generation
retirement stops and unmaps the tap before the HPS window is revoked; the
next capture request remaps. When no live ring or capture FIFO is present,
including idle MENU, the tap emits timed 20 ms silence so stream clocks
keep moving. Daemon Protocol 2 operation
`capture_audio` (`after_seq` optional) writes the PCM bytes into a sealed
`memfd` and returns it via `SCM_RIGHTS` with `"audio_capture"` metadata
(`source`, `sample_rate`, `channels`, `sample_format`, `frames`,
`byte_count`, `first_sequence`, `sequence`, `monotonic_ns` of the first
block) for `mister-agent`'s
`/v1/audio/stream` endpoint.
